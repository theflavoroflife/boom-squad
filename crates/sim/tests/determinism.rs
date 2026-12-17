//! 确定性测试 —— M0 验收的核心（OVERVIEW §3.5）。
//!
//! ## 这个文件在测什么
//!
//! 不是"物理算得对"，而是**同样的输入永远得到同样的字节**。
//! 真正的验收矩阵是 4 个目标 × 3 种 `scratch` 预填 = 12 次同录像哈希比对；
//! 这个文件覆盖本地目标上的 3 种预填那一维，剩下的维度由 CI 提供。
//!
//! ## 为什么预填是三种而不是一种
//!
//! `Scratch` 由宿主分配（§3.1b），而不同宿主给出的初值不一样：
//! wazero 的实例池给的是上一局的残留，客户端的堆给的是别的垃圾。
//! 如果 sim 读了自己本次未写入的字节，**这类 bug 能通过"只测 0 填充"的全部 CI，
//! 只在线上偶发不同步**。三种预填是唯一能发现它的机制（要机制，不要纪律）。
//!
//! ## 场景和预填都来自 `sim::golden`，不在本文件里定义
//!
//! 因为矩阵的另外几格（wasm、Linux、arm64）跑的是 `sim-check`，不是
//! `cargo test`。**两边必须是同一份场景和同一份预填**，否则矩阵比的是
//! 两件不同的事。更具体的坑：预填要是各宿主自己写一遍，
//! 漏填 `spans` 的那个宿主会永远通过这项检查 —— 而它本来是来抓漏读的。

use sim::golden::{self, Prefill, PREFILLS};
use sim::input::IntentKind;
use sim::undo::Undo;
use sim::{hash, sim_step, EventKind, EventSink, InputFrame, Scratch, SimSpec, State};

const SEED: u64 = golden::M0_SEED;

/// 一个堆上的 `State`，**内容是上一局的垃圾**（这里是零，但不许依赖）。
///
/// `zeroed_box` 而不是 `Box::new(…)`：`State` 是 530 KB 且 `Copy`
/// （`Pod` 要求），走值语义就是一次 530 KB 的栈拷贝。
fn raw_state() -> Box<State> {
    bytemuck::zeroed_box::<State>()
}

/// 开局好的 `State`：`golden::setup` = `init` + 铺那张测试地图。
///
/// **必须走 `golden::setup`，不是裸 `init`** —— `init` 之后地形是全空气
/// （§4.8：地形生成在确定性边界之外），而一个没有地形的场景里
/// 没有一发炮弹会撞到东西，于是下面那些"真的发生了点什么"的断言
/// 会在一个空世界里愉快地通过。
fn fresh_state() -> Box<State> {
    let mut s = raw_state();
    golden::setup(&mut s);
    s
}

fn buffers() -> (Box<State>, Box<Scratch>, Box<EventSink>) {
    (
        fresh_state(),
        bytemuck::zeroed_box::<Scratch>(),
        Box::<EventSink>::default(),
    )
}

fn make_scratch(p: Prefill) -> Box<Scratch> {
    let mut s = bytemuck::zeroed_box::<Scratch>();
    golden::fill_scratch(&mut s, p);
    s
}

/// 本文件里额外做的那几件事需要逐 tick 的控制权，所以保留一个
/// 本地的切片驱动。它和 `golden::run` 必须给出同一个结果 ——
/// `stepping_in_two_halves_equals_stepping_straight_through` 验的就是这个。
fn feed(st: &mut State, scratch: &mut Scratch, ev: &mut EventSink, t: u32) -> u32 {
    let start = golden::M0_SCRIPT.iter().position(|f| f.tick == t);
    let slice = match start {
        Some(i) => {
            let mut j = i;
            while j < golden::M0_SCRIPT.len() && golden::M0_SCRIPT[j].tick == t {
                j += 1;
            }
            &golden::M0_SCRIPT[i..j]
        }
        None => &[][..],
    };
    ev.clear();
    sim_step(st, scratch, slice, ev);
    slice.len() as u32
}

/// 跑完整段录像，返回最终状态哈希和分段哈希。
fn run(ticks: u32, p: Prefill) -> (u64, [u64; hash::SEGMENTS]) {
    let (mut st, mut scratch, mut ev) = buffers();
    golden::fill_scratch(&mut scratch, p);
    golden::run(&mut st, &mut scratch, &mut ev, ticks);
    (hash::hash_state(&st), hash::hash_segments(&st))
}

