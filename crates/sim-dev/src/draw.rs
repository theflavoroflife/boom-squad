//! 画一帧 —— 热座和联机**共用这一份**。
//!
//! ## 为什么是一个模块，不是两段代码
//!
//! 这个 crate 存在的全部价值是一个蕴含关系（见 `main.rs` 头）：
//!
//! > 在窗口里看着对 ⟹ 在 Unity 里看着对
//!
//! 两种模式各画一份的那天，这个蕴含就多了一个前提"而且两份画法一样"
//! —— 而那是一条没人检查的纪律。所以画法只有一份，联机模式能看见的
//! 每一个像素都是热座模式验过的那条路径。
//!
//! ## 这里一行游戏逻辑都没有
//!
//! 和 `main.rs` 受同一条红线约束（§9.4）。本模块每一次对 `sim` 的调用
//! 都有一个 FFI 对应物（`Terrain::blit` = `sim_terrain_blit`、
//! `body_box`、`Worm::muzzle` = `sim_muzzle`、`Event::carved_rect` =
//! `sim_carved_rect`、`Turn::accepts_from` = `sim_accepts_input`、钢梁预览的
//! `step::girder_target` = `sim_girder_rect`），因为
//! Unity 壳只有那些口子。开发宿主走一条别人走不了的捷径，上面那个蕴含
//! 就不成立了。
//!
//! ## 血条的分母来自**开局契约**
//!
//! 第一刀这里是一个 `const FULL_HP = golden::spec().worm_hp`。联机之后
//! 那个常量是错的：这一局的契约来自服务端的 `Welcome`，不是本机的
//! `golden::spec()`。所以 [`draw_frame`] 收一个 `&SimSpec` 参数 ——
//! **这一局的那一份**。

use sim::state::{WORLD_H, WORLD_W};
use sim::terrain::{Terrain, SOLID};
use sim::turn::TurnPhase;
use sim::worm::{body_box, FLY_ROPE, MAX_TEAMS, WORM_H};
use sim::{Event, EventKind, Rect, RenderView, SimSpec, State};

use crate::controls::Requested;

pub const W: usize = WORLD_W as usize;
pub const H: usize = WORLD_H as usize;

// ── 调色板（§9.6：地形低饱和、角色高饱和，可读性第一） ─────────────
const C_SKY: u32 = 0x1E_2A_38;
/// 水面以下的空气格。只有有水的图（岛屿图）才画得出来。
const C_WATER: u32 = 0x1F_4E_7A;
const C_TERRAIN: u32 = 0x6B_7A_5E;
const C_TERRAIN_EDGE: u32 = 0x8E_9E_7A;
/// 有密度但**不实体**（`0 < d <= SOLID`）：抛射物穿得过去。
/// 单独一个颜色，于是"软边"肉眼可见 —— 不然挖完的坑边缘看起来是硬的，
/// 而碰撞判定说它是空的，两者不一致时没人会怀疑是画错了。
const C_TERRAIN_SOFT: u32 = 0x3A_46_3E;
const C_PROJ: u32 = 0xFF_C2_3B;
const C_AIM: u32 = 0x40_5A_70;
const C_MUZZLE: u32 = 0xE8_5A_3C;
const C_BAR_BG: u32 = 0x2C_3A_4A;
const C_BAR_FG: u32 = 0x5A_C8_6E;
const C_FLASH: u32 = 0xFF_FF_FF;
/// 当前回合那只虫子头上的标记。
const C_CURSOR: u32 = 0xFF_FF_FF;
/// 绳。暖色，在地形和四支队色里都不重样 —— 它是画面上唯一一条从虫子
/// 通向远处的东西，得一眼认出来是"连着地形"而不是一条瞄准线。
const C_ROPE: u32 = 0xE6_D2_8C;
/// 钢梁预览的框。冷灰 —— 钢的颜色，和地形（低饱和绿）、瞄准线（暗蓝）都分得开。
const C_GIRDER: u32 = 0xB8_C4_CC;
/// 队伍色。高饱和、互为对比色 —— 四队要在一张低饱和的地形上能一眼分开。
///
/// 长度和 `MAX_TEAMS` 绑在一起（下面那条断言），于是加第五队的那天
/// 这里会**编译失败**，而不是悄悄把第五队画成第一队的颜色。
const C_TEAM: [u32; MAX_TEAMS] = [0x4A_9E_FF, 0xFF_6B_4A, 0x8E_E0_5A, 0xE0_7A_D8];
const _: () = assert!(C_TEAM.len() == MAX_TEAMS);

