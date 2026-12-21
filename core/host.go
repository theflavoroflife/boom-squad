package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// 这几个数是**策略**，不是调出来的常数 —— 每一个都写了它在防什么。
const (
	// InboundQueue 是一个席位的入站队列深度。
	//
	// 60 Hz 下 256 帧 ≈ 4 秒的意图。再深没有意义：一个连着 4 秒都没被
	// 排空的房间已经不是"抖了一下"，而是这台机器喂不动了（§7.3），
	// 而那件事该由 `TickDriver.Behind()` 报出来，不该被一个更大的
	// 缓冲吸收掉。
	InboundQueue = 256

	// OutboundQueue 是一个席位的出站队列深度。
	//
	// 出站**不许丢**（丢一条 `Confirm` = 那个客户端永久分叉），所以满了
	// 就断连。64 帧里最大的一条是快照（531 KB），而一局只发几次。
	OutboundQueue = 64

	// AllGoneGrace 是全员掉线之后房间还活多久（§17.8 的第一道闸）。
	AllGoneGrace = 90 * time.Second

	// MatchHardLimit 是一局的绝对上限（§17.8 的第二道闸）。
	//
	// §17.8 原文列了**三**道闸，这里只有两道。第三道「回合硬超时」
	// 已经由 sim 自己保证：回合计时器在 `State` 里（`SimSpec::turn_ticks`），
	// 而这个宿主的 step 循环是**无条件**的（§3.6 的修正：瞄准阶段也要
	// step）。于是"没有人操作所以回合永远不结束"这件事在这条路径上
	// 不可能发生 —— 少一道闸是一个结论，不是漏了一道。
	MatchHardLimit = 60 * time.Minute

	// ReadyTimeout 是等全部席位 `Ready` 的上限。
	ReadyTimeout = 120 * time.Second

	// LateReportGrace 是 `Bye` 发出去之后房间还肯收哈希自报的时间（见 `settleReports`）。
	//
	// 一个按帧推进的客户端要在 `Bye` 之后再来一帧才会 step 过最后一个回合边界、才发那一条
	// 自报：一帧是 16–33 ms，再加一次卡顿和一来一回。半秒盖得住几次卡顿；等的只是这一个
	// 房间自己的收场，而且没有席位还在少报的那一刻就提前结束。
	LateReportGrace = 500 * time.Millisecond

	// writeTimeout 是一次 Send 的上限。
	writeTimeout = 15 * time.Second
	// readTimeout 是一次 Recv 的上限。
	//
	// 比 AllGoneGrace 长：这一条管的是"连接卡住了"，那一条管的是
	// "连接都没了"。设得比它短会让一个安静但活着的观众把房间收掉。
	readTimeout = 120 * time.Second
)

// ── 一条连接 ────────────────────────────────────────────────────

type seatConn struct {
	c    wire.Conn
	seat int // -1 = 还没握手

	out  chan wire.Frame
	quit chan struct{}
	once sync.Once
	dead atomic.Bool

	// inflight 是"已经交给出站、但还没从 socket 上写完"的帧数。
	//
	// 为什么不能只看 `len(out)`：`writeLoop` 从 channel 取出一帧之后
	// 才调 `Send`，所以队列空不等于字节出去了。`Bye` 正好卡在那一瞬间
	// 的后果是客户端看到一次裸 EOF —— 一个和"服务端崩了"长得一模一样的
	// 收场，而那正是 §5.6 要避免的那种沉默。
	inflight atomic.Int64

	// 下面两个只由 Run 那个 goroutine 碰（层 1）。

	// ticket 是这条连接的 `Auth` 验过之后的那张票。nil = 没发过。
	ticket *wire.Ticket
	// refused 是"这条连接已经吃过一次握手级拒绝，200 ms 后会被关掉"。
	//
	// 它存在是因为 `Auth` 和 `Hello` 是**流水线**发的：客户端不等 `Auth`
	// 的回执就发 `Hello`。没有这一位的话，一张坏票换来两次拒绝 ——
	// `BadTicket`，然后紧跟着的那条 `Hello` 再换一次 `NoTicket` —— 而第二
	// 次是一句假话（它其实发了票）。对端已经被响亮地告知过一次，之后的
	// 帧丢掉是对的。
	refused bool
}

