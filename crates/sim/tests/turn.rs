//! 回合状态机、虫子规则、伤害（M2）。
//!
//! ## 这个文件问的是什么
//!
//! `determinism.rs` 问「同样的输入是不是给出同样的字节」，
//! `terrain.rs` 问「让确定性成立的那几条地形性质还在不在」。
//! 这个文件问第三类问题：**规则是不是真的是我们写下的那条规则**。
//!
//! | 性质 | 为什么它是前提，不是细节 |
//! |---|---|
//! | 换手只有一条路径 | 胜负判定挂在它上面；两条路径里总有一条会忘记判 |
//! | 输入只在 `Aiming` 相位、且只来自当前队伍 | 这是 §5.4 的「客户端不可信」落在 sim 里的那一句 |
//! | 回合**一定**会推进 | 一个卡住的回合在 lockstep 里等于整局冻结，而它不报错 |
//! | 伤害和挖洞用同一条衰减 | 两条曲线 → "明明在坑边却没掉血" |
//! | 三种死法走同一个扣血入口 | 漏一个入口 = 某种死法不发事件，壳那边虫子不会倒下 |
//! | `rng` 每回合恰好被抽一次 | 抽取次数和分支相关 = 两边的随机序列**永久**错开 |
//!
//! 每条都配一个证伪闸（§14）—— 一个永远通过的测试和没有测试是一回事。

use sim::event::{Event, EventKind, EventSink};
use sim::fx::Fx;
use sim::golden;
use sim::input::InputFrame;
use sim::rng::Rng;
use sim::scratch::Scratch;
use sim::state::{SimSpec, State, WORLD_H, WORLD_W};
use sim::step::sim_step;
use sim::terrain::{Terrain, TH, TW};
use sim::turn::{self, TurnPhase, SETTLE_TICKS};
use sim::weapon::{Weapon, WeaponTable, W_WIND};
use sim::worm::{self, Worm, DEATH_BLAST, DEATH_FALL, DEATH_VOID, FALL_SAFE, MAX_STEP, MAX_WORMS};

// ── 夹具 ────────────────────────────────────────────────────────

/// 一个带日志的 sim。
///
/// 日志是 `(tick, Event)` 而不是 `Event`：几乎每条断言都要说"在第几
/// tick 发生"，而事件自己不带 tick（它不该带 —— 宿主收到它的时候就知道
/// 现在是第几 tick）。
struct Harness {
    st: Box<State>,
    sc: Box<Scratch>,
    ev: Box<EventSink>,
    log: Vec<(u32, Event)>,
}

impl Harness {
    fn new() -> Harness {
        Harness {
            st: bytemuck::zeroed_box::<State>(),
            sc: bytemuck::zeroed_box::<Scratch>(),
            ev: Box::new(EventSink::default()),
            log: Vec::new(),
        }
    }

    /// golden 场景的开局。
    fn golden() -> Harness {
        let mut h = Harness::new();
        golden::setup(&mut h.st);
        h
    }

    /// 一张平地板 + 按 spec 摆好的虫子 + M2 武器表。
    ///
    /// 平地板而不是测试地图：一条规则的测试要能一眼算出期望值，
    /// 而密度场地图上"虫子应该在哪"本身就得靠跑一遍才知道。
    fn flat(spec: &SimSpec, floor_y: i32) -> Harness {
        let mut h = Harness::new();
        h.st.init(spec);
        fill_floor(&mut h.st.terrain, floor_y);
        h.st.load_default_content();
        h.st.place_worms(spec);
        h
    }

    fn step(&mut self, inputs: &[InputFrame]) {
        self.ev.clear();
        let t = self.st.tick;
        sim_step(&mut self.st, &mut self.sc, inputs, &mut self.ev);
        for e in self.ev.as_slice() {
            self.log.push((t, *e));
        }
    }

    /// 跑 `ticks` 个 tick，按 tick 把 `script` 喂进去（和 `golden::run` 同形）。
    fn run(&mut self, ticks: u32, script: &[InputFrame]) {
        let mut cursor = 0usize;
        for _ in 0..ticks {
            let t = self.st.tick;
            let start = cursor;
            while cursor < script.len() && script[cursor].tick == t {
                cursor += 1;
            }
            self.step(&script[start..cursor]);
        }
    }

    /// 日志里某一类事件，按发生顺序。
    fn of(&self, k: EventKind) -> Vec<(u32, Event)> {
        self.log
            .iter()
            .copied()
            .filter(|(_, e)| e.kind == k as u8)
            .collect()
    }

    /// 日志压成 `(tick, kind, slot, param)`，**丢掉 `TerrainCarved`**。
    ///
    /// 挖洞事件和 `Impact` 一一对应（`step.rs` 的事件顺序契约），所以把它
    /// 留在时间线里只会让这张表长一倍而不多说一件事。它自己有专门的测试
    /// （`terrain.rs`）。
    fn timeline(&self) -> Vec<(u32, EventKind, u16, i32)> {
        self.log
            .iter()
            .filter_map(|(t, e)| {
                let k = EventKind::from_u8(e.kind).expect("sim 发了一个非法 kind");
                if k == EventKind::TerrainCarved {
                    None
                } else {
                    Some((*t, k, e.slot, e.param))
                }
            })
            .collect()
    }
}

/// `floor_y` 及其下方全实体。
fn fill_floor(t: &mut Terrain, floor_y: i32) {
    for y in floor_y.max(0) as usize..TH {
        for x in 0..TW {
            t.cells[y * TW + x] = 255;
        }
    }
}

/// 两队各一只虫、1 血、不限时 —— 死亡和胜负那几条用它。
fn duel_spec(seed: u64) -> SimSpec {
    SimSpec {
        seed,
        gravity: Fx::ratio(15, 100),
        wind_max: Fx::ZERO,
        turn_ticks: 0,
        teams: 2,
        worms_per_team: 1,
        worm_hp: 1,
    }
}

