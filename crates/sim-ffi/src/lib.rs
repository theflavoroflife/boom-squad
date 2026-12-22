//! # sim-ffi —— 唯一允许 unsafe 的 crate
//!
//! `sim` 本体是 `#![forbid(unsafe_code)]`，而 FFI 必须解裸指针。
//! 两者不共存 —— 它们在两个 crate 里。
//!
//! > **把不安全的部分做小，而不是做好。**（§0.5）
//!
//! 这整个文件就是那个"小"：只有指针转引用这一类操作，没有任何游戏逻辑。
//! 逻辑一行都不许出现在这里 —— 否则它就跑在了 `forbid(unsafe_code)` 之外。
//!
//! ## 契约（三个宿主都必须遵守）
//!
//! 1. `state` / `scratch` / `events` 指向的内存**至少**有
//!    `sim_state_size()` / `sim_scratch_size()` / `sim_event_buf_size()` 字节，
//!    且按 8 字节对齐。
//! 2. 四块内存**互不重叠**。
//! 3. `scratch` 的内容可以是任何字节 —— sim 不读自己本次未写入的部分
//!    （`sim::scratch` 的不变量）。CI 的 3 种预填就是在验这条。
//!
//! 违反 1 或 2 是宿主的 bug，这里不做检查：检查需要宿主传长度，
//! 而长度本身也不可信。**真正的防线是 wasm 的线性内存沙箱**（§7.1）——
//! 服务端跑的是 wasm，越界在 wasm 里是 trap，而不是踩别人的内存。
//! 客户端进程里只有玩家自己，踩坏了只影响他自己。

use sim::content::{apply_content_text, Content};
use sim::fx::Vec2;
use sim::step::girder_target;
use sim::trig::Angle;
use sim::view::{ProjView, WormView, MAX_PROJ_VIEW};
use sim::weapon::MAX_WEAPONS;
use sim::worm::{MAX_TEAMS, MAX_WORMS, WORMS_PER_TEAM};
use sim::{
    golden, hash, render_view, sim_step, sim_step_speculative, Event, EventSink, InputFrame, Rect,
    RenderView, ReplayHeader, Scratch, SimSpec, State, Turn, UndoLog,
};

#[cfg(not(target_arch = "wasm32"))]
use bot::{seat::Thinker, BotConfig};

/// 返回码。负值 = 失败。
pub const OK: i32 = 0;
pub const ERR_NULL: i32 = -1;
/// [`sim_begin_speculation`] 撞上一个已经在投机中的日志。
///
/// **不支持嵌套**（`sim::undo` 的头注释）：树搜索的做法是从回滚后的根
/// 节点重新 `begin`。一次嵌套的 `begin` 是调用方的编排错误，所以它是
/// 一次响亮的拒绝，不是一个静默的覆盖。
pub const ERR_SPEC_ACTIVE: i32 = -2;
/// [`sim_rollback`] / [`sim_end_speculation`] 撞上一个没在投机的日志。
///
/// 这一条比上一条更要紧：静默地「还原」一块没 `begin` 过的日志，等于把
/// 上一次投机的残留字节写进 `State`。
pub const ERR_SPEC_INACTIVE: i32 = -3;
/// [`sim_content_set`] 拿到一份不合法的内容（`sim::content::Content::validate`）。
/// 什么都没装 —— 先验后装。
pub const ERR_BAD_CONTENT: i32 = -4;
/// [`sim_girder_rect`]：这个槽位不是钢梁。壳什么都不画。
pub const ERR_NOT_GIRDER: i32 = -5;
/// [`sim_bot_think`]：这一 tick 到期的帧比 `cap` 多。什么都没写 —— 宿主把缓冲放大再调。
pub const ERR_SMALL_BUFFER: i32 = -6;

// ── 内容（武器表 + 规则表）：开局契约的一部分 ─────────────────────
//
// 服务端定下一份内容、经 `Welcome` 原样交给每个客户端。宿主拿到的是不透明的
// `sim_content_size()` 个字节，**不解它** —— 布局是 sim 的事。

/// 内容的字节数（武器表 + 规则表）。
#[no_mangle]
pub extern "C" fn sim_content_size() -> u32 {
    core::mem::size_of::<Content>() as u32
}

/// 默认内容写进 `out`。
///
/// # Safety
/// `out` 必须指向至少 `sim_content_size()` 个可写字节（对齐任意）。
#[no_mangle]
pub unsafe extern "C" fn sim_content_default(out: *mut u8) -> i32 {
    if out.is_null() {
        return ERR_NULL;
    }
    let c = Content::default_content();
    core::ptr::copy_nonoverlapping(
        bytemuck::bytes_of(&c).as_ptr(),
        out,
        core::mem::size_of::<Content>(),
    );
    OK
}

/// 把 `content` 装进 `state`。**先验后装**：不合法返回 [`ERR_BAD_CONTENT`]、什么都不改。
///
/// 它取代 [`sim_load_default_weapons`] 的位置（开局四步的第三步）。
///
/// # Safety
/// `state` 见模块头；`content` 必须指向至少 `sim_content_size()` 个可读字节（对齐任意）。
#[no_mangle]
pub unsafe extern "C" fn sim_content_set(state: *mut u8, content: *const u8) -> i32 {
    if state.is_null() || content.is_null() {
        return ERR_NULL;
    }
    let bytes = core::slice::from_raw_parts(content, core::mem::size_of::<Content>());
    let c: Content = bytemuck::pod_read_unaligned(bytes);
    match (*(state as *mut State)).set_content(&c) {
        Ok(()) => OK,
        Err(_) => ERR_BAD_CONTENT,
    }
}

/// 把一段内容文本（`key = value`）覆盖到 `content` 的规则和武器数值上，再验整份内容。
///
/// 返回 [`OK`]；读不懂的行返回那一行的行号（从 1 数，正数）；读懂了但不合法返回
/// [`ERR_BAD_CONTENT`]。文本的解析只有这一份实现（`sim::content::apply_content_text`）
/// —— Go 那边不写第二个解析器。
///
/// # Safety
/// `content` 必须指向至少 `sim_content_size()` 个可读写字节；`text` 指向 `len` 个字节。
#[no_mangle]
pub unsafe extern "C" fn sim_content_rules_text(
    content: *mut u8,
    text: *const u8,
    len: u32,
) -> i32 {
    if content.is_null() || (text.is_null() && len > 0) {
        return ERR_NULL;
    }
    let n = core::mem::size_of::<Content>();
    let mut c: Content = bytemuck::pod_read_unaligned(core::slice::from_raw_parts(content, n));
    let txt = if len == 0 {
        &[]
    } else {
        core::slice::from_raw_parts(text, len as usize)
    };
    let Ok(txt) = core::str::from_utf8(txt) else {
        return 1;
    };
    if let Err(line) = apply_content_text(&mut c, txt) {
        return line as i32;
    }
    if c.validate().is_err() {
        return ERR_BAD_CONTENT;
    }
    core::ptr::copy_nonoverlapping(bytemuck::bytes_of(&c).as_ptr(), content, n);
    OK
}

// ── 尺寸查询：宿主用它分配内存，不用硬编码 ────────────────────────
//
// 这是 §3.1 那条"`State` 布局可以自由演进"能成立的前提：
// 宿主问大小，而不是知道大小。

#[no_mangle]
pub extern "C" fn sim_version() -> u32 {
    sim::SIM_VERSION
}

#[no_mangle]
pub extern "C" fn sim_state_size() -> u32 {
    core::mem::size_of::<State>() as u32
}

