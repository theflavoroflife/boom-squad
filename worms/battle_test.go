package worms

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// battleOpener 是 battle 服务那一侧要提供的"一个房间的游戏那一半"：每个房间自己一个
// sim 实例（§7.2 层 3），开局内容和 tick 数从 `core.RoomSpec` 来。
func battleOpener(t *testing.T, mod *simhost.Module, sizes simhost.Sizes) core.RoomOpener {
	t.Helper()
	spec := GoldenSpec(sizes.GoldenSeed)
	return func(rs core.RoomSpec, _ any) (core.RoomLogic, core.Recorder, error) {
		logic, err := NewLockstepRoom(testInstance(t, mod, fmt.Sprintf("battle-room-%d", rs.RoomID)), RoomConfig{
			RoomID: rs.RoomID, Seats: rs.Seats, Spec: spec, MapSeed: sizes.GoldenMapSeed,
			Ticks: rs.Ticks, Logf: t.Logf})
		return logic, nil, err
	}
}

// startRoom 开一个房间，返回"它收场了"的信号（`OnDone` 跑完之后关上）。
func startRoom(t *testing.T, b *core.Battle, ctx context.Context, spec core.RoomSpec,
	onDone func(core.BattleOutcome, error)) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	err := b.Start(ctx, core.StartRequest{Spec: spec, OnDone: func(out core.BattleOutcome, err error) {
		if onDone != nil {
			onDone(out, err)
		}
		close(done)
	}})
	if err != nil {
		t.Fatalf("starting room %d: %v", spec.RoomID, err)
	}
	return done
}

func waitRooms(t *testing.T, done ...<-chan struct{}) {
	t.Helper()
	for _, d := range done {
		select {
		case <-d:
		case <-time.After(5 * time.Second):
			t.Fatal("a room never finished")
		}
	}
}

// openRooms 是一个测试里"开着几个房间"：`start` 记下每一个，`close` 先 cancel 再等
// 它们全部收场。
//
// 等这一步不能省，也不能放进 `t.Cleanup`：房间收场时关它自己的 sim 实例，而每个
// 实例的 `t.Cleanup` 也会关一次 —— 两边同时关不是安全的，而实例的 cleanup 比它
// 晚注册、会先跑。所以用 `defer`（它在所有 cleanup 之前）。
type openRooms struct {
	ctx    context.Context
	cancel context.CancelFunc
	dns    []<-chan struct{}
}

func newOpenRooms(t *testing.T) *openRooms {
	t.Helper()
	o := &openRooms{}
	o.ctx, o.cancel = context.WithCancel(context.Background())
	t.Cleanup(o.cancel) // 兜底：忘了 close 也不会把 goroutine 漏到进程结束
	return o
}

func (o *openRooms) start(t *testing.T, b *core.Battle, spec core.RoomSpec,
	onDone func(core.BattleOutcome, error)) <-chan struct{} {
	t.Helper()
	d := startRoom(t, b, o.ctx, spec, onDone)
	o.dns = append(o.dns, d)
	return d
}

func (o *openRooms) close(t *testing.T) {
	t.Helper()
	o.cancel()
	waitRooms(t, o.dns...)
}

func helloFor(sizes simhost.Sizes, room uint64) wire.Frame {
	return wire.Frame{Channel: wire.ChanData, Type: wire.MsgHello,
		Payload: Hello{SimVersion: SimVersion, BehaviorHash: sizes.GoldenHash, Room: room, Seat: 0}.Encode()}
}