// ── golden 场景：它真的做了那些事吗 ─────────────────────────────

/// 八只虫子全摆下去了，而且队伍是交错的。
///
/// 这条不是形式主义：第一版 `Worm::place` 不往上抬，于是斜坡上的
/// 两个槽位摆失败，**第一个回合变成了队 1 的** —— 一个看起来像回合
/// 顺序 bug 的地形 bug。
///
/// 证伪闸：把 `place` 的抬升上限从 `MAX_STEP` 改成 0，这条立刻变红
/// （已验证：8 → 6）。
#[test]
fn golden_places_every_worm_and_interleaves_teams() {
    // 全空气的地形上一只也摆不下去 —— 返回 0，不 panic。
    let mut h = Harness::new();
    let spec = golden::spec();
    h.st.init(&spec);
    assert_eq!(h.st.place_worms(&spec), 0);

    let mut h = Harness::golden();
    let alive: Vec<usize> = (0..MAX_WORMS)
        .filter(|&i| h.st.worms[i].alive != 0)
        .collect();
    assert_eq!(
        alive,
        vec![0, 1, 4, 5, 8, 9, 12, 13],
        "两队各四只，槽位按 team_of 交错"
    );

    for &i in &alive {
        let w = h.st.worms[i];
        assert_eq!(w.hp, 100);
        assert!(
            worm::fits_at(&h.st.terrain, w.x as i32, w.y as i32),
            "槽 {i} 被摆进了地形里"
        );
        assert!(
            (0..WORLD_W).contains(&(w.x as i32)) && (0..WORLD_H).contains(&(w.y as i32)),
            "槽 {i} 被摆到了世界外面"
        );
    }

    // 虫子按 x 单调递增，且彼此不重叠 —— 重叠会让"打中谁"变成一个
    // 和槽位顺序耦合的谜。
    let mut xs: Vec<i32> = alive.iter().map(|&i| h.st.worms[i].x as i32).collect();
    let sorted = {
        let mut c = xs.clone();
        c.sort_unstable();
        c
    };
    assert_eq!(xs, sorted, "摆位顺序应该就是从左到右");
    xs.dedup();
    for w in xs.windows(2) {
        assert!(w[1] - w[0] > 2 * worm::WORM_HALF_W, "两只虫子的身体重叠了");
    }

    // 开局 tick 0 之前状态机还没走 —— 第一个回合是第一次 sim_step 开的。
    assert_eq!(h.st.turn.index, 0);
    assert_eq!(h.st.turn.phase, TurnPhase::Settling as u8);
    h.step(&[]);
    assert_eq!(h.st.turn.index, 1);
    assert_eq!(h.st.turn.worm, 0, "第一个回合是槽 0，也就是队 0");
}

/// golden 剧本的时间线就是 `M0_SCRIPT` 注释里那张表。
///
/// ## 这条测试在守什么
///
/// 守的不是"哈希对不对"（那是 `determinism.rs` 的事），而是
/// **剧本真的做了注释里声称的那些事**。输入落错相位的后果是静默无效
/// （`Turn::accepts_from` 直接丢掉），于是一个什么都没干的剧本和一个
/// 好剧本的哈希一样稳定、一样"全绿"。
///
/// 这几个 tick 是**量出来的**，不是算出来的 —— 弹丸飞多久取决于风，
/// 而风每回合重抽。所以它红了的正确反应是"重新量，并确认新的时间线
/// 仍然覆盖那几条路径"，而不是"把数字改成新的"。
#[test]
fn golden_timeline_is_what_the_comment_claims() {
    use EventKind::*;
    let mut h = Harness::golden();
    h.run(golden::M0_TICKS, &golden::M0_SCRIPT);

    assert_eq!(
        h.timeline(),
        vec![
            (0, TurnBegan, 0, 1),
            // 回合 1：迫击炮落在 391，离最近的虫子 50 像素 → 不伤人
            (108, Impact, 0, 16),
            (168, TurnEnded, 0, 1),
            (168, TurnBegan, 1, 2),
            // 回合 2：近距离平射 → 自伤 26（核心外、外半径内）
            (184, Impact, 0, 24),
            (184, WormDamaged, 1, 26),
            // 击退：那 26 点把它炸飞了，30 tick 后落地，落差过了 FALL_SAFE → 3 点
            (214, WormDamaged, 1, 3),
            (244, TurnEnded, 1, 2),
            (244, TurnBegan, 4, 3),
            // 回合 3：手雷引信到点 → 空爆
            (323, Impact, 0, 20),
            (383, TurnEnded, 4, 3),
            (383, TurnBegan, 5, 4),
            // 回合 4：绳索钩住右上方的坡（绳长 169），虫子被拉到 (605,371)，
            // 然后主动结束回合
            (391, RopeAttached, 5, 169),
            (454, TurnEnded, 5, 4),
            (454, TurnBegan, 8, 5),
            // 回合 5：一个输入都没有 → 超时
            (814, TurnEnded, 8, 5),
            (814, TurnBegan, 9, 6),
            // 回合 6：满力度朝右上 → 越过右边界
            (862, OutOfBounds, 0, 0),
            // 回合 7：在头顶铺一根钢梁 —— 铺下去就算开过火，回合在 Settling 之后结束
            (922, TurnEnded, 9, 6),
            (922, TurnBegan, 12, 7),
            (993, TurnEnded, 12, 7),
            (993, TurnBegan, 13, 8),
        ]
    );

    // 绳索那一行只有绳长。钩点和虫子最后站的地方也是剧本注释里写下的数。
    let (_, rope) = h.of(EventKind::RopeAttached)[0];
    assert_eq!(rope.pos.to_px(), (617, 364), "钩点");
    assert_eq!((h.st.worms[5].x, h.st.worms[5].y), (605, 371), "被拉到哪");

    // 钢梁不在这张表里（表只记回合和弹丸），它的回执是最后一条 `TerrainCarved`：
    // 932、槽 12，矩形盖住 (781..812, 285..290)；整块实体，队 0 用掉一根。
    // 前面三条是三次爆炸的。
    let carved = h.of(EventKind::TerrainCarved);
    assert_eq!(carved.len(), 4, "三次爆炸 + 一根钢梁");
    let (gt, g) = carved[3];
    assert_eq!((gt, g.slot), (932, 12), "钢梁的事件");
    let r = g.carved_rect();
    assert!(
        r.x0 <= 781 && r.x1 >= 812 && r.y0 <= 285 && r.y1 >= 290,
        "事件的矩形 {r:?} 没盖住钢梁 (781..812, 285..290)"
    );
    for y in 285..290 {
        for x in 781..812 {
            assert_eq!(h.st.terrain.at(x, y), 255, "({x}, {y}) 在钢梁里却不是实体");
        }
    }
    assert_eq!(h.st.girders_used, [1, 0, 0, 0], "队 0 用掉一根，别的队不动");

    assert_eq!(h.ev.dropped, 0, "事件缓冲在正常剧本里不该溢出");
}

