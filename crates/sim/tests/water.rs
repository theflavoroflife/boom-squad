//! 岛屿地图 + 水（M6 第一刀）。
//!
//! golden 场景是经典那张图、没有水 —— 所以这里的每一条路径（海峡、摆位绕开海面、
//! 淹死、炮弹沉掉）都只有这个文件在跑。

use sim::event::{EventKind, EventSink};
use sim::fx::{Fx, Vec2};
use sim::state::State;
use sim::step::sim_step;
use sim::terrain::{MapKind, ISLAND_WATER_Y, TW};
use sim::worm::DEATH_WATER;
use sim::{golden, Scratch};

fn island_seed() -> u64 {
    MapKind::Islands.seed(golden::M0_MAP_SEED)
}

fn island_state() -> Box<State> {
    let mut st = bytemuck::zeroed_box::<State>();
    sim::replay::open(&mut st, &golden::spec(), island_seed());
    st
}

/// 经典那张图没有水，岛屿图有，而且水面在所有地表之下。
#[test]
fn only_the_island_map_has_water() {
    let mut st = bytemuck::zeroed_box::<State>();
    sim::replay::open(&mut st, &golden::spec(), golden::M0_MAP_SEED);
    assert_eq!(
        st.water_level(),
        0,
        "golden 那张图有了水 —— 那会改 golden 哈希"
    );

    let st = island_state();
    assert_eq!(st.water_level(), ISLAND_WATER_Y);
}

/// 岛屿图真的被切开了：至少有一段整列都是空气的海峡，而且至少两座岛。
#[test]
fn the_island_map_has_straits_between_islands() {
    let st = island_state();
    let empty: Vec<bool> = (0..TW as i32)
        .map(|x| st.terrain.surface_y(x).is_none())
        .collect();
    let straits = empty.iter().filter(|&&e| e).count();
    assert!(straits > 0, "一列海峡都没有 —— 这不是岛屿图");
    // 岛 = 连续的非空列。
    let mut islands = 0;
    let mut prev = true;
    for &e in &empty {
        if !e && prev {
            islands += 1;
        }
        prev = e;
    }
    assert!(islands >= 2, "只有 {islands} 座岛");
}

/// 摆位绕开海面：每只虫子都上场了（`PLACE_SEARCH_PX` 够宽），没有一只站在水里。
#[test]
fn every_worm_finds_an_island() {
    let st = island_state();
    let spec = golden::spec();
    let want = spec.teams as usize * spec.worms_per_team as usize;
    let alive: Vec<_> = st.worms.iter().filter(|w| w.alive != 0).collect();
    assert_eq!(
        alive.len(),
        want,
        "有虫子没上场 —— 它的等分点落在海面上、又没找到岛"
    );
    for w in alive {
        assert!((w.y as i32) < st.water_level(), "一只虫子一开局就在水里");
    }
}

/// 一只虫子被放到海峡正上方：它掉下去、淹死（`DEATH_WATER`），不是掉出世界。
#[test]
fn a_worm_over_a_strait_drowns() {
    let mut st = island_state();
    let x = (0..TW as i32)
        .find(|&x| {
            (x - 4..=x + 4).all(|xx| st.terrain.surface_y(xx.clamp(0, TW as i32 - 1)).is_none())
        })
        .expect("找不到一段 9 列宽的海峡");
    let i = st.worms.iter().position(|w| w.alive != 0).unwrap();
    st.worms[i].x = x as i16;
    st.worms[i].y = 100;
    let mut sc = bytemuck::zeroed_box::<Scratch>();
    let mut ev = EventSink::default();
    let mut cause = None;
    for _ in 0..400 {
        ev.clear();
        sim_step(&mut st, &mut sc, &[], &mut ev);
        for e in ev.as_slice() {
            if e.kind == EventKind::WormDied as u8 && e.slot as usize == i {
                cause = Some(e.param);
            }
        }
        if cause.is_some() {
            break;
        }
    }
    assert_eq!(cause, Some(DEATH_WATER), "它该淹死，而不是掉出世界或者活着");
}

/// 一发直直落进海峡的炮弹沉掉：`OutOfBounds`，`param = 1`，不爆炸。
#[test]
fn a_shell_into_the_sea_sinks_without_exploding() {
    let mut st = island_state();
    // 最宽那段海峡的正中间。用槽 4（集束炸弹的子弹）：它不受风 —— 火箭会被
    // 风吹到海峡边的峭壁上，那样测的就不是水了。
    let empty: Vec<bool> = (0..TW as i32)
        .map(|x| st.terrain.surface_y(x).is_none())
        .collect();
    let (mut best, mut run, mut best_mid) = (0, 0, 0);
    for (x, &e) in empty.iter().enumerate() {
        run = if e { run + 1 } else { 0 };
        if run > best {
            best = run;
            best_mid = x as i32 - run / 2;
        }
    }
    assert!(best >= 9, "最宽的海峡只有 {best} 列");
    assert!(st.spawn_projectile(
        Vec2::new(Fx::from_int(best_mid), Fx::from_int(100)),
        Vec2::new(Fx::ZERO, Fx::from_int(4)),
        4,
        0,
    ));
    let mut sc = bytemuck::zeroed_box::<Scratch>();
    let mut ev = EventSink::default();
    let mut ends = Vec::new();
    for _ in 0..300 {
        ev.clear();
        sim_step(&mut st, &mut sc, &[], &mut ev);
        for e in ev.as_slice() {
            if EventKind::from_u8(e.kind).is_some_and(EventKind::terminates_projectile) {
                ends.push(*e);
            }
        }
        if st.proj_count == 0 {
            break;
        }
    }
    assert_eq!(ends.len(), 1);
    assert_eq!(
        EventKind::from_u8(ends[0].kind),
        Some(EventKind::OutOfBounds)
    );
    assert_eq!(ends[0].param, 1, "param 1 = 落水，0 = 出界");
    assert!(
        !ends.iter().any(|e| e.kind == EventKind::Impact as u8),
        "落水不该爆炸"
    );
}
