//! # sim-dev —— 不开 Unity 就能看见 sim 在跑
//!
//! 这个 crate 存在的唯一理由是**迭代回路的长度**（OVERVIEW §9.5）：
//! 改一行物理参数，`cargo run` 两秒后看到结果，而不是等 Unity 重编译 C#、
//! 重载 native 插件、再点 Play。
//!
//! 它是 sim 的**第三个宿主**（另两个是 Go+wazero 和 Unity），
//! 这件事本身有价值：三个宿主意味着没有任何宿主能偷偷成为 sim 的隐含依赖。
//!
//! ## 本机、联机与录像
//!
//! ```text
//! cargo run -p sim-dev                                    热座：一个窗口，一个时钟
//! cargo run -p sim-dev -- --connect 127.0.0.1:7801 --seat 1   加入一局 roomd 的锁步对战
//! cargo run -p sim-dev -- --replay match.wrpl               打开录像
//! cargo run -p sim-dev -- --shop --name alice               商城目录打在控制台上（--buy ID 买一件）
//! ```
//!
//! 热座模式和第一刀逐字节一致。联机模式的全部网络逻辑在 `roomnet` 里，
//! 本 crate 只是它的有头消费者（理由见 [`online`] 的模块头：minifb 要
//! X11，所以这个 crate 在两个 CI 文件里都被排除在外 —— 放进来的规则等于
//! 放进一个没有闸的地方）。
//!
//! 两种模式**共用**读键盘（[`controls`]）和画一帧（[`draw`]）。共用不是
//! 为了省行数：两份的那天，"窗口里看着对"就不再蕴含"联机时看着对"。
//!
//! ## 这里没有游戏规则
//!
//! 和 Unity 壳受同一条红线约束（§9.4）：**一行游戏逻辑都不许在这里**。
//! 本 crate 只做三件事 —— 读键盘变成 `InputFrame`、调 `sim_step`、
//! 把 `RenderView` 画成像素。重力、碰撞、爆炸全在 `sim` 里。
//!
//! ## 操作（热座：永远操作"轮到的那一只虫子"）
//!
//! | 键 | 作用 |
//! |---|---|
//! | ← → | 走（**持续状态**：按下发一帧 `Move(±1)`，松开发一帧 `Move(0)`） |
//! | ↑ ↓ | 抬高 / 压低炮口（跟着朝向，和经典一致） |
//! | Z X | 力度 ∓ |
//! | 1 2 3 | 选武器（火箭筒 / 手雷 / 迫击炮） |
//! | 5 6 7 | 空袭 / 传送 / 绳索（4 是集束炸弹的子弹，选不了） |
//! | J B | 往前跳 / 后空翻 |
//! | 空格 | 开火 |
//! | Enter | 主动结束回合 |
//! | Shift | 以上几项加速 |
//! | P | 暂停 / 继续（**仅热座** —— 联机时时钟归服务端） |
//! | . | 暂停时单步一 tick（**仅热座**） |
//! | R | 重开（同一个种子 → 同一局）。联机时打印一行然后什么都不做 |
//! | L | **重放校验**：用记下的输入日志从头跑一遍，比对哈希（§3.5 的微缩版） |
//! | Esc | 退出 |
//!
//! 瞄准和力度发的是**绝对值**，而基准取自 `State`（不是宿主自己记的一份）
//! —— 见 `InputFrame::aim` 的注释。宿主自己记一份的后果是：联机时
//! 对手的准星画不出来，而本地热座下这件事看不出来。
//!
//! 唯一的例外是联机模式下的**合成缓冲**（[`controls`]）：它记的不是
//! "角度是多少"，而是"这条请求我发过了吗"。它是没有预测时的权宜，
//! 该在 M4.5 被删掉。
//!
//! ## 它为什么要走 `Terrain::blit` 而不是直接读 `State.terrain`
//!
//! 它**可以**直接读 —— 它和 `sim` 在同一个进程里，`cells` 是 `pub`。
//! 但 Unity 壳和 Go 宿主不能：它们只有 `sim_terrain_blit` 那个 FFI 口子。
//! 如果开发宿主走一条别人走不了的捷径，那么"在窗口里看着对"就不再
//! 蕴含"在 Unity 里看着对" —— 而这个 crate 存在的全部价值就是那个蕴含。
//!
//! 所以这个 crate 里每一次对 `sim` 的调用都有一个 FFI 对应物：
//!
//! | 这里调的 | FFI 上是 |
//! |---|---|
//! | `golden::setup` | `sim_init` + `sim_load_test_map` + `sim_load_default_weapons` + `sim_place_worms` |
//! | `replay::open`（联机，`roomnet` 里） | 同上四步，参数来自 `Welcome` |
//! | `render_view` | `sim_render_view` |
//! | `Terrain::blit` | `sim_terrain_blit` |
//! | `Event::carved_rect` | `sim_carved_rect` |
//! | `Worm::muzzle` | `sim_muzzle` |
//! | `Turn::accepts_from` | `sim_accepts_input` |
//! | `step::girder_target`（钢梁预览） | `sim_girder_rect` |
//!
//! 最后两行是 M2 加的。它们本来都可以在宿主侧"顺手算一下"（炮口 =
//! 中心 + 10 像素、能不能操作 = 相位是不是 1）—— 而那就是 §4.1 说的
//! 第二份实现：算错了不报错，只是准星偏一点、或者在不该能动的时候能动。
//!
//! 同理：地形**不是每帧重画**的。只在 `TerrainCarved` 到达时重画那一个
//! 矩形（§4.6），而那个矩形是**问出来的**（`Event::carved_rect`，
//! FFI 上是 `sim_carved_rect`）—— 和 Unity 壳将来要写的那几行是同一条
//! 路径、同一个算法。壳自己做那三步换算的话，错了不会报错。

