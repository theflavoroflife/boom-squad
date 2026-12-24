using System;
using System.Collections.Generic;
using System.Threading;
using BoomSquad;

// C# 客户端联机的冒烟：登录、排队、和补位的 bot 在 battled 里把一局打完，每个回合边界自报哈希并和
// 服务端那份比。hosts/matchd 的 `TestCSharpClientPlaysAMatchOnBattled` 用 csc 把它编出来跑。
//
// 它自己只做两件事：解析参数、跑一个主循环。全过程（登录 → 排队 → 握手 → 开局 → 每帧 `Frame` → 收场
// 断言）都在 `OnlineSession` 里，和 Unity 没有关系 —— Unity 那边的 `BoomSquadRunner` 是同一个类的另一个
// 主循环（`Start` / `Update` / `OnDestroy`）。
//
// 退出码同 roomcli：0 全绿；1 这个客户端自己的某条断言不成立；2 没跑起来，或者握手级拒绝。
//
// 用法：NetBridgeSmoke -gate http://127.0.0.1:7900 -match http://127.0.0.1:7950 -name alice [-frame-ms 16] [-rejoin-at T] [-begin async|sync] [-api http://127.0.0.1:7960]
//      NetBridgeSmoke -play-replay recording.wrpl
//      NetBridgeSmoke -hotseat 7 [-autopass 60] [-opponent bot]
//      NetBridgeSmoke -shop 1 -gate http://127.0.0.1:7900 -api http://127.0.0.1:7960 -name shopper   只开商城面板（不排队、不打）
//      NetBridgeSmoke -profile 1 -gate http://127.0.0.1:7900 -api http://127.0.0.1:7960 -name csharp  只开个人页（不排队、不打），点开一局放到底
//      NetBridgeSmoke -hotseat-bot 7 [-threaded 1]   两个席位都由原生库里的 bot 打（BotSeat），打到 GameOver；
//                                                 -threaded 1：想的那几步交给线程（BeginThink / Poll，想时 sim 不走），局要和同步的一模一样
//
// `-api`（apid 的地址）：打完之后像玩家会做的那样问自己的战绩（`GET /v1/matches`、等到这一局 settled 之后再问
// `GET /v1/profile`），再把最近一局的录像拿下来（`GET /v1/replay`），每个答案打一行 `client   …`；第二局要是有，
// 也试着拿一次 —— 没有录像的局 apid 回 404，要打印成"被拒"而不是失败。结算和落盘在收场之后一会儿才到，问到
// settled / 拿到为止（最多 10 秒）。最后看商城（`GET /v1/catalog`，一件一行）并买第一件还没有的（带 `Idempotency-Key`
// 的 `POST /v1/cosmetic/buy`）：钱不够（402）也是"被拒"。再把刚买的那件（没买成就戴目录里第一件已有的）戴上
// （`GET /v1/cosmetic/worn` 看戴着什么、`POST /v1/cosmetic/wear`），打戴着的一览。
//
// `-shop 1`：不排队、不打，只开 Unity 壳里的商城面板（`ShopPanel`，`BoomSquadRunner` 的 OnGUI 画的那个）：打开（登录 + 钱包 +
// 目录 + 戴着的一览）→ 先买目录里最贵、还没有的那件（买不起多半被拒 —— 被拒是面板上的一句话，面板还是开着的）→ 再买最便宜、
// 还没有的那件 → 把它戴上。每一步一行 `client   shop  …`。面板等不到（15 秒）是 `client   FAIL` 退出 1；打不开（apid 不在家、
// 登录不上）是 `client   shop  failed …` 退出 2。
//
// `-profile 1`：只开个人页（`ProfilePanel`）：登录、战绩三行、最近几局（一局一行），先点一局没有录像的（404 —— 面板上的一句话，
// 面板还开着），再点第一局：把录像拿来、一个 tick 一个 tick放到底，`client   profile-page  replay <局号> ticks=… winner=… verified=True carved=…`。
// 等不到（15 秒）是 `client   FAIL` 退出 1；打不开是 `client   profile-page  failed …` 退出 2。
//
// `-frame-ms` 是 Unity 主循环的缩影：每"帧"调一次 `OnlineSession.Frame`（收帧在后台线程上），两帧之间等这么久。
// 默认 16（60 FPS）。超过 10 秒一条服务端消息都没处理到就红 —— 一条死掉的连接不能等到测试超时。
//
// `-rejoin-at T`：本地 tick 走到 T 的那一帧把连接掐掉，带着 have_tick=T 重新握手，把服务端的快照装回去
// 接着打（`RoomClient.Reconnect`）。服务端在这期间继续 step —— 重连拿到的不是一份暂停的世界。
//
// `-begin async`：登录 + 排队放到后台线程上（`OnlineSession.BeginAsync`，Unity 的 `Start` 里用的就是它），
// 主循环从 Idle 开始转；默认 `sync` 是直接调 `Begin`。
internal static class NetBridgeSmoke
{
    static int Main(string[] args)
    {
        string gate = null, match = null, name = null, api = null, playReplay = null, seekCheck = null, hats = null, hotSeat = null, touch = null, autoPass = null, archive = null, hotSeatBot = null, opponent = null, threaded = null, twoHumans = null, shop = null, profile = null;
        int frameMs = 16;
        uint rejoinAt = 0;
        bool asyncBegin = false;
        for (int i = 0; i + 1 < args.Length; i += 2)
        {
            switch (args[i])
            {
                case "-gate": gate = args[i + 1]; break;
                case "-match": match = args[i + 1]; break;
                case "-name": name = args[i + 1]; break;
                case "-api": api = args[i + 1]; break;
                case "-play-replay": playReplay = args[i + 1]; break;
                case "-archive": archive = args[i + 1]; break;
                case "-seek-check": seekCheck = args[i + 1]; break;
                case "-hats": hats = args[i + 1]; break;
                case "-hotseat": hotSeat = args[i + 1]; break;
                case "-touch": touch = args[i + 1]; break;
                case "-autopass": autoPass = args[i + 1]; break;
                case "-hotseat-bot": hotSeatBot = args[i + 1]; break;
                case "-opponent": opponent = args[i + 1]; break;
                case "-two-humans": twoHumans = args[i + 1]; break;
                case "-threaded": threaded = args[i + 1]; break;
                case "-shop": shop = args[i + 1]; break;
                case "-profile": profile = args[i + 1]; break;
                case "-begin":
                    if (args[i + 1] != "async" && args[i + 1] != "sync")
                    {
                        Console.Error.WriteLine("netsmoke: -begin wants async or sync, got \"" + args[i + 1] + "\"");
                        return 2;
                    }
                    asyncBegin = args[i + 1] == "async";
                    break;
                case "-rejoin-at":
                    if (!uint.TryParse(args[i + 1], out rejoinAt))
                    {
                        Console.Error.WriteLine("netsmoke: -rejoin-at wants a tick number, got \"" + args[i + 1] + "\"");
                        return 2;
                    }
                    break;
                case "-frame-ms":
                    if (!int.TryParse(args[i + 1], out frameMs) || frameMs < 0)
                    {
                        Console.Error.WriteLine("netsmoke: -frame-ms wants a number of milliseconds, got \"" + args[i + 1] + "\"");
                        return 2;
                    }
                    break;
                default:
                    Console.Error.WriteLine("netsmoke: unknown flag " + args[i]);
                    return 2;
            }
        }
        if (hats != null)
            return NameHats(hats);
        if (shop != null)
        {
            if (shop != "1")
            {
                Console.Error.WriteLine("netsmoke: -shop wants 1, got \"" + shop + "\"");
                return 2;
            }
            if (gate == null || api == null || name == null)
            {
                Console.Error.WriteLine("netsmoke: -shop 1 wants -gate, -api and -name");
                return 2;
            }
            return ShopRun(gate, api, name);
        }
        if (profile != null)
        {
            if (profile != "1")
            {
                Console.Error.WriteLine("netsmoke: -profile wants 1, got \"" + profile + "\"");
                return 2;
            }
            if (gate == null || api == null || name == null)
            {
                Console.Error.WriteLine("netsmoke: -profile 1 wants -gate, -api and -name");
                return 2;
            }
            return ProfileRun(gate, api, name);
        }
        if (playReplay != null)
        {
            if (seekCheck != null && seekCheck != "0" && seekCheck != "1")
            {
                Console.Error.WriteLine("netsmoke: -seek-check wants 0 or 1, got \"" + seekCheck + "\"");
                return 2;
            }
            // 版本归档：按录像头部的 SIM_VERSION 挑 `<archive>/v<N>/`，把那个目录交给 SimNative。这一行是进程里
            // 第一次碰 SimNative 之前做的（SelectArchive 自己不 P/Invoke），不然搜索路径已经定下了。
            string dir = Replay.SelectArchive(archive, System.IO.File.ReadAllBytes(playReplay));
            if (dir != null)
            {
                Environment.SetEnvironmentVariable(SimNative.SimDirVariable, dir);
                Console.WriteLine("client   replay-archive  " + dir);
            }
            return PlayReplay(playReplay, seekCheck == "1");
        }
        if (hotSeatBot != null)
        {
            ulong seed;
            if (!ulong.TryParse(hotSeatBot, out seed))
            {
                Console.Error.WriteLine("netsmoke: -hotseat-bot wants a seed, got \"" + hotSeatBot + "\"");
                return 2;
            }
            if (threaded != null && threaded != "0" && threaded != "1")
            {
                Console.Error.WriteLine("netsmoke: -threaded wants 0 or 1, got \"" + threaded + "\"");
                return 2;
            }
            return BotSeatRun(seed, threaded == "1");
        }
        if (touch != null)
            return TouchRun();
        if (hotSeat != null)
        {
            ulong seed;
            if (!ulong.TryParse(hotSeat, out seed))
            {
                Console.Error.WriteLine("netsmoke: -hotseat wants a seed, got \"" + hotSeat + "\"");
                return 2;
            }
            int passAfter = 0;
            if (autoPass != null && (!int.TryParse(autoPass, out passAfter) || passAfter < 0))
            {
                Console.Error.WriteLine("netsmoke: -autopass wants a number of ticks, got \"" + autoPass + "\"");
                return 2;
            }
            if (opponent != null && opponent != "bot")
            {
                Console.Error.WriteLine("netsmoke: -opponent knows only \"bot\", got \"" + opponent + "\"");
                return 2;
            }
            if (twoHumans != null && twoHumans != "0" && twoHumans != "1")
            {
                Console.Error.WriteLine("netsmoke: -two-humans wants 0 or 1, got \"" + twoHumans + "\"");
                return 2;
            }
            if (twoHumans == "1" && (opponent != null || passAfter > 0))
            {
                Console.Error.WriteLine("netsmoke: -two-humans 1 means a second player has the keyboard: no -opponent bot, no -autopass");
                return 2;
            }
            return HotSeatRun(seed, passAfter, opponent != null, twoHumans == "1");
        }
        if (gate == null || match == null || name == null)
        {
            Console.Error.WriteLine("usage: NetBridgeSmoke -gate http://host:port -match http://host:port -name NAME [-frame-ms 16] [-rejoin-at T] [-begin async|sync] [-api http://host:port] [-play-replay FILE [-seek-check 1]] [-hats id,id,...] [-hotseat SEED [-autopass TICKS] [-opponent bot | -two-humans 1]] [-hotseat-bot SEED [-threaded 1]] [-seek-check 1] [-shop 1 -gate … -api … -name …] [-profile 1 -gate … -api … -name …]");
            return 2;
        }

        var session = new OnlineSession(gate, match, api, name, Console.Error.WriteLine, TimeSpan.FromSeconds(10));
        session.RejoinAt = rejoinAt > 0 ? rejoinAt : (uint?)null;
        try
        {
            if (asyncBegin)
            {
                // Unity 的 `Start` 里不挡主线程：登录 + 排队在后台线程上跑，主循环从 Idle 开始转。
                session.BeginAsync();
                Console.WriteLine("begin    async");
                var wait = System.Diagnostics.Stopwatch.StartNew();
                while (session.State == OnlineSession.Phase.Idle)
                {
                    // 排队那一次 HTTP 在撮合到之前不返回；一分钟还没坐下就是不正常（登录 / 排队自己的超时是 5 分钟）。
                    if (wait.ElapsedMilliseconds > 60000)
                    {
                        Console.WriteLine("client   FAIL  Begin did not finish within 60 s (State is still Idle)");
                        return 1;
                    }
                    Thread.Sleep(frameMs);
                }
            }
            else
            {
                try
                {
                    session.Begin();
                }
                catch (Exception e)
                {
                    return StartupFailure(e);
                }
            }

            // Unity 主循环的缩影：每帧 `Frame` 一次（排空收到的、step 到许可、把到期的意图发出去）。
            while (session.State == OnlineSession.Phase.Running)
            {
                session.Frame();
                Thread.Sleep(frameMs);
            }
            if (session.State == OnlineSession.Phase.Failed)
            {
                if (session.Error is StalledException)
                {
                    Console.WriteLine("client   FAIL  " + session.Error.Message);
                    return 1;
                }
                return StartupFailure(session.Error);
            }

            Console.WriteLine("client   " + session.Summary);
            // 地形：这一局挖了几块（TerrainCarved 事件，渲染层靠它知道要重画哪一块），以及地形是不是"整体脏了"
            // （重连装快照之后 —— 那时的地形和本地手里的可能不一样，要整张重画）。
            Console.WriteLine("client   carved {0} dirty={1}", session.Room.CarvedTotal, session.Room.TerrainDirty);
            if (session.Room.Fails.Count > 0)
            {
                foreach (string f in session.Room.Fails)
                    Console.WriteLine("client   FAIL  " + f);
                return 1;
            }
            Console.WriteLine("client   seat {0}  {1} turns  OK  ({2:F1}s)", session.Seat, session.Room.ComparedTurns,
                session.Elapsed.TotalSeconds);
            // 会话自己拿到的名册（`Begin` 排到之后、握手之前问的，有 `-api` 才问）→ 一席一段：场景按它给每队的球加帽子。
            if (session.Worn != null)
            {
                string[] parts = new string[session.Worn.Length];
                for (int seat = 0; seat < session.Worn.Length; seat++)
                    parts[seat] = seat + "=" + Hats.Describe(session.Worn[seat]);
                Console.WriteLine("client   session worn {0}", string.Join(" ", parts));
            }
            if (api != null)
                return AskApid(api, session);
            return 0;
        }
        finally
        {
            session.Dispose();
        }
    }

