package main

// matchd `-battle`：房间不在本机起 roomd 子进程，而是让一个 battled 开 —— 两种传输：
// `http://` 是控制接口的 POST（替身），`grpc://` 是 §6.5 的 `StartBattle`（正式形状）。
// 一个人排队、bot 补位、这一局在 battled 里打完 —— 对排队的人来说没有区别
// （`/v1/queue` 的回答一个样）。
//
// 这条链路里没有 roomd：matchd 的二进制依赖里不再有它，开房的是另一个进程。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

func TestMatchdOpensRoomsOnBattled(t *testing.T) {
	matchOnBattled(t, "http")
}

func TestMatchdOpensRoomsOnBattledOverGRPC(t *testing.T) {
	matchOnBattled(t, "grpc")
}

// buildHosts 编这条链路要的五个程序（gated / matchd / battled / roomcli / apid —— apid 只有
// 结算进库的那条测试用）；缺 wasm 或 bot-seat 就跳过。
func buildHosts(t *testing.T) (*chain, map[string]string) {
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
	bin := map[string]string{}
	for _, name := range []string{"gated", "matchd", "battled", "roomcli", "apid"} {
		out := filepath.Join(dir, name+exe)
		build := exec.Command("go", "build", "-o", out, "./hosts/"+name)
		build.Dir = root
		if msg, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", name, err, msg)
		}
		bin[name] = out
	}
	return &chain{dir: dir, exe: exe, wasm: simhost.DefaultWasmPath()}, bin
}

// gateKeys 让 gated 生成一把钥匙和一份服务凭据。battled 认这把钥匙，所以 matchd 签的
// 每一张票（人的、bot 的）在房间里都验得过；凭据是 matchd 向 battled 证明"我是撮合器"的。
func gateKeys(t *testing.T, bin map[string]string, dir string) (key, token string) {
	t.Helper()
	key = filepath.Join(dir, "gate.key")
	token = filepath.Join(dir, "service.token")
	for _, args := range [][]string{{"-genkey", key}, {"-gen-service-token", token}} {
		if out, err := exec.Command(bin["gated"], args...).CombinedOutput(); err != nil {
			t.Fatalf("gated %v: %v\n%s", args, err, out)
		}
	}
	return key, token
}

// battlePorts 是一个起好的 battled 的三个地址。
type battlePorts struct{ game, control, grpc string }

// startBattled 起一个 battled（HTTP 控制端口和 gRPC 端口各一个），等到控制接口应答。`extra` 是
// 追加的参数（结算进库的那条测试要 `-record-dir`：matchd 带 `-api` 时会让它录下每一局，好让对账放）。
func startBattled(t *testing.T, c *chain, bin map[string]string, name, key, token string, extra ...string) battlePorts {
	t.Helper()
	p := battlePorts{game: freePort(t), control: freePort(t), grpc: freePort(t)}
	args := []string{"-listen", p.game, "-control", p.control, "-grpc", p.grpc,
		"-service-token", token, "-ticket-key", key + ".pub", "-bot-seat", botSeatPath(), "-hz", "480"}
	c.start(t, name, bin["battled"], append(args, extra...)...)
	waitHTTP(t, "http://"+p.control+"/v1/rooms", http.StatusUnauthorized)
	return p
}

