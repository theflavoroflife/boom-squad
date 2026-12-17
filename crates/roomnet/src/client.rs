//! 锁步客户端。**这里没有一行游戏规则。**
//!
//! 它做四件事：
//!
//! 1. 握手 —— 发 `Hello`（版本 + 行为哈希取 [`golden::signature`]），
//!    收 `Welcome`，按服务端给的那 24 个字节建局
//! 2. 把 `Confirm` 里的权威帧按**帧自己的 tick** 入桶，并抬高许可
//! 3. 在许可范围内 `sim_step`
//! 4. 在回合边界自报哈希，并和服务端那一份比
//!
//! 重力、碰撞、爆炸、"这个席位现在能不能操作"全在 `sim` 里。
//!
//! ## 第五件事：半路接进来（[`Config::resume`]）
//!
//! 一个打到一半的房间不会把前面每一帧权威输入再发一遍，所以中途加入
//! 只有一条路：服务端的一份 `Snapshot` + 它之后的全部权威帧
//! （`worms.LockstepRoom.Resume`）。掉线托管要的就是它。
//!
//! 装快照**要付一笔账，而这笔账必须说出口**：手里的日志不再是从 tick 0
//! 开始的那一份，于是 [`Client::verify_replay`] 不再适用。它返回 `None`,
//! 而 `None` 的意思是"不适用"，不是"通过" —— [`Client::resumed_at`] 和
//! [`Client::finish_checks`] 合起来保证收场报告说的是前者。
//!
//! ## 为什么比对要两边各存一份
//!
//! 客户端被允许跑在服务端**前面** `Delay-1` 个 tick —— `Confirm{upto}`
//! 是一个许可，而许可覆盖的是未来。所以一个回合边界的两份哈希哪一份
//! 先到都不确定，于是 `srv_marks` / `my_marks` 两份都存，**谁后到谁
//! 负责比**。写成"服务端的先到"的那天，这道闸会在一个完全正确的实现上
//! 漏判 —— 第一刀实测如此（`hosts/roomcli/main.go:93`）。
//!
//! ## 失败是一条通知，不是一个 `Err`
//!
//! [`NetError`] 只用于"这条连接不能用了"。哈希不符、快照不同、服务端
//! 报了一个没见过的类型 —— 这些是**这一局的结论**，走
//! [`Notice::Fail`]。分开的理由很实际：有头的那个消费者要把前者变成
//! 退出，把后者画到标题栏上，而两种都写成 `Err` 的话它只能把一次分叉
//! 处理成一次掉线。

use std::collections::{BTreeMap, BTreeSet};
use std::time::Duration;

use sim::{golden, hash, replay, Event, EventKind, EventSink, InputFrame, Scratch, SimSpec, State};

use crate::wire::{
    decode_reject, decode_snapshot, Bye, Confirm, HashReport, Hello, Link, MsgType, NetError,
    NetResult, RejectReason, Welcome, CHAN_DATA,
};

/// 握手时等 `Welcome` 最多等多久。
const HANDSHAKE_PATIENCE: Duration = Duration::from_secs(15);

/// `connect` 最多试几次。
///
/// 闸表里服务端先起、客户端后起，而**一次赛跑失败长得和一次真失败
/// 一模一样**：两者都是 "connection refused"。20 × 150 ms = 3 秒。
const DIAL_ATTEMPTS: u32 = 20;

/// 连一次的超时。
const DIAL_TIMEOUT: Duration = Duration::from_secs(5);

/// 一个客户端要连到哪、以什么身份连。
#[derive(Clone, Debug)]
pub struct Config {
    pub addr: String,
    pub room: u64,
    pub seat: u8,
    /// 在这个 tick 上和服务端的快照逐字节比。`0` = 不比。
    ///
    /// 要服务端那边配 `roomd -snapshot-at T`，否则 [`Client::finish_checks`]
    /// 会报"要求比了但快照从来没来"—— 一道没人喂数据的闸必须是红的。
    pub cmp_at: u32,
    /// 丢掉收到的第 N 个权威帧。`0` = 不丢。**证伪开关**，闸表里必须红。
    pub drop_frame: u32,
    /// "我是中途接进来的，等一份快照。"
    ///
    /// 一个打到一半的房间不可能把前面每一帧权威输入再发一遍（它们早就不在
    /// `pending` 里了），所以半路接进来的客户端靠的是
    /// `worms.LockstepRoom.Resume` 发来的那一份 `Snapshot` + 它之后的全部
    /// 权威帧。服务端那一侧还要 `roomd -allow-takeover`，否则换来的是一次
    /// `Reject(NotReady)`——而那是闸表里 `takeover-off` 那条必须红的内容。
    ///
    /// 代价要说在明处：装了快照之后 [`Client::verify_replay`] **不再适用**
    /// （手里的日志不是从 tick 0 开始的那一份），而 [`Client::finish_checks`]
    /// 会把这件事说出来，不是默默少一条检查。
    pub resume: bool,
    /// gate 签的票（`hosts/gated`），在 `Hello` 之前作为 `Auth` 发出去。
    /// `None` = 不发，对应一个没配 `-ticket-key` 的 `roomd`。
    ///
    /// 这个 crate 只转发它，**不解它也不验它**：验签是房间的事，而在这里
    /// 验要多一个密码学 crate —— 这个 crate 的 `Cargo.toml` 写着"这是全部
    /// 依赖"，那句话要继续是真的。
    pub ticket: Option<Vec<u8>>,
}

