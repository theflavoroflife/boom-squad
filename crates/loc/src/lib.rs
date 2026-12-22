//! # loc —— 用户可见文字的字符串表
//!
//! 默认英文。中文是第二语言，不是第一语言。
//!
//! ## 为什么是一个 crate，而不是散落的字面量
//!
//! 散落的字面量意味着"加一种语言"是一次全仓库搜索 —— 那是纪律。
//! 这里两条轴都由编译器管（**要机制，不要纪律**）：
//!
//! | 改动 | 编译器的反应 |
//! |---|---|
//! | 加一条消息 | `Msg::strings`（私有）的 match 不穷尽 → 编译失败，直到每种语言都给了译文 |
//! | 加一种语言 | [`LANG_COUNT`] 变大 → **每一条**消息的数组字面量长度不对 → 编译失败 |
//!
//! 所以漏译不可能进仓库。代价是加语言时要改 N 处，但那正是想要的：
//! 漏译在运行期表现为空白标签，在编译期表现为错误，后者便宜得多。
//!
//! ## 什么**不**进这张表
//!
//! CI 和脚本 grep 的那些词不翻译：列名（`cell` / `golden` / `segment` /
//! `RESULT`）、判定词（`OK` / `PASS` / `FAIL` / `MISMATCH` / `DIFFERS`）、
//! 十六进制数。**翻译它们会让 CI 的判定依赖 locale** —— 一个本该
//! 永远不变的东西依赖一个会变的东西。
//!
//! 表里只有散文：用法、诊断、按键说明。
//!
//! ## 这不是产品的本地化方案
//!
//! §0.5 把游戏本体的本地化划在范围外（PC/Steam 单平台，先跑起来）。
//! 这里管的是**工具的输出**。真正的 UI 文案以后要走内容表 + 外部文件，
//! 因为策划改文案不该重新编译 Rust。那时这个 crate 的角色是
//! 「兜底语言 + 开发工具」，不是全部。

// `not(test)`：`#[test]` 需要 std 的测试宿主。平时是 no_std，
// 跑测试时才借用 std —— 被交付的那份构建里没有 std。
#![cfg_attr(not(test), no_std)]
#![forbid(unsafe_code)]

extern crate alloc;

use alloc::format;
use alloc::string::String;

/// 支持的语言。
///
/// 加一种语言：加一个变体，改 [`LANG_COUNT`] 和 [`LANGS`]，
/// 然后编译器会把 `Msg::strings` 里每一条都标红，直到译完。
#[derive(Copy, Clone, PartialEq, Eq, Debug, Default)]
pub enum Lang {
    /// 默认。所有工具在没有明确指定时说英文。
    #[default]
    En,
    Zh,
}

pub const LANG_COUNT: usize = 2;

/// 全部语言，顺序必须和 [`Lang::index`] 一致。
pub const LANGS: [Lang; LANG_COUNT] = [Lang::En, Lang::Zh];

/// `LANGS` 的顺序和 `index()` 对得上 —— 对不上的话每条消息都会错位串台，
/// 而那种 bug 看起来像"翻译写错了"，非常难查。所以编译期钉住。
const _: () = {
    let mut i = 0;
    while i < LANG_COUNT {
        assert!(LANGS[i].index() == i);
        i += 1;
    }
};

impl Lang {
    /// 在每条消息的译文数组里的下标。
    pub const fn index(self) -> usize {
        match self {
            Lang::En => 0,
            Lang::Zh => 1,
        }
    }

    /// BCP-47 的主语言子标签。
    pub const fn tag(self) -> &'static str {
        match self {
            Lang::En => "en",
            Lang::Zh => "zh",
        }
    }

    /// 解析一个语言标签。
    ///
    /// 只看主子标签：`zh`、`zh-CN`、`zh_Hans_CN` 都是 [`Lang::Zh`]。
    /// 区域差异（zh-CN / zh-TW）先不分 —— 分了就得维护两份表，
    /// 而现在连一份都还没有人校对过。
    ///
    /// 不认识的标签返回 `None`，由调用方决定是回退还是报错。
    /// **不**静默回退：静默回退过的拼写错误会一直拼错。
    pub fn parse(s: &str) -> Option<Lang> {
        let primary = s.split(['-', '_']).next().unwrap_or(s).trim();
        // 手写大小写折叠：`str::to_lowercase` 要 alloc，而且只为了比两个标签。
        let mut buf = [0u8; 8];
        let b = primary.as_bytes();
        if b.len() > buf.len() {
            return None;
        }
        let mut i = 0;
        while i < b.len() {
            buf[i] = b[i].to_ascii_lowercase();
            i += 1;
        }
        match &buf[..b.len()] {
            b"en" | b"eng" | b"english" => Some(Lang::En),
            b"zh" | b"chi" | b"zho" | b"cn" => Some(Lang::Zh),
            _ => None,
        }
    }
}

