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

func matchOnBattled(t *testing.T, via string) {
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
	for _, name := range []string{"gated", "matchd", "battled", "roomcli"} {
		out := filepath.Join(dir, name+exe)
		build := exec.Command("go", "build", "-o", out, "./hosts/"+name)
		build.Dir = root
		if msg, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", name, err, msg)
		}
		bin[name] = out
	}
	c := &chain{dir: dir, exe: exe}

	// 钥匙和服务凭据都由 gated 生成。battled 认这把钥匙，所以 matchd 签的每一张票
	// （人的、bot 的）在房间里都验得过；凭据是 matchd 向 battled 证明"我是撮合器"的。
	key := filepath.Join(dir, "gate.key")
	token := filepath.Join(dir, "service.token")
	for _, args := range [][]string{{"-genkey", key}, {"-gen-service-token", token}} {
		if out, err := exec.Command(bin["gated"], args...).CombinedOutput(); err != nil {
			t.Fatalf("gated %v: %v\n%s", args, err, out)
		}
	}
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)

	game, control, gport := freePort(t), freePort(t), freePort(t)
	c.start(t, "battled", bin["battled"], "-listen", game, "-control", control, "-grpc", gport,
		"-service-token", token, "-ticket-key", key+".pub", "-bot-seat", botSeatPath(), "-hz", "480")
	waitHTTP(t, "http://"+control+"/v1/rooms", http.StatusUnauthorized)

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
