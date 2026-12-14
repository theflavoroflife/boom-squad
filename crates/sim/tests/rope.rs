//! 绳索（第一版）：沿瞄准方向甩出钩子，钩住地形，把虫子沿绳**直线**拉近。
//! golden 场景没用它 —— 这条路径只有这里在跑。

use sim::event::{EventKind, EventSink};
use sim::fx::Fx;
use sim::state::{SimSpec, State, WORLD_H, WORLD_W};
use sim::step::sim_step;
use sim::terrain::{Terrain, TW};
use sim::turn::TurnPhase;
use sim::view::{render_view, RenderView};
use sim::worm::{team_of, FLY_JUMP, FLY_ROPE};
use sim::{golden, InputFrame, Scratch};

/// 绳索所在的武器槽。
const ROPE: u16 = 7;

struct H {
    st: Box<State>,
    sc: Box<Scratch>,
    ev: EventSink,
    log: Vec<(u32, sim::Event)>,
}

impl H {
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
    /// 每一次"钩住了"的钩点。
    fn ropes(&self) -> Vec<(i32, i32)> {
        self.log
            .iter()
            .filter(|(_, e)| e.kind == EventKind::RopeAttached as u8)
            .map(|(_, e)| e.pos.to_px())
            .collect()
    }
    /// 槽 0 的虫子一共掉了多少血。
    fn dealt(&self) -> i32 {
        self.log
            .iter()
            .filter(|(_, e)| e.kind == EventKind::WormDamaged as u8 && e.slot == 0)
            .map(|(_, e)| e.param)
            .sum()
    }
}

/// 把地形的 `[x0, x1] × [y0, y1]`（四条边都闭）填成实心。
fn fill_rect(t: &mut Terrain, x0: i32, x1: i32, y0: i32, y1: i32) {
    for y in y0..=y1 {
        for x in x0..=x1 {
            t.cells[(y * TW as i32 + x) as usize] = 255;
        }
    }
}

/// 一块平地（第 400 行起实心，别的全是空气）。槽 0 的虫子站在第 100 列
/// （脚底在第 399 行），槽 1 的虫子站在第 800 列；已经走到第一个回合。
fn scene() -> H {
    let mut st = bytemuck::zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    fill_rect(&mut st.terrain, 0, WORLD_W - 1, 400, WORLD_H - 1);
    st.load_default_content();
    assert!(st.worms[0].place(&st.terrain, &st.rules, 100, 100));
    st.worms[0].facing = 1;
    assert!(st.worms[1].place(&st.terrain, &st.rules, 800, 100));
    st.worms[1].facing = -1;

    let mut h = H {
        st,
        sc: bytemuck::zeroed_box::<Scratch>(),
        ev: EventSink::default(),
        log: Vec::new(),
    };
    // 开局那一步：从 `init` 留下的 `Settling` 落进换手，轮到槽 0。
    h.step(&[]);
    assert_eq!(h.st.turn.index, 1);
    assert!(h.st.turn.accepts_from(0));
    h
}

/// 平地上的一面墙：`x ∈ [200, 260]`，从第 200 行立到地面。
fn add_wall(h: &mut H) {
    // 墙比虫子站的第 100 列远，摆位不用重做。
    fill_rect(&mut h.st.terrain, 200, 260, 200, 399);
}

/// 甩一次绳：选槽 7、瞄准、开火。
fn throw_rope(h: &mut H, angle: u16, power: u16) {
    let team = team_of(h.st.turn.worm as usize);
    h.step(&[
        InputFrame::select(0, team, ROPE),
        InputFrame::aim(0, team, angle, power),
        InputFrame::fire(0, team),
    ]);
}

/// 一直走到虫子落稳（不在飞、不在掉）。
fn settle(h: &mut H) {
    for _ in 0..200 {
        if h.st.worms[0].flying == 0 && h.st.worms[0].falling == 0 {
            return;
        }
        h.step(&[]);
    }
    panic!("虫子 200 tick 之后还在半空");
}

