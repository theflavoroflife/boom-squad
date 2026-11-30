//! 抛射物的边界条件（OVERVIEW §4.3、§4.7）。
//!
//! ## 为什么这些用例不走回合状态机
//!
//! 它们是 M0/M1 的 `M0_SCRIPT` 里那六发手写炮弹的继承者。M0 的 `Fire`
//! 意图自带角度、力度和炮口坐标，于是"同一 tick 四发""力度最小""正上方
//! 满力度"这些情形直接写在剧本里就行。M2 把那三个参数都搬进了 `State`
//! （§4.1），而回合规则是**一个回合一发** —— 那六发在新协议下无法表达。
//!
//! 所以它们搬到了这里，直接喂给 [`State::spawn_projectile`]：
//! **边界测试不该依赖一个回合制状态机恰好让它发得出去。** 反过来说，
//! 这个文件里一条输入帧都没有，于是它测的是抛射物本身，不是输入解析。
//!
//! ## 这个文件守的是什么
//!
//! | 性质 | 为什么它是前提，不是细节 |
//! |---|---|
//! | 每一发**恰好**一个终结事件 | 少了 = 槽位泄漏（§4.7 的定容表会慢慢填满）；多了 = 一发炸两次 |
//! | 子步进不穿 1 像素厚的墙 | 这是 §4.3 的全部内容；穿墙的炮弹在不同速度下穿不同的墙 |
//! | 世界上方不是墙，下方是 | 经典行为（高抛过顶）+ 一条明确的边界 |
//! | 子步闸可观测、且不挖洞 | 它是参数错误的信号；静默掐掉 = 一个查不出的"炮弹消失了" |
//! | 引信和撞地是两条独立的终结路径 | 两条路径都要能单独走到，否则其中一条是死内容 |
//!
//! 每一条都配一个"去掉机制必须变红"的反面断言（§14 的证伪闸）。

use sim::event::{Event, EventKind, EventSink};
use sim::fx::{Fx, Vec2};
use sim::rng::Rng;
use sim::scratch::Scratch;
use sim::state::{SimSpec, State, MAX_PROJECTILES, MAX_SUBSTEPS, WORLD_H, WORLD_W};
use sim::step::sim_step;
use sim::terrain::{Terrain, TH, TW};
use sim::weapon::{Weapon, WeaponTable, MAX_WEAPONS};
use sim::worm::Worm;

// ── 夹具 ────────────────────────────────────────────────────────

/// 地板的高度。炮弹从它上方发射，于是"撞地"和"出界"是两件可以分开的事。
const FLOOR_Y: i32 = 400;

/// 一个**没有虫子**的世界。
///
/// 没有虫子是刻意的：`worm_at` 的命中判定会抢在地形之前终结炮弹
/// （`step.rs` 的终结顺序），于是一只站错位置的虫子会让下面每一条
/// "它撞到了地形"的断言变成"它撞到了虫子" —— 而两者都是 `Impact`，
/// 事件上分不出来。要测直接命中的那一条自己摆一只（见
/// [`a_direct_hit_terminates_at_the_worm_not_the_terrain`]）。
fn spec() -> SimSpec {
    SimSpec {
        seed: 0x9EED_0002,
        gravity: Fx::ratio(15, 100),
        // 风为 0：这个文件里每一发的落点都要能手算，而风是每回合重抽的。
        // 风自己有专门的测试（`tests/turn.rs`）。
        wind_max: Fx::ZERO,
        turn_ticks: 0,
        teams: 0,
        worms_per_team: 0,
        worm_hp: 0,
    }
}

struct Arena {
    st: Box<State>,
    sc: Box<Scratch>,
    ev: Box<EventSink>,
    log: Vec<(u32, Event)>,
}

impl Arena {
    /// 空世界（全空气）。出界那几条用它。
    fn empty() -> Arena {
        let mut a = Arena {
            st: bytemuck::zeroed_box::<State>(),
            sc: bytemuck::zeroed_box::<Scratch>(),
            ev: Box::new(EventSink::default()),
            log: Vec::new(),
        };
        a.st.init(&spec());
        a.st.load_default_content();
        a
    }

