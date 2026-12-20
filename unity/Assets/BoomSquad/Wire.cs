using System;
using System.Globalization;
using System.IO;
using System.Net.Sockets;
using System.Text;

namespace BoomSquad
{
    // 线格式的 C# 那一份手抄：core/wire/envelope.go、core/wire/reject.go、worms/msg.go。
    //
    // 这里的每个数值都**永不复用、永不重排**（和 Go 那边同一条规矩）：抄错的症状是
    // 标签错了、哈希散了，不是报错。和 Go 那边的比对靠真跑一局（hosts/matchd 的
    // C# 冒烟），不靠再抄一份尺寸表。
    public enum Channel : byte { Data = 0, Control = 1 }

    public enum MsgType : byte
    {
        Hello = 0x01, Welcome = 0x02, Intent = 0x03, Confirm = 0x04, TurnHash = 0x05,
        HashReport = 0x06, Snapshot = 0x07, Bye = 0x08, Reject = 0x09, Ready = 0x0A, Auth = 0x0B
    }

    // 一条消息被拒绝的原因。Fatal 的那几条是握手级：这条连接从一开始就不该存在。
    public enum RejectReason : byte
    {
        None = 0,
        VersionSkew = 1, BehaviorSkew, BadChannel, BadFlags, BadLength, BadType, BadStamp, NotYourSeat,
        BadIntent, PadNotZero, SeatTaken, NoSuchRoom, NotReady, Flooded,
        NoTicket = 15, BadTicket, TicketExpired, TicketScope
    }

    public struct Frame
    {
        public Channel Channel;
        public MsgType Type;
        public ushort Flags;
        public byte[] Payload;
    }

    // `02 Welcome`：开局契约交给客户端的那一份。客户端不自己拼 Spec / Content —— 收到的字节原样喂给 sim。
    public struct Welcome
    {
        public byte Seat;
        public uint StartTick;
        public ulong MapSeed;
        public byte[] Spec;
        public byte[] Content;
    }

    // 线格式被破坏：长度越界、padding 非零、方向反了。这不是"答不上来"，是"对面不是这个协议"。
    public sealed class WireException : Exception
    {
        public WireException(string message) : base(message) { }
        public WireException(string message, Exception inner) : base(message, inner) { }
    }

    public static class Wire
    {
        public const int LenBytes = 4, EnvelopeBytes = 4, MaxFrameBytes = 1 << 20;

        public const int InputFrameBytes = 20, SpecBytes = 24, ContentBytes = 320;
        public const int HelloBytes = 32, WelcomeBytes = 16 + SpecBytes + ContentBytes;
        public const int ConfirmHeaderBytes = 8, HashHeaderBytes = 16, SnapshotHeaderBytes = 8, ByeBytes = 8;

        // 这个客户端靠这三个事件认回合边界、收场和"地形挖了一块"（sim 的 EventKind：TerrainCarved / TurnEnded / GameOver）。
        public const byte EvTerrainCarved = 4, EvTurnEnded = 8, EvGameOver = 9;

        static readonly string[] MsgNames =
        {
            null, "Hello", "Welcome", "Intent", "Confirm", "TurnHash", "HashReport", "Snapshot",
            "Bye", "Reject", "Ready", "Auth"
        };
        static readonly string[] RejectNames =
        {
            "None", "VersionSkew", "BehaviorSkew", "BadChannel", "BadFlags", "BadLength", "BadType",
            "BadStamp", "NotYourSeat", "BadIntent", "PadNotZero", "SeatTaken", "NoSuchRoom", "NotReady",
            "Flooded", "NoTicket", "BadTicket", "TicketExpired", "TicketScope"
        };

        public static string Name(MsgType t)
        {
            int i = (int)t;
            return i > 0 && i < MsgNames.Length ? MsgNames[i] : "type[0x" + ((byte)t).ToString("x2") + "]";
        }

        public static string Name(RejectReason r)
        {
            int i = (int)r;
            return i < RejectNames.Length ? RejectNames[i] : "reject[" + i + "]";
        }

