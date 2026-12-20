using System;
using System.Collections.Generic;
using System.Threading;

namespace BoomSquad
{
    // 握手级拒绝（版本、席位、房间号、票）：这条连接从一开始就不该存在。对应 roomcli 的退出码 2。
    public sealed class RoomRefusedException : Exception
    {
        public readonly RejectReason Reason;

        public RoomRefusedException(RejectReason reason)
            : base("the server refused the handshake: " + Wire.Name(reason))
        {
            Reason = reason;
        }
    }

    public sealed class Mark
    {
        public ulong Hash;
        public ulong[] Segs;
    }

    // 一个席位的锁步客户端（hosts/roomcli/main.go 的 run 那一段，给 Unity 用）。
    //
    // Connect：Auth（票）+ Hello → Welcome，按服务端给的契约和内容开局。
    // Ready 之后：StartReceiving 起一条后台线程收帧；主线程每帧调一次 Pump —— 排空收到的（Confirm 就把
    // 权威帧按 tick 入日志，step 到 upto）、每个 TurnEnded 自报哈希并和服务端那份比（分段哈希能说出哪一段
    // 不一样）、把到期的意图发出去、Bye 收场。**主线程从不在 Recv 上阻塞**：Unity 的一帧里等不到的东西
    // 就是卡住的渲染。意图由调用方按 tick 交进来（`Pump` 带一个剧本，或者 `SendIntent` 一条），
    // `slot` 永远填 0 —— 席位归属由服务端盖。
    //
    // 掉线之后 `Reconnect(haveTick)`：带着 have_tick 重新握手，服务端回一份它**当前** tick 上的快照加上
    // 之后的全部权威帧，装回去接着打（§7.2 第五层的客户端那一半）。
    public sealed class RoomClient : IDisposable
    {
        // 一条"在 tick X 生效"的意图提前多少 tick 发出去：服务端的调度窗口只许 tick > confirmedUpto，
        // 而那大约是服务端当前 tick + 11。60 tick 在 120 Hz 下是 500 ms 的传输余量。
        public const int LeadTicks = 60;

        readonly ulong room;
        readonly byte seat;
        readonly byte[] ticket;
        readonly Action<string> log;
        string addr;
        WireConn conn;
        // 重连的握手已经过了、快照还没到：这时收到的 Snapshot 是要装的那一份，不是一条意外消息。
        bool resuming;

        // 收帧线程和主线程之间的信箱：线程收一条塞一条，`Pump` 整批取走。`readerError` 是线程死掉的
        // 原因，留给下一次 `Pump` 在主线程上抛 —— 一条后台线程上的异常没人接，而"连接早就断了"
        // 必须变成主线程上的一次响亮失败。
        //
        // 线程记下自己读的是哪条连接：`Reconnect` 换掉 `conn` 之后，旧线程的 Recv 随之抛出的那个异常
        // 不是故障（是我们掐的），不许记进 `readerError`。
        Thread reader;
        readonly object inboxGate = new object();
        readonly Queue<Frame> inbox = new Queue<Frame>();
        Exception readerError;

        public SimMatch Match { get; private set; }
        // 本地 tick：已经 step 了几次。
        public uint Tick { get; private set; }
        // 服务端许可 step 到的 tick（含）。
        public long Upto { get; private set; }
        public bool Over { get; private set; }
        public bool Done { get; private set; }
        public int ByeWinner { get; private set; }
        public bool ByeTimeout { get; private set; }
        public int IntentsSent { get; private set; }
        public int ComparedTurns => compared.Count;
        public int ServerTurns => serverMarks.Count;
        public readonly List<string> Rejects = new List<string>();
        public readonly List<string> Fails = new List<string>();

        // 渲染层要的两样东西。`CarvedThisFrame`：上一次 `Pump` 里 step 过的那些 tick 上挖过的每一块地形
        // （`TerrainCarved` 事件，矩形是问 sim 要的 —— `SimMatch.CarvedRect`），每次 `Pump` 开头清空；
        // 地形不每帧重画，只重画这几块。`TerrainDirty`：地形整体不可信了（装了一份快照），要整张重画 ——
        // 渲染层重画完把它清掉。
        public readonly List<TerrainRect> CarvedThisFrame = new List<TerrainRect>();
        public int CarvedTotal { get; private set; }
        public bool TerrainDirty { get; set; }