    /// 空世界 + 一张平地板。
    fn floored() -> Arena {
        let mut a = Arena::empty();
        for y in FLOOR_Y as usize..TH {
            for x in 0..TW {
                a.st.terrain.cells[y * TW + x] = 255;
            }
        }
        a
    }

    /// 发一发。`kind` 是武器槽位 —— 终结路径要查武器表（爆炸半径、挖除强度）。
    fn shoot(&mut self, x: i32, y: i32, vx: Fx, vy: Fx, kind: u16, fuse: u32) -> bool {
        let pos = Vec2::new(Fx::from_int(x), Fx::from_int(y));
        self.st.spawn_projectile(pos, Vec2::new(vx, vy), kind, fuse)
    }

    fn step(&mut self) {
        self.ev.clear();
        let t = self.st.tick;
        sim_step(&mut self.st, &mut self.sc, &[], &mut self.ev);
        for e in self.ev.as_slice() {
            self.log.push((t, *e));
        }
        assert_eq!(self.ev.dropped, 0, "事件缓冲在第 {t} tick 溢出了");
    }

    fn run(&mut self, ticks: u32) {
        for _ in 0..ticks {
            self.step();
        }
    }

    /// 跑到所有炮弹都终结，返回用了几个 tick。**有上限** ——
    /// 一个跑到超时的测试要以"炮弹没终结"的样子失败，不是挂住。
    fn run_until_quiet(&mut self, limit: u32) -> u32 {
        for n in 0..limit {
            if self.st.proj_count == 0 && n > 0 {
                return n;
            }
            self.step();
        }
        panic!(
            "{} projectiles still airborne after {limit} ticks",
            self.st.proj_count
        );
    }

    /// 日志里终结了抛射物的那些事件（`EventKind::terminates_projectile`）。
    ///
    /// 用那个函数而不是在这里列三种 kind：**一份定义**。列一遍的话，
    /// 下一个终结路径加进来的那天这个夹具会悄悄地错，而它错的方向是
    /// "更容易通过"。
    fn ends(&self) -> Vec<(u32, Event)> {
        self.log
            .iter()
            .copied()
            .filter(|(_, e)| {
                EventKind::from_u8(e.kind).is_some_and(EventKind::terminates_projectile)
            })
            .collect()
    }

    fn of(&self, k: EventKind) -> Vec<(u32, Event)> {
        self.log
            .iter()
            .copied()
            .filter(|(_, e)| e.kind == k as u8)
            .collect()
    }
}

/// 不挖洞、不伤人、受风无关的"石头"，装在一个空槽位上。
///
/// 存在的理由：下面好几条测的是**飞行和终结**，而一把会挖洞的武器
/// 在落点附近改地形，于是"它撞到了哪"和"它把那儿挖掉了"纠缠在一起。
fn rock() -> Weapon {
    Weapon {
        max_power: Fx::from_int(12),
        blast_r: 0,
        blast_core: 0,
        damage: 0,
        fuse: 0,
        carve: 0,
        effects: 0,
        flags: 0,
        _pad: 0,
    }
}

const ROCK: u16 = 8;
const _: () = assert!((ROCK as usize) < MAX_WEAPONS);

fn arena_with_rock() -> Arena {
    let mut a = Arena::floored();
    a.st.weapons.slots[ROCK as usize] = rock();
    a
}

/// 一道一像素厚、从天花板到地板的竖墙。
fn wall_at(t: &mut Terrain, x: usize) {
    for y in 0..FLOOR_Y as usize {
        t.cells[y * TW + x] = 255;
    }
}

// ── 同一 tick 多发（M0 剧本里的那条边界） ────────────────────────

