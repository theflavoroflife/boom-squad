package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// rated 给每个账号一个等级分，让撮合器在排队时"去问"（真的撮合器问的是 apid 的 `GET /v1/profile`）。
func rated(m *Matcher, ratings map[uint64]int) {
	m.rating = func(account uint64, _ []byte) (int, error) { return ratings[account], nil }
}

// stillWaiting 断言这个人还没有被凑进任何一局。
func stillWaiting(t *testing.T, w *waiter) {
	t.Helper()
	select {
	case r := <-w.done:
		t.Fatalf("account %d got %+v, want still waiting", w.account, r)
	default:
	}
}

// 先来后到不是全部：差 1800 分的人先到，不和 1000 分的人凑一局；后来的 1100 分的人才是同伴。
func TestCloseRatingsPairBeforeArrivalOrder(t *testing.T) {
	m, f, _ := newTest(0)
	rated(m, map[uint64]int{11: 1000, 12: 2800, 13: 1100})
	a, _ := m.Enqueue(11, nil)
	b, _ := m.Enqueue(12, nil)
	c, _ := m.Enqueue(13, nil)
	m.Tick()
	recv(t, a)
	recv(t, c)
	stillWaiting(t, b)
	if got := f.rooms[0]; got[0] != 11 || got[1] != 13 {
		t.Fatalf("room opened with %v, want [11 13]: 13 is 100 away from 11, 12 is 1800 away", got)
	}
	// 2800 分的人等着他的同伴：2750 来了就凑上，不用再等窗口变宽。
	m.rating = func(account uint64, _ []byte) (int, error) { return map[uint64]int{12: 2800, 14: 2750}[account], nil }
	m.Enqueue(14, nil)
	m.Tick()
	recv(t, b)
	if got := f.rooms[1]; got[0] != 12 || got[1] != 14 {
		t.Fatalf("second room opened with %v, want [12 14]", got)
	}
}

// 差 500 分的两个人不是一开始就凑得上的：窗口从 200 起、每秒宽 100，等到第三秒才够。
// （直接问 `Take`：`Tick` 开房是在另一条 goroutine 上，"没有开"要等它才数得清。）
func TestFarRatingsWaitForTheWindowToWiden(t *testing.T) {
	m, _, c := newTest(0)
	rated(m, map[uint64]int{21: 1000, 22: 1500})
	m.Enqueue(21, nil)
	m.Enqueue(22, nil)
	c.t = c.t.Add(2 * time.Second)
	_, group, err := m.line.Take(m.seats, m.fillAfter, c.now(), m.mmr)
	if err != nil || len(group) != 0 {
		t.Fatalf("Take at 2 s gave %v (%v), want nobody: the window is only %d wide and they are 500 apart",
			group, err, DefaultMMR.at(2*time.Second))
	}
	c.t = c.t.Add(time.Second)
	_, group, err = m.line.Take(m.seats, m.fillAfter, c.now(), m.mmr)
	if err != nil || len(group) != 2 || group[0].account != 21 || group[1].account != 22 {
		t.Fatalf("Take at 3 s gave %v (%v), want [21 22] once the window reached 500", group, err)
	}
}

// 等够了 fill-after 用 bot 填的时候，只带上合得来的人：三个席位、两个合得来的，第三个席位给 bot，
// 差 2000 分的那位留在队里等他的同伴（他本来能把第三个席位占上）。
func TestBotFillTakesOnlyCompatiblePlayers(t *testing.T) {
	f := &fakeOpen{}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	m := NewMatcher(3, 10*time.Second, f.open)
	m.now = c.now
	rated(m, map[uint64]int{31: 1000, 32: 3000, 33: 1050})
	a, _ := m.Enqueue(31, nil)
	c.t = c.t.Add(time.Second)
	b, _ := m.Enqueue(32, nil)
	c.t = c.t.Add(time.Second)
	d, _ := m.Enqueue(33, nil)
	c.t = c.t.Add(8 * time.Second) // 31 等满 10 秒：窗口 200 + 100×10 = 1200，还是够不到 3000
	m.Tick()
	recv(t, a)
	recv(t, d)
	stillWaiting(t, b)
	if got := f.rooms[0]; len(got) != 3 || got[0] != 31 || got[1] != 33 || got[2] != 0 {
		t.Fatalf("room opened with %v, want [31 33 0]: seat 2 is a bot, 32 left in the queue", got)
	}
}

