package main

// C# 客户端联机：Unity 那边的 `RoomClient`（`unity/Assets/BoomSquad/`）用和 roomcli 一样的线格式
// 登录、排队、握手、锁步、自报每个回合边界的哈希，和补位的 bot 在 battled 里把一局打完。
//
// 这里用 Roslyn csc（vswhere 找，和 `scripts/unity-bridge-smoke.ps1` 同一条路）把 C# 编成一个
// 控制台程序，对着真的 gated / matchd / battled 跑一遍，核对最后一行和 roomcli 那条测试同样
// 的几项。没有 csc、编不了原生 `sim_ffi.dll`、不在 Windows 上，都跳过 —— CI 的闸表作业是
// Ubuntu，这条目前只在本机跑。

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

func TestCSharpClientPlaysAMatchOnBattled(t *testing.T) {
	csharpSmoke(t)
}

// 重连：C# 客户端在 tick 300 上把连接掐掉，带着 have_tick 重新握手，把服务端的 Snapshot 装回去接着打，
// 收场的那一行照样要和 battled 自己算的一样。重连那一段真的走过 —— 客户端日志里有"装了快照"，
// 服务端日志里有"席位回来了"。
//
// 300 是试出来的：实测重连的空档只有 1–4 个 tick（480 Hz 下一次握手加一份 531 KB 的快照是几毫秒），而这一局
// 的七个回合边界没有一个落在 300 附近的几个 tick 里 —— 真落进去的话客户端少报一个边界，下面"少报"那条断言
// 会红，而它红的原因和重连本身无关。
func TestCSharpClientRejoinsBattled(t *testing.T) {
	out, c := csharpSmoke(t, "-rejoin-at", "300")
	if !strings.Contains(out, "resume   loaded") {
		t.Fatalf("the C# client never loaded the server's snapshot:\n%s", out)
	}
	if !strings.Contains(c.log("battled"), "seat 0 resumed at tick") {
		t.Fatalf("battled never resumed seat 0:\n%s", c.log("battled"))
	}
}