/// 相位名。和事件日志里那个 `kind=4` 一样是**协议词**，不过 `loc` ——
/// 它是 `TurnPhase` 的变体名，翻译它只会让日志和代码对不上。
pub fn phase_name(p: u8) -> &'static str {
    match TurnPhase::from_u8(p) {
        Some(TurnPhase::Aiming) => "Aiming",
        Some(TurnPhase::Resolving) => "Resolving",
        Some(TurnPhase::Settling) => "Settling",
        Some(TurnPhase::GameOver) => "GameOver",
        // 非法字节。sim 会在下一 tick 把它修好（`turn::step_turn`），
        // 但在那之前它该是看得见的。
        None => "?",
    }
}

// ── 画布 ────────────────────────────────────────────────────────
//
// 两块 u32 缓冲，没有 GPU、没有材质、没有相机。
// 地形本来就是一张位图（§4.1），抛射物是几个点 —— 这就够了。
//
// `bg` 是**持久的地形层**：每帧只 memcpy 到 `buf`，不重新采样 512 KB
// 密度场。它只在开局和 `TerrainCarved` 时局部更新 —— 这正是 §4.6
// 规定的宿主行为，所以开发宿主走的是真实路径，不是一条捷径。

pub struct Canvas {
    pub buf: Vec<u32>,
    bg: Vec<u32>,
    /// `Terrain::blit` 的落点。复用，避免每次爆炸分配一次。
    tile: Vec<u8>,
}

impl Canvas {
    pub fn new() -> Canvas {
        Canvas {
            buf: vec![C_SKY; W * H],
            bg: vec![C_SKY; W * H],
            tile: Vec::new(),
        }
    }

    fn clear(&mut self) {
        self.buf.copy_from_slice(&self.bg);
    }

    /// 把地形的一个矩形重画进背景层。
    ///
    /// 走 `Terrain::blit`（= `sim_terrain_blit` 的函数体），不直接读
    /// `terrain.cells` —— 理由见模块头。
    ///
    /// `water_y` 是 `State::water_y`（0 = 没有水）：水面以下的**空气**画成水 ——
    /// 实心的格子照样画成土，和 sim 的判定一致（水只淹没空气）。
    pub fn paint_terrain(&mut self, t: &Terrain, water_y: i32, r: Rect) {
        if r.is_empty() {
            return;
        }
        self.tile.clear();
        self.tile.resize(r.len(), 0);
        if t.blit(r, &mut self.tile) == 0 {
            // `blit` 宁可不画也不画错一半。走到这里说明缓冲没备够，
            // 那是本函数上面三行的 bug，不是 sim 的。
            return;
        }
        let stride = r.w() as usize;
        for (row, y) in (r.y0 as usize..r.y1 as usize).enumerate() {
            let dst = &mut self.bg[y * W + r.x0 as usize..y * W + r.x1 as usize];
            let src = &self.tile[row * stride..(row + 1) * stride];
            let wet = water_y > 0 && y as i32 >= water_y;
            for (d, &s) in dst.iter_mut().zip(src.iter()) {
                *d = if s == 0 && wet {
                    C_WATER
                } else {
                    density_colour(s)
                };
            }
        }
    }

    #[inline]
    fn put(&mut self, x: i32, y: i32, c: u32) {
        if x >= 0 && y >= 0 && (x as usize) < W && (y as usize) < H {
            self.buf[y as usize * W + x as usize] = c;
        }
    }

    fn rect(&mut self, x: i32, y: i32, w: i32, h: i32, c: u32) {
        for dy in 0..h {
            for dx in 0..w {
                self.put(x + dx, y + dy, c);
            }
        }
    }

    fn disc(&mut self, cx: i32, cy: i32, r: i32, c: u32) {
        // 平方在整数像素空间里算，**不在 `Fx` 里**（§3.7 的硬规则）。
        for dy in -r..=r {
            for dx in -r..=r {
                if dx * dx + dy * dy <= r * r {
                    self.put(cx + dx, cy + dy, c);
                }
            }
        }
    }

    /// 一条线，用来画瞄准指示（虚）和绳（实）。纯 Bresenham，整数。
    fn line(&mut self, x0: i32, y0: i32, x1: i32, y1: i32, c: u32, dashed: bool) {
        let (dx, dy) = ((x1 - x0).abs(), -(y1 - y0).abs());
        let (sx, sy) = (if x0 < x1 { 1 } else { -1 }, if y0 < y1 { 1 } else { -1 });
        let (mut x, mut y, mut err) = (x0, y0, dx + dy);
        let mut n = 0;
        loop {
            // 虚线 = 画三个、隔三个。实线（绳）不走这条。
            if !dashed || n % 6 < 3 {
                self.put(x, y, c);
            }
            if x == x1 && y == y1 {
                break;
            }
            let e2 = 2 * err;
            if e2 >= dy {
                err += dy;
                x += sx;
            }
            if e2 <= dx {
                err += dx;
                y += sy;
            }
            n += 1;
        }
    }

