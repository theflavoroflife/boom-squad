// Package core 是**没有游戏逻辑**的那一半房间服务器：连接、时钟、队列、
// 录像的接缝。
//
// ## 这个 package 的全部存在理由，是一个负向约束
//
// §18 开头那句话：「先做框架、后做游戏是这个领域最经典的陷阱」。所以
// `core/` 不是一个为了将来复用而提前抽的框架 —— 它是一条**依赖方向**：
//
//	core/  ←  worms/  ←  hosts/
//	       绝不反向
//
// 由 CI 守（`go list -deps ./core/...` 里不许出现 `/worms/` 或 `/hosts/`），
// 不靠记性（§18.6）。这条方向的价值不是"将来能换一个游戏"，而是
// **「可维护 = 删起来便宜」**：哪天要扔掉这一套网络层，扔的边界是明确的；
// 哪天要扔掉爆爆小队，`core/` 里没有一行要改。
//
// 三个接缝（`RoomLogic` / `TickDriver` / `Recorder`）**各只有一个实现**。
// §18.6 的原话是「接口定义现在写，实现等第二个游戏再写」—— 所以这里
// 没有第二个实现，也没有三个占位的空壳；`FixedRateDriver` 那几个是
// `panic("not implemented")` 的一行，而不是一段似是而非的代码。
package core

