//! 在 `matchd` 排队（M5 第二刀）。
//!
//! **只用 std**：一次 HTTP/1.0 的 POST，读到对端关连接为止。这个 crate 的
//! `Cargo.toml` 写着"这是全部依赖"，为一个请求拉一个 HTTP 客户端 crate
//! 会把那句话变成假的。
//!
//! 它能这么小，是因为它只需要和**一个**服务端说话，而那个服务端的回答
//! 是几行定长文本（`hosts/matchd` 的 `queue`：`addr` / `room` / `seat` / `ticket`，
//! 新的撮合器还多一行 `battle`）。没有 chunked、没有
//! keep-alive、没有重定向、没有 TLS —— 遇到任何一样都是一次响亮的错误，
//! 而不是一次猜测。

use std::io::{Read, Write};
use std::net::TcpStream;
use std::time::Duration;

use sim::golden;

use crate::wire::{NetError, NetResult};

/// 排队排到的东西：去哪、哪个房间、哪个席位、拿什么票、哪一局。
#[derive(Clone, Debug)]
pub struct Queued {
    pub addr: String,
    pub room: u64,
    pub seat: u8,
    pub ticket: Vec<u8>,
    /// 对局号：拿它向 apid 换名册（[`roster`]）。老的撮合器不给这一行时是空的。
    pub battle: String,
}

/// 一局的名册里的一行（[`roster`]）：哪个席位、坐的是谁（0 = bot）、开局那刻戴着的装饰物。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RosterSeat {
    pub seat: u8,
    pub player: u64,
    pub worn: Vec<String>,
}

/// 排队等一局的上限。撮合器等不到人会填 bot（`matchd -fill-after`，默认
/// 10 秒），所以这里等满 5 分钟意味着撮合器坏了，不是没人。
const QUEUE_PATIENCE: Duration = Duration::from_secs(300);

/// 在 `base`（`http://host:port`）排队，直到被凑进一局。
///
/// `who` 是排队的身份：`Who::Session` 给账号模式的撮合器（账号从会话里来，
/// 请求里不报号码），`Who::Account` 给 `-dev` 的撮合器（信任报上来的号码）。
///
/// 请求总带上 `?sim=`（自己的协议版本，[`golden::signature`]）：宿主的版本不一样时
/// 撮合器当场回 426，不用排到房间门口才被拒。
pub fn queue(base: &str, who: &Who) -> NetResult<Queued> {
    let (sim, _) = golden::signature();
    let (path, auth) = match who {
        Who::Session(s) => (
            format!("/v1/queue?sim={sim}"),
            Some(format!("Session {}", hex(s))),
        ),
        Who::Account(a) => (format!("/v1/queue?sim={sim}&account={a}"), None),
    };
    let (status, body) = post(base, &path, auth.as_deref(), QUEUE_PATIENCE)?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "the matchmaker refused ({status}): {}",
            body.trim()
        )));
    }
    parse(&body)
}

/// 排队的身份。
#[derive(Clone, Debug)]
pub enum Who {
    /// 一个会话（`signin` 拿到的）。
    Session(Vec<u8>),
    /// 一个号码 —— 只有 `-dev` 的撮合器收。
    Account(u64),
}

/// 在 gated 以 `dev` 平台登录：返回 player id 和会话。
///
/// 名字只许字母、数字、`-`、`_`：这里不做 URL 编码（只为一个开发平台
/// 写一个编码器不值得），所以不在这个集合里的名字是一次响亮的错误，
/// 而不是一个被悄悄改了字的账号。
pub fn signin(gate: &str, name: &str) -> NetResult<(u64, Vec<u8>)> {
    if name.is_empty()
        || name.len() > 64
        || !name
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    {
        return Err(NetError::Protocol(format!(
            "{name:?}: a dev sign-in name is 1..64 of [A-Za-z0-9_-]"
        )));
    }
    let (status, body) = post(
        gate,
        &format!("/v1/signin?platform=dev&id={name}"),
        None,
        Duration::from_secs(10),
    )?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "the gate refused the sign-in ({status}): {}",
            body.trim()
        )));
    }
    let bad = || NetError::Protocol(format!("the sign-in answer does not parse: {body:?}"));
    let (mut player, mut session) = (None, None);
    for line in body.lines() {
        match line.split_once(' ') {
            Some(("player", v)) => player = v.parse().ok(),
            Some(("session", v)) => session = unhex(v),
            _ => {}
        }
    }
    Ok((player.ok_or_else(bad)?, session.ok_or_else(bad)?))
}

