package main

// gRPC 那一面：和 HTTP 控制接口是同一套开房 / 收掉 / 列表（`proto/battle/v1/battle.proto`），
// 凭据还是 `Service <hex>`，走 metadata。

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/battlepb"
)

func (b *testBattle) client(t *testing.T) battlepb.BattleClient {
	t.Helper()
	conn, err := grpc.NewClient(b.grpc, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return battlepb.NewBattleClient(conn)
}

// rpcRooms 等到开着的房间号正好是 `want`（或者超时）。
func (b *testBattle) rpcRooms(t *testing.T, c battlepb.BattleClient, ctx context.Context, want ...uint64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := c.ListRooms(ctx, &battlepb.ListRoomsRequest{})
		if err != nil {
			t.Fatalf("ListRooms: %v\n%s", err, b.output())
		}
		if fmt.Sprint(got.Rooms) == fmt.Sprint(want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("open rooms = %v, want %v\n%s", got.Rooms, want, b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTheControlPlaneSpeaksGRPC(t *testing.T) {
	b := newTestBattle(t)
	c := b.client(t)
	ctx := context.Background()

	// 没有凭据：Unauthenticated（HTTP 那边是 401）。三个方法各自都要问。
	if _, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 5, Seats: 1, Ticks: 60}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("StartBattle without a credential gave %v, want Unauthenticated", err)
	}
	if _, err := c.AbortBattle(ctx, &battlepb.AbortBattleRequest{Room: 5}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("AbortBattle without a credential gave %v, want Unauthenticated", err)
	}
	if _, err := c.ListRooms(ctx, &battlepb.ListRoomsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("ListRooms without a credential gave %v, want Unauthenticated", err)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Service "+b.token)
	b.rpcRooms(t, c, ctx)

	// ListRooms 也说这台机器多忙（千分比，和 HTTP `GET /v1/rooms` 的 `load` 是同一个数）：matchd 几个
	// battle 挑一个的时候看它，gRPC 那条路原来不带，没报的会被当成最忙的。
	if rooms, err := c.ListRooms(ctx, &battlepb.ListRoomsRequest{}); err != nil || rooms.Load == nil {
		t.Fatalf("ListRooms over gRPC does not say how busy the machine is (%v):\n%s", err, b.output())
	} else if *rooms.Load < 0 || *rooms.Load > 1000 {
		t.Fatalf("ListRooms over gRPC says %d‰ busy, want 0..1000", *rooms.Load)
	}

	// 开一个房间：回的地址是它唯一的游戏入口。
	got, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 7, Seats: 2, Ticks: 300, AbandonAfter: "0"})
	if err != nil {
		t.Fatalf("StartBattle: %v\n%s", err, b.output())
	}
	if got.Addr != b.game {
		t.Fatalf("StartBattle answered addr %q, want the game port %q", got.Addr, b.game)
	}
	b.rpcRooms(t, c, ctx, 7)
	if r := b.probeRoom(t, 8); r != wire.RejectNoSuchRoom {
		t.Fatalf("a Hello for the unopened room 8 was rejected as %s, want NoSuchRoom", r)
	}

	// 正文有毛病 → InvalidArgument；同一个号再开 → AlreadyExists。
	if _, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 8, Seats: 0}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("StartBattle with seats 0 gave %v, want InvalidArgument", err)
	}
	if _, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 7, Seats: 2, Ticks: 300}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("StartBattle for the open room 7 gave %v, want AlreadyExists", err)
	}
	// 没开的房间收不掉：不是错，只是 aborted=false。
	if ab, err := c.AbortBattle(ctx, &battlepb.AbortBattleRequest{Room: 9}); err != nil || ab.Aborted {
		t.Fatalf("AbortBattle for a room that is not open: %v aborted=%v, want no error and aborted=false", err, ab.GetAborted())
	}

	ab, err := c.AbortBattle(ctx, &battlepb.AbortBattleRequest{Room: 7})
	if err != nil || !ab.Aborted {
		t.Fatalf("AbortBattle room 7: %v aborted=%v, want aborted", err, ab.GetAborted())
	}
	b.rpcRooms(t, c, ctx)
}

// 收场中的 battle 在 gRPC 这边也一样：StartBattle 是 Unavailable（matchd 当它连不上，换
// 下一个），ListRooms / AbortBattle 照常；最后一个局收掉，进程以 0 退出。
func TestABattleThatIsDrainingRefusesStartBattleOverGRPC(t *testing.T) {
	b := newTestBattle(t)
	c := b.client(t)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Service "+b.token)
	if _, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 7, Seats: 1, Ticks: 300}); err != nil {
		t.Fatalf("StartBattle: %v\n%s", err, b.output())
	}
	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	if _, err := c.StartBattle(ctx, &battlepb.StartBattleRequest{Room: 8, Seats: 1, Ticks: 300}); status.Code(err) != codes.Unavailable {
		t.Fatalf("StartBattle on a draining battle gave %v, want Unavailable\n%s", err, b.output())
	}
	if got, err := c.ListRooms(ctx, &battlepb.ListRoomsRequest{}); err != nil || fmt.Sprint(got.Rooms) != "[7]" {
		t.Fatalf("ListRooms on a draining battle: %v %v, want [7]", err, got.GetRooms())
	}
	ab, err := c.AbortBattle(ctx, &battlepb.AbortBattleRequest{Room: 7})
	if err != nil || !ab.Aborted {
		t.Fatalf("AbortBattle room 7 while draining: %v aborted=%v, want aborted", err, ab.GetAborted())
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after its last room was aborted:\n%s", b.output())
	}
}