// csharpSmoke 起一条 gated + battled + matchd 的链，把 NetBridgeSmoke 带着额外参数跑一遍，核对收场的
// 那一行和 roomcli 那条测试同样的几项。返回冒烟的全部输出。
func csharpSmoke(t *testing.T, extra ...string) (string, *chain) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	// 账号模式：C# 客户端是登录（会话）排队的，`-dev` 的 gated 没有 `/v1/signin`。
	gate := "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin",
		"-service-token", token, "-key", key, "-listen", host(gate))
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)

	bp := startBattled(t, c, bin, "battled", key, token)
	match := "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-service-token", token,
		"-ticket-key", key+".pub", "-gate", gate, "-listen", host(match),
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	exe := buildCSharp(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	args := []string{"-gate", gate, "-match", match, "-name", "csharp"}
	args = append(args, extra...)
	out, err := exec.CommandContext(ctx, exe, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", err, out, c.log("matchd"), c.log("battled"))
	}
	fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=\d+ rejects=(\d+)`).
		FindStringSubmatch(string(out))
	if fin == nil {
		t.Fatalf("the C# client did not finish the match:\n%s\n%s", out, c.log("battled"))
	}
	if fin[5] != "0" {
		t.Fatalf("the server rejected %s of the C# client's messages:\n%s", fin[5], out)
	}
	if w, _ := strconv.Atoi(fin[4]); w != 0 && w != 1 {
		t.Fatalf("the match ended on winner=%d — nobody won:\n%s", w, c.log("battled"))
	}
	if fin[1] != "0" {
		t.Fatalf("the only human got seat %s, want 0 (the bot fills seat 1)", fin[1])
	}
	// 和 roomcli 那条测试同一个收场：battled 自己算出来的 winner / hash，和 C# 客户端的两个数一样。
	c.awaitLog(t, "battled", fmt.Sprintf("room 1 ended, winner=%s hash=%s", fin[4], fin[3]))
	// 服务端那边的视角：C# 客户端自报的每一个回合边界都得对得上（报错 tick 的自报服务端会记一笔），
	// 而且**每一个都报了** —— 收场时服务端会把少报的席位指名道姓（席位 1 是 bot，不自报，所以只看席位 0）。
	bl := c.log("battled")
	for _, bad := range []string{"diverged at tick", "which is not a turn boundary here", "malformed hash report"} {
		if strings.Contains(bl, bad) {
			t.Errorf("battled's log says the C# client's hash reports are off:\n%s", bl)
		}
	}
	if strings.Contains(bl, "seat 0 reported") {
		t.Errorf("battled's log says the C# client under-reported its turn boundaries:\n%s", bl)
	}
	return string(out), c
}

// csharpSources 是编进冒烟程序的全部文件：Unity 那边的桥（SimNative / SimMatch）、联机那一族
// （Wire / GateClient / RoomClient）和冒烟程序本身。
var csharpSources = []string{
	"unity/Assets/BoomSquad/SimNative.cs",
	"unity/Assets/BoomSquad/SimMatch.cs",
	"unity/Assets/BoomSquad/Wire.cs",
	"unity/Assets/BoomSquad/GateClient.cs",
	"unity/Assets/BoomSquad/RoomClient.cs",
	"unity/Tests/NetBridgeSmoke.cs",
}

// buildCSharp 把冒烟程序编成 `<chain 目录>/NetBridgeSmoke.exe`，原生 `sim_ffi.dll` 放在它旁边。
func buildCSharp(t *testing.T, c *chain) string {
	t.Helper()
	csc := findCsc(t)
	dll := nativeSim(t)
	root := simhost.RepoRoot()
	exe := filepath.Join(c.dir, "NetBridgeSmoke.exe")
	args := []string{"/nologo", "/platform:x64", "/warnaserror+", "/out:" + exe}
	for _, src := range csharpSources {
		args = append(args, filepath.Join(root, filepath.FromSlash(src)))
	}
	if msg, err := exec.Command(csc, args...).CombinedOutput(); err != nil {
		t.Fatalf("csc: %v\n%s", err, msg)
	}
	data, err := os.ReadFile(dll)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.dir, "sim_ffi.dll"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// findCsc 找 Roslyn 的 csc.exe：先问 vswhere（和 `scripts/unity-bridge-smoke.ps1` 同一条），
// 再看 PATH；都没有就跳过（`WORMS_REQUIRE_CSC` 非空时是失败 —— 给本机的"必须跑到"用）。
func findCsc(t *testing.T) string {
	t.Helper()
	var csc string
	if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
		vswhere := filepath.Join(pf, "Microsoft Visual Studio", "Installer", "vswhere.exe")
		if _, err := os.Stat(vswhere); err == nil {
			out, err := exec.Command(vswhere, "-latest", "-products", "*",
				"-requires", "Microsoft.Component.MSBuild", "-find", `MSBuild\Current\Bin\Roslyn\csc.exe`).
				Output()
			if err == nil {
				csc = strings.TrimSpace(string(out))
				if i := strings.IndexByte(csc, '\n'); i >= 0 {
					csc = csc[:i]
				}
			}
		}
	}
	if csc == "" {
		csc, _ = exec.LookPath("csc.exe")
	}
	if csc == "" {
		if os.Getenv("WORMS_REQUIRE_CSC") != "" {
			t.Fatal("no Roslyn csc.exe: install the Visual Studio C# build tools")
		}
		t.Skip("no Roslyn csc.exe on this machine; the C# client smoke is skipped")
	}
	return csc
}

// nativeSim 是原生 `sim_ffi.dll`（`target/unity-bridge/`，和桥的冒烟同一个地方）；没有就用 cargo
// 编一份。编不了就跳过。
func nativeSim(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(simhost.RepoRoot(), "target", "unity-bridge")
	dll := filepath.Join(dir, "sim_ffi.dll")
	if _, err := os.Stat(dll); err == nil {
		return dll
	}
	cargo, err := exec.LookPath("cargo")
	if err != nil {
		if os.Getenv("WORMS_REQUIRE_CSC") != "" {
			t.Fatal("no cargo: cannot build sim_ffi.dll for the C# client smoke")
		}
		t.Skip("no cargo on this machine; the C# client smoke is skipped")
	}
	if out, err := exec.Command(cargo, "build", "--release", "--locked", "-p", "sim-ffi", "--target-dir", dir).
		CombinedOutput(); err != nil {
		t.Fatalf("cargo build sim-ffi: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "release", "sim_ffi.dll"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dll, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return dll
}
