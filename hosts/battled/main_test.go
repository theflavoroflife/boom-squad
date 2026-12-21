package main

// battled 的端到端：
//
//  1. 控制接口：一个进程开两个房间、拒掉不认识的房间号、收掉其中一个；没有服务凭据的
//     请求 401。
//  2. 一局两个 bot 的对战：打完之后录像落在 -record-dir、结算报到 apid（替身），报上去的
//     哈希和那份录像放出来的哈希是同一个数。
//  3. 收场：`POST /v1/shutdown`、SIGTERM、第二个 SIGTERM、收场时局里的人重连回来 —— 信号是真的
//     发给子进程的，所以那几条只在 Unix 上跑（席位用 roomcli 坐，不要 bot）。
//
// 分流本身（按 Hello 里的房间号、带票的连接、Hello 之前的废话）在 `worms/battle_test.go`。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/roomutil"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testredis"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testutil"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// testBattle 是一个起好的 battled：游戏端口、控制端口、gRPC 端口各一个（都是内核挑的，从 `addrFile` 读来的），
// 服务凭据在 `token`。
type testBattle struct {
	dir      string
	addrFile string
	game     string
	control  string
	grpc     string
	token    string
	log      string
	// exited 在进程退出时收到它的退出状态（nil = 0）。测试结束时还没退就被 Kill。
	exited chan error
	cmd    *exec.Cmd // 给它发信号用（`signal`）
}

// signal 往 battled 里发一个信号。Windows 上子进程收不到 SIGTERM（`Process.Signal` 只认 Kill），
// 所以要发信号的测试在那里跳过（`requireSignals`）。
func (b *testBattle) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := b.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("sending %v to battled: %v\n%s", sig, err, b.output())
	}
}

