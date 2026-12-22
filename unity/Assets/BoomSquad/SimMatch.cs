using System;
using System.Runtime.InteropServices;

namespace BoomSquad
{
    // Call from the owning game thread. This class keeps State opaque.
    public sealed class SimMatch : IDisposable
    {
        internal const uint SupportedVersion = 3;
        private const int EventHeaderSize = 8; // u32 length, u32 dropped
        private static readonly int HeaderSize = Marshal.SizeOf<RenderHeader>();
        private static readonly int WormSize = Marshal.SizeOf<WormView>();
        private static readonly int ProjectileSize = Marshal.SizeOf<ProjectileView>();

        private readonly SimBuffer state, scratch, events, view;
        private readonly int eventSize, eventCapacity, projectileOffset, girderOffset;
        private RenderHeader header;

        public uint Tick => header.Tick;
        public TurnView Turn => header.Turn;
        public int ProjectileCount => checked((int)header.ProjectileCount);
        public int ProjectileCapacity { get; }
        public int WormCapacity { get; }
        public int TeamCapacity { get; }
        public int EventCount { get; private set; }
        public uint DroppedEvents { get; private set; }
        public TerrainRect MapBounds { get; }
        public byte SolidThreshold { get; }
        // 瞄准相位的时限（tick；60 tick 一秒）。0 = 不限时。HUD 用它算"还剩几秒"。
        public uint TurnTicks { get; }

        public static SimSpec LocalSpec(ulong seed)
        {
            VerifyVersionAndSpec();
            SimSpec spec;
            Check("sim_local_spec", SimNative.sim_local_spec(seed, out spec));
            return spec;
        }

        public SimMatch(SimSpec spec, ulong mapSeed) : this(spec, mapSeed, null) { }

        // A networked match: the spec, the map seed and the content (weapon + rules tables) all come from
        // the server's Welcome and go in untouched — the same order worms/simhost's Open uses
        // (sim_init, sim_load_test_map, sim_content_set, sim_place_worms). `content` null loads the
        // default tables instead (local play only).
        public SimMatch(SimSpec spec, ulong mapSeed, byte[] content)
        {
            VerifyVersionAndSpec();
            TurnTicks = spec.TurnTicks;
            VerifySize("InputFrame", Marshal.SizeOf<SimInput>(), SimNative.sim_input_frame_size());
            VerifySize("Turn", Marshal.SizeOf<TurnView>(), SimNative.sim_turn_size());
            VerifySize("WormView", WormSize, SimNative.sim_worm_view_size());
            VerifySize("ProjView", ProjectileSize, SimNative.sim_proj_view_size());
            VerifySize("Rect", Marshal.SizeOf<TerrainRect>(), SimNative.sim_rect_size());
            WormCapacity = checked((int)SimNative.sim_max_worms());
            ProjectileCapacity = checked((int)SimNative.sim_max_proj_view());
            TeamCapacity = checked((int)SimNative.sim_max_teams());
            projectileOffset = checked(HeaderSize + WormCapacity * WormSize);
            // After the projectiles: girder limit (u16), girders left per team (u16 * teams), 2 bytes of padding.
            girderOffset = checked(projectileOffset + ProjectileCapacity * ProjectileSize);
            uint viewSize = SimNative.sim_render_view_size();
            VerifySize("RenderView", checked(girderOffset + 2 + 2 * TeamCapacity + 2), viewSize);

            uint eventBufferSize = SimNative.sim_event_buf_size();
            eventSize = checked((int)SimNative.sim_event_size());
            int eventBytes = checked((int)eventBufferSize - EventHeaderSize);
            if (eventSize <= 0 || eventBytes < 0 || eventBytes % eventSize != 0)
                throw new InvalidOperationException("Simulator event buffer has an incompatible layout.");
            eventCapacity = eventBytes / eventSize;
            MapBounds = new TerrainRect
            {
                X1 = checked((ushort)SimNative.sim_terrain_w()),
                Y1 = checked((ushort)SimNative.sim_terrain_h())
            };
            SolidThreshold = checked((byte)SimNative.sim_terrain_solid());

            try
            {
                state = new SimBuffer(SimNative.sim_state_size());
                scratch = new SimBuffer(SimNative.sim_scratch_size());
                events = new SimBuffer(eventBufferSize);
                view = new SimBuffer(viewSize);
                Check("sim_init", SimNative.sim_init(state, ref spec));
                Check("sim_load_test_map", SimNative.sim_load_test_map(state, mapSeed));
                if (content == null)
                    Check("sim_load_default_weapons", SimNative.sim_load_default_weapons(state));
                else
                {
                    VerifySize("Content", content.Length, SimNative.sim_content_size());
                    Check("sim_content_set", SimNative.sim_content_set(state, content));
                }
                int placed = SimNative.sim_place_worms(state, ref spec);
                if (placed <= 0)
                    throw new InvalidOperationException("sim_place_worms placed no worms (" + placed + ").");
                RefreshView();
            }
            catch
            {
                Dispose();
                throw;
            }
        }

