//! 虫子 —— 以及"虫子移动是规则，不是物理"这件事（OVERVIEW §4.4）。
//!
//! ```text
//! 向右走 1 像素：
//!   ├─ 目标格空 → 向下探 ≤ MAX_FALL 像素找地面 → 落脚
//!   ├─ 目标格实 → 向上探 ≤ MAX_STEP 像素找空位 → 爬上去
//!   └─ 都失败 → 被挡住，不动
//! ```
//!
//! [`MAX_STEP`] 和 [`MAX_FALL`] 两个整数决定了全部地形手感 —— 比任何物理
//! 引擎都好调，而且**天然确定**。这也是经典《百战天虫》的做法：虫子不是刚体。
//!
//! ## 为什么位置是 `i16` 像素，不是 `Vec2`
//!
//! 因为上面那三条规则里没有一个小数。抛射物需要定点（它走抛物线，每 tick
//! 位移不是整数），虫子不需要 —— 它每次恰好动 1 像素。
//!
//! 用 `Vec2` 存虫子位置**能跑**，但它会让"虫子有亚像素位置"这件事看起来
//! 合法，而第一个往 `pos.x` 上加 `Fx` 的人不会收到任何警告。类型是这条
//! 设计约束唯一的执法者（§0 总纲 ①：不靠纪律）。
//!
//! ## 例外：被炸飞
//!
//! 被爆炸击飞是唯一一种**物理**运动（击退，M6 第一刀）。它是一个显式的
//! 状态（[`Worm::flying`]），带自己的定点位置和速度 —— 不是让下落悄悄变成
//! 物理。飞行碰到任何东西就结束，交回给上面那三条规则和下落规则。
//!
//! 副作用是 [`Worm`] 有 32 字节（其中 16 字节只在飞行时有意义），
//! 16 只虫子一共 512 字节。
//!
//! ## 这里没有事件，也没有 `State`
//!
//! 本模块只有**纯规则**：输入是地形和一只虫子，输出是新位置或"被挡住"。
//! 伤害、死亡、落地伤害这些要发事件、要改别的虫子的事情全在 `step.rs`
//! —— 于是"走一步"这条规则可以被单独测，不需要造一个 `State`。

use crate::fx::{Fx, Vec2};
use crate::rules::Rules;
use crate::state::{WORLD_H, WORLD_W};
use crate::terrain::{Rect, Terrain};
use bytemuck::{Pod, Zeroable};

/// 队伍数上限。
///
/// 席位是**定容**的（§3.2），4 不是"够用"：它是 `State` 布局的一部分。
pub const MAX_TEAMS: usize = 4;

/// 每队虫子数上限。
pub const WORMS_PER_TEAM: usize = 4;

/// 虫子槽位总数。
pub const MAX_WORMS: usize = MAX_TEAMS * WORMS_PER_TEAM;

/// 槽位 → 队伍。**队伍不是 [`Worm`] 的一个字段**，它是槽位的函数。
///
/// 这不是省 1 个字节，是 §4.1 那条"派生数据只该有一份实现"：队伍存一份
/// 在虫子里，就有了两个来源（槽位的位置和字段的内容），而两者哪天对不上
/// 的症状是"这只虫子打死了自己的队友"。
///
/// 取模而不是整除，于是**槽位顺序就是回合顺序**：槽 0 是队 0、槽 1 是队 1、
/// 槽 4 又是队 0 的第二只。回合推进因此只有一条规则 ——
/// "从当前槽位往后数的第一只活虫" —— 它自动做到了队伍轮转、队内轮转、
/// 跳过死虫、跳过空队。换成整除排布（队内连号）就要额外存一个每队游标。
#[inline]
pub const fn team_of(slot: usize) -> u8 {
    (slot % MAX_TEAMS) as u8
}

/// 同队里的第几只。只用于诊断输出。
#[inline]
pub const fn index_in_team(slot: usize) -> u8 {
    (slot / MAX_TEAMS) as u8
}

// ── 手感常量（§4.4 的那两个整数，外加下落的三个） ──────────────────
//
// 这五个数**还没有进内容表**（§11），而武器参数已经进了。区别是：
// 武器参数是策划要逐把调的平衡数值，而这五个是全局手感 —— 一局之内
// 不会按武器变，也不会按地图变。把它们做成规则配置的那天，正确的位置
// 是 `SimSpec` 旁边的一个 `Rules` 块（§6.4 的 `RuleConfig`），
// 不是武器表。现在它们是常量，因为**一个没人调的旋钮只是一个会填错的字段**。