// newTestBattle 编 battled、起它，等到控制接口应答。`args` 接在默认参数后面。
// 三个端口都让内核挑（`127.0.0.1:0`），battled 把真正在听的地址写进 `-addr-file`（`testutil.ReadAddrFile`）——
// 测试先 `freeAddr` 拿号再递给它去听的话，中间那段空档里号会被别的连接当源端口占掉（CI 第 91 / 94 / 119 次运行，
// HANDOFF §6 第 34 条）。
func newTestBattle(t *testing.T, args ...string) *testBattle {
	t.Helper()
	root := simhost.RepoRoot()
	dir := t.TempDir()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	bin := filepath.Join(dir, "battled"+exe)
	build := exec.Command("go", "build", "-o", bin, "./hosts/battled")
	build.Dir = root
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build battled: %v\n%s", err, msg)
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	b := &testBattle{dir: dir, addrFile: filepath.Join(dir, "battled.addr"),
		token: hex.EncodeToString(key[:]), log: filepath.Join(dir, "battled.log"), exited: make(chan error, 1)}
	tokenFile := filepath.Join(dir, "service.token")
	if err := os.WriteFile(tokenFile, []byte(b.token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(b.log)
	if err != nil {
		t.Fatal(err)
	}
	// gRPC 那一面每个测试里的 battled 都开着（-grpc）；HTTP 控制接口照样有。
	cmd := exec.Command(bin, append([]string{"-listen", "127.0.0.1:0", "-control", "127.0.0.1:0", "-grpc", "127.0.0.1:0",
		"-addr-file", b.addrFile, "-service-token", tokenFile}, args...)...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start battled: %v", err)
	}
	b.cmd = cmd
	go func() { b.exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = log.Close()
	})
	// 文件是一次写完的：game / control 到了，grpc 要么在要么这个 battled 没开它。
	got := testutil.ReadAddrFile(t, b.addrFile, 15*time.Second, "game", "control")
	b.game, b.control, b.grpc = got["game"], got["control"], got["grpc"]
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, _ := b.call(t, http.MethodGet, "/v1/health", "", false) // 探活不要凭据；起来之前连不上
		if code == http.StatusOK {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled's control port never answered:\n%s", b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (b *testBattle) output() string {
	raw, _ := os.ReadFile(b.log)
	return string(raw)
}

// call 发一次控制请求，回状态码和正文。连不上回 0（进程还没起来、或者已经退了）。
func (b *testBattle) call(t *testing.T, method, path, body string, authed bool) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+b.control+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if authed {
		req.Header.Set("Authorization", "Service "+b.token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// start 开一个房间，要它成功。
func (b *testBattle) start(t *testing.T, body string) string {
	t.Helper()
	code, out := b.call(t, http.MethodPost, "/v1/room/start", body, true)
	if code != http.StatusOK {
		t.Fatalf("start %s: %d %s\n%s", body, code, out, b.output())
	}
	var got struct{ Addr string }
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Addr == "" {
		t.Fatalf("start answered %q, want an address", out)
	}
	return got.Addr
}

// rooms 等到开着的房间号正好是 `want`（或者超时）。
func (b *testBattle) rooms(t *testing.T, want ...uint64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var got []uint64
	for {
		code, out := b.call(t, http.MethodGet, "/v1/rooms", "", true)
		var r struct{ Rooms []uint64 }
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("rooms answered %d %q\n%s", code, out, b.output())
		}
		got = r.Rooms
		if fmt.Sprint(got) == fmt.Sprint(want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("open rooms = %v, want %v\n%s", got, want, b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func botSeatPath() string {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	return filepath.Join(simhost.RepoRoot(), "target", "release", "bot-seat"+exe)
}

// 一条连接说它要房间 8：battle 回 `Reject(NoSuchRoom)`。房间 8 没开，所以 Hello 里
// 其余的字段是什么都无所谓。
func (b *testBattle) probeRoom(t *testing.T, room uint64) wire.RejectReason {
	t.Helper()
	raw, err := net.DialTimeout("tcp", b.game, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	c := wire.NewConn(raw)
	if err := c.Send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHello,
		Payload: worms.Hello{Room: room, Seat: 0}.Encode()}); err != nil {
		t.Fatal(err)
	}
	f, err := c.Recv()
	if err != nil {
		t.Fatalf("battled closed the connection without a word: %v", err)
	}
	if f.Type != wire.MsgReject {
		t.Fatalf("battled answered a Hello for room %d with %s, want Reject", room, f.Type)
	}
	r, err := wire.ParseReject(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestControlStartsListsAndAbortsRooms(t *testing.T) {
	b := newTestBattle(t)
	if code, _ := b.call(t, http.MethodPost, "/v1/room/start", `{"room":7,"seats":1,"ticks":60}`, false); code != http.StatusUnauthorized {
		t.Fatalf("a start without the service credential got %d, want 401", code)
	}
	if code, _ := b.call(t, http.MethodPost, "/v1/room/start", `{"room":7}`, true); code != http.StatusBadRequest {
		t.Fatalf("a start with no seats got %d, want 400", code)
	}

	b.start(t, `{"room":7,"seats":1,"ticks":60}`)
	if code, _ := b.call(t, http.MethodPost, "/v1/room/start", `{"room":7,"seats":1,"ticks":60}`, true); code != http.StatusConflict {
		t.Fatalf("starting room 7 a second time got %d, want 409", code)
	}
	b.rooms(t, 7)
	if r := b.probeRoom(t, 8); r != wire.RejectNoSuchRoom {
		t.Fatalf("a Hello for room 8 was rejected as %s, want NoSuchRoom", r)
	}

	b.start(t, `{"room":9,"seats":2,"ticks":60}`)
	b.rooms(t, 7, 9)
	if code, out := b.call(t, http.MethodPost, "/v1/room/abort?room=7", "", true); code != http.StatusOK || !strings.Contains(out, "true") {
		t.Fatalf("aborting room 7 got %d %s", code, out)
	}
	b.rooms(t, 9)
	if _, out := b.call(t, http.MethodPost, "/v1/room/abort?room=7", "", true); strings.Contains(out, "true") {
		t.Fatalf("aborting room 7 a second time says it aborted something: %s", out)
	}
}

// 一个席位开局是人坐的：它的 bot 票只是备着（席位被放弃时才用），开局不许有 bot
// 坐下去 —— 否则人拿着 matchd 给的票进来，看到的是 `Reject(SeatTaken)`。
func TestOnlyTheFillSeatsGetABotAtTheStart(t *testing.T) {
	if _, err := os.Stat(botSeatPath()); err != nil {
		if os.Getenv("WORMS_REQUIRE_WASM") != "" {
			t.Fatal("bot-seat is missing; build it with: cargo build --release -p bot-seat")
		}
		t.Skip("bot-seat is missing; build it with: cargo build --release -p bot-seat")
	}
	b := newTestBattle(t, "-bot-seat", botSeatPath())
	b.start(t, `{"room":7,"seats":2,"ticks":60,"bots":[{"seat":0},{"seat":1,"fill":true}]}`)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.output(), "botworker seat 1: started") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if out := b.output(); !strings.Contains(out, "botworker seat 1: started") {
		t.Fatalf("the bot filling seat 1 never started:\n%s", out)
	}
	if out := b.output(); strings.Contains(out, "botworker seat 0: started") {
		t.Fatalf("a bot sat down on seat 0, which a person holds:\n%s", out)
	}
}

// bot 走队列：battled 带了 -bot-queue、没带 -bot-seat，开局就坐着的两个席位各变成
// 一条任务进了流（这里没人消费，所以房间里一直没人）。票跟着正文走（hex），不落
// 文件。两边都没带的 battled 开不了有 bot 的房间。
func TestBotsGoToTheQueueWhenThereIsNoBotSeat(t *testing.T) {
	queueURL, rdb := testredis.Open(t) // REDIS_TEST_URL 设了就是那台真的（CI），没设是 miniredis

	bare := newTestBattle(t)
	if code, out := bare.call(t, http.MethodPost, "/v1/room/start",
		`{"room":7,"seats":2,"ticks":60,"bots":[{"seat":1,"fill":true}]}`, true); code != http.StatusBadRequest ||
		!strings.Contains(out, "cannot run bots") {
		t.Fatalf("a battled with neither -bot-seat nor -bot-queue opened a room with bots: %d %s", code, out)
	}

	b := newTestBattle(t, "-bot-queue", queueURL)
	b.start(t, `{"room":7,"seats":2,"ticks":60,"bots":[{"seat":0},{"seat":1,"fill":true}]}`)
	deadline := time.Now().Add(10 * time.Second)
	var msgs []redis.XMessage
	for time.Now().Before(deadline) {
		res, err := rdb.XRange(context.Background(), taskqueue.DefaultStream, "-", "+").Result()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) > 0 {
			msgs = res
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(msgs) != 1 {
		t.Fatalf("%d bot tasks are in the stream, want 1 (seat 1 fills; seat 0's ticket is only for a takeover):\n%s",
			len(msgs), b.output())
	}
	var task roomutil.BotTask
	if err := json.Unmarshal([]byte(msgs[0].Values["body"].(string)), &task); err != nil {
		t.Fatalf("the stream holds %v, which is not a BotTask: %v", msgs[0].Values, err)
	}
	if task.Addr != b.game || task.Room != 7 || task.Seat != 1 || task.Resume || task.Ticket != "" {
		t.Fatalf("queued %+v, want room 7 seat 1 at %s, no resume, no ticket", task, b.game)
	}
	if out := b.output(); !strings.Contains(out, "botworker seat 1: queued as") {
		t.Fatalf("battled did not say it queued the bot:\n%s", out)
	}
}

func TestAMatchOfBotsIsRecordedAndSettled(t *testing.T) {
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
	// 替身 apid：只记下结算那一次的参数，回 200。
	var mu sync.Mutex
	var settles []url.Values
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			http.Error(w, "no credential", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		settles = append(settles, r.URL.Query())
		mu.Unlock()
		_, _ = io.WriteString(w, "settled")
	}))
	t.Cleanup(apid.Close)

	records := filepath.Join(t.TempDir(), "records")
	b := newTestBattle(t, "-record-dir", records, "-bot-seat", botSeatPath(), "-hz", "480")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":"b1","settle":%q,
		"bots":[{"seat":0,"fill":true},{"seat":1,"fill":true}]}`, apid.URL))
	// 这个 battled 没带 -ticket-key：房间不认身份，bot 不带票坐下。

	deadline := time.Now().Add(120 * time.Second)
	for {
		mu.Lock()
		n := len(settles)
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled never settled b1:\n%s", b.output())
		}
		time.Sleep(100 * time.Millisecond)
	}
	mu.Lock()
	q := settles[0]
	mu.Unlock()
	if q.Get("battle") != "b1" {
		t.Fatalf("settled battle %q, want b1", q.Get("battle"))
	}
	if w := q.Get("winner"); w != "0" && w != "1" {
		t.Fatalf("the bots' match ended on winner=%s — nobody won, it just ran out of ticks:\n%s", w, b.output())
	}
	b.rooms(t)

	file := filepath.Join(records, "b1.wrpl")
	replay, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the recording is missing: %v\n%s", err, b.output())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	mod, err := simhost.Load(ctx, simhost.DefaultWasmPath())
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(context.Background())
	in, err := mod.Instance(ctx, "replay")
	if err != nil {
		t.Fatal(err)
	}
	out, err := worms.ReplayOutcome(in, replay)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("0x%016x", out.Hash) != q.Get("hash") {
		t.Fatalf("the recording replays to %#016x, battled settled %s", out.Hash, q.Get("hash"))
	}
	if tick, _ := strconv.ParseUint(q.Get("tick"), 10, 32); out.Tick != uint32(tick) {
		t.Fatalf("the recording replays to tick %d, battled settled %s", out.Tick, q.Get("tick"))
	}
}

// requireBots：这一条要 wasm 和 bot-seat，缺就跳过（`WORMS_REQUIRE_WASM` 下改成正着红）。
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

// awaitLog 等 battled 的日志里出现 `want`（最多 15 秒）。
func awaitLog(t *testing.T, b *testBattle, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(b.output(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("battled's log never said %q:\n%s", want, b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// settlingApid 是一个替身 apid：只数结算来了几次。
func settlingApid(t *testing.T) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		_, _ = io.WriteString(w, "settled")
	}))
	t.Cleanup(srv.Close)
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// awaitSeated 等到房间 `room` 的 `seats` 个席位都在日志里坐下了。
func awaitSeated(t *testing.T, b *testBattle, room uint64, seats int) {
	t.Helper()
	for seat := range seats {
		awaitLog(t, b, fmt.Sprintf("room     %d: seat %d joined", room, seat))
	}
}

// 优雅收场：`POST /v1/shutdown` 之后不再开新房间（503），开着的局打完、结算报出去，
// 进程才以 0 退出。
func TestBattledDrainsBeforeItExits(t *testing.T) {
	requireBots(t)
	apid, settles := settlingApid(t)
	// 宽限给得比这一局可能的最长时长（20000 / 480 ≈ 42 秒）还长：这条测的是"等局打完"。
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-bot-seat", botSeatPath(), "-hz", "480",
		"-shutdown-grace", "120s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":"b1","settle":%q,
		"bots":[{"seat":0,"fill":true},{"seat":1,"fill":true}]}`, apid.URL))
	awaitSeated(t, b, 7, 2)

	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	if code, _ := b.call(t, http.MethodPost, "/v1/room/start", `{"room":8,"seats":1,"ticks":60}`, true); code != http.StatusServiceUnavailable {
		t.Fatalf("a start after the shutdown request got %d, want 503\n%s", code, b.output())
	}
	// 这一局还在打：两秒之内不许退。
	select {
	case err := <-b.exited:
		t.Fatalf("battled exited (%v) while room 7 was still running:\n%s", err, b.output())
	case <-time.After(2 * time.Second):
	}
	// 结算报出去了，然后进程以 0 退出；日志里最后一条 shutdown 在 "room 7 ended" 之后。
	deadline := time.Now().Add(120 * time.Second)
	for settles() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("battled never settled b1:\n%s", b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after its last room settled:\n%s", b.output())
	}
	out := b.output()
	ended, last := strings.Index(out, "room 7 ended"), strings.LastIndex(out, "shutdown")
	if ended < 0 || last < 0 || last < ended {
		t.Fatalf("the last shutdown line does not come after the room ended:\n%s", out)
	}
}

// 宽限到了还没打完的局被叫停（不结算），进程照样以 0 退出。
func TestBattledAbortsRoomsThatOutliveTheShutdownGrace(t *testing.T) {
	requireBots(t)
	apid, settles := settlingApid(t)
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-bot-seat", botSeatPath(), "-hz", "480",
		"-shutdown-grace", "1s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":2,"ticks":20000,"battle_id":"b1","settle":%q,
		"bots":[{"seat":0,"fill":true},{"seat":1,"fill":true}]}`, apid.URL))
	awaitSeated(t, b, 7, 2)

	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after the grace ran out:\n%s", b.output())
	}
	if n := settles(); n != 0 {
		t.Fatalf("a room aborted at shutdown was settled %d time(s):\n%s", n, b.output())
	}
	if out := b.output(); !strings.Contains(out, "room(s) aborted") {
		t.Fatalf("battled's log does not say the room was aborted at shutdown:\n%s", out)
	}
}

// hangingApid 是一个收下结算请求却永远不答的替身 apid（测试结束才放开）：结算的那次 POST 一直等着。
// 回来的是它的地址和"收到过几次请求"。
func hangingApid(t *testing.T) (string, func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		<-block
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) }) // 先放开 handler，srv.Close 才回得来（cleanup 是后进的先跑）
	return srv.URL, func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// 局打完了、结算却卡住（apid 收下请求不答）：收场等过一个宽限、叫停过了之后不再等那一次结算 ——
// 进程照样退出（没结算的局是对账的事），不是挂到被杀。宽限之后的等待也有上限。
func TestBattledExitsWhenASettleNeverAnswers(t *testing.T) {
	apid, requests := hangingApid(t)
	// 60 tick / 480 Hz = 0.125 秒：局立刻打完，结算从那时起一直卡着；宽限 2 秒。
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-hz", "480", "-shutdown-grace", "2s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":1,"ticks":60,"battle_id":"b1","settle":%q}`, apid))
	roomcliFiller(t, b, 7, 0)
	deadline := time.Now().Add(15 * time.Second)
	for requests() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("battled never reported the settle:\n%s", b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	// 宽限（2 秒）+ 宽限之后的等待（最多再 2 秒）+ 余量。
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("battled is stuck in shutdown: a settle that never answers keeps it from exiting:\n%s", b.output())
	}
	if out := b.output(); !strings.Contains(out, "some settle(s) still pending after another 2s") {
		t.Fatalf("battled's log does not say it left a settle behind:\n%s", out)
	}
}