// 等级分未知的（-dev 模式、或者 apid 没答上来）和谁都合得来：那就是原来的先来后到。
func TestUnknownRatingMatchesAnyone(t *testing.T) {
	m, f, _ := newTest(0)
	rated(m, map[uint64]int{42: 2800, 43: 1100}) // 41 没有等级分
	a, _ := m.Enqueue(41, nil)
	b, _ := m.Enqueue(42, nil)
	c, _ := m.Enqueue(43, nil)
	m.Tick()
	recv(t, a)
	recv(t, b)
	stillWaiting(t, c)
	if got := f.rooms[0]; got[0] != 41 || got[1] != 42 {
		t.Fatalf("room opened with %v, want [41 42] (an unknown rating pairs in arrival order)", got)
	}
}

// 问不到等级分不是不能玩：照样排队，按未知处理。
func TestRatingFailureStillQueues(t *testing.T) {
	m, f, _ := newTest(0)
	m.rating = func(uint64, []byte) (int, error) { return 0, errors.New("apid is down") }
	a, err := m.Enqueue(51, nil)
	if err != nil {
		t.Fatalf("Enqueue refused a player whose rating could not be fetched: %v", err)
	}
	b, _ := m.Enqueue(52, nil)
	m.Tick()
	recv(t, a)
	recv(t, b)
	if got := f.rooms[0]; got[0] != 51 || got[1] != 52 {
		t.Fatalf("room opened with %v, want [51 52]", got)
	}
}

// 真的等级分来源：带这个人的会话问 apid 的 `GET /v1/profile`，读第一行 `mmr N`。
func TestRatingComesFromApidWithThePlayersSession(t *testing.T) {
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Authorization"))
		if r.URL.Path != "/v1/profile" || r.Header.Get("Authorization") != "Session 0a0b" {
			http.Error(w, "401 who are you", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, "mmr 1234\ngames 9\nwins 4\n")
	}))
	defer api.Close()
	r := ratingFrom(api.URL)
	mmr, err := r(7, []byte{0x0a, 0x0b})
	if err != nil || mmr != 1234 {
		t.Fatalf("got %d, %v; want 1234 from apid's profile", mmr, err)
	}
	if _, err := r(8, []byte{0x0c}); err == nil {
		t.Fatal("a session apid does not know got a rating")
	}
	if _, err := r(9, nil); err == nil {
		t.Fatal("no session (dev mode) still got a rating")
	}
}

// ratingApid 是 apid 的替身里和撮合有关的那几条：`GET /v1/profile`（带会话 → 去 gated 问是谁 → 查表给等级分）
// 和开局 / 结算的两个 POST（带服务凭据 → 200；matchd 要有 -api 才问等级分，battled 要有局号才开房）。
type ratingApid struct {
	mu      sync.Mutex
	gate    string
	service string
	mmr     map[uint64]int
	asked   []uint64 // 问过等级分的玩家，按先后
	starts  int
}