// 收场时 gRPC 这边要等手上的请求答完再关：一条正在处理的 RPC 不许被掐成 `Unavailable EOF`。
//
// 第 62 次 CI 运行红在上一条测试的 `AbortBattle` 上：它叫停的是最后一个局，局的 OnDone 让 `drain`
// 立刻返回，`gs.Stop()` 抢在那条 RPC 的回包写出去之前把连接掐了（Ubuntu 上跑得快才撞得上）。
// 这一条把那个窗口做成确定的：处理函数卡住不回，`stopGRPC` 不许在它回话之前返回。
func TestGRPCStopLetsAnInFlightRPCFinish(t *testing.T) {
	gs := grpc.NewServer()
	held := &heldListRooms{entered: make(chan struct{}), release: make(chan struct{})}
	battlepb.RegisterBattleServer(gs, held)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tn := &trackedListener{Listener: ln, conns: map[net.Conn]struct{}{}}
	go func() { _ = gs.Serve(tn) }()
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := battlepb.NewBattleClient(conn)

	type answer struct {
		rooms []uint64
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		r, err := c.ListRooms(context.Background(), &battlepb.ListRoomsRequest{})
		got <- answer{rooms: r.GetRooms(), err: err}
	}()
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("ListRooms never reached its handler")
	}

	stopped := make(chan struct{})
	go func() {
		stopGRPC(gs, tn)
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stopGRPC returned while an RPC was still being handled — its answer would be cut off")
	case <-time.After(300 * time.Millisecond):
	}
	close(held.release)
	select {
	case a := <-got:
		if a.err != nil || fmt.Sprint(a.rooms) != "[7]" {
			t.Fatalf("the in-flight RPC got %v %v, want [7] and no error", a.rooms, a.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight RPC never got its answer")
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stopGRPC did not return after the RPC was answered")
	}
}

// 5 秒兜底：一个永远不回的处理函数不许拦住进程退出 —— 到点硬停，客户端那边是一次失败，不是永远挂着。
func TestGRPCStopGivesUpOnAnRPCThatNeverAnswers(t *testing.T) {
	gs := grpc.NewServer()
	held := &heldListRooms{entered: make(chan struct{}), release: make(chan struct{})}
	battlepb.RegisterBattleServer(gs, held)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tn := &trackedListener{Listener: ln, conns: map[net.Conn]struct{}{}}
	go func() { _ = gs.Serve(tn) }()
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := battlepb.NewBattleClient(conn)
	got := make(chan error, 1)
	go func() {
		_, err := c.ListRooms(context.Background(), &battlepb.ListRoomsRequest{})
		got <- err
	}()
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("ListRooms never reached its handler")
	}

	stopped := make(chan struct{})
	go func() {
		stopGRPCWithin(gs, tn, 200*time.Millisecond)
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stopGRPC did not give up on an RPC that never answers")
	}
	select {
	case err := <-got:
		if err == nil {
			t.Fatal("the RPC that never answered came back without an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the RPC that never answered is still hanging after stop")
	}
}

// 客户端先挂断、处理函数还没回：GracefulStop 没有连接可等，直接握着服务器的锁等处理函数回来；
// 这时硬停到点照样要回 —— 不能再去拿那把锁（第 71 次 CI 运行红在这里，见 stopGRPCWithin）。
func TestGRPCStopGivesUpAfterTheClientHungUp(t *testing.T) {
	gs := grpc.NewServer()
	held := &heldListRooms{entered: make(chan struct{}), release: make(chan struct{})}
	battlepb.RegisterBattleServer(gs, held)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tn := &trackedListener{Listener: ln, conns: map[net.Conn]struct{}{}}
	go func() { _ = gs.Serve(tn) }()
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	c := battlepb.NewBattleClient(conn)
	go func() { _, _ = c.ListRooms(context.Background(), &battlepb.ListRoomsRequest{}) }()
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("ListRooms never reached its handler")
	}
	conn.Close()

	stopped := make(chan struct{})
	go func() {
		stopGRPCWithin(gs, tn, 200*time.Millisecond)
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stopGRPC did not give up after the client hung up")
	}
	close(held.release)
}

// heldListRooms 的 ListRooms 等到 `release` 才回话；`entered` 在它被调到时关上。
type heldListRooms struct {
	battlepb.UnimplementedBattleServer
	entered chan struct{}
	release chan struct{}
}

func (h *heldListRooms) ListRooms(context.Context, *battlepb.ListRoomsRequest) (*battlepb.ListRoomsResponse, error) {
	close(h.entered)
	<-h.release
	return &battlepb.ListRoomsResponse{Rooms: []uint64{7}}, nil
}
