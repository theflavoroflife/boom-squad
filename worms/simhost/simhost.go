// Package simhost 是 sim 在 Go 这一侧的驱动：wazero 编译一次，每个房间
// 一个实例，线性内存里的缓冲由宿主切一次、之后每 tick 零分配（§3.1b）。
//
// ## 它和 hosts/wazero-ffi 的关系：刻意不共享
//
// `hosts/wazero-ffi` 里有一份**长得很像**的代码（arena、`read`/`write`/`call`、
// `openScenario`、`feedTick`）。它没有被重构成 import 这个 package，而这
// 不是欠的债 —— 是一道闸：
//
// 那个程序的全部价值在于它那份协议镜像（`inputFrame`、11 个尺寸常量、
// 事件 kind 表、24 字节开局契约、20 条剧本）是**第二次独立转写**，并逐个
// 和 `sim_*_size()` 对。让它 import 生产代码，那道闸就从一次比对退化成
// 一句同义反复：两边当然一致，因为两边是同一份。
//
// 所以这里抄了那约 80 行管线代码。管线不是镜像 —— 抄错 `(next+7) & ^7`
// 的症状是一次立刻的 trap，不是一个安静的错误答案。两边都写下了这件事。
//
// ## 一个 trap 是 panic，不是 error
//
// sim 不该 trap：它是 no_std、无分配、显式饱和的纯函数，所有越界都在
// sim-ffi 的模块头契约里被排除。真 trap 了，那不是一次"调用失败"，而是
// 上面那句话错了 —— 而一个 `return err` 会让调用方以为这是可以处理的。
// 所以这里 panic，由 `core.RoomHost` 的顶层 recover（§7.2 第二层）把它
// 变成**那一个房间**的失败。
package simhost

import (
	"context"
	"encoding/binary"
	"fmt"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Sizes 是 sim 报出来的全部尺寸和容量。
//
// 宿主**不写死**这些数：它们一边改了另一边没改的症状是"快照短了一截"
// 或者"虫子画在了奇怪的地方"，而不是一次报错。`worms.CheckMirror` 把
// 这里的每一个数和 `worms` 那份手写镜像逐个对（`sizes` 闸）。
type Sizes struct {
	Version uint32

	State      uint32
	Scratch    uint32
	EventBuf   uint32
	Event      uint32
	Rect       uint32
	RenderView uint32
	InputFrame uint32
	Spec       uint32
	Content    uint32
	Turn       uint32
	WormView   uint32
	ProjView   uint32

	MaxTeams     uint32
	WormsPerTeam uint32
	MaxWorms     uint32
	MaxWeapons   uint32
	MaxProjView  uint32

	SegmentCount uint32
	ReplayHeader uint32

	// GoldenTicks / GoldenHash / GoldenSeed / GoldenMapSeed 是 golden
	// 那一局的场景参数和**期望答案**。
	//
	// 期望答案跟着场景一起住在 sim 里（`sim::golden` 的理由 #3），所以
	// `3way` 那道闸比的是 sim 里写死的常量，不是宿主自己算出来的东西 ——
	// 一份自己算出期望答案再和自己比的东西永远通过。
	GoldenTicks   uint32
	GoldenHash    uint64
	GoldenSeed    uint64
	GoldenMapSeed uint64
}

// EventCap 是事件缓冲装得下多少条。
//
// **算出来的**，不是又一个查询：sim 那边 `sim_event_size` 的注释说得很
// 清楚，容量是 `(event_buf - 8) / event`。宿主自己写死一个 256 的那天，
// sim 改了 `MAX_EVENTS` 而宿主没改，症状是读到缓冲外的字节。
func (s Sizes) EventCap() uint32 {
	if s.Event == 0 {
		return 0
	}
	return (s.EventBuf - eventHeaderBytes) / s.Event
}

// eventHeaderBytes 是 `EventSink` 的头：`{len u32, dropped u32}`。
const eventHeaderBytes = 8

// Module 是编译好一次的 sim。
//
// 编译一次、每房间 `InstantiateModule` 一次是 §7.2 第三层。**不做池化**：
// §17.8 的池化在约 1000 房间的量级才有收益，而它的风险正好是 rejoin 那道
// 闸在防的跨局残留（wasm global、静态数据区、池子里上一局的字节）。
// 要池化先要有一道能证伪它的闸，顺序不能反。
type Module struct {
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	sizes    Sizes
	// segNames 在探针实例上问一次就缓存 —— 它是编译期常量，而每次分叉
	// 诊断都重新实例化一个模块去问名字是荒谬的。
	segNames []string
	// imports 是模块的导入表。空表 = 这个模块连时间都读不到，于是
	// "宿主偷偷影响了结果"在这条路径上不可能发生。`imports` 闸断言它是空的。
	imports []string
	// Exports 是导出函数名的个数（-v 时打印）。
	exports int
}

// Compile 编译一份 sim_ffi.wasm。
//
// 它顺带开一个**探针实例**问出全部尺寸然后关掉：那些数是编译期常量，
// 而让每个房间各问一遍只会让同一个答案出现 n 次。
func Compile(ctx context.Context, code []byte) (*Module, error) {
	// 刻意**不**实例化 WASI：sim_ffi.wasm 不是 command module，它没有
	// main、没有 stdout、没有时钟。沙箱里什么都不给是这条路径的性质。
	rt := wazero.NewRuntime(ctx)
	compiled, err := rt.CompileModule(ctx, code)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("simhost: compile: %w", err)
	}

	m := &Module{rt: rt, compiled: compiled, exports: len(compiled.ExportedFunctions())}
	for _, f := range compiled.ImportedFunctions() {
		mod, name, _ := f.Import()
		m.imports = append(m.imports, mod+"."+name)
	}

	probe, err := rt.InstantiateModule(ctx, compiled,
		wazero.NewModuleConfig().WithName("sim-probe"))
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("simhost: instantiate probe: %w", err)
	}
	p := &Instance{ctx: ctx, mod: probe, mem: probe.Memory(), fns: map[string]api.Function{}}
	if p.mem == nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("simhost: the module does not export its memory")
	}
	m.sizes = p.readSizes()
	// 名字要一块缓冲才问得出来，所以探针也要切一小块 arena。
	p.a = arena{mem: p.mem, next: p.mem.Size(), end: p.mem.Size()}
	p.l.nameBuf, p.l.nameBufLen = p.a.alloc(nameBufBytes), nameBufBytes
	m.segNames = make([]string, m.sizes.SegmentCount)
	for i := range m.segNames {
		m.segNames[i] = p.askName("sim_segment_name", uint32(i))
		if m.segNames[i] == "" {
			m.segNames[i] = fmt.Sprintf("segment[%d]", i)
		}
	}
	if err := probe.Close(ctx); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("simhost: closing the probe: %w", err)
	}
	return m, nil
}

