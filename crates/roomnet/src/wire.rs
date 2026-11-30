//! 线格式：信封、拒绝原因、数据平面那十种消息，**Rust 那一份**。
//!
//! ## 这个模块和 `core/wire` + `worms/msg.go` 是什么关系
//!
//! 它们是同一份协议的两份独立实现。Go 那边分两层（`core/wire` 不知道
//! 虫子，`worms/msg.go` 知道），这里也分两层 —— 但分在**函数**上而不是
//! crate 上：信封那几个函数（[`encode_frame`] / [`parse_frame`]）不认识
//! 任何一种消息，消息那几个只认识自己那几十个字节。
//!
//! 两份实现本身就是一道闸：一个只有一份实现的协议，"收端和发端理解
//! 一致"是**定义**而不是性质 —— 它永远成立，也因此什么都没说。
//!
//! ## 需要手抄的只有宿主侧那几条消息
//!
//! `InputFrame` / `SimSpec` / `State` 都是 `Pod`，所以线路上的字节就是
//! `bytemuck::bytes_of(..)`，**没有翻译层**（§5.4）。Go 宿主要手抄那
//! 20 个字节的布局（于是有 `roomd -sizes` 那道运行时闸），这里不用：
//! 尺寸由 [`crate`] 顶上那几条编译期断言守着。
//!
//! 手抄的是 `Hello` / `Welcome` / `Confirm` / `HashReport` / `Snapshot` /
//! `Bye` / `Reject` —— 它们不在 `sim` 里，它们是宿主之间的事。
//!
//! ## `_pad` 在收端校验是零
//!
//! 不校验的话那几个字节就是一条**安静的将来不兼容通道**：哪天有人往
//! 里塞了东西，这边会把它原样算进哈希，而没有任何一次失败指向这件事
//! （`worms/msg.go` 的 `PadIsZero` 讲的是同一件事）。

use std::fmt;
use std::io::{self, Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::time::{Duration, Instant};

use sim::InputFrame;

// ── 信封（`core/wire/envelope.go` 的对侧）───────────────────────

/// 信封里**不含长度前缀**的那几个字节：`channel u8 + type u8 + flags u16`。
pub const ENVELOPE_BYTES: usize = 4;

/// 长度前缀。§5.4 画的信封没有它 —— 那个草图假设了 WebSocket（自带
/// 消息边界）。TCP 不带，所以这里多 4 个字节。
pub const LEN_BYTES: usize = 4;

/// 一帧的上限，含信封、不含长度前缀。和 Go 侧**同一个数**。
///
/// 它的用途是让一个坏的长度字段立刻被拒，不是精确卡住最大消息：
/// 没有上限的话，一个被改成 `0xFFFFFFFF` 的长度前缀会让这边替对端
/// 分配 4 GiB。
pub const MAX_FRAME_BYTES: usize = 1 << 20;

/// 数据平面：载荷就是 `Pod` 结构体的字节。
pub const CHAN_DATA: u8 = 0;

/// 控制平面（protobuf）。**这一刀连发都不发**，收到也当协议错 ——
/// 「忽略未知 channel」会让一个以为自己在用控制平面的对端安静地
/// 什么都收不到。
pub const CHAN_CONTROL: u8 = 1;

/// 数据平面的消息类型。
///
/// **数值永不复用、永不重排**（和 `sim::EventKind` 同一条规矩）。
/// 这张表和 `core/wire/envelope.go:79` 逐个对得上。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
#[repr(u8)]
pub enum MsgType {
    /// C→S 握手
    Hello = 0x01,
    /// S→C 开局契约
    Welcome = 0x02,
    /// C→S 一条意图
    Intent = 0x03,
    /// S→C 确认窗口 + 这一窗口定下的权威帧
    Confirm = 0x04,
    /// S→C 某个 tick 的总哈希 + 分段哈希
    TurnHash = 0x05,
    /// C→S 同上，反方向
    HashReport = 0x06,
    /// S→C `State` 的原始字节
    Snapshot = 0x07,
    /// S→C 这一局结束了
    Bye = 0x08,
    /// S→C 这条消息被拒绝了，原因是
    Reject = 0x09,
    /// C→S 我装完了，可以开局
    Ready = 0x0A,
    /// C→S 一张票（gate 签的 104 个字节），在 `Hello` 之前发一次。
    /// 这个 crate **不验它**，只转发 —— 验签是房间的事
    /// （`core/wire/ticket.go`），而验签要一个密码学 crate。
    Auth = 0x0B,
}

impl MsgType {
    /// 一个坏字节是一个诊断，不是一次崩溃（`EventKind::from_u8` 的对应物）。
    pub const fn from_u8(t: u8) -> Option<MsgType> {
        match t {
            0x01 => Some(MsgType::Hello),
            0x02 => Some(MsgType::Welcome),
            0x03 => Some(MsgType::Intent),
            0x04 => Some(MsgType::Confirm),
            0x05 => Some(MsgType::TurnHash),
            0x06 => Some(MsgType::HashReport),
            0x07 => Some(MsgType::Snapshot),
            0x08 => Some(MsgType::Bye),
            0x09 => Some(MsgType::Reject),
            0x0A => Some(MsgType::Ready),
            0x0B => Some(MsgType::Auth),
            _ => None,
        }
    }

    /// 名字。**不进 `loc`** —— 它是协议词，翻译它只会让日志和代码对不上。
    pub const fn name(self) -> &'static str {
        match self {
            MsgType::Hello => "Hello",
            MsgType::Welcome => "Welcome",
            MsgType::Intent => "Intent",
            MsgType::Confirm => "Confirm",
            MsgType::TurnHash => "TurnHash",
            MsgType::HashReport => "HashReport",
            MsgType::Snapshot => "Snapshot",
            MsgType::Bye => "Bye",
            MsgType::Reject => "Reject",
            MsgType::Ready => "Ready",
            MsgType::Auth => "Auth",
        }
    }
}

