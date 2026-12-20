package worms

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ── 不需要 wasm 的那几条 ────────────────────────────────────────

// TestStamp 盯住调度语义的三条边界。
//
// 这是一个**包内**测试，所以它直接摆一个 `LockstepRoom` 的字段，不开
// 实例也不开端口。`stamp` 是协议里唯一一处"客户端提议、服务端拍板"的
// 地方，而它的三条边界各自对应一类攻击或者 bug：
//
//	tick == 0              尽快。唯一一个客户端不提议时间的入口。
//	tick <= confirmedUpto  往一个已经许诺过的集合里加帧 = 服务端自己
//	                       撕毁 `Confirm`，症状是客户端比服务端少吃一帧。
//	tick > cur+MaxSchedule 无界预约 = 一个客户端能把帧堆到下一个回合。
func TestStamp(t *testing.T) {
	cases := []struct {
		name          string
		cur           uint32
		confirmedUpto int64
		proposed      uint32
		want          uint32
		ok            bool
	}{
		{"asap at the very start", 0, -1, 0, Delay, true},
		{"asap mid-match", 100, 105, 0, 106, true},
		{"tick 1 is schedulable before the first Confirm", 0, -1, 1, 1, true},
		{"the first unconfirmed tick", 100, 105, 106, 106, true},
		{"the last confirmed tick", 100, 105, 105, 0, false},
		{"long before the confirmed edge", 100, 105, 7, 0, false},
		{"the far end of the window", 100, 105, 100 + MaxSchedule, 100 + MaxSchedule, true},
		{"one tick past the window", 100, 105, 100 + MaxSchedule + 1, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &LockstepRoom{tick: c.cur, confirmedUpto: c.confirmedUpto}
			got, ok := r.stamp(c.proposed)
			if ok != c.ok {
				t.Fatalf("stamp(%d) at tick %d (confirmed %d) returned ok=%v, want %v",
					c.proposed, c.cur, c.confirmedUpto, ok, c.ok)
			}
			if ok && got != c.want {
				t.Fatalf("stamp(%d) at tick %d = %d, want %d",
					c.proposed, c.cur, got, c.want)
			}
		})
	}
}

// TestStampAsapIsAlwaysFinal 是 `Delay` 那条可靠性论证的测试形式。
//
// 论证：在 tick T 这一刻，"tick < T+Delay 的帧集合"已经终局，所以
// `upto = T+Delay-1` 是服务端守得住的许诺。测试形式：**任何**一条尽快
// 意图落在的 tick 都必须严格大于同一时刻广播出去的 `upto`。
//
// 一个把 `Delay` 调小一格的人会在这里红，而不会在任何一局对战里红 ——
// 那种 bug 的症状是偶尔少吃一帧输入。
func TestStampAsapIsAlwaysFinal(t *testing.T) {
	for cur := range uint32(4 * ConfirmEvery) {
		r := &LockstepRoom{tick: cur, confirmedUpto: -1}
		// 窗口边界上先确认，再盖戳 —— `Step` 的顺序就是这样（先确认、
		// 后推进），所以这里也必须是这个顺序。
		if cur%ConfirmEvery == 0 {
			r.confirmedUpto = int64(r.windowUpto(cur))
		}
		got, ok := r.stamp(0)
		if !ok {
			t.Fatalf("an asap intent was refused at tick %d", cur)
		}
		if int64(got) <= r.confirmedUpto {
			t.Fatalf("at tick %d an asap intent landed on %d, but Confirm already "+
				"promised everything up to %d", cur, got, r.confirmedUpto)
		}
	}
}

