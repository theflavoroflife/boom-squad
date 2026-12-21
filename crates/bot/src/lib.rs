//! # bot —— 用 rollout 搜索下一步
//!
//! ```text
//! 候选（前奏 × 武器 × 角度 × 力度）
//!   └─ Arena::rollout ── begin ── [先跳 / 先走 / 先甩绳，等落稳] ── 喂 select/aim/fire ── 步进到落地 ── rollback
//!        └─ 从 EventSink 折出伤害差，再加上位置价值的变化 × λ（默认 λ = 0，这一项关着）
//! 留最好的那个 → 吐出它的帧：三条（直接开火），或者一两帧前奏
//! ```
//!
//! 一个着法可以是两步的（先动、落稳、再开火）：[`decide`] 每次只发下一步，
//! 中间那几十个 tick 它一帧不发。见 [`Prelude`] 和 [`BotMemory`]。
//!
//! 搜索分两层：站着打一遍**整张网格**，再给每个前奏在落点上打一遍**粗网格**。
//! 只有某个落点上最好的一炮严格好过站着打的最好一炮，才动。
//!
//! 第三层默认关着（[`BotConfig::reply`]）：前两层只算"我这一炮值多少"，没算
//! "动出去之后对手回我一发值多少"。开着时每个决赛着法都替对手搜一遍它最好的
//! 回击，按净收益重新比一次。
//!
//! 绳索（[`BotConfig::rope`]，默认关）是前奏里的一种：每个方向先甩一次看落在哪儿，
//! 互不相同的落点各打一遍粗网格，和跳、走一起比。被墙挡住、要离开水边的时候它
//! 才有用 —— 站在原地打得到人的地方，一根绳不会严格更好。
//!
//! ## 为什么是 rollout 搜索，而不是解弹道
//!
//! 带风 + 可破坏地形的弹道**没有闭式解**（ARCHITECTURE §8.5）。风每回合
//! 重抽、地形每一发都在变、炮弹会撞到中间那座山 —— 这些都只有"真的打一发
//! 看看"才知道。于是搜索就是 `sim` 本身，而 bot 的性能前提就是
//! [`sim::undo`]：往前推几步再逐字节退回原样。
//!
//! 这个 crate 是那套机制的**第一个生产调用者**。在它之前，`undo.rs` 只有
//! 测试在用，而一个只有测试在用的机制和一个写错了的机制在 CI 里长得一样。
//!
//! ## 三条原则，以及今天各由哪道闸保证
//!
//! | 原则（ARCHITECTURE §8.5） | 闸（`tests/bot.rs`） |
//! |---|---|
//! | ① bot 是一个客户端，它的输出只有 Intent | `decide_leaves_state_byte_identical` |
//! | ② bot 在确定性边界**之外** | `nondeterministic_bots_still_replay_exactly` |
//! | ③ `bot` 是独立的包，单向依赖 `sim` | `Cargo.toml` + §18 的依赖方向检查 |
//!
//! ### 原则一是怎么变成机械的
//!
//! 搜索**必须**往 `State` 上写 —— 它就是在推演。所以"bot 不碰 `State`"
//! 不能靠纪律，只能靠把回滚**挪进函数体**：[`Arena::rollout`] 自己
//! `begin` 自己 `rollback`，调用方拿不到一个"忘了回滚"的分支。
//! 再配一条 531,248 字节的逐字节闸，原则一就不再是一句注释。
//!
//! 还有一层是编译器拦的：[`Arena::rollout`] 的返回值不借 [`Rollout`] 的
//! 生命周期，所以一个分数出得来，而一个指向投机期 `State` 的引用出不来。
//!
//! ### 原则二是怎么变成可验的
//!
//! "bot 的思考不必确定"这句话听起来像一张免罪券。它可验的形式是：
//! **四个在候选顺序 / 预算 / 噪声上各不相同的配置，各打一局，每一局把
//! 自己吐出的 Intent 录成录像再放一遍，哈希必须逐位相同；并且其中至少
//! 两个配置吐出的 Intent 流必须不同。** 后半句是非空性 —— 四个配置要是
//! 吐出同一串 Intent，前半句就什么都没验。
//!
//! 所以这个 crate 的闸**没有一条断言"bot 该走哪一步"**。断言了，就等于
//! 偷偷把 bot 搬回确定性边界里，而那会在第一次换 CPU、改搜索顺序、
//! 或者开线程的那天炸。
//!
//! 手搭场景的那几条（"墙后"、"水边"、"不自伤"）离这条线最近，所以它们断言的是
//! **结果**，不是着法：这一回合打得到墙后的敌人、回合结束时离水更远、自己没掉血。
//! 换一步走法它们照样绿。每一条都另有一半防"什么都没验"：要么先把被验的
//! 能力关掉、确认同一个局面里那件事不发生，要么先数出它真的发生过。
//!
//! ## 和 `sim` 的两处刻意不同
//!
//! - **这里是 `std`。** 计时、`Vec`、洗牌都要它。
//! - **这里不禁浮点。** v0 一个浮点都没用（整数打分更锐利），但这个自由
//!   是 bot 存在于边界之外的前提，要写明白 —— 否则下一个人会以为这里
//!   也是 `no_std` 禁区，然后把一个本该用浮点的评估函数写成定点。
//!
//! 换来的约束只有一条：**bot 不许写 `State`**（写了也必须退回去）。
//! 边界不是"哪个 crate 禁浮点"，是"哪些字节进哈希"。
//!
//! ## 搜索内部也只走 `InputFrame`
//!
//! 候选不是"把 `turn.aim` 设成 X"，而是 `select` + `aim` + `fire` 三条
//! 意图，和人类按键走的是同一个入口（`sim::step::apply_inputs`）。
//! 直接写字段会在"sim 会钳制这个力度"、"这把武器不在表里"之类的地方
//! 和真实执行分叉 —— 而分叉的症状是"bot 搜出来的那一发，真打出来是另一发"。

use std::time::Instant;

use sim::input::{InputFrame, IntentKind};
use sim::state::{WORLD_H, WORLD_W};
use sim::terrain::Terrain;
use sim::trig::ANGLE_STEPS;
use sim::turn::{TurnPhase, AIM_UP_LEFT, AIM_UP_RIGHT, DEFAULT_POWER};
use sim::undo::UndoLog;
use sim::weapon::MAX_WEAPONS;
use sim::worm::{team_of, FLY_ROPE, MAX_TEAMS, MAX_WORMS, WORM_H, WORM_HALF_W};
use sim::{sim_step_speculative, EventKind, EventSink, Scratch, State};

pub mod driver;
pub mod seat;

/// 打死一只虫子额外加多少分。
///
/// 等于 `m0_default` 的满血（100），所以"打死一只"和"把一只从满血打到 0"
/// 分数相同 —— 不额外奖励击杀，也不惩罚它。要调它得先有一张平衡表
/// （§11），而这里刻意不先发明一个。
const KILL_BONUS: i32 = 100;

/// 自伤的倍数。2 = "伤到自己人，亏两倍"。
///
/// 不是 `i32::MAX`（"绝对不许自伤"）：有些局面唯一能打到的目标旁边就站着
/// 自己的虫子，而一个宁可空放一炮的 bot 比一个会算账的 bot 更难看。
const SELF_PENALTY: i32 = 2;

/// [`BotConfig::position_weight`] 的默认值：**0 —— 位置价值默认关着**。
///
/// 位置价值只在伤害同分时参与排序。实验结果见 `BOT-POSITION.md` §8。
const POSITION_WEIGHT: u16 = 0;

/// 离水（没有水的图：离世界底边）这么远就算"够远"，再远不再加分（像素）。
///
/// 一炮直接命中所炸的坑最深 24 像素（火箭的 `blast_r`），坑底比水面低的话虫子
/// 掉进去就淹死。所以贴着水面的低地是"挨一下就没"，而高出一个爆炸半径之外
/// 的地方只有被**击飞**出去才够得着水 —— 那要斜着飞几十像素。
const SAFE_ABOVE_WATER: i32 = 96;

/// 头顶这么深以内有实体格算"有掩护"（像素）。
const COVER_DEPTH: i32 = 32;

/// 有掩护和离水远 16 像素一样值钱。
///
/// 取得小是故意的：掩护挡得住空袭和高抛，也挡得住**自己**的高抛 —— 后者是
/// 推演里每一炮真打出来的，已经在伤害那一项里，这里只补对手回合的那一半。
const COVER_VALUE: i32 = 16;

/// 离最近的敌人这么近以内算"太近"（像素，曼哈顿距离）：越近越不好。
///
/// 挨着敌人站，对手一炮能带两只。这一半推演里看不到 —— 推演只走自己这一炮。
/// 反过来"近了容易打中"推演看得到，所以这里只放危险的那一半。
const TOO_CLOSE: i32 = 48;

// ── 分数 ────────────────────────────────────────────────────────

/// 一次推演的结果。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Score {
    /// 净收益。正数 = 对我有利。
    Known(i32),
    /// 推演期间 [`EventSink`] 溢出过（`dropped != 0`），伤害数**不完整**。
    ///
    /// 这不是洁癖。`sim::event::MAX_EVENTS` 是 256，而"伤害最大的那一发"
    /// 恰恰最可能把 sink 打满。把溢出当成 0 分，等于让搜索**系统性地
    /// 避开大招** —— 症状是"bot 打得很保守"，而没有人会怀疑是事件缓冲满了。
    /// 所以它是一个单独的值，而且 [`Report::unknown`] 把它数出来。
    ///
    /// ## 它今天到不了，而这一点是量过的
    ///
    /// M2 的 3 件武器每发只有一颗弹，`MAX_PROJECTILES == MAX_EVENTS == 256`，
    /// 一个 tick 凑不出 256 个事件。实测：把上面那个 `dropped` 检查整段删掉，
    /// `cargo test -p bot` 的 7 条闸**一条都不红**（2026-11-07）。
    ///
    /// 也就是说这是一条**不被执行的拒绝分支**，而那种分支和写错了的在正常
    /// 运行里长得一模一样。能做的不是假装它被测过，是让它**变得可达的那天
    /// 有人看见**：`a_leaky_rollout_really_does_change_the_bytes` 钉了
    /// `rep.unknown == 0`。等哪天来了一件子母弹武器，那一行会红。
    Unknown,
}

impl Score {
    #[inline]
    pub fn known(self) -> Option<i32> {
        match self {
            Score::Known(v) => Some(v),
            Score::Unknown => None,
        }
    }
}

// ── 竞技场：bot 看见的全世界 ────────────────────────────────────

/// `decide` 拿到的东西。**不是 `&mut State`。**
///
/// 四块缓冲全由宿主给（§3.1b），和 `sim` 的其它入口一条路。
pub struct Arena<'a> {
    state: &'a mut State,
    scratch: &'a mut Scratch,
    events: &'a mut EventSink,
    undo: &'a mut UndoLog,
    seat: u8,
    tiles_peak: u32,
}

