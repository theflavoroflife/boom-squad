using System;
using System.IO;
using System.Net;
using System.Text;

namespace BoomSquad
{
    public struct SignIn
    {
        public ulong Player;
        public byte[] Session;
    }

    // 排队拿到的四样：和 `-addr / -room / -seat / -ticket` 一一对应，后面的一切只知道这四样；外加对局号。
    public struct QueuedSeat
    {
        public string Addr;
        public ulong Room;
        public byte Seat;
        public byte[] Ticket;
        // 对局号：拿它向 apid 换名册（`Roster`）。老的撮合器不给这一行时是 null。
        public string Battle;
    }

    // 一局的名册里的一席（`Roster`）：哪个席位、坐的是谁（0 = bot）、开局那刻戴着什么。
    public struct RosterSeat
    {
        public byte Seat;
        public ulong Player;
        public string[] Worn;   // 没戴是空的
    }

    // gated / matchd / apid 回了非 200：登录被拒、重复排队、房间没开起来、要的录像不是自己的。这是"这个客户端
    // 答不上来"，对应 roomcli 的退出码 2。
    public sealed class GateRefusedException : Exception
    {
        public GateRefusedException(string message) : base(message) { }
    }

    // 等级分和战绩（`GET /v1/profile` 的三行）。
    public struct Profile
    {
        public int MMR;
        public int Games;
        public int Wins;
    }

    // 一局的记录（`GET /v1/matches` 的一行）：`battle <id> <status> <result> <seat> <players> <started> <ended> <end_tick>`。
    // `Result` 是对这个人来说的（ongoing / win / loss / draw / aborted）；`Players` 按席位，0 = bot；时间是 RFC 3339，
    // 没有的（没结束 / 没 tick）是 "-"。
    public struct MatchRecord
    {
        public string Battle;
        public string Status;
        public string Result;
        public byte Seat;
        public ulong[] Players;
        public string Started, Ended, EndTick;
    }

    // 商城里的一件（`GET /v1/catalog` 的一行 `id price owned`）：价钱是金币，`Owned` 是这个人有没有。
    public struct CatalogItem
    {
        public string Id;
        public int Price;
        public bool Owned;
    }

    // 一个钱包（`POST /v1/cosmetic/buy` 回的两行）。
    public struct Wallet
    {
        public long Coins, Gems;
    }

    // 登录和排队：两条 HTTP（hosts/roomcli/main.go 的 signIn / queueAt）。带了 apid 的地址还能问战绩、拿录像、看商城、
    // 买东西、换装饰物（profile / matches / fetchReplay / catalog / buy / worn / wear，和 roomcli 的 `-fetch-replay`、
    // sim-dev 的 `--shop` / `--buy` / `--wear` 同几条 HTTP）。
    //
    // 用 `HttpWebRequest` 而不是 `HttpClient`：前者在 Unity 的每个脚本运行时里都有。
    public sealed class GateClient
    {
        readonly string gate, match, api;

        public GateClient(string gate, string match) : this(gate, match, null) { }

        // 只问 apid 的那一个：打完之后拿战绩 / 录像的客户端，不登录、不排队（`gate` / `match` 留空）。
        public static GateClient ForApi(string api)
        {
            return new GateClient(null, null, api);
        }

        public GateClient(string gate, string match, string api)
        {
            this.gate = gate == null ? null : gate.TrimEnd('/');
            this.match = match == null ? null : match.TrimEnd('/');
            this.api = api == null ? null : api.TrimEnd('/');
        }

        // 以 `dev` 平台登录：`POST {gate}/v1/signin?platform=dev&id=<name>` 回 "player N\nsession <hex>"。
        public SignIn SignIn(string name)
        {
            string body = Post(gate + "/v1/signin?platform=dev&id=" + Uri.EscapeDataString(name), null, TimeSpan.FromSeconds(30));
            var s = new SignIn();
            bool havePlayer = false, haveSession = false;
            foreach (string raw in body.Split('\n'))
            {
                string line = raw.Trim();
                if (line.StartsWith("player ", StringComparison.Ordinal))
                {
                    s.Player = ulong.Parse(line.Substring(7).Trim(), System.Globalization.CultureInfo.InvariantCulture);
                    havePlayer = true;
                }
                else if (line.StartsWith("session ", StringComparison.Ordinal))
                {
                    s.Session = Wire.Unhex(line.Substring(8).Trim());
                    haveSession = true;
                }
            }
            if (!havePlayer || !haveSession || s.Player == 0 || s.Session.Length == 0)
                throw new WireException("the signin answer does not parse: \"" + body + "\"");
            return s;
        }

