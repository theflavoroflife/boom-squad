//! `RenderView` —— 壳只读这个，不读 `State`（OVERVIEW §9.2）。
//!
//! 三个收益：每帧**一次** FFI 调用；内部 `State` 布局可自由演进不牵动客户端；
//! C# 只需镜像一个小而稳定的结构体。
//!
//! 地形**不进** `RenderView`（512 KB/帧是浪费）—— 走 `TerrainCarved` 事件
//! + `sim_terrain_blit(rect)` 按矩形取数（§3.1、§4.6）。

use crate::fx::Vec2;
use crate::state::State;
use crate::turn::Turn;
use crate::worm::{team_of, MAX_TEAMS, MAX_WORMS};
use bytemuck::{Pod, Zeroable};

pub const MAX_PROJ_VIEW: usize = 256;

#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct ProjView {
    pub pos: Vec2,
    /// 速度也给出去：壳用它做拖尾朝向和运动模糊，
    /// 但**不能**用它推算下一帧位置（那就是在壳里做物理了，§9.4）。
    pub vel: Vec2,
    pub kind: u16,
    pub alive: u16,
}

const _: () = assert!(core::mem::size_of::<ProjView>() == 20);

/// 一只虫子的可见部分。12 字节。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct WormView {
    /// 脚底中心（像素）。虫子的位置本来就是整数像素（见 `worm.rs` 头注释），
    /// 所以这里不需要定点 —— 壳直接拿它当屏幕坐标用。
    pub x: i16,
    pub y: i16,
    pub hp: u16,
    /// 队伍。**它在 `State` 里是派生的**（`slot % MAX_TEAMS`），在这里是
    /// 一个字段 —— 这不违反 §4.1：投影是由那**唯一一份**实现
    /// （`worm::team_of`）算出来的，壳不自己算。少了它，每个壳都要
    /// 重新实现一次取模，而那就是三份实现了。
    pub team: u8,
    pub alive: u8,
    pub facing: i8,
    /// 在不在飞，以及是哪一种飞（[`crate::worm::FLY_KNOCKED`] / [`FLY_JUMP`] /
    /// [`FLY_ROPE`]，和 `Worm::flying` 同一个值；0 = 不在飞）。
    ///
    /// 壳靠它做两件事：放"被击飞 / 跳 / 被绳拉 / 荡绳"的动画，以及决定**绳还画不画**
    /// —— 钩点在 `State::rope_anchor` 里（sim 自己算荡绳要用它），但这个视图
    /// 不抄一份：壳照旧从 `RopeAttached` 事件里记下钩点，画到这只虫子的
    /// `flying` 离开 [`FLY_ROPE`] 为止（拉到了、撞上了、松手了都会让它离开）。
    pub flying: u8,
    pub _pad: [u8; 2],
}

const _: () = assert!(core::mem::size_of::<WormView>() == 12);

#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct RenderView {
    pub tick: u32,
    pub proj_count: u32,
    /// 整个回合状态，**原样**给出去。
    ///
    /// 不裁剪成"壳需要的那几个字段"：准星角度、力度条、当前虫子、相位、
    /// 回合计时全都要画，而那已经是 `Turn` 的全部内容。复制一份裁剪过的
    /// 结构体只会多出一处要同步的定义。
    ///
    /// 顺带，这是联机时对手的准星能被画出来的**唯一诚实渠道**：
    /// 瞄准状态在 `State` 里，所以它和位置一样是同步的事实，
    /// 不是本地猜测。
    pub turn: Turn,
    pub worms: [WormView; MAX_WORMS],
    pub projectiles: [ProjView; MAX_PROJ_VIEW],
    /// 钢梁一局每队几根 —— 所有钢梁武器共用的那一个数（它们的 `fuse`，内容保证一致；
    /// 0 = 不限；表里没有钢梁也是 0）。
    ///
    /// 和 [`Self::girders_left`] 一起给出去，是因为"还剩几根"要拿上限减用掉的 ——
    /// 那个减法在 sim 里做一次（§4.1：派生数据只有一份实现），壳只负责显示。
    pub girder_limit: u16,
    /// 每队还剩几根钢梁。**不限量时是 `u16::MAX`**，不是 0：壳把 0 读成"一根都没有"
    /// 是最自然的误读，而不限量的意思恰恰相反。
    pub girders_left: [u16; MAX_TEAMS],
    pub _pad: [u8; 2],
}

const _: () = assert!(
    core::mem::size_of::<RenderView>()
        == 8 + core::mem::size_of::<Turn>()
            + 12 * MAX_WORMS
            + 20 * MAX_PROJ_VIEW
            + 2
            + 2 * MAX_TEAMS
            + 2
);

impl Default for RenderView {
    fn default() -> Self {
        RenderView {
            tick: 0,
            proj_count: 0,
            turn: Turn::default(),
            worms: [WormView::default(); MAX_WORMS],
            projectiles: [ProjView::default(); MAX_PROJ_VIEW],
            girder_limit: 0,
            girders_left: [u16::MAX; MAX_TEAMS],
            _pad: [0; 2],
        }
    }
}

/// 从 `State` 投影出 `RenderView`。
///
/// 注意它是**投影，不是引用** —— 壳拿到的是一份拷贝。这是 §9.4 那条
/// "不许直接读 `State` 字节"红线能成立的前提。
pub fn render_view(s: &State, out: &mut RenderView) {
    out.tick = s.tick;
    out.proj_count = s.proj_count;
    out.turn = s.turn;
    for (i, w) in s.worms.iter().enumerate() {
        out.worms[i] = WormView {
            x: w.x,
            y: w.y,
            hp: w.hp,
            team: team_of(i),
            alive: w.alive,
            facing: w.facing,
            flying: w.flying,
            _pad: [0; 2],
        };
    }
    for (i, p) in s.projectiles.iter().take(MAX_PROJ_VIEW).enumerate() {
        out.projectiles[i] = ProjView {
            pos: p.pos,
            vel: p.vel,
            kind: p.kind,
            alive: p.alive,
        };
    }
    // 钢梁：上限是钢梁武器的 `fuse`（`Content::validate` 保证所有钢梁写的是同一个数，
    // 所以取第一把就够了；没有钢梁武器就是 0）。用掉的根数在 `State::girders_used`。
    let limit = s
        .weapons
        .slots
        .iter()
        .find(|w| w.girder())
        .map_or(0, |w| w.fuse);
    out.girder_limit = limit;
    for (t, left) in out.girders_left.iter_mut().enumerate() {
        *left = if limit == 0 {
            u16::MAX
        } else {
            limit.saturating_sub(s.girders_used[t])
        };
    }
}
