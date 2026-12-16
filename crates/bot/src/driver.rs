//! 无头驱动：让若干个 bot 把一局打完，并记下**权威输入日志**。
//!
//! 这一份是 `bot-match` 和 `tests/bot.rs` **共用的**。两份的话，
//! "bot 打得过基线"和"bot 的那一局能原样放回来"会在两个不同的东西上
//! 成立，而那时哪一条都不说明什么。
//!
//! ## 它和 `replay` 的关系
//!
//! 开局走 [`sim::replay::open`]（和 golden 场景、`sim-dev` 的窗口、
//! 12 格矩阵同一条路），每 tick 把 bot 吐出的意图**打上此刻的 tick**
//! 追加进日志，再喂给 `sim_step`。于是跑完手里那份 `log` 就是这一局的
//! 权威输入日志 —— 拿它去 [`sim::replay::record`] / [`sim::replay::replay`]
//! 必须得到同一个哈希（原则二那道闸）。
//!
//! 打 tick 这一步在驱动里，不在 [`crate::decide`] 里：bot 不猜 tick
//! （见 `decide` 的注释），而本机驱动知道此刻是哪个 tick。联机下这件事
//! 归服务端（§5.2）。
//!
//! 一个着法可以是两步的（先跳 / 走，落稳之后再开火，见 [`crate::Prelude`]）：
//! 每一步都是一次 [`crate::decide`]，各自打上它那一刻的 tick。走路那一步带一帧
//! "将来才生效"的松开 —— 它进日志，但等它的 tick 到了才喂给 sim（和
//! [`sim::replay::drive`] 同一条规则）。

use bytemuck::zeroed_box;

use sim::event::EventKind;
use sim::hash::hash_state;
use sim::input::InputFrame;
use sim::state::SimSpec;
use sim::undo::UndoLog;
use sim::worm::MAX_TEAMS;
use sim::{replay, sim_step, EventSink, Scratch, State};

use crate::{
    baseline_intents, decide, is_prelude_start, is_rope, is_swing, Arena, BotConfig, BotMemory,
};

/// 一个席位由谁来打。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Seat {
    Bot(BotConfig),
    /// 固定角度 + 默认力度（[`baseline_intents`]）。
    ///
    /// 它存在的唯一目的是当参照物：上面那六条闸，一个"永远不开火"的 bot
    /// 全都能过。只有"打得过这个"说得出 bot 在下棋。
    Baseline,
}

/// 一局的结果。
#[derive(Clone, Debug)]
pub struct Outcome {
    /// 权威输入日志，tick 已打好。
    pub log: Vec<InputFrame>,
    /// 终局 `hash_state`。
    pub hash: u64,
    pub ticks: u32,
    pub turns: u32,
    /// 每队**挨了**多少伤害。谁打的不用猜 —— 两队局里"对手挨的"就是
    /// "我打出的"，而事件里没有"谁打的"这个字段（`Event` 的 `slot` 是
    /// 受害者）。
    pub damage_taken: [i32; MAX_TEAMS],
    /// 每队有几只虫子淹死了（死因 `DEATH_WATER`，别的死法不算）。
    ///
    /// 淹死在 [`Self::damage_taken`] 里已经是"挨了剩下的全部血"，这里单独数，
    /// 是因为位置价值防的就是这一种死：`bot-match` 用它判断一组图上"站在
    /// 水边"到底有没有代价 —— 没有虫子淹死的图，量不出位置价值的好坏。
    pub drowned: [u32; MAX_TEAMS],
    /// 获胜队伍，`-1` = 打到上限还没结束。
    pub winner: i32,
    pub nodes: u32,
    pub unknown: u32,
    pub tiles_peak: u32,
    /// bot 一共先动了几步（发出前奏帧的决策次数，按席位合计）。
    pub preludes: u32,
    /// 其中甩了几次绳（[`crate::is_rope`]，按席位合计）。
    ///
    /// 数的是"选了绳索"，不是"钩住了"：后者要放一遍日志数事件
    /// （`tests/bot.rs::ropes_thrown`）。随机地图上绳索多久被选一次，看这个数就够。
    pub ropes: u32,
    /// 其中几次是荡 + 松手（[`crate::is_swing`]，按席位合计）—— [`Self::ropes`] 的一部分。
    pub swings: u32,
    /// 其中有几次决策是**主动结束回合**（[`crate::Report::passed`]，按席位合计）：
    /// 动过之后一炮都不值得开，bot 发的是 `EndTurn` 而不是开火。
    pub passes: u32,
}

