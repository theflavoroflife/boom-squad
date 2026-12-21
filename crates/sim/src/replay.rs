//! 录像容器 `.wrpl` —— 一局游戏在磁盘上的样子（OVERVIEW §10、§12）。
//!
//! ```text
//! 录像 = { 开局契约, 地图种子, 内容指纹, 输入帧序列, 期望答案, 可选内容块, 可选"戴着什么"块 }
//! 一局 20 分钟（72 000 tick）≈ 几 KB
//! ```
//!
//! ## 它为什么在 `sim` 里，而且不做 I/O
//!
//! 文件读写在宿主侧（Go 的 `os.WriteFile`、C# 的 `File`、将来是对象存储）。
//! 这里只有**布局和判据**：头部长什么样、一份录像合法的条件是什么、
//! 放出来对不对。理由和 §3.5 的 golden 场景同一条 ——
//!
//! > 每个宿主自己写一遍"录像合法吗"，就会有一个宿主漏掉某一条，
//! > 而它漏掉的那一条正是出事那天要用的。
//!
//! 所以 `sim` 里零 I/O：`no_std` 连 `File` 这个符号都没有。
//!
//! ## 这份录像是**自证的**
//!
//! 头部除了输入，还带着三个**跑完之后应该得到的数**：
//! [`ReplayHeader::content_hash`]、[`ReplayHeader::terrain_hash`]、
//! [`ReplayHeader::expected_hash`]。于是 [`replay`] 不是"播一遍"，
//! 而是一道闸：放完不对就告诉你**哪一层**不对。
//!
//! | 哪个数不对 | 诊断 |
//! |---|---|
//! | `content_hash` | 武器表变了 —— 这局用的数值和录的时候不是一套（§11） |
//! | `terrain_hash` | 地图生成变了 —— 同一个种子铺出了另一张图 |
//! | `expected_hash` | 内容一样、输入一样，**物理变了** |
//!
//! 三条是分开的，因为它们的处理方式完全不同：前两条是"内容版本不对，
//! 别放了"，第三条是"行为回归，去看 diff"。只钉最终哈希的话，三件事
//! 会挤成同一个"哈希不符"，而那是一个不指向任何地方的诊断。
//!
//! ## 容器版本和 sim 版本是两件事
//!
//! [`FORMAT_VER`] 用内建内容，[`FORMAT_WITH_CONTENT`] 在帧后存完整内容块，
//! [`FORMAT_WITH_WORN`] 再在那之后存一块"每个席位开局那刻戴着什么"（[`WornBlock`]）——
//! 它只是给人看的元数据，不参与模拟；放在容器里是为了让一份录像自己就能画出那一局的帽子。
//! [`ReplayHeader::abi_version`] 管的是 sim 的协议版本
//! （[`crate::SIM_VERSION`]），每次发布都可能动，靠**版本归档**解决
//! （§16.1：播放器加载录像声明的那个版本的 wasm，**永远不写迁移代码**）。
//!
//! 这就是 §9 那条"protobuf 也解决不了录像"的结论：格式宽容让新代码
//! 能**解析**旧录像，但你用 v2 的物理跑 v1 的输入，播出来的不是当时那一局。
//! 所以这里刻意**不宽容** —— `abi_version` 不等就拒绝放，不尝试。

use bytemuck::{Pod, Zeroable};

use crate::content::Content;
use crate::event::EventSink;
use crate::hash;
use crate::input::InputFrame;
use crate::scratch::Scratch;
use crate::state::{SimSpec, State};
use crate::step::sim_step;

/// 文件头四个字节。`WRPL` = **W**orms **R**e**PL**ay。
pub const MAGIC: [u8; 4] = *b"WRPL";

/// 容器版本 1：头部 + 输入帧，播放时加载内建内容。
pub const FORMAT_VER: u16 = 1;

/// 容器版本 2：版本 1 的布局，帧后附一份完整的 [`Content`]。
pub const FORMAT_WITH_CONTENT: u16 = 2;