/// 同一 tick 发出去的每一发都有自己的槽位，而且每一发**恰好**终结一次。
///
/// M0 的剧本里这条是"两发同 tick"。M2 的回合规则（一个回合一发）让它
/// 在剧本里无法表达，但它在模拟里一点都不罕见：子母弹、霰弹、连环爆
/// 都会在一个 tick 里要很多个槽位（§16.4 的 `effects`）。
#[test]
fn every_shot_in_one_tick_gets_its_own_slot() {
    let mut a = arena_with_rock();

    // 八个不同的方向 —— 全同的八发会在同一个像素上终结，于是"八个槽位"
    // 和"一个槽位被写了八遍"给出同一份事件流。
    let n = 8;
    for i in 0..n {
        assert!(
            a.shoot(
                400 + i * 20,
                100,
                Fx::ratio(i - 4, 2),
                Fx::from_int(1),
                ROCK,
                0
            ),
            "第 {i} 发没发出去"
        );
    }
    assert_eq!(a.st.proj_count, n as u32);

    a.run_until_quiet(2000);

    let ends = a.ends();
    assert_eq!(ends.len(), n as usize, "每一发恰好一个终结事件");
    let mut slots: Vec<u16> = ends.iter().map(|(_, e)| e.slot).collect();
    slots.sort_unstable();
    slots.dedup();
    assert_eq!(slots.len(), n as usize, "有两发共用了一个槽位");
    assert_eq!(a.st.proj_count, 0);
    assert!(a.st.projectiles.iter().all(|p| p.alive == 0));
}

/// 槽位耗尽时**多出来的那些发不出去**，而且已经在飞的那些不受影响。
///
/// `determinism.rs` 测的是"两边丢得一样"，这里测的是"丢的是哪些"。
#[test]
fn slot_exhaustion_rejects_the_new_shot_not_an_old_one() {
    let mut a = arena_with_rock();

    for i in 0..MAX_PROJECTILES {
        assert!(
            a.shoot(500, 100, Fx::ZERO, Fx::from_int(i as i32 % 2 + 1), ROCK, 0),
            "第 {i} 发该发得出去"
        );
    }
    assert_eq!(a.st.proj_count, MAX_PROJECTILES as u32);
    assert!(
        !a.shoot(500, 100, Fx::ZERO, Fx::from_int(1), ROCK, 0),
        "第 {} 发该被拒绝",
        MAX_PROJECTILES + 1
    );
    // 被拒绝不等于"顶掉了别人"：计数不变，而且在飞的那些全都还在。
    assert_eq!(a.st.proj_count, MAX_PROJECTILES as u32);
    assert!(a.st.projectiles.iter().all(|p| p.alive != 0));

    a.run_until_quiet(2000);
    assert_eq!(
        a.ends().len(),
        MAX_PROJECTILES,
        "被拒绝的那一发不该有终结事件"
    );
}

// ── 方向上的几条边界（M0 剧本里的正下方 / 正左 / 正上） ───────────

/// 正下方：落点和炮口同一列。
#[test]
fn straight_down_lands_directly_below_the_muzzle() {
    let mut a = arena_with_rock();
    a.shoot(512, 100, Fx::ZERO, Fx::from_int(4), ROCK, 0);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::Impact),
        "下面有地板，所以它该撞地而不是出界"
    );
    let (px, py) = ends[0].1.pos.to_px();
    assert_eq!(px, 512, "横向速度是 0，落点不该偏");
    assert_eq!(py, FLOOR_Y, "它该停在地板那一行，不是穿进去");
}

/// 正左：撞到左边的墙，而不是穿过去。
#[test]
fn straight_left_stops_at_the_wall_on_its_left() {
    let mut a = arena_with_rock();
    // 一道**一像素厚**的竖墙。厚墙测不出子步进：穿一像素的炮弹
    // 在一道 8 像素厚的墙上照样会停下来。
    //
    // 墙要**从天花板一直到地板**：炮弹一路在下坠（这里没有"无重力"
    // 选项），一道只有 100 像素高的墙会被它从下面绕过去，而那时候
    // 失败信息说的是"它停在了 x = 155"——一个和墙无关的数字。
    wall_at(&mut a.st.terrain, 300);

    a.shoot(500, 150, Fx::from_int(-6), Fx::ZERO, ROCK, 0);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    let (px, _) = ends[0].1.pos.to_px();
    assert_eq!(px, 300, "它该停在墙那一列");
}

