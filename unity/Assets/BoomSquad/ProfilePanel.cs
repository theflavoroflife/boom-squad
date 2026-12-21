using System;
using System.Threading.Tasks;

namespace BoomSquad
{
    // 个人页（Unity 壳里按 P 开的那一块；不靠 Unity）：打开 = 登录 + 战绩三行（`GateClient.Profile`）+ 最近几局（`GateClient.Matches`）；
    // 点开一局 = 把它的录像从 apid 拿来（`LoadReplayAsync`：`GateClient.FetchReplay` → 新开一份 `ReplayPlayer`，停在 tick 0）。
    // 放像的不是面板的事：Unity 那边 `TakeReplay()` 把它拿走交给画画的（和 `replayFile` 填了的是同一条路）。没有录像的一局是
    // 404 —— 面板上的一句话，面板还开着。
    public sealed class ProfilePanel : GatePanel
    {
        public Profile Profile { get; private set; }
        public MatchRecord[] Matches { get; private set; }
        // 点开一局拿到的录像（tick 0、一帧都没放）；被 `TakeReplay` 拿走之后、或者拿失败了，是 null。
        public ReplayPlayer Replay { get; private set; }
        // 那份录像属于哪一局。
        public string ReplayOf { get; private set; }

        // 联机打着的时候不给点看录像：放像和打局都占着 `Player` / `Session`，不能同时。Unity 壳的 `DrawProfile` 用它决定画 "watch"
        // 按钮还是画一句 "in a match"。只有会话正在打（Running）才挡；没开会话（null）、还没排到（Idle）、打完了（Finished）、失败了（Failed）
        // 都给点。
        public static bool WatchBlocked(OnlineSession.Phase? state)
        {
            return state == OnlineSession.Phase.Running;
        }

        public static string DescribeWatch(OnlineSession.Phase? state)
        {
            return WatchBlocked(state) ? "in-a-match" : "ok";
        }

        public void OpenAsync(string gate, string api, string name)
        {
            Begin(gate, api, name);
            pending = Run(true, delegate
            {
                SignIn();
                Profile p = client.Profile(Who.Session);
                MatchRecord[] ms = client.Matches(Who.Session, 10);
                Profile = p;
                Matches = ms;
                State = Phase.Ready;
            });
        }

        // 拿一局的录像。手里已经有一份的先放掉；拿不到（404 / 解析不了）是 `Error`，手里什么都没有。没开 / 在忙：回 false。
        public bool LoadReplayAsync(string battle)
        {
            if (State != Phase.Ready || Busy)
                return false;
            pending = Run(false, delegate
            {
                if (Replay != null)
                {
                    Replay.Dispose();
                    Replay = null;
                    ReplayOf = null;
                }
                ReplayPlayer fresh = new ReplayPlayer(client.FetchReplay(Who.Session, battle));
                Replay = fresh;
                ReplayOf = battle;
            });
            return true;
        }

        // 把手里的录像交出去（之后面板不再管它）；没有就回 null。
        public ReplayPlayer TakeReplay()
        {
            ReplayPlayer p = Replay;
            Replay = null;
            ReplayOf = null;
            return p;
        }

        protected override void Release()
        {
            if (Replay != null)
            {
                Replay.Dispose();
                Replay = null;
                ReplayOf = null;
            }
        }
    }
}