// ── 核心：三种预填必须同哈希 ─────────────────────────────────────

#[test]
fn scratch_prefill_does_not_affect_the_result() {
    let base = run(golden::M0_TICKS, Prefill::Zero);
    for p in PREFILLS {
        let got = run(golden::M0_TICKS, p);
        assert_eq!(
            got.0, base.0,
            "prefill {p:?} changed the result: sim read scratch bytes it never wrote"
        );
        assert_eq!(
            got.1, base.1,
            "prefill {p:?} disagrees on the segment hashes"
        );
    }
}

// ── 纯函数性 ────────────────────────────────────────────────────

#[test]
fn same_inputs_give_identical_bytes() {
    assert_eq!(
        run(golden::M0_TICKS, Prefill::Zero),
        run(golden::M0_TICKS, Prefill::Zero)
    );
}

#[test]
fn same_seed_gives_same_initial_state() {
    let mut a = raw_state();
    a.init(&SimSpec::m0_default(SEED));
    let mut b = raw_state();
    b.init(&SimSpec::m0_default(SEED));
    assert_eq!(hash::hash_state(&a), hash::hash_state(&b));

    let mut c = raw_state();
    c.init(&SimSpec::m0_default(SEED + 1));
    assert_ne!(
        hash::hash_state(&a),
        hash::hash_state(&c),
        "a different seed must give a different state, else the seed is decoration"
    );
}

/// `State::init` 必须写满**每一个**字段。
///
/// 这是整个 M1 里最容易悄悄破掉的一条：`State` 的内存由宿主给
/// （§3.1b），里面可以是上一局的残留。漏写一个字段，
/// 症状是「wazero 实例池复用之后偶发不同步」—— 和 `Scratch`
/// 那条不变量同一个形状的 bug，只是出在 `State` 上。
///
/// 做法：一块全 `0xFF` 的内存和一块全 `0x00` 的内存，各自 `init`，
/// 哈希必须相同。地形 512 KB 全在这个检查的覆盖面里。
#[test]
fn init_is_independent_of_prior_contents() {
    let spec = SimSpec::m0_default(SEED);

    let mut zeros = raw_state();
    zeros.init(&spec);

    let mut ones = raw_state();
    for b in bytemuck::bytes_of_mut(&mut *ones).iter_mut() {
        *b = 0xFF;
    }
    ones.init(&spec);

    assert_eq!(
        hash::hash_state(&zeros),
        hash::hash_state(&ones),
        "State::init left some field unwritten: it inherited bytes from the host"
    );
    assert_eq!(
        hash::hash_segments(&zeros),
        hash::hash_segments(&ones),
        "segments disagree — the unwritten field is in the segment that differs"
    );
}

#[test]
fn stepping_in_two_halves_equals_stepping_straight_through() {
    // sim 没有"帧"的概念，只有 tick（§3.6）。宿主怎么切分调用都一样。
    let straight = run(golden::M0_TICKS, Prefill::Zero);

    let (mut st, _, mut ev) = buffers();
    let mut scratch = make_scratch(Prefill::Prng);
    for t in 0..golden::M0_TICKS {
        // 中途换一块预填不同的 scratch：合法，因为 sim 不跨 tick 依赖它。
        if t == golden::M0_TICKS / 2 {
            scratch = make_scratch(Prefill::Ones);
        }
        feed(&mut st, &mut scratch, &mut ev, t);
    }
    assert_eq!(hash::hash_state(&st), straight.0);
}

// ── 这段录像真的发生了点什么 ─────────────────────────────────────
//
// 一个永远通过的测试和没有测试是一回事（§14 的证伪闸）。
// 所以要先证明上面那些哈希不是在比对"什么都没发生"。