/// 子步进的全部内容：**速度再快也不穿一像素厚的墙**（§4.3）。
///
/// 证伪闸：把 `step_projectiles` 里的 `steps` 写成 1，这条立刻变红
/// （炮弹一步跨过 30 像素，墙在那一步中间）。
#[test]
fn a_fast_shot_cannot_pass_through_a_one_pixel_wall() {
    for speed in [2, 6, 17, 30] {
        let mut a = arena_with_rock();
        wall_at(&mut a.st.terrain, 700);
        // 出发点按速度算，让每一发都飞 8 个 tick —— 慢的那一发从 100
        // 出发的话会先掉到地板上（重力关不掉），于是失败信息说的是
        // "它停在了 x = 214"，一个和墙无关的数字。
        a.shoot(700 - speed * 8, 150, Fx::from_int(speed), Fx::ZERO, ROCK, 0);
        a.run_until_quiet(500);

        let ends = a.ends();
        assert_eq!(ends.len(), 1, "speed {speed}");
        let (px, _) = ends[0].1.pos.to_px();
        assert_eq!(
            EventKind::from_u8(ends[0].1.kind),
            Some(EventKind::Impact),
            "speed {speed}: 它穿过了墙然后飞出了地图（落点 x = {px}）"
        );
        assert_eq!(px, 700, "speed {speed}: 它该停在墙那一列");
    }
}

/// 最慢的一发也会动、也会落地。
///
/// `want = floor(span) + 1`，而 `span >= 0` —— 所以步数至少是 1，
/// 一发速度小于 1 像素/tick 的炮弹**不会原地冻住**。
/// （`step.rs` 里那条 `want < 1` 因此是一道守门，不是一条可达分支：
/// 它守的是将来有人把 `span` 的公式改成带符号的那一天。）
#[test]
fn the_weakest_possible_shot_still_moves_and_still_lands() {
    let mut a = arena_with_rock();
    a.shoot(512, 100, Fx::EPS, Fx::ZERO, ROCK, 0);

    let start = a.st.projectiles[0].pos;
    a.step();
    let after = a.st.projectiles[0].pos;
    assert_ne!(
        (after.x.to_bits(), after.y.to_bits()),
        (start.x.to_bits(), start.y.to_bits()),
        "一发力度最小的炮弹原地冻住了 —— 它永远不会终结，槽位永远收不回"
    );

    // 重力接手，于是它照样落地。
    let n = a.run_until_quiet(500);
    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    assert!(n > 10, "它应该是慢慢落下来的，{n} tick 太快了");
}

// ── 世界边界：上面不是墙，下面和两侧是 ───────────────────────────

/// 高抛过顶：`py < 0` **不算出界**，炮弹会飞到画面上方再掉回来。
///
/// 这是经典行为，而且它是一条真分支（`step.rs` 里 `py >= 0 &&` 那一句）。
/// 去掉那个判断的症状不是崩溃：`Terrain::at` 在界外给空气，所以炮弹
/// 照样飞 —— 但 `is_solid` 会在 y 为负时读到界外，而那依赖于一个
/// 边界约定，不是一条规则。
#[test]
fn the_top_of_the_world_is_not_a_wall() {
    let mut a = arena_with_rock();
    a.shoot(300, 100, Fx::from_int(1), Fx::from_int(-12), ROCK, 0);

    let mut min_y = i32::MAX;
    let mut went_above = false;
    for _ in 0..600 {
        if a.st.proj_count == 0 {
            break;
        }
        let (_, py) = a.st.projectiles[0].pos.to_px();
        min_y = min_y.min(py);
        went_above |= py < 0;
        a.step();
    }

    assert!(went_above, "它最高只到 y = {min_y}，没飞出画面上方");
    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::Impact),
        "它该掉回来撞地，而不是在上边界消失"
    );
    let (_, py) = ends[0].1.pos.to_px();
    assert_eq!(py, FLOOR_Y);
}

