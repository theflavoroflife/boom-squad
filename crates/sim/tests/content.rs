//! 内容（武器表 + 规则表）：验证、规则文本、装卸往返。

use sim::content::{apply_rules_text, Content, ContentError};
use sim::fx::Fx;
use sim::state::State;
use sim::{golden, hash, replay};

#[test]
fn the_default_content_is_valid_and_round_trips() {
    let c = Content::default_content();
    assert_eq!(c.validate(), Ok(()));
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    assert_eq!(
        bytemuck::bytes_of(&st.content()),
        bytemuck::bytes_of(&c),
        "golden::setup 装的就是默认内容"
    );
}

/// 坏内容在装的那一刻被拒，而且**什么都没改**（先验后装）。
#[test]
fn bad_content_is_refused_and_changes_nothing() {
    let mut st = bytemuck::zeroed_box::<State>();
    golden::setup(&mut st);
    let before = hash::hash_state(&st);

    let mut c = Content::default_content();
    c.rules.fall_speed = 0;
    assert_eq!(st.set_content(&c), Err(ContentError::BadRule("fall_speed")));

    let mut c = Content::default_content();
    c.rules._reserved[3] = 1;
    assert_eq!(st.set_content(&c), Err(ContentError::RulesReservedNotZero));

    let mut c = Content::default_content();
    for w in c.weapons.slots.iter_mut() {
        w.max_power = Fx::ZERO;
    }
    assert_eq!(st.set_content(&c), Err(ContentError::NoUsableWeapon));

    let mut c = Content::default_content();
    c.weapons.slots[2].damage = -1;
    assert_eq!(st.set_content(&c), Err(ContentError::BadWeapon(2)));

    assert_eq!(hash::hash_state(&st), before, "一次被拒的装载改动了 State");
}

#[test]
fn rules_text_overrides_only_what_it_names() {
    let mut r = Content::default_content().rules;
    let d = r;
    apply_rules_text(
        &mut r,
        "# 注释\n\nfall_safe = 48\nknock_per_hp = 1/5\nbounce_keep = 0.25\nknock_max=12\n",
    )
    .unwrap();
    assert_eq!(r.fall_safe, 48);
    assert_eq!(r.knock_per_hp, Fx::ratio(1, 5));
    assert_eq!(r.bounce_keep, Fx::ratio(1, 4));
    assert_eq!(r.knock_max, Fx::from_int(12));
    assert_eq!(r.max_step, d.max_step, "没写的键不该变");
    assert_eq!(r.water_y, d.water_y);
}

/// 读不懂的行报行号（从 1 数）：不认识的键、读不懂的值、没有等号、小数位太多。
#[test]
fn unreadable_rules_text_names_the_line() {
    let mut r = Content::default_content().rules;
    assert_eq!(
        apply_rules_text(&mut r, "fall_safe = 1\nno_such_key = 3\n"),
        Err(2)
    );
    assert_eq!(apply_rules_text(&mut r, "\n\nfall_safe = lots"), Err(3));
    assert_eq!(apply_rules_text(&mut r, "fall_safe 16"), Err(1));
    assert_eq!(apply_rules_text(&mut r, "knock_max = 0.12345"), Err(1));
    assert_eq!(apply_rules_text(&mut r, "knock_max = 1/0"), Err(1));
}

/// 换了规则，同一局打出另一个哈希 —— 规则真的在起作用；而用同一份内容
/// `open_with_content` 两次，两次逐位相同。
#[test]
fn different_rules_make_a_different_match() {
    let spec = golden::spec();
    let run = |c: &Content| {
        let mut st = bytemuck::zeroed_box::<State>();
        let mut sc = bytemuck::zeroed_box::<sim::Scratch>();
        let mut ev = sim::EventSink::default();
        replay::open_with_content(&mut st, &spec, golden::M0_MAP_SEED, c).unwrap();
        golden::resume(&mut st, &mut sc, &mut ev, golden::M0_TICKS);
        hash::hash_state(&st)
    };
    let d = Content::default_content();
    assert_eq!(
        run(&d),
        golden::M0_HASH,
        "默认内容的 open_with_content 就是 golden"
    );
    let mut soft = d;
    apply_rules_text(&mut soft.rules, "fall_safe = 48").unwrap();
    assert_eq!(run(&soft), run(&soft));
    assert_ne!(
        run(&soft),
        golden::M0_HASH,
        "摔伤阈值改了，golden 那一局却没变"
    );
}
