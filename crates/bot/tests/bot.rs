//! bot v0 的闸。
//!
//! ## 这张表里没有一条断言"bot 该走哪一步"
//!
//! 刻意的。bot 在确定性边界**之外**（ARCHITECTURE §8.5 原则二），断言
//! 具体着法就等于偷偷把它搬回边界里 —— 而那条断言会在第一次换 CPU、
//! 改搜索顺序、或者开线程的那天炸，红起来指的不是 bug。
//!
//! 所以每一条只断言**结构性质**：字节有没有被改回去、吐出的 Intent
//! 放不放得回原样、轮不到的时候闭不闭嘴。关于强弱的那一条
//! （`the_bot_beats_a_fixed_angle_baseline`）比的也是"比基线强"，
//! 不是"打出 137 点伤害"。
//!
//! 手搭场景的那几条（"墙后"、"只动一次"、"水边"、"不自伤"）离这条线最近，
//! 所以它们断言的是**结果**，不是着法：这一回合打得到墙后的敌人、一个回合
//! 最多动一次、回合结束时离水更远、自己没掉血。换一步走法它们照样绿，
//! 而且每一条都另有一半防"什么都没验"：要么先把被验的能力关掉、确认同一个
//! 局面里那件事不发生，要么先数出它真的发生过。
//!
//! 位置价值**默认关着**（量出来开着不赚，见 `README.md`「位置价值」），所以
//! "水边"和"不自伤"两条用的是把它打开的配置（[`valuing_position`]）——
//! 它们验的是"开着的时候做对了什么"，不是默认配置。
//!
//! ## 预算一律按节点数
//!
//! 不按墙上时间。arm64 那一列整套 `cargo test` 都跑在
//! `qemu-aarch64-static` 里，慢一个数量级 —— 一个会在慢机器上少搜几百个
//! 候选的闸，红了也不知道是谁的错。

use bot::driver::{self, Seat};
use bot::{
    baseline_intents, decide, is_rope, mid_prelude, Arena, BotConfig, BotMemory, Budget, Order,
};
use bytemuck::zeroed_box;
use sim::golden::{self, Prefill, PREFILLS};
use sim::state::SimSpec;
use sim::terrain::{Terrain, TH, TW};
use sim::undo::UndoLog;
use sim::weapon::{Weapon, WeaponTable};
use sim::{EventSink, Fx, InputFrame, Scratch, State};

/// 闸里用的小网格：每件可选武器 × 9 个角度 × 3 档力度（[`grid`] 个候选）。
///
/// 比默认网格（1120）小一个数量级，而且 `small(grid())` **盖得住站着打的那
/// 一层** —— 一个被截断在半张网格上的搜索只搜到左半边的角度，那样的 bot 打不过
/// 基线，而那会让最后一条闸红得毫无信息。盖住整个搜索（含前奏那一层）要
/// `small(u32::MAX)`。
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
        // 应着显式关掉：默认配置开着它（2026-12-18 起），而它是搜索里贵的那一层
        // （[`bot::search_size`]），闸的预算盖不住；要它的那几条闸显式打开（[`answering`]）。
        reply: false,
        // 和默认配置同一个值：位置价值默认关着（量过，见 `README.md`「位置价值」）。
        // 要开着的那两条闸用 [`valuing_position`]。
        ..BotConfig::default()
    }
}

/// "水边"和"不自伤"两条闸用的配置：[`small`] 的网格，**位置价值开着**（λ = 1/8）。
///
/// 默认配置里这一项是关着的 —— 量出来开着不赚（`POSITION_WEIGHT` 上面的注释）。
/// 这两条闸验的不是默认配置，是"开着的时候它做对了什么"：站在水边会走开、
/// 不为位置那一项擦伤自己。用 [`small`] 的话它们两条都空过：一个不看位置的
/// bot 本来就不动、也不自伤。
fn valuing_position(budget: u32) -> BotConfig {
    let mut cfg = small(budget);
    cfg.position_weight = 2;
    cfg
}

/// 默认预算盖得住默认搜索。搜索是数出来的（武器表一变它就变），预算是写死的 ——
/// 这条就是那两者之间的绳子。加了第 5、6 把武器之后它们之间断过一次：网格
/// 1584、预算 792，后几把武器没被搜，而什么都没红。
///
/// 数的是**推演次数**：站着打的那一遍整张网格，加上每个前奏各一遍粗网格，再加上
/// （默认配置开着应着，2026-12-18 起）应着那一遍的上限。
#[test]
fn the_default_budget_covers_the_default_search() {
    let mut st = bytemuck::zeroed_box::<State>();
    st.load_default_content();
    let cfg = BotConfig::default();
    assert!(cfg.preludes, "the default config never moves before firing");
    assert!(
        cfg.reply,
        "the default config never weighs the opponent's answer"
    );
    let n = bot::search_size(&st, &cfg);
    assert_eq!(
        cfg.budget,
        Budget::Nodes(n),
        "默认搜索是 {n} 次推演，预算不等于它"
    );
}

