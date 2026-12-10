//! bot v0 的闸。
//!
//! ## 这张表里没有一条断言"bot 该走哪一步"
//!
//! 刻意的。bot 在确定性边界**之外**（ARCHITECTURE §8.5 原则二），断言
//! 具体着法就等于偷偷把它搬回边界里 —— 而那条断言会在第一次换 CPU、
//! 改搜索顺序、或者开线程的那天炸，红起来指的不是 bug。
//!
//! 所以每一条只断言**结构性质**：字节有没有被改回去、吐出的 Intent
//! 放不放得回原样、轮不到的时候闭不闭嘴。唯一一条关于强弱的
//! （`the_bot_beats_a_fixed_angle_baseline`）比的也是"比基线强"，
//! 不是"打出 137 点伤害"。
//!
//! ## 预算一律按节点数
//!
//! 不按墙上时间。arm64 那一列整套 `cargo test` 都跑在
//! `qemu-aarch64-static` 里，慢一个数量级 —— 一个会在慢机器上少搜几百个
//! 候选的闸，红了也不知道是谁的错。

use bot::driver::{self, Seat};
use bot::{baseline_intents, decide, Arena, BotConfig, Budget, Order};
use bytemuck::zeroed_box;
use sim::golden::{self, Prefill, PREFILLS};
use sim::state::SimSpec;
use sim::undo::UndoLog;
use sim::{EventSink, InputFrame, Scratch, State};

/// 闸里用的小网格：每件可选武器 × 9 个角度 × 3 档力度（[`grid`] 个候选）。
///
/// 比默认网格（1120）小一个数量级，而且**预算盖得住整个网格** ——
/// 一个被预算截断的搜索只搜到左半边的角度，那样的 bot 打不过基线，
/// 而那会让最后一条闸红得毫无信息。
fn small(budget: u32) -> BotConfig {
    BotConfig {
        budget: Budget::Nodes(budget),
        noise: 0,
        order: Order::Fixed,
        max_rollout_ticks: 240,
        angle_step: 64,
        power_levels: 3,
        target_columns: 8,
        preludes: true,
        position_weight: 2,
    }
}

/// 默认预算盖得住默认网格。网格是数出来的（武器表一变它就变），预算是写死的 ——
/// 这条就是那两者之间的绳子。加了第 5、6 把武器之后它们之间断过一次：网格
/// 1584、预算 792，后几把武器没被搜，而什么都没红。
#[test]
fn the_default_budget_covers_the_default_grid() {
    let mut st = bytemuck::zeroed_box::<State>();
    st.load_default_content();
    let cfg = BotConfig::default();
    let n = bot::candidates(&st, &cfg).len() as u32;
    assert_eq!(
        cfg.budget,
        Budget::Nodes(n),
        "默认网格 {n} 个候选，预算不等于它"
    );
}

/// 要目标列的武器（空袭、传送）每把恰好 `target_columns` 个候选，落点两两不同。
#[test]
fn targeted_weapons_search_columns_not_angles() {
    let mut st = bytemuck::zeroed_box::<State>();
    st.load_default_content();
    let cfg = small(0);
    for w in [5u16, 6] {
        let mut p: Vec<u16> = bot::candidates(&st, &cfg)
            .into_iter()
            .filter(|c| c.weapon == w)
            .map(|c| c.power)
            .collect();
        assert_eq!(p.len(), cfg.target_columns as usize, "武器 {w}");
        p.dedup();
        assert_eq!(
            p.len(),
            cfg.target_columns as usize,
            "武器 {w} 有重复的落点"
        );
    }
}

/// [`small`] 那张网格一共多少个候选 —— **数出来的，不是写死的**。
///
/// 原来这里到处写着 `small(grid())`（3 件武器 × 9 × 3）。加了第 4 件武器
/// （集束炸弹）那天，"预算盖得住整个网格"这条闸红了 —— 它红得对，但
/// 那个 81 本来就是一个手抄的、会过期的数。
fn grid() -> u32 {
    let mut st = bytemuck::zeroed_box::<State>();
    st.weapons = sim::weapon::WeaponTable::m2_default();
    bot::candidates(&st, &small(0)).len() as u32
}

