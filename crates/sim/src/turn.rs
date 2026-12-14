//! 回合状态机 —— 四个相位，一条推进规则。
//!
//! ```text
//! Aiming ──开火──> Resolving ──弹丸打完──> Settling ──尘埃落定──> 下一个 Aiming
//!   │                                          ↑                      │
//!   └──────────超时 / 主动结束回合──────────────┘       活着的队伍 ≤ 1 → GameOver
//! ```
//!
//! ## 为什么相位进 `State`
//!
//! §3.6 写过"瞄准阶段服务端不需要 step"。那句话有一个前提没写出来：
//! **回合计时器也要有人推进**。如果计时器在宿主那边，那它就是一个
//! 可以被关掉的东西 —— 本地热座时无所谓，联机时它是一个作弊面
//! （我这边不走时钟，我的回合就不会结束）。
//!
//! 所以计时器在 `State` 里，宿主在瞄准阶段**照样要 step**。
//! §3.6 真正省下的不是调用次数，是**工作量**：一个空转的 tick 是
//! `O(MAX_PROJECTILES)` 次 `alive == 0` 的判断，没有地形操作、没有事件。
//!
//! ## 为什么没有"等待玩家输入"这个相位
//!
//! 因为 `Aiming` 就是它。lockstep 里"等输入"不是模拟的状态，是传输层的
//! 状态（§5.3 的输入延迟窗口）：sim 在第 N tick 收到什么就按什么算，
//! 收不到就按空输入算。把"在等谁"放进 `State` 会让模拟知道网络的事。

use crate::event::{Event, EventKind, EventSink};
use crate::fx::Fx;
use crate::state::State;
use crate::worm::{team_of, MAX_TEAMS, MAX_WORMS};
use bytemuck::{Pod, Zeroable};

/// 弹丸全部消失后，再等多久才换手（tick）。
///
/// 这段时间是给**地形坍塌和掉落**的 —— 爆炸之后虫子还在下落，那时候
/// 换手会让新回合从半空开始。1 秒，经典手感。
pub const SETTLE_TICKS: u32 = 60;

/// `Resolving` 的硬上限（tick）。30 秒。
///
/// 超时**不杀弹丸**，只是让回合继续推进（于是长引信的雷照常飞，并且
/// 照常在下一个回合里炸 —— 那是正确行为，不是 bug）。
///
/// 杀弹丸的闸已经有了（`MAX_SUBSTEPS`、出界、引信），这一道闸守的是
/// 另一件事：**回合不能被一发卡住的炮弹冻住**。两件事分开，于是
/// "炮弹为什么消失了"和"回合为什么不动了"永远是两个不同的诊断。
pub const RESOLVE_MAX_TICKS: u32 = 1800;

/// 开局默认瞄准角：朝右的虫子指右上 45°，朝左的指左上 45°。
///
/// 1024 步整圈，0 = 右、256 = 下、512 = 左、768 = 上（`trig` 的约定）。
pub const AIM_UP_RIGHT: u16 = 896;
pub const AIM_UP_LEFT: u16 = 640;

/// 开局默认力度：半满。`u16` 是 [0,1) 的归一化分数（见 `InputFrame::power`）。
pub const DEFAULT_POWER: u16 = 32768;

/// 回合相位。**数值永不复用、永不重排** —— 录像和 `RenderView` 里存着它们。
#[repr(u8)]
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum TurnPhase {
    /// 当前虫子可以走、可以瞄、可以开火。**唯一接受玩家意图的相位。**
    Aiming = 1,
    /// 已经开火，等弹丸飞完。
    Resolving = 2,
    /// 弹丸打完了，等尘埃落定（掉落、坍塌）。
    Settling = 3,
    /// 一局结束。状态机停在这里，不再换手。
    GameOver = 4,
}

impl TurnPhase {
    /// 字节 → 相位。非法值给 `None`（和 `EventKind::from_u8` 同一条理由：
    /// 这个字节会被宿主读、被录像存，它不一定来自我们）。
    pub const fn from_u8(v: u8) -> Option<TurnPhase> {
        match v {
            1 => Some(TurnPhase::Aiming),
            2 => Some(TurnPhase::Resolving),
            3 => Some(TurnPhase::Settling),
            4 => Some(TurnPhase::GameOver),
            _ => None,
        }
    }