impl<'a> Arena<'a> {
    /// `seat` 是**席位＝队伍**（不是虫子槽位），和 `InputFrame::slot`
    /// 同一个编号空间。
    ///
    /// 它住在 `Arena` 里而不是当 [`decide`] 的参数，是为了让"替谁想"和
    /// "替谁打分"不可能是两个不同的数 —— 那种错不会报错，症状是
    /// bot 专心致志地轰自己人。
    pub fn new(
        state: &'a mut State,
        scratch: &'a mut Scratch,
        events: &'a mut EventSink,
        undo: &'a mut UndoLog,
        seat: u8,
    ) -> Arena<'a> {
        // 日志是宿主的缓冲，可以带着上一局的残留 —— 甚至可以是堆里的垃圾
        // （12 格矩阵里 `scratch` 那一维的敌意预填就是在模拟这件事）。
        // 一个 `active != 0` 的垃圾日志会让下面第一次 `begin` 被拒，
        // 而紧接着那次 `rollback` 会把垃圾字节写进 `State`。
        //
        // 所以先无条件清一次元数据。`end` 只动三个计数器／位图，
        // `head` 和 `shadow` 在没有 `begin` 的时候本来就没有意义。
        undo.end();
        Arena {
            state,
            scratch,
            events,
            undo,
            seat,
            tiles_peak: 0,
        }
    }

    /// 本局面，只读。
    #[inline]
    pub fn view(&self) -> &State {
        self.state
    }

    #[inline]
    pub fn seat(&self) -> u8 {
        self.seat
    }

    /// 到目前为止单次推演存下过的最多瓦片数。
    ///
    /// 由 `rollout` 自己记，不由搜索代码记 —— "省了多少"要可量，
    /// 而一个要调用方记得去读的计数器迟早读不到（照
    /// `sim_undo_tiles_saved` 那条先例）。
    #[inline]
    pub fn tiles_peak(&self) -> u32 {
        self.tiles_peak
    }

    /// 跑一段投机。**闭包返回时 `State` 一定已经回到调用前那 531,248 字节。**
    ///
    /// `rollback` 在这个函数体里，不在调用方的自觉里 —— 这就是原则一的
    /// 机械形式（见模块头注释）。
    ///
    /// [`Rollout`] 上**没有** `rollout` 方法：`UndoLog` 不支持嵌套，而
    /// "不支持"最好的表达方式是那个方法不存在，不是一个运行期错误码。
    /// 树搜索的做法是从回滚后的根节点重新 `rollout`，不是套娃。
    pub fn rollout<R>(&mut self, f: impl FnOnce(&mut Rollout<'_>) -> R) -> R {
        // 这里不可能失败：`Arena::new` 清过一次，而每一条出口都 `rollback`。
        // 真失败了说明上面那句不再成立，而那时静默地跑一段不记日志的投机
        // 是最坏的结果 —— 所以留一条 `debug_assert`。
        let began = self.undo.begin(self.state);
        debug_assert!(began, "UndoLog::begin refused inside Arena::rollout");

        let out = {
            let mut r = Rollout {
                state: self.state,
                scratch: self.scratch,
                events: self.events,
                undo: self.undo,
                seat: self.seat,
                net: 0,
                taken: [0; MAX_TEAMS],
                overflowed: false,
            };
            f(&mut r)
        };

        // 先读数再回滚 —— `rollback` 会把 `tiles_saved` 归零。
        self.tiles_peak = self.tiles_peak.max(self.undo.tiles_saved());
        self.undo.rollback(self.state);
        out
    }
}

/// 投机段里能做的全部事情。
pub struct Rollout<'r> {
    state: &'r mut State,
    scratch: &'r mut Scratch,
    events: &'r mut EventSink,
    undo: &'r mut UndoLog,
    seat: u8,
    net: i32,
    /// 每一队在这一段里挨了多少（伤害 + [`KILL_BONUS`]）。[`Rollout::taken`]。
    taken: [i32; MAX_TEAMS],
    overflowed: bool,
}

impl Rollout<'_> {
    #[inline]
    pub fn view(&self) -> &State {
        self.state
    }

    /// 喂一批意图走一个 tick，并把这一 tick 的事件折进分数。
    ///
    /// 折叠在这里而不在调用方，是为了那个 `dropped` 检查不可能被绕过
    /// （见 [`Score::Unknown`]）。
    pub fn step(&mut self, inputs: &[InputFrame]) {
        self.events.clear();
        sim_step_speculative(self.state, self.scratch, inputs, self.events, self.undo);
        if self.events.dropped != 0 {
            self.overflowed = true;
        }
        for e in self.events.as_slice() {
            let gain = match EventKind::from_u8(e.kind) {
                Some(EventKind::WormDamaged) => e.param,
                Some(EventKind::WormDied) => KILL_BONUS,
                _ => continue,
            };
            let slot = e.slot as usize;
            if slot >= MAX_WORMS {
                continue;
            }
            // 队伍归属**问 sim**（`worm::team_of`），不自己算 `slot % MAX_TEAMS`
            // —— 派生数据只有一份实现（§4.1）。
            let team = team_of(slot);
            self.taken[team as usize] = self.taken[team as usize].saturating_add(gain);
            let delta = if team == self.seat {
                gain.saturating_mul(SELF_PENALTY).saturating_neg()
            } else {
                gain
            };
            self.net = self.net.saturating_add(delta);
        }
    }

    #[inline]
    pub fn score(&self) -> Score {
        if self.overflowed {
            Score::Unknown
        } else {
            Score::Known(self.net)
        }
    }

    /// 到目前为止每一队挨了多少：伤害，加上死掉那一只的 [`KILL_BONUS`]。
    ///
    /// [`Rollout::score`] 是它替 `seat` 那一队折好的净收益。要问**另一队**在同一
    /// 段里的账（对手的应着值多少，见 [`BotConfig::reply`]），取两次相减再用
    /// [`net_of`] 折 —— 净收益是每一项的和，所以差的净收益等于净收益的差。
    #[inline]
    pub fn taken(&self) -> [i32; MAX_TEAMS] {
        self.taken
    }

    /// 这一段投机到目前为止存下了几块瓦片（`sim::undo::TILE_COUNT` 共 128）。
    #[inline]
    pub fn tiles_saved(&self) -> u32 {
        self.undo.tiles_saved()
    }
}

/// `team` 这一队看着一份"每队挨了多少"的账，净收益是多少：别的队挨的，
/// 减去自己队挨的 [`SELF_PENALTY`] 倍。和 [`Rollout::score`] 对 `seat` 那一队
/// 算出来的是同一个数。
fn net_of(taken: [i32; MAX_TEAMS], team: u8) -> i32 {
    taken.iter().enumerate().fold(0, |net, (t, &d)| {
        let mine = t as u8 == team;
        net.saturating_add(if mine {
            d.saturating_mul(SELF_PENALTY).saturating_neg()
        } else {
            d
        })
    })
}

// ── 配置 ────────────────────────────────────────────────────────

/// 什么时候停下来。
///
/// **闸里只准用 [`Budget::Nodes`]。** 墙上时间预算在 CI 上必飘，尤其是
/// arm64 那一列整套 `cargo test` 都跑在 `qemu-aarch64-static` 里（慢一个
/// 数量级）。一个会在慢机器上少搜几百个候选的闸，红起来指的不是 bug。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Budget {
    /// 评完这么多个候选就停。`0` 走保底着法。
    Nodes(u32),
    /// 墙上时间，毫秒。出货用。
    Millis(u32),
}

/// 候选的遍历顺序。
///
/// `Shuffled` 存在的理由不是让 bot 更强（分数一样的候选选哪个都一样），
/// 是让"思考不确定"这件事**可以被打开** —— 原则二那道闸需要几个真的会
/// 吐出不同 Intent 的配置，否则它什么都没验。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Order {
    Fixed,
    Shuffled(u64),
}

#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub struct BotConfig {
    pub budget: Budget,
    /// 瞄准噪声的幅度（角度步）。`0` = 关。
    ///
    /// 种子取自 `State::rng` 的**副本**，不推进它 —— 推进了就改哈希。
    /// §8.4：手抖要可复现，所以它是局面的函数，不是时钟的函数。
    pub noise: u16,
    pub order: Order,
    /// 一个候选最多推演多少 tick。
    pub max_rollout_ticks: u32,
    /// 角度网格的步长（1024 步整圈）。
    pub angle_step: u16,
    /// 力度分几档。
    pub power_levels: u16,
    /// 要目标列的武器（空袭、传送）搜多少列。它们不看角度，所以不走
    /// 角度 × 力度那张网格 —— 走那张的话每把都是 33 × 8 个候选、其中 32 / 33
    /// 是重复的，而真正有用的落点只有 8 个。
    pub target_columns: u16,
    /// 开火之前先动一步（跳、后空翻、走），见 [`Prelude`]。`false` = 只搜
    /// "站着就打"，也就是加这一项之前的 bot。
    pub preludes: bool,
    /// 同伤害时按位置增益 × `position_weight / 16` 的整数值排序。
    /// `0`（默认）跳过位置评估。同分时保持搜索顺序。
    pub position_weight: u16,
    /// 位置评估使用到最近可直落水面的距离。默认使用脚底到水面的高度。
    pub water_drop_distance: bool,
    /// 挑出决赛着法之后，把**对手接着能回多少**算进去：净收益 = 自己这一炮的
    /// 伤害 − 对手下一发的最好净收益（[`threat`]）。`false` = 只按自己这一炮的
    /// 伤害比。默认开（2026-12-18 起，见 [`BotConfig::default`]）；开着时一次决策
    /// 的搜索规模里多出应着那一遍的上限（[`search_size`]）。
    ///
    /// 前两层看不到的是动出去的代价：站到没有遮挡的地方，打得到对面，对面也
    /// 打得到我。开着时进决赛的是站着打的最好一个、和每个前奏在落点上最好的
    /// 一个；每一个都替对手在它自己站着打的整张网格上搜一遍回击
    /// （[`reply_grid`]）。代价是每个决赛着法各多一遍整张网格的推演，而且每一发
    /// 都得先把自己的着法从头重放（[`BotConfig::preludes`] 上面有同一条理由）——
    /// 赢不了前面那一个的决赛者不搜，[`search_size`] 把剩下的上限算在内。
    pub reply: bool,
    /// 开火之前先甩一根绳（[`Prelude::Rope`]）。要 [`BotConfig::preludes`] 也开着 ——
    /// 绳索是前奏里的一种，和跳、走一样一个回合最多一次。`false`（默认）= 不搜它。
    ///
    /// 绳索在 sim 里不结束回合，所以它**可以**是一个不结束回合的候选（甩完还能走、
    /// 还能开火）。这里没有做成那样：只看伤害的分数里，一根绳自己什么也不值，
    /// 落点好不好要等站到那儿之后才知道 —— 而前奏这一层问的正好是这件事
    /// （"在那个落点上，最好的一炮是不是严格好过站着打"）。做成前奏还顺带拿到
    /// 两样现成的：甩完之后开火那一发是在**真实**落点上用整张网格重新搜的，
    /// 以及"一个回合只动一次"。
    ///
    /// 开着时多一层：每个方向（[`rope_angles`]）先甩一次看落在哪儿，再把它那几张
    /// "荡 + 松手"的牌（[`SWINGS`]：拉着拉着松手，或者按住方向键荡一阵再松手）各甩
    /// 一次，只给互不相同、不在出发点的落点各打一遍粗网格（[`rope_landings`]）。
    /// 代价见 [`search_size`]。默认关：开着的胜负要量过才改默认值
    /// （`bot-match --rope --foe-rope off`）。
    pub rope: bool,
    /// 绳索那一层甩完不荡的绳之后，要不要再把它那几张"荡 + 松手"的牌（[`SWINGS`]）各甩
    /// 一次。要 [`BotConfig::rope`] 也开着。`false` = 每个方向只甩一根不荡的绳，虫子被
    /// 拉到钩点旁边就停在那儿 —— 和加荡之前一样。默认开。
    ///
    /// 单独拿出来是给闸量"只有荡才过得去的位置有多常见"（`driver::reach`：先只探不荡的
    /// 绳，再探荡 + 松手的牌，两遍之间差出来的就是那一类）。
    pub swings: bool,
}

