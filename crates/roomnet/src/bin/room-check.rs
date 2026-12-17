//! `room-check` —— 无头客户端，**原生 sim**，闸表里的第二份实现。
//!
//! ## 它和 `hosts/roomcli` 问的不是同一个问题
//!
//! `roomcli` 跑的 sim 是 wasm（wazero），协议是 Go 手抄的。这个程序跑的
//! sim 是**原生**的，协议是 Rust 手抄的。于是：
//!
//! > 原生和 wasm 在一条真实 TCP 连接上还算出同一个哈希吗
//!
//! 第一次有闸（`roomd-gates.sh` 的 `mixed`）。12 格确定性矩阵比的是
//! **离线**哈希 —— 同一台机器、同一个进程里跑完再比。这里比的是三个
//! 进程、两种构建方式、一条 socket。
//!
//! `statebytes` 那条更强：服务端在某个 tick 把 531,248 字节的 `State`
//! 发过来，和这边原生结构体的字节**逐字节**比。哈希只覆盖
//! `SEGMENT_BOUNDS` 圈住的字节，而那一条问的是"不属于任何分段的字节
//! 也一样吗" —— 一次布局差异最可能就藏在那里。
//!
//! ## 证伪开关
//!
//! 两条"必须绿"的闸如果没有能让它们变红的开关，绿了也不说明任何事情：
//!
//! ```text
//! --drop-frame N   丢掉收到的第 N 个权威帧 → 下一个回合边界哈希不符
//! --skip-intent N  少发自己的第 N 条意图   → 终局哈希不符，而锁步仍然成立
//! ```
//!
//! 握手级的那两个（`-bad-version` / `-bad-behavior`）**刻意不做**：它们
//! 验的是服务端，而服务端那一侧已经被 `roomcli` 那两条闸覆盖了。这里
//! 不可能发出一个错的版本号 —— 它取自 [`golden::signature`]。
//!
//! ## 退出码
//!
//! ```text
//! 0  全绿
//! 1  这个客户端自己查的某条断言不成立（哈希不符 / 分叉 / 快照不同）
//! 2  这个程序没跑起来，或者握手级拒绝（它答不了那个问题）
//! ```
//!
//! 和 `roomcli` 同一套，于是闸表里两种客户端的断言是同一条。
//!
//! ## 为什么它的输出不走 `loc`
//!
//! 列名和判定词（`hash` / `cmp` / `OK` / `FAIL`）是**闸的接口**：
//! `roomd-gates.sh` 在 grep 它们。翻译它们等于让闸的判定依赖 locale
//! （README「不许做的事」里的那一条）。这个程序的全部输出都是那种东西，
//! 所以它整个不接 `loc`。

use std::process::ExitCode;
use std::time::{Duration, Instant};

use roomnet::client::{read_ticket, Client, Config, Notice};
use roomnet::wire::NetError;
use sim::{golden, InputFrame};

/// 一条"按剧本在 tick X 生效"的意图提前多少 tick 发出去。
///
/// golden 的 20 条输入落在固定的 tick 上（1、20、22…932），而主闸是
/// "三方终局哈希 == `sim_golden_hash()`"。所以这个程序必须能让一条意图
/// **落在一个指定的 tick 上**，而那只有在它足够早到达时才可能：服务端
/// 的调度窗口要求 `tick > confirmedUpto`。
///
/// **不够早的后果不是一个错的哈希，是一次 `Reject(BadStamp)`** ——
/// 响亮的。这正是这个常量可以被挑选而不必被证明的原因。和
/// `hosts/roomcli/main.go:56` 同一个数、同一段推理。
const LEAD_TICKS: u32 = 60;

/// 一次 `poll` 之后最多 step 多少 tick。
///
/// 无头，没有画面要画，所以这里就是"step 到许可的尽头"。有头那边传一个
/// 小数（§9.5：一帧 16 毫秒）。
const STEP_BUDGET: u32 = u32::MAX;