#[test]
fn the_script_actually_does_something() {
    let (mut st, _, mut ev) = buffers();
    let mut scratch = make_scratch(Prefill::Zero);

    let empty = hash::hash_state(&st);
    let mut fed = 0u32;
    let mut terminations = 0u32;
    let mut ropes = 0u32;
    let mut carves = 0u32;
    let mut turns = 0u32;
    let mut damaged = 0u32;

    // 跑到 2000 而不是 M0_TICKS：最后一发要有时间飞出地图，而且超时换手
    // 在 M0_TICKS 之后还要再转几圈 —— 这条测试顺带是
    // `turn_advances_eventually` 那条不变量的长程检查。
    for t in 0..2000 {
        fed += feed(&mut st, &mut scratch, &mut ev, t);
        for e in ev.as_slice() {
            // 非法 `kind` 在这里是测试自己的 bug，所以 unwrap。
            let k = EventKind::from_u8(e.kind).expect("sim emitted an unknown event kind");
            if k.terminates_projectile() {
                terminations += 1;
            }
            match k {
                EventKind::TerrainCarved => carves += 1,
                EventKind::TurnBegan => turns += 1,
                EventKind::WormDamaged => damaged += 1,
                EventKind::RopeAttached => ropes += 1,
                _ => {}
            }
        }
        assert_eq!(
            ev.dropped, 0,
            "the event buffer should never overflow in M0"
        );
    }

    assert_eq!(
        fed,
        golden::M0_SCRIPT.len() as u32,
        "not every scripted input was fed in"
    );

    // 每发炮弹恰好一个终结事件，每次钩住恰好一根绳。少了说明有炮弹卡在
    // 空中、或者绳索甩了个空，多了说明同一发被终结了两次。
    //
    // **数的是终结事件，不是事件总数**：M1 起一次 `Impact` 后面还跟一个
    // `TerrainCarved`，拿总数去比会把"挖了几个洞"算进"打了几发"。
    //
    // 发射数从剧本里**数出来**，而不是 `M0_SCRIPT.len()`：M2 的剧本里
    // 大部分输入（走、瞄、选、结束回合）不产生炮弹。写死一个数字的话，
    // 哪天往剧本里加一条走路输入，这条会以"炮弹少了一发"的样子变红。
    //
    // 绳索的那一条 `Fire` 不产生炮弹，它的回执是 `RopeAttached`；钢梁的那一条
    // 也不产生炮弹，它的回执是 `girders_used` 加一 —— 所以配对的写法是
    // "终结 + 钩住 + 铺下的钢梁 == Fire"。甩了没钩住、或者钢梁没铺下去的话
    // 两边都对不上，这条照样红：落空在哈希上和没甩一样稳定（`README`「绳索」）。
    let fires = golden::M0_SCRIPT
        .iter()
        .filter(|f| f.kind() == Some(IntentKind::Fire))
        .count() as u32;
    assert!(fires >= 3, "剧本里至少要有三发，否则三条终结路径凑不齐");
    let girders: u32 = st.girders_used.iter().map(|&n| n as u32).sum();
    assert_eq!(
        terminations + ropes + girders,
        fires,
        "termination events + ropes attached + girders placed != Fire inputs (a projectile is stuck, one died twice, the rope missed, or the girder was refused)"
    );

    // 配对检查：这个场景必须真的挖到土，否则 M1 的那半边代码没被跑到。
    assert!(
        carves > 0,
        "nothing carved terrain in 2000 ticks: the M1 path never ran"
    );
    // 同上，对 M2：回合真的在转，而且真的有虫子掉了血。
    // 一个**从不换手**的场景的哈希和一个好场景的哈希一样稳定。
    // 剧本跨七个回合（2026-12-17 加了铺钢梁的回合 7），2000 tick 里至少要把
    // 这七个都开出来 —— 原来拿 `M0_SCRIPT.len() / 2` 当下限，输入条数一多它就
    // 不再表达"剧本的每个回合都发生了"。
    const SCRIPTED_TURNS: u32 = 7;
    assert!(
        turns >= SCRIPTED_TURNS,
        "only {turns} turns in 2000 ticks: the turn machine stalled"
    );
    assert!(
        damaged > 0,
        "nobody ever took damage: the M2 path never ran"
    );

    assert_ne!(
        hash::hash_state(&st),
        empty,
        "state is unchanged after 2000 ticks"
    );
    assert_eq!(st.tick, 2000);
}

