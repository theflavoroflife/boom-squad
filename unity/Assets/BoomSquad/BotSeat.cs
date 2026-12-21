using System;
using System.Threading.Tasks;

namespace BoomSquad
{
    // 本地一局里由 Rust 的 bot 打的席位（`sim_bot_*`：原生库 `sim_ffi` 里的 `bot::seat::Thinker`，和 `bot-match` 同一个 bot，
    // 不是第二份实现）。热座里它替对手那一队：轮到它就想一步 —— 把这一局的 State 拷一份去推演，这一局本身一个字节不动。
    //
    // 调用方**每个 tick** 都调一次 `Think`（轮不到它的时候也调），拿回这一 tick 要喂给 `SimMatch.Step` 的帧（在 `Frames` 里，
    // `Tick` 都等于此刻）：走路那一步的"松开"帧要等它的 tick，`Thinker` 自己记着，到期才交出来。轮不到它 / 这个回合的最后一步
    // （开火、结束回合）已经发过了 / 虫子还在前奏里：返回 0，`Last.Decided` 是 0。
    //
    // 想一步要 0.2–0.3 秒（默认配置，release，本机）。同步的 `Think` 期间调用方的线程停着；不想停（Unity 的热座：画面、UI
    // 照常刷）就用下面三个：`BeginThink` 问一句这一 tick 要不要想，要就把 `sim_bot_think` 交给线程池、立刻回来；想的时候
    // **sim 不走**（`Thinking` 为 true 的每个 tick 都别 `Step`、别 `Think`、别再 `BeginThink`）—— 停着的这一局就是它看到的局面，
    // 想出来的帧 tick 就是停着的那个 tick，喂进去和同步想的逐字节一样。不用拷快照：原生那边 `think` 开头本来就把 State 拷进
    // 自己的场地，而调用方此刻不写它。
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
        // 交给线程的那一步还没收回来：此刻不能动这一局的 State，也不能调 `Think` / `BeginThink`。
        public bool Thinking { get { return pending != null; } }

        IntPtr brain;
        Task<BotDecision> pending;
        // 线程写它的那一组帧，收回来（`Poll`）时才拷进 `Frames`：`Frames` 只有调用方的线程碰。
        readonly SimInput[] thought = new SimInput[MaxFrames];

        public BotSeat(byte slot)
        {
            brain = SimNative.sim_bot_new(slot);
            if (brain == IntPtr.Zero)
                throw new InvalidOperationException("sim_bot_new refused seat " + slot + ".");
            Slot = slot;
        }

        // 想一步（同步，调用方的线程停到想完）。返回这一 tick 要喂给 sim 的帧数（帧在 `Frames` 里）；`Last.Decided` 说这一 tick 有没有真的想。
        public int Think(SimMatch match)
        {
            if (brain == IntPtr.Zero)
                throw new ObjectDisposedException(nameof(BotSeat));
            if (pending != null)
                throw new InvalidOperationException("BotSeat is still thinking on a worker thread: poll it, do not think again.");
            BotDecision d;
            int rc = SimNative.sim_bot_think(brain, match.StateBuffer, Frames, MaxFrames, out d);
            if (rc < 0)
                throw new InvalidOperationException("sim_bot_think failed (" + rc + ").");
            return Take(d);
        }

        // 这一 tick 要不要想（`sim_bot_wants_think`：轮到它、这个回合的最后一步还没发出去）。要就把这一步交给线程池、`Thinking`
        // 变成 true、回 true —— 调用方这一 tick 别 step sim，之后每个 tick 用 `Poll` 收；不要回 false，调用方照旧调 `Think`
        // 拿到期的帧（那只要几微秒）。
        public bool BeginThink(SimMatch match)
        {
            if (brain == IntPtr.Zero)
                throw new ObjectDisposedException(nameof(BotSeat));
            if (pending != null)
                throw new InvalidOperationException("BotSeat is still thinking on a worker thread: poll it, do not begin again.");
            if (SimNative.sim_bot_wants_think(brain, match.StateBuffer) == 0)
                return false;
            IntPtr b = brain;
            SimBuffer state = match.StateBuffer;
            SimInput[] out_ = thought;
            pending = Task.Run(() =>
            {
                BotDecision d;
                int rc = SimNative.sim_bot_think(b, state, out_, MaxFrames, out d);
                if (rc < 0)
                    throw new InvalidOperationException("sim_bot_think failed (" + rc + ") on a worker thread.");
                if (d.Frames > MaxFrames)
                    throw new InvalidOperationException("sim_bot_think reported " + d.Frames + " frames, more than the " + MaxFrames + " it was given.");
                return d;
            });
            return true;
        }

        // 收交给线程的那一步：想好了把帧拷进 `Frames`、`Thinking` 变回 false、回这一 tick 要喂的帧数（`Last` 是这一步的报告）；
        // 还没好回 -1，调用方这一 tick 别 step sim。没交出去过就调它回 -2。
        public int Poll()
        {
            if (pending == null)
                return -2;
            if (!pending.IsCompleted)
                return -1;
            BotDecision d = pending.GetAwaiter().GetResult();
            pending = null;
            Array.Copy(thought, Frames, (int)d.Frames);
            return Take(d);
        }

        int Take(BotDecision d)
        {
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
                // 还在线程上想着（场景卸载时会有）：等它想完（零点几秒）再放 —— 原生那块场地还在被它用着；想坏了也照放。
                if (pending != null)
                {
                    try { pending.GetAwaiter().GetResult(); }
                    catch (InvalidOperationException) { }
                    pending = null;
                }
                SimNative.sim_bot_free(brain);
                brain = IntPtr.Zero;
            }
        }
    }
}
