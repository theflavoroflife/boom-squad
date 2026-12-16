//! 武器表 —— 数值是**内容**，不是代码（OVERVIEW §11）。
//!
//! M1 之前爆炸参数是三个常量（`M1_BLAST_R` / `_CORE` / `_POWER`）。M2 把它们
//! 搬进这张表，于是"加一把武器"是改数据，不是改 `step.rs`。
//!
//! ## 为什么这张表住在 `State` 里
//!
//! §11 记下的那个坑是：**老客户端进了新版本房间，模拟会在第一次武器参数
//! 不同的时候静默分叉** —— 表现为"玩家说自己明明打中了"。校验
//! `content_hash` 是第一道防线，但它是一次握手，而握手可以被绕过、被写错、
//! 被某个旧版本忘记做。
//!
//! 把表放进 `State` 之后，参数不一致变成**第 0 tick 的哈希不一致** ——
//! 它落在已经存在的 12 格矩阵和分段哈希（`weapons` 自己一段）里，
//! 不需要任何新机制。一次静默分叉因此变成一次响亮的失败。
//!
//! 代价是 256 字节进哈希。和它买到的东西相比可以忽略。
//!
//! ## 热重载怎么和这件事共存
//!
//! 热重载改的是**开局契约**（§6.4 的 `ContentHash`），不是局中状态：
//! 宿主在 `sim_init` 之后把表写进 `State`，之后一局之内不再改。
//! 局中改武器参数就是局中改规则，那在 lockstep 里没有正确语义。

use crate::fx::{Fx, Vec2};
use crate::terrain::{Rect, TH, TW};
use crate::trig::{self, Angle};
use bytemuck::{Pod, Zeroable};

/// 武器表的槽位数。
///
/// 16 不是"够用"，是**定容**（§3.2）：表进 `State`，而 `State` 必须是
/// `Pod` 扁平内存。要第 17 把武器的那天改这个常量，代价是一个新的
/// golden 哈希 —— 和改 `MAX_PROJECTILES` 同一个性质。
pub const MAX_WEAPONS: usize = 16;

/// `flags` 的位：这把武器受风影响。
///
/// 不是所有武器都该受风（经典里霰弹和近战不受）。把它做成一个位而不是
/// 一个 `bool` 字段：`bool` 的 `Pod` 有陷阱（字节不是 0/1 就是 UB），
/// 而这块内存会被宿主填、被网络传。
pub const W_WIND: u8 = 1 << 0;

/// `flags` 的位：这把武器撞到地形会弹开，而不是爆炸（手雷）。
///
/// 只在**引信还在走**的时候弹：没有引信的武器带着这一位会永远弹下去，
/// 而一个永远不终结的抛射物永远占着一个槽位、回合永远等不到结束。
/// 撞到虫子仍然是一次 `Impact` —— 弹开的只有地形。
pub const W_BOUNCE: u8 = 1 << 1;

/// `flags` 的位：这把武器炸开时撒出一圈子弹（集束炸弹）。
///
/// 子弹用的是**下一个槽位**那把武器（`kind + 1`）—— 一条写下来的规则，
/// 不是一个字段：武器表 16 字节已经满了，而"子弹是哪把"只有一个合理答案。
/// 子弹那把武器的 `max_power` 是 0，于是它 `is_valid() == false`：玩家
/// 选不了它、bot 搜不到它，它只能被母弹撒出来。
pub const W_CLUSTER: u8 = 1 << 2;

/// `flags` 的位：空袭。开火时不从炮口出弹 —— 力度条变成**目标的横坐标**
/// （`power` 的 [0, 1) 映射到 [0, WORLD_W)），一排炸弹从地图顶上落下来。
/// 角度没用。炸弹就是这把武器本身（一颗普通的、碰到就炸的弹）。
pub const W_AIRSTRIKE: u8 = 1 << 3;

/// `flags` 的位：传送。和空袭一样，力度条 = 目标横坐标；当前虫子落到那一列**最上面的
/// 一块站得住的地方**（从顶往下扫）。不出弹。那一列没有落脚处（空、或者只有水下）
/// = 打不出去，回合不消耗。
pub const W_TELEPORT: u8 = 1 << 4;

