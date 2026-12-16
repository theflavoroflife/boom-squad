//! `State` —— 唯一的真相。
//!
//! 三条硬性质（OVERVIEW §3.2）：
//! - **`Pod` 扁平内存。** 没有指针、没有 `Vec`、没有 enum 判别式歧义。
//!   于是快照 = `memcpy`，哈希 = 对字节求哈希，分段哈希几乎免费（§3.5b）。
//! - **定容数组。** 不是 ECS（§12）：实体只有几十个，定容更简单且 blob 友好。
//! - **零隐式填充。** `bytemuck::Pod` 的 derive 会在编译期拒绝有填充的结构体，
//!   因为填充字节的内容未定义 → 会毒化哈希。这是机制，不是纪律。
//!
//! M2 范围：抛射物 + 地形密度场 + 虫子 + 回合 + 武器表。

use crate::fx::{Fx, Vec2};
use crate::rng::Rng;
use crate::rules::Rules;
use crate::terrain::Terrain;
use crate::turn::{Turn, TurnPhase, SETTLE_TICKS};
use crate::weapon::{Weapon, WeaponTable};
use crate::worm::{index_in_team, team_of, Worm, MAX_TEAMS, MAX_WORMS, WORMS_PER_TEAM};
use bytemuck::{Pod, Zeroable};

/// 世界尺寸（像素）。**地形的分辨率跟着它走**（`terrain::TW` / `TH`）。
///
/// §4.9 的 M1 复审结论（2026-11-01）：**不动，留到 M6**。Worms Armageddon
/// 是 1920×696，这个确实偏小 —— 但改它的成本已经被压到了这两行：
/// 所有代码都按常量写，`Rect` 的 `u16` 字段和 `visited` 位图的 64 对齐
/// 各有一条编译期断言守着（`terrain.rs`）。于是"现在改"和"画风定了再改"
/// 的差别只有一个 `golden::M0_HASH`，而后者那时才有信息。
pub const WORLD_W: i32 = 1024;
pub const WORLD_H: i32 = 512;

pub const MAX_PROJECTILES: usize = 256;

/// 单帧一个抛射物最多走多少子步。
///
/// **这是一道闸，不是一个优化**（OVERVIEW §4.3）。房间是单 goroutine，
/// 一个被加速到异常速度的抛射物会在一次 `sim_step` 里循环上万次、卡住整局。
/// 它是三道超时闸（§17.8）之外的一道微型闸。
pub const MAX_SUBSTEPS: u32 = 64;

/// `State` 尾部的预留块（§16.4）。
///
/// 它买到的是**两样**东西，说清楚：
///
/// 1. 往里挪一个字段时 `sim_state_size()` 不变，于是宿主的 arena 布局、
///    快照缓冲、内存池全都不用动。
/// 2. **它是对齐的缓冲池。** `State` 的对齐是 8（`Rng` 里的 `u64`），
///    所以总大小必须是 8 的倍数，否则 `Pod` derive 直接拒绝编译。
///    加一个 4 字节字段时从这里减 4 —— 而不是去重新推导整个布局
///    该怎么排。M2 加 `wind_max` 时就是这么干的（256 → 252）。
///
/// 它**买不到**的是哈希稳定 —— 字段偏移一变，golden 哈希就一定变。
/// 这不是缺陷：局中字段变了而哈希不变才是缺陷。
///
/// 和 `Worm::status`、`Turn::_reserved` 一样（那两处各用掉过一个字节），它从第一天就**在哈希里**，
/// 于是真正用上它的那天，12 格矩阵和分段哈希一行都不用改。
///
/// 水面拿走了 4 个字节，绳索第二版（钩点 + 绳长）又拿走了 12 个，钢梁每队用掉的
/// 根数（[`State::girders_used`]）再拿走 8 个。
pub const RESERVED_BYTES: usize = 164;

/// 摆虫子时在目标列两侧最多找多远（像素）。
///
/// 16 → 160（岛屿地图那天）：等分点落在两座岛之间的海面上时，16 像素找不到地，
/// 而找不到的后果是**这只虫子不上场**（`alive` 留 0）。放宽它不改变任何一张
/// 已经找得到地的图：搜索在第一个成功的位置就停。
pub const PLACE_SEARCH_PX: i32 = 160;