/// 容器版本 3：版本 2 的布局，内容块之后再附一块 [`WornBlock`]（每个席位戴着什么）。
///
/// 那一块的长度写在头部 [`ReplayHeader::_reserved`] 的前两个字节里（[`ReplayHeader::worn_len`]），
/// 读者才能从文件末尾把它切下来；块本身也是自描述的，切下来的那块要用 [`WornBlock::parse`] 再验一遍。
pub const FORMAT_WITH_WORN: u16 = 3;

/// 一块 [`WornBlock`] 里最多的席位数。
pub const MAX_WORN_SEATS: usize = 8;
/// 一个席位最多戴几件。
pub const MAX_WORN_IDS: usize = 8;
/// 一个装饰物 id 最长几个字节（和 apid 的 `worn=` 同一个上限）。
pub const MAX_WORN_ID_LEN: usize = 32;

/// 头部字节数。宿主按它定位第一帧。
pub const HEADER_BYTES: usize = 128;

/// 一帧输入的字节数。宿主遍历帧数组的步长。
pub const FRAME_BYTES: usize = core::mem::size_of::<InputFrame>();

/// 一份 `n` 帧的版本 1 录像有多少字节。版本 2 在此基础上附一份内容块。
///
/// 宿主**不该自己算** `128 + 20 * n`：那两个常量在它那边各是一份手抄，
/// 而算错的症状是读到最后一帧时少 20 个字节 —— 一局少放一次开火，
/// 哈希不符，而诊断指向物理。
pub const fn file_bytes(frame_count: u32) -> usize {
    HEADER_BYTES + FRAME_BYTES * frame_count as usize
}

// ── 头部 ────────────────────────────────────────────────────────

/// 一份录像的头部。**128 字节，零隐式填充**（`Pod` derive 保证）。
///
/// 字段顺序按对齐排，不按可读性排 —— 除了 [`magic`](Self::magic)：
/// 它必须在偏移 0，否则 `hexdump` 和 `file(1)` 认不出这是什么东西。
///
/// ## 为什么没有单独的 `seed` 字段
///
/// 草图里有（§9.3 的 `ReplayHeader`），这里没有：种子在
/// [`spec`](Self::spec) 里。整块开局契约（24 字节）比单独一个种子更对 ——
/// 重力、风力上限、回合时限、队伍数、每队虫子数、初始血量**全都影响模拟**。
/// 只记种子的录像在改过默认重力的那天会播出另一局，而头部看起来完好无损。
///
/// 一个字段两个来源就是 §4.1 那条规矩要禁的东西，所以 `seed` 只在
/// `spec.seed` 这一处。
#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct ReplayHeader {
    /// 必须是 [`MAGIC`]。
    pub magic: [u8; 4],
    /// [`FORMAT_VER`] 或 [`FORMAT_WITH_CONTENT`]。
    pub format_ver: u16,
    pub _pad0: u16,
    /// 录的时候那个 sim 的 [`crate::SIM_VERSION`]。不等就拒绝放。
    pub abi_version: u32,
    /// [`InputFrame`] 的条数。必须和传进来的切片长度一致。
    pub frame_count: u32,
    /// 这一局跑到第几 tick（不含）。
    pub tick_count: u32,
    pub _pad1: u32,
    /// 铺地图用的种子（`Terrain::fill_test_map`）。
    ///
    /// 和 `spec.seed` 分开：地形生成在确定性边界**之外**（§4.8），
    /// 真实地图是手绘 PNG 烘成的密度场，到时候这个字段会变成一个
    /// 内容标识而不是一个种子。
    pub map_seed: u64,
    /// 开局之后"武器表"那一段的哈希 = 内容指纹（§11 的 `content_hash`）。
    pub content_hash: u64,
    /// 开局之后"地形"那一段的哈希。
    pub terrain_hash: u64,
    /// 跑满 `tick_count` 之后 [`hash::hash_state`] 应该给出的数。
    pub expected_hash: u64,
    /// 开局契约。整块存，不拆（见结构体文档）。
    pub spec: SimSpec,
    /// sim 的语义版本字符串，定长 16 字节（草图里的 `"1.2.3"`）。
    ///
    /// **现在是全零，而这不是忘了填。** §16.1 那套版本归档
    /// （播放器按这个字符串加载对应那份 wasm）还不存在，所以没有东西
    /// 可填 —— 填一个假的 `"0.1.0"` 会让人以为归档已经在了。
    /// 现在唯一真的版本闸是 [`abi_version`](Self::abi_version)。
    pub sim_semver: [u8; 16],
    /// 预留。头部总长不变地加字段就从这里取（§9 的"三种扩展情况"第二行）。
    /// 前两个字节已经用掉了：版本 3 的 [`worn_len`](Self::worn_len)（u16，小端）；其余仍是零。
    pub _reserved: [u8; 32],
}