        public bool IsOver => SimNative.sim_game_over(state) != 0;
        public bool AcceptsInput(byte slot) => SimNative.sim_accepts_input(state, slot) != 0;
        public ulong StateHash() => SimNative.sim_hash(state);

        // 炮口：轮到的那只虫子身体中心沿瞄准方向 10 格（sim 格子，Q16.16）。准星线从这儿起（`AimGuide`）。`sim_muzzle`。
        public Vec2Fx Muzzle()
        {
            Vec2Fx muzzle;
            Check("sim_muzzle", SimNative.sim_muzzle(StateBuffer, out muzzle));
            return muzzle;
        }

        // 瞄准角（1024 步整圈，`Turn.Aim` 那一个）→ 发射方向（Q16.16 的单位向量；炮弹初速度用的就是它）。`sim_dir`。
        public static Vec2Fx LaunchDirection(int steps)
        {
            Vec2Fx dir;
            Check("sim_dir", SimNative.sim_dir(steps, out dir));
            return dir;
        }

        // 此刻的风（Q16.16 原始位）：`X` 往右为正，`Y` 是这一局的上限（本地一局是 3/100）。每个回合开始时重抽，所以一个回合里
        // 每一帧问都是同一个数。HUD 的风力条 / `wind +22%` 从这儿来。`sim_wind`。
        public Vec2Fx Wind()
        {
            Vec2Fx wind;
            Check("sim_wind", SimNative.sim_wind(StateBuffer, out wind));
            return wind;
        }
        // 这一份 State 的原生缓冲，只给同样走 `sim_ffi` 的调用用（`BotSeat`：它拷一份去推演，不改这份）。
        internal SimBuffer StateBuffer
        {
            get
            {
                if (state.IsClosed)
                    throw new ObjectDisposedException(nameof(SimMatch));
                return state;
            }
        }

        // The hash split by SEGMENT_BOUNDS, in sim order: a mismatch here names the diverged segment.
        public ulong[] HashSegments()
        {
            var segments = new ulong[checked((int)SimNative.sim_segment_count())];
            Check("sim_hash_segments", SimNative.sim_hash_segments(state, segments));
            return segments;
        }

        // Overwrites scratch with reproducible garbage (same seed and splitmix64 as worms/simhost's
        // FillScratch). The sim promises never to read scratch, so matching hashes over a dirty scratch
        // on this side and a zeroed one on the server is a free check of that promise.
        public void FillScratch()
        {
            int size = checked((int)SimNative.sim_scratch_size());
            var bytes = new byte[size];
            ulong s = 0xDEAD_BEEF_CAFE_F00D;
            for (int i = 0; i < size; i++)
            {
                s += 0x9E3779B97F4A7C15;
                ulong z = s;
                z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9;
                z = (z ^ (z >> 27)) * 0x94D049BB133111EB;
                bytes[i] = unchecked((byte)(z >> 31));
            }
            Marshal.Copy(bytes, 0, scratch.DangerousGetHandle(), size);
            GC.KeepAlive(scratch);
        }