mod controls;
mod draw;
mod online;
mod replay_fetch;
mod replay_view;
mod shop;

use loc::{fmt1, fmt2, Lang, Msg};
use minifb::{Key, KeyRepeat, Window, WindowOptions};
use std::process::ExitCode;
use std::time::{Duration, Instant};

use sim::content::{apply_content_text, Content};
use sim::terrain::Terrain;
use sim::worm::team_of;
use sim::{
    golden, hash, render_view, sim_step, EventSink, InputFrame, Rect, RenderView, Scratch, State,
};

use controls::Controls;
use draw::{absorb_events, draw_frame, phase_name, Canvas, Hud, Rope, Worn, H, W};

/// tick 长度。sim 里没有 `deltaTime`（§3.6），这个数只属于宿主。
pub(crate) const TICK: Duration = Duration::from_nanos(16_666_667);

/// 标题栏哈希的重算间隔（tick）。
///
/// `State` 是 530 KB，而 `hash_state` 是逐字节 FNV-1a —— 每帧算一次
/// 在 debug build 里是 31 MB/s 的白工，够把 60 fps 吃掉。
/// **不换成更快的哈希**：它跨平台逐位一致这件事就是它的全部意义（§3.5）。
/// 要省的是调用次数，不是算法。
pub(crate) const HASH_EVERY: u32 = 30;

/// 固定种子。**同一个种子必须给出同一局** —— 这是 `R` 键要演示的事。
///
/// 直接取 golden 场景的那两个种子，不自己定：于是这个窗口里的地图
/// 和 12 格矩阵里跑的是**同一张**图（`golden::setup`），
/// 「看着对」和「哈希对」说的是同一件事（验收 ④）。
///
/// **只在热座模式下有意义**：联机时这一局的种子来自服务端的 `Welcome`。
const SEED: u64 = golden::M0_SEED;

/// 宿主侧的一局（热座）。注意四块内存都在**宿主**手里：
/// `Scratch` 不在 `State` 里（§3.1b），`EventSink` 也不在。
///
/// 联机那一半没有这个结构 —— 同样的四块内存住在 `roomnet::Client` 里，
/// 因为那边还要管权威帧的入桶和回合边界的自报。
struct Harness {
    /// 装箱：530 KB，而且 `State` 是 `Copy`（`Pod` 要求），
    /// 一次不小心的赋值就是一次 530 KB 的拷贝。只走 `&mut`。
    state: Box<State>,
    scratch: Box<Scratch>,
    events: EventSink,
    view: Box<RenderView>,
    /// 本 tick 要喂进去的输入。每 tick 清空。
    pending: Vec<InputFrame>,
    /// 全部历史输入。重放校验用的就是它 ——
    /// **输入日志便宜，重放便宜，快照贵**（§7.3）。
    log: Vec<InputFrame>,
    /// 这一局的地图种子。`reset` 和 `L`（重放校验）**必须**用同一个 ——
    /// 否则重放在另一张图上跑，哈希对不上，而那不是 sim 的错。
    map_seed: u64,
    content: Content,
}

/// 开一局：golden 的开局契约 + 选定的地图和内容。
fn setup(s: &mut State, map_seed: u64, content: &Content) {
    sim::replay::open_with_content(s, &golden::spec(), map_seed, content)
        .expect("the hot-seat content was validated before opening the match");
}

impl Harness {
    fn new(map_seed: u64, content: Content) -> Harness {
        let mut h = Harness {
            // `zeroed_box` 而不是 `Box::new(State::…)`：后者先在栈上造一份
            // 530 KB 的临时量再搬进堆里。
            state: bytemuck::zeroed_box::<State>(),
            // 128 KB，同理。宿主分配一次，每 tick 借给 sim。
            scratch: bytemuck::zeroed_box::<Scratch>(),
            events: EventSink::default(),
            view: Box::<RenderView>::default(),
            pending: Vec::new(),
            log: Vec::new(),
            map_seed,
            content,
        };
        h.reset();
        h
    }