// Sizes 是编译时问出来的那些数。
func (m *Module) Sizes() Sizes { return m.sizes }

// Imports 是模块的导入表（`imports` 闸要它是空的）。
func (m *Module) Imports() []string { return m.imports }

// Exports 是导出函数的个数。
func (m *Module) Exports() int { return m.exports }

// SegmentName 把分段下标变成分段名。越界时退回下标本身 —— 在一份失败
// 报告里 `segment[9]` 比一个空串有用。
func (m *Module) SegmentName(i int) string {
	if i < 0 || i >= len(m.segNames) {
		return fmt.Sprintf("segment[%d]", i)
	}
	return m.segNames[i]
}

// SegmentIndex 按**名字**找分段下标。
//
// §10 那条：写死下标的那天它会装着地形的哈希，而每一条检查都通过。
func (m *Module) SegmentIndex(name string) (int, bool) {
	for i, n := range m.segNames {
		if n == name {
			return i, true
		}
	}
	return 0, false
}

// Close 放掉运行时（连同还活着的实例）。
func (m *Module) Close(ctx context.Context) error { return m.rt.Close(ctx) }

// ── 线性内存里的那块竞技场 ──────────────────────────────────────
//
// 真实宿主也是这么干的：内存由宿主分配一次，之后每 tick 零分配（§3.1b）。
// 这里"分配"就是 memory.grow，然后自己切。
//
// sim-ffi 的模块头契约要求各块缓冲 8 字节对齐且互不重叠。grow 的边界是
// 页对齐的，再让每段按 8 对齐 —— 这两条是算出来的，不是赌来的。

type arena struct {
	mem  api.Memory
	next uint32
	end  uint32
}

// alloc 切 n 个字节，不够就 grow。
//
// 按需 grow（而不是一次算总量）是因为录像那两块的大小取决于文件里的
// 帧数，而那个数在建实例的时候还不知道。页对齐的 end 保证了对齐在
// grow 之后依然成立。
func (a *arena) alloc(n uint32) uint32 {
	off := (a.next + 7) & ^uint32(7)
	if off+n > a.end {
		pages := (off + n - a.end + 0xFFFF) >> 16
		if _, ok := a.mem.Grow(pages); !ok {
			panic(fmt.Sprintf("simhost: memory.grow(%d pages) refused", pages))
		}
		a.end = a.mem.Size()
	}
	a.next = off + n
	return off
}

// nameBufBytes 是问名字用的缓冲。名字是 `&'static str`，最长的
// （`ReplayError` 那族）不到 20 个字节。
const nameBufBytes = 4 << 10

type layout struct {
	state, scratch, events uint32
	inputs, inputsLen      uint32
	segs                   uint32
	spec                   uint32
	content                uint32
	text, textLen          uint32
	view                   uint32
	nameBuf, nameBufLen    uint32
	rpHdr, rpHdrLen        uint32
	rpHash                 uint32
	// 录像帧那一块按需切（见 ensureReplay）。
	rpFrames, rpFramesCap uint32
}

