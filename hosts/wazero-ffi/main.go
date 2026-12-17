// wazero-ffi —— 验收 ③ 的**后半**：wazero 经 sim-ffi 的指针接口驱动 sim。
//
// ③ 原文是「wazero 加载 sim.wasm，步进 10,000 tick，hash 与原生一致」，
// 而它是两件事：
//
//	wasm 里的 sim 算出同一个哈希  ← hosts/wazero-check。能推翻选型的那一半。
//	宿主经 FFI 指针驱动它          ← 本程序。管线的那一半。
//
// 两个程序的区别不是"更彻底"，是**跑的根本不是同一条路径**：
//
//	wazero-check  跑 sim-check 这个 WASI command module，解析它打印的文字。
//	              sim 自己分配缓冲、自己喂输入、自己判对错，宿主只读 stdout。
//	wazero-ffi    跑 sim_ffi.wasm —— 没有 main，没有 WASI，没有 stdout。
//	              线性内存里的三块缓冲由**宿主**切出来，输入由宿主填字节，
//	              事件由宿主解字节，地形由宿主按矩形取。
//
// 后者是 Unity 将来要走的那条路（§9.2：壳只调这几个函数），也是服务端
// 房间要走的那条路（§7.1：sim 跑在 wasm 沙箱里）。它没被执行过的时候，
// "FFI 契约是对的"这句话只是一个推测。
//
// ## 它检查什么
//
//	imports  模块的导入表是空的 —— sim 不需要任何宿主能力
//	sizes    11 个尺寸查询和宿主自己那几个镜像结构体逐个对上
//	mirrors  同上，加上事件缓冲容量和 RenderView 那条偏移公式
//	caps     5 个容量查询（席位、虫子、武器、投影）和宿主的循环上界一致
//	names    宿主那张手抄的事件 kind 表 == sim 的（编号和名字都比）
//	spec     宿主自己填的 24 字节开局契约 == sim_golden_spec 给的参考字节
//	script   宿主自己填的 InputFrame 字节 == sim_golden_script 给的参考字节
//	cell     三种**字节级**预填给出同一个哈希（见下）
//	golden   那个哈希 == sim_golden_hash()（只在跑满 golden tick 数时）
//	expect   那个哈希 == -expect 给的数（换了 tick 数之后的跨目标判据）
//	events   终结事件数 + 钩住绳的次数 + 还在空中的 == 发射数，dropped == 0，
//	         没有未知的 kind，而且 WormDied 总是紧跟在 WormDamaged 后面（壳要靠这条）
//	m2       回合真的在转、真的有虫子掉血（只在跑满 golden tick 数时）
//	kinds    按 kind 分的计数（只是诊断，不参与判定）
//	terrain  blit(整张图) 的 FNV == sim_hash_segments() 的 terrain 段
//	         每块脏矩形单独 blit 的结果 == 整张图里对应的那个窗口
//	         每个爆心在终局的场里是空气
//	view     sim_render_view 的 tick 和跑的 tick 数一致
//	rejoin   半局的 State 字节搬进第二个实例、配一块敌意 scratch 接着跑，
//	         逐 tick 逐字节相同 —— 模拟的状态全在 State 里（§3.5b）
//	undo     每 20 tick 投机往前跑 16 tick 再回滚，531,248 字节逐字节还原，
//	         整局哈希不变；**不回滚的那一次必须让字节变**（§8.2 ③ / §16.4）
//	replay   golden 那一局写成一个磁盘上的 .wrpl、读回来放一遍，哈希相同；
//	         改一个字节的 magic → BadMagic，翻一帧输入的一个位 → StateHash
//
// 「终结数 **+ 钩住数 + 钢梁数 + 还在空中的** == 发射数」而不是「终结数 == 发射数」：
// 短的 tick 数不够最后那发正上方满力度的炮弹落回来。写成后者，这条检查
// 就只在某一个 tick 数下成立 —— 而一条那样的不变量迟早会被人用一个新的
// tick 数"证伪"，然后被改松。钩住数是剧本里那一帧甩绳的回执、钢梁数是
// 铺钢梁那一帧的回执（见 `firedShots`）。
//
// `m2` 那一条问的是另一个问题：**哈希相等不蕴含有游戏**。一个从不换手、
// 谁也不掉血的场景的哈希一样稳定，而只被 `cargo test` 覆盖的路径从来没有
// 在 wasm / Linux / arm64 上跑过（§3.5）。
//
// ## 为什么预填是字节级的，而 sim-check 里是字段级的
//
// 这不是第 13 格矩阵，是换了一维。`sim::golden::fill_scratch` 按**字段**
// 预填（`visited`、`spans`、`n_spans`），所以它天然漏掉任何它不知道的字段；
// 这里宿主拿到的只是一段裸内存，整段刷成 0x00 / 0xFF / 伪随机，
// **漏不掉任何字段**。代价是这边的"随机"和那边的不是同一串数 —— 不要紧，
// 判据是"三种预填给出同一个哈希"，不是"和某一串特定的垃圾一致"。
//
// 顺带：预填盖住的不只是 scratch，连 `state` 和事件缓冲一起刷。于是
// 这里也验了 `State::init` 必须写满每一个字段（§3.2）—— 经指针路径验，
// 而不是在 Rust 测试里验。
//
// ## 为什么默认不和原生那一列比
//
// 期望答案 `sim_golden_hash()` 跟着场景一起住在 sim 里（`sim::golden`
// 的理由 #3）。于是 `RESULT PASS` 已经蕴含"等于 M0_HASH"，而原生那一列
// 也等于同一个常量 —— 少一条可能出错的信道，少一个要先构建的二进制。
//
// 例外是换了 tick 数的时候：golden 哈希只对它自己的 tick 数（`sim_golden_ticks`，1000）有意义，这时唯一
// 还活着的跨目标判据得由外面递进来，就是 `-expect`（`scripts/matrix.sh`
// 从原生那一列读它）。
//
// 用法（从仓库根目录）：
//
//	cargo build --release -p sim-ffi --target wasm32-unknown-unknown
//	go run ./hosts/wazero-ffi
//	go run ./hosts/wazero-ffi -ticks 10000 -expect 0x… -v
//
// （`-expect` 的那个数由 `scripts/matrix.sh 10000` 从原生那一列算出来，
// 这里不写一个具体值 —— 一个过期的十六进制数比没有更坏。）
//
// 退出码 0 = 全部通过，1 = 有检查失败，2 = 宿主自己没跑起来。
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// ── 宿主侧的协议镜像 ────────────────────────────────────────────
//
// 下面这几个常量和结构体是**宿主对协议的理解**，不是从 sim 那边拿来的。
// 它们和 sim 的尺寸查询逐个比对（见 checkSizes）—— 一边改了另一边没改，
// 报出来的是"尺寸不符"，而不是一个没人看得懂的哈希不一致。

// hostSimVersion 是本宿主实现的那个版本。**不一致要拒绝开局，不是容忍**
// （§5.6：版本倾斜不是要容忍，是要禁止）。
// 3：`Welcome` 带内容（武器表 + 规则表）。这个宿主不走联机，但它和 sim 对的是同一个版本号。
const hostSimVersion = 3

const (
	inputFrameSize  = 20
	eventSize       = 16
	eventHeaderSize = 8 // len: u32, dropped: u32
	rectSize        = 8
	// RenderView 的三块：`Turn`、每只虫子、每发抛射物。
	// 宿主按偏移解那段字节，而偏移是**算出来的**（见 renderViewSize）——
	// 于是 sim 侧加一个字段的症状是"尺寸不符"，不是"虫子画在了奇怪的地方"。
	turnSize       = 20
	wormViewSize   = 12
	projViewSize   = 20
	viewHeaderSize = 8 // tick: u32, proj_count: u32
	maxWorms       = 16
	maxProjView    = 256
	// RenderView 的尾巴：钢梁一局每队几根（u16）+ 每队还剩几根（u16 × 队数）+ 2 字节对齐。
	// 宿主只在 runScenario 里数一次（上限 − 剩余 = 这一局铺了几根，见 events 那条不变量）；
	// 尺寸要算对，否则 sim 加 / 减一个字段时这里不红。
	girderTailSize = 2 + 2*maxTeams + 2
	maxTeams       = 4
	renderViewSize = viewHeaderSize + turnSize + wormViewSize*maxWorms + projViewSize*maxProjView + girderTailSize
	// 开局契约。M1 时是 16 —— M2 加了 turn_ticks 和三个席位字段。
	simSpecSize      = 24
	fxFracBits       = 16
	singleRectBufCap = 64 << 10 // 一次爆炸的上传上限，见 uploadCarved
)

// 事件 kind。**数值永不复用、永不重排**（`sim::EventKind`）。
//
// 这几个数字由 `checkKinds` 逐个和 sim 对过 —— 它们是**手抄**的，而我第一次
// 就抄错了（把 5..9 当成了 TurnBegan/TurnEnded/WormDamaged/WormDied/GameOver，
// 真实顺序是先伤害再回合）。抄错的症状是 `kinds` 那一行写着
// "TurnBegan=1 WormDamaged=6"，每个数字都合法、每条检查都通过，
// 只有标签是错的 —— 而那正是宿主侧诊断最该可信的时候。
const (
	evImpact       = 1
	evOutOfBounds  = 2
	evSubstepLimit = 3
	evTerrainCarve = 4
	evWormDamaged  = 5
	evWormDied     = 6
	evTurnBegan    = 7
	evTurnEnded    = 8
	evGameOver     = 9
	evRopeAttached = 10
	// 宿主认识的最大 kind。`checkKinds` 会验 sim 也只到这里 ——
	// sim 多了一个事件类型而宿主没跟上，报出来的是一行"kinds"，
	// 不是一个被 default 分支吃掉的计数。
	evMax = evRopeAttached
)

func kindName(k uint8) string {
	switch k {
	case evImpact:
		return "Impact"
	case evOutOfBounds:
		return "OutOfBounds"
	case evSubstepLimit:
		return "SubstepLimit"
	case evTerrainCarve:
		return "TerrainCarved"
	case evWormDamaged:
		return "WormDamaged"
	case evWormDied:
		return "WormDied"
	case evTurnBegan:
		return "TurnBegan"
	case evTurnEnded:
		return "TurnEnded"
	case evGameOver:
		return "GameOver"
	case evRopeAttached:
		return "RopeAttached"
	}
	// `EventKind::from_u8` 在 Rust 侧返回 Option；宿主侧的对应物就是这条分支。
	// 一个坏字节是一个诊断，不是一次崩溃。
	return ""
}

// inputFrame 是 §5.1 那 20 个字节。宿主**自己填**，不从 sim 那边拷 ——
// 真实路径上这个结构体是服务端填的（§5.2），Unity 侧是 C# 填的。
// 填错一个字段的症状就是哈希不一致，所以这件事必须由宿主做一遍。
type inputFrame struct {
	tick   uint32
	angle  uint16
	power  uint16
	x      int16
	y      int16
	weapon uint16
	kind   uint8
	slot   uint8
}

