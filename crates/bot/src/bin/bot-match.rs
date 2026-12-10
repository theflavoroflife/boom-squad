//! # bot-match —— 把一局真的打完，然后问两个问题
//!
//! ```text
//! bot-match 988 candidates/turn  budget 988  vs baseline  position-weight 2  lang=en
//! match    map 0xa17e0001  bot seat 0  winner team  0  turns   7  nodes   6300  unknown   0  OK
//! match    map 0xa17e0001  bot seat 1  winner team  1  turns   7  nodes   5312  unknown   0  OK
//! …
//! replay   8 matches, 0 diverged  tiles_peak 10/128   OK
//! strength 4 seeds, bot 8 / baseline 0 / stalled 0, damage 3200 vs 45  OK
//! RESULT   PASS
//! ```
//!
//! 两个问题，刻意分成两行：
//!
//! | 行 | 问的问题 | 它为什么不能和另一行合并 |
//! |---|---|---|
//! | `replay` | bot **吐出的意图**能不能原样放回来 | 这是确定性那一侧的事。一个很弱的 bot 也该通过 |
//! | `strength` | 搜索比对手强吗 | 这是"它在下棋"那一侧的事。一个永远 `EndTurn` 的 bot 通过上一行，栽在这一行 |
//!
//! `strength` 的对手有两个（`--vs`），判据也跟着换：
//!
//! | `--vs` | 对手 | 判据 |
//! |---|---|---|
//! | `baseline`（默认） | 固定角度 + 默认力度 | 胜场 ≥ 3/4，伤害 > 4 倍 |
//! | `old` | 上一版的 bot：开火前不动，分数只看伤害 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//!
//! 第二行是给"改了评分 / 加了搜索的一层"用的：固定角度太弱，赢它说明不了新改动没把
//! bot 弄弱。`--position-weight` 和 `--islands` 是为它配的两个旋钮：前者调位置价值
//! 的权重 λ，后者换到有水的图 —— 默认那类图没有水，位置价值里最大的那一项
//! 在那儿是个常数（见 [`map_seed`]）。
//!
//! ## 为什么它是一个 bin，而不只是 `tests/bot.rs` 里的一条
//!
//! 两个理由，都不是"测试不够用"：
//!
//! 1. 它是 ARCHITECTURE §8.5 那条「CI 自动平衡性测试」的第一块地基 ——
//!    「3 号武器伤害 +10 之后胜率从 52% 变成 71%」要的就是这个形状：
//!    一条命令、一堆种子、几个数字。`#[test]` 的输出是通过/失败，
//!    而平衡性要的是**那几个数**。
//! 2. 它能用比闸大得多的预算跑（`--budget`），而闸必须在 arm64 的 qemu 里
//!    几秒钟跑完。两种规模要能分别调。
//!
//! ## 输出里哪些词会变、哪些不会
//!
//! 照 `sim-check` 的规矩：左边那一列（`match` / `replay` / `strength` /
//! `RESULT`）和判定词（`OK` / `FAIL` / `PASS` / `DIVERGED` / `WEAK`）
//! **不随语言变**，CI 要 grep 它们。只有散文走 `loc`。
//!
//! ## 这个 bin 分不出的那件事
//!
//! `--vs old` 的对手和新 bot 差着**两样**（不先动、分数里没有位置价值），所以它量的是
//! 两样合起来好不好。要把它们分开，把新 bot 的 `--position-weight` 调成 0 再打一遍：
//! 那一跑量的是"只加前奏"。实测（2026-12-10，32 图 × 2 边，岛屿图）两跑都是 43 : 21 ——
//! 位置价值在随机对局里**没有量出收益**（见 `BotConfig::position_weight`）。

use loc::{fmt1, fmt2, Lang, Msg};

use bot::driver::{self, Seat};
use bot::{BotConfig, Budget, Order};
use sim::state::SimSpec;

/// 和 `tests/bot.rs` 里那张一样：瞄准的武器 × 9 个角度 × 3 档力度，加上要目标列的武器 × 8 列。
///
/// 两处同一个网格，是为了 `bot-match` 打出来的那几个数能解释闸为什么绿 ——
/// 换一个网格，"8 胜 0 负"就不再是那条闸量出来的那件事。
const ANGLE_STEP: u16 = 64;
const POWER_LEVELS: u16 = 3;
/// 空袭 / 传送搜几列（和 `tests/bot.rs` 的 `small` 一样）。
const TARGET_COLUMNS: u16 = 8;

/// 第 `i` 张图的种子。`islands` 取有水的那一类（种类在种子的最高字节里）。
///
/// 默认那一类是经典图：**没有水**。于是"离水多远"在那儿退化成"离世界底边
/// 多远"，而经典图的地表到底边比封顶还远 —— 位置价值里最大的那一项在经典图上
/// 是个常数。要看它起不起作用，得打岛屿图。
///
/// 低位种子的来头：`0xA17E_0001` 和 golden 那张地图同源（`M0_MAP_SEED`），
/// 往后顺着加。**不随机取** —— 一个每次换种子的平衡性报告，前后两次
/// 的数字没法比，而能比才是它的全部用处。
fn map_seed(i: u32, islands: bool) -> u64 {
    let low = 0xA17E_0001 + u64::from(i);
    match islands {
        true => sim::terrain::MapKind::seed(sim::terrain::MapKind::Islands, low),
        false => low,
    }
}

