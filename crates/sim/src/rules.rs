//! 规则内容块（OVERVIEW §6.4 的 `RuleConfig`）：全局手感参数。
//!
//! 走路能爬多高、摔多高开始掉血、击退多猛、手雷弹回多少、水面在哪 ——
//! 这些数原来是 `worm.rs` / `step.rs` / `terrain.rs` 里的常量。它们和武器表一样
//! 是**内容**：策划要调，而且一局之内不变。所以它们进 `State`（于是进哈希，
//! 于是一张规则表不一致不是一次静默分叉，是第 0 tick 的哈希不一致），和武器表
//! 一起由"装内容"那一步写（`State::load_default_content`）。
//!
//! 原来那几个常量**留着**，作为默认值的唯一来源：`Rules::m6_default()` 是从它们
//! 拼出来的，测试里拿它们当期望值也照样成立。
//!
//! ## 为什么是定长
//!
//! 和武器表同一条理由：它在 `State` 里，`State` 是 `Pod` 扁平内存，而且它和武器表
//! 一起是 `Welcome` 带给每个客户端的内容块（`sim_content_size()`，Go 侧写死 320）。
//! 原来留的几个 `i32` 是下一个手感参数的位置（跳跃用掉了 4 个，绳索 3 个）——
//! **现在满了**：再加一个参数要把这里和 `Content` 一起加大，Go 侧的 `ContentBytes`
//! 跟着改。

use crate::fx::Fx;
use crate::worm;
use bytemuck::{Pod, Zeroable};

/// 全局手感参数。64 字节。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct Rules {
    /// 走路一步能爬多高（像素）。
    pub max_step: i32,
    /// 走路一步能走下多深（像素）。再深就是"掉下去"。
    pub max_fall: i32,
    /// 下落速度（像素/tick）。
    pub fall_speed: i32,
    /// 这个高度以内的下落不掉血（像素）。
    pub fall_safe: i32,
    /// 超出 `fall_safe` 的每几像素掉 1 点血。必须 > 0。
    pub fall_damage_div: i32,
    /// 击退：每掉 1 点血换来多少初速度（像素/tick）。
    pub knock_per_hp: Fx,
    /// 击退初速度上限（像素/tick）。
    pub knock_max: Fx,
    /// 手雷每弹一次剩下多少速度（比例）。
    pub bounce_keep: Fx,
    /// 有水的图的水面（像素 y）。地图只说"有没有水"（`State::water`），
    /// 水面在哪由这里说 —— 于是装地图和装内容的先后顺序无关紧要。
    pub water_y: i32,
    /// 往前跳的初速度（像素/tick）：水平（顺着朝向）和向上。
    pub jump_vx: Fx,
    pub jump_vy: Fx,
    /// 后空翻的初速度：水平（**逆着**朝向）和向上。比往前跳高、比往前跳近。
    pub flip_vx: Fx,
    pub flip_vy: Fx,
    /// 绳索最长伸多远（像素）。力度条按比例缩短它（满力度 = 这么长）。
    pub rope_len: i32,
    /// 被绳索拉近的速度（像素/tick）。必须 > 0：0 会让虫子悬在半空、回合永远等不到结束。
    pub rope_speed: Fx,
    /// 荡绳（按住方向键）时每 tick 给多少水平速度（像素/tick²）。0 = 挂着不动。
    pub rope_pump: Fx,
}

const _: () = assert!(core::mem::size_of::<Rules>() == 64);

impl Rules {
    /// 默认规则：M6 第一刀时的那几个常量。
    pub const fn m6_default() -> Rules {
        Rules {
            max_step: worm::MAX_STEP,
            max_fall: worm::MAX_FALL,
            fall_speed: worm::FALL_SPEED,
            fall_safe: worm::FALL_SAFE,
            fall_damage_div: worm::FALL_DAMAGE_DIV,
            knock_per_hp: worm::KNOCK_PER_HP,
            knock_max: worm::KNOCK_MAX,
            bounce_keep: crate::step::BOUNCE_KEEP,
            water_y: crate::terrain::ISLAND_WATER_Y,
            jump_vx: worm::JUMP_VX,
            jump_vy: worm::JUMP_VY,
            flip_vx: worm::FLIP_VX,
            flip_vy: worm::FLIP_VY,
            rope_len: worm::ROPE_LEN,
            rope_speed: worm::ROPE_SPEED,
            rope_pump: worm::ROPE_PUMP,
        }
    }

    /// 一张全零的规则表 —— 没装内容的 `State`。
    ///
    /// 它不是一张"能用"的表（`fall_damage_div == 0` 会除零），所以代码里每个
    /// 用到除法的地方都要先问这个。装内容是开局的一部分，忘了装的症状应该是
    /// 一次响亮的拒绝，不是一次除零。
    pub const fn is_loaded(&self) -> bool {
        self.fall_damage_div > 0
    }
}
