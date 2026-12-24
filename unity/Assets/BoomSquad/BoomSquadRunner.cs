using System;
using System.Collections.Generic;
using UnityEngine;

namespace BoomSquad
{
    // Unity 里的一局联机：把 `OnlineSession` 接到主循环上。场景里挂这一个组件就能打（加上可选的
    // `TerrainPainter` / `WormDrawer` 两个画画的组件，把 `Match` 里的东西画出来）。
    //
    //   Start      → session.BeginAsync()：登录、排队、握手、开局、Ready、起收帧线程 —— 在后台线程上，
    //                不挡开始那一帧（排队那一次 HTTP 在撮合到之前不返回；有 bot 补位的房间最多等 `-fill-after`）。
    //   Update     → session.Frame()：排空收到的、step 到许可、把到期的意图发出去 —— **每帧一次，不多不少**；
    //                State 还是 Idle（Begin 没跑完）或 Room 还没准备好时什么都不画。
    //   OnDestroy   → session.Dispose()：掐掉连接、停收帧线程。
    //
    // 填了 `replayFile` 就不联机，只放那一份录像（`ReplayPlayer`，不要服务端、不要 wasm 之外的东西）：每帧按真实
    // 时间喂几个 tick（`replayTicksPerSecond`），地形、虫子、装饰物走和联机时同一个两个画画的组件 —— 联机那一路
    // 喂的是 `session.Match` + `RoomClient.CarvedThisFrame`，这一路喂的是 `player.Match` + `ReplayPlayer.CarvedThisFrame`。
    //
    // 勾了 `hotSeat`（没填录像）也不联机：本地开一局（`SimMatch.LocalSpec`），键盘照 sim-dev 的映射变成帧（`HotSeat`），
    // 每个 tick 读一次、step 一次，不要服务端。对手那一队默认由原生库里的 bot 打（`BotSeat`，`hotSeatOpponentBot`：和
    // bot-match 同一个 bot，轮到它就想一步、把它要的帧喂进去；想的那一步交给线程池 —— `BotSeat.BeginThink` / `Poll`，
// 想的时候 sim 不走、画面照刷，收场一行见 `BotSeat`）。不勾它就没有人按键：
    // `HotSeat.AutoPass` 过了 `hotSeatAutoPassTicks` 个 tick 替它结束回合。画画的两个组件喂的是这一局的 `Match` + 这一步里挖出来的矩形。
    //
    // 这个文件只有 Unity 编辑器编得了（要 UnityEngine），`hosts/matchd` 的 Go 测试只拿一个 UnityEngine 替身
    // 把它编一遍（`TestUnityShellCompiles`）；它能编的依据是用的都是十年没变过的 API（CreatePrimitive /
    // Texture2D.SetPixels32 / OnGUI）。逻辑一行都不在这里 —— 全在 `OnlineSession` 里，那边有三条 Go 测试
    // 对着真的服务端跑。
    public sealed class BoomSquadRunner : MonoBehaviour
    {
        [Header("服务端")]
        [SerializeField] string gate = "http://127.0.0.1:7900";
        [SerializeField] string match = "http://127.0.0.1:7950";
        [Tooltip("apid 的地址：排到之后拿它换名册（对手是谁、戴着什么）。留空就是不问，场景里谁都不戴装饰物。")]
        [SerializeField] string api = "http://127.0.0.1:7960";
        [SerializeField] string playerName = "unity";
        // 手机上没有编辑器改不了上面三个：开局前 `ServerEndpoints.Pick` 决定连哪台机器，三个地址都按它的主机名重新拼（端口固定）。
        // 触屏机器上场景里是 127.0.0.1（手机连不上）就先画一个框问（状态框右边的 server 按钮也打开它），填过的记在 PlayerPrefs 里。
        const string ServerHostPref = "BoomSquad.serverHost";
        bool serverOpen;
        string serverText, serverNote;

        [Header("看录像（填了就不联机）")]
        [Tooltip("一份 .wrpl 录像（服务端 -record-dir 归的、或 GET /v1/replay 拿的）。填了就不登录、不排队，只放它。")]
        [SerializeField] string replayFile = "";
        [Tooltip("版本归档的根目录（一个版本一个子目录 v<N>/sim_ffi.dll，N = 录像头部的 SIM_VERSION）。放录像时按它挑那一版的 DLL；" +
            "编辑器里进程已起来、DLL 已加载，只有录像就是当前这一版才放得了 —— 归档那一支是给打包后的程序和冒烟用的。")]
        [SerializeField] string replayArchive = "";
        [Tooltip("录像所在的房间每秒走多少 tick（roomd 默认 480）。录像里不记这个数，120 Hz 的局改成 120。")]
        [SerializeField] float replayTicksPerSecond = 480f;

        [Header("热座（勾了就不联机）")]
        [Tooltip("本地开一局用键盘打（不要服务端）。填了上面的录像就先放录像。")]
        [SerializeField] bool hotSeat = false;
        [SerializeField] ulong hotSeatSeed = 7;
        [Tooltip("每秒走多少 tick（sim-dev 是 60：一个回合 1800 tick = 30 秒）。")]
        [SerializeField] float hotSeatTicksPerSecond = 60f;
        [Tooltip("轮到对手时过多少 tick 替它结束回合（对手没有人按键）。0 = 不替，等它 30 秒超时。")]
        [SerializeField] int hotSeatAutoPassTicks = 60;
        [Tooltip("轮到对手时由原生库里的 bot 替它打（和 bot-match 同一个 bot；想的那一步在线程上，期间画面照刷）。不勾就是上面那个：过一会儿替它结束回合。")]
        [SerializeField] bool hotSeatOpponentBot = true;
        [Tooltip("两个人共用一个键盘（真正的热座）：轮到对手时同一套按键就是它的。勾了就不起 bot、也不替它结束回合。")]
        [SerializeField] bool hotSeatTwoHumans;