#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Projectile {
    pub pos: Vec2,
    pub vel: Vec2,
    /// 武器种类索引，查内容表。
    pub kind: u16,
    /// 0 = 空槽，1 = 存活。
    ///
    /// 用 `u16` 而不是 `bool`：`bool` 的 `Pod` 有陷阱 —— 字节值不是 0/1
    /// 就是 UB，而 `State` 的字节会被 `memcpy`、被网络传、被宿主预填。
    pub alive: u16,
    /// 剩余引信 tick。0 = 不定时。
    pub fuse: u32,
}

/// 字段顺序是按**对齐**排的，不是按可读性排的 —— `u64` 在最前面，
/// 于是整个结构体零隐式填充，`Pod` derive 才能通过。
///
/// `terrain` 放在最后是同一条规则的另一半：它的对齐是 1，排在
/// 对齐 4 的字段**前面**会在中间压出填充字节。
///
/// 加字段时注意：破坏零填充会导致编译失败而不是静默的哈希毒化。
/// 这正是我们想要的失败方式。
///
/// > ⚠️ **这个结构体有 530 KB，而它是 `Copy` 的**（`Pod` 要求 `Copy`）。
/// > 所以 `let a = *b;` 是一次 530 KB 的栈上拷贝，而 wasm 的默认栈只有 1 MB。
/// > 一切涉及 `State` 的地方都走 `&mut` 或 `Box`，包括 [`State::init`] ——
/// > 它刻意**不返回** `State`。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct State {
    pub rng: Rng,
    pub tick: u32,
    pub proj_count: u32,
    pub gravity: Fx,
    /// **当前**风力（px/tick²），每回合重抽。只作用于带 `W_WIND` 的武器。
    pub wind: Fx,
    /// 风力的绝对值上限。每回合在 `[-wind_max, +wind_max]` 里重抽一次
    /// （`turn::advance_turn`）—— 经典行为，而且它是 `rng` 的**唯一消费者**。
    pub wind_max: Fx,
    /// 瞄准相位的时限（tick）。**0 = 不限时**。
    ///
    /// 它是规则配置（§6.4 的 `RuleConfig`），所以来自 `SimSpec` 而不是
    /// 一个常量：本地热座不想要时钟，联机必须有时钟，而两者跑的是
    /// 同一份 sim。
    pub turn_ticks: u32,
    pub turn: Turn,
    /// 武器内容表。**在 `State` 里因此在哈希里** —— 理由见 `weapon.rs` 头注释
    /// （§11 的"静默分叉"因此变成第 0 tick 的响亮失败）。
    pub weapons: WeaponTable,
    /// 规则内容块（`crate::rules`）：全局手感参数。和武器表一起由
    /// [`State::load_default_content`] 写，在哈希里（`content` 那一段）。
    pub rules: Rules,
    /// 虫子。槽位是交错排的：队伍 = `slot % MAX_TEAMS`（`worm::team_of`）。
    pub worms: [Worm; MAX_WORMS],
    pub projectiles: [Projectile; MAX_PROJECTILES],
    /// 这张图有没有水（0 / 1）。由 [`State::load_map`] 按地图种子写，一局之内不变。
    /// 水面在哪是规则表的事（`Rules::water_y`），见 [`State::water_level`] ——
    /// 于是"先装地图还是先装内容"不影响结果（宿主的顺序是先图后内容）。
    ///
    /// 脚底到了这一行的虫子淹死（`DEATH_WATER`），飞到这一行的抛射物沉掉
    /// （`OutOfBounds`，`param = 1`）。经典那张图没有水 —— 它的地面一直实心到
    /// 世界底边，掉下去的走 `DEATH_VOID`。
    ///
    /// 它是从 [`RESERVED_BYTES`] 里拿的 4 个字节，紧挨在 `reserved` 前面：
    /// 没有水的图在这里是 0，于是那一段字节和以前一模一样，golden 哈希不动。
    pub water: i32,
    /// 绳索的钩点（像素，定点）—— 身体中心被拉向、绕着荡的那一个点。只在有虫子
    /// `flying == FLY_ROPE` 时有意义：钩住时写（`step.rs::fire_rope`），绳断（撞停、
    /// 松手、掉出世界）时清零。
    ///
    /// 第一版不需要它：直线拉近只要一个速度。第二版要荡，荡的每一步都要问
    /// "离钩点多远"，而这个点必须在 `State` 里 —— 它决定轨迹，而轨迹要进哈希。
    ///
    /// 和 `water` 一样是从 [`RESERVED_BYTES`] 里拿的，紧挨在 `reserved` 前面。
    pub rope_anchor: Vec2,
    /// 此刻的绳长（像素）：身体中心离钩点最远这么远。**0 = 绳还在收**（没按方向键，
    /// 虫子被直直拉向钩点，第一版的路）；按住方向键的第一 tick 把它定在那一刻的距离上，
    /// 松开方向键清零。
    pub rope_len: Fx,
    /// 每队这一局已经铺了几根钢梁。所有钢梁武器共用一个池：一局里每队能铺几根写在
    /// 钢梁的 `fuse` 里（[`crate::weapon::W_GIRDER`]，0 = 不限；两把钢梁必须一样），
    /// 这边记用掉的。铺下一根时加一（`step.rs::fire_girder`），用完了再开火和出界、
    /// 压到虫子一样：不铺、回合不消耗。
    ///
    /// 和 `rope_anchor` 一样是从 [`RESERVED_BYTES`] 里拿的，紧挨在 `reserved` 前面。
    pub girders_used: [u16; MAX_TEAMS],
    /// 见 [`RESERVED_BYTES`]。恒为 0。
    pub reserved: [u8; RESERVED_BYTES],
    /// 地形密度场 —— 唯一真相（§4.1）。512 KB，占 `State` 的 98.7%。
    pub terrain: Terrain,
}

