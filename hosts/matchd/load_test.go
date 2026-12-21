package main

// 按负载挑还看机器忙不忙：battled 在 `GET /v1/rooms` 里报自己进程的 CPU（千分比，`load`）。忙到同一个十分位才算
// 一样忙，这时才轮到房间数；没报的（连不上的除外）当成报了的里面最忙的那个 —— 不因为"不知道"占到便宜。
// gRPC 的 `ListRooms` 走的是 `optional int32 load`（2026-12-21 起）：没带这个字段就是没报。

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/battlepb"
)

// fakeBattle 是一个只会答 `GET /v1/rooms` 的 battle，正文写死。
func fakeBattle(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/rooms" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func pickOrder(t *testing.T, bodies ...string) []int {
	l := &launcher{service: []byte{0x11}}
	for _, b := range bodies {
		l.battles = append(l.battles, battleRef{addr: fakeBattle(t, b)})
	}
	return l.pickBattles()
}

// fakeGRPCBattle 是一个只会答 `ListRooms` 的 battle（gRPC 那条路）：房间号和 `load` 写死，
// `load` < 0 = 不带这个字段。
type fakeGRPCBattle struct {
	battlepb.UnimplementedBattleServer
	rooms []uint64
	load  int32
}

func (f *fakeGRPCBattle) ListRooms(context.Context, *battlepb.ListRoomsRequest) (*battlepb.ListRoomsResponse, error) {
	resp := &battlepb.ListRoomsResponse{Rooms: f.rooms}
	if f.load >= 0 {
		resp.Load = &f.load
	}
	return resp, nil
}

// fakeBattleGRPC 起一个真的 gRPC 服务端（本机端口），回一个 `-battle grpc://…` 用的 `battleRef`。
func fakeBattleGRPC(t *testing.T, rooms []uint64, load int32) battleRef {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	battlepb.RegisterBattleServer(srv, &fakeGRPCBattle{rooms: rooms, load: load})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return battleRef{addr: "grpc://" + lis.Addr().String(), rpc: battlepb.NewBattleClient(conn)}
}

// gRPC 那条路也看 `load`：两个 battle 开着的局一样多，闲的那个排前面。
func TestPickBattlesReadsTheLoadOverGRPC(t *testing.T) {
	l := &launcher{service: []byte{0x11}}
	l.battles = []battleRef{fakeBattleGRPC(t, []uint64{1}, 900), fakeBattleGRPC(t, []uint64{1}, 50)}
	got := l.pickBattles()
	if fmt.Sprint(got) != "[1 0]" {
		t.Errorf("over gRPC a machine 5%% busy should come before one 90%% busy: order %v, want [1 0]", got)
	}
}

// gRPC 那条路没带 `load` 的，和 HTTP 没报的一样算。
func TestPickBattlesTreatsAGRPCBattleWithoutALoadAsUnreported(t *testing.T) {
	l := &launcher{service: []byte{0x11}}
	l.battles = []battleRef{fakeBattleGRPC(t, []uint64{1, 2, 3, 4, 5}, -1), fakeBattleGRPC(t, []uint64{}, 100)}
	got := l.pickBattles()
	if fmt.Sprint(got) != "[1 0]" {
		t.Errorf("a gRPC battle that reports no load counts as the busiest: order %v, want [1 0]", got)
	}
}

func TestPickBattlesPutsTheBusyMachineLast(t *testing.T) {
	got := pickOrder(t, `{"rooms":[1],"load":900}`, `{"rooms":[1,2,3],"load":50}`)
	if fmt.Sprint(got) != "[1 0]" {
		t.Errorf("a machine with 3 idle rooms lost to one with 90%% busy: order %v, want [1 0]", got)
	}
}

func TestPickBattlesTreatsAnUnreportedLoadAsTheBusiestKnown(t *testing.T) {
	got := pickOrder(t, `{"rooms":[1,2,3,4,5],"load":100}`, `{"rooms":[]}`, `{"rooms":[],"load":500}`)
	// 没报的那个按五成算：排在一成的后面、和五成的一样忙（它 0 个房间，所以排在五成那个的前面）。
	if fmt.Sprint(got) != "[0 1 2]" {
		t.Errorf("unreported load should count as the busiest reported (five tenths here): order %v, want [0 1 2]", got)
	}
}

func TestPickBattlesIgnoresLoadDifferencesUnderATenth(t *testing.T) {
	got := pickOrder(t, `{"rooms":[1,2],"load":120}`, `{"rooms":[],"load":180}`)
	if fmt.Sprint(got) != "[1 0]" {
		t.Errorf("12%% vs 18%% busy is the same tenth: the emptier machine should win, order %v, want [1 0]", got)
	}
}

// 都没报的时候就是原来的规矩：开着的局少的在前。
func TestPickBattlesFallsBackToRoomsWithoutAnyLoad(t *testing.T) {
	got := pickOrder(t, `{"rooms":[1,2,3]}`, `{"rooms":[]}`)
	if fmt.Sprint(got) != "[1 0]" {
		t.Errorf("nobody reports a load: order %v, want [1 0]", got)
	}
}

// 一样忙、一样空的时候轮着开：从上一次答应的那个的后面开始（`postStart` 开成之后记的 `nextBattle`）。
// 几个真 battled 各自采样整机的 CPU，忙不忙是机器说了算 —— 轮转只在假 battle 上能定死地验。
func TestPickBattlesRotatesAmongEquallyIdleBattles(t *testing.T) {
	l := &launcher{service: []byte{0x11}}
	l.battles = []battleRef{
		{addr: fakeBattle(t, `{"rooms":[],"load":50}`)},
		{addr: fakeBattle(t, `{"rooms":[],"load":80}`)},
	}
	for i, want := range []string{"[0 1]", "[1 0]", "[0 1]"} {
		got := l.pickBattles()
		if s := fmt.Sprint(got); s != want {
			t.Fatalf("pick #%d gave %s, want %s (start after the battle that answered last)", i, s, want)
		}
		l.nextBattle.Store(int64(got[0] + 1))
	}
}

// 表里没人听的那个排在最后 —— 哪怕活着的那个又忙又有局；HTTP 和 gRPC 两条路的"连不上"都认得。
func TestPickBattlesPutsABattleThatDoesNotAnswerLast(t *testing.T) {
	l := &launcher{service: []byte{0x11}}
	l.battles = []battleRef{
		{addr: "http://127.0.0.1:1"},
		{addr: fakeBattle(t, `{"rooms":[3],"load":900}`)},
		{addr: "grpc://127.0.0.1:1"},
	}
	if got := fmt.Sprint(l.pickBattles()); got != "[1 0 2]" {
		t.Errorf("a battle that does not answer must come last: order %s, want [1 0 2]", got)
	}
}
