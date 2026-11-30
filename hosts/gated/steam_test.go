package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeSteam 是一个假的 Steam Web API：按票回答。它也记下收到的参数，于是测试能断言
// gated 把 key / appid / identity 都带上了。
func fakeSteam(t *testing.T) (*httptest.Server, *[]map[string]string) {
	t.Helper()
	var seen []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISteamUserAuth/AuthenticateUserTicket/v1/" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		seen = append(seen, map[string]string{"key": q.Get("key"), "appid": q.Get("appid"),
			"identity": q.Get("identity"), "ticket": q.Get("ticket")})
		var body any
		switch q.Get("ticket") {
		case "abcd":
			body = map[string]any{"response": map[string]any{"params": map[string]any{
				"result": "OK", "steamid": "76561198000000001", "ownersteamid": "76561198000000001"}}}
		case "beef":
			body = map[string]any{"response": map[string]any{"params": map[string]any{
				"result": "OK", "steamid": "76561198000000002", "vacbanned": true}}}
		default:
			body = map[string]any{"response": map[string]any{"error": map[string]any{
				"errorcode": 101, "errordesc": "Invalid ticket"}}}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func steamAccounts(api string) *accounts {
	return &accounts{store: newMemStore(), steam: steamConfig{api: api, key: "SECRET-KEY",
		appID: "480", http: &http.Client{Timeout: 2 * time.Second}}}
}

func signinSteam(a *accounts, ticket string) (int, string) {
	rec := httptest.NewRecorder()
	a.signin(rec, httptest.NewRequest(http.MethodPost, "/v1/signin?platform=steam&ticket="+ticket, nil))
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body)
}

func TestSteamSignInGivesTheSamePlayerTwice(t *testing.T) {
	srv, seen := fakeSteam(t)
	a := steamAccounts(srv.URL)
	code, body := signinSteam(a, "abcd")
	if code != http.StatusOK || !strings.HasPrefix(body, "player 1\n") {
		t.Fatalf("first steam sign-in: %d %q", code, body)
	}
	code, body = signinSteam(a, "abcd")
	if code != http.StatusOK || !strings.HasPrefix(body, "player 1\n") {
		t.Fatalf("second steam sign-in of the same steamid: %d %q, want player 1 again", code, body)
	}
	got := (*seen)[0]
	if got["key"] != "SECRET-KEY" || got["appid"] != "480" || got["identity"] != steamIdentity {
		t.Errorf("gated asked steam with %v", got)
	}
}

func TestSteamRefusals(t *testing.T) {
	srv, _ := fakeSteam(t)
	a := steamAccounts(srv.URL)
	for _, c := range []struct {
		ticket string
		want   int
	}{
		{"dead", http.StatusUnauthorized}, // steam 说票不对
		{"beef", http.StatusForbidden},    // VAC 封了
		{"zz", http.StatusUnauthorized},   // 不是十六进制，不去问 steam
		{"", http.StatusUnauthorized},
	} {
		if code, body := signinSteam(a, c.ticket); code != c.want {
			t.Errorf("ticket %q: %d %q, want %d", c.ticket, code, body, c.want)
		}
	}
	off := &accounts{store: newMemStore()}
	if code, _ := signinSteam(off, "abcd"); code != http.StatusForbidden {
		t.Errorf("steam platform off: %d, want 403", code)
	}
}

// Steam 连不上的时候，回给客户端的话里**不许带着 key**（Go 的 HTTP 错误会带 URL，
// 而 URL 里有 key）。
func TestSteamUnreachableDoesNotLeakTheKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	dead := srv.URL
	srv.Close()
	a := steamAccounts(dead)
	code, body := signinSteam(a, "abcd")
	if code != http.StatusBadGateway {
		t.Errorf("unreachable steam: %d, want 502", code)
	}
	if strings.Contains(body, "SECRET-KEY") {
		t.Fatalf("the steam key leaked into the answer: %q", body)
	}
}
