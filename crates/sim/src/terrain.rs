//! 地形 —— 密度场是唯一真相（OVERVIEW §4.1）。
//!
//! ## `u8` 的语义是「占用度」，不是「有符号距离」
//!
//! 这不是风格选择。占用度的更新是**纯局部**的：只有爆炸圈内的格子变。
//! SDF 会让远处的距离值也变，把一个局部操作变成全图操作 —— 脏矩形失效，
//! 「爆炸成本与地图大小无关」这条性质直接消失。
//!
//! `> SOLID` 是实体，`<= SOLID` 是空气。边界值用于抗锯齿、软边和法线。
//!
//! ## 其他一切都是派生数据
//!
//! | 派生物 | 在哪 | 要确定性？ |
//! |---|---|---|
//! | 碰撞查询（[`Terrain::is_solid`]） | 这里 | ✅ |
//! | 表面法线（[`Terrain::normal_at`]） | 这里 | ✅ |
//! | 连通分量（悬空块） | 不做，§4.7 的范围决定 | — |
//! | 渲染轮廓 | 客户端 shader | ❌ 可以用浮点 |
//!
//! ## 这里为什么有一个地图生成器
//!
//! 真实地图是**手绘 PNG，在 `sim_init` 之前烘成密度场**（§4.8）——
//! 地形生成整个在确定性边界之外，`ReplayHeader` 的 `content_hash` 已经覆盖它。
//!
//! [`Terrain::fill_test_map`] 不是那条管线，它是**golden 场景和 `sim-dev`
//! 共用的那一张图**。理由和 `golden::PREFILLS` 住在 `sim` 里是同一条：
//! 12 格矩阵的每一格都要铺同一张图，各宿主自己生成一遍就会有宿主生成得不一样，
//! 而那种 bug 看起来像「确定性坏了」。一个定义，所有目标共用。

use crate::fx::{Fx, Vec2};
use crate::isqrt::isqrt_u32;
use crate::rng::Rng;
use crate::state::{WORLD_H, WORLD_W};
use crate::trig::{self, Angle, ANGLE_STEPS};
use crate::undo::Undo;
use bytemuck::{Pod, Zeroable};

/// 密度场的分辨率。
///
/// 和世界尺寸 **1:1**，一格一像素 —— 两者脱钩（超采样）会多出一个坐标系，
/// 而现在没有任何东西需要它。§4.9 的 M1 复审结论是**分辨率不动，留到 M6**：
/// 改 [`WORLD_W`] / [`WORLD_H`] 即可，所有函数都已参数化，下面那三条
/// 编译期断言会挡住越界的取值。
pub const TW: usize = WORLD_W as usize;
pub const TH: usize = WORLD_H as usize;

/// 实体阈值。`> SOLID` 实体，`<= SOLID` 空气。
pub const SOLID: u8 = 128;

/// `visited` 位图按 `u64` 分字（`crate::scratch`），所以格子数必须是 64 的倍数。
const _: () = assert!((TW * TH).is_multiple_of(64));

/// [`Rect`] 的字段是 `u16`，所以地图尺寸有上限。
/// 哪天把地图调到 65536 以上，这两行会先于一切悄悄的截断报错。
const _: () = assert!(TW <= u16::MAX as usize);
const _: () = assert!(TH <= u16::MAX as usize);

// ── 脏矩形 ──────────────────────────────────────────────────────

/// 一个**左闭右开**的矩形：`x ∈ [x0, x1)`，`y ∈ [y0, y1)`。
///
/// 左闭右开而不是两端闭（§4.2 原稿写的是 `x0..=x1`）：空矩形因此有一个
/// 自然的表示（`x1 == x0`），不需要一个哨兵值。一次爆炸可能完全落在界外，
/// 而「什么都不用上传」必须是可表达的，否则宿主会上传一个 1×1 的假矩形。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, PartialEq, Eq, Pod, Zeroable)]
pub struct Rect {
    pub x0: u16,
    pub y0: u16,
    pub x1: u16,
    pub y1: u16,
}

const _: () = assert!(core::mem::size_of::<Rect>() == 8);

#[inline]
const fn clamp_i32(v: i32, lo: i32, hi: i32) -> i32 {
    if v < lo {
        lo
    } else if v > hi {
        hi
    } else {
        v
    }
}