        public static bool Fatal(RejectReason r)
        {
            switch (r)
            {
                case RejectReason.VersionSkew:
                case RejectReason.BehaviorSkew:
                case RejectReason.SeatTaken:
                case RejectReason.NoSuchRoom:
                case RejectReason.BadChannel:
                case RejectReason.BadFlags:
                case RejectReason.Flooded:
                case RejectReason.NoTicket:
                case RejectReason.BadTicket:
                case RejectReason.TicketExpired:
                case RejectReason.TicketScope:
                    return true;
            }
            return false;
        }

        // ── 小端 ──────────────────────────────────────────────────

        public static void Put16(byte[] b, int o, ushort v)
        {
            b[o] = (byte)v;
            b[o + 1] = (byte)(v >> 8);
        }

        public static void Put32(byte[] b, int o, uint v)
        {
            b[o] = (byte)v;
            b[o + 1] = (byte)(v >> 8);
            b[o + 2] = (byte)(v >> 16);
            b[o + 3] = (byte)(v >> 24);
        }

        public static void Put64(byte[] b, int o, ulong v)
        {
            Put32(b, o, (uint)v);
            Put32(b, o + 4, (uint)(v >> 32));
        }

        public static ushort U16(byte[] b, int o)
        {
            return (ushort)(b[o] | b[o + 1] << 8);
        }

        public static uint U32(byte[] b, int o)
        {
            return (uint)(b[o] | b[o + 1] << 8 | b[o + 2] << 16 | b[o + 3] << 24);
        }

        public static ulong U64(byte[] b, int o)
        {
            return U32(b, o) | (ulong)U32(b, o + 4) << 32;
        }

        public static string Hex(byte[] bytes)
        {
            var sb = new StringBuilder(bytes.Length * 2);
            for (int i = 0; i < bytes.Length; i++)
                sb.Append(bytes[i].ToString("x2"));
            return sb.ToString();
        }

        public static byte[] Unhex(string s)
        {
            if (s.Length % 2 != 0)
                throw new FormatException("an odd-length hex string");
            var bytes = new byte[s.Length / 2];
            for (int i = 0; i < bytes.Length; i++)
                bytes[i] = byte.Parse(s.Substring(2 * i, 2), NumberStyles.HexNumber, CultureInfo.InvariantCulture);
            return bytes;
        }

        // ── 信封 ──────────────────────────────────────────────────

        // 一帧在流上的样子：`[u32 len][u8 channel][u8 type][u16 flags][payload]`，len 含信封、不含自己。
        public static byte[] Encode(Frame f)
        {
            var b = new byte[LenBytes + EnvelopeBytes + f.Payload.Length];
            Put32(b, 0, (uint)(EnvelopeBytes + f.Payload.Length));
            b[4] = (byte)f.Channel;
            b[5] = (byte)f.Type;
            Put16(b, 6, f.Flags);
            Buffer.BlockCopy(f.Payload, 0, b, LenBytes + EnvelopeBytes, f.Payload.Length);
            return b;
        }

        // 解一帧**不含长度前缀**的字节（WebSocket 那边长度由传输层给）。
        public static Frame Decode(byte[] b)
        {
            if (b.Length < EnvelopeBytes)
                throw new WireException(b.Length + " bytes is shorter than the " + EnvelopeBytes + "-byte envelope");
            var f = new Frame();
            f.Channel = (Channel)b[0];
            f.Type = (MsgType)b[1];
            f.Flags = U16(b, 2);
            f.Payload = new byte[b.Length - EnvelopeBytes];
            Buffer.BlockCopy(b, EnvelopeBytes, f.Payload, 0, f.Payload.Length);
            return f;
        }

        public static Frame Data(MsgType type, byte[] payload)
        {
            return new Frame { Channel = Channel.Data, Type = type, Flags = 0, Payload = payload };
        }

        // ── 载荷 ──────────────────────────────────────────────────