/// 开前奏的代价有上限：一次决策的推演次数不超过"站着打"那张网格的 2 倍。
///
/// 前奏那一层要是也跑整张网格（上一版就是这么做的），默认配置下一次决策是
/// 1120 × 9 = 10,080 次推演 —— `bot-seat` 想一次要比一个回合还长。粗网格
/// 是这个代价的来源，所以它得有一条闸盯着。
#[test]
fn preludes_cost_at_most_twice_the_plain_search() {
    let mut st = bytemuck::zeroed_box::<State>();
    st.load_default_content();
    // 只量前奏那一层：应着（默认配置开着）有自己的上限闸
    // （`the_reply_pass_is_bounded_and_fits_its_own_search_size`）。
    let on = BotConfig {
        reply: false,
        ..BotConfig::default()
    };
    let off = BotConfig {
        preludes: false,
        ..on
    };
    let (moved, still) = (bot::search_size(&st, &on), bot::search_size(&st, &off));
    assert!(
        moved <= 2 * still,
        "a decision with preludes is {moved} rollouts, the plain search is {still}"
    );
    assert!(
        moved > still,
        "the prelude layer adds nothing to the search -- it is not being searched"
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
///
/// 取样的 tick 里 `7` 是**正在走路**的那一个（golden 的回合 1 在走）：
/// 那时 `decide` 一帧都不发，于是下面这个比较对它来说恒等得很轻松 ——
/// 所以另外几个 tick 必须是"轮得到、而且站着"的，那些才是真的在搜索。
///
/// 预算是 `grid()` 的两倍：站着打的那一遍（124）之后还推演得到前奏那一层
/// 的前两步。刚好 `grid()` 的话这一层一次都跑不到，而它推演的 tick 数是
/// 别的候选的两倍 —— 退不干净的话最先露馅的就是它。
#[test]
fn decide_leaves_state_byte_identical() {
    let cfg = small(grid() * 2);
    let mut checked = 0;
    for p in PREFILLS {
        for tick in [0u32, 7, 23, 120, 301, 455, 620, 880] {
            for hostile in [0u8, 0xFF] {
                let (mut st, mut sc, mut ev, mut undo) = at_tick(tick, p);
                bytemuck::bytes_of_mut(&mut *undo).fill(hostile);

                let before = bytemuck::bytes_of(&*st).to_vec();
                let mut out = Vec::new();
                {
                    let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
                    decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out);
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
    assert_eq!(checked, PREFILLS.len() * 8 * 2);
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
    // 这里的预算要盖住**整个搜索**（网格 × 前奏），否则下面那句"预算没有截断"是假的。
    // tick 取 23：golden 的回合 1 在 tick 1–20 里走路，那期间 `decide` 不搜。
    let (mut st3, mut sc3, mut ev3, mut undo3) = at_tick(23, Prefill::Zero);
    let mut out = Vec::new();
    let rep = {
        let mut arena = Arena::new(&mut st3, &mut sc3, &mut ev3, &mut undo3, 0);
        decide(
            &mut arena,
            &small(u32::MAX),
            &mut BotMemory::default(),
            &mut out,
        )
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
        let (mut st, mut sc, mut ev, mut undo) = at_tick(23, Prefill::Zero);
        let seat = sim::worm::team_of(st.turn.worm as usize);
        assert!(st.turn.accepts_from(seat));
        assert!(
            !mid_prelude(&st),
            "tick 23 was supposed to be standing still"
        );

        let mut out = Vec::new();
        let rep = {
            let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, seat);
            decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out)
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

/// 手抖（`BotConfig::noise`，§8.4「别让 bot 太准」）是**局面的函数**，不是时钟的函数：
/// 同一个局面、同一个配置，两次 `decide` 抖出同一炮；抖的种子取自 `State::rng` 的
/// 副本，所以 `State` 的字节和 `noise == 0` 时一样一个都不动（推进了那个 rng 就改哈希）。
/// 手抖只动角度和力度 —— 武器和前奏是搜出来的，不抖。
///
/// 联机的 bot 从 `bot-seat --noise N` 拿这个数（`roomd -bot-noise`）；默认 0，
/// 所以这条闸守的是"旋钮真的接在出炮那一步上"，不是强弱。
#[test]
fn aim_noise_is_reproducible_and_only_moves_the_shot() {
    fn shot(
        st: &mut State,
        sc: &mut Scratch,
        ev: &mut EventSink,
        undo: &mut UndoLog,
        seat: u8,
        cfg: &BotConfig,
    ) -> (bot::Report, Vec<InputFrame>) {
        let mut out = Vec::new();
        let rep = {
            let mut arena = Arena::new(st, sc, ev, undo, seat);
            decide(&mut arena, cfg, &mut BotMemory::default(), &mut out)
        };
        (rep, out)
    }
    let plain = small(grid() * 2);
    let mut shaky = plain;
    shaky.noise = 8;
    // 取样：golden 那一局里头四个"轮得到、而且站着"的 tick（tick 7 在走路，120 还没轮到）。
    let mut standing = Vec::new();
    for tick in 0..golden::M0_TICKS {
        let (st, _, _, _) = at_tick(tick, Prefill::Zero);
        if st
            .turn
            .accepts_from(sim::worm::team_of(st.turn.worm as usize))
            && !mid_prelude(&st)
        {
            standing.push(tick);
            if standing.len() == 4 {
                break;
            }
        }
    }
    assert_eq!(
        standing.len(),
        4,
        "golden has fewer than four standing shots"
    );
    let mut moved = 0;
    for tick in standing {
        let (mut st, mut sc, mut ev, mut undo) = at_tick(tick, Prefill::Zero);
        let seat = sim::worm::team_of(st.turn.worm as usize);
        assert!(
            st.turn.accepts_from(seat) && !mid_prelude(&st),
            "tick {tick} is not a standing shot"
        );
        let before = bytemuck::bytes_of(&*st).to_vec();
        let (a, _) = shot(&mut st, &mut sc, &mut ev, &mut undo, seat, &shaky);
        let (b, _) = shot(&mut st, &mut sc, &mut ev, &mut undo, seat, &shaky);
        let (p, _) = shot(&mut st, &mut sc, &mut ev, &mut undo, seat, &plain);
        assert_eq!(
            a.chosen, b.chosen,
            "tick {tick}: the same position shook twice differently"
        );
        assert_eq!(
            bytemuck::bytes_of(&*st),
            before,
            "tick {tick}: the noise moved State (its rng?)"
        );
        let (ac, pc) = (
            a.chosen.expect("shaky bot chose nothing"),
            p.chosen.expect("plain bot chose nothing"),
        );
        assert_eq!(
            (ac.weapon, ac.prelude),
            (pc.weapon, pc.prelude),
            "tick {tick}: the noise changed the move, not just the aim"
        );
        // `Report::shaken` 是 bot-seat 那行 `shaken N of M` 的来源：它说的必须是"这一炮真的被挪过"。
        let moved_now = (ac.angle, ac.power) != (pc.angle, pc.power);
        assert_eq!(
            a.shaken, moved_now,
            "tick {tick}: shaken disagrees with the aim"
        );
        assert_eq!(
            b.shaken, moved_now,
            "tick {tick}: shaken is not a function of the position"
        );
        assert!(!p.shaken, "tick {tick}: noise 0 reported a shake");
        if moved_now {
            moved += 1;
        }
    }
    assert!(moved > 0, "noise 8 never moved a shot");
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
///
/// "该说话"的判据是**轮得到、而且虫子站着**：当前虫子还在飞 / 在掉 / 按着
/// 方向键的时候（[`mid_prelude`]）`decide` 刻意不说话 —— 开火要等它站稳。
///
/// 取样从 tick 7 开始（之后每 37 个 tick 一个）：那一刻 golden 的虫子正在走路
/// （tick 1–20），于是"轮得到、但在动、所以不说话"这一半**真的被走到过**。
#[test]
fn decide_never_speaks_for_another_seat() {
    let cfg = small(6);
    let mut spoke = 0;
    let mut stayed_quiet = 0;
    let mut busy = 0;
    let mut t = 7;
    while t < golden::M0_TICKS {
        for seat in 0..4u8 {
            let (mut st, mut sc, mut ev, mut undo) = at_tick(t, Prefill::Zero);
            let accepts = st.turn.accepts_from(seat);
            let moving = mid_prelude(&st);
            let mut out = Vec::new();
            {
                let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, seat);
                decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out);
            }
            assert!(
                out.iter().all(|f| f.slot == seat),
                "decide(seat {seat}) emitted a frame for another seat at tick {t}"
            );
            if accepts && !moving {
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
            if accepts && moving {
                busy += 1;
            }
        }
        t += 37;
    }
    // 两半都必须真的发生过 —— 只走到一半的闸是半条闸。
    assert!(spoke > 0 && stayed_quiet > 0, "{spoke} / {stayed_quiet}");
    // "轮得到但在动，所以不说话"那一半也要真的走到过，否则上面那条判据里
    // 的 `!moving` 是一句没被执行过的话。
    assert!(busy > 0, "no sampled tick found the golden worm mid-move");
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

// ── ⑦ 先动一步 ─────────────────────────────────────────────────

/// 把地形的 `[x0, x1] × [y0, y1]`（四条边都闭）填成实心。
fn fill_rect(t: &mut Terrain, x0: i32, x1: i32, y0: i32, y1: i32) {
    for y in y0..=y1 {
        for x in x0..=x1 {
            t.cells[(y * TW as i32 + x) as usize] = 255;
        }
    }
}

/// 把地形的 `[x0, x1] × [y0, y1]`（四条边都闭）挖空。
fn clear_rect(t: &mut Terrain, x0: i32, x1: i32, y0: i32, y1: i32) {
    for y in y0..=y1 {
        for x in x0..=x1 {
            t.cells[(y * TW as i32 + x) as usize] = 0;
        }
    }
}

/// "墙后"场景里，坑左边那条上去的路。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
enum WayUp {
    /// 一整块 30 行高的台阶：后空翻（往后约 23 像素、顶点约 41 像素）上得去。
    Ledge,
    /// 一段楼梯，每往左 1 像素高 4 行，10 像素走完 40 行，顶上是一个平台。
    ///
    /// 后空翻往后飞的时候撞在楼梯的侧面上，只落到半截 —— 从半截看不见墙后
    /// （见 [`a_walk_prelude_is_released_on_its_later_tick`]）。**走**才到得了顶。
    Stairs,
}

/// 手搭的"墙后"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///        ┌──────┐
///        │ 台阶 │                顶在 y = 370、高 30 行：后空翻（顶点约 41 像素）上得去
///        └──────┘      ┌─────────────────────┐
///   A →                │  墙：顶在 y = 371    │                        ← 敌人 B
/// ═════════════════════│                     │═══════════════════════════════
/// ```
///
/// A 站在坑底。右手边的墙贴着它（`x ≥ 304`）、高 30 行：炮口最多探到身体上方
/// 14 行、旁边 10 像素，于是打得出去的几发要么在墙里炸（伤到自己），要么陡得
/// 越过墙顶却飞不到敌人那么远（B 故意站得远）。往右跳、往右走都被墙挡住。
/// **唯一的出路是往左上去** —— 那里比墙顶高，从那里往右视线是开的。
/// 上去的那条路有两种（[`WayUp`]）：跳上去的，和只能走上去的。
///
/// 武器表取 `m2_default`，但**摘掉空袭和传送**：这两把不看视线，留着的话敌人
/// 从坑底也打得着，这个场景就什么都没验。
fn wall_scene(way_up: WayUp) -> Box<State> {
    wall_scene_at(way_up, 300)
}

/// [`wall_scene`]，但槽 0 的虫子摆在第 `x` 列（从顶上落到第一块实地）。
/// `300` 是坑底；`265` 是台阶顶上（[`WayUp::Ledge`]）—— 后空翻上去之后的那个位置。
fn wall_scene_at(way_up: WayUp, x: i32) -> Box<State> {
    built_scene(way_up, x, 620, None)
}

/// "掩体"场景：和 [`wall_scene`] 同一个坑、同一堵墙、同一个台阶，但敌人站在
/// **和台阶一样高的平台**上（`x ≥ 420`，顶在 y = 370）。
///
/// ```text
///        ┌──────┐                                  ← 敌人 B（平台上）
///        │ 台阶 │      ┌────────┐      ┌───────────┴─────────────
///        └──────┘      │  墙     │      │
/// ═════════════════════│         │══════╧═════════════════════════════
/// ```
///
/// 平台和台阶一样高，中间那堵墙的顶（y = 371）比两者都低一行：敌人从平台上打出来、
/// 差不多平飞的炮越过墙顶，打得到台阶顶上的虫子。坑底还是打不出去（墙比坑底高
/// 30 行）。于是"上了台阶"在两边账上的意思是：我打得到它，它也打得到我。
fn cover_scene(enemy_x: i32) -> Box<State> {
    cover_scene_at(enemy_x, 300)
}

/// [`cover_scene`]，但槽 0 的虫子摆在第 `x` 列（`300` 是坑底，`277` 是后空翻之后
/// 落在台阶上的位置附近）。
fn cover_scene_at(enemy_x: i32, x: i32) -> Box<State> {
    built_scene(WayUp::Ledge, x, enemy_x, Some(420))
}

/// 手搭场景的共同部分：平地、墙、上去的路；槽 0 摆在第 `x` 列，槽 1 摆在第 `enemy_x` 列。
/// `plateau` 是 `Some(x0)` 时，再在 `x ≥ x0` 上盖一块顶在 y = 370 的平台（[`cover_scene`]）。
fn built_scene(way_up: WayUp, x: i32, enemy_x: i32, plateau: Option<i32>) -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let (w, h) = (TW as i32 - 1, TH as i32 - 1);
    fill_rect(&mut st.terrain, 0, w, 401, h); // 平地
    fill_rect(&mut st.terrain, 304, 380, 371, 400); // 墙
    if let Some(x0) = plateau {
        fill_rect(&mut st.terrain, x0, w, 370, 400);
    }
    match way_up {
        WayUp::Ledge => fill_rect(&mut st.terrain, 240, 289, 370, 400),
        WayUp::Stairs => {
            // 平台：`x ∈ [200, 269]`，顶在 y = 361，比墙顶高 10 行。
            fill_rect(&mut st.terrain, 200, 269, 361, 400);
            // 楼梯：`x = 279` 高 4 行，往左每 1 像素再高 4 行，到 `x = 270` 接上平台
            // （4 行正好是走路上得去的最高一步，`sim::worm::MAX_STEP`）。
            for x in 270..=279 {
                let top = 397 - 4 * (279 - x);
                fill_rect(&mut st.terrain, x, x, top, 400);
            }
        }
    }
    st.load_default_content();
    st.weapons = WeaponTable::m2_default();
    st.weapons.slots[5] = Weapon::DUD;
    st.weapons.slots[6] = Weapon::DUD;
    assert!(st.worms[0].place(&st.terrain, &st.rules, x, 100));
    st.worms[0].facing = 1;
    assert!(st.worms[1].place(&st.terrain, &st.rules, enemy_x, 100));
    st.worms[1].facing = -1;

    // 开局那一步：从 `init` 留下的 `Settling` 落进换手，轮到槽 0 ——
    // 和真开局是同一条路，不是一个特例。
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    sim::sim_step(&mut st, &mut sc, &[], &mut ev);
    assert_eq!(st.turn.index, 1);
    assert!(st.turn.accepts_from(0) && !mid_prelude(&st));
    st
}

/// 手搭的场景（"墙后"、"水边"）只打这么久：第一个回合最晚在第 301 个 tick
/// 超时，再加 100 个 tick 的收尾。再往后是对面的事，和这几条闸无关。
const WALL_TICKS: u32 = 400;

/// 先动一步那几条闸用的配置：**站着打的那一层比前奏那一层细**（角度 32 步、
/// 力度 6 档，而粗网格还是 9 个角度 × 3 档）。
///
/// 和默认配置是同一个形状：粗网格只给前奏排序，整张网格管站着打的那一遍。
/// 两张网格一样细的话（[`small`] 自己就是），"粗网格看不看得出那个位置好"
/// 这件事从来没有被验过 —— 而默认配置每天问的都是它。
fn seeking() -> BotConfig {
    let mut cfg = small(u32::MAX);
    cfg.angle_step = 32;
    cfg.power_levels = 6;
    cfg
}

/// 打一局"墙后"场景：席位 0 是 bot（前奏开或关），席位 1 是基线。
fn wall_game(preludes: bool, way_up: WayUp) -> (Box<State>, driver::Outcome) {
    let mut cfg = seeking();
    cfg.preludes = preludes;
    let start = wall_scene(way_up);
    let o = driver::play_from(
        wall_scene(way_up),
        &[Seat::Bot(cfg), Seat::Baseline],
        WALL_TICKS,
    );
    (start, o)
}

/// 把一局的日志从 `start` 开头放一遍，返回终局哈希（[`driver::replayed_hash`]）。
///
/// 手搭的场景没有地图种子，走不了 [`sim::replay::replay`] 那条带着头部三道
/// 校验的路；`bot-match` 抬高水面的那些局同理。
fn replayed_hash(start: &State, o: &driver::Outcome) -> u64 {
    driver::replayed_hash(start, o)
}

/// 把一局的日志放一遍，数第 `turn` 个回合里 `team` 挨了多少伤害。
///
/// `Outcome::damage_taken` 是整局的合计，而"墙后"那条闸只该看 bot 的那一个
/// 回合 —— 对面在**它自己的**回合里被自己那一炮溅到，不是 bot 的功劳。
fn damage_in_turn(start: &State, o: &driver::Outcome, turn: u32, team: u8) -> i32 {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    let mut sum = 0;
    while st.tick < o.ticks {
        let mine = st.turn.index == turn;
        let next = st.tick + 1;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, next);
        if mine {
            for e in ev.as_slice() {
                let slot = e.slot as usize;
                if e.kind == sim::EventKind::WormDamaged as u8
                    && slot < sim::worm::MAX_WORMS
                    && sim::worm::team_of(slot) == team
                {
                    sum += e.param;
                }
            }
        }
    }
    sum
}

/// **墙后的敌人**：站着打不到，先动一步才打得到。
///
/// 判据分两半，缺一半这条闸就什么都没验：
///
/// 1. **前提**：关掉前奏（`preludes: false`），敌人一点血都不掉 —— 也就是说这个
///    场景真的只有"先动"才解得开。前提不成立的话（比如有人把敌人挪近了，
///    或者哪件新武器能越过那堵墙），下面那一半会在 bot 根本没动的情况下变绿。
/// 2. 开着前奏：第一个回合里 bot **恰好动了一次**（数的是喂进 sim 的那份日志），
///    而且**就在那一个回合里**敌人掉了血。
///
/// 它不断言动的是哪一步 —— 那是 bot 的选择（见本文件头注释）。
#[test]
fn a_prelude_reaches_the_enemy_behind_the_wall() {
    let (start, still) = wall_game(false, WayUp::Ledge);
    assert_eq!(still.preludes, 0);
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy can be hit without moving, \
         so this gate would prove nothing"
    );

    let (start, moved) = wall_game(true, WayUp::Ledge);
    let per_turn = driver::preludes_per_turn(&start, &moved);
    assert_eq!(
        per_turn.get(1),
        Some(&1),
        "the bot did not move exactly once before firing (per turn: {per_turn:?})"
    );
    assert!(
        damage_in_turn(&start, &moved, 1, 1) > 0,
        "the bot moved, but the enemy took no damage in that turn"
    );
    assert_eq!(
        replayed_hash(&start, &moved),
        moved.hash,
        "the log of a game with a jump prelude does not replay to the same state"
    );
}

/// **走上去才打得到**：同一个"墙后"的局面，但左边是一段楼梯（[`WayUp::Stairs`]）。
///
/// 后空翻往后飞的时候撞在楼梯侧面，只落到半截，从半截看不见墙后；走到顶要
/// 30 tick。于是这里解得开的前奏只有**走**，而走和跳不一样 —— 它是两帧：
/// 按下方向键，和 30 tick 之后的松开。这一条盯的就是走路特有的那一半。
///
/// 判据：
///
/// 1. 前提同"墙后"：关掉前奏，敌人不掉血。
/// 2. 开着前奏：bot 按下一次方向键（`Move`，`x != 0`），在**更晚的一个 tick**
///    松开（`Move`，`x == 0`），中间没有别的帧，然后才开火，而且敌人掉了血。
///    松开那一帧丢了，虫子一直走过头、掉下平台，这一炮永远打不出去；来早了，
///    它走不到顶。两种结果都是这一条红。
/// 3. 这一局的日志从开局放一遍，哈希和 live 跑出来的相同 —— 一帧"将来才生效"
///    的意图，在录像里也是等到它的 tick 才喂。
#[test]
fn a_walk_prelude_is_released_on_its_later_tick() {
    let (start, still) = wall_game(false, WayUp::Stairs);
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy can be hit without moving, \
         so this gate would prove nothing"
    );

    let (start, moved) = wall_game(true, WayUp::Stairs);
    let per_turn = driver::preludes_per_turn(&start, &moved);
    assert_eq!(
        per_turn.get(1),
        Some(&1),
        "the bot did not move exactly once before firing (per turn: {per_turn:?})"
    );

    // bot（槽 0）这一局吐出来的帧。`decide` 按发出来的顺序给，驱动照 tick 喂，
    // 所以这里既是"按下 → 松开 → 开火"的顺序，也是它们的 tick 的顺序。
    let is_move =
        |f: &InputFrame, held: bool| f.kind == sim::IntentKind::Move as u8 && (f.x != 0) == held;
    let mine: Vec<InputFrame> = moved.log.iter().copied().filter(|f| f.slot == 0).collect();
    let press = mine
        .iter()
        .position(|f| is_move(f, true))
        .expect("the bot never pressed a direction key");
    let release = mine
        .iter()
        .enumerate()
        .find(|(i, f)| *i > press && is_move(f, false))
        .map(|(i, _)| i)
        .expect("the direction key was pressed and never released");
    assert!(
        mine[release].tick > mine[press].tick,
        "the release was stamped in the same tick as the press: {:?}",
        &mine[..=release]
    );
    assert_eq!(
        release,
        press + 1,
        "something was sent between pressing and releasing: {:?}",
        &mine[press..=release]
    );
    let fire = mine
        .iter()
        .position(|f| f.kind == sim::IntentKind::Fire as u8)
        .expect("the bot never fired");
    assert!(
        mine[fire].tick > mine[release].tick,
        "the shot was stamped before the key was released: {:?}",
        &mine[press..=fire]
    );
    assert!(
        damage_in_turn(&start, &moved, 1, 1) > 0,
        "the bot walked, but the enemy took no damage in that turn"
    );
    assert_eq!(
        replayed_hash(&start, &moved),
        moved.hash,
        "the log of a game with a walk prelude does not replay to the same state"
    );
}

/// **只动一次**：一个回合里 bot 最多动一步，动完那一步接下来必须是开火。
///
/// 上半句数整局的日志（生成地图、两边都是 bot）：每个回合的前奏帧 ≤ 1。
/// 下半句盯着一个**动是有好处**的局面（墙后那个场景）：第一步落地之后再调一次
/// [`decide`]，它不许再动 —— 没有 `BotMemory` 里那句"这个回合已经动过了"，
/// 落稳之后重新想一次会再想"再跳一下更好"，于是一直跳到回合超时，一炮不打。
///
/// 分数里现在只有伤害，所以 bot 动是为了一个打得更好的炮位。地图 0 上它真的会
/// 动（下面那句非空性钉着这件事，地图换了形状那天它会红，而不是悄悄变成
/// 一条什么都没数的闸）。
#[test]
fn a_turn_moves_at_most_once() {
    // 预算：站着打的一遍，加上前奏那一层的第一步半（往前跳，和后空翻的开头）。
    // 这一条只问"动过没有、动了几次"，整层搜完要多花一秒钟，而答案一样。
    let cfg = small(grid() * 2);
    let sp = spec(0x5EED_0001);
    let open = || {
        let mut st = zeroed_box::<State>();
        sim::replay::open(&mut st, &sp, MAPS[0]);
        st
    };
    let seats = [Seat::Bot(cfg), Seat::Bot(cfg)];
    let o = driver::play_from(open(), &seats, MAX_TICKS);
    assert!(o.turns >= 2, "only {} turns happened", o.turns);
    // 非空性：这一局里 bot 真的先动过。一步都没动过的话，下面那个计数数的是
    // 一列 0，而"没有哪个回合动过两次"说得不出任何东西。
    assert!(
        o.preludes > 0,
        "the bot never moved before firing, so this gate counted nothing"
    );
    let per_turn = driver::preludes_per_turn(&open(), &o);
    let twice = per_turn.iter().filter(|&&n| n > 1).count();
    assert_eq!(twice, 0, "{twice} turns moved more than once: {per_turn:?}");

    // 下半句：墙后那个场景里，动过一步之后的那次决策。这一半用 [`small`] 那张
    // 网格就够 —— 它问的是"还动不动"，不是"粗网格排不排得出先后"（那是上面
    // 两条闸的事），而整条闸是这套测试里最贵的一条。
    let (mut st, mut sc, mut ev, mut undo) =
        (wall_scene(WayUp::Ledge), bufs().1, bufs().2, bufs().3);
    let (mut mem, mut out) = (BotMemory::default(), Vec::new());
    let first = {
        let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
        decide(&mut arena, &cfg, &mut mem, &mut out)
    };
    assert!(first.prelude, "the bot did not move in the wall scene");

    // 把这一步真的走出来。帧的 tick 是相对偏移：照驱动的规矩，只喂"此刻"的。
    let base = st.tick;
    let mut guard = 0;
    while (st.tick == base || mid_prelude(&st)) && st.turn.accepts_from(0) {
        let n = out.iter().take_while(|f| f.tick + base <= st.tick).count();
        ev.clear();
        sim::sim_step(&mut st, &mut sc, &out[..n], &mut ev);
        out.drain(..n);
        guard += 1;
        assert!(guard < WALL_TICKS, "the prelude never settled");
    }
    assert!(
        st.turn.accepts_from(0) && !mid_prelude(&st),
        "the turn ended before the bot could fire"
    );

    out.clear();
    let second = {
        let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
        decide(&mut arena, &cfg, &mut mem, &mut out)
    };
    assert!(
        !second.prelude,
        "the bot tried to move a second time in the same turn (chose {:?})",
        second.chosen
    );
    assert!(
        out.iter().any(|f| f.kind == sim::IntentKind::Fire as u8),
        "after moving once the bot did not fire: {out:?}"
    );
}

// ── ⑧ 位置价值 ─────────────────────────────────────────────────

/// "水边"场景里的水面（默认规则表的 `water_y`）。
const WATER_Y: i32 = sim::terrain::ISLAND_WATER_Y;

/// "水边"场景里低地的顶那一行。虫子的脚底在它上面一行，离水面
/// [`LOW_ABOVE_WATER`] 行 —— 一炮直接命中所炸出的坑就比这深，掉进坑里就淹死。
const LOW_TOP: i32 = WATER_Y - 16;
const LOW_ABOVE_WATER: i32 = WATER_Y - (LOW_TOP - 1);

/// 上面那张图的地形和水（低地、楼梯、台地、碉堡），虫子和武器表还没摆。
///
/// "水边"和"台地"两条闸共用它：区别只在 A 站在低地上还是台地上。
fn water_terrain() -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let (w, h) = (TW as i32 - 1, TH as i32 - 1);
    fill_rect(&mut st.terrain, 0, w, LOW_TOP, h); // 低地
    fill_rect(&mut st.terrain, 316, w, 380, h); // 台地
                                                // 楼梯：`x = 240..=315`，每 4 列高 4 行（`sim::worm::MAX_STEP`），从 452 升到 380。
    for k in 0..19 {
        let x0 = 240 + 4 * k;
        fill_rect(&mut st.terrain, x0, x0 + 3, 452 - 4 * k, h);
    }
    // 碉堡：台地里挖出一个洞，敌人站在洞底。
    clear_rect(&mut st.terrain, 600, 660, 420, 444);
    st.water = 1;
    st
}

/// 手搭的"水边"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///                                                    ┌─────────────┐
///                                                    │ 敌人（碉堡） │   ← 四周 ≥ 40 行实心
///                                        ┌───────────┴─────────────┘
///                                   楼梯 │        台地，顶在 y = 380
///   A →                 ▁▂▃▄▅▆▇█████████│
/// ══════════════════════╝               └──────────────────────────────────
/// ~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~  ← 水面 y = 472
/// ```
///
/// A 站在低地上，离水面 17 行。右手边是一段楼梯（每 4 列高 4 行，走路上得去）
/// 通到台地，台地比水面高 92 行。
///
/// 敌人待在一个**封死的碉堡**里：头顶 40 行实心，最深的爆炸（半径 24）挖不穿，
/// 于是任何一炮都伤不到它。这一条是这条闸的前提 —— "没什么值得打的"得是真的，
/// 否则 bot 不动可能只是因为站着就打得好。
///
/// `teleport` 之外武器表和"墙后"场景一样（摘掉空袭）。
fn water_scene(teleport: bool) -> Box<State> {
    let st = water_game(200, 100, teleport);
    assert_eq!(WATER_Y - i32::from(st.worms[0].y), LOW_ABOVE_WATER);
    st
}

/// 在上面那张图上摆好武器表和两只虫子，走到第一个回合开始（轮到槽 0，队 0）。
///
/// A 站在 `x0` 那一列的地表上，血量 `hp`；敌人在碉堡里。`teleport` 同
/// [`water_scene`]。"水边"和"台地"两条闸共用这一段，区别只在 A 站在哪。
fn water_game(x0: i32, hp: u16, teleport: bool) -> Box<State> {
    let mut st = water_terrain();
    st.load_default_content();
    st.weapons = WeaponTable::m2_default();
    st.weapons.slots[5] = Weapon::DUD;
    if !teleport {
        st.weapons.slots[6] = Weapon::DUD;
    }
    // 水面是规则表给的，所以要在装完默认内容之后才问得出。
    assert_eq!(st.water_level(), WATER_Y);
    assert!(st.worms[0].place(&st.terrain, &st.rules, x0, hp));
    st.worms[0].facing = 1;
    // 碉堡里那只：`place` 只会把它放到地表上，所以照 `Worm::place` 的写法自己摆。
    st.worms[1] = sim::worm::Worm {
        x: 630,
        y: 444,
        hp: 100,
        fall_from: 444,
        alive: 1,
        facing: -1,
        ..Default::default()
    };

    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    sim::sim_step(&mut st, &mut sc, &[], &mut ev);
    assert_eq!(st.turn.index, 1);
    assert!(st.turn.accepts_from(0) && !mid_prelude(&st));
    st
}

/// 手搭的"台地"场景：和"水边"同一张图，但 A 站在**台地**上（离水 93 行，位置价值
/// 差不多封顶），血量刚过"一炮打得死"那条线 1 点。
///
/// 敌人照旧在碉堡里，于是一炮都伤不到它：站着开的每一炮**最好的分数是 0**，
/// 自伤只能靠位置那一项赚回来。
fn plateau_scene() -> Box<State> {
    let probe = water_scene(false);
    let one_shot = one_shot_damage(&probe);
    let hp = u16::try_from(one_shot + 1).expect("a weapon damage plus one fits in u16");
    let st = water_game(400, hp, false);
    assert_eq!(i32::from(st.worms[0].hp), one_shot + 1);
    assert_eq!(WATER_Y - i32::from(st.worms[0].y), WATER_Y - 379);
    st
}

/// 武器表里最大的一发伤害 —— 也就是 [`bot::position_value`] 眼里"一炮打得死"的那条线。
fn one_shot_damage(state: &State) -> i32 {
    state
        .weapons
        .slots
        .iter()
        .filter(|w| w.is_valid())
        .map(|w| i32::from(w.damage))
        .max()
        .unwrap_or(0)
}

/// 第 `turn` 个回合交出去（轮到下一只虫子）那一刻，槽 0 的脚底离水面多少行。
///
/// 那之前它就死了的话返回 `None` —— 淹死的虫子"离水 0 行"，但那不是这条闸
/// 要的那种"离水更远"。
fn feet_above_water_at_turn_end(start: &State, o: &driver::Outcome, turn: u32) -> Option<i32> {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    while st.turn.index == turn && st.tick < o.ticks {
        let next = st.tick + 1;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, next);
    }
    (st.worms[0].alive != 0).then(|| st.water_level() - i32::from(st.worms[0].y))
}

/// **水边**：站在水边，而且没有任何一炮伤得到敌人 —— bot 选的着法让它在这个
/// 回合结束时离水更远（走开，或者传送）。
///
/// 判据分两半，缺一半这条闸就什么都没验：
///
/// 1. **前提**：分数里只有伤害时（`position_weight: 0`），敌人一点血都不掉，
///    而且 bot 原地开火 —— 也就是说这个局面对"只看伤害的 bot"到处都一样，
///    它没有任何理由动。
/// 2. 伤害同分时比较位置价值：回合结束时 bot 的虫子比开局离水更远。带传送的武器表
///    和不带的各打一局 —— 传送没有伤害，靠位置优势排在其他零伤害候选前面；
///    不带传送的话它只能先动一步再开火。
///
/// 它不断言动的是哪一步，也不要求"更远"是多少（见本文件头注释）。
#[test]
fn a_worm_by_the_water_moves_away_when_nothing_is_worth_shooting() {
    let start = water_scene(false);
    let mut blind = small(u32::MAX);
    blind.preludes = false;
    blind.position_weight = 0;
    let still = driver::play_from(
        water_scene(false),
        &[Seat::Bot(blind), Seat::Baseline],
        WALL_TICKS,
    );
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy in the bunker can be hurt, \
         so this gate would prove nothing"
    );
    assert_eq!(
        feet_above_water_at_turn_end(&start, &still, 1),
        Some(LOW_ABOVE_WATER),
        "precondition broken: a bot that only scores damage left the water's edge"
    );

    for teleport in [true, false] {
        let start = water_scene(teleport);
        let o = driver::play_from(
            water_scene(teleport),
            &[Seat::Bot(valuing_position(u32::MAX)), Seat::Baseline],
            WALL_TICKS,
        );
        assert_eq!(
            damage_in_turn(&start, &o, 1, 1),
            0,
            "teleport {teleport}: the bot found a way to hurt the enemy"
        );
        if !teleport {
            // 传不了，那它只能先动一步（动完之后有没有炮值得开是另一回事）。
            assert_eq!(
                driver::preludes_per_turn(&start, &o).get(1),
                Some(&1),
                "without teleport the bot did not move exactly once before ending the turn"
            );
        }
        let above = feet_above_water_at_turn_end(&start, &o, 1);
        assert!(
            above.is_some_and(|a| a > LOW_ABOVE_WATER),
            "teleport {teleport}: the bot stayed by the water ({above:?} rows above it, \
             started at {LOW_ABOVE_WATER})"
        );
        assert_eq!(
            replayed_hash(&start, &o),
            o.hash,
            "teleport {teleport}: the log of this turn does not replay to the same state"
        );
    }
}

