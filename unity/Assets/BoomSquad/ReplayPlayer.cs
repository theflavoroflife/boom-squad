using System;
using System.Collections.Generic;

namespace BoomSquad
{
    // 一份 `.wrpl` 录像：`worms.InputOnlyRecorder` 写的（服务端把每一局都录下来）。头部 `sim_replay_header_size()`
    // 个字节（现在 128），然后每帧 20 字节（`SimInput`，按 tick 非降序），带自定义内容的版本（头部第 4 字节的
    // u16 是 2）末尾再跟一块内容；版本 3 在内容块之后还跟一块"每个席位开局戴着什么"（长度在头部第 96 字节的
    // u16）。下面几个偏移是宿主手抄的，和 `worms/record.go` 的那张表同一份 —— 抄错的症状
    // 是一份能放、哈希却对不上的录像，所以 `Parse` 把长度、帧数、顺序都核对一遍再交给 sim。
    public sealed class Replay
    {
        public const int FormatOffset = 4;         // u16：2 = 末尾带内容，3 = 内容之后还有一块"戴着什么"
        public const int AbiVersionOffset = 8;     // u32：录它时那个 sim 的 SIM_VERSION（版本归档按它挑 DLL，见 SelectArchive）
        public const ushort FormatWithContent = 2;
        public const ushort FormatWithWorn = 3;
        public const int WornLenOffset = 96;       // u16：版本 3 里"戴着什么"那一块的长度
        public const int FrameCountOffset = 12;    // u32
        public const int TickCountOffset = 16;     // u32
        public const int MapSeedOffset = 24;       // u64
        public const int ExpectedHashOffset = 48;  // u64：这一局收场时的 StateHash
        public const int SpecOffset = 56;          // 24 字节的开局契约

        public uint Frames, Ticks;
        public ulong MapSeed, ExpectedHash;
        public SimSpec Spec;
        public byte[] Content;      // null = 这一局用的是 sim 的默认内容
        public string[][] Worn;     // 版本 3：每个席位开局那刻戴着的装饰物 id（没戴的席位是空数组）；null = 版本 1 / 2
        public SimInput[] Inputs;   // 按 tick 非降序

        // 录它时那个 sim 的 `SIM_VERSION`。**不碰 `SimNative`**（不 P/Invoke）：这个数要在 DLL 加载**之前**读到，
        // 否则 `SimNative` 的静态构造已经跑过、搜索路径已经定下了。只看前 12 个字节。
        public static uint PeekAbiVersion(byte[] file)
        {
            if (file == null || file.Length < AbiVersionOffset + 4)
                throw new WireException("the recording is " + (file == null ? 0 : file.Length) + " bytes, the abi_version alone needs " + (AbiVersionOffset + 4));
            if (file[0] != 'W' || file[1] != 'R' || file[2] != 'P' || file[3] != 'L')
                throw new WireException("the recording does not start with WRPL");
            return BitConverter.ToUInt32(file, AbiVersionOffset);
        }

        // 版本归档（OVERVIEW §16.1）在 Unity 这一侧：归档是"一个版本一个目录"，`archiveRoot/v<N>/sim_ffi.dll`，
        // N 就是 `PeekAbiVersion`。挑中之后把那个目录交给 `SimNative`（它读 `BOOM_SQUAD_SIM_DIR` 再
        // `SetDllDirectory`），**必须在第一次碰 `SimNative` 之前调**。没有那个目录、而录像就是当前这一版，
        // 返回 null（用 exe 旁边 / Plugins 里那份）；没有又是别的版本，抛 —— 不拿新版物理跑旧版输入。
        // Unity 编辑器里进程起来时环境变量就定下了，所以编辑器里只能放当前版本（归档那一支是给打包后的
        // 独立程序和冒烟用的）；那里 `archiveRoot` 填空字符串就等于只走退回那一路。
        public static string SelectArchive(string archiveRoot, byte[] file)
        {
            uint abi = PeekAbiVersion(file);
            if (string.IsNullOrEmpty(archiveRoot))
            {
                if (abi != SimMatch.SupportedVersion)
                    throw new WireException("the recording was made by sim " + abi + ", this build is sim " + SimMatch.SupportedVersion + " and no archive is configured");
                return null;
            }
            string dir = System.IO.Path.Combine(archiveRoot, "v" + abi);
            if (System.IO.File.Exists(System.IO.Path.Combine(dir, "sim_ffi.dll")))
                return dir;
            if (abi == SimMatch.SupportedVersion)
                return null;
            throw new WireException("the recording was made by sim " + abi + " and the archive has no " + dir + "; archive that DLL before bumping SIM_VERSION");
        }