#[no_mangle]
pub extern "C" fn sim_scratch_size() -> u32 {
    core::mem::size_of::<Scratch>() as u32
}

/// 投机模拟的撤销日志有多大（`sim::undo`、OVERVIEW §8.2 ③）。
///
/// 和 `Scratch` 同一条路：**宿主分配一次，sim 不持有**。它不能住在
/// `State` 里 —— 那会改 `sim_state_size()`、改 golden 哈希、打穿
/// `statebytes` 那道逐字节的跨语言闸。
///
/// 名字里是 `undo` 而不是 `spec`：`sim_spec_size` 已经是 `SimSpec` 的
/// 意思了，两个 `spec` 在同一张导出表里是一次等着发生的误读。
#[no_mangle]
pub extern "C" fn sim_undo_size() -> u32 {
    core::mem::size_of::<UndoLog>() as u32
}

#[no_mangle]
pub extern "C" fn sim_event_buf_size() -> u32 {
    core::mem::size_of::<EventSink>() as u32
}

/// 单个事件的字节数 = 宿主遍历事件数组时的步长。
///
/// 事件缓冲的布局是 `len: u32`、`dropped: u32`，然后是定容的事件数组 ——
/// 所以容量是 `(sim_event_buf_size() - 8) / sim_event_size()`，宿主不用
/// 再问一个 `sim_max_events()`。少一个函数，少一个会和别的数对不上的数。
#[no_mangle]
pub extern "C" fn sim_event_size() -> u32 {
    core::mem::size_of::<Event>() as u32
}

/// [`sim_carved_rect`] 的输出大小。
#[no_mangle]
pub extern "C" fn sim_rect_size() -> u32 {
    core::mem::size_of::<Rect>() as u32
}

#[no_mangle]
pub extern "C" fn sim_render_view_size() -> u32 {
    core::mem::size_of::<RenderView>() as u32
}

#[no_mangle]
pub extern "C" fn sim_input_frame_size() -> u32 {
    core::mem::size_of::<InputFrame>() as u32
}

/// 开局契约的字节数。宿主**自己填**这块内存再交给 [`sim_init`]（§6.4），
/// 所以它那边有一份手写的镜像 —— 这个查询是那份镜像唯一的闸。
///
/// M1 时是 16，M2 是 24（多了 `turn_ticks` 和三个席位字段）。
#[no_mangle]
pub extern "C" fn sim_spec_size() -> u32 {
    core::mem::size_of::<SimSpec>() as u32
}

/// `RenderView` 里那三个嵌套结构体的大小。
///
/// 宿主要按偏移解 `RenderView` 的字节，而那些偏移是**算出来的**：
/// `8 + turn + worm_view * max_worms`，抛射物之后是钢梁的尾巴
/// （`2 + 2 * max_teams + 2`：一局几根 + 每队剩几根 + 对齐）。于是加一个字段的症状是
/// "尺寸不符"，不是"虫子画在了奇怪的地方"。
#[no_mangle]
pub extern "C" fn sim_turn_size() -> u32 {
    core::mem::size_of::<Turn>() as u32
}

#[no_mangle]
pub extern "C" fn sim_worm_view_size() -> u32 {
    core::mem::size_of::<WormView>() as u32
}

#[no_mangle]
pub extern "C" fn sim_proj_view_size() -> u32 {
    core::mem::size_of::<ProjView>() as u32
}

// ── 容量查询 ────────────────────────────────────────────────────
//
// 全是**定容**的（§3.2），所以宿主能一次分配完、之后每帧零分配。
// 它们和上面那几个尺寸是两件事：尺寸决定步长，容量决定循环上界。
// 宿主把 `max_worms` 写死成 16 的那天，加第 17 个槽位会让它少画一只虫子
// 而不报错。

#[no_mangle]
pub extern "C" fn sim_max_teams() -> u32 {
    MAX_TEAMS as u32
}

#[no_mangle]
pub extern "C" fn sim_worms_per_team() -> u32 {
    WORMS_PER_TEAM as u32
}

#[no_mangle]
pub extern "C" fn sim_max_worms() -> u32 {
    MAX_WORMS as u32
}

#[no_mangle]
pub extern "C" fn sim_max_weapons() -> u32 {
    MAX_WEAPONS as u32
}

/// `RenderView` 里抛射物数组的长度。**它可以小于 `MAX_PROJECTILES`** ——
/// 投影是给画面用的，不是给模拟用的（`view.rs`），所以宿主遍历时
/// 要用这个数，不是那个数。
#[no_mangle]
pub extern "C" fn sim_max_proj_view() -> u32 {
    MAX_PROJ_VIEW as u32
}

// ── 生命周期 ────────────────────────────────────────────────────

/// Write the default specification for a local match.
///
/// # Safety
/// `out` must point to a writable, aligned `SimSpec`.
#[no_mangle]
pub unsafe extern "C" fn sim_local_spec(seed: u64, out: *mut SimSpec) -> i32 {
    if out.is_null() {
        return ERR_NULL;
    }
    *out = SimSpec::m0_default(seed);
    OK
}

/// 初始化 `State`。宿主先按 `sim_state_size()` 分配好内存。
///
/// 初始化之后地形是**全空气**、武器表是空的、一只虫子都没摆 ——
/// 这三件事都在确定性边界之外（§4.8 地形、§11 内容表、§4.8 摆位要读地形），
/// 所以它们各有一个入口。一个完整的开局是**四步**，顺序有约束：
///
/// ```text
/// sim_init(state, spec)                 ← 清零 + 开局契约
/// sim_load_test_map(state, map_seed)    ← 铺地形（真实管线里是 terrain_upload）
/// sim_load_default_weapons(state)       ← 装内容表（真实管线里是宿主自己写）
/// sim_place_worms(state, spec)          ← 摆虫子（**必须在铺地形之后**）
/// ```
///
/// 本体是 `sim::golden::setup` —— 那四行就是这四步，于是 12 格矩阵和
/// 宿主走的是同一个开局（§4.1：只有一份实现）。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_init(state: *mut u8, spec: *const SimSpec) -> i32 {
    if state.is_null() || spec.is_null() {
        return ERR_NULL;
    }
    // 就地写，不构造临时 `State`：它有 530 KB，而 wasm 的默认栈是 1 MB。
    let s = &mut *(state as *mut State);
    s.init(&*spec);
    OK
}

/// 铺一张内建的测试地图。
///
/// **这不是地图管线。** 真实地图是手绘 PNG 在 `sim_init` 之前烘成密度场
/// （§4.8），到时候这个函数会被一个 `sim_terrain_upload(rect, bytes)` 取代。
/// 现在它存在的理由只有一个：宿主得有点东西可画，而那张图必须和
/// 12 格矩阵里跑的是同一张（`sim::golden::M0_MAP_SEED`）。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_load_test_map(state: *mut u8, seed: u64) -> i32 {
    if state.is_null() {
        return ERR_NULL;
    }
    (*(state as *mut State)).load_map(seed);
    OK
}