/// `flags` 的位：绳索。不出弹、不炸、不结束回合：沿瞄准方向甩出钩子，钩住地形之后
/// 把当前虫子沿绳拉近（`step.rs::fire_rope`）。钩住之后没按方向键 = 沿直线被拉向
/// 钩点；按着方向键 = 在绳上荡（`Worm::swing`）；再按一次开火 = 松手，带着当下的
/// 速度飞出去。力度条 = 钩子最远够到多远（占规则表 `rope_len` 的几成），
/// 一个回合只能甩一次（`Turn::rope_used`）。
/// 绳有多长、拉得多快、荡的时候推多猛是规则表的事，不占这 16 个字节。
pub const W_ROPE: u8 = 1 << 5;

/// `flags` 的位：钢梁。不出弹、不炸：在**目标点**铺一块实体地形 —— 搭桥、封顶、垫脚。
/// 目标点 = 身体中心沿瞄准方向走 `力度 × max_power` 像素（角度和力度条都真的在用，
/// 和空袭 / 传送只借力度条选一列不一样）。
///
/// 这把武器把四个字段**换了个意思**（武器表 16 字节已经满了，规则表也满了）：
///
/// | 字段 | 别的武器 | 钢梁 |
/// |---|---|---|
/// | `max_power` | 初速上限（px/tick） | 够得到多远（像素） |
/// | `blast_r` | 爆炸外半径 | 半长（像素） |
/// | `blast_core` | 核心半径 | 厚度（像素） |
/// | `fuse` | 引信 tick | 每队一局几根（0 = 不限） |
///
/// 每队一局能铺几根：所有钢梁武器共用每队一个池（`State::girders_used`），所以每一把
/// 钢梁的 `fuse` 必须一样（`Content::validate`）。用完了再开火 = 打不出去、回合不消耗。
///
/// 铺下去的钢梁是**普通地形**（密度 255）：站得上去、挡得住炮、炸得掉 —— 没有材质位。
/// 铺不成（根数用完、目标点在世界外、压着一只活虫子）= 打不出去、回合不消耗，
/// 和传送同一条规则。
pub const W_GIRDER: u8 = 1 << 6;

/// `flags` 的位：钢梁竖放（[`W_GIRDER`]）。横放是桥，竖放是柱子；两种各占一个槽位，
/// 于是不需要新的输入 —— 选槽就是选方向。
pub const W_GIRDER_TALL: u8 = 1 << 7;

/// 一把武器的全部模拟参数。16 字节。
///
/// **这里只有影响模拟的字段。** 名字、图标、音效、弹道拖尾全部不在
/// 这里 —— 它们是表现层的，和 §6.4 里 `PlayerDisplay` 不进 `SimSpec`
/// 是同一条理由。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Weapon {
    /// 初速上限（px/tick）。[`crate::input::InputFrame::power`] 是 [0,1) 的
    /// 归一化分数，乘上这个数才是实际初速 —— 所以**线上的 `power` 字段
    /// 不含量纲**，改平衡不改协议。
    ///
    /// 0 = 这个槽位没有武器（见 [`Weapon::is_valid`]）。
    pub max_power: Fx,
    /// 爆炸外半径（像素）。负值 = 不挖、不伤（`Rect::from_circle` 给空矩形）。
    pub blast_r: i16,
    /// 核心半径。核心内全额伤害、全额挖除，核心外线性衰减。
    pub blast_core: i16,
    /// 爆心伤害。衰减方式和挖除一致 —— 一份衰减规则，两个用途。
    pub damage: i16,
    /// 引信 tick。0 = 触发引爆（碰到就炸）。
    pub fuse: u16,
    /// 挖除强度。255 = 一次挖穿（经典行为：爆炸不累积，一次到底）。
    pub carve: u8,
    /// §16.4 的 `effects: []` 钩子。
    ///
    /// 现在恒为 0。留的是**字节**而不是数组：组合式效果（空爆 + 子母弹 +
    /// 燃烧区域）将来是一个效果表的索引，而索引放得进一个字节。
    /// 留字节的代价是零，到时候不用动 `State` 布局。
    pub effects: u8,
    /// [`W_WIND`] 等位。
    pub flags: u8,
    pub _pad: u8,
}

const _: () = assert!(core::mem::size_of::<Weapon>() == 16);

