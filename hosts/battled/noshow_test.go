package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// 排到了席位却不来的人，battled 开的房间也一样：房间开了一个 `abandon_after` 还没准备好的席位交给 bot，
// 这个 bot **不带 `--resume`**（坐下、说 `Ready`，局照常开）—— 和开局之后断开的接手走同一个回调、不同的
// `started`（`core/host.go` 的 `waitReady`）。matchd 那边的同一条：`hosts/matchd/noshow_test.go`。
func TestASeatThatNeverShowsIsHandedToABotThatSaysReady(t *testing.T) {
	requireBots(t)
	b := newTestBattle(t, "-bot-seat", botSeatPath(), "-hz", "480", "-shutdown-grace", "2s")
	b.start(t, `{"room":7,"seats":2,"ticks":20000,"abandon_after":"1s","bots":[{"seat":0},{"seat":1,"fill":true}]}`)
	awaitLog(t, b, "seat 0 was not ready 1s after the room opened, handing it over")
	awaitLog(t, b, "room     7: seat 0 joined from")
	awaitLog(t, b, "opened, 2 seats")
	out := b.output()
	if !regexp.MustCompile(`botworker seat 0: started .*\((pid )?\d+, resume=false\)`).MatchString(out) {
		t.Fatalf("the bot that took seat 0 before the match started is not a fresh one (resume=false):\n%s", out)
	}
	if strings.Contains(out, "seat 1 was not ready") {
		t.Fatalf("seat 1, which was ready, was handed over too:\n%s", out)
	}
	if code, o := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, o, out)
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want nil:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after the shutdown:\n%s", b.output())
	}
}