        // 带会话排队，一直等到被凑进一局：`POST {match}/v1/queue`，回 "addr/room/seat/ticket/battle" 几行（老的撮合器没有 battle）。
        public QueuedSeat Queue(byte[] session)
        {
            // ?sim= 是客户端说的协议版本：matchd 发现和自己的不一样当场回 426（该去更新），不排到房间门口才被拒。
            string body = Post(match + "/v1/queue?sim=" + SimNative.sim_version(), "Session " + Wire.Hex(session), TimeSpan.FromMinutes(5));
            var q = new QueuedSeat();
            bool haveRoom = false, haveSeat = false, haveTicket = false;
            foreach (string raw in body.Split('\n'))
            {
                string[] kv = raw.Trim().Split(new[] { ' ' }, 2);
                if (kv.Length != 2)
                    continue;
                switch (kv[0])
                {
                    case "addr":
                        q.Addr = kv[1];
                        break;
                    case "room":
                        q.Room = ulong.Parse(kv[1], System.Globalization.CultureInfo.InvariantCulture);
                        haveRoom = true;
                        break;
                    case "seat":
                        q.Seat = byte.Parse(kv[1], System.Globalization.CultureInfo.InvariantCulture);
                        haveSeat = true;
                        break;
                    case "ticket":
                        q.Ticket = Wire.Unhex(kv[1]);
                        haveTicket = true;
                        break;
                    case "battle":
                        q.Battle = kv[1];
                        break;
                }
            }
            if (q.Addr == null || !haveRoom || !haveSeat || !haveTicket || q.Ticket.Length == 0)
                throw new WireException("the queue answer is incomplete: \"" + body + "\"");
            return q;
        }

        // 等级分和战绩：`GET {api}/v1/profile`，带会话，回 "mmr N\ngames N\nwins N"。
        public Profile Profile(byte[] session)
        {
            NeedApi();
            string body = Text(Get(api + "/v1/profile", Session(session), TimeSpan.FromSeconds(30)));
            var p = new Profile();
            bool haveMMR = false, haveGames = false, haveWins = false;
            foreach (string raw in body.Split('\n'))
            {
                string[] kv = raw.Trim().Split(new[] { ' ' }, 2);
                if (kv.Length != 2)
                    continue;
                var inv = System.Globalization.CultureInfo.InvariantCulture;
                switch (kv[0])
                {
                    case "mmr": p.MMR = int.Parse(kv[1], inv); haveMMR = true; break;
                    case "games": p.Games = int.Parse(kv[1], inv); haveGames = true; break;
                    case "wins": p.Wins = int.Parse(kv[1], inv); haveWins = true; break;
                }
            }
            if (!haveMMR || !haveGames || !haveWins)
                throw new WireException("the profile answer does not parse: \"" + body + "\"");
            return p;
        }

        // 这个玩家最近的局，新到旧：`GET {api}/v1/matches?limit=N`，一行一局（见 `MatchRecord`）。
        public MatchRecord[] Matches(byte[] session, int limit)
        {
            NeedApi();
            string body = Text(Get(api + "/v1/matches?limit=" + limit, Session(session), TimeSpan.FromSeconds(30)));
            var list = new System.Collections.Generic.List<MatchRecord>();
            foreach (string raw in body.Split('\n'))
            {
                string line = raw.Trim();
                if (line.Length == 0)
                    continue;
                // 玩家一栏按逗号拆，其余按空格：九栏，一栏不多不少。
                string[] f = line.Split(new[] { ' ' }, StringSplitOptions.RemoveEmptyEntries);
                if (f.Length != 9 || f[0] != "battle")
                    throw new WireException("a matches line does not parse: \"" + line + "\"");
                string[] ids = f[5].Split(',');
                var players = new ulong[ids.Length];
                for (int i = 0; i < ids.Length; i++)
                    players[i] = ulong.Parse(ids[i], System.Globalization.CultureInfo.InvariantCulture);
                list.Add(new MatchRecord
                {
                    Battle = f[1], Status = f[2], Result = f[3],
                    Seat = byte.Parse(f[4], System.Globalization.CultureInfo.InvariantCulture),
                    Players = players, Started = f[6], Ended = f[7], EndTick = f[8],
                });
            }
            return list.ToArray();
        }

        // 一局的录像：`GET {api}/v1/replay?battle=ID`，`.wrpl` 的字节原样。不是自己打过的局（或者没有这一局）
        // apid 回 404，这里回 GateRefusedException、正文原样带上（"no such battle"）。
        public byte[] FetchReplay(byte[] session, string battle)
        {
            NeedApi();
            return Get(api + "/v1/replay?battle=" + Uri.EscapeDataString(battle), Session(session), TimeSpan.FromSeconds(60));
        }