impl Weapon {
    /// 空槽位。**不是一把伤害为 0 的武器，是"没有这把武器"。**
    pub const DUD: Weapon = Weapon {
        max_power: Fx::ZERO,
        blast_r: 0,
        blast_core: 0,
        damage: 0,
        fuse: 0,
        carve: 0,
        effects: 0,
        flags: 0,
        _pad: 0,
    };

    /// 这个槽位上有武器吗。
    ///
    /// 判据是 `max_power > 0`，而**开火路径会先问这一句**：策划把
    /// `max_power` 填成 0 的后果是"这把武器打不出去"，不是"打出一发
    /// 永远不动的炮弹"。后者会卡在槽位里直到回合超时，而
    /// `projectiles_eventually_all_terminate` 那条不变量就破了 ——
    /// 一个配置错误不该有能力破坏一条模拟不变量（和 `Fx` 的除零不 trap
    /// 是同一条理由，§3.7）。
    #[inline]
    pub const fn is_valid(&self) -> bool {
        self.max_power.to_bits() > 0
    }

    #[inline]
    pub const fn wind_affected(&self) -> bool {
        self.flags & W_WIND != 0
    }

    /// 撞地形会弹（见 [`W_BOUNCE`]）。
    #[inline]
    pub const fn bounces(&self) -> bool {
        self.flags & W_BOUNCE != 0
    }

    /// 炸开时撒子弹（见 [`W_CLUSTER`]）。
    #[inline]
    pub const fn clusters(&self) -> bool {
        self.flags & W_CLUSTER != 0
    }

    /// 空袭（见 [`W_AIRSTRIKE`]）。
    #[inline]
    pub const fn airstrike(&self) -> bool {
        self.flags & W_AIRSTRIKE != 0
    }

    /// 传送（见 [`W_TELEPORT`]）。
    #[inline]
    pub const fn teleport(&self) -> bool {
        self.flags & W_TELEPORT != 0
    }

    /// 绳索（见 [`W_ROPE`]）。
    #[inline]
    pub const fn rope(&self) -> bool {
        self.flags & W_ROPE != 0
    }

    /// 钢梁（见 [`W_GIRDER`]）。
    #[inline]
    pub const fn girder(&self) -> bool {
        self.flags & W_GIRDER != 0
    }

    /// 钢梁竖放（见 [`W_GIRDER_TALL`]）。
    #[inline]
    pub const fn girder_tall(&self) -> bool {
        self.flags & W_GIRDER_TALL != 0
    }

    /// 钢梁铺在哪（见 [`W_GIRDER`]）：从 `from`（身体中心）沿瞄准方向 `aim` 走
    /// `力度 × max_power` 像素，走到的那一格是中心。
    ///
    /// 横放：宽 `2 × 半长 + 1`、高 `厚度`；竖放两者对调。长是奇数，于是中心那一格
    /// 两边一样多；厚度是偶数时上面（竖放时是左边）多一格 —— 写下来是为了各处一致，
    /// 不是因为哪一边更好。整块矩形必须落在世界里，否则 `None`（打不出去）。
    ///
    /// 宿主画预览用的也是这一个函数（§4.1）：画出来的那块和铺下去的那块是同一块。
    pub fn girder_rect(&self, from: Vec2, aim: u16, power: u16) -> Option<Rect> {
        let (half, thick) = (self.blast_r as i32, self.blast_core as i32);
        if half <= 0 || thick <= 0 {
            return None;
        }
        let a = Angle::from_steps(aim as i32);
        let dist = self.max_power * Fx::from_bits(power as i32);
        let (tx, ty) = (from + trig::dir(a).scale(dist)).to_px();
        let (hw, hh) = if self.girder_tall() {
            (thick / 2, half)
        } else {
            (half, thick / 2)
        };
        let (x0, x1) = (tx - hw, tx + hw + 1);
        let (y0, y1) = (ty - hh, ty + hh + 1);
        let inside = |lo: i32, hi: i32, size: i32| lo >= 0 && hi > lo && hi <= size;
        (inside(x0, x1, TW as i32) && inside(y0, y1, TH as i32)).then_some(Rect {
            x0: x0 as u16,
            y0: y0 as u16,
            x1: x1 as u16,
            y1: y1 as u16,
        })
    }