    // `-shop 1`：只开商城面板（`ShopPanel`）。每一步等 `Busy` 落地（最多 15 秒）；打开之后 `State` 还是 Failed 是退出 2。
    static int ShopRun(string gate, string api, string name)
    {
        using (var shop = new ShopPanel())
        {
            shop.OpenAsync(gate, api, name);
            if (!WaitPanel(shop))
            {
                Console.WriteLine("client   FAIL  the shop did not open within 15 s");
                return 1;
            }
            if (shop.State == GatePanel.Phase.Failed)
            {
                Console.WriteLine("client   shop  failed " + shop.Error);
                return 2;
            }
            Console.WriteLine("client   shop  open items={0} coins={1} gems={2} worn={3}", shop.Items.Length, shop.Money.Coins, shop.Money.Gems,
                shop.Worn.Length == 0 ? "-" : string.Join(",", shop.Worn));
            // 目录里还没有的那几件中最便宜 / 最贵的（`CatalogItem` 是结构，这里用可空的）。
            CatalogItem? cheapest = null, priciest = null;
            foreach (CatalogItem it in shop.Items)
            {
                Console.WriteLine("client   shop  catalog   {0} {1} {2}", it.Id, it.Price, it.Owned ? "owned" : "-");
                if (!it.Owned)
                {
                    if (cheapest == null || it.Price < cheapest.Value.Price)
                        cheapest = it;
                    if (priciest == null || it.Price > priciest.Value.Price)
                        priciest = it;
                }
            }
            // 最贵的那件：买不起就被拒（402）—— 面板上留一句话，面板还是 Ready。
            if (priciest != null && priciest.Value.Id != cheapest.Value.Id)
            {
                shop.BuyAsync(priciest.Value.Id);
                if (!WaitPanel(shop))
                {
                    Console.WriteLine("client   FAIL  buying {0} did not land within 15 s", priciest.Value.Id);
                    return 1;
                }
                Console.WriteLine("client   shop  buy {0} {1}", priciest.Value.Id,
                    shop.Error != null ? "refused: " + shop.Error : "coins=" + shop.Money.Coins + " gems=" + shop.Money.Gems);
                if (shop.State != GatePanel.Phase.Ready)
                {
                    Console.WriteLine("client   FAIL  a refused purchase must not close the panel (State=" + shop.State + ")");
                    return 1;
                }
            }
            // 最便宜的那件：买成之后目录重新拿过（那件 owned）。
            if (cheapest == null)
            {
                Console.WriteLine("client   FAIL  the catalog has nothing left to buy; the smoke wants one affordable item");
                return 1;
            }
            shop.BuyAsync(cheapest.Value.Id);
            if (!WaitPanel(shop))
            {
                Console.WriteLine("client   FAIL  buying {0} did not land within 15 s", cheapest.Value.Id);
                return 1;
            }
            bool ownedNow = false;
            foreach (CatalogItem it in shop.Items)
                ownedNow |= it.Id == cheapest.Value.Id && it.Owned;
            if (shop.Error != null || !ownedNow)
            {
                Console.WriteLine("client   FAIL  buying {0}: error=\"{1}\" owned={2}", cheapest.Value.Id, shop.Error, ownedNow);
                return 1;
            }
            Console.WriteLine("client   shop  buy {0} coins={1} gems={2} owned={3}", cheapest.Value.Id, shop.Money.Coins, shop.Money.Gems, ownedNow);
            // 戴上刚买的。
            shop.WearAsync(cheapest.Value.Id);
            if (!WaitPanel(shop))
            {
                Console.WriteLine("client   FAIL  wearing {0} did not land within 15 s", cheapest.Value.Id);
                return 1;
            }
            if (shop.Error != null)
            {
                Console.WriteLine("client   FAIL  wearing {0}: \"{1}\"", cheapest.Value.Id, shop.Error);
                return 1;
            }
            Console.WriteLine("client   shop  wear {0} worn={1}", cheapest.Value.Id, string.Join(" ", shop.Worn));
            return 0;
        }
    }