impl fmt::Display for MsgType {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.name())
    }
}

/// 一次拒绝的原因（`core/wire/reject.go` 的对侧）。
///
/// 存的是原始字节而不是一个枚举：一个**没见过**的原因码要能被原样
/// 印出来。抄这张表的症状是把"版本不对，去更新"印成"你不是这个席位"
/// —— 让人往完全错误的方向查一天，所以未知值绝不能被折叠掉。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub struct RejectReason(pub u8);

impl RejectReason {
    /// 宿主认识的那十九个。不认识的返回 `None`。
    pub const fn name(self) -> Option<&'static str> {
        match self.0 {
            0 => Some("None"),
            1 => Some("VersionSkew"),
            2 => Some("BehaviorSkew"),
            3 => Some("BadChannel"),
            4 => Some("BadFlags"),
            5 => Some("BadLength"),
            6 => Some("BadType"),
            7 => Some("BadStamp"),
            8 => Some("NotYourSeat"),
            9 => Some("BadIntent"),
            10 => Some("PadNotZero"),
            11 => Some("SeatTaken"),
            12 => Some("NoSuchRoom"),
            13 => Some("NotReady"),
            14 => Some("Flooded"),
            15 => Some("NoTicket"),
            16 => Some("BadTicket"),
            17 => Some("TicketExpired"),
            18 => Some("TicketScope"),
            _ => None,
        }
    }

    /// 这次拒绝之后那条连接还能不能用。
    ///
    /// 分两类是因为两类的处理方式不同：握手级的（版本、席位、房间号）
    /// 说明这条连接从一开始就不该存在；消息级的说明连接是好的、这一条
    /// 消息不是，而**这一局必须照样打完**。
    pub const fn fatal(self) -> bool {
        matches!(self.0, 1 | 2 | 11 | 12 | 3 | 4 | 14 | 15..=18)
    }
}

impl fmt::Display for RejectReason {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self.name() {
            Some(s) => f.write_str(s),
            None => write!(f, "reject[{}]", self.0),
        }
    }
}

/// 一条划好界的消息。
///
/// `payload` 是**拥有**的，不像 Go 那边指向读缓冲。代价是每条消息一次
/// 分配（`Confirm` 是几十个字节、一局几百条），换来的是调用方不用管
/// "这块缓冲什么时候被下一次读覆盖"。Go 那边不这么做是因为它要同时
/// 服务很多房间；一个客户端只有一条连接。
#[derive(Clone, Debug)]
pub struct Frame {
    pub channel: u8,
    pub typ: u8,
    pub flags: u16,
    pub payload: Vec<u8>,
}

// ── 错误 ────────────────────────────────────────────────────────

/// 这条连接上出的事。
#[derive(Debug)]
pub enum NetError {
    Io(io::Error),
    /// 对端关掉了连接，而手里还没有一条完整消息。
    Closed,
    /// 对端发来的字节不符合协议。**不尝试跳过几个字节再继续**：
    /// 一条流上的边界坏了一次，之后每一个边界都是猜的。
    Protocol(String),
    /// 握手被服务端拒绝。单独一个变体，因为调用方对它的处理不同 ——
    /// 这是 §5.6 要的那一次响亮失败，退出码 2，而不是一局跑坏了。
    Refused(RejectReason),
}

impl fmt::Display for NetError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            NetError::Io(e) => write!(f, "{e}"),
            NetError::Closed => f.write_str("the peer closed the connection"),
            NetError::Protocol(s) => f.write_str(s),
            NetError::Refused(r) => write!(f, "the room refused the handshake: {r}"),
        }
    }
}

impl std::error::Error for NetError {}

impl From<io::Error> for NetError {
    fn from(e: io::Error) -> NetError {
        NetError::Io(e)
    }
}

pub type NetResult<T> = Result<T, NetError>;

fn protocol<T>(msg: String) -> NetResult<T> {
    Err(NetError::Protocol(msg))
}

// ── 信封的编解码（纯函数，不碰 socket）─────────────────────────

/// 把一帧追加到 `dst` 上（含长度前缀）。
pub fn encode_frame(dst: &mut Vec<u8>, channel: u8, typ: MsgType, flags: u16, payload: &[u8]) {
    let n = (ENVELOPE_BYTES + payload.len()) as u32;
    dst.extend_from_slice(&n.to_le_bytes());
    dst.push(channel);
    dst.push(typ as u8);
    dst.extend_from_slice(&flags.to_le_bytes());
    dst.extend_from_slice(payload);
}