/// 读一张票的文件（`curl ... -o FILE` 从 `gated` 拿下来的那 104 个字节）。
/// 空路径 = 没有票。
///
/// 这里**不看长度、不看内容**：那是房间的事，而一个在客户端这一侧被
/// "修好"的坏票会让 `bad-sig` 那道闸测不到房间。
pub fn read_ticket(path: &str) -> NetResult<Option<Vec<u8>>> {
    if path.is_empty() {
        return Ok(None);
    }
    std::fs::read(path)
        .map(Some)
        .map_err(|e| NetError::Io(std::io::Error::new(e.kind(), format!("{path}: {e}"))))
}

impl Config {
    /// 默认连本机的 `roomd`，席位 0，什么都不作弊。
    pub fn new(addr: impl Into<String>) -> Config {
        Config {
            addr: addr.into(),
            room: 1,
            seat: 0,
            cmp_at: 0,
            drop_frame: 0,
            resume: false,
            ticket: None,
        }
    }
}

/// 这一轮 `poll` / `step` 里发生的、调用方需要知道的事。
#[derive(Clone, Debug)]
pub enum Notice {
    /// 收到一条 `Confirm`：许可抬到 `upto`，带来 `frames` 条权威帧。
    Confirmed { upto: u32, frames: usize },
    /// 本地走到了一个回合边界，并自报了哈希。
    Turn { tick: u32, hash: u64 },
    /// 一个回合边界比过了，两边相同。
    TurnOk { tick: u32 },
    /// `--drop-frame` 丢了一帧。**故意的。**
    Dropped { nth: u32, tick: u32 },
    /// `cmp_at` 那个 tick 上的 `State` 和服务端的快照逐字节相同。
    Cmp { tick: u32, bytes: usize },
    /// 装上了服务端的快照，本地从这个 tick 接着跑（`Config::resume`）。
    Resumed { tick: u32, bytes: usize },
    /// 服务端拒了一条消息。
    Rejected(RejectReason),
    /// 这一局结束了。`winner == -1` 是平局。
    Bye { winner: i32, timeout: bool },
    /// 这一局的一条断言不成立。
    Fail(String),
}

/// 一个回合边界上的哈希。
#[derive(Clone, Debug)]
struct Mark {
    hash: u64,
    segs: Vec<u64>,
}

/// 一条连接上的一局。
pub struct Client {
    link: Link,

    /// 531 KB，而且 `State` 是 `Copy`（`Pod` 要求）—— 一次不小心的赋值
    /// 就是一次 531 KB 的拷贝。只走 `&mut`。
    state: Box<State>,
    scratch: Box<Scratch>,
    events: EventSink,
    /// 上一次 `step` 产生的事件，拷出来的。
    ///
    /// 必须拷：`EventSink` 每 tick 清空，而窗口要用这一批事件决定重画
    /// 哪一块地形（§4.6），而那件事发生在 `step` 返回之后。
    last_events: Vec<Event>,
    /// 这一局**一共**丢了多少条事件。
    ///
    /// `EventSink::dropped` 每 tick 被 `clear` 归零，所以不累加的那天，一次
    /// 溢出的全部症状是窗口里少重画一个爆炸坑 —— 画面和 `State` 从此不一致，
    /// 而没有任何东西说过一句话。
    events_dropped: u32,

    seat: u8,
    spec: SimSpec,
    map_seed: u64,
    /// 这一局的内容（来自 `Welcome`）。`verify_replay` 从头重跑时要装**同一份**。
    content: sim::content::Content,
    start_tick: u32,

    /// **下一个**要 step 的 tick。和服务端同一个约定。
    tick: u32,
    /// 服务端最后一次许诺的 tick。`-1` = 还没收到过 `Confirm`。
    upto: i64,
    /// 权威帧，按生效 tick 分桶。
    log: BTreeMap<u32, Vec<InputFrame>>,
    /// 喂进去过的全部权威帧，按 tick 升序。`verify_replay` 用的就是它
    /// —— **输入日志便宜，重放便宜，快照贵**（§7.3）。
    history: Vec<InputFrame>,

    srv_marks: BTreeMap<u32, Mark>,
    my_marks: BTreeMap<u32, Mark>,
    /// 已经判过的回合边界。
    ///
    /// 用集合而不是计数器：一次重连会把本地 tick 拨回到一个已经跑过的
    /// tick，于是同一个边界被判第二次，而计数器会数出 6 个边界而服务端
    /// 只报了 5 个。写下这条的时候 Rust 客户端还不会重连；现在它会了
    /// （[`Config::resume`]），而这个集合一个字都不用改。
    compared: BTreeSet<u32>,

    cmp_at: u32,
    /// 服务端在 `cmp_at` 那个 tick 的快照。只在那一个 tick 上留着 ——
    /// 531 KB 不该为了一个不会被比的 tick 常驻。
    srv_snapshot: Option<Vec<u8>>,
    /// 本地在 `cmp_at` 那个 tick 的 `State` 字节。
    ///
    /// 两个方向都要能先到（同上：客户端会跑在服务端前面），所以两份都存。
    my_snapshot: Option<Vec<u8>>,
    cmp_done: bool,

