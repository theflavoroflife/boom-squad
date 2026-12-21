//! 替一个席位想的 bot，**带记忆、带场地**：宿主每个 tick 调一次 [`Thinker::think`]，
//! 拿回这一 tick 该喂给 sim 的帧。
//!
//! 它是给"本地一局"用的（Unity 壳里的热座、将来的单机 AI）：没有服务端、没有提前量，
//! "现在"就是现在。联机的那个 bot（`bot-seat`）不走这里 —— 它的帧要盖上够远的 tick，
//! 想的时间要从提前量里扣，见那边的 `LEAD_TICKS`。
//!
//! ## 和 `driver::play_from` 的关系
//!
//! 那边的主循环和这里是同一套编排：一个回合的"最后一步"（开火 / 结束回合）发出去之后这个
//! 回合不再想；前奏不算最后一步，虫子落稳之后要再想一次；走路那一步的"松开"帧带着将来的
//! tick，**到了它的 tick 才喂**（`sim::replay::drive` 同一条规则）。那边是量具（一局打完、
//! 记账），这边是宿主手里的对象。两处等不等价由下面那条测试钉着：同一个开局、同一份配置，
//! 两个 `Thinker` 打出来的局和 `driver` 的哈希、日志逐字节相同。
//!
//! ## 这一局不在它手里
//!
//! `think` 拿的是宿主的 `&State`：它把那 531 KB 拷进自己的场地再推演（`bot-seat` 同一条：
//! 权威副本不许被 bot 改，这件事由借用检查管，不靠自觉）。宿主原来的那份一个字节都不动。

use bytemuck::zeroed_box;

use sim::input::InputFrame;
use sim::{EventSink, Scratch, State, UndoLog};

use crate::{decide, Arena, BotConfig, BotMemory, Report};

/// 替 `seat` 想的 bot，带它的推演场地和记忆。
pub struct Thinker {
    seat: u8,
    cfg: BotConfig,
    mem: BotMemory,
    /// 这一回合的最后一步发出去了没有（`driver::play_from` 的 `final_sent`）。
    final_sent: Option<u32>,
    // 四块缓冲全走 `zeroed_box`（`driver::play_from` 那段注释）：`Box::new(T::zeroed())`
    // 会先在栈上造一份 531 KB。
    state: Box<State>,
    scratch: Box<Scratch>,
    events: Box<EventSink>,
    undo: Box<UndoLog>,
    frames: Vec<InputFrame>,
    /// 已经想出来、tick 还没到的帧（走路那一步的"松开"）。
    pending: Vec<InputFrame>,
    decisions: u32,
}

impl Thinker {
    pub fn new(seat: u8, cfg: BotConfig) -> Thinker {
        Thinker {
            seat,
            cfg,
            mem: BotMemory::default(),
            final_sent: None,
            state: zeroed_box::<State>(),
            scratch: zeroed_box::<Scratch>(),
            events: zeroed_box::<EventSink>(),
            undo: zeroed_box::<UndoLog>(),
            frames: Vec::new(),
            pending: Vec::new(),
            decisions: 0,
        }
    }

    pub fn seat(&self) -> u8 {
        self.seat
    }

    /// 到目前为止真的想过几次（轮不到 / 这个回合发过了 / 还在前奏里都不算）。
    pub fn decisions(&self) -> u32 {
        self.decisions
    }

    /// 下一次 [`think`](Self::think) 会不会去想：轮到它、而且这个回合的最后一步还没发出去。
    /// 宿主用它把想的那几步交给工作线程（零点几秒），其余的 tick 在主线程调 `think` 只拿
    /// 到期的帧（几微秒）。`think` 自己也问这一句。
    pub fn wants_think(&self, state: &State) -> bool {
        self.final_sent != Some(state.turn.index) && state.turn.accepts_from(self.seat)
    }