/// 一局 bot 对战用的开局契约。
///
/// `turn_ticks` 压到 300（golden 用的也是这个数）：bot 打不出去的那个
/// 回合会一直等到超时，而 `m0_default` 的 1800 会让一次这样的回合
/// 吃掉半局的 tick 预算。
fn spec(seed: u64) -> SimSpec {
    let mut s = SimSpec::m0_default(seed);
    s.turn_ticks = 300;
    s
}

const MAX_TICKS: u32 = 12_000;

/// 一局的地图种子。第一个就是 golden 那张（`M0_MAP_SEED`），后面顺着加 ——
/// 一个总在同一张地图上打的 bot，搜索的毛病会被那张地图的形状藏起来。
const MAPS: [u64; 4] = [0xA17E_0001, 0xA17E_0002, 0xA17E_0003, 0xA17E_0004];

fn bufs() -> (Box<State>, Box<Scratch>, Box<EventSink>, Box<UndoLog>) {
    (
        zeroed_box::<State>(),
        zeroed_box::<Scratch>(),
        zeroed_box::<EventSink>(),
        zeroed_box::<UndoLog>(),
    )
}

/// 把 golden 那一局跑到 `tick`，顺手给 `scratch` 一个指定的预填。
fn at_tick(tick: u32, p: Prefill) -> (Box<State>, Box<Scratch>, Box<EventSink>, Box<UndoLog>) {
    let (mut st, mut sc, mut ev, undo) = bufs();
    golden::setup(&mut st);
    golden::fill_scratch(&mut sc, p);
    golden::resume(&mut st, &mut sc, &mut ev, tick);
    (st, sc, ev, undo)
}

// ── ① 原则一的机械形式 ──────────────────────────────────────────

/// `decide` 返回时 `State` 的 531,248 字节必须和进去时逐字节相同。
///
/// 没有这一条，"bot 是一个客户端、它的输出只有 Intent"就只是一句注释。
/// 搜索**必须**往 `State` 上写（它就是在推演），所以这条性质只能由
/// `Arena::rollout` 的函数体保证，而这里是检查它真的保证了。
///
/// `UndoLog` 还额外喂一遍**敌意预填**：它是宿主的缓冲，可以带着上一局的
/// 残留。一个 `active != 0` 的垃圾日志会让第一次 `begin` 被拒，而紧接着
/// 那次 `rollback` 会把垃圾字节写进 `State` —— 那是这条闸最该抓到的东西。
#[test]
fn decide_leaves_state_byte_identical() {
    let cfg = small(grid());
    let mut checked = 0;
    for p in PREFILLS {
        for tick in [0u32, 7, 120, 301, 455, 620, 880] {
            for hostile in [0u8, 0xFF] {
                let (mut st, mut sc, mut ev, mut undo) = at_tick(tick, p);
                bytemuck::bytes_of_mut(&mut *undo).fill(hostile);

                let before = bytemuck::bytes_of(&*st).to_vec();
                let mut out = Vec::new();
                {
                    let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
                    decide(&mut arena, &cfg, &mut out);
                }
                let after = bytemuck::bytes_of(&*st);
                assert_eq!(
                    before.len(),
                    after.len(),
                    "State size moved under us at tick {tick}"
                );
                let diff = before.iter().zip(after.iter()).position(|(a, b)| a != b);
                assert!(
                    diff.is_none(),
                    "decide changed State at byte {:?} (tick {tick}, prefill {}, hostile undo {hostile:#x})",
                    diff,
                    p.name()
                );
                checked += 1;
            }
        }
    }
    assert_eq!(checked, PREFILLS.len() * 7 * 2);
}

// ── ② 非空性：搜索真的写过，也真的退回来了 ──────────────────────