        // 一局的名册：`GET {api}/v1/battle/roster?battle=ID`，带会话，一席一行 `<席位> <账号> <id,id… | ->`。只有打过
        // 这一局的人拿得到：不是自己的局（或者没有这一局）apid 回 404，这里是 GateRefusedException、正文原样带上。
        // 对局号在排队的回答里（`QueuedSeat.Battle`）。排到之后、握手之前问它，对手戴的帽子就有得画。
        public RosterSeat[] Roster(byte[] session, string battle)
        {
            NeedApi();
            string body = Text(Get(api + "/v1/battle/roster?battle=" + Uri.EscapeDataString(battle), Session(session), TimeSpan.FromSeconds(30)));
            var list = new System.Collections.Generic.List<RosterSeat>();
            var inv = System.Globalization.CultureInfo.InvariantCulture;
            foreach (string raw in body.Split('\n'))
            {
                string line = raw.Trim();
                if (line.Length == 0)
                    continue;
                string[] f = line.Split(new[] { ' ' }, StringSplitOptions.RemoveEmptyEntries);
                byte seat;
                ulong player;
                if (f.Length != 3 || !byte.TryParse(f[0], System.Globalization.NumberStyles.Integer, inv, out seat) ||
                    !ulong.TryParse(f[1], System.Globalization.NumberStyles.Integer, inv, out player))
                    throw new WireException("a roster line does not parse: \"" + line + "\"");
                list.Add(new RosterSeat { Seat = seat, Player = player, Worn = f[2] == "-" ? new string[0] : f[2].Split(',') });
            }
            return list.ToArray();
        }

        // 商城目录：`GET {api}/v1/catalog`，带会话，一行一件 `id price owned`（服务端按 id 排好）。行解析不了是 WireException。
        public CatalogItem[] Catalog(byte[] session)
        {
            NeedApi();
            string body = Text(Get(api + "/v1/catalog", Session(session), TimeSpan.FromSeconds(30)));
            var list = new System.Collections.Generic.List<CatalogItem>();
            var inv = System.Globalization.CultureInfo.InvariantCulture;
            foreach (string raw in body.Split('\n'))
            {
                string line = raw.Trim();
                if (line.Length == 0)
                    continue;
                string[] f = line.Split(new[] { ' ' }, StringSplitOptions.RemoveEmptyEntries);
                int price;
                if (f.Length != 3 || !int.TryParse(f[1], System.Globalization.NumberStyles.Integer, inv, out price) ||
                    (f[2] != "0" && f[2] != "1"))
                    throw new WireException("a catalog line does not parse: \"" + line + "\"");
                list.Add(new CatalogItem { Id = f[0], Price = price, Owned = f[2] == "1" });
            }
            return list.ToArray();
        }

        // 钱包：`GET {api}/v1/wallet`，带会话，回 "coins N\ngems M"（和买完的那份同一个形状）。
        public Wallet Wallet(byte[] session)
        {
            NeedApi();
            return ParseWallet(Text(Get(api + "/v1/wallet", Session(session), TimeSpan.FromSeconds(30))), "wallet");
        }

        // 买一件装饰物：`POST {api}/v1/cosmetic/buy?id=ID`，带会话和 `Idempotency-Key`（同一次购买重发要带同一个键），
        // 回买完的钱包 "coins N\ngems M"。被拒（402 钱不够 / 409 已经有了 / 404 不卖）是 GateRefusedException，正文原样带上。
        public Wallet Buy(byte[] session, string id, string idempotencyKey)
        {
            NeedApi();
            if (string.IsNullOrEmpty(idempotencyKey))
                throw new ArgumentException("a purchase needs an idempotency key", "idempotencyKey");
            string body = Post(api + "/v1/cosmetic/buy?id=" + Uri.EscapeDataString(id), Session(session), idempotencyKey, TimeSpan.FromSeconds(30));
            return ParseWallet(body, "buy");
        }

        // "coins N\ngems M" → 钱包；缺哪一行都是 WireException（`what` 说的是哪一份答案）。
        static Wallet ParseWallet(string body, string what)
        {
            var w = new Wallet();
            bool haveCoins = false, haveGems = false;
            foreach (string raw in body.Split('\n'))
            {
                string[] kv = raw.Trim().Split(new[] { ' ' }, 2);
                if (kv.Length != 2)
                    continue;
                var inv = System.Globalization.CultureInfo.InvariantCulture;
                switch (kv[0])
                {
                    case "coins": w.Coins = long.Parse(kv[1], inv); haveCoins = true; break;
                    case "gems": w.Gems = long.Parse(kv[1], inv); haveGems = true; break;
                }
            }
            if (!haveCoins || !haveGems)
                throw new WireException("the " + what + " answer does not parse: \"" + body + "\"");
            return w;
        }