/// 身体半宽（像素）。身体占 `[x - WORM_HALF_W, x + WORM_HALF_W]`。
pub const WORM_HALF_W: i32 = 3;

/// 身高（像素）。身体占 `[y - WORM_H + 1, y]`，`y` 是**脚底**那一行。
pub const WORM_H: i32 = 8;

/// 一步能爬多高。
pub const MAX_STEP: i32 = 4;

/// 一步能走下多深。超过这个深度不是"走下去"，是"掉下去"
/// —— 于是落地伤害只会出现在真的掉了一段的时候。
pub const MAX_FALL: i32 = 8;

/// 下落速度（像素/tick）。**恒定，不加速。**
///
/// 加速要存一个速度字段，而速度字段会让"虫子移动是规则不是物理"这句话
/// 变成半句真话。手感上的代价是下落偏"软"；真正需要抛物线运动的那天
/// （被爆炸击飞），那是一个新机制，应该显式地加一个状态，而不是让
/// 下落悄悄变成物理。
pub const FALL_SPEED: i32 = 2;

/// 这个高度以内的下落不掉血。
pub const FALL_SAFE: i32 = 16;

/// 炮口到身体中心的距离（像素）。
///
/// 必须大于身体的半对角线（`√(3² + 4²) = 5`），否则炮弹在出生的那一个
/// 子步里就撞上开火的那只虫子 —— 症状是"开火就炸自己"，而原因在
/// 一个和开火完全无关的函数里（碰撞检测）。10 留了一倍余量。
///
/// 它**不是**武器参数：炮口在哪取决于虫子多大，不取决于拿的是什么。
pub const MUZZLE_DIST: i32 = 10;

/// 超出 [`FALL_SAFE`] 的每几像素掉 1 点血。
pub const FALL_DAMAGE_DIV: i32 = 2;

/// 击退：每掉 1 点血换来多少初速度（像素/tick）。
///
/// 和伤害成正比，所以"炸得多疼"和"飞得多远"是同一件事 —— 不用给每把
/// 武器再加一个击退参数（那会改武器表的布局）。这是一个**占位手感值**，
/// 不是调过的数。
pub const KNOCK_PER_HP: Fx = Fx::ratio(1, 10);

/// 击退初速度的上限（像素/tick）。
pub const KNOCK_MAX: Fx = Fx::from_int(8);

/// 往前跳的默认初速度（像素/tick）。顶点约 21 像素高、落点约 33 像素远（平地上）。
pub const JUMP_VX: Fx = Fx::ONE;
pub const JUMP_VY: Fx = Fx::ratio(5, 2);
/// 后空翻的默认初速度：顶点约 41 像素高，往后约 23 像素。
pub const FLIP_VX: Fx = Fx::ratio(1, 2);
pub const FLIP_VY: Fx = Fx::ratio(7, 2);

/// 绳索最长伸多远（像素）和被它拉近的速度（像素/tick）。**占位手感值**，没有调过：
/// 320 是地图宽度的三分之一，4 是下落速度的两倍（拉一段要一秒出头）。
pub const ROPE_LEN: i32 = 320;
pub const ROPE_SPEED: Fx = Fx::from_int(4);
/// 荡的时候按住方向键，每 tick 给多少水平速度（像素/tick²）。**占位手感值**：比重力的
/// 切向分量（最大 0.15）小，按一秒多荡开半个身位。
pub const ROPE_PUMP: Fx = Fx::ratio(4, 100);

/// `flying` 的第三种值：挂在绳上（`step.rs::fire_rope`）。没按方向键时被绳沿直线
/// 拉向钩点，不受重力；按着方向键时在绳上荡（[`Worm::swing`]），受重力。两种都
/// 从**停住的地方**算落地伤害（拉到高处再掉下来是要摔的，从起跳点算就成了免费的高度）。
pub const FLY_ROPE: u8 = 3;

/// `Worm::flying` 的三种值：被炸飞（落地伤害从**最高点**算）、自己跳（从**起跳点**算
/// —— 否则在平地上跳一下顶点高过 `fall_safe`，落回原地也掉血）和被绳索拉着
/// （[`FLY_ROPE`]，从**停住的地方**算）。
pub const FLY_KNOCKED: u8 = 1;
pub const FLY_JUMP: u8 = 2;

