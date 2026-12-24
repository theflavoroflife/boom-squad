package main

// 结算链路的端到端测试（OVERVIEW §17.9 那条链路的替身版）：gated（账号模式、内存库）+
// matchd（账号模式、`-api`）+ roomd + bot-seat + roomcli，五个真进程把一局打完，核对
// 开局之前那一次 `/v1/battle/start` 和收场之后那一次 `/v1/battle/settle`。
//
// 开发机上没有 PostgreSQL，所以第一条里的 apid 是替身（`httptest`）：它和真的一样只收
// 服务凭据，把两次调用的参数记下来。apid 自己的结算事务（发金币、记等级分、幂等）由
// `svc/econ` 的测试盖着；第二条在设了 `PG_TEST_URL` 时把替身换成真的 apid，再去库里看
// 那一行 'settled' 和钱包里的金币（CI 的闸表作业，`PG_REQUIRED=1`）。
//
// 这两条量的是**接线**：撮合器是不是在开房间之前先记了一行、两边带的服务凭据对不对、
// 房间收场之后报上去的是不是它自己算出来的那三个数（赢家、tick、终局哈希）、那个哈希
// 和客户端独立算出来的是不是同一个。

import (
	"context"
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
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testutil"
	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// chain 是一条起好的结算链路：gated、apid（替身或真的）、matchd 都在跑，地址在下面。
type chain struct {
	dir     string // 二进制、钥匙、日志
	service string // 服务凭据（hex）；matchd、roomd、apid 三边同一个文件
	gated   string // http://…
	api     string
	match   string
	wasm    string
	records string // matchd 的 -record-dir：每一局收场时的 .wrpl（<battle>.wrpl）
	apidBin string // 真 apid 的可执行文件（`apid -reconcile` 用同一个）
	db      string // 经济库的 URL（apid 是真的时非空）
	exe     string // 可执行文件的后缀（Windows 是 .exe）
	name    string // roomcli 登录用的名字（dev 平台）
	player  uint64 // roomcli 登录拿到的 player id

	// answer 非空时，替身第 n 次收到这个路径就回它给的（码，正文）；码是 0 或 answer 空的话
	// 回 200 和默认的正文（"started" / "settled"）。
	answer func(path string, n int) (int, string)

	// wornFor 非空时替身用它回答 `GET /v1/cosmetic/worn`（带着某个人的会话来问戴着什么）：回（码，正文）；
	// 码是 0 回 200 和正文。空 = 回 200、什么都没戴。
	wornFor func(session string) (int, string)

	// 每个用 startHTTP 起的宿主真正在听的地址（`127.0.0.1:端口`，从它的 -addr-file 读来的）；端口是内核挑的。
	addrs map[string]string

	mu      sync.Mutex
	starts  []map[string]string // 替身收到的每一次 /v1/battle/start
	settles []map[string]string // 替身收到的每一次 /v1/battle/settle
}

// botSeatPath 是 release 的 `bot-seat`：CI 的闸表作业在 `go test` 之前编它，本机是
// `scripts/dev-match.sh` / 闸表编的。
func botSeatPath() string {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	return filepath.Join(simhost.RepoRoot(), "target", "release", "bot-seat"+exe)
}

// newChain 编五个宿主、生成钥匙和服务凭据、起 gated / apid / matchd，等它们都应答。
// `db` 非空时 apid 是真的（连这个库，多带 `apidArgs`）；空的话是替身。
func newChain(t *testing.T, db string, apidArgs ...string) *chain {
	t.Helper()
	return newChainTicks(t, db, 20000, apidArgs...)
}

// newChainTicks 同 `newChain`，但房间最多跑 `ticks` 个 tick（`-ticks`）：几个局同时跑的测试
// 不想等每一局跑满 20,000 个（两个真人都按 golden 脚本打的那一局不会自己结束）。
func newChainTicks(t *testing.T, db string, ticks uint64, apidArgs ...string) *chain {
	t.Helper()
	// 和 matchd 的默认一样：端口让内核挑（§6 第 34 条）。
	return newChainPorts(t, db, ticks, "0", apidArgs...)
}

// newChainPorts 同 `newChainTicks`，但房间（roomd 子进程）监听的端口由调用方给（`-room-ports`）：
// `0` 是让内核挑（matchd 的默认），别的数是从那个数往上数。
func newChainPorts(t *testing.T, db string, ticks uint64, roomPorts string, apidArgs ...string) *chain {
	t.Helper()
	return newChainOpts(t, db, ticks, roomPorts, apidArgs, nil)
}

// newChainOpts 同 `newChainPorts`，另加 matchd 自己的额外参数（`matchdArgs`）。
func newChainOpts(t *testing.T, db string, ticks uint64, roomPorts string, apidArgs, matchdArgs []string) *chain {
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
	root := simhost.RepoRoot()
	dir := t.TempDir()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	names := []string{"gated", "matchd", "roomd", "roomcli"}
	if db != "" {
		names = append(names, "apid")
	}
	bin := map[string]string{}
	for _, b := range names {
		out := filepath.Join(dir, b+exe)
		build := exec.Command("go", "build", "-o", out, "./hosts/"+b)
		build.Dir = root
		if msg, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", b, err, msg)
		}
		bin[b] = out
	}
	c := &chain{dir: dir, wasm: simhost.DefaultWasmPath(), records: filepath.Join(dir, "records"),
		exe: exe, name: "alice", db: db}
	// CI 里几个包的测试共用一个库，别的测试也可能登录过 "alice"：连 PG 时名字带上时间，
	// 这个玩家的钱包就只会是这一局挣出来的。
	if db != "" {
		c.name = "alice-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}

	// 钥匙和服务凭据都由 gated 生成（它不覆盖已有的文件，这里都是新文件）。
	key := filepath.Join(dir, "gate.key")
	token := filepath.Join(dir, "service.token")
	for _, args := range [][]string{{"-genkey", key}, {"-gen-service-token", token}} {
		if out, err := exec.Command(bin["gated"], args...).CombinedOutput(); err != nil {
			t.Fatalf("gated %v: %v\n%s", args, err, out)
		}
	}
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	c.service = strings.TrimSpace(string(raw))

	// 真的 apid 时 gated 也连这个库：钱包那一行引用 player(id)，登录的人得在同一个库里。
	store := "memory"
	if db != "" {
		store = db
	}
	c.gated = c.startHTTP(t, "gated", bin["gated"], "-db", store, "-allow-dev-signin",
		"-service-token", token, "-key", key)
	// 等它们起来用的是探活那一条（两个真进程的 `GET /v1/health` 接线由此有人看着：gated 连着库、
	// apid 连着 PG）。
	waitHTTP(t, c.gated+"/v1/health", http.StatusOK)

	if db == "" {
		c.fakeApid(t)
	} else {
		c.apidBin = bin["apid"]
		// 录像目录和 matchd 的同一个：对账（`-reconcile-every`）要在这里找 `<battle>.wrpl`。
		c.api = c.startHTTP(t, "apid", bin["apid"], append([]string{"-db", db, "-gate", c.gated,
			"-service-token", token, "-record-dir", c.records}, apidArgs...)...)
		waitHTTP(t, c.api+"/v1/health", http.StatusOK)
	}

	c.match = c.startHTTP(t, "matchd", bin["matchd"], append([]string{"-gate", c.gated,
		"-service-token", token, "-ticket-key", key + ".pub", "-roomd", bin["roomd"],
		"-wasm", c.wasm, "-bot-seat", botSeatPath(), "-room-ports", roomPorts,
		"-record-dir", c.records,
		// 和闸表第 28 条同一套：1 秒后补位、不接管、480 Hz、最多 20,000 tick。
		"-fill-after", "1s", "-abandon-after", "0", "-hz", "480", "-ticks", strconv.FormatUint(ticks, 10),
		"-bot-nodes", "900", "-api", c.api}, matchdArgs...)...)
	waitHTTP(t, c.match+"/v1/queue", http.StatusMethodNotAllowed)
	// TempDir 的清理排在所有 cleanup 之后。在那之前先等每一局 roomd 都退了：收场之后
	// 它还要等 bot 退（最多 5 秒），而 Windows 不许删一个正在跑的 exe —— 否则清理
	// TempDir 会红在和被测的东西无关的地方。这条 cleanup 最后登记，所以在杀掉 matchd
	// （roomd 的父进程）的那些之前跑。
	t.Cleanup(func() {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			opened := len(regexp.MustCompile(`match\s+room \d+ on `).FindAllString(c.log("matchd"), -1))
			closed := len(regexp.MustCompile(`match\s+room \d+ closed: `).FindAllString(c.log("matchd"), -1))
			if closed >= opened {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	return c
}

// fakeApid 是 apid 的替身：只收带服务凭据的 POST，把两次调用的参数原样记下来，回 200
// （`c.answer` 可以改掉每一次的回答：验 roomd 的重试那条闸用）。
func (c *chain) fakeApid(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/v1/cosmetic/worn":
				// 撮合器开局前带着那个人的会话来问（替身不查会话：是不是本人，真 apid 的事）。
				code, body := http.StatusOK, ""
				if c.wornFor != nil {
					k, msg := c.wornFor(strings.TrimPrefix(r.Header.Get("Authorization"), "Session "))
					code, body = http.StatusOK, msg
					if k != 0 {
						code = k
					}
				}
				if code == http.StatusOK {
					fmt.Fprint(w, body)
				} else {
					http.Error(w, body, code)
				}
			case "/v1/battle/roster":
				// 名册 = 开局那一次 start 收到的席位和 worn，原样发回：`<席位> <账号> <id,id… 或 ->`。
				c.mu.Lock()
				defer c.mu.Unlock()
				battle := r.URL.Query().Get("battle")
				for _, s := range c.starts {
					if s["battle"] != battle {
						continue
					}
					players, worn := strings.Split(s["players"], ","), strings.Split(s["worn"], ",")
					for seat, who := range players {
						look := "-"
						if seat < len(worn) && worn[seat] != "" {
							look = strings.ReplaceAll(worn[seat], ":", ",")
						}
						fmt.Fprintf(w, "%s %s %s\n", strconv.Itoa(seat), who, look)
					}
					return
				}
				http.Error(w, "no such battle", http.StatusNotFound)
			default:
				http.NotFound(w, r)
			}
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Service "+c.service {
			http.Error(w, "a service credential is required", http.StatusUnauthorized)
			return
		}
		q := map[string]string{}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		var calls *[]map[string]string
		code, body := http.StatusOK, ""
		switch r.URL.Path {
		case "/v1/battle/start":
			calls, body = &c.starts, "started"
		case "/v1/battle/settle":
			calls, body = &c.settles, "settled"
		default:
			http.NotFound(w, r)
			return
		}
		*calls = append(*calls, q)
		if c.answer != nil {
			if k, msg := c.answer(r.URL.Path, len(*calls)); k != 0 {
				code, body = k, msg
			}
		}
		if code == http.StatusOK {
			fmt.Fprintln(w, body)
		} else {
			http.Error(w, body, code)
		}
	}))
	t.Cleanup(srv.Close)
	c.api = srv.URL
}