impl Rect {
    pub const EMPTY: Rect = Rect {
        x0: 0,
        y0: 0,
        x1: 0,
        y1: 0,
    };

    /// 整个场。宿主开局铺整张图时用它 —— **全程唯一一次全图矩形**，
    /// 之后都是 [`Rect::from_circle`] 给的爆炸矩形（§4.6）。
    pub const WHOLE: Rect = Rect {
        x0: 0,
        y0: 0,
        x1: TW as u16,
        y1: TH as u16,
    };

    #[inline]
    pub const fn is_empty(self) -> bool {
        self.x1 <= self.x0 || self.y1 <= self.y0
    }

    #[inline]
    pub const fn w(self) -> u32 {
        if self.x1 > self.x0 {
            (self.x1 - self.x0) as u32
        } else {
            0
        }
    }

    #[inline]
    pub const fn h(self) -> u32 {
        if self.y1 > self.y0 {
            (self.y1 - self.y0) as u32
        } else {
            0
        }
    }

    /// 格子数 = 这个矩形上传时的字节数。
    #[inline]
    pub const fn len(self) -> usize {
        (self.w() * self.h()) as usize
    }

    /// 以 `(cx, cy)` 为心、半径 `r` 的圆的外接矩形，**已裁到场内**。
    ///
    /// 这是整个工程里圆→矩形的**唯一**定义。[`Terrain::carve_circle`] 用它
    /// 算循环边界，宿主用它算要上传哪一块 —— 于是两边不可能对不上。
    /// 这也是 `TerrainCarved` 事件**不携带矩形**的原因：它带了圆心和半径，
    /// 矩形是派生数据，而派生数据只该有一份实现（§4.1）。
    #[inline]
    pub const fn from_circle(cx: i32, cy: i32, r: i32) -> Rect {
        if r < 0 {
            return Rect::EMPTY;
        }
        let x0 = clamp_i32(cx - r, 0, TW as i32);
        let x1 = clamp_i32(cx + r + 1, 0, TW as i32);
        let y0 = clamp_i32(cy - r, 0, TH as i32);
        let y1 = clamp_i32(cy + r + 1, 0, TH as i32);
        Rect {
            x0: x0 as u16,
            y0: y0 as u16,
            x1: x1 as u16,
            y1: y1 as u16,
        }
    }

    /// 包住两者的最小矩形。空矩形是单位元。
    #[inline]
    pub const fn union(self, o: Rect) -> Rect {
        if self.is_empty() {
            return o;
        }
        if o.is_empty() {
            return self;
        }
        Rect {
            x0: if self.x0 < o.x0 { self.x0 } else { o.x0 },
            y0: if self.y0 < o.y0 { self.y0 } else { o.y0 },
            x1: if self.x1 > o.x1 { self.x1 } else { o.x1 },
            y1: if self.y1 > o.y1 { self.y1 } else { o.y1 },
        }
    }

    #[inline]
    pub const fn contains(self, x: i32, y: i32) -> bool {
        x >= self.x0 as i32 && x < self.x1 as i32 && y >= self.y0 as i32 && y < self.y1 as i32
    }

    /// 两者的公共部分；不相交时是空矩形（某一边的 `lo > hi`，[`Rect::is_empty`] 认得）。
    #[inline]
    pub const fn intersect(self, o: Rect) -> Rect {
        Rect {
            x0: if self.x0 > o.x0 { self.x0 } else { o.x0 },
            y0: if self.y0 > o.y0 { self.y0 } else { o.y0 },
            x1: if self.x1 < o.x1 { self.x1 } else { o.x1 },
            y1: if self.y1 < o.y1 { self.y1 } else { o.y1 },
        }
    }
}

// ── 密度场 ──────────────────────────────────────────────────────

/// 密度场。`State` 里就是这一个字段（§4.1），512 KB。
///
/// 是个 newtype 而不是裸数组：所有采样和修改都挂在它上面，于是
/// 「谁能改地形」这个问题的答案是「这个文件里的这几个方法」，
/// 而不是「任何拿到 `&mut State` 的代码」。
#[repr(C)]
#[derive(Copy, Clone, Pod, Zeroable)]
pub struct Terrain {
    pub cells: [u8; TW * TH],
}