    /// 一个矩形的四条边（左闭右开，和 [`Rect`] 一致）。`dashed` 时是虚线。
    fn outline(&mut self, r: Rect, c: u32, dashed: bool) {
        if r.is_empty() {
            return;
        }
        let (x0, y0) = (r.x0 as i32, r.y0 as i32);
        let (x1, y1) = (r.x1 as i32 - 1, r.y1 as i32 - 1);
        self.line(x0, y0, x1, y0, c, dashed);
        self.line(x0, y1, x1, y1, c, dashed);
        self.line(x0, y0, x0, y1, c, dashed);
        self.line(x1, y0, x1, y1, c, dashed);
    }
}

impl Default for Canvas {
    fn default() -> Canvas {
        Canvas::new()
    }
}

/// 密度 → 颜色。**三段，不是两段。**
///
/// 两段（空气/实体）画出来是一张硬边剪影，那样这个窗口就看不见 M1 的
/// 核心机制：密度是 `u8` 而不是 `bool`。`0 < d <= SOLID` 那一段是
/// "有东西但穿得过去" —— 爆炸坑的软边和地表的抗锯齿边都落在那里，
/// 而它们落在那里是**同一个原因**（亚像素覆盖度写进了同一个字节）。
///
/// 阈值取 `sim::terrain::SOLID`，不自己写一个 128：
/// 碰撞判定和画面必须用同一个数，否则"看着能站"和"真的能站"会分叉。
fn density_colour(d: u8) -> u32 {
    if d == 0 {
        C_SKY
    } else if d <= SOLID {
        C_TERRAIN_SOFT
    } else if d < 0xE0 {
        C_TERRAIN_EDGE
    } else {
        C_TERRAIN
    }
}

/// 钢梁余量的 HUD：力度条（16..176 × 16..26）右边，一根一个小方块。
const GIRDER_X: usize = 184;
const GIRDER_Y: usize = 16;
const GIRDER_W: usize = 6;
const GIRDER_H: usize = 10;
const GIRDER_PITCH: usize = 10;

/// 剩几根钢梁就画几个小方块；用完了是一个虚线框；不限量（`unlimited`）是一条长条。
///
/// 数字来自 `RenderView`（`girders_left`，FFI 上就是 `sim_render_view`），这里只负责画。
fn girders_hud(canvas: &mut Canvas, left: u16, unlimited: bool) {
    if unlimited {
        canvas.rect(
            GIRDER_X as i32,
            GIRDER_Y as i32,
            (2 * GIRDER_W) as i32,
            GIRDER_H as i32,
            C_GIRDER,
        );
        return;
    }
    if left == 0 {
        canvas.outline(
            Rect {
                x0: GIRDER_X as u16,
                y0: GIRDER_Y as u16,
                x1: (GIRDER_X + GIRDER_W) as u16,
                y1: (GIRDER_Y + GIRDER_H) as u16,
            },
            C_GIRDER,
            true,
        );
        return;
    }
    for i in 0..(left as usize).min(16) {
        canvas.rect(
            (GIRDER_X + i * GIRDER_PITCH) as i32,
            GIRDER_Y as i32,
            GIRDER_W as i32,
            GIRDER_H as i32,
            C_GIRDER,
        );
    }
}

/// 把一批事件打进日志，并返回要重画的那一个矩形。
///
/// 两件事合在一个函数里是故意的：两种模式的事件处理必须逐字一样，
/// 否则"热座下看着对"就不蕴含"联机下看着对"。
///
/// 矩形**不在事件里**，但也**不由壳来算** —— 壳问 sim（§4.1）。FFI 上
/// `carved_rect` 是 `sim_carved_rect`，Unity 壳将来写的就是它。同 tick
/// 多发就合成一个矩形再画一次，重叠区域不画两遍。
pub fn absorb_events(tick: u32, events: &[Event]) -> Rect {
    let mut dirty = Rect::EMPTY;
    for e in events {
        // sim 发事件，壳决定表现（§3.3）。这里的"表现"是打印一行，
        // 外加 `TerrainCarved` 的那次局部重画。
        println!(
            "t={:<6} kind={} slot={} pos=({:?}, {:?}) param={}",
            tick, e.kind, e.slot, e.pos.x, e.pos.y, e.param
        );
        if e.kind == EventKind::TerrainCarved as u8 {
            dirty = dirty.union(e.carved_rect());
        }
    }
    dirty
}