// requireSignals：往子进程里发 SIGTERM 只有 Unix 做得到（Windows 的 `Process.Signal` 只认 Kill）。
func requireSignals(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a child process cannot be sent SIGTERM on windows")
	}
}

// roomcliFiller 编一个 roomcli，让它坐到房间 `room` 的席位 `seat` 上，一直坐到连接关掉。不查终局
// 哈希（`-expect ""`）：这里要的只是一个真的客户端把局撑着，不是一局 golden —— 所以没有 bot-seat
// 的机器（WSL）上也跑得了。`extra` 是给 roomcli 的额外参数（`-rejoin-at` 之类）。
func roomcliFiller(t *testing.T, b *testBattle, room uint64, seat int, extra ...string) {
	t.Helper()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	bin := filepath.Join(t.TempDir(), "roomcli"+exe)
	build := exec.Command("go", "build", "-o", bin, "./hosts/roomcli")
	build.Dir = simhost.RepoRoot()
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build roomcli: %v\n%s", err, msg)
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "roomcli.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	cmd := exec.Command(bin, append([]string{"-addr", b.game, "-room", strconv.FormatUint(room, 10), "-seat", strconv.Itoa(seat),
		"-expect", ""}, extra...)...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start roomcli: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	go func() { _ = cmd.Wait() }()
	awaitLog(t, b, fmt.Sprintf("room     %d: seat %d joined", room, seat))
}