// 一个进程开两个房间、一个入口：连接按它 Hello 里的房间号各归各的房间，两局各自打完，
// 服务端的终局哈希和各自客户端算的一样；跑完的房间在 `OnDone` 之前就撤掉了。
func TestBattleRoutesByRoom(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	b := core.NewBattle(nil, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	const ticks = 120
	servers := map[uint64]chan core.BattleOutcome{}
	clients := map[uint64]chan loopbackResult{}
	ins := map[uint64]*simhost.Instance{}
	var dns []<-chan struct{}
	for _, room := range []uint64{7, 9} {
		servers[room] = make(chan core.BattleOutcome, 1)
		clients[room] = make(chan loopbackResult, 1)
		ins[room] = testInstance(t, mod, fmt.Sprintf("battle-client-%d", room))
		dns = append(dns, startRoom(t, b, context.Background(), core.RoomSpec{RoomID: room, Seats: 1, Ticks: ticks},
			func(out core.BattleOutcome, err error) {
				if err != nil {
					t.Errorf("room %d: %v", room, err)
				}
				// 收场之后这个房间就不在列表里了（撤掉在 OnDone 之前）。
				for _, id := range b.Rooms() {
					if id == room {
						t.Errorf("room %d is still listed when its OnDone runs", room)
					}
				}
				servers[room] <- out
			}))
	}
	if got := b.Rooms(); len(got) != 2 || got[0] != 7 || got[1] != 9 {
		t.Fatalf("the battle lists %v, want [7 9]", got)
	}
	for _, room := range []uint64{9, 7} { // 进来的顺序故意和开房的顺序相反
		go func() {
			// 这条连接归哪个房间只看它的 Hello。
			sc, cc := wire.Pipe()
			b.Join(sc)
			clients[room] <- loopbackClient(cc, ins[room], sizes, room, ticks)
		}()
	}

	for _, room := range []uint64{7, 9} {
		var out core.BattleOutcome
		var res loopbackResult
		for range 2 {
			select {
			case out = <-servers[room]:
			case res = <-clients[room]:
				// 客户端一失败就说出来：不然要等另一半（它可能在等一个永远不会来的席位）超时。
				if res.err != nil {
					t.Fatalf("room %d's client failed: %v", room, res.err)
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("room %d never finished", room)
			}
		}
		if res.tick != ticks || out.Tick != ticks {
			t.Errorf("room %d: the server stopped at tick %d, its client at %d; want %d", room, out.Tick, res.tick, ticks)
		}
		if out.Hash != res.hash {
			t.Errorf("room %d: the server ended on %#016x, its client on %#016x", room, out.Hash, res.hash)
		}
	}
	if got := b.Rooms(); len(got) != 0 {
		t.Fatalf("both matches ended but the battle still lists %v", got)
	}
	waitRooms(t, dns...)
}

// Hello 里的房间号不是这个进程开着的：回 `Reject(NoSuchRoom)` 然后关掉这条连接；
// 开着的房间不受影响。
func TestBattleRejectsUnknownRoom(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	b := core.NewBattle(nil, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 60}, nil)

	sc, cc := wire.Pipe()
	b.Join(sc)
	defer cc.Close()
	if err := cc.Send(helloFor(sizes, 8)); err != nil {
		t.Fatal(err)
	}
	f, err := cc.Recv()
	if err != nil {
		t.Fatalf("the battle closed the connection without a word: %v", err)
	}
	if f.Type != wire.MsgReject {
		t.Fatalf("the battle answered a Hello for room 8 with %s, want Reject", f.Type)
	}
	if r, _ := wire.ParseReject(f.Payload); r != wire.RejectNoSuchRoom {
		t.Fatalf("the battle rejected with %s, want NoSuchRoom", r)
	}
	cc.SetDeadlines(3*time.Second, 0)
	if _, err := cc.Recv(); err == nil {
		t.Fatal("the connection for room 8 is still open after its Reject")
	}
	if got := b.Rooms(); len(got) != 1 || got[0] != 7 {
		t.Fatalf("after refusing room 8 the battle lists %v, want [7]", got)
	}
}

// 同一个房间号开着的时候不能再开；`Abort` 把它收掉之后这个号可以再用。
func TestBattleRefusesARoomTwiceUntilItIsAborted(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	b := core.NewBattle(nil, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	spec := core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 60}
	rooms.start(t, b, spec, nil)
	if err := b.Start(rooms.ctx, core.StartRequest{Spec: spec}); !errors.Is(err, core.ErrRoomExists) {
		t.Fatalf("starting room 7 a second time gave %v, want ErrRoomExists", err)
	}

	var gone error
	d8 := rooms.start(t, b, core.RoomSpec{RoomID: 8, Seats: 1, Ticks: 60},
		func(_ core.BattleOutcome, err error) { gone = err })
	if !b.Abort(8) {
		t.Fatal("Abort(8) says there is no room 8")
	}
	if b.Abort(8) {
		t.Fatal("Abort(8) a second time says it aborted something again")
	}
	waitRooms(t, d8)
	if gone == nil {
		t.Fatal("the aborted room ended without an error")
	}
	if got := b.Rooms(); len(got) != 1 || got[0] != 7 {
		t.Fatalf("after aborting room 8 the battle lists %v, want [7]", got)
	}
	rooms.start(t, b, core.RoomSpec{RoomID: 8, Seats: 1, Ticks: 60}, nil)
	if got := b.Rooms(); len(got) != 2 || got[0] != 7 || got[1] != 8 {
		t.Fatalf("after restarting room 8 the battle lists %v, want [7 8]", got)
	}
}

// 带票的房间：`Auth` 在 `Hello` 前面。battle 只为了分流看一眼 `Hello`，但它必须把
// **两条**都原样交给房间 —— 少了那张票，房间会回 `NoTicket`。
func TestBattlePassesATicketThroughToTheRoom(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBattle(pub, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 60}, nil)

	sc, cc := wire.Pipe()
	b.Join(sc)
	defer cc.Close()
	now := time.Now().Unix()
	ticket := wire.SignTicket(priv, wire.Ticket{Account: 42, Room: 7, Seat: 0, IssuedAt: now, ExpiresAt: now + 300})
	for _, f := range []wire.Frame{{Channel: wire.ChanData, Type: wire.MsgAuth, Payload: ticket}, helloFor(sizes, 7)} {
		if err := cc.Send(f); err != nil {
			t.Fatal(err)
		}
	}
	f, err := cc.Recv()
	if err != nil {
		t.Fatalf("the battle closed the connection before Welcome: %v", err)
	}
	if f.Type != wire.MsgWelcome {
		r, _ := wire.ParseReject(f.Payload)
		t.Fatalf("with a ticket for room 7 the battle answered %s (%s), want Welcome", f.Type, r)
	}
}

