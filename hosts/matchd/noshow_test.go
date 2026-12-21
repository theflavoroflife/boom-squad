package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// 排到了席位却不连进来的人（排完队客户端就崩了）：等了一个 `-abandon-after` 就把他的席位交给 bot，和开局之后
// 断开一样（同一个回调、同一张 bot 票）—— 另外已经坐下的人不用陪他等满 ReadyTimeout（两分钟）、再看着这一局作废。
// `-abandon-after 0` 的房间不变：没人来就一直等到 ReadyTimeout。
func TestAQueuedPlayerWhoNeverComesIsReplacedByABot(t *testing.T) {
	e := newDrainEnv(t, "-abandon-after", "1s", "-shutdown-grace", "2s")
	if code, out := e.queueAs("31"); code != http.StatusOK {
		t.Fatalf("queueing got %d %s", code, out)
	}
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 was not ready 1s after the room opened, handing it over`)
	// 这一局还没开局：接手的 bot 得像新玩家一样说 `Ready`，不是等一份不存在的快照。
	e.c.awaitLog(t, "matchd", `botworker seat 0: started .*\(pid \d+, resume=false\)`)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 joined from `)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 1 joined from `)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1 opened, 2 seats`)
	// 已经坐好的席位不动：只有没来的那一个被交出去。
	if strings.Contains(e.c.log("matchd"), "seat 1 was not ready") {
		t.Fatalf("matchd handed over seat 1, which was ready:\n%s", e.c.log("matchd"))
	}
	if code, out := e.shutdown(true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s", code, out)
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want nil:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after the shutdown:\n%s", e.c.log("matchd"))
	}
}