// MaxInputsPerTick 是**一个 tick 能有多少条权威输入**。
//
// 这是一个真实的上界，不是一个富余的数字：一条意图被盖上哪个 tick 由
// 服务端决定，而一个刷消息的客户端能让很多条意图落在同一个 tick 上。
// 房间收到第 `MaxInputsPerTick + 1` 条时回 `Reject(Flooded)` ——
// 响亮地拒绝，而不是悄悄截断一个 tick 的输入（那会让两边的 sim 吃到
// 不同的输入，也就是一次由服务端自己造成的不同步）。
//
// 64 条 / tick / 房间 = 60 Hz 下每秒 3840 条，远超任何人类操作。
const MaxInputsPerTick = 64

// Instance 是一个房间独占的 sim。
//
// **不是并发安全的。** 它只被房间那个 goroutine 碰（§7.2 第一层：
// 一个 goroutine 独占房间状态，所以没有锁，所以没有锁 bug）。
type Instance struct {
	ctx context.Context
	mod api.Module
	mem api.Memory
	fns map[string]api.Function
	a   arena
	l   layout
	m   *Module

	sizes Sizes
	// inputBuf 是 Go 侧的编码缓冲，复用它是为了"每 tick 零分配"。
	inputBuf []byte
	// events 是每 tick 解出来的事件，切片复用（`events[:0]`）。
	events []Event
}

// Instance 开一个房间的实例。
func (m *Module) Instance(ctx context.Context, name string) (*Instance, error) {
	mod, err := m.rt.InstantiateModule(ctx, m.compiled,
		wazero.NewModuleConfig().WithName(name))
	if err != nil {
		return nil, fmt.Errorf("simhost: instantiate %s: %w", name, err)
	}
	mem := mod.Memory()
	if mem == nil {
		_ = mod.Close(ctx)
		return nil, fmt.Errorf("simhost: %s does not export its memory", name)
	}
	in := &Instance{
		ctx: ctx, mod: mod, mem: mem, m: m, sizes: m.sizes,
		fns:      map[string]api.Function{},
		inputBuf: make([]byte, MaxInputsPerTick*m.sizes.InputFrame),
		events:   make([]Event, 0, m.sizes.EventCap()),
	}
	in.a = arena{mem: mem, next: mem.Size(), end: mem.Size()}
	s := m.sizes
	in.l.state = in.a.alloc(s.State)
	in.l.scratch = in.a.alloc(s.Scratch)
	in.l.events = in.a.alloc(s.EventBuf)
	in.l.inputsLen = MaxInputsPerTick * s.InputFrame
	in.l.inputs = in.a.alloc(in.l.inputsLen)
	in.l.segs = in.a.alloc(8 * s.SegmentCount)
	in.l.spec = in.a.alloc(s.Spec)
	in.l.content = in.a.alloc(s.Content)
	in.l.textLen = rulesTextMax
	in.l.text = in.a.alloc(in.l.textLen)
	in.l.view = in.a.alloc(s.RenderView)
	in.l.nameBuf, in.l.nameBufLen = in.a.alloc(nameBufBytes), nameBufBytes
	in.l.rpHdrLen = s.ReplayHeader
	in.l.rpHdr = in.a.alloc(in.l.rpHdrLen)
	in.l.rpHash = in.a.alloc(16) // sim_replay_run 写两个 u64
	return in, nil
}

// Close 关掉这个实例。
func (in *Instance) Close() error {
	if in.mod == nil {
		return nil
	}
	err := in.mod.Close(in.ctx)
	in.mod = nil
	return err
}

// Sizes 是这个实例所属模块报的尺寸。
func (in *Instance) Sizes() Sizes { return in.sizes }

// Layout 是 arena 的几个偏移，给 `-v` 打印用。
func (in *Instance) Layout() (base, total uint32) {
	return in.l.state, in.a.next - in.l.state
}

// ── 对 wasm 的调用 ──────────────────────────────────────────────

func (in *Instance) fn(name string) api.Function {
	f, ok := in.fns[name]
	if !ok {
		f = in.mod.ExportedFunction(name)
		if f == nil {
			panic("simhost: the module does not export " + name)
		}
		in.fns[name] = f
	}
	return f
}

// call 把一次 trap 当成 panic。理由见 package 注释。
func (in *Instance) call(name string, args ...uint64) uint64 {
	res, err := in.fn(name).Call(in.ctx, args...)
	if err != nil {
		panic(fmt.Sprintf("simhost: %s trapped: %v", name, err))
	}
	if len(res) == 0 {
		return 0
	}
	return res[0]
}

func (in *Instance) u32(name string, args ...uint64) uint32 { return uint32(in.call(name, args...)) }
func (in *Instance) i32(name string, args ...uint64) int32 {
	return int32(uint32(in.call(name, args...)))
}

