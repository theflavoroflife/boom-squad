//! 录像容器 `.wrpl`（OVERVIEW §10 / `sim::replay`）。
//!
//! ## 这个文件的组织方式：每一种拒绝都要被证明可达
//!
//! 一个容器的全部价值在于它**拒绝**坏东西。而「拒绝」这件事有一个
//! 特别的失败模式：一条永远不会被执行的拒绝分支，和一条写对了的拒绝
//! 分支，在任何正常运行里都一模一样 —— 两者都安静。
//!
//! > 一个永远通过的测试和没有测试是一回事。
//!
//! 所以这里的主体是一张**损坏表**：每一行破坏头部或帧数组的一个地方，
//! 断言回放给出**那一个**错误。最后一条用例再断言这张表覆盖了
//! `ReplayErrorKind` 的全部取值 —— 于是新加一种拒绝而忘了测它，
//! 是一次失败，不是一次沉默。
//!
//! ## 为什么要验"哪一个"而不只是"失败了"
//!
//! 三个哈希字段（内容 / 地图 / 终局）分得这么细，唯一的理由是诊断：
//! 「武器表变了」要去对内容版本，「物理变了」要去看代码 diff。
//! 如果三者都只报一句"哈希不符"，那分三个字段就是白分的 ——
//! 而把 `ContentHash` 的分支写成返回 `StateHash` 不会让任何别的
//! 测试变红。

use sim::replay::{self, ReplayError, ReplayErrorKind, ReplayHeader};
use sim::{golden, hash, EventSink, InputFrame, Scratch, SimSpec, State};

struct Bufs {
    state: Box<State>,
    scratch: Box<Scratch>,
    events: EventSink,
}

impl Bufs {
    fn new() -> Bufs {
        Bufs {
            // `State` 是 531 KB 且 `Copy` —— `Box::new` 会先在栈上造一份。
            state: bytemuck::zeroed_box::<State>(),
            scratch: bytemuck::zeroed_box::<Scratch>(),
            events: EventSink::default(),
        }
    }

    fn play(&mut self, h: &ReplayHeader, frames: &[InputFrame]) -> Result<u64, ReplayError> {
        replay::replay(
            h,
            frames,
            &mut self.state,
            &mut self.scratch,
            &mut self.events,
        )
    }
}

// ── 好的那一份 ──────────────────────────────────────────────────

/// golden 场景就是一份录像，而且它放得出来。
///
/// 这条用例把 §3.5 的 golden 场景和 §10 的录像容器**焊在一起**：
/// `golden::header()` 的三个哈希是写下来的常量，回放把它们逐个验过。
/// 于是容器不是一个"将来会用上"的格式 —— 从今天起，矩阵里跑的那一局
/// 和一份放出来的录像是同一件事。
#[test]
fn the_golden_scenario_is_a_valid_replay() {
    let h = golden::header();
    h.validate(&golden::M0_SCRIPT)
        .expect("golden 场景自己不合法");

    let mut b = Bufs::new();
    let got = b.play(&h, &golden::M0_SCRIPT).expect("golden 录像放不出来");
    assert_eq!(got, golden::M0_HASH);
    assert_eq!(b.state.tick, golden::M0_TICKS);
}

/// `validate` 不跑模拟 —— 宿主可以在分配 531 KB 之前先问这一句。
///
/// 断言的方式是"用一个什么缓冲都没有的调用验一份合法录像"：
/// 如果 `validate` 偷偷需要 `State`，这条用例根本编译不过。
#[test]
fn validate_needs_no_buffers_at_all() {
    assert_eq!(golden::header().validate(&golden::M0_SCRIPT), Ok(()));
}

// ── 损坏表 ──────────────────────────────────────────────────────

/// 一行损坏：改头部、或者改帧，然后期待某一种拒绝。
struct Corruption {
    what: &'static str,
    kind: ReplayErrorKind,
    /// 就地改头部。
    hdr: fn(&mut ReplayHeader),
    /// 就地改帧数组（大多数行不用）。
    frames: fn(&mut Vec<InputFrame>),
}