impl ReplayHeader {
    /// 版本 3 末尾那一块（[`WornBlock`]）有多少字节；别的版本是 0。
    pub fn worn_len(&self) -> usize {
        u16::from_le_bytes([self._reserved[0], self._reserved[1]]) as usize
    }
}

const _: () = assert!(core::mem::size_of::<ReplayHeader>() == HEADER_BYTES);
/// 对齐必须是 8：宿主把头部放在自己缓冲的某个偏移上，而
/// `sim_replay_*` 那几个 FFI 会把那个地址当 `*const ReplayHeader` 解。
const _: () = assert!(core::mem::align_of::<ReplayHeader>() == 8);

/// 哈希分段的下标**按名字查**，不写死。
///
/// 写死 `2` 和 `6` 能跑，但 `hash::SEGMENT_NAMES` 重排的那天，
/// `content_hash` 会开始装着地形的哈希 —— 两边都是合法的 u64，
/// 每条检查都通过，只有诊断是反的。改名或删段现在是**编译失败**。
const fn segment(name: &str) -> usize {
    let mut i = 0;
    while i < hash::SEGMENTS {
        if str_eq(hash::SEGMENT_NAMES[i], name) {
            return i;
        }
        i += 1;
    }
    panic!("hash::SEGMENT_NAMES 里没有这个分段 —— 是不是改了名字？")
}

const fn str_eq(a: &str, b: &str) -> bool {
    let (a, b) = (a.as_bytes(), b.as_bytes());
    if a.len() != b.len() {
        return false;
    }
    let mut i = 0;
    while i < a.len() {
        if a[i] != b[i] {
            return false;
        }
        i += 1;
    }
    true
}

/// 内容指纹取自哪一段。
pub const SEG_CONTENT: usize = segment("content");
/// 地形指纹取自哪一段。
pub const SEG_TERRAIN: usize = segment("terrain");

// ── "戴着什么"那一块（版本 3） ──────────────────────────────────

/// 版本 3 末尾那一块：每个席位开局那刻戴着的装饰物 id。
///
/// 布局（全是无符号单字节长度 + UTF-8 字节）：
///
/// ```text
/// u8 seats | 每席：u8 n | 每件：u8 len | len 字节
/// ```
///
/// 它**自描述**：不用头部里那个长度也能从头读到尾，所以读到末尾还剩字节、或者没读完，
/// 都是坏块。头部里的 [`worn_len`](ReplayHeader::worn_len) 只是让读者知道从文件末尾切多少。
/// 不分配：读者拿着切片一路走。
#[derive(Clone, Copy, Debug)]
pub struct WornBlock<'a> {
    bytes: &'a [u8],
    seats: u8,
}