impl Default for BotConfig {
    fn default() -> BotConfig {
        BotConfig {
            // 默认网格是 4 × 33 × 8（瞄准的武器）+ 2 × 32（要目标列的武器）
            // = 1120 个候选，`tests/bot.rs::the_default_budget_covers_the_default_grid`
            // 钉着这个预算盖得住它。
            //
            // （原来是 3 × 33 × 8 = 792。加了集束、空袭、传送之后网格涨到 1584，
            // 预算还是 792 —— 后三把武器根本没被搜，而什么都没红。）
            //
            // 这个预算盖得住整张网格
            // （而不是三分之二）—— 一个被截断的搜索只搜到左半边的角度，
            // 那是一种**看不出来**的弱：它不报错，只是打得偏。
            //
            // 实测（release，本机，2026-11-07）：整张 792 的网格 18.9 ms，
            // 单次推演最多存下 4 / 128 块瓦片（16 KB，而不是 519 KB）。
            // 于是出货侧按 50 ms 计预算是富余的，而 `Budget::Nodes(792)`
            // 在任何机器上都是同一个搜索 —— 这才是默认值该有的性质。
            //
            // 2026-12-18 起默认配置开着应着，预算跟着涨到盖得住它：1120 + 8 × 108
            // + 9 × 1056（每个决赛着法各把对手的整张网格搜一遍，[`reply_grid`] 不要
            // 目标列的武器）= 11,488。一次决策从约 0.1 秒涨到 0.2–0.3 秒
            // （release，本机）；联机的 `bot-seat` 自己定预算，不用这个数。
            budget: Budget::Nodes(11_488),
            noise: 0,
            order: Order::Fixed,
            max_rollout_ticks: 300,
            angle_step: 16,
            power_levels: 8,
            target_columns: 32,
            // 默认就开着。一次决策 = 站着打的整张网格（1120）+ 8 个前奏各一遍
            // 粗网格（8 × 108）= 1984 次推演，是站着不动的 1.8 倍
            // （`tests/bot.rs::preludes_cost_at_most_twice_the_plain_search`）。
            preludes: true,
            position_weight: POSITION_WEIGHT,
            water_drop_distance: false,
            // 默认开（2026-12-18，用户定）：粗网格上量出来是正的（`bot-match --foe-reply
            // off`，560 : 464）；默认网格上胜场基本对半、净伤害多三到七成，一次决策
            // 0.2–0.3 秒。联机的 bot（`bot-seat`）自己的 `--reply` 还是默认关，由
            // `roomd` 递下来（想的时间从提前量里扣）。
            reply: true,
            rope: false,
            swings: true,
        }
    }
}

/// 一个候选着法：先 [`Prelude`]（也许不动），再开这一发。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub struct Candidate {
    pub prelude: Prelude,
    pub weapon: u16,
    pub angle: u16,
    pub power: u16,
}

// ── 前奏：开火之前先动一步 ──────────────────────────────────────

/// 开火之前先做的那个动作。**一个回合最多一个** —— 这条记在 [`BotMemory`] 里，
/// 不在 `State` 里（那是 bot 的私事，进了 `State` 就改了哈希）。
///
/// 五种都只经 `InputFrame`：跳是意图 `Jump`，走是意图 `Move`，绳索是选武器 + 瞄准 +
/// 开火三帧，荡 + 松手在那三帧后面再按一次方向键、再按一次开火，和玩家按的是同一扇门
/// （原则一，见模块头注释）。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Prelude {
    /// 不动，直接开火。
    None,
    /// 跳一下。`flip == false`：顺着朝向往前跳（顶点约 21 像素高、落点约 33 像素远）；
    /// `flip == true`：后空翻（逆着朝向，顶点约 41 像素高、往后约 23 像素）。
    Jump { flip: bool },
    /// 朝 `dir`（`-1` / `1`）走 `ticks` 个 tick —— 平地上每 tick 一像素。
    Walk { dir: i8, ticks: u16 },
    /// 朝 `angle` 甩一根绳（`weapon` 是武器表里绳索那一个槽，`power` 是钩子够多远），
    /// 被拉到钩点旁边、落稳，再开火。三帧在同一个 tick：选绳索、瞄准、开火。
    ///
    /// 绳索在 sim 里不结束回合（`step.rs::fire_rope`），所以它和跳、走一样是一种
    /// "先动一步"：一个回合最多一次，记在 [`BotMemory`] 里。
    Rope { weapon: u16, angle: u16, power: u16 },
    /// 甩一根绳（`weapon` / `angle` / `power` 同 [`Prelude::Rope`]），被拉着的时候
    /// **荡**、再**松手**：`dir` 是按住的方向键（`-1` / `1`；`0` = 不按，只是被拉着），
    /// 在第 `grip` 个 tick 按下（`dir == 0` 时不用这个数），到第 `release` 个 tick 按开火
    /// 松手 —— 虫子带着那一刻的速度飞出去，落地伤害从松手的地方算。
    ///
    /// 不按方向键松手 = 沿绳的方向被拉到一半、带着 4 像素/tick 的速度飞出去，比跳远得多；
    /// 按住方向键 = 绳长定在按下那一刻，虫子挂在绳上荡，荡到有速度的时候再松手。
    /// 哪一种、什么时候松，是 [`SWINGS`] 里那几张固定的牌，推演挑 —— 今天那张表里只有
    /// 不按键的牌，按住方向键的帧（下面 `frames`）留着是给钟摆地形的。
    ///
    /// 钩子没钩住、或者绳在松手那一帧之前就没了（撞上地形、被炸断）的话，这一步
    /// 没有**炮**可开（[`arrive`]）：真跑的时候虫子一落稳就会重新想一次，后面的帧
    /// 晚些才到 —— 那是另一步棋，不是这里推演的这一步。
    Swing {
        weapon: u16,
        angle: u16,
        power: u16,
        dir: i8,
        grip: u16,
        release: u16,
    },
}

/// 搜哪几步前奏。**没有"走 0 个 tick"** —— 那就是 [`Prelude::None`]。
///
/// 走的长度三档：15 像素约两个身位，够把炮口让过脚边的一个小包；60 是上限，
/// 因为联机时"松开"那一帧和"按下"那一帧一起发，而提前量装得下的差不多就是
/// 这么多（`bot-seat` 的 `LEAD_TICKS`）。
const PRELUDES: [Prelude; 8] = [
    Prelude::Jump { flip: false },
    Prelude::Jump { flip: true },
    Prelude::Walk { dir: 1, ticks: 15 },
    Prelude::Walk { dir: 1, ticks: 30 },
    Prelude::Walk { dir: 1, ticks: 60 },
    Prelude::Walk { dir: -1, ticks: 15 },
    Prelude::Walk { dir: -1, ticks: 30 },
    Prelude::Walk { dir: -1, ticks: 60 },
];

/// 前奏那一层的粗网格：角度步长不小于这个数（1024 步整圈 → 上半周 9 个角度）。
const COARSE_ANGLE_STEP: u16 = 64;

/// 前奏那一层的粗网格：力度最多这么多档。
const COARSE_POWER_LEVELS: u16 = 3;

/// 绳索朝哪几个方向试：上半周，步长不小于这个数（和粗网格的 9 个角度是同一组，
/// 配置本身更粗的话就照配置的）。
const ROPE_ANGLE_STEP: u16 = 64;

/// 两处落点相距不超过这么多像素（曼哈顿距离）算同一处，只给先试到的那一根打粗网格
/// （[`rope_landings`]）。出发点也算一处：站在那儿打的那一遍已经搜过，而且细得多。
const ROPE_SPOT_RADIUS: i32 = 8;

/// 每一个方向的绳再配几张"荡 + 松手"的牌：`(按住的方向键, 按下的 tick, 松手的 tick)`。
///
/// 八张，两半：
///
/// - **不按键、拉着拉着松手**的四张：第 12 / 20 / 28 / 36 个 tick 松手（沿绳走了
///   48 / 80 / 112 / 144 像素），带着 4 像素/tick 的速度沿直线飞出去 —— 松得越晚飞得越远，
///   也摔得越重。
/// - **按住方向键荡、荡够了再松手**的四张：第 32 / 40 个 tick 按下左或右，荡 40 / 48 个
///   tick 再松手。按下那一刻绳长定住、速度归零，虫子从静止荡下去、被按键推着荡过钩点
///   正下方，松手时带着沿弧的速度飞出去 —— 落点在钩点的另一侧，直绳和不按键的牌都到不了
///   （手搭的"钟摆"场景，`tests/bot.rs`）。
///
/// 后四张 2026-12-17 删过一次、同一天加了回来。删的理由是随机地图上分牌数过（`bot-match`
/// 收场那行 `swings`）33 次荡全是不按键的四张，手搭的"隔着一条水沟"场景里它们又朝着
/// "钩点正下方"荡进水沟。加回来的理由是手搭了一个它们有用的地形：钩点在落地上方很高处、
/// 敌人藏在顶篷底下只有右边开着口，按住右、荡 40 个 tick 再松手那一张开局就被选中，
/// 虫子落到直绳到不了的台子上、从那儿打得到敌人（[`driver::Reach::OnlyBySwing`]）。
/// 随机地图上它们多久被选一次，还是看 `swings` 那行。
///
/// 每一张是一次探路推演（[`rope_landings`]），落点互不相同的话再各打一遍粗网格 ——
/// 和不荡的那一根记同一笔账（[`search_size`] 按上限记）。
pub const SWINGS: [(i8, u16, u16); 8] = [
    (0, 0, 12),
    (0, 0, 20),
    (0, 0, 28),
    (0, 0, 36),
    (-1, 32, 72),
    (1, 32, 72),
    (-1, 40, 88),
    (1, 40, 88),
];

