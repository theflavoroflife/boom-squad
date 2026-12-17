//! `sim_step` —— 唯一的入口。
//!
//! M2 范围：虫子 + 回合状态机 + 武器表 + 伤害，外加 M1 的抛射物和地形。
//!
//! ## 一 tick 里的四件事，顺序是契约
//!
//! ```text
//! 1. apply_inputs      意图 → Turn 的字段（走、瞄、选武器、开火、结束）
//! 2. step_worms         重力和行走
//! 3. step_projectiles   抛物线、子步进、碰撞、爆炸、伤害
//! 4. step_turn          相位计时和换手
//! ```
//!
//! 每一条都有理由，而且**每一条反过来都会变成一个 bug**：
//!
//! - 输入在最前：这一 tick 的意图要在这一 tick 生效，不然每个操作都慢一帧。
//! - 虫子在抛射物之前：于是爆炸看到的是虫子**走完之后**的位置。反过来的话
//!   "我明明躲开了"会变成一个真实的抱怨。
//! - 回合在最后：它读"还剩几个抛射物""还有虫子在掉吗"，而那两个答案
//!   必须是这一 tick **之后**的。
//! - `tick += 1` 在最后，所以 `tick` 是"已经算完的 tick 数"。
//!
//! ## 抛射物在**每个**相位都走
//!
//! 包括 `Settling` 和下一个回合的 `Aiming`。于是一颗长引信的雷会跨过
//! 回合边界继续飞，并且在别人的回合里炸 —— 那是经典行为，而且它是
//! **免费**的：代价是不要写"回合结束时清掉所有抛射物"那一行。
//! 那一行会制造第二条终结路径，而第二条路径上没有事件、没有挖洞。

use crate::event::{Event, EventKind, EventSink};
use crate::fx::{Fx, Vec2};
use crate::input::{InputFrame, IntentKind};
use crate::isqrt::{dist_px, hypot_fx};
use crate::scratch::Scratch;
use crate::state::{State, MAX_SUBSTEPS, WORLD_H, WORLD_W};
use crate::terrain::Rect;
use crate::trig::{self, Angle};
use crate::turn::{step_turn, TurnPhase};
use crate::undo::{Undo, UndoLog};
use crate::weapon::{Weapon, MAX_WEAPONS};
use crate::worm::{
    any_body_in, fits_at, supported_at, team_of, Flight, DEATH_BLAST, DEATH_FALL, DEATH_VOID,
    DEATH_WATER, FLY_JUMP, FLY_ROPE, MAX_WORMS, WORM_H, WORM_HALF_W,
};

/// 固定 tick 的长度是**隐含的**：sim 里没有 `deltaTime`（§3.6）。
/// 所有速度的单位都是 px/tick，重力是 px/tick²。
///
/// 唯一的入口。**纯函数：同样的 `(State, inputs)` 永远产生同样的结果。**
///
/// 四个接触点，没有第五个（ARCHITECTURE §2.1）。
pub fn sim_step(s: &mut State, scratch: &mut Scratch, inputs: &[InputFrame], out: &mut EventSink) {
    step(s, scratch, inputs, out, &mut Undo::Off)
}

/// 带撤销日志的 `sim_step`，给投机模拟用（`crate::undo`、OVERVIEW §8.2 ③）。
///
/// `log` 必须已经 [`UndoLog::begin`] 过，否则这一步和 [`sim_step`] 完全
/// 等价（日志不记、`rollback` 之后无从还原）—— 所以调用方的配对是
/// `begin` → 若干次 `sim_step_speculative` → `rollback` 或 `end`。
///
/// **这不是第二份物理实现。** 它和 [`sim_step`] 共用下面那个 `step`，
/// 两条入口因此在结构上无法分叉 —— 这正是为什么没有把日志写成
/// 一个「投机版 step 函数」。
pub fn sim_step_speculative(
    s: &mut State,
    scratch: &mut Scratch,
    inputs: &[InputFrame],
    out: &mut EventSink,
    log: &mut UndoLog,
) {
    step(s, scratch, inputs, out, &mut Undo::On(log))
}

/// 唯一的实现。两条公开入口的区别只有最后那个参数。
fn step(
    s: &mut State,
    scratch: &mut Scratch,
    inputs: &[InputFrame],
    out: &mut EventSink,
    undo: &mut Undo<'_>,
) {
    // 爆炸挖洞是纯局部操作，不需要工作内存；唯一需要 `Scratch` 的是悬空坍塌，
    // 而那一项在范围上不做（§4.7）。签名仍然带着它，见 scratch.rs 头注释。
    let _ = scratch;

    apply_inputs(s, inputs, out, undo);
    step_worms(s, out);
    step_projectiles(s, out, undo);
    step_turn(s, out);
    s.tick += 1;
}

