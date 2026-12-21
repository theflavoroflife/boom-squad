//! `bot-seat` —— 一个坐在席位上的 bot，**一个真正的客户端进程**。
//!
//! ```text
//! bot      welcome  seat=0 tick=0 turn_ticks=300 lead=60 grid=108 budget=108
//! bot      seat=0 tick=1746 hash=0x3c1f… winner=0 turns=11 rejects=0 nodes=891 decisions=11 truncated=0
//! bot      copy     531248 bytes x 11  max 38 us
//! bot      lag      max 11 ticks
//! bot      preludes 0 of 11 decisions
//! bot      replies 0 of 11 decisions (0 with a threat)
//! bot      ropes    0 of 11 decisions
//! bot      passes   0 of 11 decisions
//! bot      replay   1746 ticks from the authoritative log  OK
//! bot      seat 0  11 turns  OK
//! ```
//!
//! ## 它把 ARCHITECTURE §8.5 原则一从注释变成结构
//!
//! > bot 是一个客户端，它的输出只有 Intent
//!
//! 在上一刀（`crates/bot`）里这句话由**纪律**保证：`bot-match` 和
//! `decide` 跑在同一个进程里，手里拿着同一个 `&mut State`，没有任何东西
//! 阻止下一个人顺手改一下 `turn.aim`。
//!
//! 这里它由**类型**保证。局面从一条 TCP 连接上来，而 `roomnet::Client`
//! 只给得出 [`Client::state`] `-> &State` —— `state_mut()` 这个方法
//! 不存在。bot 想影响这一局，唯一的出口是 [`Client::send_intent`]。
//! 「要机制，不要纪律」在这一刀里就是这一行少掉的 `mut`。
//!
//! ## 搜索跑在一份拷贝上
//!
//! [`bot::decide`] 要一个 `&mut State`（它要 `rollout` / `rollback`）。
//! 所以这里每个回合把 `c.state()` 拷进自己的 531 KB 场地再搜。
//! **一步一次**（站着就打的回合一次；先跳 / 先走、落稳再开火的回合两次），
//! 不是一个 tick 一次、更不是一个候选一次 ——
//! 那个代价被量出来打在 `copy` 那一行上，而不是写在注释里。
//!
//! ## 为什么它的输出不走 `loc`
//!
//! 和 `room-check` 同一条：列名和判定词（`bot` / `hash` / `OK` / `FAIL`）
//! 是**闸的接口**，`roomd-gates.sh` 在 grep 它们。翻译它们等于让闸的判定
//! 依赖 locale。这个程序的全部输出都是那种东西，所以它整个不接 `loc`。
//!
//! ## 退出码
//!
//! ```text
//! 0  这一局打完了，而且这个客户端自己查的每一条都成立
//! 1  自己查出的某条断言不成立（哈希分叉 / 收到过 Reject / 一个回合都没比过）
//! 2  这个程序没跑起来，或者握手级拒绝（它答不了那个问题）
//! ```
//!
//! 和 `room-check` / `roomcli` 同一套，于是闸表里三种客户端的断言是同一条。

use std::process::ExitCode;
use std::time::{Duration, Instant};

use bytemuck::zeroed_box;

use bot::{decide, is_rope, mid_prelude, Arena, BotConfig, BotMemory, Budget, Order};
use roomnet::client::{Client, Config, Notice};
use roomnet::wire::NetError;
use sim::undo::UndoLog;
use sim::{EventSink, InputFrame, Scratch, State};

/// 一条意图提前多少 tick 发出去。
///
/// 服务端的调度窗口要求 `tick > confirmedUpto`，而**不够早的后果不是一个
/// 错的哈希，是一次响亮的 `Reject(BadStamp)`**。和
/// `crates/roomnet/src/bin/room-check.rs:65`、`hosts/roomcli/main.go:56`
/// 同一个数、同一段推理 —— 这里不重新推一遍。
///
/// 由此而来的一句诚实话：bot 搜的是 tick `T` 的局面，开火发生在
/// `T + LEAD_TICKS`。`Aiming` 相位里虫子静止、风这一回合不变，所以那次
/// 搜索仍然成立。而**判据从来不是"bot 预测的分数兑现了"** —— 判据是
/// 服务端那一行里的 `diverged=0 rejects=0`，加上那份录像能放回来。
const LEAD_TICKS: u32 = 60;

/// 一次 `poll` 之后最多 step 多少 tick。
///
/// 无头，没有画面要画，所以这里就是"step 到许可的尽头"。
/// 一轮最多走一个确认窗口（~11 tick），而回合是 300 tick —— 于是
/// "在回合边界上晚了几 tick 才想起来决策"最多吃掉 11 个 tick 的提前量，
/// 而上面那个 `LEAD_TICKS` 还剩 230 多个 tick 的余量。
const STEP_BUDGET: u32 = u32::MAX;