// read 返回**指向线性内存的切片**，不是拷贝。
//
// 零拷贝是 §5.4 要的那条（"任何编解码层都是不同步能进来的地方"），
// 代价是这个切片在下一次 `write` 或 `grow` 之后不再可信。要留着用的
// 调用方自己拷 —— `StateBytes` 就是那样做的。
func (in *Instance) read(off, n uint32) []byte {
	b, ok := in.mem.Read(off, n)
	if !ok {
		panic(fmt.Sprintf("simhost: read [%#x, +%d) is outside linear memory", off, n))
	}
	return b
}

func (in *Instance) write(off uint32, b []byte) {
	if !in.mem.Write(off, b) {
		panic(fmt.Sprintf("simhost: write [%#x, +%d) is outside linear memory", off, len(b)))
	}
}

func (in *Instance) askName(export string, i uint32) string {
	n := in.u32(export, uint64(i), uint64(in.l.nameBuf), uint64(in.l.nameBufLen))
	if n == 0 {
		return ""
	}
	return string(in.read(in.l.nameBuf, n))
}

func (in *Instance) readSizes() Sizes {
	// 名字缓冲还没切出来，所以这里只问纯数值的导出。
	return Sizes{
		Version:       in.u32("sim_version"),
		State:         in.u32("sim_state_size"),
		Scratch:       in.u32("sim_scratch_size"),
		EventBuf:      in.u32("sim_event_buf_size"),
		Event:         in.u32("sim_event_size"),
		Rect:          in.u32("sim_rect_size"),
		RenderView:    in.u32("sim_render_view_size"),
		InputFrame:    in.u32("sim_input_frame_size"),
		Spec:          in.u32("sim_spec_size"),
		Content:       in.u32("sim_content_size"),
		Turn:          in.u32("sim_turn_size"),
		WormView:      in.u32("sim_worm_view_size"),
		ProjView:      in.u32("sim_proj_view_size"),
		MaxTeams:      in.u32("sim_max_teams"),
		WormsPerTeam:  in.u32("sim_worms_per_team"),
		MaxWorms:      in.u32("sim_max_worms"),
		MaxWeapons:    in.u32("sim_max_weapons"),
		MaxProjView:   in.u32("sim_max_proj_view"),
		SegmentCount:  in.u32("sim_segment_count"),
		ReplayHeader:  in.u32("sim_replay_header_size"),
		GoldenTicks:   in.u32("sim_golden_ticks"),
		GoldenHash:    in.call("sim_golden_hash"),
		GoldenSeed:    in.call("sim_golden_seed"),
		GoldenMapSeed: in.call("sim_golden_map_seed"),
	}
}

// ── 开局 ────────────────────────────────────────────────────────

// Open 铺一局：开局契约 → `sim_init` → 地形 → 武器表 → 摆位。
//
// `spec` 是宿主填的那 `sim_spec_size()` 个字节（§6.4 的开局契约，由
// `worms.BattleSpec` 编码）—— 重力、风、回合时限、席位数都来自契约，
// 不来自 sim。
//
// 四步的**顺序是契约的一部分**：摆位要读地表高度，所以必须在铺地形
// 之后。顺序写错的症状是 `sim_place_worms` 返回 0，不是一次报错 ——
// 而一局没有虫子的对战会在第一次 step 里立刻 `GameOver`，看起来像
// "回合状态机坏了"。所以 `placed <= 0` 在这里是一次失败。
func (in *Instance) Open(spec []byte, mapSeed uint64, content []byte) error {
	if uint32(len(spec)) != in.sizes.Spec {
		return fmt.Errorf("simhost: the spec is %d bytes, sim_spec_size() is %d",
			len(spec), in.sizes.Spec)
	}
	in.write(in.l.spec, spec)
	if rc := in.i32("sim_init", uint64(in.l.state), uint64(in.l.spec)); rc != 0 {
		return fmt.Errorf("simhost: sim_init returned %d", rc)
	}
	// 地形生成和内容表在确定性边界之外（§4.8 / §11）：开局铺图是**场景**
	// 的事，不是 `sim_init` 的事。真实管线里这两步会是 terrain_upload
	// 和 weapons_upload。
	if rc := in.i32("sim_load_test_map", uint64(in.l.state), mapSeed); rc != 0 {
		return fmt.Errorf("simhost: sim_load_test_map returned %d", rc)
	}
	// 内容：服务端定下的那 `sim_content_size()` 个字节，**先验后装**。
	if uint32(len(content)) != in.sizes.Content {
		return fmt.Errorf("simhost: the content is %d bytes, sim_content_size() is %d",
			len(content), in.sizes.Content)
	}
	in.write(in.l.content, content)
	if rc := in.i32("sim_content_set", uint64(in.l.state), uint64(in.l.content)); rc != 0 {
		return fmt.Errorf("simhost: sim_content_set returned %d (the content is invalid)", rc)
	}
	placed := in.i32("sim_place_worms", uint64(in.l.state), uint64(in.l.spec))
	if placed <= 0 {
		return fmt.Errorf("simhost: sim_place_worms placed %d worms "+
			"— did the terrain get loaded first?", placed)
	}
	return nil
}

// rulesTextMax 是一份规则文本的上限。规则表只有十来个键，4 KB 已经是注释写满的量。
const rulesTextMax = 4096