/// [`SWINGS`] 有几张牌 —— `driver::Outcome::swing_cards` 的长度，`bot-match` 收场那行
/// `swings` 按这个顺序一人一个数。
pub const SWING_CARDS: usize = SWINGS.len();

/// [`SWINGS`] 里最晚的一张牌在第几个 tick 松手：绳索那一层最久的一段要到那时候才完
/// （`bot-seat` 按它决定回合里还来不来得及搜绳索）。
pub const fn swing_release_latest() -> u32 {
    let mut latest = 0;
    let mut i = 0;
    while i < SWINGS.len() {
        if SWINGS[i].2 as u32 > latest {
            latest = SWINGS[i].2 as u32;
        }
        i += 1;
    }
    latest
}

impl Prelude {
    /// 这一步要发的帧，按发出去的顺序。[`Prelude::None`] 没有帧。
    ///
    /// **推演里喂的和真发出去的是这同一个函数产的帧** —— "搜的时候走 15 个
    /// tick、发出去只走了 10 个"这种分叉于是没有地方可以发生。
    ///
    /// 每一帧的 `tick` 是相对偏移（0 = 现在；走路"松开"那一帧是 k），宿主加上
    /// 此刻的 tick（见 [`decide`]）。
    fn frames(self, seat: u8) -> Vec<InputFrame> {
        match self {
            Prelude::None => Vec::new(),
            Prelude::Jump { flip } => vec![InputFrame::jump(0, seat, flip)],
            Prelude::Walk { dir, ticks } => vec![
                InputFrame::walk(0, seat, dir),
                InputFrame::walk(u32::from(ticks), seat, 0),
            ],
            Prelude::Rope {
                weapon,
                angle,
                power,
            } => vec![
                InputFrame::select(0, seat, weapon),
                InputFrame::aim(0, seat, angle, power),
                InputFrame::fire(0, seat),
            ],
            Prelude::Swing {
                weapon,
                angle,
                power,
                dir,
                grip,
                release,
            } => {
                let mut f = vec![
                    InputFrame::select(0, seat, weapon),
                    InputFrame::aim(0, seat, angle, power),
                    InputFrame::fire(0, seat),
                ];
                if dir != 0 {
                    f.push(InputFrame::walk(u32::from(grip), seat, dir));
                }
                f.push(InputFrame::fire(u32::from(release), seat));
                if dir != 0 {
                    f.push(InputFrame::walk(u32::from(release), seat, 0));
                }
                f
            }
        }
    }
}

/// bot 的私事：**这个回合我已经动过了。**
///
/// 没有它，[`decide`] 落稳之后重新想一次，会再想"跳一下更好"，于是一直跳到
/// 回合超时。它住在 bot 身上而不是 `State` 里 —— 原则二（bot 在确定性边界之外）
/// 允许 bot 有记忆，条件是它吐出的意图流照样放得回原样。
///
/// 回合的身份是 `State::turn.index`（第几个回合），只读。**一局用一份**：
/// 上一局留下的记忆碰巧停在同一个回合号上的话，新一局的那个回合会被当成
/// "已经动过了"。
#[derive(Copy, Clone, PartialEq, Eq, Debug, Default)]
pub struct BotMemory {
    /// 上次认下的回合号。0 = 还没认过（第一个真正的回合是 1）。
    turn: u32,
    /// 这个回合的前奏已经发出去了。
    used: bool,
}

impl BotMemory {
    /// 换了回合就把"已经动过"清掉。
    fn begin_turn(&mut self, turn: u32) {
        if self.turn != turn {
            self.turn = turn;
            self.used = false;
        }
    }
}

/// 当前虫子还在动吗 —— 在飞、在掉、或者按着方向键。
///
/// 前奏发出之后、落稳之前，[`decide`] 一帧也不发：开火要等它站稳。宿主也可以
/// 用它省掉一次没必要的搜索（和 `bot-seat` 里那次 531 KB 的拷贝）。
#[inline]
pub fn mid_prelude(state: &State) -> bool {
    state.turn.walk != 0
        || state
            .worms
            .get(state.turn.worm as usize)
            .is_some_and(|w| w.flying != 0 || w.falling != 0)
}

/// 这一帧是一次前奏的开始吗（`Jump`、按下方向键，或者选了绳索）。
///
/// 松开方向键那一帧（`Move(0)`）不算 —— 它是同一次前奏的后半，而"一个回合
/// 最多动一次"数的是开始（`driver::preludes_per_turn`）。
///
/// 绳索的开头是"选绳索"那一帧（`UseItem`）：后面跟着的瞄准和开火是它的后半，
/// 而站着打的那一炮永远不选绳索（[`grid`] 跳过它），所以不会和它混。哪一把是
/// 绳索要问 `state` 的武器表。
pub fn is_prelude_start(f: &InputFrame, state: &State) -> bool {
    match f.kind() {
        Some(IntentKind::Jump) => true,
        Some(IntentKind::Move) => f.x != 0,
        Some(IntentKind::UseItem) => state.weapons.get(f.weapon).rope(),
        _ => false,
    }
}

/// 这一次决策挑中的前奏是绳索吗（被拉到钩点旁的 [`Prelude::Rope`]，或者荡 + 松手的
/// [`Prelude::Swing`]）。
///
/// `driver::Outcome::ropes` 和 `bot-seat` 收场那一行 `ropes N of M decisions`
/// 数的都是它 —— 联机那一侧没有别的地方看得见"bot 选了绳索"（钩子钩没钩住
/// 是服务端的事件，客户端只收到哈希）。
pub fn is_rope(rep: &Report) -> bool {
    matches!(
        rep.chosen,
        Some(Candidate {
            prelude: Prelude::Rope { .. } | Prelude::Swing { .. },
            ..
        })
    )
}

/// 这一次决策挑中的前奏是荡 + 松手吗（[`Prelude::Swing`]，[`is_rope`] 的一部分）。
///
/// `driver::Outcome::swings` 数的是它。
pub fn is_swing(rep: &Report) -> bool {
    matches!(
        rep.chosen,
        Some(Candidate {
            prelude: Prelude::Swing { .. },
            ..
        })
    )
}

/// 这一次决策挑中的是 [`SWINGS`] 里的**哪一张**牌（下标，按表里的顺序），不是荡就是 `None`。
///
/// 不按键的牌（`dir == 0`）不看 `grip` —— 那个字段对它们没有意义（[`Prelude::Swing`]）。
/// `driver::Outcome::swing_cards` 按它记账：随机地图上八张牌各有几张真的被选中过。
pub fn swing_card(rep: &Report) -> Option<usize> {
    let Some(Candidate {
        prelude: Prelude::Swing {
            dir, grip, release, ..
        },
        ..
    }) = rep.chosen
    else {
        return None;
    };
    SWINGS
        .iter()
        .position(|&(d, g, r)| d == dir && r == release && (dir == 0 || g == grip))
}

/// 搜了多少、花了多少、挑到了什么。
///
/// 它不是日志，是**判据和"要量的数"的来源** —— 照 `sim_undo_tiles_saved`
/// 那条先例：搜了多少、省了多少要可量，不靠估计。
#[derive(Copy, Clone, PartialEq, Eq, Debug, Default)]
pub struct Report {
    /// 真的推演过的候选数。
    pub nodes: u32,
    /// 因为事件溢出而弃掉的候选数（见 [`Score::Unknown`]）。
    pub unknown: u32,
    /// 这次搜索一共多少次推演：站着打的那一遍整张网格，加上前奏那一层，再加上
    /// 应着那一遍的上限（[`search_size`]）。**没开应着和绳索时** `nodes < candidates`
    /// ⇒ 预算截断了搜索；开着时应着那一遍会跳过赢不了的决赛者、绳索那一层会跳过
    /// 落空和撞在一起的落点，截断要看 [`Report::budget_exhausted`]。
    pub candidates: u32,
    /// 单次推演存下过的最多瓦片数。
    pub tiles_peak: u32,
    /// 选中候选的伤害得分。
    pub best: Option<i32>,
    /// 挑中的那一步之后，对手最好的一发值多少（[`threat`]）。只有这一步是算着
    /// 应着（[`BotConfig::reply`]）挑出来的才有值。
    pub threat: Option<i32>,
    pub chosen: Option<Candidate>,
    /// 这一次发出去的是**前奏**，不是开火。开火要等虫子落稳、下一次调用
    /// （那时前奏只允许 `None`，见 [`BotMemory`]）。
    pub prelude: bool,
    /// 这一次发出去的是**结束回合**（意图 `EndTurn`），不是开火：最好的一炮也一项
    /// 都不涨（见 [`decide`]），站着不动和动过之后都一样。[`Report::chosen`] 这时是
    /// `None`，[`Report::best`] 是它没开的那一炮的伤害得分。
    pub passed: bool,
    /// 这一次发出去的炮**被手抖挪过**（[`BotConfig::noise`]）：角度或力度和搜出来的
    /// 那一炮不一样。`noise` 为 0 时永远是 false；抖动恰好为零的那些炮也不算。
    /// bot-seat 把它累成 `shaken N of M decisions`。
    pub shaken: bool,
    pub budget_exhausted: bool,
    pub millis: u32,
}

// ── 入口 ────────────────────────────────────────────────────────