/// 整局的墙上时间上限。
///
/// 闸表外面已经套了 `timeout`，但这个程序自己也该说得出话来：一次死锁
/// 表现成"CI 跑满它自己的超时"的那天，日志里什么都没有。
const MATCH_PATIENCE: Duration = Duration::from_secs(90);

/// 搜索网格。和 `bot-match` 那张**同一个**（瞄准的武器 × 9 个角度 × 3 档
/// 力度，加上空袭 / 传送 × 8 列），于是 `bot-match` 打出来的平衡性数字能解释这里的 bot
/// 为什么这么打。两边各取一套网格的话，两边的数字就只是碰巧都挺好看。
const ANGLE_STEP: u16 = 64;
const POWER_LEVELS: u16 = 3;
/// 空袭 / 传送搜几列（和 `tests/bot.rs` 的 `small` 一样）。
const TARGET_COLUMNS: u16 = 8;

/// 被一根绳拉最长要多少 tick：满力度的钩子够 320 像素，虫子每 tick 被拉 4 像素
/// （`sim::worm`）；荡 + 松手（`bot::Prelude::Swing`）的牌更久，最晚的一张到
/// [`bot::swing_release_latest`] 才松手，取两者里大的那个。开着 `--rope` 时，只有回合里
/// 剩下的时间装得下"这一段 + 开火那一次决策的提前量"的那些决策才搜绳索。
const ROPE_TRAVEL_TICKS: u32 = if 320 / 4 > bot::swing_release_latest() {
    320 / 4
} else {
    bot::swing_release_latest()
};

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let mut a = Args::default();
    if let Err(e) = a.parse(&args) {
        eprintln!("bot-seat: {e}");
        eprintln!("{USAGE}");
        return ExitCode::from(2);
    }

    match run(&a) {
        Ok(code) => code,
        // 握手级拒绝。这是 §5.6 要的那一次响亮失败 —— 退出码 2，因为这个
        // 客户端没有"答不上来"之外的结论可给。
        //
        // `takeover-off` 那道**必须红**的闸断言的正是这一条：没有
        // `roomd -allow-takeover` 时，一个中途接进来的 bot 必须死在这里
        // （`Reject NotReady`），而服务端活着。
        Err(NetError::Refused(r)) => {
            println!("bot      Reject {r}  (handshake refused)");
            ExitCode::from(2)
        }
        Err(e) => {
            eprintln!("bot-seat: {e}");
            ExitCode::from(2)
        }
    }
}

const USAGE: &str = "\
usage: bot-seat [--addr HOST:PORT] [--room N] [--seat N]
                [--nodes N] [--preludes] [--reply] [--rope] [--noise N] [--resume] [--ticket FILE] [-v]

  --nodes N   how many rollouts one decision may spend (default: the whole
              search). Wall-clock budgets are deliberately not exposed here:
              a gate that spends N milliseconds thinking searches a
              different number of moves on every machine.
  --noise N   shake the aim of the shot the bot has already chosen by up to N
              angle steps (1024 steps to a circle) and N/1024 of full power.
              Default 0: every shot lands where the search said. The shake
              is a function of the position (the same position always
              shakes the same way), so it never touches the replay hash.
  --preludes  move before firing (jump / backflip / walk) when that lets the
              bot hit something it cannot hit from where it stands. Off by
              default here, but roomd passes it by default (2026-12-18:
              -bot-preludes=false turns it off there): it is 988 rollouts
              instead of 124 per decision, and a turn that moves needs two
              decisions — online the thinking time is paid out of the lead
              (see LEAD_TICKS).
  --reply     search the opponent's best answer before moving: a prelude is
              only taken when its damage minus that answer still beats
              staying put. Off by default here, but roomd passes it by
              default (2026-12-18: -bot-reply=false turns it off there). It
              needs --preludes (and a --nodes that covers the search: 1960
              on this grid). A decision goes from 988 rollouts to about
              2,200 on average.
  --rope      also try a rope throw before firing (the worm is pulled to the
              hook point, then fires from there) when the spot it lands on can
              hit something it cannot hit from where it stands. Off by
              default; it needs --preludes, and it is searched only while the
              turn has more than 200 ticks left, because being pulled takes up
              to 80 ticks and the shot still needs its own lead.
  --resume    join a match that is already running and wait for a snapshot.
              The server must have been started with -allow-takeover.
  --ticket F  send this ticket (from gated) before Hello. If the server was
              started with -ticket-key, a --resume needs a ticket that was
              issued with takeover=1.";