// DefaultContent 是 sim 的默认内容（`sim_content_default`）。
func (in *Instance) DefaultContent() ([]byte, error) {
	if rc := in.i32("sim_content_default", uint64(in.l.content)); rc != 0 {
		return nil, fmt.Errorf("simhost: sim_content_default returned %d", rc)
	}
	// **拷一份**：`read` 返回的是线性内存的视图，而 `l.content` 这块下一次
	// `Open` / `ApplyRulesText` 就会被覆盖 —— 存着视图的调用方会安静地看到
	// 别的内容。
	return append([]byte(nil), in.read(in.l.content, in.sizes.Content)...), nil
}

// ApplyRulesText 把规则和武器数值（`key = value`）覆盖到 `content` 上。
//
// 解析在 sim 里（`sim_content_rules_text`）：这个仓库只有一个规则文本解析器，
// 宿主不写第二个。返回值的含义见那个导出：正数是读不懂的那一行。
func (in *Instance) ApplyRulesText(content, text []byte) ([]byte, error) {
	if uint32(len(content)) != in.sizes.Content {
		return nil, fmt.Errorf("simhost: the content is %d bytes, want %d", len(content), in.sizes.Content)
	}
	if uint32(len(text)) > in.l.textLen {
		return nil, fmt.Errorf("simhost: the rules text is %d bytes, the limit is %d", len(text), in.l.textLen)
	}
	in.write(in.l.content, content)
	in.write(in.l.text, text)
	rc := in.i32("sim_content_rules_text", uint64(in.l.content), uint64(in.l.text), uint64(len(text)))
	switch {
	case rc > 0:
		return nil, fmt.Errorf("rules text: line %d is not `key = value` with a known key and a number", rc)
	case rc < 0:
		return nil, fmt.Errorf("rules text: the result is out of range (sim_content_rules_text returned %d)", rc)
	}
	return append([]byte(nil), in.read(in.l.content, in.sizes.Content)...), nil
}

// ── 推进 ────────────────────────────────────────────────────────

// Event 是宿主解出来的一条 `sim::Event`（16 字节）。
//
//	0 kind u8  |  1 _pad u8  |  2 slot u16  |  4 pos.x i32  |  8 pos.y i32  |  12 param i32
//
// `Param` 的语义随 `Kind` 变（半径 / 掉血量 / 回合序号 / 死因 /
// **获胜队伍**）。最后那一个是 `BattleOutcome.Winner` 的唯一来源 ——
// 宿主不扫 `RenderView` 自己数（§4.1 禁的派生数据）。
type Event struct {
	Kind  uint8
	Slot  uint16
	X, Y  int32
	Param int32
}

// Step 喂一批输入并推进一个 tick，返回这一 tick 的事件。
//
// `frames` 是已经编码好的 `InputFrame` 字节（`n * sim_input_frame_size()`），
// 直接写进线性内存 —— 没有中间结构体，没有一次翻译（§5.4：任何编解码层
// 都是不同步能进来的地方）。
//
// 返回的切片在下一次 `Step` 之后被覆盖。
func (in *Instance) Step(frames []byte) ([]Event, error) {
	sz := in.sizes.InputFrame
	if uint32(len(frames))%sz != 0 {
		return nil, fmt.Errorf("simhost: %d bytes is not a whole number of %d-byte frames",
			len(frames), sz)
	}
	n := uint32(len(frames)) / sz
	if n > MaxInputsPerTick {
		return nil, fmt.Errorf("simhost: %d frames in one tick is over the %d cap",
			n, MaxInputsPerTick)
	}
	ptr := uint64(0) // n == 0 时允许传空指针（sim-ffi 契约）。
	if n > 0 {
		in.write(in.l.inputs, frames)
		ptr = uint64(in.l.inputs)
	}
	if rc := in.i32("sim_step_ffi", uint64(in.l.state), uint64(in.l.scratch),
		ptr, uint64(n), uint64(in.l.events)); rc != 0 {
		return nil, fmt.Errorf("simhost: sim_step_ffi returned %d", rc)
	}
	return in.drainEvents()
}

func (in *Instance) drainEvents() ([]Event, error) {
	hdr := in.read(in.l.events, eventHeaderBytes)
	n := binary.LittleEndian.Uint32(hdr[0:])
	dropped := binary.LittleEndian.Uint32(hdr[4:])
	if dropped != 0 {
		// 丢事件不是"少画一个特效"：`TurnEnded` 和 `GameOver` 都是事件，
		// 而这个房间靠它们认回合边界和收场。丢了就等于这一局的控制流
		// 有一段不存在了 —— 响亮地失败。
		return nil, fmt.Errorf("simhost: the event buffer dropped %d events "+
			"(capacity is %d)", dropped, in.sizes.EventCap())
	}
	if n > in.sizes.EventCap() {
		return nil, fmt.Errorf("simhost: the event buffer reports %d events, capacity is %d",
			n, in.sizes.EventCap())
	}
	in.events = in.events[:0]
	raw := in.read(in.l.events+eventHeaderBytes, n*in.sizes.Event)
	for i := range n {
		e := raw[i*in.sizes.Event:]
		in.events = append(in.events, Event{
			Kind:  e[0],
			Slot:  binary.LittleEndian.Uint16(e[2:]),
			X:     int32(binary.LittleEndian.Uint32(e[4:])),
			Y:     int32(binary.LittleEndian.Uint32(e[8:])),
			Param: int32(binary.LittleEndian.Uint32(e[12:])),
		})
	}
	return in.events, nil
}