    // `-profile 1`：只开个人页（`ProfilePanel`）。
    static int ProfileRun(string gate, string api, string name)
    {
        // "联机打着的时候不给点"（`ProfilePanel.WatchBlocked`）：只有 Running 挡，其余都给点；hosts/matchd 的 `TestCSharpClientPlaysARecordedReplay` 核。
        Console.WriteLine("client   profile-page  watch none={0} idle={1} running={2} finished={3} failed={4}",
            ProfilePanel.DescribeWatch(null), ProfilePanel.DescribeWatch(OnlineSession.Phase.Idle), ProfilePanel.DescribeWatch(OnlineSession.Phase.Running),
            ProfilePanel.DescribeWatch(OnlineSession.Phase.Finished), ProfilePanel.DescribeWatch(OnlineSession.Phase.Failed));
        using (var page = new ProfilePanel())
        {
            page.OpenAsync(gate, api, name);
            if (!WaitPanel(page))
            {
                Console.WriteLine("client   FAIL  the profile page did not open within 15 s");
                return 1;
            }
            if (page.State == GatePanel.Phase.Failed)
            {
                Console.WriteLine("client   profile-page  failed " + page.Error);
                return 2;
            }
            Console.WriteLine("client   profile-page  open mmr={0} games={1} wins={2}", page.Profile.MMR, page.Profile.Games, page.Profile.Wins);
            foreach (MatchRecord m in page.Matches)
                Console.WriteLine("client   profile-page    battle {0} {1} {2}", m.Battle, m.Status, m.Result);
            // 没有录像的一局：404 留在面板上，面板还是 Ready、手里没有录像。
            page.LoadReplayAsync("no-such-battle");
            if (!WaitPanel(page))
            {
                Console.WriteLine("client   FAIL  asking for a replay that does not exist did not land within 15 s");
                return 1;
            }
            Console.WriteLine("client   profile-page  replay no-such-battle {0}", page.Error != null ? "refused: " + page.Error : "loaded?!");
            if (page.Error == null || page.Replay != null || page.State != GatePanel.Phase.Ready)
            {
                Console.WriteLine("client   FAIL  a missing replay must stay on the page as a refusal (State=" + page.State + ")");
                return 1;
            }
            // 第一局：拿来、放到底。
            if (page.Matches.Length == 0)
            {
                Console.WriteLine("client   FAIL  the profile page lists no match; the smoke wants one to watch");
                return 1;
            }
            string battle = page.Matches[0].Battle;
            page.LoadReplayAsync(battle);
            if (!WaitPanel(page))
            {
                Console.WriteLine("client   FAIL  loading the replay of {0} did not land within 15 s", battle);
                return 1;
            }
            if (page.Error != null || page.Replay == null)
            {
                Console.WriteLine("client   FAIL  loading the replay of {0}: \"{1}\"", battle, page.Error);
                return 1;
            }
            ReplayPlayer player = page.Replay;
            if (player.Tick != 0)
            {
                Console.WriteLine("client   FAIL  a freshly loaded replay must start at tick 0, not {0}", player.Tick);
                return 1;
            }
            while (player.Step())
            {
            }
            Console.WriteLine("client   profile-page  replay {0} ticks={1} winner={2} verified={3} carved={4}", battle, player.Tick, player.Winner,
                player.Verified, player.CarvedTotal);
            if (!player.Done || !player.Verified)
            {
                Console.WriteLine("client   FAIL  the replay of {0} did not verify (Done={1} Verified={2})", battle, player.Done, player.Verified);
                return 1;
            }
            return 0;
        }
    }

    // 等面板上在飞的那一次落地（主线程每一毫秒看一眼 `Busy`）。
    static bool WaitPanel(GatePanel panel)
    {
        for (var wait = System.Diagnostics.Stopwatch.StartNew(); panel.Busy; Thread.Sleep(1))
        {
            if (wait.ElapsedMilliseconds > 15000)
                return false;
        }
        return true;
    }

    // 打完之后问 apid：战绩三行、最近的局、最近一局的录像。每个答案一行；答案解析不了（WireException）是失败（1），
    // 被拒（GateRefusedException）是"没跑起来"那类（2）—— 和 `StartupFailure` 同一个约定。
    static int AskApid(string api, OnlineSession session)
    {
        var client = GateClient.ForApi(api);
        try
        {
            // 结算在收场之后一会儿才到：问到第一局不再是 running 为止（最多 10 秒）。战绩（局数、胜场）要等在
            // 这之后问 —— 它数的是结算过的局，先问会少数刚打的这一局。
            MatchRecord[] ms = null;
            for (var wait = System.Diagnostics.Stopwatch.StartNew(); ; Thread.Sleep(200))
            {
                ms = client.Matches(session.Who.Session, 5);
                if ((ms.Length > 0 && ms[0].Status != "running") || wait.ElapsedMilliseconds > 10000)
                    break;
            }
            if (ms.Length == 0)
            {
                Console.WriteLine("client   FAIL  no matches although this client just finished one");
                return 1;
            }
            Console.WriteLine("client   matches {0} first={1} {2} {3}", ms.Length, ms[0].Battle, ms[0].Status, ms[0].Result);
            Profile p = client.Profile(session.Who.Session);
            Console.WriteLine("client   profile mmr={0} games={1} wins={2}", p.MMR, p.Games, p.Wins);
            if (ms[0].Players.Length <= session.Seat || ms[0].Players[session.Seat] != session.Who.Player)
            {
                Console.WriteLine("client   FAIL  the first match lists players {0} on seat {1}, but this client is player {2}",
                    string.Join(",", ms[0].Players), session.Seat, session.Who.Player);
                return 1;
            }
            byte[] replay = WaitReplay(client, session, ms[0].Battle);
            Console.WriteLine("client   replay {0} {1} bytes", ms[0].Battle, replay.Length);
            // 第二局（有的话）也拿一次：没有录像的局 apid 回 404，要说成"被拒"。
            if (ms.Length > 1)
            {
                try
                {
                    byte[] more = client.FetchReplay(session.Who.Session, ms[1].Battle);
                    Console.WriteLine("client   replay {0} {1} bytes", ms[1].Battle, more.Length);
                }
                catch (GateRefusedException e)
                {
                    Console.WriteLine("client   replay {0} refused: {1}", ms[1].Battle, e.Message);
                }
            }
            // 商城：目录一件一行，然后买第一件还没有的。新账号的钱往往不够 —— 被拒（402）是"被拒"，不是失败。
            CatalogItem[] items = client.Catalog(session.Who.Session);
            Console.WriteLine("client   catalog {0} items", items.Length);
            CatalogItem first = new CatalogItem();
            bool haveFirst = false;
            string owned = null;
            foreach (CatalogItem it in items)
            {
                Console.WriteLine("client   catalog   {0} {1} {2}", it.Id, it.Price, it.Owned ? "owned" : "-");
                if (!it.Owned && !haveFirst)
                {
                    first = it;
                    haveFirst = true;
                }
                if (it.Owned && owned == null)
                    owned = it.Id;
            }
            string bought = null;
            if (!haveFirst)
            {
                Console.WriteLine("client   bought nothing: everything is owned");
            }
            else
            {
                try
                {
                    Wallet w = client.Buy(session.Who.Session, first.Id, "smoke-" + session.Who.Player + "-" + DateTime.UtcNow.Ticks);
                    Console.WriteLine("client   bought {0} coins={1} gems={2}", first.Id, w.Coins, w.Gems);
                    bought = first.Id;
                }
                catch (GateRefusedException e)
                {
                    Console.WriteLine("client   bought {0} refused: {1}", first.Id, e.Message);
                }
            }
            // 戴上：先看戴着什么，再把刚买的那件（没买成就戴目录里第一件已有的）戴上。没买成也没有已有的就没什么可戴。
            string[] worn = client.Worn(session.Who.Session);
            Console.WriteLine("client   worn {0}{1}", worn.Length, worn.Length == 0 ? "" : " " + string.Join(" ", worn));
            string toWear = bought ?? owned;
            if (toWear == null)
            {
                Console.WriteLine("client   wearing nothing: nothing is owned");
            }
            else
            {
                try
                {
                    string[] now = client.Wear(session.Who.Session, toWear);
                    Console.WriteLine("client   wearing {0}", string.Join(" ", now));
                }
                catch (GateRefusedException e)
                {
                    Console.WriteLine("client   wearing {0} refused: {1}", toWear, e.Message);
                }
            }
            // 名册：排到时拿到的对局号换回来 —— 每个席位坐的是谁、开局那刻戴着什么。
            if (session.Battle != null)
            {
                RosterSeat[] roster = client.Roster(session.Who.Session, session.Battle);
                Console.WriteLine("client   roster {0} seats", roster.Length);
                foreach (RosterSeat s in roster)
                    Console.WriteLine("client   roster   seat {0} player {1} wears {2}", s.Seat, s.Player,
                        s.Worn.Length == 0 ? "-" : string.Join(",", s.Worn));
            }
            return 0;
        }
        catch (WireException e)
        {
            Console.WriteLine("client   FAIL  " + e.Message);
            return 1;
        }
        catch (GateRefusedException e)
        {
            Console.WriteLine("client   refused: " + e.Message);
            return 2;
        }
    }