/// 飞行一 tick 最多走几个子步。和抛射物的子步闸同一个理由：一个算错的
/// 速度不该让一 tick 跑成无限循环。速度被 [`KNOCK_MAX`] 和重力限住，
/// 正常飞行一 tick 远小于这个数。
pub const MAX_FLY_SUBSTEPS: i32 = 32;

/// 死亡原因，进 `WormDied` 事件的 `param`。
///
/// **数值永不复用、永不重排** —— 录像里存着它们（和 `EventKind` 同一条规矩）。
pub const DEATH_BLAST: i32 = 1;
pub const DEATH_FALL: i32 = 2;
pub const DEATH_VOID: i32 = 3;
/// 淹死：脚底到了水面（`State::water_y`）。
pub const DEATH_WATER: i32 = 4;

/// 一只虫子。32 字节。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Worm {
    /// 脚底中心的 x（像素）。
    pub x: i16,
    /// **脚底**那一行的 y（像素）。身体往上长，见 [`WORM_H`]。
    ///
    /// 脚底而不是中心：§4.4 的三条规则全部是关于脚底的，而"站在哪"这个
    /// 问题只有脚底能回答。中心点要在每条规则里加一次 `WORM_H / 2`。
    pub y: i16,
    /// §16.4 的状态位域钩子（中毒、着火、冰冻、护盾）。
    ///
    /// 现在恒为 0，而它**已经进了哈希** —— 于是将来往里写位的那天，
    /// 12 格矩阵和分段哈希不需要任何改动就覆盖了它。
    /// 这就是那条钩子要的全部效果，代价是每只虫子 4 个字节。
    pub status: u32,
    /// 剩余生命。`alive == 0` 时**无意义**（可能是上一只虫子的残值）。
    pub hp: u16,
    /// 开始下落时的 y。`falling == 0` 时无意义。
    pub fall_from: i16,
    /// 0 = 空槽**或**已死。非 0 = 这个槽位上有一只活虫。
    ///
    /// 用 `u8` 而不是 `bool`：`bool` 的 `Pod` 有陷阱（字节值不是 0/1 就是
    /// UB），而这块内存会被 `memcpy`、被网络传、被宿主预填。
    ///
    /// "空槽"和"死虫"是**同一个状态**，刻意的：渲染、伤害、胜负判定
    /// 这三处都只关心"这里有没有一只能动的虫子"。区分它们会多出一个
    /// 没有任何代码需要的状态，而多出来的状态就是多出来的不同步面。
    pub alive: u8,
    /// 正在下落。
    pub falling: u8,
    /// 朝向：`+1` 右、`-1` 左。走路时跟着更新，表现层画镜像用。
    pub facing: i8,
    /// 正在飞：被炸飞（[`FLY_KNOCKED`]）、自己跳（[`FLY_JUMP`]）或被绳索拉着
    /// （[`FLY_ROPE`]）。飞行时 `falling == 0`，两者互斥。
    ///
    /// 原来这个字节是 `_pad`。它在 `State` 里、在哈希里，所以把它用掉
    /// 不改变任何别的字段的偏移。
    pub flying: u8,
    /// 飞行中的**脚底**位置（定点）。`flying == 0` 时无意义。
    ///
    /// `x` / `y` 在飞行时也每个子步更新（取 floor），于是渲染、命中、
    /// 视图都不需要知道虫子在飞 —— 它们照旧读整数像素。
    pub fly_pos: Vec2,
    /// 飞行速度（像素/tick，定点）。`flying == 0` 时无意义。
    pub fly_vel: Vec2,
}

const _: () = assert!(core::mem::size_of::<Worm>() == 32);

/// 一 tick 的飞行之后发生了什么。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Flight {
    /// 还在飞。
    Flying,
    /// 撞上了东西，飞行结束 —— 从这一刻起归下落规则管。
    Stopped,
    /// 飞出了世界底边。
    OutOfWorld,
}

/// 身体盒子：`(x0, x1, y0, y1)`，**四条边都闭**。
///
/// 一份定义，两个用途：[`fits_at`]（能不能站在这儿）和
/// [`Worm::contains_px`]（这个像素算不算打中）。各写一遍的话，
/// 两者哪天差一个像素的症状是"看着打中了却没掉血"和"卡在墙里"——
/// 看起来是两个 bug，其实是一个（§4.1）。
#[inline]
pub const fn body_box(x: i32, y: i32) -> (i32, i32, i32, i32) {
    (x - WORM_HALF_W, x + WORM_HALF_W, y - WORM_H + 1, y)
}

