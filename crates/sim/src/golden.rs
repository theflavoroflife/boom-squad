//! golden 场景 —— **一份永久资产，不是测试数据**（§17.7）。
//!
//! ## 为什么名字还叫 `M0_*`
//!
//! 前缀记的是这个场景**出生在哪个里程碑**，不是它覆盖了什么。
//! M1 换过一次地形、M2 整个重写成回合制，常量名一直没动 ——
//! 因为它在 `rust-toolchain.toml` 之外的七个文件里被引用了约 70 处
//! （CI、两个 Go 宿主、三个 Rust 宿主、两份设计文档）。
//! 改名是一次零收益的大改动，而"M0"这三个字已经不再表达任何约束。
//!
//! ## 为什么它在 `sim` 里，而不在 `tests/` 里
//!
//! 三个理由，第三个最重要：
//!
//! 1. 它要被**每个目标**跑（§3.5 的 12 格矩阵）。`tests/` 里的东西需要
//!    `cargo test` 的测试宿主，而 wasm 目标上没有。
//! 2. 它是跨时间的行为基线。放在测试文件里，它看起来像"可以重写的测试"；
//!    放在 `sim` 里，它和它钉住的代码在同一个编译单元里。
//! 3. **期望答案（[`M0_HASH`]）跟着场景一起走。** 于是任何目标都能
//!    *自己*判断对不对，不需要宿主从别处拿一个参考值过来比 ——
//!    少一条可能出错的信道。
//!
//! ## 改这里意味着什么
//!
//! 改 [`M0_SCRIPT`] 或 [`M0_HASH`] = 宣布旧的行为基线作废。
//! 如果不是这个意思，别改。物理行为变了导致 [`M0_HASH`] 对不上时，
//! 要做的是先确认"这次变化是有意的"。

use crate::event::EventSink;
use crate::input::InputFrame;
use crate::replay::{self, ReplayHeader};
use crate::scratch::Scratch;
use crate::state::State;
use crate::{SimSpec, SIM_VERSION};

/// 场景用的种子。
pub const M0_SEED: u64 = 0x5EED_0001;

/// 内建测试地图的种子（`terrain::fill_test_map`）。
///
/// 和 [`M0_SEED`] 分开：地图属于**场景**，不属于 `State::init` ——
/// 真实地图是手绘 PNG 在确定性边界外烘成的（§4.8），`sim_init` 不生成地形。
pub const M0_MAP_SEED: u64 = 0x_A17E_0001;

/// 跑多少 tick。1000 ≈ 16.7 秒，刚够走完七个回合（见 [`M0_SCRIPT`] 的时间线）：
/// 回合 7 在 922 开始、932 铺下钢梁，收场时它的 Settling 刚结束、回合 8 刚开始。
/// 原来是 900（六个回合）；2026-12-17 加了铺钢梁的回合 7 之后不够用了。
pub const M0_TICKS: u32 = 1000;

/// 场景的回合时限（tick），**刻意比默认的 30 秒短**。
///
/// 超时换手是一条真实的代码路径（`turn::step_turn` 的 `Aiming` 臂），
/// 而 30 秒的时限在 900 tick 里一次都不会触发 —— 于是那条路径会
/// 永远不被矩阵覆盖，而它看起来和被覆盖了一模一样。
pub const M0_TURN_TICKS: u32 = 300;

/// 回合 2 / 3 / 4 / 6 / 7 的输入落在哪个 tick。
///
/// 这几个数不是算出来的，是**量出来的**（见
/// `tests/turn.rs::golden_timeline_is_what_the_comment_claims`）：
/// 一发炮弹飞多久取决于风，而风是每回合随机抽的。
///
/// 回合 4 的三条绳索输入落在 `T4 - 8 … T4 - 4`，主动结束落在 `T4`；
/// 那一回合里虫子被绳拉了 39 tick，所以**这几条不能更晚**：再晚的话
/// 落稳会晚于尘埃落定，回合 5 就不在 454 开始了。
///
/// 回合 7 在 922 开始（回合 6 那发出界的炮弹 862 没的，再加 60 tick 尘埃落定），
/// 三条钢梁输入落在 `T7 … T7 + 4`。
///
/// 输入落错相位的后果是**静默无效**（`Turn::accepts_from` 直接丢掉），
/// 而一个什么都没做的场景的哈希看起来和一份好场景的哈希一模一样。
/// 所以那条测试断言的是"这七个回合真的发生了、每一发真的打出去了"，
/// 不是"哈希等于某个常量"。
const T2: u32 = 180;
const T3: u32 = 260;
const T4: u32 = 395;
const T6: u32 = 820;
const T7: u32 = 928;