/// 满力度横飞：从侧边出界。
#[test]
fn a_full_power_shot_leaves_the_world_sideways() {
    let mut a = arena_with_rock();
    a.shoot(900, 100, Fx::from_int(12), Fx::from_int(-4), ROCK, 0);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::OutOfBounds)
    );
    let (px, _) = ends[0].1.pos.to_px();
    assert!(px >= WORLD_W, "它该是从右边界出去的，落点 x = {px}");
}

/// 世界底边**是**一条边界：没有地板的话炮弹掉出去，不是停在底边。
#[test]
fn the_bottom_of_the_world_is_a_boundary() {
    let mut a = Arena::empty(); // 全空气，没有地板
    a.st.weapons.slots[ROCK as usize] = rock();
    a.shoot(512, 100, Fx::ZERO, Fx::from_int(6), ROCK, 0);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::OutOfBounds)
    );
    let (_, py) = ends[0].1.pos.to_px();
    assert!(py >= WORLD_H, "出界点该在底边之外，实际 y = {py}");
}

// ── 子步闸 ──────────────────────────────────────────────────────

/// 速度荒谬的那一发被掐掉，而且**这件事是可观测的、不挖洞的**。
///
/// 两条断言都要：
/// - 可观测，因为静默掐掉的症状是"炮弹飞到一半消失了"，而那查不出来；
/// - 不挖洞，因为它不是一次命中 —— 一个参数错误不该改变地形。
#[test]
fn an_absurd_speed_trips_the_substep_gate_without_carving() {
    let mut a = Arena::floored();
    let before: Vec<u8> = a.st.terrain.cells.to_vec();

    // 0 号是火箭筒（会挖洞），刻意选它：如果闸那条路径顺手挖了洞，
    // 这条测试要能看见。
    let speed = MAX_SUBSTEPS as i32 + 2;
    a.shoot(512, 100, Fx::from_int(speed), Fx::ZERO, 0, 0);
    a.step();

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::SubstepLimit)
    );
    assert!(
        ends[0].1.param > MAX_SUBSTEPS as i32,
        "param 该是它要的子步数（{}），这样日志能看出离谱到什么程度",
        ends[0].1.param
    );
    assert!(
        a.of(EventKind::TerrainCarved).is_empty(),
        "子步闸挖了洞 —— 一个参数错误改变了地形"
    );
    assert!(
        a.st.terrain.cells.iter().eq(before.iter()),
        "地形变了，而这一发根本没命中任何东西"
    );
    assert_eq!(a.st.proj_count, 0);
}

/// 刚好在闸下面的那一发**飞得出去** —— 否则闸的位置就不是我们写的那个。
#[test]
fn a_shot_just_under_the_gate_still_flies() {
    let mut a = arena_with_rock();
    // want = floor(span) + 1，所以 span = MAX_SUBSTEPS - 1 时 want 刚好等于闸。
    a.shoot(
        512,
        100,
        Fx::ZERO,
        Fx::from_int(MAX_SUBSTEPS as i32 - 1),
        ROCK,
        0,
    );
    a.run_until_quiet(100);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::Impact),
        "闸把一发合法速度的炮弹掐掉了"
    );
}

// ── 引信 ────────────────────────────────────────────────────────