const fn no_frames(_: &mut Vec<InputFrame>) {}
const fn no_hdr(_: &mut ReplayHeader) {}

fn corruptions() -> Vec<Corruption> {
    vec![
        Corruption {
            what: "头四个字节是别的文件",
            kind: ReplayErrorKind::BadMagic,
            hdr: |h| h.magic = *b"PNG\x1a",
            frames: no_frames,
        },
        Corruption {
            what: "容器格式是将来的版本",
            kind: ReplayErrorKind::FormatVersion,
            hdr: |h| h.format_ver = replay::FORMAT_WITH_WORN + 1,
            frames: no_frames,
        },
        Corruption {
            // §9 那条结论的落地：刻意**不尝试**用新物理播旧输入。
            what: "sim 协议版本不等",
            kind: ReplayErrorKind::AbiVersion,
            hdr: |h| h.abi_version = sim::SIM_VERSION - 1,
            frames: no_frames,
        },
        Corruption {
            what: "文件被截断，最后一帧没了",
            kind: ReplayErrorKind::FrameCount,
            hdr: no_hdr,
            frames: |f| {
                f.pop();
            },
        },
        Corruption {
            what: "帧不是按 tick 升序",
            kind: ReplayErrorKind::FramesOutOfOrder,
            hdr: no_hdr,
            frames: |f| {
                let last = f.len() - 1;
                f.swap(0, last);
            },
        },
        Corruption {
            what: "有帧落在 tick_count 之后",
            kind: ReplayErrorKind::FrameBeyondEnd,
            hdr: |h| h.tick_count = 2,
            frames: no_frames,
        },
        Corruption {
            what: "零 tick 的一局",
            kind: ReplayErrorKind::NoTicks,
            hdr: |h| h.tick_count = 0,
            frames: |f| f.clear(),
        },
        Corruption {
            what: "开局一只虫子都没摆下去",
            kind: ReplayErrorKind::NoWorms,
            hdr: |h| h.spec.teams = 0,
            frames: no_frames,
        },
        Corruption {
            what: "武器表和录的时候不是一套",
            kind: ReplayErrorKind::ContentHash,
            hdr: |h| h.content_hash ^= 1,
            frames: no_frames,
        },
        Corruption {
            what: "同一个种子铺出了另一张图",
            kind: ReplayErrorKind::TerrainHash,
            hdr: |h| h.terrain_hash ^= 1,
            frames: no_frames,
        },
        Corruption {
            what: "内容一样、输入一样，物理变了",
            kind: ReplayErrorKind::StateHash,
            hdr: |h| h.expected_hash ^= 1,
            frames: no_frames,
        },
        Corruption {
            what: "版本 2 没有附内容块",
            kind: ReplayErrorKind::ContentBlock,
            hdr: |h| h.format_ver = replay::FORMAT_WITH_CONTENT,
            frames: no_frames,
        },
        Corruption {
            what: "版本 3 的头部说戴着的那块长 0",
            kind: ReplayErrorKind::WornBlock,
            hdr: |h| h.format_ver = replay::FORMAT_WITH_WORN,
            frames: no_frames,
        },
    ]
}

/// 损坏表的每一行都给出**它自己那一种**拒绝。
#[test]
fn every_corruption_is_rejected_with_its_own_diagnosis() {
    let mut b = Bufs::new();
    for c in corruptions() {
        let mut h = golden::header();
        let mut frames = golden::M0_SCRIPT.to_vec();
        (c.hdr)(&mut h);
        (c.frames)(&mut frames);

        // 帧数组动过长度的那几行要把头部那个数一起改，否则先撞上
        // `FrameCount` —— 除了那条本来就在测 `FrameCount` 的。
        if c.kind != ReplayErrorKind::FrameCount && frames.len() != h.frame_count as usize {
            h.frame_count = frames.len() as u32;
        }

        match b.play(&h, &frames) {
            Ok(_) => panic!("「{}」居然放出来了 —— 这条拒绝是死的", c.what),
            Err(e) => assert_eq!(
                e.kind,
                c.kind,
                "「{}」被拒了，但诊断是 {}，期待的是 {}\n  \
                 一个指错方向的诊断比没有诊断更糟",
                c.what,
                e.kind.name(),
                c.kind.name(),
            ),
        }
    }
}

