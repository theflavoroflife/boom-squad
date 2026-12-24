using System;

namespace BoomSquad
{
    // 一套开发服务端（`scripts/dev-match.sh` 起的 gated + matchd，加 apid）在哪台机器上。三个端口是固定的，只有主机名会变：
    // 场景里写的是 127.0.0.1（电脑上自己连自己），手机上的包要填电脑的局域网地址 —— 手机上的 127.0.0.1 是手机自己。
    // 这里不碰网络，只做字符串：`BoomSquadRunner` 开局前拿 `Pick` 决定连哪台，连不上 / 要换机器时画一个框让人填（`Normalize`）。
    public struct ServerEndpoints
    {
        public const int GatePort = 7900;
        public const int MatchPort = 7950;
        public const int ApiPort = 7960;

        public readonly string Host;

        public ServerEndpoints(string host)
        {
            Host = host;
        }

        public string Gate
        {
            get { return "http://" + Host + ":" + GatePort; }
        }

        public string Match
        {
            get { return "http://" + Host + ":" + MatchPort; }
        }

        public string Api
        {
            get { return "http://" + Host + ":" + ApiPort; }
        }

        // 一个地址里的主机名（`http://192.168.1.5:7900` → `192.168.1.5`）；不是这种样子就是 null。
        public static string HostOf(string url)
        {
            if (url == null)
                return null;
            string s = url.Trim();
            int scheme = s.IndexOf("://", StringComparison.Ordinal);
            if (scheme < 0)
                return null;
            s = s.Substring(scheme + 3);
            int slash = s.IndexOfAny(new[] { '/', '?' });
            if (slash >= 0)
                s = s.Substring(0, slash);
            int colon = s.LastIndexOf(':');
            if (colon >= 0 && s.IndexOf(':') == colon)
                s = s.Substring(0, colon);
            return Normalize(s);
        }

        // 人在框里敲的那一行 → 主机名。带不带 `http://`、端口、末尾的斜杠都行；空白的、带空格的、带路径以外的怪字符的是 null。
        public static string Normalize(string text)
        {
            if (text == null)
                return null;
            string s = text.Trim();
            int scheme = s.IndexOf("://", StringComparison.Ordinal);
            if (scheme >= 0)
                s = s.Substring(scheme + 3);
            int slash = s.IndexOfAny(new[] { '/', '?' });
            if (slash >= 0)
                s = s.Substring(0, slash);
            int colon = s.LastIndexOf(':');
            if (colon >= 0 && s.IndexOf(':') == colon)
                s = s.Substring(0, colon);
            if (s == "")
                return null;
            foreach (char c in s)
                if (!(char.IsLetterOrDigit(c) || c == '.' || c == '-' || c == ':' || c == '[' || c == ']'))
                    return null;
            return s;
        }

        public static bool IsLoopback(string host)
        {
            return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "[::1]";
        }

        // 开局连哪台：上一次填过的（`PlayerPrefs`）优先；没填过就用场景里的 `gate` —— 除非这台机器有触屏而场景里写的是本机
        // （手机连不上本机上的 127.0.0.1），那就返回 null：先画框问。桌面上一成不变，直接连场景里的。
        public static string Pick(string saved, string sceneGate, bool touch)
        {
            string host = Normalize(saved);
            if (host != null)
                return host;
            host = HostOf(sceneGate);
            if (host != null && !(touch && IsLoopback(host)))
                return host;
            return null;
        }
    }
}