/// 一个玩家在经济服务（`apid`）那边的样子：钱包、等级分、拥有的装饰物。
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Account {
    pub coins: i64,
    pub gems: i64,
    pub mmr: i64,
    pub games: i64,
    pub wins: i64,
    pub cosmetics: Vec<String>,
}

/// 问 `apid` 这个会话的钱包、等级分、装饰物（三次 GET）。
pub fn account(api: &str, session: &[u8]) -> NetResult<Account> {
    let auth = format!("Session {}", hex(session));
    let get = |path: &str| -> NetResult<String> {
        let (status, body) = request("GET", api, path, Some(&auth), "", Duration::from_secs(5))?;
        if status != 200 {
            return Err(NetError::Protocol(format!(
                "{api}{path} answered {status}: {}",
                body.trim()
            )));
        }
        Ok(body)
    };
    let mut a = Account::default();
    for body in [get("/v1/wallet")?, get("/v1/profile")?] {
        for line in body.lines() {
            let Some((k, v)) = line.split_once(' ') else {
                continue;
            };
            let n: i64 = v.trim().parse().unwrap_or(0);
            match k {
                "coins" => a.coins = n,
                "gems" => a.gems = n,
                "mmr" => a.mmr = n,
                "games" => a.games = n,
                "wins" => a.wins = n,
                _ => {}
            }
        }
    }
    a.cosmetics = get("/v1/cosmetics")?
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .map(String::from)
        .collect();
    Ok(a)
}

/// 商城里的一件装饰物（`GET /v1/catalog` 的一行 `id price owned`）。价格是金币。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ShopItem {
    pub id: String,
    pub price: i64,
    pub owned: bool,
}

/// 一个钱包（买完之后 `apid` 回的那两行）。
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Wallet {
    pub coins: i64,
    pub gems: i64,
}

/// 问 `apid` 商城里卖什么（`GET /v1/catalog`），顺序照它给的（按 id 排序）。
pub fn catalog(api: &str, session: &[u8]) -> NetResult<Vec<ShopItem>> {
    let (status, body) = request(
        "GET",
        api,
        "/v1/catalog",
        Some(&format!("Session {}", hex(session))),
        "",
        Duration::from_secs(5),
    )?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "{api}/v1/catalog answered {status}: {}",
            body.trim()
        )));
    }
    let bad = |line: &str| NetError::Protocol(format!("the catalog has a bad line {line:?}"));
    body.lines()
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .map(|line| {
            let mut f = line.split(' ');
            let (id, price, owned) = (
                f.next().ok_or_else(|| bad(line))?,
                f.next().ok_or_else(|| bad(line))?,
                f.next().ok_or_else(|| bad(line))?,
            );
            Ok(ShopItem {
                id: id.to_string(),
                price: price.parse().map_err(|_| bad(line))?,
                owned: match owned {
                    "1" => true,
                    "0" => false,
                    _ => return Err(bad(line)),
                },
            })
        })
        .collect()
}