/// 朝着 97 像素外的墙甩绳：钩子钩在墙的左沿，虫子被拉过去、贴着墙站定，
/// 不掉血、不结束回合。
#[test]
fn a_rope_pulls_the_worm_to_what_the_hook_catches() {
    let mut h = scene();
    add_wall(&mut h);
    let hp = h.st.worms[0].hp;
    throw_rope(&mut h, 0, 65_535);
    assert_eq!(
        h.ropes(),
        vec![(199, 395)],
        "钩子该钩在墙的左沿（虫子的身体中心是 (100, 395)）"
    );
    assert_eq!(h.st.turn.rope_used, 1);
    assert_eq!(h.st.worms[0].flying, FLY_ROPE, "钩住了却没开始拉");

    settle(&mut h);
    let w = h.st.worms[0];
    assert_eq!(
        (w.x, w.y),
        (196, 399),
        "身体右边贴着墙（x + 3 = 199，墙在 200）"
    );
    assert_eq!(w.hp, hp, "平着拉过去不该掉血");
    assert_eq!(h.st.turn.fired, 0, "绳索不算开火");
    assert_eq!(
        h.st.turn.phase(),
        Some(TurnPhase::Aiming),
        "绳索不该结束回合"
    );
}

/// 往斜上方钩住一块悬空的石板：虫子被拉上去、撞在石板底下停住，然后掉回地面 ——
/// 落地伤害从**停住的地方**算，不是从起跳点算。
#[test]
fn a_rope_to_an_overhang_pulls_the_worm_up_and_it_falls_from_where_it_stopped() {
    let mut h = scene();
    fill_rect(&mut h.st.terrain, 270, 330, 180, 200); // 悬空的石板
    let hp = h.st.worms[0].hp;
    throw_rope(&mut h, 896, 65_535); // 右上 45°
    let ropes = h.ropes();
    assert_eq!(ropes.len(), 1, "没钩住石板：{ropes:?}");
    assert_eq!(ropes[0].1, 201, "钩点该在石板底下那一行");

    // 停住的那一刻记下脚底的高度。
    let mut stop_y = None;
    for _ in 0..200 {
        h.step(&[]);
        if h.st.worms[0].flying == 0 {
            stop_y = Some(h.st.worms[0].y);
            break;
        }
    }
    let stop_y = stop_y.expect("虫子没被拉动");
    assert!(stop_y < 300, "只被拉到了第 {stop_y} 行");

    settle(&mut h);
    let drop = 399 - stop_y as i32;
    let want = (drop - 16) / 2;
    assert!(want > 0, "测试场景该让它掉一段会受伤的高度");
    assert_eq!(
        h.dealt(),
        want,
        "落地伤害该从停住的地方（第 {stop_y} 行）算，从起跳点算是 0"
    );
    assert_eq!(h.st.worms[0].hp, hp - want as u16);
    assert_eq!(h.st.worms[0].y, 399, "该掉回平地");
}

/// 够不着的东西（头顶是空的）：钩子落空，绳索没被用掉，虫子不动，回合还在。
#[test]
fn a_rope_that_catches_nothing_is_not_used() {
    let mut h = scene();
    throw_rope(&mut h, 768, 65_535); // 正上方
    assert!(h.ropes().is_empty(), "头顶没有东西却钩住了");
    assert_eq!(h.st.turn.rope_used, 0, "钩子落空却把绳索用掉了");
    assert_eq!(h.st.worms[0].flying, 0);
    assert_eq!((h.st.worms[0].x, h.st.worms[0].y), (100, 399));
    assert_eq!(h.st.turn.fired, 0);
    assert_eq!(h.st.turn.phase(), Some(TurnPhase::Aiming));
}

/// 力度条 = 钩子够多远：墙在 100 像素外，四分之一的绳够不着，满绳够得着。
#[test]
fn the_power_bar_is_how_far_the_hook_reaches() {
    let mut h = scene();
    add_wall(&mut h);
    throw_rope(&mut h, 0, 16_384);
    assert!(
        h.ropes().is_empty(),
        "四分之一的绳（80 像素）够不到 100 像素外的墙"
    );

    throw_rope(&mut h, 0, 65_535);
    assert_eq!(h.ropes().len(), 1, "落空的那次不该把绳索用掉");
}

