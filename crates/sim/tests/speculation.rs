//! 投机 + 回滚（`sim::undo`，OVERVIEW §8.2 ③ / §16.4）。
//!
//! 要证的那句话：**投机过的 golden，终局哈希仍然等于 `M0_HASH`，
//! 而且中途每一个 tick 的 `State` 和没有投机的那一跑逐字节相同。**
//!
//! ## 一条"逐字节"和一条"真的发生了点什么"必须成对
//!
//! 「回滚之后字节没变」单独是一条**很容易假绿**的断言：一个 `begin`
//! 什么都不做、投机段也什么都不碰的实现照样通过。所以每一条逐字节的
//! 断言旁边都有一个计数器断言（投机段**真的**挖了地、**真的**扣了血），
//! 外加一条配对验证（把 `rollback` 换成 `end`，哈希**必须**变）。
//!
//! ## 为什么这些辅助函数和 `determinism.rs` 里的长得一样
//!
//! 因为 Rust 的每个集成测试文件是一个独立 crate，`determinism.rs` 里的
//! `fresh_state` / `feed` 导不过来。它们是**同一段代码的两份**，而这件事
//! 的风险很低：两份都只是「开局 + 喂剧本」，对不上的症状是这个文件里
//! 的断言全红，不是静默地验了别的东西。

use sim::golden::{self, Prefill};
use sim::state::MAX_PROJECTILES;
use sim::terrain::{TH, TW};
use sim::undo::{HEAD_BYTES, TILE, TILE_COUNT};
use sim::worm::MAX_WORMS;
use sim::{
    hash, sim_step, sim_step_speculative, EventKind, EventSink, InputFrame, Scratch, State,
    UndoLog, Vec2,
};

/// 堆上的 `State`，内容是上一局的垃圾（这里是零，但不许依赖）。
fn raw_state() -> Box<State> {
    bytemuck::zeroed_box::<State>()
}

/// 开局好的 `State`。**必须走 `golden::setup`**：裸 `init` 之后地形是
/// 全空气，而一个没有地形的世界里没有一发炮弹挖得到东西，于是下面
/// 那些「真的挖到了」的断言会在一个空世界里愉快地通过。
fn fresh_state() -> Box<State> {
    let mut s = raw_state();
    golden::setup(&mut s);
    s
}

fn log() -> Box<UndoLog> {
    bytemuck::zeroed_box::<UndoLog>()
}

/// 敌意预填的日志：全 `0xFF`。
///
/// 和 `golden::fill_scratch` 同一条理由 —— 一块全零的缓冲和一块
/// "sim 自己写满了的"缓冲长得一样。
fn hostile_log() -> Box<UndoLog> {
    let mut l = log();
    for b in bytemuck::bytes_of_mut(&mut *l).iter_mut() {
        *b = 0xFF;
    }
    // `end()` 把状态机那三个字段（`active` / `tiles_saved` / `dirty`）
    // 归零，留下 `head` 和 `shadow` 的 531 KB 垃圾 —— 那才是这里想要的
    // 敌意：**内容**是垃圾，而不是"状态机被预填成了投机中"。
    // 后者是宿主的责任（`begin` 之前那块缓冲的 `active` 必须是 0），
    // 由 `begin_twice_is_refused` 从另一头覆盖。
    l.end();
    l
}

/// golden 剧本里这一 tick 的输入，然后 step 一次。
fn feed(st: &mut State, scratch: &mut Scratch, ev: &mut EventSink, t: u32) {
    let slice = script_at(t);
    ev.clear();
    sim_step(st, scratch, slice, ev);
}

fn script_at(t: u32) -> &'static [InputFrame] {
    match golden::M0_SCRIPT.iter().position(|f| f.tick == t) {
        Some(i) => {
            let mut j = i;
            while j < golden::M0_SCRIPT.len() && golden::M0_SCRIPT[j].tick == t {
                j += 1;
            }
            &golden::M0_SCRIPT[i..j]
        }
        None => &[][..],
    }
}

