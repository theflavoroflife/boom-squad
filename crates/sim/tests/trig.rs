//! 三角表的测试。
//!
//! 最重要的一条是 [`table_is_frozen`]：**表的内容是一份永久资产**。
//! 改它等于作废全部 golden 录像（§16.1/§17.7 把 golden 录像列为永久保留）。
//! 所以这里钉一个内容哈希 —— 不是为了防手滑，是为了让"换表"成为一个
//! **必须显式改测试**的动作。

use sim::fx::Fx;
use sim::trig::{cos, dir, sin, Angle, ANGLE_STEPS, QUARTER};

/// 表的内容哈希。
///
/// 改这个常量意味着你决定作废全部历史录像。如果不是这个意思，别改。
const SIN_TABLE_HASH: u64 = 0x7b58_cd64_1d27_0b66;

#[test]
fn table_is_frozen() {
    let mut bytes = Vec::with_capacity(ANGLE_STEPS as usize * 4);
    for i in 0..ANGLE_STEPS as i32 {
        bytes.extend_from_slice(&sin(Angle::from_steps(i)).to_bits().to_le_bytes());
    }
    let h = sim::hash::hash_bytes(&bytes);
    assert_eq!(
        h, SIN_TABLE_HASH,
        "the trig table changed. If intended, the new hash is {h:#018x}"
    );
}

// ── 关键角 ──────────────────────────────────────────────────────

#[test]
fn cardinal_angles_are_exact() {
    assert_eq!(sin(Angle::from_steps(0)), Fx::ZERO);
    assert_eq!(sin(Angle::from_steps(QUARTER as i32)), Fx::ONE);
    assert_eq!(sin(Angle::from_steps(2 * QUARTER as i32)), Fx::ZERO);
    assert_eq!(sin(Angle::from_steps(3 * QUARTER as i32)), -Fx::ONE);

    assert_eq!(cos(Angle::ZERO), Fx::ONE);
    assert_eq!(cos(Angle::from_steps(QUARTER as i32)), Fx::ZERO);
    assert_eq!(cos(Angle::from_steps(2 * QUARTER as i32)), -Fx::ONE);
}

#[test]
fn sin_never_exceeds_one() {
    for i in 0..ANGLE_STEPS as i32 {
        let s = sin(Angle::from_steps(i));
        assert!(s.abs() <= Fx::ONE, "sin({i}) = {s:?} is outside [-1, 1]");
    }
}

#[test]
fn cos_shares_the_sin_table() {
    // cos 不是第二张表，它是同一张表偏移 90°。
    // 于是"两张表不同步"这种 bug 在构造上不存在。
    for i in 0..ANGLE_STEPS as i32 {
        assert_eq!(
            cos(Angle::from_steps(i)),
            sin(Angle::from_steps(i + QUARTER as i32))
        );
    }
}

#[test]
fn sin_is_odd_within_one_bit() {
    // sin(-a) = -sin(a)。表是从 f64 生成的，所以允许 1 个 bit 的差异；
    // 关键是差异**有界且已知**，不是"大概差不多"。
    for i in 1..ANGLE_STEPS as i32 {
        let a = sin(Angle::from_steps(i));
        let b = sin(Angle::from_steps(-i));
        let diff = (a.to_bits() + b.to_bits()).abs();
        assert!(diff <= 1, "sin({i}) + sin(-{i}) = {diff} bits");
    }
}

#[test]
fn pythagorean_identity_holds_in_integer_space() {
    // sin² + cos² = 1。**平方在 i64 里算，不在 Fx 里**（§3.7）——
    // 这个测试本身就是那条规则的示范。
    let one = 65_536i64 * 65_536;
    let mut worst = 0i64;
    for i in 0..ANGLE_STEPS as i32 {
        let a = Angle::from_steps(i);
        let s = sin(a).to_bits() as i64;
        let c = cos(a).to_bits() as i64;
        let err = (s * s + c * c - one).abs();
        worst = worst.max(err);
    }
    // 两个量各有半个 bit 的量化误差，平方后放大 ~2×65536。
    assert!(
        worst < 1 << 18,
        "worst error {worst} exceeds the quantization budget"
    );
}

// ── Angle 的环绕语义 ────────────────────────────────────────────

#[test]
fn angle_wraps_instead_of_overflowing() {
    // 这是 Angle 不是 Fx 的理由：角度运算既不会溢出也不会饱和。
    assert_eq!(Angle::from_steps(ANGLE_STEPS as i32), Angle::ZERO);
    assert_eq!(Angle::from_steps(-1).steps(), ANGLE_STEPS as u16 - 1);
    assert_eq!(
        Angle::from_steps(i32::MAX).steps(),
        (i32::MAX as u32 & (ANGLE_STEPS - 1)) as u16
    );
    assert_eq!(Angle::ZERO.offset(-1).steps(), ANGLE_STEPS as u16 - 1);
    assert_eq!(
        Angle::from_steps(ANGLE_STEPS as i32 - 1).offset(1),
        Angle::ZERO
    );
}

#[test]
fn dir_is_unit_length_within_quantization() {
    for i in 0..ANGLE_STEPS as i32 {
        let d = dir(Angle::from_steps(i));
        let (x, y) = (d.x.to_bits() as i64, d.y.to_bits() as i64);
        let len = sim::isqrt::isqrt_u64((x * x + y * y) as u64) as i64;
        assert!(
            (len - 65_536).abs() <= 2,
            "dir({i}) has length {len}, expected 65536"
        );
    }
}
