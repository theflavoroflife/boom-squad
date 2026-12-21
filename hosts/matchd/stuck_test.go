package main

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 连上了却一直不说 `Ready` 的人（客户端握手之后卡住：还在读盘，或者只想占着席位）。等了一个 `-abandon-after`
// 同样把席位交给 bot（和没连进来的人同一条路）—— 但要先把他那条**还挂着的连接**收掉：接手的 bot 坐的是同一个
// 席位，不收掉的话它的 `Hello` 会撞上 `SeatTaken`，房间照样要陪他等满 ReadyTimeout 再作废。
//
// 补位比交接早（300 毫秒对 1 秒）：席位 1 先坐好，这样"没准备好"的只有席位 0 一个人。
func TestASeatThatConnectsButNeverSaysReadyIsHandedToABot(t *testing.T) {
	e := newDrainEnv(t, "-fill-after", "300ms", "-abandon-after", "1s", "-shutdown-grace", "2s")
	stuck := exec.Command(e.bin["roomcli"], "-match", e.match, "-account", "51", "-never-ready")
	if err := stuck.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stuck.Process.Kill(); _ = stuck.Wait() }()
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 joined from `)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 was not ready 1s after the room opened, handing it over`)
	// 卡住的那条连接被收掉，然后接手的 bot（开局前：不说快照、说 `Ready`）坐得下来 —— 在交接**之后**坐下。
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 was connected but never said Ready; its connection is dropped`)
	e.c.awaitLog(t, "matchd", `botworker seat 0: started .*\(pid \d+, resume=false\)`)
	e.c.awaitLog(t, "matchd", `(?s)handing it over.*seat 0 joined from `)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1 opened, 2 seats`)
	ml := e.c.log("matchd")
	if strings.Contains(ml, "Reject SeatTaken") {
		t.Fatalf("the bot taking over seat 0 was refused — the stuck connection still held the seat:\n%s", ml)
	}
	if strings.Contains(ml, "seat 1 was not ready") {
		t.Fatalf("matchd handed over seat 1, which was ready:\n%s", ml)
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