/// 身体盒子里没有实体格。
///
/// 界外的 x 直接判"不行" —— 虫子走不出地图。界外的 y（头顶探出画面上方）
/// 是允许的：`Terrain::at` 在界外给空气，所以身体探出去的部分不挡路。
pub fn fits_at(t: &Terrain, x: i32, y: i32) -> bool {
    if !(0..WORLD_W).contains(&x) {
        return false;
    }
    let (x0, x1, y0, y1) = body_box(x, y);
    let mut yy = y0;
    while yy <= y1 {
        let mut xx = x0;
        while xx <= x1 {
            if t.is_solid(xx, yy) {
                return false;
            }
            xx += 1;
        }
        yy += 1;
    }
    true
}

/// 脚底下一行里有实体格 —— 即"站得住"。
///
/// 世界底边**不是地板**：`y + 1 >= WORLD_H` 的虫子踩空，然后由 `step.rs`
/// 判定它掉出了世界（[`DEATH_VOID`]）。给底边加一块看不见的地板会让
/// "掉下去死"这条规则有一个例外，而例外是回头最难想起来的东西。
pub fn supported_at(t: &Terrain, x: i32, y: i32) -> bool {
    if y + 1 >= WORLD_H {
        return false;
    }
    let mut xx = x - WORM_HALF_W;
    while xx <= x + WORM_HALF_W {
        if t.is_solid(xx, y + 1) {
            return true;
        }
        xx += 1;
    }
    false
}

/// 这个矩形里有没有活虫子的身体。钢梁铺下去之前问它：铺在一只虫子身上就是把它埋进
/// 地里（`fits_at` 从此为假，它既站不住也走不出来）。
///
/// 身体盒子四边闭、`Rect` 左闭右开，所以两头一个是 `<`、一个是 `>=`。
pub fn any_body_in(worms: &[Worm; MAX_WORMS], r: Rect) -> bool {
    worms.iter().any(|w| {
        if w.alive == 0 {
            return false;
        }
        let (x0, x1, y0, y1) = body_box(w.x as i32, w.y as i32);
        x0 < r.x1 as i32 && x1 >= r.x0 as i32 && y0 < r.y1 as i32 && y1 >= r.y0 as i32
    })
}

impl Worm {
    /// 身体中心（像素）。爆炸距离从这里量 —— 从脚底量会让头顶中弹不掉血。
    #[inline]
    pub fn centre_px(&self) -> (i32, i32) {
        (self.x as i32, self.y as i32 - WORM_H / 2)
    }

    /// 身体中心，定点。抛射物的世界是定点的，虫子的不是（见模块头），
    /// 所以这次转换要有**一个**地方 —— 就是这里。
    #[inline]
    pub fn centre_fx(&self) -> Vec2 {
        let (x, y) = self.centre_px();
        Vec2::new(Fx::from_int(x), Fx::from_int(y))
    }

    /// 炮口位置：身体中心沿瞄准方向外推 [`MUZZLE_DIST`] 像素。
    ///
    /// 由 sim 算，不由宿主传。M0 的 `Fire` 意图里带着 `x` / `y`，
    /// 那是**客户端说自己在哪** —— 一个不可信输入（§5.4），而且和
    /// sim 自己已经知道的数字重复（§4.1）。M2 把它删掉了。
    #[inline]
    pub fn muzzle(&self, a: crate::trig::Angle) -> Vec2 {
        self.centre_fx() + crate::trig::dir(a).scale(Fx::from_int(MUZZLE_DIST))
    }

    /// 这个像素落在身体里吗。抛射物的命中判定用。
    ///
    /// 和 [`fits_at`] 共用 [`body_box`]。
    #[inline]
    pub fn contains_px(&self, px: i32, py: i32) -> bool {
        let (x0, x1, y0, y1) = body_box(self.x as i32, self.y as i32);
        px >= x0 && px <= x1 && py >= y0 && py <= y1
    }