struct Args {
    addr: String,
    room: u64,
    seat: u8,
    nodes: u32,
    /// 开火前先动一步（`--preludes`）。见 `USAGE`：这个进程自己默认关，但 `roomd` 默认把它
    /// 递下来（2026-12-18 起）；默认关的理由是想的时间。
    preludes: bool,
    /// 动之前替对手搜一遍回击（`--reply`）。见 `USAGE`：这个进程自己默认关，但 `roomd`
    /// 默认把它递下来（2026-12-18 起）；只在 `--preludes` 开着的那次决策里起作用 ——
    /// 回击是用来在"动"和"不动"之间仲裁的。
    reply: bool,
    /// 前奏里也搜绳索（`--rope`）。见 `USAGE`：默认关；要 `--preludes`，而且只在
    /// 回合里还装得下一次拉动的那些决策里搜（[`ROPE_TRAVEL_TICKS`]）。
    rope: bool,
    /// 出炮那一步的手抖（`--noise N`，角度步）。见 `USAGE`：默认 0 = 枪枪都准；`roomd`
    /// 从 `-bot-noise` 递下来。它是局面的函数（同一个局面永远抖成同一个样），所以
    /// 不碰确定性：抖的是 bot 自己挑的那一炮，不是 `State`。
    noise: u16,
    resume: bool,
    verbose: bool,
    /// gate 签的票的文件路径。空 = 不发 `Auth`。
    ticket: String,
}

impl Default for Args {
    fn default() -> Args {
        Args {
            addr: "127.0.0.1:7801".into(),
            room: 1,
            seat: 0,
            // 0 = 整张网格。默认值不能是一个数：`BotConfig` 那段注释讲了
            // 为什么 —— 一个被截断的搜索只搜到半边的角度，而那是一种
            // **看不出来**的弱，它不报错，只是打得偏。
            nodes: 0,
            preludes: false,
            reply: false,
            rope: false,
            noise: 0,
            resume: false,
            verbose: false,
            ticket: String::new(),
        }
    }
}

impl Args {
    /// `-x` 和 `--x` 都收：闸表是 shell，而 shell 里两种写法都会出现。
    fn parse(&mut self, args: &[String]) -> Result<(), String> {
        let mut i = 0;
        while i < args.len() {
            let name = args[i].trim_start_matches('-').to_string();
            // 要带值的那几个先把值取出来，于是下面那张表只做赋值 ——
            // "忘了 `i += 1`" 这类错在一张表里出现过一次就会出现七次。
            let takes_value = matches!(
                name.as_str(),
                "addr" | "room" | "seat" | "nodes" | "noise" | "ticket"
            );
            let mut value = String::new();
            if takes_value {
                i += 1;
                value = args
                    .get(i)
                    .cloned()
                    .ok_or_else(|| format!("--{name} needs a value"))?;
            }
            match name.as_str() {
                "addr" => self.addr = value,
                "room" => self.room = num(&value, &name)?,
                "seat" => self.seat = num(&value, &name)?,
                "nodes" => self.nodes = num(&value, &name)?,
                "noise" => self.noise = num(&value, &name)?,
                "ticket" => self.ticket = value,
                "preludes" => self.preludes = true,
                "reply" => self.reply = true,
                "rope" => self.rope = true,
                "resume" => self.resume = true,
                "v" | "verbose" => self.verbose = true,
                "h" | "help" => {
                    println!("{USAGE}");
                    std::process::exit(0);
                }
                _ => return Err(format!("unknown argument {}", args[i])),
            }
            i += 1;
        }
        Ok(())
    }
}

fn num<T: std::str::FromStr>(s: &str, what: &str) -> Result<T, String> {
    s.parse()
        .map_err(|_| format!("--{what} wants a number, got {s:?}"))
}

/// 这一局自己量到的几个数。
///
/// 它们不是判据（判据在服务端那一行和那份录像里），它们是"要量的数" ——
/// 一个只在注释里写着"大约 30 µs"的拷贝代价，在它变成 3 ms 的那天没有
/// 任何人会发现。
#[derive(Default)]
struct Meter {
    decisions: u32,
    nodes: u32,
    unknown: u32,
    truncated: u32,
    copy_us_max: u128,
    copy_us_total: u128,
    tiles_peak: u32,
    think_ms_max: u32,
    /// 有几个回合是"先动一步"的（发出前奏帧的决策次数）。
    preludes: u32,
    /// 替对手搜过回击的决策次数（`--reply`），以及其中回击大于 0 的次数。
    replies: u32,
    threatened: u32,
    /// 挑中的前奏是绳索的决策次数（`--rope`）。数的是"选了绳索"，不是"钩住了"：
    /// 钩子钩没钩住是服务端的事件，这个客户端只收到哈希。
    ropes: u32,
    /// 动过之后没有炮值得开、发的是 `EndTurn` 的决策次数（`Report::passed`）。
    passes: u32,
    /// 发出去的炮被手抖挪过的决策次数（`--noise`，`Report::shaken`）。`--noise 0` 时
    /// 永远是 0；抖了但恰好为零的炮不算。
    shaken: u32,
    lag_max: i64,
    /// 想完那一刻落后多少。和上一个分开量：那一个量的是 step 跟不跟得上，
    /// 这一个量的是一次搜索吃掉了多少提前量。
    think_lag_max: i64,
}

