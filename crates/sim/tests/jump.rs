//! 跳跃 + 空袭（M6）。golden 场景两样都没用 —— 这两条路径只有这里在跑。

use sim::event::{EventKind, EventSink};
use sim::state::State;
use sim::step::sim_step;
use sim::turn::TurnPhase;
use sim::worm::team_of;
use sim::{golden, InputFrame, Scratch};

struct H {
    st: Box<State>,
    sc: Box<Scratch>,
    ev: EventSink,
    log: Vec<(u32, sim::Event)>,
}

impl H {
    fn new() -> H {
        let mut st = bytemuck::zeroed_box::<State>();
        golden::setup(&mut st);
        let mut h = H {
            st,
            sc: bytemuck::zeroed_box::<Scratch>(),
            ev: EventSink::default(),
            log: Vec::new(),
        };
        // 第 0 tick 开第一个回合；再走够让虫子都落稳。
        for _ in 0..30 {
            h.step(&[]);
        }
        assert_eq!(h.st.turn.phase(), Some(TurnPhase::Aiming));
        h
    }
    fn step(&mut self, inputs: &[InputFrame]) {
        self.ev.clear();
        let t = self.st.tick;
        let stamped: Vec<InputFrame> = inputs
            .iter()
            .map(|f| InputFrame { tick: t, ..*f })
            .collect();
        sim_step(&mut self.st, &mut self.sc, &stamped, &mut self.ev);
        for e in self.ev.as_slice() {
            self.log.push((t, *e));
        }
    }
    fn me(&self) -> (usize, u8) {
        let w = self.st.turn.worm as usize;
        (w, team_of(w))
    }
}

/// 往前跳：顺着朝向落地，回合还在瞄准相位（跳不结束回合），落地伤害**从起跳点算**。
///
/// golden 那张图上第一只虫子站在下坡上：跳过去落得比起跳点低 35 像素。于是这条断言
/// 正好能区分两种算法 —— 从起跳点算是 (35 − 16) / 2 = 9，从顶点算会是 19。
#[test]
fn a_forward_jump_lands_ahead_and_counts_the_fall_from_takeoff() {
    let mut h = H::new();
    let (w, team) = h.me();
    let (x0, y0, facing) = (h.st.worms[w].x, h.st.worms[w].y, h.st.worms[w].facing);
    h.step(&[InputFrame::jump(0, team, false)]);
    assert_ne!(h.st.worms[w].flying, 0, "跳了却没飞起来");
    let mut apex = y0;
    for _ in 0..120 {
        h.step(&[]);
        apex = apex.min(h.st.worms[w].y);
        if h.st.worms[w].flying == 0 && h.st.worms[w].falling == 0 {
            break;
        }
    }
    let dx = (h.st.worms[w].x - x0) as i32 * facing as i32;
    assert!(dx > 0, "跳完往后退了 {dx} 像素");
    assert!(y0 - apex >= 10, "顶点只比起跳点高 {} 像素", y0 - apex);

    let r = h.st.rules;
    let y = h.st.worms[w].y;
    let fall = |from: i16| {
        let drop = (y - from) as i32;
        if drop > r.fall_safe {
            (drop - r.fall_safe) / r.fall_damage_div
        } else {
            0
        }
    };
    let got: i32 = h
        .log
        .iter()
        .filter(|(_, e)| e.kind == EventKind::WormDamaged as u8 && e.slot as usize == w)
        .map(|(_, e)| e.param)
        .sum();
    assert_eq!(
        got,
        fall(y0),
        "落地伤害该从起跳点算；从顶点算会是 {}",
        fall(apex)
    );
    assert_eq!(
        h.st.turn.phase(),
        Some(TurnPhase::Aiming),
        "跳一下不该结束回合"
    );
}

/// 后空翻：往**背后**去，而且比往前跳高。
#[test]
fn a_backflip_goes_backwards_and_higher() {
    let run = |flip: bool| {
        let mut h = H::new();
        let (w, team) = h.me();
        let (x0, y0, facing) = (h.st.worms[w].x, h.st.worms[w].y, h.st.worms[w].facing);
        h.step(&[InputFrame::jump(0, team, flip)]);
        let mut top = y0;
        for _ in 0..120 {
            h.step(&[]);
            top = top.min(h.st.worms[w].y);
        }
        ((h.st.worms[w].x - x0) as i32 * facing as i32, y0 - top)
    };
    let (fwd_dx, fwd_h) = run(false);
    let (flip_dx, flip_h) = run(true);
    assert!(flip_dx < 0, "后空翻往前去了（{flip_dx}）");
    assert!(flip_h > fwd_h, "后空翻（{flip_h}）不比往前跳（{fwd_h}）高");
    assert!(fwd_dx > 0);
}

/// 只有轮到的那一队能跳，而且半空中不能再跳一次（那就是飞了）。
#[test]
fn only_the_current_worm_jumps_and_only_from_the_ground() {
    let mut h = H::new();
    let (w, team) = h.me();
    let other = (team + 1) % 2;
    let before = h.st.worms.map(|x| x.y);
    h.step(&[InputFrame::jump(0, other, false)]);
    assert!(
        h.st.worms.iter().all(|x| x.flying == 0),
        "轮不到的那一队让虫子飞起来了"
    );
    assert_eq!(h.st.worms.map(|x| x.y), before);

    h.step(&[InputFrame::jump(0, team, false)]);
    h.step(&[]);
    let vel = h.st.worms[w].fly_vel;
    h.step(&[InputFrame::jump(0, team, true)]);
    assert!(
        h.st.worms[w].fly_vel.y > vel.y,
        "半空中又跳了一次（速度被重置成了起跳速度）"
    );
}

/// 空袭：力度条选落点，5 颗炸弹从顶上下来、各炸一次。
#[test]
fn an_airstrike_drops_five_bombs() {
    let mut h = H::new();
    let (_, team) = h.me();
    // 力度 0.5 → 地图中间。
    h.step(&[
        InputFrame::select(0, team, 5),
        InputFrame::aim(0, team, 0, 32_768),
        InputFrame::fire(0, team),
    ]);
    assert_eq!(h.st.proj_count, 5, "空袭该一次撒出 5 颗炸弹");
    for _ in 0..600 {
        h.step(&[]);
        if h.st.proj_count == 0 {
            break;
        }
    }
    let impacts: Vec<_> = h
        .log
        .iter()
        .filter(|(_, e)| e.kind == EventKind::Impact as u8)
        .map(|(_, e)| e.pos.to_px().0)
        .collect();
    assert_eq!(impacts.len(), 5, "落点：{impacts:?}");
    // 空袭受风：从地图顶上掉那么远，整排落点会被吹偏（这是特性）。断言的是**排开了**
    // —— 横跨大约 ±40 像素 —— 而不是落在目标正中。
    let span = impacts.iter().max().unwrap() - impacts.iter().min().unwrap();
    assert!(span >= 60, "5 颗炸弹只横跨 {span} 像素：{impacts:?}");
}