/// 什么都没撞到的一发由引信收场，而且**时间是写下来的那个**。
#[test]
fn a_fuse_ends_a_flight_that_hits_nothing() {
    const FUSE: u32 = 10;
    let mut a = Arena::empty();
    // 1 号是手雷（有引信、会挖洞），但这里的 `fuse` 由调用方给 ——
    // `spawn_projectile` 的参数，不是武器表里的值。两者的关系在
    // `step.rs::fire` 里（它从表里取），这条测的是引信本身。
    a.shoot(512, 50, Fx::from_int(1), Fx::from_int(-1), 1, FUSE);

    let n = a.run_until_quiet(200);
    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].1.kind),
        Some(EventKind::Impact),
        "引信到点也是一次 Impact —— 一样挖洞、一样伤人"
    );
    assert_eq!(
        ends[0].0,
        FUSE - 1,
        "引信每 tick 减一，所以第 {} tick 就该炸",
        FUSE - 1
    );
    assert_eq!(n, FUSE, "跑了 {n} tick 才静下来");
    // 空爆照样发一条 `TerrainCarved`，哪怕周围一粒土都没有：那个事件说的是
    // **"这一块可能变了，重新上传"**，而不是"这里真的被挖掉了"。
    // 判断"到底有没有字节变化"要把挖之前的那一块存下来再比，而那比
    // 多上传一个 48×48 的小块贵得多。
    assert_eq!(a.of(EventKind::TerrainCarved).len(), 1);
    assert!(
        a.st.terrain.cells.iter().all(|&c| c == 0),
        "空世界里挖了一刀之后居然有土了"
    );
}

/// 引信不会抢在撞地前面 —— 两条终结路径是**先到先得**，不是其中一条优先。
#[test]
fn an_impact_beats_a_long_fuse() {
    let mut a = arena_with_rock();
    a.shoot(512, 100, Fx::ZERO, Fx::from_int(6), ROCK, 10_000);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1, "一发不该终结两次");
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    let (_, py) = ends[0].1.pos.to_px();
    assert_eq!(py, FLOOR_Y, "它是撞地炸的，不是引信到点炸的");
}

/// 引信为 0 = 触发引爆，不是"立刻炸"。
///
/// 这一条看起来像废话，但 `fuse: 0` 在 `step_projectiles` 里走的是
/// `if fuse > 0` 的否定分支 —— 写成 `fuse -= 1` 再判零的话，0 会
/// 下溢成 `u32::MAX`（release 下不 panic），症状是"引信武器永远不炸"。
#[test]
fn a_zero_fuse_means_contact_detonation_not_instant_detonation() {
    let mut a = arena_with_rock();
    a.shoot(512, 100, Fx::ZERO, Fx::from_int(2), ROCK, 0);

    a.step();
    assert_eq!(a.st.proj_count, 1, "它在出生那一 tick 就炸了");
    assert!(a.ends().is_empty());

    a.run_until_quiet(500);
    assert_eq!(a.ends().len(), 1);
    assert_eq!(
        a.st.projectiles[0].fuse, 0,
        "fuse 不该下溢（u32::MAX 的症状是永远不炸）"
    );
}

// ── 终结顺序：出界 → 虫子 → 地形 ────────────────────────────────

/// 直接命中一只虫子时，终结点在虫子身上，不在它后面的地形上。
///
/// 这条验的是 `step.rs` 里那个写下来的顺序。顺序反过来的症状很微妙：
/// 贴着墙站的虫子会被"穿过去"打到墙上，伤害因此按墙的位置算 ——
/// 一个"明明打中了却只掉一点血"的抱怨。
#[test]
fn a_direct_hit_terminates_at_the_worm_not_the_terrain() {
    let mut a = arena_with_rock();
    // 手摆一只，不走 `place_worms`：这个文件的 spec 里一只虫子都没有，
    // 而这一条需要**恰好一只**，位置还得是算得出来的。
    let mut w = Worm::default();
    assert!(w.place(&a.st.terrain, &sim::rules::Rules::m6_default(), 600, 100));
    a.st.worms[0] = w;

    let (x0, _, y0, y1) = sim::worm::body_box(600, a.st.worms[0].y as i32);
    // 近距离、高速、瞄身体中段：这一发在飞到虫子之前只会下坠一两个像素。
    // 远距离的话重力会让它先撞地，而失败信息会说"它撞的是别的东西"——
    // 对的结论，但指向一个错的原因。
    let muzzle_y = a.st.worms[0].y as i32 - 4;
    assert!(muzzle_y > y0 && muzzle_y <= y1, "炮口得瞄在身体那几行上");
    a.shoot(560, muzzle_y, Fx::from_int(12), Fx::ZERO, ROCK, 0);
    a.run_until_quiet(500);

    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    let (px, _) = ends[0].1.pos.to_px();
    // 终结点在身体的**左边缘上**：`worm_at` 在第一个落进身体盒子的
    // 子步就终结它，而子步最多走 1 像素。
    assert!(
        px >= x0 && px <= x0 + 1,
        "终结点 x = {px} 不在身体左边缘（{x0}）上"
    );
}