fn run(a: &Args) -> Result<ExitCode, NetError> {
    // ── 握手 ────────────────────────────────────────────────────
    let mut c = Client::connect(&Config {
        addr: a.addr.clone(),
        room: a.room,
        seat: a.seat,
        // 两个证伪开关是 `room-check` 的事。这里不提供：这个进程存在的
        // 理由是"bot 能不能在一条真连接上好好打完一局"，而一个会故意
        // 发错的 bot 回答不了那个问题。
        cmp_at: 0,
        drop_frame: 0,
        resume: a.resume,
        ticket: roomnet::read_ticket(&a.ticket)?,
    })?;

    // 盖出去的那个 tick 要是落到了**下一个回合**里，这一回合就是白搜的
    // —— 而症状是"bot 很被动"，不是一次报错。所以它在这里当场响亮地死，
    // 而不是在闸表里变成一局打得很奇怪的对战。
    //
    // 为什么是 `2 *`：决策发生在回合开始之后最多一个确认窗口，开火在
    // 那之后 `LEAD_TICKS`，而开火之后还要有时间让炮弹落地。
    let turn_ticks = c.spec().turn_ticks;
    if 2 * LEAD_TICKS >= turn_ticks {
        return Err(NetError::Protocol(format!(
            "this room's turns are {turn_ticks} ticks long, but an intent has to be \
             stamped {LEAD_TICKS} ticks ahead — the shot would land in the next turn"
        )));
    }

    let cfg = BotConfig {
        // 墙上时间预算**刻意不暴露**（和 `bot-match` 同一条）：arm64 那一列
        // 整套跑在 qemu 里，慢一个数量级，而按时间计预算的两次跑搜的候选数
        // 不同 —— 于是一道用它的闸红起来指的不是 bug。
        budget: Budget::Nodes(if a.nodes == 0 { u32::MAX } else { a.nodes }),
        noise: a.noise,
        order: Order::Fixed,
        max_rollout_ticks: 300,
        angle_step: ANGLE_STEP,
        power_levels: POWER_LEVELS,
        target_columns: TARGET_COLUMNS,
        // 这个进程自己默认关（`--preludes` 才开），和 `BotConfig::default()` **不一样**，
        // 理由是这里独有的：想的时间直接从提前量里扣（见 `LEAD_TICKS`）。
        // 托管 bot 的默认值不在这里定：`roomd` 从 2026-12-18 起默认把它递下来
        // （`-bot-preludes=false` 关掉），量过的数见那一处。
        //
        // 实测（release，本机）：这张网格站着打一遍 124 次推演约 4 ms，开着
        // 前奏是 988 次约 35 ms。arm64 那一列在 qemu 里再乘十 —— 350 ms 是
        // 480 Hz 下的 168 个 tick，而"先动再打"的回合要**想两次**：第二次
        // 盖出去的戳会落到下一个回合里。所以闸表里要用它得配 `--nodes`，
        // 或者只在本机跑。
        preludes: a.preludes,
        // 这个进程自己默认关（`--reply` 才开）；`roomd` 默认递下来（同上）。它只在开着
        // 前奏的那次决策里有事可做，所以那份按回合临时关掉前奏的配置（下面的
        // `decision_cfg`）也一起关它。
        reply: a.reply,
        // 默认关（`--rope` 才开）。它是前奏里的一种，所以同样跟着那份配置走；
        // 回合里装不下一整段拉动的那些决策还要再关一次（见 `ROPE_TRAVEL_TICKS`）。
        rope: a.rope,
        ..BotConfig::default()
    };
    let grid = bot::search_size(c.state(), &cfg);

    println!(
        "bot      welcome  seat={} tick={} turn_ticks={turn_ticks} lead={LEAD_TICKS} \
         grid={grid} budget={} preludes={} reply={} rope={} noise={}",
        c.seat(),
        c.tick(),
        if a.nodes == 0 {
            "all".to_string()
        } else {
            a.nodes.to_string()
        },
        cfg.preludes,
        cfg.reply,
        cfg.rope,
        cfg.noise
    );

    // ── 搜索场地 ────────────────────────────────────────────────
    //
    // 全部 `zeroed_box`：`State` 和 `UndoLog` 各 531 KB，`Box::new(T::zeroed())`
    // 会先在栈上造一份（同 `bot::driver::play` 那段注释）。
    //
    // 这块 `State` **不是**这一局。这一局在 `c.state()` 里，而那边只给
    // `&State`。两份字节在每个回合开始时对齐一次，中间 bot 在自己这份上
    // 随便推演 —— 原则一的机械形式。
    let mut arena_state = zeroed_box::<State>();
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    let mut undo = zeroed_box::<UndoLog>();
    let mut frames: Vec<InputFrame> = Vec::new();

    // 开场的"没准备好"是合法的，但这里没有剧本要提前发：bot 的第一条
    // 意图要等它看见第一个局面。
    //
    // 接手一个打到一半的房间时**一条 `Ready` 都不许发** —— 那一局早就开
    // 始了，服务端会回 `Reject(NotReady)`（`core/host.go:431`）。这个
    // 判断在 [`Client::ready`] 里也有一份，而且那份会当场报错：这里
    // 写反的那天，想让它变成一次安静的 Reject 都做不到。
    if !a.resume {
        c.ready()?;
    }

    // ── 主循环 ──────────────────────────────────────────────────
    let mut fails: Vec<String> = Vec::new();
    let mut m = Meter::default();
    // 一个回合的"最后一步"（开火）想过了没有。想一次就够：那一次 `decide`
    // 要么开了火，要么这个局面它打不出去 —— 后者再想一遍也是同一个答案，
    // 而每遍是几百次推演。（和 `bot::driver::play_from` 同一条，同一句理由。）
    //
    // **前奏不算最后一步**：发完它虫子还在飞，落稳之后要再想一次才开火。
    let mut final_sent: Option<u32> = None;
    // 这个回合的前奏记忆（"已经动过了"）。一个进程只坐一个席位、只打一局，
    // 所以它不需要按回合之外的东西来分。
    let mut mem = BotMemory::default();
    // 前奏帧盖的那个 tick。**在它生效之前局面上看不见虫子在动**（帧要等
    // `LEAD_TICKS` 才落地）—— 这段时间里重新想一次，bot 会以为前奏被拒绝了，
    // 站在原地就把这一炮打出去。
    let mut prelude_at: Option<u32> = None;
    let mut last_progress = Instant::now();

    while !c.done() {
        let mut idle = true;
        for n in c.poll()? {
            idle = false;
            report(a, &n, &mut fails);
        }
        for n in c.step(STEP_BUDGET)? {
            idle = false;
            report(a, &n, &mut fails);
        }
        m.lag_max = m.lag_max.max(c.lag());

        // ── 想 ──────────────────────────────────────────────────
        let turn_index = c.state().turn.index;
        let remaining = aiming_ticks_left(turn_ticks, c.state().turn.phase_ticks, c.lag());
        // 帧盖在 `stamp`，在走出 `stamp + 1` 那一步时才生效。
        let prelude_pending = prelude_at.is_some_and(|t| c.tick() <= t);
        if c.state().turn.accepts_from(a.seat)
            && final_sent != Some(turn_index)
            && !prelude_pending
            && !mid_prelude(c.state())
            && remaining > LEAD_TICKS
        {
            // **搜索跑在拷贝上，不是跑在 `c.state()` 上。** 一次 531 KB 的
            // memcpy，一个回合一次（动了的那两回合是两次）。换来的是
            // `roomnet` 不需要一个 `state_mut()`：那个方法不存在，于是
            // "bot 不许改权威副本"是编译器管的，不是纪律管的。
            let t0 = Instant::now();
            *arena_state = *c.state();
            let us = t0.elapsed().as_micros();
            m.copy_us_max = m.copy_us_max.max(us);
            m.copy_us_total += us;

            frames.clear();
            let rep = {
                // 这个回合还来不来得及先动一次。来不及的话只搜站着打的，
                // 而应着仲裁的正是"动还是不动"，于是一起关。
                let moves = cfg.preludes && prelude_fits(remaining, 0);
                // 绳索比跳和走慢得多：帧落地之后虫子还要被拉最多 [`ROPE_TRAVEL_TICKS`]
                // 个 tick，落稳了才轮得到开火那一次决策 —— 那一次也要提前量。
                let pulls = cfg.rope && moves && prelude_fits(remaining, ROPE_TRAVEL_TICKS);
                let decision_cfg = BotConfig {
                    preludes: moves,
                    reply: cfg.reply && moves,
                    rope: cfg.rope && pulls,
                    ..cfg
                };
                let mut arena = Arena::new(
                    &mut arena_state,
                    &mut scratch,
                    &mut events,
                    &mut undo,
                    a.seat,
                );
                decide(&mut arena, &decision_cfg, &mut mem, &mut frames)
            };
            m.decisions += 1;
            m.nodes += rep.nodes;
            m.unknown += rep.unknown;
            m.tiles_peak = m.tiles_peak.max(rep.tiles_peak);
            m.think_ms_max = m.think_ms_max.max(rep.millis);
            if rep.budget_exhausted {
                m.truncated += 1;
            }
            if let Some(threat) = rep.threat {
                m.replies += 1;
                m.threatened += u32::from(threat > 0);
            }
            m.ropes += u32::from(rep.prelude && is_rope(&rep));
            m.passes += u32::from(rep.passed);
            m.shaken += u32::from(rep.shaken);

            // **意图要盖一个够远的 tick**（见 `LEAD_TICKS`）。`decide` 吐出来
            // 的帧 `tick` 是相对此刻的偏移（0 = 现在）—— 它不猜 tick，而这里
            // 知道此刻是哪个。
            //
            // "此刻"是**想完之后**的此刻，不是想之前的。想的这段时间里服务端
            // 一直在走，而 `c.tick()` 停在想之前：一次 100 ms 的搜索在 480 Hz
            // 下就是 48 个 tick，于是 `c.tick() + 60` 已经落到 `confirmedUpto`
            // 后面，这一回合的三条意图一起换来 `Reject(BadStamp)`。这件事在
            // 闸表里发生过（M5 第二刀的变异验证里，一局打到最后），而当时那个
            // `lag max` 读数是 0 —— 它只在两次 step 之间量，从来没量过想完
            // 那一刻。所以先 poll 一次把想的时候到的 `Confirm` 收进来，再从
            // 服务端最新的许诺（`tick + lag`）往后盖。
            for n in c.poll()? {
                report(a, &n, &mut fails);
            }
            let behind = c.lag().max(0);
            m.think_lag_max = m.think_lag_max.max(behind);
            let remaining = aiming_ticks_left(turn_ticks, c.state().turn.phase_ticks, c.lag());
            if c.done()
                || c.state().turn.index != turn_index
                || !c.state().turn.accepts_from(a.seat)
                || remaining <= LEAD_TICKS
            {
                continue;
            }
            if rep.prelude && !prelude_fits(remaining, frames.last().map_or(0, |f| f.tick)) {
                // decide marked this turn's prelude as used. The next search
                // can still send a standing shot if the turn has time for it.
                continue;
            }
            let stamp = c.tick() + behind as u32 + LEAD_TICKS;
            for f in frames.iter_mut() {
                f.tick += stamp;
                c.send_intent(*f)?;
            }
            if rep.prelude {
                m.preludes += 1;
                prelude_at = Some(stamp);
            } else {
                final_sent = Some(turn_index);
            }
            if a.verbose {
                note(&format!(
                    "think    turn={turn_index} tick={} stamp={stamp} nodes={} best={:?} \
                     threat={:?} {} ms{}",
                    c.tick(),
                    rep.nodes,
                    rep.best,
                    rep.threat,
                    rep.millis,
                    if rep.prelude {
                        "  prelude"
                    } else if rep.passed {
                        "  pass"
                    } else {
                        ""
                    }
                ));
            }
            idle = false;
        }

        if !idle {
            last_progress = Instant::now();
            continue;
        }
        // 卡住了要说得出话来。只套外面那层 `timeout` 的那天，一次死锁的
        // 全部症状是"CI 跑满它自己的超时"，而日志里什么都没有。
        if last_progress.elapsed() > MATCH_PATIENCE {
            return Err(NetError::Protocol(format!(
                "nothing happened for {MATCH_PATIENCE:?} — stuck at tick {} (lag {})",
                c.tick(),
                c.lag()
            )));
        }
        std::thread::sleep(Duration::from_millis(1));
    }

    // ── 收场 ────────────────────────────────────────────────────
    //
    // `{:#018x}`，不是 `{:#016x}`：Go 的 `%#016x` 把 16 算在**数字**上
    // （`0x` 不计），Rust 的 `{:#016x}` 把 `0x` 算进宽度里。于是一个
    // 高位是 0 的哈希在两边打出来差一个字符，而闸 17/18 比的正是
    // 「客户端这一行的哈希 == 服务端那一行的哈希」—— 那种闸会在
    // 十六分之一的局面上红，而症状和一次真的分叉长得一模一样。
    // 实测撞到过一次：服务端 `0x09f294909591233f`，这里 `0x9f294909591233f`。
    println!(
        "bot      seat={} tick={} hash={:#018x} winner={} turns={} rejects={} \
         nodes={} decisions={} truncated={}",
        c.seat(),
        c.tick(),
        c.hash(),
        c.winner(),
        c.turns_compared(),
        c.rejects(),
        m.nodes,
        m.decisions,
        m.truncated
    );
    println!(
        "bot      copy     {} bytes x {}  max {} us  total {} us",
        std::mem::size_of::<State>(),
        m.decisions,
        m.copy_us_max,
        m.copy_us_total
    );
    println!(
        "bot      think    max {} ms  unknown {}  tiles_peak {}/{}",
        m.think_ms_max,
        m.unknown,
        m.tiles_peak,
        sim::undo::TILE_COUNT
    );
    // 落后服务端多少。搜索在这个进程里一想就是十几毫秒，而这个数回答的
    // 正是"那十几毫秒有没有把锁步拖垮"。
    println!(
        "bot      lag      max {} ticks, {} right after thinking",
        m.lag_max, m.think_lag_max
    );
    // 先动一步的那些回合。没有判定词：它是"要量的数"，判据在上面那几行里。
    println!(
        "bot      preludes {} of {} decisions",
        m.preludes, m.decisions
    );
    // 替对手搜过回击的那些决策（`--reply`）。括号里是回击大于 0 的次数：一次都
    // 没有的话，这一局里"算过回击之后改主意"的那条路没有被走到。
    println!(
        "bot      replies {} of {} decisions ({} with a threat)",
        m.replies, m.decisions, m.threatened
    );
    // 前奏里选了绳索的那些决策（`--rope`）。闸表里那条 `bot-rope` 的"联机时真的
    // 甩过"数的就是这一行 —— 开关传到了没有看 `welcome` 那一行的 `rope=`。
    println!("bot      ropes    {} of {} decisions", m.ropes, m.decisions);
    // 动完之后主动结束回合的那些决策：那一炮一项都不涨，bot 没有白打。
    println!(
        "bot      passes   {} of {} decisions",
        m.passes, m.decisions
    );
    // 被手抖挪过的那些炮（`--noise`）。闸表里那条 `bot-noise` 的"联机时真的抖过"
    // 数的就是这一行；`--noise 0` 的 bot 在这一行上永远是 0。
    println!(
        "bot      shaken   {} of {} decisions",
        m.shaken, m.decisions
    );

    fails.extend(c.finish_checks());
    // 一个搜索被预算截断过的 bot 不是红的 —— 但它必须**说出来**：
    // 截断的症状是"打得偏"，而那和"这张地图确实没什么好打的"长得一样。
    if m.truncated != 0 {
        println!(
            "bot      note     {} of {} searches hit --nodes {} (the grid has {grid})",
            m.truncated, m.decisions, a.nodes
        );
    }

    // 从 0 开始的那条重放检查：有就跑，没有就**说明白它不适用**。
    // 把"不适用"打印成"通过"的收场报告，和一个没有那条检查的收场报告
    // 是一回事。
    match c.verify_replay() {
        Some((live, again, ticks)) if live == again => {
            println!("bot      replay   {ticks} ticks from the authoritative log  OK");
        }
        Some((live, again, _)) => fails.push(format!(
            "replaying the authoritative log gives {again:#018x}, the live match gave {live:#018x}"
        )),
        None => {
            let at = c.resumed_at().map(|t| t.to_string()).unwrap_or_default();
            println!(
                "bot      note     resumed at tick {at}, \
                 the from-zero replay check does not apply"
            );
        }
    }

    if !fails.is_empty() {
        for f in &fails {
            println!("bot      FAIL  {f}");
        }
        return Ok(ExitCode::from(1));
    }
    println!(
        "bot      seat {}  {} turns  OK",
        c.seat(),
        c.turns_compared()
    );
    Ok(ExitCode::SUCCESS)
}