/// 绳索的钩点 —— 壳从 `RopeAttached` 事件里记下来的那一个数。
///
/// 钩点只在事件里出现一次，`State` / `RenderView` 里都没有它，所以要画绳的壳
/// 得自己记（`EventKind::RopeAttached` 的注释）。画到那只虫子的 `flying`
/// 离开 `FLY_ROPE` 为止 —— 那个数在 `RenderView` 里。一个回合只甩得出一根绳，
/// 所以只记最近的一个；上一根的钩点留着也无妨，`flying` 那道门不放它出来。
#[derive(Clone, Copy, Default)]
pub struct Rope {
    /// 最近一次钩住的：槽位、钩点的 x、钩点的 y。
    last: Option<(usize, i32, i32)>,
}

impl Rope {
    /// 从一批事件里记下最新的钩点。要和 [`absorb_events`] 喂**同一批**事件。
    pub fn absorb(&mut self, events: &[Event]) {
        for e in events {
            if e.kind == EventKind::RopeAttached as u8 {
                let (x, y) = e.pos.to_px();
                self.last = Some((e.slot as usize, x, y));
            }
        }
    }

    /// 此刻该画的那条绳：钩点 → 正被拉着的那只虫子的身体中心。没有虫在被拉
    /// 就是 `None`。
    fn line(&self, view: &RenderView) -> Option<[(i32, i32); 2]> {
        let (slot, x, y) = self.last?;
        let w = view.worms.get(slot)?;
        (w.alive != 0 && w.flying == FLY_ROPE).then(|| {
            // 身体中心在脚底上方半个身位（和 `Worm::centre_px` 同一个算式）。
            [(x, y), (w.x as i32, w.y as i32 - WORM_H / 2)]
        })
    }
}

/// 壳自己记住的、画面要用的三样东西 —— 它们都不在 `RenderView` 里。
///
/// 一个结构体而不是三个参数：`draw_frame` 已经收了状态、视图、开局契约和
/// 席位；而且 `flash` 和席位都是整数，散着传的话写反了顺序编译器不说话。
#[derive(Clone, Copy, Default)]
pub struct Hud {
    /// 本地玩家已经**请求过**的角度和力度（[`Controls::requested`]），不是
    /// `State.turn` 里那两个。只有准星和力度条用它。
    pub aim: Requested,
    /// 开火之后还剩几帧把炮口画成白的（[`Controls::flash`]）。
    pub flash: u32,
    /// 绳索的钩点。
    pub rope: Rope,
}

/// 每个席位开局戴着的装饰物（席位 = 队），窗口里画成形状：[`Worn::of_team`]。
///
/// 名册（`--match`，[`crate::shop::worn_table`]）和录像（`ReplayHeader` 版本 3 的那一块）
/// 给的都是"一席一段"，所以这里就是那张表本身。没拿到（`--connect`、热座、老录像）就是空表 ——
/// 每一队都是空。
#[derive(Clone, Copy, Default)]
pub struct Worn<'a>(pub &'a [Vec<String>]);

impl Worn<'_> {
    /// `team` 这一队开局戴着的。表比队数短（名册没拿到）就是空。
    fn of_team(&self, team: u8) -> &[String] {
        self.0.get(team as usize).map(Vec::as_slice).unwrap_or(&[])
    }
}

// ── 装饰物 ────────────────────────────────────────────────────────
//
// 开发窗口没有美术资源：每个席位开局戴着的装饰物画成 5×5 的形状，一排戴在
// 那队每只虫子的头顶上方（血条和回合标记之上）。**形状看 id 的前缀、颜色看
// id 的字节和**：窗口里没有商品目录，不认识的 id 也画得出来（一个点），两个
// 不同的 id 不会画成一模一样。Unity 壳拿着同一张表去挑贴图 —— 这里只回答
// "表到了哪一队"。

/// 一个装饰物在窗口里的样子：形状 + 颜色（[`worn_glyph`]）。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Glyph {
    pub kind: GlyphKind,
    pub colour: u32,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum GlyphKind {
    /// `hat_*`：帽檐（底下一行）+ 帽身。
    Hat,
    /// `grave_*`：十字。
    Cross,
    /// `skin_*`：一个环。
    Ring,
    /// 别的前缀：一个点。
    Dot,
}

/// 装饰物的颜色。四个互不相同、在地形和队色里都不重样 —— 头顶上那一小块要一眼分开。
const C_WORN: [u32; 4] = [0xFF_D1_66, 0xFF_FF_FF, 0x7A_FF_D6, 0xC8_A8_FF];