// SIGTERM 和 `POST /v1/shutdown` 走同一条路：之后不再开房（503），开着的局打完、结算报出去，进程以 0 退出。
func TestSIGTERMDrainsBeforeItExits(t *testing.T) {
	requireSignals(t)
	apid, settles := settlingApid(t)
	// 600 tick / 60 Hz = 10 秒，宽限比它长得多：这条测的是"等局打完"。
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-hz", "60", "-shutdown-grace", "120s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":1,"ticks":600,"battle_id":"b1","settle":%q}`, apid.URL))
	roomcliFiller(t, b, 7, 0)

	b.signal(t, syscall.SIGTERM)
	awaitLog(t, b, "shutdown  signal:")
	if code, _ := b.call(t, http.MethodPost, "/v1/room/start", `{"room":8,"seats":1,"ticks":60}`, true); code != http.StatusServiceUnavailable {
		t.Fatalf("a start after SIGTERM got %d, want 503\n%s", code, b.output())
	}
	// 这一局还在打：一秒之内不许退。
	select {
	case err := <-b.exited:
		t.Fatalf("battled exited (%v) while room 7 was still running:\n%s", err, b.output())
	case <-time.After(1 * time.Second):
	}
	deadline := time.Now().Add(60 * time.Second)
	for settles() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("battled never settled b1:\n%s", b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after its last room settled:\n%s", b.output())
	}
	out := b.output()
	ended, last := strings.Index(out, "room 7 ended"), strings.LastIndex(out, "shutdown")
	if ended < 0 || last < 0 || last < ended {
		t.Fatalf("the last shutdown line does not come after the room ended:\n%s", out)
	}
}

