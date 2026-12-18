// Package worms 是爆爆小队这一个游戏的房间逻辑：协议的数据平面、锁步
// 房间、录像。
//
// 依赖方向是 `core/ ← worms/ ← hosts/`，绝不反向（§18）。`core` 不知道
// `InputFrame` 里哪个字段是角度，不知道回合是什么，也不知道哈希怎么算；
// 这个 package 是唯一知道的那一层。CI 守着这条方向（`go list -deps
// ./core/...` 里不许出现 `/worms/`），不靠记性。
package worms

import (
	"encoding/binary"
	"fmt"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ── 宿主侧的协议镜像 ────────────────────────────────────────────
//
// 下面这些常量和结构体是**宿主对协议的理解**。它们和 sim 的尺寸查询逐个
// 比对（`CheckMirror`，`sizes` 那道闸）—— 一边改了另一边没改，报出来的是
// "尺寸不符"，而不是一个没人看得懂的哈希不一致。

// SimVersion 是本宿主实现的那个版本。
//
// 握手时和客户端报的那个比，**不一致就拒绝开局**（§5.6：版本倾斜不是要
// 容忍，是要禁止）。protobuf 式的前向兼容在 lockstep 里是负资产：它把
// 一次响亮的握手失败变成一次安静的局中不同步。
// 3：`Welcome` 带上了内容（武器表 + 规则表，320 字节），服务端定、客户端原样装。
const SimVersion = 3

const (
	// InputFrameBytes 是 §5.1 那 20 个字节。
	InputFrameBytes = 20
	// EventBytes 是一条 `sim::Event`。
	EventBytes = 16
	// SpecBytes 是开局契约（§6.4）。M1 时是 16 —— M2 加了 turn_ticks
	// 和三个席位字段。
	SpecBytes = 24
	// ContentBytes 是内容（武器表 + 规则表，`sim::content::Content`）。宿主**不解**
	// 它 —— 布局是 sim 的事，宿主只搬这些字节。
	ContentBytes = 320
	// FxFracBits 是 Q16.16 的小数位。宿主侧只在开局契约上用到定点数，
	// 热路径上没有第二处 —— 宿主侧没有物理（§9.4）。
	FxFracBits = 16
)

// 六种意图（`sim::IntentKind`）。**数值永不复用、永不重排** —— 录像里
// 存着它们。
const (
	IntentMove    = 1
	IntentAim     = 2
	IntentFire    = 3
	IntentUseItem = 4
	IntentEndTurn = 5
	// IntentJump：`x == 0` 往前跳，`x == 1` 后空翻（M6）。
	IntentJump = 6
	// intentMin / intentMax 是意图校验的边界（§5.4：Pod 给你内存安全，
	// 不给你业务正确性）。
	intentMin = IntentMove
	intentMax = IntentJump
)

// 事件 kind（`sim::EventKind`）。
//
// 这个房间只**认**其中两个（`TurnEnded` → 广播哈希，`GameOver` → 收场），
// 但整张表都在这里，因为 `CheckKinds` 要逐个问 sim 要名字 —— 宿主少了
// 一个 kind 的症状是一条事件被 default 分支吃掉，而那正好是"回合结束了
// 但没人注意到"的样子。
const (
	EvImpact       = 1
	EvOutOfBounds  = 2
	EvSubstepLimit = 3
	EvTerrainCarve = 4
	EvWormDamaged  = 5
	EvWormDied     = 6
	EvTurnBegan    = 7
	EvTurnEnded    = 8
	EvGameOver     = 9
	EvRopeAttached = 10
	evMax          = EvRopeAttached
)

// kindNames 是宿主手抄的那张表。
//
// 它的用途**只有一个**：让 `CheckKinds` 能和 sim 逐个对。日志里要印
// 名字的地方问 `Instance.EventKindName`，不读这张表 —— 一份手抄表在
// 诊断路径上是一个会说谎的东西。
var kindNames = map[uint8]string{
	EvImpact:       "Impact",
	EvOutOfBounds:  "OutOfBounds",
	EvSubstepLimit: "SubstepLimit",
	EvTerrainCarve: "TerrainCarved",
	EvWormDamaged:  "WormDamaged",
	EvWormDied:     "WormDied",
	EvTurnBegan:    "TurnBegan",
	EvTurnEnded:    "TurnEnded",
	EvGameOver:     "GameOver",
	EvRopeAttached: "RopeAttached",
}

// ── InputFrame ──────────────────────────────────────────────────

// InputFrame 是 §5.1 那 20 个字节的扁平镜像。
//
//	 0 tick   u32      哪个 tick。**服务端盖**（见 Intent 的调度语义）
//	 4 angle  u16      Aim 用，整圈 1024 步
//	 6 power  u16      Aim 用，[0,1) 的归一化分数
//	 8 x      i16      Move 用（方向的符号）；M2 不读 y
//	10 y      i16
//	12 weapon u16      UseItem 用
//	14 kind   u8       IntentKind
//	15 slot   u8       哪个席位。**服务端填，客户端不可信**（§5.4）
//	16 _pad   [4]u8    必须是零 —— 它进哈希
//
// §5.4 的文档里画的是 `Intent`（16 B）+ `InputFrameHeader`（8 B），那是
// 过期的：落地的是这一个扁平结构，tick 和 slot 在每一帧里
// （`crates/sim/src/input.rs:77`）。
type InputFrame struct {
	Tick   uint32
	Angle  uint16
	Power  uint16
	X      int16
	Y      int16
	Weapon uint16
	Kind   uint8
	Slot   uint8
}

// Encode 把一帧写进 b 的头 20 个字节。
func (f InputFrame) Encode(b []byte) {
	binary.LittleEndian.PutUint32(b[0:], f.Tick)
	binary.LittleEndian.PutUint16(b[4:], f.Angle)
	binary.LittleEndian.PutUint16(b[6:], f.Power)
	binary.LittleEndian.PutUint16(b[8:], uint16(f.X))
	binary.LittleEndian.PutUint16(b[10:], uint16(f.Y))
	binary.LittleEndian.PutUint16(b[12:], f.Weapon)
	b[14] = f.Kind
	b[15] = f.Slot
	// `_pad: [u8; 4]`。**必须清零** —— 它进哈希。
	b[16], b[17], b[18], b[19] = 0, 0, 0, 0
}

// DecodeInputFrame 从 20 个字节解出一帧。
//
// 它**不校验语义**（§5.4：Pod 转换是安全的，语义校验不是）。校验在
// `ValidateIntent` 里，而且刻意是分开的两步：解出来之后才能说出
// "kind 是 7，不在 1..5 里"这种话。
func DecodeInputFrame(b []byte) InputFrame {
	return InputFrame{
		Tick:   binary.LittleEndian.Uint32(b[0:]),
		Angle:  binary.LittleEndian.Uint16(b[4:]),
		Power:  binary.LittleEndian.Uint16(b[6:]),
		X:      int16(binary.LittleEndian.Uint16(b[8:])),
		Y:      int16(binary.LittleEndian.Uint16(b[10:])),
		Weapon: binary.LittleEndian.Uint16(b[12:]),
		Kind:   b[14],
		Slot:   b[15],
	}
}

// PadIsZero 说这 20 个字节的 `_pad` 是不是零。
//
// 收端校验 padding 是零不是洁癖：不校验的话那 4 个字节就是一条**安静的
// 将来不兼容通道** —— 哪天有人往里塞了东西，老服务端会把它原样写进
// 权威日志和录像，而两边的 sim 会把它算进哈希。
func PadIsZero(b []byte) bool {
	return b[16] == 0 && b[17] == 0 && b[18] == 0 && b[19] == 0
}

// ── 开局契约（§6.4）────────────────────────────────────────────

// BattleSpec 是那 24 个字节。
//
// 只有 `Seed` 和 `MapSeed` 跟场景有关；其余六个字段是**开局参数**，真实
// 路径上来自服务端（M5 的 match 服务），不来自 sim。所以宿主必须自己
// 写出那两个 Q16.16 的值和四个席位字段 —— `sim_golden_spec` 的用途是
// **对照**（`sizes` 闸），不是数据源。
type BattleSpec struct {
	Seed         uint64
	Gravity      int32 // Q16.16
	WindMax      int32 // Q16.16
	TurnTicks    uint32
	Teams        uint8
	WormsPerTeam uint8
	WormHP       uint16
}

// Encode 写出那 24 个字节。
func (s BattleSpec) Encode() []byte {
	b := make([]byte, SpecBytes)
	binary.LittleEndian.PutUint64(b[0:], s.Seed)
	binary.LittleEndian.PutUint32(b[8:], uint32(s.Gravity))
	binary.LittleEndian.PutUint32(b[12:], uint32(s.WindMax))
	binary.LittleEndian.PutUint32(b[16:], s.TurnTicks)
	b[20] = s.Teams
	b[21] = s.WormsPerTeam
	binary.LittleEndian.PutUint16(b[22:], s.WormHP)
	return b
}

// FxRatio 是 `Fx::ratio` 的宿主侧对应物：Q16.16 的有理数字面量。
func FxRatio(num, den int32) int32 {
	v := (int64(num) << FxFracBits) / int64(den)
	if v < 0 && (int64(num)<<FxFracBits)%int64(den) != 0 {
		v-- // 向 -∞ 取整，和 `Fx` 全局约定一致
	}
	return int32(v)
}

// GoldenSpec 是 golden 那一局的开局契约，由宿主**自己填**。
//
// 重力 0.15 和风上限 0.03 跟武器表里的 max_power 是**一起定的**
// （见 `SimSpec::m0_default` 的注释）：单独调任何一个都会毁掉射程。
// 回合时限 300 tick 比 sim 的默认值 1800 短 —— 那是场景的选择。
func GoldenSpec(seed uint64) BattleSpec {
	return BattleSpec{
		Seed:         seed,
		Gravity:      FxRatio(15, 100), // 0.15 px/tick²
		WindMax:      FxRatio(3, 100),  // ±0.03
		TurnTicks:    300,
		Teams:        2,
		WormsPerTeam: 4,
		WormHP:       100,
	}
}

// ── 控制面之外的消息载荷 ────────────────────────────────────────
//
// 每一条都是定长（或者定长头 + 定长元素的数组）、全小端、全 Pod。
// `_pad` 必须是零，而且**收端校验是零** —— 理由同 `PadIsZero`。

// HelloBytes 是 `01 Hello` 的载荷长度。
//
//	 0 sim_version   u32
//	 4 _pad          u32
//	 8 behavior_hash u64   = sim_golden_hash()
//	16 room          u64
//	24 seat          u8
//	25 _pad          [3]u8
//	28 have_tick     u32   > 0 = 这是一次重连
const HelloBytes = 32

// Hello 是握手。
//
// 它**同时**带版本号和行为哈希：版本号说"协议变了"，哈希说"行为变了"，
// 两件事互不蕴含（`golden.rs:161` —— 改一个常量能让行为变而版本号不变）。
// 这里是唯一一次响亮的握手失败机会（§5.6）。
type Hello struct {
	SimVersion   uint32
	BehaviorHash uint64
	Room         uint64
	Seat         uint8
	HaveTick     uint32
}

func (h Hello) Encode() []byte {
	b := make([]byte, HelloBytes)
	binary.LittleEndian.PutUint32(b[0:], h.SimVersion)
	binary.LittleEndian.PutUint64(b[8:], h.BehaviorHash)
	binary.LittleEndian.PutUint64(b[16:], h.Room)
	b[24] = h.Seat
	binary.LittleEndian.PutUint32(b[28:], h.HaveTick)
	return b
}

// DecodeHello 解一条 Hello。第二个返回值 = padding 是零。
func DecodeHello(b []byte) (Hello, bool) {
	if len(b) != HelloBytes {
		return Hello{}, false
	}
	zero := binary.LittleEndian.Uint32(b[4:]) == 0 &&
		b[25] == 0 && b[26] == 0 && b[27] == 0
	return Hello{
		SimVersion:   binary.LittleEndian.Uint32(b[0:]),
		BehaviorHash: binary.LittleEndian.Uint64(b[8:]),
		Room:         binary.LittleEndian.Uint64(b[16:]),
		Seat:         b[24],
		HaveTick:     binary.LittleEndian.Uint32(b[28:]),
	}, zero
}

// HelloRoom 从一条 `Hello` 的载荷里读出房间号，给 `core.Battle` 分流用：`core`
// 不知道 `Hello` 长什么样，只问"这是给哪个房间的"。第二个返回值 = 这 32 个字节
// 是一条 Hello（padding 不是零的也算 —— 那是房间拒绝它的事，不是分流的事）。
func HelloRoom(payload []byte) (room uint64, ok bool) {
	if len(payload) != HelloBytes {
		return 0, false
	}
	h, _ := DecodeHello(payload)
	return h.Room, true
}

// WelcomeBytes 是 `02 Welcome` 的载荷长度。
//
//	 0 seat       u8
//	 1 _pad       [3]u8
//	 4 start_tick u32
//	 8 map_seed   u64
//	16 spec       [SpecBytes]u8
const WelcomeBytes = 16 + SpecBytes + ContentBytes

// Welcome 是开局契约交给客户端的那一份。
//
// 客户端**不自己填** spec：它收到的 24 个字节原样喂给 `sim_init`。那是
// 因为开局契约是服务端的决定（§6.4），而一个客户端自己拼出来的契约和
// 服务端那份差一个字节的症状就是整局不同步。
type Welcome struct {
	Seat      uint8
	StartTick uint32
	MapSeed   uint64
	Spec      []byte
	// Content 是这一局的内容（`sim::content::Content` 的字节），服务端定。
	Content []byte
}

func (w Welcome) Encode() []byte {
	b := make([]byte, WelcomeBytes)
	b[0] = w.Seat
	binary.LittleEndian.PutUint32(b[4:], w.StartTick)
	binary.LittleEndian.PutUint64(b[8:], w.MapSeed)
	copy(b[16:], w.Spec)
	copy(b[16+SpecBytes:], w.Content)
	return b
}

func DecodeWelcome(b []byte) (Welcome, bool) {
	if len(b) != WelcomeBytes {
		return Welcome{}, false
	}
	if b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return Welcome{}, false
	}
	return Welcome{
		Seat:      b[0],
		StartTick: binary.LittleEndian.Uint32(b[4:]),
		MapSeed:   binary.LittleEndian.Uint64(b[8:]),
		Spec:      append([]byte(nil), b[16:16+SpecBytes]...),
		Content:   append([]byte(nil), b[16+SpecBytes:]...),
	}, true
}

