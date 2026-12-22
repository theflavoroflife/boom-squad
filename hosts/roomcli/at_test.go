package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// `roomcli -replay FILE -at N`：只放到第 N tick 就停，打出那一刻的 `hash_state`。
// 分叉排查的第一个问题是"到哪个 tick 两边还不一样"，整局放到底比对回答不了它。
//
// 两件事：停下的 tick 是 N（不是放到底）；`-at` 等于总 tick 数时哈希和整局放的相同
// （同一条 `drive`，只是 `until` 不同）。
func TestReplayStopsAtAGivenTick(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "roomcli.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build roomcli: %v\n%s", err, out)
	}
	run := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Dir = t.TempDir()
		cmd.Args = append(cmd.Args, "-wasm", simhost.DefaultWasmPath())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("roomcli %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	file, err := filepath.Abs(filepath.Join("testdata", "golden.wrpl"))
	if err != nil {
		t.Fatal(err)
	}
	startHp := 0 // -at 0 时记下开局总血，-at 500 要比它少
	full := regexp.MustCompile(`hash=(0x[0-9a-f]{16})`).FindStringSubmatch(run("-replay", file, "-expect", ""))
	if full == nil {
		t.Fatal("the whole-recording replay did not print its hash")
	}

	for _, at := range []string{"0", "500", "1000"} {
		report := run("-replay", file, "-at", at)
		m := regexp.MustCompile(`replay\s+stopped at tick (\d+)  hash=(0x[0-9a-f]{16})`).FindStringSubmatch(report)
		if m == nil {
			t.Fatalf("-at %s: no stopped line:\n%s", at, report)
		}
		if m[1] != at {
			t.Fatalf("-at %s stopped at tick %s", at, m[1])
		}
		if strings.Contains(report, "hash  ") {
			t.Fatalf("-at %s still printed the end-of-recording verdict:\n%s", at, report)
		}
		if at == "1000" && m[2] != full[1] {
			t.Fatalf("-at 1000 hashed %s, the whole replay %s", m[2], full[1])
		}
		if at == "0" && m[2] == full[1] {
			t.Fatalf("-at 0 hashed the end of the game")
		}
		// 虫子那一行：开局每队都有人、血量满；后面有人掉血。
		teamHp := map[string]int{}
		teamWorms := map[string][]string{}
		for _, m := range regexp.MustCompile(`replay\s+worms\s+t(\d): (.*)`).FindAllStringSubmatch(report, -1) {
			for _, w := range regexp.MustCompile(`s\d+ (\d+)hp@\(-?\d+,-?\d+\)`).FindAllStringSubmatch(m[2], -1) {
				hp, _ := strconv.Atoi(w[1])
				teamHp[m[1]] += hp
				teamWorms[m[1]] = append(teamWorms[m[1]], w[0])
			}
		}
		if at == "0" {
			startHp = teamHp["0"] + teamHp["1"]
		}
		if len(teamHp) != 2 {
			t.Fatalf("-at %s: expected worms on two teams, got %d: %v", at, len(teamHp), teamHp)
		}
		if at == "0" {
			// 开局血量满：每只 100，总血 = 100 × 这一队的只数。
			for team, worms := range teamWorms {
				if teamHp[team] != 100*len(worms) {
					t.Fatalf("-at 0: team %s starts with %d hp over %d worms", team, teamHp[team], len(worms))
				}
			}
		}
		if at == "500" && teamHp["0"]+teamHp["1"] >= startHp {
			t.Fatalf("-at 500: nobody got hurt: %v", teamHp)
		}
	}

	// 超出总 tick 数的 -at 是参数错误，在装 wasm 之前就说。
	cmd := exec.Command(bin, "-replay", file, "-at", "1001")
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "beyond") {
		t.Fatalf("-at 1001 should be refused: %v\n%s", err, out)
	}

	// 停在哪一刻也要先过开局的校验：头部的 content_hash（偏移 32）翻一位，-at 0 不能放、退 1。
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	raw[32] ^= 1
	bad := filepath.Join(t.TempDir(), "bad.wrpl")
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(bin, "-replay", bad, "-at", "0", "-wasm", simhost.DefaultWasmPath())
	cmd.Dir = t.TempDir()
	out, err = cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "replay   FAIL") {
		t.Fatalf("-at 0 on a replay with a wrong content_hash should fail: %v\n%s", err, out)
	}
}
