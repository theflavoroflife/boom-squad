//! 地形密度场的测试（OVERVIEW §4.1–§4.6）。
//!
//! ## 这个文件和 `determinism.rs` 的分工
//!
//! `determinism.rs` 问「同样的输入是不是给出同样的字节」。
//! 这个文件问的是另一类问题：**那几条让确定性成立的性质还在不在**。
//!
//! | 性质 | 为什么它是前提，不是细节 |
//! |---|---|
//! | 饱和减可交换 → 挖洞与顺序无关 | 同一 tick 多发爆炸的处理顺序将来可能变（并行、排序） |
//! | 挖洞只动返回的那个矩形 | 脏矩形是「爆炸成本与地图大小无关」的全部依据（§4.6） |
//! | 返回的矩形 == `Rect::from_circle` | 宿主用后者算上传范围；两者分叉 = 有一条地形永远不刷新 |
//! | 法线的退化情形有定义 | 没有定义，就会有人把它实现成依赖历史状态的版本 |
//! | 测试地图的地表落在一个与种子无关的带里 | golden 场景的八个摆位和开局炮口因此对**任意种子**都在空中 |
//!
//! 每一条都配一个"去掉机制必须变红"的反面断言（§14 的证伪闸）——
//! 一个永远通过的测试和没有测试是一回事。

use sim::fx::Fx;
use sim::golden;
use sim::terrain::{Rect, Terrain, SOLID, TH, TW};
use sim::trig::Angle;
use sim::undo::Undo;
use sim::{turn, worm, State};

/// 堆上的空地形。512 KB，别放栈上。
fn blank() -> Box<Terrain> {
    bytemuck::zeroed_box::<Terrain>()
}

/// 全实体的地形 —— 挖洞测试要一块干净的料。
fn solid_block() -> Box<Terrain> {
    let mut t = blank();
    for c in t.cells.iter_mut() {
        *c = 255;
    }
    t
}

fn map(seed: u64) -> Box<Terrain> {
    let mut t = blank();
    t.fill_test_map(seed);
    t
}

// ── Rect：派生数据只有一份实现 ───────────────────────────────────

#[test]
fn empty_rect_is_representable_without_a_sentinel() {
    assert!(Rect::EMPTY.is_empty());
    assert_eq!(Rect::EMPTY.len(), 0);
    // 左闭右开的全部意义：一次完全落在界外的爆炸要能说「什么都不用上传」。
    assert!(Rect::from_circle(-100, -100, 8).is_empty());
    assert!(Rect::from_circle(TW as i32 + 100, 10, 8).is_empty());
    assert!(Rect::from_circle(10, TH as i32 + 100, 8).is_empty());
    // 半径为负是参数错误，不是 panic。
    assert!(Rect::from_circle(500, 400, -1).is_empty());
}

#[test]
fn from_circle_is_clamped_to_the_field_and_inclusive_of_the_rim() {
    let r = Rect::from_circle(500, 400, 10);
    assert_eq!(
        (r.x0, r.y0, r.x1, r.y1),
        (490, 390, 511, 411),
        "the rim pixel at cx+r must be inside: x1 = cx + r + 1"
    );
    assert_eq!(r.len(), 21 * 21);

    // 贴边时只裁掉界外那部分，不整体平移。
    let e = Rect::from_circle(2, 2, 10);
    assert_eq!((e.x0, e.y0, e.x1, e.y1), (0, 0, 13, 13));
    let f = Rect::from_circle(TW as i32 - 1, TH as i32 - 1, 4);
    assert_eq!((f.x1, f.y1), (TW as u16, TH as u16));
}

#[test]
fn whole_covers_the_field_exactly() {
    assert_eq!(Rect::WHOLE.len(), TW * TH);
    assert!(Rect::WHOLE.contains(0, 0));
    assert!(Rect::WHOLE.contains(TW as i32 - 1, TH as i32 - 1));
    assert!(!Rect::WHOLE.contains(TW as i32, 0));
    assert!(!Rect::WHOLE.contains(-1, 0));
}