        [Header("商城面板")]
        [Tooltip("按一下开 / 关商城面板（登录 `playerName`，看 `api` 的目录、钱包，买、戴）。")]
        [SerializeField] KeyCode shopKey = KeyCode.Tab;
        [Tooltip("按一下开 / 关个人页（登录 `playerName`，看 `api` 的战绩、最近几局；点一局看它的录像）。")]
        [SerializeField] KeyCode profileKey = KeyCode.P;

        [Header("画画的（可以不挂）")]
        [SerializeField] TerrainPainter terrain;
        [SerializeField] WormDrawer worms;

        public OnlineSession Session { get; private set; }
        // 放录像那一路（`replayFile` 填了才有）；联机那一路它是 null。
        public ReplayPlayer Player { get; private set; }
        // 热座那一路（`hotSeat` 勾了才有）：这一局和读键盘的；另外两路它们是 null。
        public SimMatch Local { get; private set; }
        public HotSeat Seat { get; private set; }
        // 对手那一队的 bot（`hotSeat` 和 `hotSeatOpponentBot` 都勾了才有）；别的时候它是 null。
        public BotSeat Opponent { get; private set; }
        // 热座这一局有几方（`SimSpec.Teams`）：替对手结束回合时要找的是哪一方能输入。
        byte hotSeats;
        // 这一步里挖出来的地形（每帧清一次，交给 `TerrainPainter`）。
        readonly List<TerrainRect> carvedThisFrame = new List<TerrainRect>();
        // 没凑够一个 tick 的零头（按真实时间攒）。
        float carry;
        // 放录像：空格暂停 / 继续；`.` 前进一个 tick、`,` 退一个 tick（`ReplayPlayer.Seek`）；进度条拖到哪（OnGUI 只记下来，
        // `Update` 里去 Seek —— OnGUI 一帧跑好几次，不在那里动 sim）。
        bool replayPaused, replayStep;
        // 热座这一路的地形要整张重画（关掉录像之后一次）。
        bool terrainDirty;
        int replayWant = -1;
        string replayError;
        bool errorLogged;
        // 商城面板（按 `shopKey` 才开；关了就 Dispose）。`shopSeen` 是上一次看过的 `Revision`：变了就往控制台打一行。
        ShopPanel shop;
        int shopSeen = -1;
        // 个人页（按 `profileKey` 才开）。它点开的录像交给 `Player`（放像的那一路），面板自己不管放。
        ProfilePanel page;
        int pageSeen = -1;

        // 此刻在打 / 在放的那一局（放录像、热座、联机三路各有一个）；哪一路都没开就是 null。
        SimMatch Current
        {
            get { return Player != null ? Player.Match : Local != null ? Local : Session != null ? Session.Match : null; }
        }

        // 编辑器里看一眼用的：Phase / tick / 席位 / 收场那一行。
        public string Status
        {
            get
            {
                if (replayError != null)
                    return "Replay  could not open " + replayFile + ": " + replayError;
                if (Player != null)
                {
                    if (!Player.Done)
                        return "Replay  tick " + Player.Tick + " / " + Player.Replay.Ticks + (replayPaused ? "  [paused]  Space play   . +1 tick   , -1 tick   Esc close" : "  Space pause   Esc close");
                    return "Replay  tick " + Player.Replay.Ticks + "  winner " + Player.Winner +
                        (Player.Verified ? "  OK" : "  FAIL (end hash differs from the header)");
                }
                if (Local != null)
                {
                    TurnView t = Local.Turn;
                    return "Hot-seat  tick " + Local.Tick + "  turn " + t.Index + "  worm " + t.Worm + "  aim " + t.Aim +
                        "  power " + t.Power + "  weapon " + t.Weapon + (Local.IsOver ? "  over" : Local.AcceptsInput(0) ? ""
                            : Local.Worm(t.Worm).Team == 0 ? "  (settling)"
                            : "  (opponent's turn" + (Opponent != null ? ", the bot plays it" + (Opponent.Thinking ? " (thinking)" : "") + ")"
                                : hotSeatTwoHumans ? ", player 2 has the keys)"
                                : hotSeatAutoPassTicks > 0 ? ", passed automatically)" : ")")) +
                        "\n←→ walk   ↑↓ aim (Shift ×8)   X/Z power   1–9 weapon   J jump   B backflip   Space fire   Enter end turn";
                }
                if (Session == null)
                    return "no session";
                if (Session.State == OnlineSession.Phase.Idle)
                    return "Idle  signing in / queueing on a background thread…";
                string s = Session.State + "  seat " + Session.Seat + "  tick " + Session.Tick;
                if (Session.State == OnlineSession.Phase.Finished)
                    s += "\n" + Session.Summary + (Session.Passed ? "  OK" : "  FAIL");
                if (Session.State == OnlineSession.Phase.Failed && Session.Error != null)
                    s += "\n" + Session.Error.Message;
                return s;
            }
        }

