//! 角度与三角函数。
//!
//! **sin/cos 查表，不用 CORDIC。** 理由（OVERVIEW §3.7）：
//! `cordic` crate 是 0.1.x 且**未声明误差界**，一次 patch 版本升级就能
//! 作废全部 golden 录像 —— 而 golden 录像是 §16.1/§17.7 列为永久保留的资产。
//!
//! > 一个 patch 版本号的提升，不该有能力作废三年的行为基线。
//!
//! 表不是 sin 的近似，**表就是 sin 在这个 sim 里的定义**。
//! 于是没有"精度够不够"的问题 —— 没有被逼近的对象。
//!
//! 瞄准角本来就是离散的（准星按步进移动），所以 1024 步不是妥协。
//! 1024 步 = 每步 0.35°，在 100 px 处对应 0.6 px 的落点差异。

use crate::fx::Fx;
use crate::trig_table::SIN;
use bytemuck::{Pod, Zeroable};

/// 整圈的步数，必须是 2 的幂（取模用位与）。
pub const ANGLE_BITS: u32 = 10;
pub const ANGLE_STEPS: u32 = 1 << ANGLE_BITS;
const ANGLE_MASK: u32 = ANGLE_STEPS - 1;
/// 90° 对应的步数。
pub const QUARTER: u32 = ANGLE_STEPS / 4;

/// 角度。整圈 = [`ANGLE_STEPS`]，环绕语义，不存在"超范围的角度"。
///
/// 环绕是用 `u16` + 位与实现的，所以**角度运算不会溢出也不会饱和** ——
/// 这是 `Angle` 不是 `Fx` 的原因。
#[repr(transparent)]
#[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Default, Debug, Hash, Pod, Zeroable)]
pub struct Angle(u16);

impl Angle {
    pub const ZERO: Angle = Angle(0);
    /// 90°，在屏幕坐标里是"向下"（y 轴朝下）。
    pub const QUARTER_TURN: Angle = Angle(QUARTER as u16);

    #[inline]
    pub const fn from_steps(s: i32) -> Angle {
        Angle(((s as u32) & ANGLE_MASK) as u16)
    }

    #[inline]
    pub const fn steps(self) -> u16 {
        self.0
    }

    /// 加步数，自动环绕。
    #[inline]
    pub const fn offset(self, d: i32) -> Angle {
        Angle::from_steps(self.0 as i32 + d)
    }
}

/// `sin(a)`。精确、无分支、一次数组索引。
#[inline]
pub fn sin(a: Angle) -> Fx {
    SIN[(a.0 as usize) & (ANGLE_MASK as usize)]
}

/// `cos(a) = sin(a + 90°)`。共用同一张表 —— 所以 cos 和 sin
/// **在构造上一致**，不存在两张表不同步的可能。
#[inline]
pub fn cos(a: Angle) -> Fx {
    SIN[((a.0 as u32 + QUARTER) & ANGLE_MASK) as usize]
}

/// 单位方向向量。发射炮弹用这个。
#[inline]
pub fn dir(a: Angle) -> crate::fx::Vec2 {
    crate::fx::Vec2::new(cos(a), sin(a))
}

// ── 刻意不提供 atan2 ────────────────────────────────────────────
//
// sim 不需要它：它只用在"把瞄准方向显示成角度"和"法线转角度"，
// 两件事都在表现层，用 C# 的 float 做没问题。
//
// 如果哪天 sim 真的需要（例如某个制导武器），正确做法仍然是查表
// （二维粗表 + 整数线性插值），不是引入 CORDIC。