/// 七个回合的热座剧本，手写而不是随机生成 —— 失败时要能复现。
///
/// 覆盖的路径：走路（含地形爬升）、瞄准、选武器、开火、**自己炸自己**、
/// 引信空爆、**弹丸出界**、主动结束回合、**超时换手**、队伍交替、每回合重抽风、
/// **绳索**（甩钩、沿直线把虫子拉过去、身体撞上停住）、**钢梁**（选、瞄、铺下去、
/// 回合用掉、根数减一）。
///
/// ```text
/// tick   回合  槽位(队)  做什么
///    0     —      —      init 留下的 Settling 结束 → 回合 1 开始
///    1     1    0 (0)    往右走 19 像素（113 → 132），然后停
///   22     1    0 (0)    选 2 号（迫击炮），瞄 870 / 力度 40000，开火
///  108     —      —      迫击炮落在 (391,376)，离最近的虫子 50 像素 → 不伤人
///  168     2    1 (1)    回合 1 结束、回合 2 开始
///  180     2    1 (1)    瞄 32（略下倾）/ 力度 20000，近距离开火
///  184     —      —      落在 (244,363) —— 离自己 17 像素 → **自伤 26**
///  244     3    4 (0)    回合 3 开始
///  260     3    4 (0)    选 1 号（手雷），高抛 / 力度 60000
///  323     —      —      引信到点，在 (512,223) **空爆**（离地 150 像素）
///  383     4    5 (1)    回合 4 开始
///  387     4    5 (1)    选 7 号（绳索），瞄 976（右上）/ 力度 40000，甩钩
///  391     —      —      钩住 (617,364)，绳长 169 → 虫子沿直线**被拉过去**
///  395     4    5 (1)    虫子还在半空，主动结束回合（Settling 等它落稳）
///  430     —      —      身体撞上坡地，停在 (605,371)
///  454     5    8 (0)    回合 5 开始，**不给输入**
///  814     6    9 (1)    超时（300）+ 尘埃落定（60）→ 回合 6 开始
///  820     6    9 (1)    选迫击炮，满力度朝右上开火
///  862     —      —      弹丸越过右边界 → **出界**
///  922     7   12 (0)    出界 + 尘埃落定（60）→ 回合 7 开始
///  928     7   12 (0)    选 8 号（钢梁），瞄 768（正上）/ 力度 16384，开火
///  932     —      —      钢梁铺在 (781..812, 285..290)：虫子头顶 40 像素的一块盾，
///                          发一条 TerrainCarved，队 0 的根数 3 → 2，回合用掉
///  993     8   13 (1)    尘埃落定（60）→ 回合 8 开始
/// 1000     —      —      收场，回合 8 还在进行中
/// ```
///
/// 队伍序列是 0 1 0 1 0 1 —— 交错槽位（`worm::team_of`）的直接结果，
/// 不需要任何"该谁了"的游标。
///
/// 自伤那一发掉 26 血而不是 45：爆心离身体中心 17 像素，落在核心
/// （12）之外、外半径（24）之内。**这个数字证明了衰减那一段真的在跑** ——
/// 一个只在核心内被测过的 `damage_at` 和一个写错了衰减的 `damage_at`
/// 给出同一个结果。
///
/// ## 2026-11-01（第二次）：M2 把剧本从"六发炮弹"换成"六个回合"
///
/// M0/M1 的剧本是六条 `Fire`，每条自带炮口坐标、角度和力度。M2 的
/// `Fire` 不带参数了（炮口和瞄准都在 `State` 里，§4.1），所以那六发
/// **在新协议下无法表达**。
///
/// 那六条边界（同 tick 多发、力度最小、正下方、正左、正上、满力度）
/// 没有丢，它们搬进了 `tests/projectile.rs` —— 那里直接调
/// `spawn_projectile`，不经过回合状态机。**边界测试不该依赖一个
/// 回合制状态机恰好让它发得出去。**
pub const M0_SCRIPT: [InputFrame; 20] = [
    // ── 回合 1：槽 0（队 0，x≈113，朝右）──────────────────────
    // 走路是地形手感的唯一检查点：19 个像素里会经过 fill_test_map 的
    // 起伏，于是 MAX_STEP 那条爬升分支真的被走到了。
    InputFrame::walk(1, 0, 1),
    InputFrame::walk(20, 0, 0),
    InputFrame::select(22, 0, 2),
    InputFrame::aim(24, 0, 870, 40_000),
    InputFrame::fire(26, 0),
    // ── 回合 2：槽 1（队 1，x≈227）──────────────────────────
    // 近距离平射（11° 下倾、两成力度）：弹丸飞十几像素就撞地，而爆心
    // 离自己不到 24 像素（火箭筒的 blast_r）—— 于是"自己的炮弹能伤自己"
    // 被覆盖了。这一发故意不依赖风：飞行时间太短，风来不及起作用。
    InputFrame::aim(T2, 1, 32, 20_000),
    InputFrame::fire(T2 + 2, 1),
    // ── 回合 3：槽 4（队 0）───────────────────────────────
    // 手雷（不受风、引信 45）高抛：引信在落地之前到点 → 空爆。
    // 这是 `fuse` 那条终结路径唯一的覆盖。
    InputFrame::select(T3, 0, 1),
    InputFrame::aim(T3 + 2, 0, 832, 60_000),
    InputFrame::fire(T3 + 4, 0),
    // ── 回合 4：槽 5（队 1，x≈455，站在一个小坑里）—— 甩一根绳，然后交棒 ──
    // 绳索（槽 7）：朝右上甩钩，力度条 = 钩子够多远。40_000 → 195 像素，
    // 钩点在 169 像素外的坡上；力度 32_768（160 像素）够不着，落空 ——
    // 力度条在这把武器上不是装饰。
    //
    // 这是矩阵里绳索路径**唯一**的来源（§3.5）：`tests/rope.rs` 那 9 条只在
    // `cargo test` 里跑，wasm 那两列只跑这个场景。拉过去要 39 tick，
    // `end_turn` 的时候虫子还在半空 —— Settling 会等它落稳（430），而
    // 落稳早于尘埃落定的 60 tick，所以回合边界没有因为这一根绳而移动。
    InputFrame::select(T4 - 8, 1, 7),
    InputFrame::aim(T4 - 6, 1, 976, 40_000),
    InputFrame::fire(T4 - 4, 1),
    InputFrame::end_turn(T4, 1),
    // ── 回合 5：槽 8（队 0）———— 不给任何输入 ────────────────────
    // 覆盖超时换手。**一个不发输入的回合是最容易写错的回合**：
    // 它要求计时器在 sim 里（而不是在宿主里）才会推进。
    // ── 回合 6：槽 9（队 1，x≈682）———— 打出世界 ────────────────
    // 迫击炮满力度朝右上：射程 960 px，而右边界只有 342 px 远 ——
    // 于是弹丸飞出地图，走 `out_of_bounds` 那条终结路径。
    //
    // 这一发在这里而不在 `tests/projectile.rs` 里，是因为**矩阵只跑这个
    // 场景**（§3.5）：一条只在 `cargo test` 里被覆盖的终结路径，在 wasm
    // 上一次都没跑过。三条终结路径里有两条（撞地、引信）已经在剧本里了，
    // 第三条加进来只花 3 条输入。
    //
    // 原来这句话里还有 arm64。2026-11-05 之后 arm64 那一列是
    // `cargo test --target aarch64-… ` + qemu（见 `.gitlab-ci.yml`），
    // 整套测试在那边也跑，所以 arm64 不再属于这个论证。**wasm 仍然属于**
    // —— `wasm32-wasip1` 那一列跑的是 `sim-check`，不是测试。
    InputFrame::select(T6, 1, 2),
    InputFrame::aim(T6 + 2, 1, 900, 65_535),
    InputFrame::fire(T6 + 4, 1),
    // ── 回合 7：槽 12（队 0，x≈796）———— 在头顶铺一根钢梁 ────────────────
    // 钢梁（槽 8，横放）：目标点 = 身体中心沿瞄准方向走 `力度 × 160` 像素。正上
    // （768）、四分之一力度 → 40 像素：钢梁 (781..812, 285..290) 悬在虫子头顶，
    // 不压虫子、不出界、经典图没有水 —— 铺得下去，于是这一回合用掉、队 0 的根数
    // 3 → 2，发一条 `TerrainCarved`。不需要 `end_turn`：铺下去就算开过火。
    //
    // 这是矩阵里钢梁路径**唯一**的来源（§3.5）：`tests/girder.rs` 那 11 条只在
    // `cargo test` 里跑，wasm 那两列只跑这个场景 —— 在此之前 `fire_girder` 在
    // 矩阵里一次都没跑过。回合 6 那发出界的炮弹 862 就没了，Settling 等 60 tick，
    // 回合 7 在 922 开始，所以这几条落在 928…932；铺完再等 60 tick，回合 8 在
    // 993 开始，1000 收场。
    InputFrame::select(T7, 0, 8),
    InputFrame::aim(T7 + 2, 0, 768, 16_384),
    InputFrame::fire(T7 + 4, 0),
];