    /// 想一步。返回这一步的 `Report`；`None` = 这一 tick 没想（轮不到它、这个回合的最后一步
    /// 已经发过了、或者它还在前奏里 —— `decide` 自己认得最后那种）。**无论想没想**，到期的
    /// 挂起帧都会追加进 `due`（走路那一步的"松开"），所以宿主每个 tick 都要调它、把 `due` 喂给 sim。
    ///
    /// `decide` 吐出来的帧 `tick` 是相对此刻的偏移，这里加上 `state.tick` 变成绝对的 —— 和
    /// `driver::play_from` 同一句。宿主的 `state` 只读。
    pub fn think(&mut self, state: &State, due: &mut Vec<InputFrame>) -> Option<Report> {
        self.frames.clear();
        let turn = state.turn.index;
        let mut rep = None;
        if self.wants_think(state) {
            *self.state = *state;
            let mut arena = Arena::new(
                &mut self.state,
                &mut self.scratch,
                &mut self.events,
                &mut self.undo,
                self.seat,
            );
            let r = decide(&mut arena, &self.cfg, &mut self.mem, &mut self.frames);
            if !self.frames.is_empty() && !r.prelude {
                self.final_sent = Some(turn);
            }
            for f in &mut self.frames {
                f.tick += state.tick;
            }
            self.pending.extend_from_slice(&self.frames);
            // 还在前奏里：`decide` 一开始就回来了（没搜、没发）。对宿主来说这和"轮不到"没区别。
            if r.nodes != 0 || !self.frames.is_empty() {
                self.decisions += 1;
                rep = Some(r);
            }
        }
        let n = self
            .pending
            .iter()
            .take_while(|f| f.tick == state.tick)
            .count();
        due.extend_from_slice(&self.pending[..n]);
        self.pending.drain(..n);
        rep
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::driver::{self, Seat};
    use crate::{Budget, Order};
    use sim::event::EventKind;
    use sim::hash::hash_state;
    use sim::state::SimSpec;
    use sim::{replay, sim_step};

    const MAP: u64 = 0xA17E_0001;
    const MAX_TICKS: u32 = 12_000;

    fn spec() -> SimSpec {
        let mut s = SimSpec::m0_default(0x5EED_0001);
        s.turn_ticks = 300;
        s
    }

    /// `tests/bot.rs::small` 那张小网格（那边是集成测试，这里够不着）。
    fn cfg() -> BotConfig {
        BotConfig {
            budget: Budget::Nodes(u32::MAX),
            noise: 0,
            order: Order::Fixed,
            max_rollout_ticks: 240,
            angle_step: 64,
            power_levels: 3,
            target_columns: 8,
            preludes: true,
            reply: false,
            ..BotConfig::default()
        }
    }

    /// 同一个开局、同一份配置：两个 `Thinker` 打出来的局和 `driver` 的一样（哈希 + 日志）。
    #[test]
    fn two_thinkers_play_the_drivers_game() {
        let sp = spec();
        let seats = [Seat::Bot(cfg()), Seat::Bot(cfg())];
        let o = driver::play(&sp, MAP, &seats, MAX_TICKS);
        assert!(
            !o.log.is_empty(),
            "the driver's bots never emitted an intent"
        );
        assert!(
            o.preludes >= 1,
            "this game never moved before firing: the pending release frame was never exercised"
        );

        let mut state = zeroed_box::<State>();
        replay::open(&mut state, &sp, MAP);
        let mut scratch = zeroed_box::<Scratch>();
        let mut events = zeroed_box::<EventSink>();
        let mut thinkers = [Thinker::new(0, cfg()), Thinker::new(1, cfg())];
        let mut due = Vec::new();
        let mut log: Vec<InputFrame> = Vec::new();
        let mut over = false;
        while state.tick < MAX_TICKS && !over {
            due.clear();
            for t in &mut thinkers {
                t.think(&state, &mut due);
            }
            log.extend_from_slice(&due);
            sim_step(&mut state, &mut scratch, &due, &mut events);
            over = events
                .as_slice()
                .iter()
                .any(|e| EventKind::from_u8(e.kind) == Some(EventKind::GameOver));
        }
        assert_eq!(
            hash_state(&state),
            o.hash,
            "the thinkers' game is not the driver's"
        );
        assert_eq!(state.tick, o.ticks);
        assert!(thinkers[0].decisions() + thinkers[1].decisions() > 0);
        // 日志：同一批帧（按 tick 排了序比），只是攒的顺序不同 —— driver 在想出来的那一刻就把
        // "松开"也记下，这里等它到期。
        let bytes = |v: &[InputFrame]| bytemuck::cast_slice::<InputFrame, u8>(v).to_vec();
        let mut theirs = o.log.clone();
        let mut mine = log.clone();
        theirs.sort_by_key(|f| f.tick);
        mine.sort_by_key(|f| f.tick);
        assert_eq!(bytes(&mine), bytes(&theirs), "the intent logs differ");
    }

    /// 轮不到它的时候一帧不发、不算一次决策、不碰宿主的局面。
    #[test]
    fn a_thinker_stays_quiet_until_its_turn() {
        let sp = spec();
        let mut state = zeroed_box::<State>();
        replay::open(&mut state, &sp, MAP);
        let before = hash_state(&state);
        let mut t = Thinker::new(1, cfg());
        let mut due = Vec::new();
        // 开局是 Settling：谁都不接受输入。
        assert!(t.think(&state, &mut due).is_none());
        assert!(due.is_empty());
        assert_eq!(t.decisions(), 0);
        assert_eq!(hash_state(&state), before, "think touched the host's State");
        // 空走一步到第 1 tick：第一个回合是席位 0 的。对手（席位 0）这时想一步拿到的是 Some，席位 1 还是 None。
        let mut scratch = zeroed_box::<Scratch>();
        let mut events = zeroed_box::<EventSink>();
        sim_step(&mut state, &mut scratch, &[], &mut events);
        let mut foe = Thinker::new(0, cfg());
        assert!(
            foe.think(&state, &mut due).is_some(),
            "seat 0 has the first turn and did not think"
        );
        assert!(
            t.think(&state, &mut due).is_none(),
            "seat 1 is not on turn and thought anyway"
        );
        assert_eq!(t.decisions(), 0);
    }

    /// `wants_think` 说的是"下一次 `think` 会不会去想"：轮到它、而且这个回合的最后一步还没发出去才是 true。
    /// 宿主据此把想的那几步交给工作线程（零点几秒），其余的 tick 在主线程调 `think` 拿到期的帧（几微秒）。
    #[test]
    fn wants_think_only_before_the_final_step_of_its_turn() {
        let sp = spec();
        let mut state = zeroed_box::<State>();
        replay::open(&mut state, &sp, MAP);
        let mut scratch = zeroed_box::<Scratch>();
        let mut events = zeroed_box::<EventSink>();
        let mut t = Thinker::new(0, cfg());
        let mut due = Vec::new();
        // 开局 Settling：谁都不接受输入。第 1 tick 起是席位 0 的回合。
        assert!(!t.wants_think(&state), "Settling accepts no one's input");
        sim_step(&mut state, &mut scratch, &[], &mut events);
        assert!(
            t.wants_think(&state),
            "seat 0 has the first turn and does not want to think"
        );
        // 想、喂、走一步，直到最后一步（开火 / 结束回合，不是前奏）发出去：那之后这个回合里不要再想。
        let mut saw_final = false;
        for _ in 0..64 {
            assert!(
                t.wants_think(&state),
                "gave up wanting before its final step"
            );
            due.clear();
            if let Some(r) = t.think(&state, &mut due) {
                saw_final |= !r.prelude;
            }
            sim_step(&mut state, &mut scratch, &due, &mut events);
            if !t.wants_think(&state) {
                break;
            }
        }
        assert!(saw_final, "the turn ended without a final step");
        assert!(
            !t.wants_think(&state),
            "still wants to think after its final step in the same turn"
        );
    }
}