// start 起一个宿主进程，日志写到 `dir/<name>.log`，测试结束时收掉。
func (c *chain) start(t *testing.T, name, bin string, args ...string) {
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
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = log.Close()
	})
}

// startHTTP 起一个 HTTP 宿主（gated / apid / matchd），**端口让内核挑**（§6 第 34 条）：`-listen 127.0.0.1:0 -addr-file <文件>`，
// 宿主听上之后把真正在听的地址写进文件（一行 `http=…`），这里等到它才回 `http://<地址>`（也记在 `c.addrs[name]`）。
// 探活（`waitHTTP`）由调用方做：三个宿主没有凭据时应答的码不一样。`args` 里不要再给 `-listen`。
func (c *chain) startHTTP(t *testing.T, name, bin string, args ...string) string {
	t.Helper()
	file, listen := c.httpListen(name)
	c.start(t, name, bin, append(listen, args...)...)
	return c.awaitHTTP(t, name, file)
}

// httpListen / awaitHTTP 是 `startHTTP` 的两半，给要自己起进程的调用方（`startTracked`）：前者是 `-listen 127.0.0.1:0
// -addr-file <文件>` 那几个参数（放在别的参数前面），后者在进程起来之后等文件、回 `http://<地址>`。
func (c *chain) httpListen(name string) (file string, args []string) {
	file = filepath.Join(c.dir, name+".addr")
	return file, []string{"-listen", "127.0.0.1:0", "-addr-file", file}
}

func (c *chain) awaitHTTP(t *testing.T, name, file string) string {
	t.Helper()
	addr := testutil.ReadAddrFile(t, file, 15*time.Second, "http")["http"]
	if c.addrs == nil {
		c.addrs = map[string]string{}
	}
	c.addrs[name] = addr
	return "http://" + addr
}