// ConfirmHeaderBytes 是 `04 Confirm` 的头。
//
//	0 upto_tick u32   客户端只许 step 到这个 tick（含）
//	4 count     u16   这一窗口新定下来的帧数
//	6 _pad      u16
const ConfirmHeaderBytes = 8

// EncodeConfirm 拼一条 Confirm：头 + count 个已经编码好的 InputFrame。
func EncodeConfirm(upto uint32, frames []byte) []byte {
	n := len(frames) / InputFrameBytes
	b := make([]byte, ConfirmHeaderBytes+len(frames))
	binary.LittleEndian.PutUint32(b[0:], upto)
	binary.LittleEndian.PutUint16(b[4:], uint16(n))
	copy(b[ConfirmHeaderBytes:], frames)
	return b
}

// DecodeConfirm 解一条 Confirm，返回 upto 和帧字节（指向 b，不拷）。
func DecodeConfirm(b []byte) (upto uint32, frames []byte, err error) {
	if len(b) < ConfirmHeaderBytes {
		return 0, nil, fmt.Errorf("worms: a Confirm is %d bytes, the header alone is %d",
			len(b), ConfirmHeaderBytes)
	}
	if binary.LittleEndian.Uint16(b[6:]) != 0 {
		return 0, nil, fmt.Errorf("worms: a Confirm has a non-zero pad")
	}
	upto = binary.LittleEndian.Uint32(b[0:])
	n := int(binary.LittleEndian.Uint16(b[4:]))
	// 长度和 count 必须互相对得上。只信其中一个的那天，一条被截断的
	// 消息会变成一次"少了几帧"的不同步，而不是一次解码失败。
	if len(b) != ConfirmHeaderBytes+n*InputFrameBytes {
		return 0, nil, fmt.Errorf("worms: a Confirm says %d frames but carries %d bytes",
			n, len(b)-ConfirmHeaderBytes)
	}
	return upto, b[ConfirmHeaderBytes:], nil
}