func (sc *seatConn) push(f wire.Frame) bool {
	if sc.dead.Load() {
		return false
	}
	sc.inflight.Add(1)
	select {
	case sc.out <- f:
		return true
	case <-sc.quit:
		sc.inflight.Add(-1)
		return false
	default:
		// 出站满了。见 OutboundQueue：这里**不丢**，让调用方断连。
		sc.inflight.Add(-1)
		return false
	}
}

func (sc *seatConn) kill() {
	sc.once.Do(func() {
		sc.dead.Store(true)
		close(sc.quit)
		_ = sc.c.Close()
	})
}

func (sc *seatConn) writeLoop() {
	for {
		select {
		case f := <-sc.out:
			err := sc.c.Send(f)
			sc.inflight.Add(-1)
			if err != nil {
				sc.kill()
				return
			}
		case <-sc.quit:
			return
		}
	}
}

// ── 入站事件 ────────────────────────────────────────────────────

type evKind byte

const (
	evJoin evKind = iota
	evFrame
	evGone
)

type inbound struct {
	src  *seatConn
	kind evKind
	f    wire.Frame
	err  error
}

// ── 房间 ────────────────────────────────────────────────────────

// RoomHost 是 §7.2 的五层防御里属于 `core` 的那几层。
//
//	层 1  一个 goroutine 独占房间状态 —— 没有锁，所以没有锁 bug。
//	      `RoomLogic` 的每一个方法都只在 Run 那个 goroutine 里被调。
//	层 2  顶层 defer recover() —— 一个房间崩了，其余房间继续。
//	层 3  每房间一个独立 wazero 实例 —— 在 worms/simhost 那边。
//	层 4  入口消息边界校验 —— 信封在这里，载荷在 RoomLogic 里。
//	层 5  自愈：快照 + 输入重放 —— `RoomLogic.Resume`。
//
// 第 3 层那一条顺带回答了"为什么不做实例池"：§17.8 的池化在约 1000 房间
// 的量级才有收益，而它的风险正好是 rejoin 那道闸在防的**跨局残留**
// （wasm global、静态数据区、池子里上一局的字节）。这一刀编译一次、
// 每房间 `InstantiateModule` 一次、退出时关掉。要池化先要有一道能证伪
// 它的闸，顺序不能反。
type RoomHost struct {
	spec   RoomSpec
	logic  RoomLogic
	driver TickDriver
	rec    Recorder
	caps   RoomCaps
	logf   func(format string, args ...any)

	in chan inbound

	// 下面这些只由 Run 那个 goroutine 碰（层 1）。
	seats   []*seatConn
	all     map[*seatConn]struct{}
	ready   []bool
	started bool
	// goneAt 是一个席位**开局之后**断开的时刻；零值 = 没断、已回来、或者
	// 已经交出去了。它是"这个席位在等人"的**唯一**记录：入座清掉它，
	// 交出去也清掉它（于是同一次断开不会每 tick 再交一次）。
	goneAt      []time.Time
	onAbandoned func(seat int, started bool)
	rejects     int
	dropped     int

	closed atomic.Bool
}

