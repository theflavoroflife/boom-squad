//! `isqrt` 的性质测试。
//!
//! 这里**不和任何参考实现比**，因为整数平方根的定义是唯一的：
//!
//! > `r = isqrt(n)`  ⟺  `r² ≤ n < (r+1)²`
//!
//! 所以这条性质**就是规格**，不是对规格的近似检查。
//! 这也是不用 `core::isqrt`（1.84+）而自己写的理由之一：
//! 定义唯一，所以自己写没有"和标准库不一致"的风险（§3.7）。

use sim::isqrt::{dist_px, isqrt_u32, isqrt_u64};

/// 性质本身。
fn check_u32(n: u32) {
    let r = isqrt_u32(n);
    let r64 = r as u64;
    assert!(r64 * r64 <= n as u64, "r² > n at n={n} r={r}");
    assert!(
        (r64 + 1) * (r64 + 1) > n as u64,
        "(r+1)² ≤ n at n={n} r={r}"
    );
}

fn check_u64(n: u64) {
    let r = isqrt_u64(n);
    let r128 = r as u128;
    assert!(r128 * r128 <= n as u128, "r² > n at n={n} r={r}");
    assert!(
        (r128 + 1) * (r128 + 1) > n as u128,
        "(r+1)² ≤ n at n={n} r={r}"
    );
}

#[test]
fn exhaustive_small() {
    for n in 0..100_000u32 {
        check_u32(n);
    }
}

#[test]
fn exact_squares_and_their_neighbours() {
    // 完全平方数及其两侧是最容易写错的地方（差一错误在这里暴露）。
    for k in 0..65_535u32 {
        let sq = k * k;
        assert_eq!(isqrt_u32(sq), k, "isqrt({sq}) should be {k}");
        if k > 0 {
            // k² - 1 < k² ⇒ 根降一级
            assert_eq!(isqrt_u32(sq - 1), k - 1);
            // k² + 1 < (k+1)² 当 k ≥ 1 ⇒ 根不变。
            // k = 0 是唯一的例外（isqrt(1) = 1），所以它被排除在外。
            assert_eq!(isqrt_u32(sq + 1), k);
        }
    }
    assert_eq!(isqrt_u32(1), 1);
}

#[test]
fn u32_boundaries() {
    check_u32(0);
    check_u32(1);
    check_u32(u32::MAX);
    assert_eq!(isqrt_u32(u32::MAX), 65_535);
}

#[test]
fn u64_boundaries() {
    check_u64(0);
    check_u64(1);
    check_u64(u64::MAX);
    assert_eq!(isqrt_u64(u64::MAX), 4_294_967_295);
}

#[test]
fn u64_sampled() {
    // 确定性采样：用固定 LCG 而不是 rand，这样失败是可复现的。
    let mut x: u64 = 0x1234_5678_9ABC_DEF0;
    for _ in 0..200_000 {
        x = x
            .wrapping_mul(6_364_136_223_846_793_005)
            .wrapping_add(1_442_695_040_888_963_407);
        check_u64(x);
        check_u64(x >> 20);
        check_u64(x >> 40);
    }
}

#[test]
fn u32_and_u64_agree() {
    let mut x: u32 = 0xDEAD_BEEF;
    for _ in 0..100_000 {
        x = x.wrapping_mul(1_664_525).wrapping_add(1_013_904_223);
        assert_eq!(isqrt_u32(x) as u64, isqrt_u64(x as u64));
    }
}

// ── dist_px ─────────────────────────────────────────────────────
//
// 签名刻意只收 i32 像素：平方只能在整数空间里算（§3.7 的硬规则）。
// 这不是注释在守，是类型在守。

#[test]
fn dist_px_is_symmetric_and_exact_on_pythagorean_triples() {
    assert_eq!(dist_px(3, 4), 5);
    assert_eq!(dist_px(-3, 4), 5);
    assert_eq!(dist_px(3, -4), 5);
    assert_eq!(dist_px(-3, -4), 5);
    assert_eq!(dist_px(4, 3), 5);
    assert_eq!(dist_px(5, 12), 13);
    assert_eq!(dist_px(0, 0), 0);
}

#[test]
fn dist_px_handles_whole_map_diagonal() {
    // 整张地图的对角线：1024² + 512² = 1 310 720，在 Fx 里会溢出，
    // 在 i64 里不会。这就是为什么这个函数存在。
    let d = dist_px(1024, 512);
    assert_eq!(d, 1144); // floor(sqrt(1310720)) = 1144
}

#[test]
fn dist_px_handles_extremes_without_overflow() {
    // i32 极值的平方和是 ~9.2e18，刚好在 i64 内。
    let d = dist_px(i32::MIN, i32::MAX);
    assert!(d > 3_000_000_000);
}