/// 把一条通知变成输出 —— 或者变成一条失败。
fn aiming_ticks_left(turn_ticks: u32, phase_ticks: u32, lag: i64) -> u32 {
    turn_ticks
        .saturating_sub(phase_ticks)
        .saturating_sub(lag.max(0) as u32)
}

fn prelude_fits(remaining: u32, last_frame: u32) -> bool {
    // The second decision can run at the earliest on the tick after the
    // last movement frame takes effect. Both sends need a lead.
    remaining.saturating_sub(last_frame) > 2 * LEAD_TICKS + 1
}

#[cfg(test)]
#[test]
fn prelude_requires_time_for_both_sends_after_the_last_movement_frame() {
    assert_eq!(aiming_ticks_left(300, 166, 12), 122);
    assert_eq!(aiming_ticks_left(300, 166, -1), 134);
    assert_eq!(aiming_ticks_left(300, 299, 12), 0);
    let earliest = 2 * LEAD_TICKS + 1;
    assert!(prelude_fits(earliest + 1, 0));
    assert!(!prelude_fits(earliest, 0));
    assert!(prelude_fits(earliest + 31, 30));
    assert!(!prelude_fits(earliest + 30, 30));
}

#[cfg(test)]
#[test]
fn the_opponent_s_answer_is_searched_only_when_asked_for() {
    assert!(!Args::default().reply, "--reply is on by default");
    let mut a = Args::default();
    a.parse(&["--reply".to_string()]).expect("--reply parses");
    assert!(a.reply);
}