fn apply_inputs(s: &mut State, inputs: &[InputFrame], out: &mut EventSink, undo: &mut Undo<'_>) {
    for inp in inputs {
        // 两道门，都在 sim 里（不在宿主里 —— 宿主各写一遍就各错一遍）：
        //   1. 字节是个合法意图吗（§5.4：Pod 转换安全，语义校验显式）
        //   2. 这个席位现在有权操作吗（相位 + 队伍）
        let kind = match inp.kind() {
            Some(k) => k,
            None => continue,
        };
        if !s.turn.accepts_from(inp.slot) {
            continue;
        }

        match kind {
            // 只看符号：线上来的 `x` 可以是任何 i16。
            IntentKind::Move => s.turn.walk = (inp.x as i32).signum() as i8,
            IntentKind::Aim => {
                // 角度不校验范围 —— 1024 步整圈，`Angle::from_steps` 自己绕回来，
                // 所以任何 u16 都是一个合法角度。力度同理（归一化分数）。
                s.turn.aim = inp.angle;
                s.turn.power = inp.power;
            }
            IntentKind::UseItem => {
                // 越界或空槽位的选择**被忽略**，不是落到一个 DUD：
                // 后者会让一次 UI 打错变成"我的武器静默变成了打不出去"。
                if (inp.weapon as usize) < MAX_WEAPONS && s.weapons.get(inp.weapon).is_valid() {
                    s.turn.weapon = inp.weapon as u8;
                }
            }
            IntentKind::Fire => fire(s, out, undo),
            IntentKind::Jump => {
                // 只在瞄准相位、站着的时候 —— 半空中不能再跳（那是飞行）。
                let slot = s.turn.worm as usize;
                if s.turn.phase() == Some(TurnPhase::Aiming)
                    && slot < MAX_WORMS
                    && s.worms[slot].alive != 0
                    && s.worms[slot].falling == 0
                    && s.worms[slot].flying == 0
                    && s.worms[slot].supported(&s.terrain)
                {
                    let rules = s.rules;
                    s.worms[slot].jump(&rules, inp.x == 1);
                    s.turn.walk = 0;
                }
            }
            IntentKind::EndTurn => {
                // 进 `Settling` 而不是直接换手：于是"回合结束"只有一条
                // 路径（主动结束、超时、开火打完都经过它），而不是三条。
                s.turn.phase = TurnPhase::Settling as u8;
                s.turn.phase_ticks = 0;
                s.turn.walk = 0;
            }
        }
    }
}

