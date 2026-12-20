package wire

import "fmt"

// RejectReason 是一条消息被拒绝的原因。
//
// ## 为什么这张表存在，而不是"记个日志然后忽略"
//
// §5.6：版本倾斜不是要容忍，是要禁止。更一般地 —— 一个被**安静**忽略的
// 坏消息是这整条协议上最贵的 bug 类型：发的人以为生效了，收的人以为
// 没收到，而两边的日志都是正常的。所以每一种拒绝都有一个编号、一个名字，
// 并且会被**回给对端**。
//
// **数值永不复用、永不重排。** 客户端那边会有一份手抄的表（和
// `sim::EventKind` 完全同一条规矩），而抄错的症状是把"版本不对，去更新"
// 印成"你不是这个席位"—— 让人往完全错误的方向查一天。
type RejectReason uint8

const (
	// RejectNone = 0 不是一种拒绝，是"收下了"。
	//
	// 刻意让零值表示通过：校验函数返回这个类型，而一个忘了赋值的返回路径
	// 应该是"放行"而不是"拒绝成某个随机原因"—— 后者会在一条正常路径上
	// 亮起一条指向协议的假诊断。
	RejectNone RejectReason = 0

	// RejectVersionSkew 是 `sim_version` 不一致 —— **协议**变了。
	RejectVersionSkew RejectReason = 1
	// RejectBehaviorSkew 是行为哈希（`sim_golden_hash`）不一致 —— **物理**变了。
	//
	// 和上一条分开，因为两件事互不蕴含（`golden.rs:161`）：协议号没动而
	// 物理改了的那个客户端会在第 30 秒分叉，而它的握手看起来完全正常。
	RejectBehaviorSkew RejectReason = 2
	// RejectBadChannel 是控制平面（protobuf）—— 这一刀不实现，响亮地不支持。
	RejectBadChannel RejectReason = 3
	// RejectBadFlags 是信封的 `flags` 非零。还没有任何 flag 被定义，
	// 所以非零的唯一含义是"对端的协议版本比这里新"，而那要在握手时谈，
	// 不是在一个位上偷偷谈。
	RejectBadFlags RejectReason = 4
	// RejectBadLength 是载荷长度和这个消息类型的固定长度不符。
	RejectBadLength RejectReason = 5
	// RejectBadType 是这个类型码宿主不认识，或者方向反了
	// （比如客户端发来一个 `Welcome`）。
	RejectBadType RejectReason = 6
	// RejectBadStamp 是 `Intent.tick` 不可预约：它要么已经被确认过
	// （改一个定下来的 tick = 改历史），要么预约得太远。
	RejectBadStamp RejectReason = 7
	// RejectNotYourSeat 是 `Intent.slot` 非零 —— 席位归属只由服务端盖（§5.2）。
	RejectNotYourSeat RejectReason = 8
	// RejectBadIntent 是意图的字段越界（kind 不在 1..=5、武器槽越界）。
	// §5.4：Pod 给你内存安全，不给你业务正确性。
	RejectBadIntent RejectReason = 9
	// RejectPadNotZero 是某个 `_pad` 字段非零。
	//
	// 不校验的话 padding 就成了一条**安静的将来不兼容通道**：有人往里塞
	// 一个字段、老服务端照样接受、两边对那一位的理解不同，而没有任何
	// 一次失败指向这件事。
	RejectPadNotZero RejectReason = 10
	// RejectSeatTaken 是这个席位已经有人，而且来的不是同一个账号的重连（重连会顶掉
	// 旧连接，见 `RoomHost.reclaims`）。
	RejectSeatTaken RejectReason = 11
	// RejectNoSuchRoom 是 `Hello.room` 不是这个进程开着的房间。
	RejectNoSuchRoom RejectReason = 12
	// RejectNotReady 是房间已经开局之后又收到 `Ready`，或者还没开局就收到
	// 别的东西。
	RejectNotReady RejectReason = 13
	// RejectFlooded 是这个席位的入站队列满了，而满的那条消息是**不可丢的**
	// （§6.7：`Aim` 可丢，`Fire` 绝不可丢）。它的意思是对端真挂了。
	RejectFlooded RejectReason = 14

	// 下面四个是票据（M5 第一刀，`ticket.go`）。全部是握手级的。

	// RejectNoTicket 是这个房间要票，而这条连接没有先发 `Auth` 就发了
	// `Hello`。一个还没升级的客户端撞到的就是这一条 —— 它是一句准确的
	// 诊断，不是"长度不对"（见 `MsgAuth` 的注释）。
	RejectNoTicket RejectReason = 15
	// RejectBadTicket 是"这不是我信任的那把钥匙签的"：签名不对、长度不对、
	// magic 不对、保留位非零、或者这个房间根本不收票。
	RejectBadTicket RejectReason = 16
	// RejectTicketExpired 是签名对，但过了 `expires_at`。
	//
	// 和上一条分开（理由在 `VerifyTicket`）：过期是最常见、最良性的失败，
	// 伪造是攻击。混成一个的话，日志分不清"该让玩家重新登录"和"有人在试探"。
	RejectTicketExpired RejectReason = 17
	// RejectTicketScope 是票是真的、也没过期，但它不许你做你要做的事：
	// 房间号不对、席位号不对，或者开局之后空手接手而票上没有 `CapTakeover`。
	RejectTicketScope RejectReason = 18

	rejectMax = RejectTicketScope
)