#[cfg(test)]
#[test]
fn a_rope_is_searched_only_when_asked_for_and_only_early_in_the_turn() {
    assert!(!Args::default().rope, "--rope is on by default");
    let mut a = Args::default();
    a.parse(&["--rope".to_string()]).expect("--rope parses");
    assert!(a.rope);
    // 一次决策最多剩 300 个 tick（回合长度）。绳索的帧在 0 落地，但虫子要被拉
    // 到 `ROPE_TRAVEL_TICKS` 才停 —— 开火那一次决策最早在之后，两次发送各要一份
    // 提前量。装得下的是回合开头那一段，装不下的是再往后的。
    let earliest = ROPE_TRAVEL_TICKS + 2 * LEAD_TICKS + 1;
    assert!(
        prelude_fits(300, ROPE_TRAVEL_TICKS),
        "300 is not enough for a rope"
    );
    assert!(prelude_fits(earliest + 1, ROPE_TRAVEL_TICKS));
    assert!(!prelude_fits(earliest, ROPE_TRAVEL_TICKS));
}

#[cfg(test)]
#[test]
fn the_aim_shakes_only_when_asked_for() {
    // 默认枪枪都准：手抖是 §8.4 的旋钮，托管 bot 的默认值由 roomd 递（`-bot-noise`），这里不替它定。
    assert_eq!(Args::default().noise, 0, "--noise is on by default");
    let mut a = Args::default();
    a.parse(&["--noise".to_string(), "16".to_string()])
        .expect("--noise 16 parses");
    assert_eq!(a.noise, 16);
    assert!(
        a.parse(&["--noise".to_string(), "x".to_string()]).is_err(),
        "--noise x parses"
    );
    assert!(
        a.parse(&["--noise".to_string()]).is_err(),
        "--noise without a value parses"
    );
}