/// 替 `arena.seat()` 想**下一步**，把意图追加到 `out`。
///
/// 返回时 `arena.view()` 的 531,248 字节和进来时**逐字节相同**
/// （`tests/bot.rs::decide_leaves_state_byte_identical`）。
///
/// 帧的 `tick` 是**相对此刻的偏移**：0 = 现在，和 `sim-dev/src/controls.rs`
/// 同一个约定；走路那一步的"松开"落在 k（它不猜 k tick 之后是哪个 tick）。
/// 宿主把偏移加上此刻的 tick —— 本机驱动加的就是现在，联机下加的是提前量
/// （服务端定序，§5.2）。**这里不猜 tick** —— 多一个猜 tick 的地方就多一处
/// 会和权威日志漂移。
///
/// 轮不到 `seat`、或者当前虫子还在前奏里（[`mid_prelude`]）时**一帧也不发**
/// （`out` 不变）。托管路径会在任何一个 tick 调它，包括 `Resolving` /
/// `Settling` / `GameOver`。没有炮值得开时发的是一帧 `EndTurn`
/// （[`Report::passed`]），站着不动和动过之后都一样，和开火一样算这个回合的
/// "最后一步"。
pub fn decide(
    arena: &mut Arena<'_>,
    cfg: &BotConfig,
    mem: &mut BotMemory,
    out: &mut Vec<InputFrame>,
) -> Report {
    let t0 = Instant::now();
    let seat = arena.seat();
    let mut rep = Report::default();

    if !arena.view().turn.accepts_from(seat) {
        return rep;
    }
    mem.begin_turn(arena.view().turn.index);
    if mid_prelude(arena.view()) {
        return rep;
    }

    // 所有候选从同一局面出发。血量权重和位置基准在推演前取一次。
    let position = (cfg.position_weight != 0).then(|| {
        let weights = hp_weights(arena.view(), seat);
        let before = spot_values(arena.view(), seat, &weights, cfg.water_drop_distance)
            .iter()
            .sum();
        (weights, before)
    });

    // ── 第一层：站着打，整张网格 ────────────────────────────────
    let mut grid = candidates(arena.view(), cfg);
    rep.candidates = grid.len() as u32;
    if let Order::Shuffled(seed) = cfg.order {
        shuffle(&mut grid, seed);
    }

    let mut best: Option<(CandidateRank, Candidate)> = None;
    for g in grid.iter() {
        // 预算在**每个候选之前**查一次，所以任何时刻停下来都已经有一个
        // 答案 —— 这就是 anytime。`Nodes(0)` 走的是"一个都没评"那条分支。
        if exhausted(cfg.budget, rep.nodes, t0) {
            rep.budget_exhausted = true;
            break;
        }
        rep.nodes += 1;
        let c = Candidate {
            prelude: Prelude::None,
            ..*g
        };
        if let Some(v) = evaluate(arena, c, cfg, position.as_ref()) {
            // 严格大于才换：分数一样时留着先看过的那个。
            if best.is_none_or(|(b, _)| v > b) {
                best = Some((v, c));
            }
        } else {
            rep.unknown += 1;
        }
    }

    // ── 第二层：先动一步，每个前奏一遍粗网格 ────────────────────
    //
    // 要配置开着，**而且这个回合还没动过**（[`BotMemory`]）—— 落稳之后重新想
    // 的那一次只剩站着打，否则它会再想"跳一下更好"，一直跳到回合超时。
    let mut landing: Option<(CandidateRank, Candidate)> = None;
    // 每个前奏在它落点上最好的那一炮。合成 `landing`（见下），开着应着时它们
    // 各自还是一名决赛者（[`reply_pass`]）。
    let mut per_prelude: Vec<Option<(CandidateRank, Candidate)>> = Vec::new();
    let mut coarse = Vec::new();
    if cfg.preludes && !mem.used && !rep.budget_exhausted {
        coarse = coarse_grid(arena.view(), cfg);
        rep.candidates += PRELUDES.len() as u32 * coarse.len() as u32;
        if let Order::Shuffled(seed) = cfg.order {
            shuffle(&mut coarse, seed ^ 0x5EED);
        }
        let mut moves: Vec<Prelude> = PRELUDES.to_vec();
        if cfg.rope {
            // 绳索跟着跳和走一起排：每个方向先探一次、它的每张"荡 + 松手"再各探一次，
            // 探出来的落点各打一遍粗网格。搜索规模按上限记（每次探路一处落点），
            // 实际用到的只少不多。
            rep.candidates += rope_probes(cfg) * (1 + coarse.len() as u32);
            moves.extend(rope_landings(arena, cfg, &mut rep, t0));
        }
        per_prelude.resize(moves.len(), None);
        'preludes: for (slot, prelude) in moves.into_iter().enumerate() {
            for g in coarse.iter() {
                if exhausted(cfg.budget, rep.nodes, t0) {
                    rep.budget_exhausted = true;
                    break 'preludes;
                }
                rep.nodes += 1;
                let c = Candidate { prelude, ..*g };
                match evaluate(arena, c, cfg, position.as_ref()) {
                    None => rep.unknown += 1,
                    Some(v) => {
                        // 每个前奏都记下它**落点上最好的一炮**；分数一样时留着
                        // 先看过的那个（跳在走前面，短走在长走前面）。
                        if per_prelude[slot].is_none_or(|(b, _)| v > b) {
                            per_prelude[slot] = Some((v, c));
                        }
                    }
                }
            }
        }
        // 各前奏里最好的那一个。同分时先看过的优先 —— 和逐个候选比较是同一条规则
        // （跳、走在前，绳索的落点按方向的次序排在后面）。
        landing = per_prelude
            .iter()
            .copied()
            .flatten()
            .reduce(|kept, v| if v.0 > kept.0 { v } else { kept });
    }

    // ── 第三层（默认关）：对手的应着 ────────────────────────────
    //
    // 前两层比的是"我这一炮值多少"，没比"动出去之后对手回我一发值多少"：
    // 站到没有遮挡的地方，打得到对面，对面也打得到我。开着 `reply` 时，站着打
    // 的最好一个和每个前奏在落点上最好的一个进决赛，各带着对手的回击重新比一次。
    let mut arbitrated: Option<(CandidateRank, Candidate)> = None;
    let searched = cfg.preludes && !mem.used && !coarse.is_empty() && !rep.budget_exhausted;
    if cfg.reply && best.is_some() && searched {
        let mut finalists: Vec<(CandidateRank, Candidate)> = best.into_iter().collect();
        finalists.extend(per_prelude.into_iter().flatten());
        if finalists.len() > 1 {
            rep.candidates += finalists.len() as u32 * reply_grid(arena.view(), cfg).len() as u32;
            // 预算中途用完时它是 `None`：半遍应着比没有更糟（见 `reply_pass`），
            // 照前两层的规则走。
            if let Some((v, c, threat)) = reply_pass(arena, &mut finalists, cfg, &mut rep, t0) {
                rep.threat = Some(threat);
                arbitrated = Some((v, c));
            }
        }
    }

    rep.tiles_peak = arena.tiles_peak();
    rep.millis = t0.elapsed().as_millis().min(u128::from(u32::MAX)) as u32;

    // 动不动。算过应着：净收益最大的那一个（站着打的那个也在名单里；平局归它，
    // 见 `reply_pass`）。没算（关着，或者预算不够算完）：某个前奏落点上最好的一炮
    // （**粗网格**上的），要严格好过站着打的最好一炮（**整张网格**上的）。
    // 两张网格一粗一细是故意的：粗的那张要赢得过细的那张，于是"站着打得差不多"
    // 的时候 bot 不动 —— 动一步要多花几十个 tick，还要在真实落点上重新搜一遍。
    let pick = arbitrated.or_else(|| landing.filter(|(v, _)| best.is_some_and(|(b, _)| *v > b)));
    let move_first = pick.is_some_and(|(_, c)| c.prelude != Prelude::None);

    if move_first {
        let (v, c) = pick.expect("move_first was just checked against pick");
        rep.best = Some(v.damage);
        rep.chosen = Some(c);
        // 只发前奏。开火等落稳之后下一次调用 —— 那时它在真实局面（而不是
        // 推演里的落点）上用整张网格重新搜一遍，于是粗网格漏掉的好炮不会
        // 打丢，推演和真跑之间差的那几个像素也不会变成一发打偏的炮。
        out.extend(c.prelude.frames(seat));
        mem.used = true;
        rep.prelude = true;
        return rep;
    }
    match best {
        Some((v, c)) => {
            rep.best = Some(v.damage);
            // 最好的一炮也一项都不涨（伤害 ≤ 0，位置也不涨）：主动结束回合，不白打那一炮。
            // 它只会把真实地形炸出一个坑，而坑值多少不在分数里 —— 动这一步（比如一根绳把
            // 虫子带离水边）的好处已经拿到了，开火是多余的。
            //
            // 站着不动的那次决策也一样（2026-12-18 起用户定的小决定，见 HANDOFF §8）：
            // 对基线量过，胜场、打出的伤害、淹死、先动、甩绳逐项相同，只把"怎么都打不到"
            // 的那几次白打换成了结束回合。一个候选都没评（预算 0）或者全都 `Unknown`
            // 的那种保底照旧开火 —— 那是下面 `None` 那一支，没变。
            if v.damage <= 0 && v.position <= 0 {
                rep.passed = true;
                out.push(InputFrame::end_turn(0, seat));
                return rep;
            }
            let plain = c;
            let c = apply_noise(c, arena.view(), cfg.noise);
            rep.shaken = (c.angle, c.power) != (plain.angle, plain.power);
            rep.chosen = Some(c);
            out.push(InputFrame::select(0, seat, c.weapon));
            out.push(InputFrame::aim(0, seat, c.angle, c.power));
            out.push(InputFrame::fire(0, seat));
        }
        // 一个候选都没评（预算 0），或者全都 `Unknown`。保底着法和
        // 基线对手**共用一份实现** —— 两份的话"bot 打不过基线"这条闸
        // 会在比较两个不同的东西。
        None => baseline_intents(arena.view(), seat, out),
    }
    rep
}

/// 固定角度 + 默认力度，朝着自己的朝向抬炮。
///
/// 两个用处：[`decide`] 的保底着法，和 `tests/bot.rs` 里那个
/// "bot 必须打得过它"的基线对手。
pub fn baseline_intents(state: &State, seat: u8, out: &mut Vec<InputFrame>) {
    if !state.turn.accepts_from(seat) {
        return;
    }
    let facing = state
        .worms
        .get(state.turn.worm as usize)
        .map_or(1, |w| w.facing);
    let aim = if facing >= 0 {
        AIM_UP_RIGHT
    } else {
        AIM_UP_LEFT
    };
    out.push(InputFrame::aim(0, seat, aim, DEFAULT_POWER));
    out.push(InputFrame::fire(0, seat));
}

// ── 候选网格 ────────────────────────────────────────────────────

/// 上半周的下界：512 = 正左（角度是 0=右、256=下、512=左、768=上）。
const ANGLE_LO: u32 = ANGLE_STEPS / 2;

/// 武器 × 角度 × 力度 的粗网格。
///
/// 角度只扫**上半周**（左 → 上 → 右）。下半周不是不合法，是一定打到脚下
/// ——把预算花在那儿等于少搜一半有用的角度。
///
/// **这张网格里没有走位。** 先动一步（[`Prelude`]）是盖在它外面的另一层
/// （[`decide`]）：每个前奏各跑一遍这张网格。两样东西不混进同一个旋钮 ——
/// "瞄准搜索到底好不好"和"先动一步值不值"要能分开量。
pub fn candidates(state: &State, cfg: &BotConfig) -> Vec<Candidate> {
    grid(state, cfg, true)
}