    /// 把一只虫子放到 `x` 列的地表上。放不下返回 `false`。
    ///
    /// 走 `Terrain::surface_y`（§4.4 的"向下探找地面"是同一个操作），
    /// 于是虫子的站位来自地形，不来自一个会和地形对不上的常量。
    ///
    /// ## 为什么要往上抬
    ///
    /// `surface_y` 只问**中心那一列**，而身体宽 7 像素。在一个 1:1 的斜坡上，
    /// 上坡那侧的地表比中心高 3 个像素 —— 于是 `y = surface - 1` 的身体
    /// 会和山坡重叠，`fits_at` 判死。
    ///
    /// 这不是假想：`fill_test_map` 的密度场里大片都是这种斜坡，第一版
    /// 不抬的实现在 8 个槽位里摆失败 2 个（两边的斜坡区），而症状是
    /// **"第一个回合不是队 0 的"** —— 一个看起来像回合顺序 bug 的地形 bug。
    ///
    /// 抬的上限用 [`MAX_STEP`]，和走路向上探的那条分支共用一个常量：
    /// 于是"虫子能被摆在哪"和"虫子能走到哪"是同一个判据，不是两个。
    ///
    /// 抬完之后**不要求站得住**：抬起来的身体脚下可能是空的（斜坡的缝隙），
    /// 而那种情况下落规则会在下一 tick 把它放下来 —— 让已有的机制处理它，
    /// 比在这里加一条"摆放时也要支撑"的特例好。落差只有几个像素，
    /// 远小于 [`FALL_SAFE`]，所以不会掉血。
    ///
    /// **放置属于场景，不属于 `State::init`** —— 它要读地形，而 `init`
    /// 之后地形是全空气（§4.8：地形生成在确定性边界之外）。
    pub fn place(&mut self, t: &Terrain, r: &Rules, x: i32, hp: u16) -> bool {
        let surface = match t.surface_y(x) {
            Some(y) => y,
            // 整列空气：这一列放不了虫子。调用方负责换一列，
            // 不是在这里 panic —— 地图长得怪不该掉房间。
            None => return false,
        };

        let mut lift = 0;
        let y = loop {
            if lift > r.max_step {
                return false;
            }
            let y = surface - 1 - lift;
            if fits_at(t, x, y) {
                break y;
            }
            lift += 1;
        };

        *self = Worm {
            x: x as i16,
            y: y as i16,
            status: 0,
            hp,
            fall_from: y as i16,
            alive: 1,
            falling: 0,
            facing: 1,
            flying: 0,
            fly_pos: Vec2::new(Fx::ZERO, Fx::ZERO),
            fly_vel: Vec2::new(Fx::ZERO, Fx::ZERO),
        };
        true
    }

    /// 走一像素（§4.4 的那三条分支）。返回"动了没有"。
    ///
    /// `dir` 只看符号。朝向**总是**跟着更新，哪怕被挡住 ——
    /// 顶着墙按方向键时虫子该转身，这是经典行为。
    pub fn walk(&mut self, t: &Terrain, r: &Rules, dir: i32) -> bool {
        if dir == 0 {
            return false;
        }
        let step = if dir > 0 { 1 } else { -1 };
        self.facing = step as i8;

        let nx = self.x as i32 + step;
        let y = self.y as i32;

        if fits_at(t, nx, y) {
            // 目标位置是空的 → 向下探 ≤ MAX_FALL 找地面。
            let mut d = 0;
            while d <= r.max_fall {
                let ny = y + d;
                if fits_at(t, nx, ny) && supported_at(t, nx, ny) {
                    self.x = nx as i16;
                    self.y = ny as i16;
                    return true;
                }
                d += 1;
            }
            // MAX_FALL 以内没有地面 → 走出去，然后由下落规则接手。
            // **不是"被挡住"**：走到悬崖边再按一下方向键就该掉下去。
            self.x = nx as i16;
            true
        } else {
            // 目标位置被占 → 向上探 ≤ MAX_STEP 找空位。
            let mut d = 1;
            while d <= r.max_step {
                let ny = y - d;
                if fits_at(t, nx, ny) {
                    self.x = nx as i16;
                    self.y = ny as i16;
                    return true;
                }
                d += 1;
            }
            // 都失败 → 被挡住，不动。
            false
        }
    }

    /// 站得住吗。
    #[inline]
    pub fn supported(&self, t: &Terrain) -> bool {
        supported_at(t, self.x as i32, self.y as i32)
    }