/// 投机段里干的事：**在一只活虫身上空爆一发**，于是地形真的被挖、
/// 血真的被扣，然后继续 step 几个 tick 让掉落和换手也跑起来。
///
/// 返回 `(挖洞事件数, 掉血事件数)` —— 这两个数就是「这条绕道真的发生了」
/// 的证据。它们是 0 的话，这个文件里每一条逐字节断言都一文不值。
///
/// 注意 `spawn_projectile` 在 `begin` **之后**：它改的是 `State` 的
/// 非地形头，而头是 `begin` 无条件整块拷下来的，所以它也在回滚范围内。
fn detour(
    st: &mut State,
    scratch: &mut Scratch,
    ev: &mut EventSink,
    undo: &mut UndoLog,
    ticks: u32,
) -> (u32, u32) {
    let slot = (0..MAX_WORMS)
        .find(|&i| st.worms[i].alive != 0)
        .expect("golden 场景里总该有一只活虫");
    let pos = st.worms[slot].centre_fx();
    // fuse = 1 → 下一 tick 原地空爆。武器 0（火箭）的 blast_r 是 24，
    // 所以这一发真的会在虫子脚下的实体地形里挖一个 49×49 的洞。
    assert!(
        st.spawn_projectile(pos, Vec2::ZERO, 0, 1),
        "抛射物槽位满了 —— 这条绕道会变成空转"
    );

    let mut carved = 0;
    let mut damaged = 0;
    for _ in 0..ticks {
        ev.clear();
        sim_step_speculative(st, scratch, &[], ev, undo);
        for e in ev.as_slice() {
            match EventKind::from_u8(e.kind) {
                Some(EventKind::TerrainCarved) => carved += 1,
                Some(EventKind::WormDamaged) => damaged += 1,
                _ => {}
            }
        }
    }
    (carved, damaged)
}

/// golden，但在第 `at` 个 tick 之前插一次绕道。`commit` 为真时用 `end`
/// 提交而不是 `rollback` —— 那是配对验证用的那一跑。
///
/// **只插一次**，不是每 N tick 插一次。理由是配对要**可比**：提交掉的
/// 那一发真的会把虫子炸死，于是从那一刻起两跑的局面不同，后面每一次
/// 绕道做的事也就不同，两边的计数器没法拿来互相验。插一次的话，两跑在
/// 绕道之前逐字节相同、绕道本身逐字节相同，**区别只有收场那一下**。
///
/// 返回 `(终局哈希, 挖洞事件数, 掉血事件数)`。
fn run_with_one_detour(at: u32, spec_ticks: u32, commit: bool) -> (u64, u32, u32) {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    golden::fill_scratch(&mut scratch, Prefill::Prng);
    let mut ev = EventSink::default();
    let mut undo = hostile_log();

    let mut carved = 0;
    let mut damaged = 0;
    for t in 0..golden::M0_TICKS {
        if t == at {
            assert!(undo.begin(&st), "begin 被拒了，但这里没有在投机中");
            let (c, d) = detour(&mut st, &mut scratch, &mut ev, &mut undo, spec_ticks);
            carved += c;
            damaged += d;
            if commit {
                assert!(undo.end());
            } else {
                assert!(undo.rollback(&mut st));
            }
        }
        feed(&mut st, &mut scratch, &mut ev, t);
    }
    (hash::hash_state(&st), carved, damaged)
}

// ── 前提：`terrain` 是 `State` 的尾巴 ────────────────────────────

/// 整个「头部无条件整块拷贝」的正确性压在这一条上：`State` 的前
/// `HEAD_BYTES` 个字节**恰好**是非地形的那一段。
///
/// 它钉的是 `state.rs` 里的字段顺序 —— 把 `terrain` 往上挪一格不会让
/// `Pod` derive 报错（地形对齐 1，挪到最前面照样零填充），但会让撤销
/// 日志静默地还原错一半 `State`。
#[test]
fn terrain_is_the_tail_of_state() {
    let mut st = raw_state();
    for b in bytemuck::bytes_of_mut(&mut *st).iter_mut() {
        *b = 0xAA;
    }
    st.terrain.clear();

    let bytes = bytemuck::bytes_of(&*st);
    assert!(
        bytes[..HEAD_BYTES].iter().all(|&b| b == 0xAA),
        "`terrain.clear()` 动到了地形之前的字节 —— terrain 不在 State 末尾"
    );
    assert!(
        bytes[HEAD_BYTES..].iter().all(|&b| b == 0),
        "State 的尾部不全是地形 —— HEAD_BYTES 算错了"
    );
    assert_eq!(bytes.len() - HEAD_BYTES, TW * TH);
}

// ── 主闸 ────────────────────────────────────────────────────────