/// `M0_SCRIPT` 跑满 `M0_TICKS` 之后的 `State` 哈希。
///
/// 这个数是 `sim` 的行为签名。它和 [`SIM_VERSION`] 配对：版本号说
/// "协议变了"，这个哈希说 "行为变了"。两件事互不蕴含。
///
/// 历史（每一行都是一次有意的行为变更，不是一次修正）：
///
/// | 日期 | 哈希 | 为什么变 |
/// |---|---|---|
/// | 2026-10-31 | `0x7892ff0ac1c31c5f` | M0 基线：一条平地板，六发炮弹 |
/// | 2026-11-01 | `0x247fa87564d525e7` | M1：地形密度场 + 爆炸挖洞，`State` 从 6 KB 变成 530 KB |
/// | 2026-11-01 | `0x63545797d7713677` | M2：虫子 + 回合状态机 + 武器表 + 伤害；剧本改成六个回合，`State` 531,248 B |
/// | 2026-11-01 | `0xe77e7b8f50af16a3` | M2：回合 6 加了一发打出地图的炮 —— 出界那条终结路径之前只有 `cargo test` 覆盖，矩阵没有 |
/// | 2026-11-30 | `0x5c8c9a4c6e192304` | 击退：被炸到的虫子会飞（`Worm::flying`），`Worm` 16 → 32 B，`State` 531,504 B |
/// | 2026-11-30 | `0x92bf2abba928c032` | 手雷会弹（`W_BOUNCE`）—— 武器表变了，所以 [`M0_WEAPONS_HASH`] 也一起变 |
/// | 2026-11-30 | `0x9e73a5e6d7f84921` | 集束炸弹（槽 3）+ 它的子弹（槽 4）进了武器表。这一局没用它，变的只是表 |
/// | 2026-11-30 | `0x447c27b92e1bef74` | 规则内容块（`Rules`）进了 `State`：手感常量变成内容，和武器表一起是 `content` 段。**物理没变**，变的是布局和内容指纹 |
/// | 2026-11-30 | `0x53af3d71202b3caf` | 跳跃的四个速度进了规则表、空袭（槽 5）进了武器表。这一局没用它们，变的只是内容 |
/// | 2026-11-30 | `0x5ff25e9b7c0b34c6` | 传送（槽 6，`W_TELEPORT`）进了武器表。这一局没用它，变的只是内容指纹 |
/// | 2026-12-14 | `0x42fe465e56f3a8d0` | 绳索（槽 7，`W_ROPE`）进了武器表，规则表的两个保留位变成了 `rope_len` / `rope_speed`。这一局没用它，变的只是内容指纹 |
/// | 2026-12-14 | `0x2ac4c55ea3739a9a` | 剧本的回合 4 多了一次甩绳：槽 5 朝右上钩住坡地，被拉过去 169 像素。**物理没变**，变的是这一局 —— 绳索那条路径此前在矩阵里一次都没跑过 |
/// | 2026-12-15 | `0xd0c2a225e4a2e119` | 绳索第二版（荡、松手）：规则表最后一个保留位变成了 `rope_pump`，`State` 的 `reserved` 里拿了 12 个字节给钩点和绳长。剧本里那根绳不荡、不松手，走的还是第一版那条路 —— 把 `rope_pump` 临时改成 0 这一个哈希就回到上一行，变的只是内容 |
/// | 2026-12-16 | `0x7f41785cfe055599` | 钢梁（槽 8 横放、槽 9 竖放，`W_GIRDER`）进了武器表。这一局没用它，变的只是内容指纹 |
/// | 2026-12-16 | `0xa063c1d6cb693739` | 钢梁每队限量：两把钢梁的 `fuse`（原来是 0）写成每队一局 3 根，`State` 的 `reserved` 里拿了 8 个字节记每队用掉的根数。这一局没用钢梁，变的只是内容指纹和布局 |
/// | 2026-12-17 | `0xfafc2545691994d2` | 剧本多了回合 7（铺一根钢梁），`M0_TICKS` 900 → 1000。**物理没变**，变的是这一局 —— `fire_girder` 那条路径此前在矩阵里一次都没跑过 |
pub const M0_HASH: u64 = 0xfafc_2545_6919_94d2;