    /// 这个相位接受玩家意图吗。
    ///
    /// 一份定义，因为 `apply_inputs` 的五条臂都要问它。写五遍的话，
    /// 漏掉一遍的那一条臂会变成"弹丸还在飞的时候还能走路"。
    pub const fn accepts_intents(self) -> bool {
        match self {
            TurnPhase::Aiming => true,
            // 没有通配臂：加一个相位时编译器会要求在这里做决定。
            TurnPhase::Resolving | TurnPhase::Settling | TurnPhase::GameOver => false,
        }
    }
}

/// 当前回合。20 字节，进哈希。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Turn {
    /// 当前相位已经过了多少 tick。换相位时归零。
    pub phase_ticks: u32,
    /// 第几个回合。**第一个真正的回合是 1** —— 0 表示"还没开始"，
    /// 于是开局不需要一条特判（见 [`advance_turn`]）。
    pub index: u32,
    /// 瞄准角，1024 步整圈。
    pub aim: u16,
    /// 力度，[0,1) 的归一化分数。量纲在武器的 `max_power` 里。
    pub power: u16,
    /// 当前虫子的**槽位**。队伍 = `slot % MAX_TEAMS`（`team_of`）。
    pub worm: u8,
    /// [`TurnPhase`] 的数值。用 `u8` 而不是枚举：枚举的 `Pod` 不安全。
    pub phase: u8,
    /// 选中的武器槽（`UseItem` 设置）。
    pub weapon: u8,
    /// 这个回合已经开火了。一个回合一发（经典规则）。
    pub fired: u8,
    /// 行走方向：`-1` / `0` / `+1`。
    ///
    /// **它是持续状态，不是一次性事件**：宿主在按下时发一帧 `Move(±1)`，
    /// 松开时发一帧 `Move(0)`。按住期间每 tick 发一帧也能跑，但那是
    /// 60 帧/秒的线上流量换一个零（§5.1：输入帧要省着发）。
    pub walk: i8,
    /// 这个回合已经甩过绳索了（一个回合一次）。换手时归零。
    ///
    /// 原来这个字节是 `_reserved` 的第一个，用法和那里的设想（绳索、已用过的道具）一样。
    pub rope_used: u8,
    /// 将来的回合标志位（已用过的道具）。现在恒为 0,
    /// 而它**已经进了哈希** —— 和 `Worm::status` 同一条（§16.4）。
    pub _reserved: [u8; 2],
}

const _: () = assert!(core::mem::size_of::<Turn>() == 20);

impl Turn {
    #[inline]
    pub const fn phase(&self) -> Option<TurnPhase> {
        TurnPhase::from_u8(self.phase)
    }

    /// 一局结束了吗。宿主用它决定要不要继续 step。
    #[inline]
    pub fn is_over(&self) -> bool {
        self.phase == TurnPhase::GameOver as u8
    }

    /// 这个席位现在能不能操作。
    ///
    /// 两个条件：相位对，并且**席位就是当前虫子的队伍**。
    /// 后者是 §5.4 的"服务端填 slot，客户端不可信"落到 sim 里的那一句 ——
    /// 校验在模拟内部，于是它在每个宿主上都一样，而不是每个宿主写一遍。
    #[inline]
    pub fn accepts_from(&self, slot: u8) -> bool {
        match self.phase() {
            Some(p) if p.accepts_intents() => slot == team_of(self.worm as usize),
            _ => false,
        }
    }
}

/// 有活虫的队伍位掩码（第 `t` 位 = 队伍 `t` 还有虫子）。
///
/// 返回掩码而不是计数：胜负判定既要知道"剩几队"又要知道"剩的是哪队"，
/// 而从掩码能得到两者。两个函数各扫一遍的话，它们哪天不一致的症状是
/// "宣布了一个已经全灭的队伍获胜"。
pub fn alive_teams(s: &State) -> u8 {
    let mut mask = 0u8;
    for (i, w) in s.worms.iter().enumerate() {
        if w.alive != 0 {
            mask |= 1 << team_of(i);
        }
    }
    mask
}