// signIn 以 `c.name` 再登录一次，回新会话的 hex（roomcli 那个会话没有留在 chain 里）：玩家打完一局之后
// 自己问战绩、要录像，用的就是这样的会话。
func (c *chain) signIn(t *testing.T) string {
	t.Helper()
	resp, err := http.Post(c.gated+"/v1/signin?platform=dev&id="+url.QueryEscape(c.name), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := regexp.MustCompile(`(?m)^session ([0-9a-f]+)$`).FindStringSubmatch(string(body))
	if resp.StatusCode != http.StatusOK || m == nil {
		t.Fatalf("signing in as %q again: %s %q", c.name, resp.Status, body)
	}
	return m[1]
}

// play 让 roomcli 以 dev 平台登录（名字是 `c.name`）、排队、和补位的 bot 把一局打完。
// 返回它最后那一行的几个数：席位、tick、终局哈希、赢家。
func (c *chain) play(t *testing.T) (seat, tick, winner int, hash string) {
	t.Helper()
	p, err := c.playAs(c.name)
	if err != nil {
		t.Fatalf("%v\n%s", err, c.log("matchd"))
	}
	c.player = p.player
	return p.seat, p.tick, p.winner, p.hash
}

// playOutcome 是 roomcli 打完一局之后报出来的几个数：它登录成的 player id，和它最后
// 那一行的席位、tick、终局哈希、赢家。
type playOutcome struct {
	player     uint64
	seat, tick int
	winner     int
	hash       string
	battle     string // 排队的回答里带的对局号（`battle`）
	roster     string // roomcli 向 apid 换来的名册，一行印下：`<席位>=<账号>:<id,id… 或 ->`，空格隔开
	room       int    // 排队的回答里带的房间号
	addr       string // 和那个房间的地址（`127.0.0.1:端口`）
}

// playAs 和 `play` 一样，登录的名字由调用方给。它不碰 `t`、不写 `c`（除了读地址），
// 所以几个 goroutine 可以同时跑它：一个人一个 roomcli。
func (c *chain) playAs(name string) (playOutcome, error) {
	var p playOutcome
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(c.dir, "roomcli"+c.exe),
		"-wasm", c.wasm, "-match", c.match, "-gate", c.gated, "-api", c.api, "-signin", name, "-expect", "")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return p, fmt.Errorf("roomcli %s: %w\n%s", name, err, out)
	}
	text := string(out)
	who := regexp.MustCompile(`signed in as "` + regexp.QuoteMeta(name) + `": player (\d+)`).
		FindStringSubmatch(text)
	if who == nil {
		return p, fmt.Errorf("roomcli %s never signed in:\n%s", name, text)
	}
	fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=\d+ rejects=(\d+)`).
		FindStringSubmatch(text)
	if fin == nil {
		return p, fmt.Errorf("roomcli %s did not finish the match:\n%s", name, text)
	}
	if fin[5] != "0" {
		return p, fmt.Errorf("the server rejected %s of roomcli %s's messages:\n%s", fin[5], name, text)
	}
	if p.player, err = strconv.ParseUint(who[1], 10, 64); err != nil {
		return p, err
	}
	if q := regexp.MustCompile(`client\s+queued as account \d+: room (\d+) seat \d+ at (\S+) battle (\S+)`).
		FindStringSubmatch(text); q != nil {
		p.room, _ = strconv.Atoi(q[1])
		p.addr = q[2]
		p.battle = q[3]
	}
	if ro := regexp.MustCompile(`client\s+roster battle \S+: (.+)`).FindStringSubmatch(text); ro != nil {
		p.roster = ro[1]
	}
	p.seat, _ = strconv.Atoi(fin[1])
	p.tick, _ = strconv.Atoi(fin[2])
	p.winner, _ = strconv.Atoi(fin[4])
	p.hash = fin[3]
	return p, nil
}

// calls 是替身到此刻收到的调用。
func (c *chain) calls() (starts, settles []map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]string(nil), c.starts...), append([]map[string]string(nil), c.settles...)
}

// awaitSettle 等到有 `n` 次结算（roomd 失败会退避重试，所以可能多于一次）。
func (c *chain) awaitSettle(t *testing.T, n int) []map[string]string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, settles := c.calls()
		if len(settles) >= n {
			return settles
		}
		if time.Now().After(deadline) {
			t.Fatalf("apid received %d settles by now, want %d:\n%s", len(settles), n, c.log("matchd"))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// awaitLog 等一个宿主的日志里出现匹配 `re` 的那一行（roomd 收场之后才上报，那一行由
// matchd 转发，可能比替身收到调用晚一点），回那一行。
func (c *chain) awaitLog(t *testing.T, name, re string) string {
	t.Helper()
	rx := regexp.MustCompile(re)
	deadline := time.Now().Add(20 * time.Second)
	for {
		if line := rx.FindString(c.log(name)); line != "" {
			return line
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never logged %q:\n%s", name, re, c.log(name))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// log 是一个宿主到目前为止的日志（失败时打印）。
func (c *chain) log(name string) string {
	b, _ := os.ReadFile(filepath.Join(c.dir, name+".log"))
	return string(b)
}

// 结算是幂等的：roomd 重试第二次，apid 回 "already settled"，金币只发一次 —— 那是
// `svc/econ` 的事。这里核对的是替身收到的那两次调用的**内容**。
func TestMatchSettlesThroughApid(t *testing.T) {
	c := newChain(t, "")
	seat, tick, winner, hash := c.play(t)
	settles := c.awaitSettle(t, 1)
	starts, _ := c.calls()

	if len(starts) != 1 {
		t.Fatalf("apid recorded %d battle starts, want 1: %v", len(starts), starts)
	}
	// 席位 0 是排队的这个人，席位 1 是补位的 bot（0）。
	if want := fmt.Sprintf("%d,0", c.player); starts[0]["players"] != want {
		t.Fatalf("battle %s was started for players %q, want %q",
			starts[0]["battle"], starts[0]["players"], want)
	}
	if len(settles) != 1 {
		t.Fatalf("apid recorded %d settles, want 1: %v", len(settles), settles)
	}
	got := settles[0]
	if got["battle"] != starts[0]["battle"] {
		t.Fatalf("the room settled battle %q, but matchd started %q", got["battle"], starts[0]["battle"])
	}
	if got["winner"] != strconv.Itoa(winner) {
		t.Fatalf("the room reported winner %q, the client saw %d", got["winner"], winner)
	}
	if got["tick"] == "0" || got["tick"] == "" {
		t.Fatalf("the room reported end tick %q", got["tick"])
	}
	// roomd 报的是 `%#016x`；客户端独立跑的是同一份 sim，终局哈希必须一样。
	if got["hash"] != hash {
		t.Fatalf("the room reported final hash %s, the client computed %s", got["hash"], hash)
	}
	if got["tick"] != strconv.Itoa(tick) {
		t.Fatalf("the room reported end tick %s, the client stopped at %d", got["tick"], tick)
	}
	if seat != 0 {
		t.Fatalf("the only human got seat %d, want 0 (the bot fills seat 1)", seat)
	}
}

// 几个局同时开、同时收：正式运行时一台 matchd 上一直是这样，之前却只有一局一局的测试。
// `people` 个人几乎同时排队（`playAll`），凑出来的每一局各自结算；`checkRooms` 核对替身收到的
// start 和 settle 一样多、局号互不相同、每个人恰好出现在一局里、坐的就是他 roomcli 里那个席位、
// 每一局报上来的赢家 / tick / 哈希和那一局里的客户端看到的是同一组、收场那一行在日志里是完整的。
// 凑成 4 局两个人一局还是 8 局一个人加 bot，取决于排队的人到得多齐（1 秒后补位），两种都算：
// 这里量的是同时开的那几局互不干扰。
const people = 8

// 两个真人按 golden 脚本打的那一局不会自己结束，跑满 20,000 tick（480 Hz 下 42 秒）才以
// winner −1 收场；几局同时跑的测试量的是同时开、同时收，不是那一局有多长，所以把上限调到
// 1,200（2.5 秒）。
const severalRoomsTicks = 1200

