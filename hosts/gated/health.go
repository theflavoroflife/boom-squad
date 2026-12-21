package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// healthTimeout 是 `GET /v1/health` 等库答应 Ping 的时间：探活的那一边（编排器、负载均衡）几十秒等不起，
// 库卡住的时候要听到一个"不好"，不是一直没声音。
var healthTimeout = 2 * time.Second

// health 是 `GET /v1/health`：探活 / 探就绪用 —— `{"ok":bool,"db":"ok"|"none"|"down: …","uptime_s":N}`。
// 不查凭据：它只说进程活着、库连得上、起了多久，别的一概不说。`store` 是 nil（`-dev`，没有库）时 `db` 是 `none`。
// 库不答（或者 `healthTimeout` 之内没答）回 503 —— 负载均衡据此停止把人送过来。
func health(store healthChecker, since time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		answer := map[string]any{"ok": true, "db": "none", "uptime_s": int(time.Since(since).Seconds())}
		if store != nil {
			ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
			defer cancel()
			if err := store.Ping(ctx); err != nil {
				answer["ok"], answer["db"] = false, "down: "+err.Error()
			} else {
				answer["db"] = "ok"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if answer["ok"] == false {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}
}

// healthChecker 是 `health` 要库做的唯一一件事（`Store` 的子集，测试换成一个连不上的）。
type healthChecker interface {
	Ping(ctx context.Context) error
}