/// 从 `from` 槽位开始往后数（含 `from`）的第一只活虫。全灭给 `None`。
fn next_alive(s: &State, from: usize) -> Option<usize> {
    for d in 0..MAX_WORMS {
        let i = (from + d) % MAX_WORMS;
        if s.worms[i].alive != 0 {
            return Some(i);
        }
    }
    None
}

/// 换手。**胜负判定只在这里做，没有第二处。**
///
/// 推进规则只有一条："从当前槽位往后数的第一只活虫"。它自动做到了
/// 队伍轮转、队内轮转、跳过死虫、跳过空队 —— 因为槽位是交错排的
/// （`team_of` 的注释）。
///
/// ## 开局走的是同一条路径
///
/// `place_worms` 把状态留成 `Settling` / `worm = MAX_WORMS - 1` /
/// `index = 0`，于是第一次 `sim_step` 就落进这里，绕回槽 0 并发出
/// `TurnBegan` —— **开局不是一个特例**。顺带：只有一支队伍的布局会在
/// 这同一条路径上立刻发出 `GameOver`，不需要任何额外的检查。
pub fn advance_turn(s: &mut State, out: &mut EventSink) {
    let prev = s.turn.worm as usize;

    // index == 0 表示"还没有过任何回合"，那时没有回合可以结束。
    if s.turn.index > 0 {
        let pos = s.worms[prev].centre_fx();
        out.push(Event::new(
            EventKind::TurnEnded,
            prev,
            pos,
            s.turn.index as i32,
        ));
    }

    let mask = alive_teams(s);
    if mask.count_ones() <= 1 {
        // 1 队 = 它赢；0 队 = 同归于尽（最后一发炸死了双方），平局。
        let winner = if mask == 0 {
            -1
        } else {
            mask.trailing_zeros() as i32
        };
        s.turn.phase = TurnPhase::GameOver as u8;
        s.turn.phase_ticks = 0;
        s.turn.walk = 0;
        out.push(Event::new(
            EventKind::GameOver,
            Event::NO_SLOT as usize,
            s.worms[prev].centre_fx(),
            winner,
        ));
        return;
    }

    // mask 有至少两队 → 一定存在活虫，`next_alive` 不会给 None。
    // 但不 unwrap：§5.4 的那条规矩是"非法值给一个定义好的结果"，
    // 而这里定义好的结果是"维持原样"。unwrap 换来的只是一次崩溃。
    let next = match next_alive(s, (prev + 1) % MAX_WORMS) {
        Some(i) => i,
        None => return,
    };

    let facing = s.worms[next].facing;
    s.turn = Turn {
        phase_ticks: 0,
        index: s.turn.index + 1,
        aim: if facing < 0 {
            AIM_UP_LEFT
        } else {
            AIM_UP_RIGHT
        },
        power: DEFAULT_POWER,
        worm: next as u8,
        phase: TurnPhase::Aiming as u8,
        // 武器回到 0 号：换手时保留上一个人的选择会让"我选的武器变了"
        // 成为一个和回合顺序耦合的谜。
        weapon: 0,
        fired: 0,
        walk: 0,
        rope_used: 0,
        _reserved: [0; 2],
    };

    // 每回合重抽风（经典行为）。
    //
    // 这也是 `State::rng` 的**第一个消费者**。在此之前 `rng` 是一个
    // 进了哈希但没人读的字段 —— 而一个没人读的字段测不出自己是不是
    // 确定的：12 格矩阵全绿只说明"大家都没用它"。
    //
    // 抽一次、恰好一次，在换手这个唯一的地方。随机数的调用次数一旦
    // 和分支有关（比如"有虫子死了就多抽一次"），两边的 rng 序列就会
    // 在第一次分歧之后**永久**错开，而那种不同步的症状是"过了一会儿
    // 大家的风向不一样了"。
    let w = s.wind_max.abs().to_bits();
    s.wind = Fx::from_bits(s.rng.range(-w, w));

    let pos = s.worms[next].centre_fx();
    out.push(Event::new(
        EventKind::TurnBegan,
        next,
        pos,
        s.turn.index as i32,
    ));
}

