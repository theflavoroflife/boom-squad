//! 钢梁（槽 8 横放、槽 9 竖放）。golden 场景没用 —— 这几条路径只有这里在跑。
//!
//! 场景是一块平地：`golden::setup` 之后把地形换成整块地板（`y >= FLOOR_Y`），虫子落下来
//! 都站在同一条线上。平地上"钢梁落在哪"是算得出来的；起伏地图上它要跟着地表走。

use sim::content::ContentError;
use sim::event::{EventKind, EventSink};
use sim::state::State;
use sim::step::{girder_target, sim_step, sim_step_speculative};
use sim::terrain::{Rect, Terrain, TH, TW};
use sim::turn::TurnPhase;
use sim::undo::tile_of;
use sim::view::{render_view, RenderView};
use sim::worm::team_of;
use sim::{golden, InputFrame, Scratch, UndoLog};

/// 地板第一行实体。比 golden 那张图最低的地表（428）还低，于是换地形之后每只虫子都在空中、
/// 都会掉到地板上 —— 没有一只被埋进地里。
const FLOOR_Y: i32 = 440;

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
        for y in 0..TH {
            for x in 0..TW {
                st.terrain.cells[y * TW + x] = if y as i32 >= FLOOR_Y { 255 } else { 0 };
            }
        }
        let mut h = H {
            st,
            sc: bytemuck::zeroed_box::<Scratch>(),
            ev: EventSink::default(),
            log: Vec::new(),
        };
        // 第 0 tick 开第一个回合；再走够让虫子都落到地板上站稳。
        h.settle();
        h
    }
    /// 走到瞄准相位、没有虫子在掉或在飞为止。开局（Settling → 第一个回合）和每一回合
    /// 用掉之后（Settling → 换手）都走这条路。
    fn settle(&mut self) {
        for _ in 0..300 {
            self.step(&[]);
            let busy = self
                .st
                .worms
                .iter()
                .any(|w| w.alive != 0 && (w.falling != 0 || w.flying != 0));
            if !busy && self.st.turn.phase() == Some(TurnPhase::Aiming) {
                return;
            }
        }
        panic!("300 tick 之后还没回到瞄准相位：{:?}", self.st.turn.phase());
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
    /// 到现在为止的挖地形事件，每一条的矩形。
    fn carved(&self) -> Vec<Rect> {
        self.log
            .iter()
            .filter(|(_, e)| e.kind == EventKind::TerrainCarved as u8)
            .map(|(_, e)| e.carved_rect())
            .collect()
    }
}

/// 当前虫子（席位 = 它的队伍）朝左（512）铺一根 `weapon`，然后走到下一个回合的瞄准相位。
/// 返回铺没铺成；没铺成的话地形一个字节都不许动。
fn place_and_move_on(h: &mut H, weapon: u16, power: u16) -> bool {
    let (w, team) = h.me();
    let beam = h.st.weapons.get(weapon);
    let rect = beam
        .girder_rect(h.st.worms[w].centre_fx(), 512, power)
        .expect("目标点在世界里");
    assert!(
        !sim::worm::any_body_in(&h.st.worms, rect),
        "场景前提：这根钢梁压到了虫子（{rect:?}）"
    );
    let before = h.st.terrain;
    h.step(&shoot_left(team, weapon, power));
    let placed = h.st.turn.fired == 1;
    if !placed {
        assert!(
            bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
            "没铺成却动了地形"
        );
        assert_eq!(
            h.st.turn.phase(),
            Some(TurnPhase::Aiming),
            "没铺成却消耗了回合"
        );
    }
    h.settle();
    placed
}

/// 当前虫子什么都不做，把回合交出去。
fn pass(h: &mut H) {
    let (_, team) = h.me();
    h.step(&[InputFrame::end_turn(0, team)]);
    h.settle();
}