// EventKindName 问 sim 要一个事件 kind 的名字。**不在宿主侧存表。**
//
// 这一族尤其不能抄错，因为它的全部用途就是在出事那天说出出了什么事。
// （`hosts/wazero-ffi` 刻意存了一份手抄表并逐个对 —— 那是它那道闸；
// 生产代码这边直接问。）
func (in *Instance) EventKindName(kind uint8) string {
	if s := in.askName("sim_event_kind_name", uint32(kind)); s != "" {
		return s
	}
	return fmt.Sprintf("kind[%d]", kind)
}

// ── 状态 ────────────────────────────────────────────────────────

// Hash 是整个 `State` 的总哈希。
func (in *Instance) Hash() uint64 { return in.call("sim_hash", uint64(in.l.state)) }

// Segments 是分段哈希（§3.5b），用来定位不同步。
func (in *Instance) Segments() []uint64 {
	n := in.sizes.SegmentCount
	if rc := in.i32("sim_hash_segments", uint64(in.l.state), uint64(in.l.segs)); rc != 0 {
		panic(fmt.Sprintf("simhost: sim_hash_segments returned %d", rc))
	}
	raw := in.read(in.l.segs, 8*n)
	out := make([]uint64, n)
	for i := range out {
		out[i] = binary.LittleEndian.Uint64(raw[8*i:])
	}
	return out
}

// SegmentName 见 `Module.SegmentName`。
func (in *Instance) SegmentName(i int) string { return in.m.SegmentName(i) }

// SegmentIndex 见 `Module.SegmentIndex`。
func (in *Instance) SegmentIndex(name string) (int, bool) { return in.m.SegmentIndex(name) }

// GameOver 问 sim 这一局结束了没有。**宿主不自己判**（§4.1）。
func (in *Instance) GameOver() bool {
	return in.u32("sim_game_over", uint64(in.l.state)) != 0
}

// AcceptsInput 问 sim 这个席位现在能不能操作。
//
// 它**不是一个拒绝条件**：轮不到的席位发来的意图照样进权威日志，因为
// sim 自己会丢掉它（`Turn::accepts_from`），而录像和实际跑的必须是同一
// 串输入。宿主在这里先替 sim 筛一遍的那天，`.wrpl` 里少了几帧，而放
// 出来的哈希照样对。
func (in *Instance) AcceptsInput(seat uint8) bool {
	return in.u32("sim_accepts_input", uint64(in.l.state), uint64(seat)) != 0
}

// SimTick 是 sim 自己记的 tick（从 `RenderView` 的头部读）。
//
// 房间也自己数 tick。两个数都要是因为它们是两条独立的通道：房间数的是
// "我 step 了几次"，sim 报的是"我走到哪了"，而它们不一致意味着有一次
// step 没发生或者发生了两次 —— 一个没人会怀疑的 bug。
func (in *Instance) SimTick() uint32 {
	if rc := in.i32("sim_render_view", uint64(in.l.state), uint64(in.l.view)); rc != 0 {
		panic(fmt.Sprintf("simhost: sim_render_view returned %d", rc))
	}
	return binary.LittleEndian.Uint32(in.read(in.l.view, 4))
}

// WormSummary 是一只活着的虫子，给"停在第 N tick"那一行用。
type WormSummary struct {
	Slot int
	Team int
	X, Y int16
	Hp   uint16
}

// Worms 读出这一刻的虫子（从 `RenderView` 的中段读；死的不算）。宿主不扫 `State` 自己数
// —— 虫子的位置和血量在 sim 里，这里只是把它给出去的那份投影读出来。
func (in *Instance) Worms() []WormSummary {
	if rc := in.i32("sim_render_view", uint64(in.l.state), uint64(in.l.view)); rc != 0 {
		panic(fmt.Sprintf("simhost: sim_render_view returned %d", rc))
	}
	off := 8 + in.sizes.Turn
	wv := in.sizes.WormView
	out := make([]WormSummary, 0, in.sizes.WormsPerTeam*in.sizes.MaxTeams)
	for i := uint32(0); i < in.sizes.MaxWorms; i++ {
		raw := in.read(in.l.view+off+i*wv, wv)
		if raw[7] == 0 { // alive
			continue
		}
		out = append(out, WormSummary{
			Slot: int(i), Team: int(raw[6]),
			X: int16(binary.LittleEndian.Uint16(raw[0:])),
			Y: int16(binary.LittleEndian.Uint16(raw[2:])),
			Hp: binary.LittleEndian.Uint16(raw[4:]),
		})
	}
	return out
}

