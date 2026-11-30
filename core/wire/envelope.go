// Package wire 是线格式：信封、拒绝原因、以及一条连接。
//
// ## 这个 package 里没有一行游戏逻辑
//
// 它不知道虫子、不知道地形、不知道 `InputFrame` 里哪个字段是角度。它知道的
// 只有「一帧字节怎么在一条流上划界」和「一次拒绝叫什么名字」。
// 依赖方向由 CI 守（`go list -deps ./core/...` 里不许出现 `worms/`），
// 不靠记性（§18.6）。
//
// ## 为什么要自己做分帧
//
// §5.4 画的信封是 `[u8 channel][u8 type][u16 flags][payload]` —— 4 个字节，
// 没有长度。那个草图假设了 WebSocket：**WS 自带消息边界**，一次 `ReadMessage`
// 就是一条完整消息。TCP 不带。所以这里在前面多一个 `u32 len`。
//
// 这 4 个字节不是"以防万一"：没有它，一个把两条消息粘在一起的 TCP 读就会
// 被解成一条超长的消息，而症状是载荷长度校验失败 —— 一条指向协议的诊断，
// 真正的原因在传输层。
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// EnvelopeBytes 是信封里**不含长度前缀**的那几个字节（§5.4 的原始信封）。
const EnvelopeBytes = 4 // channel u8 + type u8 + flags u16

// LenBytes 是长度前缀。见 package 注释：WebSocket 不需要它，TCP 需要。
const LenBytes = 4

// MaxFrameBytes 是一帧的上限，含信封、不含长度前缀。
//
// 这个数必须容得下最大的那条消息 —— `Snapshot`，它是 8 + `sim_state_size()`
// = 531,256 字节（§5.4 刻意不压缩：一局只发几次，不在热路径）。
// 1 MiB 留了接近一倍的余量，而上限的用途是**让一个坏的长度字段立刻被拒**，
// 不是精确卡住：没有上限的话，一个被改成 0xFFFFFFFF 的长度前缀会让宿主
// 替对端分配 4 GiB。
const MaxFrameBytes = 1 << 20

// Channel 是 §5.1 的两个平面。
//
// 控制平面（房间生命周期、结算、匹配）用 protobuf，数据平面（每 tick 的
// 意图和确认）用 Pod 内存布局。两个平面**共用一条连接、不共用一种编码**，
// 因为"每 tick 都过一遍 codec"这件事本身就是一个 desync 入口（§5.4）。
type Channel uint8

const (
	// ChanData 是数据平面：载荷就是 Pod 结构体的字节。
	ChanData Channel = 0
	// ChanControl 是控制平面（protobuf）。**这一刀不实现** ——
	// 收到就 `Reject(BadChannel)`，响亮地不支持。
	//
	// 写成"忽略未知 channel"也能跑，而那样一个以为自己在用控制平面的
	// 客户端会**安静**地什么都收不到。
	ChanControl Channel = 1
)

func (c Channel) String() string {
	switch c {
	case ChanData:
		return "data"
	case ChanControl:
		return "control"
	}
	return fmt.Sprintf("channel[%d]", uint8(c))
}

// MsgType 是数据平面的消息类型。
//
// **数值永不复用、永不重排** —— 和 `sim::EventKind` / `sim::ReplayErrorKind`
// 同一条规矩，理由也一样：每个宿主（Go 服务端、Go 客户端、将来的 C# 壳）
// 都会有一份手抄的表，而抄错的症状是标签错了，不是报错。
type MsgType uint8

const (
	MsgHello      MsgType = 0x01 // C→S 握手
	MsgWelcome    MsgType = 0x02 // S→C 开局契约
	MsgIntent     MsgType = 0x03 // C→S 一条意图
	MsgConfirm    MsgType = 0x04 // S→C 确认窗口 + 这一窗口定下的权威帧
	MsgTurnHash   MsgType = 0x05 // S→C 某个 tick 的总哈希 + 分段哈希
	MsgHashReport MsgType = 0x06 // C→S 同上，反方向
	MsgSnapshot   MsgType = 0x07 // S→C State 的原始字节
	MsgBye        MsgType = 0x08 // S→C 这一局结束了
	MsgReject     MsgType = 0x09 // S→C 这条消息被拒绝了，原因是
	MsgReady      MsgType = 0x0A // C→S 我装完了，可以开局
	// MsgAuth 是 C→S 的一张票（`ticket.go`），在 `Hello` **之前**发一次。
	//
	// 为什么是一条新消息，而不是往 `Hello` 里加一个字段：`Hello` 的长度
	// 检查是精确的，它一涨，一个还没升级的客户端拿到的是 `BadLength` ——
	// 一句指向协议格式的诊断，而真正的原因是"这个房间要票"。单独一条
	// 消息的话，没升级的客户端只是没发它，换来的是 `NoTicket`，那句话是对的。
	MsgAuth MsgType = 0x0B
	msgMax  MsgType = MsgAuth
)