/// 形状看前缀（第一个 `_` 之前），颜色看字节和。纯宿主侧的表现，不进哈希。
pub fn worn_glyph(id: &str) -> Glyph {
    let kind = match id.split_once('_') {
        Some(("hat", _)) => GlyphKind::Hat,
        Some(("grave", _)) => GlyphKind::Cross,
        Some(("skin", _)) => GlyphKind::Ring,
        _ => GlyphKind::Dot,
    };
    let sum: u32 = id.bytes().map(u32::from).sum();
    Glyph {
        kind,
        colour: C_WORN[(sum as usize) % C_WORN.len()],
    }
}

/// 一个形状的边长（像素）。
const GLYPH: i32 = 5;
/// 形状那一排离身体顶部的距离：血条在 y0-4、回合标记到 y0-6，这一排在 y0-15 .. y0-11。
const HAT_RISE: i32 = 15;

/// 画一个形状，左上角在 (`x`, `y`)。只用 `rect`（它自己裁边）—— 虫子贴着画面上沿时
/// 这一排会探出去，探出去的部分不画就是了。
fn glyph(canvas: &mut Canvas, g: Glyph, x: i32, y: i32) {
    let c = g.colour;
    match g.kind {
        GlyphKind::Hat => {
            canvas.rect(x, y + GLYPH - 1, GLYPH, 1, c);
            canvas.rect(x + 1, y + 1, GLYPH - 2, GLYPH - 2, c);
        }
        GlyphKind::Cross => {
            canvas.rect(x + GLYPH / 2, y, 1, GLYPH, c);
            canvas.rect(x, y + GLYPH / 2, GLYPH, 1, c);
        }
        GlyphKind::Ring => {
            canvas.rect(x, y, GLYPH, 1, c);
            canvas.rect(x, y + GLYPH - 1, GLYPH, 1, c);
            canvas.rect(x, y + 1, 1, GLYPH - 2, c);
            canvas.rect(x + GLYPH - 1, y + 1, 1, GLYPH - 2, c);
        }
        GlyphKind::Dot => canvas.rect(x + GLYPH / 2, y + GLYPH / 2, 1, 1, c),
    }
}

/// 把一队戴着的画在那只虫子头顶上方：一件 5 像素、件间空 1 像素，整排以身体中线居中。
/// 最多 8 件（容器版本 3 的上限），所以最宽 47 像素。
fn worn_hats(canvas: &mut Canvas, x0: i32, bw: i32, y0: i32, ids: &[String]) {
    if ids.is_empty() {
        return;
    }
    let span = ids.len() as i32 * (GLYPH + 1) - 1;
    let start = x0 + bw / 2 - span / 2;
    for (i, id) in ids.iter().enumerate() {
        glyph(
            canvas,
            worn_glyph(id),
            start + i as i32 * (GLYPH + 1),
            y0 - HAT_RISE,
        );
    }
}