/// 整局的墙上时间上限。
///
/// 闸表外面已经套了 `timeout 60`，但这个程序自己也该说得出话来：一次
/// 死锁表现成"CI 跑满它自己的超时"的那天，日志里什么都没有。
const MATCH_PATIENCE: Duration = Duration::from_secs(90);

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let mut a = Args::default();
    if let Err(e) = a.parse(&args) {
        eprintln!("room-check: {e}");
        eprintln!("{USAGE}");
        return ExitCode::from(2);
    }

    match run(&a) {
        Ok(code) => code,
        // 握手级拒绝。这是 §5.6 要的那一次响亮失败 —— 退出码 2，因为这个
        // 客户端没有"答不上来"之外的结论可给。
        Err(NetError::Refused(r)) => {
            println!("check    Reject {r}  (handshake refused)");
            ExitCode::from(2)
        }
        Err(e) => {
            eprintln!("room-check: {e}");
            ExitCode::from(2)
        }
    }
}

const USAGE: &str = "\
usage: room-check [--addr HOST:PORT] [--room N] [--seat N] [-v]
                  [--expect golden|HEX] [--cmp-at TICK]
                  [--drop-frame N] [--skip-intent N] [--ticket FILE]";

struct Args {
    addr: String,
    room: u64,
    seat: u8,
    verbose: bool,
    /// 终局哈希的期望值。`golden` = `sim::golden::M0_HASH`，空串 = 不比。
    expect: String,
    cmp_at: u32,
    drop_frame: u32,
    skip_intent: usize,
    /// gate 签的票的文件路径（`hosts/gated`）。空 = 不发 `Auth`。
    ticket: String,
}