/// 开局之后"武器表"那一段的哈希 = 这个场景的**内容指纹**（§11）。
///
/// 和 [`M0_HASH`] 分开钉，因为它们回答的是两个不同的问题：
///
/// | 变红的那个数 | 发生了什么 |
/// |---|---|
/// | 只有这个 | 改了武器数值 —— 一次**内容**变更 |
/// | 只有 [`M0_HASH`] | 武器表没动，**物理**变了 |
/// | 两个都变 | 改了武器表，然后它影响了这一局（正常） |
/// | 只有这个变而 [`M0_HASH`] 没变 | 改的那个数值**这个场景根本没用到** —— 该补一发炮 |
///
/// 最后一行是只钉总哈希时拿不到的诊断。
pub const M0_WEAPONS_HASH: u64 = 0x31b7_29e4_7e5e_c386;

/// 开局之后"地形"那一段的哈希 = **刚铺好、还没被炸过**的那张图。
///
/// 这个数**不是** `wazero-ffi` 的 `terrain blit(WHOLE)` 那一行打印的
/// `0x9cc5c63b272d7e7d` —— 那是跑完 1000 tick、挖了三个洞、铺了一根钢梁之后的
/// 地形。两个都是地形段的哈希，差别只在时刻，而混用的症状是"地图生成变了"
/// 这条诊断在每一份录像上都亮。
///
/// 回放要的是前者：它在**喂第一帧之前**就能验，于是"这份录像的地图和
/// 我这边的地图不是一张"不用跑完一局才知道。
pub const M0_TERRAIN_HASH: u64 = 0xfa68_10a5_27d3_d715;