/// 时间线覆盖了三种回合结束方式和三种弹丸终结方式。
///
/// 和上面那条的分工：上面记的是**测量结果**（会随调参变），这条记的是
/// **意图**（不该变）。只有上面那条的话，一次重新调参可以在所有测试
/// 全绿的情况下把覆盖面悄悄缩到零。
#[test]
fn golden_covers_every_turn_exit_and_every_projectile_fate() {
    let mut h = Harness::golden();
    h.run(golden::M0_TICKS, &golden::M0_SCRIPT);

    let begans = h.of(EventKind::TurnBegan);
    let ends = h.of(EventKind::TurnEnded);
    assert_eq!(begans.len(), 8, "八个回合");
    assert_eq!(ends.len(), 7, "最后一个回合还没结束");
    for (i, (_, e)) in begans.iter().enumerate() {
        assert_eq!(e.param, i as i32 + 1, "回合序号必须连续");
        assert_eq!(
            worm::team_of(e.slot as usize) as usize,
            i % 2,
            "队伍必须交替"
        );
    }

    // ① 开火 → 回合在 Resolving + Settling 之后结束：四发。
    let impacts = h.of(EventKind::Impact);
    assert_eq!(impacts.len(), 3, "四发里有三发炸了（第四发飞出了地图）");

    // ② 主动结束：回合 4 的 TurnEnded 恰好在 end_turn 输入之后
    //    SETTLE_TICKS 个 tick（减一，因为 step_turn 在同一 tick 里
    //    已经把 phase_ticks 加过一次）。
    let end_turn_tick = golden::M0_SCRIPT
        .iter()
        .find(|f| f.kind() == Some(sim::input::IntentKind::EndTurn))
        .expect("剧本里应该有一条 EndTurn")
        .tick;
    assert_eq!(ends[3].0, end_turn_tick + SETTLE_TICKS - 1);

    // ③ 超时：回合 5 没有任何输入，于是它正好活 turn_ticks + SETTLE_TICKS。
    assert_eq!(
        ends[4].0,
        begans[4].0 + golden::M0_TURN_TICKS + SETTLE_TICKS
    );

    // ④ 铺钢梁也算开火：回合 7 在钢梁铺下之后 SETTLE_TICKS + 1 个 tick 结束
    //    （开火那一 tick 进 Resolving，没有弹丸，下一 tick 才进 Settling ——
    //    和 ② 差的那一个 tick 就是这里）。钢梁的 `Fire` 是剧本里最后一条。
    let girder_fire_tick = golden::M0_SCRIPT
        .iter()
        .rfind(|f| f.kind() == Some(sim::input::IntentKind::Fire))
        .expect("剧本里应该有一条开火")
        .tick;
    assert_eq!(ends[6].0, girder_fire_tick + SETTLE_TICKS + 1);

    // 弹丸终结方式：一发空爆（引信）、两发撞地、一发出界。空爆那一发的
    // 爆心离地至少 100 像素 —— 不然"空爆"只是一个名字。
    let airbursts = impacts
        .iter()
        .filter(|(_, e)| {
            let (px, py) = e.pos.to_px();
            match h.st.terrain.surface_y(px) {
                Some(s) => s - py >= 100,
                None => true,
            }
        })
        .count();
    assert_eq!(airbursts, 1, "引信那条终结路径只被这一发覆盖");

    // 出界那一发：矩阵里唯一覆盖 `out_of_bounds` 的东西（§3.5 的 12 格
    // 只跑这个场景）。第四条终结路径（子步上限）打不出来，它在
    // `tests/projectile.rs` 里直接喂给 `spawn_projectile`。
    let oob = h.of(EventKind::OutOfBounds);
    assert_eq!(oob.len(), 1, "出界那条终结路径只被这一发覆盖");
    let (ox, _) = oob[0].1.pos.to_px();
    assert!(ox >= WORLD_W, "它该是从右边界出去的，而不是掉到底下");
    assert_eq!(
        h.st.proj_count, 0,
        "场景收场时不该还有弹丸挂在槽位里 —— 那说明某条终结路径没走到"
    );

    // 自伤：有虫子掉血，而且掉的是衰减后的血（不是核心全额）。
    // 第二次掉血是击退的落地伤害（同一只虫子，飞起来又摔下来）—— 落地
    // 伤害那条路径于是也被这个场景覆盖了。
    let dmg = h.of(EventKind::WormDamaged);
    assert_eq!(dmg.len(), 2);
    assert_eq!(
        dmg[0].1.slot, dmg[1].1.slot,
        "两次掉血是同一只虫子：先被炸、再摔"
    );
    let rocket = WeaponTable::m2_default().get(0);
    assert!(
        dmg[0].1.param > 0 && dmg[0].1.param < rocket.damage as i32,
        "掉血量落在 (0, 全额) 之间才说明衰减那一段在跑"
    );
}