/// 换一份内容（先验后装，装不进去就 panic）。
fn recontent(st: &mut State, text: &str) {
    let mut c = st.content();
    sim::content::apply_content_text(&mut c, text).unwrap();
    st.set_content(&c).unwrap();
}

/// 敌意预填的撤销日志：全 `0xFF`（和 `tests/speculation.rs` 同一个做法）。
fn hostile_log() -> Box<UndoLog> {
    let mut l = bytemuck::zeroed_box::<UndoLog>();
    for b in bytemuck::bytes_of_mut(&mut *l).iter_mut() {
        *b = 0xFF;
    }
    l.end();
    l
}

/// 当前虫子（席位 `team`）选槽 `weapon`、朝左（512）、力度 `power`，开火。
fn shoot_left(team: u8, weapon: u16, power: u16) -> Vec<InputFrame> {
    vec![
        InputFrame::select(0, team, weapon),
        InputFrame::aim(0, team, 512, power),
        InputFrame::fire(0, team),
    ]
}

/// 矩形里的每一格都是实体，紧挨着它外面的一圈和以前一样。
fn assert_solid_block(st: &State, before: &Terrain, r: Rect) {
    for y in r.y0 as i32..r.y1 as i32 {
        for x in r.x0 as i32..r.x1 as i32 {
            assert_eq!(st.terrain.at(x, y), 255, "({x}, {y}) 在钢梁里却不是实体");
        }
    }
    for y in r.y0 as i32 - 1..=r.y1 as i32 {
        for x in r.x0 as i32 - 1..=r.x1 as i32 {
            if r.contains(x, y) {
                continue;
            }
            assert_eq!(
                st.terrain.at(x, y),
                before.at(x, y),
                "({x}, {y}) 在钢梁外面却变了"
            );
        }
    }
}

/// 场景前提：别的活虫子都在当前虫子右边 100 像素以外 —— 朝左放钢梁不会压到谁。
fn assert_nobody_to_the_left(st: &State, w: usize) {
    let cx = st.worms[w].x as i32;
    assert!(
        st.worms
            .iter()
            .enumerate()
            .filter(|(i, o)| *i != w && o.alive != 0)
            .all(|(_, o)| o.x as i32 > cx + 100),
        "有一只虫子站在当前虫子左边 100 像素以内，这条场景不成立"
    );
}

/// 横放的钢梁：落在瞄准方向上 `力度 × 够得到的最远距离` 那一点，以它为中心，
/// 宽 `2 × 半长 + 1`、高 `厚度`，整块是实体、外面一格都没动；发一条 `TerrainCarved`，
/// 它的矩形盖住整块钢梁；回合算用掉（和传送一样）。
#[test]
fn a_girder_lays_a_solid_beam_at_the_target_point() {
    let mut h = H::new();
    let (w, team) = h.me();
    assert_nobody_to_the_left(&h.st, w);
    let (cx, cy) = h.st.worms[w].centre_px();
    let beam = h.st.weapons.get(8);
    assert!(beam.girder(), "第 8 槽不是钢梁");
    // 力度 0.5 × 160 px = 80 px：目标点在身体中心左边 80 像素。
    let (power, dist) = (32_768u16, 80i32);
    let rect = beam
        .girder_rect(h.st.worms[w].centre_fx(), 512, power)
        .expect("目标点在世界里");
    assert_eq!(
        rect.w(),
        2 * beam.blast_r as u32 + 1,
        "钢梁的宽该是 2 × 半长 + 1"
    );
    assert_eq!(rect.h(), beam.blast_core as u32, "钢梁的高该是厚度");
    let (tx, ty) = (cx - dist, cy);
    assert!(rect.contains(tx, ty), "钢梁没盖住目标点 {rect:?}");
    assert_eq!(
        rect.x1 as i32 - 1 - tx,
        tx - rect.x0 as i32,
        "钢梁没以目标点为中心"
    );

    let before = h.st.terrain;
    h.step(&shoot_left(team, 8, power));
    assert_solid_block(&h.st, &before, rect);

    let carved = h.carved();
    assert_eq!(carved.len(), 1, "钢梁铺下去该发一条挖地形事件：{carved:?}");
    let c = carved[0];
    assert!(
        c.x0 <= rect.x0 && c.x1 >= rect.x1 && c.y0 <= rect.y0 && c.y1 >= rect.y1,
        "事件的矩形 {c:?} 没盖住钢梁 {rect:?}"
    );
    assert_eq!(h.st.turn.fired, 1, "铺钢梁该算开过火");
    assert_ne!(
        h.st.turn.phase(),
        Some(TurnPhase::Aiming),
        "铺钢梁该消耗回合"
    );
    assert_eq!(h.st.proj_count, 0, "钢梁不该出弹");
    // 铺完的钢梁是普通地形：虫子站得上去（脚踩在钢梁的顶上，身体不卡进钢梁）。
    let feet = rect.y0 as i32 - 1;
    assert!(
        sim::worm::fits_at(&h.st.terrain, tx, feet)
            && sim::worm::supported_at(&h.st.terrain, tx, feet),
        "钢梁顶上站不住一只虫子"
    );
}

