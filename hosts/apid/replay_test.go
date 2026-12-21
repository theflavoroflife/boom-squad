package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `GET /v1/replay?battle=ID`：带会话拿自己打过的那一局的录像（matchd / battled 收场时落在 `-record-dir` 的
// `<battle>.wrpl`，`sim-dev --replay` 放得出来）。不是自己的局和不认识的局回同一句 404（不给探测的人区分的
// 信号）；id 里不许有路径的东西；没配 `-record-dir` 的主机说清楚"这里不留录像"。
func TestReplayHandsOverOnesOwnRecording(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b1.wrpl"), []byte("REPLAY-BYTES"), 0o600); err != nil {
		t.Fatal(err)
	}
	serve := func(f *fakeEcon, records string) *httptest.Server {
		mux := http.NewServeMux()
		(&server{econ: f, who: fakeWho, records: records}).routes(mux)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	get := func(srv *httptest.Server, path, auth string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(body)
	}
	seats := map[string][]uint64{"b1": {5, 9}, "b3": {5}} // 每一局里坐了谁
	f := &fakeEcon{seats: seats}
	srv := serve(f, dir)

	resp, body := get(srv, "/v1/replay?battle=b1", session)
	if resp.StatusCode != http.StatusOK || body != "REPLAY-BYTES" {
		t.Fatalf("GET /v1/replay for my own battle: %d %q, want 200 and the file's bytes", resp.StatusCode, body)
	}
	if ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"); ct != "application/octet-stream" || cd != `attachment; filename="b1.wrpl"` {
		t.Fatalf("GET /v1/replay's headers are %q / %q, want octet-stream and the file's name", ct, cd)
	}
	if len(f.calls) != 1 || f.calls[0] != "BattlePlayers b1" {
		t.Fatalf("the economy was asked %v, want exactly BattlePlayers b1", f.calls)
	}

	if resp, body := get(srv, "/v1/replay?battle=b1", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %d %q, want 401", resp.StatusCode, body)
	}
	for _, bad := range []string{"/v1/replay", "/v1/replay?battle", "/v1/replay?battle=", "/v1/replay?battle=../x", "/v1/replay?battle=a%2Fb", "/v1/replay?battle=b1.wrpl"} {
		if resp, body := get(srv, bad, session); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s: %d %q, want 400", bad, resp.StatusCode, body)
		}
	}
	if resp, body := get(srv, "/v1/replay?battle=b2", session); resp.StatusCode != http.StatusNotFound || strings.TrimSpace(body) != "no such battle" {
		t.Fatalf("a battle nobody started: %d %q, want 404 no such battle", resp.StatusCode, body)
	}
	if resp, body := get(srv, "/v1/replay?battle=b1", stranger); resp.StatusCode != http.StatusNotFound || strings.TrimSpace(body) != "no such battle" {
		t.Fatalf("someone else's battle: %d %q, want the same 404 as a battle that does not exist", resp.StatusCode, body)
	}
	if resp, body := get(srv, "/v1/replay?battle=b3", session); resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "no replay") {
		t.Fatalf("a battle with no file: %d %q, want 404 no replay", resp.StatusCode, body)
	}
	if resp, body := get(serve(&fakeEcon{seats: seats}, ""), "/v1/replay?battle=b1", session); resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not kept") {
		t.Fatalf("a host that keeps no replays: %d %q, want 404 saying so", resp.StatusCode, body)
	}
}
