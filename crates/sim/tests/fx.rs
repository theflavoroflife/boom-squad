//! `Fx` 的性质测试。
//!
//! 这些测试测的不是"算得对不对"，而是**算得一致不一致**：
//! 饱和、取整方向、除零 —— 三条都是 `Fx` 向外承诺的类型性质（§3.7）。
//! 它们一旦被破坏，症状是局中不同步，而不是某个数算错。

use sim::fx::{Fx, Vec2};

// ── 1. 饱和是唯一的溢出行为 ──────────────────────────────────────
//
// 不是"溢出很少发生所以无所谓"，而是"溢出发生时两边必须得到同一个结果"。

#[test]
fn add_saturates_instead_of_wrapping() {
    assert_eq!(Fx::MAX + Fx::ONE, Fx::MAX);
    assert_eq!(Fx::MAX + Fx::MAX, Fx::MAX);
    assert_eq!(Fx::MIN - Fx::ONE, Fx::MIN);
    assert_eq!(Fx::MIN + Fx::MIN, Fx::MIN);
}

#[test]
fn neg_of_min_saturates() {
    // i32::MIN 没有正的对应值。Rust 的 `-` 在 debug 下会 panic。
    assert_eq!(-Fx::MIN, Fx::MAX);
}

#[test]
fn mul_saturates() {
    assert_eq!(Fx::MAX * Fx::MAX, Fx::MAX);
    assert_eq!(Fx::MAX * Fx::MIN, Fx::MIN);
    assert_eq!(Fx::from_int(30_000).mul_int(30_000), Fx::MAX);
}

#[test]
fn abs_of_min_saturates() {
    assert_eq!(Fx::MIN.abs(), Fx::MAX);
}

// ── 2. 除零不 trap ──────────────────────────────────────────────
//
// 武器参数是热重载的 JSON（§11）。策划填了 0 应该得到一发飞得很怪的炮弹，
// 而不是一个掉线的房间。

#[test]
fn div_by_zero_saturates_by_sign() {
    assert_eq!(Fx::ONE / Fx::ZERO, Fx::MAX);
    assert_eq!(-Fx::ONE / Fx::ZERO, Fx::MIN);
    // 0/0 定义为 MAX。重点不是这个值"对"，而是它**有定义**。
    assert_eq!(Fx::ZERO / Fx::ZERO, Fx::MAX);

    assert_eq!(Fx::ONE.div_int(0), Fx::MAX);
    assert_eq!((-Fx::ONE).div_int(0), Fx::MIN);
    assert_eq!(Fx::ratio(1, 0), Fx::MAX);
    assert_eq!(Fx::ratio(-1, 0), Fx::MIN);
}

// ── 3. 取整方向：乘和除都向 -∞ ───────────────────────────────────

#[test]
fn floor_int_rounds_toward_neg_infinity() {
    assert_eq!(Fx::ratio(1, 2).floor_int(), 0);
    // 关键：-0.5 必须落到 -1，不是 0 —— 否则 x=-0.5 和 x=+0.5 是同一像素。
    assert_eq!(Fx::ratio(-1, 2).floor_int(), -1);
    assert_eq!(Fx::from_int(-3).floor_int(), -3);
    assert_eq!((Fx::from_int(-3) - Fx::EPS).floor_int(), -4);
}

#[test]
fn frac_is_always_in_unit_interval() {
    for bits in [-1, -65_535, -70_000, 1, 65_535, 70_000, 0] {
        let f = Fx::from_bits(bits).frac();
        assert!(f >= Fx::ZERO && f < Fx::ONE, "frac({bits}) = {f:?}");
    }
}

#[test]
fn mul_and_div_floor_in_the_same_direction() {
    // 两个负的小量：乘法向下、除法也向下，所以符号不会改变取整方向。
    let a = Fx::ratio(-1, 3);
    let b = Fx::ratio(1, 7);
    assert!((a * b).to_bits() <= 0);
    assert!((a.div_int(2)).to_bits() <= a.to_bits() / 2);
}