/// 损坏表覆盖了 `ReplayErrorKind` 的**全部**取值。
///
/// 没有这一条，加一种拒绝而忘了测它就是一次沉默 —— 而那一种恰好是
/// 出事那天要用的那一种。
#[test]
fn the_corruption_table_covers_every_error_kind() {
    let covered: Vec<ReplayErrorKind> = corruptions().iter().map(|c| c.kind).collect();
    for v in 1..=replay::MAX_ERROR_KIND {
        let kind = ReplayErrorKind::from_u8(v).expect("1..=MAX 之间有一个值解不出来");
        assert!(
            covered.contains(&kind),
            "{} 没有任何一行损坏能触发它",
            kind.name()
        );
    }
    assert_eq!(
        covered.len(),
        replay::MAX_ERROR_KIND as usize,
        "表里有重复行"
    );
}

/// `MAX_ERROR_KIND` 真的是最大值，而且非法字节给 `None`。
///
/// 那个字节会跨 FFI 回到宿主（§5.6 的"录像里一个坏字节"），所以解码
/// 必须有一条 `None` 分支而不是一次 `transmute`。
#[test]
fn an_illegal_error_byte_decodes_to_none() {
    assert_eq!(ReplayErrorKind::from_u8(0), None);
    assert_eq!(ReplayErrorKind::from_u8(replay::MAX_ERROR_KIND + 1), None);
    assert_eq!(ReplayErrorKind::from_u8(u8::MAX), None);
    for v in 1..=replay::MAX_ERROR_KIND {
        let k = ReplayErrorKind::from_u8(v).unwrap();
        assert_eq!(k as u8, v, "判别式和解码对不上");
        assert!(!k.name().is_empty());
    }
}

// ── 写侧 ────────────────────────────────────────────────────────

/// 另一个场景：比 golden 短，回合时限也不一样。
///
/// 刻意**不复用** golden 的 `spec`：`record` 要被证明"按给它的契约录"，
/// 而不是"碰巧录出了那个唯一存在过的场景"。
fn other_spec() -> SimSpec {
    let mut s = SimSpec::m0_default(0x0BAD_C0DE);
    s.turn_ticks = 90;
    s.worms_per_team = 2;
    s
}

/// 录一份，再放出来。
///
/// 这条用例检验的是 `record` 和 `replay` 对**同一份字节**的理解一致。
/// 它们各自写对、但对"内容指纹取哪一段"理解不同，是一个在 golden
/// 那份录像上看不出来的错（那份的三个数是手写常量，两边都只是在比）。
#[test]
fn a_recorded_replay_plays_back() {
    let spec = other_spec();
    let frames = [
        InputFrame::walk(3, 0, 1),
        InputFrame::walk(20, 0, 0),
        InputFrame::aim(24, 0, 900, 50_000),
        InputFrame::fire(26, 0),
    ];

    let mut rec = Bufs::new();
    let h = ReplayHeader::record(
        &spec,
        0xFEED_0002,
        &frames,
        300,
        &mut rec.state,
        &mut rec.scratch,
        &mut rec.events,
    );

    // 录出来的头部本身必须是合法的 —— 一个写侧产出的东西读侧读不了，
    // 是这两个函数之间最容易出现的那种错。
    assert_eq!(h.validate(&frames), Ok(()));
    assert_eq!(h.magic, replay::MAGIC);
    assert_eq!(h.abi_version, sim::SIM_VERSION);
    assert_eq!(h.spec.seed, spec.seed, "录像没带上它自己的开局契约");
    assert_eq!(h.spec.turn_ticks, 90);
    assert_eq!(h.sim_semver, [0; 16], "§16.1 的版本归档还不存在");

    let mut b = Bufs::new();
    let got = b.play(&h, &frames).expect("自己录的自己放不出来");
    assert_eq!(got, h.expected_hash);
    assert_eq!(got, hash::hash_state(&rec.state), "录完和放完的终局不一样");

    // 它确实不是 golden 那一局。
    assert_ne!(got, golden::M0_HASH);
    assert_ne!(h.terrain_hash, golden::M0_TERRAIN_HASH, "地图种子没起作用");
    assert_eq!(h.content_hash, golden::M0_WEAPONS_HASH, "武器表是同一张");
}