    /// 往下挪最多 [`FALL_SPEED`] 像素，**一像素一探**。
    ///
    /// 一像素一探而不是一次挪 `FALL_SPEED`：后者会穿过 1 像素厚的地板，
    /// 和抛射物的子步进是同一条理由（§4.3）。
    ///
    /// 返回落到世界外面去了没有。
    pub fn fall(&mut self, t: &Terrain, r: &Rules) -> bool {
        let mut n = 0;
        while n < r.fall_speed {
            if supported_at(t, self.x as i32, self.y as i32) {
                return false;
            }
            self.y += 1;
            if self.y as i32 >= WORLD_H {
                return true;
            }
            n += 1;
        }
        false
    }

    /// 被一次爆炸击飞。`(dx, dy)` 是爆心到身体中心的像素位移，`d` 是它的
    /// 长度（`dist_px`），`dmg` 是这次实际掉的血。
    ///
    /// 方向：背离爆心，再加一个向上的分量（速度的一半）—— 贴地爆炸
    /// 的方向几乎是水平的，没有这一抬虫子只会被推着贴地滑。
    /// 正下方爆炸（`d == 0`）直接向上。
    pub fn knock(&mut self, r: &Rules, dx: i32, dy: i32, d: u32, dmg: u16) {
        if dmg == 0 {
            return;
        }
        let mag = r.knock_per_hp.mul_int(dmg as i32).min(r.knock_max);
        let d = d as i32;
        let (vx, vy) = if d == 0 {
            (Fx::ZERO, -mag)
        } else {
            (
                mag.mul_int(dx).div_int(d),
                mag.mul_int(dy).div_int(d) - mag.div_int(2),
            )
        };
        self.flying = FLY_KNOCKED;
        self.falling = 0;
        self.fly_pos = Vec2::new(Fx::from_int(self.x as i32), Fx::from_int(self.y as i32));
        self.fly_vel = Vec2::new(vx, vy);
        // 落地伤害从**飞行的最高点**算（`fly` 一路往上更新它）。
        self.fall_from = self.y;
    }

    /// 自己跳：`flip == false` 往前跳（顺着朝向），`true` 后空翻（逆着朝向、更高）。
    /// 走的是和击退同一个飞行机制（`fly`），差别只在落地伤害从起跳点算。
    pub fn jump(&mut self, r: &Rules, flip: bool) {
        let f = Fx::from_int(self.facing as i32);
        let (vx, vy) = if flip {
            (-(r.flip_vx * f), -r.flip_vy)
        } else {
            (r.jump_vx * f, -r.jump_vy)
        };
        self.flying = FLY_JUMP;
        self.falling = 0;
        self.fly_pos = Vec2::new(Fx::from_int(self.x as i32), Fx::from_int(self.y as i32));
        self.fly_vel = Vec2::new(vx, vy);
        self.fall_from = self.y;
    }

    /// 被绳索拉近：以恒定速度沿直线飞向钩点。`(tx, ty)` 是要让**脚底**到达的位置。
    ///
    /// 和击退、跳跃走同一个飞行机制（[`Worm::fly`]），差别有两处：不受重力（绳是
    /// 绷直的，去哪儿由钩点决定），以及停下之后落地伤害从**停住的地方**算。
    ///
    /// 拉到头不需要判"到了"：钩点紧挨着一块实体格，而目标位置是"身体中心正好在
    /// 钩点上"，所以身体在到达之前一定会撞上它 —— 撞上就是停。
    ///
    /// 甩绳那一刻和"荡着荡着松开方向键"（[`Worm::swing`] 结束）都走这里。
    pub fn pull(&mut self, r: &Rules, tx: i32, ty: i32) {
        let (dx, dy) = (tx - self.x as i32, ty - self.y as i32);
        let d = crate::isqrt::dist_px(dx, dy).max(1) as i32;
        self.flying = FLY_ROPE;
        self.falling = 0;
        self.fly_pos = Vec2::new(Fx::from_int(self.x as i32), Fx::from_int(self.y as i32));
        self.fly_vel = Vec2::new(
            r.rope_speed.mul_int(dx).div_int(d),
            r.rope_speed.mul_int(dy).div_int(d),
        );
        self.fall_from = self.y;
    }