// ── 全局不变量 ──────────────────────────────────────────────────

/// 随便发什么，**每一发都会终结**，而且槽位都收得回来。
///
/// 上面每一条都在钉一条具体路径；这一条是兜底：三道闸（出界、子步、
/// 引信）加在一起必须覆盖全部情形。少一种情形的症状是槽位慢慢被
/// 占满，然后"开火没反应" —— 离原因很远。
#[test]
fn every_shot_terminates_no_matter_where_it_points() {
    let mut a = arena_with_rock();
    let mut rng = Rng::new(0xC0FF_EE42);
    let mut fired = 0u32;

    for t in 0..400u32 {
        // 每 4 tick 发一发，于是场上同时有好几发在飞（槽位分配也被跑到）。
        if t % 4 == 0 {
            let ang = sim::trig::Angle::from_steps(rng.range(0, 1023));
            let speed = Fx::from_int(rng.range(1, 12));
            let d = sim::trig::dir(ang).scale(speed);
            let x = rng.range(32, WORLD_W - 32);
            let y = rng.range(32, FLOOR_Y - 32);
            // 引信有时为 0（触发引爆），有时很短 —— 两条路径都要被跑到。
            let fuse = if rng.range(0, 1) == 0 {
                0
            } else {
                rng.range(1, 90) as u32
            };
            if a.shoot(x, y, d.x, d.y, ROCK, fuse) {
                fired += 1;
            }
        }
        a.step();
    }

    let n = a.run_until_quiet(3000);
    assert!(fired >= 100, "只发了 {fired} 发，样本太小");
    assert_eq!(
        a.ends().len() as u32,
        fired,
        "终结事件数 != 发射数（有炮弹卡住，或者有一发终结了两次）"
    );
    assert_eq!(a.st.proj_count, 0, "{n} tick 之后还有槽位没收回");
    assert!(a.st.projectiles.iter().all(|p| p.alive == 0));
}

/// 同一组发射在两份状态上给出同样的字节 —— 包括**槽位分配的顺序**。
///
/// `determinism.rs` 已经测了整个场景的确定性。这一条单独盯槽位分配：
/// 它是 `State` 里唯一一处"找第一个空位"的线性扫描（§4.7），而一个
/// 随机化或者环形的分配器会让两边的槽位编号错开 —— 哈希立刻不同，
/// 但只在第二发之后。
#[test]
fn slot_allocation_order_is_part_of_the_contract() {
    let mut runs = Vec::new();
    for _ in 0..2 {
        let mut a = arena_with_rock();
        for i in 0..6 {
            a.shoot(200 + i * 60, 80, Fx::ratio(i - 3, 2), Fx::ZERO, ROCK, 0);
            a.step();
        }
        // 中间杀掉一发（撞地），于是下一发要复用那个空位。
        a.run(120);
        for i in 0..6 {
            a.shoot(200 + i * 60, 80, Fx::ratio(3 - i, 2), Fx::ZERO, ROCK, 0);
            a.step();
        }
        a.run_until_quiet(2000);
        runs.push(
            a.ends()
                .iter()
                .map(|(t, e)| (*t, e.slot))
                .collect::<Vec<_>>(),
        );
    }
    assert_eq!(runs[0], runs[1]);
    assert!(runs[0].len() == 12, "十二发都该终结");
    // 配对检查：槽位真的被复用了（不是 0..12 一路往上数），
    // 否则这条测的是一个不存在的线性扫描。
    let slots: Vec<u16> = runs[0].iter().map(|(_, s)| *s).collect();
    let max = *slots.iter().max().unwrap();
    assert!(
        (max as usize) < 12,
        "槽位编号最大到了 {max}，空位没有被复用"
    );
}