// TestDropPolicy 盯住 §6.7 的那张表。
//
// 它为什么值得一个测试：丢弃策略在**读 goroutine** 里跑，队列满的时候
// 才生效，所以一条"`Fire` 也可丢"的 bug 只在负载下出现，而那时谁也不会
// 去怀疑一次没打出去的开火是宿主丢的。
func TestDropPolicy(t *testing.T) {
	frame := func(kind uint8) wire.Frame {
		b := make([]byte, InputFrameBytes)
		InputFrame{Kind: kind}.Encode(b)
		return wire.Frame{Channel: wire.ChanData, Type: wire.MsgIntent, Payload: b}
	}
	for kind := uint8(intentMin); kind <= intentMax; kind++ {
		want := kind == IntentAim
		if got := DropPolicy(frame(kind)); got != want {
			t.Errorf("DropPolicy(kind %d) = %v, want %v", kind, got, want)
		}
	}
	// 非意图消息一概不可丢：`Hello` / `Ready` / `HashReport` 每一条都
	// 只来一次，丢掉的后果是这个席位永远不开局或者永远不自报。
	for _, typ := range []wire.MsgType{wire.MsgHello, wire.MsgReady, wire.MsgHashReport} {
		if DropPolicy(wire.Frame{Channel: wire.ChanData, Type: typ}) {
			t.Errorf("DropPolicy dropped a %s", typ)
		}
	}
	// 长度不对的意图也不可丢 —— 它该换来一次响亮的 `Reject(BadLength)`，
	// 而一条被丢掉的坏帧是**安静**的。
	if DropPolicy(wire.Frame{Channel: wire.ChanData, Type: wire.MsgIntent,
		Payload: make([]byte, InputFrameBytes-1)}) {
		t.Error("DropPolicy dropped a malformed Intent instead of letting it be rejected")
	}
}

// TestUnderReportedCountsBoundariesBeforeTheEnd 盯住收场时那本"谁少报了"的账
// 的两个数。
//
// 这也是一个包内测试：直接摆一个 `LockstepRoom` 的字段。账的两个数各有
// 一个会写错的地方：
//
//	reported  只数**判过**的自报。一条分叉的自报也算报过 —— 它的问题在
//	          `diverged` 里，不在这里。
//	expected  只数终局那个 tick **之前**的回合边界。`GameOver` 和 `TurnEnded`
//	          可以落在同一个 tick 上（`roomcli` 的 `advance` 里那段注释），
//	          而那一条自报是在 `Bye` 之后才到的：`core` 收场后不再排空入站
//	          队列，所以它必然丢。把它算进"该报的"，一局恰好这样收场的
//	          对局会红在一句"少报了一个"上，而两边其实都对。
func TestUnderReportedCountsBoundariesBeforeTheEnd(t *testing.T) {
	r := &LockstepRoom{
		cfg: RoomConfig{RoomID: 1, Seats: 3},
		marks: map[uint32]turnMark{
			169: {hash: 1}, 245: {hash: 2}, 994: {hash: 3},
			1000: {hash: 4}, // 和终局同一个 tick
		},
		judged: []int{3, 0, 2},
		tick:   1000,
	}
	seats, expected := r.UnderReported()
	if expected != 3 {
		t.Errorf("expected = %d, want 3 (the boundary on the final tick cannot be reported)", expected)
	}
	want := []int{1, 2}
	if fmt.Sprint(seats) != fmt.Sprint(want) {
		t.Errorf("underReported() = %v, want %v (seat 0 reported all three)", seats, want)
	}
}

// ── 需要 wasm 的那几条 ──────────────────────────────────────────

var (
	modOnce sync.Once
	modInst *simhost.Module
	modErr  error
)

// testModule 编译一次 `sim_ffi.wasm`，整个包的测试共用。
//
// ## 找不到产物时跳过，而 CI 里跳过就是失败
//
// 本地 `go test ./...` 不该因为"你还没 cargo build"而红 —— 那种红会被
// 人学会忽略。但一个在 CI 里也只是跳过的测试**等于没有测试**，所以
// `WORMS_REQUIRE_WASM=1` 把跳过变成失败，而 `roomd:gates` 那个 job 设了
// 它。这是机制，不是纪律。
func testModule(t *testing.T) *simhost.Module {
	t.Helper()
	path := simhost.DefaultWasmPath()
	if _, err := os.Stat(path); err != nil {
		msg := filepath.ToSlash(path) + " is missing; build it with: " +
			"cargo build --release -p sim-ffi --target wasm32-unknown-unknown"
		if os.Getenv("WORMS_REQUIRE_WASM") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	modOnce.Do(func() {
		modInst, modErr = simhost.Load(context.Background(), path)
	})
	if modErr != nil {
		t.Fatalf("%v", modErr)
	}
	return modInst
}

func testInstance(t *testing.T, mod *simhost.Module, name string) *simhost.Instance {
	t.Helper()
	in, err := mod.Instance(context.Background(), name)
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() { _ = in.Close() })
	return in
}

