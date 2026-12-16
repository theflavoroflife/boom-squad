//! 内容：武器表 + 规则表，一局的全部可调参数（OVERVIEW §11）。
//!
//! 内容是开局契约的一部分：服务端定下一份，经 `Welcome` 原样交给每个客户端
//! （320 字节），两边装的是**同一份字节**。它在 `State` 里（`weapons` 和 `rules`
//! 两个字段，哈希的 `content` 段），所以两边内容不一样不是一次静默分叉，是第 0 tick
//! 的哈希不一致、是一份放不出来的录像（录像头的内容指纹对不上）。
//!
//! ## 装内容永远先验
//!
//! [`Content::validate`] 在 [`State::set_content`] 里**每次**都跑：一份从网络 / 文件来的
//! 内容不可信（§5.4：Pod 给你内存安全，不给你业务正确性）。一张 `fall_speed = 0` 的
//! 规则表会让虫子永远悬在半空、回合永远等不到结束 —— 那种 bug 看起来像"回合状态机
//! 坏了"，而原因在一个内容文件里。所以它在装的那一刻响亮地被拒。
//!
//! ## 内容的文本格式
//!
//! [`apply_content_text`]：`key = value`，一行一条，`#` 开头是注释。值是整数、分数
//! （`1/10`）或者有限位小数（`0.25`）—— **不经过浮点**：小数按 10 的幂换成分数，
//! 再走 `Fx::ratio`，于是同一行文本在每个平台上换成同一个定点数。没写的键保持原值，
//! 所以一个规则文件可以只写它要改的那几行。
//! 武器数值用 `weapon.<槽位>.<字段>` 指定，例如 `weapon.0.damage = 24`。

use crate::fx::Fx;
use crate::rules::Rules;
use crate::state::{State, WORLD_H, WORLD_W};
use crate::weapon::WeaponTable;
use bytemuck::{Pod, Zeroable};

/// 一局的全部内容。320 字节。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct Content {
    pub weapons: WeaponTable,
    pub rules: Rules,
}

const _: () = assert!(core::mem::size_of::<Content>() == 320);

/// 一份内容为什么被拒。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum ContentError {
    /// 某条规则越界。带着它的名字 —— 一条"内容不合法"而不说是哪条，等于没说。
    BadRule(&'static str),
    /// 一把武器都选不了。
    NoUsableWeapon,
    /// 某把武器的字段越界（下标是槽位）。
    BadWeapon(usize),
}

impl Content {
    /// 默认内容：`WeaponTable::m2_default` + `Rules::m6_default`。
    pub fn default_content() -> Content {
        Content {
            weapons: WeaponTable::m2_default(),
            rules: Rules::m6_default(),
        }
    }

    /// 内容合不合法。范围是"能让一局正常打完"的范围，不是平衡性判断。
    pub fn validate(&self) -> Result<(), ContentError> {
        let r = &self.rules;
        let check = |ok: bool, name: &'static str| {
            if ok {
                Ok(())
            } else {
                Err(ContentError::BadRule(name))
            }
        };
        check((0..=16).contains(&r.max_step), "max_step")?;
        check((0..=64).contains(&r.max_fall), "max_fall")?;
        // 0 会让下落永远不动：虫子悬在半空，回合永远等不到结束。
        check((1..=16).contains(&r.fall_speed), "fall_speed")?;
        check((0..=WORLD_H).contains(&r.fall_safe), "fall_safe")?;
        check((1..=64).contains(&r.fall_damage_div), "fall_damage_div")?;
        check(
            r.knock_per_hp >= Fx::ZERO && r.knock_per_hp <= Fx::from_int(4),
            "knock_per_hp",
        )?;
        check(
            r.knock_max >= Fx::ZERO && r.knock_max <= Fx::from_int(16),
            "knock_max",
        )?;
        check(
            r.bounce_keep >= Fx::ZERO && r.bounce_keep <= Fx::ONE,
            "bounce_keep",
        )?;
        check((0..WORLD_H).contains(&r.water_y), "water_y")?;
        let speed = |v: Fx| v >= Fx::ZERO && v <= Fx::from_int(8);
        check(speed(r.jump_vx), "jump_vx")?;
        check(speed(r.jump_vy), "jump_vy")?;
        check(speed(r.flip_vx), "flip_vx")?;
        check(speed(r.flip_vy), "flip_vy")?;
        // 0 会让绳索永远够不着任何东西 —— 一把选得了却永远甩不出去的武器。
        check((1..=2 * WORLD_W).contains(&r.rope_len), "rope_len")?;
        // 0 会让虫子悬在半空、回合永远等不到结束；超过 32 时飞行的一个子步就超过
        // 一像素，虫子会穿过一格厚的地形（`worm::MAX_FLY_SUBSTEPS`）。
        check(
            r.rope_speed > Fx::ZERO && r.rope_speed <= Fx::from_int(32),
            "rope_speed",
        )?;
        // 负的推力会把"按左"变成"往右荡"；超过 8 的话一 tick 就推到子步进探不到的速度。
        check(
            r.rope_pump >= Fx::ZERO && r.rope_pump <= Fx::from_int(8),
            "rope_pump",
        )?;

