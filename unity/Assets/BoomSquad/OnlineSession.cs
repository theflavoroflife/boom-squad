using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Threading;

namespace BoomSquad
{
    // 看门狗：连续 `watchdog` 这么久一条服务端消息都没处理到。和"连接死了"（`WireException`）分开，
    // 因为它是这个客户端自己的断言不成立（roomcli 的退出码 1），不是没跑起来（退出码 2）。
    public sealed class StalledException : Exception
    {
        public StalledException(string message) : base(message) { }
    }

    // 一局联机的全过程，和 Unity 没有关系：登录 → 排队 → 连房间 → 开局 → 每帧一次 `Frame()`。
    //
    // MonoBehaviour 那一层（`BoomSquadRunner`）只做三件事：`Start` 里 `BeginAsync()`，`Update` 里 `Frame()`，
    // `OnDestroy` 里 `Dispose()`。这里的东西全部能脱离 Unity 编、脱离 Unity 跑：`unity/Tests/NetBridgeSmoke.cs`
    // 就是它的一个主循环，`hosts/matchd` 的三条 Go 测试对着真的 gated / matchd / battled 跑那个冒烟。
    //
    // `Begin()` 是同步的，而且会抛：登录和排队各一次 HTTP（排队那一次在撮合到之前不返回 —— 有 bot 补位的
    // 房间最多等 `-fill-after`），握手是本地 TCP 上的一个来回。放在 Unity 主线程上会卡住开始那一帧，所以
    // Unity 那边用的是 `BeginAsync()`：同一件事放到一条后台线程上，`State` 从 Idle 走到 Running（没跑起来
    // 就是 Failed、原因在 `Error` 里）之后 `Frame()` 才开始做事。`Frame()` **不抛**：一帧里的失败（连接死了、
    // 看门狗）记进 `Error`、`State` 变成 Failed，调用方每帧看 `State` 就够了。
    public sealed class OnlineSession : IDisposable
    {
        public enum Phase { Idle, Running, Finished, Failed }

        // `State` 由后台线程（`BeginAsync`）写、主线程读：volatile 保证主线程看到 Running / Failed 的那一刻，
        // `Begin` 写下的其它东西（`Room`、`script`、`Error`）也都看得见。
        volatile Phase state;
        public Phase State { get { return state; } private set { state = value; } }
        public RoomClient Room { get; private set; }
        // 登录成了谁（账号和会话）：打完之后问战绩、拿录像要用这个会话（`GateClient.Profile` 等）。
        public SignIn Who { get; private set; }
        // 自己坐的席位（= 队伍）。
        public byte Seat { get; private set; }
        // 这一局的对局号：拿它向 apid 换名册（`GateClient.Roster`）—— 对手是谁、戴着什么。
        public string Battle { get; private set; }
        // 排到之后、握手之前问到的名册（`Begin`；没给 apid 的地址、老的撮合器不给对局号、或者 apid 没答应时是 null ——
        // 名册拿不到不挡打局）。
        public RosterSeat[] Roster { get; private set; }
        // 名册排成的"一席一段"（`Hats.Table`，下标 = 席位 = 队伍）：场景按它给每队的虫子挑帽子。没拿到名册、或者还没开局
        // （`Match` 是 null）时是 null。
        public string[][] Worn
        {
            get { return Match == null ? null : Hats.Table(Roster, Match.TeamCapacity); }
        }
        // Failed 的原因；Running / Finished 时是 null。
        public Exception Error { get; private set; }
        // 这一局打完了，而且这个客户端自己的每条断言都成立（服务端的 TurnHash 全比过、剧本全发出、没被拒）。
        public bool Passed { get { return State == Phase.Finished && Room.Fails.Count == 0; } }
        public SimMatch Match { get { return Room == null ? null : Room.Match; } }
        public uint Tick { get { return Room == null ? 0 : Room.Tick; } }
        public IList<SimInput> Script { get { return script; } }
        public TimeSpan Elapsed { get { return clock == null ? TimeSpan.Zero : clock.Elapsed; } }