/// 每 25 tick 投机 8 tick 再回滚，整个 golden 跑完，**终局哈希仍是
/// `M0_HASH`**，而且每一次回滚之后都和投机前逐字节相同。
///
/// 逐字节的参照是**宿主侧的一份完整快照**，而不是"另跑一遍 golden 的
/// 同一 tick"：900 份 531 KB 放不下，而一份快照拿到的是同一句话 ——
/// 回滚之后的 531,248 字节等于 `begin` 之前的 531,248 字节。
/// 「整局没被带偏」那一半由终局哈希等于 `M0_HASH` 管。
#[test]
fn speculation_preserves_golden() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    golden::fill_scratch(&mut scratch, Prefill::Prng);
    let mut ev = EventSink::default();
    let mut undo = hostile_log();
    let mut snapshot = raw_state();

    let mut carved = 0;
    let mut damaged = 0;
    let mut detours = 0;
    let mut max_tiles = 0;

    for t in 0..golden::M0_TICKS {
        if t > 0 && t.is_multiple_of(25) {
            // 宿主侧的参照：投机前的全部 531,248 字节。
            bytemuck::bytes_of_mut(&mut *snapshot).copy_from_slice(bytemuck::bytes_of(&*st));

            assert!(undo.begin(&st));
            let (c, d) = detour(&mut st, &mut scratch, &mut ev, &mut undo, 8);
            carved += c;
            damaged += d;
            max_tiles = max_tiles.max(undo.tiles_saved());
            assert!(undo.rollback(&mut st));
            assert!(!undo.is_active(), "rollback 之后应当结束投机");

            assert!(
                bytemuck::bytes_of(&*st) == bytemuck::bytes_of(&*snapshot),
                "tick {t} 回滚之后 State 不是投机前那 {} 字节",
                core::mem::size_of::<State>()
            );
            detours += 1;
        }
        feed(&mut st, &mut scratch, &mut ev, t);
    }

    assert_eq!(hash::hash_state(&st), golden::M0_HASH, "投机改变了这一局");
    assert_eq!(st.tick, golden::M0_TICKS);

    // 「真的发生了点什么」：没有这三条，上面那些逐字节断言可以靠
    // 「投机段什么都不做」免费通过。
    assert_eq!(detours, 35, "绕道次数和 M0_TICKS / 25 对不上");
    assert!(carved >= detours, "有绕道一个洞都没挖到 (carved={carved})");
    assert!(damaged >= detours, "有绕道一点血都没扣 (damaged={damaged})");
    assert!(max_tiles > 0, "一块瓦片都没存过 —— 日志没在记");
    assert!(
        max_tiles < TILE_COUNT as u32,
        "一次绕道存了全部 {TILE_COUNT} 块瓦片，写时复制退化成了全量拷贝"
    );
}

/// 配对验证：**去掉回滚，这一局必须变成另一局。**
///
/// 没有这一条，上面那条绿只说明"回滚之后哈希没变"—— 而一个投机段
/// 其实什么都没改的场景会让两件事同时成立。
#[test]
fn removing_the_rollback_diverges() {
    let rolled = run_with_one_detour(100, 8, false);
    let committed = run_with_one_detour(100, 8, true);

    assert_eq!(rolled.0, golden::M0_HASH, "回滚过的那一跑不是 golden");
    assert_ne!(
        committed.0,
        golden::M0_HASH,
        "提交掉投机段之后哈希没变 —— 那条绕道根本没改任何东西，\
         于是 speculation_preserves_golden 那一条什么都没证明"
    );
    assert_eq!(
        (rolled.1, rolled.2),
        (committed.1, committed.2),
        "两跑的绕道本身应当完全一样，区别只在收场那一下"
    );
    assert!(rolled.1 > 0 && rolled.2 > 0, "那一次绕道什么都没干");
}

/// 脏瓦片集合必须是真实字节 diff 的**超集**。
///
/// 这是唯一一条能抓住「将来有人加了第二处地形写入，但没走日志」的断言
/// —— 它比对的是真实的 diff，不是一份我今天知道的写入点清单。
#[test]
fn dirty_tiles_cover_the_real_diff() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    let mut ev = EventSink::default();
    let mut undo = hostile_log();
    // 地形的参照。只存地形那 512 KB，不存整个 State。
    let mut before = bytemuck::zeroed_box::<sim::Terrain>();

    let mut checked = 0;
    let mut diffs = 0;
    for t in 0..200u32 {
        if t > 0 && t.is_multiple_of(20) {
            *before = st.terrain;
            assert!(undo.begin(&st));
            detour(&mut st, &mut scratch, &mut ev, &mut undo, 6);

            for y in 0..TH as i32 {
                for x in 0..TW as i32 {
                    if st.terrain.at(x, y) == before.at(x, y) {
                        continue;
                    }
                    diffs += 1;
                    assert!(
                        undo.covers_cell(x, y),
                        "({x}, {y}) 变了，但它所属的瓦片不在脏集合里 —— \
                         有一条地形写入路径绕过了撤销日志"
                    );
                }
            }
            assert!(undo.rollback(&mut st));
            // `assert!` 而不是 `assert_eq!`：后者失败时会把 512 KB 的
            // 两个切片打进测试输出里。
            assert!(
                bytemuck::bytes_of(&st.terrain) == bytemuck::bytes_of(&*before),
                "tick {t} 的地形没有被还原"
            );
            checked += 1;
        }
        feed(&mut st, &mut scratch, &mut ev, t);
    }

    assert_eq!(checked, 9);
    assert!(diffs > 0, "一个格子都没变过 —— 这条检查在空转");
}