    fn reset(&mut self) {
        // 一份实现，矩阵和窗口共用（`golden::setup` = `init` + 铺同一张图
        // + 同一张武器表 + 摆虫子）。
        setup(&mut self.state, self.map_seed, &self.content);
        self.events.clear();
        self.pending.clear();
        self.log.clear();
    }

    /// 本地玩家的席位 = 当前虫子的队伍。
    ///
    /// 热座所以永远是"轮到的那一队"。联机时这个数来自服务端
    /// （§5.4：`slot` 是服务端填的，`Client::seat()`），**不由客户端
    /// 自己算** —— 但那条规则守的是别人不能冒充我，而这里只有一个人。
    ///
    /// 队伍走 `worm::team_of`，不写 `% 4`：派生数据只有一份实现（§4.1）。
    fn slot(&self) -> u8 {
        team_of(self.state.turn.worm as usize)
    }

    fn step(&mut self) {
        sim_step(
            &mut self.state,
            &mut self.scratch,
            &self.pending,
            &mut self.events,
        );
        self.pending.clear();
    }

    fn push(&mut self, mut f: InputFrame) {
        f.tick = self.state.tick;
        self.pending.push(f);
        self.log.push(f);
    }

    /// 用输入日志从头重跑，比对最终哈希。
    ///
    /// 这是 §3.5 验收矩阵的单机微缩版：真正的矩阵是
    /// 4 个目标 × 3 种 `scratch` 预填 = 12 次同录像哈希比对。
    /// 这里只有 1 次，但它在**每次手动改参数之后立刻可用**。
    fn verify_replay(&self) -> (u64, u64, u32) {
        let mut s = bytemuck::zeroed_box::<State>();
        setup(&mut s, self.map_seed, &self.content);
        // 预填 0xFF 而不是 0：如果 sim 读了自己未写入的 scratch 字节，
        // 这里就会和实时跑出来的哈希不一样（scratch.rs 的不变量）。
        let mut scratch = bytemuck::zeroed_box::<Scratch>();
        for w in scratch.visited.iter_mut() {
            *w = u64::MAX;
        }
        scratch.n_spans = 0;
        let mut ev = EventSink::default();

        let target = self.state.tick;
        let mut cursor = 0usize;
        for t in 0..target {
            let start = cursor;
            while cursor < self.log.len() && self.log[cursor].tick == t {
                cursor += 1;
            }
            ev.clear();
            sim_step(&mut s, &mut scratch, &self.log[start..cursor], &mut ev);
        }
        (hash::hash_state(&self.state), hash::hash_state(&s), target)
    }
}

// ── 参数 ────────────────────────────────────────────────────────

#[derive(Debug)]
struct Args {
    lang: Lang,
    /// `Some(addr)` = 联机模式。
    connect: Option<String>,
    seat: u8,
    room: u64,
    /// `Some(url)` = 先在撮合器排队，房间 / 席位 / 票都由它给。
    matchq: Option<String>,
    replay: Option<String>,
    rules: Option<String>,
    account: u64,
    /// `--name`：在 `--gate` 以 dev 平台登录，带会话排队（账号模式）。
    name: Option<String>,
    gate: String,
    /// `--islands`：热座用岛屿地图（有水）。
    islands: bool,
    /// `--api`：经济服务（`apid`）。`--match --name` 时登录之后问它钱包和等级分，
    /// 排到之后再拿这一局的名册（每个席位坐的是谁、戴着什么），一局打完再问一次
    /// 钱包和等级分、打出差值。连不上就不看，照样打。
    api: String,
    /// `--shop`：登录之后打出商城目录（不打局）。
    shop: bool,
    /// `--buy ID`：登录之后买这一件，打出钱包（不打局）。
    buy: Option<String>,
    /// `--wear ID`：登录之后戴上这一件已有的，打着的一览（不打局）。
    wear: Option<String>,
    /// `--fetch-replay BATTLE`：登录之后向 apid 拿这一局的 `.wrpl`，存成文件再打开看。
    fetch_replay: Option<String>,
    /// `-o FILE`：`--fetch-replay` 落到哪（默认 `<battle>.wrpl`）。
    out: Option<String>,
}