/// 画一帧。
///
/// `slot` 是**本地玩家的席位**：热座下是"轮到的那一队"，联机下是服务端
/// 在 `Welcome` 里给的那个数。它只用来决定画不画准星 —— 别人的回合不该
/// 在我的屏幕上出现一条我的瞄准线。
///
/// `spec` 是**这一局的**开局契约（联机下来自 `Welcome`）。血条的分母和
/// 风条的量程都从它取，不写死 100 / 不取本机的 `golden::spec()`。
///
/// `hud.aim` 是**本地玩家已经请求过的**角度和力度，不是 `State.turn` 里
/// 那两个。只有准星和力度条用它；别的一切仍然来自 `RenderView`。
/// 为什么这样解决、而不是上一套曾经写在路线图里的客户端预测：见
/// `controls.rs` 的头注释和 OVERVIEW §12。
///
/// 热座下 `hud.aim` 恒等于 `State.turn`（`grace = 0`），所以它在热座下是
/// 一次恒等变换 —— 两种模式走同一行代码。
pub fn draw_frame(
    canvas: &mut Canvas,
    state: &State,
    view: &RenderView,
    spec: &SimSpec,
    slot: u8,
    hud: Hud,
    worn: Worn<'_>,
) {
    let Hud { aim, flash, rope } = hud;
    // 地形不在这里画 —— 它已经在 `bg` 里了，`clear` 只是一次 memcpy。
    canvas.clear();

    // 虫子。全部数据来自 `RenderView`，和 Unity 壳拿到的是同一份 ——
    // 不读 `State.worms`（那条路 Unity 走不了）。
    let full_hp = (spec.worm_hp as i32).max(1);
    let cur = view.turn.worm as usize;
    for (i, w) in view.worms.iter().enumerate() {
        if w.alive == 0 {
            continue;
        }
        // 身体盒子**问 sim**（`worm::body_box`）：画出来的框和
        // "能不能站在这儿"、"这一发算不算打中"用的是同一个盒子。
        // 自己写 `x-3 .. x+3` 的话，差一像素的症状是"看着打中了没掉血"。
        let (x0, x1, y0, y1) = body_box(w.x as i32, w.y as i32);
        let (bw, bh) = (x1 - x0 + 1, y1 - y0 + 1);
        canvas.rect(x0, y0, bw, bh, C_TEAM[w.team as usize % C_TEAM.len()]);
        // 朝向：在面朝的那一侧点一个像素。没有美术资源，但"它朝哪边"
        // 是走路和瞄准都要看的东西。
        let eye = if w.facing >= 0 { x1 } else { x0 };
        canvas.put(eye, y0 + 2, C_FLASH);
        // 血条。满血的分母来自开局契约，不是一个写死的 100。
        let n = (bw * w.hp as i32 / full_hp).clamp(0, bw);
        canvas.rect(x0, y0 - 4, bw, 2, C_BAR_BG);
        canvas.rect(x0, y0 - 4, n, 2, C_BAR_FG);
        // 当前回合那只：头上一个标记。
        if i == cur {
            canvas.rect(x0 + bw / 2, y0 - 9, 1, 3, C_CURSOR);
        }
        // 这队开局戴着的：血条和回合标记之上，一排形状（[`worn_hats`]）。
        worn_hats(canvas, x0, bw, y0, worn.of_team(w.team));
    }

    // 绳。画在虫子上面：它连着的是身体中心，被身体盖住一截的话看起来像
    // 断了。只有数据，没有逻辑 —— 钩点是事件里记的，"还在不在拉"是
    // `RenderView` 里的 `flying`。
    if let Some([(ax, ay), (bx, by)]) = rope.line(view) {
        canvas.line(ax, ay, bx, by, C_ROPE, false);
    }

    // 瞄准虚线 + 炮口。只在**能操作的时候**画：炮弹在飞的时候画一条
    // 准星线，看起来像"还能再打一发"。
    if state.turn.accepts_from(slot) {
        // 炮口位置和方向都**问 sim**（`Worm::muzzle` / `trig::dir`，
        // FFI 上是 `sim_muzzle`）—— 画出来的线和弹丸的出生点、初速度
        // 方向用的是同一份算法，所以线指哪炮弹就往哪飞。
        //
        // **角度的数值**来自 `aim`，不来自 `state.turn.aim`：那是玩家
        // 唯一还看得见的那 100 ms（`controls.rs` 的头注释）。换掉的只有
        // 这一个数，`muzzle` / `dir` 仍然是唯一的那份实现（§4.1）。
        let a = sim::trig::Angle::from_steps(aim.angle as i32);
        if let Some(w) = state.worms.get(cur).filter(|w| w.alive != 0) {
            let (mx, my) = w.muzzle(a).to_px();
            let d = sim::trig::dir(a);
            let len = 48 + (aim.power as i32 >> 9);
            let ax = mx + d.x.mul_int(len).floor_int();
            let ay = my + d.y.mul_int(len).floor_int();
            canvas.line(mx, my, ax, ay, C_AIM, true);
            canvas.disc(mx, my, 3, if flash > 0 { C_FLASH } else { C_MUZZLE });
            // 钢梁余量：选着钢梁时在力度条右边画这一队还剩几根。两个数都来自 `RenderView`
            // （`girder_limit` / `girders_left`，FFI 上就是 `sim_render_view`），不拿上限减
            // 用掉的 —— 那个减法 sim 已经做过了。只在轮到本地席位时画（和准星同一个门）：
            // 对手选钢梁的那一回合，我的屏幕上显示的不该是"我的余量"配"他的选择"。
            if state.weapons.get(state.turn.weapon as u16).girder() {
                girders_hud(
                    canvas,
                    view.girders_left[slot as usize % MAX_TEAMS],
                    view.girder_limit == 0,
                );
            }
            // 钢梁预览：选着钢梁时把**将要铺下的那块**画成一个框。落点和"铺不铺得下去"
            // 都问 sim（`step::girder_target`，FFI 上是 `sim_girder_rect`）—— 和 `fire_girder`
            // 是同一个判断，于是画出来的那块就是铺下去的那块。铺不下去（这一队的根数用完、
            // 出界、碰到水、压着虫子）是虚线框：按开火也不会铺，回合不消耗。
            let weapon = state.weapons.get(state.turn.weapon as u16);
            if weapon.girder() {
                let placeable = sim::step::girder_target(state, cur, weapon, aim.angle, aim.power);
                if let Some(r) =
                    placeable.or_else(|| weapon.girder_rect(w.centre_fx(), aim.angle, aim.power))
                {
                    canvas.outline(r, C_GIRDER, placeable.is_none());
                }
            }
        }
    }

    for p in view.projectiles.iter() {
        if p.alive == 0 {
            continue;
        }
        let (x, y) = p.pos.to_px();
        canvas.disc(x, y, 2, C_PROJ);
    }

    // 力度条。没有字体，所以 HUD 全靠几何 + 标题栏。
    // 和准星同一个数（`aim.power`），不是 `view.turn.power` —— 两个
    // 一起动才看得出"我按了 X"。轮不到本地席位时缓冲是空的，于是它
    // 恒等于 `State`，画的仍然是对手的力度。
    canvas.rect(16, 16, 160, 10, C_BAR_BG);
    canvas.rect(16, 16, 160 * aim.power as i32 / 65_535, 10, C_BAR_FG);
    // 风：从中点往左或往右长出来的一条。分母是开局契约里的上限，
    // 于是条的长度是"占上限的几成"，而不是一个像素数 ——
    // 调了 `wind_max` 之后这条不会跑出 HUD 外面。
    //
    // 这里直接拿 `to_bits()` 做整数除法：`Fx` 没有 `Fx / Fx`，而
    // 这是**宿主侧的一个 HUD 长度**，不进哈希、不影响模拟 —— 它只要
    // 看着对。真要在 sim 里做除法的那天得先给 `Fx` 加一个确定的除法。
    let wind_max = spec.wind_max.to_bits().max(1);
    let wind_px = state.wind.to_bits() * 80 / wind_max;
    canvas.rect(16, 32, 160, 4, C_BAR_BG);
    let (wx, ww) = if wind_px >= 0 {
        (96, wind_px)
    } else {
        (96 + wind_px, -wind_px)
    };
    canvas.rect(wx, 32, ww.clamp(0, 80), 4, C_PROJ);
}

