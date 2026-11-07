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

use bytemuck::zeroed_box;

use sim::event::EventKind;
use sim::hash::hash_state;
use sim::input::InputFrame;
use sim::state::SimSpec;
use sim::undo::UndoLog;
use sim::worm::MAX_TEAMS;
use sim::{replay, sim_step, EventSink, Scratch, State};

use crate::{baseline_intents, decide, Arena, BotConfig};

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
    /// 获胜队伍，`-1` = 打到上限还没结束。
    pub winner: i32,
    pub nodes: u32,
    pub unknown: u32,
    pub tiles_peak: u32,
}

/// 把一局打完。
///
/// 缓冲在这里分配（`State` + `UndoLog` 一共约 1 MB，全走
/// `zeroed_box` —— `Box::new(T::zeroed())` 会先在栈上造一份，而 wasm 的
/// 默认栈只有 1 MB）。这是宿主侧代码，不在确定性边界里。
pub fn play(spec: &SimSpec, map_seed: u64, seats: &[Seat], max_ticks: u32) -> Outcome {
    let mut state = zeroed_box::<State>();
    let mut scratch = zeroed_box::<Scratch>();
    let mut events = zeroed_box::<EventSink>();
    let mut undo = zeroed_box::<UndoLog>();

    replay::open(&mut state, spec, map_seed);

    let mut out = Outcome {
        log: Vec::new(),
        hash: 0,
        ticks: 0,
        turns: 0,
        damage_taken: [0; MAX_TEAMS],
        winner: -1,
        nodes: 0,
        unknown: 0,
        tiles_peak: 0,
    };

    // 一个回合只想一次。想一次就够：第一次 `decide` 要么开了火
    // （相位离开 `Aiming`），要么这个局面它打不出去 —— 后者再想 1800 遍
    // 也是同一个答案，而每遍都是几百次推演。
    let mut decided: Option<u32> = None;
    let mut frames: Vec<InputFrame> = Vec::new();
    let mut over = false;

    while state.tick < max_ticks && !over {
        frames.clear();
        let turn_index = state.turn.index;
        if decided != Some(turn_index) {
            if let Some(seat) = (0..seats.len() as u8).find(|&s| state.turn.accepts_from(s)) {
                match seats[seat as usize] {
                    Seat::Bot(cfg) => {
                        let mut arena =
                            Arena::new(&mut state, &mut scratch, &mut events, &mut undo, seat);
                        let rep = decide(&mut arena, &cfg, &mut frames);
                        out.nodes += rep.nodes;
                        out.unknown += rep.unknown;
                        out.tiles_peak = out.tiles_peak.max(rep.tiles_peak);
                    }
                    Seat::Baseline => baseline_intents(&state, seat, &mut frames),
                }
                if !frames.is_empty() {
                    decided = Some(turn_index);
                }
                // 打上此刻的 tick，然后同一批字节既进日志又进 sim ——
                // 一份数据两个消费者，于是日志不可能和真跑的那一局不同。
                for f in frames.iter_mut() {
                    f.tick = state.tick;
                }
                out.log.extend_from_slice(&frames);
            }
        }

        events.clear();
        sim_step(&mut state, &mut scratch, &frames, &mut events);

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