/// 场景必须按 tick 升序 —— [`run`] 用单游标切片，依赖这一点。
///
/// 用编译期断言而不是注释：**要机制，不要纪律**。
/// 已验证：把任意一条输入挪到乱序位置，`cargo build` 直接失败
/// （`error[E0080]: evaluation of constant value failed`）。
const fn script_is_sorted() -> bool {
    let mut i = 1;
    while i < M0_SCRIPT.len() {
        if M0_SCRIPT[i - 1].tick > M0_SCRIPT[i].tick {
            return false;
        }
        i += 1;
    }
    true
}
const _: () = assert!(script_is_sorted());

/// 回合 5 是**不给输入的那个回合**，也是超时换手唯一的覆盖来源。
/// 它必须完整地装进 [`M0_TICKS`]：`T4` 那条主动结束之后，至少还要
/// 装得下一个完整的 `turn_ticks + SETTLE_TICKS`。
///
/// 否则剧本注释里写的"覆盖超时换手"就是一句假话，而它看起来和真话
/// 一模一样（哈希照样稳定）。
const _: () = assert!(T4 + M0_TURN_TICKS + crate::turn::SETTLE_TICKS < M0_TICKS);

/// 最后一条输入要落在场景之内 —— 一条永远喂不进去的输入和一条
/// 被静默丢掉的输入在哈希上无法区分。
const _: () = assert!(M0_SCRIPT[M0_SCRIPT.len() - 1].tick < M0_TICKS);