// 收场开始了之后，局里断线的人还能回来：游戏端口开到最后一个局收完（`beginShutdown` 的注释说的就是
// 这个）。roomcli 在第 100 tick 断开再重连（`-rejoin-at 100`），SIGTERM 赶在它前面 —— 房间日志里要有
// "seat 0 resumed at tick" 且在"shutdown  signal"之后，局照常打完、结算报出去、进程以 0 退出。
func TestAResumedClientIsLetBackInWhileBattledIsDraining(t *testing.T) {
	requireSignals(t)
	apid, settles := settlingApid(t)
	// 600 tick / 60 Hz = 10 秒：第 100 tick（约 1.7 秒）那次重连之后局还长着。
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-hz", "60", "-shutdown-grace", "120s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":1,"ticks":600,"battle_id":"b1","settle":%q}`, apid.URL))
	roomcliFiller(t, b, 7, 0, "-rejoin-at", "100")

	b.signal(t, syscall.SIGTERM)
	awaitLog(t, b, "shutdown  signal:")
	awaitLog(t, b, "room     7: seat 0 resumed at tick")
	deadline := time.Now().Add(60 * time.Second)
	for settles() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("battled never settled b1 after the client resumed:\n%s", b.output())
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want 0:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after its last room settled:\n%s", b.output())
	}
	out := b.output()
	began, resumed := strings.Index(out, "shutdown  signal:"), strings.Index(out, "seat 0 resumed at tick")
	if began < 0 || resumed < 0 || resumed < began {
		t.Fatalf("the resume must come after the shutdown began:\n%s", out)
	}
}