/// 开火。角度、力度、武器全部来自 `State`，**线上一个参数都不带**（§4.1）。
///
/// `undo` 只有一条路用得上：钢梁铺地形（[`fire_girder`]）。传到这儿而不是让钢梁自己
/// 找日志，是为了「谁改地形谁把日志写在签名上」在调用点上看得见。
fn fire(s: &mut State, out: &mut EventSink, undo: &mut Undo<'_>) {
    if s.turn.fired != 0 {
        return; // 一个回合一发
    }
    let slot = s.turn.worm as usize;
    if slot >= MAX_WORMS || s.worms[slot].alive == 0 {
        return;
    }
    // 挂在绳上的时候按开火 = 松手（绳索第二版）：绳断了，虫子带着速度飞出去。
    // 不叠一根绳，也不顺手打出一发火箭 —— 都是因为这里先返回。
    if s.worms[slot].flying == FLY_ROPE {
        release_rope(s, slot);
        return;
    }
    // 半空中打不了（自己跳起来、正在掉）：和"半空中不能再跳"同一条。
    if s.worms[slot].flying != 0 || s.worms[slot].falling != 0 {
        return;
    }
    let w = s.weapons.get(s.turn.weapon as u16);
    if !w.is_valid() {
        // 武器表里没这把 → 打不出去。见 `Weapon::is_valid` 的注释：
        // 一个配置错误不该有能力造出一发永远不动的炮弹。
        return;
    }

    if w.rope() {
        fire_rope(s, slot, out);
        return;
    }

    if w.girder() {
        fire_girder(s, slot, w, out, undo);
        return;
    }

    if w.teleport() {
        // 力度条 = 目标列。从顶往下找第一个"身体放得下、脚下有地"的 y —— 也就是那一列
        // 的地表（上面全是空气，放得下但站不住）。水面以下不算落脚处。
        let tx = ((s.turn.power as i32) * WORLD_W / 65_536)
            .clamp(WORM_HALF_W, WORLD_W - 1 - WORM_HALF_W);
        let water = s.water_level();
        let mut y = WORM_H;
        while y < WORLD_H {
            if water != 0 && y >= water {
                return;
            }
            if fits_at(&s.terrain, tx, y) && supported_at(&s.terrain, tx, y) {
                let worm = &mut s.worms[slot];
                worm.x = tx as i16;
                worm.y = y as i16;
                worm.falling = 0;
                worm.flying = 0;
                worm.fall_from = y as i16;
                s.turn.fired = 1;
                return;
            }
            y += 1;
        }
        return;
    }

    if w.airstrike() {
        // 力度条 = 落点横坐标。一排炸弹从地图顶上（y = 0）往下掉，以落点为中心
        // 左右排开。槽位耗尽就少几颗（`spawn_projectile` 的规则），一颗都没有才
        // 算没打出去。
        let tx = (s.turn.power as i32) * WORLD_W / 65_536;
        let mut any = false;
        for dx in AIRSTRIKE_OFFSETS {
            let pos = Vec2::new(Fx::from_int(tx + dx), Fx::ZERO);
            any |= s.spawn_projectile(pos, AIRSTRIKE_VEL, s.turn.weapon as u16, w.fuse as u32);
        }
        if any {
            s.turn.fired = 1;
        }
        return;
    }

    let a = Angle::from_steps(s.turn.aim as i32);
    // power 是 [0,1) 的归一化分数，量纲在武器的 `max_power` 里。
    let frac = Fx::from_bits(s.turn.power as i32);
    let speed = w.max_power * frac;
    let vel = trig::dir(a).scale(speed);
    let pos = s.worms[slot].muzzle(a);

    // 槽位耗尽时 `fired` 留 0，于是玩家可以再按一次。静默吞掉一次开火
    // 并消耗掉回合，是比"没打出去"更糟的结果。
    if s.spawn_projectile(pos, vel, s.turn.weapon as u16, w.fuse as u32) {
        s.turn.fired = 1;
    }
}

/// 钢梁此刻铺不铺得下去：铺得下去就返回那块矩形。[`fire_girder`] 和宿主的预览
/// （FFI 上是 `sim_girder_rect`）用的是这一个判断，于是画出来的那块和铺下去的那块
/// 永远一致。
///
/// 铺不下去的五种情况：这一队的钢梁用完了（[`State::has_girder_left`]）、目标点在世界外、
/// 钢梁的边出了世界（两者 [`Weapon::girder_rect`] 都给 `None`）、钢梁碰到了水（整块都得在
/// 水面之上 —— 水面以下不是落脚处，传送是同一条规则；半截泡在水里的钢梁露出来的那一截
/// 贴着水面，不如一律拒绝，预览也只是一个判断）、钢梁压着一只活虫子
/// （[`any_body_in`]）—— 铺在虫子身上就是把它埋在地里。
pub fn girder_target(s: &State, slot: usize, w: Weapon, aim: u16, power: u16) -> Option<Rect> {
    if !s.has_girder_left(team_of(slot), w) {
        return None;
    }
    let rect = w.girder_rect(s.worms[slot].centre_fx(), aim, power)?;
    let water = s.water_level();
    if water > 0 && rect.y1 as i32 > water {
        return None;
    }
    (!any_body_in(&s.worms, rect)).then_some(rect)
}

/// 钢梁（`W_GIRDER`）：不出弹、不炸、不伤。目标点和那块矩形由 [`Weapon::girder_rect`] 算，
/// 能不能铺由 [`girder_target`] 定，整块铺成实体地形。铺下去 = 回合用掉（和传送一样）。
///
/// 铺不下去（[`girder_target`] 给 `None`）**不算开火、不消耗回合**，和传送同一条规则。
fn fire_girder(s: &mut State, slot: usize, w: Weapon, out: &mut EventSink, undo: &mut Undo<'_>) {
    if lay_girder(s, slot, w, s.turn.aim, s.turn.power, out, undo) {
        s.turn.fired = 1;
    }
}