/// **不为位置价值自伤**：血量刚过"一炮打得死"那条线的虫子，在一炮都伤不到敌人的
/// 时候不擦伤自己。
///
/// 血少的虫子位置权重更大（[`bot::position_value`]）。旧版把位置和伤害相加时，
/// 一发擦伤自己的炮曾经靠把虫子压过那条血量线来抬高位置得分。现在伤害优先，
/// 位置权重取推演**之前**的血。
///
/// 前提是只看伤害的 bot 在同一个局面里一点血都不掉 —— 也就是说这里没有任何
/// 自伤的理由，有的话只可能是位置那一项给的。
///
/// 这条闸不断言 bot 挑的是哪一炮。
#[test]
fn position_value_does_not_pay_for_hurting_your_own_worm() {
    let start = plateau_scene();
    let mut blind = small(u32::MAX);
    blind.preludes = false;
    blind.position_weight = 0;
    let o = driver::play_from(
        plateau_scene(),
        &[Seat::Bot(blind), Seat::Baseline],
        WALL_TICKS,
    );
    assert_eq!(
        damage_in_turn(&start, &o, 1, 0),
        0,
        "precondition broken: a bot that only scores damage hurt itself here, \
         so this gate would prove nothing"
    );

    let mut cfg = valuing_position(u32::MAX);
    cfg.preludes = false;
    let o = driver::play_from(
        plateau_scene(),
        &[Seat::Bot(cfg), Seat::Baseline],
        WALL_TICKS,
    );
    assert_eq!(damage_in_turn(&start, &o, 1, 1), 0, "the enemy can be hurt");
    assert_eq!(
        damage_in_turn(&start, &o, 1, 0),
        0,
        "the bot hurt its own worm: that is the position term paying for damage"
    );
    assert_eq!(
        replayed_hash(&start, &o),
        o.hash,
        "this turn does not replay"
    );
}

/// "水边"那张图，两只虫子都活不过第一步，而且**死法不同**（见
/// [`only_worms_that_drowned_are_counted_as_drowned`]）。
fn two_deaths_scene() -> Box<State> {
    let mut st = water_game(400, 100, false);
    // 世界底边之外：第一步就掉出世界（`DEATH_VOID`）。
    st.worms[0].y = sim::state::WORLD_H as i16;
    // 水面之下：第一步就淹死（`DEATH_WATER`）。它脚下是台地的实心格，所以它不会掉。
    st.worms[1].y = (WATER_Y + 4) as i16;
    st
}

/// **淹死的按队数**：[`driver::Outcome::drowned`] 只数淹死的虫子，别的死法不算。
///
/// 两只虫子同一步死，一掉出世界、一淹死。于是"两只都死了"和"只有一只是淹死的"
/// 在同一局里分得开 —— 一个把所有死亡都数成淹死的实现过不了这条闸。
/// `bot-match` 靠这个数判断一组图上"站在水边"到底有没有代价。
#[test]
fn only_worms_that_drowned_are_counted_as_drowned() {
    let o = driver::play_from(
        two_deaths_scene(),
        &[Seat::Baseline, Seat::Baseline],
        WALL_TICKS,
    );
    assert_eq!(
        o.damage_taken[0], 100,
        "the worm out of the world did not die"
    );
    assert_eq!(
        o.damage_taken[1], 100,
        "the worm under the water did not die"
    );
    assert_eq!(o.drowned[0], 0, "falling out of the world is not drowning");
    assert_eq!(o.drowned[1], 1);
}