        // 权威帧按 tick 分桶。
        readonly Dictionary<uint, List<byte>> frames = new Dictionary<uint, List<byte>>();
        readonly Dictionary<uint, Mark> serverMarks = new Dictionary<uint, Mark>();
        readonly Dictionary<uint, Mark> myMarks = new Dictionary<uint, Mark>();
        readonly HashSet<uint> compared = new HashSet<uint>();
        int sent;

        public RoomClient(ulong room, byte seat, byte[] ticket, Action<string> log)
        {
            this.room = room;
            this.seat = seat;
            this.ticket = ticket;
            this.log = log;
        }

        // 连上去走完一次握手。握手级拒绝抛 RoomRefusedException；线格式坏了抛 WireException。
        public void Connect(string addr)
        {
            Connect(addr, 0);
        }

        // `haveTick > 0` = 这是一次重连：Hello 里带上它，服务端回 Welcome 之后跟一份快照（见 `Reconnect`）。
        void Connect(string addr, uint haveTick)
        {
            this.addr = addr;
            // 重连时服务端可能还没收掉上一条连接（它要先看到 EOF），所以 `SeatTaken` 在这条路径上是
            // **可重试**的，不是失败；等不到才是失败。认票的房间里同一个人的重连会顶掉旧连接，走不到这里。
            for (int attempt = 0; attempt < 20; attempt++)
            {
                if (attempt > 0)
                    Thread.Sleep(150);
                WireConn c;
                try
                {
                    c = new WireConn(addr, TimeSpan.FromSeconds(5));
                }
                catch (WireException)
                {
                    if (attempt == 19)
                        throw;
                    continue;
                }
                bool keep = false;
                try
                {
                    // 票在 Hello 之前，而且**不等回执**：一张坏票换来的那条 Reject 会作为对 Hello 的回答被下面读到。
                    if (ticket != null)
                        c.Send(Wire.Data(MsgType.Auth, ticket));
                    // 版本和行为哈希都问本地那份 sim：它就是这一局要跑的那份代码。
                    c.Send(Wire.Data(MsgType.Hello,
                        Wire.Hello(SimNative.sim_version(), SimNative.sim_golden_hash(), room, seat, haveTick)));
                    Frame f = c.Recv();
                    switch (f.Type)
                    {
                        case MsgType.Welcome:
                            Welcome w;
                            if (!Wire.TryDecodeWelcome(f.Payload, out w))
                                throw new WireException("the Welcome is " + f.Payload.Length + " bytes and does not decode");
                            if (w.Seat != seat)
                                throw new WireException("the server seated us at " + w.Seat + ", we asked for " + seat);
                            if (haveTick == 0)
                                Open(w);
                            else
                                resuming = true;
                            lock (inboxGate)
                                conn = c;
                            keep = true;
                            return;
                        case MsgType.Reject:
                            RejectReason r = Wire.ParseReject(f.Payload);
                            if (r == RejectReason.SeatTaken && haveTick > 0)
                                break;
                            throw new RoomRefusedException(r);
                        default:
                            throw new WireException("the server answered Hello with " + Wire.Name(f.Type));
                    }
                }
                finally
                {
                    if (!keep)
                        c.Dispose();
                }
            }
            throw new WireException("seat " + seat + " was still taken after 20 attempts");
        }

        // 按服务端给的那 24 个字节和 320 个字节建局。客户端不自己拼 spec：差一个字节的症状就是整局不同步。
        void Open(Welcome w)
        {
            Match = new SimMatch(SimMatch.SpecFromBytes(w.Spec), w.MapSeed, w.Content);
            // scratch 刷成垃圾，而服务端那边是零：sim 保证从不读 scratch，所以两边 scratch 不同而哈希
            // 相同是那条保证的一次真实检验。
            Match.FillScratch();
            Tick = w.StartTick;
            Upto = -1;
            if (log != null)
                log("welcome  seat=" + w.Seat + " start_tick=" + w.StartTick + " map=0x" + w.MapSeed.ToString("x"));
        }

        // 开局前先把提前量够不上的那几条发掉，再说"我装完了"。
        //
        // 它们必须在 Ready 之前：服务端一旦开始 step，第一个窗口边界就把许可推到 11，而剧本的第一条
        // 输入在 tick 1 上。
        public void Ready(IList<SimInput> script)
        {
            SendDue(script);
            conn.Send(Wire.Data(MsgType.Ready, new byte[0]));
        }

