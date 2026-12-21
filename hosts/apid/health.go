package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// healthTimeout 是 `GET /v1/health` 等库答应 Ping 的时间：探活的那一边（编排器、负载均衡）等不起，
// 库卡住的时候要听到一个"不好"，不是一直没声音。和 gated 的同名变量是同一个意思。
var healthTimeout = 2 * time.Second

// health 是 `GET /v1/health`：探活 / 探就绪用 —— `{"ok":true|false,"db":"ok"|"down: …","uptime_s":N}`。
// 不查凭据：它只说进程活着、库连得上、起了多久，别的一概不说。库不答（或者 `healthTimeout` 之内没答）
// 回 503 —— 负载均衡据此停止把人送过来。
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()
	answer := map[string]any{"ok": true, "db": "ok", "uptime_s": int(time.Since(s.since).Seconds())}
	if err := s.econ.Ping(ctx); err != nil {
		answer["ok"], answer["db"] = false, "down: "+err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	if answer["ok"] == false {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(answer)
}