// HashHeaderBytes 是 `05 TurnHash` / `06 HashReport` 的头。
//
//	0 tick u32
//	4 segs u16   后面跟着几个分段哈希
//	6 _pad u16
//	8 hash u64   总哈希
//
// **两个方向同一个布局。** 计划里这两条原本只有 16 字节（tick + 总哈希），
// 加上分段是因为 `-drop-frame` 那道闸要求"报出分叉的 tick **和分段名**"：
// 只有总哈希的话，一次分叉的全部信息就是"散了"，而分段哈希是 §3.5b
// 专门为这一刻存在的东西。
const HashHeaderBytes = 16

// EncodeHashReport 拼一条 TurnHash / HashReport。
func EncodeHashReport(tick uint32, hash uint64, segs []uint64) []byte {
	b := make([]byte, HashHeaderBytes+8*len(segs))
	binary.LittleEndian.PutUint32(b[0:], tick)
	binary.LittleEndian.PutUint16(b[4:], uint16(len(segs)))
	binary.LittleEndian.PutUint64(b[8:], hash)
	for i, s := range segs {
		binary.LittleEndian.PutUint64(b[HashHeaderBytes+8*i:], s)
	}
	return b
}

// DecodeHashReport 解一条 TurnHash / HashReport。
func DecodeHashReport(b []byte) (tick uint32, hash uint64, segs []uint64, err error) {
	if len(b) < HashHeaderBytes {
		return 0, 0, nil, fmt.Errorf("worms: a hash report is %d bytes, the header alone is %d",
			len(b), HashHeaderBytes)
	}
	if binary.LittleEndian.Uint16(b[6:]) != 0 {
		return 0, 0, nil, fmt.Errorf("worms: a hash report has a non-zero pad")
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	if len(b) != HashHeaderBytes+8*n {
		return 0, 0, nil, fmt.Errorf("worms: a hash report says %d segments but carries %d bytes",
			n, len(b)-HashHeaderBytes)
	}
	segs = make([]uint64, n)
	for i := range segs {
		segs[i] = binary.LittleEndian.Uint64(b[HashHeaderBytes+8*i:])
	}
	return binary.LittleEndian.Uint32(b[0:]), binary.LittleEndian.Uint64(b[8:]), segs, nil
}

// SnapshotHeaderBytes 是 `07 Snapshot` 的头：`{tick u32, len u32}`。
const SnapshotHeaderBytes = 8

// EncodeSnapshot 拼一条快照。
//
// 531,248 个字节原样发，**不压缩**（§5.4 列的 RLE + zstd 不在这一刀）：
// 一局只发几次，不在热路径上。先压缩再测它值不值，顺序就反了。
func EncodeSnapshot(tick uint32, state []byte) []byte {
	b := make([]byte, SnapshotHeaderBytes+len(state))
	binary.LittleEndian.PutUint32(b[0:], tick)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(state)))
	copy(b[SnapshotHeaderBytes:], state)
	return b
}