/// 铺一根钢梁：整块铺成实体地形、这一队用掉的根数加一、发一条 `TerrainCarved` ——
/// 宿主已经在按它刷地形，`param` 是盖住整块钢梁的半径。铺下去了返回 `true`。
///
/// **不碰回合。** 结束回合是开火那一层的事（[`fire_girder`]）；bot 问"铺一座桥之后打得到
/// 人吗"（`bot::driver::bridged`）要在一份拷贝上只铺、不结束回合。铺不下去返回 `false`，
/// 什么都不改。
pub fn lay_girder(
    s: &mut State,
    slot: usize,
    w: Weapon,
    aim: u16,
    power: u16,
    out: &mut EventSink,
    undo: &mut Undo<'_>,
) -> bool {
    let Some(rect) = girder_target(s, slot, w, aim, power) else {
        return false;
    };
    if s.terrain.fill_rect(rect, 255, undo).is_empty() {
        return false;
    }
    // 事件带的是圆心和半径（`Event::carved_rect` 只认这一种形状）：取钢梁的中心格，
    // 半径 = 中心到最远那条边的距离，`Rect::from_circle` 于是恰好盖住它（某一侧可能多一格，
    // 宿主多画一行不要紧）。
    let (cx, cy) = ((rect.x0 + rect.x1 - 1) / 2, (rect.y0 + rect.y1 - 1) / 2);
    let r = (cx - rect.x0)
        .max(rect.x1 - 1 - cx)
        .max(cy - rect.y0)
        .max(rect.y1 - 1 - cy);
    let pos = Vec2::new(Fx::from_int(cx as i32), Fx::from_int(cy as i32));
    out.push(Event::new(EventKind::TerrainCarved, slot, pos, r as i32));
    s.girders_used[team_of(slot) as usize] += 1;
    true
}

/// 钩子每走多远问一次地形（像素）。半像素：一整像素一步的话，斜着穿过一个
/// 像素厚的角时两个采样点可以分别落在角的两边，钩子就穿过它了。
const ROPE_STEP: Fx = Fx::HALF;

/// 绳索：沿瞄准方向从身体中心甩出一条钩子，在 `rope_len × 力度` 以内找第一块实体格，
/// 它**前一个**采样点就是钩点。够不着就什么都不发生，绳索也不算用过。
///
/// 钩住了：`Turn::rope_used` 置位（一个回合一次），钩点记进 `State::rope_anchor`，
/// 虫子开始沿直线被拉向钩点（[`Worm::pull`]；绳长 `State::rope_len` 是 0 = 还在收），
/// 发一条 `RopeAttached`。**不置 `fired`、不结束回合** —— 甩完绳回合还在，还能走、
/// 还能开一炮。半空中甩不了，那一条在 `fire` 里。
///
/// 之后被拉着的每一步见 [`step_worms`]：没按方向键是直线拉近（第一版），按着方向键
/// 是荡（第二版），按开火是松手（[`release_rope`]）。
fn fire_rope(s: &mut State, slot: usize, out: &mut EventSink) {
    if s.turn.rope_used != 0 {
        return;
    }
    let a = Angle::from_steps(s.turn.aim as i32);
    let dir = trig::dir(a);
    let from = s.worms[slot].centre_fx();
    let reach = (s.rules.rope_len * s.turn.power as i32 / 65_536).max(0);
    let mut anchor = from.to_px();
    let mut i = 1;
    // 采样点是 `from + dir × i × ROPE_STEP`。`i / 2` 就是它离 `from` 多少个像素。
    while i / 2 <= reach {
        let (px, py) = (from + dir.scale(Fx::from_int(i) * ROPE_STEP)).to_px();
        // 界外是空气（`Terrain::at`），一条直线出了世界就不会再回来：走完为止。
        if s.terrain.is_solid(px, py) {
            s.turn.rope_used = 1;
            s.turn.walk = 0;
            // 让**身体中心**贴到钩点上；身体中心在脚底上方 `WORM_H / 2`。
            let (tx, ty) = (anchor.0, anchor.1 + WORM_H / 2);
            let d = dist_px(tx - s.worms[slot].x as i32, ty - s.worms[slot].y as i32);
            if d > 0 {
                let rules = s.rules;
                s.worms[slot].pull(&rules, tx, ty);
            }
            s.rope_anchor = Vec2::new(Fx::from_int(anchor.0), Fx::from_int(anchor.1));
            s.rope_len = Fx::ZERO;
            let pos = Vec2::new(Fx::from_int(anchor.0), Fx::from_int(anchor.1));
            out.push(Event::new(EventKind::RopeAttached, slot, pos, d as i32));
            return;
        }
        anchor = (px, py);
        i += 1;
    }
}

/// 绳断了：钩点和绳长清零。它们只在有虫子 `flying == FLY_ROPE` 时有意义。
fn rope_done(s: &mut State) {
    s.rope_anchor = Vec2::ZERO;
    s.rope_len = Fx::ZERO;
}

