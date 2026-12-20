package main

// botworker 的端到端：battled **没有** -bot-seat，bot 任务进了队列；botworker 从队列
// 里拿到两条、拉起两个 bot、在它们起来之后认领；两个 bot 把一局打完，结算报到了
// 替身 apid；队列里没有剩下没认领的任务。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// build 编一个宿主程序到 `dir`。
func build(t *testing.T, dir, name string) string {
	t.Helper()
	bin := filepath.Join(dir, name+exeSuffix())
	cmd := exec.Command("go", "build", "-o", bin, "./hosts/"+name)
	cmd.Dir = simhost.RepoRoot()
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", name, err, msg)
	}
	return bin
}

// proc 是一个起着的子进程和它的日志。
type proc struct {
	cmd  *exec.Cmd
	log  string
	file *os.File
}

func start(t *testing.T, bin, log string, args ...string) *proc {
	t.Helper()
	f, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start %s: %v", bin, err)
	}
	p := &proc{cmd: cmd, log: log, file: f}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = f.Close()
	})
	return p
}

func (p *proc) output() string {
	raw, _ := os.ReadFile(p.log)
	return string(raw)
}

// waitUntil 等 `cond` 成立，超时就把这几个进程的日志都打出来。
func waitUntil(t *testing.T, what string, procs []*proc, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			var b strings.Builder
			for _, p := range procs {
				fmt.Fprintf(&b, "=== %s ===\n%s\n", p.log, p.output())
			}
			t.Fatalf("timed out waiting for %s:\n%s", what, b.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func botSeatPath() string {
	return filepath.Join(simhost.RepoRoot(), "target", "release", "bot-seat"+exeSuffix())
}

func TestBotsFromTheQueuePlayAMatch(t *testing.T) {
	for _, p := range []string{simhost.DefaultWasmPath(), botSeatPath()} {
		if _, err := os.Stat(p); err != nil {
			msg := filepath.ToSlash(p) + " is missing; build it with: " +
				"cargo build --release -p sim-ffi --target wasm32-unknown-unknown " +
				"&& cargo build --release -p bot-seat"
			if os.Getenv("WORMS_REQUIRE_WASM") != "" {
				t.Fatal(msg)
			}
			t.Skip(msg)
		}
	}
	srv := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	queue := taskqueue.NewRedis(rdb, taskqueue.DefaultStream, taskqueue.DefaultGroup, "test", 0, 0)

	// 替身 apid：记下结算那一次的对局号。
	var mu sync.Mutex
	var settles []string
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		settles = append(settles, r.URL.Query().Get("battle"))
		mu.Unlock()
		_, _ = io.WriteString(w, "settled")
	}))
	t.Cleanup(apid.Close)

	dir := t.TempDir()
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(key[:])
	tokenFile := filepath.Join(dir, "service.token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	game, control := freeAddr(t), freeAddr(t)
	records := filepath.Join(dir, "records")
	battled := start(t, build(t, dir, "battled"), filepath.Join(dir, "battled.log"),
		"-listen", game, "-control", control, "-service-token", tokenFile, "-record-dir", records,
		"-bot-queue", "redis://"+srv.Addr(), "-hz", "480")
	worker := start(t, build(t, dir, "botworker"), filepath.Join(dir, "botworker.log"),
		"-queue", "redis://"+srv.Addr(), "-bot-seat", botSeatPath(), "-claim-after", "5s")
	// 等两个进程都起来（控制接口应答、botworker 报了 listen），再开局：两个席位都是
	// 开局就坐着的 bot。这个 battled 没带 -ticket-key：bot 不带票。
	waitUntil(t, "battled's control port", []*proc{battled, worker}, func() bool {
		req, _ := http.NewRequest(http.MethodGet, "http://"+control+"/v1/rooms", nil)
		req.Header.Set("Authorization", "Service "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	req, err := http.NewRequest(http.MethodPost, "http://"+control+"/v1/room/start", strings.NewReader(
		fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":"q1","settle":%q,
			"bots":[{"seat":0,"fill":true},{"seat":1,"fill":true}]}`, apid.URL)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Service "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("start: %v\n%s\n%s", err, battled.output(), worker.output())
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start got %d %s\n%s\n%s", resp.StatusCode, body, battled.output(), worker.output())
	}
	settled := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(settles) > 0
	}
	waitUntil(t, "the match to settle", []*proc{battled, worker}, settled)

	mu.Lock()
	got := append([]string(nil), settles...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "q1" {
		t.Fatalf("settled %q, want exactly [q1]", got)
	}
	wout, bout := worker.output(), battled.output()
	for _, want := range []string{"seat 0: started", "seat 1: started"} {
		if !strings.Contains(wout, want) {
			t.Fatalf("botworker never said %q:\n%s", want, wout)
		}
	}
	if strings.Count(wout, "acked") < 2 {
		t.Fatalf("botworker acked fewer than two tasks:\n%s", wout)
	}
	if strings.Contains(bout, "botworker seat 0: started") {
		t.Fatalf("battled started a bot itself — it has no -bot-seat:\n%s", bout)
	}
	if n, err := queue.Pending(context.Background()); err != nil || n != 0 {
		t.Fatalf("%d tasks are still pending (%v), want 0:\n%s", n, err, wout)
	}
}