func (f inputFrame) encode(b []byte) {
	binary.LittleEndian.PutUint32(b[0:], f.tick)
	binary.LittleEndian.PutUint16(b[4:], f.angle)
	binary.LittleEndian.PutUint16(b[6:], f.power)
	binary.LittleEndian.PutUint16(b[8:], uint16(f.x))
	binary.LittleEndian.PutUint16(b[10:], uint16(f.y))
	binary.LittleEndian.PutUint16(b[12:], f.weapon)
	b[14] = f.kind
	b[15] = f.slot
	// _pad: [u8; 4]。**必须清零** —— 它进哈希。
	copy(b[16:20], []byte{0, 0, 0, 0})
}

// 五种意图（`sim::IntentKind`）。
const (
	intentMove    = 1
	intentAim     = 2
	intentFire    = 3
	intentUseItem = 4
	intentEndTurn = 5
)

// 五个构造器，逐个镜像 `InputFrame::walk/aim/select/fire/end_turn`。
//
// 每个意图的参数塞在哪个字段是契约的一部分：走路的方向在 `x` 里、
// 武器槽位在 `weapon` 里 —— 和 `angle` 对 `Aim` 完全同一个位置。
// 塞错字段的症状是**那条输入静默无效**（sim 读到 0），而一个什么都没做的
// 回合在哈希上看起来和一个做对了的回合一样稳定。checkScript 是这件事的闸。

func walk(tick uint32, slot uint8, dir int16) inputFrame {
	return inputFrame{tick: tick, x: dir, kind: intentMove, slot: slot}
}

func aim(tick uint32, slot uint8, angle, power uint16) inputFrame {
	return inputFrame{tick: tick, angle: angle, power: power, kind: intentAim, slot: slot}
}

func selectWeapon(tick uint32, slot uint8, weapon uint16) inputFrame {
	return inputFrame{tick: tick, weapon: weapon, kind: intentUseItem, slot: slot}
}

// fire **不带任何参数**：角度、力度、武器都已经在 `State` 里，炮口 sim
// 自己算（§4.1）。M0 时它带六个参数，其中四个是 sim 已经知道的。
func fire(tick uint32, slot uint8) inputFrame {
	return inputFrame{tick: tick, kind: intentFire, slot: slot}
}

func endTurn(tick uint32, slot uint8) inputFrame {
	return inputFrame{tick: tick, kind: intentEndTurn, slot: slot}
}

// 回合 2 / 3 / 4 / 6 / 7 的输入落在哪个 tick（`sim::golden` 里的 T2…T7）。
// 这几个数是**量出来的**，不是算出来的 —— 一发炮弹飞多久取决于风。
const (
	t2 = 180
	t3 = 260
	t4 = 395
	t6 = 820
	t7 = 928
)

// hostScript 是宿主自己写的那份 golden 场景输入，镜像 `sim::golden::M0_SCRIPT`。
//
// 刻意不从 `sim_golden_script` 拿来直接用：宿主自己填字节才是真实路径。
// 那个函数的用途是**对照** —— 两份一比，"宿主把布局填错了"和"场景本身
// 改了"就是两条不同的诊断，而不是同一个"哈希不对"。
//
// 七个回合，六次 `Fire`（队伍序列 0 1 0 1 0 1 0 来自 `worm::team_of` 的交错
// 槽位，宿主不需要知道"该谁了"—— `slot` 由场景写死，sim 自己校验）。
var hostScript = []inputFrame{
	// 回合 1：槽 0（队 0）—— 走路、选迫击炮、瞄、开火
	walk(1, 0, 1),
	walk(20, 0, 0),
	selectWeapon(22, 0, 2),
	aim(24, 0, 870, 40_000),
	fire(26, 0),
	// 回合 2：槽 1（队 1）—— 近距离平射，自己炸自己
	aim(t2, 1, 32, 20_000),
	fire(t2+2, 1),
	// 回合 3：槽 4（队 0）—— 手雷高抛，引信空爆
	selectWeapon(t3, 0, 1),
	aim(t3+2, 0, 832, 60_000),
	fire(t3+4, 0),
	// 回合 4：槽 5（队 1）—— 甩一根绳（槽 7，朝右上），落稳之前就交棒
	selectWeapon(t4-8, 1, 7),
	aim(t4-6, 1, 976, 40_000),
	fire(t4-4, 1),
	endTurn(t4, 1),
	// 回合 5：槽 8（队 0）—— **一条输入都没有**，覆盖超时换手
	// 回合 6：槽 9（队 1）—— 满力度打出世界边界
	selectWeapon(t6, 1, 2),
	aim(t6+2, 1, 900, 65_535),
	fire(t6+4, 1),
	// 回合 7：槽 12（队 0）—— 在头顶铺一根钢梁（槽 8，正上、四分之一力度）
	selectWeapon(t7, 0, 8),
	aim(t7+2, 0, 768, 16_384),
	fire(t7+4, 0),
}

// firedShots 数剧本里的 `Fire` 条数 —— 打出炮弹的、甩绳的、铺钢梁的都算。
//
// **不是 `len(hostScript)`**：M2 的剧本里大部分输入（走、瞄、选、结束回合）
// 不产生抛射物。用长度的话，往剧本里加一条走路输入就会让下面那条
// 「终结数 + 钩住数 + 钢梁数 + 空中数 == 发射数」以"炮弹少了一发"的样子变红。
//
// 绳索那一帧 `Fire` 不产生抛射物，它的回执是一个 `RopeAttached`；钢梁那一帧
// 也是，它的回执是 `RenderView` 尾巴里剩下的根数。所以那条不变量的左边各多
// 一项。甩了没钩住、铺不下去的话左边少一项，照样红。
func firedShots() int {
	n := 0
	for _, f := range hostScript {
		if f.kind == intentFire {
			n++
		}
	}
	return n
}

// fxRatio 是 `Fx::ratio` 的宿主侧对应物：Q16.16 的有理数字面量。
//
// 只用在开局契约上（重力），不在热路径上 —— 宿主侧**没有**第二处定点数
// 运算，因为宿主侧没有物理（§9.4）。
func fxRatio(num, den int32) int32 {
	v := (int64(num) << fxFracBits) / int64(den)
	if v < 0 && (int64(num)<<fxFracBits)%int64(den) != 0 {
		v-- // 向 -∞ 取整，和 `Fx` 全局约定一致
	}
	return int32(v)
}

// ── FNV-1a：宿主侧唯一需要的"算法" ──────────────────────────────
//
// 用来验 blit 出来的地形字节和进哈希的那些字节是同一批。12 行，和
// `sim::hash` 里那份是同一个标准算法 —— 这不是"又一份实现"，
// FNV-1a 没有实现自由度。

const (
	fnvOffset = 0xcbf2_9ce4_8422_2325
	fnvPrime  = 0x1000_0000_01b3
)

func fnv1a(b []byte) uint64 {
	h := uint64(fnvOffset)
	for _, c := range b {
		h ^= uint64(c)
		h *= fnvPrime
	}
	return h
}

// ── 预填模式 ────────────────────────────────────────────────────

type prefill struct {
	name string
	fill func(b []byte)
}

var prefills = []prefill{
	{"zero", func(b []byte) { clear(b) }},
	{"ff", func(b []byte) {
		for i := range b {
			b[i] = 0xFF
		}
	}},
	{"prng", func(b []byte) {
		// 固定种子 —— 垃圾也必须是可复现的垃圾，否则失败不可调。
		s := uint64(0xDEAD_BEEF_CAFE_F00D)
		for i := range b {
			// splitmix64
			s += 0x9E37_79B9_7F4A_7C15
			z := s
			z = (z ^ (z >> 30)) * 0xBF58_476D_1CE4_E5B9
			z = (z ^ (z >> 27)) * 0x94D0_49BB_1331_11EB
			b[i] = byte(z >> 31)
		}
	}},
}

// ── 线性内存里的那块竞技场 ──────────────────────────────────────
//
// 真实宿主也是这么干的：**内存由宿主分配一次，之后每 tick 零分配**
// （§3.1b）。这里"分配"就是 memory.grow 一次，然后自己切。
//
// 契约（sim-ffi 模块头）要求四块缓冲 8 字节对齐且互不重叠。grow 返回的
// 基址是页对齐的，再让每段按 8 对齐 —— 于是这两条是算出来的，不是赌来的。

type arena struct {
	mem  api.Memory
	base uint32
	next uint32
}

func (a *arena) alloc(n uint32) uint32 {
	off := (a.next + 7) & ^uint32(7)
	a.next = off + n
	return off
}

type layout struct {
	state, scratch, events  uint32
	state2, scratch2        uint32
	inputs, refInputs       uint32
	view, rect, segs        uint32
	spec, refSpec           uint32
	whole, rectBuf          uint32
	wholeLen, rectBufLen    uint32
	inputsLen, refInputsLen uint32
	stateLen, scratchLen    uint32
	undo, undoLen           uint32
	rpHdr, rpFrames, rpHash uint32
	rpHdrLen, rpFramesLen   uint32
	base, total             uint32
}

// ── 宿主 ────────────────────────────────────────────────────────

type host struct {
	ctx  context.Context
	mod  api.Module
	mem  api.Memory
	l    layout
	fns  map[string]api.Function
	pass bool
}

func (h *host) fn(name string) api.Function {
	f, ok := h.fns[name]
	if !ok {
		f = h.mod.ExportedFunction(name)
		if f == nil {
			die("the module does not export %s", name)
		}
		h.fns[name] = f
	}
	return f
}

// call 把一次 trap 当成宿主自己的致命错误。
//
// 理由：sim 不该 trap。它是 no_std、无分配、显式饱和的纯函数，所有越界
// 都在契约里被排除。真 trap 了，那不是一次"检查失败"，而是上面那句话错了。
func (h *host) call(name string, args ...uint64) uint64 {
	res, err := h.fn(name).Call(h.ctx, args...)
	if err != nil {
		die("%s trapped: %v", name, err)
	}
	if len(res) == 0 {
		return 0
	}
	return res[0]
}

func (h *host) u32(name string, args ...uint64) uint32 { return uint32(h.call(name, args...)) }
func (h *host) i32(name string, args ...uint64) int32  { return int32(uint32(h.call(name, args...))) }

func (h *host) read(off, n uint32) []byte {
	b, ok := h.mem.Read(off, n)
	if !ok {
		die("read [%#x, +%d) is outside linear memory", off, n)
	}
	return b
}

func (h *host) write(off uint32, b []byte) {
	if !h.mem.Write(off, b) {
		die("write [%#x, +%d) is outside linear memory", off, len(b))
	}
}

// check 是唯一的判定出口。**不提前退出** —— 一次跑里尽可能多的诊断，
// 因为重跑一次要重编 wasm。
func (h *host) check(ok bool, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	verdict := "OK"
	if !ok {
		verdict, h.pass = "FAIL", false
	}
	fmt.Printf("%s  %s\n", line, verdict)
}