/// 从 `buf` 的开头解一帧，返回它和吃掉的字节数。
///
/// `Ok(None)` = 手里还只有半条消息，再读一点。这是非阻塞那条路径的
/// 全部：窗口不能阻塞在一次 read 上（§9.5 —— 一帧画面是 16 毫秒）。
pub fn parse_frame(buf: &[u8]) -> NetResult<Option<(Frame, usize)>> {
    if buf.len() < LEN_BYTES {
        return Ok(None);
    }
    let n = u32::from_le_bytes([buf[0], buf[1], buf[2], buf[3]]) as usize;
    if !(ENVELOPE_BYTES..=MAX_FRAME_BYTES).contains(&n) {
        return protocol(format!(
            "a frame length of {n} is not in [{ENVELOPE_BYTES}, {MAX_FRAME_BYTES}]"
        ));
    }
    if buf.len() < LEN_BYTES + n {
        return Ok(None);
    }
    let body = &buf[LEN_BYTES..LEN_BYTES + n];
    let f = Frame {
        channel: body[0],
        typ: body[1],
        flags: u16::from_le_bytes([body[2], body[3]]),
        payload: body[ENVELOPE_BYTES..].to_vec(),
    };
    Ok(Some((f, LEN_BYTES + n)))
}

// ── 载荷（`worms/msg.go` 的对侧）───────────────────────────────

/// §5.1 那 20 个字节。
pub const INPUT_FRAME_BYTES: usize = 20;
/// 开局契约（§6.4）。
pub const SPEC_BYTES: usize = 24;
/// `01 Hello` 的载荷长度。
pub const HELLO_BYTES: usize = 32;
/// 内容（武器表 + 规则表，`sim::content::Content`）。
pub const CONTENT_BYTES: usize = 320;
/// `02 Welcome` 的载荷长度：头 16 + 开局契约 + 内容。
pub const WELCOME_BYTES: usize = 16 + SPEC_BYTES + CONTENT_BYTES;
/// `04 Confirm` 的头：`{upto u32, count u16, _pad u16}`。
pub const CONFIRM_HEADER_BYTES: usize = 8;
/// `05 TurnHash` / `06 HashReport` 的头。**两个方向同一个布局。**
pub const HASH_HEADER_BYTES: usize = 16;
/// `07 Snapshot` 的头：`{tick u32, len u32}`。
pub const SNAPSHOT_HEADER_BYTES: usize = 8;
/// `08 Bye`：`{reason u8, _pad[3], winner i32}`。
pub const BYE_BYTES: usize = 8;
/// `09 Reject`：`{reason u8, _pad[3]}`。
pub const REJECT_BYTES: usize = 4;

#[inline]
fn u16at(b: &[u8], off: usize) -> u16 {
    u16::from_le_bytes([b[off], b[off + 1]])
}

#[inline]
fn u32at(b: &[u8], off: usize) -> u32 {
    u32::from_le_bytes([b[off], b[off + 1], b[off + 2], b[off + 3]])
}

#[inline]
fn u64at(b: &[u8], off: usize) -> u64 {
    let mut v = [0u8; 8];
    v.copy_from_slice(&b[off..off + 8]);
    u64::from_le_bytes(v)
}

fn want_len(what: &str, got: usize, want: usize) -> NetResult<()> {
    if got != want {
        return protocol(format!("a {what} is {got} bytes, want {want}"));
    }
    Ok(())
}

/// 握手。
///
/// 它**同时**带版本号和行为哈希：版本号说"协议变了"，哈希说"物理变了"，
/// 两件事互不蕴含（`golden.rs:161` —— 改一个常量能让行为变而版本号不变）。
/// 这里是唯一一次响亮的握手失败机会（§5.6）。
#[derive(Copy, Clone, Debug)]
pub struct Hello {
    pub sim_version: u32,
    pub behavior_hash: u64,
    pub room: u64,
    pub seat: u8,
    /// `> 0` = 这是一次重连。**这一刀的 Rust 客户端永远填 0**
    /// （重连的编排由 `roomcli` 那道闸覆盖）。
    pub have_tick: u32,
}

impl Hello {
    pub fn encode(&self) -> [u8; HELLO_BYTES] {
        let mut b = [0u8; HELLO_BYTES];
        b[0..4].copy_from_slice(&self.sim_version.to_le_bytes());
        // b[4..8] 是 `_pad`，留零。
        b[8..16].copy_from_slice(&self.behavior_hash.to_le_bytes());
        b[16..24].copy_from_slice(&self.room.to_le_bytes());
        b[24] = self.seat;
        // b[25..28] 是 `_pad`，留零。
        b[28..32].copy_from_slice(&self.have_tick.to_le_bytes());
        b
    }

    pub fn decode(b: &[u8]) -> NetResult<Hello> {
        want_len("Hello", b.len(), HELLO_BYTES)?;
        if u32at(b, 4) != 0 || b[25] != 0 || b[26] != 0 || b[27] != 0 {
            return protocol("a Hello has a non-zero pad".into());
        }
        Ok(Hello {
            sim_version: u32at(b, 0),
            behavior_hash: u64at(b, 8),
            room: u64at(b, 16),
            seat: b[24],
            have_tick: u32at(b, 28),
        })
    }
}

