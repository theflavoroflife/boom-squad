package roomutil

// 结算上报的重试循环（`settle.go`）：最多 6 次，间隔 1、2、4、8、16 秒；apid 回了 200 或
// 4xx 就停，最后一次失败之后不再等。等待换成只记时间的假函数，六次失败一瞬间跑完。
// 真 roomd / battled 进程 + 替身 apid 的那几条（5xx 之后重试成功、4xx 不重试）在
// `hosts/matchd/settle_test.go`。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
)

const facts = "/v1/battle/settle?battle=b1&winner=1&tick=1640&hash=0xe6528f9e451d4512"

// newApid 起一个替身 apid：按 `codes` 的顺序回答（用完了重复最后一个），记下每次请求的
// 凭据和参数。
func newApid(t *testing.T, codes ...int) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Header.Get("Authorization")+" "+r.URL.RawQuery)
		n := len(reqs) - 1
		mu.Unlock()
		if n >= len(codes) {
			n = len(codes) - 1
		}
		http.Error(w, "answer", codes[n])
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reqs...)
	}
}

// recorder 是只记时间的等待。
func recorder(pauses *[]time.Duration) func(time.Duration) {
	return func(d time.Duration) { *pauses = append(*pauses, d) }
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func quiet(string, ...any) {}

func TestPostOutcomeGivesUpAfterSixFailures(t *testing.T) {
	srv, reqs := newApid(t, 503, 502, 500, 504, 503, 503)
	var pauses []time.Duration
	n := PostOutcome(quiet, "b1", srv.URL+facts, []byte{0x11}, core.BattleOutcome{Winner: 1}, recorder(&pauses))
	same(t, "attempts", n, 6)
	same(t, "requests", len(reqs()), 6)
	// 最后一次失败之后不再等：等了也没有下一次了。
	same(t, "pauses", pauses, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second})
	for _, r := range reqs() {
		same(t, "request", r, "Service 11 "+facts[len("/v1/battle/settle?"):])
	}
}

func TestPostOutcomeStopsAtTheFirstSuccess(t *testing.T) {
	srv, reqs := newApid(t, 503, 200, 200)
	var pauses []time.Duration
	n := PostOutcome(quiet, "b1", srv.URL+facts, []byte{0x11}, core.BattleOutcome{Winner: 1}, recorder(&pauses))
	same(t, "attempts", n, 2)
	same(t, "requests", len(reqs()), 2)
	same(t, "pauses", pauses, []time.Duration{time.Second})
}

func TestPostOutcomeDoesNotRetryARefusal(t *testing.T) {
	for _, code := range []int{400, 401, 404, 409} {
		srv, reqs := newApid(t, code)
		var pauses []time.Duration
		n := PostOutcome(quiet, "b1", srv.URL+facts, []byte{0x11}, core.BattleOutcome{Winner: 1}, recorder(&pauses))
		same(t, "attempts", n, 1)
		same(t, "requests", len(reqs()), 1)
		same(t, "pauses", len(pauses), 0)
	}
}

func TestPostOutcomeRetriesWhenApidIsUnreachable(t *testing.T) {
	srv, _ := newApid(t, 200)
	srv.Close()
	var pauses []time.Duration
	n := PostOutcome(quiet, "b1", srv.URL+facts, []byte{0x11}, core.BattleOutcome{Winner: 1}, recorder(&pauses))
	same(t, "attempts", n, 6)
	same(t, "pauses", len(pauses), 5)
}

// apid 收下请求却永远不答：一次尝试等过 `settleTimeout` 就算失败，退避之后照样重试到第六次 ——
// 不然这一个 goroutine（和 battled 里数着它的那一个收场）会卡到进程被杀。
func TestPostOutcomeGivesUpOnAnAnswerThatNeverComes(t *testing.T) {
	old := settleTimeout
	settleTimeout = 100 * time.Millisecond
	t.Cleanup(func() { settleTimeout = old })
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) }) // 先放开 handler，srv.Close 才回得来（cleanup 是后进的先跑）
	var pauses []time.Duration
	done := make(chan int, 1)
	go func() {
		done <- PostOutcome(quiet, "b1", srv.URL+facts, []byte{0x11}, core.BattleOutcome{Winner: 1}, recorder(&pauses))
	}()
	select {
	case n := <-done:
		same(t, "attempts", n, 6)
		same(t, "pauses", len(pauses), 5)
	case <-time.After(30 * time.Second):
		t.Fatal("PostOutcome is still waiting on an apid that never answers")
	}
}
