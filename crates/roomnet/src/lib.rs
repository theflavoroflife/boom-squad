//! 房间网络：协议 + 锁步客户端，**不含窗口依赖**。
//!
//! ## 为什么这是一个 lib 而不是 `sim-dev` 里的一个模块
//!
//! `sim-dev` 用 minifb，而 minifb 在 Linux 上要 X11/Wayland —— 于是它在
//! **两个 CI 文件里都被排除在外**（`cargo clippy --workspace --exclude
//! sim-dev`）。锁步规则放进它等于放进一个没有闸的地方。
//!
//! 所以规则住在这里（无窗口、吃 `-D warnings`、有单元测试），`sim-dev`
//! 只是一个有头的消费者，而 [`bin/room-check`] 是一个无头的消费者 ——
//! 后者进闸表。**CI 验得到的那一半于是几乎等于全部逻辑。**
//!
//! ## 它和 `hosts/roomcli` 是什么关系
//!
//! 两份独立的客户端实现，**留着两份是目的**：
//!
//! | | `hosts/roomcli` | `room-check`（这里） |
//! |---|---|---|
//! | 语言 | Go | Rust |
//! | sim | wasm（wazero） | **原生** |
//! | 协议 | `worms/msg.go` 手抄 | `wire.rs` 手抄 |
//!
//! 12 格确定性矩阵比的是**离线**哈希。这个 crate 让「原生和 wasm 在一条
//! 真实 TCP 连接上还相等吗」第一次有闸（`roomd-gates.sh` 的 `mixed`）。
//!
//! ## 这里没有游戏规则
//!
//! 一条也没有。客户端做四件事：分帧、把权威帧按 tick 入桶、在许可内
//! `sim_step`、在回合边界自报哈希。开局契约来自 `Welcome` 而不是自己拼，
//! 回合能不能操作问 `Turn::accepts_from` 而不是自己比相位 —— §4.1 的
//! "派生数据只有一份实现"在这里的形态。

pub mod client;
pub mod matchq;
pub mod wire;

pub use client::{read_ticket, Client, Config, Notice};
pub use matchq::{
    account, buy, catalog, fetch_replay, queue, roster, signin, wear, worn, Account, Queued,
    RosterSeat, ShopItem, Wallet, Who,
};
pub use wire::{
    Bye, Confirm, Frame, HashReport, Hello, Link, MsgType, NetError, NetResult, RejectReason,
    Welcome,
};

use sim::{InputFrame, SimSpec, State};

// ── 协议镜像：编译期，不是一道运行时闸 ──────────────────────────
//
// Go 宿主需要 `roomd -sizes` 那道闸，因为它**看不见** Rust 的类型 ——
// 它那份 20 字节的布局是手抄的，而手抄的东西必须和真东西对一遍。
//
// 这边看得见。所以同一件事写成编译期断言：改了 `InputFrame` 的布局而
// 忘了改协议常量，是一次**编译失败**，不是一次要记得去跑的检查
// （总纲 ①：确定性由编译器和 CI 保证，不靠纪律）。

const _: () = assert!(core::mem::size_of::<InputFrame>() == wire::INPUT_FRAME_BYTES);
const _: () = assert!(core::mem::size_of::<SimSpec>() == wire::SPEC_BYTES);
const _: () = assert!(core::mem::size_of::<sim::content::Content>() == wire::CONTENT_BYTES);

/// 一整份 `State` 必须装得进一帧。
///
/// 531,248 B 对 1 MiB 还有两倍余量，但地形长一倍（§4.10 提过 1024×1024）
/// 就会顶到上限 —— 那一天要改的是协议（分片或压缩），而这条断言是那一天
/// 唯一会说话的东西。`State` 不是 `const`-可求大小以外的任何东西，所以
/// 这里减掉的是信封和快照头两份开销，不是只减一份。
const _: () = assert!(
    core::mem::size_of::<State>()
        <= wire::MAX_FRAME_BYTES - wire::ENVELOPE_BYTES - wire::SNAPSHOT_HEADER_BYTES
);