impl Default for Args {
    fn default() -> Args {
        Args {
            addr: "127.0.0.1:7801".into(),
            room: 1,
            seat: 0,
            verbose: false,
            expect: "golden".into(),
            cmp_at: 0,
            drop_frame: 0,
            skip_intent: 0,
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
                "addr"
                    | "room"
                    | "seat"
                    | "expect"
                    | "cmp-at"
                    | "drop-frame"
                    | "skip-intent"
                    | "ticket"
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
                "expect" => self.expect = value,
                "cmp-at" => self.cmp_at = num(&value, &name)?,
                "drop-frame" => self.drop_frame = num(&value, &name)?,
                "skip-intent" => self.skip_intent = num(&value, &name)?,
                "ticket" => self.ticket = value,
                "v" | "verbose" => self.verbose = true,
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

/// 期望的终局哈希。`golden` 不是一个字面量 —— 它是 `sim` 里的那个常量。
///
/// 一份自己算出期望答案再和自己比的东西永远通过。
fn want_hash(spec: &str) -> Result<u64, String> {
    if spec == "golden" {
        return Ok(golden::M0_HASH);
    }
    // 空串 = 不比终局哈希（`Args::expect` 的注释）。原来这里把空串当成一个读不懂的
    // 十六进制拒了 —— 于是"不比"那条分支（`run` 里的 `if !a.expect.is_empty()`）
    // 从来没被走到过，直到 custom-rules 那道闸第一次用 `--expect ""`。
    if spec.is_empty() {
        return Ok(0);
    }
    let t = spec.trim_start_matches("0x").trim_start_matches("0X");
    u64::from_str_radix(t, 16).map_err(|_| format!("--expect wants golden or hex, got {spec:?}"))
}

fn run(a: &Args) -> Result<ExitCode, NetError> {
    // ── 剧本 ────────────────────────────────────────────────────
    //
    // 直接用 sim 的那份常量，不走 FFI、不走文件。`slot` 是
    // **席位＝队伍**，不是虫子槽位（`turn.rs:149` `accepts_from`：
    // `slot == team_of(self.worm)`），所以这个过滤就是 golden 那一局在
    // 两个玩家之间天然的分工。
    let mut script: Vec<InputFrame> = golden::M0_SCRIPT
        .iter()
        .copied()
        .filter(|f| f.slot == a.seat)
        .collect();
    script.sort_by_key(|f| f.tick);
    if script.is_empty() {
        return Err(NetError::Protocol(format!(
            "golden has no input for seat {}",
            a.seat
        )));
    }
    if a.skip_intent > script.len() {
        return Err(NetError::Protocol(format!(
            "--skip-intent {}, but seat {} only has {} inputs",
            a.skip_intent,
            a.seat,
            script.len()
        )));
    }
    let ticks: Vec<String> = script.iter().map(|f| f.tick.to_string()).collect();
    note(&format!(
        "script   {} input(s) at tick {}",
        script.len(),
        ticks.join(",")
    ));

    let want = match want_hash(&a.expect) {
        Ok(h) => h,
        Err(e) => return Err(NetError::Protocol(e)),
    };

    // ── 握手 ────────────────────────────────────────────────────
    let mut cl = Client::connect(&Config {
        addr: a.addr.clone(),
        room: a.room,
        seat: a.seat,
        cmp_at: a.cmp_at,
        drop_frame: a.drop_frame,
        // `room-check` 跑的是 golden 那个剧本，而剧本的第一条输入在 tick 1
        // 上 —— 一个从半路接进来的客户端发不出它。托管那条路在 `bot-seat`。
        resume: false,
        ticket: read_ticket(&a.ticket)?,
    })?;
    note(&format!(
        "welcome  seat={} tick={} hash={:#018x}",
        cl.seat(),
        cl.tick(),
        cl.hash()
    ));

    let mut sender = Sender {
        script,
        sent: 0,
        skip_intent: a.skip_intent,
    };

    // 提前量够不上的那几条**必须**在 `Ready` 之前发出去：服务端一旦开始
    // step，第一个窗口边界就把 `confirmedUpto` 推到 11，而 golden 的第一条
    // 输入在 tick 1 上。
    sender.presend(&mut cl)?;
    cl.ready()?;

    // ── 主循环 ──────────────────────────────────────────────────
    let mut fails: Vec<String> = Vec::new();
    let mut last_progress = Instant::now();
    while !cl.done() {
        let mut idle = true;
        for n in cl.poll()? {
            idle = false;
            report(a, &n, &mut fails);
        }
        for n in cl.step(STEP_BUDGET)? {
            idle = false;
            report(a, &n, &mut fails);
        }
        if sender.pump(&mut cl)? {
            idle = false;
        }
        if !idle {
            last_progress = Instant::now();
            continue;
        }
        // 卡住了要说得出话来。只套外面那层 `timeout 60` 的那天，一次死锁
        // 的全部症状是"CI 跑满它自己的超时"，而日志里什么都没有。
        if last_progress.elapsed() > MATCH_PATIENCE {
            return Err(NetError::Protocol(format!(
                "nothing happened for {MATCH_PATIENCE:?} — stuck at tick {} (lag {})",
                cl.tick(),
                cl.lag()
            )));
        }
        // 1 毫秒。一局 1000 tick @ 120 Hz 是 8.3 秒，所以这个粒度绰绰有余，
        // 而忙等会让 CI 的一个核满载。
        std::thread::sleep(Duration::from_millis(1));
    }

    // ── 收场 ────────────────────────────────────────────────────
    let hash = cl.hash();
    println!(
        "check    seat={} tick={} hash={:#018x} winner={} turns={} rejects={}",
        cl.seat(),
        cl.tick(),
        hash,
        cl.winner(),
        cl.turns_compared(),
        cl.rejects()
    );

    fails.extend(cl.finish_checks());
    if sender.sent != sender.script.len() {
        fails.push(format!(
            "only {} of {} script inputs were sent",
            sender.sent,
            sender.script.len()
        ));
    }
    if !a.expect.is_empty() {
        if hash == want {
            println!("check    hash  {hash:#018x}  OK");
        } else {
            fails.push(format!("the final hash is {hash:#018x}, want {want:#018x}"));
        }
    }
    // `L` 键在窗口里做的那件事，这里顺手也做一遍：这一局必须是它那份
    // 权威输入日志的函数。它是免费的 —— 日志就在手里。
    if let Some((live, again, ticks)) = cl.verify_replay() {
        if live == again {
            println!("check    replay  {ticks} ticks from the authoritative log  OK");
        } else {
            fails.push(format!(
                "replaying the authoritative log gives {again:#018x}, the live match gave {live:#018x}"
            ));
        }
    }

    if !fails.is_empty() {
        for f in &fails {
            println!("check    FAIL  {f}");
        }
        return Ok(ExitCode::from(1));
    }
    println!(
        "check    seat {}  {} turns  OK",
        cl.seat(),
        cl.turns_compared()
    );
    Ok(ExitCode::SUCCESS)
}

/// 把一条通知变成输出 —— 或者变成一条失败。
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
        Notice::Dropped { nth, tick } => {
            note(&format!("drop     frame {nth} (tick {tick}) — on purpose"));
        }
        Notice::Cmp { tick, bytes } => {
            println!("check    cmp   tick={tick}  {bytes} bytes identical  OK");
        }
        // 这个程序不开 `--resume`（见 `Config` 那里的注释），所以这一条
        // 到不了。它在这里是因为**安静忽略一条到不了的通知**和忽略一条
        // 到得了的长得一模一样。
        Notice::Resumed { tick, .. } => {
            fails.push(format!(
                "the server handed this client a snapshot at tick {tick}, \
                 but it never asked to resume"
            ));
        }
        Notice::Rejected(r) => {
            // 计数住在 `Client` 里（`finish_checks` 会为每一条推一条失败）
            // —— 这里只负责让它在日志里看得见。一个行为正确的客户端
            // **从来不会**收到 Reject。
            println!("check    Reject {r}");
        }
        Notice::Bye { winner, timeout } => {
            note(&format!("bye      winner={winner} timeout={timeout}"));
        }
        Notice::Fail(s) => fails.push(s.clone()),
    }
}

/// 进度信息走 stderr，判定走 stdout —— 和 `roomcli` 同一个分工。
fn note(line: &str) {
    eprintln!("seat     {line}");
}

/// 剧本的发送方。
struct Sender {
    script: Vec<InputFrame>,
    sent: usize,
    skip_intent: usize,
}

impl Sender {
    /// 在 `Ready` 之前发掉提前量够不上的那几条。
    fn presend(&mut self, cl: &mut Client) -> Result<(), NetError> {
        while self.sent < self.script.len() && self.script[self.sent].tick <= LEAD_TICKS {
            self.offer(cl)?;
        }
        Ok(())
    }