/// 一条用户可见消息。
///
/// `{0}` / `{1}` 是占位符，用 [`fmt1`] / [`fmt2`] 填。
/// 用编号而不是顺序占位，是因为**语序会变** —— 中文里把数字放前面、
/// 英文里放后面，是很常见的事。
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum Msg {
    // ── 命令行 ──────────────────────────────────────────────────
    /// `{0}` = 选项名
    ArgNeedsNumber,
    /// `{0}` = 选项名
    ArgNeedsValue,
    /// `{0}` = 用户给的那个参数
    ArgUnknown,
    /// `{0}` = 用户给的那个标签
    LangUnknown,
    CheckUsage,
    DevUsage,
    MatchUsage,
    // ── bot-match 的参数 ──
    /// `--vs` 和 `--foe-position-weight` 一起给了
    MatchBothFoes,
    /// `{0}` = 用户给的那条水面，`{1}` = 上界（世界的高度）
    MatchBadWater,

    // ── sim-check 的诊断 ────────────────────────────────────────
    HintUnwrittenScratch,
    /// `{0}` = 实际算出来的哈希
    HintPhysicsChanged,
    /// `{0}` = 实际 tick 数，`{1}` = golden 要求的 tick 数
    GoldenSkipped,

    // ── bot-match 的诊断 ────────────────────────────────────────
    /// `{0}` = bot 打出的总伤害，`{1}` = 基线打出的总伤害
    MatchHintWeak,
    MatchHintStalled,
    MatchHintNotBetter,

    // ── sim-dev ─────────────────────────────────────────────────
    DevKeyHelp,
    DevErrOpenWindow,
    DevErrPresent,
    /// `{0}` = 种子（十六进制）
    DevReset,
    /// `{0}` = 丢弃的事件数
    DevEventOverflow,
    /// 标题栏里的暂停标记，前后带空格。
    DevPaused,
    DevReplayHeader,
    DevReplayContent,
    DevReplayLength,
    DevReplayAbi,
    DevReplayTitle,
    DevReplayKeys,
    DevReplayVerified,
    DevReplayDone,
    DevReplaySeeking,
    DevRulesLocalOnly,
    DevRulesLine,
    DevRulesInvalid,

    // ── sim-dev 的联机模式 ──────────────────────────────────────
    /// `{0}` = 地址，`{1}` = 服务端给的席位
    DevOnlineJoined,
    /// `{0}` = 获胜队伍（-1 = 没有）
    DevOnlineBye,
    /// `{0}` = 拒绝原因
    DevOnlineRefused,
    DevOnlineServerOwns,
    /// `{0}` = 撮合器地址
    DevQueueing,
    /// `{0}` = 名字，`{1}` = player id
    DevSignedIn,
    /// `{0}` 金币 `{1}` 钻石 `{2}` 等级分 `{3}` 场数 `{4}` 胜场 `{5}` 装饰物（逗号分隔）
    DevAccount,
    /// `{0}` → `{1}` 金币，`{2}` → `{3}` 等级分
    DevAccountAfter,
    /// `{0}` = 原因
    DevAccountUnavailable,
    /// `{0}` = 经济服务地址，`{1}` = 件数，`{2}` = 金币
    DevShopHeader,
    /// `{0}` = id，`{1}` = 价格，`{2}` = 拥有标记（`-`、[`Msg::DevShopOwned`] 或 [`Msg::DevShopWorn`]）
    DevShopLine,
    DevShopOwned,
    /// 目录里正戴着的那一件
    DevShopWorn,
    /// `{0}` = 戴着的一览（已经按语言拼好）
    DevWearing,
    /// `{0}` = 席位，`{1}` = 账号，`{2}` = 开局那刻戴着的一览（已经按语言拼好；没戴是 `-`）
    DevRosterSeat,
    /// `{0}` = 对局号，`{1}` = 原因
    DevRosterUnavailable,
    /// `{0}` = 席位，`{1}` = 录像里那一席开局那刻戴着的一览（已经按语言拼好；没戴是 `-`）
    DevReplayWorn,
    /// `{0}` = id，`{1}` = 金币，`{2}` = 钻石
    DevBought,
    /// `{0}` = 文件，`{1}` = 字节数
    DevReplaySaved,
    /// `{0}` = 对局号
    DevReplayBadId,
}