        public static Replay Parse(byte[] file)
        {
            int header = checked((int)SimNative.sim_replay_header_size());
            int frameBytes = checked((int)SimNative.sim_input_frame_size());
            if (file == null || file.Length < header)
                throw new WireException("the recording is " + (file == null ? 0 : file.Length) + " bytes, the header alone is " + header);
            var r = new Replay();
            r.Frames = BitConverter.ToUInt32(file, FrameCountOffset);
            r.Ticks = BitConverter.ToUInt32(file, TickCountOffset);
            r.MapSeed = BitConverter.ToUInt64(file, MapSeedOffset);
            r.ExpectedHash = BitConverter.ToUInt64(file, ExpectedHashOffset);
            byte[] spec = new byte[24];
            Buffer.BlockCopy(file, SpecOffset, spec, 0, spec.Length);
            r.Spec = SimMatch.SpecFromBytes(spec);
            int body = file.Length - header;
            ushort format = BitConverter.ToUInt16(file, FormatOffset);
            if (format == FormatWithWorn)
            {
                // 版本 3 的最末尾是"戴着什么"：按头部说的长度切下来，再让块自己证明自己解得开。
                int n = BitConverter.ToUInt16(file, WornLenOffset);
                if (n == 0 || body < n)
                    throw new WireException("the recording is version 3 but its worn block is " + n + " bytes (the file has " + body + " after the header)");
                r.Worn = ParseWornBlock(file, file.Length - n, n);
                body -= n;
            }
            else if (format != 1 && format != FormatWithContent)
            {
                throw new WireException("the recording says format version " + format + ", this client reads 1, 2 and 3");
            }
            if (format != 1)
            {
                int n = checked((int)SimNative.sim_content_size());
                if (body < n)
                    throw new WireException("the recording is " + file.Length + " bytes, too short for its " + n + "-byte content block");
                r.Content = new byte[n];
                // 内容块紧跟在帧后面（版本 3 里"戴着什么"那一块已经从它后面切掉了，所以不能从文件末尾数）。
                Buffer.BlockCopy(file, header + body - n, r.Content, 0, n);
                body -= n;
            }
            if (body % frameBytes != 0)
                throw new WireException("the recording has " + body + " bytes after the header, not a multiple of " + frameBytes);
            int frames = body / frameBytes;
            if (frames != r.Frames)
                throw new WireException("the recording holds " + frames + " frames, its header says " + r.Frames);
            long content = r.Content == null ? 0 : r.Content.Length;
            long worn = r.Worn == null ? 0 : BitConverter.ToUInt16(file, WornLenOffset);
            if ((long)file.Length != (long)SimNative.sim_replay_file_size(r.Frames) + content + worn)
                throw new WireException("the recording is " + file.Length + " bytes, expected " +
                    ((long)SimNative.sim_replay_file_size(r.Frames) + content + worn) + " for " + r.Frames + " frames, content and worn");
            r.Inputs = new SimInput[frames];
            for (int i = 0; i < frames; i++)
                r.Inputs[i] = Wire.DecodeInput(file, header + i * frameBytes);
            // 帧按 tick 非降序（录的时候排过）：乱了这里一个 tick 会喂错帧，放出来就不是那一局了。
            for (int i = 1; i < frames; i++)
                if (r.Inputs[i].Tick < r.Inputs[i - 1].Tick)
                    throw new WireException("frame " + i + " is scheduled for tick " + r.Inputs[i].Tick + ", before frame " + (i - 1));
            return r;
        }

