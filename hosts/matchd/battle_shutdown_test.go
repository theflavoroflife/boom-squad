package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
)

// matchd 的收场不等、也不碰 `-battle` 开出去的局：它们在 battle 进程里，不是 matchd 的子进程（没有那根一退就
// SIGPIPE 的管子），那边有自己的收场。所以 matchd 退了之后，battled 里正在打的那一局照常打完、照常落录像。
// 这里让一个 roomcli 真去打这一局（另一个人席位是 bot），他一坐下就叫 matchd 收场：这一局要照常打完、客户端全绿退出、
// 结算进库、录像落盘。只在设了 `PG_TEST_URL` 时跑（CI，本机 `scripts/pg-local.sh`）。
func TestMatchdLeavingDoesNotTouchARoomBattledIsRunning(t *testing.T) {
	db := pgschema.TestURL(t)
	c, bin := buildHosts(t)
	key, tokenFile := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(raw))
	c.gated = "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-db", db, "-allow-dev-signin", "-service-token", tokenFile, "-key", key,
		"-listen", host(c.gated))
	waitHTTP(t, c.gated+"/v1/whoami", http.StatusUnauthorized)
	// 带 -api：matchd 让 battled 录下每一局、打完向 apid 结算 —— 要看的就是这两件在 matchd 退了之后照常发生。
	c.api = "http://" + freePort(t)
	records := filepath.Join(c.dir, "records")
	c.start(t, "apid", bin["apid"], "-db", db, "-gate", c.gated, "-service-token", tokenFile, "-listen", host(c.api),
		"-record-dir", records)
	waitHTTP(t, c.api+"/v1/wallet", http.StatusUnauthorized)
	bp := startBattled(t, c, bin, "battled", key, tokenFile, "-record-dir", records, "-shutdown-grace", "120s")
	match := "http://" + freePort(t)
	_, exited := c.startTracked(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api,
		"-service-token", tokenFile, "-gate", c.gated, "-ticket-key", key+".pub", "-listen", host(match),
		"-fill-after", "1s", "-abandon-after", "15s", "-ticks", "6000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin["roomcli"], "-wasm", c.wasm, "-match", match, "-gate", c.gated,
			"-signin", "alice-"+strconv.FormatInt(time.Now().UnixNano(), 36), "-expect", "").CombinedOutput()
		done <- result{string(out), err}
	}()
	c.awaitLog(t, "battled", `room\s+1: seat 0 joined`)
	c.awaitLog(t, "battled", `room\s+1: seat 1 joined`)

	// matchd 收场：没有 roomd 子进程，所以立刻以 0 退出。
	req, _ := http.NewRequest(http.MethodPost, match+"/v1/shutdown", nil)
	req.Header.Set("Authorization", "Service "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/shutdown: %v\n%s", err, c.log("matchd"))
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"rooms":0`) {
		t.Fatalf("POST /v1/shutdown got %s %s, want 200 and rooms 0 (the room is battled's)", resp.Status, body)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want nil:\n%s", err, c.log("matchd"))
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("matchd did not exit after the shutdown although it has no roomd children:\n%s", c.log("matchd"))
	}

	// 局还在 battled 里打着：客户端把这一局打完、全绿退出，battled 自己收场、落录像、向 apid 结算。
	rooms := func() []float64 {
		req, _ := http.NewRequest(http.MethodGet, "http://"+bp.control+"/v1/rooms", nil)
		req.Header.Set("Authorization", "Service "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /v1/rooms: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Rooms []float64 `json:"rooms"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("GET /v1/rooms: %v", err)
		}
		return out.Rooms
	}
	if got := rooms(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("right after matchd left, battled's rooms are %v, want [1]:\n%s", got, c.log("battled"))
	}
	var r result
	select {
	case r = <-done:
	case <-time.After(120 * time.Second):
		t.Fatalf("roomcli did not finish after matchd left:\n%s", c.log("battled"))
	}
	if r.err != nil {
		t.Fatalf("roomcli: %v\n%s\n%s", r.err, r.out, c.log("battled"))
	}
	if fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=\d+ rejects=(\d+)`).
		FindStringSubmatch(r.out); fin == nil || fin[5] != "0" {
		t.Fatalf("roomcli did not finish the match cleanly:\n%s", r.out)
	}
	c.awaitLog(t, "battled", `room 1 ended, winner=-?\d+ hash=0x[0-9a-f]+`)
	if got := rooms(); len(got) != 0 {
		t.Fatalf("after the room ended battled still lists %v", got)
	}
	// 结算也照常：battled 向 apid 报、apid 收下（那一行只在 apid 答了之后才打），录像落在同一个目录。
	c.awaitLog(t, "battled", `settle\s+\S+: settled \(winner seat -?\d+\)`)
	battle := regexp.MustCompile(`settle\s+(\S+): settled`).FindStringSubmatch(c.log("battled"))
	if battle == nil {
		t.Fatalf("no settled line in battled's log:\n%s", c.log("battled"))
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(records, battle[1]+".wrpl")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled did not record %s after matchd left:\n%s", battle[1], c.log("battled"))
		}
	}
	if strings.Contains(c.log("battled"), "aborted") {
		t.Fatalf("battled aborted the room when matchd left:\n%s", c.log("battled"))
	}
}