    /// 这是一个半路接进来的客户端（`Config::resume`）。
    resume: bool,
    /// 快照装上了吗，装在哪个 tick 上。`None` = 还没来。
    resumed_at: Option<u32>,

    drop_frame: u32,
    frames_seen: u32,

    /// 自己的事件流里出现过 `GameOver` 的那个 tick。`None` = 还没结束。
    ///
    /// 它是一条**刹车**，不是一个计数器：见 [`Client::step`] 里那一段。
    over_at: Option<u32>,

    rejects: Vec<RejectReason>,
    done: bool,
    bye_winner: i32,
}

impl Client {
    /// 连上去、走完握手、按服务端给的契约建局。
    ///
    /// **不发 `Ready`** —— 那是 [`Client::ready`]。两件事分开是因为提前量
    /// 够不上的那几条意图必须在 `Ready` **之前**发出去：服务端一旦开始
    /// step，第一个窗口边界就把 `confirmedUpto` 推到 11，而 golden 的第一条
    /// 输入在 tick 1 上。`Ready` 之前发 Intent 是合法的
    /// （`core/host.go:429`：`RejectNotReady` 只对开局**之后**的 `Ready` 开枪）。
    pub fn connect(cfg: &Config) -> NetResult<Client> {
        // 一个被塞了快照的客户端再去和那份快照逐字节比，是一条永远绿的闸
        // ——它比的是服务端刚刚发给它的那堆字节和它自己的拷贝。两个开关
        // 必须互斥，而且要在这里响亮地拒，不是在闸表里安静地绿。
        if cfg.resume && cfg.cmp_at != 0 {
            return Err(NetError::Protocol(
                "resume and cmp_at are mutually exclusive: a client that was handed a \
                 snapshot cannot also prove its State matches that same snapshot"
                    .into(),
            ));
        }
        let (version, behavior) = golden::signature();
        let mut link = Link::connect(&cfg.addr, DIAL_TIMEOUT, DIAL_ATTEMPTS)?;

        // 票在 `Hello` 之前，**不等回执**：一张坏票换来的 `Reject` 会作为
        // 对 `Hello` 的回答在下面被读到（服务端吃过一次握手级拒绝之后
        // 会丢掉这条连接后面的帧，所以不会再多一条 `NoTicket`）。
        if let Some(t) = &cfg.ticket {
            link.send(MsgType::Auth, t)?;
        }
        link.send(
            MsgType::Hello,
            &Hello {
                sim_version: version,
                behavior_hash: behavior,
                room: cfg.room,
                seat: cfg.seat,
                // **即使 `resume` 也发 0**：一个新进程真的一帧都没有，
                // 而 `Resume` 压根不看这个数（`worms/room.go:535` 无条件发
                // 当前快照）。它在服务端那一侧的唯一作用是让
                // `core/host.go` 的 `hello` 认出"这不是重连，是一个空手
                // 进来的客户端"——而那正是 `-allow-takeover` 管的那条策略。
                have_tick: 0,
            }
            .encode(),
        )?;

        let f = link.recv(HANDSHAKE_PATIENCE)?;
        if f.channel != CHAN_DATA {
            return Err(NetError::Protocol(format!(
                "the server used channel {}, which this client does not speak",
                f.channel
            )));
        }
        let w = match MsgType::from_u8(f.typ) {
            Some(MsgType::Welcome) => Welcome::decode(&f.payload)?,
            // 握手级拒绝。这是 §5.6 要的那一次响亮失败。
            Some(MsgType::Reject) => return Err(NetError::Refused(decode_reject(&f.payload)?)),
            Some(t) => {
                return Err(NetError::Protocol(format!(
                    "the server answered Hello with {t}"
                )))
            }
            None => {
                return Err(NetError::Protocol(format!(
                    "the server answered Hello with an unknown type 0x{:02x}",
                    f.typ
                )))
            }
        };
        if w.seat != cfg.seat {
            return Err(NetError::Protocol(format!(
                "the server seated us at {}, we asked for {}",
                w.seat, cfg.seat
            )));
        }

        // **不自己拼 spec**：收到的 24 个字节原样喂给 `State::init`（§6.4）。
        // 自己拼出来的那份和服务端差一个字节的症状就是整局不同步。
        //
        // `pod_read_unaligned` 而不是 `from_bytes`：那 24 个字节住在一个
        // 读缓冲里，偏移是任意的。
        let spec: SimSpec = bytemuck::pod_read_unaligned(&w.spec);

        let mut state = bytemuck::zeroed_box::<State>();
        // scratch 刷成垃圾，**而服务端那边是零**。
        //
        // 不是防御性编程，是一道免费的闸：sim 保证从不读 scratch（§3.4），
        // 所以两边的 scratch 不同而终局哈希相同是那条保证的一次真实检验。
        let mut scratch = bytemuck::zeroed_box::<Scratch>();
        golden::fill_scratch(&mut scratch, golden::Prefill::Ones);

        // 开局那四步在 Rust 侧唯一的一份实现（`replay.rs:400`，
        // `golden::setup` 的本体）。返回值是摆下的虫子数，`0` 是一次失败
        // 而不是一局空对战。
        // 内容来自服务端（`Welcome`），不是本机的默认值：服务端换了规则表，
        // 客户端装的必须是同一份字节，否则第 0 tick 就分叉。
        let content: sim::content::Content = bytemuck::pod_read_unaligned(&w.content);
        let placed =
            replay::open_with_content(&mut state, &spec, w.map_seed, &content).map_err(|e| {
                NetError::Protocol(format!("the Welcome carries invalid content: {e:?}"))
            })?;
        if placed == 0 {
            return Err(NetError::Protocol(
                "the Welcome's SimSpec places zero worms — this match would have no players".into(),
            ));
        }
        // 一个**从开局就在**的客户端必须和服务端对上开局的那个 tick：
        // 对不上意味着两边摆的不是同一局。
        //
        // 半路接进来的那个对不上是**正常的** —— `Welcome.start_tick` 是
        // 服务端此刻的 tick，而这边刚 `open` 出来的 `State` 在 0 上。
        // 这一刻两份字节确实不同，而让它们一致的是接下来那份快照
        // （`load_snapshot`），不是这条检查。于是这里跳过它，并由
        // `step` 那条"没装上快照就不许 step"的闸接手：一个声称要重连、
        // 却从 0 开始空跑的客户端，会在第一个回合边界上分叉，而诊断指向
        // 物理（§5.6 要避免的那种沉默）。
        if !cfg.resume && state.tick != w.start_tick {
            return Err(NetError::Protocol(format!(
                "the Welcome says tick {} but a fresh State is at {}",
                w.start_tick, state.tick
            )));
        }

        Ok(Client {
            link,
            state,
            scratch,
            events: EventSink::default(),
            last_events: Vec::new(),
            events_dropped: 0,
            seat: w.seat,
            spec,
            map_seed: w.map_seed,
            content,
            start_tick: w.start_tick,
            tick: w.start_tick,
            upto: -1,
            log: BTreeMap::new(),
            history: Vec::new(),
            srv_marks: BTreeMap::new(),
            my_marks: BTreeMap::new(),
            compared: BTreeSet::new(),
            cmp_at: cfg.cmp_at,
            srv_snapshot: None,
            my_snapshot: None,
            cmp_done: false,
            resume: cfg.resume,
            resumed_at: None,
            drop_frame: cfg.drop_frame,
            frames_seen: 0,
            over_at: None,
            rejects: Vec::new(),
            done: false,
            bye_winner: 0,
        })
    }

