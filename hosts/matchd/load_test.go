package main

// 按负载挑还看机器忙不忙：battled 在 `GET /v1/rooms` 里报自己进程的 CPU（千分比，`load`）。忙到同一个十分位才算
// 一样忙，这时才轮到房间数；没报的（gRPC 的 `ListRooms` 还没有这个字段、连不上的除外）当成报了的里面最忙的那个 ——
// 不因为"不知道"占到便宜。

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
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