/// 把一局打完。
///
/// 缓冲在这里分配（`State` + `UndoLog` 一共约 1 MB，全走
/// `zeroed_box` —— `Box::new(T::zeroed())` 会先在栈上造一份，而 wasm 的
/// 默认栈只有 1 MB）。这是宿主侧代码，不在确定性边界里。
pub fn play(spec: &SimSpec, map_seed: u64, seats: &[Seat], max_ticks: u32) -> Outcome {
    let mut state = zeroed_box::<State>();
    replay::open(&mut state, spec, map_seed);
    play_from(state, seats, max_ticks)
}

/// 开局，但水面换一条线：默认内容，只改 `water_y`。
///
/// 等价于一份只写了 `water_y = N` 的规则文件 —— 所以走
/// [`sim::replay::open_with_content`]，内容照常先验，越界的线（`< 0` 或者
/// `>= WORLD_H`）是 `Err`。`0` 在规则表里是合法的，意思是"没有水"；要一条真的
/// 水面，调用方自己拒它。图上没有水的话这条线也不起作用
/// （[`State::water_level`] 还是 0），调用方自己选有水的图。
///
/// 摆位不看水面（[`State::place_worms`] 只读地形），所以这个开局和 [`play`] 的
/// 开局是同一张图、同一个摆位，只是虫子离水更近了。`bot-match --water-y` 用它
/// 量"位置价值在水边值不值"：默认的岛屿图上最低的地离水面也有 44 行，
/// 位置价值里最大的那一项只在 44..96 行之间变，只能当个平局裁决。
///
/// 返回的开局交给 [`play_from`]；查日志用 [`replayed_hash`]（这里没有
/// "地图种子 ⇒ 开局"那层关系，[`replay_log`] 的头部校验走不了）。
pub fn open_water(
    spec: &SimSpec,
    map_seed: u64,
    water_y: i32,
) -> Result<Box<State>, sim::content::ContentError> {
    let mut content = sim::content::Content::default_content();
    content.rules.water_y = water_y;
    let mut state = zeroed_box::<State>();
    sim::replay::open_with_content(&mut state, spec, map_seed, &content)?;
    Ok(state)
}