// 房间的端口由内核挑（`-room-ports 0`，matchd 的默认）：matchd 让 roomd 听 `127.0.0.1:0`，roomd 把真地址
// 写进一个文件（`-addr-file`），matchd 等到它、连得通才把地址交给排队的人。以前是 matchd 从一个基数往上数着给 ——
// 数到的号没人保证是空的：给出去到 roomd 去听之间，别的连接可以把它当源端口占掉（第 119 次运行 room 4
// `bind: address already in use`，§6 第 34 条）。这里核对：每个排队的人拿到的房间地址端口不小于 1024（内核挑的号
// 不会比这小；matchd 自己从 0 数起会给第 2 个房间 1、第 3 个 2）、同一个房间的人拿到的是同一个地址、几局的互不相同、
// matchd 日志里"这一局开在"的地址和 roomd 自己报的 `listen` 都是它。
func TestMatchdRoomsListenOnKernelPorts(t *testing.T) {
	c := newChainPorts(t, "", severalRoomsTicks, "0")
	outcomes := c.playAll(t)
	rooms := map[int]string{} // 房间号 → 排队的人拿到的地址
	for _, p := range outcomes {
		_, portText, err := net.SplitHostPort(p.addr)
		port, parseErr := strconv.Atoi(portText)
		if err != nil || parseErr != nil || port < 1024 {
			t.Fatalf("a player was sent to room address %q, want a port the kernel picked:\n%s", p.addr, c.log("matchd"))
		}
		if addr, ok := rooms[p.room]; ok && addr != p.addr {
			t.Fatalf("room %d was handed out as %s and %s:\n%s", p.room, addr, p.addr, c.log("matchd"))
		}
		rooms[p.room] = p.addr
		on := regexp.MustCompile(fmt.Sprintf(`match\s+room %d on %s`, p.room, regexp.QuoteMeta(p.addr)))
		listen := regexp.MustCompile(fmt.Sprintf(`room %d\s+\| [0-9:.]+\s+listen\s+%s`, p.room, regexp.QuoteMeta(p.addr)))
		if !on.MatchString(c.log("matchd")) || !listen.MatchString(c.log("matchd")) {
			t.Fatalf("matchd's log does not say room %d is on %s both places:\n%s", p.room, p.addr, c.log("matchd"))
		}
	}
	seen := map[string]int{}
	for room, addr := range rooms {
		if other, ok := seen[addr]; ok {
			t.Fatalf("rooms %d and %d were given the same address %s:\n%s", other, room, addr, c.log("matchd"))
		}
		seen[addr] = room
	}
	if len(rooms) < 2 {
		t.Fatalf("%d room(s) opened; the test wants at least two to compare ports", len(rooms))
	}
}

// roomd 自己那一半：`-listen 127.0.0.1:0 -addr-file <文件>` → 文件里是它真正在听的地址，和日志里 `listen` 那一行
// 一样，而且连接连得上（文件出现就说明已经在听了，不是"马上要听"）。
func TestRoomdWritesTheAddressItListensOn(t *testing.T) {
	c, _ := buildHosts(t)
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	roomd := filepath.Join(c.dir, "roomd"+exe)
	build := exec.Command("go", "build", "-o", roomd, "./hosts/roomd")
	build.Dir = simhost.RepoRoot()
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build roomd: %v\n%s", err, msg)
	}
	file := filepath.Join(c.dir, "roomd.addr")
	// 没有客户端来它就等着；这里只要它听上、把地址写下来。
	c.start(t, "roomd9", roomd, "-listen", "127.0.0.1:0", "-addr-file", file, "-wasm", c.wasm, "-hz", "480")
	deadline := time.Now().Add(10 * time.Second)
	var addr string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(file); err == nil {
			addr = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if addr == "" {
		t.Fatalf("roomd did not write %s within 10 s:\n%s", file, c.log("roomd9"))
	}
	if _, port, _ := net.SplitHostPort(addr); port == "" || port == "0" {
		t.Fatalf("roomd wrote %q, want the address it listens on", addr)
	}
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("roomd says it listens on %s but does not: %v\n%s", addr, err, c.log("roomd9"))
	}
	_ = conn.Close()
	if !strings.Contains(c.log("roomd9"), "listen   "+addr) {
		t.Fatalf("roomd's log does not say it listens on %s:\n%s", addr, c.log("roomd9"))
	}
}