/// 买一件装饰物：`POST /v1/cosmetic/buy?id=<id>`，`Idempotency-Key` 必填。回买完之后
/// 的钱包。被拒（402 钱不够、409 已经有了、404 不卖）和"这个键用过了"（服务端回
/// `duplicate`，不是钱包）都是带原文的错，不是一个零值钱包。
pub fn buy(api: &str, session: &[u8], id: &str, idem_key: &str) -> NetResult<Wallet> {
    let (status, body) = request(
        "POST",
        api,
        &format!("/v1/cosmetic/buy?id={id}"),
        Some(&format!("Session {}", hex(session))),
        &format!("Idempotency-Key: {idem_key}\r\n"),
        Duration::from_secs(5),
    )?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "{api}/v1/cosmetic/buy?id={id} answered {status}: {}",
            body.trim()
        )));
    }
    let mut w = Wallet::default();
    let mut seen = false;
    for line in body.lines() {
        if let Some((k, v)) = line.split_once(' ') {
            let n: i64 = v.trim().parse().unwrap_or(0);
            match k {
                "coins" => {
                    w.coins = n;
                    seen = true;
                }
                "gems" => w.gems = n,
                _ => {}
            }
        }
    }
    if !seen {
        return Err(NetError::Protocol(format!(
            "{api}/v1/cosmetic/buy?id={id} answered {status} without a wallet: {}",
            body.trim()
        )));
    }
    Ok(w)
}

/// 戴上一件**已经拥有**的装饰物：`POST /v1/cosmetic/wear?id=<id>`，带会话（不扣钱，不要幂等键）。
/// 回戴上的一览（一行一个 id；同一种只戴一件，再戴一件就是换下来）。没买过的（404 not owned）
/// 是带原文的错。
pub fn wear(api: &str, session: &[u8], id: &str) -> NetResult<Vec<String>> {
    let path = format!("/v1/cosmetic/wear?id={id}");
    let (status, body) = request(
        "POST",
        api,
        &path,
        Some(&format!("Session {}", hex(session))),
        "",
        Duration::from_secs(5),
    )?;
    id_lines(api, &path, status, &body)
}

/// 戴着的一览：`GET /v1/cosmetic/worn`，一行一个 id；什么都没戴是空的。
pub fn worn(api: &str, session: &[u8]) -> NetResult<Vec<String>> {
    let (status, body) = request(
        "GET",
        api,
        "/v1/cosmetic/worn",
        Some(&format!("Session {}", hex(session))),
        "",
        Duration::from_secs(5),
    )?;
    id_lines(api, "/v1/cosmetic/worn", status, &body)
}

/// 一行一个 id 的回答：200 读成列表（空行不算），别的状态码是带原文的错。
fn id_lines(api: &str, path: &str, status: u16, body: &str) -> NetResult<Vec<String>> {
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "{api}{path} answered {status}: {}",
            body.trim()
        )));
    }
    Ok(body
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .map(str::to_string)
        .collect())
}

/// 拿一局的名册：`GET /v1/battle/roster?battle=<battle>`，带会话 —— 每个席位坐的是谁、开局那刻
/// 戴着什么（`<席位> <账号> <id,id… 或 ->`，一行一个席位）。不是自己打过的局、或者没有这一局，
/// apid 回 404 —— 这里是带原文的错。对局号在排队那一次的回答里（[`Queued::battle`]）。
pub fn roster(api: &str, session: &[u8], battle: &str) -> NetResult<Vec<RosterSeat>> {
    let path = format!("/v1/battle/roster?battle={battle}");
    let (status, body) = request(
        "GET",
        api,
        &path,
        Some(&format!("Session {}", hex(session))),
        "",
        Duration::from_secs(5),
    )?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "{api}{path} answered {status}: {}",
            body.trim()
        )));
    }
    let bad = |line: &str| NetError::Protocol(format!("the roster has a bad line {line:?}"));
    body.lines()
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .map(|line| {
            let mut f = line.split(' ');
            let (seat, player, worn) = (
                f.next().ok_or_else(|| bad(line))?,
                f.next().ok_or_else(|| bad(line))?,
                f.next().ok_or_else(|| bad(line))?,
            );
            Ok(RosterSeat {
                seat: seat.parse().map_err(|_| bad(line))?,
                player: player.parse().map_err(|_| bad(line))?,
                worn: if worn == "-" {
                    Vec::new()
                } else {
                    worn.split(',')
                        .filter(|s| !s.is_empty())
                        .map(String::from)
                        .collect()
                },
            })
        })
        .collect()
}