/// 剧本里有一根**真的钩住了**的绳索，把轮到的那只虫子拉离了原地。
///
/// ## 为什么要有这一条
///
/// 矩阵（§3.5 的 12 格）只跑这个场景，所以绳索那条路径在 wasm 上跑没跑过，
/// 只取决于这里。而"甩了但没钩住"和"没甩"在时间线上只差三条输入：
/// 落空**没有任何事件、也不消耗回合**（`README`「绳索」），哈希照样稳定。
///
/// 这里记的是意图（钩住了、是轮到的那只虫子、它真的挪了地方、回合没被绳索
/// 结束）；钩点和落点的具体数字在上面那条测量里。
#[test]
fn golden_covers_the_rope() {
    let mut h = Harness::golden();
    h.run(golden::M0_TICKS, &golden::M0_SCRIPT);

    let ropes = h.of(EventKind::RopeAttached);
    assert_eq!(ropes.len(), 1, "剧本里应该恰好钩住一次");
    let (at, rope) = ropes[0];
    assert!(rope.param > 0, "绳长是 0 —— 钩点落在虫子自己身上");

    // 甩绳的是当时轮到的那只虫子：`at` 之前最近的一次 `TurnBegan` 就是它的回合。
    let turn = h
        .of(EventKind::TurnBegan)
        .into_iter()
        .rfind(|(t, _)| *t <= at)
        .expect("绳索之前应该已经开始了一个回合");
    assert_eq!(turn.1.slot, rope.slot, "甩绳的不是轮到的那只虫子");
    let slot = rope.slot as usize;

    // 它真的被拉走了：收场时的位置离回合开始时（`TurnBegan` 带的位置）
    // 至少 100 像素。一条 5 像素的绳也走得通每一条分支，但那说明不了
    // "沿直线拉过去"这件事在 wasm 上发生过。
    let (sx, sy) = turn.1.pos.to_px();
    let end = h.st.worms[slot];
    let (dx, dy) = (end.x as i32 - sx, end.y as i32 - sy);
    assert!(
        dx * dx + dy * dy >= 100 * 100,
        "绳索把虫子从 ({sx}, {sy}) 拉到了 ({}, {}) —— 没挪地方",
        end.x,
        end.y
    );

    // 绳索不结束回合：这个回合是**主动结束**的，而且结束在绳索之后
    // （落稳了才交棒）。绳索要是自己结束了回合，换手会早于 `end_turn`
    // 那条输入加上 SETTLE_TICKS。
    let end_turn_tick = golden::M0_SCRIPT
        .iter()
        .find(|f| f.kind() == Some(sim::input::IntentKind::EndTurn))
        .expect("剧本里应该有一条 EndTurn")
        .tick;
    assert!(end_turn_tick > at, "先结束回合、后甩绳");
    let ended = h
        .of(EventKind::TurnEnded)
        .into_iter()
        .find(|(_, e)| e.slot == rope.slot)
        .expect("甩绳的那个回合应该结束过");
    assert_eq!(ended.0, end_turn_tick + SETTLE_TICKS - 1);

    // 拉过去之后它站着，没死、没掉出世界。
    assert_eq!(h.st.worms[slot].alive, 1);
    assert!(
        h.st.worms[slot].supported(&h.st.terrain),
        "被绳拉过去之后虫子悬在半空"
    );
}

/// `rng` 每个回合恰好被抽一次 —— 不多不少，而且没有别人在抽。
///
/// ## 为什么这条值得单独一个测试
///
/// 随机数的调用次数一旦和分支有关（"有虫子死了就多抽一次"），两边的
/// 序列会在第一次分歧之后**永久**错开，而症状是"过了一会儿大家的风向
/// 不一样了" —— 距离原因几十个 tick 远。
///
/// 做法是把整个 `Rng` 的字节和一个手动推进了 N 次的 `Rng` 比。
/// 这比"风变了没有"强得多：后者在多抽一次的时候照样是绿的。
#[test]
fn rng_is_drawn_exactly_once_per_turn() {
    let mut h = Harness::golden();
    h.run(golden::M0_TICKS, &golden::M0_SCRIPT);
    let turns = h.of(EventKind::TurnBegan).len();
    assert_eq!(turns, 8, "剧本跨七个回合，收场时第八个刚开始（993）");

    let w = golden::spec().wind_max.abs().to_bits();
    let mut reference = Rng::new(golden::M0_SEED);
    for _ in 0..turns {
        reference.range(-w, w);
    }
    assert_eq!(
        bytemuck::bytes_of(&h.st.rng),
        bytemuck::bytes_of(&reference),
        "rng 的消费次数不是每回合一次"
    );

    // 证伪闸：少抽一次就该不一样。不然上面那句话什么都没说。
    let mut off_by_one = Rng::new(golden::M0_SEED);
    for _ in 0..turns - 1 {
        off_by_one.range(-w, w);
    }
    assert_ne!(
        bytemuck::bytes_of(&h.st.rng),
        bytemuck::bytes_of(&off_by_one)
    );
}