    /// 荡一 tick（绳索第二版）：钩点在 `anchor`，绳长定在 `len`。重力进速度，按住的
    /// 方向（`push`，`-1` / `+1`）水平推一把，然后像 [`Worm::fly`] 一样一像素一探地走
    /// —— 只是**每一步都把身体中心按回绳上**（离钩点不能超过 `len`），并把速度里
    /// 朝外的径向分量去掉：绳子只拉不推，于是剩下的速度全是沿着弧的。
    ///
    /// 荡得再快也快不过 [`KNOCK_MAX`]：按住方向键每 tick 都在加速，没有上限的话几个
    /// 来回之后一 tick 就飞出子步进能探的范围（和击退用同一个上限）。
    ///
    /// 撞上东西和 `fly` 一样停，落地伤害从停住的地方算。
    pub fn swing(
        &mut self,
        t: &Terrain,
        r: &Rules,
        gravity: Fx,
        anchor: Vec2,
        len: Fx,
        push: i32,
    ) -> Flight {
        let half = Vec2::new(Fx::ZERO, Fx::from_int(WORM_H / 2));
        let mut vel = self.fly_vel;
        vel.y += gravity;
        vel.x += r.rope_pump.mul_int(push);
        let speed = crate::isqrt::hypot_fx(vel.x, vel.y);
        if speed > KNOCK_MAX {
            vel = vel.scale(KNOCK_MAX / speed);
        }
        let span = vel.x.abs().max(vel.y.abs());
        let steps = (span.floor_int() + 1).clamp(1, MAX_FLY_SUBSTEPS);
        for _ in 0..steps {
            let next = self.fly_pos + vel.div_int(steps);
            let off = (next - half) - anchor;
            let d = crate::isqrt::hypot_fx(off.x, off.y);
            let mut pos = next;
            if d > len {
                let n = Vec2::new(off.x / d, off.y / d);
                pos = anchor + n.scale(len) + half;
                // `v·n > 0` 的那部分是在把绳拉长 —— 绳不伸，去掉它。
                let outward = vel.x * n.x + vel.y * n.y;
                if outward > Fx::ZERO {
                    vel -= n.scale(outward);
                }
            }
            let (px, py) = pos.to_px();
            if py >= WORLD_H {
                return Flight::OutOfWorld;
            }
            if (px, py) != (self.x as i32, self.y as i32) {
                if !fits_at(t, px, py) {
                    self.fall_from = self.y;
                    self.flying = 0;
                    return Flight::Stopped;
                }
                self.x = px as i16;
                self.y = py as i16;
            }
            self.fly_pos = pos;
        }
        self.fly_vel = vel;
        Flight::Flying
    }

    /// 飞一 tick：重力进速度（被绳直直拉着的时候不加），然后一像素一探地移动（子步进，§4.3）。
    ///
    /// 撞上东西（下一个像素放不下身体）就结束飞行，停在最后一个放得下的
    /// 位置 —— 不反弹、不滑行。之后的事交给下落规则：脚下有地就落地，
    /// 没有就继续掉，落地伤害按飞行最高点算（绳索按停住的地方算）。
    pub fn fly(&mut self, t: &Terrain, gravity: Fx) -> Flight {
        if self.flying != FLY_ROPE {
            self.fly_vel.y += gravity;
        }
        let vel = self.fly_vel;
        let span = vel.x.abs().max(vel.y.abs());
        let steps = (span.floor_int() + 1).clamp(1, MAX_FLY_SUBSTEPS);
        let dp = vel.div_int(steps);
        for _ in 0..steps {
            let next = self.fly_pos + dp;
            let (px, py) = next.to_px();
            if py >= WORLD_H {
                return Flight::OutOfWorld;
            }
            if (px, py) != (self.x as i32, self.y as i32) {
                if !fits_at(t, px, py) {
                    if self.flying == FLY_ROPE {
                        self.fall_from = self.y;
                    }
                    self.flying = 0;
                    return Flight::Stopped;
                }
                self.x = px as i16;
                self.y = py as i16;
                if self.flying == FLY_KNOCKED && self.y < self.fall_from {
                    self.fall_from = self.y;
                }
            }
            self.fly_pos = next;
        }
        Flight::Flying
    }

    /// 这次下落该掉多少血。
    #[inline]
    pub fn fall_damage(&self, r: &Rules) -> u16 {
        let drop = self.y as i32 - self.fall_from as i32;
        if drop <= r.fall_safe {
            0
        } else {
            // `max(1)`：一张没装的规则表（全零）不该让 sim 除零 panic。
            ((drop - r.fall_safe) / r.fall_damage_div.max(1)) as u16
        }
    }
}
