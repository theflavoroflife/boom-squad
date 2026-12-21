//! 联机模式：窗口里的一局锁步对战。
//!
//! ## 这个文件里没有协议，也没有锁步规则
//!
//! 它们在 [`roomnet`] 里（分帧、`Confirm` 窗口、回合自报哈希、快照比对）。
//! 理由是闸：minifb 在 Linux 上要 X11/Wayland，所以 `sim-dev` 在**两个 CI
//! 文件里都被排除在外**。写进这个文件的规则等于写进一个没有闸的地方 ——
//! 而同一套规则在 `roomnet` 里是被 `room-check` 那四道闸验过的
//! （`mixed` / `statebytes` / `rust-drop-frame` / `rust-skip-intent`）。
//!
//! 所以这里只剩三件事：读键盘、按节拍画、把通知打成人话。
//!
//! ## 时钟不归这个窗口
//!
//! 热座模式下循环每 16.7 ms step 一次；联机模式下循环照样 16.7 ms 转一圈
//! （画面要刷），但 step 多少次由 `Confirm{upto}` 决定 —— 它是一张**许可**，
//! 不是一个请求。于是：
//!
//! - 没有本机暂停。`P` / `.` 在这里不接：服务端拥有时钟，一次本机暂停
//!   只会让 `lag` 涨上去然后猛追，而那看起来像一个 bug
//! - `R`（重开）打印一行"这一局归服务端"然后什么都不做
//! - `L`（重放校验）**留着**：权威输入日志就在手里，拿它从头重跑一遍是
//!   免费的，而它回答的恰恰是"这一局是它那串输入的函数吗"
//!
//! ## 自己的准星有 100 ms 延迟
//!
//! 没有预测/回滚（M4.5，§16.4）。`State` 落后 `Delay` 个 tick，而瞄准发的
//! 是绝对值、基准取自 `State`。标题栏的 `lag` 就是那个延迟 ——
//! **它是量出来的，不是一个写在注释里的数**。
//!
//! 按住 ↑ 不会因此慢 6 倍：那由 [`crate::controls`] 里的合成缓冲负责，
//! 而那份代码热座模式也在跑（`grace = 0` 时它是恒等变换）。

use loc::{fmt1, fmt2, fmtn, Lang, Msg};
use minifb::{Key, KeyRepeat, Window, WindowOptions};
use std::process::ExitCode;
use std::time::{Duration, Instant};

use roomnet::client::{Client, Config, Notice};
use roomnet::wire::NetError;
use sim::{render_view, InputFrame, Rect, RenderView};

use crate::controls::Controls;
use crate::draw::{absorb_events, draw_frame, phase_name, Canvas, Hud, Rope, Worn, H, W};
use crate::{HASH_EVERY, TICK};

/// 一轮循环最多 step 多少 tick。
///
/// 无头的 `room-check` 传 `u32::MAX`（step 到许可的尽头）。这里不能：一帧
/// 只有 16.7 ms，而一次 1000 tick 的追赶会把窗口卡成一张静止的图。8 tick
/// 让客户端能以 8× 速度追上落后，同时每一帧都还在画。
const STEP_BUDGET: u32 = 8;

/// 跑一局联机对战。退出码和 `room-check` 同一套：
/// 0 = 正常，1 = 这个客户端自己查出的失败，2 = 连不上 / 被拒。
/// 账号那一侧（`--match --name` 时才有）：经济服务的地址、会话、开局前的样子。
pub struct AccountCtx {
    api: String,
    session: Vec<u8>,
    before: roomnet::Account,
}

impl AccountCtx {
    /// 问一次 `apid`。连不上就打一行说明、返回 `None` —— 账号服务挂了不该让人打不了。
    pub fn fetch(lang: Lang, api: &str, session: &[u8]) -> Option<AccountCtx> {
        match roomnet::account(api, session) {
            Ok(a) => {
                print_account(lang, &a);
                Some(AccountCtx {
                    api: api.to_string(),
                    session: session.to_vec(),
                    before: a,
                })
            }
            Err(e) => {
                println!(
                    "{}",
                    fmt1(Msg::DevAccountUnavailable.get(lang), &e.to_string())
                );
                None
            }
        }
    }

