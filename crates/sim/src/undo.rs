//! `UndoLog` —— 投机模拟的撤销日志（OVERVIEW §8.2 ③，ARCHITECTURE §5.5）。
//!
//! 一句话：**把 sim 往前推几步，然后逐字节退回原样。**
//!
//! 消费者**只有一个**：bot 的 rollout 搜索（`crates/bot`，§8.5）。一次搜索
//! 试几百个候选，每个候选都要「从当前局面往前跑 N tick，看结果，退回来」。
//!
//! 这里原来写的是「两个消费者」，第二个是客户端预测。那一条在 M4.5 第二刀
//! 被从路线图里**删掉了，不是推迟**（OVERVIEW §12）：锁步里能预测的只有
//! 自己的输入，而回合制里那部分由 `sim-dev` 的输入合成缓冲 + 表现层解决。
//! **投机是搜索的机制，不是网络的机制。**
//!
//! ## 为什么不直接 `memcpy` 整个 `State`
//!
//! 因为 `State` 有 531,248 字节，而 rollout 要来回拷两次。这个日志把
//! 「来回 1 MB」换成「6,960 字节 + 真正被挖过的那几块瓦片」。
//!
//! **省的是时间，不是内存** —— 这块缓冲本身就有 531 KB，每个 rollout
//! worker 一份。这句话必须写在最前面，因为「那你不如直接拷 State」
//! 是第一个会被问到的问题。
//!
//! ## 为什么缓冲归宿主所有
//!
//! 文档里原来的草图是 `sim_begin_speculation(state: *mut u8)` ——
//! 没有缓冲参数。那实现不了：
//!
//! - 日志**不能住在 `State` 里**。那会改 `sim_state_size()`、改
//!   `golden::M0_HASH`、改快照路径，并且直接打穿 `statebytes` 那道
//!   逐字节的跨语言闸。
//! - `sim` 里**不许有全局变量**。`tests/rejoin.rs` 和 `wazero-ffi` 的
//!   `rejoin` 那一行存在的全部目的就是抓它。
//!
//! 所以它走 [`crate::scratch::Scratch`] 那条路：宿主按 `sim_undo_size()`
//! 分配一次，每次调用借给 sim，sim 不持有。
//!
//! ## 为什么是写时复制的瓦片，不是 `(index, old_value)` 列表
//!
//! 文档里写的是逐格记 `(index, old_value)`。不采用，理由是**容量**：
//! 一个列表有上限，上限意味着一条「日志满了」的错误路径 —— 而那条路径在
//! 正常运行里永远不执行，于是它写对了和写错了长得一模一样。
//!
//! 瓦片方案的最坏情况**恰好退化成一次全量拷贝**，永远不会溢出，
//! 于是没有那条路径。
//!
//! ## 为什么头部无条件整块拷贝
//!
//! `State` = 6,960 字节的非地形头 + 524,288 字节的地形，地形占 98.7%。
//! 头部一次 memcpy 就覆盖了虫子、抛射物、回合、`rng`、武器表、`reserved`
//! 的**每一次**写入 —— 一个钩子都不用加。ARCHITECTURE §5.5 说要在
//! 「爆炸写网格」和「实体字段写入」两处加钩子，实际上只需要前一处。
//!
//! 「`terrain` 是 `State` 的最后一个字段」这条前提由
//! `tests/speculation.rs::terrain_is_the_tail_of_state` 从外面钉住。
//!
//! ## 不支持嵌套
//!
//! `begin` 时已经 active = 一次响亮的拒绝（返回 `false`）。树搜索的做法是
//! **从回滚后的根节点重新 `begin`**，不是套娃。嵌套要引入一个栈深度上限,
//! 又是一条正常运行里永不执行的错误路径。
//!
//! `rollback` 和 [`UndoLog::end`] 都**结束**这一次投机：下一次要再 `begin`。

use crate::state::State;
use crate::terrain::{Rect, Terrain, TH, TW};
use bytemuck::{Pod, Zeroable};

/// 瓦片边长（格）。
///
/// 64 的来历是算的，不是试的：地形切成 `16 × 8 = 128` 块，正好等于
/// 两个 `u64` 的位数，于是脏位图是两个字、没有零头。一块瓦片 4 KB，
/// 而一发火箭的脏矩形是 `(2 * blast_r + 1)²` —— 几十格宽，落在一到四块
/// 瓦片里。再小的瓦片省不了多少（位图变长、循环变多），再大就开始拷
/// 大片没碰过的地形。
pub const TILE: usize = 64;

pub const TILES_X: usize = TW / TILE;
pub const TILES_Y: usize = TH / TILE;
pub const TILE_COUNT: usize = TILES_X * TILES_Y;
/// 脏位图的 `u64` 字数。
pub const TILE_WORDS: usize = TILE_COUNT / 64;