        // 服务端快照里的整份 State，原样拷进来（roomcli 的 `in.LoadState`）。快照是服务端在它**当前**的 tick
        // 上拍的，所以装完之后 `Tick` 就是那个 tick —— 调用方要拿它对自己的 tick 计数（roomcli 的 `load`）。
        // 字节数不是 sim_state_size 的那份快照不装：一份截了尾的 State 接着跑出来的局面没有任何人认可。
        public void LoadState(byte[] bytes)
        {
            uint size = SimNative.sim_state_size();
            if (bytes == null || bytes.LongLength != size)
                throw new InvalidOperationException("A snapshot State is " + (bytes == null ? 0 : bytes.LongLength) +
                    " bytes, want " + size + ".");
            Marshal.Copy(bytes, 0, BufferAddress(state), checked((int)size));
            GC.KeepAlive(state);
            RefreshView();
        }

        // The 24 spec bytes from a Welcome, decoded field by field and changed in no way.
        // Keeps this file free of the wire code so the simulator bridge still compiles on its own.
        public static SimSpec SpecFromBytes(byte[] b)
        {
            if (b == null || b.Length != 24)
                throw new InvalidOperationException("A SimSpec is " + (b == null ? 0 : b.Length) + " bytes, want 24.");
            SimSpec spec = default(SimSpec);
            spec.Seed = BitConverter.ToUInt64(b, 0);
            spec.Gravity = BitConverter.ToInt32(b, 8);
            spec.WindMax = BitConverter.ToInt32(b, 12);
            spec.TurnTicks = BitConverter.ToUInt32(b, 16);
            spec.Teams = b[20];
            spec.WormsPerTeam = b[21];
            spec.WormHp = BitConverter.ToUInt16(b, 22);
            return spec;
        }

        // Event kind of the last step at index (sim::EventKind; 8 TurnEnded, 9 GameOver).
        public byte EventKind(int eventIndex)
        {
            CheckIndex(eventIndex, EventCount);
            byte kind = Marshal.ReadByte(BufferAddress(events), EventHeaderSize + eventIndex * eventSize);
            GC.KeepAlive(events);
            return kind;
        }

        // The event's parameter (what it means depends on the kind: GameOver's is the winning team, -1 = nobody).
        public int EventParam(int eventIndex)
        {
            CheckIndex(eventIndex, EventCount);
            int param = Marshal.ReadInt32(BufferAddress(events), EventHeaderSize + eventIndex * eventSize + 12);
            GC.KeepAlive(events);
            return param;
        }

        public static ulong GoldenHash() => SimNative.sim_golden_hash();

        // The reference input script, as InputFrames. The caller filters by Slot (= seat = team).
        public SimInput[] GoldenScript()
        {
            var script = new SimInput[checked((int)SimNative.sim_golden_script_len())];
            uint written = SimNative.sim_golden_script(script, (uint)script.Length);
            if (written != script.Length)
                throw new InvalidOperationException("sim_golden_script wrote " + written + " of " + script.Length + " inputs.");
            return script;
        }

        // Only the first count frames are used. The caller may reuse the same array.
        public void Step(SimInput[] inputs, int count)
        {
            if (count < 0 || count > (inputs == null ? 0 : inputs.Length))
                throw new ArgumentOutOfRangeException(nameof(count));
            Check("sim_step_ffi", SimNative.sim_step_ffi(state, scratch, inputs, (uint)count, events));
            IntPtr start = events.DangerousGetHandle();
            EventCount = Marshal.ReadInt32(start);
            DroppedEvents = unchecked((uint)Marshal.ReadInt32(start, 4));
            GC.KeepAlive(events);
            if (EventCount < 0 || EventCount > eventCapacity)
                throw new InvalidOperationException("Simulator returned an invalid event count.");
            RefreshView();
        }

        public WormView Worm(int slot) => ReadView<WormView>(slot, WormCapacity, HeaderSize, WormSize);