const _: () = assert!(core::mem::size_of::<Terrain>() == 524_288);
/// 对齐 1 —— 这是 `State` 把它放在最后不产生隐式填充的原因。
const _: () = assert!(core::mem::align_of::<Terrain>() == 1);

impl core::fmt::Debug for Terrain {
    /// 手写而不是 derive：derive 会打印 512 KB。
    fn fmt(&self, f: &mut core::fmt::Formatter<'_>) -> core::fmt::Result {
        f.debug_struct("Terrain")
            .field("w", &TW)
            .field("h", &TH)
            .finish_non_exhaustive()
    }
}

/// 地图种类：地图种子的最高字节（见 [`Terrain::fill_map`]）。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum MapKind {
    Classic,
    Islands,
}

impl MapKind {
    pub const fn of(seed: u64) -> MapKind {
        match seed >> 56 {
            1 => MapKind::Islands,
            _ => MapKind::Classic,
        }
    }

    /// 这个种类、这个低位种子的完整地图种子。
    pub const fn seed(self, low: u64) -> u64 {
        let k = match self {
            MapKind::Classic => 0,
            MapKind::Islands => 1,
        };
        (k << 56) | (low & 0x00FF_FFFF_FFFF_FFFF)
    }
}

/// 岛屿地图的水面（像素 y）—— `Rules::m6_default` 的 `water_y` 从这里来。地表在 276..428 之间起伏，所以水面在所有岛的
/// 地表之下 —— 站在岛上的虫子不会湿脚。
pub const ISLAND_WATER_Y: i32 = TH as i32 - 40;

impl Terrain {
    #[inline]
    const fn idx(x: i32, y: i32) -> usize {
        y as usize * TW + x as usize
    }

    #[inline]
    const fn in_bounds(x: i32, y: i32) -> bool {
        x >= 0 && y >= 0 && x < TW as i32 && y < TH as i32
    }

    /// 全部清成空气。
    ///
    /// `State::init` 调它。**不留宿主给的字节** —— `State` 的内存来自宿主，
    /// 里面可以是上一局的残留，而残留的地形会让第一帧就不同步。
    pub fn clear(&mut self) {
        for c in self.cells.iter_mut() {
            *c = 0;
        }
    }

    /// 采样。**界外是空气**，不是墙。
    ///
    /// 界外当墙会让「飞出画面上方再掉回来」变成撞墙（经典行为要求前者），
    /// 而真正的出界处理在 `step` 里是一个显式事件，不是一次碰撞。
    #[inline]
    pub fn at(&self, x: i32, y: i32) -> u8 {
        if Self::in_bounds(x, y) {
            self.cells[Self::idx(x, y)]
        } else {
            0
        }
    }

    /// 采样，界外按最近边缘夹取。**只给法线用**（§4.5）。
    ///
    /// 和 [`Self::at`] 的界外语义刻意不同：梯度需要一个连续的场，
    /// 界外突然变成空气会让贴边的法线凭空指向场外。
    #[inline]
    pub fn at_clamped(&self, x: i32, y: i32) -> u8 {
        let x = clamp_i32(x, 0, TW as i32 - 1);
        let y = clamp_i32(y, 0, TH as i32 - 1);
        self.cells[Self::idx(x, y)]
    }

    /// 碰撞查询。签名接受**像素坐标**而不是 `Vec2`：采样是整数操作，
    /// 取整发生的位置因此固定在调用方，不藏在这里。
    #[inline]
    pub fn is_solid(&self, x: i32, y: i32) -> bool {
        self.at(x, y) > SOLID
    }

    /// 从顶往下第一个实体格的 y。整列都是空气返回 `None`。
    ///
    /// M2 的虫子放置要用它（§4.4 的「向下探找地面」是同一个操作），
    /// `sim-dev` 现在用它摆炮口 —— 于是炮口的高度来自地形，
    /// 不是来自一个会和地形对不上的常量。
    pub fn surface_y(&self, x: i32) -> Option<i32> {
        if x < 0 || x >= TW as i32 {
            return None;
        }
        let mut y = 0;
        while y < TH as i32 {
            if self.cells[Self::idx(x, y)] > SOLID {
                return Some(y);
            }
            y += 1;
        }
        None
    }

