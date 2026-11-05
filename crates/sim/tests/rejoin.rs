//! rejoin —— 把半局的 `State` 搬到另一个实例里接着跑（OVERVIEW §3.5b）。
//!
//! ## 这个文件检验的是整套架构的那条主张
//!
//! 总纲①说"模拟是纯函数，只传输入不传状态"。它有一个更强的形式：
//!
//! > **`State` 的那串字节就是全部。** 没有静态变量、没有线程局部、
//! > 没有 wasm global、没有藏在 `Scratch` 里跨调用用的东西。
//!
//! 这条主张平时是**不可观测的**：一个偷偷用了静态计数器的 sim，在同一个
//! 进程里连续跑同一个场景，哈希照样稳定（因为那个计数器也被重置了，
//! 或者它的值恰好只取决于 tick 数）。它只在两种时刻暴露，而两种都太晚：
//! 服务端实例池复用的那一局，和玩家中途重连的那一局。
//!
//! rejoin 把那个时刻拉到 `cargo test` 里：在第 N tick 把 `State` 的字节
//! 原样拷到第二个实例，两边各自跑到第 M tick，**逐 tick 比字节**。
//! 相同 ⇒ 没有藏在别处的状态。不同 ⇒ 第一个不同的 tick 和分段哈希
//! 直接指出藏在哪一段（§3.5b 的分段哈希就是为这一刻存在的）。
//!
//! ## 它顺带是 `Scratch` 那一维目前最有牙的检查
//!
//! 12 格矩阵的 `scratch` 预填只在**开局**填一次。rejoin 的第二个实例
//! 可以在**半局中间**拿到一块敌意 `Scratch` —— 那正是 wazero 实例池
//! 的真实情形（上一局的残留）。所以这里每个用例都刻意给两边不同的
//! 预填：相同的结果于是同时证明了两件事。
//!
//! （`scratch.rs` 里写着那一维目前是空转的 —— 没有任何代码读 `Scratch`。
//! 这个文件不改变那个事实，但它是悬空块判定进来那天第一个会变红的地方。）
//!
//! ## 已验证它真的会变红（2026-11-01）
//!
//! 「一个永远通过的测试和没有测试是一回事」，所以这几条用例是**注入
//! bug 验证过的**。注入的是一个从头跑时**完全无副作用**的隐藏状态：
//!
//! ```ignore
//! if s.tick == 0 { scratch.n_spans = 0xABCD; }            // 留个记号
//! else if scratch.n_spans != 0xABCD { /* 扰动 turn.power */ }  // 没记号才扰动
//! ```
//!
//! 从 tick 0 跑起时记号总在，所以它什么也不做。结果：
//!
//! | 检查 | 注入后 |
//! |---|---|
//! | `golden_replay_matches`（`M0_HASH`） | **绿** —— 哈希一位没变 |
//! | 三种 `scratch` 预填 | **绿** |
//! | `same_inputs_give_identical_bytes` | **绿** |
//! | **整个 12 格矩阵** | **全绿** |
//! | 本文件的四条 rejoin 用例 | **红**，并指出 tick 和分段（`turn`） |
//!
//! 换句话说：这类 bug 能通过除 rejoin 之外的全部确定性验收。
//!
//! ## 和 `determinism.rs::stepping_in_two_halves_equals_stepping_straight_through` 的关系
//!
//! 那条测试中途换一块预填不同的 `Scratch` 接着跑，所以**上面那个注入
//! 它也抓到了** —— 它是 rejoin 的近亲，不是被 rejoin 取代的东西。
//! 两者的差别在覆盖面：
//!
//! | | 换 scratch 接着跑 | rejoin |
//! |---|---|---|
//! | 跨 tick 依赖 `Scratch` | 抓到 | 抓到 |
//! | 静态变量 / wasm global | **抓不到**（同一个实例，静态变量一直在） | 抓到 |
//! | 失败时告诉你哪一 tick、哪一段 | 否（只说总哈希不等） | 是 |
//! | 能搬到宿主侧跑 | 否 | 是 —— `wazero-ffi` 的 `rejoin` 那一行 |
//!
//! 最后一行是重点。静态变量和 wasm global 这类藏身处**只存在于真实
//! 宿主里**，而 §3.5 的教训是只被 `cargo test` 覆盖的路径从来没在 wasm
//! 上跑过。所以这个文件有一个宿主侧的对侧，两边做的是同一件事。