        void Start()
        {
            // 手机上：打着一局不该灭屏（看对手的回合可能十几秒不碰屏幕）；返回键不退出程序，改成关最上面那一块（`Update` 里的
            // `BackKey`）—— 默认按一下就退，联机打着的一局就没了。
            Screen.sleepTimeout = SleepTimeout.NeverSleep;
            Input.backButtonLeavesApp = false;
            if (replayFile != "")
            {
                // 读不到 / 解析不了：记一次、状态框里留着那一行，场景里什么都不画（不是静默地联机去）。
                try
                {
                    byte[] bytes = System.IO.File.ReadAllBytes(replayFile);
                    // 版本归档：录像头部的 SIM_VERSION 挑 `<replayArchive>/v<N>/`，把目录交给 SimNative。
                    // 编辑器里 DLL 多半已经加载（这一行来晚了，只对打包后的程序真起作用）：录像不是当前这一版时
                    // SelectArchive 会抛，那一行留在状态框里。
                    string dir = Replay.SelectArchive(replayArchive, bytes);
                    if (dir != null)
                    {
                        Environment.SetEnvironmentVariable(SimNative.SimDirVariable, dir);
                        Debug.Log("BoomSquad: sim for this replay is in " + dir);
                    }
                    Player = new ReplayPlayer(bytes);
                    string worn = "";
                    if (Player.Replay.Worn != null)
                        for (int seat = 0; seat < Player.Replay.Worn.Length; seat++)
                            worn += " " + seat + "=" + Hats.Describe(Player.Replay.Worn[seat]);
                    Debug.Log("replay   " + replayFile + " ticks " + Player.Replay.Ticks + " frames " + Player.Replay.Frames +
                        (worn == "" ? "" : "  worn" + worn));
                }
                catch (Exception e)
                {
                    replayError = e.Message;
                    Debug.LogException(e);
                }
                return;
            }
            if (hotSeat)
            {
                StartHotSeat();
                return;
            }
            // 连哪台机器：上次填过的，不然场景里的；触屏机器上场景里是本机就连不上 —— 先问（`DrawServer`）。
            string host = ServerEndpoints.Pick(PlayerPrefs.GetString(ServerHostPref, ""), gate, Input.touchSupported);
            if (host == null)
            {
                serverText = "";
                serverOpen = true;
                Debug.Log("server   asking which machine to connect to (the scene says " + gate + ", which a phone cannot reach)");
                return;
            }
            Connect(host, api != "");
        }

        // 热座（本地一局；`hotSeat` 勾了开局就走这条，server 框里的 offline 按钮也回到这条）。手机上没有编辑器可勾，
        // 所以两种模式都能从 server 框进：热座和联机只能有一路（`Update` 按 Local / Session 的先后走，两路都在就只有热座在动）。
        void StartHotSeat()
        {
            SimSpec spec = SimMatch.LocalSpec(hotSeatSeed);
            Local = new SimMatch(spec, hotSeatSeed);
            Seat = new HotSeat { AutoPassAfter = hotSeatAutoPassTicks };
            if (hotSeatOpponentBot && !hotSeatTwoHumans)
                Opponent = new BotSeat(1);
            hotSeats = spec.Teams;
            terrainDirty = true;
            Debug.Log("hotseat   seed " + hotSeatSeed + " map " + Local.MapBounds.X1 + "x" + Local.MapBounds.Y1 +
                (Opponent != null ? "  opponent=bot" : hotSeatTwoHumans ? "  two-humans" : ""));
        }

        // 放下热座这一局（去联机之前）：这一局和对手的 bot 都放掉，地形整张重画（下一局的图不一样）。
        void LeaveHotSeat()
        {
            if (Opponent != null)
            {
                Opponent.Dispose();
                Opponent = null;
            }
            if (Local != null)
                Local.Dispose();
            Local = null;
            Seat = null;
            terrainDirty = true;
            Debug.Log("hotseat   left (going online)");
        }

        // 放下联机那一路（回热座之前；联机失败之后也从这里走）：会话放掉，地形整张重画。
        void LeaveOnline()
        {
            if (Session != null)
            {
                Session.Dispose();
                Session = null;
                Debug.Log("online   left");
            }
            errorLogged = false;
            terrainDirty = true;
        }

        // 连一台机器上的三个服务（`LISTEN=0.0.0.0 bash scripts/dev-match.sh` 打印的那个地址）；`askApi` 是场景里 `api` 填没填。
        void Connect(string host, bool askApi)
        {
            ServerEndpoints e = new ServerEndpoints(host);
            gate = e.Gate;
            match = e.Match;
            if (askApi)
                api = e.Api;
            Debug.Log("server   gate " + e.Gate + "  match " + e.Match + "  api " + (askApi ? e.Api : "-") + "  name " + playerName);
            Session = new OnlineSession(e.Gate, e.Match, askApi ? e.Api : null, playerName, Debug.Log);
            // 不挡主线程：登录 + 排队在后台线程上（`BeginAsync`），`State` 走到 Running 之前 `Update` 什么都不画。
            // 它只在"已经 Begin 过"时抛，这里是一次性的，所以不用接。
            Session.BeginAsync();
        }