/// 从一个**已经摆好的局面**开打（手搭的场景走这里，[`play`] 最后也走这里）。
///
/// 调用方交出这个局面的所有权；想留一份开局的，自己再搭一份 —— `State`
/// 是 531 KB，这里不替调用方拷贝。
pub fn play_from(state: Box<State>, seats: &[Seat], max_ticks: u32) -> Outcome {
    let mut state = state;
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    let mut undo = zeroed_box::<UndoLog>();

    let mut out = Outcome {
        log: Vec::new(),
        hash: 0,
        ticks: 0,
        turns: 0,
        damage_taken: [0; MAX_TEAMS],
        drowned: [0; MAX_TEAMS],
        winner: -1,
        nodes: 0,
        unknown: 0,
        tiles_peak: 0,
        preludes: 0,
        ropes: 0,
        swings: 0,
        passes: 0,
    };

    // 一个回合的"最后一步"（开火，或者保底着法）发出去了没有。它发出去了
    // 这个回合就不再想：想一次就够 —— 要么开了火（相位离开 `Aiming`），
    // 要么这个局面它打不出去，后者再想 1800 遍也是同一个答案，而每遍都是
    // 几百次推演。
    //
    // **前奏不算最后一步**：发完它虫子还在飞，落稳之后要再想一次才开火。
    // 中间那几十个 tick `decide` 照样每 tick 被调用，它自己认得"还在前奏里"
    // 并且一帧不发（见 [`crate::mid_prelude`]）。
    let mut final_sent: Option<u32> = None;
    let mut mem = [BotMemory::default(); MAX_TEAMS];
    let mut frames: Vec<InputFrame> = Vec::new();
    // 这一个 tick 真正要喂给 sim 的那几帧。
    let mut now: Vec<InputFrame> = Vec::new();
    // 已经打进日志、但 tick 还没到的帧（走路"松开"那一帧）。**记进日志不等于喂过**：
    // 它得留在这里等，不然到了 tick 31 没有人记得它，虫子就一直走下去。
    let mut pending: Vec<InputFrame> = Vec::new();
    let mut over = false;

    while state.tick < max_ticks && !over {
        frames.clear();
        let turn_index = state.turn.index;
        if final_sent != Some(turn_index) {
            if let Some(seat) = (0..seats.len() as u8).find(|&s| state.turn.accepts_from(s)) {
                let mut prelude = false;
                match seats[seat as usize] {
                    Seat::Bot(cfg) => {
                        let mut arena =
                            Arena::new(&mut state, &mut scratch, &mut events, &mut undo, seat);
                        let rep = decide(&mut arena, &cfg, &mut mem[seat as usize], &mut frames);
                        out.nodes += rep.nodes;
                        out.unknown += rep.unknown;
                        out.tiles_peak = out.tiles_peak.max(rep.tiles_peak);
                        prelude = rep.prelude;
                        out.preludes += u32::from(prelude);
                        out.ropes += u32::from(is_rope(&rep));
                        out.swings += u32::from(is_swing(&rep));
                        out.passes += u32::from(rep.passed);
                    }
                    Seat::Baseline => baseline_intents(&state, seat, &mut frames),
                }
                // `decide` 吐出来的帧 `tick` 是**相对此刻的偏移**：0 = 现在，
                // 走路"松开"那一帧是 k（它不猜 tick，和以前一样）。这里把它
                // 变成绝对的 tick，然后同一批字节既进日志又进 sim ——
                // 一份数据两个消费者，于是日志不可能和真跑的那一局不同。
                for f in frames.iter_mut() {
                    f.tick += state.tick;
                }
                out.log.extend_from_slice(&frames);
                if !frames.is_empty() && !prelude {
                    final_sent = Some(turn_index);
                }
                pending.extend_from_slice(&frames);
            }
        }

        events.clear();
        // **只把 tick 等于此刻的帧喂给 sim**，其余的留着 —— 和录像重放
        // （`replay::drive`）是同一条规则，于是带前奏的日志放回来还是同一局。
        // 帧是按 tick 递增攒下来的：走路期间 bot 不决策（`mid_prelude`），
        // 所以后一批不可能比前一批更早。
        let n = pending.iter().take_while(|f| f.tick == state.tick).count();
        now.extend_from_slice(&pending[..n]);
        pending.drain(..n);
        sim_step(&mut state, &mut scratch, &now, &mut events);
        now.clear();

        for e in events.as_slice() {
            match EventKind::from_u8(e.kind) {
                Some(EventKind::TurnBegan) => out.turns += 1,
                Some(EventKind::WormDamaged) => {
                    let slot = e.slot as usize;
                    if slot < sim::worm::MAX_WORMS {
                        let t = sim::worm::team_of(slot) as usize;
                        out.damage_taken[t] = out.damage_taken[t].saturating_add(e.param);
                    }
                }
                Some(EventKind::WormDied) => {
                    let slot = e.slot as usize;
                    if e.param == sim::worm::DEATH_WATER && slot < sim::worm::MAX_WORMS {
                        out.drowned[sim::worm::team_of(slot) as usize] += 1;
                    }
                }
                Some(EventKind::GameOver) => {
                    out.winner = e.param;
                    over = true;
                }
                _ => {}
            }
        }
    }

    out.ticks = state.tick;
    out.hash = hash_state(&state);
    out
}

/// 把一局的日志从头放一遍，数**每个回合**里 bot 动了几次（下标 = 回合号，
/// 和 `State::turn.index` 同一个编号）。
///
/// "动了一次" = [`is_prelude_start`]：一帧 `Jump`、按下方向键，或者选了绳索。
/// 松开那一帧不算。这是"一个回合最多动一次"那条闸的量具 —— 数的是**真的喂进
/// sim 的那一份日志**，不是 bot 自己说它发了什么。
pub fn preludes_per_turn(start: &State, out: &Outcome) -> Vec<u32> {
    let mut state = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *state).copy_from_slice(bytemuck::bytes_of(start));
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    let mut counts: Vec<u32> = Vec::new();
    let mut cursor = 0;

    while state.tick < out.ticks {
        // 回合号和帧都取**走这一步之前**的：一帧属于它被喂进去的那一刻。
        let t = state.tick;
        let turn = state.turn.index as usize;
        // 喂法照 `replay::drive`：一个 tick 一个 tick 地推进，只认 tick 对得上的帧。
        replay::drive(&mut state, &mut scratch, &mut events, &out.log, t + 1);
        while cursor < out.log.len() && out.log[cursor].tick == t {
            if is_prelude_start(&out.log[cursor], &state) {
                if counts.len() <= turn {
                    counts.resize(turn + 1, 0);
                }
                counts[turn] += 1;
            }
            cursor += 1;
        }
    }
    counts
}