/// 把 M2 的内建武器表写进 `State`。
///
/// **这不是内容管线。** 真实的表是 §11 的那份 JSON，由宿主在 `sim_init`
/// 之后写进 `State`（到时候这个函数会被一个
/// `sim_weapons_upload(state, bytes, n)` 取代）。现在它存在的理由和
/// `sim_load_test_map` 一样：矩阵的每一格、`sim-dev` 的窗口、Go 宿主
/// 必须用**同一张表**，各自填一遍就会有一处填得不一样 —— 而那种 bug
/// 看起来像"确定性坏了"。
///
/// 表在 `State` 里因此在哈希里（`sim::weapon` 的模块头）：表不一致
/// 不是一次静默分叉，是第 0 tick 的哈希不一致。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_load_default_weapons(state: *mut u8) -> i32 {
    if state.is_null() {
        return ERR_NULL;
    }
    // 武器表 + 规则表，一步（`State::load_default_content`）。名字留着是因为
    // 宿主（Go）按名字导入它；它装的早就不只是武器了。
    (*(state as *mut State)).load_default_content();
    OK
}

/// 按 `spec` 把虫子摆到地表上，返回**真正摆下去的只数**（失败返回负值）。
///
/// **必须在铺好地形之后调**：它读 `Terrain::surface_y`，在全空气的地形上
/// 一只也摆不下去 —— 返回 0，不报错。宿主该把这个 0 当成一次失败
/// （没有虫子的一局会在第一次 `sim_step` 里立刻 `GameOver`）。
///
/// 返回只数而不是 [`OK`]：顺序写错的症状是"一只虫子都没摆下去"，
/// 而那件事只有这个返回值能说出来。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_place_worms(state: *mut u8, spec: *const SimSpec) -> i32 {
    if state.is_null() || spec.is_null() {
        return ERR_NULL;
    }
    (*(state as *mut State)).place_worms(&*spec) as i32
}

/// 推进一个 tick。
///
/// # Safety
/// 见模块头的契约。`inputs` 必须指向 `n` 个连续的 `InputFrame`。
#[no_mangle]
pub unsafe extern "C" fn sim_step_ffi(
    state: *mut u8,
    scratch: *mut u8,
    inputs: *const InputFrame,
    n: u32,
    events: *mut u8,
) -> i32 {
    if state.is_null() || scratch.is_null() || events.is_null() {
        return ERR_NULL;
    }
    // n == 0 时 inputs 允许为 null —— 空回合是常态（§3.6：回合阶段不 step）。
    let inp: &[InputFrame] = if n == 0 || inputs.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(inputs, n as usize)
    };

    let s = &mut *(state as *mut State);
    let scr = &mut *(scratch as *mut Scratch);
    let ev = &mut *(events as *mut EventSink);
    ev.clear();
    sim_step(s, scr, inp, ev);
    OK
}

// ── 投机模拟（OVERVIEW §8.2 ③ / §16.4）────────────────────────────
//
// 五个导出，配对用法是：
//
//   sim_begin_speculation(state, undo)
//   sim_step_speculative_ffi(...) × N
//   sim_rollback(state, undo)          // 退回原样
//   —— 或者 ——
//   sim_end_speculation(undo)          // 留下结果
//
// 今天唯一的消费者是 bot 的 rollout 搜索（§8.5）。本体全在 `sim::undo` 里，
// 这里只有指针转引用。导出留在 FFI 上是因为 bot 将来要跑在 wasm 那条路上
// （服务端填房 / 掉线托管），而**客户端预测不在路线图上**（§12）。

/// 开始一次投机。`undo` 指向 `sim_undo_size()` 字节。
///
/// `state` 是 `*const`：这一步**只读** `State`（它把非地形头拷进日志），
/// 而签名说出这件事比一句注释说出它更有用。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_begin_speculation(state: *const u8, undo: *mut u8) -> i32 {
    if state.is_null() || undo.is_null() {
        return ERR_NULL;
    }
    let log = &mut *(undo as *mut UndoLog);
    if log.begin(&*(state as *const State)) {
        OK
    } else {
        ERR_SPEC_ACTIVE
    }
}

/// 回滚：把 `State` 还原成 `sim_begin_speculation` 那一刻的**字节**，
/// 并结束这次投机。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_rollback(state: *mut u8, undo: *mut u8) -> i32 {
    if state.is_null() || undo.is_null() {
        return ERR_NULL;
    }
    let log = &mut *(undo as *mut UndoLog);
    if log.rollback(&mut *(state as *mut State)) {
        OK
    } else {
        ERR_SPEC_INACTIVE
    }
}

/// 提交：投机的结果留在 `State` 里，日志作废。
///
/// 它存在不是为了 API 对称，是为了那道配对验证的闸：把 `rollback` 换成
/// 它，同一跑**必须**得到不同的哈希（`wazero-ffi` 的 `spec` 第二行）。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_end_speculation(undo: *mut u8) -> i32 {
    if undo.is_null() {
        return ERR_NULL;
    }
    if (*(undo as *mut UndoLog)).end() {
        OK
    } else {
        ERR_SPEC_INACTIVE
    }
}

/// 投机期间的 `sim_step_ffi`。多一个 `undo` 参数，别的完全一样。
///
/// **不是第二份物理实现** —— `sim::sim_step` 和
/// `sim::sim_step_speculative` 共用同一个函数体（`sim/src/step.rs`）。
///
/// 事件照常写进 `events`，由调用方决定丢不丢：事件缓冲本来就是宿主的，
/// 不在 `State` 里，所以它不需要自己的回滚语义。
///
/// # Safety
/// 见模块头的契约。`inputs` 必须指向 `n` 个连续的 `InputFrame`。
#[no_mangle]
pub unsafe extern "C" fn sim_step_speculative_ffi(
    state: *mut u8,
    scratch: *mut u8,
    inputs: *const InputFrame,
    n: u32,
    events: *mut u8,
    undo: *mut u8,
) -> i32 {
    if state.is_null() || scratch.is_null() || events.is_null() || undo.is_null() {
        return ERR_NULL;
    }
    let inp: &[InputFrame] = if n == 0 || inputs.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(inputs, n as usize)
    };

    let s = &mut *(state as *mut State);
    let scr = &mut *(scratch as *mut Scratch);
    let ev = &mut *(events as *mut EventSink);
    let log = &mut *(undo as *mut UndoLog);
    ev.clear();
    sim_step_speculative(s, scr, inp, ev, log);
    OK
}

/// 本次投机到目前为止存下了几块瓦片（一块 `TILE × TILE` 格）。
///
/// 它**不进任何断言** —— 没量过的数不写进判据，而这个导出存在的理由
/// 正是让那个数可以被量到：宿主拿它乘上瓦片字节数，就知道这次 rollout
/// 实际拷了多少，而不是去相信注释里的一个估计值。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_undo_tiles_saved(undo: *const u8) -> u32 {
    if undo.is_null() {
        return 0;
    }
    (*(undo as *const UndoLog)).tiles_saved()
}

// ── 只读查询 ────────────────────────────────────────────────────

/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_hash(state: *const u8) -> u64 {
    if state.is_null() {
        return 0;
    }
    hash::hash_state(&*(state as *const State))
}

/// 分段哈希，用于不同步定位（§3.5b）。`out` 指向 `sim_segment_count()` 个 u64。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_hash_segments(state: *const u8, out: *mut u64) -> i32 {
    if state.is_null() || out.is_null() {
        return ERR_NULL;
    }
    let segs = hash::hash_segments(&*(state as *const State));
    let dst = core::slice::from_raw_parts_mut(out, segs.len());
    dst.copy_from_slice(&segs);
    OK
}

#[no_mangle]
pub extern "C" fn sim_segment_count() -> u32 {
    hash::SEGMENTS as u32
}

/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_render_view(state: *const u8, out: *mut u8) -> i32 {
    if state.is_null() || out.is_null() {
        return ERR_NULL;
    }
    render_view(&*(state as *const State), &mut *(out as *mut RenderView));
    OK
}