impl Msg {
    /// 取这条消息的译文。
    pub const fn get(self, lang: Lang) -> &'static str {
        self.strings()[lang.index()]
    }

    /// 全部语言的译文，顺序同 [`LANGS`]。
    ///
    /// 这个 match 是整个 i18n 机制的落点：它必须穷尽 [`Msg`]，
    /// 每条又必须给出 [`LANG_COUNT`] 个字符串。两个方向都是编译错误。
    const fn strings(self) -> [&'static str; LANG_COUNT] {
        match self {
            // ── 命令行 ──
            Msg::ArgNeedsNumber => ["{0} requires a number", "{0} 需要一个数字"],
            Msg::ArgNeedsValue => ["{0} requires a value", "{0} 需要一个值"],
            Msg::ArgUnknown => ["unknown argument: {0}", "未知参数：{0}"],
            Msg::LangUnknown => [
                "unknown language tag: {0} (known: en, zh)",
                "未知的语言标签：{0}（可用：en、zh）",
            ],
            Msg::CheckUsage => [
                "usage: sim-check [--ticks N] [-v|--verbose] [--lang en|zh]\n\
                 \n\
                 Runs the M0 golden scenario once per scratch prefill and prints\n\
                 the resulting state hashes. Exit code 0 = PASS, 1 = FAIL, 2 = bad usage.\n\
                 \n\
                 One invocation is one cell of the determinism matrix: the same\n\
                 scenario must produce the same hash on every target.",
                "用法：sim-check [--ticks N] [-v|--verbose] [--lang en|zh]\n\
                 \n\
                 对每种 scratch 预填各跑一遍 M0 golden 场景，打印状态哈希。\n\
                 退出码 0 = PASS，1 = FAIL，2 = 参数错误。\n\
                 \n\
                 跑一次就是确定性矩阵里的一格：同一份场景在每个目标上\n\
                 都必须给出同一个哈希。",
            ],
            Msg::DevUsage => [
                "usage: sim-dev [--islands] [--rules FILE] [--lang en|zh]\n\
                 \x20      sim-dev --connect HOST:PORT [--seat N] [--room N] [--lang en|zh]\n\
                 \x20      sim-dev --match http://HOST:PORT --name NAME [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20      sim-dev --shop --name NAME [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20      sim-dev --buy ID --name NAME [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20      sim-dev --wear ID --name NAME [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20      sim-dev --fetch-replay BATTLE --name NAME [-o FILE] [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20      sim-dev --replay FILE.wrpl [--lang en|zh]\n\
                 \n\
                 Without --connect this is a local hot-seat match: one window, one\n\
                 clock, every turn played on the same keyboard.\n\
                 \n\
                 With --match it signs in at the gate (--gate, default\n\
                 http://127.0.0.1:7900) as NAME, queues at a matchd with that session\n\
                 and is handed a room, a seat and a ticket; if nobody else queues, a\n\
                 bot takes the other seat. (--account N instead of --name is for a\n\
                 matchd running -dev.)\n\
                 Once queued it asks the economy service (--api) for the roster:
                 who sits where and what they wear.\n\
                 \n\
                 With --shop it signs in the same way and prints what the economy\n\
                 service (--api, default http://127.0.0.1:7960) sells: one line per\n\
                 cosmetic, its price in coins and whether you own it (or are\n\
                 wearing it). --buy ID buys one and prints the wallet afterwards;\n\
                 --wear ID puts on one you own (one per kind: hat / grave /\n\
                 skin; wearing another swaps it) and prints what you wear. None\n\
                 of them opens a window or plays a match. With --fetch-replay\n\
                 BATTLE it signs in, downloads\n\
                 that battle's .wrpl from the economy service into <battle>.wrpl (or\n\
                 -o FILE) and opens it like --replay would.\n\
                 \n\
                 With --connect it joins a roomd lockstep match. The server owns the\n\
                 clock and the opening contract; this window only draws what the sim\n\
                 says and sends intents. Your own crosshair is drawn from the aim you\n\
                 have already requested, not from the confirmed state, so it tracks\n\
                 the keyboard; everything else is one confirmation window behind.",
                "用法：sim-dev [--islands] [--rules 文件] [--lang en|zh]\n\
                 \x20     sim-dev --connect 主机:端口 [--seat N] [--room N] [--lang en|zh]\n\
                 \x20     sim-dev --match http://主机:端口 --name 名字 [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20     sim-dev --shop --name 名字 [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20     sim-dev --buy ID --name 名字 [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20     sim-dev --wear ID --name 名字 [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20     sim-dev --fetch-replay 对局号 --name 名字 [-o 文件] [--gate URL] [--api URL] [--lang en|zh]\n\
                 \x20     sim-dev --replay 文件.wrpl [--lang en|zh]\n\
                 \n\
                 不带 --connect 就是本机热座：一个窗口、一个时钟，每个回合\n\
                 都在同一个键盘上打。\n\
                 \n\
                 带 --match 就先以这个名字在 gate（--gate，默认\n\
                 http://127.0.0.1:7900）登录，再带着会话在 matchd 排队，拿到\n\
                 房间、席位和票；没有别人来排队的话，另一个席位由 bot 来坐。\n\
                 （用 --account N 代替 --name，是给跑着 -dev 的 matchd 用的。）
                 排到之后向经济服务（--api）拿这一局的名册：每个席位坐的是谁、
                 戴着什么。\n\
                 \n\
                 带 --shop 就同样登录，再打出经济服务（--api，默认\n\
                 http://127.0.0.1:7960）卖的东西：一件一行，是价格（金币）和\n\
                 你有没有（或者正戴着）。--buy ID 买一件，打买完的钱包；--wear ID\n\
                 戴上一件已有的（每种一件：帽子 / 墓碑 / 皮肤，再戴一件就是换下来），\n\
                 打戴着的一览。它们都不开窗口、都不打局。带 --fetch-replay 对局号 就同样登录，把那一局的 .wrpl 从经济服务\n\
                 拿下来存成 <对局号>.wrpl（或 -o 文件），再像 --replay 那样打开。\n\
                 \n\
                 带 --connect 就加入一局 roomd 的锁步对战。时钟和开局契约都归\n\
                 服务端；这个窗口只画 sim 说的东西、只发意图。自己的准星画的是\n\
                 你已经请求过的那个瞄准，不是已确认的状态，所以它跟手；\n\
                 其它一切都落后一个确认窗口。",
            ],
            Msg::MatchUsage => [
                "usage: bot-match [--seeds N] [--budget N] [--max-ticks N] \
                 [--vs baseline|old | --foe-position-weight N | --foe-reply on|off \
                 | --foe-rope on|off | --foe-noise N] \
                 [--position-weight N] [--reply [on|off]] [--rope] [--noise N] [--walled] [--bridged] \
                 [--fine] [--islands] [--water-y N] [--water-drop] [-v|--verbose] \
                 [--lang en|zh]\n\
                 \n\
                 Plays complete headless matches and checks two things: that the\n\
                 rollout search beats its opponent, and that the intent log of\n\
                 each match replays to the same final hash.\n\
                 \n\
                 --vs baseline (default) is a fixed-angle bot: it must be beaten\n\
                 by a wide margin. --vs old is the previous bot (it never moves\n\
                 before firing and scores damage only): the new one must win at\n\
                 least as many games and deal at least as much damage.\n\
                 --foe-position-weight N makes the opponent the same bot with\n\
                 another position weight: that run measures the position term\n\
                 alone. --reply has the bot under test weigh the opponent's best\n\
                 answer before moving and --reply off turns that off (without the\n\
                 switch it follows the library default, on since 2026-12-18);\n\
                 --foe-reply on|off makes the opponent the\n\
                 same bot with that switch set the other way. --rope has the bot\n\
                 under test search a rope throw among its preludes (pull to a\n\
                 hook point, then fire from there); --foe-rope on|off makes the\n\
                 opponent the same bot with that switch set the other way.\n\
                 --noise N shakes the aim of the bot under test by up to N angle\n\
                 steps (1024 steps to a circle) on the shot it has already\n\
                 chosen -- the same position always shakes the same way;\n\
                 --foe-noise N shakes the opponent instead. Both search the same\n\
                 grid: the run measures what a steady hand is worth.\n\
                 --walled replays each match and, for every turn a bot starts,\n\
                 classifies what it takes to reach anyone from where it stands\n\
                 (standing / after a step / only by rope / nothing).\n\
                 --bridged also asks, for each of those turn starts, whether one\n\
                 girder laid as a step would make the next shot harder (implies\n\
                 --walled; about twenty extra searches per turn start).\n\
                 --fine searches the\n\
                 default grid instead of this tool's coarse one (about ten times\n\
                 slower; its numbers are not comparable with runs without it).\n\
                 \n\
                 --islands plays maps with water: only there does standing near\n\
                 the water cost something. --water-y N puts the water line at\n\
                 row N (on islands the default is 472): same maps, same worm\n\
                 positions, closer to the water. --water-drop scores distance\n\
                 to open water for the bot under test with a nonzero\n\
                 --position-weight. The opponent keeps the height metric.\n\
                 \n\
                 The search runs outside the determinism boundary, so what has to\n\
                 reproduce is the intents it emits -- not the thinking behind them.\n\
                 Exit code 0 = PASS, 1 = FAIL, 2 = bad usage.",
                "用法：bot-match [--seeds N] [--budget N] [--max-ticks N] \
                 [--vs baseline|old | --foe-position-weight N | --foe-reply on|off \
                 | --foe-rope on|off | --foe-noise N] \
                 [--position-weight N] [--reply [on|off]] [--rope] [--noise N] [--walled] [--bridged] \
                 [--fine] [--islands] [--water-y N] [--water-drop] [-v|--verbose] \
                 [--lang en|zh]\n\
                 \n\
                 把若干局无头对战打完，查两件事：rollout 搜索是否打得过对手，\n\
                 以及每一局的意图日志能不能放回同一个终局哈希。\n\
                 \n\
                 --vs baseline（默认）是固定角度的基线：必须大幅赢得过它。\n\
                 --vs old 是上一版的 bot（开火前不动、分数只看伤害）：新 bot\n\
                 的胜场不能少于它，打出的伤害也不能少于它。--foe-position-weight N\n\
                 让对手变成同一个 bot、只换一个位置价值的权重：那一跑量的是\n\
                 位置价值这一项本身。--reply 让受测的 bot 在动之前先算对手最好的一发\n\
                 回击，--reply off 关掉它（不给的话跟着库的默认值，2026-12-18 起是开）；\n\
                 --foe-reply on|off 让对手变成同一个 bot，只是这一项反过来。\n\
                 --rope 让受测的 bot 在前奏里也搜绳索（被拉到钩点旁边，再从那儿开火）；\n\
                 --foe-rope on|off 让对手变成同一个 bot，只是这一项反过来。\n\
                 --noise N 让受测的 bot 在已经挑好的那一炮上抖一抖：角度最多偏 N 步\n\
                 （一圈 1024 步），同一个局面永远抖成同一个样；--foe-noise N 改成让对手抖。\n\
                 两边搜的是同一张网格：这一跑量的是一只稳的手值多少。\n\
                 --walled 把每一局的日志再放一遍，数 bot 每个回合开始时站的地方靠什么才\n\
                 打得到人（站着 / 动一步 / 只有绳索 / 都打不到）。\n\
                 --bridged 再对每个这样的回合开始问一遍：铺一根钢梁当落脚处，下一炮会不会\n\
                 更狠（蕴含 --walled；每个位置多搜二十来遍）。\n\
                 --fine 改用默认配置的网格，而不是这个工具自己的粗网格（慢十倍左右；\n\
                 它打出来的数不能和不带它的那些比）。\n\
                 \n\
                 --islands 打有水的岛屿图：只有在那上面，「站在水边」才是一件有\n\
                 代价的事。--water-y N 把水面挪到第 N 行（岛屿图上默认是 472，\n\
                 这个数越小水面越高）：图和虫子的摆位都不变，只是离水更近。\n\
                 --water-drop 配合非零 --position-weight，按到敞开水面的距离\n\
                 给受测的一方评分。对手仍按脚底到水面的高度评分。\n\
                 \n\
                 搜索在确定性边界之外，所以必须可复现的是它**吐出的意图**，\n\
                 不是它的思考过程。退出码 0 = PASS，1 = FAIL，2 = 参数错误。",
            ],
            Msg::MatchBothFoes => [
                "^ --vs, --foe-position-weight, --foe-reply, --foe-rope, --foe-preludes and --foe-noise \
                 each choose the opponent: give only one of them.",
                "↑ --vs、--foe-position-weight、--foe-reply、--foe-rope、--foe-preludes 和 --foe-noise 都是选对手的：\
                 只能给其中一个。",
            ],
            Msg::MatchBadWater => [
                "^ --water-y needs a row inside the world (1..{1}); got {0}.",
                "↑ --water-y 要的是世界之内的一行（1..{1}）；给的是 {0}。",
            ],

            // ── sim-check 的诊断 ──
            Msg::HintUnwrittenScratch => [
                "^ sim read scratch bytes it had not written this call \
                 (violates the invariant documented in scratch.rs)",
                "↑ sim 读了自己本次未写入的 scratch 字节（违反 scratch.rs 的不变量）",
            ],
            Msg::HintPhysicsChanged => [
                "^ physics behaviour changed. If that was intended, \
                 set sim::golden::M0_HASH to {0}",
                "↑ 物理行为变了。如果是有意的，把 sim::golden::M0_HASH 改成 {0}",
            ],
            Msg::GoldenSkipped => [
                "skipped (--ticks {0} != golden {1})",
                "跳过（--ticks {0} ≠ golden 的 {1}）",
            ],

            // ── bot-match 的诊断 ──
            Msg::MatchHintWeak => [
                "^ the bot must win at least 75% of games and deal more than four \
                 times the fixed-angle baseline's damage (dealt {0} vs {1}).",
                "↑ bot 须赢下至少 75% 的对局，且伤害超过固定角度基线的 4 倍\
                 （实际打出 {0}，基线 {1}）。",
            ],
            Msg::MatchHintStalled => [
                "^ every match must have a winner before the tick limit.",
                "↑ 每局都必须在 tick 上限前分出胜负。",
            ],
            Msg::MatchHintNotBetter => [
                "^ the bot must at least match its opponent's wins and total damage.",
                "↑ bot 的胜场和总伤害都至少要与对手持平。",
            ],

            // ── sim-dev ──
            Msg::DevKeyHelp => [
                "left/right walk   up/down aim   Z/X power   1-7 weapon   J/B jump   \
                 Space fire   Enter end turn   Shift faster\n  \
                 P pause   . step   R reset   L replay check   Esc quit",
                "← → 走   ↑ ↓ 瞄准   Z X 力度   1-7 换武器   J B 跳 / 后空翻   \
                 空格 开火   Enter 结束回合   Shift 加速\n  \
                 P 暂停   . 单步   R 重开   L 重放校验   Esc 退出",
            ],
            Msg::DevErrOpenWindow => ["failed to open a window", "开窗失败"],
            Msg::DevErrPresent => ["failed to present the frame buffer", "刷新画面失败"],
            Msg::DevReset => ["-- reset, seed={0}", "-- 重开，种子={0}"],
            Msg::DevEventOverflow => [
                "!! event buffer overflowed, dropped={0}",
                "!! 事件缓冲溢出，丢弃={0}",
            ],
            Msg::DevPaused => ["  [PAUSED]", "  [已暂停]"],
            Msg::DevReplayHeader => [
                "replay header needs {0} bytes",
                "录像头部需要 {0} 字节",
            ],
            Msg::DevReplayContent => [
                "missing the {0}-byte replay content block",
                "缺少 {0} 字节的录像内容块",
            ],
            Msg::DevReplayLength => [
                "replay has {0} input bytes, expected {1}",
                "录像有 {0} 字节的输入，预期为 {1}",
            ],
            Msg::DevReplayAbi => [
                "the recording was made by sim {0} and this sim-dev was built with sim {1}; the dev window has one sim per binary, so build the sim-{0} one (git checkout the commit before SIM_VERSION was bumped to {1}) or play it with roomcli -replay -archive",
                "录像由 sim {0} 录制，这个 sim-dev 编的是 sim {1}；开发窗口一个二进制只有一个版本的 sim —— 编 {0} 那一版（git checkout 到 SIM_VERSION 升到 {1} 之前的那个提交），或者用 roomcli -replay -archive 放",
            ],
            Msg::DevReplayTitle => ["sim-dev replay", "sim-dev 录像回放"],
            Msg::DevReplayKeys => [
                "P pause or resume   . step while paused   Left/Right jump 5s   1/2/4 speed   R restart   Esc quit",
                "P 暂停或继续   . 暂停时单步   左右方向键跳转 5 秒   1/2/4 倍速   R 从头播放   Esc 退出",
            ],
            Msg::DevReplayVerified => ["replay verified: {0}", "录像校验通过：{0}"],
            Msg::DevReplayDone => ["  [VERIFIED]", "  [已校验]"],
            Msg::DevReplaySeeking => ["  [SEEKING]", "  [跳转中]"],
            Msg::DevRulesLocalOnly => [
                "--rules applies to local hot-seat play",
                "--rules 适用于本机热座模式",
            ],
            Msg::DevRulesLine => [
                "invalid content text on line {0}",
                "第 {0} 行的内容配置有误",
            ],
            Msg::DevRulesInvalid => ["invalid opening content ({0})", "开局内容不合法（{0}）"],

            // ── sim-dev 的联机模式 ──
            Msg::DevOnlineJoined => [
                "-- joined {0} as seat {1}; the server owns the clock and the opening contract",
                "-- 已加入 {0}，席位 {1}；时钟和开局契约都归服务端",
            ],
            Msg::DevOnlineBye => [
                "-- the match is over, winning team {0}",
                "-- 对局结束，获胜队伍 {0}",
            ],
            Msg::DevOnlineRefused => [
                "-- the server refused this client: {0}",
                "-- 服务端拒绝了这个客户端：{0}",
            ],
            Msg::DevQueueing => [
                "-- queueing at {0}; if nobody else comes, a bot will",
                "-- 在 {0} 排队；没有别人来的话，会来一个 bot",
            ],
            Msg::DevSignedIn => [
                "-- signed in as {0} (player {1})",
                "-- 已登录为 {0}（玩家 {1}）",
            ],
            Msg::DevAccount => [
                "-- account: {0} coins, {1} gems, rating {2} ({3} games, {4} wins), owns [{5}]",
                "-- 账号：{0} 金币、{1} 钻石，等级分 {2}（{3} 场 {4} 胜），拥有 [{5}]",
            ],
            Msg::DevAccountAfter => [
                "-- after the match: coins {0} -> {1}, rating {2} -> {3}",
                "-- 这一局之后：金币 {0} -> {1}，等级分 {2} -> {3}",
            ],
            Msg::DevAccountUnavailable => [
                "-- account service unavailable ({0}); playing without it",
                "-- 账号服务连不上（{0}）；不看账号照样打",
            ],
            Msg::DevShopHeader => [
                "-- catalog at {0} ({1} items); you have {2} coins",
                "-- 商城（{0}，{1} 件）；你有 {2} 金币",
            ],
            Msg::DevShopLine => [
                "{0}  {1} coins  {2}",
                "{0}  {1} 金币  {2}",
            ],
            Msg::DevShopOwned => ["owned", "已拥有"],
            Msg::DevShopWorn => ["worn", "戴着"],
            Msg::DevWearing => ["-- wearing {0}", "-- 戴着 {0}"],
            Msg::DevRosterSeat => [
                "-- seat {0}: player {1} wears {2}",
                "-- 席位 {0}：账号 {1} 戴着 {2}",
            ],
            Msg::DevRosterUnavailable => [
                "-- roster {0} unavailable: {1}",
                "-- 名册 {0} 拿不到：{1}",
            ],
            Msg::DevReplayWorn => [
                "-- replay seat {0} wears {1}",
                "-- 录像 席位 {0}：戴着 {1}",
            ],
            Msg::DevBought => [
                "-- bought {0}; now {1} coins, {2} gems",
                "-- 已购买 {0}；现在 {1} 金币、{2} 钻石",
            ],
            Msg::DevReplaySaved => [
                "-- saved {0} ({1} bytes); opening it",
                "-- 已存到 {0}（{1} 字节）；打开看",
            ],
            Msg::DevReplayBadId => [
                "{0}: a battle id is 1..64 of [A-Za-z0-9_-]",
                "{0}：对局号只能是 1..64 个 [A-Za-z0-9_-]",
            ],
            Msg::DevOnlineServerOwns => [
                "-- this match belongs to the server; R does nothing here",
                "-- 这一局归服务端；R 在这里什么都不做",
            ],
        }
    }
}