#[test]
fn union_treats_the_empty_rect_as_identity() {
    let a = Rect::from_circle(100, 100, 5);
    assert_eq!(a.union(Rect::EMPTY), a);
    assert_eq!(Rect::EMPTY.union(a), a);
    assert_eq!(Rect::EMPTY.union(Rect::EMPTY), Rect::EMPTY);

    let b = Rect::from_circle(300, 200, 5);
    let u = a.union(b);
    assert_eq!((u.x0, u.y0, u.x1, u.y1), (95, 95, 306, 206));
    assert_eq!(u, b.union(a), "union must be commutative");
}

// ── 挖洞 ────────────────────────────────────────────────────────

#[test]
fn carve_returns_exactly_the_rect_the_host_would_compute() {
    // 宿主拿到的是 `TerrainCarved(pos, radius)`，经 `Event::carved_rect`
    // （= FFI 的 `sim_carved_rect`）换成矩形，而那个函数底下就是
    // `from_circle`。这两个数分叉的症状是「有一小条地形永远不刷新」，极难查。
    let mut t = solid_block();
    for &(cx, cy, r) in &[(500, 400, 24), (5, 5, 24), (TW as i32 - 3, 100, 24)] {
        let got = t.carve_circle(cx, cy, r, r / 2, 255, &mut Undo::Off);
        assert_eq!(
            got,
            Rect::from_circle(cx, cy, r),
            "carve_circle and Rect::from_circle disagree at ({cx}, {cy}, r={r})"
        );
    }
}

/// 事件 → 矩形那一步也必须和 `carve_circle` 返回的那个矩形相等。
///
/// 这条和上一条不是一回事：上一条验的是 sim 内部两个函数一致，
/// 这一条验的是**宿主顺着事件走到的那个矩形**和真正被挖的那块地形一致。
/// 中间那三步换算（定点取整、圆→矩形、裁到场内）就是 §4.1 不许宿主
/// 自己写的那三步。
#[test]
fn the_rect_a_host_reaches_through_the_event_is_the_rect_that_was_carved() {
    use sim::fx::Vec2;
    use sim::{Event, EventKind};

    for &(cx, cy) in &[(500, 400), (5, 5), (TW as i32 - 3, 100), (-40, -40)] {
        let mut t = solid_block();
        // 事件里的 pos 是 Q16.16，而且**带小数** —— 撞地点几乎不会正好
        // 落在格子中心。带小数才是真实情形，所以这里刻意加半格。
        let pos = Vec2::new(
            Fx::from_int(cx) + Fx::ratio(1, 2),
            Fx::from_int(cy) + Fx::ratio(1, 2),
        );
        let (px, py) = pos.to_px();
        let carved = t.carve_circle(px, py, 24, 12, 255, &mut Undo::Off);

        let ev = Event::new(EventKind::TerrainCarved, 0, pos, 24);
        assert_eq!(
            ev.carved_rect(),
            carved,
            "the host would upload a different rect than was carved at ({cx}, {cy})"
        );
    }

    // 别的事件给空矩形 —— 宿主因此不需要自己写一个 kind 分支。
    // 反面断言：如果 `carved_rect` 不看 kind，这一条会红。
    let pos = Vec2::new(Fx::from_int(500), Fx::from_int(400));
    for kind in [
        EventKind::Impact,
        EventKind::OutOfBounds,
        EventKind::SubstepLimit,
    ] {
        assert!(
            Event::new(kind, 0, pos, 24).carved_rect().is_empty(),
            "{kind:?} should not ask the host to upload anything"
        );
    }
}

#[test]
fn carve_touches_nothing_outside_the_returned_rect() {
    // 这条性质就是「爆炸成本与地图大小无关」的全部依据（§4.6）。
    let mut t = solid_block();
    let before = *t;
    let rect = t.carve_circle(500, 400, 24, 12, 255, &mut Undo::Off);
    assert!(!rect.is_empty());

    let mut changed_inside = 0u32;
    for y in 0..TH as i32 {
        for x in 0..TW as i32 {
            let i = y as usize * TW + x as usize;
            if t.cells[i] == before.cells[i] {
                continue;
            }
            assert!(
                rect.contains(x, y),
                "({x}, {y}) changed but lies outside the dirty rect {rect:?}"
            );
            changed_inside += 1;
        }
    }
    // 证伪闸：真的改了东西。不然上面那个循环对一个没动过的场也成立。
    assert!(
        changed_inside > 0,
        "the carve changed nothing: the loop above proves nothing"
    );
}

