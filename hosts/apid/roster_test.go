package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// `GET /v1/battle/roster?battle=ID`：带会话拿自己那一局的席位表 —— 每个席位坐的是谁（0 = bot）、开局那刻
// 戴着什么（一行一个席位：`<席位> <账号> <id,id… 或 ->`）。客户端排到队之后、握手之前问它，对手的帽子
// 就有得画。不是自己的局和不认识的局回同一句 404（和录像接口同一个规矩）；老的局（没有这一列）每个席位都是 `-`。
func TestBattleRosterListsTheSeats(t *testing.T) {
	serve := func(f *fakeEcon) *httptest.Server {
		mux := http.NewServeMux()
		(&server{econ: f, who: fakeWho}).routes(mux)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	get := func(srv *httptest.Server, path, auth string) (int, string) {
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
		return resp.StatusCode, string(body)
	}
	f := &fakeEcon{seats: map[string][]uint64{"b1": {5, 0, 9}, "old": {5, 8}},
		worn: map[string][]string{"b1": {"hat_party:grave_cross", "", "skin_gold"}}}
	srv := serve(f)

	if code, body := get(srv, "/v1/battle/roster?battle=b1", session); code != 200 ||
		body != "0 5 hat_party,grave_cross\n1 0 -\n2 9 skin_gold\n" {
		t.Fatalf("GET /v1/battle/roster for my own battle: %d %q", code, body)
	}
	if code, body := get(srv, "/v1/battle/roster?battle=old", session); code != 200 || body != "0 5 -\n1 8 -\n" {
		t.Fatalf("a battle from before the column: %d %q, want every seat with -", code, body)
	}
	if code, body := get(srv, "/v1/battle/roster?battle=b1", stranger); code != 404 || body != "no such battle\n" {
		t.Fatalf("someone who was not in it: %d %q, want 404 no such battle", code, body)
	}
	if strings.Join(f.calls, "\n") != "BattleRoster b1\nBattleRoster old\nBattleRoster b1" {
		t.Fatalf("the economy was asked %q", f.calls)
	}
}