        let mut usable = 0;
        // 每队几根钢梁只能有一个数（所有钢梁共用每队一个池）：第一把钢梁的 `fuse` 定下来，
        // 后面的必须和它一样。
        let mut girder_fuse: Option<u16> = None;
        for (i, w) in self.weapons.slots.iter().enumerate() {
            // 钢梁的 `max_power` 是"够得到多远"（像素），不是初速：上限是世界宽度，再远也
            // 没有地方可铺。半长或厚度是 0 的话它永远铺不出去 —— 一把选得了却用不了的武器，
            // 和 `rope_len = 0` 是同一种死内容。
            let (power_cap, shape_ok) = if w.girder() {
                if girder_fuse.is_some_and(|f| f != w.fuse) {
                    return Err(ContentError::BadWeapon(i));
                }
                girder_fuse = Some(w.fuse);
                (Fx::from_int(WORLD_W), w.blast_r > 0 && w.blast_core > 0)
            } else {
                (Fx::from_int(32), true)
            };
            let ok = w.blast_r >= 0
                && w.blast_core >= 0
                && w.damage >= 0
                && w.max_power >= Fx::ZERO
                && w.max_power <= power_cap
                && shape_ok
                && w._pad == 0;
            if !ok {
                return Err(ContentError::BadWeapon(i));
            }
            if w.is_valid() {
                usable += 1;
            }
        }
        if usable == 0 {
            return Err(ContentError::NoUsableWeapon);
        }
        Ok(())
    }
}

impl State {
    /// 这一局的内容（武器表 + 规则表）。
    pub fn content(&self) -> Content {
        Content {
            weapons: self.weapons,
            rules: self.rules,
        }
    }

    /// 装一份内容。**先验后装**：不合法就什么都不改。
    pub fn set_content(&mut self, c: &Content) -> Result<(), ContentError> {
        c.validate()?;
        self.weapons = c.weapons;
        self.rules = c.rules;
        Ok(())
    }
}

/// 把一段规则文本（`key = value`）覆盖到 `r` 上。出错返回出错那一行的行号（从 1 数）。
///
/// 不验范围 —— 那是 [`Content::validate`] 的事（一份规则可以分几个文件写，中间态
/// 不必合法）。这里只拒绝**读不懂**的行：不认识的键、读不懂的值。
pub fn apply_rules_text(r: &mut Rules, text: &str) -> Result<(), usize> {
    apply_text(r, None, text)
}

/// 覆盖规则和武器数值。语法错误时保留原内容，返回从 1 数起的行号。
/// 装载前由 [`Content::validate`] 校验完整内容。
pub fn apply_content_text(content: &mut Content, text: &str) -> Result<(), usize> {
    let mut updated = *content;
    apply_text(&mut updated.rules, Some(&mut updated.weapons), text)?;
    *content = updated;
    Ok(())
}