const _: () = assert!(TW.is_multiple_of(TILE));
const _: () = assert!(TH.is_multiple_of(TILE));
const _: () = assert!(TILE_COUNT.is_multiple_of(64));
const _: () = assert!(TILE_COUNT == 128);

/// `State` 里**地形之前**的那一段有多少字节。
///
/// 不是手抄的 6,960：从两个 `size_of` 减出来，于是给 `State` 加字段时
/// 它自己跟着走。
pub const HEAD_BYTES: usize = core::mem::size_of::<State>() - core::mem::size_of::<Terrain>();

const _: () = assert!(HEAD_BYTES == 7_216);

/// 投机期间的撤销日志。**宿主分配，sim 不持有**（见模块头注释）。
///
/// 字段顺序：对齐 8 的那几个放最前面。理由不是美观 —— 把
/// `dirty: [u64; _]` 排在 `head: [u8; HEAD_BYTES]` **后面**的话，
/// 零隐式填充就取决于 `HEAD_BYTES` 是不是 8 的倍数，于是将来有人给
/// `State` 加一个 4 字节字段时，`Pod` derive 的报错会出现在一个和他的
/// 改动毫无关系的文件里。
#[repr(C)]
#[derive(Copy, Clone, Pod, Zeroable)]
pub struct UndoLog {
    /// 哪些瓦片已经存进 `shadow` 了。
    dirty: [u64; TILE_WORDS],
    /// 0 = 没在投机，1 = 投机中。
    ///
    /// 用 `u32` 而不是 `bool`：`bool` 的 `Pod` 有陷阱 —— 字节值不是 0/1
    /// 就是 UB，而这块缓冲的字节来自宿主（可以是上一局的残留、堆里的垃圾）。
    /// 和 `Projectile::alive` 同一条理由。
    active: u32,
    /// 本次投机到目前为止存下了几块瓦片。**这是给宿主量开销用的**
    /// （`sim_undo_tiles_saved`），不进任何断言 —— 没量过的数不写进判据。
    tiles_saved: u32,
    /// `State` 里地形之前的那一段，`begin` 时无条件整块拷过来。
    head: [u8; HEAD_BYTES],
    /// 地形的影子，**和 `Terrain::cells` 同样索引**。只有置了脏位的那几块
    /// 瓦片里的字节是有意义的。
    shadow: [u8; TW * TH],
}

const _: () = assert!(core::mem::size_of::<UndoLog>() == TILE_WORDS * 8 + 8 + HEAD_BYTES + TW * TH);
/// 531,272 字节 —— 比 `State` 多 24（位图 + 两个计数器）。
const _: () = assert!(core::mem::size_of::<UndoLog>() == 531_528);

impl core::fmt::Debug for UndoLog {
    /// 手写而不是 derive：derive 会打印 531 KB。
    /// 调试时想看的是「在投机吗、存了多少」，不是全部内容。
    fn fmt(&self, f: &mut core::fmt::Formatter<'_>) -> core::fmt::Result {
        f.debug_struct("UndoLog")
            .field("active", &self.active)
            .field("tiles_saved", &self.tiles_saved)
            .field("tiles", &TILE_COUNT)
            .finish_non_exhaustive()
    }
}

/// `State` 里地形之前的那一段字节。
#[inline]
fn head_of(s: &State) -> &[u8] {
    &bytemuck::bytes_of(s)[..HEAD_BYTES]
}

impl UndoLog {
    /// 开始一次投机。已经在投机中时返回 `false` 且**一个字节都不改**。
    ///
    /// 做的事只有一件：把 `State` 的非地形头整块拷下来。地形是**懒**存的
    /// —— 第一次有人挖到某块瓦片才存那一块。
    pub fn begin(&mut self, s: &State) -> bool {
        if self.active != 0 {
            return false;
        }
        self.head.copy_from_slice(head_of(s));
        for w in self.dirty.iter_mut() {
            *w = 0;
        }
        self.tiles_saved = 0;
        self.active = 1;
        true
    }

    /// 回滚：把 `State` 还原成 `begin` 那一刻的字节，并结束这次投机。
    ///
    /// 没在投机中时返回 `false` 且**一个字节都不改** —— 一次
    /// 「忘了 begin」不许静默地把 `State` 写成上一次投机的残留。
    pub fn rollback(&mut self, s: &mut State) -> bool {
        if self.active == 0 {
            return false;
        }
        // 地形先还原，再还原头部 —— 两者互不相干，顺序不影响结果。
        // 固定下来只是为了「结果和顺序无关」这件事不需要读者去验证。
        for tile in 0..TILE_COUNT {
            if !self.is_tile_dirty(tile) {
                continue;
            }
            for row in tile_rows(tile) {
                s.terrain.cells[row.clone()].copy_from_slice(&self.shadow[row]);
            }
        }
        bytemuck::bytes_of_mut(s)[..HEAD_BYTES].copy_from_slice(&self.head);

        self.active = 0;
        self.tiles_saved = 0;
        for w in self.dirty.iter_mut() {
            *w = 0;
        }
        true
    }