func main() {
	root := repoRoot()
	wasmPath := flag.String("wasm",
		filepath.Join(root, "target/wasm32-unknown-unknown/release/sim_ffi.wasm"),
		"path to the sim-ffi wasm module")
	ticks := flag.Int("ticks", 0, "override the tick count (0 = use sim_golden_ticks())")
	// golden 哈希只在标准 tick 数下有意义。换了 tick 数之后还想要一个
	// 跨目标的判据，就得有人把别的那一列的哈希递过来 —— 这个 flag 就是
	// 那条路（`scripts/matrix.sh` 从原生那一列读它）。不给就只验预填一致。
	expect := flag.String("expect", "",
		"hash the run must produce, e.g. 0x247fa87564d525e7 (for non-golden -ticks)")
	verbose := flag.Bool("v", false, "print sizes, the arena layout and the export table")
	flag.Parse()

	var want uint64
	if *expect != "" {
		v, err := strconv.ParseUint(strings.TrimPrefix(*expect, "0x"), 16, 64)
		if err != nil {
			die("-expect %q is not a 64-bit hex number: %v", *expect, err)
		}
		want = v
	}

	code, err := os.ReadFile(*wasmPath)
	if err != nil {
		die("%v\n  (did you run: cargo build --release -p sim-ffi --target wasm32-unknown-unknown ?)", err)
	}

	ctx := context.Background()
	// 刻意**不**实例化 WASI：sim_ffi.wasm 不是一个 command module，它没有
	// main、没有 stdout、没有时钟。沙箱里什么都不给，是这条路径的性质，
	// 不是一个限制 —— 下面那条 imports == 0 的检查就是在断言这件事。
	rt := wazero.NewRuntime(ctx)
	defer rt.Close(ctx)

	t0 := time.Now()
	compiled, err := rt.CompileModule(ctx, code)
	if err != nil {
		die("compile: %v", err)
	}
	compileTime := time.Since(t0)

	h := &host{ctx: ctx, fns: map[string]api.Function{}, pass: true}

	fmt.Printf("module   %s  %.1f KiB  compile=%v\n",
		*wasmPath, float64(len(code))/1024, compileTime.Round(time.Millisecond))
	if *verbose {
		names := make([]string, 0, len(compiled.ExportedFunctions()))
		for n := range compiled.ExportedFunctions() {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Printf("exports  %d  %s\n", len(names), strings.Join(names, " "))
	}

	// 导入表 = 这个模块的全部权限。空表意味着它连时间都读不到，
	// 于是"宿主偷偷影响了结果"这件事在这条路径上不可能发生。
	var imports []string
	for _, f := range compiled.ImportedFunctions() {
		m, n, _ := f.Import()
		imports = append(imports, m+"."+n)
	}
	sort.Strings(imports)
	h.check(len(imports) == 0, "imports  %d %s  (sim needs no host capability)",
		len(imports), strings.Join(imports, " "))

	mod, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("sim"))
	if err != nil {
		die("instantiate: %v", err)
	}
	h.mod = mod
	if h.mem = mod.Memory(); h.mem == nil {
		die("the module does not export its memory")
	}

	h.check(h.u32("sim_version") == hostSimVersion,
		"version  sim=%d host=%d", h.u32("sim_version"), hostSimVersion)
	h.checkSizes()
	h.layoutArena(*verbose)
	h.checkKinds()
	h.checkSpec()
	h.checkScript()

	n := uint32(h.u32("sim_golden_ticks"))
	if *ticks > 0 {
		n = uint32(*ticks)
	}

	// ── 三种字节级预填，一次跑一格 ──────────────────────────────
	//
	// 地形和 RenderView 那几条只在第一格上验：它们问的是"宿主这条路径对不对"，
	// 而三格的区别只在预填 —— 同一条检查连着打三遍，读的人会开始跳过它。
	var first result
	agree := true
	for i, p := range prefills {
		r := h.runScenario(p, n, i == 0)
		if i == 0 {
			first = r
		}
		ok := r.hash == first.hash
		verdict := "OK"
		if !ok {
			verdict, agree, h.pass = "DIFFERS", false, false
		}
		fmt.Printf("cell     %-5s %#016x  %s\n", p.name, r.hash, verdict)
	}
	if !agree {
		fmt.Println("         a prefill changed the result: sim read memory it had not written")
	}

	// golden 只在跑满标准 tick 数时可比。
	golden := h.call("sim_golden_hash")
	if n == h.u32("sim_golden_ticks") {
		h.check(first.hash == golden, "golden   m0    %#016x", golden)
	} else {
		fmt.Printf("golden   skipped (%d ticks, golden is %d)\n", n, h.u32("sim_golden_ticks"))
	}
	// -expect 是换了 tick 数之后唯一还活着的跨目标判据。
	if *expect != "" {
		h.check(first.hash == want, "expect   %#016x", want)
	}

	// ── 事件流：宿主解出来的那些字节说得通吗 ────────────────────
	//
	// 不变量是「终结事件数 + 钩住数 + 钢梁数 + 还在空中的 == 发射数」，不是
	// 「终结数 == 发射数」：短的 tick 数不够最后那发正上方满力度的炮弹落回来。
	// 写成前者，这条检查就和 `-ticks` 无关 —— 而一条只在某个 tick 数下成立的
	// 不变量，迟早会被人用一个新的 tick 数"证伪"。
	//
	// 它同时把两条通道钉在一起：终结数来自**事件流**，空中数来自
	// **RenderView**，两者都经 FFI 指针取回。宿主解错任一边，这里就红。
	//
	// 发射数从剧本里**数出来**（`firedShots`），不是 `len(hostScript)`：
	// 剧本里只有 6 条是 Fire（其中一条是绳索、一条是钢梁），其余 14 条是走、
	// 瞄、选武器、结束回合。写死条数的话，哪天往剧本里加一条走路输入，这条
	// 会以"炮弹少了一发"的样子变红 —— 一个指向完全错误的地方的诊断。
	//
	// 左边的 `ropes` 是绳索那一帧的回执：`RopeAttached` 恰好一次说明钩住了。
	// `girders` 是钢梁那一帧的回执：`RenderView` 尾巴里上限减去每队剩余（2026-12-17
	// 剧本的回合 7 铺了一根）。两种不产生抛射物的 `Fire` 各有各的回执，左边都数进来。
	fired := firedShots()
	t := first.tally
	h.check(t.terminated+t.ropes+int(first.viewCount)+int(first.girders) == fired && t.carved > 0 &&
		t.dropped == 0 && t.unknown == 0 && t.orderBad == 0,
		"events   fired=%d terminated=%d rope=%d airborne=%d girders=%d carved=%d dropped=%d unknown=%d order=%d",
		fired, t.terminated, t.ropes, first.viewCount, first.girders, t.carved, t.dropped, t.unknown, t.orderBad)

	// ── M2 那半边代码在这个目标上真的跑过吗 ─────────────────────
	//
	// 哈希相等只说明"两边算出了同一个东西"，不说明那个东西里有游戏。
	// 一个**从不换手、谁也不掉血**的场景的哈希一样稳定 —— 而 §3.5 的
	// 整个理由就是：只被 `cargo test` 覆盖的路径从来没有在 wasm 上跑过。
	// 回合状态机和伤害结算现在也进矩阵了。
	//
	// 只在跑满标准 tick 数时判定，和 golden 哈希同一个理由：这两个数字
	// 是跟着 tick 数走的，`-ticks 50` 下它们本就该是 0。
	if n == h.u32("sim_golden_ticks") {
		h.check(t.turns > 0 && t.damaged > 0,
			"m2       turns=%d damaged=%d died=%d", t.turns, t.damaged, t.died)
	} else {
		fmt.Printf("m2       turns=%d damaged=%d died=%d  (not judged, %d ticks)\n",
			t.turns, t.damaged, t.died, n)
	}

	// 分 kind 的明细：不参与判定，但失败时第一个要看的就是它。
	fmt.Printf("kinds    %s\n", t.breakdown())

	// ── rejoin：模拟的状态真的全在 State 里吗（§3.5b）────────────
	//
	// 放在最后，因为它要重跑半局 —— 前面那些检查失败时，先看前面的。
	h.checkRejoin(n)

	// ── spec：往前跑再逐字节退回原样（§8.2 ③ / §16.4）─────────────
	//
	// 同样重跑整局，所以同样放在后面。它和 rejoin 问的是**相反**的问题：
	// rejoin 问"状态有没有藏在 State 之外"，spec 问"State 之内的改动能
	// 不能全部撤掉"。两条都绿，`State` 这串字节才真的是全部真相。
	h.checkSpeculation(n)

	// ── replay：一局在磁盘上走一个往返再放出来（§10）─────────────
	//
	// 同样放在最后，而且在 rejoin 之后：它跑的是 golden 那 1000 tick
	// （长度写在录像里，和 `-ticks` 无关），所以它既不依赖上面那一局，
	// 也不该抢在上面那一局的诊断之前。
	h.checkReplay()

	fmt.Printf("RESULT   %s\n", map[bool]string{true: "PASS", false: "FAIL"}[h.pass])
	if !h.pass {
		os.Exit(1)
	}
}

// checkSizes 把 sim 报的尺寸和宿主镜像逐个对上。
//
// 这几条不是"测试 sim"，是**把一个将来会沉默地错的东西变成现在就响的**：
// 宿主侧的结构体偏移全是手写的，sim 侧改一个字段，不比对的话症状就是
// 一个莫名其妙的哈希不一致。
func (h *host) checkSizes() {
	state := h.u32("sim_state_size")
	scratch := h.u32("sim_scratch_size")
	evBuf := h.u32("sim_event_buf_size")
	ev := h.u32("sim_event_size")
	rect := h.u32("sim_rect_size")
	view := h.u32("sim_render_view_size")
	input := h.u32("sim_input_frame_size")
	spec := h.u32("sim_spec_size")
	turn := h.u32("sim_turn_size")
	worm := h.u32("sim_worm_view_size")
	proj := h.u32("sim_proj_view_size")

	fmt.Printf("sizes    state=%d scratch=%d event_buf=%d event=%d rect=%d view=%d input=%d spec=%d\n",
		state, scratch, evBuf, ev, rect, view, input, spec)

	// 事件缓冲的容量是**算出来的**，不是又一个查询（见 sim_event_size 的注释）。
	cap := (evBuf - eventHeaderSize) / ev
	h.check(input == inputFrameSize && ev == eventSize && rect == rectSize &&
		view == renderViewSize && evBuf == eventHeaderSize+ev*cap && spec == simSpecSize,
		"mirrors  input=%d event=%d rect=%d view=%d spec=%d event_cap=%d",
		inputFrameSize, eventSize, rectSize, renderViewSize, simSpecSize, cap)

	// `RenderView` 的三块 + 钢梁尾巴。它们和上面那个 view 总尺寸是两件事：
	// 总尺寸对得上而某一块的步长错了，宿主会解出一堆合法但错位的数字 ——
	// 而那种 bug 的症状是"虫子画在了奇怪的地方"，不是一个错误。
	nWorms := h.u32("sim_max_worms")
	nProj := h.u32("sim_max_proj_view")
	nTeams := h.u32("sim_max_teams")
	h.check(turn == turnSize && worm == wormViewSize && proj == projViewSize &&
		nWorms == maxWorms && nProj == maxProjView && nTeams == maxTeams &&
		view == viewHeaderSize+turn+worm*nWorms+proj*nProj+2+2*nTeams+2,
		"view     turn=%d worm=%d proj=%d max_worms=%d max_proj=%d max_teams=%d",
		turn, worm, proj, nWorms, nProj, nTeams)

	// 容量。宿主不需要它们来分配（`RenderView` 是定容的），但它需要它们
	// 来**遍历** —— 把 max_worms 写死成 16 的那天，加第 17 个槽位会让这个
	// 宿主少读一只虫子而不报错。
	h.check(h.u32("sim_max_teams")*h.u32("sim_worms_per_team") == nWorms,
		"caps     teams=%d worms_per_team=%d max_worms=%d max_weapons=%d",
		h.u32("sim_max_teams"), h.u32("sim_worms_per_team"), nWorms, h.u32("sim_max_weapons"))

	h.check(h.u32("sim_terrain_w")*h.u32("sim_terrain_h") < state,
		"terrain  %dx%d solid>%d  (%.1f%% of State)",
		h.u32("sim_terrain_w"), h.u32("sim_terrain_h"), h.u32("sim_terrain_solid"),
		100*float64(h.u32("sim_terrain_w")*h.u32("sim_terrain_h"))/float64(state))

	// 撤销日志装得下一份非地形头 + 一整份地形影子，所以它**必然比
	// `State` 大**。宿主不镜像它的布局（见 `layoutArena`），但这一条
	// 不等式足以把一个返回 0 或返回 `State` 大小的坏查询变红 ——
	// 而那两种坏法的症状都是回滚时静默地少还原一块。
	undo := h.u32("sim_undo_size")
	h.check(undo > state, "undo     %d  (State is %d, +%d for the dirty bitmap)",
		undo, state, undo-state)
}