/// 一个回合只甩一次；甩完之后回合还在，照样能开一炮；下一回合绳索恢复。
#[test]
fn the_rope_is_once_a_turn_and_the_turn_goes_on() {
    let mut h = scene();
    add_wall(&mut h);
    throw_rope(&mut h, 0, 65_535);
    settle(&mut h);
    let at = (h.st.worms[0].x, h.st.worms[0].y);

    // 再甩一次（现在钩点近在咫尺）：什么都没发生。
    throw_rope(&mut h, 0, 65_535);
    assert_eq!(h.ropes().len(), 1, "一个回合甩了两次绳");
    assert_eq!((h.st.worms[0].x, h.st.worms[0].y), at);
    assert_eq!(h.st.worms[0].flying, 0);

    // 回合还在：换回火箭筒，朝天上开一发。
    h.step(&[
        InputFrame::select(0, 0, 0),
        InputFrame::aim(0, 0, 768, 8_000),
        InputFrame::fire(0, 0),
    ]);
    assert_eq!(h.st.turn.fired, 1, "甩过绳之后开不了火");
    assert_eq!(h.st.proj_count, 1);
    assert_eq!(h.st.turn.rope_used, 1);

    for _ in 0..600 {
        h.step(&[]);
        if h.st.turn.worm != 0 && h.st.turn.phase() == Some(TurnPhase::Aiming) {
            break;
        }
    }
    assert_ne!(h.st.turn.worm, 0, "回合没交出去");
    assert_eq!(h.st.turn.rope_used, 0, "新回合的绳索没有恢复");
}

/// 半空中甩不了绳。
#[test]
fn the_rope_needs_a_footing() {
    let mut h = scene();
    add_wall(&mut h);
    h.step(&[InputFrame::jump(0, 0, false)]);
    assert_eq!(h.st.worms[0].flying, FLY_JUMP);
    throw_rope(&mut h, 0, 65_535);
    assert!(h.ropes().is_empty(), "半空中钩住了东西");
    assert_eq!(h.st.turn.rope_used, 0);
    assert_eq!(h.st.worms[0].flying, FLY_JUMP, "甩绳不该打断跳跃");
}

/// 被拉着的时候再按开火不响应（绳索不叠加、也不打出别的武器）。
#[test]
fn firing_while_being_pulled_does_nothing() {
    let mut h = scene();
    add_wall(&mut h);
    throw_rope(&mut h, 0, 65_535);
    assert_eq!(h.st.worms[0].flying, FLY_ROPE);
    h.step(&[
        InputFrame::select(0, 0, 0),
        InputFrame::aim(0, 0, 768, 65_535),
        InputFrame::fire(0, 0),
    ]);
    assert_eq!(h.st.proj_count, 0, "被拉着的时候打出了一发火箭");
    assert_eq!(h.ropes().len(), 1);
    assert_eq!(h.st.worms[0].flying, FLY_ROPE);
    assert_eq!(h.st.turn.weapon, 0, "选武器本身是允许的");
}

/// 壳只读 `RenderView`。它要知道一只虫子正被绳拉着 —— 那是"绳画不画"在壳里
/// 唯一的依据（钩点不在 `State` 里，是壳从 `RopeAttached` 事件里记下来的）。
#[test]
fn the_view_says_when_a_worm_is_being_pulled() {
    let mut h = scene();
    add_wall(&mut h);
    let mut view = RenderView::default();
    render_view(&h.st, &mut view);
    assert_eq!(view.worms[0].flying, 0, "站在地上却说在飞");

    throw_rope(&mut h, 0, 65_535);
    render_view(&h.st, &mut view);
    assert_eq!(view.worms[0].flying, FLY_ROPE, "视图里看不出虫子正被绳拉着");

    settle(&mut h);
    render_view(&h.st, &mut view);
    assert_eq!(
        view.worms[0].flying, 0,
        "拉完了还说是被拉着 —— 绳会一直画下去"
    );
}

/// 默认内容的第 7 槽是绳索，规则表里有它的长度和速度。
#[test]
fn the_default_table_has_a_rope_in_slot_7() {
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    let w = st.weapons.get(ROPE);
    assert!(w.is_valid(), "第 7 槽没有武器");
    assert!(w.rope(), "第 7 槽不是绳索");
    assert!(!st.weapons.get(8).is_valid(), "第 8 槽该是空的");
    assert!(st.rules.rope_len > 0 && st.rules.rope_speed > Fx::ZERO);
}
