using System;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

namespace BoomSquad
{
    public enum Intent : byte { Move = 1, Aim = 2, Fire = 3, UseItem = 4, EndTurn = 5, Jump = 6 }

    [StructLayout(LayoutKind.Sequential)]
    public struct SimInput
    {
        public uint Tick;
        public ushort Angle, Power;
        public short X, Y;
        public ushort Weapon;
        public Intent Kind;
        public byte Slot;
        private uint reserved;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct SimSpec
    {
        public ulong Seed;
        public int Gravity, WindMax;
        public uint TurnTicks;
        public byte Teams, WormsPerTeam;
        public ushort WormHp;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct TurnView
    {
        public uint PhaseTicks, Index;
        public ushort Aim, Power;
        public byte Worm, Phase, Weapon, Fired;
        public sbyte Walk;
        public byte RopeUsed;
        private byte reserved0, reserved1;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct WormView
    {
        public short X, Y;
        public ushort Hp;
        public byte Team, Alive;
        public sbyte Facing;
        // 在不在飞：0 = 不在飞，非零是 sim 的 FLY_KNOCKED / FLY_JUMP / FLY_ROPE。
        public byte Flying;
        private byte reserved0, reserved1;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct ProjectileView
    {
        // The simulation uses Q16.16 for projectile coordinates and velocity.
        public int X, Y, VelocityX, VelocityY;
        public ushort Kind, Alive;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct TerrainRect
    {
        public ushort X0, Y0, X1, Y1;

        public int Width => Math.Max(0, X1 - X0);
        public int Height => Math.Max(0, Y1 - Y0);
    }

    // `sim_muzzle` / `sim_dir` 交回来的一对定点数（Q16.16：小数点在第 16 位上，`X >> 16` 是整格）。
    [StructLayout(LayoutKind.Sequential)]
    public struct Vec2Fx
    {
        public int X, Y;
    }

    [StructLayout(LayoutKind.Sequential)]
    internal struct RenderHeader
    {
        public uint Tick, ProjectileCount;
        public TurnView Turn;
    }

    // SafeHandle keeps each disjoint, 8-byte aligned block alive during native calls.
    internal sealed class SimBuffer : SafeHandleZeroOrMinusOneIsInvalid
    {
        internal SimBuffer(uint size) : base(true)
        {
            SetHandle(Marshal.AllocHGlobal(checked((int)size)));
            if ((handle.ToInt64() & 7) != 0)
            {
                Dispose();
                throw new InvalidOperationException("Simulator buffer is misaligned.");
            }
        }

        protected override bool ReleaseHandle()
        {
            Marshal.FreeHGlobal(handle);
            return true;
        }
    }

    internal static class SimNative
    {
        // 库名按平台走（移动端，OVERVIEW §0.5）。Unity 的平台是编译符号：
        //   iOS 真机 / 模拟器   `__Internal` —— sim 是静态链接进可执行文件的（`sim-ffi` 的 staticlib），
        //                       iOS 不许下载代码、也不带 app 自己的 .dylib，P/Invoke 只能指向自己；
        //   Android             `sim_ffi` —— 和桌面同名，Android 的运行时自己补成 `libsim_ffi.so`
        //                       （`Assets/Plugins/Android/<ABI>/`，Editor/AndroidPlugins.cs 装进去）；
        //   编辑器              永远是宿主上的那份（Windows 上是 `sim_ffi.dll`），和当前切到哪个平台无关。
        // `DllImport` 的参数必须是常量，所以只能用 `#if` 换这个常量，下面 46 条导入不用动。
#if UNITY_IOS && !UNITY_EDITOR
        internal const string Library = "__Internal";
#else
        internal const string Library = "sim_ffi";
#endif
        internal const CallingConvention Convention = CallingConvention.Cdecl;

        // 版本归档（OVERVIEW §16.1）在 Unity 这一侧：`DllImport("sim_ffi")` 是编译期绑死的名字，运行时换不了，
        // 但 Windows 找 DLL 的目录可以换。环境变量 `BOOM_SQUAD_SIM_DIR` 指向一个"一个版本一个目录"的归档里的
        // 某一版（`<归档>/v<N>/sim_ffi.dll`），设了就先把搜索路径带过去，之后 46 个 P/Invoke 都从那里加载。
        // 没设就是原样：exe 旁边（编辑器里是 `Assets/Plugins/x86_64/`）。`Replay.AbiVersion` 挑目录。
        // 只有 Windows 有这件事（`kernel32`）；归档是给桌面上的独立程序的，手机上只有当前这一版。
        // 编辑器里切到 Android / iOS 平台时 `UNITY_ANDROID` / `UNITY_IOS` 也在，但跑的仍是 Windows 上的编辑器进程。
        internal const string SimDirVariable = "BOOM_SQUAD_SIM_DIR";

#if !(UNITY_ANDROID || UNITY_IOS) || UNITY_EDITOR
        [DllImport("kernel32", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern bool SetDllDirectory(string path);

        static SimNative()
        {
            string dir = Environment.GetEnvironmentVariable(SimDirVariable);
            if (!string.IsNullOrEmpty(dir) && SetDllDirectory(dir))
                Console.WriteLine("client   simdir  " + dir);
        }
#endif

        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_version();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_state_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_scratch_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_spec_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_input_frame_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_event_buf_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_event_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_rect_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_render_view_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_turn_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_worm_view_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_proj_view_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_max_worms();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_max_teams();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_max_proj_view();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_terrain_w();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_terrain_h();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_terrain_solid();
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_local_spec(ulong seed, out SimSpec spec);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_init(SimBuffer state, ref SimSpec spec);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_load_test_map(SimBuffer state, ulong seed);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_load_default_weapons(SimBuffer state);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_content_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_content_set(SimBuffer state, byte[] content);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_hash_segments(SimBuffer state, [Out] ulong[] segments);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_segment_count();
        [DllImport(Library, CallingConvention = Convention)] internal static extern ulong sim_golden_hash();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_golden_script_len();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_golden_script([Out] SimInput[] script, uint cap);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_replay_header_size();
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_replay_file_size(uint frames);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_place_worms(SimBuffer state, ref SimSpec spec);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_step_ffi(
            SimBuffer state, SimBuffer scratch, [In] SimInput[] inputs, uint count, SimBuffer events);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_game_over(SimBuffer state);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_accepts_input(SimBuffer state, byte slot);
        [DllImport(Library, CallingConvention = Convention)] internal static extern ulong sim_hash(SimBuffer state);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_render_view(SimBuffer state, SimBuffer view);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_carved_rect(IntPtr ev, out TerrainRect rect);
        [DllImport(Library, CallingConvention = Convention)] internal static extern uint sim_terrain_blit(
            SimBuffer state, uint x0, uint y0, uint x1, uint y1, [Out] byte[] bytes, uint length);
        // 炮口和发射方向（`AimGuide` 画准星线用）：交回来的都是 Q16.16 的定点数对（`Vec2Fx`）。
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_muzzle(SimBuffer state, out Vec2Fx muzzle);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_dir(int steps, out Vec2Fx dir);
        // 此刻的风：`X` = 本回合的风（往右为正）、`Y` = 这一局的上限（`State.wind` / `State.wind_max` 原样）。只读。
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_wind(SimBuffer state, out Vec2Fx wind);
        // 对手（bot）：原生库才有这一段（wasm 那一列不编它）。
        [DllImport(Library, CallingConvention = Convention)] internal static extern IntPtr sim_bot_new(byte slot);
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_bot_think(
            IntPtr brain, SimBuffer state, [Out] SimInput[] frames, uint cap, out BotDecision decision);
        // 这一步要不要想（轮到它、这个回合的最后一步还没发出去）：1 / 0。宿主据此把想的那几步交给线程（`BotSeat.BeginThink`）。
        [DllImport(Library, CallingConvention = Convention)] internal static extern int sim_bot_wants_think(IntPtr brain, SimBuffer state);
        [DllImport(Library, CallingConvention = Convention)] internal static extern void sim_bot_free(IntPtr brain);
    }

    // `sim_bot_think` 交回来的几个数（原生那边的 `BotDecision`；`Decided` 为 0 时只有 `Frames` / `Decisions` 有意义）。
    // 放在这个文件里：CI 的 `scripts/unity-bridge-smoke.ps1` 只编 SimNative.cs / SimMatch.cs / SimBridgeSmoke.cs 三个，
    // 这里引用的类型都得在这三个里（第 125 次运行红在 CS0246：它原来在 BotSeat.cs 里）。
    [StructLayout(LayoutKind.Sequential)]
    public struct BotDecision
    {
        public uint Frames, Decisions, Nodes, Millis;
        public byte Decided, Prelude, Passed, BudgetExhausted;
    }
}
