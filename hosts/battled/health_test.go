package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// `GET /v1/health`：不查凭据的探活 —— 活着、起了多久、是不是在收场。`/v1/rooms` 要服务凭据、给撮合器看；
// 这个给进程看护用（和 gated / apid 的 `/v1/health` 同一个形状）。收场开始之后照常答，直到进程退出。
func TestHealthAnswersWithoutACredential(t *testing.T) {
	b := newTestBattle(t)
	code, out := b.call(t, http.MethodGet, "/v1/health", "", false)
	if code != http.StatusOK || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"draining":false`) ||
		!regexp.MustCompile(`"uptime_s":\d+`).MatchString(out) {
		t.Fatalf("GET /v1/health without a credential: %d %s, want 200 ok / uptime_s / draining false", code, out)
	}
	if code, out := b.call(t, http.MethodPost, "/v1/health", "", false); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/health: %d %s, want 405", code, out)
	}
	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	if code, out := b.call(t, http.MethodGet, "/v1/health", "", false); code != http.StatusOK || !strings.Contains(out, `"draining":true`) {
		t.Fatalf("GET /v1/health while draining: %d %s, want 200 with draining true", code, out)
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