impl<'a> WornBlock<'a> {
    /// 解一块。席位数、件数、id 长度、id 的字符（`A-Z a-z 0-9 _ -`）、刚好读完，缺一不可。
    pub fn parse(bytes: &'a [u8]) -> Result<WornBlock<'a>, ReplayError> {
        let bad =
            |at: usize| ReplayError::new(ReplayErrorKind::WornBlock, bytes.len() as u64, at as u64);
        let Some((&seats, rest)) = bytes.split_first() else {
            return Err(bad(0));
        };
        if seats as usize > MAX_WORN_SEATS {
            return Err(bad(0));
        }
        let mut at = 1;
        let mut rest = rest;
        for _ in 0..seats {
            let Some((&n, r)) = rest.split_first() else {
                return Err(bad(at));
            };
            at += 1;
            rest = r;
            if n as usize > MAX_WORN_IDS {
                return Err(bad(at - 1));
            }
            for _ in 0..n {
                let Some((&len, r)) = rest.split_first() else {
                    return Err(bad(at));
                };
                at += 1;
                rest = r;
                if len == 0 || len as usize > MAX_WORN_ID_LEN {
                    return Err(bad(at - 1));
                }
                let (id, r) = rest.split_at_checked(len as usize).ok_or_else(|| bad(at))?;
                if !id
                    .iter()
                    .all(|b| matches!(b, b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'_' | b'-'))
                {
                    return Err(bad(at));
                }
                at += len as usize;
                rest = r;
            }
        }
        if !rest.is_empty() {
            return Err(bad(at));
        }
        Ok(WornBlock { bytes, seats })
    }

    /// 席位数。
    pub fn seats(&self) -> usize {
        self.seats as usize
    }

    /// 第 `seat` 席戴着的 id。越界的席位什么都没戴（bot 的席位也往往如此）。
    pub fn ids(&self, seat: usize) -> WornIds<'a> {
        let mut rest = self.bytes.get(1..).unwrap_or(&[]);
        for _ in 0..seat.min(self.seats as usize) {
            let Some((&n, r)) = rest.split_first() else {
                break;
            };
            rest = r;
            for _ in 0..n {
                let Some((&len, r)) = rest.split_first() else {
                    return WornIds { rest: &[], left: 0 };
                };
                match r.split_at_checked(len as usize) {
                    Some((_, r)) => rest = r,
                    None => return WornIds { rest: &[], left: 0 },
                }
            }
        }
        let (&left, rest) = match rest.split_first() {
            Some(x) => x,
            None => return WornIds { rest: &[], left: 0 },
        };
        WornIds { rest, left }
    }
}

/// [`WornBlock::ids`] 的迭代器。
#[derive(Clone, Debug)]
pub struct WornIds<'a> {
    rest: &'a [u8],
    left: u8,
}

impl<'a> Iterator for WornIds<'a> {
    type Item = &'a str;

    fn next(&mut self) -> Option<&'a str> {
        if self.left == 0 {
            return None;
        }
        let (&len, r) = self.rest.split_first()?;
        let (id, r) = r.split_at_checked(len as usize)?;
        // `parse` 验过字符都是 ASCII，所以这里不会失败；万一失败就当没有了
        self.left -= 1;
        self.rest = r;
        Some(core::str::from_utf8(id).unwrap_or(""))
    }
}

/// 一块 [`WornBlock`] 写出来有多少字节：`worn[seat]` 是那一席的 id。
pub const fn worn_block_bytes(worn: &[&[&str]]) -> usize {
    let mut n = 1;
    let mut seat = 0;
    while seat < worn.len() {
        n += 1;
        let mut i = 0;
        while i < worn[seat].len() {
            n += 1 + worn[seat][i].len();
            i += 1;
        }
        seat += 1;
    }
    n
}

/// 把 `worn`（`worn[seat]` = 那一席的 id）写进 `out`，返回写了多少字节。
/// `out` 不够长、席位数或件数或 id 超限就一个字节都不写、返回 0。
pub fn encode_worn_block(worn: &[&[&str]], out: &mut [u8]) -> usize {
    if worn.len() > MAX_WORN_SEATS || out.len() < worn_block_bytes(worn) {
        return 0;
    }
    let ok = |id: &str| {
        !id.is_empty()
            && id.len() <= MAX_WORN_ID_LEN
            && id
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
    };
    if worn
        .iter()
        .any(|ids| ids.len() > MAX_WORN_IDS || ids.iter().any(|id| !ok(id)))
    {
        return 0;
    }
    let mut at = 0;
    out[at] = worn.len() as u8;
    at += 1;
    for ids in worn {
        out[at] = ids.len() as u8;
        at += 1;
        for id in ids.iter() {
            out[at] = id.len() as u8;
            at += 1;
            out[at..at + id.len()].copy_from_slice(id.as_bytes());
            at += id.len();
        }
    }
    at
}

// ── 错误 ────────────────────────────────────────────────────────

