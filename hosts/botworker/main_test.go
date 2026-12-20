package main

// botworker 的端到端：battled **没有** -bot-seat，bot 任务进了队列；botworker 从队列
// 里拿到两条、拉起两个 bot、在它们起来之后认领；两个 bot 把一局打完，结算报到了
// 替身 apid；队列里没有剩下没认领的任务。带 -ticket-key 的那一版多看一件事：票
// 跟着任务走（hex），落到文件是 botworker 的事 —— 房间里坐下来的是票上的账号。

import (
	"context"
	"crypto/ed25519"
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
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testredis"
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

// requireBots：没有 wasm 版的 sim（房间要跑的）或没有 bot-seat 就跳过 —— 除非要求了
// 不许跳（CI：一个在 CI 里也只是跳过的测试等于没有测试）。
func requireBots(t *testing.T) {
	t.Helper()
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
}

// queuedMatch 起一个 battled（没有 -bot-seat，`extraBattled` 是它多出来的参数）和一个
// botworker，等两个进程都起来（控制接口应答、botworker 报了 listen），再开 7 号房：
// 两个席位都是开局就坐着的 bot（`bots` 是 bots 那一段 JSON），对局号 `battle`。等到
// 它结算才回来：给的是两个进程（日志用 `output()` 取）、替身 apid 收到的对局号和这条队列。
func queuedMatch(t *testing.T, extraBattled []string, battle, bots string) (battled, worker *proc, settles []string, queue taskqueue.Queue) {
	t.Helper()
	queueURL, rdb := testredis.Open(t) // REDIS_TEST_URL 设了就是那台真的（CI），没设是 miniredis
	queue = taskqueue.NewRedis(rdb, taskqueue.DefaultStream, taskqueue.DefaultGroup, "test", 0, 0)

	// 替身 apid：记下每一次结算的对局号。
	var mu sync.Mutex
	var got []string
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Query().Get("battle"))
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
	args := []string{"-listen", game, "-control", control, "-service-token", tokenFile, "-record-dir", records,
		"-bot-queue", queueURL, "-hz", "480"}
	battled = start(t, build(t, dir, "battled"), filepath.Join(dir, "battled.log"), append(args, extraBattled...)...)
	worker = start(t, build(t, dir, "botworker"), filepath.Join(dir, "botworker.log"),
		"-queue", queueURL, "-bot-seat", botSeatPath(), "-claim-after", "5s")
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
		fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":%q,"settle":%q,"bots":[%s]}`,
			battle, apid.URL, bots)))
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
		return len(got) > 0
	}
	waitUntil(t, "the match to settle", []*proc{battled, worker}, settled)

	mu.Lock()
	settles = append([]string(nil), got...)
	mu.Unlock()
	return battled, worker, settles, queue
}

// 两个 bot 从队列里来，把一局打完：botworker 拉起两个 bot、认领了两条任务，结算报到
// 了替身 apid，队列里没有剩下没认领的任务，battled 自己没有拉 bot（它没有 -bot-seat）。
// 这个 battled 没带 -ticket-key：房间不认身份，bot 不带票坐下。
func TestBotsFromTheQueuePlayAMatch(t *testing.T) {
	requireBots(t)
	battled, worker, settles, queue := queuedMatch(t, nil, "q1", `{"seat":0,"fill":true},{"seat":1,"fill":true}`)
	if len(settles) != 1 || settles[0] != "q1" {
		t.Fatalf("settled %q, want exactly [q1]", settles)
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

// 认身份的房间（battled 带 -ticket-key）：bot 也得带票。走队列时票是 hex、跟着任务正文
// 走，落成文件是 botworker 的事 —— 所以这条测试签两张票（账号 1000 / 1001），看的是
// 房间里坐下来的**账号**：票在哪一步丢了，房间就回 NoTicket / BadTicket，这局永远打不完。
func TestTicketedBotsFromTheQueuePlayAMatch(t *testing.T) {
	requireBots(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubFile := filepath.Join(t.TempDir(), "gate.pub") // 和 `gated -genkey` 写出的 .pub 同一个格式
	if err := os.WriteFile(pubFile, []byte(hex.EncodeToString(pub)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ticket := func(seat uint8, account uint64) string {
		return hex.EncodeToString(wire.SignTicket(priv, wire.Ticket{Seat: seat, Account: account, Room: 7,
			IssuedAt: now.Unix(), ExpiresAt: now.Add(10 * time.Minute).Unix()}))
	}
	bots := fmt.Sprintf(`{"seat":0,"fill":true,"ticket":%q},{"seat":1,"fill":true,"ticket":%q}`,
		ticket(0, 1000), ticket(1, 1001))

	battled, worker, settles, queue := queuedMatch(t, []string{"-ticket-key", pubFile}, "q2", bots)
	if len(settles) != 1 || settles[0] != "q2" {
		t.Fatalf("settled %q, want exactly [q2]", settles)
	}
	bout := battled.output()
	for _, want := range []string{`room\s+7: seat 0 joined from \S+ as account 1000`, `room\s+7: seat 1 joined from \S+ as account 1001`} {
		if !regexp.MustCompile(want).MatchString(bout) {
			t.Fatalf("battled never said %q:\n%s\n%s", want, bout, worker.output())
		}
	}
	if strings.Contains(bout, ": Reject ") {
		t.Fatalf("somebody was refused in a room where both bots hold valid tickets:\n%s", bout)
	}
	if n, err := queue.Pending(context.Background()); err != nil || n != 0 {
		t.Fatalf("%d tasks are still pending (%v), want 0:\n%s", n, err, worker.output())
	}
}
