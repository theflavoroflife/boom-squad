package main

// gRPC 那一面：和 HTTP 控制接口是同一套开房 / 收掉 / 列表（`proto/battle/v1/battle.proto`），
// 凭据还是 `Service <hex>`，走 metadata。

import (
	"context"
	"fmt"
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
