//! # sim —— 游戏的全部规则
//!
//! 一条总纲（OVERVIEW §0）：
//!
//! > **模拟是纯函数。只传输入，不传状态。确定性由编译器和 CI 保证，不靠纪律。**
//!
//! ## 这个 crate 的属性就是大半个确定性边界
//!
//! | 禁止出现 | 谁来守 |
//! |---|---|
//! | 浮点超越函数 | `#![no_std]` —— 符号不存在 |
//! | 浮点四则运算 | `#![deny(clippy::float_arithmetic)]` + `Fx` 不提供任何浮点转换 |
//! | `Vec`/`HashMap`/`Box`/任何分配 | `no_std` 无 allocator |
//! | 哈希表迭代顺序 | `no_std` 无 `HashMap` |
//! | 系统随机 / 时钟 / 线程 / I/O | `no_std` 无这些接口 |
//! | 未初始化内存读取 | `#![forbid(unsafe_code)]` |
//! | 指针参与排序或比较 | `State` 里没有指针（`Pod` 保证） |
//!
//! **第二列大半格子写的是 `no_std`。** 一个 crate 属性替掉十条人工纪律。
//!
//! ## `forbid(unsafe_code)` 和 FFI 怎么共存
//!
//! 不共存 —— 它们在**两个 crate** 里。本 crate 零 unsafe；全部 unsafe
//! 集中在 `sim-ffi` 那约 60 行里，它是唯一需要逐行审的地方。
//! 这是 §0.5 可审查性原则的直接应用：**把不安全的部分做小，而不是做好。**

#![no_std]
#![forbid(unsafe_code)]
#![deny(clippy::float_arithmetic)]
#![warn(missing_debug_implementations)]

pub mod content;
pub mod event;
pub mod fx;
pub mod golden;
pub mod hash;
pub mod input;
pub mod isqrt;
pub mod replay;
pub mod rng;
pub mod rules;
pub mod scratch;
pub mod state;
pub mod step;
pub mod terrain;
pub mod trig;
mod trig_table;
pub mod turn;
pub mod undo;
pub mod view;
pub mod weapon;
pub mod worm;

pub use event::{Event, EventKind, EventSink};
pub use fx::{Fx, Vec2};
pub use input::{InputFrame, IntentKind};
pub use replay::{ReplayError, ReplayErrorKind, ReplayHeader};
pub use scratch::Scratch;
pub use state::{SimSpec, State};
pub use step::{sim_step, sim_step_speculative};
pub use terrain::{Rect, Terrain};
pub use turn::{Turn, TurnPhase};
pub use undo::{Undo, UndoLog};
pub use view::{render_view, RenderView};
pub use weapon::{Weapon, WeaponTable};
pub use worm::Worm;

/// sim 的语义版本。**版本倾斜不是要容忍，是要禁止**（§5.6）——
/// 服务端和客户端这个数不一致就拒绝开局。
///
/// M2 动了三件对外可见的东西（`InputFrame` 的 `Fire` 语义、`SimSpec` 的
/// 大小、`RenderView` 的布局），所以这个数从 1 变成 2。
/// **它必须跟着协议变**：不变的话旧宿主会连上新 sim，然后在第一次
/// 开火时静默分叉（§5.6 的那个坑）。
pub const SIM_VERSION: u32 = 3;