/// 竖放的钢梁（槽 9）：宽 `厚度`、高 `2 × 半长 + 1`，同样以目标点为中心、整块实体。
#[test]
fn a_tall_girder_stands_upright() {
    let mut h = H::new();
    let (w, team) = h.me();
    assert_nobody_to_the_left(&h.st, w);
    let beam = h.st.weapons.get(9);
    assert!(beam.girder() && beam.girder_tall(), "第 9 槽不是竖放的钢梁");
    let rect = beam
        .girder_rect(h.st.worms[w].centre_fx(), 512, 32_768)
        .expect("目标点在世界里");
    assert_eq!(rect.w(), beam.blast_core as u32, "竖放的钢梁宽该是厚度");
    assert_eq!(
        rect.h(),
        2 * beam.blast_r as u32 + 1,
        "竖放的钢梁高该是 2 × 半长 + 1"
    );

    let before = h.st.terrain;
    h.step(&shoot_left(team, 9, 32_768));
    assert_solid_block(&h.st, &before, rect);
    assert_eq!(h.carved().len(), 1);
    assert_eq!(h.st.turn.fired, 1);
}

/// 钢梁压着一只活虫子 → 不铺：地形一格不动、`fired` 不置、回合还在瞄准相位、没有事件。
/// 力度 0 = 目标点就是自己的身体中心。
#[test]
fn a_girder_over_a_worm_is_refused() {
    let mut h = H::new();
    let (w, team) = h.me();
    let beam = h.st.weapons.get(8);
    let rect = beam.girder_rect(h.st.worms[w].centre_fx(), 512, 0).unwrap();
    let (x0, x1, y0, y1) = sim::worm::body_box(h.st.worms[w].x as i32, h.st.worms[w].y as i32);
    assert!(
        x0 < rect.x1 as i32
            && x1 >= rect.x0 as i32
            && y0 < rect.y1 as i32
            && y1 >= rect.y0 as i32,
        "场景前提：力度 0 的钢梁该压在虫子身体上（身体盒子 {x0}..={x1} × {y0}..={y1}，钢梁 {rect:?}）"
    );

    let before = h.st.terrain;
    h.step(&shoot_left(team, 8, 0));
    assert!(
        bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
        "地形动了"
    );
    assert_eq!(h.st.turn.fired, 0, "钢梁没铺下去却算开过火了");
    assert_eq!(h.st.turn.phase(), Some(TurnPhase::Aiming), "回合不该被消耗");
    assert!(h.carved().is_empty(), "没铺钢梁却发了挖地形事件");
}