/// 挑语言：显式 `--lang` > 环境变量 `SIM_LANG` > 英文。
///
/// 和 `sim-check` 同一套顺序。**不**读系统 locale：开发工具的输出
/// 要能贴进 issue 里，所以默认那一份必须是可预测的同一种语言。
fn parse_args() -> Args {
    let mut args: Vec<String> = std::env::args().skip(1).collect();
    let lang = match loc::take_lang_flag(&mut args) {
        Ok(Some(l)) => l,
        Ok(None) => std::env::var("SIM_LANG")
            .ok()
            .and_then(|v| Lang::parse(&v))
            .unwrap_or_default(),
        Err(tag) => {
            eprintln!("sim-dev: {}", fmt1(Msg::LangUnknown.get(Lang::En), &tag));
            eprintln!("{}", Msg::DevUsage.get(Lang::En));
            std::process::exit(2);
        }
    };
    match parse_rest(lang, args) {
        Ok(a) => a,
        Err(msg) => bail(lang, msg),
    }
}

/// `--lang` 已经摘掉之后的那一半：返回 `Err(要说的话)` 而不是直接退出，
/// 于是"哪些旗子互斥"能被测。
fn parse_rest(lang: Lang, args: Vec<String>) -> Result<Args, String> {
    let mut a = Args {
        lang,
        connect: None,
        seat: 0,
        room: 1,
        matchq: None,
        replay: None,
        rules: None,
        account: 0,
        name: None,
        gate: "http://127.0.0.1:7900".to_string(),
        islands: false,
        api: "http://127.0.0.1:7960".to_string(),
        shop: false,
        buy: None,
        wear: None,
        fetch_replay: None,
        out: None,
    };
    // `-x` 和 `--x` 都收。带值的那几个先把值取出来，于是下面那张表只做
    // 赋值 —— "忘了 `i += 1`"这类错在一张表里出现过一次就会出现三次。
    let mut i = 0;
    while i < args.len() {
        let name = args[i].trim_start_matches('-').to_string();
        let mut value = String::new();
        if matches!(
            name.as_str(),
            "connect"
                | "seat"
                | "room"
                | "match"
                | "account"
                | "name"
                | "gate"
                | "api"
                | "replay"
                | "rules"
                | "buy"
                | "wear"
                | "fetch-replay"
                | "o"
        ) {
            i += 1;
            match args.get(i) {
                Some(v) => value = v.clone(),
                None => return Err(fmt1(Msg::ArgNeedsValue.get(lang), &name)),
            }
        }
        match name.as_str() {
            "connect" => a.connect = Some(value),
            "seat" => a.seat = num(lang, &value, &name)?,
            "room" => a.room = num(lang, &value, &name)?,
            "match" => a.matchq = Some(value),
            "replay" => a.replay = Some(value),
            "rules" => a.rules = Some(value),
            "account" => a.account = num(lang, &value, &name)?,
            "name" => a.name = Some(value),
            "gate" => a.gate = value,
            "islands" => a.islands = true,
            "api" => a.api = value,
            "shop" => a.shop = true,
            "buy" => a.buy = Some(value),
            "wear" => a.wear = Some(value),
            "fetch-replay" => a.fetch_replay = Some(value),
            "o" => a.out = Some(value),
            "h" | "help" => {
                println!("{}", Msg::DevUsage.get(lang));
                std::process::exit(0);
            }
            _ => return Err(fmt1(Msg::ArgUnknown.get(lang), &args[i])),
        }
        i += 1;
    }
    if a.replay.is_some() && (a.connect.is_some() || a.matchq.is_some() || a.islands) {
        return Err(Msg::DevUsage.get(lang).to_string());
    }
    if a.rules.is_some() && (a.connect.is_some() || a.matchq.is_some() || a.replay.is_some()) {
        return Err(Msg::DevRulesLocalOnly.get(lang).to_string());
    }
    if a.matchq.is_some() && (a.connect.is_some() || (a.account == 0) == a.name.is_none()) {
        // 排队给的就是地址和席位：两个都给的话不知道该听谁的。身份要么是
        // 一个名字（登录拿会话），要么是一个号码（`-dev` 的撮合器），只能是一个。
        return Err(Msg::DevUsage.get(lang).to_string());
    }
    let shop = a.shop || a.buy.is_some() || a.wear.is_some();
    let plays = a.connect.is_some()
        || a.matchq.is_some()
        || a.replay.is_some()
        || a.rules.is_some()
        || a.islands;
    let picked = [a.shop, a.buy.is_some(), a.wear.is_some()]
        .iter()
        .filter(|p| **p)
        .count();
    if picked > 1 || (shop && (a.name.is_none() || plays || a.wear.as_deref() == Some(""))) {
        // 看目录、买东西、戴上都要登录（要名字），只能挑一个，而且和开窗口、排队、
        // 看录像互斥；`--wear` 要一个 id。
        return Err(Msg::DevUsage.get(lang).to_string());
    }
    if let Some(battle) = &a.fetch_replay {
        // 对局号直接拼成文件名（默认 `<battle>.wrpl`）：带斜杠的在连网之前就拒，
        // 和 apid 自己的规则一样。
        if battle.is_empty()
            || battle.len() > 64
            || !battle
                .bytes()
                .all(|c| c.is_ascii_alphanumeric() || c == b'-' || c == b'_')
        {
            return Err(fmt1(Msg::DevReplayBadId.get(lang), battle));
        }
        if a.name.is_none() || plays || shop {
            return Err(Msg::DevUsage.get(lang).to_string());
        }
    }
    if a.out.is_some() && a.fetch_replay.is_none() {
        return Err(Msg::DevUsage.get(lang).to_string());
    }
    Ok(a)
}

