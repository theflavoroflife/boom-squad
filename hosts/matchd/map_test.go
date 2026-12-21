package main

import (
	"context"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// `-map-seed random`：每一局现抽一张图 —— 高字节是图的种类（`-map-kinds` 里等概率挑），低 56 位随机；
// 别的值原样给每一局（空 = golden 那张图）。
func TestRandomMapSeedsCoverEveryKindAndDiffer(t *testing.T) {
	l := &launcher{mapSeed: randomSeed, mapKinds: []uint64{0, 1}}
	kinds := map[uint64]bool{}
	seeds := map[string]bool{}
	for i := 0; i < 64; i++ {
		arg, err := l.mapSeedFor()
		if err != nil {
			t.Fatal(err)
		}
		v, err := strconv.ParseUint(arg, 16, 64)
		if err != nil {
			t.Fatalf("mapSeedFor gave %q, want hex without a prefix: %v", arg, err)
		}
		if v>>56 > 1 {
			t.Fatalf("map seed %#x: its kind byte %d is not one of [0 1]", v, v>>56)
		}
		kinds[v>>56] = true
		seeds[arg] = true
	}
	if len(kinds) != 2 {
		t.Fatalf("64 random seeds used kinds %v, want both 0 (classic) and 1 (islands)", kinds)
	}
	if len(seeds) < 60 {
		t.Fatalf("64 draws gave only %d distinct seeds, want a fresh map per draw", len(seeds))
	}

	// 只要一种图的时候，每一个种子都带着它的种类字节。
	l.mapKinds = []uint64{1}
	for i := 0; i < 16; i++ {
		arg, _ := l.mapSeedFor()
		v, err := strconv.ParseUint(arg, 16, 64)
		if err != nil || v>>56 != 1 {
			t.Fatalf("with -map-kinds 1 the seed is %q (%v), want an islands map (top byte 1)", arg, err)
		}
	}

	// 固定的种子不动：每一局拿到的都是操作员给的那一个；空串照旧是 golden。
	l.mapSeed = "0x1ff"
	if arg, _ := l.mapSeedFor(); arg != "0x1ff" {
		t.Fatalf("a fixed seed came out as %q, want it passed through untouched", arg)
	}
	l.mapSeed = ""
	if arg, _ := l.mapSeedFor(); arg != "" {
		t.Fatalf("an empty seed came out as %q, want empty (the golden map)", arg)
	}
}

func TestParseMapKinds(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []uint64
	}{
		{in: "0,1", want: []uint64{0, 1}},
		{in: " 1 ", want: []uint64{1}},
		{in: "1,,0", want: []uint64{1, 0}},
	} {
		got, err := parseMapKinds(c.in)
		if err != nil || len(got) != len(c.want) {
			t.Fatalf("parseMapKinds(%q) = %v (%v), want %v", c.in, got, err, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("parseMapKinds(%q) = %v, want %v", c.in, got, c.want)
			}
		}
	}
	for _, bad := range []string{"", "0,x", "256", "-1"} {
		if got, err := parseMapKinds(bad); err == nil {
			t.Fatalf("parseMapKinds(%q) = %v, want an error", bad, got)
		}
	}
}

var mapLine = regexp.MustCompile(`(?m)^.*\bmap\s+room (\d+) seed (0x[0-9a-f]+)\s*$`)

// 两种开法里的 battle 那一种：两局各是一张现抽的图（`-map-kinds 1` → 都是岛屿），日志里各有一行，
// 而客户端 Welcome 里拿到的地图种子就是日志里的那一个。客户端 `-idle`：golden 的剧本在别的图上可能提前打完。
func TestRandomMapGivesEachRoomItsOwnMap(t *testing.T) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-dev", "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/ticket", http.StatusMethodNotAllowed)
	bp := startBattled(t, c, bin, "battled", key, token)
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-dev", "-battle", "http://"+bp.control, "-service-token", token,
		"-gate", gate, "-listen", host(match), "-fill-after", "1s", "-abandon-after", "0", "-ticks", "6000",
		"-map-seed", "random", "-map-kinds", "1")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	var welcomed []string
	for _, account := range []string{"21", "22"} {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		out, err := exec.CommandContext(ctx, bin["roomcli"], "-match", match, "-account", account, "-expect", "", "-idle").
			CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("roomcli %s: %v\n%s\n--- matchd:\n%s", account, err, out, c.log("matchd"))
		}
		m := regexp.MustCompile(`map=(0x[0-9a-f]+)`).FindStringSubmatch(string(out))
		if m == nil {
			t.Fatalf("roomcli %s did not report the map it was welcomed with:\n%s", account, out)
		}
		welcomed = append(welcomed, m[1])
	}

	lines := mapLine.FindAllStringSubmatch(c.log("matchd"), -1)
	if len(lines) != 2 || lines[0][1] != "1" || lines[1][1] != "2" {
		t.Fatalf("matchd logged %d map lines (%v), want one for room 1 and one for room 2:\n%s", len(lines), lines, c.log("matchd"))
	}
	islands := regexp.MustCompile(`^0x1[0-9a-f]{14}$`)
	for i, line := range lines {
		if !islands.MatchString(line[2]) {
			t.Fatalf("room %s got seed %s, want an islands map (top byte 1, 56 random bits)", line[1], line[2])
		}
		if line[2] != welcomed[i] {
			t.Fatalf("room %s was opened with seed %s but its client was welcomed with map=%s", line[1], line[2], welcomed[i])
		}
	}
	if lines[0][2] == lines[1][2] {
		t.Fatalf("both rooms got the same map %s; -map-seed random should draw one per room", lines[0][2])
	}
}

// 一局一个 roomd 子进程那一种：roomd 只认命令行上的 `-map-seed`，所以客户端 Welcome 里的地图种子
// 等于 matchd 打出来的那一个，就说明现抽的种子到了 roomd。
func TestRandomMapReachesTheRoomProcess(t *testing.T) {
	e := newDrainEnv(t, "-map-seed", "random", "-ticks", "6000")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, e.bin["roomcli"], "-match", e.match, "-account", "21", "-expect", "", "-idle").CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli: %v\n%s\n--- matchd:\n%s", err, out, e.c.log("matchd"))
	}
	line := mapLine.FindStringSubmatch(e.c.log("matchd"))
	if line == nil || line[1] != "1" {
		t.Fatalf("matchd did not log room 1's map seed:\n%s", e.c.log("matchd"))
	}
	if !strings.Contains(string(out), "map="+line[2]) {
		t.Fatalf("matchd drew seed %s but the client was welcomed with another map:\n%s", line[2], out)
	}
}
