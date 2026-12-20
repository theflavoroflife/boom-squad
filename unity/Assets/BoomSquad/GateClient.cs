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

    // 排队拿到的四样：和 `-addr / -room / -seat / -ticket` 一一对应，后面的一切只知道这四样。
    public struct QueuedSeat
    {
        public string Addr;
        public ulong Room;
        public byte Seat;
        public byte[] Ticket;
    }

    // gated / matchd 回了非 200：登录被拒、重复排队、房间没开起来。这是"这个客户端答不上来"，
    // 对应 roomcli 的退出码 2。
    public sealed class GateRefusedException : Exception
    {
        public GateRefusedException(string message) : base(message) { }
    }

    // 登录和排队：两条 HTTP（hosts/roomcli/main.go 的 signIn / queueAt）。
    //
    // 用 `HttpWebRequest` 而不是 `HttpClient`：前者在 Unity 的每个脚本运行时里都有。
    public sealed class GateClient
    {
        readonly string gate, match;

        public GateClient(string gate, string match)
        {
            this.gate = gate.TrimEnd('/');
            this.match = match.TrimEnd('/');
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

        // 带会话排队，一直等到被凑进一局：`POST {match}/v1/queue`，回 "addr/room/seat/ticket" 四行。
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
                }
            }
            if (q.Addr == null || !haveRoom || !haveSeat || !haveTicket || q.Ticket.Length == 0)
                throw new WireException("the queue answer is incomplete: \"" + body + "\"");
            return q;
        }

        // 一条空正文的 POST。非 200 回 GateRefusedException，正文原样带上。
        static string Post(string url, string authorization, TimeSpan timeout)
        {
            var req = (HttpWebRequest)WebRequest.Create(url);
            req.Method = "POST";
            req.ContentLength = 0;
            req.Timeout = req.ReadWriteTimeout = (int)timeout.TotalMilliseconds;
            if (authorization != null)
                req.Headers.Set(HttpRequestHeader.Authorization, authorization);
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