// DecodeSnapshot 解一条快照。返回的 state 指向 b，不拷。
func DecodeSnapshot(b []byte) (tick uint32, state []byte, err error) {
	if len(b) < SnapshotHeaderBytes {
		return 0, nil, fmt.Errorf("worms: a Snapshot is %d bytes, the header alone is %d",
			len(b), SnapshotHeaderBytes)
	}
	n := int(binary.LittleEndian.Uint32(b[4:]))
	if len(b) != SnapshotHeaderBytes+n {
		return 0, nil, fmt.Errorf("worms: a Snapshot says %d bytes but carries %d",
			n, len(b)-SnapshotHeaderBytes)
	}
	return binary.LittleEndian.Uint32(b[0:]), b[SnapshotHeaderBytes:], nil
}

// DecodeBye 解一条 `08 Bye`：`{reason u8, _pad[3], winner i32}`。
//
// 编码在 `core.byePayload` 里 —— 那一条是 `core` 发的，因为"这一局结束了"
// 是宿主的事；解码在这里，因为获胜队伍的**含义**（-1 = 平局）是游戏的事。
func DecodeBye(b []byte) (timeout bool, winner int32, err error) {
	if len(b) != 8 {
		return false, 0, fmt.Errorf("worms: a Bye is %d bytes, want 8", len(b))
	}
	if b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return false, 0, fmt.Errorf("worms: a Bye has a non-zero pad")
	}
	return b[0] != 0, int32(binary.LittleEndian.Uint32(b[4:])), nil
}