// 宽限里等不及的：第二个 SIGTERM 回到默认行为，进程立刻被信号带走 —— 不是优雅收场：局没结算、
// 退出状态是"死于 SIGTERM"，编排器分得清"打完了退的"和"被叫走的"。
func TestASecondSIGTERMExitsAtOnce(t *testing.T) {
	requireSignals(t)
	apid, settles := settlingApid(t)
	// 3000 tick / 30 Hz = 100 秒：不给第二个信号的话它会在宽限（120 秒）里一直打下去。
	b := newTestBattle(t, "-record-dir", filepath.Join(t.TempDir(), "records"), "-hz", "30", "-shutdown-grace", "120s")
	b.start(t, fmt.Sprintf(`{"room":7,"seats":1,"ticks":3000,"battle_id":"b1","settle":%q}`, apid.URL))
	roomcliFiller(t, b, 7, 0)

	b.signal(t, syscall.SIGTERM)
	awaitLog(t, b, "shutdown  signal:")
	b.signal(t, syscall.SIGTERM)
	select {
	case err := <-b.exited:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("battled exited with %v after a second SIGTERM, want death by the signal:\n%s", err, b.output())
		}
		ws, ok := exitErr.ProcessState.Sys().(syscall.WaitStatus)
		if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
			t.Fatalf("battled exited with %v after a second SIGTERM, want death by SIGTERM:\n%s", err, b.output())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("battled was still draining 10 s after a second SIGTERM:\n%s", b.output())
	}
	if n := settles(); n != 0 {
		t.Fatalf("a room cut off by the second SIGTERM was settled %d time(s):\n%s", n, b.output())
	}
}

// `-addr-file`：端口让内核挑（`-listen 127.0.0.1:0` 这些，`newTestBattle` 现在就是这么起的）时，父进程只能从这个文件
// 知道地址 —— 每行 `game=` / `control=` / `grpc=`，是它真正在听的（端口不小于 1024，不是 `:0`）、和日志里 `listen` 那两行
// 一样，而且连接连得上（文件出现就说明三个都在听了）。没开 gRPC 的 battled 不写 `grpc=` 那一行。
func TestAddrFileNamesThePortsItListensOn(t *testing.T) {
	b := newTestBattle(t)
	for name, addr := range map[string]string{"game": b.game, "control": b.control, "grpc": b.grpc} {
		_, port, _ := net.SplitHostPort(addr)
		if n, err := strconv.Atoi(port); err != nil || n < 1024 {
			t.Fatalf("-addr-file says %s=%q, want the address it listens on\n%s", name, addr, b.output())
		}
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("-addr-file says %s=%s but nothing answers there: %v\n%s", name, addr, err, b.output())
		}
		_ = conn.Close()
	}
	for _, want := range []string{"listen   " + b.game + " (game)  " + b.control + " (control)", "listen   " + b.grpc + " (grpc)"} {
		if !strings.Contains(b.output(), want) {
			t.Fatalf("battled's log does not say %q:\n%s", want, b.output())
		}
	}
	plain := newTestBattle(t, "-grpc", "")
	if text, err := os.ReadFile(plain.addrFile); err != nil || strings.Contains(string(text), "grpc=") {
		t.Fatalf("with gRPC off -addr-file is %q (%v), want no grpc= line:\n%s", text, err, plain.output())
	}
}