func (h *host) layoutArena(verbose bool) {
	w, ht := h.u32("sim_terrain_w"), h.u32("sim_terrain_h")
	nScript := h.u32("sim_golden_script_len")

	a := &arena{mem: h.mem}
	l := layout{}
	l.stateLen = h.u32("sim_state_size")
	l.scratchLen = h.u32("sim_scratch_size")
	l.state = a.alloc(l.stateLen)
	l.scratch = a.alloc(l.scratchLen)
	l.events = a.alloc(h.u32("sim_event_buf_size"))
	// 第二个实例，只给 rejoin 用（§3.5b）。它**必须是第二块内存**，
	// 不能是"把第一块跑完再重置" —— 要验的正是"两个实例之间没有共享的
	// 东西"，而共享的东西在同一块内存上跑两遍是看不见的。
	l.state2 = a.alloc(l.stateLen)
	l.scratch2 = a.alloc(l.scratchLen)
	l.inputsLen = uint32(len(hostScript)) * inputFrameSize
	l.inputs = a.alloc(l.inputsLen)
	l.refInputsLen = nScript * inputFrameSize
	l.refInputs = a.alloc(l.refInputsLen)
	l.view = a.alloc(renderViewSize)
	l.rect = a.alloc(rectSize)
	l.segs = a.alloc(8 * h.u32("sim_segment_count"))
	l.spec = a.alloc(simSpecSize)
	l.refSpec = a.alloc(simSpecSize)
	// 投机的撤销日志（§8.2 ③）。大小**问 sim**，不镜像 —— 它比 `State`
	// 多 24 字节，而那 24 字节是 sim 的内部布局，宿主不该知道。
	l.undoLen = h.u32("sim_undo_size")
	l.undo = a.alloc(l.undoLen)
	l.wholeLen = w * ht
	l.whole = a.alloc(l.wholeLen)
	l.rectBufLen = singleRectBufCap
	l.rectBuf = a.alloc(l.rectBufLen)
	// 录像（§10）：头部和帧数组各占一块，因为宿主是**从文件里**把它们
	// 读进来的 —— 文件里它们是连续的，但 sim 收两个指针，于是这里不靠
	// "头部后面紧跟着帧"这个巧合。那个巧合成立的时候，一个算错了
	// 头部长度的宿主照样能跑。
	l.rpHdrLen = h.u32("sim_replay_header_size")
	l.rpHdr = a.alloc(l.rpHdrLen)
	l.rpFramesLen = nScript * inputFrameSize
	l.rpFrames = a.alloc(l.rpFramesLen)
	l.rpHash = a.alloc(16) // sim_replay_run 写两个 u64：期望的和实际的
	l.total = a.next

	// 一次 grow，之后每 tick 零分配。grow 返回的是增长前的页数 ——
	// 那个边界之上的内存没有任何人用过，包括模块自己的栈和静态数据。
	pages := (l.total + 0xFFFF) >> 16
	prev, ok := h.mem.Grow(pages)
	if !ok {
		die("memory.grow(%d pages) refused", pages)
	}
	l.base = prev << 16 // 页对齐 ⇒ 8 字节对齐
	h.l = l
	// 每一段都按 8 对齐地往后排，所以只要基址对齐，全都对齐。
	h.l.state += l.base
	h.l.scratch += l.base
	h.l.events += l.base
	h.l.state2 += l.base
	h.l.scratch2 += l.base
	h.l.inputs += l.base
	h.l.refInputs += l.base
	h.l.view += l.base
	h.l.rect += l.base
	h.l.segs += l.base
	h.l.spec += l.base
	h.l.refSpec += l.base
	h.l.undo += l.base
	h.l.whole += l.base
	h.l.rectBuf += l.base
	h.l.rpHdr += l.base
	h.l.rpFrames += l.base
	h.l.rpHash += l.base

	if verbose {
		fmt.Printf("arena    base=%#x total=%d KiB grown=%d pages\n",
			l.base, l.total>>10, pages)
		fmt.Printf("offsets  state=%#x scratch=%#x events=%#x inputs=%#x whole=%#x\n",
			h.l.state, h.l.scratch, h.l.events, h.l.inputs, h.l.whole)
	}
}

// hostSpec 是宿主自己填的那 24 个字节的开局契约（§6.4）。
//
// 只有种子来自 sim（`sim_golden_seed`）—— 其余六个字段是**开局参数**，
// 真实路径上它们来自服务端的 `BattleSpec`，不来自 sim。所以宿主必须
// 自己写出那两个 Q16.16 的值和四个席位字段。
//
// 布局（`sim::SimSpec`，24 字节）：
//
//	 0  seed            u64
//	 8  gravity         Fx (Q16.16)
//	12  wind_max        Fx (Q16.16)
//	16  turn_ticks      u32
//	20  teams           u8
//	21  worms_per_team  u8
//	22  worm_hp         u16
//
// 重力 0.15 和风上限 0.03 跟武器表里的 max_power 是**一起定的**
// （见 `SimSpec::m0_default` 的注释）：单独调任何一个都会毁掉射程。
func (h *host) hostSpec() []byte {
	b := make([]byte, simSpecSize)
	binary.LittleEndian.PutUint64(b[0:], h.call("sim_golden_seed"))
	binary.LittleEndian.PutUint32(b[8:], uint32(fxRatio(15, 100))) // 重力 0.15 px/tick²
	binary.LittleEndian.PutUint32(b[12:], uint32(fxRatio(3, 100))) // 风上限 ±0.03
	binary.LittleEndian.PutUint32(b[16:], 300)                     // 回合时限，比默认的 1800 短
	b[20] = 2                                                      // teams
	b[21] = 4                                                      // worms_per_team
	binary.LittleEndian.PutUint16(b[22:], 100)                     // worm_hp
	return b
}

// checkSpec 比对两份开局契约：宿主自己填的，和 sim 给的参考。
//
// 和 checkScript 完全同一个用途：宿主**自己填**那 24 个字节才是真实路径，
// `sim_golden_spec` 只是用来对照的。M1 的契约有三个字段，手填一遍很难
// 填错；M2 有七个 —— 而填错任何一个的症状都只是"哈希不对"，一个不指向
// 任何地方的诊断。
func (h *host) checkSpec() {
	if rc := h.i32("sim_golden_spec", uint64(h.l.refSpec)); rc != 0 {
		die("sim_golden_spec returned %d", rc)
	}
	ref := h.read(h.l.refSpec, simSpecSize)
	mine := h.hostSpec()
	same := string(ref) == string(mine)
	h.check(same, "spec     %d bytes, host-filled vs sim_golden_spec", simSpecSize)
	if !same {
		fmt.Printf("         sim  %x\n         host %x\n", ref, mine)
	}
}

// checkKinds 把宿主那张手抄的 kind 表逐个和 sim 对一遍。
//
// ## 为什么这条检查存在
//
// 因为我抄错过。M2 的五个新 kind 我填成了回合在前、伤害在后，而真实编号
// 是 `WormDamaged = 5`、`WormDied = 6`、`TurnBegan = 7`、`TurnEnded = 8`。
// 那次抄错**通过了当时的每一条检查** —— 哈希对、计数对、没有未知 kind，
// 唯一的症状是 `kinds` 那一行写着「TurnBegan=1 WormDamaged=6」，
// 而真相是「打中了 1 次、换了 6 次手」。
//
// 一条读起来很正常的日志比没有日志更坏：矩阵红的时候，第一个被信任的
// 就是这一行。所以这里不靠"抄仔细点"（那是纪律），靠问 sim（那是机制）。
//
// 顺带也钉住了范围的两头：sim 多一个 kind 而宿主没跟上，报出来的是这一行，
// 不是一个被 drainEvents 的 default 分支吃掉的计数。
func (h *host) checkKinds() {
	bad := make([]string, 0, 4)
	for k := uint32(0); k <= evMax+1; k++ {
		sim, mine := h.askName("sim_event_kind_name", k), kindName(uint8(k))
		if sim != mine {
			bad = append(bad, fmt.Sprintf("%d: sim=%q host=%q", k, sim, mine))
		}
	}
	h.check(len(bad) == 0, "names    kind 1..%d named identically on both sides", evMax)
	for _, b := range bad {
		fmt.Printf("         %s\n", b)
	}

	// 分段名也在这里问一遍。理由不是"宿主有一份要比对的表"（它没有），
	// 而是这个函数**只在失败报告里被用到** —— 一条只在出事时才第一次
	// 执行的代码路径，出事那天才发现它自己是坏的。
	nSeg := h.u32("sim_segment_count")
	segBad := make([]string, 0, 2)
	for i := range nSeg {
		if s := h.askName("sim_segment_name", i); s == "" {
			segBad = append(segBad, fmt.Sprintf("segment %d has no name", i))
		}
	}
	// 越界必须给空串，否则 `segmentName` 的回退分支永远不走，
	// 而一个越界下标会被当成一个真名字印出来。
	if s := h.askName("sim_segment_name", nSeg); s != "" {
		segBad = append(segBad, fmt.Sprintf("segment %d (out of range) named %q", nSeg, s))
	}
	h.check(len(segBad) == 0, "names    all %d hash segments name themselves", nSeg)
	for _, b := range segBad {
		fmt.Printf("         %s\n", b)
	}
}