/// 风在一个回合之内不变，换手时变。
#[test]
fn wind_is_constant_within_a_turn_and_only_affects_marked_weapons() {
    let mut h = Harness::golden();
    h.step(&[]); // 回合 1 开始，抽了第一次风
    let w1 = h.st.wind;
    for _ in 0..100 {
        h.step(&[]);
        assert_eq!(h.st.wind.to_bits(), w1.to_bits(), "回合中途风不能变");
    }
    assert!(
        w1.abs().to_bits() <= golden::spec().wind_max.abs().to_bits(),
        "风必须在上限之内"
    );

    // `W_WIND` 真的被读了：同一个开局、同一发子弹，只有 flags 不同。
    let table = WeaponTable::m2_default();
    assert!(table.get(0).wind_affected(), "火箭筒受风");
    assert!(!table.get(1).wind_affected(), "手雷不受风");

    let land = |flags: u8| -> i32 {
        let mut h = Harness::flat(&golden::spec(), 400);
        h.st.weapons.slots[0] = Weapon {
            max_power: Fx::from_int(10),
            blast_r: 24,
            blast_core: 12,
            damage: 45,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags,
            _pad: 0,
        };
        h.step(&[]);
        // 风写死成上限值：这条测的是"读没读"，不是"读得准不准"。
        // 不能写一个更大的数 —— 0.5 会把弹丸吹出世界，于是两边都没有
        // `Impact`，而那种"测试失败"说的是测试的事，不是 sim 的事。
        h.st.wind = golden::spec().wind_max;
        h.run(
            400,
            &[InputFrame::aim(1, 0, 896, 60_000), InputFrame::fire(2, 0)],
        );
        h.of(EventKind::Impact)
            .first()
            .expect("该有一发落地")
            .1
            .pos
            .to_px()
            .0
    };
    let with = land(W_WIND);
    let without = land(0);
    assert!(
        with > without + 50,
        "带 W_WIND 的弹丸必须被风吹得更远（{with} vs {without}）"
    );
}

// ── 输入闸：相位 + 席位 ─────────────────────────────────────────

/// 只有当前队伍、只在瞄准相位，输入才算数。
///
/// 这是 §5.4 落在 sim 里的那一句。校验在模拟内部，于是它在每个宿主上
/// 都一样 —— 而不是每个宿主写一遍，漏写的那个宿主变成作弊客户端。
#[test]
fn inputs_are_ignored_outside_the_aiming_phase_and_from_other_seats() {
    let spec = golden::spec();
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]); // 回合 1：槽 0，队 0
    assert_eq!(h.st.turn.worm, 0);
    assert_eq!(h.st.turn.phase, TurnPhase::Aiming as u8);

    let x0 = h.st.worms[0].x;

    // 别人的席位：队 1 想替队 0 走路。
    h.run(5, &[InputFrame::walk(h.st.tick, 1, 1)]);
    assert_eq!(h.st.worms[0].x, x0, "队 1 不能动队 0 的虫子");
    assert_eq!(h.st.turn.walk, 0);

    // 自己的席位：动得了。
    let t = h.st.tick;
    h.run(5, &[InputFrame::walk(t, 0, 1)]);
    assert!(h.st.worms[0].x > x0, "自己的回合应该走得动");

    // 开火之后进了 Resolving，这时谁的输入都不算。
    let t = h.st.tick;
    h.run(2, &[InputFrame::fire(t, 0)]);
    assert_eq!(h.st.turn.phase, TurnPhase::Resolving as u8);
    let x1 = h.st.worms[0].x;
    let t = h.st.tick;
    h.run(10, &[InputFrame::walk(t, 0, -1)]);
    assert_eq!(h.st.worms[0].x, x1, "弹丸在飞的时候不能走路");

    // 证伪闸：`accepts_from` 对当前席位 + Aiming 必须是 true，
    // 否则上面那三条"被忽略"全都是因为别的原因。
    let mut fresh = Harness::flat(&spec, 400);
    fresh.step(&[]);
    assert!(fresh.st.turn.accepts_from(0));
    assert!(!fresh.st.turn.accepts_from(1));
}

/// 一个回合只能开一发。
#[test]
fn one_shot_per_turn() {
    let spec = golden::spec();
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    let t = h.st.tick;
    // 同一 tick 里连发三次。定序是服务端的职责（§5.2），这里模拟的是
    // 一个把三条都塞进同一 tick 的恶意客户端。
    h.step(&[
        InputFrame::fire(t, 0),
        InputFrame::fire(t, 0),
        InputFrame::fire(t, 0),
    ]);
    assert_eq!(h.st.proj_count, 1, "三条 Fire 只能有一发出膛");
    assert_eq!(h.st.turn.fired, 1);
}

/// 选一个空槽位 = 什么都没发生；开火打不出空武器。
#[test]
fn an_empty_weapon_slot_can_be_neither_selected_nor_fired() {
    let spec = golden::spec();
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);

    let t = h.st.tick;
    h.step(&[InputFrame::select(t, 0, 10)]); // 10 号是空的（8、9 号是钢梁）
    assert_eq!(h.st.turn.weapon, 0, "空槽位选不中，维持原选择");

    let t = h.st.tick;
    h.step(&[InputFrame::select(t, 0, 9999)]); // 越界
    assert_eq!(h.st.turn.weapon, 0, "越界的武器索引不能 panic，也不能选中");

    // 把 0 号也清空，然后开火。
    h.st.weapons.slots[0] = Weapon::DUD;
    let t = h.st.tick;
    h.step(&[InputFrame::fire(t, 0)]);
    assert_eq!(h.st.proj_count, 0, "空武器打不出炮弹");
    assert_eq!(
        h.st.turn.fired, 0,
        "而且不能把回合标记成已开火 —— 否则配置错误会偷掉玩家一个回合"
    );
}

/// 当前虫子死了，回合立刻结束 —— **哪怕不限时**。
///
/// 一个死了的虫子没有任何办法结束自己的回合（它收不到输入也没人替它发），
/// 而胜负判定只在换手里。所以没有这一条的话，"不限时 + 当前虫子被炸死"
/// 会把一局永久停在瞄准相位：不崩溃、不报错、哈希照样稳定。
#[test]
fn a_dead_worms_turn_ends_even_without_a_clock() {
    let spec = SimSpec {
        teams: 2,
        worms_per_team: 2,
        worm_hp: 100,
        turn_ticks: 0, // 不限时 —— 这一条的全部意义在这里
        ..duel_spec(8)
    };
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    let victim = h.st.turn.worm as usize;
    assert_eq!(h.st.turn.phase, TurnPhase::Aiming as u8);

    // 不限时的回合在一千个 tick 之后照样是它的回合。
    h.run(1000, &[]);
    assert_eq!(h.st.turn.worm as usize, victim);

    // 现在把它弄死（直接改状态：这条测的是状态机，不是怎么死的）。
    h.st.worms[victim].alive = 0;
    h.log.clear();
    h.run(SETTLE_TICKS + 3, &[]);
    assert_ne!(h.st.turn.worm as usize, victim, "死了就该换手");
    assert_eq!(h.of(EventKind::TurnBegan).len(), 1);
    assert!(!h.st.turn.is_over(), "还有两队，不该结束");
}