use sim::golden::{self, Prefill};
use sim::{hash, EventSink, Scratch, State};

/// 堆上的 `State`。`zeroed_box` 而不是 `Box::new`：`State` 是 531 KB
/// 且 `Copy`，走值语义就是一次 531 KB 的栈拷贝。
fn raw_state() -> Box<State> {
    bytemuck::zeroed_box::<State>()
}

fn raw_scratch() -> Box<Scratch> {
    bytemuck::zeroed_box::<Scratch>()
}

/// 两个 `State` 的字节是否相同。不同则返回第一个不同的**分段名**。
///
/// 先 `memcmp`（531 KB 约几十微秒）再在不同时才算分段哈希：逐 tick
/// 算七个分段哈希会让这个文件比其余全部测试加起来还慢，而它每一 tick
/// 要回答的问题只是"一样吗"。
fn diff_segment(a: &State, b: &State) -> Option<&'static str> {
    if bytemuck::bytes_of(a) == bytemuck::bytes_of(b) {
        return None;
    }
    let (ha, hb) = (hash::hash_segments(a), hash::hash_segments(b));
    for i in 0..hash::SEGMENTS {
        if ha[i] != hb[i] {
            return Some(hash::SEGMENT_NAMES[i]);
        }
    }
    // 字节不同但七段哈希全同 = 有字节不在任何分段里。
    // 那是 `SEGMENT_BOUNDS` 漏了一块，比不同步本身更严重。
    Some("<unsegmented bytes>")
}

/// 在 `at` tick 接入，跑到 `until`，两边**每一 tick** 都必须逐字节相同。
///
/// `from_prefill` / `to_prefill` 刻意不同：原局和接入方拿到的是两块
/// 不同内容的 `Scratch`，正如服务端实例池里的真实情形。
fn rejoin_at(at: u32, until: u32, from_prefill: Prefill, to_prefill: Prefill) {
    assert!(at < until, "rejoin 点必须在终点之前");

    let mut events = EventSink::default();

    // ── 原局：跑到 `at`，拍一份快照 ──────────────────────────
    let mut orig = raw_state();
    let mut orig_scratch = raw_scratch();
    golden::fill_scratch(&mut orig_scratch, from_prefill);
    golden::setup(&mut orig);
    golden::resume(&mut orig, &mut orig_scratch, &mut events, at);
    assert_eq!(orig.tick, at);

    // 快照就是那串字节 —— 没有序列化步骤，这是 `Pod` 扁平 `State`
    // 第三次付息（§2.2：快照、FFI、现在是 rejoin）。
    let mut joined: Box<State> = raw_state();
    *joined = *orig;
    assert_eq!(diff_segment(&orig, &joined), None, "快照本身就不对");

    // ── 接入方：换一块敌意 scratch，接着跑 ─────────────────────
    let mut join_scratch = raw_scratch();
    golden::fill_scratch(&mut join_scratch, to_prefill);
    let mut join_events = EventSink::default();

    // 两边**同步推进**，每一 tick 比一次。一次比完再比下一次，
    // 而不是各自跑完再比总哈希：总哈希只会说"散了"，这里要的是
    // "第几 tick 开始散的" —— 那个数直接指向写错的那一行。
    for t in at..until {
        golden::resume(&mut orig, &mut orig_scratch, &mut events, t + 1);
        golden::resume(&mut joined, &mut join_scratch, &mut join_events, t + 1);
        if let Some(seg) = diff_segment(&orig, &joined) {
            panic!(
                "rejoin at tick {at} diverged at tick {} in segment `{seg}`\n  \
                 原局 scratch={} 接入方 scratch={}\n  \
                 这意味着模拟的状态不全在 `State` 里（§3.5b）",
                t + 1,
                from_prefill.name(),
                to_prefill.name(),
            );
        }
    }

    assert_eq!(orig.tick, until);
    assert_eq!(
        hash::hash_state(&orig),
        hash::hash_state(&joined),
        "逐 tick 都相同但总哈希不同 —— 不可能，除非 hash_state 自己有状态"
    );
}