/// 一份录像放不出来的原因。
///
/// **数值永不复用、永不重排** —— 和 [`crate::EventKind`] 同一条规矩，
/// 理由也一样：宿主那边会有一份手抄的表。
#[repr(u8)]
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum ReplayErrorKind {
    /// 头四个字节不是 `WRPL` —— 这不是一份录像。
    BadMagic = 1,
    /// 容器格式版本不认识。
    FormatVersion = 2,
    /// sim 协议版本不等。**刻意不尝试播放**（见模块文档）。
    AbiVersion = 3,
    /// 头部声明的帧数和实际给的切片长度不等 —— 文件被截断了。
    FrameCount = 4,
    /// 帧不是按 tick 升序 —— 驱动用单游标，乱序的帧会被静默跳过。
    FramesOutOfOrder = 5,
    /// 有帧落在 `tick_count` 之后 —— 一条永远喂不进去的输入。
    FrameBeyondEnd = 6,
    /// `tick_count == 0`。一局零 tick 的游戏的哈希稳定得毫无意义。
    NoTicks = 7,
    /// 开局一只虫子都没摆下去（地形是空的，或者 `spec` 要了 0 只）。
    NoWorms = 8,
    /// 武器表和录的时候不是一套（§11）。
    ContentHash = 9,
    /// 同一个种子铺出了另一张地图。
    TerrainHash = 10,
    /// 内容一样、输入一样，但结果不一样 —— 物理变了。
    StateHash = 11,
    /// 内容块缺失、出现在错误的版本，或未通过内容校验。
    ContentBlock = 12,
    /// "戴着什么"那一块缺失（版本 3 却说长 0）或者自己解不开。
    WornBlock = 13,
}

impl ReplayErrorKind {
    /// ASCII 名字。给宿主验自己那份手抄表用，和
    /// [`crate::EventKind::name`] 同一条理由。**不走 `loc`**：
    /// 它是协议里的标识符，不是散文。
    pub const fn name(self) -> &'static str {
        match self {
            ReplayErrorKind::BadMagic => "BadMagic",
            ReplayErrorKind::FormatVersion => "FormatVersion",
            ReplayErrorKind::AbiVersion => "AbiVersion",
            ReplayErrorKind::FrameCount => "FrameCount",
            ReplayErrorKind::FramesOutOfOrder => "FramesOutOfOrder",
            ReplayErrorKind::FrameBeyondEnd => "FrameBeyondEnd",
            ReplayErrorKind::NoTicks => "NoTicks",
            ReplayErrorKind::NoWorms => "NoWorms",
            ReplayErrorKind::ContentHash => "ContentHash",
            ReplayErrorKind::TerrainHash => "TerrainHash",
            ReplayErrorKind::StateHash => "StateHash",
            ReplayErrorKind::ContentBlock => "ContentBlock",
            ReplayErrorKind::WornBlock => "WornBlock",
        }
    }

    /// 从一个字节解码。非法值给 `None` —— 这个字节会跨 FFI 回到宿主，
    /// 而 `transmute` 一个非法判别式是 UB（同 `EventKind::from_u8`）。
    pub const fn from_u8(v: u8) -> Option<ReplayErrorKind> {
        Some(match v {
            1 => ReplayErrorKind::BadMagic,
            2 => ReplayErrorKind::FormatVersion,
            3 => ReplayErrorKind::AbiVersion,
            4 => ReplayErrorKind::FrameCount,
            5 => ReplayErrorKind::FramesOutOfOrder,
            6 => ReplayErrorKind::FrameBeyondEnd,
            7 => ReplayErrorKind::NoTicks,
            8 => ReplayErrorKind::NoWorms,
            9 => ReplayErrorKind::ContentHash,
            10 => ReplayErrorKind::TerrainHash,
            11 => ReplayErrorKind::StateHash,
            12 => ReplayErrorKind::ContentBlock,
            13 => ReplayErrorKind::WornBlock,
            _ => return None,
        })
    }
}

/// [`ReplayErrorKind`] 的最大合法值。宿主用它把 1..=N 逐个问一遍。
pub const MAX_ERROR_KIND: u8 = ReplayErrorKind::WornBlock as u8;