/// 垃圾输入下的回滚也必须精确。
///
/// golden 是一个**固定剧本**，它走不到的分支永远绿。照
/// `determinism.rs::garbage_input_bytes_do_not_panic` 的做法，用
/// splitmix64 生成的意图去驱动，每个 tick 都投机 + 回滚。
#[test]
fn rollback_is_exact_under_garbage_input() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    golden::fill_scratch(&mut scratch, Prefill::Prng);
    let mut ev = EventSink::default();
    let mut undo = hostile_log();
    let mut snapshot = raw_state();

    let mut rng = sim::rng::Rng::new(0xC0FFEE);
    let mut rolled = 0;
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
                    kind: rng.next_u32() as u8,
                    slot: rng.next_u32() as u8,
                    _pad: [0; 4],
                }
            })
            .collect();

        // 先投机跑一段**同样的垃圾**，再回滚，再真的跑这一 tick。
        bytemuck::bytes_of_mut(&mut *snapshot).copy_from_slice(bytemuck::bytes_of(&*st));
        assert!(undo.begin(&st));
        // 槽位可能被垃圾输入打满 —— 那时不额外生一发，光 step 也算投机。
        if st.proj_count as usize + 1 < MAX_PROJECTILES {
            detour(&mut st, &mut scratch, &mut ev, &mut undo, 3);
        } else {
            for _ in 0..3 {
                ev.clear();
                sim_step_speculative(&mut st, &mut scratch, &junk, &mut ev, &mut undo);
            }
        }
        assert!(undo.rollback(&mut st));
        assert!(
            bytemuck::bytes_of(&*st) == bytemuck::bytes_of(&*snapshot),
            "tick {t}（垃圾输入）回滚之后字节不同"
        );
        rolled += 1;

        ev.clear();
        sim_step(&mut st, &mut scratch, &junk, &mut ev);
    }
    assert_eq!(st.tick, 500);
    assert_eq!(rolled, 500);
}

/// 不投机时，那块缓冲的字节**一个都不许变**。
///
/// 这是「不开投机时零开销」的可测形式。计时断言在 CI 上会飘，而
/// 没量过的数不写进判据 —— 能断言的是「它没被碰过」。
///
/// 走的是**带日志的那条入口**（`sim_step_speculative`），但不 `begin`：
/// 一条「只要别调 begin 就不会写」的性质，比「别调那个函数」强。
#[test]
fn an_inactive_log_is_never_touched() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    golden::fill_scratch(&mut scratch, Prefill::Ones);
    let mut ev = EventSink::default();

    let mut undo = hostile_log();
    let mut want = log();
    bytemuck::bytes_of_mut(&mut *want).copy_from_slice(bytemuck::bytes_of(&*undo));

    for t in 0..golden::M0_TICKS {
        ev.clear();
        sim_step_speculative(&mut st, &mut scratch, script_at(t), &mut ev, &mut undo);
    }

    assert_eq!(
        hash::hash_state(&st),
        golden::M0_HASH,
        "带日志的入口改变了结果"
    );
    assert!(
        bytemuck::bytes_of(&*undo) == bytemuck::bytes_of(&*want),
        "没在投机，但日志缓冲被写过了"
    );
}

// ── 响亮的拒绝 ──────────────────────────────────────────────────

/// 嵌套的 `begin` 是一次拒绝，而且**不改一个字节**。
#[test]
fn begin_twice_is_refused() {
    let st = fresh_state();
    let mut undo = log();
    assert!(undo.begin(&st));

    let mut want = log();
    bytemuck::bytes_of_mut(&mut *want).copy_from_slice(bytemuck::bytes_of(&*undo));
    assert!(!undo.begin(&st), "嵌套投机必须被拒");
    assert!(
        bytemuck::bytes_of(&*undo) == bytemuck::bytes_of(&*want),
        "被拒的 begin 动了日志"
    );
    assert!(undo.is_active());
}