        // An alive projectile can occupy any slot, even when ProjectileCount is one.
        public ProjectileView Projectile(int slot) =>
            ReadView<ProjectileView>(slot, ProjectileCapacity, projectileOffset, ProjectileSize);

        // Girders a team may lay in a match; 0 means unlimited (the table has no girder weapon either).
        public ushort GirderLimit => unchecked((ushort)Marshal.ReadInt16(BufferAddress(view), girderOffset));

        // Girders a team has not laid yet. Unlimited reads as ushort.MaxValue, never 0.
        public ushort GirdersLeft(int team)
        {
            CheckIndex(team, TeamCapacity);
            ushort left = unchecked((ushort)Marshal.ReadInt16(BufferAddress(view), checked(girderOffset + 2 + 2 * team)));
            GC.KeepAlive(view);
            return left;
        }

        // Valid indices refer to the last step. Other event kinds return an empty rectangle.
        public TerrainRect CarvedRect(int eventIndex)
        {
            CheckIndex(eventIndex, EventCount);
            TerrainRect rect;
            IntPtr entry = IntPtr.Add(BufferAddress(events), EventHeaderSize + eventIndex * eventSize);
            int result = SimNative.sim_carved_rect(entry, out rect);
            GC.KeepAlive(events);
            Check("sim_carved_rect", result);
            return rect;
        }

        // Rows are tightly packed, starting at (X0,Y0) in simulation coordinates.
        public int ReadTerrain(TerrainRect rect, byte[] destination)
        {
            if (destination == null)
                throw new ArgumentNullException(nameof(destination));
            if (rect.X1 < rect.X0 || rect.Y1 < rect.Y0 || rect.X1 > MapBounds.X1 || rect.Y1 > MapBounds.Y1)
                throw new ArgumentOutOfRangeException(nameof(rect));
            int length = checked(rect.Width * rect.Height);
            if (destination.Length < length)
                throw new ArgumentException("Terrain buffer is too small.", nameof(destination));
            if (length == 0)
                return 0;

            uint written = SimNative.sim_terrain_blit(state, rect.X0, rect.Y0, rect.X1, rect.Y1,
                destination, (uint)length);
            if (written != length)
                throw new InvalidOperationException("Simulator returned incomplete terrain.");
            return length;
        }

        public void Dispose()
        {
            view?.Dispose();
            events?.Dispose();
            scratch?.Dispose();
            state?.Dispose();
        }

        private void RefreshView()
        {
            Check("sim_render_view", SimNative.sim_render_view(state, view));
            header = Marshal.PtrToStructure<RenderHeader>(view.DangerousGetHandle());
            GC.KeepAlive(view);
        }

        private T ReadView<T>(int slot, int capacity, int offset, int size) where T : struct
        {
            CheckIndex(slot, capacity);
            T value = Marshal.PtrToStructure<T>(IntPtr.Add(BufferAddress(view), offset + slot * size));
            GC.KeepAlive(view);
            return value;
        }

        private static IntPtr BufferAddress(SimBuffer buffer)
        {
            if (buffer.IsClosed)
                throw new ObjectDisposedException(nameof(SimMatch));
            return buffer.DangerousGetHandle();
        }

        private static void CheckIndex(int index, int capacity)
        {
            if (index < 0 || index >= capacity)
                throw new ArgumentOutOfRangeException(nameof(index));
        }

        private static void VerifyVersionAndSpec()
        {
            uint version = SimNative.sim_version();
            if (version != SupportedVersion)
                throw new InvalidOperationException("Unsupported simulator version " + version + ".");
            VerifySize("SimSpec", Marshal.SizeOf<SimSpec>(), SimNative.sim_spec_size());
        }

        private static void VerifySize(string name, int managed, uint native)
        {
            if (managed != native)
                throw new InvalidOperationException(name + " size mismatch (" + managed + " vs " + native + ").");
        }

        private static void Check(string operation, int result)
        {
            if (result != 0)
                throw new InvalidOperationException(operation + " failed (" + result + ").");
        }
    }
}