        // 起收帧线程。之后服务端的消息只从 `Pump` 出来；在这之前收到的 Welcome（重连时还有快照和
        // 紧跟的那条 Confirm）已经在 `Connect` / `PickUpState` 里读掉了。
        public void StartReceiving()
        {
            if (reader != null)
                throw new InvalidOperationException("this client is already receiving.");
            if (conn == null)
                throw new InvalidOperationException("Connect before receiving.");
            // IsBackground：一条卡在 Recv 上的线程不许拦住进程退出。
            reader = new Thread(() => ReadLoop(conn)) { IsBackground = true, Name = "RoomClient reader" };
            reader.Start();
        }

        void ReadLoop(WireConn from)
        {
            try
            {
                while (true)
                {
                    Frame f = from.Recv();
                    lock (inboxGate)
                    {
                        if (from != conn)
                            return;
                        inbox.Enqueue(f);
                    }
                }
            }
            catch (Exception e)
            {
                // 服务端在 Bye 之后关连接是正常的收场；在 Bye 之前关是故障。哪一种由 `Pump` 判 ——
                // 那时它知道 Bye 处理过没有。这条连接已经被 `Reconnect` 换掉的那些不算：那是我们掐的。
                lock (inboxGate)
                    if (from == conn)
                        readerError = e;
            }
        }

        // 每帧一次：排空收帧线程送来的消息、step 到许可、把到期的意图发出去。返回这次处理了几条消息。
        //
        // 先处理信箱里剩下的，再看线程有没有死：服务端可能先发了几条再断，而那几条里的 Bye 就是正常收场。
        // 死在 Bye 之前的话，抛 WireException —— 主线程上一帧还在等的东西永远不会再来了。
        public int Pump(IList<SimInput> script)
        {
            CarvedThisFrame.Clear();
            Frame[] got;
            Exception dead;
            lock (inboxGate)
            {
                got = inbox.ToArray();
                inbox.Clear();
                dead = readerError;
            }
            foreach (Frame f in got)
            {
                if (f.Channel != Channel.Data)
                    throw new WireException("the server used channel " + (int)f.Channel + ", which this client does not speak");
                Handle(f);
            }
            if (!Done && dead != null)
                throw new WireException("the connection died at tick " + Tick + ": " + dead.Message, dead);
            Advance();
            SendDue(script);
            return got.Length;
        }

        // 收一条服务端的消息。只该由客户端发的类型是错的：安静忽略的那天，一个把方向搞反了的服务端
        // 会以为自己在工作。
        public void Handle(Frame f)
        {
            switch (f.Type)
            {
                case MsgType.Confirm:
                {
                    uint upto;
                    byte[] authoritative;
                    if (!Wire.TryDecodeConfirm(f.Payload, out upto, out authoritative))
                        throw new WireException("a Confirm from the server does not decode (" + f.Payload.Length + " bytes)");
                    Absorb(authoritative);
                    if (upto > Upto)
                        Upto = upto;
                    break;
                }

                case MsgType.TurnHash:
                {
                    uint tick;
                    ulong hash;
                    ulong[] segs;
                    if (!Wire.TryDecodeHash(f.Payload, out tick, out hash, out segs))
                        throw new WireException("a TurnHash from the server does not decode (" + f.Payload.Length + " bytes)");
                    var theirs = new Mark { Hash = hash, Segs = segs };
                    serverMarks[tick] = theirs;
                    Mark mine;
                    if (myMarks.TryGetValue(tick, out mine))
                        Compare(tick, mine, theirs);
                    break;
                }

                case MsgType.Snapshot:
                {
                    uint tick;
                    byte[] state;
                    if (!Wire.TryDecodeSnapshot(f.Payload, out tick, out state))
                        throw new WireException("a Snapshot from the server does not decode (" + f.Payload.Length + " bytes)");
                    // 只有重连的握手之后跟着的那一份是要装的；别的时候到的快照不在这一版的词典里，记一行。
                    if (resuming)
                    {
                        Load(tick, state);
                        break;
                    }
                    if (log != null)
                        log("snapshot tick=" + tick + " (" + state.Length + " bytes, not loaded)");
                    break;
                }

                case MsgType.Reject:
                {
                    RejectReason r = Wire.ParseReject(f.Payload);
                    Rejects.Add(Wire.Name(r));
                    if (log != null)
                        log("Reject " + Wire.Name(r));
                    if (Wire.Fatal(r))
                        throw new RoomRefusedException(r);
                    break;
                }

                case MsgType.Bye:
                {
                    bool timeout;
                    int winner;
                    if (!Wire.TryDecodeBye(f.Payload, out timeout, out winner))
                        throw new WireException("a Bye from the server does not decode (" + f.Payload.Length + " bytes)");
                    ByeWinner = winner;
                    ByeTimeout = timeout;
                    Done = true;
                    if (log != null)
                        log("bye      winner=" + winner + " timeout=" + timeout + " at tick " + Tick);
                    break;
                }

                default:
                    throw new WireException("the server sent " + Wire.Name(f.Type) + ", which only a client sends");
            }
        }