    /// 告诉服务端"我装完了"。在这之后服务端才会开始 step。
    ///
    /// **接手一个打到一半的房间时不许调它。**`core/host.go:431`：开局
    /// **之后**的 `Ready` 换来一条 `Reject(NotReady)`，而那条 Reject 会被
    /// [`Client::finish_checks`] 记成一次失败 —— 于是一个本该绿的托管
    /// 场景红在一句和托管毫无关系的话上（实测过一次）。
    ///
    /// 这里当场拒，而不是在 `resume` 时安静地不发：安静的那种写法下，
    /// 「`ready()` 在重连路径上是空操作」是一条只写在注释里的知识。
    pub fn ready(&mut self) -> NetResult<()> {
        if self.resume {
            return Err(NetError::Protocol(
                "a resuming client must not send Ready: the match has already started \
                 and the server answers that with Reject(NotReady)"
                    .into(),
            ));
        }
        self.link.send(MsgType::Ready, &[])
    }

    /// 发一条意图。
    ///
    /// `slot` 强制填 0、`_pad` 强制清零，而且 `tick` 由调用方给 ——
    /// 定序和席位归属是服务端的职责（§5.2）。客户端填非零 `slot` 换来
    /// 一次 `Reject(NotYourSeat)`，而那是 `-spoof-seat` 那道闸的内容，
    /// 不该是一次手滑的后果。
    pub fn send_intent(&mut self, mut f: InputFrame) -> NetResult<()> {
        f.slot = 0;
        f._pad = [0; 4];
        self.link.send(MsgType::Intent, bytemuck::bytes_of(&f))
    }

    /// 收掉手里所有已经到齐的消息。**从不阻塞。**
    pub fn poll(&mut self) -> NetResult<Vec<Notice>> {
        let mut out = Vec::new();
        loop {
            match self.link.poll() {
                Ok(Some(f)) => self.handle(f, &mut out)?,
                Ok(None) => return Ok(out),
                // `Bye` 之后服务端会关掉连接。那不是一次掉线。
                Err(NetError::Closed) if self.done => return Ok(out),
                Err(e) => return Err(e),
            }
        }
    }