// TestLoopbackASAP 跑一局**不用 golden 剧本**的对战。
//
// ## 它补的是哪个洞
//
// `scripts/roomd-gates.sh` 的主闸打的是 golden 那一局，而 golden 的每一条
// 输入都带着一个明确的 tick（`Intent.tick` 的预约语义）。于是"尽快"
// 那条路径 —— `tick == 0`，服务端盖 `cur + Delay` —— 在那张表里**一次
// 都没被走过**，而真实的玩家输入全都走它。
//
// 这一局没有写死的期望哈希（尽快语义下，戳落在哪取决于墙上时间），所以
// 判据是三条性质而不是一个数：
//
//  1. 服务端和客户端的终局哈希相同           —— 锁步成立
//  2. 终局哈希 != 同样长度的空输入对局       —— 那两条意图真的起作用了
//  3. 收到的每一帧都落在还没 step 过的 tick   —— `Confirm` 的许诺没被撕毁
//
// 第 2 条是这个测试的证伪闸：少了它，一个把所有意图都丢掉的服务端会让
// 第 1 和第 3 条全绿。
func TestLoopbackASAP(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	const (
		ticks = 120
		hz    = 240 // 0.5 秒一局。锁步的窗口按 tick 数，墙上时间不进判据。
		room  = 7
	)
	spec := GoldenSpec(sizes.GoldenSeed)

	srv := testInstance(t, mod, "loopback-server")
	cli := testInstance(t, mod, "loopback-client")
	base := testInstance(t, mod, "loopback-baseline")

	// 基线：同样的开局、同样的 tick 数、**零输入**。
	content, err := base.DefaultContent()
	if err != nil {
		t.Fatalf("%v", err)
	}
	if err := base.Open(spec.Encode(), sizes.GoldenMapSeed, content); err != nil {
		t.Fatalf("%v", err)
	}
	for range ticks {
		if _, err := base.Step(nil); err != nil {
			t.Fatalf("%v", err)
		}
	}
	quiet := base.Hash()

	logic, err := NewLockstepRoom(srv, RoomConfig{
		RoomID:  room,
		Seats:   1,
		Spec:    spec,
		MapSeed: sizes.GoldenMapSeed,
		Ticks:   ticks,
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	host, err := core.NewRoomHost(core.RoomSpec{RoomID: room, Seats: 1, Ticks: ticks},
		logic, core.NewLockstepDriver(hz), nil, t.Logf)
	if err != nil {
		t.Fatalf("%v", err)
	}

	sc, cc := wire.Pipe()
	host.Join(sc)

	done := make(chan loopbackResult, 1)
	go func() { done <- loopbackClient(cc, cli, sizes, room, ticks) }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := host.Run(ctx)
	if err != nil {
		t.Fatalf("the room failed at tick %d: %v", out.Tick, err)
	}

	var got loopbackResult
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the client never finished")
	}
	if got.err != nil {
		t.Fatalf("the client failed at tick %d: %v", got.tick, got.err)
	}

	if out.Tick != ticks || got.tick != ticks {
		t.Errorf("the room stopped at %d and the client at %d, want %d",
			out.Tick, got.tick, ticks)
	}
	if out.Hash != got.hash {
		t.Errorf("the room finished on %#016x and the client on %#016x",
			out.Hash, got.hash)
	}
	if out.Hash == quiet {
		t.Errorf("a match with two asap intents ended exactly like one with no input "+
			"(%#016x) — the intents never reached the sim", quiet)
	}
	if got.frames < 2 {
		t.Errorf("the client was told about %d authoritative frame(s), want at least 2",
			got.frames)
	}
	if n := host.Rejects(); n != 0 {
		t.Errorf("the room rejected %d message(s) from a well-behaved client", n)
	}
	if n := logic.Diverged(); n != 0 {
		t.Errorf("the room saw %d divergence(s) in a loopback match", n)
	}
}

// TestLateHashReportsAfterByeAreJudged 盯住收场之后的那一小段时间。
//
// 一个按帧推进的客户端（Unity 主循环，16–33 ms 一帧 = 480 Hz 下的 8–16 个 tick）常常在**同一条
// Pump 里**先拿到最后几条 `Confirm`、再拿到 `Bye`，然后才 step 过最后一个回合边界、才发那一条自报 ——
// 而服务端的 `loop` 在 `Bye` 之前就回来了，回来之后就不再排空入站队列。收场前留给它的窗口只有
// `Delay` 个 tick（12.5 ms）。于是在 tick 上限收场的那一类对局里，最后一个边界的自报能不能被判到
// 全看运气 —— 而它是离终局最近、最值钱的那一条，丢了的话 `Close` 还会把这个席位点名成"少报"。
//
// 它是在两个 C# 客户端对打 golden 那一局上抓到的（`hosts/matchd` 的 `TestTwoCSharpClients…`）：两边都
// 算出了 golden 哈希，服务端却说席位 1"报了 7 个里的 6 个"。
//
// 这一局里客户端把**全部**自报压到 `Bye` 之后才发（最坏情况）：服务端照样要把它们全判掉。
func TestLateHashReportsAfterByeAreJudged(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	const (
		ticks = 1000
		hz    = 2400 // 0.4 秒一局。客户端的节奏和这一局无关 —— 它压着自报不放。
		room  = 8
	)
	spec := GoldenSpec(sizes.GoldenSeed)

	srv := testInstance(t, mod, "late-server")
	cli := testInstance(t, mod, "late-client")

	logic, err := NewLockstepRoom(srv, RoomConfig{
		RoomID: room, Seats: 1, Spec: spec, MapSeed: sizes.GoldenMapSeed, Ticks: ticks, Logf: t.Logf,
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	host, err := core.NewRoomHost(core.RoomSpec{RoomID: room, Seats: 1, Ticks: ticks},
		logic, core.NewLockstepDriver(hz), nil, t.Logf)
	if err != nil {
		t.Fatalf("%v", err)
	}

	sc, cc := wire.Pipe()
	host.Join(sc)

	done := make(chan lateResult, 1)
	go func() { done <- lateReportingClient(cc, cli, sizes, room) }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := host.Run(ctx)
	if err != nil {
		t.Fatalf("the room failed at tick %d: %v", out.Tick, err)
	}

	var got lateResult
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the client never finished")
	}
	if got.err != nil {
		t.Fatalf("the client failed at tick %d: %v", got.tick, got.err)
	}
	if got.held == 0 {
		t.Fatal("the client held no hash report — this match had no turn boundary, so the test proves nothing")
	}
	if out.Tick != ticks || got.tick != ticks {
		t.Errorf("the room stopped at %d and the client at %d, want %d", out.Tick, got.tick, ticks)
	}
	if seats, expected := logic.UnderReported(); len(seats) != 0 {
		t.Fatalf("the room closed with seat(s) %v listed as under-reporting (%d boundaries expected): "+
			"the %d report(s) the client sent after Bye were dropped", seats, expected, got.held)
	}
	if n := logic.Diverged(); n != 0 {
		t.Errorf("the room saw %d divergence(s) in reports that all match", n)
	}
}

// lateResult 是 `lateReportingClient` 带回来的东西。held 是它压到 Bye 之后才发的自报数。
type lateResult struct {
	tick uint32
	held int
	err  error
}

// lateReportingClient 是把**全部**自报压到 `Bye` 之后才发的客户端 —— 按帧推进的真实客户端在最坏情况下
// 的形状（见 `TestLateHashReportsAfterByeAreJudged`）。握手、开局和 `loopbackClient` 一样；区别只在
// 自报：每个回合边界上算出来、存起来，`Bye` 之后一口气发出去。
func lateReportingClient(c wire.Conn, in *simhost.Instance, sizes simhost.Sizes, room uint64) (res lateResult) {
	defer c.Close()
	fail := func(format string, args ...any) {
		res.err = fmt.Errorf(format, args...)
	}
	send := func(f wire.Frame) bool {
		if err := c.Send(f); err != nil {
			fail("cannot send %s: %v", f.Type, err)
			return false
		}
		return true
	}

	if !send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHello,
		Payload: Hello{SimVersion: SimVersion, BehaviorHash: sizes.GoldenHash, Room: room, Seat: 0}.Encode()}) {
		return res
	}
	f, err := c.Recv()
	if err != nil {
		fail("the room closed the connection before Welcome: %v", err)
		return res
	}
	if f.Type != wire.MsgWelcome {
		fail("the room answered Hello with %s", f.Type)
		return res
	}
	w, ok := DecodeWelcome(f.Payload)
	if !ok {
		fail("the Welcome is %d bytes and does not decode", len(f.Payload))
		return res
	}
	if err := in.Open(w.Spec, w.MapSeed, w.Content); err != nil {
		fail("%v", err)
		return res
	}
	if !send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReady}) {
		return res
	}

	log := map[uint32][]byte{}
	var tick uint32
	upto := int64(-1)
	var held [][]byte
	// step 到底（或者到许可为止），路上遇到的每个回合边界都记一条自报 —— 先不发。
	advance := func() bool {
		for int64(tick) <= upto {
			evs, err := in.Step(log[tick])
			if err != nil {
				fail("%v", err)
				return false
			}
			delete(log, tick)
			tick++
			if st := in.SimTick(); st != tick {
				fail("this client stepped %d ticks but sim says %d", tick, st)
				return false
			}
			for _, e := range evs {
				if e.Kind == EvTurnEnded {
					held = append(held, EncodeHashReport(tick, in.Hash(), in.Segments()))
				}
			}
		}
		return true
	}

	for {
		f, err := c.Recv()
		if err != nil {
			fail("the connection died at tick %d: %v", tick, err)
			return res
		}
		switch f.Type {
		case wire.MsgConfirm:
			u, frames, err := DecodeConfirm(f.Payload)
			if err != nil {
				fail("%v", err)
				return res
			}
			for off := 0; off+InputFrameBytes <= len(frames); off += InputFrameBytes {
				at := binary.LittleEndian.Uint32(frames[off : off+4])
				if at < tick {
					fail("an authoritative frame is stamped for tick %d, which this client already "+
						"stepped (it is at %d)", at, tick)
					return res
				}
				log[at] = append(log[at], frames[off:off+InputFrameBytes]...)
			}
			if int64(u) > upto {
				upto = int64(u)
			}
		case wire.MsgTurnHash, wire.MsgSnapshot:
			// 服务端的副本。这一局只看服务端收不收得到客户端那份，不比。
		case wire.MsgBye:
			// 最后一条 `Confirm` 在 `Bye` 之前到了：先把剩下的 tick 跑完（最后一个回合边界可能就在
			// 这几 tick 里），再把压着的自报全发出去 —— 这就是那个最坏情况。
			if !advance() {
				return res
			}
			for _, p := range held {
				if !send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHashReport, Payload: p}) {
					return res
				}
			}
			res.tick, res.held = tick, len(held)
			return res
		case wire.MsgReject:
			r, _ := wire.ParseReject(f.Payload)
			fail("the room rejected a message at tick %d: %s", tick, r)
			return res
		default:
			fail("the room sent %s, which only a client sends", f.Type)
			return res
		}
		if !advance() {
			return res
		}
	}
}

