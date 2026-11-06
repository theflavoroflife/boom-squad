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
    /// 只报了 5 个。这一刀的 Rust 客户端不重连，但这个结论不该在
    /// 第二份实现里重新学一遍。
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

    drop_frame: u32,
    frames_seen: u32,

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
        let (version, behavior) = golden::signature();
        let mut link = Link::connect(&cfg.addr, DIAL_TIMEOUT, DIAL_ATTEMPTS)?;

        link.send(
            MsgType::Hello,
            &Hello {
                sim_version: version,
                behavior_hash: behavior,
                room: cfg.room,
                seat: cfg.seat,
                // 这一刀不重连：重连的编排已经由 `roomcli` 那道闸覆盖。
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
        if replay::open(&mut state, &spec, w.map_seed) == 0 {
            return Err(NetError::Protocol(
                "the Welcome's SimSpec places zero worms — this match would have no players".into(),
            ));
        }
        if state.tick != w.start_tick {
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
            drop_frame: cfg.drop_frame,
            frames_seen: 0,
            rejects: Vec::new(),
            done: false,
            bye_winner: 0,
        })
    }

    /// 告诉服务端"我装完了"。在这之后服务端才会开始 step。
    pub fn ready(&mut self) -> NetResult<()> {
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
                // 只留 `cmp_at` 那一个 tick 的。别的 tick 上这 531 KB
                // 没有任何人会去读。
                if self.cmp_at != 0 && tick == self.cmp_at && !self.cmp_done {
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
            MsgType::Hello | MsgType::Intent | MsgType::HashReport | MsgType::Ready => {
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
    pub fn step(&mut self, max: u32) -> NetResult<Vec<Notice>> {
        let mut out = Vec::new();
        let mut n = 0;
        self.last_events.clear();
        while i64::from(self.tick) <= self.upto && n < max {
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
            "tick {tick}: my hash {:#016x} != the server's {:#016x}",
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
                format!("{name} {a:#016x} vs {b:#016x}")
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
    /// 这一刀**只比，不装**：装一份快照接着跑（重连）的编排已经由
    /// `roomcli` 那道闸覆盖，而一条没有闸的装载路径和没有它是一回事。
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
    /// `None` = 这一局不是从 tick 0 开始的（重连之后日志不完整）。
    pub fn verify_replay(&self) -> Option<(u64, u64, u32)> {
        if self.start_tick != 0 {
            return None;
        }
        let mut s = bytemuck::zeroed_box::<State>();
        replay::open(&mut s, &self.spec, self.map_seed);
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