#[cfg(test)]
#[test]
fn the_rope_travel_estimate_covers_the_latest_swing_release() {
    // 荡 + 松手（`bot::Prelude::Swing`）的牌要是比一根不荡的绳拉完还晚才松手，只按拉动的
    // 时长去卡，那张牌会在回合快结束时被选中，然后被回合超时截断 —— 这一回合的射击就白丢了。
    // 2026-12-17 起最晚的一张在第 36 个 tick 松手（按住方向键的四张删了），所以今天是拉动的
    // 时长（80）说了算；牌再加晚的那一天，这两条断言还在。
    assert!(
        ROPE_TRAVEL_TICKS >= bot::swing_release_latest(),
        "ROPE_TRAVEL_TICKS = {ROPE_TRAVEL_TICKS}, latest swing release = {}",
        bot::swing_release_latest()
    );
}

fn report(a: &Args, n: &Notice, fails: &mut Vec<String>) {
    match n {
        Notice::Confirmed { upto, frames } => {
            if a.verbose && *frames > 0 {
                note(&format!("confirm  upto={upto} frames={frames}"));
            }
        }
        Notice::Turn { tick, hash } => {
            if a.verbose {
                note(&format!("turn     tick={tick:<5} hash={hash:#018x}"));
            }
        }
        Notice::TurnOk { .. } => {}
        // 这两个开关这个程序不提供（见 `Config` 那里的注释），所以这两条
        // 到不了。留着分支是因为**安静忽略一条到不了的通知**和忽略一条
        // 到得了的长得一模一样 —— 以后加了开关，这里是一行输出，不是
        // 一次静默。
        Notice::Dropped { nth, tick } => {
            fails.push(format!(
                "a frame was dropped on purpose ({nth}, tick {tick}) — \
                                but this program has no such switch"
            ));
        }
        Notice::Cmp { tick, bytes } => {
            fails.push(format!(
                "a byte-for-byte snapshot comparison happened at tick {tick} ({bytes} bytes) — \
                 but this program never asked for one"
            ));
        }
        Notice::Resumed { tick, bytes } => {
            // 这一条**不是**失败：它正是 `--resume` 要的那件事。
            // 但它必须看得见 —— 一个"收下了快照但没装"的客户端和一个
            // 装对了的，在闸表里长得一模一样（变异验证 ② ③）。
            println!("bot      resumed  tick={tick}  {bytes} bytes");
        }
        Notice::Rejected(r) => {
            // 计数住在 `Client` 里（`finish_checks` 会为每一条推一条失败）
            // —— 这里只负责让它在日志里看得见。一个行为正确的客户端
            // **从来不会**收到 Reject，而 bot 最可能撞上的那一条是
            // `BadStamp`：提前量不够（见 `LEAD_TICKS`）。
            println!("bot      Reject {r}");
        }
        Notice::Bye { winner, timeout } => {
            note(&format!("bye      winner={winner} timeout={timeout}"));
        }
        Notice::Fail(s) => fails.push(s.clone()),
    }
}

/// 进度信息走 stderr，判定走 stdout —— 和 `room-check` / `roomcli`
/// 同一个分工。
fn note(line: &str) {
    eprintln!("seat     {line}");
}