func TestMatchdRunsSeveralRoomsAtOnce(t *testing.T) {
	begin := time.Now()
	c := newChainTicks(t, "", severalRoomsTicks)
	t.Logf("chain up after %s", time.Since(begin).Round(time.Millisecond))
	outcomes := c.playAll(t)
	t.Logf("everyone finished after %s", time.Since(begin).Round(time.Millisecond))
	starts, _ := c.checkRooms(t, outcomes, "matchd")
	rooms := len(starts)

	// 房间（roomd 子进程）最后都以 exit 0 关掉。
	closed := regexp.MustCompile(`match\s+room \d+ closed: exit 0`)
	deadline := time.Now().Add(20 * time.Second)
	for len(closed.FindAllString(c.log("matchd"), -1)) < rooms {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d rooms closed cleanly:\n%s", len(closed.FindAllString(c.log("matchd"), -1)), rooms, c.log("matchd"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("%d people, %d rooms, all settled", people, rooms)
}

// 同一件事换成正式的形状（`matchd -battle`）：几局同时开在**一个** battled 进程里，开局请求
// 同时打到它的控制接口，收场的事实由它各自报给 apid；收完之后它里面一间房都不剩。
func TestMatchdRunsSeveralRoomsAtOnceOnBattled(t *testing.T) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	c.service = strings.TrimSpace(string(raw))
	c.name = "alice"
	c.gated = c.startHTTP(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key)
	waitHTTP(t, c.gated+"/v1/whoami", http.StatusUnauthorized)
	c.fakeApid(t)
	// matchd 带 `-api` 时会让 battled 录下每一局（对账要从录像放）：给它一个目录。
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", filepath.Join(c.dir, "records"))
	c.match = c.startHTTP(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api,
		"-service-token", token, "-gate", c.gated, "-ticket-key", key+".pub",
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", strconv.Itoa(severalRoomsTicks))
	waitHTTP(t, c.match+"/v1/queue", http.StatusMethodNotAllowed)

	outcomes := c.playAll(t)
	starts, _ := c.checkRooms(t, outcomes, "battled")
	// 每一局都是 matchd 叫这个 battled 开的，收场之后它的房间表空了。
	if n := len(regexp.MustCompile(`battle\s+room \d+ opened by matchd`).FindAllString(c.log("battled"), -1)); n != len(starts) {
		t.Fatalf("battled opened %d rooms for matchd, want %d:\n%s", n, len(starts), c.log("battled"))
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		rooms := c.roomsOn(t, "http://"+bp.control, token)
		if len(rooms) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled still lists rooms %v after every match settled:\n%s", rooms, c.log("battled"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("%d people, %d rooms on battled, all settled", people, len(starts))
}

// playAll 让 `people` 个 roomcli 几乎同时排队（名字是 `c.name-0`、`-1`…），等它们都打完。
func (c *chain) playAll(t *testing.T) []playOutcome {
	t.Helper()
	outcomes := make([]playOutcome, people)
	errs := make([]error, people)
	var wg sync.WaitGroup
	for i := range people {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outcomes[i], errs[i] = c.playAs(fmt.Sprintf("%s-%d", c.name, i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("person %d: %v\n%s", i, err, c.log("matchd")+c.log("battled"))
		}
	}
	return outcomes
}

// checkRooms 核对 `playAll` 打出来的那几局和替身 apid 收到的一致（见 `TestMatchdRunsSeveralRoomsAtOnce`）。
// `settleLog` 是打 `settle   <battle>: settled` 那一行的宿主的日志名：roomd 模式下是 matchd（它转发
// roomd 的输出），`-battle` 模式下是 battled。回替身收到的开局和结算。
func (c *chain) checkRooms(t *testing.T, outcomes []playOutcome, settleLog string) (starts, settles []map[string]string) {
	t.Helper()
	starts, _ = c.calls()
	rooms := len(starts)
	if rooms < 2 || rooms > people {
		t.Fatalf("%d people were put into %d rooms, want 2..%d:\n%s", people, rooms, people, c.log("matchd")+c.log("battled"))
	}
	byBattle := map[string]map[string]string{}
	inRoom := map[uint64]string{} // player id → 它所在的那一局
	for _, s := range starts {
		if byBattle[s["battle"]] != nil {
			t.Fatalf("two rooms were started as battle %s", s["battle"])
		}
		byBattle[s["battle"]] = s
		for seat, id := range strings.Split(s["players"], ",") {
			if id == "0" {
				continue // 补位的 bot
			}
			account, err := strconv.ParseUint(id, 10, 64)
			if err != nil {
				t.Fatalf("battle %s was started for players %q: %v", s["battle"], s["players"], err)
			}
			if other, dup := inRoom[account]; dup {
				t.Fatalf("player %d is in both battle %s and battle %s", account, other, s["battle"])
			}
			inRoom[account] = s["battle"]
			var o *playOutcome
			for i := range outcomes {
				if outcomes[i].player == account {
					o = &outcomes[i]
				}
			}
			if o == nil {
				t.Fatalf("battle %s seats player %d, but nobody signed in as them", s["battle"], account)
			}
			if o.seat != seat {
				t.Fatalf("battle %s puts player %d at seat %d, but their client sat at seat %d",
					s["battle"], account, seat, o.seat)
			}
		}
	}
	if len(inRoom) != people {
		t.Fatalf("%d of %d people got a room:\n%s", len(inRoom), people, c.log("matchd")+c.log("battled"))
	}

	settles = c.awaitSettle(t, rooms)
	if len(settles) != rooms {
		t.Fatalf("apid recorded %d settles for %d rooms: %v", len(settles), rooms, settles)
	}
	for _, s := range settles {
		start := byBattle[s["battle"]]
		if start == nil {
			t.Fatalf("battle %s was settled, but never started", s["battle"])
		}
		for id := range strings.SplitSeq(start["players"], ",") {
			if id == "0" {
				continue
			}
			account, _ := strconv.ParseUint(id, 10, 64)
			for _, o := range outcomes {
				if o.player != account {
					continue
				}
				for what, want := range map[string]string{
					"winner": strconv.Itoa(o.winner), "tick": strconv.Itoa(o.tick), "hash": o.hash,
				} {
					if s[what] != want {
						t.Fatalf("battle %s reported %s=%s, its client saw %s", s["battle"], what, s[what], want)
					}
				}
			}
		}
	}
	// 几个房间的输出同时写进同一份日志：每一局收场那一行都要是完整的。
	for battle := range byBattle {
		c.awaitLog(t, settleLog, `settle\s+`+regexp.QuoteMeta(battle)+`: settled \(winner seat -?\d+\)`)
	}
	return starts, settles
}

// roomsOn 问一个 battled 现在开着哪几个房间（`GET /v1/rooms`，服务凭据）。
func (c *chain) roomsOn(t *testing.T, control, token string) []uint64 {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, control+"/v1/rooms", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Service "+c.service)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		Rooms []uint64 `json:"rooms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s/v1/rooms: %s %v", control, resp.Status, err)
	}
	return got.Rooms
}

// 房间收场时录下的那一份 `.wrpl`，用 `worms.ReplayOutcome` 在另一个实例上放一遍，报出来的
// 三个事实和它报给 apid 的一样 —— 对账从录像重新结算（`apid -reconcile -record-dir`）靠的
// 就是这一点。这一局的赢家来自 `GameOver` 那条事件（是打完的，不是被 tick 上限收掉的）。
func TestReplayYieldsTheRoomsFacts(t *testing.T) {
	c := newChain(t, "")
	c.play(t)
	settles := c.awaitSettle(t, 1)
	battle := settles[0]["battle"]
	// 录像在收场之后才落盘（写完之前是临时文件）：等 roomd 那一行。
	c.awaitLog(t, "matchd", `record\s+\S+`+regexp.QuoteMeta(battle+`.wrpl`)+`\s+\d+ bytes`)
	file, err := os.ReadFile(filepath.Join(c.records, battle+".wrpl"))
	if err != nil {
		t.Fatalf("matchd did not record %s: %v\n%s", battle, err, c.log("matchd"))
	}

	mod, err := simhost.Load(context.Background(), c.wasm)
	if err != nil {
		t.Fatal(err)
	}
	in, err := mod.Instance(context.Background(), "replay")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := worms.ReplayOutcome(in, file)
	if err != nil {
		t.Fatalf("replaying %s: %v", battle, err)
	}
	if out.Winner != 0 && out.Winner != 1 {
		t.Fatalf("the recording ends with winner %d, want the team that won the match", out.Winner)
	}
	for what, want := range map[string]string{
		"winner": strconv.Itoa(int(out.Winner)),
		"tick":   strconv.Itoa(int(out.Tick)),
		"hash":   fmt.Sprintf("0x%016x", out.Hash),
	} {
		if settles[0][what] != want {
			t.Fatalf("the room reported %s=%s, the recording replays to %s", what, settles[0][what], want)
		}
	}
}

// 真 apid + PostgreSQL：那一行 battle_record 从 'running' 变成 'settled'，赢家席位和终局
// 哈希是房间报上来的，排队的这个人拿到一局的金币（赢 30、输 10），流水里正好一条。
func TestSettlementReachesTheDatabase(t *testing.T) {
	db := pgschema.TestURL(t)
	c := newChain(t, db)
	seat, _, winner, hash := c.play(t)

	// 结算成功的那一行由 roomd 打、matchd 转发：`settle   <battle>: settled (winner seat N)`。
	deadline := time.Now().Add(20 * time.Second)
	var battle string
	var reported int
	for battle == "" {
		m := regexp.MustCompile(`settle\s+(\S+): settled \(winner seat (-?\d+)\)`).FindStringSubmatch(c.log("matchd"))
		if m != nil {
			battle, reported = m[1], atoi(t, m[2])
		} else if time.Now().After(deadline) {
			t.Fatalf("roomd never settled through apid:\n%s", c.log("matchd"))
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if reported != winner {
		t.Fatalf("roomd settled winner seat %d, the client saw %d", reported, winner)
	}
	settledInDatabase(t, db, battle, c.player, seat, winner, hash)

	// 打完这一局，玩家自己问战绩（`GET /v1/matches`，带会话）：第一行就是这一局，结果对他来说是对的。
	// 再登录一次拿一个新会话（roomcli 那个会话没有留在 chain 里）。
	session := c.signIn(t)
	req, _ := http.NewRequest(http.MethodGet, c.api+"/v1/matches?limit=5", nil)
	req.Header.Set("Authorization", "Session "+session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	result := "loss"
	if winner == seat {
		result = "win"
	}
	want := fmt.Sprintf("battle %s settled %s %d ", battle, result, seat)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), want) {
		t.Fatalf("GET /v1/matches after the match: %s %q, want it to start with %q", resp.Status, body, want)
	}

	// 同一个会话再要这一局的录像（`GET /v1/replay?battle=…`）：拿到的字节和落盘的那份 `.wrpl` 一样。
	c.awaitLog(t, "matchd", `record\s+\S+`+regexp.QuoteMeta(battle+".wrpl")+`\s+\d+ bytes`)
	file, err := os.ReadFile(filepath.Join(c.records, battle+".wrpl"))
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodGet, c.api+"/v1/replay?battle="+battle, nil)
	req.Header.Set("Authorization", "Session "+session)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != string(file) {
		t.Fatalf("GET /v1/replay after the match: %s, %d bytes; want 200 and the %d bytes matchd recorded", resp.Status, len(body), len(file))
	}

	// 手上要录像的命令：`roomcli -fetch-replay <battle>` —— 登录、向 apid 要、落成一个文件，不连房间、不装 wasm。
	fetched := filepath.Join(t.TempDir(), "fetched.wrpl")
	roomcli := filepath.Join(c.dir, "roomcli"+c.exe)
	if msg, err := exec.Command(roomcli, "-gate", c.gated, "-signin", c.name, "-api", c.api,
		"-fetch-replay", battle, "-o", fetched).CombinedOutput(); err != nil {
		t.Fatalf("roomcli -fetch-replay: %v\n%s\n%s", err, msg, c.log("matchd"))
	}
	if got, err := os.ReadFile(fetched); err != nil || string(got) != string(file) {
		t.Fatalf("roomcli -fetch-replay wrote %d bytes (%v); want the %d bytes matchd recorded", len(got), err, len(file))
	}
	// 带 `-play`：落盘之后接着放，放到底的哈希就是房间报的那个（真 gated、真 apid、真录像，不是替身）。
	playOut, perr := exec.Command(roomcli, "-gate", c.gated, "-signin", c.name, "-api", c.api, "-wasm", c.wasm,
		"-fetch-replay", battle, "-o", fetched+".play", "-play", "-expect", hash).CombinedOutput()
	if perr != nil {
		t.Fatalf("roomcli -fetch-replay -play: %v\n%s\n%s", perr, playOut, c.log("matchd"))
	}
	// 不是自己的局（或者没有这一局）：apid 回 404，roomcli 原话说出来、退 2。
	if msg, err := exec.Command(roomcli, "-gate", c.gated, "-signin", c.name, "-api", c.api,
		"-fetch-replay", "no-such-battle", "-o", fetched+".no").CombinedOutput(); err == nil || !strings.Contains(string(msg), "no such battle") {
		t.Fatalf("roomcli -fetch-replay for a battle that does not exist: %v\n%s\nwant exit 2 and apid's words", err, msg)
	}
}

// 同一条链路换成 battled（`matchd -battle`，房间在另一个进程里打）：开局的记录还是 matchd 报给 apid，
// 收场的事实由 battled 报（`roomutil.Settle`，和 roomd 同一份代码）。库里那一行照样要变 'settled'、
// 赢家拿到金币、一条流水 —— 上面那条走的是 roomd，正式形状是这一条。只在设了 `PG_TEST_URL` 时跑
// （CI，本机 `scripts/pg-local.sh`）。
func TestBattledSettlementReachesTheDatabase(t *testing.T) {
	db := pgschema.TestURL(t)
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	c.gated = c.startHTTP(t, "gated", bin["gated"], "-db", db, "-allow-dev-signin", "-service-token", token, "-key", key)
	waitHTTP(t, c.gated+"/v1/whoami", http.StatusUnauthorized)

	// 录像目录和 battled 的同一个：玩家经 `GET /v1/replay` 拿的就是 battled 落在这里的那份。
	records := filepath.Join(c.dir, "records")
	c.api = c.startHTTP(t, "apid", bin["apid"], "-db", db, "-gate", c.gated, "-service-token", token,
		"-record-dir", records)
	waitHTTP(t, c.api+"/v1/wallet", http.StatusUnauthorized)

	// matchd 带 `-api` 时会要 battled 录下每一局（对账要从录像放）：给它一个目录。
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", records)
	c.match = c.startHTTP(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api, "-service-token", token,
		"-gate", c.gated, "-ticket-key", key+".pub",
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, c.match+"/v1/queue", http.StatusMethodNotAllowed)

	// 账号模式下名字带上时间：CI 里几个包共用一个库，这个玩家的钱包就只会是这一局挣出来的。
	c.name = "alice-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	seat, _, winner, hash := c.play(t)

	// 结算成功的那一行由 battled 打：`settle   <battle>: settled (winner seat N)`。
	deadline := time.Now().Add(20 * time.Second)
	var battle string
	var reported int
	for battle == "" {
		m := regexp.MustCompile(`settle\s+(\S+): settled \(winner seat (-?\d+)\)`).FindStringSubmatch(c.log("battled"))
		if m != nil {
			battle, reported = m[1], atoi(t, m[2])
		} else if time.Now().After(deadline) {
			t.Fatalf("battled never settled through apid:\n%s", c.log("battled"))
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if reported != winner {
		t.Fatalf("battled settled winner seat %d, the client saw %d", reported, winner)
	}
	settledInDatabase(t, db, battle, c.player, seat, winner, hash)
	// 录像也在（对账兜底要它）：收场之后才写，等一会儿。
	var file []byte
	for deadline = time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var err error
		if file, err = os.ReadFile(filepath.Join(records, battle+".wrpl")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled did not record %s into %s:\n%s", battle, records, c.log("battled"))
		}
	}
	// 玩家经 apid 拿到的就是这一份（`GET /v1/replay`，带会话）：battled 录的、apid 读的是同一个目录。
	replay := c.signIn(t)
	req, _ := http.NewRequest(http.MethodGet, c.api+"/v1/replay?battle="+battle, nil)
	req.Header.Set("Authorization", "Session "+replay)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != string(file) {
		t.Fatalf("GET /v1/replay after the match: %s, %d bytes; want 200 and the %d bytes battled recorded", resp.Status, len(body), len(file))
	}
}

// settledInDatabase 去库里看这一局：`battle_record` 那一行是 'settled'、赢家 / tick / 哈希是房间报的，
// 这个玩家拿到他该拿的金币，而且只拿一次（一条 battle_reward 流水）。
func settledInDatabase(t *testing.T, db, battle string, player uint64, seat, winner int, hash string) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgschema.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var status string
	var gotWinner int
	var gotTick int64
	var gotHash *string
	err = pool.QueryRow(ctx, `SELECT status, winner_seat, end_tick, final_hash
		FROM battle_record WHERE battle_id = $1`, battle).Scan(&status, &gotWinner, &gotTick, &gotHash)
	if err != nil {
		t.Fatalf("battle %s: %v", battle, err)
	}
	if status != "settled" || gotWinner != winner || gotTick == 0 || gotHash == nil || *gotHash != hash {
		t.Fatalf("battle_record = %s winner=%d tick=%d hash=%v; want settled, winner %d, tick > 0, hash %s",
			status, gotWinner, gotTick, gotHash, winner, hash)
	}
	want := econ.RewardWin
	if winner != seat {
		want = econ.RewardRest
	}
	var coins int64
	if err := pool.QueryRow(ctx, `SELECT coins FROM player_currency WHERE player_id = $1`, player).
		Scan(&coins); err != nil {
		t.Fatalf("player %d has no wallet: %v", player, err)
	}
	if coins != want {
		t.Fatalf("player %d has %d coins after a match it %s, want %d", player, coins,
			map[bool]string{true: "won", false: "did not win"}[winner == seat], want)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM wallet_ledger
		WHERE player_id = $1 AND reason = 'battle_reward' AND ref_id = $2`, player, battle).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("player %d has %d battle_reward rows for %s, want 1", player, n, battle)
	}
}

// 真 apid + PostgreSQL + 录像，对账兜底（OVERVIEW §17.9 第 6 步）：一局开在库里（'running'），
// roomd 却一直没报上来（这里干脆另开一局、只走 /v1/battle/start）。`apid -reconcile
// -record-dir` 找到它的录像，从录像里算出赢家、tick、哈希，结算掉：那一行变 'settled'，
// 三个数是录像里的，赢家拿到金币；再对账一次它已经不在列表里、金币不再变（幂等）。
// 没有录像的那一局第一次只报出来（退 1），带上 `-reconcile-abort` 再对账就标成 'aborted'：
// 不发金币、退 0，之后再报结果也不结算。只在设了 `PG_TEST_URL` 时跑（CI）。
func TestReconcileSettlesAStuckBattleFromItsReplay(t *testing.T) {
	db := pgschema.TestURL(t)
	c := newChain(t, db)
	seat, tick, winner, hash := c.play(t)
	// 等这一局正常结算完、录像落盘：它是卡住的那一局的录像来源。
	battle := c.awaitLog(t, "matchd", `settle\s+(\S+): settled \(winner seat -?\d+\)`)
	c.awaitLog(t, "matchd", `record\s+\S+\.wrpl\s+\d+ bytes`)
	recorded := regexp.MustCompile(`settle\s+(\S+):`).FindStringSubmatch(battle)[1]
	replay, err := os.ReadFile(filepath.Join(c.records, recorded+".wrpl"))
	if err != nil {
		t.Fatalf("matchd did not record %s: %v", recorded, err)
	}

	ctx := context.Background()
	pool, err := pgschema.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// 两局只开不结：一局有录像（把上面那局的录像按它的 battle id 放一份），一局没有。
	stuck, bare := "stuck-"+c.name, "bare-"+c.name
	for id, players := range map[string]string{stuck: fmt.Sprintf("%d,0", c.player), bare: fmt.Sprintf("0,%d", c.player)} {
		if body := c.postService(t, "/v1/battle/start?battle="+id+"&players="+players); body != "started" {
			t.Fatalf("starting %s answered %q", id, body)
		}
	}
	if err := os.WriteFile(filepath.Join(c.records, stuck+".wrpl"), replay, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE battle_record SET started_at = now() - interval '2 hours'
		WHERE battle_id = ANY($1)`, []string{stuck, bare}); err != nil {
		t.Fatal(err)
	}
	coins := func() int64 {
		var n int64
		if err := pool.QueryRow(ctx, `SELECT coins FROM player_currency WHERE player_id = $1`, c.player).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := coins()

	out, code := c.reconcile(t)
	if code != 1 {
		t.Fatalf("apid -reconcile exited %d with an unreplayable battle around, want 1:\n%s", code, out)
	}
	wantLine := fmt.Sprintf("SETTLED winner=%d tick=%d hash=%s", winner, tick, hash)
	if !strings.Contains(out, "reconcile RUNNING battle="+stuck) || !strings.Contains(out, wantLine) {
		t.Fatalf("the report does not settle %s from its replay with %q:\n%s", stuck, wantLine, out)
	}
	if !strings.Contains(out, "reconcile RUNNING battle="+bare) || !strings.Contains(out, "NO REPLAY") {
		t.Fatalf("the report does not list %s as having no replay:\n%s", bare, out)
	}

	var status string
	var gotWinner int
	var gotTick int64
	var gotHash string
	err = pool.QueryRow(ctx, `SELECT status, winner_seat, end_tick, final_hash FROM battle_record
		WHERE battle_id = $1`, stuck).Scan(&status, &gotWinner, &gotTick, &gotHash)
	if err != nil {
		t.Fatal(err)
	}
	if status != "settled" || gotWinner != winner || gotTick != int64(tick) || gotHash != hash {
		t.Fatalf("battle_record for %s = %s winner=%d tick=%d hash=%s; want settled, %d, %d, %s",
			stuck, status, gotWinner, gotTick, gotHash, winner, tick, hash)
	}
	reward := int64(econ.RewardRest)
	if winner == seat {
		reward = econ.RewardWin
	}
	if after := coins(); after != before+reward {
		t.Fatalf("player %d had %d coins before the reconciliation and %d after, want +%d",
			c.player, before, after, reward)
	}

	// 再对账一次：结算过的不在列表里，金币不再变；没有录像的那一局还在（没带
	// -reconcile-abort，只报出来）。
	out, code = c.reconcile(t)
	if strings.Contains(out, "battle="+stuck) {
		t.Fatalf("the settled battle is still listed as running:\n%s", out)
	}
	if !strings.Contains(out, "battle="+bare) || code != 1 {
		t.Fatalf("without -reconcile-abort %s must still be reported and the exit code 1:\n%s", bare, out)
	}
	if after := coins(); after != before+reward {
		t.Fatalf("a second reconciliation moved the coins again: %d -> %d", before+reward, after)
	}

	// 带上 -reconcile-abort：没有录像的那一局标成 aborted —— 不发金币，这次没有没解决的了，
	// 退 0。之后再报结果也不结算（那一行已经不在 'running' 了）。
	out, code = c.reconcile(t, "-reconcile-abort")
	if !strings.Contains(out, "reconcile RUNNING battle="+bare) || !strings.Contains(out, "  ABORTED") {
		t.Fatalf("the report does not abort %s, which has no recording:\n%s", bare, out)
	}
	if code != 0 {
		t.Fatalf("apid -reconcile -reconcile-abort exited %d, want 0 (everything was handled):\n%s", code, out)
	}
	var endedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT status, ended_at FROM battle_record WHERE battle_id = $1`, bare).
		Scan(&status, &endedAt); err != nil {
		t.Fatal(err)
	}
	if status != "aborted" || endedAt == nil {
		t.Fatalf("battle_record for %s = %s, ended_at %v; want aborted with ended_at set", bare, status, endedAt)
	}
	if after := coins(); after != before+reward {
		t.Fatalf("aborting %s moved the coins: %d -> %d", bare, before+reward, after)
	}
	if body := c.postService(t, "/v1/battle/settle?battle="+bare+"&winner=1&tick=1&hash=0x0000000000000001"); body != "already settled" {
		t.Fatalf("settling the aborted battle %s answered %q, want \"already settled\"", bare, body)
	}
	if after := coins(); after != before+reward {
		t.Fatalf("a late result for the aborted battle %s moved the coins: %d -> %d", bare, before+reward, after)
	}

	// 第三次：两局都不在列表里了（别的测试可能在这个共用的库里留着别的局，只看这两局）。
	out, _ = c.reconcile(t, "-reconcile-abort")
	if strings.Contains(out, "battle="+stuck) || strings.Contains(out, "battle="+bare) {
		t.Fatalf("a settled and an aborted battle are still listed as running:\n%s", out)
	}
}

// 对账定时跑的接线（`apid -reconcile-every`，§17.9 第 6 步说的"每 10 分钟一次"）：真 apid 带着
// `-reconcile-every 1s -reconcile-abort` 起着，服务进程自己每一轮去对账，不用人手跑命令。两局开着
// 不结（一局有录像、一局没有），拨到两小时前，等 apid 的日志里出现那一轮：有录像的从录像结算
// （三个数是录像里的）、没有的标 aborted；金币只因为有录像的那一局变。只在设了 `PG_TEST_URL` 时跑。
func TestReconcileLoopSettlesAndAbortsStuckBattles(t *testing.T) {
	db := pgschema.TestURL(t)
	c := newChain(t, db, "-reconcile-every", "1s", "-reconcile-abort")
	seat, tick, winner, hash := c.play(t)
	battle := c.awaitLog(t, "matchd", `settle\s+(\S+): settled \(winner seat -?\d+\)`)
	c.awaitLog(t, "matchd", `record\s+\S+\.wrpl\s+\d+ bytes`)
	recorded := regexp.MustCompile(`settle\s+(\S+):`).FindStringSubmatch(battle)[1]
	replay, err := os.ReadFile(filepath.Join(c.records, recorded+".wrpl"))
	if err != nil {
		t.Fatalf("matchd did not record %s: %v", recorded, err)
	}

	ctx := context.Background()
	pool, err := pgschema.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	stuck, bare := "loop-stuck-"+c.name, "loop-bare-"+c.name
	for id, players := range map[string]string{stuck: fmt.Sprintf("%d,0", c.player), bare: fmt.Sprintf("0,%d", c.player)} {
		if body := c.postService(t, "/v1/battle/start?battle="+id+"&players="+players); body != "started" {
			t.Fatalf("starting %s answered %q", id, body)
		}
	}
	if err := os.WriteFile(filepath.Join(c.records, stuck+".wrpl"), replay, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE battle_record SET started_at = now() - interval '2 hours'
		WHERE battle_id = ANY($1)`, []string{stuck, bare}); err != nil {
		t.Fatal(err)
	}

	// 定时的那一轮：有录像的那局从录像结算（三个数是上面那一局的），没有的那局标 aborted。
	wantLine := fmt.Sprintf(`SETTLED winner=%d tick=%d hash=%s`, winner, tick, hash)
	c.awaitLog(t, "apid", wantLine)
	c.awaitLog(t, "apid", `battle=`+regexp.QuoteMeta(bare)+`[^\n]*\n[^\n]*ABORTED`)
	for id, want := range map[string]string{stuck: "settled", bare: "aborted"} {
		// aborted 的那一行没有赢家、没有 tick、没有哈希（没有结果可算）。
		var status string
		var w *int
		var tk *int64
		var h *string
		if err := pool.QueryRow(ctx, `SELECT status, winner_seat, end_tick, final_hash FROM battle_record
			WHERE battle_id = $1`, id).Scan(&status, &w, &tk, &h); err != nil {
			t.Fatal(err)
		}
		if status != want {
			t.Fatalf("battle_record for %s = %s, want %s", id, status, want)
		}
		if id == stuck && (w == nil || *w != winner || tk == nil || *tk != int64(tick) || h == nil || *h != hash) {
			t.Fatalf("battle_record for %s = winner=%v tick=%d hash=%v; want %d, %d, %s", stuck, w, tk, h, winner, tick, hash)
		}
	}
	var coins int64
	if err := pool.QueryRow(ctx, `SELECT coins FROM player_currency WHERE player_id = $1`, c.player).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	// 上面那一局 + 有录像的这一局：两次一样的奖励（赢家席位一样，真人都在席位 0）。
	want := 2 * int64(econ.RewardRest)
	if winner == seat {
		want = 2 * int64(econ.RewardWin)
	}
	if coins != want {
		t.Fatalf("player %d has %d coins after one played match and one settled from its replay, want %d", c.player, coins, want)
	}
}

// postService 以服务凭据 POST 到真 apid，回正文。
func (c *chain) postService(t *testing.T, path string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.api+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Service "+c.service)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s answered %d: %s", path, resp.StatusCode, body)
	}
	return strings.TrimSpace(string(body))
}

// reconcile 跑一次 `apid -reconcile -record-dir`（`args` 是多加的开关），回输出和退出码。
func (c *chain) reconcile(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(c.apidBin, append([]string{"-db", c.db, "-reconcile",
		"-record-dir", c.records, "-wasm", c.wasm}, args...)...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("apid -reconcile: %v\n%s", err, out)
		}
		code = exit.ExitCode()
	}
	return string(out), code
}

// roomd 结算失败会退避重试（"至少一次"的语义）：apid 暂时不应答（5xx）时隔 1 秒再报一次，
// 报的是同样的三个事实。被 apid 拒了（4xx：凭据错、这一局没开过）不重试 —— 重试只会重复
// 同一个错。六次都失败的那条路要等 31 秒，在 `hosts/roomd/settle_test.go` 里用假的等待量。
func TestSettleRetriesWhenApidIsDown(t *testing.T) {
	c := newChain(t, "")
	c.answer = func(path string, n int) (int, string) {
		if path == "/v1/battle/settle" && n == 1 {
			return http.StatusServiceUnavailable, "try again"
		}
		return 0, ""
	}
	c.play(t)
	settles := c.awaitSettle(t, 2)
	if len(settles) != 2 {
		t.Fatalf("apid recorded %d settles, want 2: %v", len(settles), settles)
	}
	if fmt.Sprint(settles[0]) != fmt.Sprint(settles[1]) {
		t.Fatalf("the retry reported %v, the first attempt %v", settles[1], settles[0])
	}
	c.awaitLog(t, "matchd", `settle\s+\S+: attempt 1 failed: 503 Service Unavailable try again \(retrying in 1s\)`)
	c.awaitLog(t, "matchd", `settle\s+\S+: settled \(winner seat -?\d+\)`)
	// 等 roomd 自己退干净再让 TempDir 收走它的可执行文件（Windows 不许删正在跑的 exe）。
	c.awaitLog(t, "matchd", `room 1 closed: exit 0`)
}

func TestSettleDoesNotRetryARefusal(t *testing.T) {
	c := newChain(t, "")
	c.answer = func(path string, n int) (int, string) {
		if path == "/v1/battle/settle" {
			return http.StatusBadRequest, `econ: no battle "b1" was ever started`
		}
		return 0, ""
	}
	c.play(t)
	c.awaitSettle(t, 1)
	c.awaitLog(t, "matchd", `settle\s+\S+: refused: 400 Bad Request econ: no battle "b1" was ever started`)
	// 第一次退避是 1 秒：等过它，替身不该再收到第二次。
	time.Sleep(1500 * time.Millisecond)
	if _, settles := c.calls(); len(settles) != 1 {
		t.Fatalf("apid recorded %d settles after a refusal, want 1: %v", len(settles), settles)
	}
	// 同上：等 roomd 退了再收 TempDir。
	c.awaitLog(t, "matchd", `room 1 closed: exit 0`)
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func portOf(addr string) string {
	_, port, _ := net.SplitHostPort(addr)
	return port
}

// waitHTTP 等一个宿主应答，而且是用 `want` 应答（gated / apid 没有凭据是 401，matchd 的
// queue 只收 POST 是 405）。
func waitHTTP(t *testing.T, url string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == want {
				return
			}
			t.Fatalf("GET %s answered %s, want %d", url, resp.Status, want)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never answered", url)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