    fn handle(&mut self, f: crate::wire::Frame, out: &mut Vec<Notice>) -> NetResult<()> {
        if f.channel != CHAN_DATA {
            return Err(NetError::Protocol(format!(
                "the server used channel {}, which this client does not speak",
                f.channel
            )));
        }
        let typ = MsgType::from_u8(f.typ).ok_or_else(|| {
            NetError::Protocol(format!("the server sent an unknown type 0x{:02x}", f.typ))
        })?;
        match typ {
            MsgType::Confirm => {
                let c = Confirm::decode(&f.payload)?;
                let n = c.frames.len();
                self.absorb(c.frames, out)?;
                if i64::from(c.upto) > self.upto {
                    self.upto = i64::from(c.upto);
                }
                out.push(Notice::Confirmed {
                    upto: c.upto,
                    frames: n,
                });
            }

            MsgType::TurnHash => {
                let r = HashReport::decode(&f.payload)?;
                self.srv_marks.insert(
                    r.tick,
                    Mark {
                        hash: r.hash,
                        segs: r.segs,
                    },
                );
                self.compare(r.tick, out);
            }

            MsgType::Snapshot => {
                let (tick, bytes) = decode_snapshot(&f.payload)?;
                if self.resume {
                    // 半路接进来的那条路。**第一份快照就是开局**——
                    // 后面要是再来一份（服务端配了 `-snapshot-at`），装它
                    // 等于把本地 `State` 拨回去一次，而那是一次静默的回滚。
                    if self.resumed_at.is_none() {
                        self.load_snapshot(tick, bytes, out)?;
                    }
                } else if self.cmp_at != 0 && tick == self.cmp_at && !self.cmp_done {
                    // 只留 `cmp_at` 那一个 tick 的。别的 tick 上这 531 KB
                    // 没有任何人会去读。
                    self.srv_snapshot = Some(bytes.to_vec());
                    self.compare_state(tick, out);
                }
            }

            MsgType::Reject => {
                let r = decode_reject(&f.payload)?;
                self.rejects.push(r);
                out.push(Notice::Rejected(r));
                if r.fatal() {
                    return Err(NetError::Refused(r));
                }
            }

            MsgType::Bye => {
                let b = Bye::decode(&f.payload)?;
                self.bye_winner = b.winner;
                self.done = true;
                out.push(Notice::Bye {
                    winner: b.winner,
                    timeout: b.timeout,
                });
            }

            // 服务端发来一个只该由客户端发的类型。安静忽略的那天，一个把
            // 方向搞反了的服务端会以为自己在工作。
            MsgType::Hello
            | MsgType::Intent
            | MsgType::HashReport
            | MsgType::Ready
            | MsgType::Auth => {
                return Err(NetError::Protocol(format!(
                    "the server sent {typ}, which only a client sends"
                )))
            }
            MsgType::Welcome => {
                return Err(NetError::Protocol(
                    "the server sent a second Welcome".into(),
                ))
            }
        }
        Ok(())
    }

    /// 把一批权威帧按 tick 装进本地日志。
    ///
    /// 帧**可以带着超过 `upto` 的 tick**：`upto` 是一个许可，帧是一批
    /// 事实。所以这里按帧自己的 tick 入桶，不看 `upto`。
    fn absorb(&mut self, frames: Vec<InputFrame>, out: &mut Vec<Notice>) -> NetResult<()> {
        for f in frames {
            self.frames_seen += 1;
            if self.drop_frame == self.frames_seen {
                out.push(Notice::Dropped {
                    nth: self.frames_seen,
                    tick: f.tick,
                });
                continue;
            }
            if f.tick < self.tick {
                // 服务端许诺过"tick <= upto 的集合已经终局"，所以一帧落在
                // 已经 step 过的 tick 上意味着那个许诺被撕毁了。响亮地说。
                return Err(NetError::Protocol(format!(
                    "an authoritative frame is stamped for tick {}, which this client \
                     already stepped (it is at {})",
                    f.tick, self.tick
                )));
            }
            self.log.entry(f.tick).or_default().push(f);
        }
        Ok(())
    }

