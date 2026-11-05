//! 伪随机数。
//!
//! 三条要求，缺一不可：
//! 1. **状态在 `State` 里。** 不是全局的、不是线程局部的 —— 否则两边不同步。
//! 2. **纯整数、无平台相关宽度假设。** 全部 `u64` 环绕运算。
//! 3. **可审查。** SplitMix64 是 6 行，一眼能读完（§0.5）。
//!
//! 选 SplitMix64 而不是 xoshiro/PCG：质量对一个游戏足够，而**行数最少**。
//! 这是 §0.5「核心玩法路径上可审查性优先」的直接应用。

use bytemuck::{Pod, Zeroable};

#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Rng {
    s: u64,
}

impl Rng {
    #[inline]
    pub const fn new(seed: u64) -> Rng {
        Rng { s: seed }
    }

    #[inline]
    pub fn next_u64(&mut self) -> u64 {
        self.s = self.s.wrapping_add(0x9E37_79B9_7F4A_7C15);
        let mut z = self.s;
        z = (z ^ (z >> 30)).wrapping_mul(0xBF58_476D_1CE4_E5B9);
        z = (z ^ (z >> 27)).wrapping_mul(0x94D0_49BB_1331_11EB);
        z ^ (z >> 31)
    }

    #[inline]
    pub fn next_u32(&mut self) -> u32 {
        // 取高 32 位：SplitMix64 的低位质量略差。
        (self.next_u64() >> 32) as u32
    }

    /// `[0, n)` 上的随机整数。`n == 0` 返回 0。
    ///
    /// 用乘法-移位（Lemire 的第一步），**不做拒绝采样**。
    /// 偏差约 2⁻³²，对游戏完全无关；换来的是**迭代次数恒为 1**。
    ///
    /// 这是刻意的取舍：拒绝采样在最坏情况下迭代次数无界，而房间是单 goroutine
    /// （§7），任何无界循环都是一个潜在的卡房间机制。和 `MAX_SUBSTEPS`
    /// 是同一类考虑 —— 宁可接受一点偏差，不接受一个无界循环。
    #[inline]
    pub fn below(&mut self, n: u32) -> u32 {
        if n == 0 {
            return 0;
        }
        (((self.next_u32() as u64) * (n as u64)) >> 32) as u32
    }

    /// `[lo, hi]` 闭区间。`lo > hi` 返回 `lo`。
    #[inline]
    pub fn range(&mut self, lo: i32, hi: i32) -> i32 {
        if lo >= hi {
            return lo;
        }
        lo + self.below((hi - lo + 1) as u32) as i32
    }
}