/// 手雷会弹（`W_BOUNCE`）：引信还在走的时候撞地不爆，弹起来，直到引信到点
/// 才空爆。golden 场景里那一颗手雷是高抛空爆、根本没碰地 —— 这条路径只有
/// 这里在跑。
#[test]
fn a_grenade_bounces_until_its_fuse_runs_out() {
    let mut a = Arena::floored();
    // 槽 1 是手雷。离地板 20 像素、直直往下砸，引信 60 tick。
    a.shoot(512, FLOOR_Y - 20, Fx::ZERO, Fx::from_int(4), 1, 60);
    let mut went_up = false;
    for _ in 0..59 {
        a.step();
        if a.st.projectiles[0].alive != 0 && a.st.projectiles[0].vel.y < Fx::ZERO {
            went_up = true;
        }
    }
    assert!(
        a.ends().is_empty(),
        "引信到点之前它不该终结 —— 撞地应该是一次弹跳"
    );
    assert!(
        went_up,
        "撞地之后速度该朝上（被法线反射），否则它只是贴在地上"
    );
    a.run_until_quiet(10);
    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    // tick 从 0 数起，引信每 tick 减一 —— 和 `a_fuse_ends_a_flight_that_hits_nothing` 同一个约定。
    assert_eq!(ends[0].0, 59, "它该在引信到点的那一 tick（第 59 tick）空爆");
}

/// 同一把会弹的武器，引信是 0 的时候撞地就爆 —— 没有引信的弹跳会永远
/// 弹下去，而那个抛射物永远占着槽位、回合永远等不到结束。
#[test]
fn a_bouncing_weapon_without_a_fuse_explodes_on_contact() {
    let mut a = Arena::floored();
    a.shoot(512, FLOOR_Y - 20, Fx::ZERO, Fx::from_int(4), 1, 0);
    a.run_until_quiet(100);
    let ends = a.ends();
    assert_eq!(ends.len(), 1);
    assert_eq!(EventKind::from_u8(ends[0].1.kind), Some(EventKind::Impact));
    assert!(
        ends[0].0 < 10,
        "没有引信：第一次碰地就该爆，它在第 {} tick 才爆",
        ends[0].0
    );
}

/// 集束炸弹（槽 3）：母弹落地炸开，撒出 5 颗子弹（槽 4），每颗落地再炸一次。
/// golden 场景里没有它 —— 这条路径只有这里在跑。
#[test]
fn a_cluster_bomb_scatters_five_bomblets_that_each_explode() {
    let mut a = Arena::floored();
    a.shoot(512, FLOOR_Y - 30, Fx::ZERO, Fx::from_int(3), 3, 0);
    a.run_until_quiet(300);
    let impacts = a.of(EventKind::Impact);
    assert_eq!(impacts.len(), 6, "母弹 1 次 + 子弹 5 次");
    let parent_tick = impacts[0].0;
    assert!(
        impacts[1..].iter().all(|(t, _)| *t > parent_tick),
        "子弹该在母弹之后才炸"
    );
    // 左右对称的扇形：子弹的落点分在母弹两侧，而且不全在同一个像素上。
    let (px, _) = impacts[0].1.pos.to_px();
    let left = impacts[1..]
        .iter()
        .filter(|(_, e)| e.pos.to_px().0 < px)
        .count();
    let right = impacts[1..]
        .iter()
        .filter(|(_, e)| e.pos.to_px().0 > px)
        .count();
    assert_eq!((left, right), (2, 2), "两颗往左、两颗往右、一颗直上直下");
    assert_eq!(a.st.proj_count, 0);
}

/// 子弹那把武器（槽 4）`max_power = 0`，所以它不能被直接发射。
#[test]
fn the_bomblet_cannot_be_selected_as_a_weapon() {
    let t = WeaponTable::m2_default();
    assert!(t.get(3).is_valid() && t.get(3).clusters());
    assert!(!t.get(4).is_valid(), "子弹被当成一把可选的武器了");
}
