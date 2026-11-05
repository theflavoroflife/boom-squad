//! Q16.16 定点数。
//!
//! 设计要点（OVERVIEW §3.7）—— 三条都是**类型的性质**，不是调用点的纪律：
//!
//! 1. **饱和是唯一的溢出行为。** 于是 debug 和 release 在构造上恒等，
//!    不存在「忘记写 `Saturating<...>`」这回事。
//! 2. **除零不 trap。** `a / 0 = sign(a) * MAX`。武器参数是 JSON 且热重载，
//!    策划填了 0 应该得到一发飞得很怪的炮弹，而不是一个掉线的房间。
//! 3. **只有需要的运算存在。** 没有 `powf`、没有 `exp`、没有 `sqr`、
//!    没有任何浮点转换 —— 于是没人能调用它们。
//!
//! 取整方向：**乘和除都向 -∞ 取整（floor）**。统一是刻意的 ——
//! 否则 `a * b / c` 的取整方向取决于你写的顺序。

use bytemuck::{Pod, Zeroable};
use core::fmt;
use core::ops::{Add, AddAssign, Div, Mul, Neg, Sub, SubAssign};

/// 小数位数。16 位整数部分 + 16 位小数部分。
pub const FRAC_BITS: u32 = 16;

const FRAC_MASK: i32 = (1 << FRAC_BITS) - 1;

#[repr(transparent)]
#[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Default, Hash, Pod, Zeroable)]
pub struct Fx(i32);

/// i64 → i32 饱和narrowing。这是 `Fx` 里**唯一**会发生饱和的地方。
#[inline]
const fn sat(v: i64) -> i32 {
    if v > i32::MAX as i64 {
        i32::MAX
    } else if v < i32::MIN as i64 {
        i32::MIN
    } else {
        v as i32
    }
}

/// 向 -∞ 取整的除法。Rust 的 `/` 是向零取整，和 `>>` 不一致。
#[inline]
const fn floor_div(a: i64, b: i64) -> i64 {
    let q = a / b;
    let r = a % b;
    if r != 0 && ((r < 0) != (b < 0)) {
        q - 1
    } else {
        q
    }
}

impl Fx {
    pub const ZERO: Fx = Fx(0);
    pub const ONE: Fx = Fx(1 << FRAC_BITS);
    pub const HALF: Fx = Fx(1 << (FRAC_BITS - 1));
    pub const MIN: Fx = Fx(i32::MIN);
    pub const MAX: Fx = Fx(i32::MAX);
    /// 最小正值：1/65536。
    pub const EPS: Fx = Fx(1);

    /// 整数部分的范围：±32768。
    ///
    /// **这是 §3.7 记下的那条硬约束的来源**：任何平方量都不能在 `Fx` 里算。
    /// 1024² = 1 048 576 远超 32768。平方走整数像素空间（`i32`）。
    pub const INT_MAX: i32 = i32::MAX >> FRAC_BITS;
    pub const INT_MIN: i32 = i32::MIN >> FRAC_BITS;

    #[inline]
    pub const fn from_bits(bits: i32) -> Fx {
        Fx(bits)
    }

    #[inline]
    pub const fn to_bits(self) -> i32 {
        self.0
    }

    /// 整数 → 定点。超范围饱和。
    #[inline]
    pub const fn from_int(i: i32) -> Fx {
        Fx(sat((i as i64) << FRAC_BITS))
    }

    /// 有理数字面量：`Fx::ratio(-1, 2)` = -0.5。
    /// 只在常量定义里用（武器参数、重力），不在热路径上用。
    #[inline]
    pub const fn ratio(num: i32, den: i32) -> Fx {
        if den == 0 {
            return if num >= 0 { Fx::MAX } else { Fx::MIN };
        }
        Fx(sat(floor_div((num as i64) << FRAC_BITS, den as i64)))
    }

    /// **向 -∞ 取整**转整数。不是向零取整 —— 像素坐标需要 floor，
    /// 否则 x = -0.5 和 x = +0.5 会落到同一个像素。
    #[inline]
    pub const fn floor_int(self) -> i32 {
        self.0 >> FRAC_BITS
    }

    /// 小数部分，恒在 [0, 1)，负数也是。
    #[inline]
    pub const fn frac(self) -> Fx {
        Fx(self.0 & FRAC_MASK)
    }

    #[inline]
    pub const fn abs(self) -> Fx {
        Fx(self.0.saturating_abs())
    }

    #[inline]
    pub const fn signum(self) -> i32 {
        if self.0 > 0 {
            1
        } else if self.0 < 0 {
            -1
        } else {
            0
        }
    }

    #[inline]
    pub const fn min(self, other: Fx) -> Fx {
        if self.0 < other.0 {
            self
        } else {
            other
        }
    }

    #[inline]
    pub const fn max(self, other: Fx) -> Fx {
        if self.0 > other.0 {
            self
        } else {
            other
        }
    }

    #[inline]
    pub const fn clamp(self, lo: Fx, hi: Fx) -> Fx {
        self.max(lo).min(hi)
    }

    /// 乘一个整数标量。比 `self * Fx::from_int(k)` 范围更大 ——
    /// 不需要先把 k 搬进 Q16.16。
    #[inline]
    pub const fn mul_int(self, k: i32) -> Fx {
        Fx(sat((self.0 as i64) * (k as i64)))
    }