/// 目标点落在世界外面 → 不铺，和压到虫子一样什么都不发生。
#[test]
fn a_girder_outside_the_world_is_refused() {
    let mut h = H::new();
    let (w, team) = h.me();
    h.st.worms[w].x = 20;
    let beam = h.st.weapons.get(8);
    assert!(
        beam.girder_rect(h.st.worms[w].centre_fx(), 512, 32_768)
            .is_none(),
        "目标点在 x = -60，不该是一个合法的落点"
    );
    let before = h.st.terrain;
    h.step(&shoot_left(team, 8, 32_768));
    assert!(
        bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
        "地形动了"
    );
    assert_eq!(h.st.turn.fired, 0);
    assert!(h.carved().is_empty());
}

/// 投机模拟里铺下的钢梁回滚之后一个字节都不剩，而且它压到的那块瓦片在脏集合里。
#[test]
fn a_girder_placed_in_speculation_rolls_back() {
    let mut h = H::new();
    let (w, team) = h.me();
    assert_nobody_to_the_left(&h.st, w);
    let rect =
        h.st.weapons
            .get(8)
            .girder_rect(h.st.worms[w].centre_fx(), 512, 32_768)
            .unwrap();
    let mut undo = hostile_log();
    let before = h.st.terrain;
    let t = h.st.tick;
    let inputs: Vec<InputFrame> = shoot_left(team, 8, 32_768)
        .into_iter()
        .map(|f| InputFrame { tick: t, ..f })
        .collect();
    assert!(undo.begin(&h.st));
    h.ev.clear();
    sim_step_speculative(&mut h.st, &mut h.sc, &inputs, &mut h.ev, &mut undo);
    assert_eq!(h.st.turn.fired, 1, "投机那一步没铺下钢梁");
    assert_eq!(h.st.terrain.at(rect.x0 as i32, rect.y0 as i32), 255);
    assert!(
        undo.is_tile_dirty(tile_of(rect.x0 as usize, rect.y0 as usize)),
        "钢梁压到的瓦片不在脏集合里"
    );
    assert_eq!(h.st.girders_used[0], 1, "投机那一步没记上用掉的一根");
    assert!(undo.rollback(&mut h.st));
    assert!(
        bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
        "回滚之后地形没还原"
    );
    assert_eq!(h.st.turn.fired, 0, "回滚之后回合状态没还原");
    assert_eq!(h.st.girders_used[0], 0, "回滚之后用掉的根数没还原");
}

/// 每队一局只有几根钢梁（默认 3）。第 4 根铺不下去 —— 和出界、压到虫子同一条规则：
/// 不算开火、回合不消耗、地形不动；预览（`girder_target`）也说铺不下。另一队的根数
/// 是另一队自己的。回合顺序是槽 0、1、4、5、8、9、12、13（队伍交错）。
#[test]
fn a_team_runs_out_of_girders() {
    let mut h = H::new();
    assert_eq!(h.st.weapons.get(8).fuse, 3, "默认每队 3 根");
    assert_eq!(h.st.girders_used, [0; 4]);

    // 队 0 的第一、二只虫子（槽 0、4）各铺一根，中间队 1 把回合交出去。
    for (i, slot) in [0usize, 4].into_iter().enumerate() {
        assert_eq!(h.me().0, slot, "回合顺序不对");
        assert!(
            place_and_move_on(&mut h, 8, 32_768),
            "队 0 的第 {} 根没铺成",
            i + 1
        );
        assert_eq!(h.st.girders_used, [i as u16 + 1, 0, 0, 0]);
        assert_eq!(h.me().0, slot + 1, "下一回合该轮到队 1");
        pass(&mut h);
    }
    // 队 0 的第 3 根（槽 8），接着队 1（槽 9）也铺一根：它的池和队 0 的分开数。
    assert_eq!(h.me().0, 8);
    assert!(place_and_move_on(&mut h, 8, 32_768), "队 0 的第 3 根没铺成");
    assert_eq!(h.st.girders_used, [3, 0, 0, 0]);
    assert_eq!(h.me().0, 9);
    assert!(place_and_move_on(&mut h, 8, 32_768));
    assert_eq!(h.st.girders_used, [3, 1, 0, 0]);

    // 队 0 的第 4 根：几何上是一块合法的落点，但根数用完了。
    assert_eq!(h.me().0, 12);
    let (w, team) = h.me();
    let beam = h.st.weapons.get(8);
    assert!(
        beam.girder_rect(h.st.worms[w].centre_fx(), 512, 32_768)
            .is_some(),
        "场景前提：这该是一块合法的落点"
    );
    assert!(
        girder_target(&h.st, w, beam, 512, 32_768).is_none(),
        "根数用完了，预览不该说能铺"
    );
    let before = h.st.terrain;
    h.step(&shoot_left(team, 8, 32_768));
    assert_eq!(h.st.turn.fired, 0, "没铺下去却算开过火了");
    assert_eq!(h.st.turn.phase(), Some(TurnPhase::Aiming), "回合不该被消耗");
    assert_eq!(h.st.girders_used, [3, 1, 0, 0], "没铺成却记了一根");
    assert!(
        bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
        "地形动了"
    );
}