/// 开局契约交给客户端的那一份。
///
/// 客户端**不自己拼** spec：收到的 24 个字节原样喂给 `State::init`
/// （§6.4）。自己拼出来的那份和服务端差一个字节的症状就是整局不同步。
#[derive(Copy, Clone, Debug)]
pub struct Welcome {
    pub seat: u8,
    pub start_tick: u32,
    pub map_seed: u64,
    pub spec: [u8; SPEC_BYTES],
    /// 这一局的内容（武器表 + 规则表），服务端定、原样装（`sim::content`）。
    pub content: [u8; CONTENT_BYTES],
}

impl Welcome {
    pub fn encode(&self) -> [u8; WELCOME_BYTES] {
        let mut b = [0u8; WELCOME_BYTES];
        b[0] = self.seat;
        b[4..8].copy_from_slice(&self.start_tick.to_le_bytes());
        b[8..16].copy_from_slice(&self.map_seed.to_le_bytes());
        b[16..16 + SPEC_BYTES].copy_from_slice(&self.spec);
        b[16 + SPEC_BYTES..].copy_from_slice(&self.content);
        b
    }

    pub fn decode(b: &[u8]) -> NetResult<Welcome> {
        want_len("Welcome", b.len(), WELCOME_BYTES)?;
        if b[1] != 0 || b[2] != 0 || b[3] != 0 {
            return protocol("a Welcome has a non-zero pad".into());
        }
        let mut spec = [0u8; SPEC_BYTES];
        spec.copy_from_slice(&b[16..16 + SPEC_BYTES]);
        let mut content = [0u8; CONTENT_BYTES];
        content.copy_from_slice(&b[16 + SPEC_BYTES..]);
        Ok(Welcome {
            seat: b[0],
            start_tick: u32at(b, 4),
            map_seed: u64at(b, 8),
            spec,
            content,
        })
    }
}

/// 一条 `Confirm`：许可 + 这一窗口定下来的权威帧。
#[derive(Clone, Debug)]
pub struct Confirm {
    /// 客户端只许 step 到这个 tick（含）。
    pub upto: u32,
    /// 帧**可以带着超过 `upto` 的 tick**：`upto` 是一个许可，帧是一批
    /// 事实。所以收端按帧自己的 tick 入桶，不看 `upto`。
    pub frames: Vec<InputFrame>,
}

impl Confirm {
    pub fn encode(&self) -> Vec<u8> {
        let mut b =
            Vec::with_capacity(CONFIRM_HEADER_BYTES + self.frames.len() * INPUT_FRAME_BYTES);
        b.extend_from_slice(&self.upto.to_le_bytes());
        b.extend_from_slice(&(self.frames.len() as u16).to_le_bytes());
        b.extend_from_slice(&0u16.to_le_bytes());
        for f in &self.frames {
            b.extend_from_slice(bytemuck::bytes_of(f));
        }
        b
    }

    pub fn decode(b: &[u8]) -> NetResult<Confirm> {
        if b.len() < CONFIRM_HEADER_BYTES {
            return protocol(format!(
                "a Confirm is {} bytes, the header alone is {CONFIRM_HEADER_BYTES}",
                b.len()
            ));
        }
        if u16at(b, 6) != 0 {
            return protocol("a Confirm has a non-zero pad".into());
        }
        let n = u16at(b, 4) as usize;
        // 长度和 count 必须互相对得上。只信其中一个的那天，一条被截断的
        // 消息会变成一次"少了几帧"的不同步，而不是一次解码失败。
        if b.len() != CONFIRM_HEADER_BYTES + n * INPUT_FRAME_BYTES {
            return protocol(format!(
                "a Confirm says {n} frames but carries {} bytes",
                b.len() - CONFIRM_HEADER_BYTES
            ));
        }
        let mut frames = Vec::with_capacity(n);
        for i in 0..n {
            let off = CONFIRM_HEADER_BYTES + i * INPUT_FRAME_BYTES;
            frames.push(decode_input_frame(&b[off..off + INPUT_FRAME_BYTES])?);
        }
        Ok(Confirm {
            upto: u32at(b, 0),
            frames,
        })
    }
}

/// 一帧权威输入。
///
/// `bytemuck::pod_read_unaligned` 而不是 `from_bytes`：读缓冲里的
/// 偏移是任意的，而 `from_bytes` 要求对齐。
pub fn decode_input_frame(b: &[u8]) -> NetResult<InputFrame> {
    want_len("InputFrame", b.len(), INPUT_FRAME_BYTES)?;
    // `_pad` 进哈希（`input.rs:71`），所以非零不是洁癖问题：两边对那
    // 四个字节的理解不同就是一次分叉。
    if b[16] | b[17] | b[18] | b[19] != 0 {
        return protocol("an authoritative frame has a non-zero pad".into());
    }
    Ok(bytemuck::pod_read_unaligned::<InputFrame>(b))
}

/// 某个 tick 的总哈希 + 分段哈希。`TurnHash` 和 `HashReport` 同一个布局。
///
/// 带分段是因为 `-drop-frame` 那道闸要求"报出分叉的 tick **和分段名**"：
/// 只有总哈希的话，一次分叉的全部信息就是"散了"。
#[derive(Clone, Debug)]
pub struct HashReport {
    pub tick: u32,
    pub hash: u64,
    pub segs: Vec<u64>,
}