/// 拿一局的录像：`GET /v1/replay?battle=<battle>`，`.wrpl` 的字节原样（二进制，不走文本）。
/// 不是自己打过的局、或者没有这一局，apid 回 404 —— 这里是带原文的错。
pub fn fetch_replay(api: &str, session: &[u8], battle: &str) -> NetResult<Vec<u8>> {
    let (status, body) = request_raw(
        "GET",
        api,
        &format!("/v1/replay?battle={battle}"),
        Some(&format!("Session {}", hex(session))),
        "",
        Duration::from_secs(60),
    )?;
    if status != 200 {
        return Err(NetError::Protocol(format!(
            "{api}/v1/replay?battle={battle} answered {status}: {}",
            String::from_utf8_lossy(&body).trim()
        )));
    }
    Ok(body)
}

/// 一次 HTTP/1.0 POST，返回状态码和正文。只认 `http://`。
fn post(
    base: &str,
    path: &str,
    auth: Option<&str>,
    patience: Duration,
) -> NetResult<(u16, String)> {
    request("POST", base, path, auth, "", patience)
}

/// 一次 HTTP/1.0 请求，正文当文本。只认 `http://`，读到对端关连接为止。`extra` 是再加的
/// 请求头（每行以 `\r\n` 结尾，或者空）。
fn request(
    method: &str,
    base: &str,
    path: &str,
    auth: Option<&str>,
    extra: &str,
    patience: Duration,
) -> NetResult<(u16, String)> {
    let (status, body) = request_raw(method, base, path, auth, extra, patience)?;
    Ok((status, String::from_utf8_lossy(&body).to_string()))
}

/// [`request`] 的那一半，正文不经过文本：录像是二进制的。
fn request_raw(
    method: &str,
    base: &str,
    path: &str,
    auth: Option<&str>,
    extra: &str,
    patience: Duration,
) -> NetResult<(u16, Vec<u8>)> {
    let host = base.strip_prefix("http://").ok_or_else(|| {
        NetError::Protocol(format!(
            "{base}: only http:// is spoken here (these are dev services)"
        ))
    })?;
    let host = host.trim_end_matches('/');
    let mut s = TcpStream::connect(host)?;
    s.set_read_timeout(Some(patience))?;
    let auth = auth
        .map(|a| format!("Authorization: {a}\r\n"))
        .unwrap_or_default();
    write!(
        s,
        "{method} {path} HTTP/1.0\r\nHost: {host}\r\n{auth}{extra}Content-Length: 0\r\n\r\n"
    )?;
    let mut raw = Vec::new();
    s.read_to_end(&mut raw)?;
    let cut = raw
        .windows(4)
        .position(|w| w == b"\r\n\r\n")
        .ok_or_else(|| NetError::Protocol(format!("{base}: the answer has no header end")))?;
    let head = String::from_utf8_lossy(&raw[..cut]);
    let status = head
        .lines()
        .next()
        .and_then(|l| l.split_whitespace().nth(1))
        .and_then(|c| c.parse().ok())
        .ok_or_else(|| NetError::Protocol(format!("{base}: no status line")))?;
    Ok((status, raw[cut + 4..].to_vec()))
}

fn hex(b: &[u8]) -> String {
    b.iter().map(|x| format!("{x:02x}")).collect()
}

fn parse(body: &str) -> NetResult<Queued> {
    let bad = |what: &str| NetError::Protocol(format!("the queue answer has a bad {what}"));
    let (mut addr, mut room, mut seat, mut ticket) = (None, None, None, None);
    let mut battle = String::new();
    for line in body.lines() {
        match line.split_once(' ') {
            Some(("addr", v)) => addr = Some(v.to_string()),
            Some(("room", v)) => room = Some(v.parse().map_err(|_| bad("room"))?),
            Some(("seat", v)) => seat = Some(v.parse().map_err(|_| bad("seat"))?),
            Some(("ticket", v)) => ticket = Some(unhex(v).ok_or_else(|| bad("ticket"))?),
            Some(("battle", v)) => battle = v.trim().to_string(),
            _ => {}
        }
    }
    Ok(Queued {
        addr: addr.ok_or_else(|| bad("addr (missing)"))?,
        room: room.ok_or_else(|| bad("room (missing)"))?,
        seat: seat.ok_or_else(|| bad("seat (missing)"))?,
        ticket: ticket.ok_or_else(|| bad("ticket (missing)"))?,
        battle,
    })
}