/// 没 `begin` 就 `rollback` / `end`：拒绝，而且 `State` 一个字节都不许变。
///
/// 这一条比上一条要紧 —— 静默地「还原」一块没 begin 过的日志，等于把
/// 上一次投机的残留字节写进 `State`。所以用的是**敌意预填**的日志。
#[test]
fn rollback_without_begin_is_refused() {
    let mut st = fresh_state();
    let mut want = raw_state();
    bytemuck::bytes_of_mut(&mut *want).copy_from_slice(bytemuck::bytes_of(&*st));

    let mut undo = hostile_log();
    assert!(!undo.rollback(&mut st), "没在投机的 rollback 必须被拒");
    assert!(!undo.end(), "没在投机的 end 必须被拒");
    assert!(
        bytemuck::bytes_of(&*st) == bytemuck::bytes_of(&*want),
        "被拒的 rollback 把日志里的垃圾写进了 State"
    );
}

/// 同一个日志反复 `begin` / `rollback`，每一次都给出同样的字节。
///
/// 抓的是「上一次投机的脏位图没清干净」这一类 bug：第一次回滚对，
/// 第二次把一块不该还原的瓦片按旧内容盖回去。
#[test]
fn repeated_speculation_is_idempotent() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    let mut ev = EventSink::default();
    // 跑到有地形可挖、有虫子会动的地方。
    for t in 0..120u32 {
        feed(&mut st, &mut scratch, &mut ev, t);
    }

    let mut want = raw_state();
    bytemuck::bytes_of_mut(&mut *want).copy_from_slice(bytemuck::bytes_of(&*st));

    let mut undo = hostile_log();
    let mut tiles = Vec::new();
    for round in 0..5 {
        assert!(undo.begin(&st));
        detour(&mut st, &mut scratch, &mut ev, &mut undo, 6);
        tiles.push(undo.tiles_saved());
        assert!(undo.rollback(&mut st));
        assert!(
            bytemuck::bytes_of(&*st) == bytemuck::bytes_of(&*want),
            "第 {round} 轮投机之后字节不同"
        );
    }
    // 五轮做的是同一件事，所以存下的瓦片数也必须一样 —— 不一样说明
    // 脏位图跨轮次泄漏了。
    assert!(
        tiles.windows(2).all(|w| w[0] == w[1]),
        "各轮存下的瓦片数不一致：{tiles:?}"
    );
    assert!(tiles[0] > 0);
}

// ── 要量的数（不是闸）──────────────────────────────────────────

/// 「这个日志到底省了多少」的来源。**不是一条断言** ——
/// 没量过的数不写进判据，而这个测试存在的理由正是让那个数被量到。
///
/// ```text
/// cargo test --release -p sim -- --ignored --nocapture measure_rollback_cost
/// ```
#[test]
#[ignore = "量开销用的，不是闸"]
fn measure_rollback_cost() {
    let mut st = fresh_state();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    let mut ev = EventSink::default();
    for t in 0..200u32 {
        feed(&mut st, &mut scratch, &mut ev, t);
    }

    const ROUNDS: u32 = 200;
    const SPEC_TICKS: u32 = 8;
    let mut undo = log();

    let t0 = std::time::Instant::now();
    let mut total_tiles = 0u64;
    for _ in 0..ROUNDS {
        undo.begin(&st);
        detour(&mut st, &mut scratch, &mut ev, &mut undo, SPEC_TICKS);
        total_tiles += undo.tiles_saved() as u64;
        undo.rollback(&mut st);
    }
    let with_log = t0.elapsed();

    // 对照：同样的 rollout，但用一次整份 `State` 的来回拷贝来还原。
    let mut copy = raw_state();
    let t1 = std::time::Instant::now();
    for _ in 0..ROUNDS {
        bytemuck::bytes_of_mut(&mut *copy).copy_from_slice(bytemuck::bytes_of(&*st));
        let slot = (0..MAX_WORMS).find(|&i| st.worms[i].alive != 0).unwrap();
        let pos = st.worms[slot].centre_fx();
        st.spawn_projectile(pos, Vec2::ZERO, 0, 1);
        for _ in 0..SPEC_TICKS {
            ev.clear();
            sim_step(&mut st, &mut scratch, &[], &mut ev);
        }
        bytemuck::bytes_of_mut(&mut *st).copy_from_slice(bytemuck::bytes_of(&*copy));
    }
    let with_memcpy = t1.elapsed();

    let avg_tiles = total_tiles as f64 / ROUNDS as f64;
    println!("rollouts            {ROUNDS} x {SPEC_TICKS} ticks");
    println!("undo log            {with_log:?}");
    println!("full State memcpy   {with_memcpy:?}");
    println!(
        "tiles per rollout   {avg_tiles:.1} of {TILE_COUNT}  ({:.0} B vs {} B)",
        avg_tiles * (TILE * TILE) as f64,
        core::mem::size_of::<State>()
    );
}