#[cfg(test)]
mod tests {
    use super::*;
    use sim::fx::{Fx, Vec2};
    use sim::worm::FLY_JUMP;

    /// 绳只在"钩过、而且那只虫子正被拉着"的时候才有线，另一头是身体中心。
    #[test]
    fn the_rope_is_drawn_only_while_the_worm_is_being_pulled() {
        let mut rope = Rope::default();
        let mut view = RenderView::default();
        assert!(rope.line(&view).is_none(), "没钩过东西却有绳");

        rope.absorb(&[Event::new(
            EventKind::RopeAttached,
            0,
            Vec2::new(Fx::from_int(199), Fx::from_int(395)),
            50,
        )]);
        assert!(
            rope.line(&view).is_none(),
            "钩点记下了，但槽 0 没有虫在被拉"
        );

        let mut w = view.worms[0];
        w.alive = 1;
        w.flying = FLY_ROPE;
        w.x = 150;
        w.y = 399;
        view.worms[0] = w;
        assert_eq!(rope.line(&view), Some([(199, 395), (150, 395)]));

        // 拉完了（`flying` 回到 0）、或者它跳起来了而不是被拉着：都不画。
        view.worms[0].flying = 0;
        assert!(rope.line(&view).is_none(), "拉完了绳还画着");
        view.worms[0].flying = FLY_JUMP;
        assert!(rope.line(&view).is_none(), "跳跃被画成了一根绳");
        view.worms[0].flying = FLY_ROPE;
        view.worms[0].alive = 0;
        assert!(rope.line(&view).is_none(), "死虫子身上还挂着绳");
    }

