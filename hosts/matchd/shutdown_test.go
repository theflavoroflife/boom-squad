package main

// matchd 的收场（`shutdown.go`）：`POST /v1/shutdown` / SIGTERM 之后不再撮合新的局（新排队的、
// 还在等的都回 503），开着的 roomd 子进程打完、结算、自己退了之后 matchd 才以 0 退出；最多等
// `-shutdown-grace`，到点还没打完的局被杀（不结算）。要发信号的那条只在 Unix 上跑（`requireSignals`）。

import (
	"context"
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
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)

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
