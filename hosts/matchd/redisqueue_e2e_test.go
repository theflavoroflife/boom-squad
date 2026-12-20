package main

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

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/testredis"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 两个真的 matchd 进程共用一条 Redis 里的队：两个人各在其中一个上排队，被凑进
// 同一局（`-fill-after 0`：凑不成就一直等 —— 队不共用的话两个人都等不到）。
func TestTwoMatchdProcessesShareAQueueInRedis(t *testing.T) {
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
	queue, _ := testredis.Open(t) // REDIS_TEST_URL 设了就是那台真的（CI），没设是 miniredis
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

	game, control := freePort(t), freePort(t)
	c.start(t, "battled", bin["battled"], "-listen", game, "-control", control,
		"-service-token", token, "-ticket-key", key+".pub", "-bot-seat", botSeatPath(), "-hz", "480")
	waitHTTP(t, "http://"+control+"/v1/rooms", http.StatusUnauthorized)

	matches := []string{"http://" + freePort(t), "http://" + freePort(t)}
	for i, match := range matches {
		c.start(t, fmt.Sprintf("matchd%d", i+1), bin["matchd"], "-dev", "-battle", "http://"+control,
			"-service-token", token, "-gate", gate, "-listen", host(match), "-queue", queue,
			"-fill-after", "0", "-abandon-after", "0", "-ticks", "20000")
		waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)
	}

	type played struct {
		out     string
		err     error
		seat    string
		hash    string
		winner  string
		rejects string
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	done := make([]chan played, 2)
	for i, match := range matches {
		done[i] = make(chan played, 1)
		go func(i int, match string) {
			out, err := exec.CommandContext(ctx, bin["roomcli"], "-match", match,
				"-account", strconv.Itoa(21+i), "-expect", "").CombinedOutput()
			p := played{out: string(out), err: err}
			fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=\d+ rejects=(\d+)`).
				FindStringSubmatch(string(out))
			if fin != nil {
				p.seat, p.hash, p.winner, p.rejects = fin[1], fin[3], fin[4], fin[5]
			}
			done[i] <- p
		}(i, match)
	}
	var ps []played
	for i := range matches {
		p := <-done[i]
		if p.err != nil || p.seat == "" {
			t.Fatalf("roomcli %d: %v\n%s\n--- matchd1:\n%s\n--- matchd2:\n%s\n--- battled:\n%s",
				21+i, p.err, p.out, c.log("matchd1"), c.log("matchd2"), c.log("battled"))
		}
		ps = append(ps, p)
	}
	if ps[0].rejects != "0" || ps[1].rejects != "0" {
		t.Fatalf("the server rejected messages:\n%s\n%s", ps[0].out, ps[1].out)
	}
	if ps[0].seat == ps[1].seat || ps[0].hash != ps[1].hash || ps[0].winner != ps[1].winner {
		t.Fatalf("the two clients were not in one room: %+v", ps)
	}
	// 开房的是其中一个撮合器，两个人的票都是它要的；另一个人在另一个撮合器上等到了结果。
	// 谁先排到谁坐 0，所以两种顺序都行。
	logs := c.log("matchd1") + c.log("matchd2")
	if want := regexp.MustCompile(`room 1 on ` + regexp.QuoteMeta(game) + ` \(battled\), seats \[(21 22|22 21)\]`); !want.MatchString(logs) {
		t.Errorf("no matchd logged %q:\n%s", want, logs)
	}
	for _, name := range []string{"matchd1", "matchd2"} {
		if !strings.Contains(c.log(name), "queue    "+queue+"  (shared:") {
			t.Errorf("%s did not start on the shared queue:\n%s", name, c.log(name))
		}
	}
}