import (
	"crypto/ed25519"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// RoomSpec 是开一个房间要的全部东西。
//
// 它**不含**任何游戏参数：重力、风、回合时限、虫子数都在 `worms` 那边的
// 开局契约里（§6.4 的 `SimSpec`），而 `core` 连那 24 个字节的布局都不知道。
type RoomSpec struct {
	// RoomID 是客户端在 `Hello` 里报的那个号。
	RoomID uint64
	// Seats 是这一局有几个席位。全部席位 `Ready` 之后才开局。
	Seats int
	// Ticks 是跑多少 tick 之后收场。0 = 一直跑到 `GameOver`。
	//
	// 不为 0 的那条路径是给 golden 那一局用的：它的判据是「跑满 1000 tick
	// 的哈希」，而 1000 tick 时第 8 个回合还在进行中（`golden.rs` 的时间线），
	// 所以"跑到结束"和"跑满 1000"是两件不同的事。
	Ticks uint32
	// Verbose 让房间把每个回合边界的哈希打出来。
	//
	// 用途是人工确认"这一局真的在打" —— §3.5 那条：一个从不换手、谁也
	// 不掉血的场景的哈希一样稳定。
	Verbose bool
	// AllowTakeover 放开一条策略：**开局之后**，一个空手进来的客户端可以
	// 接管一个**当前空着**的席位（`RoomLogic.Resume` 会给它一份快照 +
	// 之后的全部权威帧，所以它收敛得了）。默认 false。
	//
	// 它是掉线托管的能力，不是掉线托管本身：谁决定把席位交出去、谁去把
	// 一个 bot 拉起来，是撮合器的事（M5），这里只负责"接得进来"。
	//
	// **一句必须说在明处的实话**：没有 `TicketKey` 的房间里 `Hello` 没有
	// 身份，谁都能声称自己是任何一个空席位。那时打开这个开关是把一个已经
	// 存在的洞开大，不是加一道防线 —— `roomd` 会为这个组合打一行警告。
	// 配了 `TicketKey` 之后，接手还要票上有 `wire.CapTakeover`：房间开了
	// 这扇门，**并且**这张票被允许走这扇门。
	AllowTakeover bool
	// TicketKey 是 gate 的 Ed25519 **公钥**。nil = 这个房间不认身份
	// （M4 的行为：`Hello` 说坐哪就坐哪）。
	//
	// 非 nil 时每条连接都必须先发一条 `Auth`，票上的房间号和席位号必须
	// 和 `Hello` 对上（`wire.VerifyTicket`、`RoomHost.hello`）。
	//
	// 一个字段而不是"开关 + 钥匙"两个：两个字段会多出一个"要票但没有
	// 钥匙"的状态，而那个状态唯一可能的行为不是拒绝所有人就是放行所有人
	// —— 后者正是这把钥匙要堵的洞。
	TicketKey ed25519.PublicKey
	// AbandonAfter 是"一个开局之后断开的席位多久没回来，就算被放弃"。
	// 0 = 不判定（M4 / M4.5 的行为）。
	//
	// 判定在这里（房间）而不在撮合器里，因为箭头只朝一个方向
	// （OVERVIEW §2：`match → battle`，battle 从不回头查询 match）：
	// 只有房间知道一个席位断了多久。被放弃之后谁来坐，是
	// `RoomHost.OnAbandoned` 那个回调的事（§6.5 的 botworker）。
	//
	// 开局**之前**的断开不算：那时没有快照可给（`Resume` 走不通）。但开局之前
	// "排到了席位却一直没来"算：`waitReady` 等满一个 `AbandonAfter` 就把还没
	// 准备好的席位交出去（同一个回调，`started = false`：接手的 bot 要说 `Ready`，
	// 不是等快照）—— 不然坐下的人要陪他等到 `ReadyTimeout`，然后这一局作废。
	// 交不出去的房间（没有 bot 票）照旧等 `ReadyTimeout`。
	AbandonAfter time.Duration
}

// DropPolicy 说队列满的时候这一帧能不能丢（§6.7）。
//
// **它必须是一个纯函数**：只看这一帧的字节，不看房间状态。理由是它在
// **读 goroutine** 里被调用 —— 队列满正是因为房间那个 goroutine 没在
// 排空，所以这个判断不可能在房间里做。
//
// 为了让这条要求是结构性的而不是一句叮嘱，它作为一个函数值放在
// `RoomCaps` 里：开局时交出来一次，之后房间的实现对象根本不出现在
// 这条路径上（见 `RoomCaps.Drop`）。
type DropPolicy func(f wire.Frame) bool

// RoomCaps 是一个 `RoomLogic` 对宿主承诺的容量。
//
// 为什么宿主不自己写死这几个数：它们来自 sim 的尺寸查询（`sim_max_teams`、
// `sim_state_size`），而宿主那边写死 2 和 531248 的那天，sim 改了而宿主
// 没改的症状是"快照短了一截"，不是一次报错（`wazero-ffi` 的 `caps`
// 那一行是同一条理由）。
type RoomCaps struct {
	// MaxSeats 是 sim 支持的席位上限（`sim_max_teams`）。
	MaxSeats int
	// TickHz 是这个游戏的模拟频率。
	TickHz int
	// SnapshotBytes 是一次快照有多大（`sim_state_size`）。
	SnapshotBytes int
	// MaxIntentBytes 是一条意图的载荷长度（`sim_input_frame_size`）。
	MaxIntentBytes int
	// Drop 是 §6.7 的丢弃策略，见 `DropPolicy`。
	Drop DropPolicy
}

// Outbound 是房间要发出去的一帧。
//
// `Seat < 0` = 广播。刻意用一个负数而不是另一个字段：广播和单发在这条
// 路径上的处理完全一致，多一个 bool 只会多一条"两个字段互相矛盾"的状态。
type Outbound struct {
	Seat  int
	Frame wire.Frame
}

// Broadcast 是给全部席位的一帧。
func Broadcast(f wire.Frame) Outbound { return Outbound{Seat: -1, Frame: f} }

// ToSeat 是给一个席位的一帧。
func ToSeat(seat int, f wire.Frame) Outbound { return Outbound{Seat: seat, Frame: f} }

// BattleOutcome 是一局的结果。
//
// `Winner` **直接来自 sim 的 `GameOver` 事件的 `param`**（-1 = 平局），
// 不是宿主扫 `RenderView` 自己数出来的 —— §4.1：派生数据只该有一份实现。
// 宿主自己数的那天，"谁赢了"会有两个答案，而它们不一致的时候没有任何
// 一次失败指向这件事。
type BattleOutcome struct {
	Tick   uint32
	Winner int32
	Hash   uint64
	// Timeout 说这一局是被宿主的闸收掉的（全员掉线 / 绝对时长），
	// 不是正常打完的。
	Timeout bool
}

// RoomLogic 是「一局游戏」对宿主的全部暴露面。
//
// `core` 透过这个接口看游戏，而它能看到的东西刻意很少：它不知道
// `InputFrame` 里哪个字段是角度，不知道回合是什么，也不知道哈希怎么算。
// 每一个"宿主要不要做点什么"的问题都被转成一次对 sim 的提问（§4.1）。
type RoomLogic interface {
	// Caps 来自 sim 的尺寸和容量查询。
	Caps() RoomCaps

	// Handshake 校验一条 `Hello` 的载荷。
	//
	// 版本和行为哈希的比对在这里，不在 `core` 里：`core` 不知道
	// `sim_version` 是什么。返回的 `reason != RejectNone` 就是一次
	// 握手失败，`core` 回一条 `Reject` 然后关连接（§5.6）。
	//
	// `haveTick > 0` 表示这是一次重连（客户端手里已经有半局）。
	Handshake(payload []byte) (seat int, haveTick uint32, reason wire.RejectReason)

	// Welcome 是给某个席位的开局载荷（席位号、起始 tick、地图种子、开局契约）。
	Welcome(seat int) []byte

	// Open 建局。在全部席位都 `Ready` 之后、第一次 `Step` 之前调一次。
	Open(spec RoomSpec) error

	// Accept 校验并收下一条意图。返回 `RejectNone` = 收下了。
	//
	// 注意"收下"不等于"会生效"：轮不到的席位发来的意图照样进权威日志，
	// 因为 sim 自己会丢掉它（`Turn::accepts_from`），而录像和实际跑的
	// 必须是同一串输入 —— 宿主在这里先替 sim 筛一遍的那天，`.wrpl` 里
	// 少了几帧，而放出来的哈希照样对。
	Accept(seat int, payload []byte) wire.RejectReason

	// Droppable 见 `RoomCaps.Drop` —— 丢弃策略不在这个接口上，因为它
	// 要在读 goroutine 里调。

	// Step 推进一 tick，返回这一 tick 要发出去的东西。
	Step() ([]Outbound, error)

	// Recorded 是上一次 `Step` 里**新定下来的**权威帧字节，交给 `Recorder`。
	//
	// 为什么是一个单独的方法，而不是让房间自己拿着 `Recorder`：录像的
	// 生命周期（开、关、落盘失败怎么办）属于宿主，而"哪几帧定下来了"
	// 属于游戏。两边各说自己知道的那一半。
	//
	// 返回的字节和同一次 `Step` 广播出去的 `Confirm` 里是**同一批** ——
	// 房间给录像的和给客户端的不是同一批的那天，一份放不出来的录像
	// 会被当成物理回归去查。
	Recorded() []byte

	// Tick 是下一个要 step 的 tick（= 已经 step 过的 tick 数）。
	Tick() uint32

	// Outcome 这局结束了吗。
	Outcome() (BattleOutcome, bool)

	// Resume 是一次重连要发的东西：快照 + 快照之后的全部权威帧。
	Resume(seat int, haveTick uint32) ([]Outbound, error)

	// Report 收下一条客户端的哈希自报。返回 false = 不一致
	// （`core` 会把这一局记成有分叉，但**不中断** —— 一次分叉的全部
	// 诊断价值在于它之后还发生了什么）。
	Report(seat int, payload []byte) bool

	// Diverged 是到目前为止有几次哈希不一致。
	Diverged() int

	// Close 放掉这一局的资源（wazero 实例）。
	Close() error
}

// Recorder 是录像的接缝（§10 / §18.4）。
//
// 唯一的实现是 `worms.InputOnlyRecorder`（只记输入 → `.wrpl`）。
// §18.6 列的 `SnapshotDeltaRecorder` 不在这里实现 —— 它要等第二个游戏。
type Recorder interface {
	Name() string
	// Begin 在开局之后、第一次 Step 之前。
	Begin(spec RoomSpec) error
	// Frames 收下一批已经定下来的权威帧（和广播给客户端的是同一批字节）。
	Frames(frames []byte) error
	// End 收场。`out` 里的哈希会进头部的 `expected_hash`。
	End(out BattleOutcome) error
}

// nopRecorder 是"不录"。
//
// 有这个东西而不是让 `rec == nil` 到处判：一个 nil 检查散落在五处的
// 那天，漏掉一处的症状是一次 panic，而 panic 在房间 goroutine 里会被
// `recover` 吃掉（§7.2 第二层），于是它看起来像"这一局莫名其妙地结束了"。
type nopRecorder struct{}

func (nopRecorder) Name() string            { return "none" }
func (nopRecorder) Begin(RoomSpec) error    { return nil }
func (nopRecorder) Frames([]byte) error     { return nil }
func (nopRecorder) End(BattleOutcome) error { return nil }