// ── 版本 3：末尾多一块"每个席位戴着什么" ─────────────────────────

/// 版本 3 在内容块之后再附一块：席位数、每席件数、每件长度 + 字节。
/// 它是自描述的 —— 读者不用信头部里那个长度，长度只是让读者能从末尾切下它。
#[test]
fn the_worn_block_is_self_describing() {
    let worn: [&[&str]; 3] = [&["hat_party", "grave_cross"], &[], &["skin_gold"]];
    let mut out = [0u8; 64];
    let n = replay::encode_worn_block(&worn, &mut out);
    assert_eq!(n, replay::worn_block_bytes(&worn));
    // 3 席；席 0 两件：9 字节 + 11 字节；席 1 零件；席 2 一件 9 字节
    assert_eq!(n, 1 + (1 + 10 + 12) + 1 + (1 + 10));
    assert_eq!(&out[..3], &[3, 2, 9]);
    assert_eq!(&out[3..12], b"hat_party");

    let block = replay::WornBlock::parse(&out[..n]).expect("自己写的那块读不回来");
    assert_eq!(block.seats(), 3);
    assert_eq!(
        block.ids(0).collect::<Vec<_>>(),
        ["hat_party", "grave_cross"]
    );
    assert_eq!(block.ids(1).count(), 0);
    assert_eq!(block.ids(2).collect::<Vec<_>>(), ["skin_gold"]);
    assert_eq!(block.ids(3).count(), 0, "越界的席位什么都没戴");

    // 缓冲不够就不写：返回 0，而不是写一半
    let mut small = [0u8; 4];
    assert_eq!(replay::encode_worn_block(&worn, &mut small), 0);
    assert!(small.iter().all(|b| *b == 0));
}

/// 坏的那块都是同一种拒绝：截断、多一个字节、席位数太多、id 带空格、空的 id、太长的 id。
#[test]
fn a_broken_worn_block_is_rejected() {
    let good: [&[&str]; 1] = [&["hat_party"]];
    let mut out = [0u8; 64];
    let n = replay::encode_worn_block(&good, &mut out);
    let kind = |bytes: &[u8]| replay::WornBlock::parse(bytes).unwrap_err().kind;
    assert_eq!(kind(&[]), ReplayErrorKind::WornBlock);
    assert_eq!(kind(&out[..n - 1]), ReplayErrorKind::WornBlock, "截断");
    assert_eq!(kind(&out[..=n]), ReplayErrorKind::WornBlock, "多一个字节");
    assert_eq!(kind(&[9]), ReplayErrorKind::WornBlock, "9 席");
    assert_eq!(kind(&[1, 9]), ReplayErrorKind::WornBlock, "一席 9 件");
    assert_eq!(
        kind(&[1, 1, 4, b'a', b'b', b'c', b' ']),
        ReplayErrorKind::WornBlock,
        "空格"
    );
    assert_eq!(kind(&[1, 1, 0]), ReplayErrorKind::WornBlock, "空的 id");
    let mut long = [0u8; 40];
    long[..3].copy_from_slice(&[1, 1, 33]);
    assert_eq!(
        kind(&long[..36]),
        ReplayErrorKind::WornBlock,
        "33 字节的 id"
    );
}