        void Update()
        {
            // 手机上没有键盘：有手指按着就读一次虚拟按键（`ReadTouches`，一帧只能读一次 —— 它记着上一帧的手指）。
            // 放录像时换放录像那张表（`TouchButtons.Replay`：back 那一位在放录像时是"关掉录像"，不是开 / 关个人页）。
            // 表只在没有手指按着时换：换表会把"这根手指按的是哪个键"忘掉，按着 back 的那根手指到了新表里就成了别的键。
            bool replaying = Player != null;
            if (touchReplay != replaying && (touchButtons == null || touchButtons.Held == HotKey.None))
            {
                touchButtons = null;
                touchReplay = replaying;
            }
            Keys touch = Input.touchCount > 0 ? ReadTouches() : default(Keys);
            // 返回键（手机）/ Esc（桌面）：先关最上面那一块；放录像时上面那块是录像本身（下面 `Player` 那一路关它）。
            if (Input.GetKeyDown(KeyCode.Escape))
            {
                string top = BackKey.Close(serverOpen, page != null, shop != null);
                if (top == "server")
                    serverOpen = false;
                else if (top == "profile")
                    ToggleProfile();
                else if (top == "shop")
                    ToggleShop();
                if (top != null)
                {
                    Debug.Log("back     closed " + top);
                    return;
                }
            }
            if (Input.GetKeyDown(shopKey) || (touch.Pressed & HotKey.Shop) != 0)
                ToggleShop();
            if (Input.GetKeyDown(profileKey) || (!replaying && (touch.Pressed & HotKey.Profile) != 0))
                ToggleProfile();
            if (page != null && page.Revision != pageSeen)
            {
                pageSeen = page.Revision;
                Debug.Log("profile  " + PageStatus());
            }
            // 个人页里点开了一局：录像交给放像的那一路（`Player`，和 `replayFile` 填了的是同一条路），之后面板不再管它。
            if (page != null && page.Replay != null)
            {
                if (Player != null)
                    Player.Dispose();
                Player = page.TakeReplay();
                replayPaused = false;
                replayStep = false;
                replayWant = -1;
                carry = 0;
            }
            if (shop != null && shop.Revision != shopSeen)
            {
                shopSeen = shop.Revision;
                Debug.Log("shop     " + ShopStatus());
            }
            if (Player != null)
            {
                // 手机上的 play/pause、+1、-1、back（`TouchButtons.Replay`）；桌面上多一个 Esc 关录像。
                if (Input.GetKeyDown(KeyCode.Escape) || (touch.Pressed & HotKey.Profile) != 0)
                {
                    CloseReplay();
                    return;
                }
                if (Input.GetKeyDown(KeyCode.Space) || (touch.Pressed & HotKey.Space) != 0)
                    replayPaused = !replayPaused;
                // 进度条拖了（OnGUI 记下的）：拖到哪就从头重放到哪；`,` 退一个 tick（倒回去只有从头重放一条路）。两样都是 `Seek`，
                // 它自己把 `CarvedThisFrame` 清空、再记下 0..to 挖过的每一块 —— 这一帧不再按时间走。
                bool scrubbed = replayWant >= 0;
                if (scrubbed)
                {
                    Player.Seek((uint)Math.Max(0, Math.Min(replayWant, (int)Player.Replay.Ticks)));
                    replayWant = -1;
                }
                bool back = (Input.GetKeyDown(KeyCode.Comma) || (touch.Pressed & HotKey.Z) != 0) && Player.Tick > 0;
                if (back)
                    Player.Seek(Player.Tick - 1);
                scrubbed |= back;
                // 按时间走 / 单步之前清一次（`Step` 只往里加）。
                if (!scrubbed)
                    Player.CarvedThisFrame.Clear();
                int steps = 0;
                if (!replayPaused && !scrubbed && !(replayStep || Input.GetKeyDown(KeyCode.Period)))
                {
                    // 一帧喂几步按真实时间攒（480 Hz、60 FPS 是一步 8 个 tick），帧长了零头留到下一帧；放完了就不再动。
                    carry += replayTicksPerSecond * Time.deltaTime;
                    steps = (int)carry;
                    // 卡过一帧之后不追：一帧最多放两秒的 tick，多出来的零头丢掉（不然下一帧更长、越追越卡）。
                    int cap = Math.Max(1, (int)(replayTicksPerSecond * 2f));
                    if (steps > cap)
                    {
                        steps = cap;
                        carry = 0f;
                    }
                    else
                        carry -= steps;
                }
                // 单步：`.` 一个 tick（按钮和键都算）。
                if (!scrubbed && (replayStep || Input.GetKeyDown(KeyCode.Period) || (touch.Pressed & HotKey.X) != 0))
                {
                    replayStep = false;
                    Player.Step();
                }
                bool more = true;
                for (int i = 0; i < steps && more; i++)
                    more = Player.Step();
                if (terrain != null)
                    terrain.Sync(Player.Match, Player.CarvedThisFrame, false);
                if (worms != null)
                {
                    worms.Sync(Player.Match);
                    // 版本 3 的录像带着每个席位开局戴的（下标 = 席位 = 队伍）；老录像这里是 null，谁都不戴。
                    worms.SetWorn(Player.Replay.Worn);
                }
                return;
            }
            if (Local != null)
            {
                // 按真实时间攒 tick（60 Hz、60 FPS 是一步 1 个 tick），零头留到下一帧；卡过一帧之后不追（同放录像）。
                carry += hotSeatTicksPerSecond * Time.deltaTime;
                int steps = (int)carry;
                int cap = Math.Max(1, (int)(hotSeatTicksPerSecond * 2f));
                if (steps > cap)
                {
                    steps = cap;
                    carry = 0f;
                }
                else
                    carry -= steps;
                // 按住的每个 tick 都算；"刚按下"只算这一帧的第一个 tick —— 一次性动作（跳、开火、结束回合）一次按键只发一次。
                HotKey held = ReadKeys(Input.GetKey), pressed = ReadKeys(Input.GetKeyDown);
                // 手机上没有键盘：有手指按着就把虚拟按键的那份并进来（`ReadTouches`，上面已经读过这一帧的手指）。
                // 和键盘是"或"：桌面上有触屏的话两种都能用。商城 / 个人页开着时只留面板那两个键（`TouchButtons.WhilePanel`）；
                // 面板的键不是 sim 的输入，交给 sim 之前摘掉。
                if (Input.touchCount > 0)
                {
                    // server 框开着时虚拟按键一个都不算（框里有地址栏和 connect，按键画在它上面只会抢手指）。
                    Keys fromTouch = serverOpen ? default(Keys) : TouchButtons.WhilePanel(touch, shop != null || page != null);
                    held |= fromTouch.Held & ~TouchButtons.Panels;
                    pressed |= fromTouch.Pressed & ~TouchButtons.Panels;
                }
                carvedThisFrame.Clear();
                // 对手的 bot 在线程上想着（上一帧交出去的）：每帧先收一次；没收回来这一帧 sim 不走（停着的这一局就是它看到的局面），
                // 只刷画面 —— 画面、UI 不卡在它那 0.2–0.3 秒上。
                bool thinking = Opponent != null && Opponent.Thinking;
                for (int i = 0; i < steps && !Local.IsOver; i++)
                {
                    int n;
                    SimInput[] due;
                    if (thinking)
                    {
                        n = Opponent.Poll();
                        if (n < 0)
                            break;
                        due = Opponent.Frames;
                        thinking = false;
                    }
                    else
                    {
                        // 两个人共用键盘（`hotSeatTwoHumans`）：轮到谁，按键就是谁的；一个人时按键永远是席位 0 的。
                        byte onTurn = hotSeatTwoHumans && !Local.AcceptsInput(0) && Local.AcceptsInput(1) ? (byte)1 : (byte)0;
                        n = Seat.Poll(Local, onTurn, new Keys(held, i == 0 ? pressed : HotKey.None));
                        due = Seat.Frames;
                        if (n == 0 && Opponent != null)
                        {
                            // 轮不到本地席位：问对手的 bot。要想的这一步交给线程（`BeginThink` 回 true：这一帧 sim 停在这个 tick，
                            // 帧回来再喂）；不想的 tick（轮不到它、这个回合的最后一步已经发过了、只是到了"松开"帧的 tick）它立刻交回几帧。
                            if (Opponent.BeginThink(Local))
                                break;
                            n = Opponent.Think(Local);
                            if (n > 0)
                                due = Opponent.Frames;
                        }
                    }
                    if (n == 0 && !hotSeatTwoHumans)
                        n = Seat.AutoPass(Local, 0, hotSeats); // 对手不是 bot、也不是第二个人（或者 bot 这一 tick 没有帧）：过一会儿替它结束回合
                    Local.Step(due, n);
                    for (int e = 0; e < Local.EventCount; e++)
                        if (Local.EventKind(e) == Wire.EvTerrainCarved)
                            carvedThisFrame.Add(Local.CarvedRect(e));
                }
                if (terrain != null)
                    terrain.Sync(Local, carvedThisFrame, terrainDirty);
                    terrainDirty = false;
                if (worms != null)
                    worms.Sync(Local);
                return;
            }
            if (Session == null)
                return;
            Session.Frame();
            // Idle：`Begin` 还在后台线程上跑（排队等撮合），`Room` 还没准备好，不画。
            if (Session.State == OnlineSession.Phase.Idle || Session.Match == null)
                return;
            if (terrain != null)
                terrain.Sync(Session);
            if (worms != null)
            {
                worms.Sync(Session);
                // 每队开局戴着的（名册拿不到就是 null）：画画的自己记着，表不变就什么都不做。
                worms.SetWorn(Session.Worn);
            }
            if (Session.State == OnlineSession.Phase.Failed && Session.Error != null && !errorLogged)
            {
                // 每帧都会看到 Failed，只记一次（`Frame` 失败之后什么都不做了，状态停在那）。
                errorLogged = true;
                Debug.LogException(Session.Error);
            }
        }

