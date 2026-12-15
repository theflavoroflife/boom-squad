//! 整数平方根。
//!
//! 自己写而不用 `u32::isqrt`（Rust 1.84+ 才稳定）。理由和否掉 `fixed` crate
//! 是同一条（OVERVIEW §3.7）：**sim 不该为一个标准库函数抬高 MSRV** ——
//! 主机工具链常年滞后，而 §16.6b 的 wasm2c 路线不该被一个版本号卡住。
//!
//! 这里没有近似问题：`isqrt(n)` 的定义是唯一的 ——
//! 满足 `r² ≤ n < (r+1)²` 的那个 `r`。实现用逐位（restoring）算法，
//! 只有移位、比较和减法，**没有乘法、没有除法、没有查表**。
//!
//! 正确性由 `tests/isqrt.rs` 的性质测试保证：对每个输入检查上面那条不等式。
//! 不是比对参考实现 —— 不等式**就是**定义。

use crate::fx::Fx;

/// `floor(sqrt(n))`。
#[inline]
pub const fn isqrt_u32(n: u32) -> u32 {
    let mut n = n;
    let mut rem: u32 = 0;
    let mut root: u32 = 0;
    let mut i = 0;
    while i < 16 {
        root <<= 1;
        rem = (rem << 2) | (n >> 30);
        n <<= 2;
        if root < rem {
            root += 1;
            rem -= root;
            root += 1;
        }
        i += 1;
    }
    root >> 1
}

/// `floor(sqrt(n))`，64 位输入。
///
/// 目前 sim 里用不到（最大的平方量是 `dx² + dy²`，2048² × 2 ≈ 8.4M，u32 够）。
/// 留着是因为它和 u32 版共用同一套性质测试，成本接近零；
/// 而一旦地图分辨率上调（§4.9 的 M1 复审项），不至于要现场加函数。
#[inline]
pub const fn isqrt_u64(n: u64) -> u64 {
    let mut n = n;
    let mut rem: u64 = 0;
    let mut root: u64 = 0;
    let mut i = 0;
    while i < 32 {
        root <<= 1;
        rem = (rem << 2) | (n >> 62);
        n <<= 2;
        if root < rem {
            root += 1;
            rem -= root;
            root += 1;
        }
        i += 1;
    }
    root >> 1
}

/// 两点间的整数距离，输入是**像素坐标**。
///
/// 签名刻意只接受 `i32` 像素而不是 `Fx`：平方量不能在 `Fx` 里算（§3.7）。
/// 这条约束因此被类型挡住，而不是靠注释提醒。
#[inline]
pub const fn dist_px(dx: i32, dy: i32) -> u32 {
    let d2 = (dx as i64) * (dx as i64) + (dy as i64) * (dy as i64);
    isqrt_u64(d2 as u64) as u32
}

/// 两个**定点**位移的长（像素）。绳索的约束每一 tick 都要在亚像素精度上量一次
/// "身体中心离钩点多远"，整数像素不够用。
///
/// 平方量照样不进 `Fx`：把 Q16.16 截到 Q8（1/256 像素）再平方。1024 像素在 Q8 下
/// 是 2^18，平方 2^36，`i64` 绰绰有余；结果搬回 Q16.16 也还在 `i32` 里。
#[inline]
pub fn hypot_fx(dx: Fx, dy: Fx) -> Fx {
    let (x, y) = ((dx.to_bits() >> 8) as i64, (dy.to_bits() >> 8) as i64);
    Fx::from_bits((isqrt_u64((x * x + y * y) as u64) << 8) as i32)
}
