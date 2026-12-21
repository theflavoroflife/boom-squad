package core

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// Battle 是 §6.5 那个 battle 服务的核心：**一个进程、一个入口、多个房间**。
//
// 一个 `RoomHost` 是一局；这里管的是"进来一条连接，它该归哪一局"。分流的依据
// 只有客户端 `Hello` 里报的房间号 —— 这也是为什么它要向游戏那边要一个
// `helloRoom`：`core` 不知道 `Hello` 长什么样，它只会问"这 32 个字节是给哪个
// 房间的"。
//
// 这一层刻意不知道的事：谁开的房（撮合器）、开了之后谁去补席位（botworker）、
// 票是谁签的（gate）。它只做三件：开（`Start`）、分流（`Join`）、收（`Abort`）。
type Battle struct {
	ticketKey ed25519.PublicKey
	helloRoom func(payload []byte) (room uint64, ok bool)
	open      RoomOpener
	logf      func(string, ...any)
	// Clock 给一个房间造时钟。参数是这个游戏的原生频率（sim 报的那个）；默认就按
	// 它走。要不限速（闸用）或者别的频率，在第一个 `Start` 之前换掉它。
	Clock func(nativeHz int) TickDriver

	mu    sync.Mutex
	rooms map[uint64]*battleRoom
}

func (b *Battle) clock(hz int) TickDriver {
	if b.Clock != nil {
		return b.Clock(hz)
	}
	return NewLockstepDriver(hz)
}

// RoomOpener 为一个房间造"游戏的那一半"：`RoomLogic` 和它的录像。
//
// 由宿主（`worms` 那边）提供，因为 `core` 不知道怎么起一个 sim 实例、录像
// 该写到哪。它在 `Start` 的调用方那个 goroutine 里跑，所以可以慢（起一个
// wazero 实例是几十毫秒的事）—— 慢的代价由 `Start` 的调用方承担，而 `Join`
// 的路径不经过它。
//
// `arg` 是 `StartRequest.Arg` 原样过来：`core` 不知道一个宿主开房还要带什么
// （录像叫什么、种子是几），所以它一个字段都不替宿主定义。
type RoomOpener func(spec RoomSpec, arg any) (logic RoomLogic, rec Recorder, err error)

// ErrRoomExists 是"这个房间号已经开着了"。
var ErrRoomExists = errors.New("core: that room is already open")

// StartRequest 是开一个房间要说的全部话。
type StartRequest struct {
	// Spec 是这一局的规格。`TicketKey` 由 `Battle` 自己填（它那把钥匙对每个
	// 房间都是同一把），调用方给的会被换掉。
	Spec RoomSpec
	// Arg 是宿主自己的开房参数，原样交给 `RoomOpener`（见那里）。
	Arg any
	// OnAbandoned 见 `RoomHost.OnAbandoned`：在房间那个 goroutine 里调，不许阻塞。
	OnAbandoned func(seat int, started bool)
	// OnDone 在这一局收场**之后**调一次：房间已经从 `Rooms()` 里撤掉了，所以
	// 在这里用同一个房间号再 `Start` 是可以的。`err != nil` 表示这一局没有正常
	// 打完（被 `Abort`、被闸收掉、录像落盘失败……）。
	OnDone func(out BattleOutcome, err error)
}

// battleRoom 是一个开着的房间，外加收它的那根线。
type battleRoom struct {
	host *RoomHost
	// cancel 结束这一局：`RoomHost.Run` 拿的 ctx 是它的子 ctx。
	cancel context.CancelFunc
	// aborted 说已经有人叫停过它了：再 `Abort` 一次不再算"叫停了一个房间"。
	aborted bool
}

// NewBattle 建一个 battle。`ticketKey` 是 gate 的公钥（nil = 房间不认身份）；
// `helloRoom` 从一条 `Hello` 的载荷里读房间号；`open` 见 `RoomOpener`。
func NewBattle(ticketKey ed25519.PublicKey, helloRoom func(payload []byte) (uint64, bool),
	open RoomOpener, logf func(string, ...any)) *Battle {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Battle{
		ticketKey: ticketKey, helloRoom: helloRoom, open: open, logf: logf,
		rooms: map[uint64]*battleRoom{},
	}
}