#[test]
fn carving_is_order_independent() {
    // `saturating_sub` 可交换 —— 所以同一 tick 里两发重叠的爆炸，
    // 谁先谁后不影响结果。换成乘性衰减这条就破了，而症状是
    // 「两个客户端在同一 tick 两发同时命中时不同步」。
    let a = (500, 400, 24, 12, 200u8);
    let b = (512, 408, 20, 10, 170u8);

    let mut ab = solid_block();
    ab.carve_circle(a.0, a.1, a.2, a.3, a.4, &mut Undo::Off);
    ab.carve_circle(b.0, b.1, b.2, b.3, b.4, &mut Undo::Off);

    let mut ba = solid_block();
    ba.carve_circle(b.0, b.1, b.2, b.3, b.4, &mut Undo::Off);
    ba.carve_circle(a.0, a.1, a.2, a.3, a.4, &mut Undo::Off);

    assert_eq!(
        ab.cells, ba.cells,
        "carve order changed the result: the falloff is no longer commutative"
    );
    // 证伪闸：两个圈真的重叠了，否则顺序当然无关。
    assert!(ab.cells[400 * TW + 506] < 255);
}

#[test]
fn full_power_carve_is_idempotent() {
    let mut t = solid_block();
    t.carve_circle(300, 300, 16, 16, 255, &mut Undo::Off);
    let once = *t;
    t.carve_circle(300, 300, 16, 16, 255, &mut Undo::Off);
    assert_eq!(once.cells, t.cells, "re-carving an empty hole changed it");
    assert_eq!(t.at(300, 300), 0);
    assert!(!t.is_solid(300, 300));
}

#[test]
fn carve_has_a_soft_rim_not_a_hard_edge() {
    // 外环线性衰减 —— 那一圈就是渲染拿到的抗锯齿边，也是 `u8` 而不是
    // `bool` 的全部理由。如果边是硬的，这个断言会垮。
    let mut t = solid_block();
    t.carve_circle(500, 400, 24, 8, 255, &mut Undo::Off);
    assert_eq!(t.at(500, 400), 0, "the core should be fully removed");

    let mut soft = 0u32;
    for x in 500..500 + 24 {
        let d = t.at(x, 400);
        if d > 0 && d < 255 {
            soft += 1;
        }
    }
    assert!(
        soft >= 8,
        "only {soft} partially-carved cells along the radius: the rim is hard"
    );
}

#[test]
fn degenerate_carve_parameters_do_not_panic() {
    let mut t = solid_block();
    // 零力度 = 什么都没发生，而且脏矩形是空的（宿主因此不上传）。
    assert!(t
        .carve_circle(500, 400, 24, 12, 0, &mut Undo::Off)
        .is_empty());
    assert_eq!(t.at(500, 400), 255);
    // 核心半径 > 外半径：夹成「全挖」，不是掉房间。武器参数是热重载的
    // JSON（§11），策划填错不该让一局崩掉。
    let r = t.carve_circle(500, 400, 10, 999, 255, &mut Undo::Off);
    assert_eq!(r, Rect::from_circle(500, 400, 10));
    assert_eq!(t.at(500, 400), 0);
    assert_eq!(
        t.at(500 + 10, 400),
        0,
        "clamped r_core should carve the rim too"
    );
    // 半径 0：圆心那一格。
    let mut t2 = solid_block();
    let r0 = t2.carve_circle(100, 100, 0, 0, 255, &mut Undo::Off);
    assert_eq!(r0.len(), 1);
    assert_eq!(t2.at(100, 100), 0);
    assert_eq!(t2.at(101, 100), 255);
}