/// 这一局结束了吗（1 = 是）。宿主用它决定要不要继续 step。
///
/// 本体是 `sim::Turn::is_over`。宿主**不该**自己拿 `RenderView` 里的
/// `turn.phase` 去和 4 比：那个数字是 `TurnPhase::GameOver` 的判别式，
/// 而判别式是派生数据（§4.1）。加一个相位的那天，比 4 的那份代码
/// 不会报错，只会在某个相位上永远不结束。
///
/// 空指针给 0 —— 一个不存在的 `State` 不是"结束了"。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_game_over(state: *const u8) -> u32 {
    if state.is_null() {
        return 0;
    }
    (*(state as *const State)).turn.is_over() as u32
}

/// 这个席位现在能不能操作（1 = 能）。壳用它决定 HUD 要不要变灰。
///
/// 本体是 `sim::Turn::accepts_from` —— 和 `sim_step_ffi` 里那次校验
/// **是同一个函数**（§4.1）。壳自己判断的后果不是"多发了几帧没用的输入"
/// （那无害，sim 会丢），而是两种更难看的症状：轮不到你的时候 HUD 亮着，
/// 或者轮到你了却是灰的。两者都只在联机时才看得出来。
///
/// 两个条件都在里面：相位接受意图，**并且**席位是当前虫子的队伍。
///
/// # Safety
/// 见模块头的契约。
#[no_mangle]
pub unsafe extern "C" fn sim_accepts_input(state: *const u8, slot: u8) -> u32 {
    if state.is_null() {
        return 0;
    }
    (*(state as *const State)).turn.accepts_from(slot) as u32
}

/// 当前回合那只虫子的炮口位置（定点），写进 `out`。
///
/// 壳拿它画准星和枪口火光。本体是 `sim::Worm::muzzle` ——
/// 也就是 `step.rs::fire` 用来算弹丸出生点的那一个函数。
///
/// **刻意不让壳自己算**：那个式子是"身体中心 + 朝瞄准方向 10 像素"，
/// 壳照着抄一遍不难，但抄完之后它和弹道的出生点是两份实现（§4.1）。
/// 差一点的症状是"准星明明对着目标，炮弹却从旁边飞出去" —— 而没人会
/// 怀疑是准星画错了。
///
/// 当前槽位越界（`State` 里的字节不一定来自我们）时给 `(0, 0)` 并返回
/// [`OK`]：画在左上角的准星是个看得见的症状，一个错误码在这条每帧都走
/// 的路径上只会被忽略。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 16 个可写字节（两个 `Fx`）。
#[no_mangle]
pub unsafe extern "C" fn sim_muzzle(state: *const u8, out: *mut Vec2) -> i32 {
    if state.is_null() || out.is_null() {
        return ERR_NULL;
    }
    let s = &*(state as *const State);
    *out = match s.worms.get(s.turn.worm as usize) {
        Some(w) => w.muzzle(Angle::from_steps(s.turn.aim as i32)),
        None => Vec2::ZERO,
    };
    OK
}

/// 瞄准角（1024 步整圈，和 `Turn.aim` / `TurnView.Aim` 同一个数）→ 单位方向（两个 `Fx`）：
/// `trig::dir`，发射炮弹用的那一个。给壳画准星线用（`sim-dev` 的 `draw.rs` 画的就是它）——
/// 线指哪炮弹就往哪飞，不靠壳拿浮点三角函数再算一遍。0 = 右、256 = 下、512 = 左；
/// 负数和超过一圈的数按 `Angle::from_steps` 取模。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 16 个可写字节（两个 `Fx`）。
#[no_mangle]
pub unsafe extern "C" fn sim_dir(steps: i32, out: *mut Vec2) -> i32 {
    if out.is_null() {
        return ERR_NULL;
    }
    *out = sim::trig::dir(Angle::from_steps(steps));
    OK
}

/// 这一刻的风：`out.x = State.wind`（本回合的，Q16.16 像素/tick²，往右为正），`out.y = State.wind_max`
/// （这一局的上限）。给壳画风力条用 —— `sim-dev` 的 `draw.rs` 画的就是这两个数（条从中点往左 / 右长出来，
/// 长度 = `wind × 80 / wind_max`）。
///
/// 只读，不改 `State`；风在 `State` 里因此在哈希里，壳算什么都不影响它。每个回合开始时重抽
/// （`turn.rs::advance_turn`），所以同一个回合里每一帧问都是同一个数。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 16 个可写字节（两个 `Fx`）。
#[no_mangle]
pub unsafe extern "C" fn sim_wind(state: *const u8, out: *mut Vec2) -> i32 {
    if state.is_null() || out.is_null() {
        return ERR_NULL;
    }
    let s = &*(state as *const State);
    *out = Vec2 {
        x: s.wind,
        y: s.wind_max,
    };
    OK
}

/// 一个 `kind` 字节 → 它的名字（ASCII，不带结尾零），写进 `out`，
/// 返回写入的字节数。非法 `kind` 或者 `cap` 装不下就返回 0 且不写。
///
/// ## 为什么这个函数存在
///
/// 它不参与游戏，只为了让宿主能验**自己那份手抄的 kind 表**。每个宿主
/// 都有一份（Go 那边是 `const` + `switch`，Unity 那边会是 `enum`），而抄错
/// 它的症状是最坏的一种：数字全合法、每条检查都通过，只有诊断那一行的
/// 标签是错的 —— 于是「打中六个人」被打印成「换了六次手」。
///
/// 这件事真的发生过（`hosts/wazero-ffi` 的 kind 常量块有记录）。
/// 一条读起来很正常的日志比没有日志更坏，所以这里给宿主一个闸：
/// 把 1..=N 逐个问一遍，和自己那张表逐字比。
///
/// 名字**不**走 `loc`：它是协议里的标识符，不是散文。翻译它会让宿主的
/// 比对依赖 locale。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `cap` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_event_kind_name(kind: u32, out: *mut u8, cap: u32) -> u32 {
    if out.is_null() || kind > u8::MAX as u32 {
        return 0;
    }
    let name = match sim::EventKind::from_u8(kind as u8) {
        Some(k) => k.name().as_bytes(),
        None => return 0,
    };
    if (cap as usize) < name.len() {
        return 0;
    }
    core::slice::from_raw_parts_mut(out, name.len()).copy_from_slice(name);
    name.len() as u32
}

/// 第 `i` 个哈希分段的名字，ASCII。写进 `out`，返回写了几个字节；
/// `i` 越界或缓冲太小返回 `0`。
///
/// ## 为什么这个函数存在
///
/// 和 [`sim_event_kind_name`] 同一条理由，但针对的是**不同步报告**。
/// 分段哈希（`sim_hash_segments`）是一个专门用来定位 bug 的工具，而它
/// 吐出来的是 `segment[1] 0x… vs 0x…` —— 一个下标。宿主要把那个下标
/// 变成「turn 段不一样」才有用，而它要么自己存一份名字表（于是 sim 这边
/// 重排分段时宿主开始说谎），要么问。
///
/// 一个专门用来定位 bug 的工具给出错误的位置，比没有这个工具更糟
/// （`sim::hash::SEGMENT_BOUNDS` 的注释里记着同一条教训的另一半）。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `cap` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_segment_name(i: u32, out: *mut u8, cap: u32) -> u32 {
    if out.is_null() || i as usize >= sim::hash::SEGMENTS {
        return 0;
    }
    let name = sim::hash::SEGMENT_NAMES[i as usize].as_bytes();
    if (cap as usize) < name.len() {
        return 0;
    }
    core::slice::from_raw_parts_mut(out, name.len()).copy_from_slice(name);
    name.len() as u32
}