// ── 编译期断言 ──────────────────────────────────────────────────

/// 小端序前提（OVERVIEW §5.4「前提：小端序，并且要在编译期断言」）。
/// 所有目标平台（x86_64 / arm64 / wasm32）都是小端，但这条必须是断言，
/// 不是假设 —— `State` 的字节会直接上网络、进哈希。
const _: () = assert!(cfg!(target_endian = "little"));

/// 零隐式填充的直接验证：各字段大小之和 == 结构体大小。
/// `Pod` derive 已经保证了这件事，这条是给人看的二次确认。
const _: () = assert!(
    core::mem::size_of::<State>()
        == core::mem::size_of::<Rng>()
            + 4 * 6
            + core::mem::size_of::<Turn>()
            + core::mem::size_of::<WeaponTable>()
            + core::mem::size_of::<Rules>()
            + core::mem::size_of::<Worm>() * MAX_WORMS
            + core::mem::size_of::<Projectile>() * MAX_PROJECTILES
            // water
            + 4
            // rope_anchor + rope_len
            + core::mem::size_of::<Vec2>()
            + 4
            // girders_used
            + 2 * MAX_TEAMS
            + RESERVED_BYTES
            + core::mem::size_of::<Terrain>()
);
const _: () = assert!(core::mem::size_of::<Projectile>() == 24);
const _: () = assert!(core::mem::size_of::<State>() == 531_504);

impl State {
    /// **就地**从开局契约初始化。纯函数：同样的 spec 永远得到同样的字节。
    ///
    /// ## 为什么不返回 `State`
    ///
    /// 它有 530 KB。按值返回会在栈上造一份临时拷贝，而 wasm 的默认栈是 1 MB。
    /// 宿主按 `sim_state_size()` 分配好内存，这个函数往里写 —— 这也正是
    /// `sim_init` 的形状（§3.1），所以三个宿主和测试走的是同一条路径。
    ///
    /// ## 每一个字段都要写
    ///
    /// `State` 的内存来自宿主，里面可以是任何字节（上一局的残留、堆里的垃圾）。
    /// 漏写一个字段 = 开局状态依赖宿主，而那正是
    /// `tests/determinism.rs::init_is_independent_of_prior_contents` 要抓的东西。
    pub fn init(&mut self, spec: &SimSpec) {
        self.rng = Rng::new(spec.seed);
        self.tick = 0;
        self.proj_count = 0;
        self.gravity = spec.gravity;
        self.wind = Fx::ZERO;
        self.wind_max = spec.wind_max;
        self.turn_ticks = spec.turn_ticks;
        // 开局状态**刻意**不是 `Aiming`：见 `turn::advance_turn` 的注释 ——
        // 第一次 `sim_step` 会从这里落进换手逻辑，于是"开局"和"换手"
        // 走同一条路径，而不是两条。
        self.turn = Turn {
            phase_ticks: SETTLE_TICKS,
            index: 0,
            aim: 0,
            power: 0,
            worm: (MAX_WORMS - 1) as u8,
            phase: TurnPhase::Settling as u8,
            weapon: 0,
            fired: 0,
            walk: 0,
            rope_used: 0,
            _reserved: [0; 2],
        };
        self.weapons.clear();
        for w in self.worms.iter_mut() {
            *w = Worm::default();
        }
        for p in self.projectiles.iter_mut() {
            *p = Projectile::default();
        }
        self.water = 0;
        self.rope_anchor = Vec2::ZERO;
        self.rope_len = Fx::ZERO;
        self.girders_used = [0; MAX_TEAMS];
        self.rules = Rules::zeroed();
        self.reserved = [0; RESERVED_BYTES];
        // 清成空气，不是铺一张地图：地形生成在确定性边界之外（§4.8），
        // `sim_init` 不生成地形。场景或宿主负责铺图。
        self.terrain.clear();
    }

