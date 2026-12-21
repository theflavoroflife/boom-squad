using System;
using System.Threading;
using System.Threading.Tasks;

namespace BoomSquad
{
    // 问 gated / apid 的那几块面板（商城、个人页）共用的那一半：打开 = 登录，之后每件事都是 apid 的一次请求，都在线程池上跑，
    // 主线程只看 `Busy` / `State`（Idle / Loading / Ready / Failed）。被拒（`GateRefusedException`）和解析不了（`WireException`）
    // 都是面板上的一句话（`Error`），面板不关；只有打开那一次失败才是 Failed。每次结果落地 `Revision` 加一 —— OnGUI 每帧都跑，
    // 画画的看它变了才重排版。
    public abstract class GatePanel : IDisposable
    {
        public enum Phase { Idle, Loading, Ready, Failed }

        public Phase State { get; protected set; }
        public string Name { get; private set; }
        // 登录回来的账号（`SignIn`）；打开之后才有。
        public SignIn Who { get; protected set; }
        // 最近一次被拒 / 出错的话；下一次成功就清掉。
        public string Error { get; private set; }
        // 每次结果落地加一。
        public int Revision { get; private set; }
        // 有一次请求在路上：主线程别再发。
        public bool Busy { get { return inFlight != 0; } }

        protected GateClient client;
        protected Task pending;
        volatile int inFlight;

        // 打开的第一步：记下名字、`State` 立刻是 Loading、客户端指向 gate / apid。正忙着就拒绝。
        protected void Begin(string gate, string api, string name)
        {
            if (string.IsNullOrEmpty(name))
                throw new ArgumentException("a player name is required", "name");
            if (inFlight != 0)
                throw new InvalidOperationException("the panel is busy");
            Name = name;
            State = Phase.Loading;
            Error = null;
            client = new GateClient(gate, null, api);
        }

        // 登录（打开的那一次 `Run` 里第一件事）。
        protected void SignIn()
        {
            Who = client.SignIn(Name);
        }

        // 一次请求：出错是 `Error`（`fatal` 的那一次 —— 打开 —— 顺便把面板弄成 Failed）；不管成不成 `Revision` 加一、`Busy` 落地。
        protected Task Run(bool fatal, Action body)
        {
            Interlocked.Increment(ref inFlight);
            return Task.Run(delegate
            {
                try
                {
                    body();
                    Error = null;
                }
                catch (Exception e)
                {
                    Error = e.Message;
                    if (fatal)
                        State = Phase.Failed;
                }
                finally
                {
                    Revision++;
                    Interlocked.Decrement(ref inFlight);
                }
            });
        }

        // 面板自己拿着的东西（个人页里点开的那份录像）在这里放掉；等在飞的那一次落地之后才调。
        protected virtual void Release()
        {
        }

        // 关面板 / 卸场景：等在飞的那一次落地（它还在用 apid 的连接），再放掉手里的东西。和 `BotSeat.Dispose` 一样。
        public void Dispose()
        {
            if (pending != null)
            {
                try
                {
                    pending.GetAwaiter().GetResult();
                }
                catch (InvalidOperationException)
                {
                }
                pending = null;
            }
            Release();
        }
    }
}