/// 错误 + 两个数。
///
/// `expected` / `found` 对哈希类错误是两个哈希，对版本类错误是两个版本号，
/// 对 [`ReplayErrorKind::FrameCount`] 是两个条数，对
/// [`ReplayErrorKind::FramesOutOfOrder`] / [`ReplayErrorKind::FrameBeyondEnd`]
/// 是帧下标和它的 tick。
///
/// 两个泛用的 `u64` 而不是每种错误一组专属字段：这样 Rust 的测试和
/// Go 的宿主打印的是**同一条诊断**，而不是各自措辞。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub struct ReplayError {
    pub kind: ReplayErrorKind,
    /// 头部声明的值（或者下标）。
    pub expected: u64,
    /// 实际算出来的值（或者那一帧的 tick）。
    pub found: u64,
}

impl ReplayError {
    const fn new(kind: ReplayErrorKind, expected: u64, found: u64) -> ReplayError {
        ReplayError {
            kind,
            expected,
            found,
        }
    }
}

// ── 校验 ────────────────────────────────────────────────────────

impl ReplayHeader {
    /// 头部和帧数组本身合法吗。**不跑模拟** —— 宿主可以在读完文件、
    /// 分配 531 KB 的 `State` 之前先问这一句。
    ///
    /// 检查顺序是从外到内（magic → 版本 → 帧），因为一个被截断的文件
    /// 最可能先在 magic 上失败，而那条诊断最有用。
    pub fn validate(&self, frames: &[InputFrame]) -> Result<(), ReplayError> {
        if self.magic != MAGIC {
            // `found` 给头四个字节本身：那串数字在 hexdump 里能直接认出来
            // 是哪个文件被当成录像传进来了。
            return Err(ReplayError::new(
                ReplayErrorKind::BadMagic,
                u32::from_le_bytes(MAGIC) as u64,
                u32::from_le_bytes(self.magic) as u64,
            ));
        }
        if !matches!(
            self.format_ver,
            FORMAT_VER | FORMAT_WITH_CONTENT | FORMAT_WITH_WORN
        ) {
            return Err(ReplayError::new(
                ReplayErrorKind::FormatVersion,
                FORMAT_WITH_WORN as u64,
                self.format_ver as u64,
            ));
        }
        if self.format_ver == FORMAT_WITH_WORN && self.worn_len() == 0 {
            // 块至少有一个字节（席位数）。说长 0 的版本 3 是一个写了一半的头部。
            return Err(ReplayError::new(ReplayErrorKind::WornBlock, 0, 0));
        }
        if self.abi_version != crate::SIM_VERSION {
            return Err(ReplayError::new(
                ReplayErrorKind::AbiVersion,
                crate::SIM_VERSION as u64,
                self.abi_version as u64,
            ));
        }
        if self.frame_count as usize != frames.len() {
            return Err(ReplayError::new(
                ReplayErrorKind::FrameCount,
                self.frame_count as u64,
                frames.len() as u64,
            ));
        }
        if self.tick_count == 0 {
            return Err(ReplayError::new(ReplayErrorKind::NoTicks, 0, 0));
        }
        for i in 0..frames.len() {
            if i > 0 && frames[i - 1].tick > frames[i].tick {
                return Err(ReplayError::new(
                    ReplayErrorKind::FramesOutOfOrder,
                    i as u64,
                    frames[i].tick as u64,
                ));
            }
            if frames[i].tick >= self.tick_count {
                return Err(ReplayError::new(
                    ReplayErrorKind::FrameBeyondEnd,
                    i as u64,
                    frames[i].tick as u64,
                ));
            }
        }
        Ok(())
    }