impl HashReport {
    pub fn encode(&self) -> Vec<u8> {
        let mut b = Vec::with_capacity(HASH_HEADER_BYTES + 8 * self.segs.len());
        b.extend_from_slice(&self.tick.to_le_bytes());
        b.extend_from_slice(&(self.segs.len() as u16).to_le_bytes());
        b.extend_from_slice(&0u16.to_le_bytes());
        b.extend_from_slice(&self.hash.to_le_bytes());
        for s in &self.segs {
            b.extend_from_slice(&s.to_le_bytes());
        }
        b
    }

    pub fn decode(b: &[u8]) -> NetResult<HashReport> {
        if b.len() < HASH_HEADER_BYTES {
            return protocol(format!(
                "a hash report is {} bytes, the header alone is {HASH_HEADER_BYTES}",
                b.len()
            ));
        }
        if u16at(b, 6) != 0 {
            return protocol("a hash report has a non-zero pad".into());
        }
        let n = u16at(b, 4) as usize;
        if b.len() != HASH_HEADER_BYTES + 8 * n {
            return protocol(format!(
                "a hash report says {n} segments but carries {} bytes",
                b.len() - HASH_HEADER_BYTES
            ));
        }
        let segs = (0..n)
            .map(|i| u64at(b, HASH_HEADER_BYTES + 8 * i))
            .collect();
        Ok(HashReport {
            tick: u32at(b, 0),
            hash: u64at(b, 8),
            segs,
        })
    }
}

/// 一条快照的头解出来之后指向载荷里那一段 `State` 字节。
///
/// 531,248 个字节原样发，**不压缩**（§5.4）：一局只发几次，不在热路径上。
pub fn decode_snapshot(b: &[u8]) -> NetResult<(u32, &[u8])> {
    if b.len() < SNAPSHOT_HEADER_BYTES {
        return protocol(format!(
            "a Snapshot is {} bytes, the header alone is {SNAPSHOT_HEADER_BYTES}",
            b.len()
        ));
    }
    let n = u32at(b, 4) as usize;
    if b.len() != SNAPSHOT_HEADER_BYTES + n {
        return protocol(format!(
            "a Snapshot says {n} bytes but carries {}",
            b.len() - SNAPSHOT_HEADER_BYTES
        ));
    }
    Ok((u32at(b, 0), &b[SNAPSHOT_HEADER_BYTES..]))
}

/// 这一局结束了。`winner = -1` 是平局。
#[derive(Copy, Clone, Debug)]
pub struct Bye {
    pub timeout: bool,
    pub winner: i32,
}

impl Bye {
    pub fn encode(&self) -> [u8; BYE_BYTES] {
        let mut b = [0u8; BYE_BYTES];
        b[0] = u8::from(self.timeout);
        b[4..8].copy_from_slice(&self.winner.to_le_bytes());
        b
    }

    pub fn decode(b: &[u8]) -> NetResult<Bye> {
        want_len("Bye", b.len(), BYE_BYTES)?;
        if b[1] != 0 || b[2] != 0 || b[3] != 0 {
            return protocol("a Bye has a non-zero pad".into());
        }
        Ok(Bye {
            timeout: b[0] != 0,
            winner: u32at(b, 4) as i32,
        })
    }
}

/// 一条 `Reject`。
pub fn decode_reject(b: &[u8]) -> NetResult<RejectReason> {
    want_len("Reject", b.len(), REJECT_BYTES)?;
    if b[1] | b[2] | b[3] != 0 {
        return protocol("a Reject has a non-zero pad".into());
    }
    Ok(RejectReason(b[0]))
}

// ── 一条连接 ────────────────────────────────────────────────────

/// 读缓冲每次向内核要多少。
///
/// 64 KiB：最大的那条消息是 531 KB 的快照，4 KiB 的话那一条要 130 次
/// 系统调用。这个数不进任何断言。
const CHUNK: usize = 64 * 1024;

/// 一次 `send` 最多等多久。
///
/// **发不出去就等，不丢** —— 丢一条意图是一次安静的分叉，而等一下是
/// 一次看得见的卡顿。但不是无限等：对端真挂了的时候这边要能说出话来。
const SEND_PATIENCE: Duration = Duration::from_secs(10);

/// 一条 TCP 连接上的分帧。
///
/// socket 是**非阻塞**的，于是 [`Link::poll`] 永远立刻返回 —— 两种模式
/// 共用这一条路径：窗口不能阻塞在 read 上，而 `room-check` 1 毫秒轮询
/// 一次对一局 7.5 秒的对战完全够。
#[derive(Debug)]
pub struct Link {
    stream: TcpStream,
    /// 累积缓冲。一条消息可能分几次到，也可能几条一起到。
    buf: Vec<u8>,
    /// 已经被解掉的前缀长度。攒够一批再一次性搬，不是每条消息
    /// `drain(0..n)` 一次 —— 快照那 531 KB 不该被反复搬。
    read: usize,
    eof: bool,
    /// 每次向内核要的那一块，复用。64 KiB 放在堆上而不是栈上。
    chunk: Box<[u8]>,
    out: Vec<u8>,
}