fn num<T: std::str::FromStr>(lang: Lang, s: &str, what: &str) -> Result<T, String> {
    match s.parse() {
        Ok(v) => Ok(v),
        Err(_) => Err(fmt1(Msg::ArgNeedsNumber.get(lang), what)),
    }
}

fn bail(lang: Lang, msg: String) -> ! {
    eprintln!("{}", complaint(lang, &msg));
    std::process::exit(2)
}

/// 退出前打的东西：原因本身就是用法（旗子互斥、少了 `--name`）时只打一遍；别的原因
/// 前面多一行 `sim-dev: …`，后面照旧跟一遍用法。
fn complaint(lang: Lang, msg: &str) -> String {
    let usage = Msg::DevUsage.get(lang);
    if msg == usage {
        usage.to_string()
    } else {
        format!("sim-dev: {msg}\n{usage}")
    }
}

fn main() -> ExitCode {
    let a = parse_args();
    if a.shop || a.buy.is_some() || a.wear.is_some() {
        return shop::run(
            a.lang,
            &a.gate,
            &a.api,
            a.name.as_deref().unwrap_or_default(),
            a.buy.as_deref(),
            a.wear.as_deref(),
        );
    }
    if let Some(battle) = &a.fetch_replay {
        return replay_fetch::run(
            a.lang,
            &a.gate,
            &a.api,
            a.name.as_deref().unwrap_or_default(),
            battle,
            a.out.as_deref(),
        );
    }
    if let Some(path) = &a.replay {
        return replay_view::run(a.lang, path);
    }
    if let Some(url) = &a.matchq {
        let mut acct = None;
        let who = match &a.name {
            Some(name) => match roomnet::signin(&a.gate, name) {
                Ok((player, session)) => {
                    println!(
                        "{}",
                        fmt2(Msg::DevSignedIn.get(a.lang), name, &player.to_string())
                    );
                    acct = online::AccountCtx::fetch(a.lang, &a.api, &session);
                    roomnet::Who::Session(session)
                }
                Err(e) => {
                    eprintln!("sim-dev: {e}");
                    return ExitCode::from(2);
                }
            },
            None => roomnet::Who::Account(a.account),
        };
        println!("{}", fmt1(Msg::DevQueueing.get(a.lang), url));
        return match roomnet::queue(url, &who) {
            Ok(q) => {
                // 排到了：拿对局号换名册（对手是谁、戴着什么）。换不到不挡打局。
                // 排到了：拿对局号换名册（对手是谁、戴着什么）。换不到不挡打局。
                let mut worn = Vec::new();
                if let (roomnet::Who::Session(session), false) = (&who, q.battle.is_empty()) {
                    match roomnet::roster(&a.api, session, &q.battle) {
                        Ok(seats) => {
                            print!("{}", shop::roster(a.lang, &seats));
                            // 窗口里把每队戴着的画在头上（`draw.rs` 的 `Worn`）。
                            worn = shop::worn_table(&seats);
                        }
                        Err(e) => println!(
                            "{}",
                            fmt2(
                                Msg::DevRosterUnavailable.get(a.lang),
                                &q.battle,
                                &e.to_string()
                            )
                        ),
                    }
                }
                online::run(a.lang, &q.addr, q.room, q.seat, Some(q.ticket), acct, worn)
            }
            Err(e) => {
                eprintln!("sim-dev: {e}");
                ExitCode::from(2)
            }
        };
    }
    match &a.connect {
        // 联机。退出码有意义（和 `room-check` 同一套），所以 `main` 返回
        // `ExitCode` 而不是 `()`：一局以分叉结束的对战必须让 shell 知道。
        // `--connect` 不经撮合器，没有名册：谁都没戴。
        Some(addr) => online::run(a.lang, addr, a.room, a.seat, None, None, Vec::new()),
        None => hot_seat(a.lang, a.islands, a.rules.as_deref()),
    }
}