/// 相位推进。`sim_step` 的最后一步 —— 在虫子和弹丸都动过之后。
///
/// 顺序是刻意的：这个函数读的是"弹丸还剩几个""还有虫子在掉吗"，
/// 而那两个答案必须是**这一 tick 之后**的，不是之前的。
pub fn step_turn(s: &mut State, out: &mut EventSink) {
    s.turn.phase_ticks += 1;

    match s.turn.phase() {
        Some(TurnPhase::Aiming) => {
            if s.turn.fired != 0 {
                s.turn.phase = TurnPhase::Resolving as u8;
                s.turn.phase_ticks = 0;
                s.turn.walk = 0;
            } else if s.worms[s.turn.worm as usize].alive == 0 {
                // 当前虫子死了（地板被挖穿、掉出世界、上一发的余波）——
                // 回合立刻结束。经典行为，但它在这里**不只是手感**：
                //
                // 一个死了的虫子没有任何办法结束自己的回合，而胜负判定
                // 只在 `advance_turn` 里（刻意的，见那里的注释）。于是
                // 少了这一条、并且 `turn_ticks == 0`（不限时）的时候，
                // 全灭之后这一局会**永久停在瞄准相位** —— 不崩溃、不报错、
                // 哈希照样稳定。
                //
                // 发现它的是 `tests/turn.rs::falling_out_of_the_world_kills_outright`
                // 里顺手加的那句"顺带：全灭之后该判平局"。
                s.turn.phase = TurnPhase::Settling as u8;
                s.turn.phase_ticks = 0;
                s.turn.walk = 0;
            } else if s.turn_ticks != 0 && s.turn.phase_ticks >= s.turn_ticks {
                // 超时 = 这个回合白瞎了。直接进 Settling 而不是立刻换手，
                // 于是"回合结束"只有一条路径（经过 Settling），
                // 而不是"主动结束走一条、超时走另一条"。
                s.turn.phase = TurnPhase::Settling as u8;
                s.turn.phase_ticks = 0;
                s.turn.walk = 0;
            }
        }
        Some(TurnPhase::Resolving) => {
            if s.proj_count == 0 || s.turn.phase_ticks >= RESOLVE_MAX_TICKS {
                s.turn.phase = TurnPhase::Settling as u8;
                s.turn.phase_ticks = 0;
            }
        }
        Some(TurnPhase::Settling) => {
            // 三个条件缺一不可：时间到、没有弹丸在飞、没有虫子在掉。
            // 后两个是**有界**的（弹丸有出界和子步闸，下落有世界底边），
            // 所以这里不会死等 —— 这是 `turn_advances_eventually`
            // 那条不变量的依据。
            let settled = s.turn.phase_ticks >= SETTLE_TICKS
                && s.proj_count == 0
                && !s
                    .worms
                    .iter()
                    .any(|w| w.alive != 0 && (w.falling != 0 || w.flying != 0));
            if settled {
                advance_turn(s, out);
            }
        }
        // GameOver：只有 `phase_ticks` 继续涨（宿主可以拿它做结算动画的
        // 计时），状态机不再推进。
        Some(TurnPhase::GameOver) => {}
        // 相位字节非法 —— 只可能是宿主把一块没 `init` 过的内存交了进来。
        // 不 panic，而是**修好它**并让一局重新开始：下一 tick 会从
        // Settling 落进 advance_turn。静默修复在这里是对的，因为
        // 这条分支的另一个选择是无限停摆，而那个更难诊断。
        None => {
            s.turn.phase = TurnPhase::Settling as u8;
            s.turn.phase_ticks = SETTLE_TICKS;
        }
    }
}

/// 队伍数上限和位掩码宽度的关系：`alive_teams` 返回 `u8`。
const _: () = assert!(MAX_TEAMS <= 8);
