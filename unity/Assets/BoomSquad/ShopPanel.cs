using System;
using System.Threading;
using System.Threading.Tasks;

namespace BoomSquad
{
    // Unity 壳里商城面板的那份状态，不靠 Unity（`BoomSquadRunner` 的 OnGUI 只读它的属性、按 `Revision` 重画）：
    // 打开 = 登录（gated）+ 钱包 + 目录 + 戴着的一览（apid），都在线程池上跑，主线程只看 `Busy` / `State`。
    // 买 / 戴被拒（钱不够、已经有了、没有这件）不把面板弄成失败的：话放在 `Error` 里，面板还是 Ready；只有打不开
    // （登录不上、apid 不在家、答案解析不了）才是 Failed。每次结果落地 `Revision` 加一 —— OnGUI 每帧都跑，画画的看它变了才重画。
    public sealed class ShopPanel : IDisposable
    {
        public enum Phase { Idle, Loading, Ready, Failed }

        public Phase State { get; private set; }
        public string Name { get; private set; }
        // 登录回来的账号（`SignIn`）；打开之后才有。
        public SignIn Who { get; private set; }
        public CatalogItem[] Items { get; private set; }
        public Wallet Money { get; private set; }
        public string[] Worn { get; private set; }
        // 最近一次被拒 / 出错的话；下一次成功就清掉。
        public string Error { get; private set; }
        // 每次结果落地加一。
        public int Revision { get; private set; }
        // 有一次请求在路上（打开、买、戴）：主线程别再发。
        public bool Busy { get { return inFlight != 0; } }

        GateClient client;
        Task pending;
        volatile int inFlight;

        // 打开面板：登录、拿钱包 / 目录 / 戴着的一览。`State` 立刻是 Loading，主线程等 `Busy` 落地再看 `State`。
        public void OpenAsync(string gate, string api, string name)
        {
            if (string.IsNullOrEmpty(name))
                throw new ArgumentException("a player name is required", "name");
            if (inFlight != 0)
                throw new InvalidOperationException("the shop is busy");
            Name = name;
            State = Phase.Loading;
            Error = null;
            client = new GateClient(gate, null, api);
            pending = Run(true, delegate
            {
                SignIn s = client.SignIn(name);
                Wallet w = client.Wallet(s.Session);
                CatalogItem[] items = client.Catalog(s.Session);
                string[] worn = client.Worn(s.Session);
                Who = s;
                Money = w;
                Items = items;
                Worn = worn;
                State = Phase.Ready;
            });
        }

        // 买一件（每次点一下带一个新的 Idempotency-Key —— 面板不替玩家重发）：成功回买完的钱包，目录再拿一遍（那件变成 owned）。
        // 面板没开、或者有一次请求在路上：什么都不做，回 false。
        public bool BuyAsync(string id)
        {
            if (State != Phase.Ready || Busy)
                return false;
            string key = "unity-" + Who.Player + "-" + Guid.NewGuid().ToString("N");
            pending = Run(false, delegate
            {
                Wallet w = client.Buy(Who.Session, id, key);
                CatalogItem[] items = client.Catalog(Who.Session);
                Money = w;
                Items = items;
            });
            return true;
        }

        // 戴一件已有的：成功回戴上之后的一览。被拒 / 没开 / 在忙同 `BuyAsync`。
        public bool WearAsync(string id)
        {
            if (State != Phase.Ready || Busy)
                return false;
            pending = Run(false, delegate { Worn = client.Wear(Who.Session, id); });
            return true;
        }

        // 一次请求：出错是 `Error`（`fatal` 的那一次 —— 打开 —— 顺便把面板弄成 Failed）；不管成不成 `Revision` 加一、`Busy` 落地。
        Task Run(bool fatal, Action body)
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

        // 场景卸了：等在飞的那一次落地（它还在用 apid 的连接），和 `BotSeat.Dispose` 一样。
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
        }
    }
}