    /// 在许可范围内最多 step `max` 个 tick。
    ///
    /// `max` 的存在是为了窗口：一次 poll 里不许 step 到把一帧画面卡掉。
    /// 无头那边传一个大数，行为就和 `roomcli` 的 `advance` 一样。
    ///
    /// ## 它在 `GameOver` 上刹车
    ///
    /// 许可（`upto`）可以指到这一局结束之后：`windowUpto` 只在
    /// `RoomConfig.Ticks > 0` 时夹到终点，而一局**在 tick 上限之前**就被
    /// `GameOver` 结束掉的时候，服务端早就许诺到了更远的地方。
    /// `worms/room.go` 的 `windowUpto` 注释写的正是这件事：
    ///
    /// > 客户端靠**它自己的**事件流认 `GameOver` 并停下。
    ///
    /// 在这一刀之前没有一局会走到这里 —— golden 跑满 1000 tick 收场，
    /// 从来不 `GameOver`。bot 对战是第一种真的打到结束的对战，而那一局
    /// 的症状是：客户端比服务端多跑 5 个 tick，于是它的终局哈希和服务端
    /// 的不一样 —— 而那 5 个 tick 里服务端**一帧权威输入都不会再发**，
    /// 所以客户端算的是一个没有任何人认可的局面。实测（2026-11-08）：
    /// 服务端 tick 6943，客户端 6948。
    pub fn step(&mut self, max: u32) -> NetResult<Vec<Notice>> {
        let mut out = Vec::new();
        let mut n = 0;
        self.last_events.clear();
        while i64::from(self.tick) <= self.upto && n < max && self.over_at.is_none() {
            // 要重连、快照还没来 —— 这几个 tick 一步都不许走。
            //
            // 消息顺序本来就保证了这件事（`Resume` 先发 `Snapshot` 再发
            // `Confirm`，而 TCP 不乱序，而 `poll` 按顺序处理）。这一行
            // 是**机制**：靠顺序的那天，谁在 `Resume` 里调换两行的后果
            // 是客户端从 tick 0 空跑到许可的尽头，然后在第一个回合边界上
            // 分叉 —— 一条指向物理的诊断。
            if self.resume && self.resumed_at.is_none() {
                break;
            }
            let t = self.tick;
            let frames = self.log.remove(&t).unwrap_or_default();
            self.events.clear();
            sim::sim_step(
                &mut self.state,
                &mut self.scratch,
                &frames,
                &mut self.events,
            );
            self.history.extend_from_slice(&frames);
            n += 1;

            if self.state.tick != t + 1 {
                return Err(NetError::Protocol(format!(
                    "this client stepped to {} but sim says {}",
                    t + 1,
                    self.state.tick
                )));
            }
            self.tick = t + 1;
            self.last_events.extend_from_slice(self.events.as_slice());
            self.events_dropped += self.events.dropped;

            let ended = self
                .events
                .as_slice()
                .iter()
                .any(|e| EventKind::from_u8(e.kind) == Some(EventKind::TurnEnded));
            if ended {
                self.turn_boundary(self.tick, &mut out)?;
            }
            self.check_snapshot(self.tick, &mut out);
            if self
                .events
                .as_slice()
                .iter()
                .any(|e| EventKind::from_u8(e.kind) == Some(EventKind::GameOver))
            {
                // 刹车在回合边界**之后**：`GameOver` 和 `TurnEnded` 可以
                // 落在同一个 tick 上，而少自报一个边界的后果是
                // `finish_checks` 里那条"服务端报了 N 个，只比了 N-1 个"
                // —— 一次红在诊断上指向"客户端没跑到那里"，而原因是这一行
                // 的顺序。
                self.over_at = Some(self.tick);
                break;
            }
        }
        Ok(out)
    }

    /// 自报这个 tick 的哈希，并和服务端那份比。
    fn turn_boundary(&mut self, tick: u32, out: &mut Vec<Notice>) -> NetResult<()> {
        let m = Mark {
            hash: hash::hash_state(&self.state),
            segs: hash::hash_segments(&self.state).to_vec(),
        };
        out.push(Notice::Turn { tick, hash: m.hash });
        self.link.send(
            MsgType::HashReport,
            &HashReport {
                tick,
                hash: m.hash,
                segs: m.segs.clone(),
            }
            .encode(),
        )?;
        self.my_marks.insert(tick, m);
        self.compare(tick, out);
        Ok(())
    }

    /// 比一个回合边界 —— 只在两份都在手里的时候，而且只比一次。
    ///
    /// 不符时说出**哪一段**不一样：§3.5b 的分段哈希就是为这一刻存在的，
    /// 一句"总哈希不等"只能说明散了。
    fn compare(&mut self, tick: u32, out: &mut Vec<Notice>) {
        if self.compared.contains(&tick) {
            return;
        }
        let (mine, theirs) = match (self.my_marks.get(&tick), self.srv_marks.get(&tick)) {
            // 两份都在手里才比。各自 7 个 u64，一局比几次 —— 拷一份换掉
            // 一次借用检查的拧巴，这个交换在任何尺度上都不值得优化。
            (Some(a), Some(b)) => (a.clone(), b.clone()),
            _ => return,
        };
        self.compared.insert(tick);
        if mine.hash == theirs.hash {
            out.push(Notice::TurnOk { tick });
            return;
        }
        out.push(Notice::Fail(format!(
            "tick {tick}: my hash {:#018x} != the server's {:#018x}",
            mine.hash, theirs.hash
        )));
        if mine.segs.len() != theirs.segs.len() {
            out.push(Notice::Fail(format!(
                "tick {tick}: the server reported {} segments, this client has {}",
                theirs.segs.len(),
                mine.segs.len()
            )));
            return;
        }
        let bad: Vec<String> = mine
            .segs
            .iter()
            .zip(theirs.segs.iter())
            .enumerate()
            .filter(|(_, (a, b))| a != b)
            .map(|(i, (a, b))| {
                let name = hash::SEGMENT_NAMES.get(i).copied().unwrap_or("?");
                format!("{name} {a:#018x} vs {b:#018x}")
            })
            .collect();
        if bad.is_empty() {
            out.push(Notice::Fail(format!(
                "tick {tick}: the totals differ but every segment matches \
                 — SEGMENT_BOUNDS misses bytes"
            )));
            return;
        }
        out.push(Notice::Fail(format!(
            "tick {tick} diverged segments: {}",
            bad.join("  ")
        )));
    }