/// **抬高水面，摆位不变**：[`driver::open_water`] 的开局和默认开局是同一张图、
/// 同一个摆位，只有水面那一条线挪了。
///
/// `bot-match --water-y` 用它量"位置价值在水边值不值"。摆位要是跟着水面变
/// （比如将来的摆位避开浅滩），量出来的就是"换了一种摆位"，不是"同一些虫子
/// 离水更近"。
///
/// 另一半：越界的线被拒 —— 这个开局等价于一份只改了 `water_y` 一行的规则文件，
/// 内容照常先验（[`sim::content::Content::validate`]）。
#[test]
fn raising_the_water_leaves_the_worms_where_they_were() {
    let sp = spec(0x5EED_0001);
    let seed = sim::terrain::MapKind::seed(sim::terrain::MapKind::Islands, MAPS[0]);
    let mut plain = zeroed_box::<State>();
    sim::replay::open(&mut plain, &sp, seed);
    assert!(
        plain.water_level() > 0,
        "precondition broken: this map has no water"
    );
    assert!(
        plain.worms.iter().any(|w| w.alive != 0),
        "precondition broken: no worm was placed, so the loop below would check nothing"
    );

    // 水面抬高 20 行：到不了最低的那块地（地表最低在 y = 428，默认水面在 472）。
    let water_y = plain.water_level() - 20;
    let raised =
        driver::open_water(&sp, seed, water_y).expect("a water line inside the world is valid");
    assert_eq!(raised.water_level(), water_y);
    for slot in 0..sim::worm::MAX_WORMS {
        let (a, b) = (plain.worms[slot], raised.worms[slot]);
        assert_eq!(b.alive, a.alive, "slot {slot}: alive differs");
        if a.alive != 0 {
            assert_eq!((b.x, b.y), (a.x, a.y), "slot {slot}: placed differently");
            assert!(
                i32::from(b.y) < water_y,
                "slot {slot} starts under the water: it would drown on its first step"
            );
        }
    }

    // `0` 在规则表里是合法的，意思是"没有水"（[`State::water_level`]）——
    // 所以这里不拿它当越界，拒它的是 `bot-match --water-y` 自己。
    assert!(
        driver::open_water(&sp, seed, -1).is_err(),
        "a water line above the top of the world is not valid content"
    );
    assert!(
        driver::open_water(&sp, seed, sim::state::WORLD_H).is_err(),
        "a water line at the bottom edge of the world is not valid content"
    );
}

#[test]
fn bot_match_rejects_unfinished_games_even_when_damage_and_wins_are_tied() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"))
        .args([
            "--seeds",
            "1",
            "--foe-position-weight",
            "0",
            "--max-ticks",
            "1",
        ])
        .output()
        .expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    assert!(report.contains("stalled 2"), "{report}");
    assert_eq!(output.status.code(), Some(1), "{report}");
}

/// `bot-match --fine` 换上的必须是**默认配置**那张网格：抬头那一行报的候选数
/// 要等于 [`bot::search_size`] 给 `BotConfig::default()` 算出来的数，并且和不带
/// `--fine` 的那一跑不同（相同的话，这个旋钮什么都没换）。
///
/// `--max-ticks 1` 让两局都一 tick 就停 —— 这一条只读抬头，不打牌。
///
/// 默认配置开着应着（2026-12-18 起），`bot-match` 不带开关时跟着它；抬头那一行报的
/// 候选数因此是 `search_size` 给**开着应着的**默认配置算出来的数。
#[test]
fn bot_match_fine_searches_the_default_grid() {
    let candidates = |fine: bool| {
        let mut cmd = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"));
        cmd.args(["--seeds", "1", "--max-ticks", "1"]);
        if fine {
            cmd.arg("--fine");
        }
        let output = cmd.output().expect("bot-match should launch");
        let report = String::from_utf8_lossy(&output.stdout);
        report
            .lines()
            .next()
            .and_then(|head| head.split_whitespace().nth(1)?.parse::<u32>().ok())
            .unwrap_or_else(|| panic!("no candidate count in the header: {report}"))
    };
    // 和 `bot-match` 同一个开局：同一份开局契约、第一张图。
    let mut st = zeroed_box::<State>();
    sim::replay::open(&mut st, &spec(0x5EED_0001), MAPS[0]);
    let default = bot::search_size(&st, &BotConfig::default());
    assert_eq!(
        candidates(true),
        default,
        "--fine did not search the default grid"
    );
    assert_ne!(
        candidates(false),
        default,
        "this tool's own grid equals the default one, so --fine changes nothing"
    );
}

/// `--reply off` 把库默认开着的应着关掉：抬头那一行报的候选数要等于**关掉应着的**默认
/// 配置的搜索规模，而且和默认配置的不同（相同的话，这个开关什么都没关）。
#[test]
fn bot_match_reply_off_drops_the_reply_pass() {
    let mut cmd = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"));
    cmd.args([
        "--seeds",
        "1",
        "--max-ticks",
        "1",
        "--fine",
        "--reply",
        "off",
    ]);
    let output = cmd.output().expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    let n = report
        .lines()
        .next()
        .and_then(|head| head.split_whitespace().nth(1)?.parse::<u32>().ok())
        .unwrap_or_else(|| panic!("no candidate count in the header: {report}"));
    let mut st = zeroed_box::<State>();
    sim::replay::open(&mut st, &spec(0x5EED_0001), MAPS[0]);
    let off = BotConfig {
        reply: false,
        ..BotConfig::default()
    };
    assert_eq!(
        n,
        bot::search_size(&st, &off),
        "--reply off still searched the reply pass"
    );
    assert_ne!(
        n,
        bot::search_size(&st, &BotConfig::default()),
        "the default config's reply pass adds nothing to the search"
    );
}

/// `bot-match --walled` 收场多一行：每个 bot 回合开始的决策按"靠什么才打得到人"分类的
/// 合计（[`driver::turn_starts`]）。两局各打两个 tick —— 开局那一个，加上轮到第一只虫子
/// 的那一个 —— 只有先手那局里是 bot 在想，所以它数到的决策正好是**一次**，五类加起来
/// 是它：数漏了或者数重了，这个和都对不上。
#[test]
fn bot_match_walled_counts_each_turn_start_once() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"))
        .args(["--seeds", "1", "--max-ticks", "2", "--walled"])
        .output()
        .expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    let line = report
        .lines()
        .find(|l| l.starts_with("walled"))
        .unwrap_or_else(|| panic!("no walled line in the report:\n{report}"));
    let nums: Vec<u32> = line
        .split(|c: char| !c.is_ascii_digit())
        .filter(|s| !s.is_empty())
        .map(|s| s.parse().expect("a number in the walled line"))
        .collect();
    let [decisions, standing, moving, rope_only, swing_only, nothing, roped, roped_rope_only] =
        nums[..]
    else {
        panic!("expected 8 numbers in the walled line, got {nums:?}: {line}");
    };
    assert_eq!(
        decisions, 1,
        "exactly one of the two matches has the bot thinking in its first two ticks: {line}"
    );
    assert_eq!(
        standing + moving + rope_only + swing_only + nothing,
        decisions,
        "the five classes do not add up to the decisions: {line}"
    );
    assert!(
        roped_rope_only <= rope_only + swing_only && roped_rope_only <= roped,
        "more rope-only positions were roped than there are rope-only positions: {line}"
    );
}

/// `bot-match --bridged` 收场多一行：每个 bot 回合开始的决策都问一遍"铺一根钢梁，下一炮
/// 狠不狠得多"（[`driver::Bridged`]），所以它数的决策数必须和 `walled` 那一行相同 ——
/// 两行对不上，就是有一边数漏了或者数重了。`--bridged` 蕴含 `--walled`：两个数摆在一起
/// 才看得懂（桥打开的那几个原本在"都打不到"里）。
#[test]
fn bot_match_bridged_asks_about_every_turn_start_once() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"))
        .args(["--seeds", "1", "--max-ticks", "2", "--bridged"])
        .output()
        .expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    let line = |head: &str| {
        report
            .lines()
            .find(|l| l.starts_with(head))
            .unwrap_or_else(|| panic!("no {head} line in the report:\n{report}"))
    };
    let nums = |l: &str| -> Vec<u32> {
        l.split(|c: char| !c.is_ascii_digit())
            .filter(|s| !s.is_empty())
            .map(|s| s.parse().expect("a number in the report"))
            .collect()
    };
    let walled = line("walled");
    let bridged = line("bridged");
    let [decisions, standing, moving, rope_only, swing_only, nothing, roped, roped_rope_only] =
        nums(walled)[..]
    else {
        panic!("expected 8 numbers in the walled line, got {walled:?}");
    };
    assert_eq!(
        standing + moving + rope_only + swing_only + nothing,
        decisions,
        "the five classes do not add up to the decisions: {walled}"
    );
    assert!(roped_rope_only <= rope_only + swing_only && roped_rope_only <= roped);
    let [asked, footing, more, opens, double] = nums(bridged)[..] else {
        panic!("expected 5 numbers in the bridged line, got {bridged:?}");
    };
    assert_eq!(
        asked, decisions,
        "the bridge question is asked about every turn start: {bridged} vs {walled}"
    );
    assert!(
        opens <= more && more <= footing && footing <= asked && double <= more,
        "a bridge cannot open more positions than it makes harder, nor be laid in more than were asked: {bridged}"
    );
}

/// `bot-match` 收场多一行 `swings`：选中的荡按牌各记一个数（`bot::SWINGS` 的每一张），行首是合计。
/// 行首的合计、各牌之和、和 `preludes` 那行括号里的 `swings` 必须是同一个数 ——
/// 哪两处对不上，就是有一边数漏了或者数重了。
#[test]
fn bot_match_counts_each_chosen_swing_under_its_card() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"))
        .args([
            "--seeds",
            "1",
            "--max-ticks",
            "2",
            "--rope",
            "--foe-rope",
            "off",
        ])
        .output()
        .expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    let line = |head: &str| {
        report
            .lines()
            .find(|l| l.starts_with(head))
            .unwrap_or_else(|| panic!("no {head} line in the report:\n{report}"))
    };
    let nums = |l: &str| -> Vec<u32> {
        l.split(|c: char| !c.is_ascii_digit())
            .filter(|s| !s.is_empty())
            .map(|s| s.parse().expect("a number in the report"))
            .collect()
    };
    let preludes = line("preludes");
    let swings_in_preludes: u32 = preludes
        .split('(')
        .nth(1)
        .and_then(|s| s.split_whitespace().next())
        .and_then(|s| s.parse().ok())
        .unwrap_or_else(|| panic!("no swing count in the preludes line: {preludes}"));
    let swings = line("swings");
    let nums = nums(swings);
    let [total, cards @ ..] = &nums[..] else {
        panic!("expected a total and one count per swing card, got {nums:?}: {swings}");
    };
    assert_eq!(
        cards.len(),
        bot::SWING_CARDS,
        "one count per fixed swing card: {swings}"
    );
    assert_eq!(
        *total, swings_in_preludes,
        "the swings line and the preludes line disagree: {swings} vs {preludes}"
    );
    assert_eq!(
        cards.iter().sum::<u32>(),
        *total,
        "the eight cards do not add up to the total: {swings}"
    );
}

// ── ⑨ 对手的应着 ─────────────────────────────────────────────────

/// 算应着的配置：[`seeking`] 的网格，加上"动之前先看对手最好能回多少"
/// （`BotConfig::reply`）。
fn answering() -> BotConfig {
    let mut cfg = seeking();
    cfg.reply = true;
    cfg
}

/// "掩体"场景（[`cover_scene`]），敌人的血是 `enemy_hp`。
fn reply_scene(enemy_hp: u16) -> Box<State> {
    let mut st = cover_scene(440);
    st.worms[1].hp = enemy_hp;
    st
}

/// "掩体"场景打一局：席位 0 是 bot（`cfg`），席位 1 是**会搜索的对手**
/// （[`seeking`] 的网格，不先动、不算应着）。应着那一遍模拟的就是这样一个对手。
///
/// 固定角度的基线在这里不够格：它那半满力度的 45° 打不到台阶上，于是"动出去会挨打"
/// 这件事在它手里不会发生，应着算得对不对都看不出来。
fn reply_game(cfg: &BotConfig, enemy_hp: u16) -> (Box<State>, driver::Outcome) {
    let foe = BotConfig {
        preludes: false,
        reply: false,
        ..seeking()
    };
    let o = driver::play_from(
        reply_scene(enemy_hp),
        &[Seat::Bot(*cfg), Seat::Bot(foe)],
        WALL_TICKS,
    );
    (reply_scene(enemy_hp), o)
}

/// 对手能回多少，是**站在它当时站的位置上真的搜一遍**量出来的。
///
/// 同一个"墙后"场景：虫子在坑底时打不到任何人（威胁 = 0），在台阶顶上就打得到了
/// （威胁 > 0）。这一条钉的是 [`bot::threat`] 自己 —— 下面那条闸要是因为"应着恒为 0"
/// 或者"恒为最大值"而红，这里的两个数说得出是哪一种。
#[test]
fn threat_is_measured_from_where_the_worm_stands() {
    let cfg = seeking();
    let measure = |st: &mut State| {
        let (mut sc, mut ev, mut undo) = (
            zeroed_box::<Scratch>(),
            zeroed_box::<EventSink>(),
            zeroed_box::<UndoLog>(),
        );
        let mut arena = Arena::new(st, &mut sc, &mut ev, &mut undo, 0);
        bot::threat(&mut arena, 0, &cfg)
    };
    let mut pit = wall_scene(WayUp::Ledge);
    assert_eq!(
        measure(&mut pit),
        Some(0),
        "the worm in the pit can hit somebody -- the wall scene no longer hides it"
    );
    let mut ledge = wall_scene_at(WayUp::Ledge, 265);
    assert!(
        !mid_prelude(&ledge),
        "the worm did not come to rest on the ledge"
    );
    assert!(
        measure(&mut ledge).unwrap_or(0) > 0,
        "the worm on the ledge cannot hit the enemy"
    );
}