// ── 镜像比对（`sizes` 那道闸）──────────────────────────────────

// CheckMirror 把宿主镜像和 sim 报的尺寸逐个对，返回**全部**不符之处。
//
// 不提前返回：一次跑里尽可能多的诊断，因为重跑一次要重编 wasm。
func CheckMirror(s simhost.Sizes) []string {
	var bad []string
	cmp := func(name string, got, want uint32) {
		if got != want {
			bad = append(bad, fmt.Sprintf("%s: sim says %d, host says %d", name, got, want))
		}
	}
	cmp("sim_version", s.Version, SimVersion)
	cmp("sim_input_frame_size", s.InputFrame, InputFrameBytes)
	cmp("sim_event_size", s.Event, EventBytes)
	cmp("sim_spec_size", s.Spec, SpecBytes)
	cmp("sim_content_size", s.Content, ContentBytes)
	// 事件缓冲的容量是**算出来的**，所以这里验的是那条公式而不是一个数。
	if s.EventBuf != 8+s.Event*s.EventCap() {
		bad = append(bad, fmt.Sprintf(
			"sim_event_buf_size: %d != 8 + %d * %d", s.EventBuf, s.Event, s.EventCap()))
	}
	// 席位数的上界。`InputFrame.slot` 是席位＝队伍（`turn.rs:149`
	// `accepts_from`：`slot == team_of(self.worm)`），所以房间的席位上限
	// 就是 `sim_max_teams`，不是 `sim_max_worms`。
	if s.MaxTeams == 0 {
		bad = append(bad, "sim_max_teams is 0 — no room can have a seat")
	}
	if s.MaxWeapons == 0 {
		bad = append(bad, "sim_max_weapons is 0 — no intent can select a weapon")
	}
	// 快照要装得下，而出站队列的那条非阻塞 push 假设了快照是有界的。
	if s.State == 0 || s.State > 1<<20-16 {
		bad = append(bad, fmt.Sprintf(
			"sim_state_size is %d, which does not fit a %d-byte frame", s.State, 1<<20))
	}
	return bad
}

