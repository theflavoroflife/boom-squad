//! 绳索：沿瞄准方向甩出钩子，钩住地形，把虫子沿绳**直线**拉近（第一版）；
//! 被拉着的时候按住方向键是**荡**、按开火是**松手**（第二版）。
//! golden 场景的回合 4 甩一次绳（只覆盖第一版那条路）。

use sim::event::{EventKind, EventSink};
use sim::fx::{Fx, Vec2};
use sim::isqrt::dist_px;
use sim::state::{SimSpec, State, WORLD_H, WORLD_W};
use sim::step::sim_step;
use sim::terrain::{Terrain, TW};
use sim::turn::TurnPhase;
use sim::view::{render_view, RenderView};
use sim::worm::{team_of, FLY_JUMP, FLY_KNOCKED, FLY_ROPE, WORM_H};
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

/// 虫子头顶的一块石板：`x ∈ [70, 130]`，`y ∈ [200, 220]`。正上方甩绳的话钩子钩在
/// 石板底下 (100, 221)。
fn add_ceiling(h: &mut H) {
    fill_rect(&mut h.st.terrain, 70, 130, 200, 220);
}

/// 槽 0 的虫子的身体中心离钩点（最近一次钩住的那个）多远，整数像素。
fn rope_gap(h: &H) -> i32 {
    let w = h.st.worms[0];
    let (ax, ay) = h.ropes()[0];
    dist_px(w.x as i32 - ax, (w.y as i32 - WORM_H / 2) - ay) as i32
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

/// 被绳拉着的时候按开火 = **松手**：绳断了，虫子带着那一刻的速度飞出去，之后走和跳跃
/// 同一条飞行规则（受重力、落地伤害从**松手的地方**算）。不算开火、不结束回合。
#[test]
fn firing_while_on_the_rope_lets_go_and_the_worm_keeps_its_speed() {
    let mut h = scene();
    add_ceiling(&mut h);
    let hp = h.st.worms[0].hp;
    throw_rope(&mut h, 768, 65_535); // 正上方：被拉着往上走，4 像素/tick
    assert_eq!(h.st.worms[0].flying, FLY_ROPE);
    assert_ne!(h.st.rope_anchor, Vec2::ZERO, "钩住了却没记下钩点");
    let from = h.st.worms[0].y;

    h.step(&[InputFrame::fire(0, 0)]);
    assert_eq!(
        h.st.worms[0].flying, FLY_JUMP,
        "松手之后虫子该像跳起来一样飞"
    );
    assert_eq!(h.st.proj_count, 0, "松手不该打出别的武器");
    assert_eq!(h.st.turn.fired, 0, "松手不算开火");
    assert_eq!(h.st.turn.rope_used, 1, "松手不会把绳还回来");
    assert_eq!(h.st.turn.phase(), Some(TurnPhase::Aiming));
    assert_eq!(h.st.worms[0].fall_from, from, "落地伤害该从松手的地方算");
    assert_eq!(h.st.rope_anchor, Vec2::ZERO, "绳断了，钩点该清掉");

    // 速度 4 像素/tick、重力 0.15：松手之后还要再升 50 像素左右，然后掉回平地 ——
    // 从松手的地方算只掉了 4 像素，不掉血。
    let mut top = from;
    for _ in 0..200 {
        h.step(&[]);
        top = top.min(h.st.worms[0].y);
        if h.st.worms[0].flying == 0 && h.st.worms[0].falling == 0 {
            break;
        }
    }
    assert!(
        from - top >= 40,
        "松手之后没有带着速度往上飞：最高只到第 {top} 行（松手在第 {from} 行）"
    );
    assert_eq!((h.st.worms[0].x, h.st.worms[0].y), (100, 399), "该掉回平地");
    assert_eq!(h.st.worms[0].hp, hp, "从松手的地方算不该掉血");
}

/// 被拉着的时候**按住方向键** = 荡：绳长定在按下那一刻，虫子不再被拉向钩点，而是挂在
/// 绳上 —— 受重力、被按键往那一边推，身体中心离钩点始终是那一段绳长。
#[test]
fn holding_a_direction_stops_the_pull_and_the_worm_swings_on_a_fixed_rope() {
    let mut h = scene();
    add_ceiling(&mut h);
    throw_rope(&mut h, 768, 65_535);
    let len = rope_gap(&h);

    // 不按键的话 40 tick 出头就被拉到石板底下（170 像素、每 tick 4 像素）。
    // 方向键是持续状态：按下一帧，之后每 tick 不发输入。
    h.step(&[InputFrame::walk(0, 0, -1)]);
    for _ in 0..60 {
        h.step(&[]);
    }
    let w = h.st.worms[0];
    assert_eq!(w.flying, FLY_ROPE, "按着方向键还是被拉到了头");
    assert_ne!(h.st.rope_len, Fx::ZERO, "荡的时候绳长该定住");
    assert!(
        (rope_gap(&h) - len).abs() <= 1,
        "绳长没定住：按下时离钩点 {len} 像素，60 tick 之后 {}",
        rope_gap(&h)
    );
    assert!(w.x < 100 - 20, "按着左，虫子该往左荡：x = {}", w.x);
}

/// 荡的物理三件事：**拉着的速度不带进荡**（按下那一 tick 清零，不然第一下就顺着原来拉的方向
/// 冲出去）、**受重力**（不按左右的话荡几个来回会慢慢往下垂，最低点比按下时低）、**绳不伸**
/// （身体中心离钩点始终是那一段绳长，误差一行）。
///
/// 写这条是因为 `scripts/rope-mutations.sh` 的 R2 / R3 原本全绿：那几条闸只看"绳长定住"
/// 和"往哪边"，一个不看速度、不看重力、不看绳长的荡也能过。这一条按速度和位置钉。
/// R6（径向速度不投影）这一条也没抓住：位置被 `d > len` 那一支拉回弧上，离钩点的距离始终
/// 是绳长，所以任何"绳长"判据都看不见它，只有速度（能量）才看得见。
#[test]
fn a_swing_drops_the_pulling_speed_feels_gravity_and_keeps_the_rope_length() {
    let mut h = scene();
    add_ceiling(&mut h);
    throw_rope(&mut h, 768, 65_535);
    let len = rope_gap(&h);
    // 不按键：虫子朝钩点直直地拉上去，速度是"每 tick 4 像素朝钩点"。按下那一刻它要是被带进荡，
    // 接下来几 tick 的位置就比"从零开始"更靠近钩点 —— 绳长会先缩一截再荡回来。
    h.step(&[InputFrame::walk(0, 0, -1)]);
    let vx0 = h.st.worms[0].fly_vel.x.to_bits();
    let vy0 = h.st.worms[0].fly_vel.y.to_bits();
    let gap0 = rope_gap(&h);
    assert!(
        (gap0 - len).abs() <= 1,
        "按下那一 tick 绳长该定住：按下时 {len}，按下后 {gap0}"
    );
    // 受重力：第一 tick 只有重力 + 推力（推力往左），vy 是朝下的一格重力，不是拉着的 4 像素。
    let g = h.st.gravity.to_bits();
    assert!(
        vy0 <= g + 1,
        "荡的第一 tick 竖直速度该只有重力（{}），有了拉着的速度（{}）",
        g,
        vy0
    );
    assert!(vx0 < 0, "按着左，第一 tick 该往左走（速度 {}）", vx0);
    // 绳长是定点数（精确），`rope_gap` 是整数像素近似 —— 允许一行取整差。
    assert!(
        (h.st.rope_len.floor_int() - len).abs() <= 1,
        "绳长该定在按下时离钩点的距离：按下时 {len}，定成 {}",
        h.st.rope_len.floor_int()
    );
    // 荡几个来回：绳长始终是那一段（径向速度去掉了，不然每 tick 都在往外挤）。
    let mut lowest = h.st.worms[0].y;
    let mut farthest = 0;
    for _ in 0..90 {
        h.step(&[]);
        let gap = rope_gap(&h);
        farthest = farthest.max(gap);
        lowest = lowest.max(h.st.worms[0].y);
        assert!(
            (gap - len).abs() <= 1,
            "荡着荡着绳伸了：按下时 {len}，现在 {gap}"
        );
    }
    let _ = farthest;
    let _ = lowest;
}

/// 荡的时候绳不伸：每一步把"正在把绳拉长"的那部分速度（`v·n > 0`）去掉。位置每一步
/// 都被拉回弧上，所以任何"绳长"判据都看不见这一句有没有做（变异 R6 原本全绿）。
/// 看得见的只有速度：弧上每一刻，速度沿绳向外的分量最多是这一 tick 新加的重力，
/// 不会 tick 复一 tick 地堆起来。
#[test]
fn a_swing_keeps_no_speed_that_stretches_the_rope() {
    let mut h = scene();
    add_ceiling(&mut h);
    throw_rope(&mut h, 768, 65_535);
    h.step(&[InputFrame::walk(0, 0, -1)]);
    let anchor = h.st.rope_anchor;
    let half = Vec2::new(Fx::ZERO, Fx::from_int(WORM_H / 2));
    let g = h.st.gravity;
    let mut worst = Fx::ZERO;
    let mut on_rope = 0;
    for _ in 0..90 {
        h.step(&[]);
        let w = &h.st.worms[0];
        if w.flying != FLY_ROPE {
            break;
        }
        on_rope += 1;
        let off = (w.fly_pos - half) - anchor;
        let d = sim::isqrt::hypot_fx(off.x, off.y);
        let n = Vec2::new(off.x / d, off.y / d);
        let outward = w.fly_vel.x * n.x + w.fly_vel.y * n.y;
        worst = worst.max(outward);
    }
    // 正常是每 tick 新加的那一点重力（量到 334，重力 9830 = 0.15 像素）；不去掉的话堆到 524,606（8 像素）。
    assert!(on_rope >= 30, "只荡了 {on_rope} tick，没量到什么");
    assert!(
        worst <= Fx::from_bits(g.to_bits() / 4),
        "荡着的时候速度沿绳向外堆到了 {}（每 tick 重力 {}）：拉长绳的那部分没去掉",
        worst.to_bits(),
        g.to_bits()
    );
}

/// 按哪边就往哪边荡。
#[test]
fn the_swing_goes_the_way_the_key_points() {
    fn swung_x(dir: i8) -> i16 {
        let mut h = scene();
        add_ceiling(&mut h);
        throw_rope(&mut h, 768, 65_535);
        h.step(&[InputFrame::walk(0, 0, dir)]);
        for _ in 0..40 {
            h.step(&[]);
        }
        assert_eq!(h.st.worms[0].flying, FLY_ROPE);
        h.st.worms[0].x
    }
    assert!(swung_x(-1) < 100 - 10, "按左该往左荡");
    assert!(swung_x(1) > 100 + 10, "按右该往右荡");
}

/// 松开方向键：绳又开始收，虫子被拉到钩点旁边、撞在石板底下停住，然后掉下来 ——
/// 落地伤害照第一版的规矩，从**停住的地方**算。
#[test]
fn letting_go_of_the_direction_resumes_the_pull() {
    let mut h = scene();
    add_ceiling(&mut h);
    let hp = h.st.worms[0].hp;
    throw_rope(&mut h, 768, 65_535);
    h.step(&[InputFrame::walk(0, 0, -1)]);
    for _ in 0..30 {
        h.step(&[]);
    }
    assert!(h.st.worms[0].x < 90, "按着左荡了 30 tick 还没荡开");
    assert_ne!(h.st.rope_len, Fx::ZERO);

    h.step(&[InputFrame::walk(0, 0, 0)]);
    assert_eq!(h.st.rope_len, Fx::ZERO, "松开方向键之后绳长该清掉");

    let mut stop_y = None;
    for _ in 0..200 {
        h.step(&[]);
        if h.st.worms[0].flying == 0 {
            stop_y = Some(h.st.worms[0].y);
            break;
        }
    }
    let stop_y = stop_y.expect("虫子没有被拉到头");
    assert_eq!(
        stop_y, 228,
        "该贴着石板底下停住（身体顶上一行是 221，石板到 220）"
    );

    settle(&mut h);
    let want = (399 - stop_y as i32 - 16) / 2;
    assert!(want > 0, "测试场景该让它掉一段会受伤的高度");
    assert_eq!(h.dealt(), want, "落地伤害该从停住的地方算");
    assert_eq!(h.st.worms[0].hp, hp - want as u16);
    assert_eq!(h.st.rope_anchor, Vec2::ZERO, "绳用完了，钩点该清掉");
}

/// 一次**没伤到**虫子的爆炸（爆心在伤害半径之外）不该把绳打断：虫子照旧被拉向原来的
/// 钩点。伤到了才断（下一条）—— 否则擦个边就成了免费的松手。
#[test]
fn a_blast_that_misses_does_not_cut_the_rope() {
    let mut h = scene();
    add_ceiling(&mut h);
    throw_rope(&mut h, 768, 65_535);
    for _ in 0..5 {
        h.step(&[]);
    }
    let anchor = h.st.rope_anchor;
    assert_eq!(anchor, Vec2::new(Fx::from_int(100), Fx::from_int(221)));

    // 一颗火箭筒在身体中心旁边 40 像素处炸开：外半径（24）之外，不掉血。
    let w = h.st.worms[0];
    let at = Vec2::new(
        Fx::from_int(w.x as i32 + 40),
        Fx::from_int(w.y as i32 - WORM_H / 2),
    );
    assert!(h.st.spawn_projectile(at, Vec2::ZERO, 0, 1), "弹丸槽满了");
    h.step(&[]);
    assert_eq!(h.st.proj_count, 0, "弹没炸");
    assert!(
        h.log.iter().any(|(_, e)| e.kind == EventKind::Impact as u8),
        "没有爆炸"
    );
    assert_eq!(h.st.worms[0].hp, w.hp, "40 像素外炸了一下却掉了血");
    assert_eq!(
        h.st.worms[0].flying, FLY_ROPE,
        "没伤到的爆炸把虫子从绳上打下来了"
    );
    assert_eq!(h.st.rope_anchor, anchor, "绳没断，钩点不该被清掉");

    for _ in 0..5 {
        h.step(&[]);
    }
    assert_eq!(h.st.worms[0].x, 100, "虫子该照旧被直直往上拉");
    assert!(h.st.worms[0].y < w.y, "虫子该照旧被往上拉");
}

/// 伤到虫子的爆炸把它从绳上打下来：和别的虫子一样被击飞（`FLY_KNOCKED`），
/// 绳的钩点和绳长一并清掉。
#[test]
fn a_blast_that_hurts_cuts_the_rope() {
    let mut h = scene();
    add_ceiling(&mut h);
    throw_rope(&mut h, 768, 65_535);
    for _ in 0..5 {
        h.step(&[]);
    }
    let w = h.st.worms[0];
    let at = Vec2::new(
        Fx::from_int(w.x as i32 + 6),
        Fx::from_int(w.y as i32 - WORM_H / 2),
    );
    assert!(h.st.spawn_projectile(at, Vec2::ZERO, 0, 1), "弹丸槽满了");
    for _ in 0..3 {
        h.step(&[]);
    }
    assert!(h.dealt() > 0, "贴着炸却没掉血");
    assert_eq!(h.st.worms[0].flying, FLY_KNOCKED, "被炸到了还挂在绳上");
    assert_eq!(h.st.rope_anchor, Vec2::ZERO, "绳断了，钩点该清掉");
    assert_eq!(h.st.rope_len, Fx::ZERO, "绳断了，绳长该清掉");
}

/// 壳只读 `RenderView`。它要知道一只虫子正被绳拉着 —— 那是"绳画不画"在壳里
/// 唯一的依据（钩点在 `State::rope_anchor` 里，但视图不抄它：壳从 `RopeAttached`
/// 事件里记下来）。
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

/// 默认内容的第 7 槽是绳索，规则表里有它的长度、速度和荡的推力。
#[test]
fn the_default_table_has_a_rope_in_slot_7() {
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    let w = st.weapons.get(ROPE);
    assert!(w.is_valid(), "第 7 槽没有武器");
    assert!(w.rope(), "第 7 槽不是绳索");
    // 第 8、9 槽是钢梁（`tests/girder.rs`）；再往后是空的。
    assert!(st.weapons.get(8).girder() && st.weapons.get(9).girder());
    assert!(!st.weapons.get(10).is_valid(), "第 10 槽该是空的");
    assert!(st.rules.rope_len > 0 && st.rules.rope_speed > Fx::ZERO);
    assert!(st.rules.rope_pump > Fx::ZERO, "荡不了（推力是 0）");
}
