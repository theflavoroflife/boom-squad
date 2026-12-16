//! 状态哈希 —— 确定性验收的度量工具（OVERVIEW §3.5）。
//!
//! `State` 是 `Pod` 扁平内存，所以哈希就是对字节求哈希。
//! **这是 `Pod` 带来的，不是额外设计的** —— 有指针或 `HashMap` 的
//! `State` 根本没有"字节"可以哈希。
//!
//! 用 FNV-1a 而不是 xxHash/SipHash：
//! - 纯整数、无表、无 SIMD，**跨平台逐位一致是显然的**（这是全部要求）
//! - 12 行，可审查（§0.5）
//! - 不需要抗碰撞：这不是安全哈希，是一个比对用的指纹
//!
//! ## 分段哈希（§3.5b）
//!
//! 单个哈希只能告诉你"散了"，不能告诉你"哪儿散了"。
//! 在扁平 `State` 上按字段偏移分段几乎是免费的，所以现在就做。

use crate::state::{State, MAX_PROJECTILES, RESERVED_BYTES};
use crate::turn::Turn;
use crate::weapon::WeaponTable;
use crate::worm::{Worm, MAX_WORMS};

const FNV_OFFSET: u64 = 0xcbf2_9ce4_8422_2325;
const FNV_PRIME: u64 = 0x1000_0000_01b3;

#[inline]
pub fn hash_bytes(bytes: &[u8]) -> u64 {
    let mut h = FNV_OFFSET;
    for &b in bytes {
        h ^= b as u64;
        h = h.wrapping_mul(FNV_PRIME);
    }
    h
}

/// 整个 `State` 的哈希。CI 比对的就是这个数（§3.5）。
pub fn hash_state(s: &State) -> u64 {
    hash_bytes(bytemuck::bytes_of(s))
}

/// 分段数。加字段时同步加段。
pub const SEGMENTS: usize = 7;

pub const SEGMENT_NAMES: [&str; SEGMENTS] = [
    "rng+tick+params",
    "turn",
    "content",
    "worms",
    "projectiles",
    "water+rope+girders+reserved",
    "terrain",
];

// rng(8) + tick(4) + proj_count(4) + gravity(4) + wind(4) + wind_max(4) + turn_ticks(4)
const HEAD_END: usize = 32;
const TURN_END: usize = HEAD_END + core::mem::size_of::<Turn>();
// `content` = 武器表 + 规则表：两张都是内容，一起构成这一局的内容指纹（录像头的
// `content_hash`）。
const WEAPONS_END: usize =
    TURN_END + core::mem::size_of::<WeaponTable>() + core::mem::size_of::<crate::rules::Rules>();
const WORMS_END: usize = WEAPONS_END + core::mem::size_of::<Worm>() * MAX_WORMS;
const PROJ_END: usize =
    WORMS_END + core::mem::size_of::<crate::state::Projectile>() * MAX_PROJECTILES;
// `water`（4 字节）+ 绳索的钩点和绳长（12 字节）+ 每队用掉的钢梁根数（8 字节）+
// `reserved`：一段。没有水、没有虫子挂在绳上、没铺过钢梁的时候这里全是 0。
//
// 逐字段写出来，和 `tests/determinism.rs` 里那条布局等式同一个理由：从 `reserved`
// 里拿字节给新字段的那天，这里要以"少算了一段"的样子变红 —— 2026-12-16 钢梁限量
// 那一刀漏了 8 个字节，`terrain` 段提前 8 字节开始，是钉住的地形段哈希抓到的。
const RESERVED_END: usize = PROJ_END
    + 4
    + core::mem::size_of::<crate::fx::Vec2>()
    + 4
    + 2 * crate::worm::MAX_TEAMS
    + RESERVED_BYTES;

/// 分段的字节边界。**这是唯一的一份** —— [`hash_segments`] 也读它。
///
/// 早先它和 `hash_segments` 里的偏移是两份手算的数字。那是 §4.1 的
/// 反面教材：两者对不上时，`segments_cover_state_exactly` 照样通过
/// （它只看这个数组），而分段哈希会指向错误的字段 —— 一个专门用来
/// 定位 bug 的工具给出错误的位置，比没有这个工具更糟。
///
/// `tests/determinism.rs` 验证它单调递增、恰好铺满 `State`，
/// 并且和 [`SEGMENT_NAMES`] 一样长。
pub const SEGMENT_BOUNDS: [usize; SEGMENTS + 1] = [
    0,
    HEAD_END,
    TURN_END,
    WEAPONS_END,
    WORMS_END,
    PROJ_END,
    RESERVED_END,
    core::mem::size_of::<State>(),
];

/// 按字段分段求哈希。不同步时二分定位到具体字段（§3.5b）。
///
/// 这是 OpenRA 的 `[Sync]` + SyncReport 机制在扁平内存上的廉价版本。
///
/// `weapons` 自己占一段，不是因为它大（256 字节），而是因为武器参数
/// 不一致是 §11 点名的那个失败模式。一个**只有 `weapons` 段不同**的
/// 报告直接给出诊断："对面装的内容表和你不一样"。
pub fn hash_segments(s: &State) -> [u64; SEGMENTS] {
    let all = bytemuck::bytes_of(s);
    let mut out = [0u64; SEGMENTS];
    for (i, h) in out.iter_mut().enumerate() {
        *h = hash_bytes(&all[SEGMENT_BOUNDS[i]..SEGMENT_BOUNDS[i + 1]]);
    }
    out
}