/// 每队几根是内容：`weapon.8.fuse` / `weapon.9.fuse` 改成 2 就是 2 根，改成 0 是不限
/// （用掉的根数照样记）。
#[test]
fn the_girder_count_is_content() {
    let mut h = H::new();
    recontent(&mut h.st, "weapon.8.fuse = 2\nweapon.9.fuse = 2");
    assert!(place_and_move_on(&mut h, 8, 32_768));
    pass(&mut h);
    assert!(place_and_move_on(&mut h, 9, 32_768));
    pass(&mut h);
    assert!(!place_and_move_on(&mut h, 8, 32_768), "第 3 根铺成了");
    assert_eq!(h.st.girders_used[0], 2);

    let mut h = H::new();
    recontent(&mut h.st, "weapon.8.fuse = 0\nweapon.9.fuse = 0");
    for _ in 0..4 {
        assert!(place_and_move_on(&mut h, 8, 32_768), "不限量的钢梁没铺成");
        pass(&mut h);
    }
    assert_eq!(h.st.girders_used[0], 4, "0 = 不限，四只虫子各铺一根");
}

/// 两把钢梁写着不同的根数：装不进去。每队共用一个池，"几根"只能有一个数。
#[test]
fn girder_weapons_must_agree_on_the_count() {
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    let mut c = st.content();
    sim::content::apply_content_text(&mut c, "weapon.9.fuse = 2").unwrap();
    assert_eq!(st.set_content(&c), Err(ContentError::BadWeapon(9)));
}

/// 壳只读 `RenderView`：每队还剩几根钢梁、一局几根，都在视图里，壳不用自己拿上限减用掉的。
/// 不限量（`fuse = 0`）时上限是 0、剩余是 `u16::MAX`（不是 0 —— 那会读成"一根都没有"）。
#[test]
fn the_view_carries_the_girder_count() {
    let mut h = H::new();
    let mut view = RenderView::default();
    render_view(&h.st, &mut view);
    assert_eq!(view.girder_limit, 3, "默认每队 3 根");
    assert_eq!(view.girders_left, [3, 3, 3, 3], "开局每队都是满的");

    assert!(place_and_move_on(&mut h, 8, 32_768));
    render_view(&h.st, &mut view);
    assert_eq!(view.girders_left, [2, 3, 3, 3], "队 0 用掉一根，别的队不动");
    assert!(place_and_move_on(&mut h, 9, 32_768));
    render_view(&h.st, &mut view);
    assert_eq!(view.girders_left, [2, 2, 3, 3], "横放、竖放共用队 1 的池");

    let mut h = H::new();
    recontent(&mut h.st, "weapon.8.fuse = 0\nweapon.9.fuse = 0");
    assert!(place_and_move_on(&mut h, 8, 32_768));
    render_view(&h.st, &mut view);
    assert_eq!(view.girder_limit, 0, "不限量的上限该是 0");
    assert_eq!(view.girders_left, [u16::MAX; 4], "不限量时剩余不该显示成 0");
}