/// 上一条对一个"什么都不搜的 bot"也绿。这一条把两件事分别数出来：
///
/// 1. 投机段**里面**，`State` 和进来时**不同**（真的挖了地、真的扣了血）；
/// 2. 闭包返回之后，又逐字节相同了。
///
/// 外加一条配对验证：同样的输入，把 `rollback` 换成 `end`（提交），
/// 字节**必须**不同。那一条走 `sim` 的原始 API，不给 bot 开一个
/// 只在测试里存在的后门 —— 一个只有测试走得到的分支证明不了生产路径。
#[test]
fn a_leaky_rollout_really_does_change_the_bytes() {
    let (mut st, mut sc, mut ev, mut undo) = at_tick(7, Prefill::Zero);
    let before = bytemuck::bytes_of(&*st).to_vec();

    let (changed_inside, tiles) = {
        let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
        arena.rollout(|r| {
            // 一发满力度的火箭，朝自己的朝向高抛。
            let open = [
                InputFrame::select(0, 0, 0),
                InputFrame::aim(0, 0, sim::turn::AIM_UP_RIGHT, 65_535),
                InputFrame::fire(0, 0),
            ];
            r.step(&open);
            for _ in 0..200 {
                r.step(&[]);
            }
            let inside = bytemuck::bytes_of(r.view()) != before.as_slice();
            (inside, r.tiles_saved())
        })
    };

    assert!(
        changed_inside,
        "the speculative segment did not change a single byte -- \
         every byte-identity assertion above is vacuous"
    );
    assert!(tiles > 0, "the shot carved no terrain at all");
    assert_eq!(
        bytemuck::bytes_of(&*st),
        before.as_slice(),
        "Arena::rollout did not restore State"
    );

    // 配对：`end` 而不是 `rollback`。
    let (mut st2, mut sc2, mut ev2, mut undo2) = at_tick(7, Prefill::Zero);
    assert!(undo2.begin(&st2));
    let open = [
        InputFrame::select(0, 0, 0),
        InputFrame::aim(0, 0, sim::turn::AIM_UP_RIGHT, 65_535),
        InputFrame::fire(0, 0),
    ];
    ev2.clear();
    sim::sim_step_speculative(&mut st2, &mut sc2, &open, &mut ev2, &mut undo2);
    for _ in 0..200 {
        ev2.clear();
        sim::sim_step_speculative(&mut st2, &mut sc2, &[], &mut ev2, &mut undo2);
    }
    assert!(undo2.end());
    assert_ne!(
        bytemuck::bytes_of(&*st2),
        before.as_slice(),
        "committing the same speculation left the bytes alone -- \
         then rolling it back proves nothing"
    );

    // 第三半：那条字节恒等的闸真的跑过一个**在搜索的** bot。
    // `nodes == 0`（预算 0）或 `tiles_peak == 0`（一发都没落地）的话，
    // 它恒等得很轻松，而那种绿是假的。
    let (mut st3, mut sc3, mut ev3, mut undo3) = at_tick(7, Prefill::Zero);
    let mut out = Vec::new();
    let rep = {
        let mut arena = Arena::new(&mut st3, &mut sc3, &mut ev3, &mut undo3, 0);
        decide(&mut arena, &small(grid()), &mut out)
    };
    assert!(rep.nodes > 0, "decide evaluated zero candidates");
    assert_eq!(rep.nodes, rep.candidates, "the budget truncated the grid");
    assert!(
        rep.tiles_peak > 0,
        "no rollout ever saved a terrain tile -- the search never fired"
    );
    assert!(rep.best.is_some(), "every candidate came back Unknown");

    // 钉住一条**可达性**事实，不是一条正确性断言：今天 `Score::Unknown`
    // 这条分支在玩法路径上到不了 —— M2 的 3 件武器每发只有一颗弹，而
    // `MAX_PROJECTILES == MAX_EVENTS == 256`，一个 tick 凑不出 256 个事件。
    //
    // 所以它今天是一条**不被执行的拒绝分支**，而那种分支和写错了的在正常
    // 运行里长得一样。钉住 `unknown == 0`：等哪天来了一件子母弹武器，
    // 这一行会红，于是有人会去看那条分支，而不是半年后发现"bot 变保守了"。
    assert_eq!(
        rep.unknown, 0,
        "a candidate overflowed the event sink -- Score::Unknown just became \
         reachable, go read its doc comment"
    );
}