#[test]
fn carve_partially_off_field_clips_instead_of_wrapping() {
    let mut t = solid_block();
    t.carve_circle(0, 300, 24, 12, 255, &mut Undo::Off);
    assert_eq!(t.at(0, 300), 0);
    // 行优先的索引算错一格就会从上一行的右端开始挖 —— 那是经典的回绕 bug。
    assert_eq!(
        t.at(TW as i32 - 1, 299),
        255,
        "the carve wrapped around to the previous row"
    );
}

// ── 采样和碰撞 ──────────────────────────────────────────────────

#[test]
fn out_of_bounds_is_air_not_wall() {
    // 界外当墙会把「飞出画面上方再掉回来」变成撞墙，而经典行为要前者。
    let t = solid_block();
    assert_eq!(t.at(-1, 300), 0);
    assert_eq!(t.at(300, -1), 0);
    assert_eq!(t.at(TW as i32, 300), 0);
    assert!(!t.is_solid(-1, 300));
    // 法线用的是夹取采样：梯度需要一个连续的场。
    assert_eq!(t.at_clamped(-1, 300), 255);
    assert_eq!(t.at_clamped(TW as i32 + 50, TH as i32 + 50), 255);
}

#[test]
fn solid_threshold_is_strictly_above_solid() {
    let mut t = blank();
    t.cells[300 * TW + 300] = SOLID;
    assert!(!t.is_solid(300, 300), "d == SOLID must be air");
    t.cells[300 * TW + 300] = SOLID + 1;
    assert!(t.is_solid(300, 300));
}

#[test]
fn surface_y_finds_the_topmost_solid_cell() {
    let mut t = blank();
    for y in 200..TH {
        t.cells[y * TW + 42] = 255;
    }
    // 上面放一格"有密度但不实体"的软格子：它不该被当成地面。
    t.cells[150 * TW + 42] = SOLID;
    assert_eq!(t.surface_y(42), Some(200));
    assert_eq!(t.surface_y(43), None, "an all-air column has no surface");
    assert_eq!(t.surface_y(-1), None);
    assert_eq!(t.surface_y(TW as i32), None);
}

// ── 法线 ────────────────────────────────────────────────────────

/// `|n|` 的平方，以 Q16.16 的位为单位（`ONE² = 2³²`，所以要 i64）。
fn len2_bits(v: sim::fx::Vec2) -> i64 {
    let (x, y) = (v.x.to_bits() as i64, v.y.to_bits() as i64);
    x * x + y * y
}

#[test]
fn normal_of_a_uniform_field_is_defined_as_up() {
    // 退化情形**必须有一个写下来的定义**。没有定义，就会有人把它实现成
    // 「沿用上一次的法线」—— 而那会让确定性依赖历史状态。
    let up = sim::fx::Vec2::new(Fx::ZERO, -Fx::ONE);
    assert_eq!(blank().normal_at(500, 300), up, "all-air field");
    assert_eq!(solid_block().normal_at(500, 300), up, "all-solid field");
}

#[test]
fn normal_of_flat_ground_points_up() {
    let mut t = blank();
    for y in 300..TH {
        for x in 0..TW {
            t.cells[y * TW + x] = 255;
        }
    }
    let n = t.normal_at(500, 300);
    assert_eq!(n.x, Fx::ZERO, "flat ground must have no horizontal normal");
    assert!(
        n.y < Fx::ZERO,
        "the normal points into the air, and air is up (screen y grows downward)"
    );
    assert_eq!(n, sim::fx::Vec2::new(Fx::ZERO, -Fx::ONE));
}

#[test]
fn normal_of_a_slope_leans_the_right_way() {
    // 左高右低的斜坡：法线应当指向右上（+x, -y）。
    let mut t = blank();
    for x in 0..TW {
        let surface = 200 + x / 2;
        for y in surface..TH {
            t.cells[y * TW + x] = 255;
        }
    }
    let n = t.normal_at(400, 200 + 400 / 2);
    assert!(
        n.x > Fx::ZERO,
        "normal should lean downhill (+x), got {:?}",
        n.x
    );
    assert!(n.y < Fx::ZERO, "normal should point out of the ground (-y)");
}

