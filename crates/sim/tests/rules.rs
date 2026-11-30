//! 规则内容块（`sim::rules`）：手感参数是**内容**，不是代码里的常量。

use sim::hash;
use sim::replay::SEG_CONTENT;
use sim::rules::Rules;
use sim::state::State;
use sim::{golden, worm};

/// 默认规则就是原来那几个常量 —— 搬进内容表没有改任何一个数。
#[test]
fn the_default_rules_are_the_old_constants() {
    let r = Rules::m6_default();
    assert_eq!(r.max_step, worm::MAX_STEP);
    assert_eq!(r.max_fall, worm::MAX_FALL);
    assert_eq!(r.fall_speed, worm::FALL_SPEED);
    assert_eq!(r.fall_safe, worm::FALL_SAFE);
    assert_eq!(r.fall_damage_div, worm::FALL_DAMAGE_DIV);
    assert!(r.is_loaded());
}

/// 改一条规则 = 改内容指纹（`content` 段，录像头的 `content_hash`）。
///
/// 这是规则进 `State` 的全部意义：两边的规则表不一样，不是一次静默分叉，
/// 是一份放不出来的录像、一次第 0 tick 的哈希不一致。
#[test]
fn a_changed_rule_changes_the_content_fingerprint() {
    let mut a = bytemuck::zeroed_box::<State>();
    golden::setup(&mut a);
    let mut b = bytemuck::zeroed_box::<State>();
    golden::setup(&mut b);
    b.rules.fall_safe += 1;
    let sa = hash::hash_segments(&a);
    let sb = hash::hash_segments(&b);
    assert_ne!(sa[SEG_CONTENT], sb[SEG_CONTENT], "规则变了而内容指纹没变");
    for (i, (x, y)) in sa.iter().zip(sb.iter()).enumerate() {
        if i != SEG_CONTENT {
            assert_eq!(x, y, "规则改动漏进了 `{}` 段", hash::SEGMENT_NAMES[i]);
        }
    }
}

/// 没装内容的 `State`（全零规则）不会让 sim 除零：摔伤那条除法有 `max(1)`。
#[test]
fn unloaded_rules_do_not_divide_by_zero() {
    let r = Rules::m6_default();
    let z: Rules = bytemuck::Zeroable::zeroed();
    assert!(!z.is_loaded());
    let mut w = sim::worm::Worm {
        y: 300,
        fall_from: 100,
        alive: 1,
        ..Default::default()
    };
    let _ = w.fall_damage(&z);
    w.y = (100 + r.fall_safe + 10) as i16;
    assert_eq!(w.fall_damage(&r), (10 / r.fall_damage_div) as u16);
}
