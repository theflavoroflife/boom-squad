using System;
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

        [Header("画画的（可以不挂）")]
        [SerializeField] TerrainPainter terrain;
        [SerializeField] WormDrawer worms;

        public OnlineSession Session { get; private set; }
        bool errorLogged;

        // 编辑器里看一眼用的：Phase / tick / 席位 / 收场那一行。
        public string Status
        {
            get
            {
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
            Session = new OnlineSession(gate, match, api == "" ? null : api, playerName, Debug.Log);
            // 不挡主线程：登录 + 排队在后台线程上（`BeginAsync`），`State` 走到 Running 之前 `Update` 什么都不画。
            // 它只在"已经 Begin 过"时抛，这里是一次性的，所以不用接。
            Session.BeginAsync();
        }

        void Update()
        {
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

        void OnDestroy()
        {
            if (Session != null)
                Session.Dispose();
        }

        // 左上角一个框：Idle / Running / Finished / Failed，tick，收场那一行（哈希、赢家、几个回合、几条被拒）。
        void OnGUI()
        {
            GUI.Box(new Rect(10, 10, 1100, 70), Status);
        }
    }
}