    /// 戴着的装饰物画在**那一队**虫子的头顶上方：`hat_party` 是帽檐 + 帽身（角上是空的），
    /// `grave_cross` 是十字（角上也是空的），两件以身体中线居中并排；没戴的队、没拿到名册
    /// （`Worn::default()`）时同一块还是天。两个 id 的颜色不一样 —— 窗口里要分得开"戴着两件"和
    /// "戴着同一件两次"。
    #[test]
    fn what_a_seat_wore_is_drawn_above_its_worms() {
        let mut state = bytemuck::zeroed_box::<State>();
        sim::replay::open_with_content(
            &mut state,
            &sim::golden::spec(),
            sim::golden::M0_MAP_SEED,
            &sim::content::Content::default_content(),
        )
        .expect("golden content");
        let mut view = RenderView::default();
        for (i, (x, team)) in [(200usize, 1u8), (400, 0)].into_iter().enumerate() {
            let mut w = view.worms[i];
            w.alive = 1;
            w.x = x as i16;
            w.y = 300;
            w.team = team;
            view.worms[i] = w;
        }
        let spec = sim::golden::spec();
        let worn = [
            Vec::new(),
            vec!["hat_party".to_string(), "grave_cross".to_string()],
        ];
        let hat = worn_glyph("hat_party").colour;
        let cross = worn_glyph("grave_cross").colour;
        assert_ne!(hat, cross, "两件不同的装饰物画成了同一个颜色");

        let mut c = Canvas::new();
        draw_frame(&mut c, &state, &view, &spec, 3, Hud::default(), Worn(&worn));
        // 席 1 的虫子在 (200, 300)：身体 x 197..=203、顶 y0 = 293。两件 5 宽、隔 1，共 11 宽，
        // 以身体中线（200）居中：帽从 195 起，十字从 201 起；那一排在 y0 - 15 = 278。
        let px = |c: &Canvas, x: usize, y: usize| c.buf[y * W + x];
        assert_eq!(px(&c, 197, 282), hat, "帽檐（底行）没画出来");
        assert_eq!(px(&c, 196, 279), hat, "帽身没画出来");
        assert_eq!(
            px(&c, 195, 278),
            C_SKY,
            "帽子画成了一个实心方块（左上角该是空的）"
        );
        assert_eq!(px(&c, 201, 280), cross, "十字的横臂没画出来");
        assert_eq!(px(&c, 203, 278), cross, "十字的竖臂没画出来");
        assert_eq!(
            px(&c, 201, 278),
            C_SKY,
            "十字画成了一个实心方块（左上角该是空的）"
        );
        // 帽子和十字之间那一列是空的（两件，不是一坨）。
        assert_eq!(px(&c, 200, 280), C_SKY, "两件装饰物粘在了一起");
        // 席 0 没戴：同一块全是天。
        for y in 278..283 {
            for x in 394..406 {
                assert_eq!(px(&c, x, y), C_SKY, "没戴的席 0 在 ({x}, {y}) 画了东西");
            }
        }
        // 没拿到名册：席 1 的那一块也是天 —— 画的东西来自表，不是写死的。
        let mut c = Canvas::new();
        draw_frame(
            &mut c,
            &state,
            &view,
            &spec,
            3,
            Hud::default(),
            Worn::default(),
        );
        for y in 278..283 {
            for x in 194..207 {
                assert_eq!(px(&c, x, y), C_SKY, "空表却在 ({x}, {y}) 画了东西");
            }
        }
    }

    /// 绳是实线：两个端点之间每一个像素都画到了（虚线会隔三个丢三个）。
    #[test]
    fn a_solid_line_leaves_no_gaps() {
        let mut c = Canvas::new();
        c.line(10, 20, 40, 20, 0x1234_5678, false);
        for x in 10..=40 {
            assert_eq!(c.buf[20 * W + x], 0x1234_5678, "x={x} 缺了一格");
        }
        // 同一条线按虚线画，中间一定有空格。
        let mut d = Canvas::new();
        d.line(10, 20, 40, 20, 0x1234_5678, true);
        assert!(
            (10..=40).any(|x| d.buf[20 * W + x] != 0x1234_5678),
            "虚线画成了实线"
        );
    }

    /// 钢梁余量：剩几根就画几个小方块，第一个固定在力度条右边；用完了是一个虚线框；
    /// 不限量是一条长条（不是一排方块 —— "数不清"和"数出来是 N"要分得开）。
    #[test]
    fn girder_pips_show_how_many_are_left() {
        let pip =
            |c: &Canvas, i: usize| c.buf[(GIRDER_Y + 5) * W + GIRDER_X + i * GIRDER_PITCH + 3];
        let mut c = Canvas::new();
        girders_hud(&mut c, 2, false);
        assert_eq!(pip(&c, 0), C_GIRDER, "第 1 根该画出来");
        assert_eq!(pip(&c, 1), C_GIRDER, "第 2 根该画出来");
        assert_eq!(pip(&c, 2), C_SKY, "只剩 2 根却画了第 3 个");

        let mut c = Canvas::new();
        girders_hud(&mut c, 0, false);
        assert_eq!(pip(&c, 0), C_SKY, "用完了还画了一个实心的方块");
        // 虚线框：顶边一行里既有画上的格子也有空格（画三个、隔三个）；画成实线就没有空格了。
        let top = &c.buf[GIRDER_Y * W + GIRDER_X..GIRDER_Y * W + GIRDER_X + GIRDER_W];
        assert!(
            top.contains(&C_GIRDER) && top.contains(&C_SKY),
            "用完了该是一个虚线框（顶边既有实格也有空格），顶边是 {top:#010x?}"
        );

        let mut c = Canvas::new();
        girders_hud(&mut c, u16::MAX, true);
        assert_eq!(pip(&c, 0), C_GIRDER);
        assert_eq!(
            c.buf[(GIRDER_Y + 5) * W + GIRDER_X + GIRDER_W + 2],
            C_GIRDER,
            "不限量该是一条长条"
        );
        assert_eq!(pip(&c, 1), C_SKY, "不限量画成了一排方块");
    }
}