/// [`candidates`] 的本体；`targeted == false` 时跳过要目标列的武器。
fn grid(state: &State, cfg: &BotConfig, targeted: bool) -> Vec<Candidate> {
    let astep = cfg.angle_step.max(1) as u32;
    let levels = cfg.power_levels.max(1) as u32;
    let mut out = Vec::new();
    let cols = cfg.target_columns.max(1) as u32;
    for w in 0..MAX_WEAPONS as u16 {
        let weapon = state.weapons.get(w);
        if !weapon.is_valid() {
            continue;
        }
        // 绳索不结束回合、自己也不造成伤害，在这张"一发定输赢"的网格里没有
        // 对应的候选 —— 文档里的搜索规模（988 / 1,960 / …）说的都是不含它的网格。
        // bot 用绳索是**前奏**（[`Prelude::Rope`]，[`BotConfig::rope`]）：先被拉到
        // 钩点旁边，再从那儿开火。
        if weapon.rope() {
            continue;
        }
        // 钢梁不伤人、不结束在"一发"上：只算伤害的搜索不会为"搭一座桥"得分，和绳索
        // 当初一样，先不进这张网格（要让它学会用钢梁，得先有一条给"位置变好了"记分的
        // 前奏 —— 那是另一刀）。
        if weapon.girder() {
            continue;
        }
        if weapon.airstrike() || weapon.teleport() {
            if !targeted {
                continue;
            }
            // 力度 = 目标横坐标。每一列取它那一段的中点，角度无所谓（填 0）。
            for i in 0..cols {
                out.push(Candidate {
                    prelude: Prelude::None,
                    weapon: w,
                    angle: 0,
                    power: ((2 * i + 1) * 65_536 / (2 * cols)) as u16,
                });
            }
            continue;
        }
        let mut a = ANGLE_LO;
        while a <= ANGLE_STEPS {
            for i in 1..=levels {
                out.push(Candidate {
                    prelude: Prelude::None,
                    weapon: w,
                    // 1024 ≡ 0（正右）。取模而不是把上界写成 1023，
                    // 是为了端点"正右"真的在网格里。
                    angle: (a % ANGLE_STEPS) as u16,
                    power: ((i * 65_536 / levels) - 1) as u16,
                });
            }
            a += astep;
        }
    }
    out
}

/// 前奏那一层用的粗网格。
///
/// 每个前奏都要把一张网格从头跑一遍（见 [`evaluate`]），所以这一层用粗一点的那张：
/// 角度 9 个、力度 3 档（[`COARSE_ANGLE_STEP`] / [`COARSE_POWER_LEVELS`]，配置
/// 本身更粗的话就照配置的），而且**不要目标列的武器** —— 空袭落在哪一列、
/// 传送送到哪一列，和开炮的虫子站在哪无关，先动一步再做是同一件事，只多花
/// 一个回合里的时间。
///
/// 它只用来给前奏**排序**。挑中的那一步落地之后，开火那一发是在真实落点上用
/// 整张网格重新搜的（见 [`decide`]），所以粗网格漏掉的好炮不会被打丢 ——
/// 它只是让 bot 少一个"值得动"的理由。
fn coarse_grid(state: &State, cfg: &BotConfig) -> Vec<Candidate> {
    grid(
        state,
        &BotConfig {
            angle_step: cfg.angle_step.max(COARSE_ANGLE_STEP),
            power_levels: cfg.power_levels.min(COARSE_POWER_LEVELS),
            ..*cfg
        },
        false,
    )
}

/// 一次不被预算截断的搜索最多要推演多少次 —— [`Budget::Nodes`] 数的就是这个。
///
/// 站着打的那一遍整张网格，加上（配置开着前奏时）每个前奏各一遍粗网格，加上
/// （[`BotConfig::rope`] 也开着时）绳索那一层的**上限**：每个方向探一次、再把它那几张
/// 荡 + 松手的牌各探一次（[`rope_probes`]），每一处互不相同的落点再打一遍粗网格
/// （见 [`rope_landings`] —— 落空和撞在一起的落点不打，所以实际用到的只少不多），
/// 再加上（前奏和 [`BotConfig::reply`] 都开着时）应着那一遍的**上限**：每个决赛着法
/// （站着打的最好一个，加上每个前奏和每处绳索落点的最好一个）各把对手的整张网格搜
/// 一遍（[`reply_grid`]）。赢不了的决赛者不搜（见 [`reply_pass`]）。默认预算必须等于
/// 默认配置的这个数（`tests/bot.rs::the_default_budget_covers_the_default_search`）。
pub fn search_size(state: &State, cfg: &BotConfig) -> u32 {
    let plain = candidates(state, cfg).len() as u32;
    if !cfg.preludes {
        return plain;
    }
    let coarse = coarse_grid(state, cfg).len() as u32;
    // 没有绳索的武器表：这一层什么都不搜（`rope_landings` 一进去就返回）。
    let ropes = if cfg.rope && rope_slot(state).is_some() {
        rope_probes(cfg)
    } else {
        0
    };
    let mut n = plain + PRELUDES.len() as u32 * coarse + ropes * (1 + coarse);
    if cfg.reply {
        n += (1 + PRELUDES.len() as u32 + ropes) * reply_grid(state, cfg).len() as u32;
    }
    n
}

/// 替对手搜回击用的网格：它站着打的整张网格，不要目标列的武器。
///
/// 不用 [`coarse_grid`]：粗网格是给**自己的**前奏排序用的，漏掉一发好炮只是
/// 少一个"值得动"的理由，落点上有整张网格兜底。回击没有兜底 —— 漏掉的那一发
/// 就是真的会挨的那一发，于是"动出去会挨打"被算成"不会"。手搭的场景里量过：
/// 敌人站在平台上打台阶上的虫子，细网格找得到 45 + 击退，粗网格只找到 0–20。
fn reply_grid(state: &State, cfg: &BotConfig) -> Vec<Candidate> {
    grid(state, cfg, false)
}

/// `team` 这一队现在这一发最好能打出多少净收益（和 [`Rollout::score`] 同一把尺子：
/// 别的队挨的伤害和击杀奖励，减去自己队挨的两倍）。在它自己站着打的整张网格上搜
/// （[`reply_grid`]），不含要目标列的武器 —— 和 [`BotConfig::reply`] 给对手打分
/// 用的是同一遍搜索。
///
/// 最小是 0：对手总可以不开火。轮不到 `team` 瞄的时候返回 `None`。
///
/// 单独拿出来是给闸量"站在那个位置上到底打不打得到"（`tests/bot.rs`）。
pub fn threat(arena: &mut Arena<'_>, team: u8, cfg: &BotConfig) -> Option<i32> {
    if !arena.view().turn.accepts_from(team) {
        return None;
    }
    let mut best = 0;
    for g in reply_grid(arena.view(), cfg) {
        if let Some(net) = arena.rollout(|r| shoot(r, g, team, cfg)) {
            best = best.max(net);
        }
    }
    Some(best)
}

/// 应着那一遍（[`BotConfig::reply`]）。`finalists` 是决赛名单，**会被重新排序**。
///
/// 返回按"净收益 = 自己的伤害 − 对手的回击"挑出的那一个，和它带着的回击。
/// 对手的回击是 [`threat`]：自己的着法走完之后，轮到的那一队在它自己的网格上
/// 最好的一发（[`reply_grid`]）。对面没有回合可打（一局已经结束，或者回合没让
/// 出去）的话回击是 0。
///
/// 净收益打平时选**不动的**那一个：回击是在一张网格上搜出来的，只会比对手
/// 真能打出来的少（它还能先动一步再打），于是"算下来正好扯平"的一步多半是
/// 亏的；何况动一步本身要花掉回合里的时间。
///
/// 预算在中途用完就返回 `None`（`budget_exhausted` 已经置上）。半遍应着比没有
/// 更糟：先评的几个带着回击、后面的当作 0，等于系统性地偏爱排在后面的着法。
fn reply_pass(
    arena: &mut Arena<'_>,
    finalists: &mut [(CandidateRank, Candidate)],
    cfg: &BotConfig,
    rep: &mut Report,
    t0: Instant,
) -> Option<(CandidateRank, Candidate, i32)> {
    let seat = arena.seat();
    let grid = reply_grid(arena.view(), cfg);
    // 伤害高的在前。第一个一定评完；后面的只要"就算一下也打不中它"也赢不了前面
    // 的某一个，就不用评 —— 多数局面里动一步伤害差不多，这一句省掉的是大头。
    finalists.sort_by_key(|f| std::cmp::Reverse(f.0));
    // (净收益, 是不是站着打的)：站着打的赢下每一场平局。
    let mut best: Option<(i32, bool, CandidateRank, Candidate)> = None;
    for &(rank, c) in finalists.iter() {
        if best
            .as_ref()
            .is_some_and(|&(net, _, _, _)| rank.damage <= net)
        {
            continue;
        }
        let foe = arena.rollout(|r| {
            let mut left = cfg.max_rollout_ticks.max(1);
            play(r, c, seat, &mut left);
            let v = r.view();
            let next = team_of(v.turn.worm as usize);
            (next != seat && v.turn.accepts_from(next)).then_some(next)
        });
        let mut threat = 0;
        if let Some(foe) = foe {
            for g in grid.iter() {
                if exhausted(cfg.budget, rep.nodes, t0) {
                    rep.budget_exhausted = true;
                    return None;
                }
                rep.nodes += 1;
                // 每一发都得先把自己的着法从头重放一遍才轮得到它：`UndoLog` 不能
                // 嵌套，推演只能从根节点一条道走到底（`play` 上面有同一条理由）。
                let reply = arena.rollout(|r| {
                    let mut left = cfg.max_rollout_ticks.max(1);
                    play(r, c, seat, &mut left).known()?;
                    let before = net_of(r.taken(), foe);
                    shoot(r, *g, foe, cfg).map(|after| after.saturating_sub(before))
                });
                match reply {
                    Some(net) => threat = threat.max(net),
                    None => rep.unknown += 1,
                }
                // 回击已经大到让它赢不了前面那一个：剩下几发不用看。
                if let Some(&(net, _, _, _)) = best.as_ref() {
                    if threat >= rank.damage - net {
                        break;
                    }
                }
            }
        }
        let net = rank.damage.saturating_sub(threat);
        let standing = c.prelude == Prelude::None;
        if best.as_ref().is_none_or(|&(kept, kept_standing, _, _)| {
            net > kept || (net == kept && standing && !kept_standing)
        }) {
            best = Some((net, standing, rank, c));
        }
    }
    let (net, _, rank, c) = best?;
    Some((rank, c, rank.damage - net))
}

#[cfg(test)]
#[test]
fn a_swing_prelude_sends_the_rope_then_the_key_then_the_release() {
    let said = |p: Prelude| {
        p.frames(0)
            .iter()
            .map(|f| (f.tick, f.kind()))
            .collect::<Vec<_>>()
    };
    // 不按方向键：只甩绳，拉着拉着在第 20 个 tick 按开火松手。
    assert_eq!(
        said(Prelude::Swing {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
            dir: 0,
            grip: 0,
            release: 20
        }),
        vec![
            (0, Some(IntentKind::UseItem)),
            (0, Some(IntentKind::Aim)),
            (0, Some(IntentKind::Fire)),
            (20, Some(IntentKind::Fire))
        ]
    );
    // 按住右：第 32 个 tick 按下，荡 40 个 tick，第 72 个 tick 松手，同一 tick 松开方向键。
    let right = Prelude::Swing {
        weapon: 7,
        angle: 896,
        power: u16::MAX,
        dir: 1,
        grip: 32,
        release: 72,
    }
    .frames(0);
    assert_eq!(right.len(), 6);
    assert_eq!(
        (right[3].tick, right[3].x, right[3].kind()),
        (32, 1, Some(IntentKind::Move))
    );
    assert_eq!(
        (right[4].tick, right[4].kind()),
        (72, Some(IntentKind::Fire))
    );
    assert_eq!(
        (right[5].tick, right[5].x, right[5].kind()),
        (72, 0, Some(IntentKind::Move))
    );
    assert!(
        right.iter().all(|f| f.slot == 0),
        "the frames belong to seat 0"
    );
}