// NewRoomHost 建一个房间。`rec` 可以是 nil（= 不录）。
func NewRoomHost(spec RoomSpec, logic RoomLogic, driver TickDriver, rec Recorder,
	logf func(string, ...any)) (*RoomHost, error) {

	caps := logic.Caps()
	if spec.Seats <= 0 || spec.Seats > caps.MaxSeats {
		return nil, fmt.Errorf("core: %d seats is outside 1..%d (sim_max_teams)",
			spec.Seats, caps.MaxSeats)
	}
	if caps.Drop == nil {
		return nil, errors.New("core: RoomCaps.Drop is nil — §6.7 needs a drop policy")
	}
	if rec == nil {
		rec = nopRecorder{}
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &RoomHost{
		spec: spec, logic: logic, driver: driver, rec: rec, caps: caps, logf: logf,
		in:    make(chan inbound, InboundQueue),
		seats: make([]*seatConn, spec.Seats),
		all:   map[*seatConn]struct{}{},
		ready: make([]bool, spec.Seats),

		goneAt: make([]time.Time, spec.Seats),
	}, nil
}

// OnAbandoned 设置"一个席位被放弃了"的回调（见 `RoomSpec.AbandonAfter`）。
// **必须在 Run 之前调。** 回调在 Run 那个 goroutine 里被调用（§7.2 层 1），
// 所以它不许阻塞：拉起一个进程可以，等它坐下来不行 —— 房间的时钟不等人。
//
// `started` 说这一局有没有在打：true = 开局之后断开的席位（接手的人要一份快照），
// false = 排到了席位却一直没来（`waitReady` 交出来的；接手的人要像新玩家一样说 `Ready`）。
// 两种情况交出去的是同一个席位，所以是同一个回调；区别只由知道答案的这一边说出来。
func (h *RoomHost) OnAbandoned(f func(seat int, started bool)) { h.onAbandoned = f }

// Join 把一条新连接交给房间。**从 accept goroutine 调。**
//
// 这个函数不做握手 —— 握手要动房间状态（席位占用），而房间状态只属于
// Run 那个 goroutine（层 1）。它只起一个读 goroutine，然后让第一条
// `Hello` 自己走进 `in`。
func (h *RoomHost) Join(c wire.Conn) {
	if h.closed.Load() {
		_ = c.Close()
		return
	}
	c.SetDeadlines(readTimeout, writeTimeout)
	sc := &seatConn{c: c, seat: -1,
		out: make(chan wire.Frame, OutboundQueue), quit: make(chan struct{})}
	go sc.writeLoop()
	go h.readLoop(sc)
	h.post(inbound{src: sc, kind: evJoin})
}

func (h *RoomHost) post(ev inbound) {
	select {
	case h.in <- ev:
	case <-time.After(time.Second):
		// 房间那个 goroutine 一秒都没排空队列，而这是一条不可丢的事件
		// （join / gone）。断掉它 —— 一条宿主自己都投递不进去的连接
		// 留着只会让同一个问题每秒重演一次。
		ev.src.kill()
	}
}

// readLoop 是层 4 的一半：信封级校验。
//
// 载荷级校验（版本、戳、意图字段）在 `RoomLogic` 里 —— 那些要知道
// 游戏，而这里不知道。这里只拦三件和游戏无关的事：channel 不对、
// flags 非零、类型码方向反了。
func (h *RoomHost) readLoop(sc *seatConn) {
	drop := h.caps.Drop
	for {
		f, err := sc.c.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				h.post(inbound{src: sc, kind: evGone, err: err})
			} else {
				h.post(inbound{src: sc, kind: evGone})
			}
			return
		}
		// 载荷指向这条连接的读缓冲，下一次 Recv 会覆盖它 —— 要跨
		// goroutine 就必须拷。
		cp := wire.Frame{Channel: f.Channel, Type: f.Type, Flags: f.Flags,
			Payload: append([]byte(nil), f.Payload...)}

		select {
		case h.in <- inbound{src: sc, kind: evFrame, f: cp}:
		default:
			// §6.7：队列满了。可丢的丢（`Aim` 下一帧就覆盖了），
			// 不可丢的意味着对端真挂了 —— 断连，而不是悄悄吃掉一次开火。
			if drop(cp) {
				continue
			}
			h.post(inbound{src: sc, kind: evGone,
				err: fmt.Errorf("inbound queue is full and %s cannot be dropped", cp.Type)})
			return
		}
	}
}

// Run 跑一局，直到结束、ctx 取消，或者某一道闸收掉它。
//
// 顶层的 `recover`（层 2）把一次 panic 变成这一局的失败，而不是整个进程
// 的失败。它**不重试** —— 一个崩过一次的房间，它的 `State` 是不是还
// 自洽这件事没有任何人知道，而"接着跑"会让那个未知传染给录像和结算。
func (h *RoomHost) Run(ctx context.Context) (out BattleOutcome, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("core: room %d panicked: %v", h.spec.RoomID, r)
		}
		h.shutdown()
	}()

	ctx, cancel := context.WithTimeout(ctx, MatchHardLimit)
	defer cancel()

	if err := h.waitReady(ctx); err != nil {
		return BattleOutcome{Timeout: true}, err
	}
	if err := h.logic.Open(h.spec); err != nil {
		return BattleOutcome{}, err
	}
	if err := h.rec.Begin(h.spec); err != nil {
		return BattleOutcome{}, err
	}
	h.started = true
	h.logf("room     %d opened, %d seats, driver=%s, recorder=%s",
		h.spec.RoomID, h.spec.Seats, h.driver.Name(), h.rec.Name())

	out, err = h.loop(ctx)
	if err != nil {
		return out, err
	}
	if rerr := h.rec.End(out); rerr != nil {
		return out, rerr
	}
	h.broadcast(wire.Frame{Channel: wire.ChanData, Type: wire.MsgBye,
		Payload: byePayload(out)})
	// 让出站队列把 Bye 真的写出去再关连接。没有这一下，`shutdown` 的
	// `kill` 会在写之前把 socket 关掉，而客户端看到的是一次 EOF ——
	// 一个和"服务端崩了"长得一模一样的收场。
	h.flush(2 * time.Second)
	// 自报是唯一一种"晚到也还有意义"的入站消息：`Bye` 之后再收它们一小会儿。
	h.settleReports(LateReportGrace)
	return out, nil
}