/// 在瞄准阶段中途接入。
///
/// tick 100 落在回合 1 的瞄准阶段**之后**（第一发迫击炮 tick 26 发出，
/// 108 才落地），所以快照里有一颗**飞在空中的炮弹** —— 接入方必须
/// 把它接着飞完，而不是把它当成不存在。
#[test]
fn rejoin_mid_flight_reproduces_the_rest_of_the_match() {
    rejoin_at(100, 260, Prefill::Zero, Prefill::Prng);
}

/// 在回合交棒的那一刻接入。
///
/// tick 168 是回合 1 → 回合 2 的交界（见 `M0_SCRIPT` 的时间线）。
/// 相位边界是回合状态机最容易藏状态的地方：一个把"该谁了"存在
/// `State` 外面的游标，在这里接入会立刻换错人。
#[test]
fn rejoin_on_a_turn_boundary_hands_over_to_the_same_worm() {
    rejoin_at(168, 400, Prefill::Ones, Prefill::Zero);
}

/// 在"那个没有输入的回合"中途接入。
///
/// 回合 5（tick 454~814）一条输入都没有，换手全靠 `Turn::phase_ticks`
/// 走到 `turn_ticks`。一个把倒计时放在宿主里的实现在这里接入会
/// **永远停住** —— 而那正是 §3.6 那条修正记下来的症状。
#[test]
fn rejoin_inside_the_silent_turn_still_times_out_on_schedule() {
    rejoin_at(500, 880, Prefill::Prng, Prefill::Ones);
}

/// 接入点是**每一个**有输入的 tick 的前一 tick。
///
/// 上面三个用例是手挑的，而手挑的点覆盖的是"我想到的那几种时刻"。
/// 这一条把剧本里每条输入前后都当成接入点跑一遍：如果某条输入的
/// 处理依赖了 `State` 之外的东西，它会在**那一条**上变红。
///
/// 只跑到接入点之后 40 tick —— 要抓的是"接入那一刻错了"，
/// 而不是"错了之后一直错"，后者由上面三个长程用例负责。
#[test]
fn every_input_in_the_script_survives_a_rejoin_just_before_it() {
    for f in golden::M0_SCRIPT {
        if f.tick == 0 {
            continue; // tick 0 之前没有"中途"
        }
        rejoin_at(f.tick - 1, f.tick + 40, Prefill::Zero, Prefill::Ones);
    }
}

/// 快照是**字节**，所以它跨 `Scratch`、跨 `EventSink`、跨实例。
///
/// 这一条单独存在，是因为上面的用例都只比 `State`。事件流是 sim 的
/// 第二条对外通道，而接入方的第一帧事件必须是"接着发生的事"，
/// 不是"从头开始的事"。具体地：接入方在接入后的第一次 `sim_step`
/// 里**不应该**再发一次 `TurnBegan` —— 那条事件在原局里已经发过了。
#[test]
fn a_rejoined_instance_does_not_replay_events_that_already_happened() {
    let mut events = EventSink::default();
    let mut orig = raw_state();
    let mut scratch = raw_scratch();
    golden::setup(&mut orig);

    // 跑到回合 2 开始之后几 tick：`TurnBegan` 已经在 tick 168 发过了。
    golden::resume(&mut orig, &mut scratch, &mut events, 172);

    let mut joined: Box<State> = raw_state();
    *joined = *orig;
    let mut join_scratch = raw_scratch();
    golden::fill_scratch(&mut join_scratch, Prefill::Prng);
    let mut join_events = EventSink::default();

    golden::resume(&mut joined, &mut join_scratch, &mut join_events, 173);
    for e in join_events.as_slice() {
        assert_ne!(
            e.kind,
            sim::EventKind::TurnBegan as u8,
            "接入方重放了一条已经发生过的 TurnBegan —— \
             壳会把镜头再拉一次，而回合并没有重新开始"
        );
    }
    assert_eq!(join_events.dropped, 0);
}