/// 松手（绳索第二版）：被绳拉着的虫子按开火。绳断了，虫子带着**这一刻的速度**飞出去
/// （拉着的那份、或者荡出来的那份），之后走和跳跃同一条飞行规则 —— 受重力、落地伤害
/// 从**松手的地方**算。不算开火、不结束回合。
fn release_rope(s: &mut State, slot: usize) {
    let worm = &mut s.worms[slot];
    worm.flying = FLY_JUMP;
    worm.fall_from = worm.y;
    rope_done(s);
}

// ── 虫子 ────────────────────────────────────────────────────────

/// 重力、落地伤害、当前虫子的行走。
///
/// 重力对**所有**虫子生效，每个相位都生效 —— 爆炸炸掉谁脚下的地，谁就掉。
fn step_worms(s: &mut State, out: &mut EventSink) {
    for i in 0..MAX_WORMS {
        if s.worms[i].alive == 0 {
            continue;
        }

        // 被炸飞的虫子先飞。飞行结束（撞上东西）的那一 tick 就交给下落
        // 规则：脚下有地就落地（伤害按飞行最高点算），没有就从这里开始掉。
        if s.worms[i].flying != 0 {
            let on_rope = s.worms[i].flying == FLY_ROPE;
            let flight = if on_rope && s.turn.walk != 0 {
                // 荡（绳索第二版）：被拉着的时候按住了方向键，绳不再收。按下的第一 tick
                // 把绳长定在此时离钩点的距离上，速度清零 —— 拉着的那份速度是绳在收，
                // 不是虫子的。之后每 tick 受重力、被按键往那一边推（[`Worm::swing`]）。
                if s.rope_len == Fx::ZERO {
                    let centre = s.worms[i].fly_pos - Vec2::new(Fx::ZERO, Fx::from_int(WORM_H / 2));
                    let off = centre - s.rope_anchor;
                    s.rope_len = hypot_fx(off.x, off.y).max(Fx::ONE);
                    s.worms[i].fly_vel = Vec2::ZERO;
                }
                let (anchor, len, gravity) = (s.rope_anchor, s.rope_len, s.gravity);
                let rules = s.rules;
                s.worms[i].swing(&s.terrain, &rules, gravity, anchor, len, s.turn.walk as i32)
            } else {
                if on_rope && s.rope_len != Fx::ZERO {
                    // 松开方向键：绳又开始收，从虫子此刻的位置朝钩点直着拉（第一版的路）。
                    s.rope_len = Fx::ZERO;
                    let tx = s.rope_anchor.x.floor_int();
                    let ty = s.rope_anchor.y.floor_int() + WORM_H / 2;
                    let rules = s.rules;
                    s.worms[i].pull(&rules, tx, ty);
                }
                s.worms[i].fly(&s.terrain, s.gravity)
            };
            match flight {
                Flight::Flying => continue,
                Flight::OutOfWorld => {
                    if on_rope {
                        rope_done(s);
                    }
                    let hp = s.worms[i].hp;
                    damage_worm(s, i, hp, DEATH_VOID, out);
                    continue;
                }
                Flight::Stopped => {
                    if on_rope {
                        rope_done(s);
                    }
                    s.worms[i].falling = 1;
                    if s.worms[i].supported(&s.terrain) {
                        land(s, i, out);
                    }
                    continue;
                }
            }
        }

        if s.worms[i].supported(&s.terrain) {
            if s.worms[i].falling != 0 {
                land(s, i, out);
            }
            continue;
        }

        if s.worms[i].falling == 0 {
            s.worms[i].falling = 1;
            s.worms[i].fall_from = s.worms[i].y;
        }

        if s.worms[i].fall(&s.terrain, &s.rules) {
            // 掉出世界底边 = 死，和抛射物的 `OutOfBounds` 同一条边界。
            // 扣满血而不是直接置 `alive = 0`：死亡只有一条路径
            // （`damage_worm`），于是 `WormDamaged` → `WormDied` 的
            // 事件顺序对每一种死法都成立。
            let hp = s.worms[i].hp;
            damage_worm(s, i, hp, DEATH_VOID, out);
            continue;
        }

        if s.worms[i].supported(&s.terrain) {
            land(s, i, out);
        }
    }

    // 水：脚底到了水面就淹死。放在全部移动之后、一处判 —— 飞、掉、走三条
    // 路都可能把虫子送进水里，各判一次就是三份实现。
    let water = s.water_level();
    if water > 0 {
        for i in 0..MAX_WORMS {
            if s.worms[i].alive != 0 && s.worms[i].y as i32 >= water {
                let hp = s.worms[i].hp;
                damage_worm(s, i, hp, DEATH_WATER, out);
            }
        }
    }

    // 行走：只有当前虫子、只在瞄准相位、只在站着的时候。
    //
    // "站着的时候"那一条是刻意的：半空中不能改方向。能改的话
    // 走路就变成了飞行（按住方向键 + 反复走下悬崖）。
    let slot = s.turn.worm as usize;
    if s.turn.walk != 0
        && s.turn.phase() == Some(TurnPhase::Aiming)
        && slot < MAX_WORMS
        && s.worms[slot].alive != 0
        && s.worms[slot].falling == 0
        && s.worms[slot].flying == 0
    {
        let dir = s.turn.walk as i32;
        s.worms[slot].walk(&s.terrain, &s.rules, dir);
    }
}