/// 版本 3 的头部：块长 0 在 `validate` 里就拒（不用任何缓冲）；它和版本 2 一样要内容块；
/// 戴着什么不影响物理 —— 带上内建内容放出来的还是 golden 的哈希。
#[test]
fn a_version_three_header_needs_content_and_a_worn_block() {
    let mut h = golden::header();
    h.format_ver = replay::FORMAT_WITH_WORN;
    assert_eq!(
        h.validate(&golden::M0_SCRIPT).unwrap_err().kind,
        ReplayErrorKind::WornBlock
    );
    h._reserved[0] = 36;
    assert_eq!(h.worn_len(), 36);
    assert_eq!(h.validate(&golden::M0_SCRIPT), Ok(()));

    let mut b = Bufs::new();
    assert_eq!(
        b.play(&h, &golden::M0_SCRIPT).unwrap_err().kind,
        ReplayErrorKind::ContentBlock,
        "版本 3 没有附内容块"
    );
    let content = sim::content::Content::default_content();
    let got = replay::replay_with_content(
        &h,
        &golden::M0_SCRIPT,
        Some(&content),
        &mut b.state,
        &mut b.scratch,
        &mut b.events,
    )
    .expect("版本 3 的录像放不出来");
    assert_eq!(got, golden::M0_HASH);
}

#[test]
fn an_embedded_content_block_is_used_and_checked_before_replaying() {
    let mut h = golden::header();
    h.format_ver = replay::FORMAT_WITH_CONTENT;
    let frames = &golden::M0_SCRIPT;
    let mut content = sim::content::Content::default_content();
    content.rules.fall_safe = 48;

    let mut rec = Bufs::new();
    replay::open_with_content(&mut rec.state, &h.spec, h.map_seed, &content).unwrap();
    h.content_hash = hash::hash_segments(&rec.state)[replay::SEG_CONTENT];
    assert_ne!(h.content_hash, golden::M0_WEAPONS_HASH);
    replay::drive(
        &mut rec.state,
        &mut rec.scratch,
        &mut rec.events,
        frames,
        h.tick_count,
    );
    h.expected_hash = hash::hash_state(&rec.state);
    assert_ne!(h.expected_hash, golden::M0_HASH);

    let mut player = Bufs::new();
    let mut play = |header: &ReplayHeader, content: &sim::content::Content| {
        replay::replay_with_content(
            header,
            frames,
            Some(content),
            &mut player.state,
            &mut player.scratch,
            &mut player.events,
        )
    };
    assert_eq!(play(&h, &content), Ok(h.expected_hash));
    assert_eq!(
        play(&h, &sim::content::Content::default_content())
            .unwrap_err()
            .kind,
        ReplayErrorKind::ContentHash
    );
    assert_eq!(
        play(&golden::header(), &content).unwrap_err().kind,
        ReplayErrorKind::ContentBlock
    );
    content.rules.fall_speed = 0;
    assert_eq!(
        play(&h, &content).unwrap_err().kind,
        ReplayErrorKind::ContentBlock
    );
}

/// 翻一帧输入里的一个位，回放必须拒绝。
///
/// 这是录像作为**取证**手段的最低要求（§10：反外挂取证）：一份被
/// 改过的录像不能放得出原来那个结果。改的是瞄准角的最低位 ——
/// 一度都不到，而弹道在几十 tick 后会差出几十像素。
///
/// ## 翻哪一个位是有讲究的
///
/// `frames[0]` 在这里是一条 **`Aim`**，不是随便一帧。`wazero-ffi` 那边
/// 的同一条检查第一版翻的是第 0 帧的 `angle`，而那一帧是 `walk` ——
/// sim 对 `Move` 意图根本不读 `angle`（§5.1），于是录像被改过了却放得
/// 一字不差，那条检查当场报了 FAIL。
///
/// 所以这条用例**不能**被读成"改任何一个字节都会被抓到"。一份录像里有
/// 大把对结果毫无影响的字节（未用字段、填充），而抓得住的是那些真的
/// 进了模拟的字节。把结论说强了，就是在给一个不存在的保证。
#[test]
fn a_single_flipped_bit_in_one_input_is_caught() {
    let spec = other_spec();
    let frames = [InputFrame::aim(10, 0, 900, 50_000), InputFrame::fire(12, 0)];
    assert_eq!(
        frames[0].kind,
        sim::IntentKind::Aim as u8,
        "翻的那个位必须落在这个意图真的会读的字段上"
    );

    let mut rec = Bufs::new();
    let h = ReplayHeader::record(
        &spec,
        0xFEED_0002,
        &frames,
        300,
        &mut rec.state,
        &mut rec.scratch,
        &mut rec.events,
    );

    let mut tampered = frames;
    tampered[0].angle ^= 1;

    let mut b = Bufs::new();
    let err = b
        .play(&h, &tampered)
        .expect_err("改过的录像放出了原来的结果");
    assert_eq!(err.kind, ReplayErrorKind::StateHash);
    assert_eq!(err.expected, h.expected_hash);
    assert_ne!(err.found, h.expected_hash);
}