fn unhex(s: &str) -> Option<Vec<u8>> {
    if !s.len().is_multiple_of(2) {
        return None;
    }
    (0..s.len())
        .step_by(2)
        .map(|i| u8::from_str_radix(s.get(i..i + 2)?, 16).ok())
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_full_answer_parses() {
        let q =
            parse("addr 127.0.0.1:7841\nroom 3\nseat 1\nticket 00ff10\nbattle b1-3-abc\n").unwrap();
        assert_eq!(q.addr, "127.0.0.1:7841");
        assert_eq!((q.room, q.seat), (3, 1));
        assert_eq!(q.ticket, vec![0x00, 0xff, 0x10]);
        assert_eq!(q.battle, "b1-3-abc");
    }

    /// 老的撮合器不带 `battle` 行：照样排得到，只是没有对局号（不换名册）。
    #[test]
    fn an_answer_without_a_battle_still_parses() {
        assert_eq!(
            parse("addr a\nroom 1\nseat 0\nticket 00\n").unwrap().battle,
            ""
        );
    }

    /// `roster` 是 `GET /v1/battle/roster?battle=…`，带会话：一行一个席位 `<席位> <账号> <id,id… 或 ->`，
    /// `-` 读成什么都没戴；不是自己打过的局（404）是带原文的错。
    #[test]
    fn roster_reads_each_seat_or_the_refusal() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut seen = Vec::new();
            for (status, body) in [
                (
                    "200 OK",
                    "0 5 hat_party,grave_cross\n1 0 -\n2 9 skin_gold\n",
                ),
                ("404 Not Found", "no such battle\n"),
            ] {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                seen.push(first.trim().to_string());
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if h.starts_with("Authorization:") {
                        seen.push(h.trim().to_string());
                    }
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                write!(
                    c,
                    "HTTP/1.0 {status}\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                )
                .unwrap();
            }
            seen
        });
        let base = format!("http://{addr}");
        assert_eq!(
            roster(&base, &[0xab, 0x01], "b-1").unwrap(),
            vec![
                RosterSeat {
                    seat: 0,
                    player: 5,
                    worn: vec!["hat_party".into(), "grave_cross".into()],
                },
                RosterSeat {
                    seat: 1,
                    player: 0,
                    worn: Vec::new(),
                },
                RosterSeat {
                    seat: 2,
                    player: 9,
                    worn: vec!["skin_gold".into()],
                },
            ]
        );
        let err = roster(&base, &[0xab, 0x01], "b-2").unwrap_err();
        assert!(
            matches!(&err, NetError::Protocol(m) if m.contains("/v1/battle/roster?battle=b-2") && m.contains("404") && m.contains("no such battle")),
            "{err:?}"
        );
        assert_eq!(
            server.join().unwrap(),
            vec![
                "GET /v1/battle/roster?battle=b-1 HTTP/1.0",
                "Authorization: Session ab01",
                "GET /v1/battle/roster?battle=b-2 HTTP/1.0",
                "Authorization: Session ab01",
            ]
        );
    }

    /// 排队的请求带上自己的协议版本（`?sim=`）：撮合器拿它和宿主的版本比，不一样当场回 426，
    /// 不用排到房间门口才被拒。假的撮合器只记下请求行。
    #[test]
    fn queue_says_which_sim_version_it_speaks() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut lines = Vec::new();
            for _ in 0..2 {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                lines.push(first.trim().to_string());
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                let body = "addr 127.0.0.1:1\nroom 3\nseat 1\nticket 00ff\n";
                write!(
                    c,
                    "HTTP/1.0 200 OK\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                )
                .unwrap();
            }
            lines
        });
        let base = format!("http://{addr}");
        queue(&base, &Who::Session(vec![0xab, 0x01])).unwrap();
        queue(&base, &Who::Account(7)).unwrap();
        let lines = server.join().unwrap();
        let (sim, _) = golden::signature();
        assert!(
            lines[0].contains(&format!("/v1/queue?sim={sim} ")),
            "{}",
            lines[0]
        );
        assert!(
            lines[1].contains(&format!("/v1/queue?sim={sim}&account=7 ")),
            "{}",
            lines[1]
        );
    }

    /// `account` 对着一个假的 apid（本机 TCP，按路径回答三次）：三个接口的回答都被读进来，
    /// 会话以 `Authorization: Session <hex>` 带过去。
    #[test]
    fn account_reads_wallet_profile_and_cosmetics() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut auths = Vec::new();
            for _ in 0..3 {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if let Some(v) = h.strip_prefix("Authorization: ") {
                        auths.push(v.trim().to_string());
                    }
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                let body = if first.contains("/v1/wallet") {
                    "coins 230\ngems 7\n"
                } else if first.contains("/v1/profile") {
                    "mmr 1016\ngames 3\nwins 2\n"
                } else {
                    "hat_party\ngrave_rock\n"
                };
                write!(
                    c,
                    "HTTP/1.0 200 OK\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                )
                .unwrap();
            }
            auths
        });
        let a = account(&format!("http://{addr}"), &[0xab, 0x01]).unwrap();
        assert_eq!(
            a,
            Account {
                coins: 230,
                gems: 7,
                mmr: 1016,
                games: 3,
                wins: 2,
                cosmetics: vec!["hat_party".into(), "grave_rock".into()],
            }
        );
        let auths = server.join().unwrap();
        assert_eq!(
            auths,
            vec!["Session ab01"; 3],
            "every request must carry the session"
        );
    }

    /// `catalog` 读的是 `GET /v1/catalog` 的 `id price owned` 三列：一行一件，顺序照旧，
    /// 已经有了的 `owned` 是 true。
    #[test]
    fn catalog_reads_id_price_and_owned() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let (mut c, _) = l.accept().unwrap();
            let mut r = BufReader::new(c.try_clone().unwrap());
            let mut first = String::new();
            r.read_line(&mut first).unwrap();
            let mut auth = String::new();
            loop {
                let mut h = String::new();
                r.read_line(&mut h).unwrap();
                if let Some(v) = h.strip_prefix("Authorization: ") {
                    auth = v.trim().to_string();
                }
                if h == "\r\n" || h.is_empty() {
                    break;
                }
            }
            let body = "grave_cross 150 0\nhat_party 200 1\nskin_gold 1000 0\n";
            write!(
                c,
                "HTTP/1.0 200 OK\r\nContent-Length: {}\r\n\r\n{body}",
                body.len()
            )
            .unwrap();
            (first, auth)
        });
        let items = catalog(&format!("http://{addr}"), &[0xab, 0x01]).unwrap();
        assert_eq!(
            items,
            vec![
                ShopItem {
                    id: "grave_cross".into(),
                    price: 150,
                    owned: false
                },
                ShopItem {
                    id: "hat_party".into(),
                    price: 200,
                    owned: true
                },
                ShopItem {
                    id: "skin_gold".into(),
                    price: 1000,
                    owned: false
                },
            ]
        );
        let (first, auth) = server.join().unwrap();
        assert!(first.starts_with("GET /v1/catalog "), "{first}");
        assert_eq!(auth, "Session ab01");
    }

    /// `buy` 是 `POST /v1/cosmetic/buy?id=…`，会话和 `Idempotency-Key` 都带过去，回答里的钱包
    /// 读回来；被拒（402 钱不够）是一个带原文的错，不是一个零值钱包。
    #[test]
    fn buy_carries_the_key_and_reads_the_wallet_or_the_refusal() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut seen = Vec::new();
            for (status, body) in [
                ("200 OK", "coins 30\ngems 2\n"),
                ("402 Payment Required", "insufficient balance\n"),
            ] {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                seen.push(first.trim().to_string());
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if h.starts_with("Authorization:") || h.starts_with("Idempotency-Key:") {
                        seen.push(h.trim().to_string());
                    }
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                write!(
                    c,
                    "HTTP/1.0 {status}\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                )
                .unwrap();
            }
            seen
        });
        let base = format!("http://{addr}");
        let w = buy(&base, &[0xab, 0x01], "hat_party", "k1").unwrap();
        assert_eq!(w, Wallet { coins: 30, gems: 2 });
        let err = buy(&base, &[0xab, 0x01], "hat_crown", "k2").unwrap_err();
        assert!(
            matches!(&err, NetError::Protocol(m) if m.contains("/v1/cosmetic/buy?id=hat_crown") && m.contains("402") && m.contains("insufficient balance")),
            "{err:?}"
        );
        let seen = server.join().unwrap();
        assert_eq!(
            seen,
            vec![
                "POST /v1/cosmetic/buy?id=hat_party HTTP/1.0",
                "Authorization: Session ab01",
                "Idempotency-Key: k1",
                "POST /v1/cosmetic/buy?id=hat_crown HTTP/1.0",
                "Authorization: Session ab01",
                "Idempotency-Key: k2",
            ]
        );
    }

    /// `wear` 是 `POST /v1/cosmetic/wear?id=…`、`worn` 是 `GET /v1/cosmetic/worn`：都带会话，回答一行一个
    /// id；什么都没戴是空的；戴一件没有的（404 not owned）是带原文的错。
    #[test]
    fn wear_and_worn_are_one_id_per_line_or_the_refusal() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut seen = Vec::new();
            for (status, body) in [
                ("200 OK", "hat_party\ngrave_cross\n"),
                ("200 OK", "hat_party\ngrave_cross\n"),
                ("404 Not Found", "not owned\n"),
                ("200 OK", ""),
            ] {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                seen.push(first.trim().to_string());
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if h.starts_with("Authorization:") {
                        seen.push(h.trim().to_string());
                    }
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                write!(
                    c,
                    "HTTP/1.0 {status}\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                )
                .unwrap();
            }
            seen
        });
        let base = format!("http://{addr}");
        let s = [0xab, 0x01];
        assert_eq!(
            wear(&base, &s, "hat_party").unwrap(),
            ["hat_party", "grave_cross"]
        );
        assert_eq!(worn(&base, &s).unwrap(), ["hat_party", "grave_cross"]);
        let err = wear(&base, &s, "skin_gold").unwrap_err();
        assert!(
            matches!(&err, NetError::Protocol(m) if m.contains("/v1/cosmetic/wear?id=skin_gold") && m.contains("404") && m.contains("not owned")),
            "{err:?}"
        );
        assert_eq!(worn(&base, &s).unwrap(), Vec::<String>::new());
        let seen = server.join().unwrap();
        assert_eq!(
            seen,
            vec![
                "POST /v1/cosmetic/wear?id=hat_party HTTP/1.0",
                "Authorization: Session ab01",
                "GET /v1/cosmetic/worn HTTP/1.0",
                "Authorization: Session ab01",
                "POST /v1/cosmetic/wear?id=skin_gold HTTP/1.0",
                "Authorization: Session ab01",
                "GET /v1/cosmetic/worn HTTP/1.0",
                "Authorization: Session ab01",
            ]
        );
    }

    /// 回答里没有钱包（同一个幂等键再来一次，服务端回 `duplicate`）就不是钱包：
    /// 一个全是零的钱包会让人以为金币没了。
    #[test]
    fn an_answer_without_a_wallet_is_not_a_wallet() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let (mut c, _) = l.accept().unwrap();
            let mut r = BufReader::new(c.try_clone().unwrap());
            let mut h = String::new();
            loop {
                h.clear();
                r.read_line(&mut h).unwrap();
                if h == "\r\n" || h.is_empty() {
                    break;
                }
            }
            let body = "duplicate\n";
            write!(
                c,
                "HTTP/1.0 200 OK\r\nContent-Length: {}\r\n\r\n{body}",
                body.len()
            )
            .unwrap();
        });
        let err = buy(&format!("http://{addr}"), &[0xab, 0x01], "hat_party", "k1").unwrap_err();
        server.join().unwrap();
        assert!(
            matches!(&err, NetError::Protocol(m) if m.contains("duplicate")),
            "{err:?}"
        );
    }

    /// 录像是二进制的：`GET /v1/replay?battle=…` 的正文字节原样回来（`0x00`、`0xff`、不是 UTF-8 的
    /// 字节序列都不过文本那一关）；不是自己的局（404）是带原文的错。
    #[test]
    fn fetch_replay_returns_the_bytes_or_the_refusal() {
        use std::io::{BufRead, BufReader, Write};
        use std::net::TcpListener;
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = l.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut seen = Vec::new();
            for (status, body) in [
                ("200 OK", &b"WRPL\x00\x01\xff\xfe bytes\r\n\r\ninside"[..]),
                ("404 Not Found", &b"no such battle\n"[..]),
            ] {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut first = String::new();
                r.read_line(&mut first).unwrap();
                seen.push(first.trim().to_string());
                loop {
                    let mut h = String::new();
                    r.read_line(&mut h).unwrap();
                    if h == "\r\n" || h.is_empty() {
                        break;
                    }
                }
                write!(
                    c,
                    "HTTP/1.0 {status}\r\nContent-Type: application/octet-stream\r\nContent-Length: {}\r\n\r\n",
                    body.len()
                )
                .unwrap();
                c.write_all(body).unwrap();
            }
            seen
        });
        let base = format!("http://{addr}");
        let bytes = fetch_replay(&base, &[0xab, 0x01], "b-1").unwrap();
        assert_eq!(bytes, b"WRPL\x00\x01\xff\xfe bytes\r\n\r\ninside");
        let err = fetch_replay(&base, &[0xab, 0x01], "b-2").unwrap_err();
        assert!(
            matches!(&err, NetError::Protocol(m) if m.contains("/v1/replay?battle=b-2") && m.contains("404") && m.contains("no such battle")),
            "{err:?}"
        );
        assert_eq!(
            server.join().unwrap(),
            vec![
                "GET /v1/replay?battle=b-1 HTTP/1.0",
                "GET /v1/replay?battle=b-2 HTTP/1.0"
            ]
        );
    }

    /// 少一行就是错，不是一个零值：一个 `seat` 行丢了的回答被解成
    /// "席位 0"的那天，两个人会去抢同一个座位。
    #[test]
    fn a_missing_line_is_an_error() {
        assert!(parse("addr a\nroom 3\nticket 00\n").is_err());
        assert!(parse("addr a\nroom 3\nseat 1\nticket 0\n").is_err());
        assert!(parse("addr a\nroom x\nseat 1\nticket 00\n").is_err());
    }

    /// 名字在**连网之前**就被查：这里不做 URL 编码，所以一个带空格或 `&`
    /// 的名字必须是一次响亮的错误，而不是一个被悄悄截断成另一个人的账号。
    /// 端口 1 上没有任何东西 —— 走到连网那一步的话，错误会是"连不上"。
    #[test]
    fn a_name_that_would_need_escaping_is_refused_before_dialing() {
        for bad in ["", "a b", "alice&account=12", "名字", &"x".repeat(65)] {
            match signin("http://127.0.0.1:1", bad) {
                Err(NetError::Protocol(m)) => assert!(m.contains("sign-in name"), "{bad:?}: {m}"),
                other => panic!("{bad:?} gave {other:?}, want a refusal before dialing"),
            }
        }
    }
}