/// 落地。只在"上一 tick 在掉、这一 tick 站住了"的那一刻调一次。
fn land(s: &mut State, i: usize, out: &mut EventSink) {
    s.worms[i].falling = 0;
    let dmg = s.worms[i].fall_damage(&s.rules);
    if dmg > 0 {
        damage_worm(s, i, dmg, DEATH_FALL, out);
    }
}

/// 扣血，可能致死。**唯一的伤害入口和唯一的死亡入口。**
///
/// 爆炸、落地、掉出世界三种来源都走这里，于是：
/// - `WormDamaged` 的 `param` 永远是**实际**掉血量（残血虫子被 45 点
///   伤害打死时是它剩的那几点）—— 飘字因此不会说谎；
/// - `WormDied` 永远紧跟在一个 `WormDamaged` 后面，壳可以无条件地
///   "收到掉血就飘字，收到死亡就播动画"。
fn damage_worm(s: &mut State, i: usize, amount: u16, cause: i32, out: &mut EventSink) {
    if s.worms[i].alive == 0 || amount == 0 {
        return;
    }
    let actual = amount.min(s.worms[i].hp);
    s.worms[i].hp -= actual;

    let pos = s.worms[i].centre_fx();
    out.push(Event::new(EventKind::WormDamaged, i, pos, actual as i32));

    if s.worms[i].hp == 0 {
        s.worms[i].alive = 0;
        out.push(Event::new(EventKind::WormDied, i, pos, cause));
    }
}

/// `(px, py)` 落在哪只活虫身上。**槽位小的优先** —— 顺序必须是定的。
fn worm_at(s: &State, px: i32, py: i32) -> Option<usize> {
    (0..MAX_WORMS).find(|&i| s.worms[i].alive != 0 && s.worms[i].contains_px(px, py))
}

// ── 抛射物 ──────────────────────────────────────────────────────

/// 杀掉一个抛射物并记一个终结事件。
///
/// 三条终结路径（撞地 / 出界 / 子步闸）原来各写一遍「置 `alive`、减
/// `proj_count`、push 事件」。收成一个函数不是为了短，是因为 M1 给撞地
/// 那条路径加了第四步（挖洞），M2 又加了第五步（伤害）—— 复制三遍的
/// 代码里，漏掉一遍的那次不会报错，只会让某条路径上的炮弹不伤人。
fn terminate(
    s: &mut State,
    i: usize,
    kind: EventKind,
    pos: Vec2,
    param: i32,
    out: &mut EventSink,
    undo: &mut Undo<'_>,
) {
    let w = s.weapons.get(s.projectiles[i].kind);
    // `Impact` 的 `param` 就是爆炸半径，而半径只有武器表知道 ——
    // 在这里取一次，而不是在两个 `Impact` 调用点各取一次。
    let param = if kind == EventKind::Impact {
        w.blast_r as i32
    } else {
        param
    };

    s.projectiles[i].alive = 0;
    s.proj_count = s.proj_count.saturating_sub(1);
    out.push(Event::new(kind, i, pos, param));

    if kind == EventKind::Impact {
        explode(s, i, pos, w, out, undo);
    }
}