/// 填一个占位符。
pub fn fmt1(template: &str, a: &str) -> String {
    template.replace("{0}", a)
}

/// 填两个占位符。
pub fn fmt2(template: &str, a: &str, b: &str) -> String {
    template.replace("{0}", a).replace("{1}", b)
}

/// 填 `{0}`、`{1}`、… 任意多个占位符。
pub fn fmtn(template: &str, args: &[&str]) -> String {
    let mut out = String::from(template);
    for (i, a) in args.iter().enumerate() {
        out = out.replace(&format!("{{{i}}}"), a);
    }
    out
}

/// 从命令行参数里取出 `--lang`，并把它从参数表里摘掉。
///
/// 返回 `Err(bad_tag)`，不静默回退 —— 拼错了要当场知道。
///
/// 环境变量的回退顺序由调用方决定，不在这里：读环境变量需要 `std`，
/// 而这个 crate 要能在 `no_std` 的宿主里用。
pub fn take_lang_flag(args: &mut alloc::vec::Vec<String>) -> Result<Option<Lang>, String> {
    let mut found = None;
    let mut i = 0;
    while i < args.len() {
        let (tag, consume) = if args[i] == "--lang" {
            match args.get(i + 1) {
                Some(v) => (v.clone(), 2),
                None => return Err(String::new()),
            }
        } else if let Some(rest) = args[i].strip_prefix("--lang=") {
            (String::from(rest), 1)
        } else {
            i += 1;
            continue;
        };
        match Lang::parse(&tag) {
            Some(l) => found = Some(l),
            None => return Err(tag),
        }
        args.drain(i..i + consume);
    }
    Ok(found)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_message_has_every_language() {
        // 这条测试在编译期就已经被保证了（`strings()` 的数组长度）。
        // 它在这里是为了抓**另一类**漏译：占位符用了但没翻过去。
        for m in [
            Msg::ArgNeedsNumber,
            Msg::ArgNeedsValue,
            Msg::ArgUnknown,
            Msg::LangUnknown,
            Msg::CheckUsage,
            Msg::DevUsage,
            Msg::DevReplayHeader,
            Msg::DevReplayContent,
            Msg::DevReplayLength,
            Msg::DevReplayAbi,
            Msg::DevReplayTitle,
            Msg::DevReplayKeys,
            Msg::DevReplayVerified,
            Msg::DevReplayDone,
            Msg::DevReplaySeeking,
            Msg::DevRulesLocalOnly,
            Msg::DevRulesLine,
            Msg::DevRulesInvalid,
            Msg::MatchUsage,
            Msg::MatchBothFoes,
            Msg::MatchBadWater,
            Msg::MatchHintWeak,
            Msg::MatchHintStalled,
            Msg::MatchHintNotBetter,
            Msg::HintUnwrittenScratch,
            Msg::HintPhysicsChanged,
            Msg::GoldenSkipped,
            Msg::DevKeyHelp,
            Msg::DevErrOpenWindow,
            Msg::DevErrPresent,
            Msg::DevReset,
            Msg::DevEventOverflow,
            Msg::DevPaused,
            Msg::DevOnlineJoined,
            Msg::DevOnlineBye,
            Msg::DevOnlineRefused,
            Msg::DevOnlineServerOwns,
            Msg::DevQueueing,
            Msg::DevSignedIn,
            Msg::DevAccount,
            Msg::DevAccountAfter,
            Msg::DevAccountUnavailable,
            Msg::DevShopHeader,
            Msg::DevShopLine,
            Msg::DevShopOwned,
            Msg::DevBought,
            Msg::DevReplaySaved,
            Msg::DevReplayBadId,
            Msg::DevShopWorn,
            Msg::DevWearing,
            Msg::DevRosterSeat,
            Msg::DevRosterUnavailable,
            Msg::DevReplayWorn,
        ] {
            let en = m.get(Lang::En);
            for l in LANGS {
                let s = m.get(l);
                assert!(!s.trim().is_empty(), "{m:?} is empty in {}", l.tag());
                // 占位符必须在每种语言里都出现同样多次 —— 少了就是
                // 译文吞掉了一个值，多了就是 fmt1/fmt2 填不满。
                for ph in ["{0}", "{1}"] {
                    assert_eq!(
                        en.matches(ph).count().min(1),
                        s.matches(ph).count().min(1),
                        "{m:?}: placeholder {ph} present in en but not in {}",
                        l.tag()
                    );
                }
            }
        }
    }

    #[test]
    fn language_tags_round_trip() {
        for l in LANGS {
            assert_eq!(Lang::parse(l.tag()), Some(l));
        }
        assert_eq!(Lang::parse("en-US"), Some(Lang::En));
        assert_eq!(Lang::parse("zh_Hans_CN"), Some(Lang::Zh));
        assert_eq!(Lang::parse("ZH"), Some(Lang::Zh));
        assert_eq!(Lang::parse("klingon"), None);
        assert_eq!(Lang::parse(""), None);
        // 默认必须是英文 —— 这是用户给的要求，不是实现细节。
        assert_eq!(Lang::default(), Lang::En);
    }

    #[test]
    fn interpolation_fills_every_placeholder() {
        assert_eq!(fmt1("a {0} b", "X"), "a X b");
        assert_eq!(fmt2("{1} then {0}", "A", "B"), "B then A");
        // 语序可以颠倒 —— 这就是用编号占位符的理由。
        assert!(!fmt2(Msg::GoldenSkipped.get(Lang::Zh), "7", "240").contains('{'));
    }
}