    /// **录**一份录像：按 `spec` / `map_seed` 把 `frames` 跑一遍，
    /// 把跑出来的三个哈希写进头部。
    ///
    /// 这是写侧，[`replay`] 是读侧。期望答案由"真跑一遍"产生而不是由
    /// 调用方填 —— 调用方填得出来的数，就不是一个能用来验它的数。
    ///
    /// 三块缓冲由调用方给（§3.1b），跑完里面是这一局的终局状态。
    pub fn record(
        spec: &SimSpec,
        map_seed: u64,
        frames: &[InputFrame],
        tick_count: u32,
        state: &mut State,
        scratch: &mut Scratch,
        events: &mut EventSink,
    ) -> ReplayHeader {
        let mut h = ReplayHeader {
            magic: MAGIC,
            format_ver: FORMAT_VER,
            _pad0: 0,
            abi_version: crate::SIM_VERSION,
            frame_count: frames.len() as u32,
            tick_count,
            _pad1: 0,
            map_seed,
            content_hash: 0,
            terrain_hash: 0,
            expected_hash: 0,
            spec: *spec,
            sim_semver: [0; 16],
            _reserved: [0; 32],
        };
        open(state, spec, map_seed);
        let segs = hash::hash_segments(state);
        h.content_hash = segs[SEG_CONTENT];
        h.terrain_hash = segs[SEG_TERRAIN];
        drive(state, scratch, events, frames, tick_count);
        h.expected_hash = hash::hash_state(state);
        h
    }
}

// ── 开局与驱动：**唯一**的两份实现 ───────────────────────────────

/// 一局的开局：`State::init` + 铺地图 + 装武器表 + 摆虫子，
/// 返回**真正摆下去的虫子数**。
///
/// 这四步的顺序有约束：摆虫子要读地形（它找地表），所以必须在铺地图
/// 之后。写错顺序的症状不是崩溃，是"一只虫子都没摆下去" —— 于是返回值
/// 是只数而不是一个成功标记，而 [`replay`] 把 0 当成
/// [`ReplayErrorKind::NoWorms`]。
///
/// `golden::setup`、[`ReplayHeader::record`]、[`replay`] 和 FFI 的四个
/// `sim_*` 入口走的都是这一份（§4.1）。地图和武器表仍然**属于内容**
/// （§4.8 / §11）—— 等 `sim_terrain_upload` / `sim_weapons_upload` 存在了，
/// 这两行会变成"把录像里带的内容装进去"。
///
/// 那一天到了，这个函数的签名会多一个内容参数，而
/// [`ReplayHeader::content_hash`] 这道闸**现在就已经在挡**：装错了表的
/// 录像现在就放不出来，而不是等到有了上传接口才开始挡。
pub fn open(state: &mut State, spec: &SimSpec, map_seed: u64) -> u32 {
    state.init(spec);
    state.load_map(map_seed);
    state.load_default_content();
    state.place_worms(spec)
}

/// [`open`]，但内容是给定的（联机时来自 `Welcome`）。内容不合法就是一次失败，
/// 什么都不摆 —— 一份服务端给的坏内容不该被客户端"凑合着用"。
pub fn open_with_content(
    state: &mut State,
    spec: &SimSpec,
    map_seed: u64,
    content: &crate::content::Content,
) -> Result<u32, crate::content::ContentError> {
    state.init(spec);
    state.load_map(map_seed);
    state.set_content(content)?;
    Ok(state.place_worms(spec))
}

/// 从 `state` **当前所在的 tick** 把 `frames` 喂到 `until`（不含）。
///
/// 起点是 `state.tick` 而不是一个参数：那个数已经在 `State` 里了，
/// 再要调用方传一遍就有了第二个来源（§4.1）。传错的症状是输入落在
/// 错误的相位上被静默丢掉 —— 一个什么都没发生的回放，哈希照样稳定。
///
/// 于是这个函数同时是三件事的本体：整局回放、`golden` 的驱动、
/// 以及 **rejoin**（§3.5b —— 从半局中间的 `State` 字节接着跑）。
/// 三者是同一份代码，所以"矩阵跑的那一局"和"rejoin 接着跑的那一局"
/// 不可能是两份不同的驱动。
pub fn drive(
    state: &mut State,
    scratch: &mut Scratch,
    events: &mut EventSink,
    frames: &[InputFrame],
    until: u32,
) {
    let mut cursor = cursor_at(frames, state.tick);
    while state.tick < until {
        let t = state.tick;
        let start = cursor;
        // 同一 tick 的多个输入按录像里的顺序喂进去。定序是服务端的职责
        // （§5.2），这里重放的是那个已定序的结果。
        while cursor < frames.len() && frames[cursor].tick == t {
            cursor += 1;
        }
        events.clear();
        sim_step(state, scratch, &frames[start..cursor], events);
        // `sim_step` 负责推进 tick。这里不自己加 —— 加了就有两个时钟。
        debug_assert_eq!(state.tick, t + 1);
    }
}