        // 戴着哪些装饰物：`GET {api}/v1/cosmetic/worn`，带会话，一行一个 id（没戴的是空正文）。
        public string[] Worn(byte[] session)
        {
            NeedApi();
            return Ids(Text(Get(api + "/v1/cosmetic/worn", Session(session), TimeSpan.FromSeconds(30))));
        }

        // 戴上一件已有的：`POST {api}/v1/cosmetic/wear?id=ID`，带会话，回戴上之后的一览（一行一个 id）。同一种
        // （帽子 / 墓碑 / 皮肤）只戴一件，戴另一件就是换下来。被拒（404 没有 / 不卖）是 GateRefusedException，正文原样带上。
        public string[] Wear(byte[] session, string id)
        {
            NeedApi();
            if (string.IsNullOrEmpty(id))
                throw new ArgumentException("a cosmetic id is required", "id");
            return Ids(Post(api + "/v1/cosmetic/wear?id=" + Uri.EscapeDataString(id), Session(session), TimeSpan.FromSeconds(30)));
        }

        // 一行一个 id 的正文 → 一览：两头去掉，空行跳过。
        static string[] Ids(string body)
        {
            var list = new System.Collections.Generic.List<string>();
            foreach (string raw in body.Split('\n'))
            {
                string line = raw.Trim();
                if (line.Length > 0)
                    list.Add(line);
            }
            return list.ToArray();
        }

        static string Session(byte[] session)
        {
            return "Session " + Wire.Hex(session);
        }

        // 没带 apid 的地址就问不了战绩：说清楚，而不是拿着 null 去拼一个 URL。
        void NeedApi()
        {
            if (api == null)
                throw new InvalidOperationException("this GateClient was built without apid's address; profile / matches / fetchReplay / catalog / buy / worn / wear / roster need it");
        }

        // 一条空正文的 POST。非 200 回 GateRefusedException，正文原样带上。
        static string Post(string url, string authorization, TimeSpan timeout)
        {
            return Post(url, authorization, null, timeout);
        }

        // 同上，`idempotencyKey` 不为空时多带一行 `Idempotency-Key`。
        static string Post(string url, string authorization, string idempotencyKey, TimeSpan timeout)
        {
            var req = (HttpWebRequest)WebRequest.Create(url);
            req.Method = "POST";
            req.ContentLength = 0;
            req.Timeout = req.ReadWriteTimeout = (int)timeout.TotalMilliseconds;
            if (authorization != null)
                req.Headers.Set(HttpRequestHeader.Authorization, authorization);
            if (!string.IsNullOrEmpty(idempotencyKey))
                req.Headers.Set("Idempotency-Key", idempotencyKey);
            try
            {
                return ReadAll(req);
            }
            catch (WebException e)
            {
                HttpWebResponse r = e.Response as HttpWebResponse;
                if (r == null)
                    throw new GateRefusedException("cannot reach " + url + ": " + e.Message);
                using (r)
                {
                    throw new GateRefusedException(((int)r.StatusCode).ToString() + " " + r.StatusDescription + "  " + ReadAll(r));
                }
            }
        }

        // 一条带会话的 GET，回正文的字节（录像是二进制的，所以到这一层还不当文本）。非 200 回 GateRefusedException，
        // 正文原样带上。
        static byte[] Get(string url, string authorization, TimeSpan timeout)
        {
            var req = (HttpWebRequest)WebRequest.Create(url);
            req.Method = "GET";
            req.Timeout = req.ReadWriteTimeout = (int)timeout.TotalMilliseconds;
            if (authorization != null)
                req.Headers.Set(HttpRequestHeader.Authorization, authorization);
            try
            {
                using (HttpWebResponse r = (HttpWebResponse)req.GetResponse())
                using (Stream s = r.GetResponseStream())
                using (var buf = new MemoryStream())
                {
                    byte[] chunk = new byte[8192];
                    int n;
                    while ((n = s.Read(chunk, 0, chunk.Length)) > 0)
                        buf.Write(chunk, 0, n);
                    return buf.ToArray();
                }
            }
            catch (WebException e)
            {
                HttpWebResponse r = e.Response as HttpWebResponse;
                if (r == null)
                    throw new GateRefusedException("cannot reach " + url + ": " + e.Message);
                using (r)
                {
                    throw new GateRefusedException(((int)r.StatusCode).ToString() + " " + r.StatusDescription + "  " + ReadAll(r));
                }
            }
        }

        static string Text(byte[] utf8)
        {
            return Encoding.UTF8.GetString(utf8);
        }

        static string ReadAll(HttpWebRequest req)
        {
            using (HttpWebResponse r = (HttpWebResponse)req.GetResponse())
                return ReadAll(r);
        }

        static string ReadAll(HttpWebResponse r)
        {
            using (Stream s = r.GetResponseStream())
            using (var reader = new StreamReader(s, Encoding.UTF8))
                return reader.ReadToEnd();
        }
    }
}
