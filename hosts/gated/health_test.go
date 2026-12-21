package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// downStore 是一个连不上的库：`Ping` 回 `err`；`delay` 大于 0 的话先把它拖满（探活不许跟着它一起挂）。
type downStore struct {
	Store
	err   error
	delay time.Duration
}

func (d *downStore) Ping(ctx context.Context) error {
	if d.delay > 0 {
		select {
		case <-time.After(d.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return d.err
}

// `GET /v1/health`：探活 / 探就绪用 —— 进程活着、库连得上、起了多久；库不答就 503，而且不许跟着一起等。
func TestHealthSaysWhetherTheStoreAnswers(t *testing.T) {
	ask := func(h http.HandlerFunc) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("GET /v1/health answered %q, not JSON: %v", rec.Body.String(), err)
		}
		return rec.Code, m
	}
	since := time.Now().Add(-3 * time.Second)

	for name, store := range stores(t) {
		code, m := ask(health(store, since))
		if code != http.StatusOK || m["ok"] != true || m["db"] != "ok" {
			t.Fatalf("%s store: GET /v1/health got %d %v, want 200 ok:true db:ok", name, code, m)
		}
		if up, _ := m["uptime_s"].(float64); up < 2 || up > 5 {
			t.Fatalf("%s store: GET /v1/health says uptime_s=%v, want about 3", name, m["uptime_s"])
		}
	}

	code, m := ask(health(nil, since)) // -dev：没有库
	if code != http.StatusOK || m["ok"] != true || m["db"] != "none" {
		t.Fatalf("without a store GET /v1/health got %d %v, want 200 ok:true db:none", code, m)
	}

	code, m = ask(health(&downStore{err: errors.New("connection refused")}, since))
	if code != http.StatusServiceUnavailable || m["ok"] != false {
		t.Fatalf("a store that is down: GET /v1/health got %d %v, want 503 ok:false", code, m)
	}
	if db, _ := m["db"].(string); db != "down: connection refused" {
		t.Fatalf("a store that is down: GET /v1/health says db=%v, want down: connection refused", m["db"])
	}

	old := healthTimeout
	healthTimeout = 150 * time.Millisecond
	t.Cleanup(func() { healthTimeout = old })
	began := time.Now()
	code, m = ask(health(&downStore{delay: 10 * time.Second}, since))
	if code != http.StatusServiceUnavailable || m["ok"] != false {
		t.Fatalf("a store that never answers: GET /v1/health got %d %v, want 503 ok:false", code, m)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("a store that never answers: GET /v1/health took %s, it must give up after %s", took, healthTimeout)
	}

	rec := httptest.NewRecorder()
	health(newMemStore(), since)(rec, httptest.NewRequest(http.MethodPost, "/v1/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/health got %d, want 405", rec.Code)
	}
}