impl Link {
    /// 连上去。`attempts` 次重试只针对"连接被拒"（服务端还没起来）——
    /// 闸表里服务端先起、客户端后起，而一次赛跑失败长得和一次真失败
    /// 一模一样。
    pub fn connect(addr: &str, timeout: Duration, attempts: u32) -> NetResult<Link> {
        let resolved = addr
            .to_socket_addrs()
            .map_err(NetError::Io)?
            .next()
            .ok_or_else(|| NetError::Protocol(format!("cannot resolve {addr}")))?;
        let mut last: Option<io::Error> = None;
        for i in 0..attempts.max(1) {
            if i > 0 {
                std::thread::sleep(Duration::from_millis(150));
            }
            match TcpStream::connect_timeout(&resolved, timeout) {
                Ok(stream) => {
                    // Nagle 会把一条 20 字节的意图压到下一次 ACK 之后 ——
                    // 锁步下那是直接的延迟。服务端那边同样设（`core/wire`）。
                    stream.set_nodelay(true)?;
                    stream.set_nonblocking(true)?;
                    return Ok(Link {
                        stream,
                        buf: Vec::with_capacity(CHUNK),
                        read: 0,
                        eof: false,
                        chunk: vec![0u8; CHUNK].into_boxed_slice(),
                        out: Vec::with_capacity(256),
                    });
                }
                Err(e) => last = Some(e),
            }
        }
        Err(NetError::Io(last.unwrap_or_else(|| {
            io::Error::new(
                io::ErrorKind::NotConnected,
                "no connection attempt was made",
            )
        })))
    }