/// 这个场景的开局契约。
pub const fn spec() -> SimSpec {
    let mut s = SimSpec::m0_default(M0_SEED);
    s.turn_ticks = M0_TURN_TICKS;
    s
}

/// 场景的开局：`State::init` + 铺地图 + 装武器表 + 摆虫子。
///
/// 本体是 [`crate::replay::open`] —— 开局那四步只有一份实现，录像回放
/// （§10）、`sim-dev` 的窗口、12 格矩阵、FFI 的四个入口走的都是它。
/// 地图和武器表**属于场景，不属于 `State::init`**（§4.8 地形生成在
/// 确定性边界之外；§11 武器数值是内容），但它们必须只有一份实现 ——
/// 于是「在窗口里看着对」和「CI 里哈希对」说的是同一件事（验收 ④）。
///
/// 摆虫子的返回值在这里被丢掉了，`tests/turn.rs` 另有断言；
/// 回放那条路径上它是 [`crate::ReplayErrorKind::NoWorms`]。
pub fn setup(state: &mut State) {
    crate::replay::open(state, &spec(), M0_MAP_SEED);
}

/// 驱动场景。
///
/// **不分配内存** —— 三块缓冲都由调用方给（§3.1b）。于是这个函数
/// 在 `no_std` 的 wasm 里和在原生测试里是同一份代码，走同一条路径。
///
/// `scratch` 的内容可以是任何字节：如果 `sim` 读了自己本次未写入的部分，
/// 不同预填会给出不同哈希，而那正是 12 格矩阵要抓的东西。
pub fn run(state: &mut State, scratch: &mut Scratch, events: &mut EventSink, ticks: u32) {
    setup(state);
    resume(state, scratch, events, ticks);
}

/// 从 `state` **当前所在的 tick** 把 [`M0_SCRIPT`] 喂到 `until`（不含），
/// 不做 [`setup`]。
///
/// 本体是 [`crate::replay::drive`]：这个场景就是一份录像，而回放一份
/// 录像和跑这个场景**必须是同一条代码路径**（§4.1）。于是 [`run`]、
/// rejoin 测试（§3.5b）和 `replay::replay` 三者不可能是三份不同的驱动。
pub fn resume(state: &mut State, scratch: &mut Scratch, events: &mut EventSink, until: u32) {
    crate::replay::drive(state, scratch, events, &M0_SCRIPT, until);
}

/// 这个场景作为一份录像的头部（§10）。
///
/// 三个期望哈希全是**写下来的常量**，不是跑出来的。这一点是整件事的
/// 全部意义所在：一份自己算出期望答案再和自己比的录像永远通过，
/// 而一个永远通过的测试和没有测试是一回事。
///
/// `sim_semver` 留零（见 [`ReplayHeader::sim_semver`]）。
pub const fn header() -> ReplayHeader {
    ReplayHeader {
        magic: replay::MAGIC,
        format_ver: replay::FORMAT_VER,
        _pad0: 0,
        abi_version: SIM_VERSION,
        frame_count: M0_SCRIPT.len() as u32,
        tick_count: M0_TICKS,
        _pad1: 0,
        map_seed: M0_MAP_SEED,
        content_hash: M0_WEAPONS_HASH,
        terrain_hash: M0_TERRAIN_HASH,
        expected_hash: M0_HASH,
        spec: spec(),
        sim_semver: [0; 16],
        _reserved: [0; 32],
    }
}

