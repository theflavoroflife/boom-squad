//! 商城：看目录（`--shop`）、买一件（`--buy ID`）、戴上一件已有的（`--wear ID`）；
//! 还有排到一局之后打出来的名册（[`roster`]）。
//!
//! 开发窗口里**能看能买**，但不是商店界面：minifb 的软画布没有字体，目录打在
//! 控制台上，一件一行。三个都不开窗口、都不打局 —— 登录之后问经济服务
//! （[`roomnet::catalog`] / [`roomnet::buy`] / [`roomnet::wear`]），打完就退。退出码：0 = 正常，
//! 2 = 登不上、连不上、被拒（原因原样打出来）。

use std::process::ExitCode;
use std::time::{SystemTime, UNIX_EPOCH};

use loc::{fmt1, fmt2, fmtn, Lang, Msg};

/// 以 `name` 登录，然后看目录（`buy` / `wear` 都是 `None`）、买 `buy` 这一件，或戴上 `wear` 这一件。
pub fn run(
    lang: Lang,
    gate: &str,
    api: &str,
    name: &str,
    buy: Option<&str>,
    wear: Option<&str>,
) -> ExitCode {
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
    let r = match (buy, wear) {
        (None, None) => roomnet::account(api, &session)
            .and_then(|a| {
                roomnet::catalog(api, &session).and_then(|items| {
                    roomnet::worn(api, &session).map(|worn| (a.coins, items, worn))
                })
            })
            .map(|(coins, items, worn)| {
                print!("{}", list(lang, api, &items, coins, &worn));
            }),
        (Some(id), None) => roomnet::buy(api, &session, id, &idem_key(player)).map(|w| {
            println!("{}", bought(lang, id, &w));
        }),
        (None, Some(id)) => roomnet::wear(api, &session, id).map(|ids| {
            println!("{}", wearing(lang, &ids));
        }),
        (Some(_), Some(_)) => unreachable!("--buy and --wear exclude each other in parse_rest"),
    };
    match r {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("sim-dev: {e}");
            ExitCode::from(2)
        }
    }
}