    /// 按 `spec` 把虫子摆到地表上。返回真正摆下去的只数。
    ///
    /// **必须在铺好地形之后调**：它读 `Terrain::surface_y`，在全空气的
    /// 地形上一只也摆不下去（返回 0，不 panic）。
    ///
    /// ## 为什么它不在 `init` 里
    ///
    /// 因为 `init` 只认 `SimSpec`，而摆虫子要认地形 —— 而地形在
    /// 确定性边界之外（§4.8：它由场景/宿主铺）。把两件事合在一起会迫使
    /// `init` 要么生成地形，要么接受一个"地形已经在那儿了"的隐含前提。
    ///
    /// ## 为什么是均匀列距，不是随机
    ///
    /// 随机摆位要吃 `rng`，于是"换一张地图"会改变**之后所有**随机数 ——
    /// 一个很难调试的耦合。经典游戏确实是随机摆位，那是以后的事；
    /// 真要做的时候它该走一个独立的 `Rng`（`Rng::new(spec.seed ^ K)`），
    /// 不该动主序列。
    /// 铺一张图（地形 + 水面）。地图的种类在种子的最高字节里
    /// （[`crate::terrain::MapKind`]），于是 `map_seed` 仍然完整地决定一张图，
    /// 开局契约和录像头一个字节都不用改。
    pub fn load_map(&mut self, seed: u64) {
        self.water = self.terrain.fill_map(seed) as i32;
    }

    /// 装默认内容：武器表 + 规则表。宿主的 `sim_load_default_weapons` 走的就是它
    /// —— "装内容"是一步，不是两步，于是不存在"装了武器忘了装规则"的那种开局。
    pub fn load_default_content(&mut self) {
        let c = crate::content::Content::default_content();
        self.weapons = c.weapons;
        self.rules = c.rules;
    }

    /// 水面（像素 y），0 = 没有水。
    pub fn water_level(&self) -> i32 {
        if self.water != 0 {
            self.rules.water_y
        } else {
            0
        }
    }

    /// 这支队伍（`team_of` 的结果）还铺不铺得下钢梁 `w`：每队一局 `w.fuse` 根
    /// （[`crate::weapon::W_GIRDER`]；0 = 不限），已经用掉的记在 [`State::girders_used`]。
    pub fn has_girder_left(&self, team: u8, w: Weapon) -> bool {
        w.fuse == 0 || self.girders_used[team as usize] < w.fuse
    }

    pub fn place_worms(&mut self, spec: &SimSpec) -> u32 {
        let teams = (spec.teams as usize).min(MAX_TEAMS);
        let per_team = (spec.worms_per_team as usize).min(WORMS_PER_TEAM);
        let total = teams * per_team;
        if total == 0 {
            return 0;
        }

        let hp = if spec.worm_hp == 0 { 1 } else { spec.worm_hp };
        let mut k = 0usize;
        let mut placed = 0u32;

        for slot in 0..MAX_WORMS {
            if (team_of(slot) as usize) >= teams || (index_in_team(slot) as usize) >= per_team {
                continue;
            }
            // 第 k 只占 [0, W] 上的第 k+1 个等分点 —— 两端各留半格，
            // 于是没有虫子贴在边界上（贴边的虫子会被 `fits_at` 判死）。
            let x0 = (WORLD_W as usize * (k + 1) / (total + 1)) as i32;
            k += 1;

            // 这一列放不下就往两边找，**先左后右**（顺序要定，不然
            // 两个平台可能把虫子摆在不同的像素上）。16 像素大约两个身位；
            // 还是找不到就**放弃这个槽位**（`alive` 留 0），不堆到别处：
            // 两只虫子重叠会让"打中谁"变成一个和槽位顺序耦合的谜。
            let mut dx = 0;
            while dx <= PLACE_SEARCH_PX && self.worms[slot].alive == 0 {
                if !self.worms[slot].place(&self.terrain, &self.rules, x0 - dx, hp) {
                    self.worms[slot].place(&self.terrain, &self.rules, x0 + dx, hp);
                }
                dx += 1;
            }
            if self.worms[slot].alive == 0 {
                continue;
            }
            placed += 1;

            // 朝向场中心：默认瞄准角跟着朝向走（`turn::advance_turn`），
            // 于是开局每只虫子都瞄着对面，而不是瞄着墙。
            self.worms[slot].facing = if self.worms[slot].x as i32 * 2 < WORLD_W {
                1
            } else {
                -1
            };
        }

        placed
    }