func (f *ratingApid) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/profile":
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, f.gate+"/v1/whoami", nil)
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		m := regexp.MustCompile(`(?m)^player (\d+)$`).FindSubmatch(body)
		if resp.StatusCode != http.StatusOK || m == nil {
			http.Error(w, "401 who are you", http.StatusUnauthorized)
			return
		}
		id, _ := strconv.ParseUint(string(m[1]), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		mmr, ok := f.mmr[id]
		if !ok {
			http.Error(w, "404 no rating", http.StatusNotFound)
			return
		}
		f.asked = append(f.asked, id)
		fmt.Fprintf(w, "mmr %d\ngames 0\nwins 0\n", mmr)
	case r.Method == http.MethodPost && (r.URL.Path == "/v1/battle/start" || r.URL.Path == "/v1/battle/settle"):
		if r.Header.Get("Authorization") != "Service "+f.service {
			http.Error(w, "a service credential is required", http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.starts++
		f.mu.Unlock()
		fmt.Fprintln(w, "started")
	default:
		http.NotFound(w, r)
	}
}

// 端到端：三个人排在 matchd 上，等级分是 matchd 拿每个人的会话问 apid 问来的 —— 1000 分的和 1100 分的
// 一局，2800 分的等不到同伴、到了 fill-after 和 bot 打。先来后到的话会是 [alice bob]。
func TestMatchmakerPairsByRating(t *testing.T) {
	c, bin := buildHosts(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("matchd:\n%s", c.log("matchd"))
		}
	})
	key, token := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	c.service = strings.TrimSpace(string(raw))
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key,
		"-listen", host(gate))
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)
	// 先把三个名字各登录一遍，拿到各自的 player id（替身按 id 给等级分；排队的人用的是 roomcli 自己登录的会话）。
	fake := &ratingApid{gate: gate, service: c.service, mmr: map[uint64]int{}}
	player := map[string]uint64{}
	for _, p := range []struct {
		name string
		mmr  int
	}{{"alice", 1000}, {"bob", 2800}, {"carol", 1100}} {
		resp, err := http.Post(gate+"/v1/signin?platform=dev&id="+p.name, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		m := regexp.MustCompile(`(?m)^player (\d+)$`).FindSubmatch(body)
		if resp.StatusCode != http.StatusOK || m == nil {
			t.Fatalf("signing in as %s: %s %q", p.name, resp.Status, body)
		}
		id, _ := strconv.ParseUint(string(m[1]), 10, 64)
		player[p.name], fake.mmr[id] = id, p.mmr
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c.api = srv.URL
	// matchd 带着 -api，battled 就要一个录像目录（有局号的局它都要录）。
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", filepath.Join(c.dir, "records"))
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api, "-service-token", token,
		"-ticket-key", key+".pub", "-gate", gate, "-listen", host(match), "-fill-after", "4s", "-abandon-after", "0",
		"-ticks", "6000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	// 依次排队（先来的当锚）：每来一个人，matchd 先问替身他的等级分，再记一笔"在等"。
	done := make(chan error, 3)
	queue := func(name string, mmr int) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, bin["roomcli"], "-wasm", c.wasm, "-match", match, "-gate", gate,
				"-signin", name, "-expect", "").CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%v: %s", err, out)
			}
			done <- err
		}()
		c.awaitLog(t, "matchd", fmt.Sprintf(`queue\s+account %d waiting \(mmr %d\)`, player[name], mmr))
	}
	queue("alice", 1000)
	queue("bob", 2800)
	queue("carol", 1100)
	// alice 和 carol 一局（不用等 fill-after：两个人合得来）；bob 一个人等满了 fill-after 才和 bot 打。
	c.awaitLog(t, "matchd", fmt.Sprintf(`match\s+room 1 on \S+ \(battled\), seats \[%d %d\]`, player["alice"], player["carol"]))
	c.awaitLog(t, "matchd", fmt.Sprintf(`match\s+room 2 on \S+ \(battled\), seats \[%d bot\]`, player["bob"]))
	for i := 0; i < 3; i++ {
		if err := <-done; err != nil {
			t.Fatalf("a client did not finish its match: %v", err)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.asked) != 3 {
		t.Fatalf("apid's stand-in was asked for %d ratings (%v), want one per player", len(fake.asked), fake.asked)
	}
}