// ticketedJoin 开一条带票的连接：`Auth` + `Hello`（`haveTick > 0` = 重连），不等回答。
func ticketedJoin(t *testing.T, b *core.Battle, priv ed25519.PrivateKey, sizes simhost.Sizes,
	account uint64, haveTick uint32) wire.Conn {
	t.Helper()
	sc, cc := wire.Pipe()
	b.Join(sc)
	t.Cleanup(func() { _ = cc.Close() })
	ticket := wire.SignTicket(priv, wire.Ticket{Account: account, Room: 7, Seat: 0, IssuedAt: time.Now().Unix(),
		ExpiresAt: time.Now().Unix() + 300})
	for _, f := range []wire.Frame{
		{Channel: wire.ChanData, Type: wire.MsgAuth, Payload: ticket},
		{Channel: wire.ChanData, Type: wire.MsgHello, Payload: Hello{SimVersion: SimVersion,
			BehaviorHash: sizes.GoldenHash, Room: 7, Seat: 0, HaveTick: haveTick}.Encode()},
	} {
		if err := cc.Send(f); err != nil {
			t.Fatal(err)
		}
	}
	return cc
}

// 重连的 Hello 比旧连接的 EOF 先到：同一个人拿着同一个账号的票回来，不被自己那条
// 还挂在表里的旧连接挡住 —— 旧的换掉，新的坐下。
//
// CI 第 54 次运行（2026-12-20）的 match-grace 就是这样红的：客户端断开后约 150 ms
// 回来，服务端还没处理到旧连接的 EOF，回了一次 `SeatTaken`；客户端把它当可重试的，
// 160 ms 后坐下了，但那一局多了 1 次拒绝。
func TestARejoinAheadOfTheOldConnectionsEOFTakesTheSeat(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBattle(pub, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	done := rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 120}, nil)

	old := ticketedJoin(t, b, priv, sizes, 42, 0)
	if f, err := old.Recv(); err != nil || f.Type != wire.MsgWelcome {
		t.Fatalf("the first connection got %v (%v), want Welcome", f.Type, err)
	}
	if err := old.Send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReady}); err != nil {
		t.Fatal(err)
	}
	// 开局之后的任何一帧：这一局在跑了，一条 `haveTick > 0` 的 Hello 才是重连。
	if _, err := old.Recv(); err != nil {
		t.Fatalf("the room sent nothing after Ready: %v", err)
	}

	// 旧连接**没有关**：服务端眼里 seat 0 还有人。
	fresh := ticketedJoin(t, b, priv, sizes, 42, 1)
	f, err := fresh.Recv()
	if err != nil {
		t.Fatalf("the battle closed the rejoin without a word: %v", err)
	}
	if f.Type != wire.MsgWelcome {
		r, _ := wire.ParseReject(f.Payload)
		t.Fatalf("a rejoin with the same ticket while the old connection lingers got %s (%s), want Welcome", f.Type, r)
	}
	// 旧的那条被换掉了：它这边看到的是连接关掉。
	old.SetDeadlines(3*time.Second, 0)
	for {
		if _, err := old.Recv(); err != nil {
			break
		}
	}
	// 新的那条把这一局打完。
	deadline := time.Now().Add(30 * time.Second)
	fresh.SetDeadlines(30*time.Second, 0)
	for {
		f, err := fresh.Recv()
		if err != nil {
			t.Fatalf("the rejoined connection died before Bye: %v", err)
		}
		if f.Type == wire.MsgBye {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the rejoined connection never saw Bye")
		}
	}
	waitRooms(t, done)
}