func matchOnBattled(t *testing.T, via string) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)

	bp := startBattled(t, c, bin, "battled", key, token)
	game, control, gport := bp.game, bp.control, bp.grpc

	battle := "http://" + control
	if via == "grpc" {
		battle = "grpc://" + gport
	}
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-dev", "-battle", battle, "-service-token", token,
		"-gate", gate, "-listen", host(match),
		// 1 秒后补位、不接管、最多 20,000 tick（速率是 battled 的 -hz）。
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin["roomcli"], "-match", match, "-account", "21", "-expect", "").
		CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", err, out, c.log("matchd"), c.log("battled"))
	}
	fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=\d+ rejects=(\d+)`).
		FindStringSubmatch(string(out))
	if fin == nil {
		t.Fatalf("roomcli did not finish the match:\n%s\n%s", out, c.log("battled"))
	}
	if fin[5] != "0" {
		t.Fatalf("the server rejected %s of roomcli's messages:\n%s", fin[5], out)
	}
	if w, _ := strconv.Atoi(fin[4]); w != 0 && w != 1 {
		t.Fatalf("the match ended on winner=%d — nobody won:\n%s", w, c.log("battled"))
	}
	if fin[1] != "0" {
		t.Fatalf("the only human got seat %s, want 0 (the bot fills seat 1)", fin[1])
	}

	// 这一局是 battled 开的：matchd 的日志里说的是 battle 而不是 roomd 子进程，battled 的
	// 日志里有这一局、补位的那个 bot、和它自己算出来的收场。
	ml := c.log("matchd")
	if want := "room 1 on " + game + " (battled), seats [21 bot]"; !strings.Contains(ml, want) {
		t.Errorf("matchd's log has no %q:\n%s", want, ml)
	}
	if want := "battle   opening rooms on " + battle; !strings.Contains(ml, want) {
		t.Errorf("matchd's log has no %q:\n%s", want, ml)
	}
	bl := c.log("battled")
	for _, want := range []string{"room 1 opened by matchd: seats=2 ticks=20000 bots=2", "botworker seat 1: started"} {
		if !strings.Contains(bl, want) {
			t.Errorf("battled's log has no %q:\n%s", want, bl)
		}
	}
	// 房间收场那一行在客户端看到 `Bye` 之后才打：等它，然后核对三个数是 battled
	// 自己算出来的那几个。
	c.awaitLog(t, "battled", fmt.Sprintf("room 1 ended, winner=%s hash=%s", fin[4], fin[3]))
}

// 几个 battle 进程：`-battle` 给一个逗号分隔的地址表（http 和 grpc 混着也行），一样空的
// 时候房间轮着开；表里连不上的那个排在最后、不被开房，这一局还是开在活着的那个上面。
func TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne(t *testing.T) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)

	// 表里 A 只有 HTTP 控制端口，B 只有 gRPC；表头两个是没人听的端口（端口 1：不占它，
	// 所以也不会被这一局里的谁顺手拿到），一个走 HTTP 一个走 gRPC —— 两条路的"连不上"
	// 都要认得。
	a := startBattled(t, c, bin, "battledA", key, token)
	b := startBattled(t, c, bin, "battledB", key, token)
	dead := "127.0.0.1:1"
	battles := "http://" + dead + ",grpc://" + dead + ",grpc://" + b.grpc + ",http://" + a.control
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-dev", "-battle", battles, "-service-token", token,
		"-gate", gate, "-listen", host(match), "-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	// 两局，各一个人排队、bot 补位。第一局从表头开始：两个没人听的跳过，开在 B 上；
	// 下一局从 B 的后面开始，开在 A 上。
	for _, account := range []string{"21", "22"} {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		out, err := exec.CommandContext(ctx, bin["roomcli"], "-match", match, "-account", account, "-expect", "").
			CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("roomcli %s: %v\n%s\n--- matchd:\n%s", account, err, out, c.log("matchd"))
		}
	}
	ml := c.log("matchd")
	for _, want := range []string{
		"battle   opening rooms on " + battles,
		"room 1 on " + b.game + " (battled), seats [21 bot]",
		"room 2 on " + a.game + " (battled), seats [22 bot]",
	} {
		if !strings.Contains(ml, want) {
			t.Errorf("matchd's log has no %q:\n%s", want, ml)
		}
	}
	// 两个死的 battle 只在"问负载"那一行里各出现一次（=?），没有再被试着开房：活着的
	// 那两个负载更少（或者说得出负载），排在前面、先答应了。
	for _, want := range []string{"http://" + dead + "=?", "grpc://" + dead + "=?"} {
		if !strings.Contains(ml, want) {
			t.Errorf("matchd's load line has no %q:\n%s", want, ml)
		}
	}
	if n := strings.Count(ml, dead+" did not answer"); n != 0 {
		t.Errorf("matchd tried to open a room on a dead battle %d times, want 0:\n%s", n, ml)
	}
	for name, want := range map[string]string{
		"battledB": "room 1 opened by matchd: seats=2 ticks=20000 bots=2",
		"battledA": "room 2 opened by matchd: seats=2 ticks=20000 bots=2",
	} {
		if bl := c.log(name); !strings.Contains(bl, want) {
			t.Errorf("%s's log has no %q:\n%s", name, want, bl)
		}
	}
}

// 按负载挑：表里几个 battle 的时候先问各自的 ListRooms，房间开在开着的局最少的那个上
// （一样多才轮着开）。A 上先开着一个别的房间、表头是 A：这一局要开在人少的 B 上。
func TestMatchdOpensTheRoomOnTheBattleWithFewestRooms(t *testing.T) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)

	a := startBattled(t, c, bin, "battledA", key, token)
	b := startBattled(t, c, bin, "battledB", key, token)
	// A 上先有一个开着的房间（900，没人来就一直开着）：直接向 A 的控制接口要。
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+a.control+"/v1/room/start",
		strings.NewReader(`{"room":900,"seats":1,"ticks":60}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Service "+strings.TrimSpace(string(raw)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("opening room 900 on A got %d", resp.StatusCode)
	}

	battles := "http://" + a.control + ",grpc://" + b.grpc
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-dev", "-battle", battles, "-service-token", token,
		"-gate", gate, "-listen", host(match), "-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin["roomcli"], "-match", match, "-account", "21", "-expect", "").CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli: %v\n%s\n--- matchd:\n%s", err, out, c.log("matchd"))
	}
	ml := c.log("matchd")
	for _, want := range []string{
		"battle   table: http://" + a.control + "=1 (", // A 走 HTTP：多报一个 CPU 忙碌程度
		" grpc://" + b.grpc + "=0",                     // B 走 gRPC：没报，照旧只有局数
		"room 1 on " + b.game + " (battled), seats [21 bot]",
	} {
		if !strings.Contains(ml, want) {
			t.Errorf("matchd's log has no %q:\n%s", want, ml)
		}
	}
	if strings.Contains(ml, "room 1 on "+a.game+" (battled)") {
		t.Errorf("the room went to A, which already had one open:\n%s", ml)
	}
	if bl := c.log("battledB"); !strings.Contains(bl, "room 1 opened by matchd: seats=2 ticks=20000 bots=2") {
		t.Errorf("battledB's log has no room 1:\n%s", bl)
	}
}