    /// 把到期的剧本意图发出去。返回"这一轮发了东西吗"。
    fn pump(&mut self, cl: &mut Client) -> Result<bool, NetError> {
        let mut any = false;
        while self.sent < self.script.len() {
            if self.script[self.sent].tick > cl.tick() + LEAD_TICKS {
                break;
            }
            self.offer(cl)?;
            any = true;
        }
        Ok(any)
    }

    /// 把剧本里下一条交出去 —— 或者，如果它正是 `--skip-intent` 指名的
    /// 那一条，刻意不交。
    ///
    /// **两条发送路径（`presend` 和 `pump`）共用这一个决定。** 各自判一次
    /// 的那天，`--skip-intent 1` 在 `presend` 那条路上被忽略（golden 里
    /// 席位 0 的前五条输入都在 tick 60 以内，所以第一条总是走 presend），
    /// 而症状是一道**必须红**的闸安静地变绿 —— 第一刀实测如此
    /// （`hosts/roomcli/main.go:593`）。
    fn offer(&mut self, cl: &mut Client) -> Result<(), NetError> {
        let f = self.script[self.sent];
        self.sent += 1;
        if self.skip_intent == self.sent {
            note(&format!(
                "skip     intent {} (tick {}) — on purpose",
                self.sent, f.tick
            ));
            return Ok(());
        }
        cl.send_intent(f)
    }
}