        // Unity 的按键 → 热座的那几位（映射本身在 `HotSeat`，这里是键名）。
        // 触屏 → 热座按键。`TouchButtons` 只认归一化坐标，这里把 Unity 的 `Input.touches`（像素、原点左下）换过去：
        // x 除以宽、y 用 1 减去"除以高"。抬手（Ended / Canceled）那一帧 Unity 还把它列在里面，照原样递过去。
        TouchButtons touchButtons;
        // `touchButtons` 建的是哪张表：false 打局的（`Phone`），true 放录像的（`Replay`）。
        bool touchReplay;
        readonly TouchPoint[] touchPoints = new TouchPoint[10];

        Keys ReadTouches()
        {
            if (touchButtons == null)
                touchReplay = Player != null;
                touchButtons = new TouchButtons(touchReplay ? TouchButtons.Replay() : TouchButtons.Phone());
            // 像素 → 整块屏幕的归一化坐标（原点左上）→ 安全区坐标（刘海那一圈不算）。
            Rect a = Screen.safeArea;
            SafeArea safe = SafeArea.FromPixels(a.x, a.y, a.width, a.height, Screen.width, Screen.height);
            int n = 0;
            for (int i = 0; i < Input.touchCount && n < touchPoints.Length; i++)
            {
                Touch t = Input.touches[i];
                float sx, sy;
                safe.ToSafe(t.position.x / Screen.width, 1f - t.position.y / Screen.height, out sx, out sy);
                touchPoints[n++] = new TouchPoint(t.fingerId, sx, sy, t.phase == TouchPhase.Ended || t.phase == TouchPhase.Canceled);
            }
            return touchButtons.Poll(touchPoints, n);
        }

