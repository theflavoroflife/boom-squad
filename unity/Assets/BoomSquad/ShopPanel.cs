using System;
using System.Threading;
using System.Threading.Tasks;

namespace BoomSquad
{
    // Unity 壳里商城面板的那份状态，不靠 Unity（`BoomSquadRunner` 的 OnGUI 只读它的属性、按 `Revision` 重画）：
    // 打开 = 登录（gated）+ 钱包 + 目录 + 戴着的一览（apid），都在线程池上跑，主线程只看 `Busy` / `State`（共用的那一半在 `GatePanel`）。
    // 买 / 戴被拒（钱不够、已经有了、没有这件）不把面板弄成失败的：话放在 `Error` 里，面板还是 Ready；只有打不开才是 Failed。
    public sealed class ShopPanel : GatePanel
    {
        public CatalogItem[] Items { get; private set; }
        public Wallet Money { get; private set; }
        public string[] Worn { get; private set; }

        // 打开面板：登录、拿钱包 / 目录 / 戴着的一览。`State` 立刻是 Loading，主线程等 `Busy` 落地再看 `State`。
        public void OpenAsync(string gate, string api, string name)
        {
            Begin(gate, api, name);
            pending = Run(true, delegate
            {
                SignIn();
                Wallet w = client.Wallet(Who.Session);
                CatalogItem[] items = client.Catalog(Who.Session);
                string[] worn = client.Worn(Who.Session);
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

    }
}