// 换掉的只是**同一个账号**的旧连接：别的账号拿着自己的票说"我回来坐 seat 0"，而
// seat 0 有人 —— 还是 `SeatTaken`。
func TestARejoinWithAnotherAccountsTicketIsStillRefused(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBattle(pub, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 120}, nil)

	old := ticketedJoin(t, b, priv, sizes, 42, 0)
	if f, err := old.Recv(); err != nil || f.Type != wire.MsgWelcome {
		t.Fatalf("the first connection got %v (%v), want Welcome", f.Type, err)
	}
	// 这一局要在跑：没开局的重连本来就不顶（`reclaims`），这条测的是账号那一条。
	if err := old.Send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReady}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Recv(); err != nil {
		t.Fatalf("the room sent nothing after Ready: %v", err)
	}
	other := ticketedJoin(t, b, priv, sizes, 43, 1)
	f, err := other.Recv()
	if err != nil {
		t.Fatalf("the battle closed the connection without a word: %v", err)
	}
	if r, _ := wire.ParseReject(f.Payload); f.Type != wire.MsgReject || r != wire.RejectSeatTaken {
		t.Fatalf("account 43's rejoin for the seat account 42 holds got %s (%s), want Reject SeatTaken", f.Type, r)
	}
}

// 一条连接在 Hello 之前说的废话，battle 没法替任何一个房间回，但它照样要说清楚
// 为什么不收：和 `RoomHost` 在信封那一层拒绝的理由一致。
func TestBattleRefusesAConnectionThatNeverSaysHello(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	b := core.NewBattle(nil, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 60}, nil)

	short := helloFor(sizes, 7)
	short.Payload = short.Payload[:HelloBytes-1]
	for _, tc := range []struct {
		name string
		f    wire.Frame
		want wire.RejectReason
	}{
		{"a frame on the control channel", wire.Frame{Channel: wire.ChanControl, Type: wire.MsgHello}, wire.RejectBadChannel},
		{"an intent before any Hello", wire.Frame{Channel: wire.ChanData, Type: wire.MsgIntent, Payload: []byte{1, 2, 3}}, wire.RejectBadType},
		{"a Hello one byte short", short, wire.RejectBadLength},
	} {
		sc, cc := wire.Pipe()
		b.Join(sc)
		if err := cc.Send(tc.f); err != nil {
			t.Fatal(err)
		}
		f, err := cc.Recv()
		if err != nil {
			t.Fatalf("%s: the battle closed the connection without a word: %v", tc.name, err)
		}
		if f.Type != wire.MsgReject {
			t.Fatalf("%s: the battle answered %s, want Reject", tc.name, f.Type)
		}
		if r, _ := wire.ParseReject(f.Payload); r != tc.want {
			t.Fatalf("%s: the battle rejected with %s, want %s", tc.name, r, tc.want)
		}
		cc.SetDeadlines(3*time.Second, 0)
		if _, err := cc.Recv(); err == nil {
			t.Fatalf("%s: the connection is still open after its Reject", tc.name)
		}
		_ = cc.Close()
	}
}