// ── 布局 ────────────────────────────────────────────────────────

/// 头部是 128 字节、帧是 20 字节，而 `file_bytes` 就是那两个数。
///
/// 宿主按这三个数定位第一帧。算错的症状是读到最后一帧时少 20 个字节
/// —— 一局少放一次开火，而诊断会指向物理（`StateHash`）。
#[test]
fn the_file_layout_is_the_header_plus_the_frames() {
    assert_eq!(replay::HEADER_BYTES, 128);
    assert_eq!(
        replay::HEADER_BYTES,
        bytemuck::bytes_of(&golden::header()).len()
    );
    assert_eq!(replay::FRAME_BYTES, 20);
    assert_eq!(
        replay::FRAME_BYTES,
        bytemuck::bytes_of(&InputFrame::default()).len()
    );

    assert_eq!(replay::file_bytes(0), 128);
    assert_eq!(replay::file_bytes(14), 128 + 280);
    // 一局 20 分钟、每秒一帧输入 ≈ 1200 帧 ≈ 24 KB。§10 说"几 KB"，
    // 而这条断言是那句话唯一的闸。
    assert!(replay::file_bytes(1200) < 32 * 1024);
}

/// 两个分段下标真的指向它们名字说的那一段。
///
/// 它们是 `const fn segment("content")` 算出来的，所以这条用例其实在
/// 验那个按名字查的 `const fn` —— 它写错的症状是 `content_hash` 里
/// 装着地形的哈希，两边都是合法的 u64，每条检查都通过，只有诊断是反的。
#[test]
fn the_segment_indices_point_at_what_their_names_say() {
    assert_eq!(hash::SEGMENT_NAMES[replay::SEG_CONTENT], "content");
    assert_eq!(hash::SEGMENT_NAMES[replay::SEG_TERRAIN], "terrain");
    assert_ne!(replay::SEG_CONTENT, replay::SEG_TERRAIN);
}

/// golden 那两个新钉的常量就是开局之后那两段的哈希。
///
/// 没有这一条，`golden::header()` 里那两个数只是两个和自己比的数字：
/// 改了武器表之后它们会一起错，而回放会报 `ContentHash` 指着 sim
/// 说谎 —— 真正变的是常量没跟上。
#[test]
fn goldens_pinned_segment_hashes_are_the_real_ones() {
    let mut s = bytemuck::zeroed_box::<State>();
    let placed = replay::open(&mut s, &golden::spec(), golden::M0_MAP_SEED);
    assert_eq!(placed, 8, "golden 场景该摆下 8 只虫子");

    let segs = hash::hash_segments(&s);
    assert_eq!(
        segs[replay::SEG_CONTENT],
        golden::M0_WEAPONS_HASH,
        "武器表变了 —— 如果这是有意的，更新 M0_WEAPONS_HASH 和 M0_HASH"
    );
    assert_eq!(
        segs[replay::SEG_TERRAIN],
        golden::M0_TERRAIN_HASH,
        "地图生成变了 —— 这会让每一份老录像都放不出来"
    );
}