/// `kind` 字节的编号是**跨目标、跨语言的线格式**，所以它在这里被钉住。
///
/// 三件事：编号连续、名字和变体名一致、范围的两头之外都是 `None`。
///
/// ## 为什么值得一条测试
///
/// 因为每个宿主都有一份**手抄**的 kind 表（Go 那边是 `const` + `switch`，
/// C# 那边会是 `enum`），而我抄 M2 那五个的时候就抄错了一次：把 5..9 当成
/// 回合在前、伤害在后。那次抄错**通过了所有检查** —— 数字全合法，计数全对，
/// 只有 `kinds` 那一行的标签是错的，于是"打中六个人"被打印成"换了六次手"。
///
/// 一条读起来很正常的日志比没有日志更坏。宿主侧的闸是
/// `sim_event_kind_name` + `wazero-ffi::checkKinds`；这一条是 sim 侧的另一半：
/// 它保证那个名字表本身没有空洞。
#[test]
fn event_kind_numbering_is_the_wire_format() {
    // 1..=9 连续且名字非空。`name()` 没有通配臂，所以加一个变体是编译错误 ——
    // 这条测试管的是**编号**，不是穷尽性。
    let mut k = 1u8;
    let mut names: Vec<&'static str> = Vec::new();
    while let Some(kind) = EventKind::from_u8(k) {
        assert_eq!(kind as u8, k, "EventKind::from_u8({k}) 给回了另一个判别式");
        let n = kind.name();
        assert!(!n.is_empty(), "kind {k} 没有名字");
        assert!(
            n.is_ascii(),
            "kind {k} 的名字不是 ASCII —— 宿主按字节比对它"
        );
        assert!(!names.contains(&n), "名字 {n} 被两个 kind 用了");
        names.push(n);
        k += 1;
    }

    // 0 不是 kind（`Event` 清零之后的那个字节），范围之外也不是。
    assert_eq!(EventKind::from_u8(0), None, "0 必须不是一个合法 kind");
    assert_eq!(EventKind::from_u8(k), None);
    assert_eq!(EventKind::from_u8(u8::MAX), None);

    // 这个数字是 Go/C# 宿主里 `evMax` 的对侧。加事件类型时它会变，
    // 而它变了就该去改宿主 —— 这正是要的那次红。
    assert_eq!(k - 1, 10, "事件类型的数量变了：宿主侧的 kind 表要跟着改");

    // 抄错顺序的那次，错的就是这四个的相对位置。先伤害，再回合 ——
    // 因为壳收到死亡要播动画，而那件事发生在回合结束之前。
    assert_eq!(EventKind::WormDamaged as u8, 5);
    assert_eq!(EventKind::WormDied as u8, 6);
    assert_eq!(EventKind::TurnBegan as u8, 7);
    assert_eq!(EventKind::TurnEnded as u8, 8);
}

#[test]
fn projectiles_eventually_all_terminate() {
    // 没有永远飞着的炮弹：要么撞地，要么出界，要么被子步闸掐掉。
    let (mut st, _, mut ev) = buffers();
    let mut scratch = make_scratch(Prefill::Zero);

    for t in 0..2000 {
        feed(&mut st, &mut scratch, &mut ev, t);
    }
    assert_eq!(
        st.proj_count, 0,
        "{} projectiles still airborne after 2000 ticks",
        st.proj_count
    );
    assert!(st.projectiles.iter().all(|p| p.alive == 0));
}

// ── 槽位耗尽的规则是写下来的，所以两边一致（§4.7） ───────────────

/// 槽位耗尽时**多出来的那些被丢掉**，而且两边丢得一样。
///
/// ## 为什么它不经过回合状态机
///
/// 因为经过不了：M2 的规则是一个回合一发（`Turn::fired`），所以
/// "一个 tick 里 400 发"在剧本里**无法表达**。
///
/// 这不代表槽位耗尽不会发生 —— 子母弹、霰弹、连环爆都会一次要很多个
/// 槽位（§16.4 的 `effects`）。规则在今天就写下来并测掉，比等到第一把
/// 散射武器把它撞出来好：那时候的症状是"人多的时候偶发不同步"。
#[test]
fn slot_exhaustion_drops_silently_and_identically() {
    use sim::fx::{Fx, Vec2};

    let mut a = fresh_state();
    let mut b = fresh_state();
    let mut sa = make_scratch(Prefill::Zero);
    let mut sb = make_scratch(Prefill::Prng);
    let mut ev = EventSink::default();

    // 直接往两份状态里塞 400 发，超过 MAX_PROJECTILES = 256。
    // 同一个函数、同一组参数，于是"接受了几发"是规则的产物，不是巧合。
    let mut accepted = [0u32; 2];
    for (st, n) in [&mut a, &mut b].into_iter().zip(accepted.iter_mut()) {
        for i in 0..400u32 {
            let pos = Vec2::new(Fx::from_int(96), Fx::from_int(64));
            let vel = Vec2::new(Fx::from_int(1), Fx::from_int(i as i32 % 3));
            if st.spawn_projectile(pos, vel, 0, 0) {
                *n += 1;
            }
        }
    }
    assert_eq!(
        accepted,
        [sim::state::MAX_PROJECTILES as u32; 2],
        "slot exhaustion must accept exactly MAX_PROJECTILES and drop the rest"
    );

    // 再跑一段，让那 256 发各自走完终结路径 —— 耗尽之后的状态也要一致，
    // 不只是耗尽的那一刻。
    for _ in 0..300 {
        ev.clear();
        sim_step(&mut a, &mut sa, &[], &mut ev);
        ev.clear();
        sim_step(&mut b, &mut sb, &[], &mut ev);
    }

    assert_eq!(hash::hash_state(&a), hash::hash_state(&b));
    assert_eq!(a.proj_count, 0, "256 发全都该终结掉了");
}

