//! 在 `matchd` 排队（M5 第二刀）。
//!
//! **只用 std**：一次 HTTP/1.0 的 POST，读到对端关连接为止。这个 crate 的
//! `Cargo.toml` 写着"这是全部依赖"，为一个请求拉一个 HTTP 客户端 crate
//! 会把那句话变成假的。
//!
//! 它能这么小，是因为它只需要和**一个**服务端说话，而那个服务端的回答
//! 是四行定长文本（`hosts/matchd` 的 `queue`）。没有 chunked、没有
//! keep-alive、没有重定向、没有 TLS —— 遇到任何一样都是一次响亮的错误，
//! 而不是一次猜测。

use std::io::{Read, Write};
use std::net::TcpStream;
use std::time::Duration;

use crate::wire::{NetError, NetResult};

/// 排队排到的东西：去哪、哪个房间、哪个席位、拿什么票。
#[derive(Clone, Debug)]
pub struct Queued {
    pub addr: String,
    pub room: u64,
    pub seat: u8,
    pub ticket: Vec<u8>,
}

/// 排队等一局的上限。撮合器等不到人会填 bot（`matchd -fill-after`，默认
/// 10 秒），所以这里等满 5 分钟意味着撮合器坏了，不是没人。
const QUEUE_PATIENCE: Duration = Duration::from_secs(300);

/// 在 `base`（`http://host:port`）以 `account` 的身份排队，直到被凑进一局。
pub fn queue(base: &str, account: u64) -> NetResult<Queued> {
    let host = base.strip_prefix("http://").ok_or_else(|| {
        NetError::Protocol(format!(
            "{base}: only http:// is spoken here (the matchmaker is a dev service)"
        ))
    })?;
    let host = host.trim_end_matches('/');
    let mut s = TcpStream::connect(host)?;
    s.set_read_timeout(Some(QUEUE_PATIENCE))?;
    write!(
        s,
        "POST /v1/queue?account={account} HTTP/1.0\r\nHost: {host}\r\nContent-Length: 0\r\n\r\n"
    )?;
    let mut raw = Vec::new();
    s.read_to_end(&mut raw)?;
    let text = String::from_utf8_lossy(&raw);

    let (head, body) = text
        .split_once("\r\n\r\n")
        .ok_or_else(|| NetError::Protocol("the matchmaker's answer has no header end".into()))?;
    let status = head.lines().next().unwrap_or("");
    if status.split_whitespace().nth(1) != Some("200") {
        return Err(NetError::Protocol(format!(
            "the matchmaker refused: {status}  {}",
            body.trim()
        )));
    }
    parse(body)
}

fn parse(body: &str) -> NetResult<Queued> {
    let bad = |what: &str| NetError::Protocol(format!("the queue answer has a bad {what}"));
    let (mut addr, mut room, mut seat, mut ticket) = (None, None, None, None);
    for line in body.lines() {
        match line.split_once(' ') {
            Some(("addr", v)) => addr = Some(v.to_string()),
            Some(("room", v)) => room = Some(v.parse().map_err(|_| bad("room"))?),
            Some(("seat", v)) => seat = Some(v.parse().map_err(|_| bad("seat"))?),
            Some(("ticket", v)) => ticket = Some(unhex(v).ok_or_else(|| bad("ticket"))?),
            _ => {}
        }
    }
    Ok(Queued {
        addr: addr.ok_or_else(|| bad("addr (missing)"))?,
        room: room.ok_or_else(|| bad("room (missing)"))?,
        seat: seat.ok_or_else(|| bad("seat (missing)"))?,
        ticket: ticket.ok_or_else(|| bad("ticket (missing)"))?,
    })
}

fn unhex(s: &str) -> Option<Vec<u8>> {
    if s.len() % 2 != 0 {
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
        let q = parse("addr 127.0.0.1:7841\nroom 3\nseat 1\nticket 00ff10\n").unwrap();
        assert_eq!(q.addr, "127.0.0.1:7841");
        assert_eq!((q.room, q.seat), (3, 1));
        assert_eq!(q.ticket, vec![0x00, 0xff, 0x10]);
    }

    /// 少一行就是错，不是一个零值：一个 `seat` 行丢了的回答被解成
    /// "席位 0"的那天，两个人会去抢同一个座位。
    #[test]
    fn a_missing_line_is_an_error() {
        assert!(parse("addr a\nroom 3\nticket 00\n").is_err());
        assert!(parse("addr a\nroom 3\nseat 1\nticket 0\n").is_err());
        assert!(parse("addr a\nroom x\nseat 1\nticket 00\n").is_err());
    }
}