/// **不为小便宜送命**：动一步打得到的敌人，也打得到动过去的我 —— 值不值要看两边的账。
///
/// 场景是"掩体"（[`cover_scene`]）：坑底打不到敌人，后空翻上台阶就打得到 —— 一发
/// 70 多，还把敌人从平台上轰出去老远。可台阶顶上没有遮挡，敌人（一个会搜索的 bot）
/// 站在平台上回得一发：45，并把虫子从台阶上轰下去摔死。
///
/// 判据三半，少一半这条闸就什么都没验：
///
/// 1. **前提**（不算应着）：bot 动了、那一回合打掉了敌人的血，并且**死在对手的
///    回合里**。最后这一件是量出来的，不是假设的 —— 它要是不成立（有人给台阶
///    加了个顶），下面那一半会在"应着根本没起作用"的情况下变绿。
/// 2. 算应着：第一个回合 bot **不动**，于是活过了对手的回合。坑底不是绝对安全：
///    它挡得住平飞的炮，挡不住从天上掉下来的那一发（对手的细网格找得到）——
///    所以这里比的是两边的账，不是"躲着就没事"。
/// 3. **该动的时候照样动**：敌人的血只剩 1，同一炮就打得死它，一局到此结束，
///    对手没有回合可打。这时 bot 还是动，而且敌人就死在第一个回合里。
#[test]
fn a_small_gain_does_not_lure_the_bot_out_of_cover() {
    let (start, moved) = reply_game(&seeking(), 100);
    let per_turn = driver::preludes_per_turn(&start, &moved);
    assert_eq!(
        per_turn.get(1),
        Some(&1),
        "precondition broken: without the reply the bot does not move here (per turn: {per_turn:?})"
    );
    assert!(
        damage_in_turn(&start, &moved, 1, 1) > 0,
        "precondition broken: moving deals no damage"
    );
    assert_eq!(
        moved.winner, 1,
        "precondition broken: the enemy does not kill the bot on the ledge, \
         so the reply would change nothing in this scene"
    );

    let (start, held) = reply_game(&answering(), 100);
    let per_turn = driver::preludes_per_turn(&start, &held);
    assert_eq!(
        per_turn.get(1),
        Some(&0),
        "the bot stepped out of cover for a gain the enemy answers (per turn: {per_turn:?})"
    );
    assert_ne!(
        held.winner, 1,
        "the bot stayed in the pit and still lost the game in the enemy's turn"
    );
    assert!(
        damage_in_turn(&start, &held, 2, 0) < damage_in_turn(&start, &moved, 2, 0),
        "staying in the pit cost the bot as much hp as stepping out"
    );
    assert_eq!(
        replayed_hash(&start, &held),
        held.hash,
        "the log of a game decided with the reply pass does not replay to the same state"
    );

    let (start, killed) = reply_game(&answering(), 1);
    let per_turn = driver::preludes_per_turn(&start, &killed);
    assert_eq!(
        per_turn.get(1),
        Some(&1),
        "a kill is worth stepping out for (per turn: {per_turn:?})"
    );
    assert_eq!(
        damage_in_turn(&start, &killed, 1, 1),
        1,
        "the enemy did not die in the turn the bot stepped out"
    );
    assert_eq!(
        killed.winner, 0,
        "the match did not end with team 0 winning"
    );
}

/// 应着那一遍有上限，预算盖得住它：预算正好是 [`bot::search_size`] 的时候整遍走得完，
/// 而且走完之后挑出来的还是留在坑底的那一步（和上一条闸同一笔账）。
#[test]
fn the_reply_pass_is_bounded_and_fits_its_own_search_size() {
    let plain = seeking();
    let mut cfg = answering();
    let mut st = cover_scene(440);
    let (with, without) = (bot::search_size(&st, &cfg), bot::search_size(&st, &plain));
    assert!(
        with > without,
        "the reply pass adds nothing to the search -- it is not part of its size"
    );

    cfg.budget = Budget::Nodes(with);
    let (mut sc, mut ev, mut undo) = (
        zeroed_box::<Scratch>(),
        zeroed_box::<EventSink>(),
        zeroed_box::<UndoLog>(),
    );
    let mut out = Vec::new();
    let rep = {
        let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
        decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out)
    };
    assert!(
        !rep.budget_exhausted,
        "a budget equal to the search size still truncated the search"
    );
    assert!(
        rep.nodes <= rep.candidates,
        "the search rolled out {} of a search size of {}",
        rep.nodes,
        rep.candidates
    );
    assert!(
        rep.threat.is_some(),
        "the reply pass did not run -- the decision below says nothing about it"
    );
    assert!(
        !rep.prelude,
        "the bot left the pit although the gain is answered"
    );
}

// ── ⑩ 绳索 ─────────────────────────────────────────────────────────

/// [`is_rope`] 认得出绳索，而且**只**认绳索：站着打、跳、走、什么都没挑中都不算。
///
/// `driver::Outcome::ropes` 和 `bot-seat` 收场那一行 `ropes N of M decisions`
/// 数的都是它 —— 闸表里那条"联机时真的甩过绳"的判据建立在这个数上，它把
/// 一次前空翻也数成绳的话，那条闸绿得毫无意义。
#[test]
fn a_rope_prelude_is_told_apart_from_a_jump_a_walk_and_a_standing_shot() {
    let chosen = |prelude| bot::Report {
        chosen: Some(bot::Candidate {
            prelude,
            weapon: 0,
            angle: 0,
            power: 0,
        }),
        ..bot::Report::default()
    };
    assert!(is_rope(&chosen(bot::Prelude::Rope {
        weapon: 7,
        angle: 200,
        power: 700
    })));
    // 荡 + 松手也是绳索：钩子照样要钩住，闸表里那条"联机时真的甩过绳"数的也是它。
    assert!(is_rope(&chosen(bot::Prelude::Swing {
        weapon: 7,
        angle: 896,
        power: u16::MAX,
        dir: 1,
        grip: 32,
        release: 72
    })));
    assert!(!is_rope(&chosen(bot::Prelude::None)));
    assert!(!is_rope(&chosen(bot::Prelude::Jump { flip: true })));
    assert!(!is_rope(&chosen(bot::Prelude::Walk { dir: -1, ticks: 15 })));
    assert!(!is_rope(&bot::Report::default()));
}

/// 摆好地形和虫子之后走开局那一步：从 `init` 留下的 `Settling` 落进换手，
/// 轮到槽 0 —— 和真开局是同一条路（[`built_scene`] 里是同一段）。
fn to_first_turn(st: &mut State) {
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    sim::sim_step(st, &mut sc, &[], &mut ev);
    assert_eq!(st.turn.index, 1);
    assert!(st.turn.accepts_from(0) && !mid_prelude(st));
}

/// `m2_default` 的武器表，摘掉空袭和传送（那两把不看视线，留着的话"够不着"就不是
/// 真的够不着）。绳索留在槽 7。
fn aimed_weapons_with_rope(st: &mut State) {
    st.load_default_content();
    st.weapons = WeaponTable::m2_default();
    st.weapons.slots[5] = Weapon::DUD;
    st.weapons.slots[6] = Weapon::DUD;
    assert!(st.weapons.get(7).rope(), "slot 7 is no longer the rope");
}

/// 手搭的"深坑 + 顶棚"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///                ┌──────────────────┎                 ← 顶棚：x ∈ [340, 400]，底面在 y = 350
///                └──────────────────┘
/// ═══════════════╗                    ╔═══════════════════════════════
///                │         A →        │                   ← 敌人 B（台地上）
///                ╚════════════════════╝
/// ```
///
/// A 站在坑底，坑深 60 行：后空翻（顶点约 41 像素）够不着坑沿，走也被四面挡住，
/// 从坑底打出去的炮要么撞在坑壁上，要么陡得越过了坑沿却飞不到 B 那么远。
///
/// 坑的右上空着一小块天。朝那儿斜着甩一根绳，钩子钩住**顶棚的底面**，虫子被沿直线
/// 拉上去、撞在顶棚底下停住，再掉在右边的台地上（掉 30 行左右，摔掉几点血 ——
/// 这笔账搜索是算的）。站在台地上往右视线是开的：顶棚不长，斜着打的炮从它右边过去。
fn pit_scene() -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let (w, h) = (TW as i32 - 1, TH as i32 - 1);
    fill_rect(&mut st.terrain, 0, w, 400, h); // 台地
    clear_rect(&mut st.terrain, 301, 359, 400, 459); // 坑：x ∈ [301, 359]，坑底第一行实心是 460
    fill_rect(&mut st.terrain, 340, 400, 330, 350); // 顶棚
    aimed_weapons_with_rope(&mut st);
    assert!(st.worms[0].place(&st.terrain, &st.rules, 330, 100));
    st.worms[0].facing = 1;
    assert!(st.worms[1].place(&st.terrain, &st.rules, 600, 100));
    st.worms[1].facing = -1;
    to_first_turn(&mut st);
    st
}

/// "深坑"场景打一局：席位 0 是 bot（绳索开或关），席位 1 是基线。
fn pit_game(rope: bool) -> (Box<State>, driver::Outcome) {
    let mut cfg = seeking();
    cfg.rope = rope;
    let o = driver::play_from(pit_scene(), &[Seat::Bot(cfg), Seat::Baseline], WALL_TICKS);
    (pit_scene(), o)
}

/// 把一局的日志从 `start` 开头放一遍，数钩子一共钩住了几次（`RopeAttached`）。
/// 落空的绳不算 —— 什么都没发生。
fn ropes_thrown(start: &State, o: &driver::Outcome) -> u32 {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    let mut n = 0;
    while st.tick < o.ticks {
        let next = st.tick + 1;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, next);
        n += ev
            .as_slice()
            .iter()
            .filter(|e| e.kind == sim::EventKind::RopeAttached as u8)
            .count() as u32;
    }
    n
}

/// 第 `turn` 个回合里喂进 sim 的帧中，意图是 `kind` 的有几帧。
///
/// 照 [`driver::preludes_per_turn`] 的走法放一遍日志：一帧属于它被喂进去那一刻的
/// 回合。数的是**真的喂进 sim 的那一份**，不是 bot 自己说它发了什么。
fn intents_in_turn(start: &State, o: &driver::Outcome, turn: u32, kind: sim::IntentKind) -> u32 {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    let mut n = 0;
    let mut cursor = 0;
    while st.tick < o.ticks {
        let t = st.tick;
        let mine = st.turn.index == turn;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, t + 1);
        while cursor < o.log.len() && o.log[cursor].tick == t {
            n += u32::from(mine && o.log[cursor].kind() == Some(kind));
            cursor += 1;
        }
    }
    n
}

/// 第 `turn` 个回合一共走了多少个 tick（轮到下一只虫子之前的那些）。日志里没有这个
/// 回合的话是 `None`。
fn ticks_in_turn(start: &State, o: &driver::Outcome, turn: u32) -> Option<u32> {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    let mut ticks = None;
    while st.tick < o.ticks {
        if st.turn.index == turn {
            ticks = Some(ticks.unwrap_or(0) + 1);
        }
        let next = st.tick + 1;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, next);
    }
    ticks
}

/// **绳索出坑**：坑比后空翻高，跳、走都出不去；朝着顶棚甩一根绳，虫子被拉上台地，
/// 从那里打得到敌人。
///
/// 判据分两半，缺一半这条闸就什么都没验：
///
/// 1. **前提**：关掉绳索（`rope: false`，前奏照旧开着），敌人一点血都不掉 ——
///    也就是说这个场景真的只有绳索解得开。有人把坑改浅了、或者哪件新武器能从坑底
///    打到 B，这一条会红，而不是下面那一半在 bot 根本没甩绳的情况下变绿。
/// 2. 开着绳索：第一个回合里钩子**恰好钩住一次**，bot 在那个回合里**只动了这一步**
///    （绳索算这一回合的那一次"先动"，数的是喂进 sim 的那份日志），而且敌人就在
///    那个回合里掉了血。
///
/// 它不断言甩的是哪个角度 —— 那是 bot 的选择（见本文件头注释）。
#[test]
fn a_rope_pulls_the_worm_out_of_a_pit_it_cannot_jump_out_of() {
    let (start, still) = pit_game(false);
    assert_eq!(ropes_thrown(&start, &still), 0);
    assert_eq!(
        still.ropes, 0,
        "the rope layer was off, yet the driver counted a rope decision"
    );
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy on the plateau can be hit from the pit, \
         so this gate would prove nothing"
    );

    let (start, roped) = pit_game(true);
    assert!(
        roped.ropes >= 1,
        "the bot never chose a rope prelude, so the hook below caught nothing of its doing"
    );
    let per_turn = driver::preludes_per_turn(&start, &roped);
    assert_eq!(
        per_turn.get(1),
        Some(&1),
        "the rope did not count as the turn's one move (per turn: {per_turn:?})"
    );
    assert_eq!(
        ropes_thrown(&start, &roped),
        1,
        "the bot did not throw exactly one rope that caught"
    );
    assert!(
        damage_in_turn(&start, &roped, 1, 1) > 0,
        "the bot roped out of the pit, but the enemy took no damage in that turn"
    );
    assert_eq!(
        replayed_hash(&start, &roped),
        roped.hash,
        "the log of a game with a rope prelude does not replay to the same state"
    );
}