// ── 4. 可交换性 ─────────────────────────────────────────────────
//
// 加法和乘法必须可交换。`saturating_sub` 的可交换性在 §4.5 被用来保证
// 同 tick 重叠爆炸与顺序无关；乘法的可交换性保证速度×标量的写法无关。

#[test]
fn mul_is_commutative() {
    let xs = [
        Fx::ZERO,
        Fx::ONE,
        Fx::EPS,
        Fx::ratio(-1, 3),
        Fx::ratio(7, 2),
        Fx::from_int(1000),
        Fx::MIN,
        Fx::MAX,
    ];
    for a in xs {
        for b in xs {
            assert_eq!(a * b, b * a, "{a:?} * {b:?}");
        }
    }
}

// ── 5. 刻意不提供的东西确实不存在 ────────────────────────────────
//
// 这条测不了（不存在的方法不能被引用），但可以测**替代路径存在**：
// 平方只能在整数像素空间里算。

#[test]
fn squares_overflow_fx_but_not_integer_space() {
    // 1024² = 1 048 576 —— 远超 Fx 的整数范围 ±32768，所以它在 Fx 里
    // **被饱和掉**：答案不是"略有误差"，是彻底错的。
    assert_eq!(Fx::from_int(1024 * 1024), Fx::MAX);
    assert_eq!(Fx::from_int(1024).mul_int(1024), Fx::MAX);

    // 所以平方量走整数像素空间，而 `dist_px` 的签名只收 i32 ——
    // 这条规则是类型在守，不是注释在守。
    assert_eq!(sim::isqrt::dist_px(1024, 0), 1024);
}

// ── 6. 构造与转换 ───────────────────────────────────────────────

#[test]
fn from_int_round_trips() {
    for i in [-32_000, -1, 0, 1, 32_000] {
        assert_eq!(Fx::from_int(i).floor_int(), i);
    }
}

#[test]
fn from_int_saturates_out_of_range() {
    assert_eq!(Fx::from_int(i32::MAX), Fx::MAX);
    assert_eq!(Fx::from_int(i32::MIN), Fx::MIN);
}

#[test]
fn ratio_matches_hand_computed_bits() {
    assert_eq!(Fx::ratio(1, 2), Fx::HALF);
    assert_eq!(Fx::ratio(8, 100).to_bits(), 5242); // 0.08 × 65536 = 5242.88 → floor
    assert_eq!(Fx::ratio(-1, 1), -Fx::ONE);
}

#[test]
fn debug_prints_without_floats() {
    // `no_std` 下不能用浮点格式化，所以 Debug 是手写的整数实现。
    assert_eq!(format!("{:?}", Fx::ONE), "1.0000");
    assert_eq!(format!("{:?}", Fx::HALF), "0.5000");
    assert_eq!(format!("{:?}", -Fx::HALF), "-0.5000");
    assert_eq!(format!("{:?}", Fx::ZERO), "0.0000");
}

// ── 7. Vec2 ─────────────────────────────────────────────────────

#[test]
fn vec_div_int_is_componentwise_and_floors() {
    let v = Vec2::new(Fx::from_int(7), Fx::from_int(-7));
    let q = v.div_int(2);
    assert_eq!(q.x, Fx::ratio(7, 2));
    assert_eq!(q.y, Fx::ratio(-7, 2));
}

#[test]
fn vec_div_by_zero_does_not_trap() {
    let v = Vec2::new(Fx::ONE, -Fx::ONE);
    let q = v.div_int(0);
    assert_eq!(q.x, Fx::MAX);
    assert_eq!(q.y, Fx::MIN);
}

#[test]
fn to_px_floors_both_components() {
    let v = Vec2::new(Fx::ratio(-1, 2), Fx::ratio(1, 2));
    assert_eq!(v.to_px(), (-1, 0));
}