// askName 问 sim 要一个协议里的标识符（事件 kind 名、哈希分段名）。
//
// 两个调用点共用一份，因为"借哪块缓冲、0 是什么意思"这两件事错一次
// 就够了。借 rectBuf —— 它是最大的那块临时缓冲，而问名字只发生在
// 检查阶段和失败报告里，那两个时刻地形上传路径都不在用它。
//
// 返回空串 = sim 不认识这个下标。**不回退成"Unknown"之类的占位**：
// 一个看起来像名字的占位符会让"宿主多认识一个 kind"这件事看起来正常。
func (h *host) askName(export string, i uint32) string {
	n := h.u32(export, uint64(i), uint64(h.l.rectBuf), uint64(h.l.rectBufLen))
	if n == 0 {
		return ""
	}
	return string(h.read(h.l.rectBuf, n))
}

// segmentName 把分段下标变成分段名。越界时退回下标本身 —— 在一份
// 失败报告里，`segment[9]` 比一个空串有用。
func (h *host) segmentName(i uint32) string {
	if s := h.askName("sim_segment_name", i); s != "" {
		return s
	}
	return fmt.Sprintf("segment[%d]", i)
}

// checkKinds 之外，kind 还有一条**语义**上的闸：事件的先后顺序。
//
// `sim::EventKind::WormDied` 的文档保证「它总是紧跟在一个 WormDamaged
// 后面」，而壳要靠这条保证无条件地「收到掉血就飘字，收到死亡就播动画」。
// 这条检查在 drainEvents 里（见 `t.lastKind`）—— 放在那里是因为它要看的是
// **流**，不是某一个事件。

// checkScript 比对两份输入字节：宿主自己填的，和 sim 给的参考。
func (h *host) checkScript() {
	n := h.u32("sim_golden_script", uint64(h.l.refInputs), uint64(h.l.refInputsLen/inputFrameSize))
	if n == 0 {
		die("sim_golden_script refused a buffer of %d frames", h.l.refInputsLen/inputFrameSize)
	}
	ref := h.read(h.l.refInputs, n*inputFrameSize)

	mine := make([]byte, len(hostScript)*inputFrameSize)
	for i, f := range hostScript {
		f.encode(mine[i*inputFrameSize:])
	}

	same := int(n) == len(hostScript) && string(ref) == string(mine)
	h.check(same, "script   %d frames, host-encoded bytes vs sim_golden_script", n)
	if !same {
		// 两份都打出来 —— 差一个字节的时候这是唯一有用的东西。
		fmt.Printf("         sim  %x\n         host %x\n", ref, mine)
	}
}

type eventTally struct {
	terminated, carved, dropped, unknown int
	// 回合与伤害的计数。它们**不是**诊断，是 M2 的矩阵覆盖：
	// `cargo test` 里有一条 `turn_advances_on_end_turn`，但
	// §3.5 说得很清楚 —— 只被 `cargo test` 覆盖的路径从来没有在
	// wasm / Linux / arm64 上跑过。这几个数让回合状态机和伤害结算
	// 也进 12 格矩阵：哈希相等但 `turns=0` 的那一格，意思是
	// "这个目标上回合根本没推进"，而那是哈希说不出来的。
	turns, damaged, died int
	// 钩住了几次绳。它和 `terminated` 一样是 `Fire` 的回执（见 `firedShots`）：
	// 剧本里那一帧甩绳的 `Fire` 在 wasm 上有没有真的钩住，看的就是这个数 ——
	// 落空没有任何事件，而哈希照样稳定。
	ropes int
	// 流的顺序违约数。sim 保证 `WormDied` 总是紧跟在一个 `WormDamaged`
	// 后面（`sim::EventKind::WormDied` 的文档），而壳要靠这条保证
	// 无条件地「收到掉血就飘字，收到死亡就播动画」—— 不用自己缓存
	// 一个"刚才是不是掉过血"的状态。
	//
	// 一条没人验过的保证不是保证。顺带它也是 kind 编号的一道**语义**闸：
	// 编号抄错的时候这个数会炸，而不是悄悄地给出一行好看的日志。
	orderBad int
	lastKind uint8
	// 按 kind 分的计数，下标就是 kind 字节。打出来是为了看见
	// 「这一局到底走过哪几条路径」—— 只有一个总数的话，
	// 六发全部 OutOfBounds（= 一局什么都没打中的空场景）和
	// 三撞三飞出看起来一模一样。
	byKind [evMax + 1]int
	carves []carve
}

// breakdown 把 byKind 排成一行，只列出现过的 kind。
func (t *eventTally) breakdown() string {
	var b strings.Builder
	for k, n := range t.byKind {
		if n == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s=%d", kindName(uint8(k)), n)
	}
	if b.Len() == 0 {
		return "(none)"
	}
	return b.String()
}

type carve struct {
	x0, y0, x1, y1 uint32
	cx, cy         int32
}

// result 是一格跑完之后宿主手里的全部东西：一个哈希、一份事件统计，
// 以及 `RenderView` 那两个计数。
type result struct {
	hash                uint64
	tally               eventTally
	viewTick, viewCount uint32
	// 这一局铺下去的钢梁数，从 `RenderView` 的尾巴数出来（上限 − 每队剩余）。
	// 钢梁那一帧 `Fire` 不产生抛射物，它的回执就是这个数（见 main 里那条不变量）。
	girders uint32
}

// runScenario 跑一整场。
//
// 这个函数就是"Unity 要写的那段"的全部形状：预填一次、init 一次、
// 每 tick 填输入 + step + 读事件 + 按矩形取地形。
//
// `verify` 只控制那几条**和预填无关**的检查（地形、RenderView）跑不跑，
// 不控制跑场景本身 —— 三格跑的必须是同一条路径，否则"三格相等"就不说明
// 任何事情。
func (h *host) runScenario(p prefill, ticks uint32, verify bool) result {
	// ── 预填整个竞技场 ──────────────────────────────────────────
	// 连 state 一起刷：`sim_init` 必须写满每一个字段，否则开局状态
	// 依赖宿主给的内存，而那是一类第一帧就不同步的 bug（§3.2）。
	garbage := make([]byte, h.l.total)
	p.fill(garbage)
	h.write(h.l.base, garbage)

	h.openScenario(h.l.state)

	var t eventTally
	cursor := 0
	inputs := make([]byte, h.l.inputsLen)

	for tick := range ticks {
		// 同一 tick 的多条输入按场景顺序喂进去。定序是服务端的职责（§5.2）。
		start := cursor
		for cursor < len(hostScript) && hostScript[cursor].tick == tick {
			hostScript[cursor].encode(inputs[(cursor-start)*inputFrameSize:])
			cursor++
		}
		count := uint32(cursor - start)

		ptr := uint64(0) // n == 0 时允许传空指针（sim-ffi 契约）——
		if count > 0 {   // 空回合是常态，所以这条分支每 tick 都在跑。
			h.write(h.l.inputs, inputs[:count*inputFrameSize])
			ptr = uint64(h.l.inputs)
		}

		if rc := h.i32("sim_step_ffi", uint64(h.l.state), uint64(h.l.scratch),
			ptr, uint64(count), uint64(h.l.events)); rc != 0 {
			die("sim_step_ffi returned %d at tick %d", rc, tick)
		}
		h.drainEvents(&t)
	}

	r := result{hash: h.call("sim_hash", uint64(h.l.state)), tally: t}

	// ── RenderView：壳每帧唯一的一次调用（§9.2）────────────────
	if rc := h.i32("sim_render_view", uint64(h.l.state), uint64(h.l.view)); rc != 0 {
		die("sim_render_view returned %d", rc)
	}
	view := h.read(h.l.view, viewHeaderSize)
	r.viewTick = binary.LittleEndian.Uint32(view[0:])
	r.viewCount = binary.LittleEndian.Uint32(view[4:])
	// 尾巴：`girder_limit` + `girders_left[每队]`。上限是 0（不限量或表里没有钢梁）
	// 时不数 —— 那时剩余是 `u16::MAX`，减出来没有意义。
	tail := h.read(h.l.view+renderViewSize-girderTailSize, girderTailSize)
	if limit := binary.LittleEndian.Uint16(tail[0:]); limit != 0 {
		for team := 0; team < maxTeams; team++ {
			left := binary.LittleEndian.Uint16(tail[2+2*team:])
			r.girders += uint32(limit - left)
		}
	}

	// ── 地形：宿主看到的字节 == 进哈希的那些字节 ────────────────
	// 在 RenderView 之后：下面的判定要知道这一局铺了几根钢梁（见 checkTerrain）。
	if verify {
		h.checkTerrain(&t, int(r.girders))
	}
	if verify {
		// `proj_count` 不在这里判 —— 它要和事件流里的终结数配对才有意义
		// （见 main 里那条不变量）。这里只判 tick，因为它是宿主自己数的。
		h.check(r.viewTick == ticks, "view     tick=%d proj_count=%d  (host stepped %d)",
			r.viewTick, r.viewCount, ticks)
	}

	return r
}

// openScenario 是一个完整的开局：**四步**，顺序有约束（见 sim_init 的文档）。
//
// 抽成一个函数而不是在两处各写一遍：`runScenario` 和 `checkRejoin` 跑的
// 必须是同一个开局，否则 rejoin 比的是两局不同的游戏。开局的四步写错顺序
// 的症状不是崩溃，是"一只虫子都没摆下去"。
func (h *host) openScenario(state uint32) {
	// ── 开局契约：宿主自己填这 24 个字节 ────────────────────────
	// 重力、风、回合时限、席位数都来自开局契约（§6.4），不来自 sim ——
	// 所以这里必须由宿主写出那两个 Q16.16 的值和四个席位字段。
	// 写错了，哈希立刻不对；`checkSpec` 就是为了让那次"不对"指向
	// 具体是哪个字段。
	h.write(h.l.spec, h.hostSpec())

	if rc := h.i32("sim_init", uint64(state), uint64(h.l.spec)); rc != 0 {
		die("sim_init returned %d", rc)
	}
	// 地形生成、内容表、摆位都在确定性边界之外（§4.8 / §11）——
	// 开局铺图是**场景**的事，不是 sim_init 的事。真实管线里这两步
	// 会是 terrain_upload 和 weapons_upload。
	if rc := h.i32("sim_load_test_map", uint64(state),
		h.call("sim_golden_map_seed")); rc != 0 {
		die("sim_load_test_map returned %d", rc)
	}
	if rc := h.i32("sim_load_default_weapons", uint64(state)); rc != 0 {
		die("sim_load_default_weapons returned %d", rc)
	}
	// **必须在铺地形之后** —— 摆位要读地表高度。顺序写错的症状是
	// 返回 0，不是报错，所以这里把 0 当成一次失败：没有虫子的一局
	// 会在第一次 step 里立刻 GameOver，而那看起来像"回合状态机坏了"。
	placed := h.i32("sim_place_worms", uint64(state), uint64(h.l.spec))
	if placed <= 0 {
		die("sim_place_worms placed %d worms — did the terrain get loaded first?", placed)
	}
}