/// 手搭的"隔着一条水沟"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///                     ┌──────────────────────┐                        ┌─────────────────────────┐
///                     └──────────────────────┘                        └─────────────────────────┘
///                                     ↗ 石板底面 y = 220                            ↖ 顶篷：x ∈ [700, 1000]，y ∈ [230, 255]
///          ┌──┐                                                ╔═════════════════════════════════════════╗
///          │A →│    ~~~~ 水 ~~~~                                ║                     B                 ║  ← 对岸顶 y = 300
///          └──┘                                                 ╚═════════════════════════════════════════╝
/// ══════════════════════════════════════════════════════════════════════════════════════════════   ← 左岸顶 y = 400，水面 y = 472
/// ```
///
/// A 站在左岸的一条壕里（两壁 x ∈ [300, 320] 和 [440, 460]，顶在 y = 350，比它的头顶高
/// 33 行）：跳、走都出不去，打出去的炮要越过壕壁就得有 28° 以上那么陡。对岸比左岸高
/// 100 行，B 站在它上面、头顶一块顶篷 —— 从这边打过去的炮落下来时至少和发出去时一样陡，
/// 都砸在顶篷上。所以不管站着打、跳一下打、走两步打，B 一点血都不掉。
///
/// 头顶偏右有一块石板：朝着右上 45° 甩一根绳，钩子钩在石板底下 (551, 221)。
/// **被一路拉到头**的话虫子撞在石板底下、笔直掉进水里 —— 不荡不松手的绳在这里是死路。
///
/// 松手就不一样：沿着绳飞过壕壁、飞到一半松手（`SWINGS` 里是第 36 个 tick 那一张），带着
/// 4 像素/tick 的速度往右上飞，落在对岸上。更早松手的几张飞不过去；按住方向键荡的几张
/// 朝着钩点正下方荡 —— 钩点在水沟上方，荡下去就是水。落在对岸上和 B 站得一样高，打过去
/// 的炮从顶篷底下走，是直的。
fn gap_scene() -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let (w, h) = (TW as i32 - 1, TH as i32 - 1);
    fill_rect(&mut st.terrain, 0, 400, 400, h); // 左岸
    fill_rect(&mut st.terrain, 300, 320, 350, 399); // 壕的左壁
    fill_rect(&mut st.terrain, 440, 460, 350, 399); // 壕的右壁
    fill_rect(&mut st.terrain, 560, w, 300, h); // 对岸
    fill_rect(&mut st.terrain, 470, 600, 200, 220); // 石板
    fill_rect(&mut st.terrain, 700, 1000, 230, 255); // B 头顶的顶篷
    st.water = 1;
    aimed_weapons_with_rope(&mut st);
    assert!(st.worms[0].place(&st.terrain, &st.rules, 380, 100));
    st.worms[0].facing = 1;
    assert!(st.worms[1].place(&st.terrain, &st.rules, 880, 100));
    st.worms[1].facing = -1;
    to_first_turn(&mut st);
    st
}

/// 手搭的"钟摆"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///                                     ┌────────┐
///                                     └────────┘                        ← 石板：x ∈ [520, 600]，底面 y = 220
///          A →                  ╭─────╯
///                               ╰──────→  █                          ← 按住右键荡过去，落在柱子顶上（脚底 (705, 331)）
/// ═════════════════════════╗    ┌──┬──┬──────────────────┐          ← 墙：x ∈ [660, 679]，顶 y = 310；雨檐：x ∈ [700, 724]，底边 311 / 316 / 325 三级；B 头上的顶篷：x ∈ [725, 900]，y ∈ [290, 310]
///                          │    │  │  │        B         │          ← 柱子：x ∈ [700, 724]，顶 y = 332；B 站在 x = 880，脚底 y = 356，台子顶 y = 357
///                          │    │  │  │                  │
///                          ╧════╧══╧══╧══════════════════╝          ← 顶篷：x ∈ [440, 700]，y ∈ [380, 400]
/// ```
///
/// A 站在左岸，朝着右上 45°（角度步 896）甩一根绳钩在头顶石板底下。石板和顶篷之间空着，
/// 虫子被拉到半路时按住右键，绳长就定在那一刻 —— 它从静止荡下去、再被按键推着荡过钩点
/// 正下方，松手时带着沿弧的速度往右飞，越过顶篷右头的墙，落在柱子顶上；从柱子往右平打，
/// 满力的炮从雨檐底下钻过去、沉到 B 身上。不荡的绳（一路拉到头撞在石板底下，直直掉下来）
/// 和拉着拉着松手的四张都落在**顶篷顶上**，墙挡着，走也走不到柱子那儿。
///
/// B 头上盖着顶篷，门口（雨檐底边 325 到柱子顶 332 那一条缝）朝着左上方的来炮开着。bot 的
/// 炮都从左岸往右上抛，飞到柱子附近时下降得比虫子的飞行轨迹平得多 —— 虫子从雨檐底下钻过去
/// 落在柱子上，炮却在更高、更靠左的地方穿过这条缝的高度，撞在雨檐上。雨檐的底边三级，
/// 每一级都贴着虫子飞过那一列时头顶的轨迹。关着绳索，408 张细网格的牌一张都打不着 B。
///
/// 这条闸靠的是哪一块地形（2026-12-18 一块一块拿掉试过）：**雨檐不靠** —— 拿掉任意一级、
/// 任意两级、三级全拿掉，这条闸都全绿（关着绳索那一局 B 还是 0 血，`reach` 还是
/// `swing-only`）；左岸抛来的炮被 B 头上的顶篷挡住。拿掉顶篷，"关着绳索 B 不掉血"那半句
/// 才红（B 掉 100 血）。雨檐把门口从顶篷底到柱子顶那约 20 行收到六七行，留着是让虫子
/// 刚好过得去、炮更难过，不是这条闸的前提。
fn pendulum_scene() -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let h = TH as i32 - 1;
    fill_rect(&mut st.terrain, 0, 480, 400, h); // 左岸
    fill_rect(&mut st.terrain, 520, 600, 200, 220); // 钩点所在的石板
    fill_rect(&mut st.terrain, 725, 900, 357, h); // B 脚下的台子（顶 357：从柱子上平打的满力炮到 B 这儿正好沉到 B 身上）
    st.water = 1;
    aimed_weapons_with_rope(&mut st);
    assert!(st.worms[0].place(&st.terrain, &st.rules, 380, 100));
    st.worms[0].facing = 1;
    assert!(st.worms[1].place(&st.terrain, &st.rules, 880, 100));
    st.worms[1].facing = -1;
    // 顶篷、墙、雨檐、柱子最后盖：`place` 把虫子放在那一列最高的实心上，先盖的话 B 就站在顶篷顶上了。
    fill_rect(&mut st.terrain, 440, 700, 380, 400); // 顶篷：直的绳都落在它顶上
    fill_rect(&mut st.terrain, 660, 679, 310, 379); // 墙：顶篷右头的矮墙，虫子从墙上走不过去
    fill_rect(&mut st.terrain, 700, 724, 332, h); // 柱子：荡过去落在它顶上，站在这儿平着打得着 B
    fill_rect(&mut st.terrain, 700, 703, 290, 311); // 雨檐：三级，底边贴着虫子飞行时头顶的轨迹（虫子飞得比炮陡）
    fill_rect(&mut st.terrain, 704, 708, 290, 316);
    fill_rect(&mut st.terrain, 709, 724, 290, 325);
    fill_rect(&mut st.terrain, 725, 900, 290, 310); // B 头上的顶篷
    to_first_turn(&mut st);
    st
}

/// "钟摆"场景打一局：席位 0 是 bot（绳索开或关），席位 1 是基线。
fn pendulum_game(rope: bool) -> (Box<State>, driver::Outcome) {
    let mut cfg = seeking();
    cfg.rope = rope;
    let o = driver::play_from(
        pendulum_scene(),
        &[Seat::Bot(cfg), Seat::Baseline],
        WALL_TICKS,
    );
    (pendulum_scene(), o)
}

/// 一张绳索的牌喂进去，虫子落在哪（脚底；死了一路没落稳是 `None`）：槽 7 的绳索朝 `angle`
/// 甩、满力度；`dir == 0` 是拉着拉着在第 `release` 个 tick 松手（`None` = 不松手，一路拉到头），
/// `dir != 0` 是第 `grip` 个 tick 按住方向键、第 `release` 个 tick 松手。只喂这一张牌，之后
/// 等虫子落稳 —— 和 [`bot::Prelude::frames`] 产的是同一串帧。
fn rope_card_landing(
    start: &State,
    angle: u16,
    dir: i8,
    grip: u16,
    release: Option<u16>,
) -> Option<(i32, i32)> {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    let mut frames = vec![
        InputFrame::select(0, 0, 7),
        InputFrame::aim(0, 0, angle, u16::MAX),
        InputFrame::fire(0, 0),
    ];
    if dir != 0 {
        frames.push(InputFrame::walk(u32::from(grip), 0, dir));
    }
    if let Some(r) = release {
        frames.push(InputFrame::fire(u32::from(r), 0));
        if dir != 0 {
            frames.push(InputFrame::walk(u32::from(r), 0, 0));
        }
    }
    let (mut fed, mut at) = (0usize, 0u32);
    while fed < frames.len() {
        let n = frames[fed..].iter().take_while(|f| f.tick == at).count();
        let now: Vec<InputFrame> = frames[fed..fed + n].to_vec();
        sim::sim_step(&mut st, &mut sc, &now, &mut ev);
        fed += n;
        at += 1;
    }
    let mut left = 400u32;
    while left > 0 && st.worms[0].alive != 0 && st.turn.accepts_from(0) && mid_prelude(&st) {
        sim::sim_step(&mut st, &mut sc, &[], &mut ev);
        left -= 1;
    }
    (st.worms[0].alive != 0).then(|| (i32::from(st.worms[0].x), i32::from(st.worms[0].y)))
}

/// "水沟"场景打一局：席位 0 是 bot（绳索开或关），席位 1 是基线。
fn gap_game(rope: bool) -> (Box<State>, driver::Outcome) {
    let mut cfg = seeking();
    cfg.rope = rope;
    let o = driver::play_from(gap_scene(), &[Seat::Bot(cfg), Seat::Baseline], WALL_TICKS);
    (gap_scene(), o)
}

/// 第 `turn` 个回合交出去（轮到下一只虫子）那一刻，槽 0 站在哪（脚底）。它之前就死了
/// 的话是 `None`。
fn worm_at_turn_end(start: &State, o: &driver::Outcome, turn: u32) -> Option<(i32, i32)> {
    let mut st = zeroed_box::<State>();
    bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(start));
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    while st.turn.index == turn && st.tick < o.ticks {
        let next = st.tick + 1;
        sim::replay::drive(&mut st, &mut sc, &mut ev, &o.log, next);
    }
    (st.worms[0].alive != 0).then(|| (i32::from(st.worms[0].x), i32::from(st.worms[0].y)))
}

/// **荡、松手过沟**：虫子困在壕里，走和跳都出不去、打出去的炮都被顶篷接住；被一路
/// 拉到头的绳把它送进水里；拉着拉着**松手**（或者按住方向键荡一阵再松手）才落得到
/// 对岸上，从那儿打得到敌人。
///
/// 判据分两半，缺一半这条闸就什么都没验：
///
/// 1. **前提**：关掉绳索，敌人一点血都不掉 —— 跳、走、站着打都够不着 B。
/// 2. 开着绳索：第一个回合里钩子**恰好钩住一次**，这一回合里 bot 一共按了**三次**开火
///    （甩绳、松手、真开火那一炮 —— 数的是喂进 sim 的日志），回合结束时虫子站在对岸上
///    （右岸顶 y = 299、x ≥ 560，而不是水沟这一侧），而且敌人就在这个回合里掉了血。
///
/// 它不断言松手是哪一刻、按没按方向键 —— 那是 bot 的选择（见本文件头注释）。
#[test]
fn letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over() {
    let (start, still) = gap_game(false);
    assert_eq!(ropes_thrown(&start, &still), 0);
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy on the far bank can be hit from this side, \
         so this gate would prove nothing"
    );

    let (start, swung) = gap_game(true);
    assert_eq!(
        swung.swings, 1,
        "the bot did not choose exactly one swing-and-let-go prelude"
    );
    assert_eq!(swung.ropes, 1, "a plain rope cannot cross the gap");
    assert_eq!(
        ropes_thrown(&start, &swung),
        1,
        "the bot did not throw exactly one rope that caught"
    );
    assert_eq!(
        driver::preludes_per_turn(&start, &swung).get(1),
        Some(&1),
        "the rope did not count as the turn's one move"
    );
    assert_eq!(
        intents_in_turn(&start, &swung, 1, sim::IntentKind::Fire),
        3,
        "turn 1 should hold exactly three Fire intents: the throw, the release, the shot"
    );
    let at = worm_at_turn_end(&start, &swung, 1);
    assert!(
        at.is_some_and(|(x, y)| x >= 560 && y == 299),
        "the worm did not end turn 1 standing on the far bank (x ≥ 560, feet at y = 299): {at:?}"
    );
    assert!(
        damage_in_turn(&start, &swung, 1, 1) > 0,
        "the bot let go of the rope, but the enemy took no damage in that turn"
    );
    assert_eq!(
        replayed_hash(&start, &swung),
        swung.hash,
        "the log of a game with a swing prelude does not replay to the same state"
    );
}

/// 荡的那张牌是哪一张，按牌记一笔（`driver::Outcome::swing_cards`）：水沟场景里过得了沟的
/// 只有"不按键、拉着拉着在第 36 个 tick 松手"那一张（`SWINGS` 里的第四张），所以这一局的账
/// 记在它名下，别的牌（按住方向键的四张荡进水沟）都是 0；各牌之和就是 `swings`。随机地图上
/// 哪几张牌真的被选中过，靠的就是这本账（`bot-match` 收场那行 `swings`）。
#[test]
fn the_chosen_swing_is_counted_under_its_own_card() {
    let (_, swung) = gap_game(true);
    assert_eq!(
        swung.swing_cards.iter().sum::<u32>(),
        swung.swings,
        "the per-card tally must add up to the number of swings"
    );
    assert_eq!(
        swung.swing_cards,
        [0, 0, 0, 1, 0, 0, 0, 0],
        "only the pull-and-release-at-36 card crosses the gap, so it must be the one chosen"
    );
}

/// "小岛"场景里 A 的脚底离水面多少行（小岛顶在 y = 460，水面在 472）。
const ISLET_ABOVE_WATER: i32 = 13;

/// 手搭的"小岛 + 河岸"场景，已经走到第一个回合开始（轮到槽 0，队 0）。
///
/// ```text
///                                                      ┌─────────────┐
///                                                      │ 敌人（碉堡） │   ← 顶上 20 行实心，底下也是
///                                    河岸顶 y = 400     └─────────────┘
/// ═════╗                              ┌────────────────────────────────
///      │  A →     ~~~~ 水 ~~~~        █│            ← █：岸边的一块台阶，顶在 y = 428
/// ═════╝                           ═══╝
/// ~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~  ← 水面 y = 472
/// ```
///
/// A 站在水中央的一座小岛上，离水面 13 行。往前跳、往前走都落进水里；台地太高，
/// 哪儿都走不上去。敌人待在封死的碉堡里，任何一炮都伤不到它 —— 这里没有什么值得打的。
///
/// 河岸边立着一块台阶（顶比河岸低 28 行），它和台地之间露出 28 行竖直面。朝着那面
/// 甩一根绳，虫子被斜着拉过去、贴在台地的立面上停住，掉在台阶上（掉几像素，不摔）。
/// 台阶离水面 45 行。
///
/// 台阶的顶故意比绳的路径低：虫子是沿直线被拉过去的，身体比脚底高 16 行 ——
/// 台阶要是顶在绳的路上，虫子会撞在台阶的侧面、停在它左边，然后笔直掉进水里。
fn islet_scene() -> Box<State> {
    let mut st = zeroed_box::<State>();
    let mut sp = SimSpec::m0_default(0x5EED_0001);
    sp.wind_max = Fx::ZERO;
    sp.turn_ticks = 300;
    st.init(&sp);
    let (w, h) = (TW as i32 - 1, TH as i32 - 1);
    fill_rect(&mut st.terrain, 300, 340, 460, h); // 小岛
    fill_rect(&mut st.terrain, 405, 420, 428, h); // 岸边的台阶
    fill_rect(&mut st.terrain, 420, w, 400, h); // 河岸
    clear_rect(&mut st.terrain, 600, 660, 420, 444); // 碉堡
    st.water = 1;
    aimed_weapons_with_rope(&mut st);
    assert!(st.worms[0].place(&st.terrain, &st.rules, 320, 100));
    st.worms[0].facing = 1;
    // 碉堡里那只：`place` 只会把它放到地表上，所以照 `Worm::place` 的写法自己摆
    // （和"水边"场景同一段）。
    st.worms[1] = sim::worm::Worm {
        x: 630,
        y: 444,
        hp: 100,
        fall_from: 444,
        alive: 1,
        facing: -1,
        ..Default::default()
    };
    to_first_turn(&mut st);
    assert_eq!(
        st.water_level() - i32::from(st.worms[0].y),
        ISLET_ABOVE_WATER
    );
    st
}

