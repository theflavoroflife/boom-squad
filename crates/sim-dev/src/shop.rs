//! 商城：看目录（`--shop`）、买一件（`--buy ID`）。
//!
//! 开发窗口里**能看能买**，但不是商店界面：minifb 的软画布没有字体，目录打在
//! 控制台上，一件一行。两个都不开窗口、都不打局 —— 登录之后问经济服务
//! （[`roomnet::catalog`] / [`roomnet::buy`]），打完就退。退出码：0 = 正常，
//! 2 = 登不上、连不上、被拒（原因原样打出来）。

use std::process::ExitCode;
use std::time::{SystemTime, UNIX_EPOCH};

use loc::{fmt2, fmtn, Lang, Msg};

/// 以 `name` 登录，然后看目录（`buy` 是 `None`）或买 `buy` 这一件。
pub fn run(lang: Lang, gate: &str, api: &str, name: &str, buy: Option<&str>) -> ExitCode {
    let (player, session) = match roomnet::signin(gate, name) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("sim-dev: {e}");
            return ExitCode::from(2);
        }
    };
    println!(
        "{}",
        fmt2(Msg::DevSignedIn.get(lang), name, &player.to_string())
    );
    let r = match buy {
        None => roomnet::account(api, &session)
            .and_then(|a| roomnet::catalog(api, &session).map(|items| (a.coins, items)))
            .map(|(coins, items)| {
                print!("{}", list(lang, api, &items, coins));
            }),
        Some(id) => roomnet::buy(api, &session, id, &idem_key(player)).map(|w| {
            println!("{}", bought(lang, id, &w));
        }),
    };
    match r {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("sim-dev: {e}");
            ExitCode::from(2)
        }
    }
}

/// 目录打出来：一行抬头（地址、几件、手上有多少金币），然后一件一行。
fn list(lang: Lang, api: &str, items: &[roomnet::ShopItem], coins: i64) -> String {
    let mut out = fmtn(
        Msg::DevShopHeader.get(lang),
        &[api, &items.len().to_string(), &coins.to_string()],
    );
    out.push('\n');
    for it in items {
        let owned = if it.owned {
            Msg::DevShopOwned.get(lang)
        } else {
            "-"
        };
        out.push_str(&fmtn(
            Msg::DevShopLine.get(lang),
            &[&it.id, &it.price.to_string(), owned],
        ));
        out.push('\n');
    }
    out
}

fn bought(lang: Lang, id: &str, w: &roomnet::Wallet) -> String {
    fmtn(
        Msg::DevBought.get(lang),
        &[id, &w.coins.to_string(), &w.gems.to_string()],
    )
}

/// 幂等键：每次运行一个新的。同一个键重发服务端会回 `duplicate`，而那是
/// "上一次已经买了"，不是"又买了一次" —— 开发工具每次运行都是一次新的意图。
fn idem_key(player: u64) -> String {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("sim-dev-{player}-{nanos}")
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 目录一件一行：id、价格（金币）、有没有；已有的那件标出来。
    #[test]
    fn catalog_lines_carry_id_price_and_owned() {
        let items = [
            roomnet::ShopItem {
                id: "grave_cross".into(),
                price: 150,
                owned: false,
            },
            roomnet::ShopItem {
                id: "hat_party".into(),
                price: 200,
                owned: true,
            },
        ];
        assert_eq!(
            list(Lang::En, "http://127.0.0.1:7960", &items, 230),
            "-- catalog at http://127.0.0.1:7960 (2 items); you have 230 coins\n\
             grave_cross  150 coins  -\n\
             hat_party  200 coins  owned\n"
        );
        assert_eq!(
            list(Lang::Zh, "http://127.0.0.1:7960", &items, 230),
            "-- 商城（http://127.0.0.1:7960，2 件）；你有 230 金币\n\
             grave_cross  150 金币  -\n\
             hat_party  200 金币  已拥有\n"
        );
    }

    /// 买完打出的是买完之后的钱包。
    #[test]
    fn bought_says_the_wallet_afterwards() {
        assert_eq!(
            bought(
                Lang::En,
                "hat_party",
                &roomnet::Wallet { coins: 30, gems: 2 }
            ),
            "-- bought hat_party; now 30 coins, 2 gems"
        );
        assert_eq!(
            bought(
                Lang::Zh,
                "hat_party",
                &roomnet::Wallet { coins: 30, gems: 2 }
            ),
            "-- 已购买 hat_party；现在 30 金币、2 钻石"
        );
    }
}