        static HotKey ReadKeys(Func<KeyCode, bool> down)
        {
            HotKey k = HotKey.None;
            if (down(KeyCode.LeftArrow)) k |= HotKey.Left;
            if (down(KeyCode.RightArrow)) k |= HotKey.Right;
            if (down(KeyCode.UpArrow)) k |= HotKey.Up;
            if (down(KeyCode.DownArrow)) k |= HotKey.Down;
            if (down(KeyCode.LeftShift) || down(KeyCode.RightShift)) k |= HotKey.Shift;
            if (down(KeyCode.X)) k |= HotKey.X;
            if (down(KeyCode.Z)) k |= HotKey.Z;
            if (down(KeyCode.J)) k |= HotKey.J;
            if (down(KeyCode.B)) k |= HotKey.B;
            if (down(KeyCode.Space)) k |= HotKey.Space;
            if (down(KeyCode.Return)) k |= HotKey.Enter;
            if (down(KeyCode.Alpha1)) k |= HotKey.Key1;
            if (down(KeyCode.Alpha2)) k |= HotKey.Key2;
            if (down(KeyCode.Alpha3)) k |= HotKey.Key3;
            if (down(KeyCode.Alpha4)) k |= HotKey.Key4;
            if (down(KeyCode.Alpha5)) k |= HotKey.Key5;
            if (down(KeyCode.Alpha6)) k |= HotKey.Key6;
            if (down(KeyCode.Alpha7)) k |= HotKey.Key7;
            if (down(KeyCode.Alpha8)) k |= HotKey.Key8;
            if (down(KeyCode.Alpha9)) k |= HotKey.Key9;
            return k;
        }

        // 开 / 关商城面板：开 = 登录 + 钱包 + 目录 + 戴着的一览（都在线程上，`ShopPanel.OpenAsync`）；关 = 等在飞的那一次落地。
        public void ToggleShop()
        {
            if (shop == null)
            {
                shop = new ShopPanel();
                shopSeen = -1;
                shop.OpenAsync(gate, api, playerName);
            }
            else
            {
                shop.Dispose();
                shop = null;
            }
        }

        // 开 / 关个人页：开 = 登录 + 战绩 + 最近几局（`ProfilePanel.OpenAsync`）；关 = 等在飞的那一次落地、放掉手里的录像。
        public void ToggleProfile()
        {
            if (page == null)
            {
                page = new ProfilePanel();
                pageSeen = -1;
                page.OpenAsync(gate, api, playerName);
            }
            else
            {
                page.Dispose();
                page = null;
            }
        }

        // 个人页此刻的一行（控制台用）：战绩、几局、点开的录像、最近一次被拒的话。
        string PageStatus()
        {
            if (page.State == GatePanel.Phase.Failed)
                return "failed " + page.Error;
            if (page.State != GatePanel.Phase.Ready)
                return "loading";
            return "mmr=" + page.Profile.MMR + " games=" + page.Profile.Games + " wins=" + page.Profile.Wins + " matches=" + page.Matches.Length +
                (page.Replay != null ? "  replay " + page.ReplayOf + " ticks=" + page.Replay.Replay.Ticks : "") +
                (page.Error != null ? "  " + page.Error : "");
        }

        // 面板此刻的一行（控制台用）：开到哪一步、几件、多少钱、戴着什么、最近一次被拒的话。
        string ShopStatus()
        {
            if (shop.State == GatePanel.Phase.Failed)
                return "failed " + shop.Error;
            if (shop.State != GatePanel.Phase.Ready)
                return "loading";
            return "items=" + shop.Items.Length + " coins=" + shop.Money.Coins + " gems=" + shop.Money.Gems +
                " worn=" + (shop.Worn.Length == 0 ? "-" : string.Join(",", shop.Worn)) + (shop.Error != null ? "  " + shop.Error : "");
        }

        void OnDestroy()
        {
            if (shop != null)
                shop.Dispose();
            if (page != null)
                page.Dispose();
            if (Session != null)
                Session.Dispose();
            if (Local != null)
                Local.Dispose();
            if (Opponent != null)
                Opponent.Dispose();
            if (Player != null)
                Player.Dispose();
        }