// waitReady 等到每个席位都 `Ready`。
func (h *RoomHost) waitReady(ctx context.Context) error {
	deadline := time.After(ReadyTimeout)
	// 开局前也有"不来了"这一说：排到了席位却不连进来的人（排完队客户端就崩了），
	// 等一个 `AbandonAfter` 就把席位交出去 —— 和开局之后断开走同一个回调、同一张 bot 票，
	// 只是 `started = false`：接手的 bot 得说 `Ready`，不是等快照。不然另外已经坐下的人
	// 要陪他等满 ReadyTimeout，然后看着这一局作废。只交一次：没有 bot 票的房间交不出去，
	// 再等也是白等，照旧等到 ReadyTimeout。
	var noShow <-chan time.Time
	if h.spec.AbandonAfter > 0 {
		noShow = time.After(h.spec.AbandonAfter)
	}
	for {
		if h.allReady() {
			return nil
		}
		select {
		case ev := <-h.in:
			h.handle(ev)
		case <-noShow:
			noShow = nil
			for s := range h.seats {
				if h.seatReady(s) {
					continue
				}
				h.logf("room     %d: seat %d was not ready %v after the room opened, handing it over",
					h.spec.RoomID, s, h.spec.AbandonAfter)
				// 连上了却一直没说 `Ready` 的，把他那条还挂着的连接收掉：接手的 bot 坐的是同一个席位，
				// 不收掉的话它的 `Hello` 会撞上 `SeatTaken`，房间照样要陪到 ReadyTimeout。席位本身由那条
				// 连接自己的 `evGone` 清掉（下面几行就会处理到；bot 起进程再连回来比它慢得多）。
				if old := h.seats[s]; old != nil {
					h.logf("room     %d: seat %d was connected but never said Ready; its connection is dropped",
						h.spec.RoomID, s)
					old.kill()
				}
				if h.onAbandoned != nil {
					h.onAbandoned(s, false)
				}
			}
		case <-deadline:
			return fmt.Errorf("core: only %d of %d seats were ready within %v",
				h.readyCount(), h.spec.Seats, ReadyTimeout)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (h *RoomHost) loop(ctx context.Context) (BattleOutcome, error) {
	var goneSince time.Time
	for {
		// 1. 排空入站。非阻塞 —— 时钟不等任何人（§3.6）。
		for {
			select {
			case ev := <-h.in:
				h.handle(ev)
				continue
			default:
			}
			break
		}

		// 2. §17.8 的两道闸。
		if h.liveSeats() == 0 {
			if goneSince.IsZero() {
				goneSince = time.Now()
			} else if time.Since(goneSince) > AllGoneGrace {
				h.logf("room     %d: every seat has been gone for %v, closing",
					h.spec.RoomID, AllGoneGrace)
				return BattleOutcome{Tick: h.logic.Tick(), Winner: -1, Timeout: true}, nil
			}
		} else {
			goneSince = time.Time{}
		}

		// 2b. 被放弃的席位（`RoomSpec.AbandonAfter`）。
		h.checkAbandoned()

		// 3. 无条件 step 一次（§3.6 的修正：瞄准阶段也要 step ——
		//    回合倒计时在跑、走路是持续状态、虫子在下落）。
		outs, err := h.logic.Step()
		if err != nil {
			return BattleOutcome{Tick: h.logic.Tick()}, err
		}
		h.sendAll(outs)
		// 录像拿到的和客户端拿到的是同一批字节（见 `RoomLogic.Recorded`）。
		// 落盘失败是这一局的失败，不是一行日志：一份写了一半的录像比
		// 没有录像更坏 —— 它会被当成一份完整的录像去放。
		if b := h.logic.Recorded(); len(b) > 0 {
			if err := h.rec.Frames(b); err != nil {
				return BattleOutcome{Tick: h.logic.Tick()}, err
			}
		}

		if o, ok := h.logic.Outcome(); ok {
			return o, nil
		}
		if h.spec.Ticks > 0 && h.logic.Tick() >= h.spec.Ticks {
			o, _ := h.logic.Outcome()
			o.Tick = h.logic.Tick()
			return o, nil
		}

		// 4. 等时钟。
		if !h.driver.Next(ctx) {
			o, _ := h.logic.Outcome()
			o.Tick, o.Timeout = h.logic.Tick(), true
			return o, ctx.Err()
		}
	}
}

// handle 处理一条入站事件。**只在 Run 那个 goroutine 里跑**（层 1）。
func (h *RoomHost) handle(ev inbound) {
	switch ev.kind {
	case evJoin:
		h.all[ev.src] = struct{}{}
		return
	case evGone:
		// 被我们自己收掉的（重连顶替、接不上快照）不再报"掉了"：那条日志会说在
		// "seat N resumed" 之后，读起来像刚回来的人又走了。
		if ev.err != nil && !ev.src.dead.Load() {
			h.logf("room     %d: seat %d dropped: %v", h.spec.RoomID, ev.src.seat, ev.err)
		}
		ev.src.kill()
		delete(h.all, ev.src)
		if s := ev.src.seat; s >= 0 && s < len(h.seats) && h.seats[s] == ev.src {
			h.seats[s] = nil
			if h.started && h.spec.AbandonAfter > 0 {
				h.goneAt[s] = time.Now()
			}
		}
		return
	}

	if ev.src.refused {
		return
	}
	f := ev.f
	// 层 4：信封。这三条和游戏无关，所以它们在这里而不在 RoomLogic 里。
	if f.Channel != wire.ChanData {
		h.reject(ev.src, wire.RejectBadChannel)
		return
	}
	if f.Flags != 0 {
		h.reject(ev.src, wire.RejectBadFlags)
		return
	}

	if ev.src.seat < 0 {
		// 还没握手，那就只许是 Auth（可选，在前）或 Hello。
		switch f.Type {
		case wire.MsgAuth:
			h.auth(ev.src, f.Payload)
		case wire.MsgHello:
			h.hello(ev.src, f.Payload)
		default:
			h.reject(ev.src, wire.RejectBadType)
		}
		return
	}

	switch f.Type {
	case wire.MsgReady:
		if h.started {
			h.reject(ev.src, wire.RejectNotReady)
			return
		}
		h.ready[ev.src.seat] = true
	case wire.MsgIntent:
		if len(f.Payload) != h.caps.MaxIntentBytes {
			h.reject(ev.src, wire.RejectBadLength)
			return
		}
		if r := h.logic.Accept(ev.src.seat, f.Payload); r != wire.RejectNone {
			h.reject(ev.src, r)
		}
	case wire.MsgHashReport:
		if !h.logic.Report(ev.src.seat, f.Payload) {
			h.logf("room     %d: seat %d reported a hash that does not match",
				h.spec.RoomID, ev.src.seat)
		}
	default:
		// 客户端发来一个只该由服务端发的类型（`Welcome`、`Confirm`…），
		// 或者一个没人认识的类型码。响亮地拒绝 —— 安静忽略的那天，
		// 一个把方向搞反了的客户端会以为自己在工作。
		h.reject(ev.src, wire.RejectBadType)
	}
}

// auth 收下一张票。它**只验票**（签名、格式、时效），不看席位 ——
// 席位要等 `Hello` 说出来才知道，所以范围检查在 `hello` 里。
func (h *RoomHost) auth(sc *seatConn, payload []byte) {
	switch {
	case h.spec.TicketKey == nil:
		// 一个不收票的房间收到一张票：两边对"这里认不认身份"的理解不同。
		// 安静收下的话，那个客户端会以为自己的身份被验过了。
		h.reject(sc, wire.RejectBadTicket)
		return
	case sc.ticket != nil:
		// 一条连接的身份不许中途换。
		h.reject(sc, wire.RejectBadTicket)
		return
	}
	t, reason := wire.VerifyTicket(h.spec.TicketKey, payload, time.Now())
	if reason != wire.RejectNone {
		h.reject(sc, reason)
		return
	}
	sc.ticket = &t
}

// reclaims 说的是一条 Hello 要不要**顶掉**席位上还挂着的那条连接（`old`）。
//
// 只有一种情况：开局之后带着 `haveTick > 0` 的重连，而且认票的房间里新旧两张票是
// 同一个账号的。重连的 Hello 常常比旧连接的 EOF 先到 —— 客户端一断开就拨号，而
// 服务端要先从旧连接上读到 EOF、再把这件事排进自己的事件队列；两边谁先到是调度
// 说了算。那一次 `SeatTaken` 只会让客户端重试一遍（它把这条拒绝当可重试的），但
// 它是一次指向错了原因的拒绝。同一个账号的新连接直接坐下，旧的收掉。
//
// 不认票的房间没有身份可对：谁都能发一条 `haveTick = 1` 的 Hello，所以那里不顶，
// 还是 `SeatTaken`（客户端照旧重试）。
func (h *RoomHost) reclaims(old, sc *seatConn, haveTick uint32) bool {
	if !h.started || haveTick == 0 || h.spec.TicketKey == nil {
		return false
	}
	return old.ticket != nil && sc.ticket != nil && old.ticket.Account == sc.ticket.Account
}

func (h *RoomHost) hello(sc *seatConn, payload []byte) {
	seat, haveTick, reason := h.logic.Handshake(payload)
	tickets := h.spec.TicketKey != nil
	if reason == wire.RejectNone {
		switch {
		case seat < 0 || seat >= h.spec.Seats:
			reason = wire.RejectNotYourSeat
		case tickets && sc.ticket == nil:
			reason = wire.RejectNoTicket
		case tickets && (sc.ticket.Room != h.spec.RoomID || int(sc.ticket.Seat) != seat):
			// 票是真的，但不是给这个房间的这个席位的。gate 决定谁坐哪里，
			// 房间只负责不让人坐到别处去。
			reason = wire.RejectTicketScope
		case h.seats[seat] != nil && !h.reclaims(h.seats[seat], sc, haveTick):
			reason = wire.RejectSeatTaken
		case h.started && haveTick == 0:
			// 开局之后拿着空手进来的，不是重连，是一个迟到的新客户端。
			// 它少了前面每一帧权威输入，接上去只会立刻分叉。
			//
			// **除非**这个房间放开了托管（`RoomSpec.AllowTakeover`）：
			// 那时它走和重连同一条自愈路径 —— 一份快照 + 快照之后的全部
			// 权威帧，于是"少了前面每一帧"不再成立。注意分叉风险没有被
			// 论证掉，是被**换掉了**：代价在上面那个字段的注释里（没有
			// 身份，谁都能认领一个空席位）。
			switch {
			case !h.spec.AllowTakeover:
				reason = wire.RejectNotReady
			case tickets && sc.ticket.Caps&wire.CapTakeover == 0:
				// 房间开了这扇门，但这张票没被允许走它。这一条就是
				// `AllowTakeover` 欠下的那笔账：有了身份之后，接手要
				// **两个**条件，不是一个。
				reason = wire.RejectTicketScope
			}
		}
	}
	if reason != wire.RejectNone {
		h.reject(sc, reason)
		return
	}

	sc.seat = seat
	if old := h.seats[seat]; old != nil {
		// 重连顶掉了旧连接（`reclaims`）：它到这里才被收掉。它自己的 EOF 稍后到了，
		// `handle` 看见 `h.seats[seat]` 已经不是它，不会把新来的这位清出去。
		h.logf("room     %d: seat %d came back from %s; its old connection is dropped",
			h.spec.RoomID, seat, sc.c.Peer())
		old.kill()
	}
	h.seats[seat] = sc
	// 回来了（或者被接手了）：这个席位不再是"断开的"。没有这一行，
	// 一个在宽限期里重连成功的人照样会被判放弃，而那时 bot 会撞上
	// `SeatTaken` —— 一次拒绝，指向一个和它毫无关系的原因。
	h.goneAt[seat] = time.Time{}
	h.send(sc, wire.Frame{Channel: wire.ChanData, Type: wire.MsgWelcome,
		Payload: h.logic.Welcome(seat)})

	if !h.started {
		h.logf("room     %d: seat %d joined from %s%s", h.spec.RoomID, seat, sc.c.Peer(), sc.who())
		return
	}
	// 层 5：自愈 —— 快照 + 快照之后的全部权威帧。
	outs, err := h.logic.Resume(seat, haveTick)
	if err != nil {
		h.logf("room     %d: seat %d cannot resume: %v", h.spec.RoomID, seat, err)
		sc.kill()
		return
	}
	h.ready[seat] = true
	h.sendAll(outs)
	h.logf("room     %d: seat %d resumed at tick %d (it had %d)%s",
		h.spec.RoomID, seat, h.logic.Tick(), haveTick, sc.who())
}

func (h *RoomHost) reject(sc *seatConn, r wire.RejectReason) {
	h.rejects++
	h.logf("room     %d: Reject %s to seat %d", h.spec.RoomID, r, sc.seat)
	h.send(sc, wire.Frame{Channel: wire.ChanData, Type: wire.MsgReject,
		Payload: wire.RejectPayload(r)})
	if r.Fatal() {
		sc.refused = true
		// 握手级拒绝：这条连接从一开始就不该存在。给出站一点时间把
		// `Reject` 写出去，否则对端收到的是一次裸 EOF —— 和"服务端
		// 崩了"长得一模一样，而那正是 §5.6 要避免的那种沉默。
		go func() {
			time.Sleep(200 * time.Millisecond)
			sc.kill()
		}()
	}
}

// ── 发送 ────────────────────────────────────────────────────────

func (h *RoomHost) send(sc *seatConn, f wire.Frame) {
	if sc == nil {
		return
	}
	if !sc.push(f) && !sc.dead.Load() {
		// 出站队列满 ⇒ 对端读不动了。出站不许丢（见 OutboundQueue），
		// 所以这里断连：一个收不到 `Confirm` 的客户端已经分叉了，
		// 留着它只会让分叉被当成物理问题去查。
		h.logf("room     %d: seat %d is not draining its outbound queue, dropping it",
			h.spec.RoomID, sc.seat)
		sc.kill()
	}
}

func (h *RoomHost) broadcast(f wire.Frame) {
	for _, sc := range h.seats {
		h.send(sc, f)
	}
}

func (h *RoomHost) sendAll(outs []Outbound) {
	for _, o := range outs {
		if o.Seat < 0 {
			h.broadcast(o.Frame)
			continue
		}
		if o.Seat < len(h.seats) {
			h.send(h.seats[o.Seat], o.Frame)
		}
	}
}

func (h *RoomHost) flush(within time.Duration) {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		pending := int64(0)
		for _, sc := range h.seats {
			if sc != nil && !sc.dead.Load() {
				pending += sc.inflight.Load()
			}
		}
		if pending == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settleReports 在 `Bye` 之后再把入站队列排空一小会儿，**只收 `HashReport`**。
//
// 为什么需要它：`loop` 一回来就不再排空入站队列，而一个按帧推进的客户端（Unity 主循环，
// 16–33 ms 一帧 = 480 Hz 下的 8–16 个 tick）常常在**同一条 Pump 里**先拿到最后几条 `Confirm`、
// 再拿到 `Bye`，然后才 step 过最后一个回合边界、才发那一条自报。收场前留给它的窗口只有
// `Delay` 个 tick（12.5 ms）。不收的话，在 tick 上限收场的那一类对局里，最后一个边界的自报
// 能不能被判到全看运气 —— 而它是离终局最近的那一条；丢了还会让 `Close` 把这个席位点名成
// "少报"，和"从不自报"混在一起，真在那里分叉了 `diverged` 却是 0。
//
// 只收 `HashReport`：意图、`Ready`、握手在收场之后都没有意义，照旧丢掉，也**不回 `Reject`** ——
// 客户端已经拿到 `Bye` 了，再回一条拒绝只会让它以为自己做错了什么。掉线和加入照常记账。
//
// 三个出口：没有在线的席位还在少报（`UnderReported`，`RoomLogic` 的可选实现）、连接全断了、到点。
func (h *RoomHost) settleReports(within time.Duration) {
	deadline := time.Now().Add(within)
	for {
		for {
			select {
			case ev := <-h.in:
				if ev.kind != evFrame || (ev.f.Channel == wire.ChanData && ev.f.Flags == 0 &&
					ev.f.Type == wire.MsgHashReport) {
					h.handle(ev)
				}
				continue
			default:
			}
			break
		}
		if h.liveSeats() == 0 || !h.underReportedLive() || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// underReporter 是 `RoomLogic` 的可选扩展：说出还有哪些席位比该报的少报了。
type underReporter interface {
	UnderReported() (seats []int, expected int)
}

// underReportedLive 说还有没有**在线**的席位比该报的少报了。`RoomLogic` 没说这件事的
// （没有 `UnderReported`）那天就当还有 —— 那时只靠"连接全断"和"到点"两个出口。
func (h *RoomHost) underReportedLive() bool {
	u, ok := h.logic.(underReporter)
	if !ok {
		return true
	}
	seats, _ := u.UnderReported()
	for _, s := range seats {
		if s >= 0 && s < len(h.seats) && h.seats[s] != nil {
			return true
		}
	}
	return false
}

func (h *RoomHost) shutdown() {
	h.closed.Store(true)
	for sc := range h.all {
		sc.kill()
	}
	for _, sc := range h.seats {
		if sc != nil {
			sc.kill()
		}
	}
	if err := h.logic.Close(); err != nil {
		h.logf("room     %d: closing the sim instance: %v", h.spec.RoomID, err)
	}
}

// checkAbandoned 把断开超过 `AbandonAfter` 的席位交出去。每 tick 一次。
func (h *RoomHost) checkAbandoned() {
	if h.spec.AbandonAfter <= 0 {
		return
	}
	for s, t := range h.goneAt {
		if t.IsZero() || time.Since(t) < h.spec.AbandonAfter {
			continue
		}
		h.goneAt[s] = time.Time{}
		h.logf("room     %d: seat %d abandoned at tick %d (gone for %v), handing it over",
			h.spec.RoomID, s, h.logic.Tick(), h.spec.AbandonAfter)
		if h.onAbandoned != nil {
			h.onAbandoned(s, true)
		}
	}
}

// ── 小东西 ──────────────────────────────────────────────────────

// who 是日志里"这是谁"的那半句。没有票的房间里它是空的 —— 那时没有人
// 知道是谁，写一个"anonymous"反而像是查过了。
func (sc *seatConn) who() string {
	if sc.ticket == nil {
		return ""
	}
	return fmt.Sprintf(" as account %d", sc.ticket.Account)
}

func (h *RoomHost) allReady() bool { return h.readyCount() == h.spec.Seats }

// seatReady 说一个席位此刻算不算"准备好了"：说过 `Ready`，**而且**人还在。
// 开局之前掉线的人没有快照可接，所以他说过的 `Ready` 不算数（`evGone` 清掉席位，
// 这里跟着不算）—— 不然房间会带着一个空席位开局，而那个人永远回不来。
func (h *RoomHost) seatReady(s int) bool { return h.ready[s] && h.seats[s] != nil }

func (h *RoomHost) readyCount() int {
	n := 0
	for i := range h.ready {
		if h.seatReady(i) {
			n++
		}
	}
	return n
}

func (h *RoomHost) liveSeats() int {
	n := 0
	for _, sc := range h.seats {
		if sc != nil && !sc.dead.Load() {
			n++
		}
	}
	return n
}

// Rejects 是这一局拒绝过多少条消息（诊断用）。
func (h *RoomHost) Rejects() int { return h.rejects }

// byePayload 是 `MsgBye` 的 8 个字节：`{reason u8, _pad[3], winner i32}`。
func byePayload(out BattleOutcome) []byte {
	b := make([]byte, 8)
	if out.Timeout {
		b[0] = 1
	}
	w := uint32(out.Winner)
	b[4], b[5], b[6], b[7] = byte(w), byte(w>>8), byte(w>>16), byte(w>>24)
	return b
}