// ── 地形 ────────────────────────────────────────────────────────
//
// 把地形的一个矩形拷进调用方的缓冲区。只在 `TerrainCarved` 事件到达时调用，
// 不是每帧（§4.6）。一次 24 px 半径的爆炸是 49×49 ≈ 2.4 KB，与地图大小无关。
//
// 落选：`sim_terrain_ptr`（直接返回线性内存里的指针，零拷贝）——
// 它会把 `State` 的字段偏移变成跨语言契约，而"`State` 布局可以自由演进"
// 是整个 §3 的立足点。不值得为省一次 2 KB 拷贝去换。

/// 地形场的宽高。宿主用它分配那张 R8 纹理。
#[no_mangle]
pub extern "C" fn sim_terrain_w() -> u32 {
    sim::terrain::TW as u32
}

#[no_mangle]
pub extern "C" fn sim_terrain_h() -> u32 {
    sim::terrain::TH as u32
}

/// 实体阈值。shader 里那次比较用的就是这个数（§4.6）。
#[no_mangle]
pub extern "C" fn sim_terrain_solid() -> u32 {
    sim::terrain::SOLID as u32
}

/// 把 `[x0, x1) × [y0, y1)` 这块地形行优先紧排地拷进 `out`，
/// 返回写入的字节数；`out_len` 装不下就返回 0 且不写。
///
/// 矩形是**左闭右开**的，和 `sim::terrain::Rect` 一致。宿主拿到
/// `TerrainCarved(pos, radius)` 之后不自己算矩形，而是把事件那三个数字
/// 交给 [`sim_carved_rect`] —— 算法只有一份，所以两边不可能对不上。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `out_len` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_terrain_blit(
    state: *const u8,
    x0: u32,
    y0: u32,
    x1: u32,
    y1: u32,
    out: *mut u8,
    out_len: u32,
) -> u32 {
    if state.is_null() || out.is_null() {
        return 0;
    }
    let rect = Rect {
        x0: x0 as u16,
        y0: y0 as u16,
        x1: x1 as u16,
        y1: y1 as u16,
    };
    let dst = core::slice::from_raw_parts_mut(out, out_len as usize);
    (*(state as *const State)).terrain.blit(rect, dst) as u32
}

/// 一个 `TerrainCarved` 事件 → 要上传的矩形。
///
/// `ev` 指向事件缓冲里的某一条（偏移 `8 + i * sim_event_size()`），
/// `out` 收 `sim_rect_size()` 个字节。返回 [`OK`]。
///
/// 不是 `TerrainCarved` 的事件给的是空矩形（`w == h == 0`），
/// 宿主照常调 [`sim_terrain_blit`]，拿到 0 字节，什么都不传 ——
/// 于是宿主不需要在自己那边写一个 kind 的分支。
///
/// 本体是 `sim::Event::carved_rect`。那三步换算（定点取整、圆→矩形、
/// 裁到场内）**刻意不在宿主侧重写**：它们是派生数据，只该有一份实现
/// （§4.1），而宿主重写错了不会报错，只会让某块地形少刷一行像素。
///
/// # Safety
/// 见模块头的契约。`ev` 必须指向一条完整的事件。
#[no_mangle]
pub unsafe extern "C" fn sim_carved_rect(ev: *const Event, out: *mut Rect) -> i32 {
    if ev.is_null() || out.is_null() {
        return ERR_NULL;
    }
    *out = (*ev).carved_rect();
    OK
}

/// 钢梁会铺在哪、铺不铺得下去 —— 壳画预览用。
///
/// `weapon` / `aim` / `power` 由壳给，不从 `State.turn` 读：预览要跟着玩家**已经请求过**的
/// 角度和力度走（那 100 ms，见 `sim-dev` 的 `controls.rs`）。本体是 `sim::step::girder_target`
/// —— 和 `step.rs::fire_girder` 铺下去的是同一个判断，壳不自己算（§4.1）：自己算的话
/// 差一格的症状是"预览画在岸上、钢梁铺在水里"，漏一条规则的症状是"预览是实线的、按开火
/// 却没铺"。
///
/// 返回 `1` = 铺得下去，`out` 是那块矩形；`0` = 是钢梁但此刻铺不下去（这一队的根数用完了、
/// 出界、碰到了水、压着虫子）：`out` 是几何上的那块矩形（出界则是空矩形），壳画成虚线；
/// [`ERR_NOT_GIRDER`] = 这个槽位不是钢梁。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向 `sim_rect_size()` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_girder_rect(
    state: *const u8,
    weapon: u16,
    aim: u16,
    power: u16,
    out: *mut Rect,
) -> i32 {
    if state.is_null() || out.is_null() {
        return ERR_NULL;
    }
    *out = Rect::EMPTY;
    let s = &*(state as *const State);
    let w = s.weapons.get(weapon);
    if !w.girder() {
        return ERR_NOT_GIRDER;
    }
    let cur = s.turn.worm as usize;
    if s.worms.get(cur).is_none() {
        return 0;
    }
    match girder_target(s, cur, w, aim, power) {
        Some(r) => {
            *out = r;
            1
        }
        // 铺不下去：矩形照样给（出界的话 `girder_rect` 给 `None`，`out` 留空），壳画成虚线。
        None => {
            *out = w
                .girder_rect(s.worms[cur].centre_fx(), aim, power)
                .unwrap_or(Rect::EMPTY);
            0
        }
    }
}

// ── golden 场景：宿主自检用 ──────────────────────────────────────
//
// 这一段**不是游戏逻辑**，是 §3.5 那条「每个目标都能自己判断对不对」
// 在 FFI 上的落地：期望答案跟着场景一起走（`sim::golden` 的理由 #3），
// 宿主不需要从别处拿一个参考值过来比，少一条可能出错的信道。
//
// 宿主开局前跑一遍这个场景，就能回答「我加载的这个 sim 和我以为的
// 那个 sim 是同一个吗」—— 而这个问题在 lockstep 里值一局游戏。
//
// 注意 `sim_golden_script` 给的是**参考输入**，不是宿主该走的路径：
// 宿主自己填 `InputFrame` 才是真实路径（服务端填，§5.2）。两份一比，
// 「宿主把布局填错了」和「场景本身改了」就是两条不同的诊断。

#[no_mangle]
pub extern "C" fn sim_golden_ticks() -> u32 {
    golden::M0_TICKS
}

/// 场景的 `SimSpec.seed`。重力和风由宿主自己填 —— 那两个数来自开局契约
/// （§6.4），不来自 sim。整份契约的**参考值**见 [`sim_golden_spec`]。
#[no_mangle]
pub extern "C" fn sim_golden_seed() -> u64 {
    golden::M0_SEED
}

/// 场景那份开局契约的**参考值**，拷进 `out`（`sim_spec_size()` 字节）。
///
/// 和 [`sim_golden_script`] 完全同一个用途，不是同一条路径：宿主**自己填**
/// 那 24 个字节才是真实路径（服务端填 `BattleSpec`，§6.4），这个函数是
/// 用来**对照**的。
///
/// M1 时契约只有三个字段（种子、重力、风），宿主手填一遍很难填错。
/// M2 变成七个 —— 而填错任何一个的症状都只是"哈希不对"，一个不指向
/// 任何地方的诊断。两份一比，"宿主把契约填错了"和"场景本身改了"
/// 就是两条不同的诊断。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `sim_spec_size()` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_golden_spec(out: *mut SimSpec) -> i32 {
    if out.is_null() {
        return ERR_NULL;
    }
    *out = golden::spec();
    OK
}