fn apply_text(
    r: &mut Rules,
    mut weapons: Option<&mut WeaponTable>,
    text: &str,
) -> Result<(), usize> {
    for (n, raw) in text.lines().enumerate() {
        let line = raw.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        let bad = n + 1;
        let (k, v) = line.split_once('=').ok_or(bad)?;
        let (k, v) = (k.trim(), v.trim());
        match k {
            "max_step" => r.max_step = int(v).ok_or(bad)?,
            "max_fall" => r.max_fall = int(v).ok_or(bad)?,
            "fall_speed" => r.fall_speed = int(v).ok_or(bad)?,
            "fall_safe" => r.fall_safe = int(v).ok_or(bad)?,
            "fall_damage_div" => r.fall_damage_div = int(v).ok_or(bad)?,
            "water_y" => r.water_y = int(v).ok_or(bad)?,
            "knock_per_hp" => r.knock_per_hp = fx(v).ok_or(bad)?,
            "knock_max" => r.knock_max = fx(v).ok_or(bad)?,
            "bounce_keep" => r.bounce_keep = fx(v).ok_or(bad)?,
            "jump_vx" => r.jump_vx = fx(v).ok_or(bad)?,
            "jump_vy" => r.jump_vy = fx(v).ok_or(bad)?,
            "flip_vx" => r.flip_vx = fx(v).ok_or(bad)?,
            "flip_vy" => r.flip_vy = fx(v).ok_or(bad)?,
            "rope_len" => r.rope_len = int(v).ok_or(bad)?,
            "rope_speed" => r.rope_speed = fx(v).ok_or(bad)?,
            "rope_pump" => r.rope_pump = fx(v).ok_or(bad)?,
            _ => apply_weapon_field(weapons.as_deref_mut().ok_or(bad)?, k, v).ok_or(bad)?,
        }
    }
    Ok(())
}

fn apply_weapon_field(weapons: &mut WeaponTable, key: &str, value: &str) -> Option<()> {
    let (slot, field) = key.strip_prefix("weapon.")?.split_once('.')?;
    let weapon = weapons.slots.get_mut(slot.parse::<usize>().ok()?)?;
    match field {
        "max_power" => weapon.max_power = fx(value)?,
        "blast_r" => weapon.blast_r = value.parse().ok()?,
        "blast_core" => weapon.blast_core = value.parse().ok()?,
        "damage" => weapon.damage = value.parse().ok()?,
        "fuse" => weapon.fuse = value.parse().ok()?,
        "carve" => weapon.carve = value.parse().ok()?,
        _ => return None,
    }
    Some(())
}

fn int(v: &str) -> Option<i32> {
    v.parse().ok()
}

/// `3`、`1/10`、`0.25`、`-1.5` → 定点。不经过浮点。
fn fx(v: &str) -> Option<Fx> {
    if let Some((a, b)) = v.split_once('/') {
        let (a, b): (i32, i32) = (a.trim().parse().ok()?, b.trim().parse().ok()?);
        return (b > 0).then(|| Fx::ratio(a, b));
    }
    let (neg, body) = match v.strip_prefix('-') {
        Some(rest) => (true, rest),
        None => (false, v.strip_prefix('+').unwrap_or(v)),
    };
    let (ip, fp) = body.split_once('.').unwrap_or((body, ""));
    if (ip.is_empty() && fp.is_empty())
        || fp.len() > 4
        || !ip.bytes().chain(fp.bytes()).all(|c| c.is_ascii_digit())
    {
        return None;
    }
    let ip: i32 = if ip.is_empty() { 0 } else { ip.parse().ok()? };
    let mut den = 1i32;
    let mut frac = 0i32;
    for c in fp.bytes() {
        den *= 10;
        frac = frac * 10 + (c - b'0') as i32;
    }
    let num = ip.checked_mul(den)?.checked_add(frac)?;
    Some(Fx::ratio(if neg { -num } else { num }, den))
}
