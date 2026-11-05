//! `Scratch` —— `no_std` 没有堆，工作内存由宿主提供（OVERVIEW §3.1b）。
//!
//! 连通分量分析（悬空判定）需要一张 visited 位图和一个扫线栈。
//! 它们**不能放进 `State`**：否则快照、哈希、每房间内存全都为这 128 KB 买单。
//!
//! 由宿主（Go / Unity / `sim-dev`）分配一次，每次 `sim_step` 借给 sim。
//!
//! ## 一条必须用机制守的不变量
//!
//! > **sim 绝不读取 `scratch` 中自己本次尚未写入的字节。**
//!
//! 违反它，确定性就依赖于宿主交过来的内存初值 —— 而 wazero 的实例池
//! 和客户端的堆给出的垃圾值不一样。**这类 bug 能通过现有全部 CI，
//! 只在线上偶发不同步。**
//!
//! 守法是 CI 的 3 种预填（`0x00` / `0xFF` / PRNG）× 4 个目标 = 12 次
//! 同录像哈希比对（§3.5）。
//!
//! ## 为什么 M0 就要有它
//!
//! 即使"悬空坍塌"最终不做（§4.7），`Scratch` 也应当现在就进签名。
//! 现在是一行；到 M2 之后再加，要动宿主、壳、全部测试和录像容器。
//! 而它一旦存在，之后任何需要工作内存的 sim 特性都不再碰签名。
//!
//! ## ⚠️ M1 之后它仍然是空的，所以那条检查目前在空转
//!
//! 爆炸挖洞是**纯局部**操作（§4.1 选占用度而不是 SDF 的直接后果），
//! 不需要工作内存。唯一需要它的是悬空坍塌，而那一项范围上不做。
//! 于是：**12 格矩阵里"三种预填"那一维现在证明不了任何东西** ——
//! 没有一行代码读 `scratch`，三种预填当然给出同一个哈希。
//!
//! 写下来是因为一个空转的检查看起来和一个有效的检查一样绿。
//! 它从空转变成有效的那一刻，是第一次有代码读 `visited` 或 `spans` 的那一刻，
//! 而那时候这套机制已经在位了 —— 这正是现在就要有它的理由。

use crate::state::{WORLD_H, WORLD_W};
use bytemuck::{Pod, Zeroable};

/// visited 位图的 `u64` 字数。
pub const VISITED_WORDS: usize = (WORLD_W as usize * WORLD_H as usize) / 64;
/// 扫线跨段栈容量。
pub const MAX_SPANS: usize = 8192;

/// 扫线填充的一个跨段。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Span {
    pub y: u16,
    pub x0: u16,
    pub x1: u16,
    pub _pad: u16,
}

const _: () = assert!(core::mem::size_of::<Span>() == 8);

#[repr(C)]
#[derive(Copy, Clone, Pod, Zeroable)]
pub struct Scratch {
    /// 64 KB
    pub visited: [u64; VISITED_WORDS],
    /// 64 KB
    pub spans: [Span; MAX_SPANS],
    pub n_spans: u32,
    pub _pad: [u8; 4],
}

const _: () = assert!(core::mem::size_of::<Scratch>() == VISITED_WORDS * 8 + MAX_SPANS * 8 + 8);
/// 128 KB + 8 字节。
const _: () = assert!(core::mem::size_of::<Scratch>() == 131_080);

impl core::fmt::Debug for Scratch {
    /// 手写而不是 derive：derive 会打印 128 KB。
    /// 调试时想看的是"用了多少"，不是全部内容。
    fn fmt(&self, f: &mut core::fmt::Formatter<'_>) -> core::fmt::Result {
        f.debug_struct("Scratch")
            .field("visited_words", &VISITED_WORDS)
            .field("n_spans", &self.n_spans)
            .finish_non_exhaustive()
    }
}

impl Scratch {
    /// 把 visited 位图清零。
    ///
    /// **任何读取 visited 的算法必须先调用这个**，否则违反本模块的不变量。
    /// 不在 `sim_step` 开头无条件清 —— 64 KB 每帧清是浪费，而绝大多数帧
    /// 根本不碰 scratch。清的责任属于用它的那个算法。
    pub fn reset_visited(&mut self) {
        for w in self.visited.iter_mut() {
            *w = 0;
        }
    }

    #[inline]
    pub fn visited(&self, idx: usize) -> bool {
        (self.visited[idx >> 6] >> (idx & 63)) & 1 != 0
    }

    #[inline]
    pub fn set_visited(&mut self, idx: usize) {
        self.visited[idx >> 6] |= 1u64 << (idx & 63);
    }

    pub fn clear_spans(&mut self) {
        self.n_spans = 0;
    }

    /// 压入一个跨段。满了**静默丢弃** —— 规则写下来了，所以两边一致。
    /// 代价是坍塌分析在极端地形上可能漏掉一块，这比卡住一局好。
    pub fn push_span(&mut self, s: Span) {
        let i = self.n_spans as usize;
        if i < MAX_SPANS {
            self.spans[i] = s;
            self.n_spans += 1;
        }
    }

    pub fn pop_span(&mut self) -> Option<Span> {
        if self.n_spans == 0 {
            None
        } else {
            self.n_spans -= 1;
            Some(self.spans[self.n_spans as usize])
        }
    }
}