/// 从这只虫子**现在站的地方**出发，要靠什么才打得到人（[`reach`]）。
///
/// 按代价从小到大问：站着不动、先跳或走一步、先甩一根绳。先问到的那一类就是答案，
/// 所以"动一步就够"的位置不会因为绳索也到得了而算成绳索那一类。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Reach {
    /// 站着不动就有一炮伤得到人。
    Standing,
    /// 站着打不到；跳一下或者走一步之后能。
    ByMoving,
    /// 跳、走都打不到；甩一根绳到别处之后能。武器表里没有绳索时不会有这一类。
    OnlyByRope,
    /// 怎么都打不到。
    Nothing,
}

/// 替席位 `seat` 问一句 [`Reach`]：它现在站的地方，是被墙封死了，还是只是要走一步。
///
/// 同一个局面搜三遍，每一遍都只问**伤害**：位置价值（[`BotConfig::position_weight`]）
/// 和对手的应着（[`BotConfig::reply`]）关掉 —— "够不够得着"是地形的事，
/// "够着了划不划算"不是。预算和网格照 `cfg`。
///
/// 绳索那一遍**不看 `cfg.rope`**：问的是"要是有绳索呢"，而不是"这个 bot 带了绳索
/// 没有"。带没带，看一局的日志（[`turn_starts`]）。
///
/// "打得到" = 那一遍里最好的一炮伤害得分 > 0（[`crate::Report::best`]）。一炮都
/// 没伤到人的位置，按这里的说法就是封死的 —— 哪怕 bot 照旧会朝那儿白打一炮
/// （它能炸地形，见 [`crate::Report::passed`]）。
pub fn reach(state: &State, seat: u8, cfg: &BotConfig) -> Reach {
    // 拷一份：`decide` 要 `&mut State`（它回来时逐字节没变，但签名上要可变借用）。
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(state));
    let (mut sc, mut ev, mut undo) = (
        zeroed_box::<Scratch>(),
        zeroed_box::<EventSink>(),
        zeroed_box::<UndoLog>(),
    );

    /// 站着打（`preludes` 关），或者先动一步（开；`rope` 决定动的那一步里有没有绳索）
    /// 时，最好的一炮伤得到人吗。
    fn hits(
        st: &mut State,
        sc: &mut Scratch,
        ev: &mut EventSink,
        undo: &mut UndoLog,
        seat: u8,
        cfg: &BotConfig,
        (preludes, rope): (bool, bool),
    ) -> bool {
        let cfg = BotConfig {
            preludes,
            rope,
            reply: false,
            position_weight: 0,
            ..*cfg
        };
        let mut arena = Arena::new(st, sc, ev, undo, seat);
        let rep = decide(&mut arena, &cfg, &mut BotMemory::default(), &mut Vec::new());
        rep.best.is_some_and(|d| d > 0)
    }

    if hits(
        &mut st,
        &mut sc,
        &mut ev,
        &mut undo,
        seat,
        cfg,
        (false, false),
    ) {
        Reach::Standing
    } else if hits(
        &mut st,
        &mut sc,
        &mut ev,
        &mut undo,
        seat,
        cfg,
        (true, false),
    ) {
        Reach::ByMoving
    } else if hits(
        &mut st,
        &mut sc,
        &mut ev,
        &mut undo,
        seat,
        cfg,
        (true, true),
    ) {
        Reach::OnlyByRope
    } else {
        Reach::Nothing
    }
}

/// bot 在一个回合**开始**时面对的那个局面，和它的第一步。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub struct TurnStart {
    pub reach: Reach,
    /// 它这一批帧里有"选绳索"那一帧（绳索前奏的开头，见 [`crate::is_prelude_start`]）。
    pub roped: bool,
}

/// 几次 [`TurnStart`] 按 [`Reach`] 分类的合计（[`Walled::of`]）。
#[derive(Copy, Clone, PartialEq, Eq, Debug, Default)]
pub struct Walled {
    /// 一共数了几次回合开始的决策。
    pub decisions: u32,
    pub standing: u32,
    pub by_moving: u32,
    pub only_by_rope: u32,
    pub nothing: u32,
    /// 其中第一步就是绳索的次数（不管分类）。
    pub roped: u32,
    /// 其中"只有绳索打得到"的位置上第一步真是绳索的次数。
    pub roped_only_by_rope: u32,
}

impl Walled {
    pub fn of(starts: &[TurnStart]) -> Walled {
        let mut w = Walled::default();
        for s in starts {
            w.add(*s);
        }
        w
    }