// StateBytes 把整个 `State` 拷出来。
//
// 快照就是那串字节 —— **没有序列化步骤**。这是扁平 `Pod` `State` 第四次
// 付息（§2.2 数的是快照、FFI、rejoin，这里是网络快照）。
//
// 这里拷贝是必须的：返回的字节要进出站队列，活过下一次 `Step`。
func (in *Instance) StateBytes() []byte {
	return append([]byte(nil), in.read(in.l.state, in.sizes.State)...)
}

// LoadState 把一份快照字节装回去。
//
// 它**不校验**那些字节自洽（没有任何便宜的办法做到），所以调用方只该
// 拿服务端发来的快照喂它。装完之后第一件该做的事是比哈希 —— 那是这条
// 路径上唯一诚实的确认。
func (in *Instance) LoadState(b []byte) error {
	if uint32(len(b)) != in.sizes.State {
		return fmt.Errorf("simhost: the snapshot is %d bytes, sim_state_size() is %d",
			len(b), in.sizes.State)
	}
	in.write(in.l.state, b)
	return nil
}

// FillScratch 把 scratch 刷成一段**可复现的垃圾**。
//
// 用途是 rejoin 那道闸：第二个实例刻意拿一块敌意 scratch，因为那正是
// 一个真实宿主在池子里拿到的东西。一个从零页开始的 rejoin 测试验不了
// "模拟的状态全在 State 里"（§3.5b）—— 零页恰好是最良性的那种垃圾。
func (in *Instance) FillScratch() {
	b := make([]byte, in.sizes.Scratch)
	s := uint64(0xDEAD_BEEF_CAFE_F00D)
	for i := range b {
		// splitmix64 —— 固定种子，因为垃圾也必须是可复现的垃圾。
		s += 0x9E37_79B9_7F4A_7C15
		z := s
		z = (z ^ (z >> 30)) * 0xBF58_476D_1CE4_E5B9
		z = (z ^ (z >> 27)) * 0x94D0_49BB_1331_11EB
		b[i] = byte(z >> 31)
	}
	in.write(in.l.scratch, b)
}

// ── golden 场景与录像 ───────────────────────────────────────────

// GoldenSpec 是 golden 那局开局契约的**参考值**。
//
// 真实路径是宿主**自己填**那些字节（`worms.BattleSpec.Encode`），这个
// 函数是用来**对照**的 —— `sizes` 闸比的就是这两份。
func (in *Instance) GoldenSpec() []byte {
	if rc := in.i32("sim_golden_spec", uint64(in.l.spec)); rc != 0 {
		panic(fmt.Sprintf("simhost: sim_golden_spec returned %d", rc))
	}
	return append([]byte(nil), in.read(in.l.spec, in.sizes.Spec)...)
}

// GoldenScript 是 golden 那 20 条参考输入的字节。
func (in *Instance) GoldenScript() []byte {
	n := in.u32("sim_golden_script_len")
	frames := in.a.alloc(n * in.sizes.InputFrame)
	got := in.u32("sim_golden_script", uint64(frames), uint64(n))
	if got != n {
		panic(fmt.Sprintf("simhost: sim_golden_script wrote %d of %d frames", got, n))
	}
	return append([]byte(nil), in.read(frames, n*in.sizes.InputFrame)...)
}

// GoldenReplayHeader 是 golden 那一局作为一份录像的 128 字节头部。
//
// `worms.InputOnlyRecorder` 拿它当模板，再写入场景字段和必要的容器版本。
func (in *Instance) GoldenReplayHeader() []byte {
	if rc := in.i32("sim_golden_replay_header", uint64(in.l.rpHdr)); rc != 0 {
		panic(fmt.Sprintf("simhost: sim_golden_replay_header returned %d", rc))
	}
	return append([]byte(nil), in.read(in.l.rpHdr, in.l.rpHdrLen)...)
}

// 录像读写共用的容器字段，和 sim::replay::ReplayHeader 对齐。
const (
	ReplayFormatOffset      = 4 // u16：1 = 只有帧，2 = 帧后有内容块，3 = 内容块之后还有一块"戴着什么"
	ReplayFormatPlain       = 1
	ReplayFormatWithContent = 2
	ReplayFormatWithWorn    = 3
	// 版本 3 头部里"戴着什么"那一块的长度（u16），在预留区的前两个字节。
	ReplayWornLenOffset = 96
)

// ReplayFileSize 是一份 n 帧的版本 1 录像的长度。版本 2 再加 Sizes.Content，版本 3 再加"戴着什么"那一块。
//
// 宿主自己算 `128 + 20*n` 的那天，算错的症状是读最后一帧时少 20 个
// 字节 —— 一局少放一次开火，然后回放报 `StateHash`，一条指向物理的诊断。
func (in *Instance) ReplayFileSize(frames uint32) uint32 {
	return in.u32("sim_replay_file_size", uint64(frames))
}