    /// 爆炸挖洞（§4.2）。两段式：`r_core` 内全挖，`r_core..r` 线性衰减
    /// —— 衰减那一圈就是渲染拿到的那条抗锯齿边。
    ///
    /// 返回脏矩形。全整数运算，所有平台逐位一致。
    ///
    /// 三条看起来像细节、实际是约束的东西：
    ///
    /// | 写法 | 为什么不能换 |
    /// |---|---|
    /// | [`isqrt_u32`] 而不是 `f32::sqrt` | 整数 sqrt 的结果是**唯一定义**的；浮点 sqrt 跨 libm 有末位差 |
    /// | `saturating_sub` 而不是乘性衰减 | **饱和减可交换** → 同一 tick 多次爆炸重叠时处理顺序不影响结果 |
    /// | 平方在 `i32` 像素空间算 | `Fx` 里算不了：1024² 远超 ±32768（§3.7） |
    ///
    /// 最后一条有编译期保险（`Fx` 不提供 `sqr`），前两条有
    /// `tests/terrain.rs::carving_is_order_independent` 作配对验证。
    ///
    /// ## `undo` 那个参数
    ///
    /// 局中的地形写入者只有两个：这里是挖，[`Self::fill_rect`] 是铺（`clear` 只在
    /// `State::init` 里，`fill_test_map` 只在开局），所以投机模拟的撤销日志只需要钩在
    /// 这两处（`crate::undo`）。
    ///
    /// 记录发生在早返回**之后**、逐格循环**之前**，一次调用覆盖整个脏矩形：
    /// 于是关掉投机时那个内循环里压根没有新代码。
    ///
    /// 参数是加在**签名**上而不是另开一个 `carve_circle_logged`，这样
    /// 编译器会在每一个挖地形的地方强迫作者写下「我的日志是哪个」。
    /// 说句老实话：它拦不住将来有人**新写**一个不带 `undo` 的地形改写
    /// 函数 —— 真正守这件事的是
    /// `tests/speculation.rs::dirty_tiles_cover_the_real_diff`，
    /// 它比对的是真实的字节 diff，不是一份写入点清单。
    pub fn carve_circle(
        &mut self,
        cx: i32,
        cy: i32,
        r: i32,
        r_core: i32,
        power: u8,
        undo: &mut Undo<'_>,
    ) -> Rect {
        let rect = Rect::from_circle(cx, cy, r);
        if rect.is_empty() || power == 0 {
            return Rect::EMPTY;
        }
        undo.save_rect(&self.cells, rect);
        // 核心半径大于外半径是个参数错误，不是一个要在这里报的错：
        // 夹一下，语义退化成「全挖」。武器参数是热重载的 JSON（§11），
        // 策划填错不该掉房间 —— 和 `Fx` 的除零不 trap 是同一条理由。
        let r_core = clamp_i32(r_core, 0, r);
        let r2 = r * r;
        let r_core2 = r_core * r_core;
        let ring = r - r_core;

        // 行优先。当前写法下结果与顺序无关（饱和减可交换），所以这条是
        // 免费的保险 —— 将来有人引入顺序敏感的衰减函数时，它已经在这儿了。
        for y in rect.y0 as i32..rect.y1 as i32 {
            let dy = y - cy;
            let dy2 = dy * dy;
            let row = y as usize * TW;
            for x in rect.x0 as i32..rect.x1 as i32 {
                let dx = x - cx;
                let d2 = dx * dx + dy2;
                if d2 > r2 {
                    continue;
                }
                let remove = if d2 <= r_core2 || ring == 0 {
                    power
                } else {
                    // 外环：按真实距离线性衰减。
                    let d = isqrt_u32(d2 as u32) as i32;
                    ((power as i32) * (r - d) / ring) as u8
                };
                let c = &mut self.cells[row + x as usize];
                *c = c.saturating_sub(remove);
            }
        }
        rect
    }