    /// 装上服务端发来的快照，从那个 tick 接着跑。
    ///
    /// 这是 `Config::resume` 那条路的全部内容，而它只在这一个地方发生 ——
    /// 于是"本地 `State` 被整块换掉"是一件可以被 grep 到的事。
    ///
    /// 三件事连带发生，每一件都不是可选的：
    ///
    /// - `tick` 跟着走。不跟的那天，下一次 `step` 会从 0 开始重跑一个
    ///   已经在快照里的局面，而症状是立刻分叉。
    /// - **`start_tick` 跟着走。** 它是 [`Client::verify_replay`] 的开关
    ///   （`start_tick != 0` → `None`）：手里的日志不再是从 tick 0 开始的
    ///   那一份，再拿它重放只会得到一个毫无意义的哈希。
    /// - 日志清空。快照之前的帧已经被烘进这 531 KB 里了，留着它们等于
    ///   准备把同一条输入喂第二遍。
    fn load_snapshot(&mut self, tick: u32, bytes: &[u8], out: &mut Vec<Notice>) -> NetResult<()> {
        let want = core::mem::size_of::<State>();
        if bytes.len() != want {
            return Err(NetError::Protocol(format!(
                "the snapshot is {} bytes, State is {want}",
                bytes.len()
            )));
        }
        bytemuck::bytes_of_mut(&mut *self.state).copy_from_slice(bytes);
        // 快照的帧头说它是 tick T 的，而 `State` 自己也记着一个 tick。
        // 两者不等 = 服务端的快照编码和它的 `State` 对不上，而那是一个
        // 比"哈希不符"早得多、也具体得多的诊断。
        if self.state.tick != tick {
            return Err(NetError::Protocol(format!(
                "the snapshot is stamped tick {tick} but the State inside it is at {}",
                self.state.tick
            )));
        }
        self.tick = tick;
        self.start_tick = tick;
        self.log.clear();
        self.history.clear();
        self.resumed_at = Some(tick);
        out.push(Notice::Resumed { tick, bytes: want });
        Ok(())
    }

    /// 记下 `cmp_at` 那个 tick 上本地的 `State`，并在服务端那一份已经到了
    /// 的时候当场比。
    ///
    /// 两个方向都要能先到：客户端被允许领先服务端 `Delay-1` 个 tick，所以
    /// 它走到 `cmp_at` 的时候那条 `Snapshot` 常常还在路上。写成"到了那个
    /// tick 快照必须已经在手里"的那天，这道闸会在一个完全正确的实现上
    /// 变红 —— 而一条会假阳的闸最后总是被人加上 `|| true`。
    fn check_snapshot(&mut self, tick: u32, out: &mut Vec<Notice>) {
        if self.cmp_at == 0 || tick != self.cmp_at || self.cmp_done {
            return;
        }
        self.my_snapshot = Some(bytemuck::bytes_of(&*self.state).to_vec());
        self.compare_state(tick, out);
    }

    /// 和服务端的快照逐字节比。
    ///
    /// **逐字节**，不是比哈希：哈希只覆盖 `SEGMENT_BOUNDS` 圈住的那些
    /// 字节，而这道闸要问的恰恰是"原生结构体和 wasm 线性内存的布局完全
    /// 一致吗" —— 包括不属于任何分段的字节。
    ///
    /// 这条路**只比，不装**。装是 [`Client::load_snapshot`] 的事，而两者
    /// 互斥（见 [`Config::resume`]）：一个被塞了快照的客户端再去和那份
    /// 快照比，比的是服务端刚发给它的字节和它自己的拷贝。
    fn compare_state(&mut self, tick: u32, out: &mut Vec<Notice>) {
        if self.srv_snapshot.is_none() || self.my_snapshot.is_none() {
            return;
        }
        // `take` 两份：比完这 2 × 531 KB 就没人要了。
        let want = self.srv_snapshot.take().unwrap_or_default();
        let got = self.my_snapshot.take().unwrap_or_default();
        self.cmp_done = true;
        if got.len() != want.len() {
            out.push(Notice::Fail(format!(
                "tick {tick}: the snapshot is {} bytes, State is {}",
                want.len(),
                got.len()
            )));
        } else {
            let mut diff = 0usize;
            let mut first = usize::MAX;
            for (i, (a, b)) in got.iter().zip(want.iter()).enumerate() {
                if a != b {
                    diff += 1;
                    first = first.min(i);
                }
            }
            if diff != 0 {
                out.push(Notice::Fail(format!(
                    "tick {tick}: {diff} of {} State bytes differ, the first at offset {first}",
                    got.len()
                )));
            } else {
                out.push(Notice::Cmp {
                    tick,
                    bytes: got.len(),
                });
            }
        }
    }