// CheckKinds 把宿主那张手抄的 kind 表逐个和 sim 对一遍。
//
// 两个方向都要：宿主有的 sim 必须认（名字相同），sim 有的宿主必须有
// （`evMax` 之后一个 kind 必须是未知的）。只对第一个方向的那天，sim 多
// 加了一个事件类型而宿主没跟上，症状是一条事件被 default 分支吃掉 ——
// 而这个房间靠事件认回合边界和收场。
func CheckKinds(in *simhost.Instance) []string {
	var bad []string
	for k := uint8(1); k <= evMax; k++ {
		want, ok := kindNames[k]
		if !ok {
			bad = append(bad, fmt.Sprintf("kind %d has no host name", k))
			continue
		}
		if got := in.EventKindName(k); got != want {
			bad = append(bad, fmt.Sprintf("kind %d: sim calls it %q, host calls it %q",
				k, got, want))
		}
	}
	if len(kindNames) != evMax {
		bad = append(bad, fmt.Sprintf("kindNames has %d entries, kinds 1..%d is %d",
			len(kindNames), evMax, evMax))
	}
	// 反向：sim 不该认识 evMax + 1。
	if next := in.EventKindName(evMax + 1); next != fmt.Sprintf("kind[%d]", evMax+1) {
		bad = append(bad, fmt.Sprintf(
			"sim knows kind %d (%q) but the host stops at %d", evMax+1, next, evMax))
	}
	return bad
}
