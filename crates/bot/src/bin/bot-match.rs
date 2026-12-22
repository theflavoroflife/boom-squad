//! # bot-match —— 把一局真的打完，然后问两个问题
//!
//! ```text
//! bot-match 988 candidates/turn  budget 988  vs baseline  position-weight 2  lang=en
//! match    map 0xa17e0001  bot seat 0  winner team  0  turns   7  nodes   6300  unknown   0  OK
//! match    map 0xa17e0001  bot seat 1  winner team  1  turns   7  nodes   5312  unknown   0  OK
//! …
//! replay   8 matches, 0 diverged  tiles_peak 10/128   OK
//! preludes  31 moves, 0 ropes (0 swings), in 0 of 8 matches, 0 passes
//! swings    7 by card  3 2 1 1 0 0 0 0  (pull-and-release, pull-and-release, pull-and-release, pull-and-release, hold-left, hold-right, hold-left, hold-right)
//! walled    12 turn starts: standing 9, move 2, rope-only 1, swing-only 0, nothing 0; roped 1 (1 of the rope-only)
//! bridged   12 turn starts: girder laid 9, harder shot 2 (opens 1, double 2)
//! strength 4 seeds, bot 8 / baseline 0 / stalled 0, damage 3200 vs 45, lost to water 0 vs 0  OK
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
//! `strength` 的对手有七个（`--vs`、`--foe-position-weight`、`--foe-reply`、`--foe-rope`、`--foe-preludes` 和 `--foe-noise`），
//! 判据也跟着换：
//!
//! | 开关 | 对手 | 判据 |
//! |---|---|---|
//! | `--vs baseline`（默认） | 固定角度 + 默认力度 | 胜场 ≥ 3/4，伤害 > 4 倍 |
//! | `--vs old` | 上一版的 bot：开火前不动，分数只看伤害 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//! | `--foe-position-weight N` | **同一个 bot**，同伤害时用不同的位置权重 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//! | `--foe-reply on\|off` | **同一个 bot**，只换动之前算不算对手的回击 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//! | `--foe-rope on\|off` | **同一个 bot**，只换前奏里有没有绳索 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//! | `--foe-preludes on\|off` | **同一个 bot**，只换开火前先不先动（`off` = 只站着打） | 胜场 ≥ 对手，伤害 ≥ 对手 |
//! | `--foe-noise N` | **同一个 bot**，只换出炮那一步的手抖 | 胜场 ≥ 对手，伤害 ≥ 对手 |
//!
//! `--noise N`（受测的 bot 自己抖）和 `--foe-noise N` 是量"手抖值多少"的两条路：前者看它
//! 少打多少，后者看不抖的 bot 多打多少。手抖是 §8.4 那条"别让 bot 太准"的旋钮，联机的
//! bot 从 `bot-seat --noise N` 拿它；默认 0，枪枪都准。
//!
//! 后四行是给"改了评分 / 加了搜索的一层"用的：固定角度太弱，赢它说明不了新改动没把
//! bot 弄弱。`--position-weight`、`--islands` 和 `--water-y` 是为它们配的三个旋钮：
//! 第一个调同伤害时位置增益的取整粒度，后两个换到有水的图、再把水面往上挪 —— 默认那类图没有
//! 水，位置价值里最大的那一项在那儿是个常数（见 [`map_seed`]）；而默认的岛屿图上
//! 最低的地离水面也有 44 行，那一项只在 44..96 行之间变。
//!
//! `--water-y N` 的开局等价于一份只写了 `water_y = N` 的规则文件
//! （[`driver::open_water`]）：同一张图、同一个摆位，只是虫子离水更近。`-v` 的
//! `start` 那一行打印每只虫子开局时离水面多少行 —— 一组图上要是没有虫子站在水边、
//! 整跑也没有虫子淹死（`strength` 行的 `lost to water`），位置价值的好坏在这一跑里
//! 就量不出来。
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
//! ## 把位置价值单独拿出来量
//!
//! `--vs old` 的对手和新 bot 差着**两样**（不先动、分数里没有位置价值），所以它量的是
//! 两样合起来好不好。只量位置价值，用 `--foe-position-weight 0`：对手是同一个 bot，
//! 只把这一项关掉，两个开关（它和 `--vs`）一起给是用法错误。
//!
//! 位置增益只在伤害同分时参与排序。旧版把两项相加的结果和同伤害排序的复测见
//! `BOT-POSITION.md` §8。
//! `--water-drop` 将己方的水风险改为到敞开水面的距离；对手仍按垂直高度估算。
//! 用相同的非零位置权重可只量这一项，例如 `--position-weight 2 --foe-position-weight 2`。
//!
//! ## 把对手的应着单独拿出来量
//!
//! `--reply` 让受测的 bot 在动之前替对手搜一遍回击（`BotConfig::reply`），`--reply off`
//! 关掉它；两个都不给的话跟着库的默认值（2026-12-18 起是开）。只量这一项，用
//! `--foe-reply off`：对手是同一个 bot，只是不算回击。
//!
//! ## 把绳索单独拿出来量
//!
//! `--rope` 让受测的 bot 在前奏里也搜绳索（`BotConfig::rope`，默认关）：朝着上半周的
//! 几个方向甩一根绳，虫子被拉到钩点旁边，再从那儿开火。只量这一项，用
//! `--rope --foe-rope off`：对手是同一个 bot，只是不搜绳索。每一局那一行里的 `ropes N`
//! 是这一局选了几次绳索前奏（两个席位合计，`driver::Outcome::ropes`），收场的 `preludes`
//! 那一行是合计；`-v` 的 `weapons` 那一行里槽 7 的次数是另一次数法（它每一根前面都发一帧
//! `select`），两个数应当相同。
//!
//! ## 没有炮值得开时不白打
//!
//! 最好的一炮一项都不涨（伤害 ≤ 0，位置也不涨）时，bot 发 `EndTurn` 而不是白打一炮
//! （`Report::passed`）—— 动过一步之后和站着不动都一样（站着不动那一半是 2026-12-18 起
//! 的，见 README「绳索」）。每一局那一行里的 `passes N` 是这一局这样结束了几次（两个席位
//! 合计），收场的 `preludes` 那一行是合计；`--walled` 那一行里"都打不到"（`nothing`）的
//! 那些位置就是它长的地方。
//!
//! ## 数一数被墙封死的位置
//!
//! `--walled` 把每一局打完的日志再放一遍，bot **每个回合开始**时站的地方按
//! [`driver::Reach`] 分五类：站着就打得到（`standing`）、跳或走一步才打得到（`move`）、
//! 只有甩一根绳才打得到（`rope-only`）、不荡的绳也到不了、只有拉着拉着松手才打得到
//! （`swing-only`）、怎么都打不到（`nothing`）。分类只看伤害，而且**不看这个 bot 带没带
//! 绳索、会不会荡** —— 问的是地图，不是配置。
//! `roped` 是第一步就甩了绳的决策次数，括号里是其中发生在"没绳索就打不到"的位置上
//! （`rope-only` 和 `swing-only`）的次数。
//!
//! 绳索在联机里值不值得默认开着，看的就是 `rope-only` 加 `swing-only` 这两项：它们在
//! 全部决策里占的份额，就是绳索能救回来的那些回合；`swing-only` 单独那一份是只有会荡
//! 才救得回来的。每一局的那一行缩进（和 `-v` 的细节行一样），收场那一行是合计。
//!
//! ## 数一数桥位
//!
//! `--bridged`（蕴含 `--walled`）对**每一个** bot 回合开始的位置再问一遍：在这儿铺一根
//! 横的钢梁当落脚处（[`driver::bridged`]：身体周围几个方向 × 几个距离，铺在一份拷贝上），
//! 下一回合动一步能打到的最好一炮（`after`）比不铺时最好的那一炮（`now`，站着或者动一步，
//! 不看绳索）狠不狠得多。钢梁只往世界里加实体，对自己打出去的炮只有"当落脚处"这一种用处。
//!
//! 收场那一行（`bridged`）是合计：`girder laid` 是铺得下去至少一根的位置数，`harder shot`
//! 是 `after > now` 的位置数，括号里是其中原本怎么都打不到的（`opens`，`now == 0`）和
//! 狠出一倍以上的（`double`，`after ≥ 2 × now`）。每一局的那一行缩进。没有判定词 ——
//! 它是"要量的数"：bot 该不该学着铺桥（铺一根就是一个回合），看的就是这几项在全部决策里
//! 占的份额。这个数只说"下一炮更狠"，没算对手在铺桥那一回合里打回来的那一炮。
//!
//! 它慢：每个位置多搜二十几遍（每根钢梁一遍），一跑比 `--walled` 长一个数量级。
//!
//! ## 换成默认配置那张网格
//!
//! `--fine` 把上面写死的那张粗网格换成 `BotConfig::default()` 的（33 个角度 × 8 档力度、
//! 32 列，1120 个候选）。`bot-seat` 用的也是那张粗网格，所以这一跑回答的不是"联机里的
//! bot 会怎样"，而是"一项改动在粗网格上量出来了，换一张细九倍的网格还成不成立"。
//! 慢一个数量级，而且打出来的数**不能**和不带它的那些比。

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