/// 开局契约的种子**固定**，只换地图。
///
/// 于是 `--seeds 4` 跑的正好就是
/// `tests/bot.rs::the_bot_beats_a_fixed_angle_baseline` 那 8 局 ——
/// 这个 bin 打出来的数字能解释那条闸为什么绿，反过来也成立。
/// 两边各取一套种子的话，两边的数字就只是碰巧都挺好看。
const SIM_SEED: u64 = 0x5EED_0001;

fn main() {
    let mut seeds: u32 = 4;
    // 0 = 整张网格（数出来的，不是写死的 —— 写死的 81 在加武器那天过期过：网格
    // 124、预算 81，后几把武器没被搜）。
    let mut budget: u32 = 0;
    let mut max_ticks: u32 = 12_000;
    // `--islands`：打有水的岛屿图，而不是经典图。
    let mut islands = false;
    // 对手：`false` = 固定角度的基线，`true` = 上一版的 bot（`--vs old`）。
    let mut vs_old = false;
    // 位置价值的权重 λ = N / 16。`None` = 默认值。
    let mut position_weight: Option<u16> = None;
    let mut verbose = false;

    // 手写参数解析，照 `sim-check` 的先例：几个 flag 不值得一个依赖。
    let mut args: Vec<String> = std::env::args().skip(1).collect();
    let lang = match loc::take_lang_flag(&mut args) {
        Ok(Some(l)) => l,
        Ok(None) => std::env::var("SIM_LANG")
            .ok()
            .and_then(|v| Lang::parse(&v))
            .unwrap_or_default(),
        Err(tag) => die(&fmt1(Msg::LangUnknown.get(Lang::En), &tag), Lang::En),
    };

    let mut it = args.into_iter();
    while let Some(a) = it.next() {
        match a.as_str() {
            "--seeds" => seeds = num(&mut it, "--seeds", lang),
            "--budget" => budget = num(&mut it, "--budget", lang),
            "--max-ticks" => max_ticks = num(&mut it, "--max-ticks", lang),
            "--islands" => islands = true,
            "--vs" => match it.next().as_deref() {
                Some("baseline") => vs_old = false,
                Some("old") => vs_old = true,
                other => die(
                    &fmt1(
                        Msg::ArgUnknown.get(lang),
                        &format!("--vs {}", other.unwrap_or("")),
                    ),
                    lang,
                ),
            },
            "--position-weight" => {
                position_weight = Some(num(&mut it, "--position-weight", lang).min(65_535) as u16)
            }
            "-v" | "--verbose" => verbose = true,
            "-h" | "--help" => {
                println!("{}", Msg::MatchUsage.get(lang));
                return;
            }
            other => die(&fmt1(Msg::ArgUnknown.get(lang), other), lang),
        }
    }

    let cfg = BotConfig {
        // 墙上时间预算在这儿也不用：这个 bin 的输出要能和上一次比
        // （平衡性报告的全部用处），而按时间计预算的两次跑搜的候选数不同。
        budget: Budget::Nodes(if budget == 0 { u32::MAX } else { budget }),
        noise: 0,
        order: Order::Fixed,
        max_rollout_ticks: 300,
        angle_step: ANGLE_STEP,
        power_levels: POWER_LEVELS,
        target_columns: TARGET_COLUMNS,
        // 和 `BotConfig::default()` 同一个开关（见那里的注释）。
        preludes: true,
        position_weight: position_weight.unwrap_or_else(|| BotConfig::default().position_weight),
    };
    // `--vs old` 的对手：和 bot **只差两个开关** —— 不先动、分数只看伤害 ——
    // 于是这一跑量出来的差别只可能来自这两样。
    let foe = if vs_old {
        Seat::Bot(BotConfig {
            preludes: false,
            position_weight: 0,
            ..cfg
        })
    } else {
        Seat::Baseline
    };
    let foe_name = if vs_old { "old" } else { "baseline" };
    let grid = {
        let mut st = bytemuck::zeroed_box::<sim::State>();
        sim::replay::open(&mut st, &spec(), map_seed(0, islands));
        bot::search_size(&st, &cfg) as usize
    };

    let shown = if budget == 0 { grid as u32 } else { budget };
    println!(
        "bot-match {} candidates/turn  budget {shown}  vs {foe_name}  \
         position-weight {}  lang={}",
        grid,
        cfg.position_weight,
        lang.tag()
    );
    if verbose {
        println!(
            "grid     weapons x angles(step {ANGLE_STEP}, upper half) x power({POWER_LEVELS})"
        );
        println!(
            "seeds    {seeds} {} maps x 2 sides  max_ticks {max_ticks}",
            if islands { "island" } else { "classic" }
        );
    }

    let mut pass = true;
    let mut diverged = 0u32;
    let mut bot_wins = 0u32;
    let mut foe_wins = 0u32;
    let mut bot_dealt = 0i64;
    let mut foe_dealt = 0i64;
    let mut stalled = 0u32;
    let mut tiles_peak = 0u32;
    // bot 每次开火选的是哪把（它每一发前都发一帧 `select`）。平衡性报告用：
    // 一把从来没被选过的武器，要么是没被搜到，要么是它不值得用。
    let mut picks = [0u32; sim::weapon::MAX_WEAPONS];

    for i in 0..seeds {
        let seed = map_seed(i, islands);
        let sp = spec();
        // 每张地图打两局，bot 换边。先手优势（先开一炮）和"搜索比对手强"
        // 是两件事，不换边的话它们混在同一个数里。
        for bot_seat in 0..2usize {
            let mut seats = [foe, foe];
            seats[bot_seat] = Seat::Bot(cfg);
            let o = driver::play(&sp, seed, &seats, max_ticks);

            bot_dealt += i64::from(o.damage_taken[1 - bot_seat]);
            foe_dealt += i64::from(o.damage_taken[bot_seat]);
            tiles_peak = tiles_peak.max(o.tiles_peak);
            for f in &o.log {
                if f.slot as usize == bot_seat
                    && f.kind == sim::IntentKind::UseItem as u8
                    && (f.weapon as usize) < picks.len()
                {
                    picks[f.weapon as usize] += 1;
                }
            }
            match o.winner {
                w if w == bot_seat as i32 => bot_wins += 1,
                -1 => stalled += 1,
                _ => foe_wins += 1,
            }

            // 这一局的意图日志必须蕴含这一局。两步：`record` 从干净开局
            // 重跑，`replay` 再带着头部的三道校验走读侧。
            let (recorded, played) = driver::replay_log(&sp, seed, &o);
            let ok = recorded == o.hash && played.as_ref().copied() == Ok(o.hash);
            if !ok {
                diverged += 1;
                pass = false;
            }
            println!(
                "match    map {seed:#x}  bot seat {bot_seat}  winner team {:2}  turns {:3}  \
                 nodes {:6}  unknown {:3}  {}",
                o.winner,
                o.turns,
                o.nodes,
                o.unknown,
                if ok { "OK" } else { "DIVERGED" }
            );
            if !ok && verbose {
                println!(
                    "         live {:#018x}  record {recorded:#018x}  replay {played:?}",
                    o.hash
                );
            }
        }
    }

    let matches = seeds * 2;
    if verbose {
        let used: Vec<String> = picks
            .iter()
            .enumerate()
            .filter(|(_, &n)| n > 0)
            .map(|(w, n)| format!("{w}:{n}"))
            .collect();
        println!("weapons  bot picks by slot  {}", used.join("  "));
    }
    println!(
        "replay   {matches} matches, {diverged} diverged  tiles_peak {tiles_peak}/128   {}",
        if diverged == 0 { "OK" } else { "FAIL" }
    );

    // 判据跟着对手换（见模块头注释那张表）。对基线的那一组是量出来的
    // （见 `tests/bot.rs::the_bot_beats_a_fixed_angle_baseline` 的注释）。
    let strong = if vs_old {
        bot_wins >= foe_wins && bot_dealt >= foe_dealt
    } else {
        bot_wins * 4 >= matches * 3 && bot_dealt > foe_dealt * 4
    };
    pass &= strong;
    println!(
        "strength {seeds} seeds, bot {bot_wins} / {foe_name} {foe_wins} / stalled {stalled}, \
         damage {bot_dealt} vs {foe_dealt}  {}",
        if strong { "OK" } else { "WEAK" }
    );
    if !strong {
        let hint = if vs_old {
            fmt1(Msg::MatchHintNotBetter.get(lang), "--position-weight N")
        } else {
            fmt2(
                Msg::MatchHintWeak.get(lang),
                &bot_dealt.to_string(),
                &foe_dealt.to_string(),
            )
        };
        println!("         {hint}");
    }
    if stalled != 0 {
        println!("         {}", Msg::MatchHintStalled.get(lang));
    }

    println!("RESULT   {}", if pass { "PASS" } else { "FAIL" });
    if !pass {
        std::process::exit(1);
    }
}

/// `turn_ticks` 压到 300（golden 用的也是这个数）。
///
/// `m0_default` 的 1800 是给人用的；这里 bot 一个回合只想一次，所以
/// 它打不出去的那个回合会一直空等到超时，而 1800 会让一次这样的回合
/// 吃掉半局的 tick 预算。
fn spec() -> SimSpec {
    let mut s = SimSpec::m0_default(SIM_SEED);
    s.turn_ticks = 300;
    s
}

fn num(it: &mut impl Iterator<Item = String>, flag: &str, lang: Lang) -> u32 {
    it.next()
        .and_then(|v| v.parse().ok())
        .unwrap_or_else(|| die(&fmt1(Msg::ArgNeedsNumber.get(lang), flag), lang))
}

fn die(msg: &str, lang: Lang) -> ! {
    eprintln!("bot-match: {msg}");
    eprintln!("{}", Msg::MatchUsage.get(lang));
    std::process::exit(2);
}