    /// 找一个空槽。**行优先、取第一个空位**，不是随机也不是环形 ——
    /// 分配顺序必须是确定的（§4.7 槽位耗尽规则的同一条原则）。
    ///
    /// 满了返回 `None`，调用方负责定义满了怎么办。
    pub fn alloc_projectile(&mut self) -> Option<usize> {
        for (i, p) in self.projectiles.iter().enumerate() {
            if p.alive == 0 {
                return Some(i);
            }
        }
        None
    }

    pub fn spawn_projectile(&mut self, pos: Vec2, vel: Vec2, kind: u16, fuse: u32) -> bool {
        match self.alloc_projectile() {
            Some(i) => {
                self.projectiles[i] = Projectile {
                    pos,
                    vel,
                    kind,
                    alive: 1,
                    fuse,
                };
                self.proj_count += 1;
                true
            }
            // 槽位耗尽 = 静默丢弃。规则写下来了，所以两边一致（§4.7）。
            None => false,
        }
    }
}

/// 开局契约里 sim 需要的那一部分。
///
/// 对应 Go 侧的 `BattleSpec`（§6.4），但**只含影响模拟的字段** ——
/// 昵称、皮肤之类不进这里，它们是表现层的。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct SimSpec {
    pub seed: u64,
    pub gravity: Fx,
    /// 风力上限，见 [`State::wind_max`]。0 = 永远无风。
    pub wind_max: Fx,
    /// 瞄准相位时限（tick）。0 = 不限时。见 [`State::turn_ticks`]。
    pub turn_ticks: u32,
    /// 队伍数，上限 [`MAX_TEAMS`]（超了就**截断**，不报错 —— §5.4）。
    pub teams: u8,
    /// 每队虫子数，上限 [`WORMS_PER_TEAM`]。
    pub worms_per_team: u8,
    /// 每只虫子的初始生命。0 会被当成 1（一只 0 血的虫子是一只已经死了
    /// 但还站着的虫子 —— 那是一个状态机里不存在的状态）。
    pub worm_hp: u16,
}

/// 24 字节。M1 时是 16 —— 这个数字在 FFI（`sim_spec_size`）和 Go 宿主里
/// 各有一份依赖，所以它是一条断言，不是一个注释。
const _: () = assert!(core::mem::size_of::<SimSpec>() == 24);

impl SimSpec {
    /// M0/M2 场景的默认参数。
    ///
    /// 重力 0.15 px/tick²，风力上限 ±0.03，两队各 4 只，100 血，30 秒回合。
    ///
    /// ## 重力为什么从 0.08 变成 0.15
    ///
    /// 因为 M2 给了武器一个真实的初速上限，于是"满力度能打多远"第一次
    /// 有了意义：45° 的射程是 `v²/g`。0.08 配上 10 px/tick 的火箭筒是
    /// 1250 像素 —— 比整张地图还宽，也就是说**满力度永远出界**。
    /// 0.15 把它压到 666 像素，大约三分之二张图。
    ///
    /// 这两个数是一起定的（`WeaponTable::m2_default` 的 `max_power`），
    /// 单独调任何一个都会毁掉手感。这就是它们都该在内容表里的理由（§11）。
    pub const fn m0_default(seed: u64) -> SimSpec {
        SimSpec {
            seed,
            gravity: Fx::ratio(15, 100),
            wind_max: Fx::ratio(3, 100),
            // 30 秒。**不是 0（不限时）**：不限时的话一个什么输入都不发的
            // 跑法会永远停在第一个回合，而那正是 10 000 tick 那一跑
            // 在做的事 —— 它要能跨过回合边界。
            turn_ticks: 1800,
            teams: 2,
            worms_per_team: 4,
            worm_hp: 100,
        }
    }
}