/// "小岛"场景打一局：席位 0 是一个**看位置价值**的 bot（[`valuing_position`]，绳索开或关），
/// 席位 1 是基线。
fn islet_game(rope: bool) -> (Box<State>, driver::Outcome) {
    let mut cfg = valuing_position(u32::MAX);
    cfg.rope = rope;
    let o = driver::play_from(islet_scene(), &[Seat::Bot(cfg), Seat::Baseline], WALL_TICKS);
    (islet_scene(), o)
}

/// **绳索上岸**：站在水中央的小岛上，哪儿都走不上去；朝着河岸的立面甩一根绳，
/// 虫子被拉到岸边的台阶上 —— 回合结束时离水更远。
///
/// 只看伤害的 bot 不会这么干：位置价值默认关着（量出来开着不赚，见 `README.md
/// 「位置价值」`），一条绳本身又不打人。所以这条闸和"水边"那条一样用
/// [`valuing_position`]：它验的是"位置价值开着的时候，绳索能不能把虫子带到一个
/// 走不到的、更安全的地方"。
///
/// 判据分两半：
///
/// 1. **前提**：关掉绳索，bot 留在小岛上（回合结束时离水还是 13 行），谁都没掉血 ——
///    也就是说在这里跳和走都帮不上忙（往前一步就是水）。
/// 2. 开着绳索：第一个回合里钩住一次，回合结束时虫子还活着，而且离水比 13 行远。
#[test]
fn a_worm_on_an_islet_ropes_onto_the_bank_when_nothing_is_worth_shooting() {
    let (start, still) = islet_game(false);
    assert_eq!(ropes_thrown(&start, &still), 0);
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: the enemy in the bunker can be hurt, \
         so this gate would prove nothing"
    );
    assert_eq!(
        feet_above_water_at_turn_end(&start, &still, 1),
        Some(ISLET_ABOVE_WATER),
        "precondition broken: a bot without the rope already left the islet"
    );

    let (start, roped) = islet_game(true);
    assert_eq!(
        driver::preludes_per_turn(&start, &roped).get(1),
        Some(&1),
        "the rope did not count as the turn's one move"
    );
    assert_eq!(ropes_thrown(&start, &roped), 1);
    assert_eq!(
        damage_in_turn(&start, &roped, 1, 1),
        0,
        "the enemy can be hurt"
    );
    let above = feet_above_water_at_turn_end(&start, &roped, 1);
    assert!(
        above.is_some_and(|a| a > ISLET_ABOVE_WATER),
        "the bot roped, but ended the turn {above:?} rows above the water \
         (it started {ISLET_ABOVE_WATER} rows above it)"
    );
    assert_eq!(
        replayed_hash(&start, &roped),
        roped.hash,
        "the log of this turn does not replay to the same state"
    );
}

/// **甩了绳就不开火**：绳索把虫子带上岸之后一炮都不值得开（敌人封在碉堡里）——
/// bot 主动结束回合（意图 `EndTurn`），不再朝碉堡白打一炮。
///
/// 绳索本身是"开火"（选绳索、瞄准、开火三帧），所以判据是：第一个回合里 `Fire`
/// 意图**恰好一帧**（绳索自己那一帧），`EndTurn` 恰好一帧，谁都没掉血。另一句盯着
/// "什么都没发"的那种假通过：那样回合里同样只有一帧 `Fire`，但要等到回合时限
/// （`turn_ticks`，300）才交出去 —— 主动结束的回合比它短。
///
/// 这一条只管"动过之后"的那次决策；站着不动的那一半是下一条
/// （[`a_bot_that_stands_still_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing`]）。
#[test]
fn a_bot_that_roped_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing() {
    let (start, roped) = islet_game(true);
    assert_eq!(
        ropes_thrown(&start, &roped),
        1,
        "precondition broken: no rope caught, so the Fire count below says nothing"
    );
    let fires = intents_in_turn(&start, &roped, 1, sim::IntentKind::Fire);
    assert_eq!(
        fires, 1,
        "the bot roped onto the bank and then fired again: {fires} Fire intents in turn 1 \
         (the rope's own is one of them)"
    );
    assert_eq!(
        intents_in_turn(&start, &roped, 1, sim::IntentKind::EndTurn),
        1,
        "the turn did not end by the bot's own EndTurn intent"
    );
    assert_eq!(
        damage_in_turn(&start, &roped, 1, 0),
        0,
        "the bot hurt itself"
    );
    assert_eq!(
        damage_in_turn(&start, &roped, 1, 1),
        0,
        "the enemy can be hurt"
    );
    let ticks = ticks_in_turn(&start, &roped, 1);
    assert!(
        ticks.is_some_and(|t| t < 300),
        "turn 1 lasted {ticks:?} ticks: the bot sent nothing after the rope and the turn \
         ran out of time"
    );
    assert_eq!(
        replayed_hash(&start, &roped),
        roped.hash,
        "the log of this turn does not replay to the same state"
    );
}

/// **站着不动、没有炮值得开的时候也结束回合**（2026-12-18，用户定的小决定）。
///
/// 深坑场景、绳索关着：坑比后空翻高，跳、走都出不去，从坑底打出去的炮又够不着敌人。
/// 以前 bot 在这个回合里照旧白打一炮（"搜索什么都没找到"时的保底着法照旧留着）；
/// 现在它发的是 `EndTurn`。判据和上一条一样：`EndTurn` 恰好一帧、`Fire` 一帧都没有、
/// 谁都没掉血、回合比时限短。再加一句前提 —— 这个回合里它**没有先动**，所以这次结束
/// 回合真的是"站着不动"那一次决策发的，不是"动过之后"那一半（上一条管的那一半）。
#[test]
fn a_bot_that_stands_still_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing() {
    let (start, o) = pit_game(false);
    // 没有前奏的回合不进 `preludes_per_turn` 的表（它只在见到前奏时才把表补到那个回合），
    // 所以"没动过"是 0，不是 `Some(0)`。
    let moved = driver::preludes_per_turn(&start, &o)
        .get(1)
        .copied()
        .unwrap_or(0);
    assert_eq!(
        moved, 0,
        "precondition broken: the bot moved first, so turn 1 is the after-moving case"
    );
    assert_eq!(
        intents_in_turn(&start, &o, 1, sim::IntentKind::EndTurn),
        1,
        "the bot stood in the pit with nothing to shoot and did not end the turn"
    );
    assert_eq!(
        intents_in_turn(&start, &o, 1, sim::IntentKind::Fire),
        0,
        "the bot stood in the pit with nothing to shoot and fired anyway"
    );
    assert_eq!(damage_in_turn(&start, &o, 1, 0), 0, "the bot hurt itself");
    assert_eq!(
        damage_in_turn(&start, &o, 1, 1),
        0,
        "precondition broken: the enemy on the plateau can be hit from the pit"
    );
    let ticks = ticks_in_turn(&start, &o, 1);
    assert!(
        ticks.is_some_and(|t| t < 300),
        "turn 1 lasted {ticks:?} ticks: the bot sent nothing and the turn ran out of time"
    );
    assert_eq!(
        replayed_hash(&start, &o),
        o.hash,
        "the log of this turn does not replay to the same state"
    );
}

/// 绳索那一层有上限，预算盖得住它：预算正好是 [`bot::search_size`] 的时候整层搜得完，
/// 而且在"深坑"那个场景里挑出来的确实是一步绳索。武器表里没有绳索的话，这一层
/// 什么都不加（`search_size` 和关着一样）。
#[test]
fn the_rope_layer_is_bounded_and_fits_its_own_search_size() {
    let plain = seeking();
    let mut cfg = seeking();
    cfg.rope = true;
    let mut st = pit_scene();
    let (with, without) = (bot::search_size(&st, &cfg), bot::search_size(&st, &plain));
    assert!(
        with > without,
        "the rope layer adds nothing to the search -- it is not part of its size"
    );

    cfg.budget = Budget::Nodes(with);
    let (mut sc, mut ev, mut undo) = (
        zeroed_box::<Scratch>(),
        zeroed_box::<EventSink>(),
        zeroed_box::<UndoLog>(),
    );
    let mut out = Vec::new();
    let rep = {
        let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
        decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out)
    };
    assert!(
        !rep.budget_exhausted,
        "a budget equal to the search size still truncated the search"
    );
    assert!(
        rep.nodes <= rep.candidates,
        "the search rolled out {} of a search size of {}",
        rep.nodes,
        rep.candidates
    );
    assert!(
        rep.prelude
            && rep
                .chosen
                .is_some_and(|c| matches!(c.prelude, bot::Prelude::Rope { .. })),
        "the bot did not choose a rope in the pit scene (chose {:?})",
        rep.chosen
    );

    // 没有绳索的武器表：开着也不搜。
    st.weapons.slots[7] = Weapon::DUD;
    assert_eq!(
        bot::search_size(&st, &cfg),
        without,
        "a table without a rope still pays for the rope layer"
    );
}

/// [`bot::search_size`] 也得给荡 + 松手的牌付账：`BotConfig::swings` 关着时少掉的是
/// "每个方向 [`bot::SWINGS`] 张牌、每张一次探路推演 + 落点上的一遍粗网格"，不荡的那几根绳
/// 照旧算在里面。上一条闸抓不住"少算了荡的牌"（2026-12-17 的变异：`rope_probes` 当成
/// 0 张牌，它全绿 —— 上限是松的，深坑那一局实际用的节点比少算之后的上限还少）；
/// 这一条直接比开关前后的两个数。
#[test]
fn search_size_pays_for_the_swing_cards() {
    let st = pit_scene();
    let mut on = seeking();
    on.rope = true;
    let mut off = on;
    off.swings = false;
    let mut bare = off;
    bare.rope = false;
    let (with, without, plain) = (
        bot::search_size(&st, &on),
        bot::search_size(&st, &off),
        bot::search_size(&st, &bare),
    );
    assert!(
        without > plain,
        "the plain ropes add nothing to the search size: {without} vs {plain}"
    );
    assert!(
        with > without,
        "the swing cards add nothing to the search size: {with} vs {without}"
    );
}

/// **数一数被墙封死的位置**：[`driver::reach`] 回答"从这只虫子现在站的地方出发，靠什么
/// 才打得到人"；[`driver::turn_starts`] 把一局里 bot **回合开始**的每次决策这样分一遍类，
/// 再照日志里真的喂进 sim 的帧记下第一步是不是绳索。
///
/// 三个手搭的场景各代表一类。分类**不看 bot 自己带没带绳索** —— 问的是"要是有绳索
/// 呢"：深坑里的那个位置，带着绳的 bot 甩了（`roped`），没带绳的 bot 没法甩，
/// 但两局数出来是同一类。一张随机图的开局是第四类：站着就打得到。
#[test]
fn walled_positions_are_counted_by_what_it_takes_to_reach_anyone() {
    let mut cfg = small(u32::MAX);
    cfg.rope = true;
    assert_eq!(
        driver::reach(&pit_scene(), 0, &cfg),
        driver::Reach::OnlyByRope
    );
    assert_eq!(
        driver::reach(&islet_scene(), 0, &cfg),
        driver::Reach::Nothing
    );
    assert_eq!(
        driver::reach(&wall_scene(WayUp::Ledge), 0, &cfg),
        driver::Reach::ByMoving
    );
    let mut opening = zeroed_box::<State>();
    sim::replay::open(&mut opening, &spec(0x5EED_0001), MAPS[0]);
    // 开局那一刻还没轮到谁（`turn.worm` 是 15）：走一步，到第一只虫子的回合。
    let (mut sc, mut ev) = (zeroed_box::<Scratch>(), zeroed_box::<EventSink>());
    sim::sim_step(&mut opening, &mut sc, &[], &mut ev);
    assert!(opening.turn.accepts_from(0) && !mid_prelude(&opening));
    assert_eq!(
        driver::reach(&opening, 0, &cfg),
        driver::Reach::Standing,
        "the first worm of a random opening cannot hit anyone standing still"
    );

    let bot = |rope: bool| {
        let mut c = seeking();
        c.rope = rope;
        Seat::Bot(c)
    };
    // 只打一个 tick：够记下第一只虫子回合开始的那次决策，下面三局问的都只是它。
    let first = |scene: fn() -> Box<State>, rope: bool| {
        let seats = [bot(rope), Seat::Baseline];
        let o = driver::play_from(scene(), &seats, scene().tick + 1);
        driver::turn_starts(&scene(), &o, &seats)[0]
    };
    assert_eq!(
        first(pit_scene, true),
        driver::TurnStart {
            reach: driver::Reach::OnlyByRope,
            roped: true,
            bridge: None
        },
        "the pit is rope-only, and a bot with a rope throws one"
    );
    assert_eq!(
        first(pit_scene, false),
        driver::TurnStart {
            reach: driver::Reach::OnlyByRope,
            roped: false,
            bridge: None
        },
        "the same pit, counted the same way for a bot without a rope"
    );
    assert_eq!(
        first(|| wall_scene(WayUp::Ledge), true),
        driver::TurnStart {
            reach: driver::Reach::ByMoving,
            roped: false,
            bridge: None
        },
        "behind the wall a jump is enough -- no rope in the first step"
    );
}