// ── ③ 原则二的本体 ─────────────────────────────────────────────

/// bot 打完一局，把它**吐出的 Intent** 录成录像再放一遍，哈希逐位相同。
///
/// 三个数要相等：live 跑出来的、`record` 重跑出来的、`replay` 从头部
/// 三道校验走过来的。录像录的是 Intent，不是思考 —— 这一条就是那句话。
#[test]
fn a_bot_game_replays_exactly() {
    let cfg = small(grid());
    let sp = spec(0x5EED_0001);
    let seats = [Seat::Bot(cfg), Seat::Bot(cfg)];
    let o = driver::play(&sp, MAPS[0], &seats, MAX_TICKS);

    assert!(!o.log.is_empty(), "the bots never emitted a single intent");
    assert!(o.turns >= 2, "only {} turns happened", o.turns);

    let (recorded, played) = driver::replay_log(&sp, MAPS[0], &o);
    assert_eq!(recorded, o.hash, "re-running the intent log diverged");
    assert_eq!(
        played.as_ref().map(|h| *h),
        Ok(o.hash),
        "replaying through the header checks diverged: {played:?}"
    );
}

/// 四个在候选顺序 / 预算 / 噪声上各不相同的配置，各打一局。
///
/// **每一局都必须原样放得回来**，而且**至少两局吐出的 Intent 流不同**。
/// 后半句是非空性：四个配置要是吐出同一串 Intent，前半句就什么都没验，
/// 而原则二也就从来没有被测过。
#[test]
fn nondeterministic_bots_still_replay_exactly() {
    let sp = spec(0x5EED_0001);
    let mut cfgs = [small(grid()), small(grid()), small(grid()), small(40)];
    cfgs[1].order = Order::Shuffled(0xC0FFEE);
    cfgs[2].noise = 6;
    cfgs[3].order = Order::Shuffled(0xBEEF);

    let mut logs = Vec::new();
    for (i, cfg) in cfgs.into_iter().enumerate() {
        let seats = [Seat::Bot(cfg), Seat::Bot(cfg)];
        let o = driver::play(&sp, MAPS[0], &seats, MAX_TICKS);
        assert!(!o.log.is_empty(), "config {i} emitted nothing");

        let (recorded, played) = driver::replay_log(&sp, MAPS[0], &o);
        assert_eq!(recorded, o.hash, "config {i}: the intent log diverged");
        assert_eq!(
            played.as_ref().map(|h| *h),
            Ok(o.hash),
            "config {i}: replay diverged: {played:?}"
        );
        logs.push(o.log);
    }

    // `InputFrame` 没有 `PartialEq`（它是 `Pod`，权威比较是字节比较 ——
    // 和录像里那份一致）。
    let bytes = |v: &Vec<InputFrame>| bytemuck::cast_slice::<InputFrame, u8>(v).to_vec();
    let distinct = logs
        .iter()
        .enumerate()
        .any(|(i, a)| logs[i + 1..].iter().any(|b| bytes(a) != bytes(b)));
    assert!(
        distinct,
        "all four configurations emitted the same intent stream -- \
         the replay assertions above never exercised a different bot"
    );
}

// ── ④ anytime ──────────────────────────────────────────────────

