package main

// botworker 的端到端：battled **没有** -bot-seat，bot 任务进了队列；botworker 从队列
// 里拿到两条、拉起两个 bot、在它们起来之后认领；两个 bot 把一局打完，结算报到了
// 替身 apid；队列里没有剩下没认领的任务。带 -ticket-key 的那一版多看一件事：票
// 跟着任务走（hex），落到文件是 botworker 的事 —— 房间里坐下来的是票上的账号。
// 还有一条是一个 worker 拉不起 bot：它不认领、让开，过了 claim-after 另一个 worker 拿到。

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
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
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testutil"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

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

// waitUntil 等 `cond` 成立（最多 90 秒），超时就把这几个进程的日志都打出来。
func waitUntil(t *testing.T, what string, procs []*proc, cond func() bool) {
	t.Helper()
	waitUntilWithin(t, what, 90*time.Second, procs, cond)
}

// waitUntilWithin 是 `waitUntil` 带上自己的期限：有的等待本身就是在断言"多久之内该发生"。
func waitUntilWithin(t *testing.T, what string, within time.Duration, procs []*proc, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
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

// queueEnv 是一局走队列的对战：起好的 battled（没有 -bot-seat）、替身 apid（记下每一次结算的
// 对局号）、这条队列和 botworker 的可执行文件。worker 由每条测试自己起（`startWorker`），所以
// "先起一个拉不起 bot 的、等它失败、再起一个好的"这种顺序也写得出来。
type queueEnv struct {
	dir         string
	queueURL    string
	workerBin   string
	battled     *proc
	control     string
	token       string
	settle      string // 替身 apid 的地址
	queue       taskqueue.Queue
	mu          sync.Mutex
	settledList []string
}

func newQueueEnv(t *testing.T, extraBattled []string) *queueEnv {
	t.Helper()
	e := &queueEnv{}
	queueURL, rdb := testredis.Open(t) // REDIS_TEST_URL 设了就是那台真的（CI），没设是 miniredis
	e.queueURL = queueURL
	e.queue = taskqueue.NewRedis(rdb, taskqueue.DefaultStream, taskqueue.DefaultGroup, "test", 0, 0)

	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.settledList = append(e.settledList, r.URL.Query().Get("battle"))
		e.mu.Unlock()
		_, _ = io.WriteString(w, "settled")
	}))
	t.Cleanup(apid.Close)
	e.settle = apid.URL

	e.dir = t.TempDir()
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	e.token = hex.EncodeToString(key[:])
	tokenFile := filepath.Join(e.dir, "service.token")
	if err := os.WriteFile(tokenFile, []byte(e.token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 端口让内核挑：battled 听 `:0`、把真地址写进 `-addr-file`（测试先拿号再递给它去听的话，中间那段空档里
	// 号会被别的连接占掉，HANDOFF §6 第 34 条）。
	addrFile := filepath.Join(e.dir, "battled.addr")
	records := filepath.Join(e.dir, "records")
	args := []string{"-listen", "127.0.0.1:0", "-control", "127.0.0.1:0", "-addr-file", addrFile,
		"-service-token", tokenFile, "-record-dir", records, "-bot-queue", e.queueURL, "-hz", "480"}
	e.battled = start(t, build(t, e.dir, "battled"), filepath.Join(e.dir, "battled.log"), append(args, extraBattled...)...)
	e.control = testutil.ReadAddrFile(t, addrFile, 15*time.Second, "game", "control")["control"]
	e.workerBin = build(t, e.dir, "botworker")
	return e
}

// startWorker 起一个 botworker：同一条队列、同一个消费组，`args` 是它多出来的参数
// （`-bot-seat`、`-claim-after`……）。日志在 `<name>.log`。
func (e *queueEnv) startWorker(t *testing.T, name string, args ...string) *proc {
	t.Helper()
	return start(t, e.workerBin, filepath.Join(e.dir, name+".log"),
		append([]string{"-queue", e.queueURL}, args...)...)
}

// startRoom 等控制接口应答（worker 还没 listen 也不要紧：任务在流里等着），再开 7 号房：两个席位
// 都是开局就坐着的 bot（`bots` 是 bots 那一段 JSON），对局号 `battle`，结算报给替身 apid。
func (e *queueEnv) startRoom(t *testing.T, battle, bots string) {
	t.Helper()
	waitUntil(t, "battled's control port", []*proc{e.battled}, func() bool {
		req, _ := http.NewRequest(http.MethodGet, "http://"+e.control+"/v1/rooms", nil)
		req.Header.Set("Authorization", "Service "+e.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	req, err := http.NewRequest(http.MethodPost, "http://"+e.control+"/v1/room/start", strings.NewReader(
		fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":%q,"settle":%q,"bots":[%s]}`,
			battle, e.settle, bots)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Service "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, e.battled.output())
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start got %d %s\n%s", resp.StatusCode, body, e.battled.output())
	}
}

func (e *queueEnv) settles() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.settledList...)
}

// awaitSettled 等到这一局结算，回来的是替身 apid 到那时收到的对局号；超时就把这些进程的日志都打出来。
func (e *queueEnv) awaitSettled(t *testing.T, procs ...*proc) []string {
	t.Helper()
	waitUntil(t, "the match to settle", append([]*proc{e.battled}, procs...), func() bool { return len(e.settles()) > 0 })
	return e.settles()
}

// 两个 bot 从队列里来，把一局打完：botworker 拉起两个 bot、认领了两条任务，结算报到
// 了替身 apid，队列里没有剩下没认领的任务，battled 自己没有拉 bot（它没有 -bot-seat）。
// 这个 battled 没带 -ticket-key：房间不认身份，bot 不带票坐下。
func TestBotsFromTheQueuePlayAMatch(t *testing.T) {
	requireBots(t)
	e := newQueueEnv(t, nil)
	worker := e.startWorker(t, "botworker", "-bot-seat", botSeatPath(), "-claim-after", "5s")
	e.startRoom(t, "q1", `{"seat":0,"fill":true},{"seat":1,"fill":true}`)
	if settles := e.awaitSettled(t, worker); len(settles) != 1 || settles[0] != "q1" {
		t.Fatalf("settled %q, want exactly [q1]", settles)
	}
	wout, bout := worker.output(), e.battled.output()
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
	if n, err := e.queue.Pending(context.Background()); err != nil || n != 0 {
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

	e := newQueueEnv(t, []string{"-ticket-key", pubFile})
	worker := e.startWorker(t, "botworker", "-bot-seat", botSeatPath(), "-claim-after", "5s")
	e.startRoom(t, "q2", bots)
	if settles := e.awaitSettled(t, worker); len(settles) != 1 || settles[0] != "q2" {
		t.Fatalf("settles %q, want exactly [q2]", settles)
	}
	bout := e.battled.output()
	for _, want := range []string{`room\s+7: seat 0 joined from \S+ as account 1000`, `room\s+7: seat 1 joined from \S+ as account 1001`} {
		if !regexp.MustCompile(want).MatchString(bout) {
			t.Fatalf("battled never said %q:\n%s\n%s", want, bout, worker.output())
		}
	}
	if strings.Contains(bout, ": Reject ") {
		t.Fatalf("somebody was refused in a room where both bots hold valid tickets:\n%s", bout)
	}
	if n, err := e.queue.Pending(context.Background()); err != nil || n != 0 {
		t.Fatalf("%d tasks are still pending (%v), want 0:\n%s", n, err, worker.output())
	}
}

// 一个 botworker 拿到任务却拉不起 bot（它的 -bot-seat 指向一个不存在的文件）：它不认领，
// 任务过了 claim-after 换一个 worker 拿到 —— 这一局照样打完。队列层那条测试
// （`TestAnUnacknowledgedTaskIsHandedToAnotherConsumer`）看过重投；这里是进程级：拉不起 bot 的
// 那个真的读过两条任务、真的没认领，后起来的那个真的把两个 bot 都拉起来了。
func TestAnotherWorkerTakesOverTheTasksTheFirstOneCouldNotStart(t *testing.T) {
	requireBots(t)
	e := newQueueEnv(t, nil)
	stuck := e.startWorker(t, "stuck", "-bot-seat", filepath.Join(e.dir, "no-such-bot-seat"), "-claim-after", "1s")
	e.startRoom(t, "q3", `{"seat":0,"fill":true},{"seat":1,"fill":true}`)
	// 先等它把两条任务都读走、都拉不起（它每隔 claim-after 还会再试一次，所以数的是"至少两条"）。
	waitUntil(t, "the stuck worker to fail both tasks", []*proc{stuck, e.battled}, func() bool {
		return strings.Count(stuck.output(), "cannot start") >= 2
	})
	worker := e.startWorker(t, "botworker", "-bot-seat", botSeatPath(), "-claim-after", "1s")
	// 过了一个 claim-after 就该换人拿到 —— 不是一分钟之后。拉不起 bot 的那个每轮 XAUTOCLAIM 都从流里
	// 最老的一条看起，认领又把"闲置了多久"清零；它不让开的话，这一条就一直在它手里打转
	// （修复前本机：另一个 worker 86 秒才拿到，第一次跑 90 秒都没拿到）。
	waitUntilWithin(t, "the second worker to take both tasks over", 15*time.Second,
		[]*proc{stuck, worker, e.battled}, func() bool { return strings.Count(worker.output(), "acked") >= 2 })
	if settles := e.awaitSettled(t, stuck, worker); len(settles) != 1 || settles[0] != "q3" {
		t.Fatalf("settles %q, want exactly [q3]", settles)
	}
	wout, sout := worker.output(), stuck.output()
	for _, want := range []string{"seat 0: started", "seat 1: started"} {
		if !strings.Contains(wout, want) {
			t.Fatalf("the second worker never said %q:\n%s", want, wout)
		}
	}
	if strings.Contains(sout, "acked") {
		t.Fatalf("the stuck worker acknowledged a task it never started a bot for:\n%s", sout)
	}
	if n, err := e.queue.Pending(context.Background()); err != nil || n != 0 {
		t.Fatalf("%d tasks are still pending (%v), want 0:\n%s", n, err, wout)
	}
}