    /// 除一个整数标量。除零按符号饱和，和 `Div` 一致。
    #[inline]
    pub const fn div_int(self, k: i32) -> Fx {
        if k == 0 {
            return if self.0 >= 0 { Fx::MAX } else { Fx::MIN };
        }
        Fx(sat(floor_div(self.0 as i64, k as i64)))
    }

    // ── 刻意不提供的 ────────────────────────────────────────────
    //
    // sqr()    —— 平方会溢出（§3.7）。平方量走 i32 像素空间
    // sqrt()   —— 用 isqrt 在整数域算，见 crate::isqrt
    // powf/exp/ln —— sim 不需要
    // from_f32/to_f32 —— 零浮点。连转换函数都不存在，于是没有入口
}

impl Add for Fx {
    type Output = Fx;
    #[inline]
    fn add(self, rhs: Fx) -> Fx {
        Fx(self.0.saturating_add(rhs.0))
    }
}

impl Sub for Fx {
    type Output = Fx;
    #[inline]
    fn sub(self, rhs: Fx) -> Fx {
        Fx(self.0.saturating_sub(rhs.0))
    }
}

impl Neg for Fx {
    type Output = Fx;
    #[inline]
    fn neg(self) -> Fx {
        Fx(self.0.saturating_neg())
    }
}

impl Mul for Fx {
    type Output = Fx;
    #[inline]
    fn mul(self, rhs: Fx) -> Fx {
        // i32 × i32 恒在 i64 内，中间量不会溢出。
        // `>>` 是算术右移 = floor。
        Fx(sat(((self.0 as i64) * (rhs.0 as i64)) >> FRAC_BITS))
    }
}

impl Div for Fx {
    type Output = Fx;
    #[inline]
    fn div(self, rhs: Fx) -> Fx {
        if rhs.0 == 0 {
            // 除零不 trap。见本模块头注释第 2 条。
            return if self.0 >= 0 { Fx::MAX } else { Fx::MIN };
        }
        Fx(sat(floor_div((self.0 as i64) << FRAC_BITS, rhs.0 as i64)))
    }
}

impl AddAssign for Fx {
    #[inline]
    fn add_assign(&mut self, rhs: Fx) {
        *self = *self + rhs;
    }
}

impl SubAssign for Fx {
    #[inline]
    fn sub_assign(&mut self, rhs: Fx) {
        *self = *self - rhs;
    }
}

/// 纯整数运算的 Debug。`no_std` 下不能用浮点格式化。
impl fmt::Debug for Fx {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let neg = self.0 < 0;
        let a = (self.0 as i64).unsigned_abs();
        let int = a >> FRAC_BITS;
        let frac = ((a & (FRAC_MASK as u64)) * 10_000) >> FRAC_BITS;
        write!(f, "{}{}.{:04}", if neg { "-" } else { "" }, int, frac)
    }
}

// ── 二维向量 ────────────────────────────────────────────────────

#[repr(C)]
#[derive(Copy, Clone, PartialEq, Eq, Default, Debug, Pod, Zeroable)]
pub struct Vec2 {
    pub x: Fx,
    pub y: Fx,
}

impl Vec2 {
    pub const ZERO: Vec2 = Vec2 {
        x: Fx::ZERO,
        y: Fx::ZERO,
    };

    #[inline]
    pub const fn new(x: Fx, y: Fx) -> Vec2 {
        Vec2 { x, y }
    }

    #[inline]
    pub fn scale(self, k: Fx) -> Vec2 {
        Vec2::new(self.x * k, self.y * k)
    }

    /// 除一个整数标量。子步进用它切分位移（§4.3）。
    ///
    /// 不写成 `self.scale(Fx::ONE.div_int(n))`：那是先求倒数再乘，
    /// 两次取整，而且 n 大时倒数本身就被截成 0。
    #[inline]
    pub fn div_int(self, k: i32) -> Vec2 {
        Vec2::new(self.x.div_int(k), self.y.div_int(k))
    }

    /// 像素坐标（floor）。碰撞采样用这个，不用 `round`。
    #[inline]
    pub fn to_px(self) -> (i32, i32) {
        (self.x.floor_int(), self.y.floor_int())
    }

    // 刻意不提供 length() / length_sq()：
    // length_sq 会溢出（§3.7）。需要长度就 to_px() 之后走 isqrt。
}

// `Add`/`Sub` 走 trait 而不是同名的固有方法 —— 固有的 `add` 会和
// `std::ops::Add::add` 混淆（clippy::should_implement_trait），而逐分量
// 加减的语义本来就是运算符该有的样子。
impl Add for Vec2 {
    type Output = Vec2;
    #[inline]
    fn add(self, o: Vec2) -> Vec2 {
        Vec2::new(self.x + o.x, self.y + o.y)
    }
}

impl Sub for Vec2 {
    type Output = Vec2;
    #[inline]
    fn sub(self, o: Vec2) -> Vec2 {
        Vec2::new(self.x - o.x, self.y - o.y)
    }
}

impl AddAssign for Vec2 {
    #[inline]
    fn add_assign(&mut self, o: Vec2) {
        *self = *self + o;
    }
}

impl SubAssign for Vec2 {
    #[inline]
    fn sub_assign(&mut self, o: Vec2) {
        *self = *self - o;
    }
}