        // 把一批权威帧按 tick 装进本地日志。
        //
        // 帧**可以带着超过 upto 的 tick**：upto 是一个许可，帧是一批事实。所以这里按帧自己的 tick 入桶。
        void Absorb(byte[] authoritative)
        {
            for (int off = 0; off + Wire.InputFrameBytes <= authoritative.Length; off += Wire.InputFrameBytes)
            {
                uint t = Wire.U32(authoritative, off);
                if (t < Tick)
                    // 服务端许诺过"tick <= upto 的集合已经终局"，所以一帧落在已经 step 过的 tick 上
                    // 意味着那个许诺被撕毁了。响亮地说。
                    throw new WireException("an authoritative frame is stamped for tick " + t +
                        ", which this client already stepped (it is at " + Tick + ")");
                List<byte> bucket;
                if (!frames.TryGetValue(t, out bucket))
                {
                    bucket = new List<byte>();
                    frames[t] = bucket;
                }
                for (int i = 0; i < Wire.InputFrameBytes; i++)
                    bucket.Add(authoritative[off + i]);
            }
        }

        // 在许可范围内 step 到底 —— 或者到这一局结束为止。
        //
        // 许可可指到这一局结束之后：一局在 tick 上限之前被 GameOver 结束掉的时候，服务端早就许诺到了
        // 更远的地方，之后不会再发一帧权威输入。所以这里靠**自己的**事件流认 GameOver 并停下。
        public void Advance()
        {
            while (Tick <= Upto && !Over)
            {
                uint t = Tick;
                List<byte> bucket;
                frames.TryGetValue(t, out bucket);
                SimInput[] inputs = Decode(bucket);
                Match.Step(inputs, inputs.Length);
                frames.Remove(t);
                Tick = t + 1;
                if (Match.Tick != Tick)
                    throw new WireException("this client stepped " + Tick + " ticks but sim says " + Match.Tick);
                // 自报哈希在刹车**之前**：GameOver 和 TurnEnded 可以落在同一个 tick 上，而少自报一个
                // 边界的后果是收场时"服务端报了 N 个，只比了 N-1 个"。
                for (int i = 0; i < Match.EventCount; i++)
                    if (Match.EventKind(i) == Wire.EvTurnEnded)
                        TurnBoundary(Tick);
                for (int i = 0; i < Match.EventCount; i++)
                    if (Match.EventKind(i) == Wire.EvGameOver)
                        Over = true;
                // 地形：事件是每一步的，一步一刷，所以要在这里就把矩形问出来存好。
                for (int i = 0; i < Match.EventCount; i++)
                    if (Match.EventKind(i) == Wire.EvTerrainCarved)
                    {
                        CarvedThisFrame.Add(Match.CarvedRect(i));
                        CarvedTotal++;
                    }
            }
        }

        // 自报这个 tick 的哈希，并和服务端那份比。
        void TurnBoundary(uint tick)
        {
            var mine = new Mark { Hash = Match.StateHash(), Segs = Match.HashSegments() };
            myMarks[tick] = mine;
            conn.Send(Wire.Data(MsgType.HashReport, Wire.HashReport(tick, mine.Hash, mine.Segs)));
            Mark theirs;
            if (serverMarks.TryGetValue(tick, out theirs))
                Compare(tick, mine, theirs);
        }

        // 比一个回合边界，并在不符时说出**哪一段**不一样（一句"总哈希不等"只能说明散了）。
        void Compare(uint tick, Mark mine, Mark theirs)
        {
            if (!compared.Add(tick))
                return;
            if (mine.Hash == theirs.Hash)
                return;
            Fails.Add("tick " + tick + ": my hash 0x" + mine.Hash.ToString("x16") +
                " != the server's 0x" + theirs.Hash.ToString("x16"));
            if (mine.Segs.Length != theirs.Segs.Length)
            {
                Fails.Add("tick " + tick + ": the server reported " + theirs.Segs.Length +
                    " segments, this client has " + mine.Segs.Length);
                return;
            }
            var bad = new List<string>();
            for (int i = 0; i < mine.Segs.Length; i++)
                if (mine.Segs[i] != theirs.Segs[i])
                    bad.Add("segment " + i + " 0x" + mine.Segs[i].ToString("x16") + " vs 0x" + theirs.Segs[i].ToString("x16"));
            if (bad.Count == 0)
                Fails.Add("tick " + tick + ": the totals differ but every segment matches — SEGMENT_BOUNDS misses bytes");
            else
                Fails.Add("tick " + tick + " diverged segments: " + string.Join("  ", bad.ToArray()));
        }