// ── 走路：§4.4 的三条分支 ───────────────────────────────────────

/// 一只放在给定位置的虫子，和一块指定的地形。
fn standing(floor_y: i32) -> (Box<Terrain>, Worm) {
    let mut t = bytemuck::zeroed_box::<Terrain>();
    fill_floor(&mut t, floor_y);
    let mut w = Worm::default();
    assert!(w.place(&t, &sim::rules::Rules::m6_default(), 100, 100));
    (t, w)
}

/// 台阶高 ≤ `MAX_STEP` 能爬上去，更高的爬不上去。
///
/// 这两条必须在**同一个**测试里：只有"能爬"的那条时，一个把上限写成
/// 100 的实现照样全绿。
#[test]
fn walk_climbs_up_to_max_step_and_no_further() {
    for h in 1..=MAX_STEP + 2 {
        let (mut t, mut w) = standing(400);
        // 在虫子右边立一根 h 像素高的柱子。
        for y in (400 - h)..400 {
            for x in 104..120 {
                t.cells[y as usize * TW + x] = 255;
            }
        }
        let y0 = w.y;
        let moved = {
            let mut n = 0;
            for _ in 0..20 {
                if w.walk(&t, &sim::rules::Rules::m6_default(), 1) {
                    n += 1;
                }
            }
            n
        };
        if h <= MAX_STEP {
            assert!(moved > 4, "{h} 像素的台阶应该爬得上去");
            assert_eq!(w.y, y0 - h as i16, "爬上去之后脚底应该在台阶面上");
        } else {
            // 一步也走不动，而且**贴着墙停住** —— 身体半宽是 3，墙在
            // x = 104，所以站在 100 的时候右边缘（103）已经紧贴墙面。
            assert_eq!(moved, 0, "{h} 像素的墙应该挡住虫子");
            assert_eq!(w.x, 100);
            assert_eq!(w.y, y0);
        }
    }
}

/// 下坡跟着地面走；走出悬崖边不是"被挡住"，是开始下落。
#[test]
fn walk_follows_the_ground_down_and_steps_off_a_cliff() {
    // 右半边的地板低 3 像素。
    let mut t = bytemuck::zeroed_box::<Terrain>();
    fill_floor(&mut t, 400);
    for y in 400..403 {
        for x in 110..TW {
            t.cells[y * TW + x] = 0;
        }
    }
    let mut w = Worm::default();
    assert!(w.place(&t, &sim::rules::Rules::m6_default(), 100, 100));
    let y0 = w.y;
    for _ in 0..15 {
        w.walk(&t, &sim::rules::Rules::m6_default(), 1);
    }
    assert_eq!(w.y, y0 + 3, "应该顺着台阶走下去，而不是悬在空中");
    assert!(w.supported(&t));

    // 悬崖：地板只到 x = 110。
    let mut t = bytemuck::zeroed_box::<Terrain>();
    for y in 400..TH {
        for x in 0..=110 {
            t.cells[y * TW + x] = 255;
        }
    }
    let mut w = Worm::default();
    assert!(w.place(&t, &sim::rules::Rules::m6_default(), 100, 100));
    for _ in 0..30 {
        w.walk(&t, &sim::rules::Rules::m6_default(), 1);
    }
    assert!(w.x as i32 > 110, "走出悬崖边之后 x 应该继续增加");
    assert!(
        !w.supported(&t),
        "悬崖外面没有支撑 —— 接下来该由下落规则接手"
    );
}

/// 顶着墙按方向键，虫子要转身。
#[test]
fn facing_updates_even_when_blocked() {
    let (mut t, mut w) = standing(400);
    for y in 300..400 {
        for x in 104..120 {
            t.cells[y * TW + x] = 255;
        }
    }
    w.facing = -1;
    for _ in 0..10 {
        w.walk(&t, &sim::rules::Rules::m6_default(), 1);
    }
    assert_eq!(w.facing, 1, "被挡住也要朝向按键方向");
    assert_eq!(w.x, 100);
}

// ── 下落与三种死法 ──────────────────────────────────────────────

/// 落差超过 `FALL_SAFE` 才掉血，掉的血和落差成正比。
#[test]
fn fall_damage_starts_past_the_safe_drop() {
    let spec = SimSpec {
        worm_hp: 500,
        ..duel_spec(1)
    };
    for drop in [FALL_SAFE - 4, FALL_SAFE, FALL_SAFE + 2, 60] {
        let mut h = Harness::flat(&spec, 400);
        h.step(&[]);
        // 把虫子凭空举高 `drop` 像素，然后让它掉回来。
        let i = h.st.turn.worm as usize;
        h.st.worms[i].y -= drop as i16;
        h.log.clear();
        h.run(120, &[]);
        let dmg: i32 = h
            .of(EventKind::WormDamaged)
            .iter()
            .map(|(_, e)| e.param)
            .sum();
        let expect = if drop <= FALL_SAFE {
            0
        } else {
            (drop - FALL_SAFE) / worm::FALL_DAMAGE_DIV
        };
        assert_eq!(dmg, expect, "落差 {drop} 的掉血量不对");
        if expect > 0 {
            let died = h.of(EventKind::WormDied);
            assert!(died.is_empty(), "500 血不该被摔死");
            assert_eq!(
                h.of(EventKind::WormDamaged)[0].1.param,
                expect,
                "摔伤要一次结清，不是每 tick 掉一点"
            );
        }
    }
}