// rejectNames 是那张表。每一个原因都必须在这里 —— 由
// `TestRejectNameCoversEveryReason` 守着。
//
// 这条测试不是形式主义：这一族的全部用途就是在出事那天说出出了什么事，
// 而一个新加的原因如果没有名字，它会被印成 `reject[15]`，恰好在最需要
// 可读性的那一刻。
var rejectNames = map[RejectReason]string{
	RejectNone:         "None",
	RejectVersionSkew:  "VersionSkew",
	RejectBehaviorSkew: "BehaviorSkew",
	RejectBadChannel:   "BadChannel",
	RejectBadFlags:     "BadFlags",
	RejectBadLength:    "BadLength",
	RejectBadType:      "BadType",
	RejectBadStamp:     "BadStamp",
	RejectNotYourSeat:  "NotYourSeat",
	RejectBadIntent:    "BadIntent",
	RejectPadNotZero:   "PadNotZero",
	RejectSeatTaken:    "SeatTaken",
	RejectNoSuchRoom:   "NoSuchRoom",
	RejectNotReady:     "NotReady",
	RejectFlooded:      "Flooded",

	RejectNoTicket:      "NoTicket",
	RejectBadTicket:     "BadTicket",
	RejectTicketExpired: "TicketExpired",
	RejectTicketScope:   "TicketScope",
}

func (r RejectReason) String() string {
	if s, ok := rejectNames[r]; ok {
		return s
	}
	return fmt.Sprintf("reject[%d]", uint8(r))
}

// Fatal 说这次拒绝之后那条连接还能不能用。
//
// 分两类是因为两类的**正确处理方式不同**：
//
//   - 握手级（版本、席位、房间号）：这条连接从一开始就不该存在，
//     回一条 `Reject` 然后关掉。留着它只会让同一个错误每 16 毫秒重演一次。
//   - 消息级（坏意图、坏戳、队列满）：连接是好的，这一条消息不是。
//     回一条 `Reject`，继续跑 —— 这一局必须照样打完，而这正是
//     `-spoof-seat` 那道闸要验的事：一次越权被拒绝，而**局没有被毁**。
func (r RejectReason) Fatal() bool {
	switch r {
	case RejectVersionSkew, RejectBehaviorSkew, RejectSeatTaken,
		RejectNoSuchRoom, RejectBadChannel, RejectBadFlags, RejectFlooded,
		RejectNoTicket, RejectBadTicket, RejectTicketExpired, RejectTicketScope:
		return true
	}
	return false
}

// RejectPayload 是 `MsgReject` 的 4 个字节：`{reason u8, _pad[3]}`。
func RejectPayload(r RejectReason) []byte {
	return []byte{uint8(r), 0, 0, 0}
}

// ParseReject 解一条 `MsgReject`。
func ParseReject(payload []byte) (RejectReason, error) {
	if len(payload) != 4 {
		return RejectNone, fmt.Errorf("wire: Reject payload is %d bytes, want 4", len(payload))
	}
	if payload[1]|payload[2]|payload[3] != 0 {
		return RejectNone, fmt.Errorf("wire: Reject payload has non-zero padding")
	}
	return RejectReason(payload[0]), nil
}