        // 把剧本里到期的意图（tick <= 当前 tick + LeadTicks）发出去。
        public void SendDue(IList<SimInput> script)
        {
            if (script == null)
                return;
            while (sent < script.Count && script[sent].Tick <= Tick + LeadTicks)
            {
                SimInput f = script[sent];
                sent++;
                // `slot` 填 0：定序和席位归属是服务端的职责，客户端填非零值换来的是 Reject(NotYourSeat)。
                f.Slot = 0;
                SendIntent(ref f);
            }
        }

        public void SendIntent(ref SimInput intent)
        {
            if (conn == null)
                throw new InvalidOperationException("Connect before sending intents.");
            conn.Send(Wire.Data(MsgType.Intent, Wire.Intent(ref intent)));
            IntentsSent++;
        }

        // 掉线之后回来：带着 `haveTick`（本地走到了哪里）重新握手，把服务端的快照装回去，接着打。
        //
        // 服务端在这期间**继续 step**：重连拿到的不是一份暂停的世界，是一份已经往前走了的世界。
        // 剧本和已发到哪一条都留着 —— 重连之后 `Pump` 照旧把到期的意图发出去，而服务端早就把这个席位
        // 记成 ready 了，这里不再发 Ready。
        //
        // 整个过程压在调用它的那一帧里（和 roomcli 的 rejoin 一样是同步的）：握手、快照、紧跟的 Confirm
        // 都在主线程上直接读，读完再起收帧线程。
        public void Reconnect(uint haveTick)
        {
            if (conn == null)
                throw new InvalidOperationException("Connect before reconnecting.");
            if (Done)
                throw new InvalidOperationException("the match is over; there is nothing to reconnect to.");
            WireConn old;
            lock (inboxGate)
            {
                old = conn;
                // 先把 `conn` 摘掉再关：旧收帧线程的 Recv 随之抛出，它看见这条连接已经不是当前的了，安静退出。
                conn = null;
                reader = null;
                readerError = null;
                inbox.Clear();
            }
            if (log != null)
                log("rejoin   dropping the connection at tick " + haveTick);
            old.Dispose();
            Connect(addr, haveTick);
            PickUpState();
            StartReceiving();
        }

        // 读到重连那一刻的 Snapshot + Confirm 为止。
        //
        // 这两条是服务端在 Resume 里一起发的，所以这里刻意**不**回主循环：主循环收到 Confirm 之后会
        // 立刻 step，而那要求状态已经装好了。
        void PickUpState()
        {
            while (resuming || Upto < Tick)
            {
                Frame f = conn.Recv();
                if (f.Channel != Channel.Data)
                    throw new WireException("the server used channel " + (int)f.Channel + ", which this client does not speak");
                Handle(f);
                if (Done)
                    return;
            }
        }

        // 装一份服务端快照。装之前把 scratch 刷成垃圾：一份快照要能在一个**脏实例**上接着跑。
        void Load(uint tick, byte[] state)
        {
            Match.FillScratch();
            Match.LoadState(state);
            if (Match.Tick != tick)
                throw new WireException("the snapshot says tick " + tick + " but the State in it says " + Match.Tick);
            Tick = tick;
            resuming = false;
            Upto = (long)tick - 1;
            frames.Clear();
            // 快照里的地形是服务端那一刻的，和本地手里的可能差着断线那一段挖的坑：整张重画。
            TerrainDirty = true;
            if (log != null)
                log("resume   loaded " + state.Length + " bytes at tick " + tick);
        }

        static SimInput[] Decode(List<byte> bucket)
        {
            if (bucket == null || bucket.Count == 0)
                return new SimInput[0];
            byte[] raw = bucket.ToArray();
            var inputs = new SimInput[raw.Length / Wire.InputFrameBytes];
            for (int i = 0; i < inputs.Length; i++)
                inputs[i] = Wire.DecodeInput(raw, i * Wire.InputFrameBytes);
            return inputs;
        }

        public void Dispose()
        {
            if (conn != null)
                conn.Dispose();
            if (Match != null)
                Match.Dispose();
        }
    }
}