/// `frames` 里第一条 `tick >= t` 的下标。
///
/// 线性扫描：一局只调一次，而 `frames` 最多几千条。二分搜索在这里
/// 唯一的作用是给一个只跑一次的循环引入一个边界条件。
pub fn cursor_at(frames: &[InputFrame], t: u32) -> usize {
    let mut i = 0;
    while i < frames.len() && frames[i].tick < t {
        i += 1;
    }
    i
}

// ── 放 ──────────────────────────────────────────────────────────

/// 放一份录像，返回终局的 `hash_state`。
///
/// 成功 ⇒ 这一局和录的时候**逐位相同**。失败 ⇒ [`ReplayError`] 指出是
/// 内容、地图还是物理（见模块文档那张表）。
///
/// 三块缓冲由调用方给（§3.1b），所以这个函数在 wasm 里和在原生测试里
/// 是同一份代码、同一条路径。
pub fn replay(
    h: &ReplayHeader,
    frames: &[InputFrame],
    state: &mut State,
    scratch: &mut Scratch,
    events: &mut EventSink,
) -> Result<u64, ReplayError> {
    replay_with_content(h, frames, None, state, scratch, events)
}

/// 放一份录像。版本 2 / 3 必须提供文件末尾的内容块，版本 1 使用内建内容。
/// 版本 3 末尾的 [`WornBlock`] 由宿主先切下来（长度在 [`ReplayHeader::worn_len`]），这里不需要它。
pub fn replay_with_content(
    h: &ReplayHeader,
    frames: &[InputFrame],
    content: Option<&Content>,
    state: &mut State,
    scratch: &mut Scratch,
    events: &mut EventSink,
) -> Result<u64, ReplayError> {
    open_checked(h, frames, content, state)?;
    drive(state, scratch, events, frames, h.tick_count);
    verify_result(h, state)
}

/// 校验开局契约和输入，在第一帧之前比对内容和地图指纹。
/// 可见播放器用它从 tick 0 开始绘制，再按自己的时钟推进。
pub fn open_checked(
    h: &ReplayHeader,
    frames: &[InputFrame],
    content: Option<&Content>,
    state: &mut State,
) -> Result<(), ReplayError> {
    h.validate(frames)?;

    let needs_content = h.format_ver != FORMAT_VER;
    if needs_content != content.is_some() {
        return Err(ReplayError::new(
            ReplayErrorKind::ContentBlock,
            u64::from(needs_content),
            u64::from(content.is_some()),
        ));
    }
    let placed = if let Some(content) = content {
        open_with_content(state, &h.spec, h.map_seed, content)
            .map_err(|_| ReplayError::new(ReplayErrorKind::ContentBlock, 0, 0))?
    } else {
        open(state, &h.spec, h.map_seed)
    };
    if placed == 0 {
        return Err(ReplayError::new(ReplayErrorKind::NoWorms, 0, 0));
    }

    // 先验内容，再跑。跑完才发现武器表不对，等于白跑 900 tick，
    // 而且那时拿到的诊断是"物理变了"。
    let segs = hash::hash_segments(state);
    if segs[SEG_CONTENT] != h.content_hash {
        return Err(ReplayError::new(
            ReplayErrorKind::ContentHash,
            h.content_hash,
            segs[SEG_CONTENT],
        ));
    }
    if segs[SEG_TERRAIN] != h.terrain_hash {
        return Err(ReplayError::new(
            ReplayErrorKind::TerrainHash,
            h.terrain_hash,
            segs[SEG_TERRAIN],
        ));
    }

    Ok(())
}

/// 校验播到录像结束时的终局状态。
pub fn verify_result(h: &ReplayHeader, state: &State) -> Result<u64, ReplayError> {
    let got = hash::hash_state(state);
    if got != h.expected_hash {
        return Err(ReplayError::new(
            ReplayErrorKind::StateHash,
            h.expected_hash,
            got,
        ));
    }
    Ok(got)
}