    /// 发一条消息。
    pub fn send(&mut self, typ: MsgType, payload: &[u8]) -> NetResult<()> {
        self.out.clear();
        encode_frame(&mut self.out, CHAN_DATA, typ, 0, payload);
        let mut off = 0;
        let deadline = Instant::now() + SEND_PATIENCE;
        while off < self.out.len() {
            match self.stream.write(&self.out[off..]) {
                Ok(0) => return Err(NetError::Closed),
                Ok(n) => off += n,
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                    if Instant::now() > deadline {
                        return protocol(format!(
                            "a {typ} could not be sent in {:?} — the peer is not reading",
                            SEND_PATIENCE
                        ));
                    }
                    std::thread::sleep(Duration::from_millis(1));
                }
                Err(e) => return Err(NetError::Io(e)),
            }
        }
        Ok(())
    }

    /// 等一条完整消息，最多等 `timeout`。
    ///
    /// **只在握手上用**：那一刻没有画面要画，也没有别的事可做，而
    /// "服务端一直不回 `Welcome`" 必须变成一次说得出话的失败而不是一个
    /// 永远转的循环。局中走 [`Link::poll`]。
    pub fn recv(&mut self, timeout: Duration) -> NetResult<Frame> {
        let deadline = Instant::now() + timeout;
        loop {
            if let Some(f) = self.poll()? {
                return Ok(f);
            }
            if Instant::now() > deadline {
                return protocol(format!("the peer sent nothing in {timeout:?}"));
            }
            std::thread::sleep(Duration::from_millis(1));
        }
    }

    /// 手里有一条完整消息就返回它，没有就返回 `None`。**从不阻塞。**
    pub fn poll(&mut self) -> NetResult<Option<Frame>> {
        self.fill()?;
        if let Some((f, n)) = parse_frame(&self.buf[self.read..])? {
            self.read += n;
            // 全解完了就把缓冲收回去，别让一条快照的 531 KB 常驻。
            if self.read == self.buf.len() {
                self.buf.clear();
                self.read = 0;
                self.buf.shrink_to(CHUNK);
            }
            return Ok(Some(f));
        }
        // 半条消息 + 对端走了 = 这条流断在了一条消息中间。
        if self.eof {
            return Err(NetError::Closed);
        }
        // 下一条消息的前缀搬到开头去，腾出空间。
        if self.read > 0 {
            self.buf.drain(..self.read);
            self.read = 0;
        }
        Ok(None)
    }

    fn fill(&mut self) -> NetResult<()> {
        if self.eof {
            return Ok(());
        }
        loop {
            match self.stream.read(&mut self.chunk) {
                Ok(0) => {
                    self.eof = true;
                    return Ok(());
                }
                Ok(n) => {
                    self.buf.extend_from_slice(&self.chunk[..n]);
                    // 上限也挡住"对端一直灌"：一条消息最多 1 MiB，
                    // 所以缓冲里超过两条的量意味着解不出来而还在涨。
                    if self.buf.len() - self.read > 2 * MAX_FRAME_BYTES {
                        return protocol(format!(
                            "{} unparsed bytes are buffered, more than two frames",
                            self.buf.len() - self.read
                        ));
                    }
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => return Ok(()),
                Err(e) => return Err(NetError::Io(e)),
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 把一条消息编成一帧再解回来。
    fn round_trip(typ: MsgType, payload: &[u8]) -> Frame {
        let mut wire = Vec::new();
        encode_frame(&mut wire, CHAN_DATA, typ, 0, payload);
        // 后面再接一条，顺带验"两条粘在一起"那种 TCP 读。
        encode_frame(&mut wire, CHAN_DATA, MsgType::Ready, 0, &[]);
        let (f, n) = parse_frame(&wire).unwrap().expect("a whole frame");
        assert_eq!(f.channel, CHAN_DATA);
        assert_eq!(f.typ, typ as u8);
        assert_eq!(f.flags, 0);
        assert_eq!(f.payload, payload);
        assert_eq!(n, LEN_BYTES + ENVELOPE_BYTES + payload.len());
        let (second, _) = parse_frame(&wire[n..]).unwrap().expect("the second frame");
        assert_eq!(second.typ, MsgType::Ready as u8);
        f
    }

    /// 十种消息全部往返一遍。
    ///
    /// 一条只在一个方向上被用过的编解码是**一半**代码没被执行过，而这个
    /// crate 里服务端方向的那几条（`Welcome` / `Confirm` / …）只有解码会
    /// 在生产里跑 —— 编码是这里唯一的使用者，所以这不是形式主义：
    /// 它让"收端期望的布局"和"发端写出的布局"在一个地方被钉在一起。
    #[test]
    fn every_message_round_trips() {
        let hello = Hello {
            sim_version: 2,
            behavior_hash: 0xe77e_7b8f_50af_16a3,
            room: 7,
            seat: 1,
            have_tick: 0,
        };
        let got = Hello::decode(&round_trip(MsgType::Hello, &hello.encode()).payload).unwrap();
        assert_eq!(got.sim_version, hello.sim_version);
        assert_eq!(got.behavior_hash, hello.behavior_hash);
        assert_eq!(got.room, hello.room);
        assert_eq!(got.seat, hello.seat);

        let mut spec = [0u8; SPEC_BYTES];
        spec[0] = 0xAB;
        spec[23] = 0xCD;
        let welcome = Welcome {
            seat: 1,
            start_tick: 0,
            map_seed: 0xA17E_0001,
            spec,
            // 内容对线格式是不透明的字节：一个认得出的图样就够验往返。
            content: core::array::from_fn(|i| i as u8),
        };
        let got =
            Welcome::decode(&round_trip(MsgType::Welcome, &welcome.encode()).payload).unwrap();
        assert_eq!(got.seat, 1);
        assert_eq!(
            got.content, welcome.content,
            "content did not survive the round trip"
        );
        assert_eq!(got.map_seed, welcome.map_seed);
        assert_eq!(got.spec, spec);

        // `InputFrame` 没有 `PartialEq`（`input.rs:42`），而这里要比的本来
        // 就是**字节**而不是字段 —— 线格式的相等就是字节的相等。
        let frame = InputFrame::aim(123, 1, 400, 30_000);
        let f = round_trip(MsgType::Intent, bytemuck::bytes_of(&frame));
        let got = decode_input_frame(&f.payload).unwrap();
        assert_eq!(bytemuck::bytes_of(&got), bytemuck::bytes_of(&frame));

        let confirm = Confirm {
            upto: 11,
            frames: vec![frame, InputFrame::fire(124, 1)],
        };
        let got =
            Confirm::decode(&round_trip(MsgType::Confirm, &confirm.encode()).payload).unwrap();
        assert_eq!(got.upto, 11);
        assert_eq!(got.frames.len(), 2);
        for (a, b) in got.frames.iter().zip(confirm.frames.iter()) {
            assert_eq!(bytemuck::bytes_of(a), bytemuck::bytes_of(b));
        }

        let report = HashReport {
            tick: 169,
            hash: 0x1234_5678_9abc_def0,
            segs: vec![1, 2, 3, 4, 5, 6, 7],
        };
        for typ in [MsgType::TurnHash, MsgType::HashReport] {
            let got = HashReport::decode(&round_trip(typ, &report.encode()).payload).unwrap();
            assert_eq!(got.tick, report.tick);
            assert_eq!(got.hash, report.hash);
            assert_eq!(got.segs, report.segs);
        }

        let mut snap = vec![0u8; SNAPSHOT_HEADER_BYTES + 5];
        snap[0..4].copy_from_slice(&279u32.to_le_bytes());
        snap[4..8].copy_from_slice(&5u32.to_le_bytes());
        snap[8..].copy_from_slice(b"hello");
        let f = round_trip(MsgType::Snapshot, &snap);
        let (tick, bytes) = decode_snapshot(&f.payload).unwrap();
        assert_eq!((tick, bytes), (279, &b"hello"[..]));

        let bye = Bye {
            timeout: false,
            winner: -1,
        };
        let got = Bye::decode(&round_trip(MsgType::Bye, &bye.encode()).payload).unwrap();
        assert_eq!((got.timeout, got.winner), (false, -1));

        let f = round_trip(MsgType::Reject, &[7, 0, 0, 0]);
        assert_eq!(decode_reject(&f.payload).unwrap(), RejectReason(7));

        // `Ready` 没有载荷 —— 一条消息可以只是它的类型码。
        round_trip(MsgType::Ready, &[]);
    }

    /// 每一处 `_pad` 非零都必须被拒。
    ///
    /// 逐个来，不是只测一处：这几处是**分别**手写的，而一条忘了校验的
    /// padding 正是 `PadIsZero` 那段注释说的"安静的将来不兼容通道"。
    #[test]
    fn a_non_zero_pad_is_refused() {
        let hello = Hello {
            sim_version: 2,
            behavior_hash: 0,
            room: 1,
            seat: 0,
            have_tick: 0,
        }
        .encode();
        assert!(Hello::decode(&hello).is_ok());
        for off in [4, 5, 6, 7, 25, 26, 27] {
            let mut b = hello;
            b[off] = 1;
            assert!(Hello::decode(&b).is_err(), "Hello pad at {off}");
        }

        let welcome = Welcome {
            seat: 0,
            start_tick: 0,
            map_seed: 0,
            spec: [0; SPEC_BYTES],
            content: [0; CONTENT_BYTES],
        }
        .encode();
        for off in [1, 2, 3] {
            let mut b = welcome;
            b[off] = 1;
            assert!(Welcome::decode(&b).is_err(), "Welcome pad at {off}");
        }

        let mut confirm = Confirm {
            upto: 1,
            frames: vec![],
        }
        .encode();
        assert!(Confirm::decode(&confirm).is_ok());
        confirm[6] = 1;
        assert!(Confirm::decode(&confirm).is_err());

        let mut report = HashReport {
            tick: 1,
            hash: 0,
            segs: vec![],
        }
        .encode();
        assert!(HashReport::decode(&report).is_ok());
        report[6] = 1;
        assert!(HashReport::decode(&report).is_err());

        let mut bye = Bye {
            timeout: true,
            winner: 0,
        }
        .encode();
        assert!(Bye::decode(&bye).is_ok());
        bye[2] = 1;
        assert!(Bye::decode(&bye).is_err());

        assert!(decode_reject(&[1, 0, 0, 0]).is_ok());
        assert!(decode_reject(&[1, 0, 1, 0]).is_err());

        // 权威帧那 4 个字节进哈希，所以它也在这张表里。
        let mut frame = [0u8; INPUT_FRAME_BYTES];
        frame.copy_from_slice(bytemuck::bytes_of(&InputFrame::fire(1, 0)));
        assert!(decode_input_frame(&frame).is_ok());
        frame[19] = 1;
        assert!(decode_input_frame(&frame).is_err());
    }

    /// count 和字节数对不上的 `Confirm` / `HashReport` 必须被拒。
    #[test]
    fn a_truncated_message_is_refused() {
        let good = Confirm {
            upto: 11,
            frames: vec![InputFrame::fire(1, 0), InputFrame::fire(2, 0)],
        }
        .encode();
        // 砍掉最后一帧，count 还说 2。
        assert!(Confirm::decode(&good[..good.len() - INPUT_FRAME_BYTES]).is_err());
        // 头都不全。
        assert!(Confirm::decode(&good[..4]).is_err());

        let good = HashReport {
            tick: 1,
            hash: 2,
            segs: vec![3, 4],
        }
        .encode();
        assert!(HashReport::decode(&good[..good.len() - 8]).is_err());
        assert!(HashReport::decode(&good[..8]).is_err());

        let mut snap = vec![0u8; SNAPSHOT_HEADER_BYTES + 4];
        snap[4..8].copy_from_slice(&5u32.to_le_bytes()); // 说 5，带 4
        assert!(decode_snapshot(&snap).is_err());
    }

    /// 半条消息不是一条消息，而一个越界的长度前缀是一次断连。
    #[test]
    fn framing_refuses_what_it_cannot_trust() {
        let mut wire = Vec::new();
        encode_frame(&mut wire, CHAN_DATA, MsgType::Hello, 0, &[1, 2, 3]);
        for cut in 0..wire.len() {
            assert!(
                parse_frame(&wire[..cut]).unwrap().is_none(),
                "{cut} bytes decoded as a whole frame"
            );
        }
        assert!(parse_frame(&wire).unwrap().is_some());

        // 长度前缀越界：比信封还短，以及比上限还长。
        for n in [0u32, 3, (MAX_FRAME_BYTES + 1) as u32, u32::MAX] {
            let mut bad = n.to_le_bytes().to_vec();
            bad.extend_from_slice(&[0, 1, 0, 0]);
            assert!(parse_frame(&bad).is_err(), "length {n} was accepted");
        }
    }

    /// 未知的类型码和未知的拒绝原因都要能被原样印出来。
    #[test]
    fn unknown_codes_stay_readable() {
        assert!(MsgType::from_u8(0x0C).is_none());
        assert_eq!(MsgType::Confirm.to_string(), "Confirm");
        assert_eq!(MsgType::from_u8(0x0B), Some(MsgType::Auth));
        assert_eq!(RejectReason(7).to_string(), "BadStamp");
        assert_eq!(RejectReason(99).to_string(), "reject[99]");
        // 0..=18 每一个都有名字：Go 那边加了原因而这边没抄，症状是闸表里
        // 一行 `reject[17]` —— 恰好在最需要可读性的那一刻。
        for r in 0u8..=18 {
            assert!(RejectReason(r).name().is_some(), "reject {r} has no name");
        }
        assert!(RejectReason(19).name().is_none());
        // `Fatal` 的那十一个（`reject.go` 的 `Fatal`）：七个老的 + 四个票据的。
        for r in [1u8, 2, 3, 4, 11, 12, 14, 15, 16, 17, 18] {
            assert!(RejectReason(r).fatal(), "{r} must be fatal");
        }
        for r in [0u8, 5, 6, 7, 8, 9, 10, 13] {
            assert!(!RejectReason(r).fatal(), "{r} must not be fatal");
        }
    }
}