// feedTick 喂 `tick` 这一刻的输入并 step 一次。
//
// 不带游标：每次从剧本里线性找（20 条），因为 rejoin 要在两个实例上
// 喂**同一** tick，而一个共享游标会让第二个实例少吃一轮输入 ——
// 那种 bug 的症状是"rejoin 不一致"，指向完全错误的地方。
func (h *host) feedTick(state, scratch, tick uint32, buf []byte) {
	n := uint32(0)
	for i := range hostScript {
		if hostScript[i].tick == tick {
			hostScript[i].encode(buf[n*inputFrameSize:])
			n++
		}
	}
	ptr := uint64(0) // n == 0 时允许传空指针（sim-ffi 契约）。
	if n > 0 {
		h.write(h.l.inputs, buf[:n*inputFrameSize])
		ptr = uint64(h.l.inputs)
	}
	if rc := h.i32("sim_step_ffi", uint64(state), uint64(scratch),
		ptr, uint64(n), uint64(h.l.events)); rc != 0 {
		die("sim_step_ffi returned %d at tick %d", rc, tick)
	}
}

// checkRejoin 把半局的 `State` 字节搬进第二个实例，两边接着跑，逐 tick 比字节。
//
// ## 为什么这条检查必须在**宿主侧**也跑一遍
//
// sim 侧已经有 `crates/sim/tests/rejoin.rs`，而且它用注入 bug 验证过能变红。
// 但那个文件抓不到这条路径上最该担心的那种藏身处：**wasm global、模块的
// 静态数据区、以及 wazero 实例池里上一局的残留**。它们只存在于真实宿主里，
// 而 §3.5 的整个理由就是「只被 `cargo test` 覆盖的路径从来没在 wasm 上跑过」。
//
// 第二个实例刻意拿一块**敌意 scratch**（prng 垃圾，不是零页）：那正是
// wazero 把实例还给池子之后下一局拿到的东西。
//
// 失败时报的是**第一个不同的 tick 和分段名**，不是"总哈希不等"——
// 后者只能说明散了，前者直接指向写错的那一行（§3.5b 的分段哈希
// 就是为这一刻存在的）。
func (h *host) checkRejoin(total uint32) {
	// 接入点取 tick 数的 18%，跑到 31%。在默认的 1000 tick 下是 180 → 310：
	// 这一段里有一次开火（182）、一次命中带掉血（184）、一次回合交棒（244）
	// 和回合 3 的那发高抛（264）—— 挑的是**有事发生**的一段，因为一段什么都没
	// 发生的 rejoin 必然一致，而它看起来和一条真检查一样绿。
	at, until := total*18/100, total*31/100
	if at == 0 || until <= at {
		fmt.Printf("rejoin   skipped (%d ticks is too short to join mid-match)\n", total)
		return
	}

	garbage := make([]byte, h.l.total)
	prefills[0].fill(garbage) // 原局从零页开始
	h.write(h.l.base, garbage)
	h.openScenario(h.l.state)

	buf := make([]byte, h.l.inputsLen)
	for t := range at {
		h.feedTick(h.l.state, h.l.scratch, t, buf)
	}

	// 快照就是那串字节 —— 没有序列化步骤。这是扁平 `Pod` `State`
	// 第三次付息（§2.2：快照、FFI、现在是 rejoin）。
	h.write(h.l.state2, h.read(h.l.state, h.l.stateLen))
	hostile := make([]byte, h.l.scratchLen)
	prefills[2].fill(hostile)
	h.write(h.l.scratch2, hostile)

	for t := at; t < until; t++ {
		h.feedTick(h.l.state, h.l.scratch, t, buf)
		h.feedTick(h.l.state2, h.l.scratch2, t, buf)
		if bytes.Equal(h.read(h.l.state, h.l.stateLen), h.read(h.l.state2, h.l.stateLen)) {
			continue
		}
		h.check(false, "rejoin   joined at %d, diverged at tick %d", at, t+1)
		fmt.Printf("         %s\n", h.divergedSegment())
		fmt.Println("         the simulation keeps state outside State (§3.5b)")
		return
	}

	h.check(true, "rejoin   joined at tick %d, %d ticks byte-identical (hostile scratch)",
		at, until-at)
}

// ── 投机与回滚：bot rollout 的那个前提（§8.2 ③ / §8.5）──

// feedTickSpec 和 feedTick 做同一件事，只是走**带撤销日志**的那条入口。
//
// 两份而不是一份带 flag 的：`sim_step_ffi` 和 `sim_step_speculative_ffi`
// 是两个导出、参数个数不同，而 sim 侧那两条入口共用同一个函数体
// （`sim/src/step.rs`）—— 要验的正是「经 FFI 走第二条入口，结果不变」。
func (h *host) feedTickSpec(state, scratch, undo, tick uint32, buf []byte) {
	n := uint32(0)
	for i := range hostScript {
		if hostScript[i].tick == tick {
			hostScript[i].encode(buf[n*inputFrameSize:])
			n++
		}
	}
	ptr := uint64(0)
	if n > 0 {
		h.write(h.l.inputs, buf[:n*inputFrameSize])
		ptr = uint64(h.l.inputs)
	}
	if rc := h.i32("sim_step_speculative_ffi", uint64(state), uint64(scratch),
		ptr, uint64(n), uint64(h.l.events), uint64(undo)); rc != 0 {
		die("sim_step_speculative_ffi returned %d at tick %d", rc, tick)
	}
}

// detour 投机地往前跑 span 个 tick，返回这次投机存下了几块瓦片。
//
// 喂的是**剧本自己的后续输入**，形状和 bot rollout 一样：往前跑一段、
// 看结果、退回来。`crates/bot` 就是这个机制今天唯一的消费者（§8.5）——
// 这里原来还写着「客户端预测也在做这件事」，那条路线已经删掉了（§12）。
func (h *host) detour(from, span uint32, buf []byte) uint32 {
	for t := from; t < from+span; t++ {
		h.feedTickSpec(h.l.state, h.l.scratch, h.l.undo, t, buf)
	}
	return h.u32("sim_undo_tiles_saved", uint64(h.l.undo))
}

// checkSpeculation 在 wasm 里经 FFI 指针做一遍「往前跑 N tick，再逐字节
// 退回原样」，然后**自己证伪自己**：同一次绕道不回滚的话，字节必须变。
//
// ## 为什么这条检查必须在宿主侧也跑一遍
//
// 和 rejoin 同一条理由（§3.5）：`crates/sim/tests/speculation.rs` 那九条
// 从来没有在 wasm 上跑过。这条路径上多出来的藏身处是 wasm 的线性内存 ——
// 撤销日志和 `State` 在**同一块**内存里相邻排着，一个算错了的区间会去
// 盖到隔壁，而在原生测试里它们是两个独立的 `Box`。
//
// bot 的 rollout 将来就跑在这条路上（ARCHITECTURE §5.5）。
//
// ## 判据是三条，少一条都不成立
//
//  1. 每一次回滚之后，`State` 的全部字节 == 绕道之前（宿主侧快照比对）；
//  2. 整局跑完哈希仍是 `sim_golden_hash()`；
//  3. **不回滚的那一次必须让字节变** —— 没有这条，前两条可以靠一个
//     「投机根本没发生」的实现免费通过（§「一个永远通过的测试」）。
//
// 外加一条非空断言：至少有一次绕道真的挖过地（`tiles_saved > 0`）。
// 地形在局中只有 `carve_circle` 写，所以存下过瓦片**就是**真挖过的证据。
func (h *host) checkSpeculation(total uint32) {
	// 每 20 tick 绕道一次，一次投机 16 tick。两个数都挑得让绕道窗口
	// 压到剧本那四发炮弹的飞行段上 —— 一段什么都没发生的投机必然能
	// 回滚成功，而它看起来和一条真检查一样绿。
	const every, span = 20, 16
	if total < every+span {
		fmt.Printf("undo     skipped (%d ticks is too short to speculate)\n", total)
		return
	}

	garbage := make([]byte, h.l.total)
	prefills[0].fill(garbage) // 原局从零页开始
	h.write(h.l.base, garbage)
	// 日志缓冲**敌意预填**：真实的 rollout worker 拿到的就是上一次搜索
	// 留在那儿的字节，而一块全零的缓冲和一块"sim 自己写满了的"长得一样。
	hostile := make([]byte, h.l.undoLen)
	prefills[2].fill(hostile)
	h.write(h.l.undo, hostile)
	// 垃圾字节里 `active` 几乎肯定不是 0，于是第一次 `begin` 会被正确地
	// 拒掉。归一化一次是**宿主的责任**（和开局前零初始化 `State` 同一条）：
	// 两个返回码都合法 —— 垃圾里 active != 0 给 OK，碰巧是 0 给 INACTIVE。
	h.call("sim_end_speculation", uint64(h.l.undo))
	h.openScenario(h.l.state)

	buf := make([]byte, h.l.inputsLen)
	detours, carving, maxTiles := 0, 0, uint32(0)
	for t := range total {
		if t > 0 && t%every == 0 && t+span <= total {
			// 快照就是那串字节 —— 和 rejoin 同一个性质（§2.2）。
			before := h.read(h.l.state, h.l.stateLen)
			snap := make([]byte, len(before))
			copy(snap, before) // h.read 返回的是线性内存的视图，会被 step 改掉

			if rc := h.i32("sim_begin_speculation",
				uint64(h.l.state), uint64(h.l.undo)); rc != 0 {
				h.check(false, "undo     sim_begin_speculation returned %d at tick %d", rc, t)
				return
			}
			// 嵌套必须被拒，而且**不改一个字节**。在这儿顺手验掉：一条
			// 永远不被执行的拒绝分支和一条写对了的在正常运行里一模一样。
			if rc := h.i32("sim_begin_speculation",
				uint64(h.l.state), uint64(h.l.undo)); rc == 0 {
				h.check(false, "undo     a nested sim_begin_speculation was accepted at tick %d", t)
				return
			}

			tiles := h.detour(t, span, buf)
			if tiles > 0 {
				carving++
			}
			maxTiles = max(maxTiles, tiles)

			if rc := h.i32("sim_rollback", uint64(h.l.state), uint64(h.l.undo)); rc != 0 {
				h.check(false, "undo     sim_rollback returned %d at tick %d", rc, t)
				return
			}
			if !bytes.Equal(h.read(h.l.state, h.l.stateLen), snap) {
				h.check(false, "undo     rollback at tick %d did not restore all %d bytes",
					t, h.l.stateLen)
				fmt.Printf("         %d tiles were saved; the undo log and State are neighbours "+
					"in one linear memory\n", tiles)
				return
			}
			// 回滚**结束**这次投机，所以再回滚一次必须被拒。
			if rc := h.i32("sim_rollback", uint64(h.l.state), uint64(h.l.undo)); rc == 0 {
				h.check(false, "undo     a second sim_rollback was accepted at tick %d", t)
				return
			}
			detours++
		}
		h.feedTick(h.l.state, h.l.scratch, t, buf)
	}

	h.check(detours > 0 && carving > 0 && maxTiles > 0,
		"undo     %d detours x %d ticks, every rollback byte-identical, %d carved, max %d tiles",
		detours, span, carving, maxTiles)

	// golden 只在跑满标准 tick 数时可比 —— 和主流程那一行同一条理由。
	if total == h.u32("sim_golden_ticks") {
		golden := h.call("sim_golden_hash")
		got := h.call("sim_hash", uint64(h.l.state))
		h.check(got == golden, "undo     golden survived %d detours  %#016x", detours, got)
	}

	// ── 配对验证：**不回滚的那一次必须让字节变** ─────────────────
	//
	// 放在最后，因为它会把这一局弄脏，而上面那些都跑完了。
	at := total / 2
	h.write(h.l.base, garbage)
	h.write(h.l.undo, hostile)
	h.call("sim_end_speculation", uint64(h.l.undo))
	h.openScenario(h.l.state)
	for t := range at {
		h.feedTick(h.l.state, h.l.scratch, t, buf)
	}
	before := h.read(h.l.state, h.l.stateLen)
	snap := make([]byte, len(before))
	copy(snap, before)

	if rc := h.i32("sim_begin_speculation", uint64(h.l.state), uint64(h.l.undo)); rc != 0 {
		h.check(false, "undo     sim_begin_speculation returned %d at tick %d", rc, at)
		return
	}
	h.detour(at, span, buf)
	if rc := h.i32("sim_end_speculation", uint64(h.l.undo)); rc != 0 {
		h.check(false, "undo     sim_end_speculation returned %d", rc)
		return
	}
	h.check(!bytes.Equal(h.read(h.l.state, h.l.stateLen), snap),
		"undo     a detour committed instead of rolled back does change the bytes")
	// 提交之后再 `end` 一次必须被拒 —— 和上面那条第二次 rollback 同一条。
	h.check(h.i32("sim_end_speculation", uint64(h.l.undo)) != 0,
		"undo     a second sim_end_speculation is refused")
}