/// 爆炸：先挖地，再伤人。
///
/// 事件顺序因此固定为 `Impact` → `TerrainCarved` → `WormDamaged`*
/// → `WormDied`*。这个顺序是**对外契约**（壳按它放音效、刷纹理、飘字），
/// 所以它写在这里，不写在某个宿主里。
///
/// 先挖后伤的理由：挖完地面，被炸空脚下的虫子在**同一 tick** 就开始下落。
/// 反过来的话落地伤害会晚一帧判定，而那一帧里虫子站在一个已经不存在的
/// 地面上。
fn explode(
    s: &mut State,
    slot: usize,
    pos: Vec2,
    w: Weapon,
    out: &mut EventSink,
    undo: &mut Undo<'_>,
) {
    let (cx, cy) = pos.to_px();

    let rect = s
        .terrain
        .carve_circle(cx, cy, w.blast_r as i32, w.blast_core as i32, w.carve, undo);
    // 爆心完全落在界外时什么都没挖 —— 那就不发事件，宿主也不用上传。
    if !rect.is_empty() {
        out.push(Event::new(
            EventKind::TerrainCarved,
            slot,
            pos,
            w.blast_r as i32,
        ));
    }

    for i in 0..MAX_WORMS {
        if s.worms[i].alive == 0 {
            continue;
        }
        let (wx, wy) = s.worms[i].centre_px();
        // 整数像素距离。**不在 `Fx` 里算平方**：`Fx` 的整数范围是 ±32768,
        // 而 1024² 会饱和（§3.7）。
        let d = dist_px(wx - cx, wy - cy);
        let dmg = w.damage_at(d);
        // 被炸到 = 绳断了（活着的话 `knock` 把 `flying` 换成 `FLY_KNOCKED`）：钩点和绳长
        // 一并清掉。**没伤到的不算**：擦个边不是松手，虫子照旧挂在绳上。
        if dmg > 0 && s.worms[i].flying == FLY_ROPE {
            rope_done(s);
        }
        damage_worm(s, i, dmg, DEATH_BLAST, out);
        // 击退：活下来的才飞。伤害先结算、再飞 —— 死于这次爆炸的虫子
        // 不会在死后还被推一把（死虫的位置是墓碑的位置）。
        if s.worms[i].alive != 0 {
            let rules = s.rules;
            s.worms[i].knock(&rules, wx - cx, wy - cy, d, dmg);
        }
    }

    // 集束：撒子弹（`W_CLUSTER`）。子弹是下一个槽位那把武器。
    if w.clusters() {
        let child = s.projectiles[slot].kind + 1;
        let cw = s.weapons.get(child);
        // 从爆心往上抬 3 像素再撒：贴着地面撒的话，往下那一半子弹在
        // 出生的那个子步里就撞地，看起来像"没撒出来"。
        let origin = Vec2::new(pos.x, pos.y - Fx::from_int(3));
        for &(vx, vy) in CLUSTER_FAN.iter() {
            // 槽位耗尽 = 少撒几颗，静默（和 `spawn_projectile` 同一条规则）。
            s.spawn_projectile(origin, Vec2::new(vx, vy), child, cw.fuse as u32);
        }
    }
}

/// 空袭的炸弹：相对落点的横向偏移（像素）和初速度。占位手感值。
const AIRSTRIKE_OFFSETS: [i32; 5] = [-40, -20, 0, 20, 40];
const AIRSTRIKE_VEL: Vec2 = Vec2::new(Fx::ZERO, Fx::from_int(2));

/// 一次弹跳之后剩下多少速度。占位手感值，没调过。
pub const BOUNCE_KEEP: Fx = Fx::ratio(1, 2);

/// 集束炸弹撒出的子弹的初速度：一个朝上的扇形，左右对称。**常量，不抽随机**
/// —— 随机要动 `State.rng`，而一个"撒得有多散"的手感值不值得多一次 rng 消耗
/// （那会让所有之后的风向都变）。占位手感值，没调过。
const CLUSTER_FAN: [(Fx, Fx); 5] = [
    (Fx::ratio(-2, 1), Fx::ratio(-5, 2)),
    (Fx::ratio(-1, 1), Fx::ratio(-3, 1)),
    (Fx::ZERO, Fx::ratio(-16, 5)),
    (Fx::ratio(1, 1), Fx::ratio(-3, 1)),
    (Fx::ratio(2, 1), Fx::ratio(-5, 2)),
];