// heldDriver 把一局按在第一个 tick 上，直到 `release`：`Next` 第一次被调时先等放行（ctx 已经取消了
// 也等）—— 测试要的是"已经被叫停、但还没收场"的那段窗口。
type heldDriver struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (d *heldDriver) Name() string { return "held" }
func (d *heldDriver) Behind() int  { return 0 }
func (d *heldDriver) Next(ctx context.Context) bool {
	d.once.Do(func() {
		close(d.entered)
		<-d.release
	})
	return ctx.Err() == nil
}

// 叫停一个房间只算一次：收场之前再 `Abort` 一次回 false —— 不然一局在日志里有两行"叫停了"，
// `AbortBattle` 的回答也说不清。收场之前的那段窗口用一个卡住的时钟把它按住（不按住的话，
// 叫停之后房间几微秒就收场、从列表里消失，第二次看到的是"没有这个房间"，闸门有没有都一样）。
func TestBattleAbortCountsOnce(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	b := core.NewBattle(nil, HelloRoom, battleOpener(t, mod, sizes), t.Logf)
	held := &heldDriver{entered: make(chan struct{}), release: make(chan struct{})}
	b.Clock = func(int) core.TickDriver { return held }
	rooms := newOpenRooms(t)
	defer rooms.close(t)
	done := rooms.start(t, b, core.RoomSpec{RoomID: 7, Seats: 1, Ticks: 60}, nil)
	sc, cc := wire.Pipe()
	go b.Join(sc)
	cli := testInstance(t, mod, "battle-client-7") // 在测试自己的 goroutine 上建（它可能 Fatal）
	client := make(chan loopbackResult, 1)
	go func() { client <- loopbackClient(cc, cli, sizes, 7, 60) }()
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("room 7 never reached its first tick")
	}
	if !b.Abort(7) {
		t.Fatal("the first Abort of room 7 said it aborted nothing")
	}
	if b.Abort(7) {
		t.Fatal("a second Abort of room 7 said it aborted something")
	}
	close(held.release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("room 7 never finished after it was released")
	}
	// `done` 只说明服务端那一半收场了。客户端那条 goroutine 这时可能还在 wasm 里跑自己的一步，
	// 而它的 sim 实例是 `t.Cleanup` 关的 —— 测试一返回，实例就一边被关、一边被读（第 74 次 CI
	// 运行 `-race` 抓到的就是这个）。所以等它退出；它的结果不是这条测试要看的（叫停的房间
	// 不发 Bye，客户端报的是连接被关）。
	select {
	case <-client:
	case <-time.After(10 * time.Second):
		t.Fatal("room 7's client never noticed that the room was gone")
	}
	if got := b.Rooms(); len(got) != 0 {
		t.Fatalf("the aborted room finished but the battle still lists %v", got)
	}
}