fn hot_seat(lang: Lang, islands: bool, rules: Option<&str>) -> ExitCode {
    // `--islands`：同一个种子的岛屿版（海峡 + 水）。不带它就是 golden 那张图 ——
    // 和 12 格矩阵是同一张，`L` 校验的意义才完整。
    let map_seed = if islands {
        sim::terrain::MapKind::Islands.seed(golden::M0_MAP_SEED)
    } else {
        golden::M0_MAP_SEED
    };
    let mut content = Content::default_content();
    if let Some(path) = rules {
        let result = std::fs::read_to_string(path)
            .map_err(|err| err.to_string())
            .and_then(|text| {
                apply_content_text(&mut content, &text)
                    .map_err(|line| fmt1(Msg::DevRulesLine.get(lang), &line.to_string()))
            })
            .and_then(|()| {
                content
                    .validate()
                    .map_err(|err| fmt1(Msg::DevRulesInvalid.get(lang), &format!("{err:?}")))
            });
        if let Err(err) = result {
            eprintln!("sim-dev: {path}: {err}");
            return ExitCode::from(2);
        }
    }
    let mut h = Harness::new(map_seed, content);
    let mut canvas = Canvas::new();
    // 开局把整张地形铺进背景层。**这是全程唯一一次全图重画**，
    // 之后只有爆炸矩形。`Rect` 是左闭右开，所以整图就是 `[0,TW) × [0,TH)`。
    canvas.paint_terrain(&h.state.terrain, h.state.water_level(), Rect::WHOLE);

    // 热座的开局契约就是本机那一份。联机时它来自 `Welcome`。
    let spec = golden::spec();
    let mut controls = Controls::new();
    let mut pending: Vec<InputFrame> = Vec::new();
    let mut paused = false;
    // 绳索的钩点（`draw.rs`）。重开一局时一起清掉。
    let mut rope = Rope::default();
    // 标题栏那个哈希，节流重算（见 `HASH_EVERY`）。
    let mut title_hash = hash::hash_state(&h.state);

    // 两条 panic 文案先取出来：`expect` 的参数在成功路径上也会被求值，
    // 而每帧算一次字符串是白给的开销（clippy::expect_fun_call）。
    let err_open = Msg::DevErrOpenWindow.get(lang);
    let err_present = Msg::DevErrPresent.get(lang);

    let mut window = Window::new("sim-dev — M2", W, H, WindowOptions::default()).expect(err_open);

    println!("sim-dev  M2   SIM_VERSION={}", sim::SIM_VERSION);
    println!("  State   {:>8} B", std::mem::size_of::<State>());
    println!(
        "  Terrain {:>8} B  ({}×{})",
        std::mem::size_of::<Terrain>(),
        W,
        H
    );
    println!("  Scratch {:>8} B", std::mem::size_of::<Scratch>());
    println!("  Input   {:>8} B", std::mem::size_of::<InputFrame>());
    // 摆了几只虫子。`place_worms` 在全空气的地形上一只都摆不下去，
    // 而那一局会在第一次 step 里立刻 GameOver —— 一个值得在开头就看见的数。
    println!(
        "  worms   {:>8} alive",
        h.state.worms.iter().filter(|w| w.alive != 0).count()
    );
    println!("  {}", Msg::DevKeyHelp.get(lang));

    let mut next = Instant::now();
    while window.is_open() && !window.is_key_down(Key::Escape) {
        // ── 输入 → InputFrame ───────────────────────────────────
        //
        // 一份实现，两种模式共用（`controls.rs`）。`grace = 0` 让合成缓冲
        // 在下一帧必定超时，于是热座下它是一个恒等变换 —— 基准仍然是
        // `State` 里那个值，和第一刀逐字节一致。
        let slot = h.slot();
        pending.clear();
        controls.poll(&window, &h.state, slot, 0, &mut pending);
        for f in pending.drain(..) {
            // tick 由 `Harness::push` 填 —— 宿主不猜 tick。
            h.push(f);
        }

        if window.is_key_pressed(Key::P, KeyRepeat::No) {
            paused = !paused;
        }
        if window.is_key_pressed(Key::R, KeyRepeat::No) {
            h.reset();
            rope = Rope::default();
            canvas.paint_terrain(&h.state.terrain, h.state.water_level(), Rect::WHOLE);
            title_hash = hash::hash_state(&h.state);
            println!("{}", fmt1(Msg::DevReset.get(lang), &format!("{SEED:#x}")));
        }
        if window.is_key_pressed(Key::L, KeyRepeat::No) {
            let (live, replay, ticks) = h.verify_replay();
            let verdict = if live == replay { "OK" } else { "MISMATCH" };
            println!(
                "-- replay {:<8} ticks={} inputs={}  live={:#018x} replay={:#018x}",
                verdict,
                ticks,
                h.log.len(),
                live,
                replay
            );
        }

        // ── 推进 ────────────────────────────────────────────────
        //
        // **瞄准相位也要 step**（§3.6 的修正）：回合计时、虫子下落、
        // 风都在 tick 里。"没人动所以不用 step"会让超时换手永远不发生。
        let do_step = !paused || window.is_key_pressed(Key::Period, KeyRepeat::Yes);
        if do_step {
            h.step();
            // 事件要先收集再用：下面要 `&mut canvas` 和 `&h.state.terrain`，
            // 而 `h.events` 的借用会一直活到循环结束。
            let dirty = absorb_events(h.state.tick, h.events.as_slice());
            rope.absorb(h.events.as_slice());
            if h.events.dropped != 0 {
                println!(
                    "{}",
                    fmt1(
                        Msg::DevEventOverflow.get(lang),
                        &h.events.dropped.to_string()
                    )
                );
            }
            // 地表塌了之后虫子自己会掉下来（§4.4），宿主不用管。
            canvas.paint_terrain(&h.state.terrain, h.state.water_level(), dirty);
            if h.state.tick.is_multiple_of(HASH_EVERY) {
                title_hash = hash::hash_state(&h.state);
            }
        }

        // ── 画 ──────────────────────────────────────────────────
        render_view(&h.state, &mut h.view);
        draw_frame(
            &mut canvas,
            &h.state,
            &h.view,
            &spec,
            slot,
            Hud {
                // 热座下 `grace = 0`，所以这个瞄准恒等于 `h.state.turn` ——
                // 同一行代码，联机下才是那个"我请求过的值"。
                aim: controls.requested(&h.state),
                flash: controls.flash(),
                rope,
            },
            // 热座没有名册：谁都没戴。
            Worn::default(),
        );
        controls.fade();
        window
            .update_with_buffer(&canvas.buf, W, H)
            .expect(err_present);

        // 标题栏 = 没有字体时唯一的文字 HUD。顺序是"这一局在哪儿"
        // （tick / 回合 / 相位 / 谁）、"我在干什么"（角度 / 力度 / 武器）、
        // "它还确定吗"（哈希）。
        //
        // 这里的 `aim` / `pow` 刻意取 **`State` 里那两个**，而画面上的准星
        // 取 `controls.requested`。联机下这两个数会差一个确认窗口 ——
        // 那不是 bug，而是标题栏这一行的全部用处：它和旁边的哈希一起
        // 回答"sim 现在认为是什么"。把它也改成请求值，就没有任何地方
        // 还看得到真相了。热座下两者恒等。
        // 选着钢梁时标题栏多一段"这一队还剩几根 / 一局几根"，和画面上的小方块是同一对数
        // （都来自 `RenderView`）。不限量是 ∞。
        let girder_hud = if h.state.weapons.get(h.view.turn.weapon as u16).girder() {
            let left = h.view.girders_left[slot as usize % sim::worm::MAX_TEAMS];
            if h.view.girder_limit == 0 {
                "  girders inf".to_string()
            } else {
                format!("  girders {left}/{}", h.view.girder_limit)
            }
        } else {
            String::new()
        };
        window.set_title(&format!(
            "sim-dev — tick {}  turn {} {} worm {}/T{}  aim {}/{}  pow {}  wpn {}{}  proj {}  hash {:#018x}{}",
            h.state.tick,
            h.view.turn.index,
            phase_name(h.view.turn.phase),
            h.view.turn.worm,
            slot,
            h.view.turn.aim,
            sim::trig::ANGLE_STEPS,
            h.view.turn.power,
            h.view.turn.weapon,
            girder_hud,
            h.state.proj_count,
            title_hash,
            if paused { Msg::DevPaused.get(lang) } else { "" }
        ));

        // 自己控节拍，不用 minifb 的限速 API —— 少一个会变的依赖面。
        next += TICK;
        let now = Instant::now();
        if next > now {
            std::thread::sleep(next - now);
        } else {
            next = now;
        }
    }
    ExitCode::SUCCESS
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hot_seat_reset_and_replay_keep_custom_content() {
        let mut content = Content::default_content();
        apply_content_text(&mut content, "weapon.0.damage = 24").unwrap();
        let mut game = Harness::new(golden::M0_MAP_SEED, content);
        for tick in 0..185 {
            for input in golden::M0_SCRIPT.iter().filter(|input| input.tick == tick) {
                game.push(*input);
            }
            game.step();
        }
        assert_eq!(game.state.worms[1].hp, 86);
        let (live, replayed, tick) = game.verify_replay();
        assert_eq!(tick, 185);
        assert_eq!(live, replayed);
        game.reset();
        assert_eq!(game.state.tick, 0);
        assert_eq!(game.state.weapons.slots[0].damage, 24);
    }

    /// `--shop` / `--buy ID` 要一个名字（登录要它），而且和开窗口、打局、看录像的
    /// 那几个旗子互斥：一帧 neither 开窗口也不排队。
    #[test]
    fn shop_flags_need_a_name_and_exclude_the_play_flags() {
        let a = parse_rest(Lang::En, words(&["--shop", "--name", "alice"])).unwrap();
        assert!(a.shop && a.buy.is_none());
        assert_eq!(a.name.as_deref(), Some("alice"));
        let a = parse_rest(Lang::En, words(&["--buy", "hat_party", "--name", "alice"])).unwrap();
        assert_eq!(a.buy.as_deref(), Some("hat_party"));
        assert!(!a.shop);
        // `--wear ID` 是这一家子的第三个：戴上已有的那件；和 `--shop` / `--buy` 二选一。
        let a = parse_rest(Lang::En, words(&["--wear", "hat_party", "--name", "alice"])).unwrap();
        assert_eq!(a.wear.as_deref(), Some("hat_party"));
        assert!(!a.shop && a.buy.is_none());
        for bad in [
            words(&["--shop"]),
            words(&["--buy", "hat_party"]),
            words(&["--wear", "hat_party"]),
            words(&["--wear", "", "--name", "a"]),
            words(&["--wear", "hat_party", "--name", "a", "--shop"]),
            words(&["--wear", "hat_party", "--name", "a", "--buy", "hat_crown"]),
            words(&["--shop", "--name", "a", "--match", "http://127.0.0.1:1"]),
            words(&["--shop", "--name", "a", "--connect", "127.0.0.1:1"]),
            words(&["--buy", "hat_party", "--name", "a", "--replay", "f.wrpl"]),
            words(&["--shop", "--name", "a", "--rules", "f.txt"]),
        ] {
            let err = parse_rest(Lang::En, bad).unwrap_err();
            assert!(err.contains("usage: sim-dev"), "{err}");
        }
    }

    fn words(s: &[&str]) -> Vec<String> {
        s.iter().map(|w| w.to_string()).collect()
    }

    /// `--fetch-replay BATTLE` 要一个名字（登录要它），落成 `<battle>.wrpl` 或者 `-o FILE`；对局号直接拼成
    /// 文件名，所以带斜杠的在**连网之前**就拒；它和看录像、开窗口、排队的旗子互斥，`-o` 只跟它一起用。
    #[test]
    fn fetch_replay_needs_a_name_and_a_safe_battle_id() {
        let a = parse_rest(Lang::En, words(&["--fetch-replay", "b_1-x", "--name", "a"])).unwrap();
        assert_eq!(a.fetch_replay.as_deref(), Some("b_1-x"));
        assert_eq!(a.out.as_deref(), None);
        let a = parse_rest(
            Lang::En,
            words(&["--fetch-replay", "b1", "--name", "a", "-o", "x.wrpl"]),
        )
        .unwrap();
        assert_eq!(a.out.as_deref(), Some("x.wrpl"));
        for (bad, want) in [
            (words(&["--fetch-replay", "b1"]), "usage: sim-dev"),
            (
                words(&["--fetch-replay", "b1", "--name", "a", "--replay", "f.wrpl"]),
                "usage: sim-dev",
            ),
            (
                words(&[
                    "--fetch-replay",
                    "b1",
                    "--name",
                    "a",
                    "--match",
                    "http://127.0.0.1:1",
                ]),
                "usage: sim-dev",
            ),
            (
                words(&["--fetch-replay", "b1", "--name", "a", "--shop"]),
                "usage: sim-dev",
            ),
            (words(&["-o", "x.wrpl", "--name", "a"]), "usage: sim-dev"),
            (
                words(&["--fetch-replay", "a/b", "--name", "a"]),
                "battle id",
            ),
            (words(&["--fetch-replay", "", "--name", "a"]), "battle id"),
            (
                words(&["--fetch-replay", &"x".repeat(65), "--name", "a"]),
                "battle id",
            ),
        ] {
            let err = parse_rest(Lang::En, bad).unwrap_err();
            assert!(err.contains(want), "{err}");
        }
    }

    /// 退出前打的东西：原因本身就是用法（旗子互斥、少了 `--name`）时只打一遍 —— 之前 `--fetch-replay`
    /// 不带 `--name` 把用法打了两遍。别的原因前面多一行 `sim-dev: …`，后面照旧跟一遍用法。
    #[test]
    fn the_usage_is_printed_once_when_it_is_the_complaint() {
        for lang in [Lang::En, Lang::Zh] {
            let usage = Msg::DevUsage.get(lang);
            let first = usage.lines().next().unwrap();
            let said = complaint(lang, usage);
            assert_eq!(said.matches(first).count(), 1, "{said}");
            assert!(!said.contains("sim-dev: usage"), "{said}");
        }
        let said = complaint(Lang::En, "something else");
        assert!(said.starts_with("sim-dev: something else\n"), "{said}");
        let first = Msg::DevUsage.get(Lang::En).lines().next().unwrap();
        assert_eq!(said.matches(first).count(), 1, "{said}");
    }
}