        // `01 Hello`：sim_version u32 | _pad u32 | behavior_hash u64 | room u64 | seat u8 | _pad[3] | have_tick u32。
        public static byte[] Hello(uint version, ulong behavior, ulong room, byte seat, uint haveTick)
        {
            var b = new byte[HelloBytes];
            Put32(b, 0, version);
            Put64(b, 8, behavior);
            Put64(b, 16, room);
            b[24] = seat;
            Put32(b, 28, haveTick);
            return b;
        }

        public static bool TryDecodeWelcome(byte[] b, out Welcome w)
        {
            w = new Welcome();
            if (b.Length != WelcomeBytes || b[1] != 0 || b[2] != 0 || b[3] != 0)
                return false;
            w.Seat = b[0];
            w.StartTick = U32(b, 4);
            w.MapSeed = U64(b, 8);
            w.Spec = new byte[SpecBytes];
            w.Content = new byte[ContentBytes];
            Buffer.BlockCopy(b, 16, w.Spec, 0, SpecBytes);
            Buffer.BlockCopy(b, 16 + SpecBytes, w.Content, 0, ContentBytes);
            return true;
        }

        // `04 Confirm`：upto_tick u32 | count u16 | _pad u16 | count 个 InputFrame。
        public static bool TryDecodeConfirm(byte[] b, out uint upto, out byte[] frames)
        {
            upto = 0;
            frames = null;
            if (b.Length < ConfirmHeaderBytes || U16(b, 6) != 0)
                return false;
            int n = U16(b, 4);
            // 长度和 count 必须互相对得上：只信其中一个的那天，一条被截断的消息会变成一次
            // "少了几帧"的不同步，而不是一次解码失败。
            if (b.Length != ConfirmHeaderBytes + n * InputFrameBytes)
                return false;
            upto = U32(b, 0);
            frames = new byte[n * InputFrameBytes];
            Buffer.BlockCopy(b, ConfirmHeaderBytes, frames, 0, frames.Length);
            return true;
        }

        // `05 TurnHash` / `06 HashReport`，两个方向同一个布局：tick u32 | segs u16 | _pad u16 | hash u64 | segs 个 u64。
        public static bool TryDecodeHash(byte[] b, out uint tick, out ulong hash, out ulong[] segs)
        {
            tick = 0;
            hash = 0;
            segs = new ulong[0];
            if (b.Length < HashHeaderBytes || U16(b, 6) != 0)
                return false;
            int n = U16(b, 4);
            if (b.Length != HashHeaderBytes + 8 * n)
                return false;
            tick = U32(b, 0);
            hash = U64(b, 8);
            segs = new ulong[n];
            for (int i = 0; i < n; i++)
                segs[i] = U64(b, HashHeaderBytes + 8 * i);
            return true;
        }

        public static byte[] HashReport(uint tick, ulong hash, ulong[] segs)
        {
            var b = new byte[HashHeaderBytes + 8 * segs.Length];
            Put32(b, 0, tick);
            Put16(b, 4, (ushort)segs.Length);
            Put64(b, 8, hash);
            for (int i = 0; i < segs.Length; i++)
                Put64(b, HashHeaderBytes + 8 * i, segs[i]);
            return b;
        }

        // `07 Snapshot`：tick u32 | len u32 | State 的原始字节。
        public static bool TryDecodeSnapshot(byte[] b, out uint tick, out byte[] state)
        {
            tick = 0;
            state = null;
            if (b.Length < SnapshotHeaderBytes)
                return false;
            int n = checked((int)U32(b, 4));
            if (b.Length != SnapshotHeaderBytes + n)
                return false;
            tick = U32(b, 0);
            state = new byte[n];
            Buffer.BlockCopy(b, SnapshotHeaderBytes, state, 0, n);
            return true;
        }

        // `08 Bye`：reason u8（非零 = 超时）| _pad[3] | winner i32（-1 = 平局）。
        public static bool TryDecodeBye(byte[] b, out bool timeout, out int winner)
        {
            timeout = false;
            winner = 0;
            if (b.Length != ByeBytes || b[1] != 0 || b[2] != 0 || b[3] != 0)
                return false;
            timeout = b[0] != 0;
            winner = unchecked((int)U32(b, 4));
            return true;
        }

