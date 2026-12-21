package main

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 开局之后掉线的人：断开满一个 `-abandon-after`，席位交给 bot。这次 bot 是**接手**（`resume=true`：等一份
// 快照、不说 `Ready`），和开局之前没来的那一个（`noshow_test.go`）走同一个回调、不同的 `started`。
func TestAPlayerWhoLeavesMidMatchIsHandedToABot(t *testing.T) {
	e := newDrainEnv(t, "-abandon-after", "1s", "-shutdown-grace", "2s")
	player := exec.Command(e.bin["roomcli"], "-match", e.match, "-account", "41", "-expect", "")
	if err := player.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = player.Process.Kill(); _ = player.Wait() }()
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1 opened, 2 seats`)
	if err := player.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 abandoned at tick \d+ \(gone for 1s\), handing it over`)
	e.c.awaitLog(t, "matchd", `botworker seat 0: started .*\(pid \d+, resume=true\)`)
	e.c.awaitLog(t, "matchd", `room 1\s+\| \S+\s+room\s+1: seat 0 resumed at tick \d+`)
	// 开局之后没有"没准备好"这一说：另外那个席位一直坐着，不动。
	if strings.Contains(e.c.log("matchd"), "was not ready") {
		t.Fatalf("matchd handed a seat over as if the match had not started:\n%s", e.c.log("matchd"))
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