    // 录像在收场之后才落盘：404 就再问一会儿（最多 10 秒），别的拒绝原样抛。
    static byte[] WaitReplay(GateClient client, OnlineSession session, string battle)
    {
        for (var wait = System.Diagnostics.Stopwatch.StartNew(); ; Thread.Sleep(200))
        {
            try
            {
                return client.FetchReplay(session.Who.Session, battle);
            }
            catch (GateRefusedException e)
            {
                if (!e.Message.StartsWith("404", StringComparison.Ordinal) || wait.ElapsedMilliseconds > 10000)
                    throw;
            }
        }
    }

    // `-touch`：不联机、不碰 sim。把 `TouchButtons` 的默认布局摆出来，喂八帧写死的手指，每帧一行 held / pressed，
    // 最后核对布局（全在屏幕里、两两不重叠）。hosts/matchd 的 `TestCSharpTouchButtonsMapFingers` 逐行核对。
    // 坐标是归一化的（0..1，原点左上），和 Unity 的 `Input.touches` 的像素坐标（原点左下）不一样 —— 换算在 `BoomSquadRunner`。
    static int TouchRun()
    {
        TouchButtons buttons = new TouchButtons(TouchButtons.Phone());
        TouchPoint[] f = new TouchPoint[4];
        int Touch(int i, int id, float x, float y, bool ended)
        {
            f[i] = new TouchPoint(id, x, y, ended);
            return i + 1;
        }
        // 两个手指同时按在 ← 和开火上；第二帧 ← 那根滑到 0.30（早出了 0.02..0.16 那个矩形）。
        Keys k = buttons.Poll(f, Touch(Touch(0, 1, 0.08f, 0.85f, false), 2, 0.92f, 0.85f, false));
        Console.WriteLine("client   touch  1  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        k = buttons.Poll(f, Touch(Touch(0, 1, 0.30f, 0.85f, false), 2, 0.92f, 0.85f, false));
        Console.WriteLine("client   touch  2  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        // ← 抬手（这一帧还带着它，Ended）。
        k = buttons.Poll(f, Touch(Touch(0, 1, 0.30f, 0.85f, true), 2, 0.92f, 0.85f, false));
        Console.WriteLine("client   touch  3  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        // 开火抬手，同一帧第三根手指按在武器 4 上（顶上那一排的第 4 格：0.19 + 3×0.09 .. +0.09）。
        k = buttons.Poll(f, Touch(Touch(0, 2, 0.92f, 0.85f, true), 3, 0.47f, 0.14f, false));
        Console.WriteLine("client   touch  4  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        // 第四根手指落在空处：不算任何键。
        k = buttons.Poll(f, Touch(Touch(0, 3, 0.47f, 0.14f, false), 4, 0.10f, 0.50f, false));
        Console.WriteLine("client   touch  5  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        k = buttons.Poll(f, Touch(Touch(0, 3, 0.47f, 0.14f, true), 4, 0.10f, 0.50f, true));
        Console.WriteLine("client   touch  6  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        // 中间那一块：上左 = 抬高炮口，下右 = 减力度。
        k = buttons.Poll(f, Touch(0, 5, 0.45f, 0.30f, false));
        Console.WriteLine("client   touch  7  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 5, 0.45f, 0.30f, true));
        k = buttons.Poll(f, Touch(0, 6, 0.55f, 0.70f, false));
        Console.WriteLine("client   touch  8  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 6, 0.55f, 0.70f, true));
        // 商城 / 个人页两个键（右边、结束回合左边）：按一下是"刚按下"。
        k = buttons.Poll(f, Touch(0, 7, 0.69f, 0.30f, false));
        Console.WriteLine("client   touch  9  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 7, 0.69f, 0.30f, true));
        k = buttons.Poll(f, Touch(0, 8, 0.81f, 0.30f, false));
        Console.WriteLine("client   touch 10  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 8, 0.81f, 0.30f, true));
        // 面板开着的时候：手指按在开火上，交给 sim 的那份里没有开火（面板盖在按键上面，点面板里的按钮不能顺便开火）；
        // 按在商城键上照旧有 —— 面板靠它关。面板没开着就是原样。
        Keys open = buttons.Poll(f, Touch(0, 9, 0.92f, 0.85f, false));
        k = TouchButtons.WhilePanel(open, true);
        Console.WriteLine("client   touch 11  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 9, 0.92f, 0.85f, true));
        open = buttons.Poll(f, Touch(0, 10, 0.69f, 0.30f, false));
        k = TouchButtons.WhilePanel(open, true);
        Console.WriteLine("client   touch 12  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        k = TouchButtons.WhilePanel(open, false);
        Console.WriteLine("client   touch 13  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        buttons.Poll(f, Touch(0, 10, 0.69f, 0.30f, true));

        // 两张表各查一遍：打局的 21 个键，和放录像时的 4 个（play/pause = Space、+1 = X、-1 = Z、back = Profile）。
        foreach (bool replay in new[] { false, true })
        {
        TouchButton[] layout = replay ? TouchButtons.Replay() : TouchButtons.Phone();
        string bad = null;
        foreach (TouchButton b in layout)
        {
            if (b.X < 0f || b.Y < 0f || b.W <= 0f || b.H <= 0f || b.X + b.W > 1f || b.Y + b.H > 1f)
                bad = b.Key + " is not inside the screen";
        }
        for (int i = 0; i < layout.Length && bad == null; i++)
            for (int j = i + 1; j < layout.Length; j++)
            {
                TouchButton a = layout[i], c = layout[j];
                if (a.X < c.X + c.W && c.X < a.X + a.W && a.Y < c.Y + c.H && c.Y < a.Y + a.H)
                    bad = a.Key + " overlaps " + c.Key;
            }
        if (bad != null)
        {
            Console.Error.WriteLine("netsmoke: touch layout: " + bad);
            return 2;
        }
        Console.WriteLine("client   touch  layout " + (replay ? "replay " : "") + layout.Length + " buttons, all inside the screen, no two overlapping");
        // 每个键都有一个画在屏幕上的字，而且两两不同（画出来才知道手指按的是什么）。
        var seen = new Dictionary<string, HotKey>();
        for (int i = 0; i < layout.Length && bad == null; i++)
        {
            string label = TouchButtons.Label(layout[i].Key, replay);
            HotKey other;
            if (label == null || label == "")
                bad = layout[i].Key + " has no label";
            else if (seen.TryGetValue(label, out other))
                bad = layout[i].Key + " and " + other + " share the label " + label;
            else
                seen.Add(label, layout[i].Key);
        }
        if (bad != null)
        {
            Console.Error.WriteLine("netsmoke: touch labels: " + bad);
            return 2;
        }
        Console.WriteLine("client   touch  labels " + (replay ? "replay " : "") + seen.Count + " buttons, every one named, no two alike");
        }
        // 放录像那张表：四根手指各按一下（play/pause 0x200、+1 0x20、-1 0x40、back 0x200000），都是"刚按下"。
        TouchButtons replayButtons = new TouchButtons(TouchButtons.Replay());
        k = replayButtons.Poll(f, Touch(0, 11, 0.92f, 0.85f, false));
        Console.WriteLine("client   touch  replay 1  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        replayButtons.Poll(f, Touch(0, 11, 0.92f, 0.85f, true));
        k = replayButtons.Poll(f, Touch(0, 12, 0.80f, 0.85f, false));
        Console.WriteLine("client   touch  replay 2  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        replayButtons.Poll(f, Touch(0, 12, 0.80f, 0.85f, true));
        k = replayButtons.Poll(f, Touch(0, 13, 0.68f, 0.85f, false));
        Console.WriteLine("client   touch  replay 3  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        replayButtons.Poll(f, Touch(0, 13, 0.68f, 0.85f, true));
        k = replayButtons.Poll(f, Touch(0, 14, 0.92f, 0.55f, false));
        Console.WriteLine("client   touch  replay 4  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        replayButtons.Poll(f, Touch(0, 14, 0.92f, 0.55f, true));
        // 放录像时按在打局的表里的开火，不算任何键（那张表在放录像时不用）。
        k = replayButtons.Poll(f, Touch(0, 15, 0.45f, 0.30f, false));
        Console.WriteLine("client   touch  replay 5  held=" + Hex(k.Held) + " pressed=" + Hex(k.Pressed));
        foreach (int[] size in new[] { new[] { 2400, 1080 }, new[] { 1280, 720 }, new[] { 3840, 2160 } })
            Console.WriteLine("client   touch  hudscale " + size[0] + "x" + size[1] + " -> " + HudScale.Uniform(size[0], size[1]).ToString("F3"));
        // 安全区（刘海 / 圆角那一圈不算屏幕）：Unity 给的是像素、原点左下（1280×720 上左边 100 像素是刘海）。
        // 换成归一化、原点左上：X 0.078 W 0.922。手指落在刘海里 → 安全区坐标是负的（哪个键都不在）；安全区的正中间 → 整块屏幕的 0.539；
        // FIRE 的方块画在 (0.078 + 0.88 × 0.922) × 1280 = 1138.4，宽 0.12 × 0.922 × 1280 = 141.8。
        SafeArea safe = SafeArea.FromPixels(100f, 0f, 1180f, 720f, 1280f, 720f);
        float sx, sy;
        safe.ToSafe(0.05f, 0.5f, out sx, out sy);
        Console.WriteLine("client   safe  notch -> " + safe.X.ToString("F3") + "," + safe.Y.ToString("F3") + " " + safe.W.ToString("F3") + "x" + safe.H.ToString("F3")
            + "  finger 0.05,0.50 -> " + sx.ToString("F3") + "," + sy.ToString("F3"));
        safe.ToScreen(0.5f, 0.5f, out sx, out sy);
        Console.WriteLine("client   safe  middle -> " + sx.ToString("F3") + "," + sy.ToString("F3"));
        float fx = 0f, fy = 0f, fw = 0f, fh = 0f;
        foreach (TouchButton b in TouchButtons.Phone())
            if (b.Key == HotKey.Space)
                HudScale.TouchRect(b, 1280f, 720f, HudScale.Uniform(1280f, 720f), safe, out fx, out fy, out fw, out fh);
        Console.WriteLine("client   safe  FIRE -> " + (fx * HudScale.Uniform(1280f, 720f)).ToString("F1") + "," + (fy * HudScale.Uniform(1280f, 720f)).ToString("F1")
            + " " + (fw * HudScale.Uniform(1280f, 720f)).ToString("F1") + "x" + (fh * HudScale.Uniform(1280f, 720f)).ToString("F1"));
        TouchButton[] phone = TouchButtons.Phone();
        // 画出来的方块要落在手指那块：`HudScale.TouchRect` 给的坐标乘上 `GUI.matrix` 的 scale 之后，得等于归一化坐标 × 屏幕宽高。
        foreach (int[] size in new[] { new[] { 2400, 1080 }, new[] { 1280, 720 } })
        {
            float scale = HudScale.Uniform(size[0], size[1]);
            bool land = true;
            foreach (TouchButton b in phone)
            {
                float x, y, w, h;
                HudScale.TouchRect(b, size[0], size[1], scale, SafeArea.Full, out x, out y, out w, out h);
                land &= Math.Abs(x * scale - b.X * size[0]) < 0.01f && Math.Abs(y * scale - b.Y * size[1]) < 0.01f
                    && Math.Abs(w * scale - b.W * size[0]) < 0.01f && Math.Abs(h * scale - b.H * size[1]) < 0.01f;
                if (b.Key == HotKey.Enter)
                    Console.WriteLine("client   touch  draw " + size[0] + "x" + size[1] + " FIRE -> " + (x * scale).ToString("F1") + "," + (y * scale).ToString("F1")
                        + " " + (w * scale).ToString("F1") + "x" + (h * scale).ToString("F1"));
            }
            Console.WriteLine("client   touch  draw " + size[0] + "x" + size[1] + (land ? " every button lands where the finger does" : " BUTTONS MISS THE FINGERS"));
        }
        // 面板（商城 / 个人页）的尺寸：桌面一行 24、按钮 90×20（鼠标点）；有触屏时一行 48、按钮 130×44（手指点）。
        // 面板的高跟着行数走：60（标题、钱包 / 战绩）+ 行数 × 行高 + 50（被拒时那一行）。
        foreach (bool touchLayout in new[] { false, true })
        {
            PanelMetrics m = PanelMetrics.For(touchLayout);
            Console.WriteLine("client   panel  " + (touchLayout ? "touch " : "mouse ") + "row " + m.Row + " button " + m.ButtonW + "x" + m.ButtonH + " box " + m.BoxHeight(6));
        }
        // 服务端的地址（手机上的包连不了场景里的 127.0.0.1 —— 那是手机自己）：三个服务端口固定，只换主机名。
        foreach (string url in new[] { "http://127.0.0.1:7900", "http://192.168.1.5:7900/", "http://localhost:7900", "" })
            Console.WriteLine("client   server  host " + url + " -> " + OrNone(ServerEndpoints.HostOf(url)));
        foreach (string text in new[] { " 192.168.1.5 ", "http://192.168.1.5:7900/", "pc.local", "a b", "", "http://", "192.168.1.5:7900" })
            Console.WriteLine("client   server  normalize \"" + text + "\" -> " + OrNone(ServerEndpoints.Normalize(text)));
        foreach (string host in new[] { "127.0.0.1", "localhost", "::1", "10.0.0.2" })
            Console.WriteLine("client   server  loopback " + host + " -> " + ServerEndpoints.IsLoopback(host));
        ServerEndpoints e = new ServerEndpoints("192.168.1.5");
        Console.WriteLine("client   server  endpoints 192.168.1.5 -> " + e.Gate + " " + e.Match + " " + e.Api);
        // 开局用哪台机器：上次填过的优先；没填过就用场景里的 —— 除非这是触屏机器而场景里写的是 127.0.0.1（连不上），那就先问。
        foreach (string[] p in new[] {
            new[] { "192.168.1.9", "http://127.0.0.1:7900", "True" }, new[] { "", "http://127.0.0.1:7900", "True" },
            new[] { "", "http://127.0.0.1:7900", "False" }, new[] { "", "http://10.1.2.3:7900", "True" }, new[] { "", "", "True" } })
            Console.WriteLine("client   server  pick saved=" + p[0] + " scene=" + p[1] + " touch=" + p[2] + " -> "
                + (ServerEndpoints.Pick(p[0], p[1], p[2] == "True") ?? "ask"));
        // 问服务端地址的那个框（`BoomSquadRunner.DrawServer`）和打开它的按钮：设计坐标，和别的面板一样按手指 / 鼠标的行高走。
        foreach (bool finger in new[] { false, true })
        {
            float bx, by, bw, bh, ox, oy, ow, oh;
            HudScale.ServerButton(finger, out bx, out by, out bw, out bh);
            HudScale.ServerBox(finger, out ox, out oy, out ow, out oh);
            Console.WriteLine("client   server  box " + (finger ? "touch" : "mouse") + " -> button " + bx + "," + by + " " + bw + "x" + bh
                + "  box " + ox + "," + oy + " " + ow + "x" + oh);
        }
        // 手机上的返回键：关最上面那一块（server 框 > 个人页 > 商城），都没开着就什么都不关（打着的一局不会因为按错一下就没）。
        foreach (string[] b in new[] { new[] { "1", "1", "1" }, new[] { "0", "1", "1" }, new[] { "0", "0", "1" }, new[] { "0", "0", "0" } })
            Console.WriteLine("client   back    server=" + b[0] + " profile=" + b[1] + " shop=" + b[2] + " -> "
                + (BackKey.Close(b[0] == "1", b[1] == "1", b[2] == "1") ?? "nothing"));
        return 0;
    }

    static string OrNone(string s)
    {
        return s ?? "none";
    }

    static string Hex(HotKey k)
    {
        return "0x" + ((uint)k).ToString("x");
    }

    // `-hotseat <seed>`：不联机，本地开一局（`SimMatch.LocalSpec`），`HotSeat.Poll` 按下面这份写死的按键表把键盘变成帧，
    // 每个 tick 读一次、step 一次（sim-dev 的节奏）。每个帧一行 `client   hotseat  tick T  <意图> …`、几个检查点一行状态
    // （证明帧真的进了 sim），收场一行（这一局的 tick 数、帧数、State 哈希、回合数）。自己的断言不成立就 `client   FAIL`
    // 退出 1；hosts/matchd 的 `TestCSharpHotSeatMapsKeys` 逐行核对。
    //
    //   按键表：1–3 按着 →（走）；6–7 按着 ↑；9–10 按着 Shift+↓；12–13 按着 X；15–16 按着 Shift+Z；18 敲 3；19 敲 5；20 敲 1；
    //           22 敲 J；40 敲 B；120 敲空格；之后一直按着 →、130 再敲空格 / 回车 / J（开火后的 Resolving / Settling 和对手的
    //           回合里这些都不该变成帧）；轮回本地席位时先发一帧 Move x=1，下一 tick 松开一帧 0，再过两 tick 敲回车结束回合，
    //           然后多走 120 tick 停。
    //   `-autopass N`（默认 0 = 关）：轮到对手时 `HotSeat.AutoPass` 过了 N 个 tick 替它结束回合（一帧它的 EndTurn，单独一行
    //           `auto-pass seat S EndTurn`），不用等它 1800 tick 超时；这时回车之后再多走 240 tick（对手的第 4 回合也被替掉、
    //           第 5 回合轮回本地），收场要是第 5 回合。
//   `-opponent bot`：对手那一队由原生库里的 bot 打（`BotSeat(1)`，`BoomSquadRunner` 热座那一路的形状）：轮不到席位 0 先问它，
//           它也没有帧才轮到 `AutoPass`。bot 的帧单独一行 `client   hotseat  tick T  bot seat 1 <意图> …`；回车之后只多走 100 tick
//           （对手的那个回合走不完），收场时回合在 bot 手里；收场一行多一段 ` opponent=bot decisions=D`。不钉哈希、不钉回合数。
//   `-two-humans 1`：两个人共用一个键盘（`BoomSquadRunner` 勾 `hotSeatTwoHumans` 那条路的形状）：轮到谁，按键表就是谁的 ——
//           轮不到席位 0 而席位 1 能输入时 `Poll(match, 1, …)`，它的帧一行 `client   hotseat  tick T  keys seat 1 <意图> …`；
//           没有 bot、没有 `auto-pass`；收场一行多一段 ` two-humans=1`。不钉哈希（按键表是给席位 0 的回合写的）。
    static int HotSeatRun(ulong seed, int autoPassAfter, bool opponentBot, bool twoHumans)
    {
        SimSpec spec = SimMatch.LocalSpec(seed);
        var match = new SimMatch(spec, seed);
        var seat = new HotSeat();
        seat.AutoPassAfter = autoPassAfter;
        BotSeat opponent = opponentBot ? new BotSeat(1) : null;
        int decisions = 0;
        var clock = System.Diagnostics.Stopwatch.StartNew();
        // 开局状态刻意是 Settling（state.rs：于是"开局"和"换手"走同一条路）：先空走一步，第 1 tick 起才是第一个 Aiming 回合。
        match.Step(seat.Frames, 0);
        TurnView turn = match.Turn;
        WormView worm = match.Worm(turn.Worm);
        Console.WriteLine("client   hotseat  start seed={0} tick={1} turn={2} worm={3} facing={4} aim={5} power={6}",
            seed, match.Tick, turn.Index, turn.Worm, worm.Facing, turn.Aim, turn.Power);
        // 第一个回合按 turn.rs：瞄准 896（朝左的虫子 640）、力度 32768，轮到席位 0。
        if (turn.Index != 1 || turn.Aim != (worm.Facing < 0 ? 640 : 896) || turn.Power != 32768 || !match.AcceptsInput(0))
            return Fail("the first turn does not look the way turn.rs says (turn " + turn.Index + " aim " + turn.Aim + " power " + turn.Power + ")");
        int frames = 0, resume = -1;
        int after = opponentBot ? 100 : autoPassAfter > 0 ? 240 : 120; // 回合 3 回车之后走到哪儿停（对手是 bot 时 100：它的回合走不完）
        uint tick;
        for (tick = match.Tick; tick < 6000; tick++)
        {
            if (match.IsOver)
                break;
            // 开火之后第一次又轮到席位 0：记下来，这一 tick 还按着 →。
            if (tick > 120 && resume < 0 && match.AcceptsInput(0))
                resume = (int)tick;
            HotKey held = 0, pressed = 0;
            if (tick >= 1 && tick <= 3)
                held |= HotKey.Right;
            if (tick == 6 || tick == 7)
                held |= HotKey.Up;
            if (tick == 9 || tick == 10)
                held |= HotKey.Shift | HotKey.Down;
            if (tick == 12 || tick == 13)
                held |= HotKey.X;
            if (tick == 15 || tick == 16)
                held |= HotKey.Shift | HotKey.Z;
            if (tick == 18)
                pressed |= HotKey.Key3;
            if (tick == 19)
                pressed |= HotKey.Key5;
            if (tick == 20)
                pressed |= HotKey.Key1;
            if (tick == 22)
                pressed |= HotKey.J;
            if (tick == 40)
                pressed |= HotKey.B;
            if (tick == 120)
                pressed |= HotKey.Space;
            if (tick > 120 && (resume < 0 || tick <= resume))
                held |= HotKey.Right;
            if (tick == 130)
                pressed |= HotKey.Space | HotKey.Enter | HotKey.J;
            if (resume >= 0 && tick == (uint)(resume + 3))
                pressed |= HotKey.Enter;
            if (tick == 3 || tick == 5 || (tick >= 11 && tick <= 13) || (tick >= 17 && tick <= 21) || tick == 121)
            {
                turn = match.Turn;
                Console.WriteLine("client   hotseat  tick {0}  state turn={1} worm={2} facing={3} aim={4} power={5} weapon={6} walk={7} phase={8}",
                    tick, turn.Index, turn.Worm, match.Worm(turn.Worm).Facing, turn.Aim, turn.Power, turn.Weapon, turn.Walk, turn.Phase);
            }
            if (tick == 121 && match.AcceptsInput(0))
                return Fail("the Fire at tick 120 did not leave Aiming (seat 0 still accepts input at tick 121)");
            // 回车之后先 Settling（至少 60 tick，等尘埃落定）才换手：多走一截再看回合数（对手的回合有 1800 tick，走不出去）。
            if (resume >= 0 && tick == (uint)(resume + after))
                break;
            // 两个人共用键盘：轮到谁，按键就是谁的。
            byte onTurn = twoHumans && !match.AcceptsInput(0) && match.AcceptsInput(1) ? (byte)1 : (byte)0;
            int n = seat.Poll(match, onTurn, new Keys(held, pressed));
            SimInput[] due = seat.Frames;
            bool fromBot = false;
            if (n == 0 && opponent != null)
            {
                // 轮不到席位 0：先问对手的 bot（Runner 里也是这个顺序），它也没有帧才替它结束回合。
                n = opponent.Think(match);
                if (opponent.Last.Decided != 0)
                    decisions++;
                fromBot = n > 0;
                if (fromBot)
                    due = opponent.Frames;
            }
            if (n == 0 && !twoHumans)
                n = seat.AutoPass(match, 0, spec.Teams);
            for (int i = 0; i < n; i++)
            {
                SimInput f = due[i];
                if (f.Tick != tick)
                    return Fail("a frame for tick " + f.Tick + " came out at tick " + tick);
                if (f.Slot != 0)
                {
                    // 对手的帧：`AutoPass` 替它发的一帧 EndTurn，或者对手是 bot 时它自己的帧 —— 键盘那一路永远只有席位 0 的帧。
                    string botArgs = f.Kind == Intent.Move || f.Kind == Intent.Jump ? " x=" + f.X
                        : f.Kind == Intent.Aim ? " angle=" + f.Angle + " power=" + f.Power
                        : f.Kind == Intent.UseItem ? " weapon=" + f.Weapon : "";
                    if (fromBot)
                        Console.WriteLine("client   hotseat  tick {0}  bot seat {1} {2}{3}", f.Tick, f.Slot, f.Kind, botArgs);
                    else if (twoHumans)
                        Console.WriteLine("client   hotseat  tick {0}  keys seat {1} {2}{3}", f.Tick, f.Slot, f.Kind, botArgs);
                    else
                        Console.WriteLine("client   hotseat  tick {0}  auto-pass seat {1} {2}", f.Tick, f.Slot, f.Kind);
                    frames++;
                    continue;
                }
                string args = f.Kind == Intent.Move || f.Kind == Intent.Jump ? " x=" + f.X
                    : f.Kind == Intent.Aim ? " angle=" + f.Angle + " power=" + f.Power
                    : f.Kind == Intent.UseItem ? " weapon=" + f.Weapon : "";
                Console.WriteLine("client   hotseat  tick {0}  {1}{2}", f.Tick, f.Kind, args);
                frames++;
            }
            match.Step(due, n);
        }
        if (resume < 0)
            return Fail("seat 0 never got the turn back within " + tick + " ticks");
        // 回车结束了本地的回合：不替对手结束时现在轮到对手（回合 1 本地开火 → 2 对手超时 → 3 本地结束回合 → 4 对手），本地席位
        // 不该能输入；替对手结束时第 4 回合也被替掉了，第 5 回合轮回本地。
        // 对手是 bot 时不钉回合数（它那一发之后谁接下去是它说了算），只要求回合在它手里。
        uint wantTurn = opponentBot ? match.Turn.Index : autoPassAfter > 0 ? 5u : 4u;
        bool wantAccepts = !opponentBot && autoPassAfter > 0;
        if (match.Turn.Index != wantTurn || match.AcceptsInput(0) != wantAccepts)
            return Fail("after EndTurn the turn is " + match.Turn.Index + " and seat 0 accepts input: " + match.AcceptsInput(0) + ", want turn " + wantTurn + " and " + wantAccepts);
        Console.WriteLine("client   hotseat  done seed={0} ticks={1} frames={2} hash=0x{3:x16} turns={4}{5} ({6:F1}s)",
            seed, match.Tick, frames, match.StateHash(), match.Turn.Index,
            opponent != null ? " opponent=bot decisions=" + decisions : twoHumans ? " two-humans=1" : "", clock.Elapsed.TotalSeconds);
        if (opponent != null)
            opponent.Dispose();
        return 0;
    }

    // `-hotseat-bot <seed>`：本地一局，两个席位都由原生库里的 bot 打（`BotSeat`：和 `bot-match` 同一个 bot，经 `sim_bot_*`）。每个 tick
    // 两个席位各 `Think` 一次，交回来的帧（tick 都是此刻）喂给 sim，打到 GameOver 或者 12,000 tick（`bot-match` 同一个上限）。每次决策一行
    // `client   botseat  think turn=N tick=T seat=S nodes=K ms=M prelude|pass|fire`，每帧一行 `client   botseat  tick T  seat S  <意图> …`。
    // 喂过的帧都记着：打完用一份**新的** `SimMatch` 从 tick 0 把这份日志原样放一遍，终局哈希要一样 —— `tests/bot.rs::a_bot_game_replays_exactly`
    // 在 C# 这一侧的那一半（录像录的是意图，不是思考）。收场一行 `client   botseat  done seed=… ticks=… frames=… hash=0x… turns=… winner=… decisions=… (Xs)`。
    // 自己的断言不成立就 `client   FAIL` 退出 1；hosts/matchd 的 `TestCSharpBotSeatPlaysAMatch` 读那几行。
    // 第 1 tick、第一次轮到队 1、收场各一行 `client   botseat  tick T  hud 0=hp/alive 1=hp/alive on=team` 和一行
// `client   botseat  tick T  turn index=N phase=P weapon=W left=Ss aim=D power=P`（`Hud.Read` / `Hud.ReadClock`，Unity 壳里画的就是这几行）。
// `threaded`：想的那几步不在这里的线程上等，交给线程池（`BotSeat.BeginThink` / `Poll`）：交出去之后 sim 不走（停着的这一局就是它
    // 看到的局面），`Poll` 到帧回来才喂、才走下一步；不想的 tick 照旧 `Think`。收场一行多一段 ` on-thread=N`（交给线程几次）；
    // ticks / frames / hash / turns / winner / decisions 要和同步那一遍一样 —— hosts/matchd 的 `TestCSharpThreadedBotSeatPlaysTheSameGame`
    // 一段定死的准星线：从原点沿 `steps` 方向走 `AimGuide.LengthOf(power)` 格，`client   aimline  steps=S power=P  len L  to x,y`。
    // 一队活着几只的 `Hud.Team`（定死的几个点用）。
    static Hud.Team TeamOf(int alive)
    {
        return new Hud.Team { Alive = alive };
    }

    static void PrintAimLine(int steps, int power)
    {
        int len = AimGuide.LengthOf((ushort)power), tx, ty;
        AimGuide.Extend(0, 0, SimMatch.LaunchDirection(steps), len, out tx, out ty);
        Console.WriteLine("client   aimline  steps={0} power={1}  len {2}  to {3},{4}", steps, power, len, tx, ty);
    }

    // 跑两遍比。Unity 热座里对手就是这条路（`BoomSquadRunner.Update`）。
    static int BotSeatRun(ulong seed, bool threaded)
    {
        SimSpec spec = SimMatch.LocalSpec(seed);
        var match = new SimMatch(spec, seed);
        var bots = new[] { new BotSeat(0), new BotSeat(1) };
        var clock = System.Diagnostics.Stopwatch.StartNew();
        var log = new System.Collections.Generic.List<SimInput>();
        var due = new SimInput[2 * BotSeat.MaxFrames];
        // 回合计时的几个定死的点（`Hud.ClockOf`， hosts/matchd 的 `TestCSharpHudCountsDownTheTurn` 读）：本地 1,800 tick 一回合，
        // 向上取整 —— 过了半秒还是 30 秒、到最后一秒才是 1 秒；不限时（0）和不在瞄准相位都不计时。
        Console.WriteLine("client   hudclock  ticks=1 left={0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 1, PhaseTicks = 1 }, 1800)));
        Console.WriteLine("client   hudclock  ticks=31 left={0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 1, PhaseTicks = 31 }, 1800)));
        Console.WriteLine("client   hudclock  ticks=60 left={0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 1, PhaseTicks = 60 }, 1800)));
        Console.WriteLine("client   hudclock  ticks=1799 left={0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 1, PhaseTicks = 1799 }, 1800)));
        Console.WriteLine("client   hudclock  unlimited {0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 1, PhaseTicks = 999999 }, 0)));
        Console.WriteLine("client   hudclock  settling {0}", Hud.DescribeClock(Hud.ClockOf(new TurnView { Phase = 3, PhaseTicks = 5 }, 1800)));
        // 风力那一段（`Hud.DescribeWind` / `Hud.BarPixels`，定死的几个点）：占上限的几成、截断、带符号；没有风（上限 0）是 `wind=-`、条长 0。
        Console.WriteLine("client   hudwind  bits=-433 max=1966 wind={0} bar={1}", Hud.DescribeWind(-433, 1966), Hud.BarPixels(-433, 1966));
        Console.WriteLine("client   hudwind  bits=1966 max=1966 wind={0} bar={1}", Hud.DescribeWind(1966, 1966), Hud.BarPixels(1966, 1966));
        Console.WriteLine("client   hudwind  bits=0 max=0 wind={0} bar={1}", Hud.DescribeWind(0, 0), Hud.BarPixels(0, 0));
        // 收场那几个定死的点（`Hud.WinnerOf` / `Hud.GameOverLine`；冒烟自己那一局走不到平局）：同归于尽 `over=-` / `game over   draw`。
        Console.WriteLine("client   hudwinner  alive=0,0 over={0}", Hud.DescribeWinner(Hud.WinnerOf(new[] { TeamOf(0), TeamOf(0) })));
        Console.WriteLine("client   hudwinner  alive=3,0 over={0}", Hud.DescribeWinner(Hud.WinnerOf(new[] { TeamOf(3), TeamOf(0) })));
        Console.WriteLine("client   hudwinner  alive=0,2 over={0}", Hud.DescribeWinner(Hud.WinnerOf(new[] { TeamOf(0), TeamOf(2) })));
        Console.WriteLine("client   hudover  winner=- {0}", Hud.GameOverLine(Hud.Nobody));
        Console.WriteLine("client   hudover  winner=0 {0}", Hud.GameOverLine(0));
        // 准星线的几段定死的（`AimGuide.Extend`，从原点出发）：方向表和力度那一项。
        PrintAimLine(0, 0);
        PrintAimLine(128, 65535);
        PrintAimLine(256, 0);
        PrintAimLine(512, 8192);

        int frames = 0, decisions = 0, onThread = 0;
        bool sawTeam1 = false;
        uint tick;
        for (tick = match.Tick; tick < 12000 && !match.IsOver; tick++)
        {
            // HUD（`Hud.Read`）：第 1 tick、第一次轮到队 1 各一行，收场之后还有一行；hosts/matchd 的 `TestCSharpHudCountsTheLiving` 读。
            if (tick == 1 || (match.AcceptsInput(1) && !sawTeam1))
            {
                sawTeam1 |= match.AcceptsInput(1);
                Console.WriteLine("client   botseat  tick {0}  hud {1}", tick, Hud.Read(match).Describe());
                Console.WriteLine("client   botseat  tick {0}  turn {1}", tick, Hud.Read(match).DescribeTurn());
                // 风力：同一扇门各一行 `client   wind  tick T  bits=W max=M bar=B`（`sim_wind` 的原始位；B = `W × 80 / M`，开发窗口那条的长度），
                // 回合那一行末尾的 `wind=±N%` 由它算出来；hosts/matchd 的 `TestCSharpHudShowsTheWind` 核。
                Vec2Fx wind = match.Wind();
                Console.WriteLine("client   wind  tick {0}  bits={1} max={2} bar={3}", tick, wind.X, wind.Y, Hud.BarPixels(wind.X, wind.Y));
                // 准星线（`AimGuide.Read`）：同一扇门各一行 `client   aim  tick T  from x,y  to x,y  len L  aim=A power=P  body x,y`
                // （body 是轮到的那只虫子的脚底，sim 格子），收场之后一行 `client   aim  tick T  hidden`；hosts/matchd 的
                // `TestCSharpAimGuidePointsWhereTheShotGoes` 拿 aim 角用浮点三角函数另算一遍方向，核这两端。
                AimGuide guide = AimGuide.Read(match);
                WormView body = match.Worm(match.Turn.Worm);
                Console.WriteLine("client   aim  tick {0}  from {1},{2}  to {3},{4}  len {5}  aim={6} power={7}  body {8},{9}",
                    tick, guide.FromX, guide.FromY, guide.ToX, guide.ToY, guide.Length, match.Turn.Aim, match.Turn.Power, body.X, body.Y);
            }
            int n = 0;
            for (int b = 0; b < 2; b++)
            {
                int k;
                if (threaded && bots[b].BeginThink(match))
                {
                    onThread++;
                    while ((k = bots[b].Poll()) < 0)
                        System.Threading.Thread.Sleep(1);
                }
                else
                    k = bots[b].Think(match);
                BotDecision d = bots[b].Last;
                if (d.Decided != 0)
                {
                    decisions++;
                    Console.WriteLine("client   botseat  think turn={0} tick={1} seat={2} nodes={3} ms={4} {5}", match.Turn.Index, tick, b, d.Nodes, d.Millis,
                        d.Prelude != 0 ? "prelude" : d.Passed != 0 ? "pass" : "fire");
                }
                if (k > 0 && match.Turn.Index == 0)
                    return Fail("seat " + b + "'s bot handed out frames before the first turn began (tick " + tick + ")");
                for (int i = 0; i < k; i++)
                {
                    SimInput f = bots[b].Frames[i];
                    if (f.Tick != tick)
                        return Fail("a frame for tick " + f.Tick + " came out at tick " + tick);
                    if (f.Slot != b)
                        return Fail("seat " + b + "'s bot handed out a frame for seat " + f.Slot);
                    due[n++] = f;
                    log.Add(f);
                    frames++;
                    string args = f.Kind == Intent.Move || f.Kind == Intent.Jump ? " x=" + f.X
                        : f.Kind == Intent.Aim ? " angle=" + f.Angle + " power=" + f.Power
                        : f.Kind == Intent.UseItem ? " weapon=" + f.Weapon : "";
                    Console.WriteLine("client   botseat  tick {0}  seat {1}  {2}{3}", tick, b, f.Kind, args);
                }
            }
            match.Step(due, n);
        }
        if (decisions == 0)
            return Fail("neither bot ever thought");
        if (!match.IsOver)
            return Fail("the bots did not finish within " + tick + " ticks (turn " + match.Turn.Index + ")");
        int winner = -1;
        for (int i = 0; i < match.EventCount; i++)
            if (match.EventKind(i) == 9)
                winner = match.EventParam(i);
        if (winner != 0 && winner != 1)
            return Fail("GameOver named winner " + winner);
        Console.WriteLine("client   botseat  tick {0}  hud {1}", match.Tick, Hud.Read(match).Describe());
        Console.WriteLine("client   botseat  tick {0}  turn {1}", match.Tick, Hud.Read(match).DescribeTurn());
        Vec2Fx lastWind = match.Wind();
        Console.WriteLine("client   wind  tick {0}  bits={1} max={2} bar={3}", match.Tick, lastWind.X, lastWind.Y, Hud.BarPixels(lastWind.X, lastWind.Y));
        // 收场之后 OnGUI 会画的几行（`Hud.Lines()`，一队一行 + 回合那一行 + 收场那一行）。
        foreach (string line in Hud.Read(match).Lines())
            Console.WriteLine("client   hudlines  {0}", line);
        Console.WriteLine("client   aim  tick {0}  {1}", match.Tick, AimGuide.Read(match).Visible ? "visible" : "hidden");

        // 放一遍：新的 SimMatch，从 tick 0 起每 tick 只喂日志里属于这个 tick 的帧。
        var again = new SimMatch(spec, seed);
        SimInput[] recorded = log.ToArray();
        int fed = 0;
        for (uint t = again.Tick; t < match.Tick; t++)
        {
            int n = 0;
            while (fed + n < recorded.Length && recorded[fed + n].Tick == t)
            {
                due[n] = recorded[fed + n];
                n++;
            }
            again.Step(due, n);
            fed += n;
        }
        if (fed != recorded.Length)
            return Fail(fed + " of " + recorded.Length + " recorded frames were fed on replay: the log is not sorted by tick");
        if (again.StateHash() != match.StateHash())
            return Fail("replaying the bots' own intents gave 0x" + again.StateHash().ToString("x16") + ", the live game ended at 0x" + match.StateHash().ToString("x16"));
        Console.WriteLine("client   botseat  replay hash=0x{0:x16} ok", again.StateHash());
        Console.WriteLine("client   botseat  done seed={0} ticks={1} frames={2} hash=0x{3:x16} turns={4} winner={5} decisions={6} think-ms={7}{9} ({8:F1}s)",
            seed, match.Tick, frames, match.StateHash(), match.Turn.Index, winner, decisions, bots[0].ThinkMillis + bots[1].ThinkMillis, clock.Elapsed.TotalSeconds,
            threaded ? " on-thread=" + onThread : "");
        return 0;
    }

    static int Fail(string what)
    {
        Console.WriteLine("client   FAIL  " + what);
        return 1;
    }

    // `-play-replay <file.wrpl>`：把一份录像放到尾，不登录、不排队（只要 wasm）。退出码：0 放出来和头部记的
    // 终局哈希一样；1 录像坏了（解析不了）或者放出来对不上；2 文件读不到。
    // `-hats a,b`：每个 id 画成什么（`Hats.Of`：形状 + 颜色），再把一张乱序的名册排成表（`Hats.Table`）。不联机。
    // Unity 那半（`WormDrawer` 按表给每队的球加几何体）没有 Unity 编不了，这里只验 id → 形状 / 颜色、名册 → 表。
    static int NameHats(string ids)
    {
        foreach (string id in ids.Split(','))
        {
            if (id.Length == 0)
                continue;
            Hat h = Hats.Of(id);
            Console.WriteLine("client   hats   {0} {1} {2}", id, h.Kind.ToString().ToLowerInvariant(), h.Colour);
        }
        RosterSeat[] roster =
        {
            new RosterSeat { Seat = 2, Player = 7, Worn = new[] { "skin_gold" } },
            new RosterSeat { Seat = 0, Player = 5, Worn = new[] { "hat_party", "grave_cross" } },
            new RosterSeat { Seat = 9, Player = 1, Worn = new[] { "hat_party" } },
        };
        string[][] table = Hats.Table(roster, 4);
        string[] parts = new string[table.Length];
        for (int seat = 0; seat < table.Length; seat++)
            parts[seat] = seat + "=" + Hats.Describe(table[seat]);
        Console.WriteLine("client   hats   table {0} seats: {1}", table.Length, string.Join(" ", parts));
        return 0;
    }

    // `-seek-check 1`：不从头放到底，核对拖进度条那条路（`ReplayPlayer.Seek`）：先放到 2/3 处、倒回 1/3 处，哈希要和一份新开的、
    // 一路放到 1/3 处的一样；直接拖到末尾要 Done 且 Verified；拖回 0 再放到底，挖过的块数和一路放过来的一样多、还是 Verified。
    // 哪一条不成立就 `client   FAIL` 退出 1；hosts/matchd 的 `TestCSharpClientPlaysARecordedReplay` 比块数。
    static int PlayReplay(string path, bool seekCheck)
    {
        byte[] file;
        try
        {
            file = System.IO.File.ReadAllBytes(path);
        }
        catch (Exception e)
        {
            Console.Error.WriteLine("netsmoke: -play-replay " + path + ": " + e.Message);
            return 2;
        }
        ReplayPlayer player;
        try
        {
            player = new ReplayPlayer(file);
        }
        catch (Exception e)
        {
            Console.WriteLine("client   FAIL  " + e.Message + " (" + e.GetType().Name + ")");
            return 1;
        }
        // 版本 3 的录像带着每个席位开局那刻戴的：一席一行（没戴是 -）。
        if (player.Replay.Worn != null)
            for (int seat = 0; seat < player.Replay.Worn.Length; seat++)
                Console.WriteLine("client   replay   seat {0} wears {1}", seat,
                    player.Replay.Worn[seat].Length == 0 ? "-" : string.Join(",", player.Replay.Worn[seat]));
        using (player)
        {
            if (seekCheck)
                return SeekCheck(player, file);
            var clock = System.Diagnostics.Stopwatch.StartNew();
            while (player.Step()) { }
            // carved = 放的这一路数到的 TerrainCarved：要和联机打同一局时数到的一样多（Go 测试比）；content = 内容块的字节数
            // （自定义规则的录像才有，默认内容是 0）。
            Console.WriteLine("client   replay {0} ticks={1} frames={2} carved={3} content={4} hash=0x{5:x16} winner={6} verified={7} ({8:F1}s)",
                System.IO.Path.GetFileName(path), player.Replay.Ticks, player.Replay.Frames, player.CarvedTotal,
                player.Replay.Content == null ? 0 : player.Replay.Content.Length,
                player.Match.StateHash(), player.Winner, player.Verified, clock.Elapsed.TotalSeconds);
            return player.Verified ? 0 : 1;
        }
    }

    static int SeekCheck(ReplayPlayer player, byte[] file)
    {
        uint total = player.Replay.Ticks, far = total * 2 / 3, back = total / 3;
        while (player.Tick < far && player.Step()) { }
        if (!player.Seek(back) || player.Tick != back)
        {
            Console.WriteLine("client   FAIL  seek to {0} did not land there (tick {1})", back, player.Tick);
            return 1;
        }
        ulong h = player.Match.StateHash(), freshHash;
        using (ReplayPlayer fresh = new ReplayPlayer(file))
        {
            while (fresh.Tick < back && fresh.Step()) { }
            freshHash = fresh.Match.StateHash();
        }
        if (h != freshHash)
        {
            Console.WriteLine("client   FAIL  seek to {0} gives 0x{1:x16}, a fresh play to {0} gives 0x{2:x16}", back, h, freshHash);
            return 1;
        }
        Console.WriteLine("client   replay  seek  step-to={0} seek={1} hash=0x{2:x16} fresh=0x{3:x16} ok", far, back, h, freshHash);
        if (!player.Seek(total) || !player.Done || !player.Verified)
        {
            Console.WriteLine("client   FAIL  seek to the end: done={0} verified={1}", player.Done, player.Verified);
            return 1;
        }
        Console.WriteLine("client   replay  seek  to=end ticks={0} hash=0x{1:x16} winner={2} verified={3}", player.Tick, player.Match.StateHash(), player.Winner, player.Verified);
        if (!player.Seek(0) || player.Tick != 0 || player.Done || player.CarvedTotal != 0)
        {
            Console.WriteLine("client   FAIL  seek to 0: tick={0} done={1} carved={2}", player.Tick, player.Done, player.CarvedTotal);
            return 1;
        }
        while (player.Step()) { }
        if (!player.Verified)
        {
            Console.WriteLine("client   FAIL  playing again after a seek to 0 did not verify");
            return 1;
        }
        Console.WriteLine("client   replay  seek  to=0 then played: carved={0} hash=0x{1:x16} verified={2}", player.CarvedTotal, player.Match.StateHash(), player.Verified);
        return 0;
    }

    // 一局没跑起来（或者中途被握手级拒绝、连接死掉）：roomcli 同样的三类，退出码 2。
    static int StartupFailure(Exception e)
    {
        RoomRefusedException refused = e as RoomRefusedException;
        if (refused != null)
        {
            Console.WriteLine("client   Reject {0}  (handshake refused)", Wire.Name(refused.Reason));
            return 2;
        }
        GateRefusedException gate = e as GateRefusedException;
        if (gate != null)
        {
            Console.WriteLine("client   refused: " + gate.Message);
            return 2;
        }
        Console.Error.WriteLine("netsmoke: " + e.Message);
        return 2;
    }
}