    /// 提交：这次投机的结果留在 `State` 里，日志作废。
    ///
    /// 没在投机中时返回 `false`。
    ///
    /// 它存在不是为了「有一个对称的 API」，是为了那道配对验证的闸：
    /// 把 `rollback` 换成 `end`，同一跑**必须**得到不同的哈希。否则
    /// 「回滚之后哈希没变」可能只是因为投机段其实什么都没做
    /// （`tests/speculation.rs::removing_the_rollback_diverges`）。
    pub fn end(&mut self) -> bool {
        if self.active == 0 {
            return false;
        }
        self.active = 0;
        self.tiles_saved = 0;
        for w in self.dirty.iter_mut() {
            *w = 0;
        }
        true
    }

    #[inline]
    pub fn is_active(&self) -> bool {
        self.active != 0
    }

    /// 本次投机存下了几块瓦片。乘以 `TILE * TILE` 就是拷贝的字节数。
    #[inline]
    pub fn tiles_saved(&self) -> u32 {
        self.tiles_saved
    }

    #[inline]
    pub fn is_tile_dirty(&self, tile: usize) -> bool {
        (self.dirty[tile >> 6] >> (tile & 63)) & 1 != 0
    }

    /// 某个格子所属的瓦片存下来了吗。
    /// `tests/speculation.rs` 用它判断「真实 diff 落在脏瓦片里」。
    #[inline]
    pub fn covers_cell(&self, x: i32, y: i32) -> bool {
        if x < 0 || y < 0 || x >= TW as i32 || y >= TH as i32 {
            return false;
        }
        self.is_tile_dirty(tile_of(x as usize, y as usize))
    }

    /// 在改动 `rect` 之前，把它压到的每一块**还没存过**的瓦片整块存下来。
    ///
    /// 调用点在 [`Terrain::carve_circle`] 的逐格循环**之前**，一次调用
    /// 覆盖整个脏矩形。于是：
    ///
    /// - 关掉投机时，那个逐格循环里**压根没有新代码** ——「零开销」
    ///   不是一句承诺，是一个结构事实；
    /// - 开着投机时，一次爆炸只有一次瓦片检查，不是每格一次。
    ///
    /// 没在投机中（或者 `rect` 是空的）时什么都不做。
    pub fn save_rect(&mut self, cells: &[u8], rect: Rect) {
        if self.active == 0 || rect.is_empty() {
            return;
        }
        let tx0 = rect.x0 as usize / TILE;
        let tx1 = (rect.x1 as usize - 1) / TILE;
        let ty0 = rect.y0 as usize / TILE;
        let ty1 = (rect.y1 as usize - 1) / TILE;

        for ty in ty0..=ty1 {
            for tx in tx0..=tx1 {
                let tile = ty * TILES_X + tx;
                if self.is_tile_dirty(tile) {
                    continue;
                }
                for row in tile_rows(tile) {
                    self.shadow[row.clone()].copy_from_slice(&cells[row]);
                }
                self.dirty[tile >> 6] |= 1u64 << (tile & 63);
                self.tiles_saved += 1;
            }
        }
    }
}

/// `(x, y)` 属于哪一块瓦片。
#[inline]
pub fn tile_of(x: usize, y: usize) -> usize {
    (y / TILE) * TILES_X + x / TILE
}

/// 一块瓦片在行优先一维数组里占的那 `TILE` 段区间。
///
/// `cells` 和 `shadow` 的索引**完全一致**，所以同一个区间同时是源和目标。
/// 一份实现，于是「存」和「还原」不可能用上不同的几何。
#[inline]
fn tile_rows(tile: usize) -> impl Iterator<Item = core::ops::Range<usize>> {
    let tx = tile % TILES_X;
    let ty = tile / TILES_X;
    (0..TILE).map(move |row| {
        let start = (ty * TILE + row) * TW + tx * TILE;
        start..start + TILE
    })
}

// ── 转发句柄 ────────────────────────────────────────────────────

/// `sim_step` 内部一路往下传的东西。
///
/// 两个变体而不是 `Option<&mut UndoLog>` 是为了名字：`Undo::Off` 在
/// `carve_circle` 的调用点上读作「这里不记日志」，而 `None` 读作
/// 「这里没有日志」—— 后者会被误解成「这里不能记日志」。
#[derive(Debug)]
pub enum Undo<'a> {
    Off,
    On(&'a mut UndoLog),
}

impl Undo<'_> {
    /// 见 [`UndoLog::save_rect`]。`Off` 时是空函数体。
    #[inline]
    pub fn save_rect(&mut self, cells: &[u8], rect: Rect) {
        if let Undo::On(log) = self {
            log.save_rect(cells, rect);
        }
    }
}