// ensureReplay 保证录像帧那一块装得下 n 帧。
func (in *Instance) ensureReplay(n uint32) {
	need := n * in.sizes.InputFrame
	if in.l.rpFramesCap >= need {
		return
	}
	in.l.rpFrames, in.l.rpFramesCap = in.a.alloc(need), need
}

// ReplayRun 放一份录像，返回 (返回码, 第一个 u64, 第二个 u64)。
//
// 成功时第一个是终局哈希；失败时第一个是头部声明的值、第二个是实际
// 算出来的值 —— 两个都要，因为诊断是"期待 A 得到 B"而调用方手里只有
// 文件里那个 A。
//
// 放之前把 scratch 刷成垃圾：一份录像要能在一个**脏实例**上放出同一个
// 结果，否则它作为取证手段一文不值。
func (in *Instance) ReplayRun(hdr, frames, content []byte) (int32, uint64, uint64) {
	if uint32(len(hdr)) != in.l.rpHdrLen {
		panic(fmt.Sprintf("simhost: the replay header is %d bytes, sim says %d",
			len(hdr), in.l.rpHdrLen))
	}
	n := uint32(len(frames)) / in.sizes.InputFrame
	in.ensureReplay(n)
	in.FillScratch()
	in.write(in.l.rpHdr, hdr)
	if n > 0 {
		in.write(in.l.rpFrames, frames)
	}
	fn := "sim_replay_run"
	args := []uint64{uint64(in.l.rpHdr), uint64(in.l.rpFrames), uint64(n)}
	if len(content) != 0 {
		if uint32(len(content)) != in.sizes.Content {
			panic(fmt.Sprintf("simhost: the replay content is %d bytes, sim says %d",
				len(content), in.sizes.Content))
		}
		in.write(in.l.content, content)
		fn = "sim_replay_run_with_content"
		args = append(args, uint64(in.l.content))
	}
	args = append(args,
		uint64(in.l.state), uint64(in.l.scratch), uint64(in.l.events),
		uint64(in.l.rpHash))
	code := in.i32(fn, args...)
	pair := in.read(in.l.rpHash, 16)
	return code, binary.LittleEndian.Uint64(pair), binary.LittleEndian.Uint64(pair[8:])
}

// ReplayOpen 只做回放的第一步：校验开局契约、把 state 摆到 tick 0，不推进。
// 之后由 ReplayDriveUntil 按调用方的时钟推进（"停在第 N tick"的排查工具、可见播放器）。
// 返回值和 ReplayRun 同一套。调用前先 FillScratch（和 ReplayRun 一样：一份录像要能在脏实例上放）。
func (in *Instance) ReplayOpen(hdr, frames, content []byte) (int32, uint64, uint64) {
	if uint32(len(hdr)) != in.l.rpHdrLen {
		panic(fmt.Sprintf("simhost: the replay header is %d bytes, sim says %d", len(hdr), in.l.rpHdrLen))
	}
	n := uint32(len(frames)) / in.sizes.InputFrame
	in.ensureReplay(n)
	in.FillScratch()
	in.write(in.l.rpHdr, hdr)
	if n > 0 {
		in.write(in.l.rpFrames, frames)
	}
	fn := "sim_replay_open_with_content"
	args := []uint64{uint64(in.l.rpHdr), uint64(in.l.rpFrames), uint64(n), 0}
	if len(content) != 0 {
		if uint32(len(content)) != in.sizes.Content {
			panic(fmt.Sprintf("simhost: the replay content is %d bytes, sim says %d", len(content), in.sizes.Content))
		}
		in.write(in.l.content, content)
		args[3] = uint64(in.l.content)
	}
	args = append(args, uint64(in.l.state), uint64(in.l.rpHash))
	code := in.i32(fn, args...)
	pair := in.read(in.l.rpHash, 16)
	return code, binary.LittleEndian.Uint64(pair), binary.LittleEndian.Uint64(pair[8:])
}

// ReplayDriveUntil 从 state.tick 推进到 until，返回停下时的 tick。要先把 hdr / frames 写进缓冲
// （ReplayOpen 做了）并且 ReplayOpen 返回过 0。u32::MAX 表示空指针。
func (in *Instance) ReplayDriveUntil(frames []byte, until uint32) uint32 {
	n := uint32(len(frames)) / in.sizes.InputFrame
	return uint32(in.i32("sim_replay_drive_until", uint64(in.l.rpFrames), uint64(n), uint64(until),
		uint64(in.l.state), uint64(in.l.scratch), uint64(in.l.events)))
}

// ReplayErrorName 把一个负返回码变成人话。**向 sim 问**，不在宿主侧存表。
func (in *Instance) ReplayErrorName(code int32) string {
	if code >= 0 {
		return "OK"
	}
	if s := in.askName("sim_replay_error_name", uint32(-code)); s != "" {
		return s
	}
	return fmt.Sprintf("error[%d]", -code)
}