        // 左上角一个框：Idle / Running / Finished / Failed，tick，收场那一行（哈希、赢家、几个回合、几条被拒）。
        // 放录像的时候框下面一条进度条（拖到哪 `Update` 里就 `Seek` 到哪）和一个暂停 / 继续的按钮。
        void OnGUI()
        {
            // 下面这一套是按 1920 × 1080 写死的；手机上等比缩放（`HudScale.Uniform`）。触屏的虚拟按键在 `DrawTouch` 里按屏幕画，不在这里。
            float scale = HudScale.Uniform(Screen.width, Screen.height);
            GUI.matrix = Matrix4x4.TRS(Vector3.zero, Quaternion.identity, new Vector3(scale, scale, 1f));
            GUI.Box(new Rect(10, 10, 1100, 90), Status);
            // 状态框右边：换一台机器（手机上第一次开局、场景里是 127.0.0.1 时那个框自己就开着）。
            float sbx, sby, sbw, sbh;
            HudScale.ServerButton(touchButtons != null, out sbx, out sby, out sbw, out sbh);
            if (GUI.Button(new Rect(sbx, sby, sbw, sbh), "server"))
            {
                serverOpen = !serverOpen;
                serverNote = null;
                serverText = PlayerPrefs.GetString(ServerHostPref, "");
            }
            if (serverOpen)
                DrawServer();
            // 状态框右边：HUD，一队一行（血、活着的虫子、轮到谁）—— 三路（放录像 / 热座 / 联机）都画，哪一局在手上就读哪一局。
            // 有触屏时右边是瞄准 / 力度按键，那一列挪到状态框下面。
            bool touch = touchButtons != null;
            SimMatch now = Current;
            if (now != null)
            {
                string[] lines = Hud.Read(now).Lines();
                float x, y;
                for (int i = 0; i < lines.Length; i++)
                {
                    HudScale.HudLine(touch, i, out x, out y);
                    GUI.Label(new Rect(x, y, 340, 20), lines[i]);
                }
            }
            if (Player != null)
            {
                // 有触屏时进度条挪到右边（左边那一列是 HUD 的行）、加高到手指拖得动的厚度；暂停 / 单步两个按钮不画 ——
                // 右下角那四个键（`TouchButtons.Replay`）就是它们。
                bool finger = touchButtons != null;
                Rect bar = finger ? new Rect(740, 118, 700, 40) : new Rect(20, 96, 700, 16);
                float want = GUI.HorizontalSlider(bar, Player.Tick, 0f, Player.Replay.Ticks);
                if ((uint)want != Player.Tick)
                    replayWant = (int)want;
                if (!finger)
                {
                    if (GUI.Button(new Rect(740, 92, 70, 24), replayPaused ? "play" : "pause"))
                        replayPaused = !replayPaused;
                    if (GUI.Button(new Rect(820, 92, 90, 24), "step"))
                        replayStep = true;
                }
            }
            if (shop != null)
                DrawShop();
            if (page != null)
                DrawProfile();
            // 触屏的虚拟按键：这台机器上有手指碰过屏幕才画（`touchButtons` 第一次 `ReadTouches` 时建），桌面上一成不变。
            if (touchButtons != null)
                DrawTouch();
        }

        // 问服务端地址的框：一栏（电脑的局域网地址，`ServerEndpoints.Normalize` 认得出带不带 http:// 和端口的写法）、
        // connect（还没联机就连过去；已经在打 / 排队了就只记下来，下次启动才连它）、最下面一行是提示或被拒的原因。
        void DrawServer()
        {
            bool finger = Input.touchSupported;
            PanelMetrics pm = PanelMetrics.For(finger);
            float x, y, w, h;
            HudScale.ServerBox(finger, out x, out y, out w, out h);
            GUI.Box(new Rect(x, y, w, h), "game server");
            float row = y + 60f;
            GUI.Label(new Rect(x + 20f, row + 10f, 200f, pm.ButtonH), "this PC's address");
            serverText = GUI.TextField(new Rect(x + 230f, row, 340f, pm.ButtonH), serverText ?? "");
            row += pm.Row;
            bool live = Session != null;
            if (GUI.Button(new Rect(x + 230f, row, pm.ButtonW, pm.ButtonH), live ? "save" : "connect"))
            {
                string host = ServerEndpoints.Normalize(serverText);
                if (host == null)
                    serverNote = "type the PC's address, e.g. 192.168.1.5 (dev-match.sh prints it)";
                else
                {
                    PlayerPrefs.SetString(ServerHostPref, host);
                    serverNote = live ? "saved - restart the game to connect there" : null;
                    if (!live)
                    {
                        // 手机上开局是热座（场景里 hotSeat 勾着）：connect 就放下这一局去联机。
                        if (Local != null)
                            LeaveHotSeat();
                        Connect(host, api != "");
                        serverOpen = false;
                    }
                }
            }
            // offline：不连任何机器，本地和 bot 打一局（联机失败 / 不想联机时的出路；手机上没有别的地方能回热座）。
            if (Local == null && GUI.Button(new Rect(x + 240f + pm.ButtonW, row, pm.ButtonW, pm.ButtonH), "offline vs bot"))
            {
                LeaveOnline();
                StartHotSeat();
                serverOpen = false;
            }
            GUI.Label(new Rect(x + 20f, row + pm.Row, w - 40f, pm.ButtonH), serverNote ?? "on the PC:  LISTEN=0.0.0.0 bash scripts/dev-match.sh");
        }

        // 关掉录像（Esc，或触屏的 back），回到局面：`Player` 放掉、`Update` 下一帧走热座 / 联机那一路。
        // 放完的录像也停在这里，直到有人关它。地形要整张重画一遍：录像里挖过的坑不属于真局面（热座走 `terrainDirty`，
        // 联机走 `RoomClient.TerrainDirty`，都是 `TerrainPainter.Sync` 的"整张脏"那一路）。
        void CloseReplay()
        {
            Player.Dispose();
            Player = null;
            carry = 0f;
            replayPaused = false;
            replayStep = false;
            replayWant = -1;
            terrainDirty = true;
            if (Session != null && Session.Room != null)
                Session.Room.TerrainDirty = true;
        }