#[test]
fn normals_are_unit_length_within_one_quantum() {
    // `isqrt` 是向下取整，所以 `|n|` 落在 (1 - 2ε, 1] 的范围里，
    // 不会是精确的 1。这里钉住的是「不会离 1 很远」——
    // 弹跳反射用它，长度漂了弹跳速度就漂。
    let t = map(golden::M0_MAP_SEED);
    let one2 = 1i64 << 32;
    let mut checked = 0u32;
    for x in (0..TW as i32).step_by(37) {
        if let Some(y) = t.surface_y(x) {
            let l2 = len2_bits(t.normal_at(x, y));
            assert!(
                l2 > one2 * 9 / 10 && l2 <= one2 * 11 / 10,
                "|n|² = {l2} at ({x}, {y}), expected ≈ {one2}"
            );
            checked += 1;
        }
    }
    assert!(
        checked > 20,
        "only {checked} surface samples: the map is wrong"
    );
}

// ── blit：宿主唯一的读地形通道 ───────────────────────────────────

#[test]
fn blit_matches_direct_sampling() {
    let t = map(golden::M0_MAP_SEED);
    let r = Rect::from_circle(500, 400, 24);
    let mut buf = vec![0u8; r.len()];
    assert_eq!(t.blit(r, &mut buf), r.len());

    for (row, y) in (r.y0 as i32..r.y1 as i32).enumerate() {
        for (col, x) in (r.x0 as i32..r.x1 as i32).enumerate() {
            assert_eq!(
                buf[row * r.w() as usize + col],
                t.at(x, y),
                "blit disagrees with at() at ({x}, {y})"
            );
        }
    }
}

#[test]
fn blit_refuses_a_short_buffer_instead_of_half_filling_it() {
    // 宁可不画，不要画错一半：画错一半的症状是一条错位的地形，
    // 而「什么都没画」是立刻看得见的。
    let t = map(golden::M0_MAP_SEED);
    let r = Rect::from_circle(500, 400, 24);
    let mut buf = vec![0xAAu8; r.len() - 1];
    assert_eq!(t.blit(r, &mut buf), 0);
    assert!(
        buf.iter().all(|&b| b == 0xAA),
        "blit wrote into a short buffer"
    );

    // 空矩形：写 0 字节，返回 0。宿主因此不会上传一个 1×1 的假矩形。
    let mut buf2 = [0xAAu8; 4];
    assert_eq!(t.blit(Rect::EMPTY, &mut buf2), 0);
    assert_eq!(buf2, [0xAA; 4]);

    // 缓冲比需要的大是允许的（宿主会复用一块大缓冲）。
    let mut big = vec![0u8; r.len() + 64];
    assert_eq!(t.blit(r, &mut big), r.len());
}

// ── 测试地图 ────────────────────────────────────────────────────
//
// 这几条镜像 `fill_test_map` 里的两个常量。它们在那边改了、这边没改，
// 就会在这里变红 —— 这正是想要的：那两个常量是 golden 场景的前提。

/// `fill_test_map::BASE_Y`。
const BASE_Y: i32 = TH as i32 * 11 / 16;
/// `fill_test_map::HARMONICS` 的振幅之和。
const AMP_SUM: i32 = 44 + 22 + 10;

#[test]
fn test_map_is_deterministic_and_actually_depends_on_the_seed() {
    assert_eq!(map(1).cells, map(1).cells);
    assert_ne!(
        map(1).cells,
        map(2).cells,
        "the map ignores its seed, so the seed is decoration"
    );
    // 证伪闸：地图里既有空气也有料。全空或全实的"地图"也能通过上面两条。
    let t = map(golden::M0_MAP_SEED);
    assert!(t.cells.contains(&0), "the map has no air");
    assert!(t.cells.iter().any(|&c| c > SOLID), "the map has no ground");
}