// Start 开一个房间：起它的 sim 实例，然后在自己的 goroutine 里跑 `RoomHost.Run`。
// 返回的时候房间已经在 `Rooms()` 里、可以 `Join` 了。
//
// 同一个房间号开着的时候回 `ErrRoomExists`。这一局怎么收场（打完、`Abort`、
// 闸）都走同一条路：`Run` 返回 → 房间从列表里撤掉 → `OnDone`。
func (b *Battle) Start(ctx context.Context, req StartRequest) error {
	id := req.Spec.RoomID
	if b.listed(id) {
		return fmt.Errorf("core: room %d: %w", id, ErrRoomExists)
	}
	req.Spec.TicketKey = b.ticketKey
	logic, rec, err := b.open(req.Spec, req.Arg)
	if err != nil {
		return fmt.Errorf("core: opening room %d: %w", id, err)
	}
	// 时钟按这个游戏的频率走：battle 上跑的都是真人对局，不限速的那条路是闸用的。
	host, err := NewRoomHost(req.Spec, logic, b.clock(logic.Caps().TickHz), rec, b.logf)
	if err != nil {
		_ = logic.Close()
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &battleRoom{host: host, cancel: cancel}

	b.mu.Lock()
	if _, open := b.rooms[id]; open {
		// 起实例的那几十毫秒里另一个 Start 占了这个号。
		b.mu.Unlock()
		cancel()
		_ = logic.Close()
		return fmt.Errorf("core: room %d: %w", id, ErrRoomExists)
	}
	b.rooms[id] = r
	b.mu.Unlock()

	host.OnAbandoned(req.OnAbandoned)
	b.logf("battle   room %d started, %d seats, ticks=%d, tickets=%v", id, req.Spec.Seats, req.Spec.Ticks, b.ticketKey != nil)
	go func() {
		out, err := host.Run(ctx)
		// 先撤、再通知：`OnDone` 的契约是"跑的时候这个房间已经不在了"。
		b.mu.Lock()
		delete(b.rooms, id)
		b.mu.Unlock()
		if err != nil {
			b.logf("battle   room %d ended at tick %d: %v", id, out.Tick, err)
		} else {
			b.logf("battle   room %d ended, winner=%d hash=%#016x", id, out.Winner, out.Hash)
		}
		if req.OnDone != nil {
			req.OnDone(out, err)
		}
	}()
	return nil
}

// Abort 叫停一个房间：它的 `Run` 以 ctx 取消收场，`OnDone` 拿到一个错误。
// 返回 false = 这个号现在没有开着的房间，或者已经有人叫停过它了。
func (b *Battle) Abort(room uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.rooms[room]
	if r == nil || r.aborted {
		return false
	}
	r.aborted = true
	r.cancel()
	return true
}

// Rooms 是现在开着的房间号，从小到大。
func (b *Battle) Rooms() []uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]uint64, 0, len(b.rooms))
	for id := range b.rooms {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (b *Battle) listed(id uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.rooms[id]
	return ok
}

// Join 把一条新连接交给 battle，**从 accept goroutine 调**；它马上返回，分流在
// 自己的 goroutine 里做 —— 等一条连接说出它的 `Hello` 可能要等到读超时，那不
// 该挡住下一个 accept。
//
// 分流看的是第一条 `Hello`（前面可以有一条 `Auth`）。`Hello` 之前的每一帧都
// 原样交给房间：验票、验版本、验席位都是房间的事（`RoomHost.hello`），这里
// 一个字节都不替它判断 —— 判断两遍的那天，两遍的答案会不一样。
//
// 房间号不是这个进程开着的、或者这条连接在 `Hello` 之前说的就不是握手：回一条
// `Reject` 再关掉，理由和 `RoomHost` 在信封那一层给的一样（§5.6：不沉默）。
func (b *Battle) Join(c wire.Conn) {
	go b.route(c)
}

// helloPeekLimit 是"在 Hello 之前最多看几帧"。`Auth` 在前，所以 2 就够；多留
// 几帧是给以后可能加的握手项，不是给废话的。
const helloPeekLimit = 4

func (b *Battle) route(c wire.Conn) {
	c.SetDeadlines(readTimeout, writeTimeout)
	var peeked []wire.Frame
	var room uint64
	reason := wire.RejectBadType // 看完 helloPeekLimit 帧也没有一条 Hello
	for len(peeked) < helloPeekLimit {
		f, err := c.Recv()
		if err != nil {
			_ = c.Close() // 还没握手就断了：没有人需要知道理由
			return
		}
		if f.Channel != wire.ChanData {
			reason = wire.RejectBadChannel
			break
		}
		if f.Type == wire.MsgAuth {
			peeked = append(peeked, copyFrame(f))
			continue
		}
		if f.Type != wire.MsgHello {
			reason = wire.RejectBadType
			break
		}
		var ok bool
		if room, ok = b.helloRoom(f.Payload); !ok {
			reason = wire.RejectBadLength
			break
		}
		peeked = append(peeked, copyFrame(f))
		reason = wire.RejectNone
		break
	}

	b.mu.Lock()
	r, open := b.rooms[room]
	b.mu.Unlock()
	if reason == wire.RejectNone && !open {
		reason = wire.RejectNoSuchRoom
	}
	if reason != wire.RejectNone {
		// 理由里带上 Hello 说的房间号：排查"我明明开的是 7"的那天靠它。
		b.logf("battle   %s: Reject %s (Hello says room %d, open rooms %v)", c.Peer(), reason, room, b.Rooms())
		b.refuse(c, reason)
		return
	}
	r.host.Join(&peekedConn{Conn: c, frames: peeked})
}

// refuse 回一条 Reject，给出站一点时间写出去，然后关连接（同 `RoomHost.reject`）。
func (b *Battle) refuse(c wire.Conn, r wire.RejectReason) {
	_ = c.Send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReject, Payload: wire.RejectPayload(r)})
	time.Sleep(200 * time.Millisecond)
	_ = c.Close()
}

func copyFrame(f wire.Frame) wire.Frame {
	// 载荷指向这条连接的读缓冲，下一次 Recv 会覆盖它（见 wire.Conn.Recv）。
	f.Payload = append([]byte(nil), f.Payload...)
	return f
}

// peekedConn 是一条"前面几帧已经被看过了"的连接：房间那边 `Recv` 先拿到看过的
// 那几帧，之后的直接透传。看过的那几帧只由房间那个读 goroutine 取（`Recv`
// 只许一个 goroutine 调），而看的时候它还没开始 —— 两边不会同时读。
type peekedConn struct {
	wire.Conn
	frames []wire.Frame
}

func (p *peekedConn) Recv() (wire.Frame, error) {
	if len(p.frames) > 0 {
		f := p.frames[0]
		p.frames = p.frames[1:]
		return f, nil
	}
	return p.Conn.Recv()
}