/// 对手是谁。`--vs` 选前两个，`--foe-position-weight`、`--foe-reply`、`--foe-rope` 和
/// `--foe-noise` 选后四个；任何两个一起给都是用法错误。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
enum Foe {
    /// 固定角度 + 默认力度。
    Baseline,
    /// 上一版的 bot：开火前不动，分数只看伤害。
    Old,
    /// **同一个 bot**，只换同伤害时使用的位置权重。
    ///
    /// 两边只差这一项，于是这一跑量出来的差别只可能来自它。上一版的 bot
    /// （[`Foe::Old`]）差着两样，量不出这个。
    Position(u16),
    /// **同一个 bot**，只换"动之前算不算对手的回击"（`BotConfig::reply`）。
    Reply(bool),
    /// **同一个 bot**，只换"前奏里搜不搜绳索"（`BotConfig::rope`）。
    Rope(bool),
    /// **同一个 bot**，只换"开火前先不先动"（`BotConfig::preludes`）。`off` 就是托管房间里
    /// "只站着打"的 bot；它和 [`Foe::Old`] 不同，后者连位置价值也关了。
    Preludes(bool),
    /// **同一个 bot**，只换瞄准的手抖（`BotConfig::noise`，角度步）。
    ///
    /// 量"手抖值多少"的两条路：`--noise N` 让受测的 bot 抖、对手不抖（它少打多少），
    /// `--foe-noise N` 反过来（不抖的 bot 多打多少）。两边搜的是同一张网格，差别只在
    /// 出炮那一步。
    Noise(u16),
}