        // `09 Reject`：reason u8 | _pad[3]。
        public static RejectReason ParseReject(byte[] b)
        {
            if (b.Length != 4 || (b[1] | b[2] | b[3]) != 0)
                throw new WireException("a Reject is " + b.Length + " bytes with padding " + Wire.Hex(b) + ", want {reason, 0, 0, 0}");
            return (RejectReason)b[0];
        }

        // `03 Intent` 的 20 个字节。`_pad` 必须是零 —— 它进哈希。
        public static byte[] Intent(ref SimInput f)
        {
            var b = new byte[InputFrameBytes];
            Put32(b, 0, f.Tick);
            Put16(b, 4, f.Angle);
            Put16(b, 6, f.Power);
            Put16(b, 8, unchecked((ushort)f.X));
            Put16(b, 10, unchecked((ushort)f.Y));
            Put16(b, 12, f.Weapon);
            b[14] = (byte)f.Kind;
            b[15] = f.Slot;
            return b;
        }

        public static SimInput DecodeInput(byte[] b, int off)
        {
            SimInput f = default(SimInput);
            f.Tick = U32(b, off);
            f.Angle = U16(b, off + 4);
            f.Power = U16(b, off + 6);
            f.X = unchecked((short)U16(b, off + 8));
            f.Y = unchecked((short)U16(b, off + 10));
            f.Weapon = U16(b, off + 12);
            f.Kind = (Intent)b[off + 14];
            f.Slot = b[off + 15];
            return f;
        }
    }

    // 一条连上房间的 TCP 连接：按 `[u32 len]…` 分帧读写。
    //
    // `Send` 带锁：Unity 那边可能从另一条线程发意图，而两条帧交错在流上是一条坏长度。
    // `Recv` 是阻塞的、只该由一条线程调。
    public sealed class WireConn : IDisposable
    {
        readonly TcpClient tcp;
        readonly NetworkStream stream;
        readonly object gate = new object();
        bool dead;

        public WireConn(string addr, TimeSpan timeout)
        {
            int colon = addr.LastIndexOf(':');
            if (colon <= 0 || colon == addr.Length - 1)
                throw new WireException("\"" + addr + "\" is not host:port");
            string host = addr.Substring(0, colon);
            int port = int.Parse(addr.Substring(colon + 1), CultureInfo.InvariantCulture);
            tcp = new TcpClient();
            try
            {
                if (!tcp.ConnectAsync(host, port).Wait(timeout))
                    throw new WireException("cannot dial " + addr + " within " + timeout.TotalSeconds + "s");
                tcp.NoDelay = true;
                stream = tcp.GetStream();
            }
            catch
            {
                tcp.Close();
                throw;
            }
        }

        public void Send(Frame f)
        {
            byte[] b = Wire.Encode(f);
            lock (gate)
            {
                if (dead)
                    throw new WireException("the connection is closed");
                stream.Write(b, 0, b.Length);
                stream.Flush();
            }
        }

        // 读一帧。长度不在 [4, 1 MiB] 里就断开：一条流上的长度字段坏了，之后每一个边界都是猜的。
        public Frame Recv()
        {
            var len = new byte[Wire.LenBytes];
            ReadFull(len, 0, len.Length);
            int n = checked((int)Wire.U32(len, 0));
            if (n < Wire.EnvelopeBytes || n > Wire.MaxFrameBytes)
                throw new WireException("frame length " + n + " is out of range");
            var b = new byte[n];
            ReadFull(b, 0, n);
            return Wire.Decode(b);
        }

        void ReadFull(byte[] b, int off, int count)
        {
            while (count > 0)
            {
                int got = stream.Read(b, off, count);
                if (got <= 0)
                    throw new EndOfStreamException("the server closed the connection");
                off += got;
                count -= got;
            }
        }

        public void Dispose()
        {
            lock (gate)
            {
                dead = true;
            }
            tcp.Close();
        }
    }
}