/// `sim_load_test_map` 该用的种子。矩阵每一格铺的都是这一张图。
#[no_mangle]
pub extern "C" fn sim_golden_map_seed() -> u64 {
    golden::M0_MAP_SEED
}

/// 跑满 `sim_golden_ticks()` 之后 `sim_hash` 该给出的数。
#[no_mangle]
pub extern "C" fn sim_golden_hash() -> u64 {
    golden::M0_HASH
}

#[no_mangle]
pub extern "C" fn sim_golden_script_len() -> u32 {
    golden::M0_SCRIPT.len() as u32
}

/// 把参考输入拷进 `out`（`cap` 个 `InputFrame`），返回写入的条数。
/// 装不下就返回 0 且**一条都不写** —— 和 [`sim_terrain_blit`] 同一个约定。
///
/// # Safety
/// 见模块头的契约。`out` 必须能装 `cap` 个 `InputFrame`。
#[no_mangle]
pub unsafe extern "C" fn sim_golden_script(out: *mut InputFrame, cap: u32) -> u32 {
    let n = golden::M0_SCRIPT.len();
    if out.is_null() || (cap as usize) < n {
        return 0;
    }
    core::slice::from_raw_parts_mut(out, n).copy_from_slice(&golden::M0_SCRIPT);
    n as u32
}

// ── 录像容器 `.wrpl`（§10） ──────────────────────────────────────
//
// 宿主负责 I/O（`os.WriteFile` / `File` / 对象存储 PUT），这里负责
// **布局和判据**。分工的理由和 golden 场景同一条（§3.5）：
// 每个宿主自己写一遍"这份录像合法吗"，就会有一个宿主漏掉某一条，
// 而它漏掉的那一条正是出事那天要用的。
//
// 落选：`sim_replay_write(path)` —— sim 是 `no_std`，它连文件这个概念
// 都没有，而给它一个就等于把 I/O 搬进确定性边界里面。

/// 头部字节数（128）。宿主按它定位第一帧。
#[no_mangle]
pub extern "C" fn sim_replay_header_size() -> u32 {
    sim::replay::HEADER_BYTES as u32
}

/// 一份 `n` 帧的版本 1 录像有多少字节。版本 2 再加 `sim_content_size()`。
///
/// 宿主**不该自己算** `128 + 20 * n`：那两个常量在它那边各是一份手抄，
/// 而算错的症状是读最后一帧时少 20 个字节 —— 一局少放一次开火，
/// 然后回放报 `StateHash`，一条指向物理的诊断。
#[no_mangle]
pub extern "C" fn sim_replay_file_size(frame_count: u32) -> u32 {
    sim::replay::file_bytes(frame_count) as u32
}

/// golden 场景作为一份录像的头部，拷进 `out`（`sim_replay_header_size()` 字节）。
///
/// 宿主拿它 + [`sim_golden_script`] 就能在磁盘上拼出一份完整的 `.wrpl`，
/// 再读回来交给 [`sim_replay_run`] —— 于是"文件格式对不对"这件事
/// 是被走过的，不是被声明的。
///
/// 头部里那三个期望哈希是 `sim::golden` 里**写下来的常量**，不是跑出来的：
/// 一份自己算出期望答案再和自己比的录像永远通过。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `sim_replay_header_size()` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_golden_replay_header(out: *mut ReplayHeader) -> i32 {
    if out.is_null() {
        return ERR_NULL;
    }
    *out = golden::header();
    OK
}

/// 头部和帧的结构合法吗（**不跑模拟**）。合法返回 [`OK`]，否则返回
/// `-(kind as i32)`。
///
/// 宿主在读完文件、分配 531 KB 的 `State` **之前**先问这一句。
/// 检查的是 magic、容器格式版本、sim 协议版本、帧数、帧序、帧是否
/// 落在局内。内容块由 [`sim_replay_run_with_content`] 在开局时校验。
///
/// 错误码取负是为了和 [`ERR_NULL`] 同一个约定：负数 = 失败。
/// `kind` 的名字向 [`sim_replay_error_name`] 问，别在宿主侧抄一份。
///
/// # Safety
/// 见模块头的契约。`frames` 必须指向 `n` 个连续的 `InputFrame`。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_validate(
    hdr: *const ReplayHeader,
    frames: *const InputFrame,
    n: u32,
) -> i32 {
    if hdr.is_null() {
        return ERR_NULL;
    }
    let f: &[InputFrame] = if n == 0 || frames.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(frames, n as usize)
    };
    match (*hdr).validate(f) {
        Ok(()) => OK,
        Err(e) => -(e.kind as i32),
    }
}

/// 放一份录像：开局 → 验内容 → 跑满 `tick_count` → 和期望哈希比。
///
/// 成功返回 [`OK`] 并把终局哈希写进 `out_hash`；失败返回
/// `-(kind as i32)`，并把头部声明的值写进 `out_hash[0]`、实际算出来的
/// 值写进 `out_hash[1]`。
///
/// **两个数都给，因为只给一个没用**：诊断是"期待 A 得到 B"，而宿主
/// 自己手里只有文件里那个 A。
///
/// `out_hash` 要能装两个 u64。成功时第二个写 0。
///
/// # Safety
/// 见模块头的契约。`frames` 指向 `n` 个连续的 `InputFrame`，
/// `out_hash` 指向至少 16 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_run(
    hdr: *const ReplayHeader,
    frames: *const InputFrame,
    n: u32,
    state: *mut u8,
    scratch: *mut u8,
    events: *mut u8,
    out_hash: *mut u64,
) -> i32 {
    sim_replay_run_with_content(
        hdr,
        frames,
        n,
        core::ptr::null(),
        state,
        scratch,
        events,
        out_hash,
    )
}

/// 放一份带有可选内容块的录像。空指针表示版本 1 的内建内容。
///
/// # Safety
/// 同 [`sim_replay_run`]。非空的 `content` 须指向至少 `sim_content_size()`
/// 个可读字节，可以未对齐。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_run_with_content(
    hdr: *const ReplayHeader,
    frames: *const InputFrame,
    n: u32,
    content: *const u8,
    state: *mut u8,
    scratch: *mut u8,
    events: *mut u8,
    out_hash: *mut u64,
) -> i32 {
    if hdr.is_null() || state.is_null() || scratch.is_null() || events.is_null() {
        return ERR_NULL;
    }
    let f: &[InputFrame] = if n == 0 || frames.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(frames, n as usize)
    };
    let s = &mut *(state as *mut State);
    let scr = &mut *(scratch as *mut Scratch);
    let ev = &mut *(events as *mut EventSink);

    let content: Option<Content> = (!content.is_null()).then(|| {
        bytemuck::pod_read_unaligned(core::slice::from_raw_parts(
            content,
            core::mem::size_of::<Content>(),
        ))
    });
    let (code, a, b) =
        match sim::replay::replay_with_content(&*hdr, f, content.as_ref(), s, scr, ev) {
            Ok(h) => (OK, h, 0),
            Err(e) => (-(e.kind as i32), e.expected, e.found),
        };
    if !out_hash.is_null() {
        let dst = core::slice::from_raw_parts_mut(out_hash, 2);
        dst[0] = a;
        dst[1] = b;
    }
    code
}