        // 版本 3 末尾那一块（`worms.ParseWornBlock` 同一张判据）：u8 席位数 | 每席 u8 件数 | 每件 u8 长度 + ASCII。
        // 它自描述：读完必须刚好到块尾；席位数、件数、长度、字符任何一样不对都是整份录像拒收。
        static string[][] ParseWornBlock(byte[] file, int at, int n)
        {
            int end = at + n;
            Func<string> bad = () => "the worn block does not parse at byte " + (at - (end - n)) + " of " + n;
            int seats = file[at++];
            if (seats > 8)
                throw new WireException(bad());
            var worn = new string[seats][];
            for (int seat = 0; seat < seats; seat++)
            {
                if (at >= end)
                    throw new WireException(bad());
                int count = file[at++];
                if (count > 8)
                    throw new WireException(bad());
                var ids = new string[count];
                for (int i = 0; i < count; i++)
                {
                    if (at >= end)
                        throw new WireException(bad());
                    int len = file[at++];
                    if (len == 0 || len > 32 || at + len > end)
                        throw new WireException(bad());
                    string id = System.Text.Encoding.ASCII.GetString(file, at, len);
                    foreach (char c in id)
                        if (!(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'))
                            throw new WireException(bad());
                    ids[i] = id;
                    at += len;
                }
                worn[seat] = ids;
            }
            if (at != end)
                throw new WireException(bad());
            return worn;
        }
    }

    // 放录像：一个 tick 一个 tick 地喂给 sim，和 `worms.ReplayOutcome` 同一条路（每一 tick 喂的是盖着这个 tick 的
    // 那一段）。`Step()` 推进一个 tick，渲染层在两步之间读 `Match`（和联机时读 `Room.Match` 一样：地形、虫子、
    // 炮弹）；挖过的那几块地形记在 `CarvedThisFrame`（和 `RoomClient` 同一份形状，画画的那个组件两条路都能喂）。
    // 放完 `Verified` 说终局哈希等不等于头部记的那个 —— 对不上的录像不能当证据看。
    public sealed class ReplayPlayer : IDisposable
    {
        const byte EvGameOver = 9;

        public Replay Replay { get; private set; }
        public SimMatch Match { get; private set; }
        // 放到了第几个 tick（下一个要放的）；放完等于 `Replay.Ticks`。
        public uint Tick { get { return tick; } }
        public bool Done { get; private set; }
        // 赢的队伍（`GameOver` 事件带的）；没走到GameOver 的录像是 -1，和房间当时报的一样。
        public int Winner { get; private set; }
        // 放完之后才有意义：终局哈希等于头部记的那个。
        public bool Verified { get; private set; }
        // 这几步喂进去的 tick 上挖过的每一块地形（`TerrainCarved` 事件，矩形是问 sim 要的 —— `SimMatch.CarvedRect`），
        // 和 `RoomClient.CarvedThisFrame` 同一样东西：`Step` 只往里加、不清，调的人在每帧喂 tick 之前清空
        // （场景里一帧喂好几步，画画的要看到这一帧里的每一块）。`CarvedTotal` 是放到现在一共几块。
        public readonly List<TerrainRect> CarvedThisFrame = new List<TerrainRect>();
        public int CarvedTotal { get; private set; }

        uint tick;
        int next;
        SimInput[] batch = new SimInput[16];

        public ReplayPlayer(byte[] file)
        {
            Replay = Replay.Parse(file);
            Match = new SimMatch(Replay.Spec, Replay.MapSeed, Replay.Content);
            Winner = -1;
        }

        // 推进一个 tick。回 false = 已经放完了（之后再调也是 false）。
        public bool Step()
        {
            if (Done)
                return false;
            int start = next;
            while (next < Replay.Inputs.Length && Replay.Inputs[next].Tick == tick)
                next++;
            int n = next - start;
            if (n > 0)
            {
                // `SimMatch.Step` 只吃数组开头的 count 帧：这一 tick 的那一段拷到 batch 的开头。
                if (batch.Length < n)
                    batch = new SimInput[Math.Max(n, batch.Length * 2)];
                Array.Copy(Replay.Inputs, start, batch, 0, n);
                Match.Step(batch, n);
            }
            else
                Match.Step(batch, 0);
            for (int i = 0; i < Match.EventCount; i++)
            {
                byte kind = Match.EventKind(i);
                if (kind == EvGameOver)
                    Winner = Match.EventParam(i);
                else if (kind == Wire.EvTerrainCarved)
                {
                    CarvedThisFrame.Add(Match.CarvedRect(i));
                    CarvedTotal++;
                }
            }
            tick++;
            if (tick < Replay.Ticks)
                return true;
            Done = true;
            Verified = Match.StateHash() == Replay.ExpectedHash;
            return false;
        }

        // 拖到第 `to` 个 tick（Unity 里的进度条、单步退回去）。录像确定，所以"倒回去"只有一条路：从一份新开的局一路重放到
        // `to`；往前拖也走同一条路（几千 tick 几毫秒，不值得分两条路）。`CarvedThisFrame` 先清空，再记下 0..to 之间挖过的
        // 每一块（调的人要么就这么一块一块画，要么整张重画），`CarvedTotal` 重头数。`to` 大于总 tick 数：什么都不动、回 false。
        // 回 true 之后 `Tick == to`；`to == Ticks` 时 `Done` / `Verified` / `Winner` 和一路放过来的意思一样。
        public bool Seek(uint to)
        {
            if (to > Replay.Ticks)
                return false;
            if (to == tick)
                return true;
            Match.Dispose();
            Match = new SimMatch(Replay.Spec, Replay.MapSeed, Replay.Content);
            tick = 0;
            next = 0;
            Done = false;
            Winner = -1;
            Verified = false;
            CarvedTotal = 0;
            CarvedThisFrame.Clear();
            while (tick < to)
                Step();
            return true;
        }

        public void Dispose()
        {
            if (Match != null)
                Match.Dispose();
        }
    }
}