/// 摔死也走同一个入口，死因是 `DEATH_FALL`。
#[test]
fn a_long_enough_fall_is_lethal() {
    let mut h = Harness::flat(&duel_spec(7), 400); // 1 血
    h.step(&[]);
    let i = h.st.turn.worm as usize;
    h.st.worms[i].y -= 60;
    h.log.clear();
    h.run(120, &[]);

    let died = h.of(EventKind::WormDied);
    assert_eq!(died.len(), 1);
    assert_eq!(died[0].1.slot as usize, i);
    assert_eq!(died[0].1.param, DEATH_FALL);
    assert_eq!(
        h.of(EventKind::WormDamaged)[0].1.param,
        1,
        "报的是实际掉血（只剩 1 血），不是名义摔伤 22"
    );
}

/// 掉出世界 = 立刻死，死因是 `DEATH_VOID`，而且走的是同一个扣血入口。
#[test]
fn falling_out_of_the_world_kills_outright() {
    let spec = SimSpec {
        worm_hp: 100,
        ..duel_spec(2)
    };
    // 把地板整块抽掉 —— 两只虫子都该掉下去。**两只**是刻意的：
    // 同一 tick 里死多只是最容易漏事件的情形。
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    h.st.terrain.clear();
    h.log.clear();
    h.run(600, &[]);

    let dmg = h.of(EventKind::WormDamaged);
    let died = h.of(EventKind::WormDied);
    assert_eq!(died.len(), 2, "两只都该掉出世界");
    assert_eq!(dmg.len(), 2, "死亡也要先掉血 —— 三种死法一个入口");
    for (i, (t, e)) in died.iter().enumerate() {
        assert_eq!(e.param, DEATH_VOID);
        assert_eq!(dmg[i].1.slot, e.slot, "掉血和死亡要指向同一只虫子");
        assert_eq!(dmg[i].1.param, 100, "掉出世界扣掉剩余全部生命");
        assert_eq!(dmg[i].0, *t, "掉血和死亡在同一 tick");
        assert_eq!(h.st.worms[e.slot as usize].alive, 0);
    }
    // 顺带：全灭之后换手那条路径会把这一局判成平局。
    assert_eq!(h.of(EventKind::GameOver)[0].1.param, -1);
}

/// 爆炸的伤害从核心到外缘线性衰减，和挖洞同一条曲线。
#[test]
fn blast_damage_falls_off_from_core_to_rim() {
    let w = Weapon {
        max_power: Fx::from_int(10),
        blast_r: 40,
        blast_core: 10,
        damage: 100,
        fuse: 0,
        carve: 255,
        effects: 0,
        flags: 0,
        _pad: 0,
    };
    assert_eq!(w.damage_at(0), 100);
    assert_eq!(w.damage_at(10), 100, "核心边界上还是全额");
    assert_eq!(w.damage_at(25), 50, "核心和外缘的中点是一半");
    assert_eq!(w.damage_at(40), 0, "外缘上恰好归零");
    assert_eq!(w.damage_at(41), 0);
    assert_eq!(w.damage_at(10_000), 0, "远处不能溢出成一个大数");

    // 证伪闸：如果衰减被写成"核心内外都全额"，中点那条就该变红。
    assert_ne!(w.damage_at(25), w.damage_at(0));

    // 退化参数不能 panic，也不能给出负伤害（§3.7 的同一条）。
    let bad = Weapon {
        blast_r: -5,
        blast_core: 99,
        damage: -7,
        ..w
    };
    assert_eq!(bad.damage_at(0), 0);
    assert_eq!(bad.damage_at(3), 0);
}

/// 一发炸死一只虫子：事件顺序是 `Impact → TerrainCarved → WormDamaged → WormDied`。
///
/// 顺序是**对外契约**（`step.rs` 的模块头）：壳因此可以无条件地
/// "收到掉血就飘字、收到死亡就播动画"，不用判断谁先谁后。
#[test]
fn a_lethal_blast_emits_impact_then_carve_then_damage_then_death() {
    let spec = duel_spec(3); // 1 血
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    let shooter = h.st.turn.worm as usize;
    let victim = (0..MAX_WORMS)
        .find(|&i| i != shooter && h.st.worms[i].alive != 0)
        .unwrap();

    // 把受害者搬到射手旁边，然后朝它脚下开一枪。
    h.st.worms[victim].x = h.st.worms[shooter].x + 20;
    h.st.worms[victim].y = h.st.worms[shooter].y;
    h.log.clear();
    let t = h.st.tick;
    h.run(
        60,
        &[InputFrame::aim(t, 0, 8, 4_000), InputFrame::fire(t + 1, 0)],
    );

    let kinds: Vec<EventKind> = h
        .log
        .iter()
        .map(|(_, e)| EventKind::from_u8(e.kind).unwrap())
        .filter(|k| {
            matches!(
                k,
                EventKind::Impact
                    | EventKind::TerrainCarved
                    | EventKind::WormDamaged
                    | EventKind::WormDied
            )
        })
        .collect();
    let head = &kinds[..4.min(kinds.len())];
    assert_eq!(
        head,
        &[
            EventKind::Impact,
            EventKind::TerrainCarved,
            EventKind::WormDamaged,
            EventKind::WormDied
        ],
        "事件顺序变了（实际：{kinds:?}）"
    );
    let died = h.of(EventKind::WormDied);
    assert_eq!(died[0].1.param, DEATH_BLAST);
    assert_eq!(
        h.of(EventKind::WormDamaged)[0].1.param,
        1,
        "掉血事件报的是**实际**掉血，不是名义伤害"
    );
}

// ── 胜负与不变量 ────────────────────────────────────────────────