fn main() {
    let mut seeds: u32 = 4;
    // 0 = 整张网格（数出来的，不是写死的 —— 写死的 81 在加武器那天过期过：网格
    // 124、预算 81，后几把武器没被搜）。
    let mut budget: u32 = 0;
    let mut max_ticks: u32 = 12_000;
    // `--islands`：打有水的岛屿图，而不是经典图。
    let mut islands = false;
    let mut vs: Option<Foe> = None;
    // 同伤害时比较按 N / 16 缩放取整的位置增益。`None` = 默认值。
    let mut position_weight: Option<u16> = None;
    let mut foe_position_weight: Option<u16> = None;
    let mut water_drop_distance = false;
    // `--reply` / `--reply off`：受测的 bot 动之前算不算对手的回击。`None` = 跟着
    // `BotConfig::default()`（2026-12-18 起是开），和 `position_weight` 同一个办法。
    let mut reply: Option<bool> = None;
    let mut foe_reply: Option<bool> = None;
    // `--rope`：受测的 bot 在前奏里也搜绳索（默认关，和 `BotConfig` 一样）。
    let mut rope = false;
    let mut foe_rope: Option<bool> = None;
    // `--foe-preludes on|off`：对手开火前先不先动。`None` = 默认（和受测的 bot 一样开）。
    let mut foe_preludes: Option<bool> = None;
    // `--noise N`：受测的 bot 出炮那一步的手抖（角度步，`BotConfig::noise`）；`--foe-noise N`
    // 让对手抖。默认 0 = 枪枪都准，和联机的 bot 一样。
    let mut noise: u16 = 0;
    let mut foe_noise: Option<u16> = None;
    // `--walled`：每局打完再把日志放一遍，数 bot 每个回合开始时站的地方靠什么才打得到人
    // （见模块头注释「数一数被墙封死的位置」）。
    let mut walled = false;
    // `--bridged`：每个回合开始的位置再问一遍"铺一根钢梁，下一炮狠不狠得多"（见模块头注释
    // 「数一数桥位」）。它蕴含 `--walled`：两个数摆在一起才看得懂。
    let mut bridged = false;
    // `--fine`：用默认配置的网格，而不是这张量具写死的粗网格（见模块头注释）。
    let mut fine = false;
    // 水面挪到第 `N` 行（`--water-y N`）。蕴含 `--islands`：经典图没有水，
    // 这条线在那儿不起作用。
    let mut water_y: Option<i32> = None;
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

    let mut it = args.into_iter().peekable();
    while let Some(a) = it.next() {
        match a.as_str() {
            "--seeds" => seeds = num(&mut it, "--seeds", lang),
            "--budget" => budget = num(&mut it, "--budget", lang),
            "--max-ticks" => max_ticks = num(&mut it, "--max-ticks", lang),
            "--islands" => islands = true,
            "--water-drop" => water_drop_distance = true,
            "--vs" => {
                vs = Some(match it.next().as_deref() {
                    Some("baseline") => Foe::Baseline,
                    Some("old") => Foe::Old,
                    other => die(
                        &fmt1(
                            Msg::ArgUnknown.get(lang),
                            &format!("--vs {}", other.unwrap_or("")),
                        ),
                        lang,
                    ),
                })
            }
            "--position-weight" => {
                position_weight = Some(num(&mut it, "--position-weight", lang).min(65_535) as u16)
            }
            "--foe-position-weight" => {
                foe_position_weight =
                    Some(num(&mut it, "--foe-position-weight", lang).min(65_535) as u16)
            }
            "--reply" => {
                // 和 `--foe-reply` 一样收 on / off，但值可以不给（不给 = 开）：库的默认值
                // 从 2026-12-18 起是开，只有要关掉才需要写出来。
                let off = it.peek().is_some_and(|v| v == "off");
                if off || it.peek().is_some_and(|v| v == "on") {
                    it.next();
                }
                reply = Some(!off);
            }
            "--fine" => fine = true,
            "--foe-reply" => {
                foe_reply = Some(match it.next().as_deref() {
                    Some("on") => true,
                    Some("off") => false,
                    other => die(
                        &fmt1(
                            Msg::ArgUnknown.get(lang),
                            &format!("--foe-reply {}", other.unwrap_or("")),
                        ),
                        lang,
                    ),
                })
            }
            "--rope" => rope = true,
            "--noise" => noise = num(&mut it, "--noise", lang).min(65_535) as u16,
            "--foe-noise" => foe_noise = Some(num(&mut it, "--foe-noise", lang).min(65_535) as u16),
            "--walled" => walled = true,
            "--bridged" => {
                bridged = true;
                walled = true;
            }
            "--foe-rope" => {
                foe_rope = Some(match it.next().as_deref() {
                    Some("on") => true,
                    Some("off") => false,
                    other => die(
                        &fmt1(
                            Msg::ArgUnknown.get(lang),
                            &format!("--foe-rope {}", other.unwrap_or("")),
                        ),
                        lang,
                    ),
                })
            }
            "--foe-preludes" => {
                foe_preludes = Some(match it.next().as_deref() {
                    Some("on") => true,
                    Some("off") => false,
                    other => die(
                        &fmt1(
                            Msg::ArgUnknown.get(lang),
                            &format!("--foe-preludes {}", other.unwrap_or("")),
                        ),
                        lang,
                    ),
                })
            }
            "--water-y" => {
                let wy = num(&mut it, "--water-y", lang);
                water_y = Some(i32::try_from(wy).unwrap_or(i32::MAX));
                islands = true;
            }
            "-v" | "--verbose" => verbose = true,
            "-h" | "--help" => {
                println!("{}", Msg::MatchUsage.get(lang));
                return;
            }
            other => die(&fmt1(Msg::ArgUnknown.get(lang), other), lang),
        }
    }

    // 默认配置的三个数直接取自 `BotConfig::default()`，不在这里再写一遍：
    // "--fine 换上的就是默认配置那张网格"这句话要靠构造成立。
    let (angle_step, power_levels, target_columns) = if fine {
        let d = BotConfig::default();
        (d.angle_step, d.power_levels, d.target_columns)
    } else {
        (ANGLE_STEP, POWER_LEVELS, TARGET_COLUMNS)
    };
    let reply = reply.unwrap_or_else(|| BotConfig::default().reply);
    let cfg = BotConfig {
        // 墙上时间预算在这儿也不用：这个 bin 的输出要能和上一次比
        // （平衡性报告的全部用处），而按时间计预算的两次跑搜的候选数不同。
        budget: Budget::Nodes(if budget == 0 { u32::MAX } else { budget }),
        noise,
        order: Order::Fixed,
        max_rollout_ticks: 300,
        angle_step,
        power_levels,
        target_columns,
        // 和 `BotConfig::default()` 同一个开关（见那里的注释）。
        preludes: true,
        position_weight: position_weight.unwrap_or_else(|| BotConfig::default().position_weight),
        water_drop_distance,
        reply,
        rope,
        // 荡 + 松手的牌跟着绳索走（`--rope` 才有用），和默认值一样开着：这张量具量的是
        // 会荡的 bot。
        swings: true,
    };
    // 六个开关都是选对手的：给了两个，没人说得清这一跑的对手是谁。
    let foe_kind = match (
        vs,
        foe_position_weight,
        foe_reply,
        foe_rope,
        foe_preludes,
        foe_noise,
    ) {
        (Some(f), None, None, None, None, None) => f,
        (None, Some(w), None, None, None, None) => Foe::Position(w),
        (None, None, Some(r), None, None, None) => Foe::Reply(r),
        (None, None, None, Some(r), None, None) => Foe::Rope(r),
        (None, None, None, None, Some(p), None) => Foe::Preludes(p),
        (None, None, None, None, None, Some(n)) => Foe::Noise(n),
        (None, None, None, None, None, None) => Foe::Baseline,
        _ => die(Msg::MatchBothFoes.get(lang), lang),
    };
    // `0` 在规则表里是"没有水"，不是一条水面；越界的线会被内容校验拒掉，
    // 但那是在跑第一局的时候 —— 参数错误该在跑之前说。
    if water_y.is_some_and(|wy| wy <= 0 || wy >= sim::state::WORLD_H) {
        die(
            &fmt2(
                Msg::MatchBadWater.get(lang),
                &water_y.unwrap_or_default().to_string(),
                &sim::state::WORLD_H.to_string(),
            ),
            lang,
        );
    }

    // 对手和 bot 差几样，就是每一种对手的定义：`old` 差两样（不先动、分数只看伤害），
    // `Position` 只差同伤害时的位置权重，`Reply` 只差算不算对手的回击，
    // `Rope` 只差前奏里搜不搜绳索。
    let foe = match foe_kind {
        Foe::Baseline => Seat::Baseline,
        Foe::Old => Seat::Bot(BotConfig {
            preludes: false,
            position_weight: 0,
            ..cfg
        }),
        Foe::Position(w) => Seat::Bot(BotConfig {
            position_weight: w,
            water_drop_distance: false,
            ..cfg
        }),
        Foe::Reply(r) => Seat::Bot(BotConfig { reply: r, ..cfg }),
        Foe::Rope(r) => Seat::Bot(BotConfig { rope: r, ..cfg }),
        Foe::Preludes(p) => Seat::Bot(BotConfig { preludes: p, ..cfg }),
        Foe::Noise(n) => Seat::Bot(BotConfig { noise: n, ..cfg }),
    };
    let foe_name = match foe_kind {
        Foe::Baseline => "baseline".to_string(),
        Foe::Old => "old".to_string(),
        Foe::Position(w) => format!("bot(position-weight {w})"),
        Foe::Reply(r) => format!("bot(reply {})", if r { "on" } else { "off" }),
        Foe::Rope(r) => format!("bot(rope {})", if r { "on" } else { "off" }),
        Foe::Preludes(p) => format!("bot(preludes {})", if p { "on" } else { "off" }),
        Foe::Noise(n) => format!("bot(noise {n})"),
    };
    let grid = {
        let mut st = bytemuck::zeroed_box::<sim::State>();
        sim::replay::open(&mut st, &spec(), map_seed(0, islands));
        bot::search_size(&st, &cfg) as usize
    };

    let shown = if budget == 0 { grid as u32 } else { budget };
    let water = water_y.map_or_else(String::new, |wy| format!("  water-y {wy}"));
    let water_metric = if water_drop_distance {
        "  water-drop"
    } else {
        ""
    };
    // 抬头只写和默认值不同的那一面：默认开着应着，所以关掉时才写 `reply off`。
    let reply_mark = if reply { "" } else { "  reply off" };
    let rope_mark = if rope { "  rope" } else { "" };
    let noise_mark = if noise != 0 {
        format!("  noise {noise}")
    } else {
        String::new()
    };
    let fine_mark = if fine { "  fine" } else { "" };
    let walled_mark = if walled { "  walled" } else { "" };
    let bridged_mark = if bridged { "  bridged" } else { "" };
    println!(
        "bot-match {} candidates/turn  budget {shown}  vs {foe_name}  \
         position-weight {}{water}{water_metric}{reply_mark}{rope_mark}{noise_mark}{fine_mark}{walled_mark}{bridged_mark}  lang={}",
        grid,
        cfg.position_weight,
        lang.tag()
    );
    if verbose {
        println!(
            "grid     weapons x angles(step {angle_step}, upper half) x power({power_levels})"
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
    // 两边各有几只虫子淹死。位置价值防的就是这一种死：两跑都是 0 的话，
    // 这一组图量不出它的好坏（见模块头注释）。
    let mut bot_lost = 0u32;
    let mut foe_lost = 0u32;
    let mut tiles_peak = 0u32;
    // 一共先动了几步、其中甩了几次绳，以及有几局真的甩过（按两个席位合计）。
    // 绳索在随机地图上多久被选一次 —— 闸表里那条 `bot-rope` 要一张甩得动绳的图，
    // 选图看的就是这个数按局拆开的样子（上面每局那一行里的 `ropes N`）。
    let mut preludes = 0u32;
    // 按席位拆开的前奏数（`--foe-preludes off` 的那一跑里对手那一格必须是 0）。
    let mut preludes_by_seat = [0u32; sim::worm::MAX_TEAMS];
    let mut ropes = 0u32;
    let mut rope_matches = 0u32;
    // 其中几次是荡 + 松手（`driver::Outcome::swings`）。
    let mut swings = 0u32;
    // 荡的那几次每一张牌各几次（`driver::Outcome::swing_cards`，`bot::SWING_CARDS` 张）：
    // 按住方向键的那四张在手搭的钟摆里有用（`tests/bot.rs`），随机地图上它们多久被选中一次
    // 看这里 —— 一次都没有的话，随机地图上就没有那种地形，牌只是探路的开销（`HANDOFF.md` §8）。
    let mut swing_cards = [0u32; bot::SWING_CARDS];
    // 其中有几次决策是动完之后主动结束回合（`driver::Outcome::passes`）。
    let mut passes = 0u32;
    // `--walled`：bot 每个回合开始的决策按 [`driver::Reach`] 分类的合计。
    let mut walled_all = driver::Walled::default();
    // `--bridged`：同样的决策按 [`driver::Bridge`] 分类的合计。
    let mut bridged_all = driver::Bridged::default();
    // bot 每次开火选的是哪把（它每一发前都发一帧 `select`）。平衡性报告用：
    // 一把从来没被选过的武器，要么是没被搜到，要么是它不值得用。
    let mut picks = [0u32; sim::weapon::MAX_WEAPONS];

    for i in 0..seeds {
        let seed = map_seed(i, islands);
        let sp = spec();
        if verbose {
            println!(
                "start    map {seed:#x}  above water  {}",
                above_water(&opening(&sp, seed, water_y, lang))
            );
        }
        // 每张地图打两局，bot 换边。先手优势（先开一炮）和"搜索比对手强"
        // 是两件事，不换边的话它们混在同一个数里。
        for bot_seat in 0..2usize {
            let mut seats = [foe, foe];
            seats[bot_seat] = Seat::Bot(cfg);
            let (o, ok, detail) = play_checked(&sp, seed, water_y, &seats, max_ticks, lang);

            bot_dealt += i64::from(o.damage_taken[1 - bot_seat]);
            foe_dealt += i64::from(o.damage_taken[bot_seat]);
            bot_lost += o.drowned[bot_seat];
            foe_lost += o.drowned[1 - bot_seat];
            tiles_peak = tiles_peak.max(o.tiles_peak);
            preludes += o.preludes;
            // bot 在哪一侧是换过的：累计时把 bot 那一侧始终记在 0。
            preludes_by_seat[0] += o.preludes_by_seat[bot_seat];
            preludes_by_seat[1] += o.preludes_by_seat[1 - bot_seat];
            ropes += o.ropes;
            swings += o.swings;
            for (all, one) in swing_cards.iter_mut().zip(o.swing_cards) {
                *all += one;
            }
            rope_matches += u32::from(o.ropes > 0);
            passes += o.passes;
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

            // 这一局的意图日志必须蕴含这一局（怎么查，见 `play_checked`）。
            if !ok {
                diverged += 1;
                pass = false;
            }
            println!(
                "match    map {seed:#x}  bot seat {bot_seat}  winner team {:2}  turns {:3}  \
                 nodes {:6}  unknown {:3}  drowned {}+{}  ropes {}  passes {}  {}",
                o.winner,
                o.turns,
                o.nodes,
                o.unknown,
                o.drowned[bot_seat],
                o.drowned[1 - bot_seat],
                o.ropes,
                o.passes,
                if ok { "OK" } else { "DIVERGED" }
            );
            if !ok && verbose {
                println!("         live {:#018x}  {detail}", o.hash);
            }
            if walled {
                // 开局再摆一遍（`play_checked` 查日志用的就是同一个开局），把这一局的
                // 日志放一遍。每局那一行缩进，收场那一行才是合计。
                let open = opening(&sp, seed, water_y, lang);
                let starts = if bridged {
                    driver::turn_starts_bridged(&open, &o, &seats)
                } else {
                    driver::turn_starts(&open, &o, &seats)
                };
                let w = driver::Walled::of(&starts);
                let b = driver::Bridged::of(&starts);
                for s in starts {
                    walled_all.add(s);
                    bridged_all.add(s);
                }
                println!("         {}", walled_line(&w));
                if bridged {
                    println!("         {}", bridged_line(&b));
                }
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
    // 先动了几步、其中几次是绳索。没有判定词：它是"要量的数"（同 `bot-seat`
    // 收场那几行）。
    println!(
        "preludes  {preludes} moves, {ropes} ropes ({swings} swings), in {rope_matches} of {matches} matches, {passes} passes"
    );
    // 同一个数按席位拆开：受测的 bot 在哪一侧是换过的，累计时始终记在前面。
    // `--foe-preludes off` 的那一跑里对手那一格必须是 0。
    println!(
        "preludes by seat  bot {} / {foe_name} {}",
        preludes_by_seat[0], preludes_by_seat[1]
    );
    // 荡的牌：行首是合计（和上一行括号里同一个数），后面每张牌一个数，顺序同 `bot::SWINGS`
    // （括号里按同一个顺序写每张是什么；不写 tick，行里的数字只有计数）。没有判定词。
    let cards = swing_cards
        .iter()
        .map(u32::to_string)
        .collect::<Vec<_>>()
        .join(" ");
    let legend = bot::SWINGS
        .iter()
        .map(|&(dir, _, _)| {
            if dir == 0 {
                "pull-and-release"
            } else if dir < 0 {
                "hold-left"
            } else {
                "hold-right"
            }
        })
        .collect::<Vec<_>>()
        .join(", ");
    println!("swings    {swings} by card  {cards}  ({legend})");
    // 没有判定词：它是"要量的数"。`roped` 是第一步就甩了绳的次数（不管分类），
    // 括号里是其中有多少次发生在"只有绳索打得到"的位置上。
    if walled {
        println!("walled    {}", walled_line(&walled_all));
    }
    // 没有判定词：它是"要量的数"。桥位 = 铺一根钢梁之后最好的那一炮更狠的位置；
    // 括号里是其中原本怎么都打不到的、和狠出一倍以上的（见模块头注释「数一数桥位」）。
    if bridged {
        println!("bridged   {}", bridged_line(&bridged_all));
    }

    // 判据跟着对手换（见模块头注释那张表）。对基线的那一组是量出来的
    // （见 `tests/bot.rs::the_bot_beats_a_fixed_angle_baseline` 的注释）。
    let strong = if foe_kind == Foe::Baseline {
        bot_wins * 4 >= matches * 3 && bot_dealt > foe_dealt * 4
    } else {
        bot_wins >= foe_wins && bot_dealt >= foe_dealt
    };
    pass &= strong;
    println!(
        "strength {seeds} seeds, bot {bot_wins} / {foe_name} {foe_wins} / stalled {stalled}, \
         damage {bot_dealt} vs {foe_dealt}, lost to water {bot_lost} vs {foe_lost}  {}",
        if strong { "OK" } else { "WEAK" }
    );
    if !strong {
        let hint = if foe_kind == Foe::Baseline {
            fmt2(
                Msg::MatchHintWeak.get(lang),
                &bot_dealt.to_string(),
                &foe_dealt.to_string(),
            )
        } else {
            Msg::MatchHintNotBetter.get(lang).to_owned()
        };
        println!("         {hint}");
    }
    if stalled != 0 {
        pass = false;
        println!("         {}", Msg::MatchHintStalled.get(lang));
    }

    println!("RESULT   {}", if pass { "PASS" } else { "FAIL" });
    if !pass {
        std::process::exit(1);
    }
}

/// 打一局，并且查"这一局的意图日志蕴含这一局"。
///
/// 没有 `--water-y` 的局，开局是 `spec` + 地图种子的函数，走 [`driver::replay_log`]
/// 那条带着头部三道校验的路。水面挪过的局，开局是 [`driver::open_water`] 的函数 ——
/// 录像头里没有放它的地方，所以只把日志从**同一个开局**再放一遍
/// （[`driver::replayed_hash`]）。
///
/// 第三个返回值是没对上时 `-v` 打印的那两个哈希。
fn play_checked(
    sp: &SimSpec,
    seed: u64,
    water_y: Option<i32>,
    seats: &[Seat],
    max_ticks: u32,
    lang: Lang,
) -> (driver::Outcome, bool, String) {
    match water_y {
        None => {
            let o = driver::play(sp, seed, seats, max_ticks);
            // 两步：`record` 从干净开局重跑，`replay` 再带着头部的三道校验走读侧。
            let (recorded, played) = driver::replay_log(sp, seed, &o);
            let ok = recorded == o.hash && played.as_ref().copied() == Ok(o.hash);
            (o, ok, format!("record {recorded:#018x}  replay {played:?}"))
        }
        Some(_) => {
            let o = driver::play_from(opening(sp, seed, water_y, lang), seats, max_ticks);
            // 开局摆了两遍（`play_from` 拿走了第一份）：同一个 `spec`、同一个种子、
            // 同一条水面，摆出来是同一份字节。
            let replayed = driver::replayed_hash(&opening(sp, seed, water_y, lang), &o);
            let ok = replayed == o.hash;
            (o, ok, format!("replayed {replayed:#018x}"))
        }
    }
}

/// 一局的开局：没有 `--water-y` 就是 [`driver::play`] 的开局；有就是 [`driver::open_water`]。
///
/// `--water-y` 的范围在解析参数时就查过了，所以这里只会因为别的原因失败。
fn opening(sp: &SimSpec, seed: u64, water_y: Option<i32>, lang: Lang) -> Box<sim::State> {
    let Some(wy) = water_y else {
        let mut st = bytemuck::zeroed_box::<sim::State>();
        sim::replay::open(&mut st, sp, seed);
        return st;
    };
    driver::open_water(sp, seed, wy).unwrap_or_else(|e| {
        die(
            &fmt2(
                Msg::MatchBadWater.get(lang),
                &wy.to_string(),
                &format!("{e:?}"),
            ),
            lang,
        )
    })
}

/// `--walled` 的那一行：bot 回合开始的决策，按"靠什么才打得到人"分类的合计
/// （[`driver::Walled`]）。左边的词和五类的名字不随语言变 —— 它们是 `CI` 要 grep 的。
fn walled_line(w: &driver::Walled) -> String {
    format!(
        "{} turn starts: standing {}, move {}, rope-only {}, swing-only {}, nothing {}; \
         roped {} ({} of the rope-only)",
        w.decisions,
        w.standing,
        w.by_moving,
        w.only_by_rope,
        w.only_by_swing,
        w.nothing,
        w.roped,
        w.roped_only_by_rope
    )
}

/// `--bridged` 的那一行：bot 回合开始的决策按"铺一根钢梁，下一炮狠不狠得多"分类的合计
/// （[`driver::Bridged`]）。`opens` 是其中原本怎么都打不到的位置，`double` 是其中狠出
/// 一倍以上的。左边的词不随语言变 —— 它们是 `CI` 要 grep 的。
fn bridged_line(b: &driver::Bridged) -> String {
    format!(
        "{} turn starts: girder laid {}, harder shot {} (opens {}, double {})",
        b.decisions, b.footing, b.more, b.opens, b.double
    )
}

/// `-v`：这张图上每只虫子开局时脚底离水面多少行，按队伍排。
///
/// 位置价值量得出好坏的前提是"站在水边有代价"，而那要先真的有虫子站在水边。
/// 没有水的图是 `no water`。
fn above_water(st: &sim::State) -> String {
    let water = st.water_level();
    if water == 0 {
        return "no water".to_string();
    }
    (0..sim::worm::MAX_TEAMS)
        .filter_map(|team| {
            let rows: Vec<String> = (0..sim::worm::MAX_WORMS)
                .filter(|&s| sim::worm::team_of(s) as usize == team && st.worms[s].alive != 0)
                .map(|s| (water - i32::from(st.worms[s].y)).to_string())
                .collect();
            // 这一局没有这个队（`spec.teams` 小于 `MAX_TEAMS`）：不打印。
            (!rows.is_empty()).then(|| format!("team {team}: {}", rows.join(" ")))
        })
        .collect::<Vec<_>>()
        .join("  ")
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

#[cfg(test)]
mod tests {
    use super::*;

    /// `bridged` 那一行五个数的次序是接口：`tests/bot.rs` 按位置读它们（问过的次数、铺得
    /// 下去的、更狠的、打开的、狠出一倍的）。拿一组五个数互不相同的合计对着字符串看，
    /// 换一个位置就红（`--max-ticks 2` 那一局里前两个数恰好都是 1，光靠报告测试看不出对调）。
    #[test]
    fn bridged_line_prints_its_five_numbers_in_order() {
        let b = driver::Bridged {
            decisions: 7,
            footing: 5,
            more: 3,
            opens: 1,
            double: 2,
            best_gain: 40,
        };
        assert_eq!(
            bridged_line(&b),
            "7 turn starts: girder laid 5, harder shot 3 (opens 1, double 2)"
        );
    }
}