        // 收场那一行，和 roomcli 同一个格式：`seat=0 tick=1000 hash=0x… winner=-1 turns=7 rejects=0`。
        public string Summary
        {
            get
            {
                return "seat=" + Seat + " tick=" + Room.Tick + " hash=0x" + Room.Match.StateHash().ToString("x16") +
                    " winner=" + Room.ByeWinner + " turns=" + Room.ComparedTurns + " rejects=" + Room.Rejects.Count;
            }
        }

        // 剧本怎么挑：输入是开好局的 sim 和席位号，输出是这个席位要打的输入（按 tick 排好）。默认是 golden
        // 剧本里属于自己席位的输入 —— 接真实玩家的时候换成"把玩家的意图按帧交进来"（`RoomClient.SendIntent`）。
        public Func<SimMatch, byte, IList<SimInput>> PickScript { get; set; }

        // 不是 null 的时候，本地 tick 走到这个数的那一帧掐掉连接、带着 have_tick 重新握手（`RoomClient.Reconnect`）。
        public uint? RejoinAt { get; set; }

        readonly string gate, match, api, name;
        readonly Action<string> log;
        readonly TimeSpan watchdog;
        List<SimInput> script;
        Stopwatch clock;
        TimeSpan lastFrame;

        public OnlineSession(string gate, string match, string name, Action<string> log)
            : this(gate, match, name, log, TimeSpan.FromSeconds(10)) { }

        public OnlineSession(string gate, string match, string name, Action<string> log, TimeSpan watchdog)
            : this(gate, match, null, name, log, watchdog) { }

        // 多给 apid 的地址：排到之后拿对局号换名册（`Roster` / `Worn`），场景按它给对手挑帽子。不给就是不问。
        public OnlineSession(string gate, string match, string api, string name, Action<string> log)
            : this(gate, match, api, name, log, TimeSpan.FromSeconds(10)) { }

        public OnlineSession(string gate, string match, string api, string name, Action<string> log, TimeSpan watchdog)
        {
            this.gate = gate;
            this.match = match;
            this.api = api;
            this.name = name;
            this.log = log;
            this.watchdog = watchdog;
        }

        // 登录、排队、握手、开局、说 Ready、起收帧线程。之后每帧调一次 `Frame()`。
        public void Begin()
        {
            if (State != Phase.Idle)
                throw new InvalidOperationException("Begin() once per session; this one is " + State + ".");
            var client = new GateClient(gate, match);
            SignIn who = client.SignIn(name);
            if (log != null) log("signed in as \"" + name + "\": player " + who.Player);
            Who = who;
            QueuedSeat seat = client.Queue(who.Session);
            if (log != null)
                log("queued as player " + who.Player + ": room " + seat.Room + " seat " + seat.Seat + " at " + seat.Addr +
                    (seat.Battle == null ? "" : " battle " + seat.Battle));
            Seat = seat.Seat;
            Battle = seat.Battle;

            // 名册：对手是谁、开局那刻戴着什么。拿不到不挡打局（和 roomcli / sim-dev 一样）—— 场景里那一队就什么都不戴。
            if (api != null && seat.Battle != null)
            {
                var asker = GateClient.ForApi(api);
                try
                {
                    Roster = asker.Roster(who.Session, seat.Battle);
                    if (log != null)
                        foreach (RosterSeat s in Roster)
                            log("roster   seat " + s.Seat + " player " + s.Player + " wears " + Hats.Describe(s.Worn));
                }
                catch (Exception e)
                {
                    if (log != null)
                        log("roster   " + seat.Battle + " unavailable: " + e.Message);
                }
            }

            Room = new RoomClient(seat.Room, seat.Seat, seat.Ticket, log);
            Room.Connect(seat.Addr);

            script = new List<SimInput>((PickScript ?? GoldenInputsForSeat)(Room.Match, seat.Seat));
            if (script.Count == 0)
                throw new WireException("sim_golden_script has no input for seat " + seat.Seat);
            if (log != null) log("script   " + script.Count + " input(s) for seat " + seat.Seat);

            Room.Ready(script);
            Room.StartReceiving();
            clock = Stopwatch.StartNew();
            State = Phase.Running;
        }