    /// 距爆心 `d` 像素处的伤害。核心内全额，核心外线性衰减到 0。
    ///
    /// 和 `Terrain::carve_circle` 的衰减**同一个形状**，刻意的：
    /// 玩家看见的坑的边缘就是伤害衰减到 0 的地方。两套衰减曲线会让
    /// "明明在坑边上却没掉血"变成一个无法解释的现象。
    ///
    /// 全整数：`d` 是像素距离（`isqrt`），伤害是 `i32`。
    #[inline]
    pub fn damage_at(&self, d: u32) -> u16 {
        if self.damage <= 0 || self.blast_r <= 0 {
            return 0;
        }
        let r = self.blast_r as i32;
        let d = d as i32;
        if d > r {
            return 0;
        }
        let core = if self.blast_core < 0 {
            0
        } else if self.blast_core as i32 > r {
            r
        } else {
            self.blast_core as i32
        };
        let ring = r - core;
        if d <= core || ring == 0 {
            return self.damage as u16;
        }
        ((self.damage as i32) * (r - d) / ring) as u16
    }
}

/// 一局的武器表。`State` 的一个字段，因此进哈希（见模块头）。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct WeaponTable {
    pub slots: [Weapon; MAX_WEAPONS],
}

const _: () = assert!(core::mem::size_of::<WeaponTable>() == 16 * MAX_WEAPONS);

impl Default for WeaponTable {
    fn default() -> WeaponTable {
        WeaponTable {
            slots: [Weapon::DUD; MAX_WEAPONS],
        }
    }
}

impl WeaponTable {
    /// 取一把武器。**越界给 [`Weapon::DUD`]，不 panic。**
    ///
    /// `weapon` 这个字节来自线上（`InputFrame.weapon`），所以它不可信。
    /// 和 `IntentKind::from_u8` 同一条：Pod 转换是安全的，语义校验是显式的（§5.4）。
    #[inline]
    pub fn get(&self, i: u16) -> Weapon {
        if (i as usize) < MAX_WEAPONS {
            self.slots[i as usize]
        } else {
            Weapon::DUD
        }
    }

    /// 全部清成空槽。`State::init` 调它 —— `State` 的内存来自宿主，
    /// 残留的武器表会让第一发炮弹就不同步。
    pub fn clear(&mut self) {
        for w in self.slots.iter_mut() {
            *w = Weapon::DUD;
        }
    }