// ── 非法输入不 panic（§5.4：Pod 转换安全，语义校验显式） ──────────

#[test]
fn garbage_input_bytes_do_not_panic() {
    let mut st = fresh_state();
    let mut scratch = make_scratch(Prefill::Prng);
    let mut ev = EventSink::default();

    let mut rng = sim::rng::Rng::new(1);
    for t in 0..500u32 {
        let junk: Vec<InputFrame> = (0..4)
            .map(|_| {
                let r = rng.next_u64();
                InputFrame {
                    tick: t,
                    angle: r as u16,
                    power: (r >> 16) as u16,
                    x: (r >> 32) as i16,
                    y: (r >> 48) as i16,
                    weapon: rng.next_u32() as u16,
                    // kind 包含大量非法值 —— 必须被忽略，不是被 panic
                    kind: rng.next_u32() as u8,
                    // slot 也是垃圾：它是服务端填的字段（§5.4），而
                    // "一个乱填的席位能不能动别人的虫子"正是 `accepts_from`
                    // 要挡住的事。全填 0 的话这条测试只覆盖了队 0。
                    slot: rng.next_u32() as u8,
                    _pad: [0; 4],
                }
            })
            .collect();
        ev.clear();
        sim_step(&mut st, &mut scratch, &junk, &mut ev);
    }
    // 跑到这里没 panic 就是通过。顺带确认它没把自己锁死。
    assert_eq!(st.tick, 500);
}

// ── 第一份 golden 录像 ──────────────────────────────────────────
//
// 上面的测试证明"同一次构建内部自洽"。这一条证明的是**跨时间自洽**：
// 今天的 sim 和昨天的 sim 对同一段输入给出同一个字节序列。
//
// 它会在任何改变物理行为的提交上变红 —— 这是**特性，不是麻烦**。
// 变红时要做的是确认"这次行为变化是有意的"，然后改 `sim::golden::M0_HASH`。
// 真实的 golden 录像在 §17.7 是永久保留的资产；这是它的第一行。
//
// 期望值住在 `sim::golden` 里而不是这里，这样 wasm / Linux / arm64 那几格
// 也能**自己**判断对不对 —— 它们跑的是 `sim-check`，不是 `cargo test`。

#[test]
fn golden_replay_matches() {
    let (h, _) = run(golden::M0_TICKS, Prefill::Zero);
    assert_eq!(
        h,
        golden::M0_HASH,
        "physics behaviour changed. If intended, the new hash is {h:#018x}"
    );
}

#[test]
fn golden_self_check_agrees_with_the_test() {
    // `sim::golden::self_check` 是宿主用的入口（不 panic，返回 Result）。
    // 它和上面那条测试必须是同一个判断 —— 否则矩阵里原生那格和 wasm 那格
    // 问的是两个不同的问题。
    let (mut st, mut scratch, mut ev) = buffers();
    golden::fill_scratch(&mut scratch, Prefill::Zero);
    assert_eq!(
        golden::self_check(&mut st, &mut scratch, &mut ev),
        Ok(golden::M0_HASH)
    );
}