#[test]
fn test_map_surface_stays_inside_a_seed_independent_band() {
    // 只有相位随种子变，振幅不变 —— 所以这个带子对任意种子都成立。
    // 下一条测试（发射点在空中）完全靠这一条。
    for seed in [0u64, 1, 7, golden::M0_MAP_SEED, u64::MAX] {
        let t = map(seed);
        for x in 0..TW as i32 {
            let y = t
                .surface_y(x)
                .unwrap_or_else(|| panic!("column {x} has no ground (seed {seed:#x})"));
            assert!(
                (BASE_Y - AMP_SUM..=BASE_Y + AMP_SUM).contains(&y),
                "surface y = {y} at x = {x} (seed {seed:#x}) escaped [{}, {}]",
                BASE_Y - AMP_SUM,
                BASE_Y + AMP_SUM
            );
        }
    }
}

#[test]
fn test_map_seats_every_worm_with_its_muzzle_in_the_air() {
    // M1 的前身断言的是 `M0_SCRIPT` 里那六个**上报的**炮口坐标。M2 把
    // 炮口改成了派生数据（`Worm::muzzle`，§4.1），所以那条断言读的字段
    // 现在恒为 0 —— 它会永远通过，而那是最糟的一种绿。
    //
    // 继承下来的性质是同一条，只是现在从摆位开始：**对任意地图种子**，
    // 八只虫子都站得下，而且开局默认瞄准角的炮口在空中。
    //
    // 为什么要守：炮弹在出生那一刻原地爆炸的话，哈希看起来和一份好场景的
    // 哈希一模一样 —— 一个绿色的、什么都没验证的基线。而摆位失败更坏，
    // 它的症状是"第一个回合不是队 0 的"（见 `tests/turn.rs`）。
    let spec = golden::spec();
    let expect = spec.teams as u32 * spec.worms_per_team as u32;
    assert!(expect > 0, "spec 里一只虫子都没有，下面全是空循环");

    for seed in [0u64, 1, 7, golden::M0_MAP_SEED, u64::MAX] {
        let mut st = bytemuck::zeroed_box::<State>();
        st.init(&spec);
        st.terrain.fill_test_map(seed);
        assert_eq!(
            st.place_worms(&spec),
            expect,
            "map seed {seed:#x} cannot seat every worm"
        );

        for (i, w) in st.worms.iter().enumerate().filter(|(_, w)| w.alive != 0) {
            assert!(
                worm::fits_at(&st.terrain, w.x as i32, w.y as i32),
                "worm #{i} is inside terrain at ({}, {}) with map seed {seed:#x}",
                w.x,
                w.y
            );
            // 开局瞄准角由朝向决定（`turn::advance_turn` 的那两个常量），
            // 所以这里要问的就是那两个角，不是一个随便挑的角。
            let aim = if w.facing < 0 {
                turn::AIM_UP_LEFT
            } else {
                turn::AIM_UP_RIGHT
            };
            let (mx, my) = w.muzzle(Angle::from_steps(aim as i32)).to_px();
            assert!(
                !st.terrain.is_solid(mx, my),
                "worm #{i}'s muzzle is inside terrain at ({mx}, {my}) with map seed {seed:#x}"
            );
            // 而且脚下得有地 —— 不然这发打到哪儿都不会炸。
            assert!(
                st.terrain.surface_y(mx).is_some_and(|g| g > my),
                "worm #{i}'s muzzle at ({mx}, {my}) has no ground below it (map seed {seed:#x})"
            );
        }
    }
}

#[test]
fn test_map_surface_row_is_antialiased() {
    // 地表那一格的密度 = 亚像素覆盖率。它要是只有 0 和 255 两种值，
    // 说明亚像素那一步丢了 —— 画面会有一条阶梯边，而弹跳会"硬"。
    let t = map(golden::M0_MAP_SEED);
    let mut partial = 0u32;
    for x in 0..TW as i32 {
        if let Some(y) = t.surface_y(x) {
            let above = t.at(x, y - 1);
            if above > 0 && above <= SOLID {
                partial += 1;
            }
        }
    }
    assert!(
        partial > 50,
        "only {partial} columns have a partially-filled surface cell: \
         the sub-pixel coverage was lost"
    );
}