// loopbackResult 是客户端那个 goroutine 带回来的东西。
type loopbackResult struct {
	hash   uint64
	tick   uint32
	frames int
	err    error
}

// loopbackClient 是一个只会走"尽快"路径的最小客户端。
//
// 它刻意**不**复用 `hosts/roomcli`：那个程序是一个带着十来个证伪开关的
// 命令行工具，而这里要的是六十行里能看完的一份对照实现。两份独立转写
// 的客户端逻辑本身也是一道闸。
func loopbackClient(c wire.Conn, in *simhost.Instance, sizes simhost.Sizes,
	room uint64, ticks uint32) (res loopbackResult) {

	defer c.Close()
	fail := func(format string, args ...any) {
		res.err = fmt.Errorf(format, args...)
	}

	send := func(f wire.Frame) bool {
		if err := c.Send(f); err != nil {
			fail("cannot send %s: %v", f.Type, err)
			return false
		}
		return true
	}
	asap := func(kind uint8, x int16) bool {
		b := make([]byte, InputFrameBytes)
		// `tick` 和 `slot` 都是零：尽快，而席位由服务端填。
		InputFrame{Kind: kind, X: x}.Encode(b)
		return send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgIntent, Payload: b})
	}

	if !send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHello,
		Payload: Hello{SimVersion: SimVersion, BehaviorHash: sizes.GoldenHash,
			Room: room, Seat: 0}.Encode()}) {
		return res
	}
	f, err := c.Recv()
	if err != nil {
		fail("the room closed the connection before Welcome: %v", err)
		return res
	}
	if f.Type != wire.MsgReject && f.Type != wire.MsgWelcome {
		fail("the room answered Hello with %s", f.Type)
		return res
	}
	if f.Type == wire.MsgReject {
		r, _ := wire.ParseReject(f.Payload)
		fail("the room refused the handshake: %s", r)
		return res
	}
	w, ok := DecodeWelcome(f.Payload)
	if !ok {
		fail("the Welcome is %d bytes and does not decode", len(f.Payload))
		return res
	}
	// spec 的字节**原样**喂给 sim（§6.4）。自己拼一份的那天，和服务端差
	// 一个字节的症状就是整局不同步。
	if err := in.Open(w.Spec, w.MapSeed, w.Content); err != nil {
		fail("%v", err)
		return res
	}
	if !send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReady}) {
		return res
	}

	log := map[uint32][]byte{}
	var tick uint32
	upto := int64(-1)
	moved, stopped := false, false

	for {
		f, err := c.Recv()
		if err != nil {
			fail("the connection died at tick %d: %v", tick, err)
			return res
		}
		switch f.Type {
		case wire.MsgConfirm:
			u, frames, err := DecodeConfirm(f.Payload)
			if err != nil {
				fail("%v", err)
				return res
			}
			for off := 0; off+InputFrameBytes <= len(frames); off += InputFrameBytes {
				b := frames[off : off+InputFrameBytes]
				at := binary.LittleEndian.Uint32(b)
				if at < tick {
					// 性质 3。`Confirm` 许诺过"tick <= upto 的集合已经终局"，
					// 所以一帧落在已经 step 过的 tick 上意味着那个许诺被撕毁了。
					fail("an authoritative frame is stamped for tick %d, which this "+
						"client already stepped (it is at %d)", at, tick)
					return res
				}
				if at < Delay {
					fail("an asap intent landed on tick %d, which is inside the "+
						"%d-tick delay window", at, Delay)
					return res
				}
				res.frames++
				log[at] = append(log[at], b...)
			}
			if int64(u) > upto {
				upto = int64(u)
			}
		case wire.MsgTurnHash:
			// 120 tick 里没有回合边界（`turn_ticks` 是 300），所以这条
			// 不该出现 —— 出现了就是一条比"哈希对不上"更该知道的事。
			at, _, _, err := DecodeHashReport(f.Payload)
			if err != nil {
				fail("%v", err)
				return res
			}
			fail("the room reported a turn boundary at tick %d in a %d-tick match",
				at, ticks)
			return res
		case wire.MsgBye:
			res.hash, res.tick = in.Hash(), tick
			return res
		case wire.MsgReject:
			r, _ := wire.ParseReject(f.Payload)
			fail("the room rejected a message at tick %d: %s", tick, r)
			return res
		default:
			fail("the room sent %s, which only a client sends", f.Type)
			return res
		}

		for int64(tick) <= upto {
			if _, err := in.Step(log[tick]); err != nil {
				fail("%v", err)
				return res
			}
			delete(log, tick)
			tick++
			if st := in.SimTick(); st != tick {
				fail("this client stepped %d ticks but sim says %d", tick, st)
				return res
			}
		}

		// 两条尽快意图，在两个不同的服务端 tick 上 —— 走两次 `stamp`。
		if !moved {
			moved = true
			if !asap(IntentMove, 1) {
				return res
			}
		} else if !stopped && tick >= ticks/2 {
			stopped = true
			// `Move` 是**持续状态**（按下发 ±1、松开发 0）。少了这一帧，
			// 虫子会一直走到这一局结束。
			if !asap(IntentMove, 0) {
				return res
			}
		}
	}
}