// 共用一条队（Redis）的时候等级分跟着人走：几个撮合器看到的是同一条队，用的也是同一个 `pick`。
func TestSharedQueuePairsByRating(t *testing.T) {
	a, b, f, _, _ := newRedisPair(t, 0)
	for _, m := range []*Matcher{a, b} {
		rated(m, map[uint64]int{61: 1000, 62: 2800, 63: 1100})
	}
	wa, _ := a.Enqueue(61, []byte{1})
	wb, _ := b.Enqueue(62, []byte{2})
	wc, _ := b.Enqueue(63, []byte{3})
	spin(a, b)
	recv(t, wa)
	recv(t, wc)
	stillWaiting(t, wb)
	f.mu.Lock()
	rooms := append([][]uint64(nil), f.rooms...)
	f.mu.Unlock()
	if len(rooms) != 1 || rooms[0][0] != 61 || rooms[0][1] != 63 {
		t.Fatalf("rooms opened %v, want exactly [61 63] (62 is 1800 away from 61 and must keep waiting)", rooms)
	}
}

// 合得来的不止一局能装下的时候，分数差最小的先上：1000 分的锚，同伴按差排序是 1050、900、1250，三个席位带走前两个。
func TestClosestCompanionsFirst(t *testing.T) {
	f := &fakeOpen{}
	m := NewMatcher(3, 0, f.open)
	rated(m, map[uint64]int{71: 1000, 72: 900, 73: 1250, 74: 1050})
	a, _ := m.Enqueue(71, nil)
	m.Enqueue(72, nil)
	m.Enqueue(73, nil)
	d, _ := m.Enqueue(74, nil)
	m.Tick()
	recv(t, a)
	recv(t, d)
	if got := f.rooms[0]; len(got) != 3 || got[0] != 71 || got[1] != 74 || got[2] != 72 {
		t.Fatalf("room opened with %v, want [71 74 72] (closest first; 73 waits)", got)
	}
}

// 窗口的两个数是撮合器的参数（`-mmr-window` / `-mmr-widen`）：定成 0 / 0 的话差 1 分的两个人也永远凑不上，
// 窗口 1 就马上凑上。
func TestWindowIsTunable(t *testing.T) {
	m, _, c := newTest(0)
	m.mmr = mmrPolicy{}
	rated(m, map[uint64]int{81: 1000, 82: 1001})
	m.Enqueue(81, nil)
	m.Enqueue(82, nil)
	c.t = c.t.Add(time.Hour)
	_, group, err := m.line.Take(m.seats, m.fillAfter, c.now(), m.mmr)
	if err != nil || len(group) != 0 {
		t.Fatalf("Take with a zero window gave %v (%v), want nobody even after an hour", group, err)
	}
	m.mmr = mmrPolicy{window: 1}
	_, group, err = m.line.Take(m.seats, m.fillAfter, c.now(), m.mmr)
	if err != nil || len(group) != 2 {
		t.Fatalf("Take with a window of 1 gave %v (%v), want [81 82]", group, err)
	}
}

// `-mmr-window -1`：按等级分配对整个关掉 —— matchd 不问 apid 要等级分，排队的人照旧先来后到。
func TestNegativeWindowTurnsRatingsOff(t *testing.T) {
	c, bin := buildHosts(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("matchd:\n%s", c.log("matchd"))
		}
	})
	key, token := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	c.service = strings.TrimSpace(string(raw))
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key,
		"-listen", host(gate))
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)
	fake := &ratingApid{gate: gate, service: c.service, mmr: map[uint64]int{1: 1000}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c.api = srv.URL
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", filepath.Join(c.dir, "records"))
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api, "-service-token", token,
		"-ticket-key", key+".pub", "-gate", gate, "-listen", host(match), "-fill-after", "1s", "-abandon-after", "0",
		"-ticks", "6000", "-mmr-window", "-1")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)
	c.awaitLog(t, "matchd", `queue\s+ratings are off \(-mmr-window -1\)`)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin["roomcli"], "-wasm", c.wasm, "-match", match, "-gate", gate,
		"-signin", "dave", "-expect", "").CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli: %v\n%s\n--- matchd:\n%s", err, out, c.log("matchd"))
	}
	if strings.Contains(c.log("matchd"), "(mmr ") {
		t.Fatalf("ratings were asked for although -mmr-window is -1:\n%s", c.log("matchd"))
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.asked) != 0 {
		t.Fatalf("apid's stand-in was asked for %d ratings (%v), want none", len(fake.asked), fake.asked)
	}
}