/// 预算 0 和 1 都必须吐出**非空且合法**的意图。
///
/// anytime 是一条性质，不是一个指望：掉线托管会在任何一个 tick 被调用，
/// 包括服务端只给了它一个 tick 的那次。
///
/// "合法"的判据不是 bot 自己说的 —— 把那几帧真的喂进 `sim`，
/// 相位必须离开 `Aiming`（也就是 sim 真的受理了）。
#[test]
fn budget_zero_still_returns_a_legal_intent() {
    for nodes in [0u32, 1, 2] {
        let cfg = small(nodes);
        let (mut st, mut sc, mut ev, mut undo) = at_tick(7, Prefill::Zero);
        let seat = sim::worm::team_of(st.turn.worm as usize);
        assert!(st.turn.accepts_from(seat));

        let mut out = Vec::new();
        let rep = {
            let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, seat);
            decide(&mut arena, &cfg, &mut out)
        };
        assert!(!out.is_empty(), "budget {nodes} produced no intent at all");
        assert!(
            out.iter().all(|f| f.slot == seat),
            "budget {nodes} spoke for another seat"
        );
        assert_eq!(rep.nodes, nodes.min(rep.candidates));

        ev.clear();
        sim::sim_step(&mut st, &mut sc, &out, &mut ev);
        assert_ne!(
            st.turn.phase(),
            Some(sim::turn::TurnPhase::Aiming),
            "budget {nodes}: sim refused every intent the bot produced"
        );
    }
}

// ── ⑤ 席位 ─────────────────────────────────────────────────────

/// 在任何 tick、任何相位、任何席位上调 `decide`：
///
/// - 每一帧的 `slot` 必须等于 `arena.seat()`；
/// - 轮不到这个席位时必须**一帧也不发**。
///
/// 这是服务端那条 `-spoof-seat` 必须红的闸，在 bot 这一侧的对应物。
/// golden 那一局只有 2 队，所以席位 2/3 永远轮不到 —— 那两个正好是
/// "闭嘴"那一半的样本。
#[test]
fn decide_never_speaks_for_another_seat() {
    let cfg = small(6);
    let mut spoke = 0;
    let mut stayed_quiet = 0;
    let mut t = 0;
    while t < golden::M0_TICKS {
        for seat in 0..4u8 {
            let (mut st, mut sc, mut ev, mut undo) = at_tick(t, Prefill::Zero);
            let accepts = st.turn.accepts_from(seat);
            let mut out = Vec::new();
            {
                let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, seat);
                decide(&mut arena, &cfg, &mut out);
            }
            assert!(
                out.iter().all(|f| f.slot == seat),
                "decide(seat {seat}) emitted a frame for another seat at tick {t}"
            );
            if accepts {
                assert!(
                    !out.is_empty(),
                    "seat {seat} accepts at tick {t} but said nothing"
                );
                spoke += 1;
            } else {
                assert!(
                    out.is_empty(),
                    "seat {seat} does not accept at tick {t} but emitted {} frames",
                    out.len()
                );
                stayed_quiet += 1;
            }
        }
        t += 37;
    }
    // 两半都必须真的发生过 —— 只走到一半的闸是半条闸。
    assert!(spoke > 0 && stayed_quiet > 0, "{spoke} / {stayed_quiet}");
}

// ── ⑥ 它在下棋 ─────────────────────────────────────────────────