    /// M2 的内建武器表。
    ///
    /// **这不是 §11 的那张 JSON 表**，它是 golden 场景和 `sim-dev` 共用的
    /// 那一份 —— 理由和 `Terrain::fill_test_map`、`golden::PREFILLS` 住在
    /// `sim` 里完全一样：12 格矩阵的每一格都要用同一张表，各宿主自己填
    /// 一遍就会有宿主填得不一样，而那种 bug 看起来像"确定性坏了"。
    ///
    /// 真实的表由宿主在 `sim_init` 之后写进 `State`（§11 + §6.4）。
    ///
    /// 三把，不是一把：**一把武器的表测不出"表被用上了"** ——
    /// 所有参数都来自同一行时，查错行和查对行给出同一个结果。
    ///
    /// `max_power` 和 `SimSpec::gravity` 是**一起定的**：45° 的射程是
    /// `v² / g`，而 `g = 0.15`。下面注释里的射程就是这么算的。
    pub fn m2_default() -> WeaponTable {
        let mut t = WeaponTable::default();
        // 0 —— 火箭筒。受风，触发引爆。满力度射程约 666 px（三分之二张图）。
        // 平衡基准：三发打死一只满血虫子。
        t.slots[0] = Weapon {
            max_power: Fx::from_int(10),
            blast_r: 24,
            blast_core: 12,
            damage: 45,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags: W_WIND,
            _pad: 0,
        };
        // 1 —— 手雷。**不受风**，1 秒引信，射程约 426 px。
        // 不受风那条是这张表里唯一能证明 `W_WIND` 真的被读了的东西。
        // 弹跳还没做（见 `step.rs` 的终结路径），所以它碰到地形也会炸。
        //
        // ## 引信为什么是 60，不是经典的 3 秒
        //
        // 因为 3 秒（180 tick）**打不出来**：满力度高抛的全程飞行时间只有
        // 107 tick（`2v/g`，v = 8、g = 0.15），所以引信永远等不到就落地了。
        // 一个永远不会被读到的参数和一个填错的参数在行为上无法区分 ——
        // 它是死内容（和"一个永远通过的测试"同一条）。
        //
        // 60 tick 两边都还在：高抛会空爆，平射会先撞地。于是引信和撞地
        // **两条终结路径都能被同一把武器走到**。
        t.slots[1] = Weapon {
            max_power: Fx::from_int(8),
            blast_r: 20,
            blast_core: 10,
            damage: 40,
            fuse: 60,
            carve: 255,
            effects: 0,
            // 手雷会弹（M6 第一刀）。M2 的手雷靠引信空爆就够验回合状态机了，
            // 那时刻意没做。
            flags: W_BOUNCE,
            _pad: 0,
        };
        // 2 —— 迫击炮。更远、坑更小、伤害更低：挖通道和远程骚扰用。
        // 满力度射程约 960 px，也就是说它**能打到对面边界**。
        t.slots[2] = Weapon {
            max_power: Fx::from_int(12),
            blast_r: 16,
            blast_core: 8,
            damage: 30,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags: W_WIND,
            _pad: 0,
        };
        // 3 —— 集束炸弹（M6 第一刀）。母弹本身炸得小，撒出 5 颗子弹（槽 4）。
        // 总伤害上限比火箭高，但要全中才有 —— 它奖励的是"打在人堆里"。
        t.slots[3] = Weapon {
            max_power: Fx::from_int(8),
            blast_r: 12,
            blast_core: 4,
            damage: 15,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags: W_WIND | W_CLUSTER,
            _pad: 0,
        };
        // 5 —— 空袭（M6）。力度条选落点，5 颗炸弹从天上掉下来。`max_power` 只是让它
        // `is_valid`（可选），空袭不用它算初速。受风 —— 从那么高掉下来，风是要算的。
        t.slots[5] = Weapon {
            max_power: Fx::ONE,
            blast_r: 16,
            blast_core: 6,
            damage: 22,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags: W_WIND | W_AIRSTRIKE,
            _pad: 0,
        };
        // 6 —— 传送（M6）。不炸、不伤；`max_power` 只是让它可选。
        t.slots[6] = Weapon {
            max_power: Fx::ONE,
            blast_r: 0,
            blast_core: 0,
            damage: 0,
            fuse: 0,
            carve: 0,
            effects: 0,
            flags: W_TELEPORT,
            _pad: 0,
        };
        // 7 —— 绳索。不炸、不伤、不结束回合；`max_power` 只是让它可选（钩子够多远
        // 由力度条和规则表的 `rope_len` 决定，不由它）。
        t.slots[7] = Weapon {
            max_power: Fx::ONE,
            blast_r: 0,
            blast_core: 0,
            damage: 0,
            fuse: 0,
            carve: 0,
            effects: 0,
            flags: W_ROPE,
            _pad: 0,
        };
        // 8 —— 钢梁，横放。够得到 160 像素以内，长 31、厚 5，每队一局 3 根（占位值）。
        // `damage` / `carve` 对它没有意义（不出弹、不炸）；`max_power` / `blast_r` /
        // `blast_core` / `fuse` 换了意思，见 `W_GIRDER`。
        t.slots[8] = Weapon {
            max_power: Fx::from_int(160),
            blast_r: 15,
            blast_core: 5,
            damage: 0,
            fuse: 3,
            carve: 0,
            effects: 0,
            flags: W_GIRDER,
            _pad: 0,
        };
        // 9 —— 钢梁，竖放。尺寸同上，方向由 `W_GIRDER_TALL` 定。
        t.slots[9] = Weapon {
            flags: W_GIRDER | W_GIRDER_TALL,
            ..t.slots[8]
        };
        // 4 —— 集束炸弹的子弹。`max_power = 0`：不能被选中、不能被直接发射
        // （`is_valid` 为假），只能由槽 3 撒出来。碰到就炸，不受风。
        t.slots[4] = Weapon {
            max_power: Fx::ZERO,
            blast_r: 10,
            blast_core: 3,
            damage: 12,
            fuse: 0,
            carve: 255,
            effects: 0,
            flags: 0,
            _pad: 0,
        };
        t
    }
}