// TestCloseNamesTheSeatsThatNeverReported 跑一局**有一个席位从不自报**的对战。
//
// ## 它补的是哪个洞
//
// `Report` / `judge` 只数"报了的"：报错的是分叉，报对的是一致。一个从
// 头到尾不发的席位两边都不算 —— 它照样打完、照样收场、`diverged=0`，
// 而服务端对它那一份 sim 的全部了解就是零。C# 那条冒烟的变异
// （`no-hash-report`）就是绿的，原因正是这个。所以收场时要把账算出来：
// 每个席位判过几条自报、这一局该有几条，少报的席位指名道姓。
//
// 它**不是**分叉（`Diverged` 不变）：bot 不自报（`bot-seat` 没有那条路），
// 算进分叉的话每一局 bot 对战都是红的。它是一句"这个席位没被验过"。
func TestCloseNamesTheSeatsThatNeverReported(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	in := testInstance(t, mod, "silent-server")
	spec := GoldenSpec(sizes.GoldenSeed)
	content, err := in.DefaultContent()
	if err != nil {
		t.Fatalf("%v", err)
	}
	var lines []string
	logf := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	r, err := NewLockstepRoom(in, RoomConfig{
		RoomID: 1, Seats: 2, Spec: spec, MapSeed: sizes.GoldenMapSeed,
		Ticks: 1000, Content: content, Logf: logf,
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	if err := r.Open(core.RoomSpec{}); err != nil {
		t.Fatalf("%v", err)
	}
	for !r.over && r.tick < 1000 {
		if _, err := r.Step(); err != nil {
			t.Fatalf("at tick %d: %v", r.tick, err)
		}
	}
	turns := len(r.marks)
	if turns < 2 {
		t.Fatalf("a 1000-tick match with no input had only %d turn boundaries, want at least 2", turns)
	}
	// 席位 0 在每个边界上都报对了；席位 1 一言不发。
	for tick, m := range r.marks {
		if !r.Report(0, EncodeHashReport(tick, m.hash, m.segs)) {
			t.Errorf("the server rejected seat 0's correct report for tick %d", tick)
		}
	}
	if err := r.Close(); err != nil {
		t.Fatalf("%v", err)
	}

	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, fmt.Sprintf("room     1: seat 1 reported 0 of %d turn boundaries", turns)) {
		t.Errorf("Close did not name the seat that never reported:\n%s", joined)
	}
	if strings.Contains(joined, "seat 0 reported") {
		t.Errorf("Close named seat 0, which reported every boundary:\n%s", joined)
	}
	if n := r.Diverged(); n != 0 {
		t.Errorf("a silent seat counted as %d divergence(s); it is not one (bots never report)", n)
	}
}