/// **只有荡才过得去的位置**：水沟场景（[`gap_scene`]）里不荡的绳把虫子一路拉进水里，
/// 拉着拉着**松手**才落得到对岸（`letting_go_of_the_rope_…`）。[`driver::reach`] 把它
/// 和"甩一根绳就到"的深坑（[`pit_scene`]）分开数：先只探不荡的绳（`rope-only`），
/// 再探荡 + 松手的牌（`swing-only`）—— 深坑第一遍就问到了，水沟要到第二遍；不荡的
/// 那几根两遍里是同一批，所以第二遍才问到的位置只有荡才过得去。
///
/// 合计（[`driver::Walled`]）里两类各记一个数；"第一步真是绳索"那一项（`roped`）在两类
/// 里都记 —— 两类都是"没绳索就到不了"的位置。
#[test]
fn a_position_only_a_swing_and_release_reaches_is_counted_apart_from_rope_only() {
    let mut cfg = seeking();
    cfg.rope = true;
    assert_eq!(
        driver::reach(&pit_scene(), 0, &cfg),
        driver::Reach::OnlyByRope,
        "a plain rope gets out of the pit -- it is not swing-only"
    );
    assert_eq!(
        driver::reach(&gap_scene(), 0, &cfg),
        driver::Reach::OnlyBySwing,
        "the gap is crossed only by letting go of the rope"
    );
    // 带着绳的 bot 在水沟里第一步就是甩绳：分类和它带没带绳索无关，`roped` 才有关。
    let seats = [Seat::Bot(cfg), Seat::Baseline];
    let o = driver::play_from(gap_scene(), &seats, gap_scene().tick + 1);
    assert_eq!(
        driver::turn_starts(&gap_scene(), &o, &seats)[0],
        driver::TurnStart {
            reach: driver::Reach::OnlyBySwing,
            roped: true,
            bridge: None
        },
        "the gap is swing-only, and a bot with a rope throws one first"
    );
    let start = |reach, roped| driver::TurnStart {
        reach,
        roped,
        bridge: None,
    };
    let w = driver::Walled::of(&[
        start(driver::Reach::OnlyBySwing, true),
        start(driver::Reach::OnlyByRope, false),
        start(driver::Reach::Standing, false),
    ]);
    assert_eq!(
        (
            w.decisions,
            w.only_by_rope,
            w.only_by_swing,
            w.roped,
            w.roped_only_by_rope
        ),
        (3, 1, 1, 1, 1)
    );
}

/// [`BotConfig::swings`] 关着时绳索那一层只甩不荡的绳，一张荡 + 松手的牌都不探：水沟场景里
/// bot 一次荡都不选，对岸的敌人照旧一点血都不掉 —— 和加荡之前一样。这是 `reach` 分两遍
/// 问绳索靠的那个开关。
#[test]
fn without_the_swing_cards_the_bot_cannot_cross_the_gap() {
    let mut cfg = seeking();
    cfg.rope = true;
    cfg.swings = false;
    let start = gap_scene();
    let o = driver::play_from(gap_scene(), &[Seat::Bot(cfg), Seat::Baseline], WALL_TICKS);
    assert_eq!(
        o.swings, 0,
        "no swing-and-release prelude may be chosen with the swing cards off"
    );
    assert_eq!(
        damage_in_turn(&start, &o, 1, 1),
        0,
        "without letting go of the rope the first turn cannot reach the far bank"
    );
}

/// **钟摆：按住方向键荡到直绳到不了的岸上**。钩点在落地上方很高处，虫子被拉到半路时按住
/// 方向键 —— 绳长定在那一刻，虫子从静止荡下去、再被按键推着荡过钩点正下方，松手时带着
/// 沿弧的速度往右飞，越过顶篷右头的墙，落在墙那边的柱子顶上（[`pendulum_scene`]）。不荡的
/// 绳和拉着拉着松手都到不了那儿。
///
/// 判据分三半，缺一半这条闸就什么都没验：
///
/// 1. **前提**（牌各走一遍，[`rope_card_landing`]）：不荡的绳、四张拉着拉着松手的牌都落在顶篷
///    顶上（y = 379，墙就在右边）；"按住右 → 荡 40 个 tick 再松手"落在柱子顶上 (705, 331)。
///    关着绳索打一局，B 一点血都不掉。
/// 2. 开着绳索打一局：选中的荡恰好一次、就是这一张牌（`swing_cards` 里只有它记了 1），
///    这一回合 B 掉了血，回合结束时虫子站在柱子顶上，回放一致。
/// 3. [`driver::reach`] 把这个位置归"只有荡才过得去"（[`driver::Reach::OnlyBySwing`]）。
///
/// 把这张牌的松手 tick 改成 72，第 3 半先红（`reach` 变成 `Nothing`）—— 验过。拿掉 B 头上
/// 的顶篷，第 1 半的后一句红（关着绳索 B 掉 100 血）—— 验过；雨檐拿掉几级都不红（见
/// [`pendulum_scene`]）。
#[test]
fn holding_the_key_pumps_the_swing_onto_a_bank_no_straight_rope_reaches() {
    let start = pendulum_scene();
    let lands_on_roof = |release: Option<u16>| {
        rope_card_landing(&start, 896, 0, 0, release).is_some_and(|(_, y)| y == 379)
    };
    for release in [None, Some(12), Some(20), Some(28), Some(36)] {
        assert!(
            lands_on_roof(release),
            "precondition broken: a straight rope released at {release:?} must land on the canopy"
        );
    }
    assert_eq!(
        rope_card_landing(&start, 896, 1, 40, Some(88)),
        Some((705, 331)),
        "holding right for 40 ticks swings the worm onto the post beyond the wall"
    );
    let (start, still) = pendulum_game(false);
    assert_eq!(
        damage_in_turn(&start, &still, 1, 1),
        0,
        "precondition broken: B can be hit from the left bank without a rope"
    );

    let mut cfg = seeking();
    cfg.rope = true;
    assert_eq!(
        driver::reach(&pendulum_scene(), 0, &cfg),
        driver::Reach::OnlyBySwing,
        "the pendulum bank is swing-only"
    );

    let (start, swung) = pendulum_game(true);
    let card = bot::SWINGS
        .iter()
        .position(|&(d, g, r)| d == 1 && g == 40 && r == 88)
        .expect("the hold-right card (grip 40, release 88) is in the table");
    assert_eq!(
        swung.ropes, 1,
        "the bot did not choose exactly one rope prelude"
    );
    assert_eq!(
        swung.swing_cards.iter().sum::<u32>(),
        1,
        "the bot did not choose exactly one swing-and-let-go prelude: {:?}",
        swung.swing_cards
    );
    assert_eq!(
        swung.swing_cards[card], 1,
        "the chosen swing was not the hold-right card: {:?}",
        swung.swing_cards
    );
    assert!(
        damage_in_turn(&start, &swung, 1, 1) > 0,
        "the bot swung onto the post, but B took no damage in that turn"
    );
    let at = worm_at_turn_end(&start, &swung, 1);
    assert!(
        at.is_some_and(|(x, y)| (700..=724).contains(&x) && y == 331),
        "the worm did not end turn 1 standing on the post (x ∈ [700, 724], feet at y = 331): {at:?}"
    );
    assert_eq!(
        replayed_hash(&start, &swung),
        swung.hash,
        "the log of a game with a swing prelude does not replay to the same state"
    );
}

/// **数一数桥位**：[`driver::bridged`] 问的是"在这儿铺一根钢梁，下一回合动一步最好的
/// 那一炮伤多少，比不铺多多少"。
///
/// 深坑里那个位置（[`pit_scene`]）站着、跳、走都打不到（`now == 0`）：头顶铺一根横的钢梁，
/// 后空翻正好落得上，从那儿往右上打的炮从顶棚底下、坑沿上面过去 —— 桥把它打开了。
/// 小岛上那只（[`islet_scene`]）的敌人在碉堡里，钢梁铺得下去、炮还是伤不到人。
/// 钢梁用完了、武器表里没有钢梁，是 `Nothing`：没有桥可搭。合计（[`driver::Bridged`]）
/// 里 `opens` / `double` 两项按 `now` / `after` 分。
#[test]
fn a_girder_opens_a_position_that_walking_cannot() {
    let cfg = small(u32::MAX);
    fn damage(b: driver::Bridge) -> (i32, i32) {
        match b {
            driver::Bridge::Nothing => panic!("no girder could be laid"),
            driver::Bridge::Footing { now, after } => (now, after),
        }
    }
    assert_eq!(
        driver::reach(&pit_scene(), 0, &cfg),
        driver::Reach::OnlyByRope
    );
    let (now, after) = damage(driver::bridged(&pit_scene(), 0, &cfg));
    assert_eq!(now, 0, "nothing hits from the pit floor");
    assert!(
        after > 0,
        "a horizontal girder over the pit is a step the backflip can land on (best shot afterwards: {after})"
    );
    assert_eq!(
        damage(driver::bridged(&islet_scene(), 0, &cfg)),
        (0, 0),
        "the enemy sits in a bunker: no footing changes that"
    );
    // 站着打不到、动一步打得到的位置：不铺时最好的那一炮就是动一步那一炮，桥的账和它比。
    assert!(damage(driver::bridged(&wall_scene(WayUp::Ledge), 0, &cfg)).0 > 0);

    let mut spent = pit_scene();
    spent.girders_used[0] = spent.weapons.get(8).fuse; // 每队的根数写在钢梁的 fuse 里
    assert_eq!(
        driver::bridged(&spent, 0, &cfg),
        driver::Bridge::Nothing,
        "no girder left: nothing to lay"
    );
    let mut none = pit_scene();
    none.weapons.slots[8] = Weapon::DUD;
    none.weapons.slots[9] = Weapon::DUD;
    assert_eq!(
        driver::bridged(&none, 0, &cfg),
        driver::Bridge::Nothing,
        "no girder in the table: nothing to lay"
    );

    // 合计：问过四次桥，一次没铺成；铺成的三次里两次更狠，一次是打开（原本 0），两次狠出
    // 一倍以上。铺了和不铺一样（0 → 0）的那次不算更狠，也不算"狠出一倍"（0 ≥ 2 × 0 成立，
    // 所以 `double` 得自己再看一眼"更狠"）。没问过桥的那次不算进 `decisions`：报告里的
    // `asked` 得真的是问过的次数（`bot_match_bridged_asks_about_every_turn_start_once`）。
    let start = |bridge| driver::TurnStart {
        reach: driver::Reach::Nothing,
        roped: false,
        bridge,
    };
    let b = driver::Bridged::of(&[
        start(Some(driver::Bridge::Footing { now: 0, after: 50 })),
        start(Some(driver::Bridge::Footing { now: 30, after: 70 })),
        start(Some(driver::Bridge::Footing { now: 0, after: 0 })),
        start(Some(driver::Bridge::Nothing)),
        start(None),
    ]);
    assert_eq!(
        (
            b.decisions,
            b.footing,
            b.more,
            b.opens,
            b.double,
            b.best_gain
        ),
        (4, 3, 2, 1, 2, 50)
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

    let plain = BotConfig {
        preludes: false,
        ..BotConfig::default()
    };
    for cfg in [
        small(u32::MAX),
        plain,
        BotConfig::default(),
        BotConfig {
            reply: true,
            ..BotConfig::default()
        },
        // 绳索那一层（默认关）：小网格上和默认网格上各量一次。预算放开 ——
        // 默认预算正好是"前奏 + 站着打"的搜索规模，绳索那一层排在它们后面，
        // 不放开的话它一次都搜不到（见 `README.md`「绳索」）。
        BotConfig {
            rope: true,
            ..small(u32::MAX)
        },
        BotConfig {
            rope: true,
            budget: Budget::Nodes(u32::MAX),
            ..BotConfig::default()
        },
    ] {
        let (mut st, mut sc, mut ev, mut undo) = at_tick(23, Prefill::Zero);
        let mut out = Vec::new();
        let t0 = Instant::now();
        let rep = {
            let mut arena = Arena::new(&mut st, &mut sc, &mut ev, &mut undo, 0);
            decide(&mut arena, &cfg, &mut BotMemory::default(), &mut out)
        };
        let dt = t0.elapsed();
        println!(
            "decide   search={:5}  nodes={:5}  unknown={}  tiles_peak={:3}  best={:?}  \
             prelude={:?}  threat={:?}  {:?}",
            rep.candidates,
            rep.nodes,
            rep.unknown,
            rep.tiles_peak,
            rep.best,
            rep.chosen.map(|c| c.prelude),
            rep.threat,
            dt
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

/// `--foe-preludes off`：对手是同一个 bot，只不先动（开火前不跳、不后空翻、不走）—— 这是
/// 托管房间里"只站着打"的 bot。它和 `--vs old` 不同：`old` 还把位置价值也关了。
/// 这一跑里对手每一局都不该有一次前奏（`preludes` 行括号里 `c1` 那一侧是 0），受测的 bot 照常有。
#[test]
fn bot_match_can_face_a_bot_that_only_stands_and_shoots() {
    let output = std::process::Command::new(env!("CARGO_BIN_EXE_bot-match"))
        .args(["--seeds", "2", "--foe-preludes", "off"])
        .output()
        .expect("bot-match should launch");
    let report = String::from_utf8_lossy(&output.stdout);
    let head = report
        .lines()
        .find(|l| l.starts_with("bot-match "))
        .unwrap_or_else(|| panic!("no bot-match line in the report:\n{report}"));
    assert!(
        head.contains("vs bot(preludes off)"),
        "the opponent should be named: {head}"
    );
    let preludes = report
        .lines()
        .find(|l| l.starts_with("preludes by seat"))
        .unwrap_or_else(|| panic!("no preludes line in the report:\n{report}"));
    // 行尾是对手那一步的数：`preludes by seat  bot 13 / bot(preludes off) 0`
    let foe_moves: u32 = preludes
        .rsplit(' ')
        .next()
        .and_then(|s| s.parse().ok())
        .unwrap_or_else(|| panic!("no foe count at the end of the by-seat line: {preludes}"));
    assert_eq!(foe_moves, 0, "the foe must not prelude at all: {preludes}");
    let own: u32 = preludes
        .split(" / ")
        .next()
        .and_then(|s| s.rsplit(' ').next())
        .and_then(|s| s.parse().ok())
        .unwrap_or_else(|| panic!("no bot count in the by-seat line: {preludes}"));
    assert!(
        own > 0,
        "the bot under test should still prelude: {preludes}"
    );
}