fn step_projectiles(s: &mut State, out: &mut EventSink, undo: &mut Undo<'_>) {
    let gravity = s.gravity;
    let wind = s.wind;

    for i in 0..s.projectiles.len() {
        if s.projectiles[i].alive == 0 {
            continue;
        }

        // ── 积分：半隐式欧拉。先更新速度，再用新速度更新位置。 ───────
        //
        // 顺序是刻意固定的。显式欧拉（先位置后速度）在能量上更不稳定，
        // 但两者都确定 —— 选半隐式只是因为抛物线更接近解析解。
        // **真正重要的是这个顺序写下来了，不会有人"顺手"改。**
        s.projectiles[i].vel.y += gravity;
        // 风只吹受风的武器（`W_WIND`）—— 经典里霰弹和近战不受风。
        if s.weapons.get(s.projectiles[i].kind).wind_affected() {
            s.projectiles[i].vel.x += wind;
        }

        let vel = s.projectiles[i].vel;

        // ── 子步进 ──────────────────────────────────────────────
        //
        // 步数 = ceil(max(|vx|, |vy|)) ，保证每个子步移动不超过 1 px，
        // 于是不会穿过 1 px 厚的墙（§4.3）。
        //
        // 用 max 而不是距离：距离要算平方（§3.7 禁止），而 max
        // 是它的 1 倍到 √2 倍，偏保守的方向。
        let span = vel.x.abs().max(vel.y.abs());
        let want = span.floor_int() + 1;
        let steps = if want < 1 {
            // 今天到不了这里：`span >= 0`，所以 `want >= 1`。它是一道
            // **守门**，守的是有人把上面那个公式改成带符号的那一天 ——
            // `steps == 0` 的炮弹不动、不终结、永远占着一个槽位，而它
            // 不崩溃也不报错（`tests/projectile.rs` 里那条
            // `the_weakest_possible_shot_still_moves_and_still_lands`
            // 就是从外面钉这件事的）。
            1
        } else if want as u32 > MAX_SUBSTEPS {
            // 闸触发：抛射物被强制终止，并且这件事是**可观测的**。
            // 不挖洞 —— 这是一个参数错误，不是一次命中。
            let pos = s.projectiles[i].pos;
            terminate(s, i, EventKind::SubstepLimit, pos, want, out, undo);
            continue;
        } else {
            want as u32
        };

        let dp = vel.div_int(steps as i32);
        let mut hit = false;

        for _ in 0..steps {
            let next = s.projectiles[i].pos + dp;
            let (px, py) = next.to_px();

            // 终结顺序：出界 → 虫子 → 地形。三者在同一个像素上同时成立时
            // 这个顺序决定了结果，所以它必须是定的。
            if !(0..WORLD_W).contains(&px) || py >= WORLD_H {
                terminate(s, i, EventKind::OutOfBounds, next, 0, out, undo);
                hit = true;
                break;
            }

            // 直接命中一只虫子 = 一次普通的 `Impact`。**没有"直击伤害"**：
            // 爆炸的径向伤害在 d ≈ 0 处已经是全额，再加一份就有了两条
            // 伤害路径 —— 而两条路径里总有一条忘了发事件。
            if worm_at(s, px, py).is_some() {
                terminate(s, i, EventKind::Impact, next, 0, out, undo);
                hit = true;
                break;
            }

            // py < 0 不算出界：炮弹可以飞到画面上方再掉回来（经典行为）。
            if py >= 0 && s.terrain.is_solid(px, py) {
                let proj = s.projectiles[i];
                if s.weapons.get(proj.kind).bounces() && proj.fuse > 0 {
                    // 弹开：速度沿表面法线反射，再衰减。位置**不动**（停在最后
                    // 一个空的像素上），这一 tick 剩下的子步不走了 —— 新速度
                    // 从下一 tick 开始生效，于是一次弹跳在一 tick 里只算一次，
                    // 不会在同一个坑里来回撞。
                    let n = s.terrain.normal_at(px, py);
                    let v = proj.vel;
                    let dot = v.x * n.x + v.y * n.y;
                    let refl =
                        Vec2::new(v.x - (dot * n.x).mul_int(2), v.y - (dot * n.y).mul_int(2));
                    s.projectiles[i].vel = refl.scale(s.rules.bounce_keep);
                    break;
                }
                terminate(s, i, EventKind::Impact, next, 0, out, undo);
                hit = true;
                break;
            }

            // 水：沉掉，不炸（`OutOfBounds`，`param = 1` 表示"落水"，0 是出界）。
            // 在地形之后判：水面以下还是实心的格子（经典图没有水，岛屿图的岛脚）
            // 照样是一次撞地。
            let water = s.water_level();
            if water > 0 && py >= water {
                terminate(s, i, EventKind::OutOfBounds, next, 1, out, undo);
                hit = true;
                break;
            }

            s.projectiles[i].pos = next;
        }

        if hit {
            continue;
        }

        if s.projectiles[i].fuse > 0 {
            s.projectiles[i].fuse -= 1;
            if s.projectiles[i].fuse == 0 {
                // 引信到点 = 空爆，一样挖洞、一样伤人。
                let pos = s.projectiles[i].pos;
                terminate(s, i, EventKind::Impact, pos, 0, out, undo);
            }
        }
    }
}