#[cfg(test)]
#[test]
fn swing_card_names_which_of_the_fixed_cards_was_chosen() {
    let chosen = |prelude| Report {
        chosen: Some(Candidate {
            prelude,
            weapon: 7,
            angle: 896,
            power: u16::MAX,
        }),
        ..Report::default()
    };
    // 按住右、第 32 个 tick 按下、第 72 个 tick 松手：第六张。
    assert_eq!(
        swing_card(&chosen(Prelude::Swing {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
            dir: 1,
            grip: 32,
            release: 72,
        })),
        Some(5)
    );
    // 按住的牌要看 `grip`：同一刻松手、按下得早晚不一样，是另一张牌（表里没有 (1, 40, 72)）。
    assert_eq!(
        swing_card(&chosen(Prelude::Swing {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
            dir: 1,
            grip: 40,
            release: 72,
        })),
        None
    );
    // 不按键、第 36 个 tick 松手：第四张。
    assert_eq!(
        swing_card(&chosen(Prelude::Swing {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
            dir: 0,
            grip: 0,
            release: 36,
        })),
        Some(3)
    );
    // 不按键时 `grip` 不用这个数：填什么都是同一张牌。
    assert_eq!(
        swing_card(&chosen(Prelude::Swing {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
            dir: 0,
            grip: 99,
            release: 36,
        })),
        Some(3)
    );
    // 不是荡的决策没有牌。
    assert_eq!(
        swing_card(&chosen(Prelude::Rope {
            weapon: 7,
            angle: 896,
            power: u16::MAX,
        })),
        None
    );
    assert_eq!(swing_card(&Report::default()), None);
}

#[cfg(test)]
#[test]
fn every_hold_card_has_its_mirror_and_comes_after_the_release_cards() {
    // 前四张不按键、拉着拉着松手；后四张按住左或右，每一张按住右的都有一张按住左的和它
    // 只差方向（按下、松手的 tick 一样）。少了一张镜像，"朝哪边荡"就成了搜不全的事：
    // 手搭的钟摆要按住右，镜像的场景（钩点在落地的左上方）要按住左。
    let (release, hold) = SWINGS.split_at(4);
    assert!(
        release.iter().all(|&(dir, _, _)| dir == 0),
        "a hold-a-key card sits among the release cards: {SWINGS:?}"
    );
    assert!(
        hold.iter().all(|&(dir, _, _)| dir != 0),
        "a release card sits among the hold-a-key cards: {SWINGS:?}"
    );
    for &(dir, grip, at) in hold {
        assert!(
            hold.contains(&(-dir, grip, at)),
            "the card ({dir}, {grip}, {at}) has no mirror: {SWINGS:?}"
        );
    }
    assert_eq!(
        swing_release_latest(),
        88,
        "the latest a swing card lets go"
    );
}

/// 按字段顺序比较。只有伤害得分相同，位置增益才决定先后。
#[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord)]
struct CandidateRank {
    damage: i32,
    position: i32,
}

#[cfg(test)]
#[test]
fn damage_precedes_position_in_candidate_ranking() {
    let higher_damage = CandidateRank {
        damage: 1,
        position: -16,
    };
    let better_position = CandidateRank {
        damage: 0,
        position: 16,
    };
    assert!(higher_damage > better_position);
    assert!(
        CandidateRank {
            damage: higher_damage.damage,
            ..better_position
        } > higher_damage
    );
}

/// 推演一个候选。事件溢出时伤害统计不完整，返回 `None`。
fn evaluate(
    arena: &mut Arena<'_>,
    c: Candidate,
    cfg: &BotConfig,
    position: Option<&([i32; MAX_WORMS], i32)>,
) -> Option<CandidateRank> {
    let seat = arena.seat();
    // 这一段推演还能走多少 tick。前奏算在里面 —— `max_rollout_ticks` 是
    // "一个候选一共多少"，不是"开火之后多少"。
    let mut left = cfg.max_rollout_ticks.max(1);
    arena.rollout(|r| {
        let damage = play(r, c, seat, &mut left).known()?;
        let gain = position.map_or(0, |(weights, before)| {
            spot_values(r.view(), seat, weights, cfg.water_drop_distance)
                .iter()
                .sum::<i32>()
                - before
        });
        Some(CandidateRank {
            damage,
            position: gain.saturating_mul(i32::from(cfg.position_weight)) / 16,
        })
    })
}

/// 推演一个候选：先走前奏（如果有）、等它落稳，再喂 `select` / `aim` / `fire`，
/// 步进到落地，读取伤害得分。
///
/// **前奏和开火在同一段推演里从头跑**，粗网格的每个候选都把前奏重跑一遍
/// （`BOT-POSITION.md` §3.1 的方案 (b)：`UndoLog` 不能嵌套，所以"在落点上开
/// 一段新的推演"做不到）。慢几倍，换来的是 `Arena` 一行不用改。
fn play(r: &mut Rollout<'_>, c: Candidate, seat: u8, left: &mut u32) -> Score {
    if c.prelude != Prelude::None && !arrive(r, c.prelude, seat, left) {
        // 没有炮可开：到此为止的账（摔的、淹死的、超时前挨的）就是这一步的分数。
        return r.score();
    }
    let open = [
        InputFrame::select(0, seat, c.weapon),
        InputFrame::aim(0, seat, c.angle, c.power),
        InputFrame::fire(0, seat),
    ];
    tick(left, r, &open);
    while *left > 0 {
        // 回到 `Aiming` = 换手了，这一发的账已经算完（含 `Settling`
        // 里的坠落伤害）。`GameOver` 同理。继续步进只会把下一个回合
        // 的事件折进这一发的分数。
        match r.view().turn.phase() {
            Some(TurnPhase::Aiming) | Some(TurnPhase::GameOver) => break,
            _ => {}
        }
        tick(left, r, &[]);
    }
    r.score()
}

/// 推演的前半段：把前奏的帧喂进去、等虫子落稳（不在飞、不在掉、没按着方向键）。
///
/// 返回 `false` = **没有炮可开了**：回合已经不归 `seat`（超时、掉进水里、摔出世界、
/// 一局结束），到这一步还在动，或者预算在它落稳之前用完。荡 + 松手
/// （[`Prelude::Swing`]）还多一种：钩子没钩住，或者绳在"松手"那一帧之前就没了 ——
/// 后面的帧没有意义，而真跑的时候虫子一落稳就会重新想一次、剩下的帧晚些才到，
/// 那是另一步棋，不是这里推演的这一步。
///
/// 帧按各自的相对 tick 喂，一圈一个 tick —— 走路那一步按下的那一帧在 0、松开在 k，
/// 中间是空转的 tick；跳只有一帧；绳索那三帧（选绳索、瞄准、开火）都在 0，荡 + 松手
/// 的方向键和第二次开火在它们自己的 tick 上。
fn arrive(r: &mut Rollout<'_>, prelude: Prelude, seat: u8, left: &mut u32) -> bool {
    let frames = prelude.frames(seat);
    let swings = matches!(prelude, Prelude::Swing { .. });
    let (mut fed, mut at) = (0usize, 0u32);
    while fed < frames.len() {
        if *left == 0 {
            return false;
        }
        let n = frames[fed..].iter().take_while(|f| f.tick == at).count();
        tick(left, r, &frames[fed..fed + n]);
        fed += n;
        at += 1;
        // 松手那一帧本身就让绳结束，所以只在这一帧之前查。
        if swings && fed < frames.len() && !on_rope(r.view()) {
            return false;
        }
    }
    while *left > 0 && r.view().turn.accepts_from(seat) && mid_prelude(r.view()) {
        tick(left, r, &[]);
    }
    r.view().turn.accepts_from(seat) && !mid_prelude(r.view())
}

// ── 绳索前奏：先甩一根绳，被拉到钩点旁边再开火 ──────────────────

/// 武器表里绳索那一个槽。没有绳索的话这一层什么都不搜。
fn rope_slot(state: &State) -> Option<u16> {
    (0..MAX_WEAPONS as u16).find(|&w| state.weapons.get(w).rope())
}

/// 绳索往哪几个方向甩：上半周各一个，[`ROPE_ANGLE_STEP`] 的步长。
///
/// 力度只有满的一档：力度只管钩子够多远，够得远的那一根钩住的地方不会更差。
/// 所以绳索的候选最多就是这几个方向，[`search_size`] 按这个数算上限。
fn rope_angles(cfg: &BotConfig) -> impl Iterator<Item = u16> {
    let step = u32::from(cfg.angle_step.max(ROPE_ANGLE_STEP)) as usize;
    (ANGLE_LO..=ANGLE_STEPS)
        .step_by(step)
        .map(|a| (a % ANGLE_STEPS) as u16)
}

/// 当前轮到的那只虫子站在哪（脚底），死了或者没有的话是 `None`。
fn worm_spot(state: &State) -> Option<(i32, i32)> {
    state
        .worms
        .get(state.turn.worm as usize)
        .filter(|w| w.alive != 0)
        .map(|w| (i32::from(w.x), i32::from(w.y)))
}

/// 当前轮到的那只虫子还挂在绳上吗。
fn on_rope(state: &State) -> bool {
    state
        .worms
        .get(state.turn.worm as usize)
        .is_some_and(|w| w.flying == FLY_ROPE)
}

/// 绳索那一层一共探多少次路：每个方向一根不荡的绳，加上（[`BotConfig::swings`] 开着时）
/// [`SWINGS`] 里每一张荡 + 松手的牌。[`search_size`] 按它算上限。
fn rope_probes(cfg: &BotConfig) -> u32 {
    let cards = if cfg.swings { SWINGS.len() as u32 } else { 0 };
    rope_angles(cfg).count() as u32 * (1 + cards)
}