// msgNames 是那张手抄的表。**每一个 MsgType 都必须在这里**，由
// `TestMsgNameCoversEveryType` 守着：加一种消息而忘了给它名字是一次失败，
// 不是一次沉默。
var msgNames = map[MsgType]string{
	MsgHello:      "Hello",
	MsgWelcome:    "Welcome",
	MsgIntent:     "Intent",
	MsgConfirm:    "Confirm",
	MsgTurnHash:   "TurnHash",
	MsgHashReport: "HashReport",
	MsgSnapshot:   "Snapshot",
	MsgBye:        "Bye",
	MsgReject:     "Reject",
	MsgReady:      "Ready",
	MsgAuth:       "Auth",
}

func (t MsgType) String() string {
	if s, ok := msgNames[t]; ok {
		return s
	}
	// 一个坏字节是一个诊断，不是一次崩溃（`EventKind::from_u8` 的对应物）。
	return fmt.Sprintf("type[%#02x]", uint8(t))
}

// Valid 说这个类型码是不是宿主认识的那几个之一。
func (t MsgType) Valid() bool {
	_, ok := msgNames[t]
	return ok
}

// Frame 是一条划好界的消息。
//
// `Payload` **指向读缓冲**（见 Conn.Recv 的注释）：收到之后要留着用的东西
// 必须自己拷。这是刻意的 —— 每 tick 一次 20 字节的分配乘以房间数，
// 正是 §3.1b 要排除的那种开销。
type Frame struct {
	Channel Channel
	Type    MsgType
	Flags   uint16
	Payload []byte
}

// ErrFrameTooLong 是长度前缀越界。**不尝试跳过那么多字节再继续** ——
// 一条流上的长度字段坏了，之后每一个边界都是猜的。
var ErrFrameTooLong = errors.New("wire: frame length is out of range")

// Encode 把一帧追加到 dst 上（含长度前缀），返回新的切片。
func Encode(dst []byte, f Frame) []byte {
	n := EnvelopeBytes + len(f.Payload)
	var hdr [LenBytes + EnvelopeBytes]byte
	binary.LittleEndian.PutUint32(hdr[0:], uint32(n))
	hdr[4] = uint8(f.Channel)
	hdr[5] = uint8(f.Type)
	binary.LittleEndian.PutUint16(hdr[6:], f.Flags)
	dst = append(dst, hdr[:]...)
	return append(dst, f.Payload...)
}

// Decode 解一帧**不含长度前缀**的字节。给 go test 和将来的 WebSocket 用 ——
// WS 那边长度由传输层给，这个函数就是两种传输共用的那一半。
func Decode(b []byte) (Frame, error) {
	if len(b) < EnvelopeBytes {
		return Frame{}, fmt.Errorf("wire: %d bytes is shorter than the %d-byte envelope",
			len(b), EnvelopeBytes)
	}
	return Frame{
		Channel: Channel(b[0]),
		Type:    MsgType(b[1]),
		Flags:   binary.LittleEndian.Uint16(b[2:]),
		Payload: b[EnvelopeBytes:],
	}, nil
}

// readFrame 从 r 上读一帧，解到 buf 里。buf 会被按需扩容并返回。
func readFrame(r io.Reader, buf []byte) (Frame, []byte, error) {
	var lenBuf [LenBytes]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return Frame{}, buf, err
	}
	n := int(binary.LittleEndian.Uint32(lenBuf[:]))
	if n < EnvelopeBytes || n > MaxFrameBytes {
		return Frame{}, buf, fmt.Errorf("%w: %d not in [%d, %d]",
			ErrFrameTooLong, n, EnvelopeBytes, MaxFrameBytes)
	}
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	if _, err := io.ReadFull(r, buf); err != nil {
		return Frame{}, buf, err
	}
	f, err := Decode(buf)
	return f, buf, err
}