/// 上面每一条，一个"永远 `EndTurn`"的 bot 都能过。这一条是唯一一条
/// 说得出 bot 在下棋的。
///
/// 每张地图打**两局**，bot 和基线互换先手 —— 先手优势（先开一炮）和
/// "搜索比固定角度强"是两件事，不换边的话它们混在同一个数里。
///
/// ## 阈值是量出来的
///
/// `measure_search_cost`（release，2026-11-07）：8 局里 bot 打出 3,200,
/// 挨了 144，8 局全胜。3,200 = 8 × 400 = 每局把对方四只虫子全清掉。
/// 参照的下界是基线自己对自己那一局：12,000 tick、97 个回合**都没打完**，
/// 两边各挨 187 / 130。
///
/// 判据取 **6 胜** 和 **4 倍伤害**（实测 8 胜、22 倍）。留这么大的余量是
/// 因为这一条要抓的是"搜索坏了"，不是"搜索比上周少打了 3 点伤害" ——
/// 一条贴着实测写的阈值会在每一次无害的改动上红，而那种红没有信息。
#[test]
fn the_bot_beats_a_fixed_angle_baseline() {
    let cfg = small(grid());
    let sp = spec(0x5EED_0001);
    let mut bot_dealt = 0i64;
    let mut base_dealt = 0i64;
    let mut bot_wins = 0;

    for (i, &map) in MAPS.iter().enumerate() {
        // 先手那一局：bot 坐 0。后手那一局：bot 坐 1。
        for bot_seat in 0..2usize {
            let mut seats = [Seat::Baseline, Seat::Baseline];
            seats[bot_seat] = Seat::Bot(cfg);
            let o = driver::play(&sp, map, &seats, MAX_TICKS);
            // "我打出的" = 对手挨的。
            bot_dealt += i64::from(o.damage_taken[1 - bot_seat]);
            base_dealt += i64::from(o.damage_taken[bot_seat]);
            if o.winner == bot_seat as i32 {
                bot_wins += 1;
            }
            assert!(
                o.turns >= 2,
                "map {i} seat {bot_seat}: only {} turns",
                o.turns
            );
        }
    }

    let matches = MAPS.len() * 2;
    assert!(
        bot_wins >= 6,
        "the search won only {bot_wins} of {matches} matches against a fixed angle"
    );
    assert!(
        bot_dealt > base_dealt * 4,
        "the search is not beating a fixed angle: bot dealt {bot_dealt}, \
         baseline dealt {base_dealt} over {matches} matches"
    );
}

// ── 不是闸：那几个数的来源 ──────────────────────────────────────

/// 「要量的数」的来源。**不是闸** —— 没量过的数不写进判据，而量出来的数
/// 也不该变成一条会在别人的机器上红的断言。
///
/// ```bash
/// cargo test --release -p bot -- --ignored --nocapture measure_search_cost
/// ```
#[test]
#[ignore]
fn measure_search_cost() {
    use std::time::Instant;

    for cfg in [small(grid()), BotConfig::default()] {
        let (mut st, mut sc, mut ev, mut undo) = at_tick(7, Prefill::Zero);
        let mut out = Vec::new();
        let t0 = Instant::now();
        let rep = {
            let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
            decide(&mut arena, &cfg, &mut out)
        };
        let dt = t0.elapsed();
        println!(
            "decide   grid={:4}  nodes={:4}  unknown={}  tiles_peak={:3}  best={:?}  {:?}",
            rep.candidates, rep.nodes, rep.unknown, rep.tiles_peak, rep.best, dt
        );
    }

    let sp = spec(0x5EED_0001);
    let cfg = small(grid());
    let mut bot_dealt = 0i64;
    let mut base_dealt = 0i64;
    for &map in MAPS.iter() {
        for bot_seat in 0..2usize {
            let mut seats = [Seat::Baseline, Seat::Baseline];
            seats[bot_seat] = Seat::Bot(cfg);
            let t0 = Instant::now();
            let o = driver::play(&sp, map, &seats, MAX_TICKS);
            bot_dealt += i64::from(o.damage_taken[1 - bot_seat]);
            base_dealt += i64::from(o.damage_taken[bot_seat]);
            println!(
                "match    map={map:#x} bot_seat={bot_seat}  ticks={:5} turns={:3} winner={:2}  \
                 dmg={:?}  nodes={:6}  tiles_peak={:3}  {:?}",
                o.ticks,
                o.turns,
                o.winner,
                o.damage_taken,
                o.nodes,
                o.tiles_peak,
                t0.elapsed()
            );
        }
    }
    println!("total    bot dealt {bot_dealt}, baseline dealt {base_dealt}");

    // 基线自己对自己打一局，给上面那个数一个参照的下界。
    let o = driver::play(&sp, MAPS[0], &[Seat::Baseline, Seat::Baseline], MAX_TICKS);
    println!(
        "baseline both seats: ticks={} turns={} dmg={:?}",
        o.ticks, o.turns, o.damage_taken
    );

    let mut out = Vec::new();
    let (st, ..) = at_tick(7, Prefill::Zero);
    baseline_intents(&st, 0, &mut out);
    println!("baseline intents at tick 7: {out:?}");
}