// ── 录像容器 `.wrpl`（§10） ──────────────────────────────────────

// checkReplay 把 golden 场景写成一个**磁盘上的文件**，再读回来放一遍。
//
// ## 为什么要真的落盘
//
// 因为"录像"这件事的全部价值在于它跨进程、跨机器、跨时间。一份只在
// 内存里传来传去的字节数组验不了那个性质：它从来没有经过一次写-读
// 往返，而往返正是长度算错、字节序搞反、头部和帧之间少对齐一次的地方。
//
// §10 说录像是"持久化真相源"。一个从没落过盘的真相源是一句空话。
//
// ## 分工：sim 给判据，宿主给 I/O
//
// 头部来自 sim（`sim_golden_replay_header` —— 里面那三个期望哈希是
// `sim::golden` 里**写下来的常量**），帧由**宿主自己编码**（和
// `checkScript` 验过的是同一份 `hostScript`）。于是这个文件是两边
// 一起拼出来的，而放它的是 sim。
//
// ## 它和 `-ticks` 无关
//
// 头部自带 `tick_count`（golden 是 1000），所以这一段放的永远是 golden
// 那一局，哪怕外面用 `-ticks 10000` 跑的是另一个长度。录像的长度写在
// 录像里，不取决于放它的人 —— 否则"放一份录像"这件事就不是确定的。
//
// 文件写在临时目录里并在函数返回时删掉：这是一条检查，不是一次导出。
func (h *host) checkReplay() {
	nScript := h.u32("sim_golden_script_len")
	if uint32(len(hostScript)) != nScript {
		// checkScript 已经报过这件事了，这里只是不要在一个已知坏的
		// 前提上再叠一条看起来像新问题的失败。
		fmt.Println("replay   skipped (the host script and sim's disagree on length)")
		return
	}

	// ── 录：头部 + 帧，拼成文件字节 ─────────────────────────────
	if rc := h.i32("sim_golden_replay_header", uint64(h.l.rpHdr)); rc != 0 {
		die("sim_golden_replay_header returned %d", rc)
	}
	hdr := h.read(h.l.rpHdr, h.l.rpHdrLen)

	frames := make([]byte, nScript*inputFrameSize)
	for i := range hostScript {
		hostScript[i].encode(frames[uint32(i)*inputFrameSize:])
	}

	file := append(append([]byte{}, hdr...), frames...)
	// 文件长度也是**问出来的**。宿主自己算 `128 + 20*n` 的那天，算错的
	// 症状是最后一帧少 20 个字节 —— 一局少放一次开火，然后回放报
	// `StateHash`，一条指向物理的诊断。
	want := h.u32("sim_replay_file_size", uint64(nScript))
	h.check(uint32(len(file)) == want && len(hdr) == 128 && string(hdr[:4]) == "WRPL",
		"replay   %d bytes = %d header + %d x %d frames, magic %q",
		len(file), len(hdr), nScript, inputFrameSize, hdr[:4])

	path := filepath.Join(os.TempDir(), "sim-golden.wrpl")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		die("cannot write %s: %v", path, err)
	}
	defer os.Remove(path)

	// ── 放：从磁盘读回来的字节，不是手里那份 ─────────────────────
	//
	// 刻意重新读文件而不是复用 `file`：要验的是写-读往返，而复用那个
	// 切片会让这整段退化成一次内存拷贝。
	back, err := os.ReadFile(path)
	if err != nil {
		die("cannot read %s back: %v", path, err)
	}
	h.check(bytes.Equal(back, file), "replay   %d bytes survived a round trip through %s",
		len(back), filepath.Base(path))

	golden := h.call("sim_golden_hash")
	code, got, exp := h.playReplay(back, nScript)
	h.check(code == 0 && got == golden,
		"replay   played back from disk, %#016x", got)
	if code != 0 {
		fmt.Printf("         rejected: %s (header says %#016x, got %#016x)\n",
			h.replayErrorName(code), got, exp)
	}

	h.checkReplayRejects(back, nScript)
}

// playReplay 把一份录像的字节喂进去放一遍。
//
// 返回 (返回码, 第一个 u64, 第二个 u64)。成功时第一个是终局哈希；
// 失败时第一个是头部声明的值、第二个是实际算出来的值 —— 两个都要，
// 因为诊断是"期待 A 得到 B"而宿主手里只有文件里那个 A。
//
// 每次都把整个 arena 刷成 prng 垃圾再放：一份录像要能在一个**脏实例**
// 上放出同一个结果，否则它作为取证手段一文不值（服务端复核时拿到的
// 就是池子里的脏实例）。
func (h *host) playReplay(file []byte, nFrames uint32) (int32, uint64, uint64) {
	garbage := make([]byte, h.l.total)
	prefills[2].fill(garbage)
	h.write(h.l.base, garbage)

	h.write(h.l.rpHdr, file[:h.l.rpHdrLen])
	h.write(h.l.rpFrames, file[h.l.rpHdrLen:])

	code := h.i32("sim_replay_run",
		uint64(h.l.rpHdr), uint64(h.l.rpFrames), uint64(nFrames),
		uint64(h.l.state), uint64(h.l.scratch), uint64(h.l.events),
		uint64(h.l.rpHash))
	pair := h.read(h.l.rpHash, 16)
	return code, binary.LittleEndian.Uint64(pair), binary.LittleEndian.Uint64(pair[8:])
}

// replayErrorName 把一个负返回码变成人话。**向 sim 问**，不在宿主侧存表。
//
// 第三次出现同一条理由（见 kindName 的注释和 segmentName）：这一族尤其
// 不能抄错，因为它的全部用途就是在出事那天说出出了什么事。把
// `ContentHash`（内容版本不对，别放了）印成 `StateHash`（物理回归，
// 去看 diff）会让人往完全错误的方向查一整天。
func (h *host) replayErrorName(code int32) string {
	if code >= 0 {
		return "OK"
	}
	if name := h.askName("sim_replay_error_name", uint32(-code)); name != "" {
		return name
	}
	return fmt.Sprintf("error[%d]", -code)
}

// checkReplayRejects 证明拒绝那条路径在**这个目标上**是活的。
//
// ## 为什么这条检查不是多余的
//
// 一个容器的价值全在于它拒绝坏东西，而「拒绝」有一个特别的失败模式：
// 一条永远不被执行的拒绝分支，和一条写对了的拒绝分支，在任何正常运行
// 里都一模一样 —— 两者都安静。sim 侧的 `tests/replay.rs` 有一张覆盖
// 全部 11 种拒绝的损坏表；这里只取两种，但它们是在 wasm 上跑的：
//
//   - 改头四个字节 → `BadMagic`，**不跑模拟**就该被拦下
//   - 翻一帧输入里的一个位 → `StateHash`，跑完才发现
//
// 第二条同时是录像作为取证手段的最低要求（§10）：一份被改过的录像
// 不能放得出原来那个结果。改的是瞄准角的最低位 —— 一度都不到，
// 而弹道在几十 tick 之后会差出几十像素。
//
// ## 翻哪一个位是有讲究的
//
// 第一版翻的是**第 0 帧**的 `angle`，而那一帧是 `walk` —— sim 对 Move
// 意图根本不读 `angle`（§5.1：每个意图只读它自己那几个字段）。于是
// 录像被改过了而放出来一字不差，这条检查报了 FAIL。
//
// 那不是一个假警报，是这条检查第一次真的说了话：**"改了一个字节"不等于
// "改了这一局"**。一份录像里有大把对结果毫无影响的字节，拿它们做取证
// 演示会得出一个过强的结论。所以这里**找出第一条 Aim**再翻它的角度，
// 而不是信"第 0 帧的第 4 个字节总是要紧的"。
func (h *host) checkReplayRejects(file []byte, nFrames uint32) {
	// 在宿主自己那份剧本里找第一条 Aim。找不到就不做这条检查 ——
	// 一个没有任何瞄准的场景里，"翻瞄准角"是一句没有内容的话。
	aimAt := -1
	for i, f := range hostScript {
		if f.kind == intentAim {
			aimAt = i
			break
		}
	}
	if aimAt < 0 {
		fmt.Println("replay   skipped bit-flip (the script never aims)")
	}

	type bad struct {
		what  string
		want  string
		spoil func([]byte)
	}
	cases := []bad{
		{"a non-replay file", "BadMagic", func(b []byte) { b[0] ^= 0xFF }},
	}
	if aimAt >= 0 {
		// `angle` 在帧内偏移 4（`inputFrame.encode`）。
		off := h.l.rpHdrLen + uint32(aimAt)*inputFrameSize + 4
		cases = append(cases, bad{
			fmt.Sprintf("one flipped bit in frame %d's aim", aimAt),
			"StateHash",
			func(b []byte) { b[off] ^= 1 },
		})
	}

	for _, c := range cases {
		spoiled := append([]byte{}, file...)
		c.spoil(spoiled)
		code, _, _ := h.playReplay(spoiled, nFrames)
		name := h.replayErrorName(code)
		h.check(code != 0 && name == c.want,
			"replay   %s is rejected as %s", c.what, name)
	}

	// 那张名字表自己也要被走一遍。`replayErrorName` 只在失败路径上
	// 被用到，而一条只在出事时才第一次执行的代码，出事那天才会发现
	// 它自己是坏的。
	maxKind := h.u32("sim_replay_max_error")
	named := uint32(0)
	for k := uint32(1); k <= maxKind; k++ {
		if h.askName("sim_replay_error_name", k) != "" {
			named++
		}
	}
	// 越界的那个必须给空串，不是一个占位名 —— "Unknown" 看起来像
	// 一个答案，而它是一次查表失败。
	h.check(named == maxKind && h.askName("sim_replay_error_name", maxKind+1) == "",
		"names    all %d replay error kinds name themselves", maxKind)
}