/// 最后一队站着 → `GameOver`，`param` 是那一队。
#[test]
fn game_over_names_the_surviving_team() {
    let spec = duel_spec(4);
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    // 把队 1 全部抹掉（直接改状态 —— 这条测的是判定，不是怎么死的）。
    for i in 0..MAX_WORMS {
        if worm::team_of(i) == 1 {
            h.st.worms[i].alive = 0;
        }
    }
    h.log.clear();
    h.run(
        2 * (SETTLE_TICKS + 2),
        &[InputFrame::end_turn(h.st.tick, 0)],
    );

    let over = h.of(EventKind::GameOver);
    assert_eq!(over.len(), 1, "GameOver 只能发一次");
    assert_eq!(over[0].1.param, 0, "活着的是队 0");
    assert_eq!(over[0].1.slot, Event::NO_SLOT);
    assert!(h.st.turn.is_over());

    // 停在这里：GameOver 之后不再换手。
    let idx = h.st.turn.index;
    h.run(300, &[]);
    assert_eq!(h.st.turn.index, idx);
    assert_eq!(h.of(EventKind::GameOver).len(), 1);
}

/// 全灭 = 平局（`param == -1`），而且那也走同一条路径。
#[test]
fn a_mutual_wipe_is_a_draw() {
    let spec = duel_spec(5);
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    for i in 0..MAX_WORMS {
        h.st.worms[i].alive = 0;
    }
    h.log.clear();
    h.run(SETTLE_TICKS + 2, &[InputFrame::end_turn(h.st.tick, 0)]);
    let over = h.of(EventKind::GameOver);
    assert_eq!(over.len(), 1);
    assert_eq!(over[0].1.param, -1, "同归于尽是平局，不是队 0 获胜");
}

/// 只有一支队伍的布局立刻 `GameOver` —— 开局和换手是同一条路径。
#[test]
fn a_single_team_layout_is_over_immediately() {
    let spec = SimSpec {
        teams: 1,
        ..duel_spec(6)
    };
    let mut h = Harness::flat(&spec, 400);
    h.step(&[]);
    assert!(h.st.turn.is_over());
    assert_eq!(h.of(EventKind::GameOver)[0].1.param, 0);
    assert_eq!(h.st.turn.index, 0, "一个回合都没开始过");
}

/// 回合**一定**会推进：一个输入都不给，也要换手。
///
/// 这是 §17.8 那几道超时闸在 sim 内部的对应物。一个卡住的回合在
/// lockstep 里等于整局冻结，而它不报错、不崩溃、哈希照样稳定。
#[test]
fn the_turn_always_advances_even_with_no_input_at_all() {
    let mut h = Harness::golden();
    h.run(4000, &[]);
    let n = h.of(EventKind::TurnBegan).len();
    let expect = 1 + 4000 / (golden::M0_TURN_TICKS + SETTLE_TICKS);
    assert_eq!(n as u32, expect, "空转时回合该匀速推进");

    // 不限时的那种配置不会推进 —— 这条是上面那个常量的意义所在。
    let spec = SimSpec {
        turn_ticks: 0,
        ..golden::spec()
    };
    let mut h = Harness::flat(&spec, 400);
    h.run(4000, &[]);
    assert_eq!(
        h.of(EventKind::TurnBegan).len(),
        1,
        "turn_ticks = 0 就是不限时：没有输入就永远停在第一个回合"
    );
}

/// 非法的相位字节会被修好，而不是把一局冻住。
///
/// 这个字节只可能来自宿主交进来的一块没 `init` 过的内存。静默修复在
/// 这里是对的：另一个选择是无限停摆，而那个更难诊断。
#[test]
fn an_illegal_phase_byte_repairs_itself() {
    let mut h = Harness::golden();
    h.step(&[]);
    let idx = h.st.turn.index;
    h.st.turn.phase = 77;
    assert!(TurnPhase::from_u8(77).is_none());

    h.step(&[]);
    assert_eq!(h.st.turn.phase, TurnPhase::Settling as u8);
    h.run(SETTLE_TICKS + 2, &[]);
    assert_eq!(h.st.turn.index, idx + 1, "修好之后应该照常换手");
}

/// `Turn` 的那几个派生判断只有一份实现。
#[test]
fn phase_predicates_have_exactly_one_implementation() {
    assert!(TurnPhase::Aiming.accepts_intents());
    for p in [
        TurnPhase::Resolving,
        TurnPhase::Settling,
        TurnPhase::GameOver,
    ] {
        assert!(!p.accepts_intents());
    }
    // 枚举和字节的往返。录像里存的是字节（§5.6）。
    for v in 0..=u8::MAX {
        match TurnPhase::from_u8(v) {
            Some(p) => assert_eq!(p as u8, v),
            None => assert!(!(1..=4).contains(&v)),
        }
    }
}

/// 队伍/队内序号是**算出来的**，不是存下来的（§4.1）。
#[test]
fn team_is_derived_from_the_slot() {
    let mut seen = [0usize; 4];
    for slot in 0..MAX_WORMS {
        let t = worm::team_of(slot) as usize;
        assert!(t < worm::MAX_TEAMS);
        assert_eq!(worm::index_in_team(slot) as usize, seen[t]);
        seen[t] += 1;
    }
    assert_eq!(seen, [worm::WORMS_PER_TEAM; 4]);

    // 交错的意义：相邻槽位一定不同队，于是"往后数第一只活虫"
    // 自动做到队伍轮转。
    for slot in 0..MAX_WORMS - 1 {
        assert_ne!(worm::team_of(slot), worm::team_of(slot + 1));
    }
}

/// 活着的队伍掩码既说"剩几队"又说"剩哪队"。
#[test]
fn alive_teams_is_a_mask_not_a_count() {
    let spec = golden::spec();
    let mut h = Harness::flat(&spec, 400);
    assert_eq!(turn::alive_teams(&h.st), 0b11);
    for i in 0..MAX_WORMS {
        if worm::team_of(i) == 0 {
            h.st.worms[i].alive = 0;
        }
    }
    assert_eq!(
        turn::alive_teams(&h.st),
        0b10,
        "剩下的是队 1，不只是'剩一队'"
    );
}
