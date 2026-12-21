using System;
using System.Runtime.InteropServices;

namespace BoomSquad
{
    // `sim_bot_think` 交回来的几个数（原生那边的 `BotDecision`；`Decided` 为 0 时只有 `Frames` / `Decisions` 有意义）。
    [StructLayout(LayoutKind.Sequential)]
    public struct BotDecision
    {
        public uint Frames, Decisions, Nodes, Millis;
        public byte Decided, Prelude, Passed, BudgetExhausted;
    }

    // 本地一局里由 Rust 的 bot 打的席位（`sim_bot_*`：原生库 `sim_ffi` 里的 `bot::seat::Thinker`，和 `bot-match` 同一个 bot，
    // 不是第二份实现）。热座里它替对手那一队：轮到它就想一步 —— 把这一局的 State 拷一份去推演，这一局本身一个字节不动。
    //
    // 调用方**每个 tick** 都调一次 `Think`（轮不到它的时候也调），拿回这一 tick 要喂给 `SimMatch.Step` 的帧（在 `Frames` 里，
    // `Tick` 都等于此刻）：走路那一步的"松开"帧要等它的 tick，`Thinker` 自己记着，到期才交出来。轮不到它 / 这个回合的最后一步
    // （开火、结束回合）已经发过了 / 虫子还在前奏里：返回 0，`Last.Decided` 是 0。
    //
    // 想一步是同步的：默认配置下一次 0.2–0.3 秒（release，本机），期间主循环停着 —— 对手"在想"。放到线程上是以后的事
    // （要给它一份 State 的快照，不是这份活的）。
    public sealed class BotSeat : IDisposable
    {
        // 一次决策最多几帧：绳索的"荡 + 松手"几帧、走路的两帧；给到 32 是留余量，原生那边超了会报 -6 而不是越界。
        public const int MaxFrames = 32;
        public SimInput[] Frames { get; } = new SimInput[MaxFrames];
        public int Count { get; private set; }
        public BotDecision Last { get; private set; }
        public byte Slot { get; }
        // 到现在真的想过几次、一共想了多少毫秒（`Last.Decisions` 是原生的累计数；毫秒这边自己加）。
        public long ThinkMillis { get; private set; }

        IntPtr brain;

        public BotSeat(byte slot)
        {
            brain = SimNative.sim_bot_new(slot);
            if (brain == IntPtr.Zero)
                throw new InvalidOperationException("sim_bot_new refused seat " + slot + ".");
            Slot = slot;
        }

        // 想一步。返回这一 tick 要喂给 sim 的帧数（帧在 `Frames`）；`Last.Decided` 说这一 tick 有没有真的想。
        public int Think(SimMatch match)
        {
            if (brain == IntPtr.Zero)
                throw new ObjectDisposedException(nameof(BotSeat));
            BotDecision d;
            int rc = SimNative.sim_bot_think(brain, match.StateBuffer, Frames, MaxFrames, out d);
            if (rc < 0)
                throw new InvalidOperationException("sim_bot_think failed (" + rc + ").");
            if (d.Frames > MaxFrames)
                throw new InvalidOperationException("sim_bot_think reported " + d.Frames + " frames, more than the " + MaxFrames + " it was given.");
            Last = d;
            Count = checked((int)d.Frames);
            if (d.Decided != 0)
                ThinkMillis += d.Millis;
            return Count;
        }

        public void Dispose()
        {
            if (brain != IntPtr.Zero)
            {
                SimNative.sim_bot_free(brain);
                brain = IntPtr.Zero;
            }
        }
    }
}