// divergedSegment 说出两个实例在哪一段上不同。
//
// 分段名也是**问出来的**（`sim_segment_name`），不是宿主存一份：
// 一个专门用来定位 bug 的工具指向错误的字段，比没有这个工具更糟。
func (h *host) divergedSegment() string {
	nSeg := h.u32("sim_segment_count")
	readSegs := func(state uint32) []uint64 {
		if rc := h.i32("sim_hash_segments", uint64(state), uint64(h.l.segs)); rc != 0 {
			die("sim_hash_segments returned %d", rc)
		}
		raw := h.read(h.l.segs, 8*nSeg)
		out := make([]uint64, nSeg)
		for i := range out {
			out[i] = binary.LittleEndian.Uint64(raw[8*i:])
		}
		return out
	}
	a := readSegs(h.l.state)
	b := readSegs(h.l.state2)
	bad := make([]string, 0, nSeg)
	for i := range a {
		if a[i] != b[i] {
			bad = append(bad, fmt.Sprintf("%s %#016x vs %#016x",
				h.segmentName(uint32(i)), a[i], b[i]))
		}
	}
	if len(bad) == 0 {
		// 字节不同但分段哈希全同 ⇒ 有字节不属于任何分段。
		// 那是 `SEGMENT_BOUNDS` 漏了一块，比不同步本身更严重。
		return "bytes differ but every segment hash matches — SEGMENT_BOUNDS misses bytes"
	}
	return strings.Join(bad, "  ")
}

func (h *host) drainEvents(t *eventTally) {
	hdr := h.read(h.l.events, eventHeaderSize)
	n := binary.LittleEndian.Uint32(hdr[0:])
	t.dropped += int(binary.LittleEndian.Uint32(hdr[4:]))

	for i := range n {
		off := h.l.events + eventHeaderSize + i*eventSize
		e := h.read(off, eventSize)
		kind := e[0]
		posX := int32(binary.LittleEndian.Uint32(e[4:]))
		posY := int32(binary.LittleEndian.Uint32(e[8:]))
		param := int32(binary.LittleEndian.Uint32(e[12:]))

		switch kind {
		case evImpact, evOutOfBounds, evSubstepLimit:
			t.terminated++
			t.byKind[kind]++
		case evTerrainCarve:
			t.carved++
			t.byKind[kind]++
			t.carves = append(t.carves, h.uploadCarved(off, posX, posY, param))
		case evWormDamaged:
			t.damaged++
			t.byKind[kind]++
		case evWormDied:
			t.died++
			t.byKind[kind]++
			// sim 保证的那条相邻关系，在宿主侧验一次（见 eventTally.orderBad）。
			if t.lastKind != evWormDamaged {
				t.orderBad++
				if t.orderBad == 1 {
					fmt.Printf("         WormDied after %q, not WormDamaged\n",
						kindName(t.lastKind))
				}
			}
		case evTurnBegan:
			// 回合事件**不计入 terminated**：那个数和 `proj_count` 配对
			// 成一条不变量（终结数 + 在空中的 == 发射数），把回合混进去
			// 会让那条不变量永远不成立，而且看起来像物理坏了。
			t.turns++
			t.byKind[kind]++
		case evTurnEnded, evGameOver:
			t.byKind[kind]++
		case evRopeAttached:
			t.ropes++
			t.byKind[kind]++
		default:
			// 宿主侧的 `EventKind::from_u8 == None`：报出来，不猜。
			// 一个坏字节是一个诊断，不是一次崩溃 —— 但它也不能被吃掉，
			// 因为它的意思是线格式漂了。
			t.unknown++
			if t.unknown == 1 {
				fmt.Printf("         unknown event kind %d — the wire format drifted\n", kind)
			}
		}
		t.lastKind = kind
	}
}

// uploadCarved 是"收到 TerrainCarved 之后该干什么"的全文。
//
// 注意宿主在这里**没有**算任何东西：没有把 Q16.16 取整，没有算外接矩形，
// 没有裁到场内。那三步在 sim 里（§4.1：派生数据只该有一份实现），
// 宿主只是把事件的地址递过去，拿回一个矩形，再按那个矩形取字节。
func (h *host) uploadCarved(evOff uint32, posX, posY, radius int32) carve {
	if rc := h.i32("sim_carved_rect", uint64(evOff), uint64(h.l.rect)); rc != 0 {
		die("sim_carved_rect returned %d", rc)
	}
	r := h.read(h.l.rect, rectSize)
	c := carve{
		x0: uint32(binary.LittleEndian.Uint16(r[0:])),
		y0: uint32(binary.LittleEndian.Uint16(r[2:])),
		x1: uint32(binary.LittleEndian.Uint16(r[4:])),
		y1: uint32(binary.LittleEndian.Uint16(r[6:])),
		cx: posX >> fxFracBits, // 只为诊断用；上传路径上宿主不做这步
		cy: posY >> fxFracBits,
	}

	want := (c.x1 - c.x0) * (c.y1 - c.y0)
	if want > h.l.rectBufLen {
		// 真实宿主在这里该退化成"传整张图"。M1 的半径 24 是 2.4 KB，
		// 离 64 KiB 的上限还很远（§4.6），所以报出来就够了。
		h.check(false, "terrain  carved rect %dx%d needs %d B > host buffer %d B",
			c.x1-c.x0, c.y1-c.y0, want, h.l.rectBufLen)
		return c
	}
	got := h.u32("sim_terrain_blit", uint64(h.l.state),
		uint64(c.x0), uint64(c.y0), uint64(c.x1), uint64(c.y1),
		uint64(h.l.rectBuf), uint64(h.l.rectBufLen))
	if got != want {
		h.check(false, "terrain  blit of the carved rect wrote %d B, rect is %d B", got, want)
	}
	_ = radius // 半径只在 sim_carved_rect 里用到；宿主不需要它
	return c
}

// checkTerrain 把宿主这条读地形的路径和确定性那条路径对上。
//
// 两条断言，都是"看起来对但哈希也对"那类 bug 的解药：
//
//  1. blit(整张图) 的 FNV == sim_hash_segments() 的 terrain 段。
//     即**宿主画的那些字节就是进哈希的那些字节**。错位一行的 blit
//     会让画面错位而哈希照旧绿 —— 这一条是那种 bug 唯一的闸。
//  2. 每块脏矩形单独 blit 的结果 == 整张图里对应的窗口。
//     这是 blit 的行跨距算术，也就是"地形刷新错位"的那条路径。
//  3. 每个爆心在最终地形里是 0 —— golden 场景真的挖到了土，
//     而不是在空气里炸了六次（验收 ⑥）。钢梁那条 `TerrainCarved` 不是爆心：
//     它带的是铺下去的那块矩形的中心和半径，中心是实体 —— 没铺上的钢梁
//     和一枚没挖到土的炮弹是同一种"绿"，所以两种各数各的。
func (h *host) checkTerrain(t *eventTally, girders int) {
	w := h.u32("sim_terrain_w")
	got := h.u32("sim_terrain_blit", uint64(h.l.state), 0, 0,
		uint64(w), uint64(h.u32("sim_terrain_h")),
		uint64(h.l.whole), uint64(h.l.wholeLen))
	if got != h.l.wholeLen {
		h.check(false, "terrain  blit(WHOLE) wrote %d B, expected %d B", got, h.l.wholeLen)
		return
	}
	whole := h.read(h.l.whole, h.l.wholeLen)

	if rc := h.i32("sim_hash_segments", uint64(h.l.state), uint64(h.l.segs)); rc != 0 {
		die("sim_hash_segments returned %d", rc)
	}
	nSeg := h.u32("sim_segment_count")
	segs := h.read(h.l.segs, 8*nSeg)
	// terrain 是最后一段：它是 `State` 的最后一个字段（§3.2），
	// 所以 count-1 比写死一个 2 更经得住加字段。
	terrainSeg := binary.LittleEndian.Uint64(segs[8*(nSeg-1):])
	h.check(fnv1a(whole) == terrainSeg,
		"terrain  blit(WHOLE) fnv=%#016x vs segment[%d]=%#016x",
		fnv1a(whole), nSeg-1, terrainSeg)

	// 脏矩形重 blit 一遍，和整张图里的那个窗口比。
	mismatch, holes, solid := 0, 0, 0
	for _, c := range t.carves {
		n := (c.x1 - c.x0) * (c.y1 - c.y0)
		if n == 0 || n > h.l.rectBufLen {
			continue
		}
		if h.u32("sim_terrain_blit", uint64(h.l.state),
			uint64(c.x0), uint64(c.y0), uint64(c.x1), uint64(c.y1),
			uint64(h.l.rectBuf), uint64(h.l.rectBufLen)) != n {
			mismatch++
			continue
		}
		buf := h.read(h.l.rectBuf, n)
		rw := c.x1 - c.x0
		for y := c.y0; y < c.y1; y++ {
			row := buf[(y-c.y0)*rw : (y-c.y0)*rw+rw]
			if string(row) != string(whole[y*w+c.x0:y*w+c.x1]) {
				mismatch++
				break
			}
		}
		// 爆心必须是空气：core 半径内是全挖（power 255）。钢梁的中心必须是实体。
		if c.cx >= 0 && c.cy >= 0 && uint32(c.cx) < w {
			if whole[uint32(c.cy)*w+uint32(c.cx)] == 0 {
				holes++
			} else {
				solid++
			}
		}
	}
	h.check(mismatch == 0, "terrain  %d carved rects re-blit against the whole field, %d differ",
		len(t.carves), mismatch)
	h.check(holes == len(t.carves)-girders && holes > 0 && solid == girders,
		"terrain  %d of %d blast centres are air in the final field, %d girders are solid",
		holes, len(t.carves), solid)
}

// repoRoot 从当前目录往上找 `Cargo.toml`，于是 `go run ./hosts/wazero-ffi`
// 和 `cd hosts/wazero-ffi && go run .` 等价。
func repoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}

// die 是宿主自己没跑起来时的出口（退出码 2）。
// 和 check 的区别：check 说"sim 不对"，die 说"这个程序没法回答那个问题"。
func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wazero-ffi: %s\n", fmt.Sprintf(format, args...))
	os.Exit(2)
}