    /// 一局打完再问一次，打出差值。结算是房间收场**之后**异步上报的，所以等它：
    /// 场数涨了就是结算到了，最多等 5 秒。
    fn after_match(&self, lang: Lang) {
        let mut last = None;
        for _ in 0..10 {
            if let Ok(a) = roomnet::account(&self.api, &self.session) {
                let settled = a.games > self.before.games;
                last = Some(a);
                if settled {
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(500));
        }
        if let Some(a) = last {
            println!(
                "{}",
                fmtn(
                    Msg::DevAccountAfter.get(lang),
                    &[
                        &self.before.coins.to_string(),
                        &a.coins.to_string(),
                        &self.before.mmr.to_string(),
                        &a.mmr.to_string(),
                    ],
                )
            );
            print_account(lang, &a);
        }
    }
}

fn print_account(lang: Lang, a: &roomnet::Account) {
    println!(
        "{}",
        fmtn(
            Msg::DevAccount.get(lang),
            &[
                &a.coins.to_string(),
                &a.gems.to_string(),
                &a.mmr.to_string(),
                &a.games.to_string(),
                &a.wins.to_string(),
                &a.cosmetics.join(", "),
            ],
        )
    );
}

pub fn run(
    lang: Lang,
    addr: &str,
    room: u64,
    seat: u8,
    ticket: Option<Vec<u8>>,
    acct: Option<AccountCtx>,
    worn: Vec<Vec<String>>,
) -> ExitCode {
    match play(lang, addr, room, seat, ticket, acct, worn) {
        Ok(code) => code,
        // 版本/行为倾斜在窗口里也必须是一次**响亮**的失败（§5.6），
        // 不是一个空窗口。
        Err(NetError::Refused(r)) => {
            eprintln!(
                "sim-dev: {}",
                fmt1(Msg::DevOnlineRefused.get(lang), &r.to_string())
            );
            ExitCode::from(2)
        }
        Err(e) => {
            eprintln!("sim-dev: {e}");
            ExitCode::from(2)
        }
    }
}

fn play(
    lang: Lang,
    addr: &str,
    room: u64,
    seat: u8,
    ticket: Option<Vec<u8>>,
    acct: Option<AccountCtx>,
    worn: Vec<Vec<String>>,
) -> Result<ExitCode, NetError> {
    // 握手。开局契约（`SimSpec` + 地图种子）来自 `Welcome`，**不是**本机的
    // `golden::setup` —— 窗口里显示的是服务端那一局。
    let mut cl = Client::connect(&Config {
        addr: addr.to_string(),
        room,
        seat,
        // 两个证伪开关是 `room-check` 的事（它们要的是一个退出码，不是
        // 一个画面）。这里不提供：一个有头的"故意出错"开关没有闸。
        cmp_at: 0,
        drop_frame: 0,
        // 窗口这一侧**还不接管重连**。`roomnet` 现在有那条路了
        // （`bot-seat` 在用），但有头那边接上它要的是一套 UI 决策
        // （什么时候重连、重连期间画什么），而不是这一行 `true`。
        resume: false,
        // 票只从撮合器来（`--match`）：`--connect` 直连时没有票，于是只能连
        // 一个没配 `-ticket-key` 的 `roomd`，连一个配了的会换来响亮的
        // `NoTicket`。手动拿票（登录界面）是 M6 的 UI。
        ticket,
    })?;

    println!(
        "{}",
        fmt2(Msg::DevOnlineJoined.get(lang), addr, &cl.seat().to_string())
    );
    println!("  {}", Msg::DevKeyHelp.get(lang));
    println!(
        "  spec    gravity={:?} wind_max={:?} turn_ticks={} teams={} worm_hp={}",
        cl.spec().gravity,
        cl.spec().wind_max,
        cl.spec().turn_ticks,
        cl.spec().teams,
        cl.spec().worm_hp
    );
    println!(
        "  worms   {:>8} alive",
        cl.state().worms.iter().filter(|w| w.alive != 0).count()
    );

    let err_open = Msg::DevErrOpenWindow.get(lang);
    let err_present = Msg::DevErrPresent.get(lang);
    let mut window = Window::new(
        &format!("sim-dev — seat {}", cl.seat()),
        W,
        H,
        WindowOptions::default(),
    )
    .expect(err_open);

    let mut canvas = Canvas::new();
    // 开局把整张地形铺进背景层。**全程唯一一次全图重画**，之后只有爆炸
    // 矩形（§4.6）。
    canvas.paint_terrain(&cl.state().terrain, cl.state().water_level(), Rect::WHOLE);
    let mut view = Box::<RenderView>::default();
    let mut controls = Controls::new();
    // 绳索的钩点（`draw.rs`）。它来自事件，而联机下的事件和热座走同一个
    // `absorb_events` —— 喂给它的也是同一批。
    let mut rope = Rope::default();
    let mut pending: Vec<InputFrame> = Vec::new();
    let mut title_hash = cl.hash();

    // 开场的"没准备好"是合法的（`core/host.go:429`），而 `Ready` 之前发的
    // 意图也是合法的 —— 但窗口里没有剧本要提前发，所以这里就是一句
    // "我好了"。
    cl.ready()?;

    // 这一局自己查出来的第一条失败。标题栏显示它，收场时决定退出码。
    let mut trouble: Option<String> = None;
    let mut turns_ok = 0usize;

    let mut next = Instant::now();
    let mut quit = false;
    while window.is_open() && !window.is_key_down(Key::Escape) && !quit {
        // ── 收 ──────────────────────────────────────────────────
        for n in cl.poll()? {
            absorb(lang, &n, &mut turns_ok, &mut trouble);
        }

        // ── 发 ──────────────────────────────────────────────────
        //
        // `grace` 是**量出来的**：`lag` 就是此刻和许可之间的距离，一条意图
        // 大约要 `2 * lag` 个 tick 才能在本机 `State` 上看见（去一趟、回
        // 一趟）。写一个常数 12 也能跑，但那个数会在服务端换了 `Delay`
        // 之后悄悄变错。
        let lag = cl.lag();
        let grace = 2 * (u32::try_from(lag.max(0)).unwrap_or(0) + 1);
        pending.clear();
        controls.poll(&window, cl.state(), cl.seat(), grace, &mut pending);
        for f in pending.drain(..) {
            // `tick` 留 0 = 协议里的"尽快"（服务端填 `cur + Delay`），
            // `slot` 由 `send_intent` 清零。宿主不猜 tick，也不填席位。
            cl.send_intent(f)?;
        }

        if window.is_key_pressed(Key::R, KeyRepeat::No) {
            println!("{}", Msg::DevOnlineServerOwns.get(lang));
        }
        if window.is_key_pressed(Key::L, KeyRepeat::No) {
            replay_check(&cl);
        }

        // ── 推进 ────────────────────────────────────────────────
        //
        // 许可内、预算内。`step` 顺手做掉回合边界自报哈希和比对 ——
        // 那是 `roomnet` 的事，这里只收通知。
        for n in cl.step(STEP_BUDGET)? {
            absorb(lang, &n, &mut turns_ok, &mut trouble);
        }
        let dirty = absorb_events(cl.tick(), cl.events());
        rope.absorb(cl.events());
        canvas.paint_terrain(&cl.state().terrain, cl.state().water_level(), dirty);
        if cl.events_dropped() != 0 {
            // 丢了事件 = 可能漏了一次地形重画，于是画面和 `State` 从此
            // 不一致。它该是看得见的，而不是一个"地形看起来有点怪"。
            println!(
                "{}",
                fmt1(
                    Msg::DevEventOverflow.get(lang),
                    &cl.events_dropped().to_string()
                )
            );
        }
        if cl.tick().is_multiple_of(HASH_EVERY) {
            title_hash = cl.hash();
        }

        // ── 画 ──────────────────────────────────────────────────
        render_view(cl.state(), &mut view);
        draw_frame(
            &mut canvas,
            cl.state(),
            &view,
            cl.spec(),
            cl.seat(),
            Hud {
                // 准星从"我已经请求过的那个瞄准"画，不从落后一个确认窗口的
                // `State` 画。玩家唯一还看得见的那 100 ms 就在这一行
                // （`controls.rs` 的头注释、OVERVIEW §12）。
                aim: controls.requested(cl.state()),
                flash: controls.flash(),
                rope,
            },
            Worn(&worn),
        );
        controls.fade();
        window
            .update_with_buffer(&canvas.buf, W, H)
            .expect(err_present);

        // 标题栏 = 没有字体时唯一的文字 HUD。联机模式比热座多三样：
        // 席位、`lag`（那 100 ms 看得见）、回合边界的比对结果。
        //
        // `aim` / `pow` 取的是 **sim 已确认的那两个**，而画面上的准星取
        // `controls.requested`。按住 ↑ 的时候这两个数会差一个确认窗口 ——
        // 看得见那个差，正是这一行和旁边那个 `lag` 的用处（`main.rs`
        // 同一处注释）。
        // 账号（`--match --name`）：开局前的钱包和等级分。一局之内不变 ——
        // 结算在收场之后。
        let acct_hud = acct
            .as_ref()
            .map(|a| format!("coins {} rating {}  ", a.before.coins, a.before.mmr))
            .unwrap_or_default();
        // 钢梁余量：和热座同一个数、同一种写法（都来自 `RenderView`）。
        let girder_hud = if cl.state().weapons.get(view.turn.weapon as u16).girder() {
            let left = view.girders_left[cl.seat() as usize % sim::worm::MAX_TEAMS];
            if view.girder_limit == 0 {
                "  girders inf".to_string()
            } else {
                format!("  girders {left}/{}", view.girder_limit)
            }
        } else {
            String::new()
        };
        window.set_title(&format!(
            "sim-dev — {acct_hud}seat {}  tick {}  lag {}  turn {} {} worm {}  aim {}/{}  pow {}  wpn {}{girder_hud}  proj {}  {}  hash {:#018x}",
            cl.seat(),
            cl.tick(),
            lag,
            view.turn.index,
            phase_name(view.turn.phase),
            view.turn.worm,
            view.turn.aim,
            sim::trig::ANGLE_STEPS,
            view.turn.power,
            view.turn.weapon,
            cl.state().proj_count,
            match &trouble {
                Some(t) => format!("DIVERGED: {t}"),
                None => format!("turns {turns_ok} OK"),
            },
            title_hash,
        ));

        // 服务端说完了就完了。先画完这一帧再退 —— 不然最后一发爆炸
        // 没人看见。
        if cl.done() {
            quit = true;
        }

        // 自己控节拍，不用 minifb 的限速 API —— 少一个会变的依赖面。
        // 注意这个节拍只决定**画面**：step 几次由 `Confirm` 决定。
        next += TICK;
        let now = Instant::now();
        if next > now {
            std::thread::sleep(next - now);
        } else {
            next = now;
        }
    }

    // ── 收场 ────────────────────────────────────────────────────
    //
    // `finish_checks` 只在**这一局真的打完了**的时候问：半途关窗口是这个
    // 工具的正常用法，而那时"一个回合边界都没比过"不是一次失败。
    let mut fails: Vec<String> = trouble.into_iter().collect();
    if cl.done() {
        fails.extend(cl.finish_checks());
    }
    if fails.is_empty() {
        println!(
            "-- seat {}  tick {}  turns {}  hash {:#018x}",
            cl.seat(),
            cl.tick(),
            cl.turns_compared(),
            cl.hash()
        );
        if cl.done() {
            if let Some(a) = &acct {
                a.after_match(lang);
            }
        }
        return Ok(ExitCode::SUCCESS);
    }
    for f in &fails {
        println!("-- FAIL  {f}");
    }
    Ok(ExitCode::from(1))
}

/// 把一条通知打成人话，并记下第一条失败。
fn absorb(lang: Lang, n: &Notice, turns_ok: &mut usize, trouble: &mut Option<String>) {
    match n {
        // 窗口里不打这两条：一局 1000 tick 有一百多条 Confirm 和 7 次回合
        // 边界，而标题栏已经在显示 `lag` 和 `turns N OK` 了。
        Notice::Confirmed { .. } | Notice::Turn { .. } => {}
        Notice::TurnOk { .. } => *turns_ok += 1,
        // 这两个只有证伪开关会产生，而窗口里没有那两个开关。留着分支是
        // 为了 `match` 穷尽 —— 以后加了开关这里会编译失败而不是静默忽略。
        Notice::Dropped { nth, tick } => println!("-- dropped frame {nth} (tick {tick})"),
        Notice::Cmp { tick, bytes } => println!("-- cmp tick={tick} {bytes} bytes identical"),
        // 窗口没开 `resume`（见上面那段注释），所以这一条到不了。
        Notice::Resumed { tick, .. } => {
            let msg = format!(
                "-- FAIL  a snapshot arrived at tick {tick}, but this window \
                               never asked to resume"
            );
            println!("{msg}");
            trouble.get_or_insert(msg);
        }
        Notice::Rejected(r) => {
            // 一个行为正确的客户端**从来不会**收到 Reject。所以这不是
            // 一条日志，是一次失败。
            let msg = fmt1(Msg::DevOnlineRefused.get(lang), &r.to_string());
            println!("{msg}");
            trouble.get_or_insert(msg);
        }
        Notice::Bye { winner, .. } => {
            println!("{}", fmt1(Msg::DevOnlineBye.get(lang), &winner.to_string()));
        }
        Notice::Fail(s) => {
            println!("-- FAIL  {s}");
            trouble.get_or_insert(s.clone());
        }
    }
}

/// `L` 键：用手里的权威输入日志从头重跑一遍，比对哈希。
///
/// 热座那边比的是自己记的输入；这里比的是**服务端确认过的**那一串。
/// 两者问的是同一个问题（这一局是它那串输入的函数吗），而这里是免费的 ——
/// 日志本来就要留着。
fn replay_check(cl: &Client) {
    match cl.verify_replay() {
        Some((live, again, ticks)) => {
            let verdict = if live == again { "OK" } else { "MISMATCH" };
            println!(
                "-- replay {:<8} ticks={}  live={:#018x} replay={:#018x}",
                verdict, ticks, live, again
            );
        }
        // 从快照接进来的那一局没有完整的输入日志，所以这个问题答不了。
        // 答不了要说出来，不要打印一个 OK。
        None => println!("-- replay  n/a (this client joined from a snapshot, not from tick 0)"),
    }
}