        // `Begin` 的不挡主线程版本：同一条路放到一条后台线程上跑。`State` 走到 Running 之后 `Frame()` 才开始
        // 做事；没跑起来（登录被拒、连不上、握手被拒、没有剧本）`State` 走到 Failed，原因在 `Error` 里 ——
        // 和同步的 `Begin` 抛出来的同一个异常，只是不抛到调用方。登录 / 排队那两次 HTTP 自己带超时
        // （`GateClient`，5 分钟），所以这里不用看门狗：排队等 bot 补位本来就可能要好几秒。
        public void BeginAsync()
        {
            if (State != Phase.Idle)
                throw new InvalidOperationException("Begin() once per session; this one is " + State + ".");
            var worker = new Thread(() =>
            {
                try
                {
                    Begin();
                }
                catch (Exception e)
                {
                    Error = e;
                    State = Phase.Failed;
                }
            });
            worker.IsBackground = true;
            worker.Start();
        }

        // 每帧一次：排空收到的、step 到许可、把到期的意图发出去。收场（Bye）之后变成 Finished 并把这个
        // 客户端自己的断言算一遍；连接死了或者看门狗到了变成 Failed。两种都不再碰 `Room`。
        public void Frame()
        {
            if (State != Phase.Running)
                return;
            try
            {
                if (Room.Pump(script) > 0)
                    lastFrame = clock.Elapsed;
                else if (clock.Elapsed - lastFrame > watchdog)
                    throw new StalledException("no server frame for " + (int)watchdog.TotalSeconds + " s at tick " + Room.Tick +
                        " — the connection is dead or the room is stuck");
                if (RejoinAt != null && Room.Tick >= RejoinAt.Value)
                {
                    // 掉线、重连、装快照都压在这一帧里（和 roomcli 的 rejoin 一样是同步的）。
                    Room.Reconnect(Room.Tick);
                    RejoinAt = null;
                    lastFrame = clock.Elapsed;
                }
                if (Room.Done)
                    Finish();
            }
            catch (Exception e)
            {
                Error = e;
                State = Phase.Failed;
            }
        }

        // 收场时这个客户端自己的断言：服务端报过的每一个回合边界都比过、剧本全部发出、一条 Reject 都没收到。
        void Finish()
        {
            if (Room.ComparedTurns != Room.ServerTurns)
                Room.Fails.Add("the server reported " + Room.ServerTurns + " turn boundaries but only " +
                    Room.ComparedTurns + " were compared");
            if (Room.ComparedTurns == 0)
                Room.Fails.Add("not a single turn boundary was compared — a match with no turn change has a perfectly stable hash");
            if (Room.IntentsSent != script.Count)
                Room.Fails.Add("only " + Room.IntentsSent + " of " + script.Count + " script inputs were sent");
            // 一个行为正确的客户端**从来不会**收到 Reject。
            foreach (string r in Room.Rejects)
                Room.Fails.Add("the server rejected a message: " + r);
            State = Phase.Finished;
        }

        // golden 剧本里属于这个席位（slot = 席位 = 队伍）的输入，按 tick 排好。
        public static IList<SimInput> GoldenInputsForSeat(SimMatch match, byte seat)
        {
            var mine = new List<SimInput>();
            foreach (SimInput f in match.GoldenScript())
                if (f.Slot == seat)
                    mine.Add(f);
            mine.Sort((a, b) => a.Tick.CompareTo(b.Tick));
            return mine;
        }

        public void Dispose()
        {
            if (Room != null)
                Room.Dispose();
        }
    }
}
