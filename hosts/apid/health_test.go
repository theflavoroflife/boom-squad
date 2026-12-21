package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// `GET /v1/health`：探活 / 探就绪用 —— 进程活着、库连得上、起了多久；库不答就 503，而且不许跟着一起等。
// 不查凭据：它只说这三样，别的一概不说。
func TestHealthSaysWhetherTheEconomyAnswers(t *testing.T) {
	ask := func(f *fakeEcon) (int, map[string]any) {
		t.Helper()
		mux := http.NewServeMux()
		(&server{econ: f, since: time.Now().Add(-3 * time.Second)}).routes(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("GET /v1/health answered %q, not JSON: %v", rec.Body.String(), err)
		}
		return rec.Code, m
	}

	code, m := ask(&fakeEcon{})
	if code != http.StatusOK || m["ok"] != true || m["db"] != "ok" {
		t.Fatalf("GET /v1/health got %d %v, want 200 ok:true db:ok", code, m)
	}
	if up, _ := m["uptime_s"].(float64); up < 2 || up > 5 {
		t.Fatalf("GET /v1/health says uptime_s=%v, want about 3", m["uptime_s"])
	}

	code, m = ask(&fakeEcon{err: errors.New("connection refused")})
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
	code, m = ask(&fakeEcon{pingDelay: 10 * time.Second})
	if code != http.StatusServiceUnavailable || m["ok"] != false {
		t.Fatalf("a store that never answers: GET /v1/health got %d %v, want 503 ok:false", code, m)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("a store that never answers: GET /v1/health took %s, it must give up after %s", took, healthTimeout)
	}

	mux := http.NewServeMux()
	(&server{econ: &fakeEcon{}}).routes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/health got %d, want 405", rec.Code)
	}
}