/// 只做回放的第一步：校验开局契约、按头部把 `state` 摆到 tick 0。**不推进**。
///
/// 配合 [`sim_replay_drive_until`]：可见播放器 / "停在第 N tick"的排查工具从 tick 0 开始，
/// 再按自己的时钟推进。两者之间 `state` 必须不被别人碰。
///
/// 返回值和 [`sim_replay_run_with_content`] 同一套（`OK` 或 `-(kind as i32)`，
/// `out_hash[0]` / `[1]` 在内容 / 地图指纹不对时分别写声明的和实际的）。
///
/// # Safety
/// 同 [`sim_replay_run_with_content`]；`out_hash` 要么空、要么指向 16 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_open_with_content(
    hdr: *const ReplayHeader,
    frames: *const InputFrame,
    n: u32,
    content: *const u8,
    state: *mut u8,
    out_hash: *mut u64,
) -> i32 {
    if hdr.is_null() || state.is_null() {
        return ERR_NULL;
    }
    let f: &[InputFrame] = if n == 0 || frames.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(frames, n as usize)
    };
    let s = &mut *(state as *mut State);
    let content: Option<Content> = (!content.is_null()).then(|| {
        bytemuck::pod_read_unaligned(core::slice::from_raw_parts(
            content,
            core::mem::size_of::<Content>(),
        ))
    });
    match sim::replay::open_checked(&*hdr, f, content.as_ref(), s) {
        Ok(()) => OK,
        Err(e) => {
            if !out_hash.is_null() {
                let dst = core::slice::from_raw_parts_mut(out_hash, 2);
                dst[0] = e.expected;
                dst[1] = e.found;
            }
            -(e.kind as i32)
        }
    }
}

/// 回放的第二步：从 `state.tick` 一直推进到 `until`（不越过录像里的总 tick 数也不校验 ——
/// 那是 [`sim_replay_open_with_content`] 已经做过的），返回停下时的 tick。
///
/// 这是整局回放、`golden` 的驱动和 rejoin 共用的那一个 [`sim::replay::drive`]：停在第 N tick
/// 和放到底的差别只是 `until`，所以"-at 等于总 tick 数"必须和整局放出来同一个哈希。
///
/// # Safety
/// 见模块头的契约。`state` / `scratch` / `events` 是三块缓冲；`state` 必须是
/// [`sim_replay_open_with_content`] 摆好的那一个。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_drive_until(
    frames: *const InputFrame,
    n: u32,
    until: u32,
    state: *mut u8,
    scratch: *mut u8,
    events: *mut u8,
) -> u32 {
    if state.is_null() || scratch.is_null() || events.is_null() {
        return u32::MAX;
    }
    let f: &[InputFrame] = if n == 0 || frames.is_null() {
        &[]
    } else {
        core::slice::from_raw_parts(frames, n as usize)
    };
    let s = &mut *(state as *mut State);
    let scr = &mut *(scratch as *mut Scratch);
    let ev = &mut *(events as *mut EventSink);
    sim::replay::drive(s, scr, ev, f, until);
    s.tick
}

/// 一个拒绝原因的名字，ASCII。写进 `out`，返回写了几个字节；
/// `kind` 非法或缓冲太小返回 `0`。
///
/// 第三次出现同一条理由（见 [`sim_event_kind_name`]、[`sim_segment_name`]）：
/// 宿主手里只有一个数字，而把那个数字变成人话的那张表要么在 sim 这边
/// 只有一份，要么在每个宿主里各有一份会漂移的副本。
///
/// 这一族尤其不能抄错 —— 它的全部用途就是在出事那天告诉人出了什么事。
/// 把 `ContentHash`（内容版本不对，别放了）印成 `StateHash`（物理回归，
/// 去看 diff）会让人往完全错误的方向查。
///
/// `kind` 的合法范围是 `1..=sim_replay_max_error()`。
///
/// # Safety
/// 见模块头的契约。`out` 必须指向至少 `cap` 个可写字节。
#[no_mangle]
pub unsafe extern "C" fn sim_replay_error_name(kind: u32, out: *mut u8, cap: u32) -> u32 {
    if out.is_null() || kind > u8::MAX as u32 {
        return 0;
    }
    let name = match sim::ReplayErrorKind::from_u8(kind as u8) {
        Some(k) => k.name().as_bytes(),
        None => return 0,
    };
    if (cap as usize) < name.len() {
        return 0;
    }
    core::slice::from_raw_parts_mut(out, name.len()).copy_from_slice(name);
    name.len() as u32
}

/// 最大的合法拒绝原因。宿主用它把 `1..=N` 逐个问一遍，验自己那份表。
#[no_mangle]
pub extern "C" fn sim_replay_max_error() -> u32 {
    sim::replay::MAX_ERROR_KIND as u32
}

// ── 对手（bot）：本地一局用，只有原生库有 ──────────────────────────────
//
// 热座（Unity 的壳）里对手那一队由 Rust 的 bot 来打：宿主每个 tick 调一次
// [`sim_bot_think`]，拿回这一 tick 该喂给 sim 的帧（`Thinker` 自己记着"这个回合的
// 最后一步发过没有"和走路那一步要等到期的"松开"帧）。逻辑一行不在这里 —— 全在
// `bot::seat`，这里只有指针。wasm 那一列不编这一段（`Cargo.toml` 里 `bot` 按目标依赖）。

/// [`sim_bot_think`] 交回来的几个数（`bot::Report` 里宿主用得上的那几项，`decided` 为 0
/// 时除 `frames` / `decisions` 外都没有意义）。
#[cfg(not(target_arch = "wasm32"))]
#[repr(C)]
pub struct BotDecision {
    /// 这一 tick 到期、已经写进 `out` 的帧数。
    pub frames: u32,
    /// 这个 bot 到现在真的想过几次（累计）。
    pub decisions: u32,
    /// 这次搜了多少个候选。
    pub nodes: u32,
    /// 这次想了多少毫秒（墙上时间，只给日志看：预算按节点数，不按它）。
    pub millis: u32,
    /// 1 = 这一 tick 真的想了一次（轮不到 / 这个回合发过了 / 还在前奏里都是 0）。
    pub decided: u8,
    /// 1 = 这一步是前奏：虫子落稳之后还会再想一次开火。
    pub prelude: u8,
    /// 1 = 这一步是结束回合（没有炮值得开）。
    pub passed: u8,
    /// 1 = 预算截断了搜索。
    pub budget_exhausted: u8,
}

/// 一个替 `seat` 想的 bot（默认配置，`BotConfig::default()`）。`seat` 不在 `0..MAX_TEAMS` 里
/// 返回 null。用完 [`sim_bot_free`]。
#[cfg(not(target_arch = "wasm32"))]
#[no_mangle]
pub extern "C" fn sim_bot_new(seat: u8) -> *mut Thinker {
    if usize::from(seat) >= MAX_TEAMS {
        return core::ptr::null_mut();
    }
    Box::into_raw(Box::new(Thinker::new(seat, BotConfig::default())))
}

