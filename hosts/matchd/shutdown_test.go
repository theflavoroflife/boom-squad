package main

// matchd 的收场（`shutdown.go`）：`POST /v1/shutdown` / SIGTERM 之后不再撮合新的局（新排队的、
// 还在等的都回 503），开着的 roomd 子进程打完、结算、自己退了之后 matchd 才以 0 退出；最多等
// `-shutdown-grace`，到点还没打完的局被杀（不结算）。要发信号的那条只在 Unix 上跑（`requireSignals`）。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// drainEnv 是一条最短的链：gated（-dev）+ matchd（roomd 子进程、bot 补位）。`exited` 收 matchd 的退出状态。
type drainEnv struct {
	c      *chain
	bin    map[string]string
	match  string // http://…
	token  string // matchd 的服务凭据（hex）
	cmd    *exec.Cmd
	exited chan error
}

// newDrainEnv 起这条链。`extra` 接在 matchd 的默认参数后面（收场的测试主要用 `-shutdown-grace`）。
func newDrainEnv(t *testing.T, extra ...string) *drainEnv {
	t.Helper()
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/health", http.StatusOK) // `-dev` 的 gated 也答探活（`db: none`）

	e := &drainEnv{c: c, bin: bin, match: "http://" + freePort(t)}
	// `buildHosts` 是给 `-battle` 那几条预备的（链路里没有 roomd）；这一条要一局一个 roomd 子进程。
	bin["roomd"] = filepath.Join(c.dir, "roomd"+c.exe)
	build := exec.Command("go", "build", "-o", bin["roomd"], "./hosts/roomd")
	build.Dir = simhost.RepoRoot()
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build roomd: %v\n%s", err, msg)
	}
	args := []string{"-dev", "-gate", gate, "-listen", host(e.match), "-ticket-key", key + ".pub",
		"-service-token", token,
		"-roomd", bin["roomd"], "-bot-seat", botSeatPath(), "-wasm", c.wasm, "-room-ports", portOf(freePort(t)),
		// 和闸表第 28 条同一套：1 秒后补位、不接管、480 Hz、最多 20,000 tick。
		"-fill-after", "1s", "-abandon-after", "0", "-hz", "480", "-ticks", "20000", "-bot-nodes", "900"}
	e.cmd, e.exited = c.startTracked(t, "matchd", bin["matchd"], append(args, extra...)...)
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	e.token = strings.TrimSpace(string(raw))
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, _ := e.queueAs("") // GET 才是 405；POST 空账号是 400 —— 反正能答就是起来了
		if code != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("matchd never answered:\n%s", e.c.log("matchd"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	return e
}

// queueAs 以 `account` 排一次队，回 matchd 的状态码和正文（连不上回 0）。
func (e *drainEnv) queueAs(account string) (int, string) {
	resp, err := http.Post(e.match+"/v1/queue?account="+account, "", nil)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// shutdown 发一次 `POST /v1/shutdown`；`authed` 决定带不带服务凭据。
func (e *drainEnv) shutdown(authed bool) (int, string) {
	req, _ := http.NewRequest(http.MethodPost, e.match+"/v1/shutdown", nil)
	if authed {
		req.Header.Set("Authorization", "Service "+e.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// status 问一次 `GET /v1/status`；`authed` 决定带不带服务凭据。
func (e *drainEnv) status(authed bool) (int, string) {
	req, _ := http.NewRequest(http.MethodGet, e.match+"/v1/status", nil)
	if authed {
		req.Header.Set("Authorization", "Service "+e.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// statusJSON 带凭据问一次，把答的 JSON 读出来（不是 200 就红）。
func (e *drainEnv) statusJSON(t *testing.T) map[string]any {
	t.Helper()
	code, body := e.status(true)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/status got %d %s, want 200", code, body)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("GET /v1/status answered %q, not JSON: %v", body, err)
	}
	return m
}

// play 让 roomcli 以 `account` 排队、把那一局打完；它的退出（nil = 正常打完）送进返回的通道。
func (e *drainEnv) play(account string) <-chan error {
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, e.bin["roomcli"], "-match", e.match, "-account", account, "-expect", "").
			CombinedOutput()
		if err != nil {
			err = fmt.Errorf("roomcli %s: %v\n%s", account, err, out)
		}
		done <- err
	}()
	return done
}

// startTracked 像 `start`，但把进程的退出状态送进返回的通道（收场的测试要等它），回它的 `Cmd`（发信号用）。
func (c *chain) startTracked(t *testing.T, name, bin string, args ...string) (*exec.Cmd, chan error) {
	t.Helper()
	log, err := os.Create(filepath.Join(c.dir, name+".log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start %s: %v", name, err)
	}
	exited := make(chan error, 1)
	gone := make(chan struct{}) // 进程收尸完毕 —— 清理等的是它（exited 里那一个值是给测试正文用的）
	go func() {
		exited <- cmd.Wait()
		close(gone)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-gone
		_ = log.Close()
	})
	return cmd, exited
}

func TestMatchdDrainsBeforeItExits(t *testing.T) {
	e := newDrainEnv(t)
	player := e.play("21")
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)

	if code, body := e.shutdown(false); code != http.StatusUnauthorized {
		t.Fatalf("POST /v1/shutdown without the service credential got %d %s, want 401", code, body)
	}
	code, body := e.shutdown(true)
	if code != http.StatusOK || !strings.Contains(body, `"rooms":1`) {
		t.Fatalf("POST /v1/shutdown got %d %s, want 200 and one running room", code, body)
	}
	if code, body := e.queueAs("22"); code != http.StatusServiceUnavailable {
		t.Fatalf("queueing after the shutdown began got %d %s, want 503", code, body)
	}

	// 开着的局照常打完：玩家正常退出，然后 matchd 才以 0 退出。
	select {
	case err := <-player:
		if err != nil {
			t.Fatalf("the match did not finish while matchd was draining:\n%s\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(150 * time.Second):
		t.Fatal("the player's match is still running")
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want 0:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after its last room closed:\n%s", e.c.log("matchd"))
	}
	out := e.c.log("matchd")
	began := strings.Index(out, "shutdown  POST /v1/shutdown: no new matches; 1 room(s) still running")
	closed := strings.Index(out, "match    room 1 closed: exit 0")
	bye := strings.Index(out, "shutdown  bye (POST /v1/shutdown)")
	if began < 0 || closed < began || bye < closed {
		t.Fatalf("matchd's log does not tell the story (shutdown at %d, room closed at %d, bye at %d):\n%s", began, closed, bye, out)
	}
}

// `GET /v1/status` 给编排器和手看：开着的局、在这个进程里等撮合结果的人数、是不是在收场、说的协议版本、
// 起了多久。凭据和 `/v1/shutdown` 同一条（没带 401）。
func TestMatchdStatusTellsWhatItIsDoing(t *testing.T) {
	// 短的宽限：收场开始之后那一局（只有 bot 在打）两秒就被收掉，matchd 退出，roomd 子进程跟着走 ——
	// Windows 不许删一个还在跑的 exe，TempDir 的清理要等它。
	e := newDrainEnv(t, "-shutdown-grace", "2s")
	if code, body := e.status(false); code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/status without the service credential got %d %s, want 401", code, body)
	}
	check := func(want map[string]any) {
		t.Helper()
		got := e.statusJSON(t)
		for k, w := range want {
			if got[k] != w {
				t.Fatalf("GET /v1/status says %s=%v, want %v (whole answer %v)", k, got[k], w, got)
			}
		}
		if sim, ok := got["sim_version"].(float64); !ok || sim != float64(worms.SimVersion) {
			t.Fatalf("GET /v1/status says sim_version=%v, want %d", got["sim_version"], worms.SimVersion)
		}
		if up, ok := got["uptime_s"].(float64); !ok || up < 0 || up > 60 {
			t.Fatalf("GET /v1/status says uptime_s=%v, want a few seconds", got["uptime_s"])
		}
	}
	check(map[string]any{"rooms": float64(0), "waiting": float64(0), "draining": false})

	// 一个人排队：在他被凑进一局之前（1 秒后才补位）状态里能看见他在等；开房之后局数是 1、等的没人了。
	queued := make(chan int, 1)
	go func() { code, _ := e.queueAs("21"); queued <- code }()
	deadline := time.Now().Add(10 * time.Second)
	for e.statusJSON(t)["waiting"] != float64(1) {
		if time.Now().After(deadline) {
			t.Fatal("a person in the queue never showed up in the status")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)
	<-queued // 排队的那一次 POST 在拿到座位时才返回
	check(map[string]any{"rooms": float64(1), "waiting": float64(0), "draining": false})

	if code, body := e.shutdown(true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s", code, body)
	}
	check(map[string]any{"draining": true})

	// 等它真的退了（宽限到点杀掉那一局之后），roomd 子进程才不在了。
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want 0:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after the shutdown:\n%s", e.c.log("matchd"))
	}
	if out := e.c.log("matchd"); !strings.Contains(out, "1 room(s) aborted") {
		t.Fatalf("matchd's log does not say it aborted the room:\n%s", out)
	}
}

// `GET /v1/health`：不查凭据的探活 —— 活着、起了多久、是不是在收场。`/v1/status` 要服务凭据、给编排器看细节；这个
// 给进程看护用（和 gated / apid / battled 的 `/v1/health` 同一个形状）。收场开始之后照常答，直到进程退出。
func TestMatchdHealthAnswersWithoutACredential(t *testing.T) {
	// 宽限 5 秒：收场中那一问要赶在那一局被收掉之前；之后 matchd 退出，roomd 子进程跟着走。
	e := newDrainEnv(t, "-shutdown-grace", "5s")
	health := func() (int, string) {
		resp, err := http.Get(e.match + "/v1/health")
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, body := health()
	if code != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"draining":false`) {
		t.Fatalf("GET /v1/health without a credential got %d %s, want 200 ok / draining false", code, body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("GET /v1/health is not JSON: %v (%s)", err, body)
	}
	if up, ok := got["uptime_s"].(float64); !ok || up < 0 || up > 60 {
		t.Fatalf("GET /v1/health says uptime_s=%v, want a few seconds", got["uptime_s"])
	}
	resp, err := http.Post(e.match+"/v1/health", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/health got %d, want 405", resp.StatusCode)
	}
	// 一个人排队、开了一局：没有局的时候 matchd 一收场就退，来不及问第二遍。
	queued := make(chan int, 1)
	go func() { code, _ := e.queueAs("31"); queued <- code }()
	deadline := time.Now().Add(10 * time.Second)
	for e.statusJSON(t)["waiting"] != float64(1) {
		if time.Now().After(deadline) {
			t.Fatal("a person in the queue never showed up in the status")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)
	<-queued
	if code, body := e.shutdown(true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s", code, body)
	}
	if code, body := health(); code != http.StatusOK || !strings.Contains(body, `"draining":true`) {
		t.Fatalf("GET /v1/health while draining got %d %s, want 200 with draining true", code, body)
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want 0:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after the shutdown:\n%s", e.c.log("matchd"))
	}
	if out := e.c.log("matchd"); !strings.Contains(out, "1 room(s) aborted") {
		t.Fatalf("matchd's log does not say it aborted the room:\n%s", out)
	}
}

func TestMatchdAbortsRoomsThatOutliveTheShutdownGrace(t *testing.T) {
	e := newDrainEnv(t, "-shutdown-grace", "1s")
	player := e.play("21")
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)
	if code, body := e.shutdown(true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s, want 200", code, body)
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want 0:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("matchd is stuck in shutdown: a room that outlives the grace is not killed:\n%s", e.c.log("matchd"))
	}
	if out := e.c.log("matchd"); !strings.Contains(out, "1 room(s) aborted") {
		t.Fatalf("matchd's log does not say it aborted the room:\n%s", out)
	}
	// 被叫停的那一局：玩家那边的连接断了，roomcli 以错误退出。
	select {
	case <-player:
	case <-time.After(30 * time.Second):
		t.Fatal("roomcli is still connected to a room matchd killed")
	}
}

// requireSignals：往子进程里发 SIGTERM 只有 Unix 做得到（Windows 的 `Process.Signal` 只认 Kill）。
func requireSignals(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send SIGTERM to a child process")
	}
}

func TestSIGTERMDrainsMatchdBeforeItExits(t *testing.T) {
	requireSignals(t)
	e := newDrainEnv(t)
	player := e.play("21")
	e.c.awaitLog(t, "matchd", `match\s+room 1 on `)
	if err := e.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("sending SIGTERM to matchd: %v\n%s", err, e.c.log("matchd"))
	}
	e.c.awaitLog(t, "matchd", `shutdown  signal: no new matches; 1 room\(s\) still running`)
	if code, body := e.queueAs("22"); code != http.StatusServiceUnavailable {
		t.Fatalf("queueing after SIGTERM got %d %s, want 503", code, body)
	}
	select {
	case err := <-player:
		if err != nil {
			t.Fatalf("the match did not finish while matchd was draining:\n%s\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(150 * time.Second):
		t.Fatal("the player's match is still running")
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want 0:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after its last room closed:\n%s", e.c.log("matchd"))
	}
	out := e.c.log("matchd")
	began := strings.Index(out, "shutdown  signal: no new matches")
	closed := strings.Index(out, "match    room 1 closed: exit 0")
	bye := strings.Index(out, "shutdown  bye (signal)")
	if began < 0 || closed < began || bye < closed {
		t.Fatalf("matchd's log does not tell the story (shutdown at %d, room closed at %d, bye at %d):\n%s", began, closed, bye, out)
	}
}