    pub fn add(&mut self, s: TurnStart) {
        self.decisions += 1;
        match s.reach {
            Reach::Standing => self.standing += 1,
            Reach::ByMoving => self.by_moving += 1,
            Reach::OnlyByRope => {
                self.only_by_rope += 1;
                self.roped_only_by_rope += u32::from(s.roped);
            }
            Reach::Nothing => self.nothing += 1,
        }
        self.roped += u32::from(s.roped);
    }
}

/// 把一局的日志从头放一遍，记下每个 bot 席位**每个回合开始的那次决策**
/// （[`TurnStart`]）：那一刻它站的地方靠什么才打得到人（[`reach`]），
/// 以及它发的第一批帧是不是绳索。
///
/// 一个回合里 bot 可以决策两次（先动一步，落稳之后再开火，见 [`crate::Prelude`]）；
/// 这里只数第一次 —— "地图把它放在了哪儿、第一步该不该是绳索"问的就是它，
/// 第二次是在它自己挑的落点上。数的是**真的喂进 sim 的那一份日志**，不是 bot
/// 自己说它发了什么；分类的是喂进去**之前**的局面，也就是 bot 当时看着的那一份
/// （照 [`preludes_per_turn`] 的走法）。
///
/// 基线席位（[`Seat::Baseline`]）不算：它不挑位置，也从来不动。
pub fn turn_starts(start: &State, out: &Outcome, seats: &[Seat]) -> Vec<TurnStart> {
    let mut state = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *state).copy_from_slice(bytemuck::bytes_of(start));
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    // 每个席位上一次是在哪个回合里发过帧：同一个回合里的第二批是落稳之后的那次。
    let mut decided_in: Vec<Option<u32>> = vec![None; seats.len()];
    let mut starts = Vec::new();
    let mut cursor = 0;

    while state.tick < out.ticks {
        let t = state.tick;
        let turn = state.turn.index;
        let n = out.log[cursor..].iter().take_while(|f| f.tick == t).count();
        for (seat, s) in seats.iter().enumerate() {
            let Seat::Bot(cfg) = s else { continue };
            let mine = || {
                out.log[cursor..cursor + n]
                    .iter()
                    .filter(|f| f.slot as usize == seat)
            };
            if mine().next().is_none() || decided_in[seat] == Some(turn) {
                continue;
            }
            decided_in[seat] = Some(turn);
            let roped = mine().any(|f| {
                f.kind() == Some(sim::IntentKind::UseItem) && state.weapons.get(f.weapon).rope()
            });
            starts.push(TurnStart {
                reach: reach(&state, seat as u8, cfg),
                roped,
            });
        }
        replay::drive(&mut state, &mut scratch, &mut events, &out.log, t + 1);
        cursor += n;
    }
    starts
}

/// 把 [`play`] 吐出的日志原样放回来，返回终局哈希。
///
/// 两步，因为它们问的不是同一件事：
///
/// 1. [`sim::replay::record`] —— 把日志从干净的开局再跑一遍。期望答案是
///    **它自己跑出来的**，所以这一步验的是"这份日志蕴含那一局"。
/// 2. [`sim::replay::replay`] —— 带上头部的三个哈希走**读侧**，于是
///    内容版本、地图、物理三道校验都真的执行过。
///
/// 两步的哈希和 [`Outcome::hash`] 必须三者相同。
pub fn replay_log(spec: &SimSpec, map_seed: u64, out: &Outcome) -> (u64, Result<u64, String>) {
    let mut state = zeroed_box::<State>();
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();

    let h = replay::ReplayHeader::record(
        spec,
        map_seed,
        &out.log,
        out.ticks,
        &mut state,
        &mut scratch,
        &mut events,
    );
    let recorded = h.expected_hash;

    let played = replay::replay(&h, &out.log, &mut state, &mut scratch, &mut events)
        .map_err(|e| format!("{e:?}"));
    (recorded, played)
}

/// 把一局的日志从 `start` 开头放一遍，返回终局哈希。
///
/// 给**没有地图种子**的开局用：手搭的场景，以及 `bot-match` 抬高水面的那些局
/// （它们的开局不是 `spec` + 种子的函数）。走不了 [`sim::replay::replay`] 那条
/// 带着头部三道校验的路；但喂帧的是同一个 [`sim::replay::drive`] —— 将来才生效的
/// 帧（走路松开那一帧）在这里也是等它的 tick 到了才喂。
pub fn replayed_hash(start: &State, out: &Outcome) -> u64 {
    let mut state = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *state).copy_from_slice(bytemuck::bytes_of(start));
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    replay::drive(&mut state, &mut scratch, &mut events, &out.log, out.ticks);
    hash_state(&state)
}