/// 跑完整场景并返回哈希。矩阵里每一格最终比的就是这个数。
pub fn run_hash(state: &mut State, scratch: &mut Scratch, events: &mut EventSink) -> u64 {
    run(state, scratch, events, M0_TICKS);
    crate::hash::hash_state(state)
}

/// 自检：跑一遍，和 [`M0_HASH`] 比。
///
/// 返回 `Ok(hash)` 或 `Err(hash)`。**不 panic** —— 调用方可能是个
/// 没有 panic handler 的宿主。
#[allow(clippy::result_unit_err)]
pub fn self_check(
    state: &mut State,
    scratch: &mut Scratch,
    events: &mut EventSink,
) -> Result<u64, u64> {
    let h = run_hash(state, scratch, events);
    if h == M0_HASH {
        Ok(h)
    } else {
        Err(h)
    }
}

/// 给宿主用的版本标识：`SIM_VERSION` 和行为哈希一起，才能唯一确定
/// "我们跑的是同一个 sim"。
pub const fn signature() -> (u32, u64) {
    (SIM_VERSION, M0_HASH)
}

// ── scratch 预填 ────────────────────────────────────────────────
//
// 三种预填也住在这里，和场景一起 —— 理由和场景一样，但多一条：
// **每个宿主自己实现一遍预填，就会有宿主漏填某个字段。**
// 漏填 `spans` 的那个宿主会永远通过这项检查，而它本来是来抓漏读的。
// 一个定义，所有目标共用。

/// `Scratch` 的预填模式。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Prefill {
    /// 最乐观的宿主：新分配的零页。
    Zero,
    /// 全 1。能抓到"把 0 当成已清零"的假设。
    Ones,
    /// 伪随机垃圾。最接近 wazero 实例池里上一局的残留。
    Prng,
}

/// 矩阵的预填那一维。**三种，不是一种**（§3.5）。
pub const PREFILLS: [Prefill; 3] = [Prefill::Zero, Prefill::Ones, Prefill::Prng];

impl Prefill {
    pub const fn name(self) -> &'static str {
        match self {
            Prefill::Zero => "zero",
            Prefill::Ones => "ones",
            Prefill::Prng => "prng",
        }
    }
}

/// 按模式填满 `scratch` 的**每一个字段**。
///
/// 填完之后 `sim` 必须给出同一个哈希。做不到就说明它读了自己
/// 本次尚未写入的字节 —— 这类 bug 能通过除此之外的全部 CI。
pub fn fill_scratch(scratch: &mut Scratch, p: Prefill) {
    match p {
        Prefill::Zero => {
            for w in scratch.visited.iter_mut() {
                *w = 0;
            }
            for s in scratch.spans.iter_mut() {
                *s = crate::scratch::Span::default();
            }
            scratch.n_spans = 0;
        }
        Prefill::Ones => {
            for w in scratch.visited.iter_mut() {
                *w = u64::MAX;
            }
            for s in scratch.spans.iter_mut() {
                s.y = u16::MAX;
                s.x0 = u16::MAX;
                s.x1 = u16::MAX;
                s._pad = u16::MAX;
            }
            scratch.n_spans = u32::MAX;
        }
        Prefill::Prng => {
            // 固定种子 —— 垃圾也必须是**可复现的**垃圾，否则失败不可调。
            let mut rng = crate::rng::Rng::new(0xDEAD_BEEF_CAFE_F00D);
            for w in scratch.visited.iter_mut() {
                *w = rng.next_u64();
            }
            for s in scratch.spans.iter_mut() {
                s.y = rng.next_u32() as u16;
                s.x0 = rng.next_u32() as u16;
                s.x1 = rng.next_u32() as u16;
                s._pad = rng.next_u32() as u16;
            }
            scratch.n_spans = rng.next_u32();
        }
    }
}

/// 一格矩阵：预填 → 跑场景 → 哈希。
pub fn run_cell(
    p: Prefill,
    state: &mut State,
    scratch: &mut Scratch,
    events: &mut EventSink,
) -> u64 {
    fill_scratch(scratch, p);
    run_hash(state, scratch, events)
}