    /// 钢梁铺地（`W_GIRDER`）：把 `rect` 里每一格写成 `density`（现在只有 255）。
    ///
    /// 返回真正写了的那一块（已裁到场内；裁完是空的话一个字节都不写）。它是局中
    /// 第二个地形写入者，和 [`Self::carve_circle`] 一样在逐格循环**之前**记撤销日志 ——
    /// 参数在签名上的理由见那边。
    pub fn fill_rect(&mut self, rect: Rect, density: u8, undo: &mut Undo<'_>) -> Rect {
        let rect = rect.intersect(Rect::WHOLE);
        if rect.is_empty() {
            return Rect::EMPTY;
        }
        undo.save_rect(&self.cells, rect);
        for y in rect.y0 as usize..rect.y1 as usize {
            let row = y * TW;
            for x in rect.x0 as usize..rect.x1 as usize {
                self.cells[row + x] = density;
            }
        }
        rect
    }

    /// 密度场梯度 → 表面法线（Q16.16 单位向量）。3×3 Sobel，比中心差分抗噪。
    ///
    /// 退化情形（周围密度均匀，梯度为零）**必须有一个写下来的定义**，
    /// 这里是「朝上」。否则将来一定有人把它改成依赖历史状态的实现，
    /// 确定性就破了。
    ///
    /// 8 位在这里胜过 1 位：1 位场的梯度只有约 9 种取值，手雷弹跳会很「硬」。
    pub fn normal_at(&self, x: i32, y: i32) -> Vec2 {
        let s = |dx: i32, dy: i32| -> i32 { self.at_clamped(x + dx, y + dy) as i32 };
        let gx = (s(-1, -1) + 2 * s(-1, 0) + s(-1, 1)) - (s(1, -1) + 2 * s(1, 0) + s(1, 1));
        let gy = (s(-1, -1) + 2 * s(0, -1) + s(1, -1)) - (s(-1, 1) + 2 * s(0, 1) + s(1, 1));

        // |g| ≤ 4×255 = 1020，所以 g² 之和 ≤ 2.08M —— u32 够，不用 u64。
        let len = isqrt_u32((gx * gx + gy * gy) as u32) as i32;
        if len == 0 {
            return Vec2::new(Fx::ZERO, -Fx::ONE); // 屏幕坐标 y 向下，所以这是「上」
        }
        // `from_int(g).div_int(len)` = `(g << 16) floor_div len`，
        // 和 `Fx` 全局的向 -∞ 取整约定一致（§3.7）。
        Vec2::new(Fx::from_int(gx).div_int(len), Fx::from_int(gy).div_int(len))
    }

    /// 把一个矩形行优先紧排地拷进 `dst`，返回写入的字节数。
    ///
    /// `dst` 装不下就返回 0 且**一个字节都不写** —— 宁可不画，不要画错一半。
    ///
    /// 这是 `sim_terrain_blit` 的本体（§3.1、§4.6）。`sim-dev` 走的是同一个
    /// 函数而不是直接读 `State.terrain`，这样壳的那条红线（§9.4：不许直接
    /// 读 `State` 字节）在三个宿主里是同一条，不是「Unity 那边要守的规矩」。
    pub fn blit(&self, r: Rect, dst: &mut [u8]) -> usize {
        let n = r.len();
        if n == 0 || dst.len() < n {
            return 0;
        }
        let w = r.w() as usize;
        for (row, y) in (r.y0 as usize..r.y1 as usize).enumerate() {
            let src = y * TW + r.x0 as usize;
            dst[row * w..row * w + w].copy_from_slice(&self.cells[src..src + w]);
        }
        n
    }

    /// 按种子铺一张图，返回这张图有没有水。水面**在哪**是规则表的事
    /// （`Rules::water_y`），不是地图的事。**种子的最高字节是地图种类**
    /// （[`MapKind`]）：
    ///
    /// | 最高字节 | 地图 |
    /// |---|---|
    /// | `0x00` | [`Terrain::fill_test_map`]：起伏的地表、实心到底，没有水（golden 那张） |
    /// | `0x01` | [`Terrain::fill_island_map`]：同一条地表被海峡切成几座岛，底下是水 |
    ///
    /// 不认识的种类当成 `0x00` —— 一个坏字节换来一张能打的图，不是一次崩溃。
    pub fn fill_map(&mut self, seed: u64) -> bool {
        match MapKind::of(seed) {
            MapKind::Islands => {
                self.fill_island_map(seed);
                true
            }
            MapKind::Classic => {
                self.fill_test_map(seed);
                false
            }
        }
    }