/// 目录打出来：一行抬头（地址、几件、手上有多少金币），然后一件一行 —— 正戴着的那件
/// 标 [`Msg::DevShopWorn`]，有但没戴的标 [`Msg::DevShopOwned`]。
fn list(lang: Lang, api: &str, items: &[roomnet::ShopItem], coins: i64, worn: &[String]) -> String {
    let mut out = fmtn(
        Msg::DevShopHeader.get(lang),
        &[api, &items.len().to_string(), &coins.to_string()],
    );
    out.push('\n');
    for it in items {
        let owned = if worn.iter().any(|w| w == &it.id) {
            Msg::DevShopWorn.get(lang)
        } else if it.owned {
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

/// 名册：一席一行 —— 席位号、坐的是谁（0 = bot）、开局那刻戴着的（按语言用逗号 / 顿号隔开，没戴是 `-`）。
/// 排到之后 [`roomnet::roster`] 拿来的，打在控制台上；窗口里也把每队戴着的画在虫子头上
/// （[`worn_table`] → `draw::Worn`），控制台这几行是能看清 id 的地方。
pub fn roster(lang: Lang, seats: &[roomnet::RosterSeat]) -> String {
    let mut out = String::new();
    for s in seats {
        let worn = if s.worn.is_empty() {
            "-".to_string()
        } else {
            joined(lang, &s.worn)
        };
        out.push_str(&fmtn(
            Msg::DevRosterSeat.get(lang),
            &[&s.seat.to_string(), &s.player.to_string(), &worn],
        ));
        out.push('\n');
    }
    out
}

/// 名册 → 窗口用的"一席一段"（[`crate::draw::Worn`]）：下标是席位（= 队）。没出现的席位是空的；
/// 席位号不小于 `MAX_TEAMS` 的丢掉 —— 窗口里只有那么多队，名册里本不该有。
pub fn worn_table(seats: &[roomnet::RosterSeat]) -> Vec<Vec<String>> {
    let mut table: Vec<Vec<String>> = Vec::new();
    for s in seats {
        let seat = s.seat as usize;
        if seat >= sim::worm::MAX_TEAMS {
            continue;
        }
        if table.len() <= seat {
            table.resize(seat + 1, Vec::new());
        }
        table[seat] = s.worn.clone();
    }
    table
}

/// 几个 id 按语言拼成一行：英文逗号、中文顿号。
pub(crate) fn joined(lang: Lang, ids: &[String]) -> String {
    let sep = match lang {
        Lang::En => ", ",
        Lang::Zh => "、",
    };
    ids.join(sep)
}

/// 戴着的一览：一行，按语言用逗号 / 顿号隔开。
fn wearing(lang: Lang, ids: &[String]) -> String {
    fmt1(Msg::DevWearing.get(lang), &joined(lang, ids))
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

    /// 目录一件一行：id、价格（金币）、有没有；已有的那件标出来，正戴着的那件标"戴着"。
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
            roomnet::ShopItem {
                id: "hat_crown".into(),
                price: 500,
                owned: true,
            },
        ];
        let worn = ["hat_party".to_string()];
        assert_eq!(
            list(Lang::En, "http://127.0.0.1:7960", &items, 230, &worn),
            "-- catalog at http://127.0.0.1:7960 (3 items); you have 230 coins\n\
             grave_cross  150 coins  -\n\
             hat_party  200 coins  worn\n\
             hat_crown  500 coins  owned\n"
        );
        assert_eq!(
            list(Lang::Zh, "http://127.0.0.1:7960", &items, 230, &worn),
            "-- 商城（http://127.0.0.1:7960，3 件）；你有 230 金币\n\
             grave_cross  150 金币  -\n\
             hat_party  200 金币  戴着\n\
             hat_crown  500 金币  已拥有\n"
        );
    }

    /// 戴完打出的是戴着的一览（一行，逗号隔开）。
    #[test]
    fn wearing_says_what_is_worn() {
        let ids = ["hat_party".to_string(), "grave_cross".to_string()];
        assert_eq!(wearing(Lang::En, &ids), "-- wearing hat_party, grave_cross");
        assert_eq!(wearing(Lang::Zh, &ids), "-- 戴着 hat_party、grave_cross");
    }

    /// 名册 → 窗口用的表（`draw::Worn`）：下标是席位（= 队），没出现的席位是空的，顺序按席位号
    /// 不按名册的顺序；席位号不小于 `MAX_TEAMS` 的丢掉（窗口里只有那么多队）。空名册是空表。
    #[test]
    fn worn_table_is_indexed_by_seat() {
        let seats = [
            roomnet::RosterSeat {
                seat: 2,
                player: 7,
                worn: vec!["skin_gold".into()],
            },
            roomnet::RosterSeat {
                seat: 0,
                player: 5,
                worn: vec!["hat_party".into(), "grave_cross".into()],
            },
            roomnet::RosterSeat {
                seat: 9,
                player: 1,
                worn: vec!["hat_party".into()],
            },
        ];
        assert_eq!(
            worn_table(&seats),
            vec![
                vec!["hat_party".to_string(), "grave_cross".to_string()],
                Vec::new(),
                vec!["skin_gold".to_string()],
            ]
        );
        assert!(worn_table(&[]).is_empty());
    }

    /// 排到之后打出的名册：一席一行，没戴的席位是 `-`，bot 的席位账号是 0。
    #[test]
    fn roster_says_who_sits_where_wearing_what() {
        let seats = [
            roomnet::RosterSeat {
                seat: 0,
                player: 5,
                worn: vec!["hat_party".into(), "grave_cross".into()],
            },
            roomnet::RosterSeat {
                seat: 1,
                player: 0,
                worn: Vec::new(),
            },
        ];
        assert_eq!(
            roster(Lang::En, &seats),
            "-- seat 0: player 5 wears hat_party, grave_cross\n-- seat 1: player 0 wears -\n"
        );
        assert_eq!(
            roster(Lang::Zh, &seats),
            "-- 席位 0：账号 5 戴着 hat_party、grave_cross\n-- 席位 1：账号 0 戴着 -\n"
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