#[test]
fn golden_script_covers_every_termination_path() {
    // 证伪闸：场景必须真的碰到那几条终结路径，否则"终结事件数 == 发射数"
    // 这条断言可以在一条都没走到的情况下通过。
    let (mut st, _, mut ev) = buffers();
    let mut scratch = make_scratch(Prefill::Zero);
    // 索引 = EventKind 的数值，最大是 GameOver = 9。
    let mut seen = [false; 10];

    for t in 0..2000 {
        feed(&mut st, &mut scratch, &mut ev, t);
        for e in ev.as_slice() {
            if (e.kind as usize) < seen.len() {
                seen[e.kind as usize] = true;
            }
        }
    }
    assert!(
        seen[EventKind::Impact as usize],
        "the scenario never hits terrain"
    );
    assert!(
        seen[EventKind::OutOfBounds as usize],
        "the scenario never leaves the world bounds"
    );
    assert!(
        seen[EventKind::TerrainCarved as usize],
        "the scenario never carves terrain: the M1 path is untested by the golden replay"
    );
    // M2 的那几条：回合真的在转，而且真的有虫子掉血。
    // 这四条是矩阵对 M2 的全部覆盖 —— 12 格只跑这个场景。
    assert!(
        seen[EventKind::TurnBegan as usize] && seen[EventKind::TurnEnded as usize],
        "the scenario never changes turns: the M2 path is untested by the golden replay"
    );
    assert!(
        seen[EventKind::WormDamaged as usize],
        "nobody takes damage in the scenario: damage is untested by the golden replay"
    );
    // SubstepLimit 不该在这个场景里触发 —— 它是异常参数的闸。
    assert!(
        !seen[EventKind::SubstepLimit as usize],
        "a normal scenario tripped the substep gate: some shot has an absurd speed"
    );
    // GameOver 同理：没有人该在这个剧本里被打死。它要是亮了，说明伤害
    // 数值被调高到了"一发带走一只"，而那会让剧本提前停住 —— 后面几个
    // 回合的覆盖就在所有测试全绿的情况下消失了。
    assert!(
        !seen[EventKind::WormDied as usize] && !seen[EventKind::GameOver as usize],
        "somebody died in the scenario: the remaining turns stopped being covered"
    );
}

// ── 布局契约 ────────────────────────────────────────────────────

#[test]
fn wire_sizes_are_what_the_docs_claim() {
    // §5.1/§4.10 反复引用"输入 20 字节，所以地形的网络开销是 0"。
    assert_eq!(std::mem::size_of::<InputFrame>(), 20);
    // 24，不是 M1 的 16：M2 往开局契约里加了 `turn_ticks` 和三个席位字段。
    // `SimSpec` 过 FFI（`sim_init` 收一个指针），所以宿主那边有一份镜像 ——
    // 这个数字变了而 Go 那边没跟上的症状是"开局参数全是垃圾"。
    assert_eq!(std::mem::size_of::<SimSpec>(), 24);
    assert_eq!(std::mem::size_of::<Scratch>(), 131_080);
    // 地形是 512 KB，而**它不过网** —— 过网的还是那 20 字节一帧的输入。
    assert_eq!(std::mem::size_of::<sim::Terrain>(), 512 * 1024);
}

#[test]
fn state_has_no_implicit_padding() {
    // Pod 的 derive 已经保证了，这条是人类可读的二次确认：
    // 填充字节的内容未定义 → 会毒化哈希。
    //
    // `Terrain` 的对齐是 1，而它是最后一个字段 —— 这两件事合起来才让
    // 这个等式成立（见 `state.rs` 里字段顺序的注释）。
    //
    // 等式要**逐字段**写出来，不是 `size_of::<State>() == 531_248`：
    // 后者在加字段的时候会以"数字对不上"的样子变红，而这里会以
    // "你加的那个字段不在等式里"的样子变红 —— 后者直接指向该做什么。
    assert_eq!(
        std::mem::size_of::<State>(),
        std::mem::size_of::<sim::rng::Rng>()
            // tick, proj_count, gravity, wind, wind_max, turn_ticks
            + 4 * 6
            + std::mem::size_of::<sim::turn::Turn>()
            + std::mem::size_of::<sim::weapon::WeaponTable>()
            + std::mem::size_of::<sim::rules::Rules>()
            + std::mem::size_of::<sim::worm::Worm>() * sim::worm::MAX_WORMS
            + std::mem::size_of::<sim::state::Projectile>() * sim::state::MAX_PROJECTILES
            // water
            + 4
            // rope_anchor + rope_len
            + std::mem::size_of::<sim::fx::Vec2>()
            // rope_len
            + 4
            // girders_used
            + 2 * sim::worm::MAX_TEAMS
            + sim::state::RESERVED_BYTES
            + std::mem::size_of::<sim::Terrain>()
    );
}