    /// 岛屿地图：先铺经典那条地表，再用一条低频的波把几段整列挖空成海峡。
    ///
    /// 海峡是**整列**挖空（从天到底），于是岛的两侧是峭壁、海峡底下什么都没有 ——
    /// 掉进去就是掉进水里。挖哪几段由种子决定（独立的 `Rng`，`seed ^ K`），
    /// 和地表的相位不共用随机数。
    pub fn fill_island_map(&mut self, seed: u64) {
        self.fill_test_map(seed);
        let mut rng = Rng::new(seed ^ 0x15_1A_4D_5E_A5_1A_4D_5E);
        let p1 = rng.next_u32() & (ANGLE_STEPS - 1);
        let p2 = rng.next_u32() & (ANGLE_STEPS - 1);
        for x in 0..TW as i32 {
            // 两个周期的大波决定"大概哪里是海"，五个周期的小波把海峡边缘弄得不规则。
            let a1 =
                Angle::from_steps((x as u32 * 2 * ANGLE_STEPS / TW as u32).wrapping_add(p1) as i32);
            let a2 =
                Angle::from_steps((x as u32 * 5 * ANGLE_STEPS / TW as u32).wrapping_add(p2) as i32);
            let g = trig::sin(a1).mul_int(100) + trig::sin(a2).mul_int(30);
            if g < Fx::from_int(-55) {
                for y in 0..TH as i32 {
                    self.cells[Self::idx(x, y)] = 0;
                }
            }
        }
    }

    /// 内建测试地图：一条起伏的地表，下面全是实体。
    ///
    /// **不是 §4.8 的地图管线**，见模块头注释。它存在的理由是
    /// 「12 格矩阵和 `sim-dev` 必须看同一张图」。
    ///
    /// ## 为什么只有相位随种子变，振幅不变
    ///
    /// 因为这样地表 y 的取值范围**与种子无关**，恒在
    /// `[BASE_Y - AMP_SUM, BASE_Y + AMP_SUM]` 内。于是
    /// 「golden 场景的 6 个发射点都在空中」这条性质可以对**任意种子**
    /// 断言（`tests/terrain.rs`），而不是只对那一个碰巧试过的种子。
    pub fn fill_test_map(&mut self, seed: u64) {
        /// 地表基准高度。屏幕坐标 y 向下，所以这是「离顶部多远」。
        const BASE_Y: i32 = TH as i32 * 11 / 16; // 352
        /// 三个谐波的振幅（像素）和空间频率（整幅地图里的周期数）。
        const HARMONICS: [(i32, u32); 3] = [(44, 1), (22, 3), (10, 7)];

        let mut rng = Rng::new(seed);
        let mut phase = [0u32; HARMONICS.len()];
        for p in phase.iter_mut() {
            *p = rng.next_u32() & (ANGLE_STEPS - 1);
        }

        for x in 0..TW as i32 {
            // 地表高度算到亚像素：边界那一格的密度 = 覆盖率，
            // 于是地表天然带一条抗锯齿边（和爆炸口的软边是同一个机制）。
            let mut hy = Fx::from_int(BASE_Y);
            for (i, &(amp, freq)) in HARMONICS.iter().enumerate() {
                // 一整幅地图 = freq 个整圈。x * freq 可能超 ANGLE_STEPS，
                // `Angle` 是环绕语义，不存在「超范围的角度」。
                let a = Angle::from_steps(
                    (x as u32 * freq * ANGLE_STEPS / TW as u32).wrapping_add(phase[i]) as i32,
                );
                hy += trig::sin(a).mul_int(amp);
            }

            let yi = hy.floor_int();
            // 覆盖率 = 1 - frac：地表落在格子中间时，那一格只有下半部分是料。
            let edge = (((Fx::ONE - hy.frac()).to_bits() as u32 * 255) >> 16) as u8;

            for y in 0..TH as i32 {
                let v = if y > yi {
                    255
                } else if y < yi {
                    0
                } else {
                    edge
                };
                self.cells[Self::idx(x, y)] = v;
            }
        }
    }
}