    /// 用手里的权威帧日志从头重跑，比对终局哈希。
    ///
    /// 这是 §3.5 验收矩阵的单机微缩版，而在联机模式下它多说一件事：
    /// **这一局是输入的函数** —— 重跑用的是服务端定序过的那份日志，
    /// 一条不多一条不少。
    ///
    /// 返回 `(实时的哈希, 重放的哈希, 跑了多少 tick)`。
    /// `None` = 这一局不是从 tick 0 开始的（半路接进来，日志不完整）。
    /// **那不是"这条检查通过了"**，是"这条检查不适用" —— 调用方要把两者
    /// 分开说出来，[`Client::resumed_at`] 就是为了这一句话存在的。
    pub fn verify_replay(&self) -> Option<(u64, u64, u32)> {
        if self.start_tick != 0 {
            return None;
        }
        let mut s = bytemuck::zeroed_box::<State>();
        // 内容是建局时验过的，这里不会失败。
        let _ = replay::open_with_content(&mut s, &self.spec, self.map_seed, &self.content);
        // 预填 0xFF 而不是 0：如果 sim 读了自己未写入的 scratch 字节，
        // 这里就会和实时跑出来的哈希不一样（`scratch.rs` 的不变量）。
        let mut scratch = bytemuck::zeroed_box::<Scratch>();
        golden::fill_scratch(&mut scratch, golden::Prefill::Ones);
        let mut ev = EventSink::default();
        replay::drive(&mut s, &mut scratch, &mut ev, &self.history, self.tick);
        Some((
            hash::hash_state(&self.state),
            hash::hash_state(&s),
            self.tick,
        ))
    }

    /// 收场时该成立的几条。返回的每一条都是红的。
    ///
    /// 住在 lib 里而不是 `room-check` 里，因为有头那边也要问同样的问题
    /// —— 一局"什么都没比"的对战在窗口里和一局全绿的看起来一模一样。
    pub fn finish_checks(&self) -> Vec<String> {
        let mut fails = Vec::new();
        // 服务端报过的每一个回合边界都必须被比过。少比一个的那天，一次
        // 分叉会因为"客户端没跑到那里"而无声无息。
        if self.compared.len() != self.srv_marks.len() {
            fails.push(format!(
                "the server reported {} turn boundaries but only {} were compared",
                self.srv_marks.len(),
                self.compared.len()
            ));
        }
        if self.compared.is_empty() {
            fails.push(
                "not a single turn boundary was compared — \
                 a match with no turn change has a perfectly stable hash"
                    .into(),
            );
        }
        if self.cmp_at > 0 && self.tick < self.cmp_at {
            fails.push(format!(
                "--cmp-at {} never happened, this client stopped at tick {}",
                self.cmp_at, self.tick
            ));
        }
        if self.cmp_at > 0 && !self.cmp_done {
            fails.push(format!(
                "--cmp-at {} asked for a byte-for-byte comparison but the server never \
                 sent a Snapshot for that tick (run roomd -snapshot-at {})",
                self.cmp_at, self.cmp_at
            ));
        }
        // 同一条推理的第二次应用：一个要求重连却从来没收到快照的客户端
        // 不是"没事发生"，它是一个从 tick 0 开始空跑的客户端 —— 而那种
        // 客户端会在第一个回合边界上分叉，诊断却指向物理。
        if self.resume && self.resumed_at.is_none() {
            fails.push(
                "this client asked to resume but the server never sent a Snapshot \
                 (run roomd -allow-takeover)"
                    .into(),
            );
        }
        // 一个行为正确的客户端**从来不会**收到 Reject。收到过就是红的 ——
        // 哪怕它是某个证伪开关故意换来的（那正是那条闸的内容）。
        for r in &self.rejects {
            fails.push(format!("the server rejected a message: {r}"));
        }
        fails
    }

    // ── 查询 ────────────────────────────────────────────────────

    /// 只读的 `State`。宿主**不读它的字节**，只读 `RenderView` 和
    /// `Terrain::blit`（§9.4）—— 这个口子给的是回合状态和 tick。
    pub fn state(&self) -> &State {
        &self.state
    }

    /// 上一次 `step` 产生的事件。窗口用它决定重画哪一块地形（§4.6）。
    pub fn events(&self) -> &[Event] {
        &self.last_events
    }

    /// 这一局一共丢了多少条事件。非零 = 画面可能漏了一次地形重画。
    pub fn events_dropped(&self) -> u32 {
        self.events_dropped
    }

    pub fn spec(&self) -> &SimSpec {
        &self.spec
    }

    pub fn seat(&self) -> u8 {
        self.seat
    }

    pub fn tick(&self) -> u32 {
        self.tick
    }

    /// 落后服务端几个 tick。**这就是那 100 ms**（`Delay = 6` @ 60 Hz）。
    ///
    /// 可以是负的：客户端被允许跑在许可的前面一点点（它 step 到
    /// `upto` 为止，所以 `tick` 可以等于 `upto + 1`）。
    pub fn lag(&self) -> i64 {
        self.upto - i64::from(self.tick)
    }

    pub fn hash(&self) -> u64 {
        hash::hash_state(&self.state)
    }

    pub fn turns_compared(&self) -> usize {
        self.compared.len()
    }

    /// 这个客户端是从哪个 tick 接进来的。`None` = 它从开局就在。
    ///
    /// 存在的理由是一句话必须说得出口：**从 0 开始的那条重放检查不适用**
    /// （[`Client::verify_replay`] 返回 `None`）。一个把"不适用"打印成
    /// "通过"的收场报告，和一个没有那条检查的收场报告是一回事。
    pub fn resumed_at(&self) -> Option<u32> {
        self.resumed_at
    }

    pub fn rejects(&self) -> usize {
        self.rejects.len()
    }

    pub fn done(&self) -> bool {
        self.done
    }

    pub fn winner(&self) -> i32 {
        self.bye_winner
    }
}