/// 每个方向的绳各推演几次（只甩绳、荡、松手，等它落稳），留下**互不相同、而且不在
/// 出发点**的落点，各带着甩它的那一步前奏。
///
/// 一次推演就知道一根绳把虫子带到哪儿，而在落点上把粗网格打一遍要一百次 ——
/// 所以先探路，再只给值得看的落点付那一遍。不留的：
///
/// - **没挪开**（落空，或者一出发就撞上地形）：落点在出发点 [`ROPE_SPOT_RADIUS`]
///   以内，站着打的那一遍已经搜过那儿，网格还细得多；
/// - **和先试到的一根落在同一处**：只搜先到的那个，开火那一发反正是在真实落点上
///   重新搜的；
/// - **回合没了，或者没等到落稳**：淹死、摔出世界、超时，或者预算用完 —— 这一步
///   没有炮可开，它的账不会好过站着打。
///
/// 先探不荡的那几根（每个方向一根），再探荡 + 松手的牌（[`SWINGS`]，每个方向几张；
/// [`BotConfig::swings`] 关着时不探）—— 同分时先看过的赢，不荡的绳排在前面和以前一样。
///
/// 每探一次算一个节点（[`Report::nodes`]），预算在每一次之前查。
fn rope_landings(
    arena: &mut Arena<'_>,
    cfg: &BotConfig,
    rep: &mut Report,
    t0: Instant,
) -> Vec<Prelude> {
    let seat = arena.seat();
    let Some(weapon) = rope_slot(arena.view()) else {
        return Vec::new();
    };
    let mut spots: Vec<(i32, i32)> = worm_spot(arena.view()).into_iter().collect();
    let mut out = Vec::new();
    let plain = rope_angles(cfg).map(|angle| Prelude::Rope {
        weapon,
        angle,
        power: u16::MAX,
    });
    let swings = cfg.swings.then(|| {
        rope_angles(cfg).flat_map(|angle| {
            SWINGS
                .iter()
                .map(move |&(dir, grip, release)| Prelude::Swing {
                    weapon,
                    angle,
                    power: u16::MAX,
                    dir,
                    grip,
                    release,
                })
        })
    });
    for prelude in plain.into_iter().chain(swings.into_iter().flatten()) {
        if exhausted(cfg.budget, rep.nodes, t0) {
            rep.budget_exhausted = true;
            break;
        }
        rep.nodes += 1;
        let landed = arena.rollout(|r| {
            let mut left = cfg.max_rollout_ticks.max(1);
            arrive(r, prelude, seat, &mut left)
                .then(|| worm_spot(r.view()))
                .flatten()
        });
        let Some(spot) = landed else {
            continue;
        };
        if spots
            .iter()
            .any(|&(x, y)| (x - spot.0).abs() + (y - spot.1).abs() <= ROPE_SPOT_RADIUS)
        {
            continue;
        }
        spots.push(spot);
        out.push(prelude);
    }
    out
}
/// 事件溢出时伤害数不完整，返回 `None`。
///
/// [`Rollout::score`] 折的是竞技场席位那一边的账；应着要的是**对面**的，
/// 所以这里不读它，读每队各挨了多少。
fn shoot(r: &mut Rollout<'_>, g: Candidate, team: u8, cfg: &BotConfig) -> Option<i32> {
    let mut left = cfg.max_rollout_ticks.max(1);
    play(
        r,
        Candidate {
            prelude: Prelude::None,
            ..g
        },
        team,
        &mut left,
    )
    .known()?;
    Some(net_of(r.taken(), team))
}

// ── 位置价值 ────────────────────────────────────────────────────

/// 一个局面里 `seat` 这一队按默认高度方案评估的位置价值，单位是像素。
///
/// 只看**自己这一队活着的虫子**，每只各算一份再加起来：
///
/// | 特征 | 取法 | 方向 |
/// |---|---|---|
/// | 离水多远 | 水面（没有水的图：世界底边）到脚底的行数，封顶 [`SAFE_ABOVE_WATER`] | 越近越危险 |
/// | 头顶有没有掩护 | 头顶 [`COVER_DEPTH`] 行以内有没有实体格（[`COVER_VALUE`]） | 有掩护加分 |
/// | 离最近的敌人多远 | 曼哈顿距离，[`TOO_CLOSE`] 以内线性扣分 | 太近危险 |
/// | 血量 | 剩的血不超过武器表里最大的一发伤害 = 一炮就打得死，算两份 | 血少的虫子权重大 |
///
/// 每一只的值不小于 0：于是"活着"在任何位置都不比"死了"差。死的和空的槽位
/// 不算 —— 它们没有位置。敌人那边不算：击退、淹死都已经是伤害那一项里的事件。
///
/// 血量那一条对照的是**武器表**而不是一个写死的满血：规则表里没有"满血"这个数，
/// 而"一炮打得死"本来就是说某一发武器的伤害。
pub fn position_value(state: &State, seat: u8) -> i32 {
    spot_values(state, seat, &hp_weights(state, seat), false)
        .iter()
        .sum()
}

/// `seat` 这一队每只虫子的血量权重：1；剩的血不超过武器表里最大的一发伤害
/// （一炮就打得死）时是 2 —— 血少的虫子，站在哪更要紧。
///
/// 空的和死的槽位也是 1：[`spot_values`] 根本不看它们。
fn hp_weights(state: &State, seat: u8) -> [i32; MAX_WORMS] {
    let one_shot = state
        .weapons
        .slots
        .iter()
        .filter(|w| w.is_valid())
        .map(|w| i32::from(w.damage))
        .max()
        .unwrap_or(0);
    let mut weights = [1; MAX_WORMS];
    for (slot, w) in state.worms.iter().enumerate() {
        if w.alive != 0 && team_of(slot) == seat && i32::from(w.hp) <= one_shot {
            weights[slot] = 2;
        }
    }
    weights
}

/// `seat` 这一队每只**活着的**虫子站的位置值多少（像素），乘上它的血量权重
/// （[`hp_weights`]，由调用方给 —— 推演里两头要用同一份）。
///
/// 死的和空的槽位是 0。于是"这一炮之后和之前差多少"只量两件事：虫子挪了，
/// 或者虫子没了。
fn spot_values(
    state: &State,
    seat: u8,
    weights: &[i32; MAX_WORMS],
    water_drop_distance: bool,
) -> [i32; MAX_WORMS] {
    let water = state.water_level();
    // 没有水的图保持原来的世界底边评估。
    let floor = match water {
        0 => WORLD_H,
        water => water,
    };
    let mut out = [0; MAX_WORMS];
    for (slot, w) in state.worms.iter().enumerate() {
        if w.alive == 0 || team_of(slot) != seat {
            continue;
        }
        let (x, y) = (i32::from(w.x), i32::from(w.y));
        let water_safety = if water_drop_distance && water > 0 {
            water_drop_safety(&state.terrain, x, y, water)
        } else {
            (floor - y).clamp(0, SAFE_ABOVE_WATER)
        };
        // 身体左、中、右三列，任意一列头顶有实体格就算有掩护。
        let covered = [-WORM_HALF_W, 0, WORM_HALF_W]
            .into_iter()
            .any(|dx| (1..=COVER_DEPTH).any(|up| state.terrain.is_solid(x + dx, y - WORM_H - up)));
        let near = state
            .worms
            .iter()
            .enumerate()
            .filter(|(i, e)| e.alive != 0 && team_of(*i) != seat)
            .map(|(_, e)| (i32::from(e.x) - x).abs() + (i32::from(e.y) - y).abs())
            .min()
            .map_or(0, |d| (TOO_CLOSE - d).max(0));
        let value = (water_safety + if covered { COVER_VALUE } else { 0 } - near).max(0);
        out[slot] = value * weights[slot];
    }
    out
}

/// 到一列敞开水面的曼哈顿距离，封顶 96 像素。每列从脚底高度向下检查到
/// 水面，途中的实心格会挡住坠落。横向距离是估计项，供同伤害的候选排序。
fn water_drop_safety(terrain: &Terrain, x: i32, y: i32, water: i32) -> i32 {
    let height = (water - y).clamp(0, SAFE_ABOVE_WATER);
    if height == 0 {
        return 0;
    }
    for offset in 0..SAFE_ABOVE_WATER - height {
        if [x - offset, x + offset].into_iter().any(|col| {
            (0..WORLD_W).contains(&col)
                && !terrain.is_solid(col, water)
                && (y..water).all(|row| !terrain.is_solid(col, row))
        }) {
            return height + offset;
        }
    }
    SAFE_ABOVE_WATER
}

#[cfg(test)]
#[test]
fn water_drop_safety_prefers_distance_from_unobstructed_water() {
    let mut terrain = bytemuck::zeroed_box::<Terrain>();
    // 所有站位在同一高度。左侧水面下落通道被一层地挡住，右侧敞开。
    for col in 0..200 {
        terrain.cells[451 * WORLD_W as usize + col] = 255;
    }
    assert_eq!(water_drop_safety(&terrain, 190, 450, 472), 32);
    assert_eq!(water_drop_safety(&terrain, 160, 450, 472), 62);
    assert_eq!(water_drop_safety(&terrain, 0, 450, 472), SAFE_ABOVE_WATER);
    assert_eq!(water_drop_safety(&terrain, 190, 472, 472), 0);
}

/// 推演里走一个 tick，并从这一段的预算里扣掉一个。
fn tick(left: &mut u32, r: &mut Rollout<'_>, inputs: &[InputFrame]) {
    r.step(inputs);
    *left -= 1;
}

/// 给挑出来的那一步加一点手抖。
///
/// 种子取自 `state.rng` 的副本：噪声是**局面的函数**，不是时钟的函数，
/// 于是同一个局面 + 同一个配置永远抖出同一个角度（§8.4）。
/// 推进 `State` 里那个 `rng` 会改哈希，所以这里只能用副本。
fn apply_noise(c: Candidate, state: &State, noise: u16) -> Candidate {
    if noise == 0 {
        return c;
    }
    let mut r = state.rng;
    let n = i32::from(noise);
    let da = r.range(-n, n);
    // 力度的噪声按同一个旋钮放大 —— 一个旋钮管"手有多抖"，
    // 两个旋钮就要先有一张说得清它们关系的表。
    let dp = r.range(-n, n) * 64;
    Candidate {
        prelude: c.prelude,
        weapon: c.weapon,
        angle: (i32::from(c.angle) + da).rem_euclid(ANGLE_STEPS as i32) as u16,
        power: (i32::from(c.power) + dp).clamp(0, 65_535) as u16,
    }
}

fn exhausted(b: Budget, nodes: u32, t0: Instant) -> bool {
    match b {
        Budget::Nodes(n) => nodes >= n,
        Budget::Millis(ms) => t0.elapsed().as_millis() >= u128::from(ms),
    }
}

/// Fisher-Yates，用 `sim::rng::Rng`。
///
/// 用 sim 的 PRNG 而不是一个 `rand` 依赖：`Shuffled(seed)` 要可复现
/// （不然原则二那道闸里"换一个顺序"就不是一个能重跑的实验），而可复现
/// 要的是**那一个**算法，不是某个 crate 这一版的默认实现。
fn shuffle(v: &mut [Candidate], seed: u64) {
    let mut r = sim::rng::Rng::new(seed);
    for i in (1..v.len()).rev() {
        v.swap(i, r.below(i as u32 + 1) as usize);
    }
}