        // 照 `TouchButtons.Phone()` 那张表把每个键画成一块半透明的方块加一个字（`TouchButtons.Label`），按着的那个加方括号。
        // 坐标是归一化的（手指落在哪就是哪）；`OnGUI` 开头设的 `GUI.matrix` 会把画出去的坐标乘上 scale，所以经 `HudScale.TouchRect`
        // 先除回去，方块才落在手指那块。字不跟着 matrix 缩（IMGUI 的字体如此），小屏上字比方块大一点，能看。
        void DrawTouch()
        {
            if (serverOpen)
                return;
            TouchButton[] layout = touchButtons.Layout;
            Color fill = GUI.color;
            fill.a = 0.45f;
            GUI.color = fill;
            HotKey held = touchButtons.Held;
            float scale = HudScale.Uniform(Screen.width, Screen.height);
            // 商城 / 个人页开着时只画那两个键（别的键这时候按了也不算，`Update`）；放录像时面板管不着录像的四个键。
            bool panelOpen = Player == null && (shop != null || page != null);
            for (int i = 0; i < layout.Length; i++)
            {
                TouchButton b = layout[i];
                if (panelOpen && (b.Key & TouchButtons.Panels) == 0)
                    continue;
                float x, y, w, h;
                Rect a = Screen.safeArea;
                HudScale.TouchRect(b, Screen.width, Screen.height, scale, SafeArea.FromPixels(a.x, a.y, a.width, a.height, Screen.width, Screen.height), out x, out y, out w, out h);
                var r = new Rect(x, y, w, h);
                string label = TouchButtons.Label(b.Key, Player != null);
                GUI.Box(r, (held & b.Key) != 0 ? "[" + label + "]" : label);
            }
            GUI.color = Color.white;
        }

        // 左边、状态框下面一块：个人页。战绩一行、一局一行（局号、状态、结果、看录像的按钮 —— 联机打着的时候不给点：放像和
        // 打局都占着 `Player` / `Session`，不能同时），被拒的话在最下面一行。点开的录像由 `Update` 交给 `Player`。
        void DrawProfile()
        {
            // 行高、按钮按手指还是鼠标来（`PanelMetrics`）；面板的高跟着行数走。
            PanelMetrics pm = PanelMetrics.For(touchButtons != null);
            int rows = page.Matches == null ? 0 : page.Matches.Length;
            GUI.Box(new Rect(10, 130, 560, pm.BoxHeight(Math.Max(rows, 4))), "profile");
            if (page.State == GatePanel.Phase.Failed)
            {
                GUI.Label(new Rect(20, 160, 540, 60), "failed: " + page.Error);
                return;
            }
            if (page.State != GatePanel.Phase.Ready)
            {
                GUI.Label(new Rect(20, 160, 540, 20), "loading…");
                return;
            }
            GUI.Label(new Rect(20, 156, 540, 20), "mmr " + page.Profile.MMR + "  games " + page.Profile.Games + "  wins " + page.Profile.Wins);
            bool watching = ProfilePanel.WatchBlocked(Session == null ? (OnlineSession.Phase?)null : Session.State);
            float y = 184;
            foreach (MatchRecord m in page.Matches)
            {
                GUI.Label(new Rect(20, y, 400, pm.ButtonH), m.Battle + "  " + m.Status + "  " + m.Result);
                if (watching)
                    GUI.Label(new Rect(470, y, pm.ButtonW, pm.ButtonH), "in a match");
                else if (!page.Busy && GUI.Button(new Rect(470, y, pm.ButtonW, pm.ButtonH), "watch"))
                    page.LoadReplayAsync(m.Battle);
                y += pm.Row;
            }
            if (page.Error != null)
                GUI.Label(new Rect(20, y + 4, 540, 40), page.Error);
        }

        // 右上角一块：商城面板。每帧照属性现画（列表不长）；买 / 戴点一下发一次，在路上时按钮不响应；被拒的话（钱不够、
        // 已经有了）写在最下面一行，面板不关。
        void DrawShop()
        {
            // 行高、按钮按手指还是鼠标来（`PanelMetrics`）；面板的高跟着行数走。
            PanelMetrics pm = PanelMetrics.For(touchButtons != null);
            int rows = shop.Items == null ? 0 : shop.Items.Length;
            GUI.Box(new Rect(1130, 10, 360, pm.BoxHeight(Math.Max(rows, 10))), "shop");
            if (shop.State == GatePanel.Phase.Failed)
            {
                GUI.Label(new Rect(1140, 40, 340, 60), "failed: " + shop.Error);
                return;
            }
            if (shop.State != GatePanel.Phase.Ready)
            {
                GUI.Label(new Rect(1140, 40, 340, 20), "loading…");
                return;
            }
            GUI.Label(new Rect(1140, 36, 340, 20), "coins " + shop.Money.Coins + "  gems " + shop.Money.Gems +
                "  wearing " + (shop.Worn.Length == 0 ? "-" : string.Join(",", shop.Worn)));
            float y = 60;
            foreach (CatalogItem it in shop.Items)
            {
                GUI.Label(new Rect(1140, y, 150, pm.ButtonH), it.Id);
                GUI.Label(new Rect(1290, y, 60, pm.ButtonH), it.Price.ToString());
                // OnGUI 一帧跑好几次：按钮按下的那一下才发，`Busy` 时不发。
                if (it.Owned)
                {
                    if (shop.Busy)
                        GUI.Label(new Rect(1350, y, pm.ButtonW, pm.ButtonH), "owned");
                    else if (GUI.Button(new Rect(1350, y, pm.ButtonW, pm.ButtonH), "wear"))
                        shop.WearAsync(it.Id);
                }
                else if (!shop.Busy && GUI.Button(new Rect(1350, y, pm.ButtonW, pm.ButtonH), "buy"))
                    shop.BuyAsync(it.Id);
                y += pm.Row;
            }
            if (shop.Error != null)
                GUI.Label(new Rect(1140, y + 4, 340, 60), shop.Error);
        }
    }
}
