//! 跳跃 + 空袭 + 传送（M6）。golden 场景都没用 —— 这几条路径只有这里在跑。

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

/// 传送：力度条选列，虫子落在那一列的地表上 —— 站得住、身体不卡在地里、不掉血、
/// 回合往下走（和开了一炮一样）。
#[test]
fn a_teleport_lands_on_the_surface_of_the_chosen_column() {
    let mut h = H::new();
    let (w, team) = h.me();
    h.step(&[
        InputFrame::select(0, team, 6),
        InputFrame::aim(0, team, 0, 40_000),
        InputFrame::fire(0, team),
    ]);
    let tx = 40_000 * sim::state::WORLD_W / 65_536;
    let worm = h.st.worms[w];
    assert_eq!(worm.x as i32, tx, "没传到目标列");
    assert!(
        sim::worm::fits_at(&h.st.terrain, tx, worm.y as i32),
        "传进了地里"
    );
    assert!(
        sim::worm::supported_at(&h.st.terrain, tx, worm.y as i32),
        "传到了半空"
    );
    // 是**最上面**那块落脚处：往上一格都站不住了。
    for y in sim::worm::WORM_H..worm.y as i32 {
        assert!(
            !(sim::worm::fits_at(&h.st.terrain, tx, y)
                && sim::worm::supported_at(&h.st.terrain, tx, y)),
            "y={y} 就能站，却传到了更低的 {}",
            worm.y
        );
    }
    assert_ne!(h.st.turn.phase(), Some(TurnPhase::Aiming), "传送该消耗回合");
    for _ in 0..30 {
        h.step(&[]);
    }
    assert_eq!(h.st.worms[w].y, worm.y, "传过去之后又掉了");
    assert!(
        !h.log
            .iter()
            .any(|(_, e)| e.kind == EventKind::WormDamaged as u8),
        "传送掉了血"
    );
}

/// 那一列唯一的落脚处在水下 → 传不过去：虫子不动，`fired` 不置（回合不算用掉）。
#[test]
fn a_teleport_into_the_water_is_refused() {
    let mut h = H::new();
    let (w, team) = h.me();
    h.st.water = 1;
    h.st.rules.water_y = sim::worm::WORM_H + 1; // 水面高过整张图的地表
    let before = h.st.worms[w];
    h.step(&[
        InputFrame::select(0, team, 6),
        InputFrame::aim(0, team, 0, 40_000),
        InputFrame::fire(0, team),
    ]);
    assert_eq!(h.st.turn.fired, 0, "传进水里却算开过火了");
    assert_eq!(h.st.worms[w].x, before.x);
    // 不断言相位：水面抬到这么高，这一 tick 里所有虫子都淹死了，回合照样进 Settling。
    // 断言的是开火那一步 —— `fired` 还是 0，虫子没被挪走。
}