/// 钢梁的尺寸是内容：`weapon.8.blast_r` / `blast_core` 改了，铺出来的钢梁跟着变。
#[test]
fn the_girder_size_is_content() {
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    let mut c = st.content();
    sim::content::apply_content_text(&mut c, "weapon.8.blast_r = 30\nweapon.8.blast_core = 7")
        .unwrap();
    st.set_content(&c).unwrap();
    let beam = st.weapons.get(8);
    let rect = beam
        .girder_rect(st.worms[0].centre_fx(), 0, 16_384)
        .unwrap();
    assert_eq!((rect.w(), rect.h()), (61, 7));
}

/// 钢梁碰到水就铺不下：水面以下不是落脚处（传送是同一条规则），而钢梁是给人站的，所以整块
/// 都得在水面之上。铺不下去的和出界一样 —— 预览是虚线框，按开火不铺、不消耗回合、地形一个
/// 字节不动、这一队的根数不减。水面上方的钢梁不受影响；没有水的图（经典图）更不受影响。
#[test]
fn a_girder_that_touches_the_water_is_refused() {
    let mut h = H::new();
    let (w, team) = h.me();
    // 水面放在地板下面 40 行：虫子都站在地板上（脚底 439），离水远；朝下铺的钢梁够得到水。
    h.st.water = 1;
    h.st.rules.water_y = FLOOR_Y + 40;
    let water = h.st.water_level();
    let beam = h.st.weapons.get(8);
    let centre = h.st.worms[w].centre_fx();
    // 朝下（256 = 90°），力度 0.3 × 160 = 48 像素：目标点在身体中心下面 48 像素，钢梁厚 5，
    // 整块都在水面之下。
    let wet = beam
        .girder_rect(centre, 256, 19_660)
        .expect("目标点在世界里");
    assert!(
        wet.y0 as i32 >= water,
        "场景前提：这根钢梁没整块在水下 {wet:?}"
    );
    assert!(
        !sim::worm::any_body_in(&h.st.worms, wet),
        "场景前提：这根钢梁压到了虫子"
    );
    assert!(
        girder_target(&h.st, w, beam, 256, 19_660).is_none(),
        "碰到水的钢梁铺得下去 {wet:?}"
    );

    // 真按一次开火：不铺、不消耗回合、地形不动、根数不减。
    let before = h.st.terrain;
    h.step(&[
        InputFrame::select(0, team, 8),
        InputFrame::aim(0, team, 256, 19_660),
        InputFrame::fire(0, team),
    ]);
    assert_eq!(h.st.turn.fired, 0, "碰到水的钢梁算开过火了");
    assert_eq!(
        h.st.turn.phase(),
        Some(TurnPhase::Aiming),
        "碰到水的钢梁消耗了回合"
    );
    assert_eq!(h.st.girders_used[team as usize], 0, "没铺成却数了一根");
    assert!(
        bytemuck::bytes_of(&h.st.terrain) == bytemuck::bytes_of(&before),
        "没铺成却动了地形"
    );
    assert!(h.carved().is_empty(), "没铺成却发了挖地形事件");

    // 水面上方的钢梁照铺：朝左（512）力度 0.5，钢梁在虫子的高度上，离水 40 多行。
    assert!(
        place_and_move_on(&mut h, 8, 32_768),
        "水面上方的钢梁铺不下去"
    );

    // 没有水的图：同一根"碰到水"的钢梁铺得下去。
    h.st.water = 0;
    assert_eq!(h.st.water_level(), 0);
    assert!(
        girder_target(&h.st, w, beam, 256, 19_660).is_some(),
        "没有水却铺不下去"
    );
}