/// 想一步：把 `state` 此刻的局面拷给 bot（宿主那份一个字节不动），到期的帧写进 `out`。
/// 返回 [`OK`]；帧比 `cap` 多返回 [`ERR_SMALL_BUFFER`]，什么都没写。
///
/// 帧的 `tick` 已经是绝对 tick，而且都等于 `state` 此刻的 tick：宿主拿回去马上喂给
/// [`sim_step_ffi`]。
///
/// # Safety
/// `bot` 必须是 [`sim_bot_new`] 给的、还没 [`sim_bot_free`] 过的；`state` 见模块头的契约；
/// `out` 指向至少 `cap` 个 `InputFrame`（`cap` 为 0 时可以是 null）；`dec` 可写。
#[cfg(not(target_arch = "wasm32"))]
#[no_mangle]
pub unsafe extern "C" fn sim_bot_think(
    bot: *mut Thinker,
    state: *const u8,
    out: *mut InputFrame,
    cap: u32,
    dec: *mut BotDecision,
) -> i32 {
    if bot.is_null() || state.is_null() || dec.is_null() {
        return ERR_NULL;
    }
    let s = &*(state as *const State);
    let mut due: Vec<InputFrame> = Vec::new();
    let rep = (*bot).think(s, &mut due);
    if due.len() > cap as usize {
        return ERR_SMALL_BUFFER;
    }
    if !due.is_empty() {
        core::ptr::copy_nonoverlapping(due.as_ptr(), out, due.len());
    }
    *dec = match rep {
        Some(r) => BotDecision {
            frames: due.len() as u32,
            decisions: (*bot).decisions(),
            nodes: r.nodes,
            millis: r.millis,
            decided: 1,
            prelude: u8::from(r.prelude),
            passed: u8::from(r.passed),
            budget_exhausted: u8::from(r.budget_exhausted),
        },
        None => BotDecision {
            frames: due.len() as u32,
            decisions: (*bot).decisions(),
            nodes: 0,
            millis: 0,
            decided: 0,
            prelude: 0,
            passed: 0,
            budget_exhausted: 0,
        },
    };
    OK
}

/// 下一次 [`sim_bot_think`] 会不会去想（轮到它、这个回合的最后一步还没发出去）：1 或 0。
/// 宿主据此把想的那几步交给工作线程（[`sim_bot_think`] 零点几秒，期间宿主不能动 `state`、也不能再调
/// 这个 bot），其余的 tick 在主线程调它只拿到期的帧（几微秒）。
///
/// # Safety
/// `bot` 必须是 [`sim_bot_new`] 给的、还没 [`sim_bot_free`] 过的，而且此刻没有别的线程在用它；`state` 见模块头的契约。
#[cfg(not(target_arch = "wasm32"))]
#[no_mangle]
pub unsafe extern "C" fn sim_bot_wants_think(bot: *const Thinker, state: *const u8) -> i32 {
    if bot.is_null() || state.is_null() {
        return ERR_NULL;
    }
    i32::from((*bot).wants_think(&*(state as *const State)))
}

/// 放掉 [`sim_bot_new`] 给的 bot。null 不做事。
///
/// # Safety
/// `bot` 必须是 [`sim_bot_new`] 给的，而且不能被放第二次。
#[cfg(not(target_arch = "wasm32"))]
#[no_mangle]
pub unsafe extern "C" fn sim_bot_free(bot: *mut Thinker) {
    if !bot.is_null() {
        drop(Box::from_raw(bot));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // `sim_dir`：瞄准角（1024 步整圈，和 `Turn.aim` 同一个数）→ 发射方向，Q16.16。0 = 右、256 = 下（sim 的 y 朝下）、
    // 512 = 左；一整圈绕回 0；空指针是 `ERR_NULL`。
    #[test]
    fn sim_dir_is_the_launch_direction() {
        unsafe {
            let mut d = Vec2::ZERO;
            assert_eq!(sim_dir(0, &mut d), OK);
            assert_eq!((d.x.to_bits(), d.y.to_bits()), (65_536, 0));
            assert_eq!(sim_dir(256, &mut d), OK);
            assert_eq!((d.x.to_bits(), d.y.to_bits()), (0, 65_536));
            assert_eq!(sim_dir(512, &mut d), OK);
            assert_eq!((d.x.to_bits(), d.y.to_bits()), (-65_536, 0));
            assert_eq!(sim_dir(1024, &mut d), OK);
            assert_eq!(d.x.to_bits(), 65_536);
            assert_eq!(sim_dir(0, std::ptr::null_mut()), ERR_NULL);
        }
    }

    // 开局四步（`sim_init` 注释里那四行），走的都是宿主走的导出；缓冲和宿主一样是一块普通字节。
    fn open(seed: u64) -> Vec<u8> {
        unsafe {
            let spec = SimSpec::m0_default(seed);
            let mut state = vec![0u8; sim_state_size() as usize];
            assert_eq!(sim_init(state.as_mut_ptr(), &spec), OK);
            assert_eq!(
                sim_load_test_map(state.as_mut_ptr(), golden::M0_MAP_SEED),
                OK
            );
            assert_eq!(sim_load_default_weapons(state.as_mut_ptr()), OK);
            assert_eq!(
                sim_place_worms(state.as_mut_ptr(), &spec),
                spec.teams as i32 * spec.worms_per_team as i32
            );
            state
        }
    }

    // 空输入推一个 tick（`sim_step_ffi`；n == 0 时 `inputs` 允许为 null）。
    fn step(state: &mut [u8]) {
        unsafe {
            let mut scratch = vec![0u8; sim_scratch_size() as usize];
            let mut events = vec![0u8; sim_event_buf_size() as usize];
            assert_eq!(
                sim_step_ffi(
                    state.as_mut_ptr(),
                    scratch.as_mut_ptr(),
                    std::ptr::null(),
                    0,
                    events.as_mut_ptr()
                ),
                OK
            );
        }
    }

    fn direct(state: &[u8]) -> (i32, i32) {
        let s = unsafe { &*(state.as_ptr() as *const State) };
        (s.wind.to_bits(), s.wind_max.to_bits())
    }

    // `sim_wind`：这一回合的风和这一局的风力上限原样交出来（`State.wind` / `State.wind_max`，Q16.16），空指针是 `ERR_NULL`。
    // 开局那一步之后、走进第一个回合之后各读一次：两次都和直接读 `State` 一样；上限始终是 `spec.wind_max`；
    // 风的绝对值不超过上限；同一个种子再开一局、走同一步，是同一个风（seed 7 第 1 tick 的值钉死 —— Unity 冒烟那条
    // `client   wind  tick 1` 行报的就是这个数，两边各自读一次，必须一样）。
    #[test]
    fn sim_wind_hands_out_the_turns_wind() {
        unsafe {
            let mut w = Vec2::ZERO;
            assert_eq!(sim_wind(std::ptr::null(), &mut w), ERR_NULL);
            let spec = SimSpec::m0_default(7);
            let mut a = open(7);
            assert_eq!(sim_wind(a.as_ptr(), std::ptr::null_mut()), ERR_NULL);
            assert_eq!(sim_wind(a.as_ptr(), &mut w), OK);
            assert_eq!((w.x.to_bits(), w.y.to_bits()), direct(&a));
            assert_eq!(w.y.to_bits(), spec.wind_max.to_bits());
            step(&mut a);
            assert_eq!(sim_wind(a.as_ptr(), &mut w), OK);
            assert_eq!((w.x.to_bits(), w.y.to_bits()), direct(&a));
            assert_eq!(w.y.to_bits(), spec.wind_max.to_bits());
            assert!(
                w.x.to_bits().abs() <= w.y.to_bits(),
                "wind {} beyond max {}",
                w.x.to_bits(),
                w.y.to_bits()
            );
            let mut b = open(7);
            step(&mut b);
            let mut w2 = Vec2::ZERO;
            assert_eq!(sim_wind(b.as_ptr(), &mut w2), OK);
            assert_eq!(w2.x.to_bits(), w.x.to_bits());
            assert_eq!(w2.y.to_bits(), w.y.to_bits());
            assert_eq!(w.x.to_bits(), -433, "seed 7, tick 1: wind bits (pinned)");
        }
    }
}