#[test]
fn segments_cover_state_exactly() {
    // 分段哈希是不同步定位工具（§3.5b）。它要是漏了一段，
    // 那一段里的分歧就永远定位不到 —— 而工具本身仍然是绿的。
    let b = hash::SEGMENT_BOUNDS;
    assert_eq!(b[0], 0);
    assert_eq!(b[b.len() - 1], std::mem::size_of::<State>());
    for w in b.windows(2) {
        assert!(
            w[0] < w[1],
            "segment bounds are not strictly increasing: {b:?}"
        );
    }
    assert_eq!(hash::SEGMENT_NAMES.len(), hash::SEGMENTS);
}

#[test]
fn hash_is_sensitive_to_every_byte_of_state() {
    // 配对检查：**去掉机制它必须变红**（§14）。
    // 如果哈希漏掉了 State 尾部，改最后一发炮弹就不会改哈希。
    //
    // 每一项都重新 `fresh_state()`，不是 `let mut m = base`：
    // 后者是一次 530 KB 的隐式拷贝（`State` 是 `Copy`）。
    let h0 = hash::hash_state(&fresh_state());

    let mut m = fresh_state();
    m.projectiles[sim::state::MAX_PROJECTILES - 1].fuse = 1;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover the last projectile slot"
    );

    let mut m = fresh_state();
    m.rng = sim::rng::Rng::new(2);
    assert_ne!(hash::hash_state(&m), h0, "the hash does not cover rng");

    let mut m = fresh_state();
    m.wind = sim::fx::Fx::EPS;
    assert_ne!(hash::hash_state(&m), h0, "the hash does not cover wind");

    // M2 加的四段。每一段都单独试一遍而不是"改一个字段就够了"：
    // 分段哈希的边界算错一段，错的那一段就整段不在哈希里 ——
    // 而其余各段照样让 `hash_state` 变化，于是只试一个字段的检查是绿的。
    let mut m = fresh_state();
    m.worms[sim::worm::MAX_WORMS - 1].hp ^= 1;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover the last worm slot"
    );

    let mut m = fresh_state();
    m.turn.aim ^= 1;
    assert_ne!(hash::hash_state(&m), h0, "the hash does not cover the turn");

    // 武器表进哈希是"内容不一致 = 第 0 tick 哈希不一致"那条机制的**全部**
    // 实现（见 `weapon.rs` 的模块头）。它漏了，那条机制就只是一句注释。
    let mut m = fresh_state();
    m.weapons.slots[sim::weapon::MAX_WEAPONS - 1].damage = 1;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover the weapon table: a content mismatch would desync silently"
    );

    // `reserved` 是 §16.4 的那块预留。它**现在**恒为 0，所以这条测的不是
    // 今天的行为，而是"哪天往里写东西的那天，矩阵不需要任何改动就覆盖了它"。
    let mut m = fresh_state();
    m.reserved[sim::state::RESERVED_BYTES - 1] = 1;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover the reserved block: the §16.4 hook is decoration"
    );

    // 绳索的钩点和绳长是第二版从 `reserved` 里拿的 12 个字节：它们决定荡的轨迹，
    // 漏掉的话两只虫子会在同一根绳上荡出两个不同的地方。
    let mut m = fresh_state();
    m.rope_anchor.x = sim::fx::Fx::EPS;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover rope_anchor"
    );
    let mut m = fresh_state();
    m.rope_len = sim::fx::Fx::EPS;
    assert_ne!(hash::hash_state(&m), h0, "the hash does not cover rope_len");

    // 地形是 State 里最后、也最大的一块。它要是没进哈希，
    // 整个 M1 就在确定性检查之外 —— 挖洞挖出分歧也不会有人知道。
    let mut m = fresh_state();
    m.terrain.carve_circle(500, 400, 8, 4, 255, &mut Undo::Off);
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover terrain: M1 is outside the determinism check"
    );

    // 连最后一格也要在里面（哈希的切片边界算错一个字节就会漏掉它）。
    let mut m = fresh_state();
    let last = m.terrain.cells.len() - 1;
    m.terrain.cells[last] ^= 0xFF;
    assert_ne!(
        hash::hash_state(&m),
        h0,
        "the hash does not cover the very last terrain cell"
    );
}
