package main

// C# 客户端联机：Unity 那边的 `RoomClient`（`unity/Assets/BoomSquad/`）用和 roomcli 一样的线格式
// 登录、排队、握手、锁步、自报每个回合边界的哈希，和补位的 bot 在 battled 里把一局打完。
//
// 这里用 Roslyn csc（vswhere 找，和 `scripts/unity-bridge-smoke.ps1` 同一条路）把 C# 编成一个
// 控制台程序，对着真的 gated / matchd / battled 跑一遍，核对最后一行和 roomcli 那条测试同样
// 的几项。没有 csc、编不了原生 `sim_ffi.dll`、不在 Windows 上，都跳过 —— CI 的闸表作业是
// Ubuntu，所以在那里是跳过；CI 的 Windows 列（`native x86_64-pc-windows-msvc`）2026-12-21 起
// 跑这几条（`WORMS_REQUIRE_CSC=1`，没有 csc 就是失败）。

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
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

	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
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
//
// 这一局还走的是 `-begin async`：登录 + 排队在线程池那条后台线程上（`OnlineSession.BeginAsync`，Unity 的 `Start`
// 里用的就是它 —— 不挡主线程），主循环从 Idle 开始转，`State` 走到 Running 之后才开始 `Frame`。
func TestCSharpClientRejoinsBattled(t *testing.T) {
	out, c := csharpSmoke(t, "-rejoin-at", "300", "-begin", "async")
	if !strings.Contains(out, "begin    async") {
		t.Fatalf("the C# client did not begin asynchronously:\n%s", out)
	}
	if !strings.Contains(out, "resume   loaded") {
		t.Fatalf("the C# client never loaded the server's snapshot:\n%s", out)
	}
	if !strings.Contains(c.log("battled"), "seat 0 resumed at tick") {
		t.Fatalf("battled never resumed seat 0:\n%s", c.log("battled"))
	}
	// 装了快照之后地形要整体重画：客户端得把这件事说出来（`TerrainDirty`，渲染层清它）。
	if !strings.Contains(out, "dirty=True") {
		t.Fatalf("the C# client loaded a snapshot but did not mark the terrain dirty:\n%s", out)
	}
}

// 不挡主线程的 Begin 没跑起来时要把原因说出来：`-begin async` 对着一个没人听的 gate，登录那一次 HTTP 连不上，
// 后台线程上的异常要走到 `State = Failed`、冒烟以退出码 2 结束（"没跑起来"，roomcli 同一个约定），几秒内。
// 不然冒烟只能在 Idle 上等到 60 秒的兜底 —— 那是"卡住了"，不是"被拒了"，Unity 里就表现为一直停在 Idle。
func TestCSharpAsyncBeginFailureIsReported(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	c, _ := buildHosts(t)
	exe := buildCSharp(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	start := time.Now()
	out, err := exec.CommandContext(ctx, exe, "-gate", "http://127.0.0.1:1", "-match", "http://127.0.0.1:1",
		"-name", "nobody", "-begin", "async").CombinedOutput()
	if err == nil {
		t.Fatalf("NetBridgeSmoke exited 0 although nobody listens on the gate:\n%s", out)
	}
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Fatalf("NetBridgeSmoke: want exit code 2 (did not start), got %v:\n%s", err, out)
	}
	if !strings.Contains(string(out), "begin    async") {
		t.Fatalf("the C# client did not begin asynchronously:\n%s", out)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("a refused sign-in took %s to surface — the 60 s Idle fallback did the job instead of the error:\n%s", took, out)
	}
}

// 两个 C# 客户端对打：没有 bot，两个进程各登录一个账号、各坐一个席位，各打 golden 剧本里属于自己的那几条
// 输入，1000 tick 打完必须是 golden 那一局 —— 终局哈希等于 `sim_golden_hash`。这比"和 battled 自己算的
// 一样"更强：服务端和两个客户端的 C# 编解码一起对到了 Rust 那边量出来的数上，而且席位 1 也走了一遍。
//
// 补位等 5 秒：两个进程要都在同一个房间里坐下，bot 不许插队。
func TestTwoCSharpClientsPlayGoldenOnBattled(t *testing.T) {
	gate, match, c := csharpChain(t, "1000", "5s")
	exe := buildCSharp(t, c)
	golden := goldenHash(t)
	type run struct {
		out string
		err error
	}
	start := func(name string) <-chan run {
		ch := make(chan run, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, exe, "-gate", gate, "-match", match, "-name", name).CombinedOutput()
			ch <- run{string(out), err}
		}()
		return ch
	}
	fin := regexp.MustCompile(`client\s+seat=(-?\d+) tick=(\d+) hash=(0x[0-9a-f]+) winner=(-?\d+) turns=(\d+) rejects=(\d+)`)
	carved := regexp.MustCompile(`client\s+carved (\d+) dirty=(True|False)`)
	seats := map[string]bool{}
	var outs []string
	for _, ch := range []<-chan run{start("csharp-a"), start("csharp-b")} {
		r := <-ch
		outs = append(outs, r.out)
		if r.err != nil {
			t.Fatalf("NetBridgeSmoke: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", r.err, r.out, c.log("matchd"), c.log("battled"))
		}
		m := fin.FindStringSubmatch(r.out)
		if m == nil {
			t.Fatalf("the C# client did not finish the match:\n%s", r.out)
		}
		if m[3] != golden {
			t.Fatalf("seat %s ended on hash %s, want the golden %s:\n%s\n--- battled:\n%s", m[1], m[3], golden, r.out, c.log("battled"))
		}
		if m[2] != "1000" || m[5] != "7" || m[6] != "0" {
			t.Fatalf("seat %s finished at tick %s with %s turns and %s rejects, want 1000 / 7 / 0:\n%s", m[1], m[2], m[5], m[6], r.out)
		}
		// golden 那一局有炮弹挖地形：客户端得把每一块 TerrainCarved 都记下来（渲染层靠它知道重画哪一块）。
		cv := carved.FindStringSubmatch(r.out)
		if cv == nil || cv[1] == "0" {
			t.Fatalf("seat %s saw no TerrainCarved event in the golden match (golden carves the terrain):\n%s", m[1], r.out)
		}
		if cv[2] != "False" {
			t.Fatalf("seat %s says the terrain is dirty without ever loading a snapshot:\n%s", m[1], r.out)
		}
		// 和 roomcli 那条测试同一个收场：battled 自己算出来的 winner / hash，和这个客户端的两个数一样。
		c.awaitLog(t, "battled", fmt.Sprintf("room 1 ended, winner=%s hash=%s", m[4], m[3]))
		seats[m[1]] = true
	}
	if len(seats) != 2 {
		t.Fatalf("the two clients sat on %v, want seats 0 and 1:\n%s", seats, c.log("battled"))
	}
	// 服务端那边的视角：两个席位自报的每一个回合边界都对得上，而且每一个都报了（这次没有 bot，两个席位都该报全）。
	bl := c.log("battled")
	for _, bad := range []string{"diverged at tick", "which is not a turn boundary here", "malformed hash report", "seat 0 reported", "seat 1 reported"} {
		if strings.Contains(bl, bad) {
			t.Errorf("battled's log says a C# client's hash reports are off:\n%s\n--- clients:\n%s\n--- battled:\n%s", bad, strings.Join(outs, "\n--- client:\n"), bl)
		}
	}
}

// 打完一局之后，C# 客户端自己问战绩和录像（`GateClient.Profile / Matches / FetchReplay`，apid 的三条 GET）：apid 的
// 替身只认带会话的 GET，回两行战绩和一份录像；第二局没有录像（404），客户端要把它说成"被拒"而不是失败。
// 顺序也是玩家会做的顺序：先等这一局结算（matches 问到不是 running），再读战绩（局数要算上刚打的这一局），再拿录像。
// 最后看一眼商城（`GateClient.Catalog`，`GET /v1/catalog`）并买目录里第一件还没有的（`GateClient.Buy`，带
// `Idempotency-Key` 的 POST），打目录每一行和买完的钱包；再把刚买的那件戴上（`GateClient.Worn` / `Wear`，
// `GET /v1/cosmetic/worn`、`POST /v1/cosmetic/wear?id=`），打戴着的一览。
//
// 替身而不是真 apid：CI 的 Windows 列有 csc 没有 PostgreSQL，闸表作业反过来 —— 真库的那一条在下面，只在本机跑。
func TestCSharpClientListsMatchesAndFetchesAReplay(t *testing.T) {
	gate, match, c := csharpChain(t, "1000", "1s")
	// 替身要知道这个玩家是谁：战绩那一行的"玩家"一栏要列他的账号（客户端会核对坐在自己席位上的是自己）。
	// 同一个名字再登录一次拿到的是同一个账号（`-db memory` 的 gated）。
	resp, err := http.Post(gate+"/v1/signin?platform=dev&id=csharp", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	who := regexp.MustCompile(`player (\d+)`).FindStringSubmatch(string(body))
	if resp.StatusCode != http.StatusOK || who == nil {
		t.Fatalf("signing in as csharp: %s %q", resp.Status, body)
	}
	player := who[1]
	var mu sync.Mutex
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buy := r.Method == http.MethodPost && r.URL.Path == "/v1/cosmetic/buy"
		wear := r.Method == http.MethodPost && r.URL.Path == "/v1/cosmetic/wear"
		if (r.Method != http.MethodGet && !buy && !wear) || len(r.Header.Get("Authorization")) < 8+32 ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "Session ") {
			http.Error(w, "a session is required", http.StatusUnauthorized)
			return
		}
		how := ""
		if buy {
			if r.Header.Get("Idempotency-Key") == "" {
				http.Error(w, "Idempotency-Key header is required", http.StatusBadRequest)
				return
			}
			how = "POST "
		}
		if wear {
			how = "POST "
		}
		mu.Lock()
		asked = append(asked, how+r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/profile":
			fmt.Fprint(w, "mmr 1000\ngames 2\nwins 1\n")
		case "/v1/matches":
			fmt.Fprintf(w, "battle b-new settled win 0 %s,0 2026-12-21T00:00:00Z 2026-12-21T00:00:41Z 20000\n"+
				"battle b-old aborted aborted 1 456,%s 2026-12-20T00:00:00Z 2026-12-20T00:00:03Z -\n", player, player)
		case "/v1/replay":
			if r.URL.Query().Get("battle") != "b-new" {
				http.Error(w, "no such battle", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte("WRPL\x00\x01\x02"))
		case "/v1/catalog":
			fmt.Fprint(w, "grave_cross 150 0\nhat_party 200 1\n")
		case "/v1/cosmetic/buy":
			if r.URL.Query().Get("id") != "grave_cross" {
				http.Error(w, "already owned", http.StatusConflict)
				return
			}
			fmt.Fprint(w, "coins 140\ngems 20\n")
		case "/v1/cosmetic/worn":
			fmt.Fprint(w, "hat_party\n")
		case "/v1/battle/roster":
			fmt.Fprintf(w, "0 %s hat_party,grave_cross\n1 0 -\n", player)
		case "/v1/cosmetic/wear":
			id := r.URL.Query().Get("id")
			if id != "grave_cross" && id != "hat_party" {
				http.Error(w, "not owned", http.StatusNotFound)
				return
			}
			// 同一种只戴一件：戴上 grave_cross 之后，原先戴着的 hat_party 还在（另一种）。
			fmt.Fprint(w, "hat_party\n")
			if id != "hat_party" {
				fmt.Fprintln(w, id)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	exe := buildCSharp(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-gate", gate, "-match", match, "-name", "csharp", "-api", api.URL).CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", err, out, c.log("matchd"), c.log("battled"))
	}
	for _, want := range []string{"client   profile mmr=1000 games=2 wins=1", "client   matches 2 first=b-new settled win",
		"client   replay b-new 7 bytes", "client   replay b-old refused: 404",
		"client   catalog 2 items", "client   catalog   grave_cross 150 -", "client   catalog   hat_party 200 owned",
		"client   bought grave_cross coins=140 gems=20",
		"client   worn 1 hat_party", "client   wearing hat_party grave_cross",
		"client   roster 2 seats", "client   roster   seat 0 player " + player + " wears hat_party,grave_cross",
		"client   roster   seat 1 player 0 wears -",
		// 会话在排到之后、握手之前自己问了一次名册（`OnlineSession.Begin`），表按席位排好
		"client   session worn 0=hat_party,grave_cross 1=-"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# client did not print %q:\n%s", want, out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	// 第 1 次是会话自己问的名册（排到之后、握手之前），然后才是冒烟打完之后的那一串。
	if len(asked) != 10 || !strings.HasPrefix(asked[0], "/v1/battle/roster?battle=b") ||
		asked[1] != "/v1/matches?limit=5" || asked[2] != "/v1/profile?" ||
		asked[3] != "/v1/replay?battle=b-new" || asked[4] != "/v1/replay?battle=b-old" ||
		asked[5] != "/v1/catalog?" || asked[6] != "POST /v1/cosmetic/buy?id=grave_cross" ||
		asked[7] != "/v1/cosmetic/worn?" || asked[8] != "POST /v1/cosmetic/wear?id=grave_cross" ||
		!strings.HasPrefix(asked[9], "/v1/battle/roster?battle=b") {
		t.Fatalf("the C# client asked apid for %v, want roster (the session's own), matches?limit=5, profile, replay b-new, replay b-old, catalog, buy grave_cross, worn, wear grave_cross, roster", asked)
	}
}

// Unity 壳里的商城面板（`ShopPanel`：不靠 Unity 的一个普通类，`BoomSquadRunner` 的 OnGUI 只是把它画出来）：打开 = 登录（gated）
// + 钱包 + 目录 + 戴着的一览（apid，都在线程上，主线程等 `Busy` 落地）；买一件买不起的被拒（402）要留在面板上（`Error`，面板还是
// Ready）而不是把它弄成失败的；买得起的买成之后目录再拿一遍（那件变成 owned）；再把刚买的戴上。apid 是替身（钱包多一行、crown 回
// 402）。打不开（apid 不在家）是"失败"：面板 `Failed`，冒烟退出 2。
func TestCSharpShopPanelOpensBuysAndWears(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate := c.startHTTP(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key)
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)
	var mu sync.Mutex
	var asked []string
	owned := map[string]bool{"hat_party": true}
	prices := map[string]string{"crown": "5000", "grave_cross": "150", "hat_party": "200"}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodPost) || len(r.Header.Get("Authorization")) < 8+32 ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "Session ") {
			http.Error(w, "a session is required", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		id := r.URL.Query().Get("id")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/wallet":
			fmt.Fprint(w, "coins 1000\ngems 20\n")
		case r.Method == http.MethodGet && r.URL.Path == "/v1/catalog":
			for _, item := range []string{"crown", "grave_cross", "hat_party"} {
				o := "0"
				if owned[item] {
					o = "1"
				}
				fmt.Fprintf(w, "%s %s %s\n", item, prices[item], o)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cosmetic/buy":
			if r.Header.Get("Idempotency-Key") == "" {
				http.Error(w, "Idempotency-Key header is required", http.StatusBadRequest)
				return
			}
			if id == "crown" {
				http.Error(w, "not enough coins", http.StatusPaymentRequired)
				return
			}
			mu.Lock()
			owned[id] = true
			mu.Unlock()
			fmt.Fprint(w, "coins 850\ngems 20\n")
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cosmetic/worn":
			fmt.Fprint(w, "hat_party\n")
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cosmetic/wear":
			fmt.Fprint(w, "hat_party\n"+id+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	exe := buildCSharp(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-shop", "1", "-gate", gate, "-api", api.URL, "-name", "shopper").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -shop: %v\n%s", err, out)
	}
	for _, want := range []string{
		"client   shop  open items=3 coins=1000 gems=20 worn=hat_party",
		"client   shop  catalog   crown 5000 -",
		"client   shop  catalog   grave_cross 150 -",
		"client   shop  catalog   hat_party 200 owned",
		// 最贵的那件买不起：面板还是开着的，话在 Error 里。
		"client   shop  buy crown refused: 402",
		// 最便宜的那件买成了：钱包是买完的，目录重新拿过（那件 owned）。
		"client   shop  buy grave_cross coins=850 gems=20 owned=True",
		"client   shop  wear grave_cross worn=hat_party grave_cross",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# shop did not print %q:\n%s", want, out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	// 打开：钱包、目录、戴着的一览；买 crown 被拒；买 grave_cross；买成之后目录再拿一遍；戴上。
	want := []string{"GET /v1/wallet", "GET /v1/catalog", "GET /v1/cosmetic/worn", "POST /v1/cosmetic/buy",
		"POST /v1/cosmetic/buy", "GET /v1/catalog", "POST /v1/cosmetic/wear"}
	if strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Fatalf("the C# shop asked apid for %v, want %v", asked, want)
	}
	// apid 不在家：面板是 Failed（不是一直在 Loading），冒烟退出 2。
	dead, err := exec.CommandContext(ctx, exe, "-shop", "1", "-gate", gate, "-api", "http://127.0.0.1:1", "-name", "shopper").CombinedOutput()
	if err == nil || !strings.Contains(string(dead), "client   shop  failed ") {
		t.Fatalf("a dead apid must fail the panel (exit 2), got %v:\n%s", err, dead)
	}
}

// HUD（`Hud.Read`：Unity 壳里状态框右边画的那几行，不碰 UnityEngine）：每队活着的虫子几只、血加起来多少、轮到哪一队。冒烟
// `-hotseat-bot 7` 在第 1 tick、第一次轮到队 1、收场各打一行 `client   botseat  tick T  hud 0=hp/alive 1=hp/alive 2=0/0 3=0/0 on=team`（四队的
// 场地，这一局只用两队；seed 7：第 1 tick `0=400/4 1=400/4 on=0`，队 1 的回合 `1=114/2 on=1`，收场 `0=227/3 1=0/0 on=-`）：开局两队
// 一样多、轮到队 0；轮到队 1 的那行是 `on=1`；收场没有人能输入（`on=-`）、输的那队（收场一行 `winner=` 的对面）`0/0`。
func TestCSharpHudCountsTheLiving(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7: %v\n%s", err, out)
	}
	hud := regexp.MustCompile(`client\s+botseat\s+tick (\d+)\s+hud 0=(\d+)/(\d+) 1=(\d+)/(\d+)(?: \d+=\d+/\d+)* on=(\S+)`).FindAllStringSubmatch(string(out), -1)
	if len(hud) < 3 {
		t.Fatalf("the C# bot-seat smoke printed %d hud lines, want at least 3 (start, team 1's turn, end):\n%s", len(hud), out)
	}
	if hud[0][1] != "1" || hud[0][2] == "0" || hud[0][3] == "0" || hud[0][2] != hud[0][4] || hud[0][3] != hud[0][5] || hud[0][6] != "0" {
		t.Fatalf("the hud at tick 1 is %q, want equal hp and worms on both teams and team 0 on turn", hud[0][0])
	}
	if hud[1][6] != "1" {
		t.Fatalf("the second hud line is %q, want team 1 on turn", hud[1][0])
	}
	last := hud[len(hud)-1]
	done := regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=(\d+) frames=\d+ hash=0x[0-9a-f]{16} turns=\d+ winner=(-?\d+)`).
		FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# bot-seat smoke did not finish:\n%s", out)
	}
	if last[1] != done[1] || last[6] != "-" {
		t.Fatalf("the last hud line is %q, want tick %s and on=- (nobody can act after the game):\n%s", last[0], done[1], out)
	}
	loser := "1"
	if done[2] == "1" {
		loser = "0"
	}
	if !strings.Contains(last[0], " "+loser+"=0/0 ") {
		t.Fatalf("the hud at the end (%s) must show the losing team %s with 0 hp / 0 worms (winner %s):\n%s", last[0], loser, done[2], out)
	}
}

// 回合那一行（`Hud.Turn`：第几个回合、相位、武器槽、瞄准相位还剩几秒、瞄准角、力度；冒烟 `-hotseat-bot 7` 在同样三处多打一行
// `turn`）：第 1 tick 是第 1 回合、瞄准相位（1）、还剩整整 `turn_ticks`（本地 1,800 tick = 30 秒，向上取整）；队 1 的第一个回合
// 也在瞄准、还剩 30 秒（seed 7：队 0 的第一发就打死了队 1 的两只，死的跳过，所以它第一次拿到回合已经是第 4 回合，不是第 2）；
// 收场那一行相位是 4（GameOver）、不再计时（`left=-`）。
func TestCSharpHudCountsDownTheTurn(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7: %v\n%s", err, out)
	}
	// 定死的几个点（`Hud.ClockOf`）：向上取整 —— 过了半秒（31 tick）还是 30 秒，满一秒才是 29 秒，最后一秒是 1 秒；
	// 不限时（`turn_ticks` = 0）和不在瞄准相位都不计时（`left=-`）。
	canned := regexp.MustCompile(`client\s+hudclock\s+(ticks=\d+|unlimited|settling) .*left=(\d+|-)s?`).FindAllStringSubmatch(string(out), -1)
	want := map[string]string{"ticks=1": "30", "ticks=31": "30", "ticks=60": "29", "ticks=1799": "1", "unlimited": "-", "settling": "-"}
	if len(canned) != len(want) {
		t.Fatalf("the C# bot-seat smoke printed %d canned clock lines, want %d:\n%s", len(canned), len(want), out)
	}
	for _, c := range canned {
		if c[2] != want[c[1]] {
			t.Fatalf("the clock after %s is %s s, want %s:\n%s", c[1], c[2], want[c[1]], out)
		}
	}
	turn := regexp.MustCompile(`client\s+botseat\s+tick (\d+)\s+turn index=(\d+) phase=(\d+) weapon=(\d+) left=(\d+|-)s? aim=(\d+) power=(\d+)`).
		FindAllStringSubmatch(string(out), -1)
	if len(turn) < 3 {
		t.Fatalf("the C# bot-seat smoke printed %d turn lines, want at least 3 (start, team 1's turn, end):\n%s", len(turn), out)
	}
	// turn[i]: 0 整行, 1 tick, 2 回合号, 3 相位, 4 武器槽, 5 还剩几秒（`-` = 不计时）, 6 瞄准角（度）, 7 力度（%）。
	if turn[0][1] != "1" || turn[0][2] != "1" || turn[0][3] != "1" || turn[0][5] != "30" {
		t.Fatalf("the turn clock at tick 1 is %q, want turn 1 in the aiming phase (1) with 30 s left", turn[0][0])
	}
	if second, _ := strconv.Atoi(turn[1][2]); second < 2 || turn[1][3] != "1" || turn[1][5] != "30" {
		t.Fatalf("team 1's first turn is %q, want a later turn in the aiming phase with 30 s left:\n%s", turn[1][0], out)
	}
	last := turn[len(turn)-1]
	if last[3] != "4" || last[5] != "-" {
		t.Fatalf("the last turn line is %q, want phase 4 (game over) and left=- (no clock):\n%s", last[0], out)
	}
}

// 风力（`Hud.ReadClock` 顺带读只读导出 `sim_wind`：本回合的风和这一局的上限，Q16.16 原始位；回合那一行末尾多一段 `wind=±N%`
// = 风占上限的几成，往右为正、截断；没有风的一局是 `wind=-`）。冒烟 `-hotseat-bot 7` 在同样三处多打一行
// `client   wind  tick T  bits=W max=M bar=B`（B 是开发窗口那条条的长度：`W × 80 / M`，-80..80）。核三件事：第 1 tick 的
// `bits` 是 Rust 单元测试钉死的那个数（`crates/sim-ffi` 的 `sim_wind_hands_out_the_turns_wind`：seed 7、tick 1 = -433，
// 两边各自读一次 `State.wind`，必须一样）；同一 tick 的 `wind=` 和 `bar=` 都能用 Go 整数除法从 `bits` / `max` 重算出来；
// 风的绝对值不超过上限，而且三行里至少两个不同的风（风每个回合重抽一次）。
func TestCSharpHudShowsTheWind(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7: %v\n%s", err, out)
	}
	// 定死的几个点（`Hud.DescribeWind` / `Hud.BarPixels`）：截断、带符号（`+` / `-` / 不带），上限 0 = 这局没有风（`wind=-`、条长 0）。
	canned := regexp.MustCompile(`client\s+hudwind\s+bits=(-?\d+) max=(\d+) wind=(\S+) bar=(-?\d+)`).FindAllStringSubmatch(string(out), -1)
	want := [][4]string{{"-433", "1966", "-22%", "-17"}, {"1966", "1966", "+100%", "80"}, {"0", "0", "-", "0"}}
	if len(canned) != len(want) {
		t.Fatalf("the C# bot-seat smoke printed %d canned wind lines, want %d:\n%s", len(canned), len(want), out)
	}
	for i, c := range canned {
		if c[1] != want[i][0] || c[2] != want[i][1] || c[3] != want[i][2] || c[4] != want[i][3] {
			t.Fatalf("canned wind line %d is %q, want bits=%s max=%s wind=%s bar=%s:\n%s", i, c[0], want[i][0], want[i][1], want[i][2], want[i][3], out)
		}
	}
	wind := regexp.MustCompile(`client\s+wind\s+tick (\d+)\s+bits=(-?\d+) max=(\d+) bar=(-?\d+)`).FindAllStringSubmatch(string(out), -1)
	turn := regexp.MustCompile(`client\s+botseat\s+tick (\d+)\s+turn .* wind=(\S+)`).FindAllStringSubmatch(string(out), -1)
	if len(wind) < 3 || len(turn) != len(wind) {
		t.Fatalf("the C# bot-seat smoke printed %d wind lines and %d turn lines, want the same count, at least 3:\n%s", len(wind), len(turn), out)
	}
	seen := map[string]bool{}
	for _, w := range wind {
		bits, _ := strconv.Atoi(w[2])
		max, _ := strconv.Atoi(w[3])
		bar, _ := strconv.Atoi(w[4])
		if max != 1966 || bits < -max || bits > max {
			t.Fatalf("wind line %q: want |bits| <= max and max 1966 (the local spec's wind_max = 3/100):\n%s", w[0], out)
		}
		if bar != bits*80/max {
			t.Fatalf("wind line %q: bar %d, want %d (bits x 80 / max):\n%s", w[0], bar, bits*80/max, out)
		}
		percent := bits * 100 / max
		wantWind := strconv.Itoa(percent) + "%"
		if percent > 0 {
			wantWind = "+" + wantWind
		}
		var line string
		for _, l := range turn {
			if l[1] == w[1] {
				line = l[0]
			}
		}
		if line == "" || !strings.HasSuffix(line, " wind="+wantWind) {
			t.Fatalf("wind line %q (bits %d of %d): the turn line at tick %s must end with wind=%s:\n%s", w[0], bits, max, w[1], wantWind, out)
		}
		seen[w[2]] = true
	}
	if wind[0][1] != "1" || wind[0][2] != "-433" {
		t.Fatalf("the wind at tick 1 is %q, want bits=-433 (pinned by the Rust unit test sim_wind_hands_out_the_turns_wind):\n%s", wind[0][0], out)
	}
	if len(seen) < 2 {
		t.Fatalf("the wind never changed across %d turns (%v); it is redrawn every turn:\n%s", len(wind), seen, out)
	}
}

// 收场（`Hud.Winner`：`IsOver` 之后还有虫子活着的那一队，同归于尽是 `Nobody`）：hud 行末尾多一段 `over=队号`（没收场 / 平局 `over=-`），
// 收场那一行的 `over=` 要等于收场那一行 `winner=` 的那个数；`Lines()` 的最后一行换成 `game over   team N wins`。
func TestCSharpHudNamesTheWinner(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7: %v\n%s", err, out)
	}
	hud := regexp.MustCompile(`client\s+botseat\s+tick (\d+)\s+hud .* on=(\S+) over=(\S+)`).FindAllStringSubmatch(string(out), -1)
	if len(hud) < 3 {
		t.Fatalf("the C# bot-seat smoke printed %d hud lines with over=, want at least 3:\n%s", len(hud), out)
	}
	done := regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=\d+ frames=\d+ hash=0x[0-9a-f]{16} turns=\d+ winner=(-?\d+)`).
		FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# bot-seat smoke did not finish:\n%s", out)
	}
	if hud[0][3] != "-" {
		t.Fatalf("the hud at tick 1 is %q, want over=- (the game is still on)", hud[0][0])
	}
	last := hud[len(hud)-1]
	if last[3] != done[1] {
		t.Fatalf("the last hud line is %q, want over=%s (the winner the smoke named)", last[0], done[1])
	}
	if !strings.Contains(string(out), "client   hudlines  game over   team "+done[1]+" wins") {
		t.Fatalf("the C# smoke did not print the game-over line for team %s:\n%s", done[1], out)
	}
	// 定死的几个点（`Hud.WinnerOf` / `Hud.GameOverLine`；同归于尽那一支冒烟自己的一局走不到）：收场之后没有哪一队还有活虫 → `over=-`
	// 和 `game over   draw`；只有队 0 / 只有队 1 还有活虫 → 那一队。
	for _, want := range []string{"client   hudwinner  alive=0,0 over=-", "client   hudwinner  alive=3,0 over=0", "client   hudwinner  alive=0,2 over=1",
		"client   hudover  winner=- game over   draw", "client   hudover  winner=0 game over   team 0 wins"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# smoke did not print %q:\n%s", want, out)
		}
	}
}

// 准星线（`AimGuide.Read`）：从炮口出发（炮口 = 身体中心沿瞄准方向 10 格，身体中心在脚底上方 4 格 —— sim 的 `Worm::muzzle`、
// `WORM_H` / 2）、沿发射方向（`sim_dir`，炮弹初速度用的就是它）、长 `48 + power >> 9` 格（和开发窗口 `draw.rs` 同一个式子）。
// 方向由 Go 这边拿 aim 角用浮点三角函数另算一遍，两端点的差要在 ±2 格以内；收场之后不画（`hidden`）。
// 开头另有四段定死的（`AimGuide.Extend`，从原点出发）：0 / 45 / 90 / 180 度和力度那一项（0 → 48 格、满力 → 175 格）。
func TestCSharpAimGuidePointsWhereTheShotGoes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7: %v\n%s", err, out)
	}
	for _, want := range []string{
		"client   aimline  steps=0 power=0  len 48  to 48,0",
		"client   aimline  steps=128 power=65535  len 175  to 123,123",
		"client   aimline  steps=256 power=0  len 48  to 0,48",
		"client   aimline  steps=512 power=8192  len 64  to -64,0",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# smoke did not print %q:\n%s", want, out)
		}
	}
	aim := regexp.MustCompile(`client\s+aim\s+tick (\d+)\s+from (-?\d+),(-?\d+)\s+to (-?\d+),(-?\d+)\s+len (\d+)\s+aim=(\d+)\s+power=(\d+)\s+body (-?\d+),(-?\d+)`).
		FindAllStringSubmatch(string(out), -1)
	if len(aim) < 2 {
		t.Fatalf("the C# bot-seat smoke printed %d aim lines, want at least 2:\n%s", len(aim), out)
	}
	for _, m := range aim {
		n := make([]int, len(m)-1)
		for i := range n {
			n[i], _ = strconv.Atoi(m[i+1])
		}
		tick, fx, fy, tx, ty, length, steps, power, bx, by := n[0], n[1], n[2], n[3], n[4], n[5], n[6], n[7], n[8], n[9]
		if length != 48+(power>>9) {
			t.Fatalf("tick %d: the aim line is %d cells long at power %d, want %d", tick, length, power, 48+(power>>9))
		}
		theta := 2 * math.Pi * float64(steps) / 1024
		cos, sin := math.Cos(theta), math.Sin(theta)
		near := func(got, want float64) bool { return math.Abs(got-want) <= 2 }
		// 线尾 = 炮口 + 长 × 方向（sim 的 y 朝下，90 度是 +y，和 sin 同号）。
		if !near(float64(tx-fx), float64(length)*cos) || !near(float64(ty-fy), float64(length)*sin) {
			t.Fatalf("tick %d: aim=%d goes (%d,%d) → (%d,%d), want about (%.1f,%.1f) from the muzzle:\n%s",
				tick, steps, fx, fy, tx, ty, float64(length)*cos, float64(length)*sin, m[0])
		}
		// 炮口 = 身体中心（脚底上方 4 格）沿瞄准方向 10 格。
		if !near(float64(fx-bx), 10*cos) || !near(float64(fy-(by-4)), 10*sin) {
			t.Fatalf("tick %d: aim=%d muzzle (%d,%d) is not 10 cells from the body centre (%d,%d) in that direction:\n%s",
				tick, steps, fx, fy, bx, by-4, m[0])
		}
	}
	done := regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=(\d+)`).FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# bot-seat smoke did not finish:\n%s", out)
	}
	hidden := regexp.MustCompile(`client\s+aim\s+tick (\d+)\s+hidden`).FindAllStringSubmatch(string(out), -1)
	if len(hidden) != 1 || hidden[0][1] != done[1] {
		t.Fatalf("the aim guide after the game: %v, want exactly one line at tick %s saying hidden:\n%s", hidden, done[1], out)
	}
}

// 装饰物 id → 场景里画成什么（`Hats.Of`）：形状看前缀、颜色看字节和，和开发窗口 `draw.rs` 的 `worn_glyph` 同一张判据；
// 名册 → 一席一段的表（`Hats.Table`）按席位号放（一队一格，四队就是四格）、席位号超出队数的丢掉、没出现的席位是空的。冒烟 `-hats` 不联机，只算这几行
// （Unity 那半 —— `WormDrawer` 按这张表给每队的球加几何体 —— 只有 `TestUnityShellCompiles` 编一遍）。
func TestCSharpSmokeNamesTheHats(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hats", "hat_party,grave_cross,skin_gold,crown").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hats: %v\n%s", err, out)
	}
	for _, want := range []string{
		"client   hats   hat_party hat 0",
		"client   hats   grave_cross cross 2",
		"client   hats   skin_gold ring 2",
		"client   hats   crown dot 1",
		"client   hats   table 4 seats: 0=hat_party,grave_cross 1=- 2=skin_gold 3=-",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# client did not print %q:\n%s", want, out)
		}
	}
}

// 热座（不联机、不起服务端，只要 wasm）：`HotSeat.Poll` 照 sim-dev `controls.rs` 的映射把按键变成帧 —— 走路按住发 ±1、
// 松开发 0；↑↓ 瞄准发的是绝对值、跟着虫子的朝向翻（Shift 一步 8，否则 1）；X / Z 调力度（Shift 一步 2000，否则 400）；
// 数字键选武器（1–4 对槽 0–3，5–9 对槽 5–9）；J 跳、B 后空翻、空格开火、回车结束回合；轮不到本地席位（开火后的
// Resolving / Settling、对手的回合）一帧也不发。冒烟 `-hotseat` 按一份写死的按键表打一局，每个帧一行、几个检查点一行状态：
// 这里逐行核对（期望值按 controls.rs 手算；开局瞄准按 turn.rs 是 896、朝左 640，力度 32768），状态行证明帧真的进了 sim
// （walk / weapon / power 变了），收场那一行钉住整局（哈希是第一次跑出来的数，没有第二份实现可以对）。
func TestCSharpHotSeatMapsKeys(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat: %v\n%s", err, out)
	}
	start := regexp.MustCompile(`client\s+hotseat\s+start seed=7 tick=1 turn=1 worm=(\d+) facing=(-?\d+) aim=(\d+) power=(\d+)`).
		FindStringSubmatch(string(out))
	if start == nil {
		t.Fatalf("the C# hot-seat smoke did not print its start line:\n%s", out)
	}
	facing, _ := strconv.Atoi(start[2])
	aim, _ := strconv.Atoi(start[3])
	want := 896
	if facing < 0 {
		want = 640
	}
	if aim != want || start[4] != "32768" {
		t.Fatalf("the local match starts at aim=%d power=%s (facing %d), want aim=%d power=32768:\n%s", aim, start[4], facing, want, out)
	}
	// ↑ 永远是抬高炮口：朝右减、朝左加，整圈 1024 步绕回来。
	steps := func(n int) int { return ((aim+n*facing)%1024 + 1024) % 1024 }
	worm := start[1]
	state := func(tick, aimSteps, power, weapon, walk int) string {
		return fmt.Sprintf("client   hotseat  tick %d  state turn=1 worm=%s facing=%d aim=%d power=%d weapon=%d walk=%d phase=1",
			tick, worm, facing, steps(aimSteps), power, weapon, walk)
	}
	for _, want := range []string{
		"client   hotseat  tick 1  Move x=1",
		state(3, 0, 32768, 0, 1),
		"client   hotseat  tick 4  Move x=0",
		state(5, 0, 32768, 0, 0),
		fmt.Sprintf("client   hotseat  tick 6  Aim angle=%d power=32768", steps(-1)),
		fmt.Sprintf("client   hotseat  tick 7  Aim angle=%d power=32768", steps(-2)),
		fmt.Sprintf("client   hotseat  tick 9  Aim angle=%d power=32768", steps(6)),
		fmt.Sprintf("client   hotseat  tick 10  Aim angle=%d power=32768", steps(14)),
		state(11, 14, 32768, 0, 0),
		fmt.Sprintf("client   hotseat  tick 12  Aim angle=%d power=33168", steps(14)),
		fmt.Sprintf("client   hotseat  tick 13  Aim angle=%d power=33568", steps(14)),
		fmt.Sprintf("client   hotseat  tick 15  Aim angle=%d power=31568", steps(14)),
		fmt.Sprintf("client   hotseat  tick 16  Aim angle=%d power=29568", steps(14)),
		state(17, 14, 29568, 0, 0),
		"client   hotseat  tick 18  UseItem weapon=2",
		state(19, 14, 29568, 2, 0),
		"client   hotseat  tick 19  UseItem weapon=5",
		state(20, 14, 29568, 5, 0),
		"client   hotseat  tick 20  UseItem weapon=0",
		state(21, 14, 29568, 0, 0),
		"client   hotseat  tick 22  Jump x=0",
		"client   hotseat  tick 40  Jump x=1",
		"client   hotseat  tick 120  Fire",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# hot-seat smoke did not print %q:\n%s", want, out)
		}
	}
	// 开火之后（Resolving / Settling、然后是对手的回合）冒烟一直按着 →、还在第 130 tick 敲了空格 / 回车 / J：这些一帧都不该发。
	// 轮回本地席位那一下（对手 1800 tick 超时）→ 还按着，所以先一帧 Move x=1，下一 tick 松开一帧 0，再过两 tick 回车 EndTurn。
	post := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+Move x=1\s+client\s+hotseat\s+tick (\d+)\s+Move x=0\s+client\s+hotseat\s+tick (\d+)\s+EndTurn`).
		FindStringSubmatch(string(out))
	if post == nil {
		t.Fatalf("the C# hot-seat smoke did not resume the local seat after the shot:\n%s", out)
	}
	resume, _ := strconv.Atoi(post[1])
	if resume <= 120 || post[2] != strconv.Itoa(resume+1) || post[3] != strconv.Itoa(resume+3) {
		t.Fatalf("after the shot the frames came at ticks %s / %s / %s, want R / R+1 / R+3:\n%s", post[1], post[2], post[3], out)
	}
	// 一共 19 帧：前面 16 帧 + 回来之后的 3 帧；多一帧就说明不该发的时候发了。
	if n := len(regexp.MustCompile(`client\s+hotseat\s+tick \d+\s+(Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllString(string(out), -1)); n != 19 {
		t.Fatalf("the C# hot-seat smoke sent %d frames, want 19:\n%s", n, out)
	}
	done := regexp.MustCompile(`client\s+hotseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+)`).FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# hot-seat smoke did not finish:\n%s", out)
	}
	if done[2] != "19" || done[4] != "4" {
		t.Fatalf("the hot-seat run ended at frames=%s turns=%s, want 19 / 4 (turn 1 local fires → 2 opponent times out → 3 local ends the turn → 4 opponent):\n%s", done[2], done[4], out)
	}
	// 这个哈希没有第二份实现可以对（Go 这边没有"喂帧给 wasm"的入口）：它钉住的是"同样的按键 → 同样的局"。
	if want := "client   hotseat  done seed=7 ticks=2207 frames=19 hash=0xd7decdd381a6d138 turns=4"; !strings.Contains(string(out), want) {
		t.Fatalf("the hot-seat run changed; want %q:\n%s", want, out)
	}
}

// 对手那一队没有人按键：轮到它的时候，`HotSeat.AutoPass` 过了 N 个 tick（冒烟 `-autopass N`）就替它发一帧 EndTurn，不用等
// 它的 1,800 tick 超时（上一条测试里本地席位开火之后要等 2,000 多个 tick 才轮回）。核对：正好两次（对手的第 2、第 4 回合）、
// 都是席位 1；第一次在开火之后，本地席位拿回回合（Move x=1 那一帧）是在它之后 60–300 个 tick（结束回合之后至少 Settling
// 60 tick 才换手）；第二次在本地回车之后 119–300 个 tick（Settling 60 + 对手的第 60 个能输入的 tick）；键盘的帧还是那 19 帧（替对手发的那一帧
// 不走键盘那一路）；收场时是第 5 回合、轮到本地席位。
func TestCSharpHotSeatPassesTheOpponentsTurn(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat", "7", "-autopass", "60").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat -autopass: %v\n%s", err, out)
	}
	pass := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+auto-pass seat (\d+) EndTurn`).FindAllStringSubmatch(string(out), -1)
	if len(pass) != 2 {
		t.Fatalf("the opponent's turn was passed %d time(s), want 2 (turns 2 and 4):\n%s", len(pass), out)
	}
	if pass[0][2] != "1" || pass[1][2] != "1" {
		t.Fatalf("the turn was passed for seat %s / %s, want seat 1 both times:\n%s", pass[0][2], pass[1][2], out)
	}
	first, _ := strconv.Atoi(pass[0][1])
	second, _ := strconv.Atoi(pass[1][1])
	post := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+Move x=1\s+client\s+hotseat\s+tick (\d+)\s+Move x=0\s+client\s+hotseat\s+tick (\d+)\s+EndTurn`).
		FindStringSubmatch(string(out))
	if post == nil {
		t.Fatalf("the C# hot-seat smoke did not resume the local seat after the shot:\n%s", out)
	}
	resume, _ := strconv.Atoi(post[1])
	enter, _ := strconv.Atoi(post[3])
	if first <= 121 || resume-first < 60 || resume-first > 300 {
		t.Fatalf("the first pass came at tick %d and seat 0 got the turn back at %d, want the pass after the shot and the handover 60-300 ticks later:\n%s",
			first, resume, out)
	}
	if second-enter < 119 || second-enter > 300 {
		t.Fatalf("the second pass came %d ticks after the local EndTurn (tick %d), want 119-300:\n%s", second-enter, enter, out)
	}
	if n := len(regexp.MustCompile(`client\s+hotseat\s+tick \d+\s+(Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllString(string(out), -1)); n != 19 {
		t.Fatalf("the C# hot-seat smoke sent %d keyboard frames, want 19 (the same script as without -autopass):\n%s", n, out)
	}
	done := regexp.MustCompile(`client\s+hotseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+)`).FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# hot-seat smoke did not finish:\n%s", out)
	}
	if done[2] != "21" || done[4] != "5" {
		t.Fatalf("the hot-seat run ended at frames=%s turns=%s, want 21 / 5 (19 keyboard frames + 2 passes; turn 5 is seat 0's again):\n%s",
			done[2], done[4], out)
	}
	// 钉住整局（哈希是第一次跑出来的数，没有第二份实现可以对）。
	if want := "client   hotseat  done seed=7 ticks=586 frames=21 hash=0x2d278d3585c0dfc8 turns=5"; !strings.Contains(string(out), want) {
		t.Fatalf("the hot-seat run with -autopass changed; want %q:\n%s", want, out)
	}
}

// 热座里对手那一队由原生库里的 bot 打（冒烟 `-hotseat 7 -opponent bot`，`BoomSquadRunner` 热座那一路的形状：键盘只管席位 0，
// 轮不到席位 0 就问 `BotSeat(1)`，它也没有帧才轮到 `AutoPass`）：对手的回合里不再有替它结束回合的那一帧（`auto-pass` 一行都没有），
// bot 的帧都是席位 1 的，至少发过一帧；本地席位开火之后照样拿回回合（Move x=1 / x=0 / EndTurn 那三帧），键盘还是那 19 帧；
// 收场时（回车之后 100 tick：Settling 60 + 对手开火 + Resolving + Settling 60 走不完）回合在 bot 手里，席位 0 不能输入。
// **不钉哈希、不钉回合数**：bot 在确定性边界之外，对手那一发之后哪只虫子还活着、谁接下去都是它说了算。
func TestCSharpHotSeatOpponentIsTheBot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat", "7", "-opponent", "bot").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat -opponent bot: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "auto-pass") {
		t.Fatalf("the opponent's turn was passed for it while the bot was supposed to play it:\n%s", out)
	}
	bot := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+bot seat (\d+) (Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllStringSubmatch(string(out), -1)
	if len(bot) == 0 {
		t.Fatalf("the opponent bot never sent a frame:\n%s", out)
	}
	for _, f := range bot {
		if f[2] != "1" {
			t.Fatalf("the opponent bot sent a frame for seat %s, want seat 1:\n%s", f[2], out)
		}
	}
	post := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+Move x=1\s+client\s+hotseat\s+tick (\d+)\s+Move x=0\s+client\s+hotseat\s+tick (\d+)\s+EndTurn`).
		FindStringSubmatch(string(out))
	if post == nil {
		t.Fatalf("the C# hot-seat smoke did not resume the local seat after the shot:\n%s", out)
	}
	if resume, _ := strconv.Atoi(post[1]); resume <= 120 || post[2] != strconv.Itoa(resume+1) || post[3] != strconv.Itoa(resume+3) {
		t.Fatalf("after the shot the frames came at ticks %s / %s / %s, want R / R+1 / R+3:\n%s", post[1], post[2], post[3], out)
	}
	if n := len(regexp.MustCompile(`client\s+hotseat\s+tick \d+\s+(Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllString(string(out), -1)); n != 19 {
		t.Fatalf("the C# hot-seat smoke sent %d keyboard frames, want 19 (the same script as without the bot):\n%s", n, out)
	}
	done := regexp.MustCompile(`client\s+hotseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+) opponent=bot decisions=(\d+)`).
		FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# hot-seat smoke did not finish with the bot as the opponent:\n%s", out)
	}
	if frames, _ := strconv.Atoi(done[2]); frames != 19+len(bot) {
		t.Fatalf("the run counted %s frames, want 19 keyboard frames + %d bot frames:\n%s", done[2], len(bot), out)
	}
	if turns, _ := strconv.Atoi(done[4]); turns < 3 {
		t.Fatalf("the run ended at turn %s, want at least 3 (turn 1 local fires → 2 the bot → 3 local ends the turn):\n%s", done[4], out)
	}
	if decisions, _ := strconv.Atoi(done[5]); decisions < 1 {
		t.Fatalf("the opponent bot thought %s times, want at least once:\n%s", done[5], out)
	}
}

// 热座里两个人共用一个键盘（冒烟 `-hotseat 7 -two-humans 1`，`BoomSquadRunner` 勾 `hotSeatTwoHumans` 那条路的形状）：轮到谁，
// 同一套按键就是谁的 —— 对手的回合里按键表的帧是席位 1 的（`client   hotseat  tick T  keys seat 1 <意图> …`），没有人替它结束
// 回合（没有 `auto-pass` 行）；本地席位开火之后照样拿回回合（冒烟自己查）；收场的帧数 = 席位 0 的键盘帧 + 席位 1 的键盘帧。
// **不钉哈希**：按键表是给席位 0 的回合写的，对手的回合里它按出来的东西没有第二份实现可以对。
func TestCSharpHotSeatTwoHumansShareTheKeyboard(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat", "7", "-two-humans", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat -two-humans 1: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "auto-pass") {
		t.Fatalf("seat 1 was passed for while a second player had the keyboard:\n%s", out)
	}
	them := regexp.MustCompile(`client\s+hotseat\s+tick (\d+)\s+keys seat 1 (Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllStringSubmatch(string(out), -1)
	if len(them) == 0 {
		t.Fatalf("the second player never sent a frame during seat 1's turn:\n%s", out)
	}
	done := regexp.MustCompile(`client\s+hotseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+) two-humans=1`).
		FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# hot-seat smoke did not finish with two humans:\n%s", out)
	}
	mine := regexp.MustCompile(`client\s+hotseat\s+tick \d+\s+(Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllString(string(out), -1)
	if done[2] != strconv.Itoa(len(mine)+len(them)) {
		t.Fatalf("the run counted %s frames, want %d keyboard frames of seat 0 + %d of seat 1:\n%s", done[2], len(mine), len(them), out)
	}
	if turns, _ := strconv.Atoi(done[4]); turns < 3 {
		t.Fatalf("the run ended at turn %s, want at least 3 (seat 0 fires → seat 1 → seat 0 ends its turn → seat 1):\n%s", done[4], out)
	}
}

// 两个席位都由原生库里的 bot 打（`BotSeat` → `sim_bot_*` → `bot::seat::Thinker`，和 `bot-match` 同一个 bot）：一局打到
// GameOver；每次决策都有 `nodes > 0`、决策数不少于回合数；每一帧都是此刻的 tick、都是自己席位的（冒烟里查）；把喂过的帧
// 原样放一遍哈希一样（`client   botseat  replay hash=… ok`，C# 这一侧的 `a_bot_game_replays_exactly`）。
// **整局的哈希不钉**：bot 在确定性边界之外（`crates/bot/tests/bot.rs` 开头那段），钉住它等于每改一次搜索就要改这里；
// Thinker 打出来的局和 `driver` 逐字节相同，由 Rust 那边的 `seat::tests::two_thinkers_play_the_drivers_game` 钉着。
func TestCSharpBotSeatPlaysAMatch(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot: %v\n%s", err, out)
	}
	done := regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+) winner=([01]) decisions=(\d+)`).FindStringSubmatch(string(out))
	if done == nil {
		t.Fatalf("the C# bot-seat smoke did not finish a game:\n%s", out)
	}
	ticks, _ := strconv.Atoi(done[1])
	frames, _ := strconv.Atoi(done[2])
	turns, _ := strconv.Atoi(done[4])
	decisions, _ := strconv.Atoi(done[6])
	if ticks >= 12000 || turns < 2 || frames < turns || decisions < turns {
		t.Fatalf("the bots' game ended at ticks=%d frames=%d turns=%d decisions=%d; want a finished game with a decision and a frame per turn:\n%s",
			ticks, frames, turns, decisions, out)
	}
	thinks := regexp.MustCompile(`client\s+botseat\s+think turn=(\d+) tick=(\d+) seat=([01]) nodes=(\d+) ms=(\d+) (prelude|pass|fire)`).FindAllStringSubmatch(string(out), -1)
	if len(thinks) != decisions {
		t.Fatalf("%d think lines but the run counted %d decisions:\n%s", len(thinks), decisions, out)
	}
	for _, th := range thinks {
		if nodes, _ := strconv.Atoi(th[4]); nodes == 0 {
			t.Fatalf("a decision with nodes=0 at turn %s tick %s:\n%s", th[1], th[2], out)
		}
	}
	if n := len(regexp.MustCompile(`client\s+botseat\s+tick \d+\s+seat [01]\s+(Move|Aim|UseItem|Jump|Fire|EndTurn)`).FindAllString(string(out), -1)); n != frames {
		t.Fatalf("%d frame lines but the run counted %s frames:\n%s", n, done[2], out)
	}
	if want := "client   botseat  replay hash=" + done[3] + " ok"; !strings.Contains(string(out), want) {
		t.Fatalf("replaying the bots' own intents did not give the live hash; want %q:\n%s", want, out)
	}
}

// 同一局 bot 对 bot，想的那几步交给线程（冒烟 `-hotseat-bot 7 -threaded 1`：`BotSeat.BeginThink` / `Poll`，Unity 热座里对手走的
// 那条路）：和同步的那一遍（`Think`）比 ticks / frames / hash / turns / winner / decisions，要一模一样 —— 交给线程之后 sim 不走，
// 线程看到的就是主线程停着的那一份局面，想出来的帧 tick 等于停着的那个 tick，喂进去逐字节相同。同步那一遍收场行里没有
// `on-thread`；交给线程的那一遍有，而且不少于决策数：每一次决策都是交给线程想出来的，没有一次落在主线程的同步 `Think` 里
// （想的时候虫子还在前奏里、这次没决策的那些 tick 也算交给线程，所以是"不少于"）。
func TestCSharpThreadedBotSeatPlaysTheSameGame(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	done := regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=(\d+) frames=(\d+) hash=(0x[0-9a-f]{16}) turns=(\d+) winner=([01]) decisions=(\d+)`)
	game := func(args ...string) ([]string, string) {
		t.Helper()
		out, err := exec.Command(exe, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("NetBridgeSmoke %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		d := done.FindStringSubmatch(string(out))
		if d == nil {
			t.Fatalf("NetBridgeSmoke %s did not finish a game:\n%s", strings.Join(args, " "), out)
		}
		return d, string(out)
	}
	sync, syncOut := game("-hotseat-bot", "7")
	threaded, threadedOut := game("-hotseat-bot", "7", "-threaded", "1")
	for i := 1; i < len(sync); i++ {
		if sync[i] != threaded[i] {
			t.Fatalf("the game thought on a worker thread differs from the synchronous one at field %d: %q vs %q\n--- synchronous ---\n%s\n--- threaded ---\n%s",
				i, sync[i], threaded[i], syncOut, threadedOut)
		}
	}
	if strings.Contains(syncOut, "on-thread=") {
		t.Fatalf("the synchronous run reported on-thread=\n%s", syncOut)
	}
	onThread := regexp.MustCompile(` on-thread=(\d+) \(`).FindStringSubmatch(threadedOut)
	if onThread == nil {
		t.Fatalf("the threaded run's done line has no on-thread=\n%s", threadedOut)
	}
	decisions, _ := strconv.Atoi(threaded[6])
	if n, _ := strconv.Atoi(onThread[1]); n < 1 || n < decisions {
		t.Fatalf("the threaded run handed %s thinks to the worker thread for %s decisions; want at least one per decision:\n%s", onThread[1], threaded[6], threadedOut)
	}
}

// 同一件事对着真的 apid + PostgreSQL（只在本机跑，CI 的 Windows 列没有库）：`GET /v1/matches` 的第一行是刚打完的
// 这一局、状态 settled；`GET /v1/profile` 的局数是 1（和 bot 打的一局不动等级分）；`GET /v1/replay` 拿到的录像和
// battled 落盘的那份一样长。结算和落盘在收场之后一会儿才到，客户端要等一等再问 —— 先等到 settled 再读战绩，
// 反过来（先问战绩）会赶在结算入库之前，数出 0 局。
func TestCSharpClientFetchesTheReplayApidHas(t *testing.T) {
	db := pgschema.TestURL(t)
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	c.gated = c.startHTTP(t, "gated", bin["gated"], "-db", db, "-allow-dev-signin", "-service-token", token, "-key", key)
	waitHTTP(t, c.gated+"/v1/whoami", http.StatusUnauthorized)
	records := filepath.Join(c.dir, "records")
	c.api = c.startHTTP(t, "apid", bin["apid"], "-db", db, "-gate", c.gated, "-service-token", token,
		"-record-dir", records)
	waitHTTP(t, c.api+"/v1/wallet", http.StatusUnauthorized)
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", records)
	c.match = c.startHTTP(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-api", c.api, "-service-token", token,
		"-gate", c.gated, "-ticket-key", key+".pub",
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, c.match+"/v1/queue", http.StatusMethodNotAllowed)

	exe := buildCSharp(t, c)
	name := "csharp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-gate", c.gated, "-match", c.match, "-name", name, "-api", c.api).CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", err, out, c.log("matchd"), c.log("battled"))
	}
	c.awaitLog(t, "battled", `settle\s+\S+: settled`)
	m := regexp.MustCompile(`settle\s+(\S+): settled`).FindStringSubmatch(c.log("battled"))
	if m == nil {
		t.Fatalf("battled never settled:\n%s", c.log("battled"))
	}
	battle := m[1]
	var file []byte
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if file, err = os.ReadFile(filepath.Join(records, battle+".wrpl")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled did not record %s:\n%s", battle, c.log("battled"))
		}
	}
	for _, want := range []string{"client   matches 1 first=" + battle + " settled ",
		fmt.Sprintf("client   replay %s %d bytes", battle, len(file)),
		// 名册：真 apid 从库里读回这一局的席位（开局那刻什么都没戴：商城是打完之后才逛的）。
		"client   roster 2 seats", "client   roster   seat 1 player 0 wears -"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# client did not print %q:\n%s\n--- battled:\n%s", want, out, c.log("battled"))
		}
	}
	if !strings.Contains(string(out), "client   profile mmr=1000 games=1 ") {
		t.Fatalf("a match against a bot must not move the MMR; the profile line is off:\n%s", out)
	}
	// 商城：真 apid 的目录是五件；新账号只有 40 金币，最便宜的 150 —— 买第一件要是"被拒 402"，不是失败；
	// 什么都没买成，所以戴着的一览是空的、没有可戴的。
	for _, want := range []string{"client   catalog 5 items", "client   bought grave_cross refused: 402",
		"client   worn 0", "client   wearing nothing: nothing is owned"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("the C# client did not print %q:\n%s", want, out)
		}
	}
}

// 拿到的录像要能放：C# 客户端把 battled 落盘的 `.wrpl` 从头放到尾 —— 一个 tick 一个 tick地喂给 sim（和
// `worms.ReplayOutcome` 同一条路），终局哈希等于头部记的那个、tick 数对得上、赢家和 battled 收场时说的那个一样。
// 不登录、不排队：`-play-replay` 只要 wasm。
func TestCSharpClientPlaysARecordedReplay(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	c, bin := buildHosts(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("matchd:\n%s", c.log("matchd"))
		}
	})
	key, token := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(token) // 替身 apid 核对的是凭据本身，不是它的文件
	if err != nil {
		t.Fatal(err)
	}
	c.service = strings.TrimSpace(string(raw))
	c.fakeApid(t) // 录像的名字就是局号：battled 只在 matchd 带了 `-api`（有局号可报）时才录
	// 开局那刻戴着的跟着录像走（容器版本 3）：C# 读回来，一席一行。
	c.wornFor = func(string) (int, string) { return 0, "hat_party\ngrave_cross\n" }
	gate := c.startHTTP(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key)
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)
	records := filepath.Join(c.dir, "records")
	// 自定义规则（`rules-example.txt`：海绵火箭筒、摔伤、击退）→ 录像是容器版本 3 **带内容块**（默认内容的录像只有
	// 帧和"戴着什么"）：C# 要把内容块从"戴着什么"前面切出来、用同一份内容开局，放到同一个哈希。
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", records,
		"-rules", filepath.Join("..", "..", "content", "rules-example.txt"))
	match := c.startHTTP(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-service-token", token, "-api", c.api,
		"-ticket-key", key+".pub", "-gate", gate, "-fill-after", "1s", "-abandon-after", "0",
		"-ticks", "20000")
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)

	exe := buildCSharp(t, c)
	play := func(args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		argv := append([]string{"-gate", gate, "-match", match, "-name", "csharp"}, args...)
		out, err := exec.CommandContext(ctx, exe, argv...).CombinedOutput()
		if err != nil {
			t.Fatalf("NetBridgeSmoke %v: %v\n%s\n--- matchd:\n%s\n--- battled:\n%s", args, err, out, c.log("matchd"), c.log("battled"))
		}
		return string(out)
	}
	// 先打一局，让 battled 把它录下来。联机那一路数到的 TerrainCarved（`RoomClient.CarvedTotal`）是下面放录像
	// 时要比的数：同一局、同一个模拟器，放出来的那一块一块要一样多（渲染层靠它知道重画哪一块）。
	first := play()
	if !strings.Contains(first, "turns  OK") {
		t.Fatalf("the C# client did not finish the match it was recorded for:\n%s", first)
	}
	carved := regexp.MustCompile(`client\s+carved (\d+) dirty=`).FindStringSubmatch(first)
	if carved == nil || carved[1] == "0" {
		t.Fatalf("the C# client saw no TerrainCarved event in the recorded match:\n%s", first)
	}
	ended := regexp.MustCompile(`room 1 ended, winner=(-?\d+) hash=(0x[0-9a-f]+)`).
		FindStringSubmatch(c.awaitLog(t, "battled", `room 1 ended, winner=(-?\d+) hash=(0x[0-9a-f]+)`))
	if ended == nil {
		t.Fatalf("battled's last line does not parse:\n%s", c.log("battled"))
	}
	// 局号是 matchd 报给替身 apid 的那一个；录像在收场之后才落盘：等到它出现（最多 10 秒）。
	c.mu.Lock()
	if len(c.starts) != 1 {
		c.mu.Unlock()
		t.Fatalf("apid's stand-in was told about %d battle(s), want one", len(c.starts))
	}
	battle := c.starts[0]["battle"]
	c.mu.Unlock()
	recording := filepath.Join(records, battle+".wrpl")
	var file []byte
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var err error
		if file, err = os.ReadFile(recording); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("battled did not record %s:\n%s", battle, c.log("battled"))
		}
	}
	// 头部的三个数（`worms/record.go` 的偏移）：tick 数 16、终局哈希 48。
	ticks := binary.LittleEndian.Uint32(file[16:])
	expect := binary.LittleEndian.Uint64(file[48:])

	out := play("-play-replay", recording)
	if line := regexp.MustCompile(`client   replay [^\r\n]*`).FindString(out); line != "" {
		t.Log(line)
	}
	for _, want := range []string{fmt.Sprintf("client   replay %s ticks=%d ", filepath.Base(recording), ticks),
		// C# 那边是 `{5:x16}`（补零到 16 位）：这里也要补零，不然终局哈希最高一位是 0 的局就对不上（CI 第 119 次）。
		"carved=" + carved[1] + " ", fmt.Sprintf("hash=0x%016x ", expect), fmt.Sprintf("winner=%s ", ended[1]), "verified=True"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the C# client did not print %q while playing %s:\n%s", want, recording, out)
		}
	}
	// 拖进度条（`ReplayPlayer.Seek`：录像确定，"倒回去"只有一条路 —— 从头重放到那个 tick）：先放到 2/3 处再倒回 1/3 处，
	// 哈希要和一份新开的、一路放到 1/3 处的一样；直接拖到末尾要 Done 且 Verified（终局哈希等于头部的）；拖回 0 再放到底，
	// 挖过的块数和第一遍一样多（`CarvedTotal` 重头数）、还是 Verified。
	seek := play("-play-replay", recording, "-seek-check", "1")
	for _, want := range []string{"client   replay  seek  step-to=", " hash=0x", " ok", "client   replay  seek  to=end ticks=", " verified=True",
		"client   replay  seek  to=0 then played: carved=" + carved[1] + " ", " verified=True"} {
		if !strings.Contains(seek, want) {
			t.Fatalf("the C# client did not print %q while seeking in %s:\n%s", want, recording, seek)
		}
	}
	if n := strings.Count(seek, "client   FAIL"); n != 0 {
		t.Fatalf("the C# client reported %d failure(s) while seeking in %s:\n%s", n, recording, seek)
	}
	// 个人页（`ProfilePanel`，Unity 壳里按 P 开的那一块；冒烟 `-profile 1`，不排队、不打）：登录、战绩三行、最近几局；点开一局 =
	// 把它的录像从 apid 拿来（`GET /v1/replay`）、放到底 —— tick 数、赢家都和 battled 收场时说的一样，终局哈希和头部记的一样
	// （Verified），挖过的块和联机那一遍一样多。点一局没有录像的是面板上的一句话（面板还开着）。替身 apid 没有这三条 GET
	// （战绩 / 局数 / 录像）：前面再挂一层，这三条自己答（录像就是落盘的那份），别的转给替身。
	// 局数那一行的"玩家"一栏是账号（客户端把它拆成数字）：同一个名字再登录一次拿到的是同一个账号（`-db memory` 的 gated）。
	resp, err := http.Post(gate+"/v1/signin?platform=dev&id=csharp", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	who := regexp.MustCompile(`player (\d+)`).FindStringSubmatch(string(body))
	if resp.StatusCode != http.StatusOK || who == nil {
		t.Fatalf("signing in as csharp: %s %q", resp.Status, body)
	}
	toFake, _ := url.Parse(c.api)
	proxy := httputil.NewSingleHostReverseProxy(toFake)
	pageAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/profile":
			fmt.Fprint(w, "mmr 1000\ngames 1\nwins 1\n")
		case r.Method == http.MethodGet && r.URL.Path == "/v1/matches":
			fmt.Fprintf(w, "battle %s settled win 0 %s,0 2026-12-21T00:00:00Z 2026-12-21T00:00:41Z %d\n", battle, who[1], ticks)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/replay":
			if r.URL.Query().Get("battle") != battle {
				http.Error(w, "no such battle", http.StatusNotFound)
				return
			}
			_, _ = w.Write(file)
		default:
			proxy.ServeHTTP(w, r)
		}
	}))
	defer pageAPI.Close()
	page := play("-profile", "1", "-api", pageAPI.URL)
	// "联机打着的时候不给点"看录像（`ProfilePanel.WatchBlocked`，Unity 壳的 `DrawProfile` 用它决定画按钮还是画 "in a match"）：
	// 只有会话在 Running 才挡；没开会话、Idle、Finished、Failed 都给点。
	for _, want := range []string{"client   profile-page  open mmr=1000 games=1 wins=1",
		"client   profile-page  watch none=ok idle=ok running=in-a-match finished=ok failed=ok",
		"client   profile-page    battle " + battle + " settled win",
		// 没有录像的一局：被拒留在面板上，面板还是开着的。
		"client   profile-page  replay no-such-battle refused: 404",
		"client   profile-page  replay " + battle + " ticks=" + strconv.FormatUint(uint64(ticks), 10) + " winner=" + ended[1] +
			" verified=True carved=" + carved[1]} {
		if !strings.Contains(page, want) {
			t.Fatalf("the C# client did not print %q on its profile page:\n%s", want, page)
		}
	}
	if strings.Contains(page, "client   FAIL") {
		t.Fatalf("the C# client reported a failure on its profile page:\n%s", page)
	}
	// 头部记的格式是 3，末尾那一块说的就是开局那刻每个席位戴的（人两件、bot 没戴）。
	if format := binary.LittleEndian.Uint16(file[simhost.ReplayFormatOffset:]); format != simhost.ReplayFormatWithWorn {
		t.Fatalf("%s says container format %d, want %d", recording, format, simhost.ReplayFormatWithWorn)
	}
	// 问本地那份 wasm：一份 frames 帧的录像多长、内容块多大 —— 文件要刚好是"帧 + 内容块 + 戴着什么"。
	ctxSize, cancelSize := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelSize()
	mod, err := simhost.Load(ctxSize, simhost.DefaultWasmPath())
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(ctxSize)
	in, err := mod.Instance(ctxSize, "content")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	frames := binary.LittleEndian.Uint32(file[12:])
	wornLen := int(binary.LittleEndian.Uint16(file[simhost.ReplayWornLenOffset:]))
	fileSize := int(in.ReplayFileSize(frames)) // 头部 + 帧
	if want := fileSize + int(mod.Sizes().Content) + wornLen; len(file) != want {
		t.Fatalf("%s is %d bytes, want %d (frames + %d-byte content + %d-byte worn block)", recording, len(file), want,
			mod.Sizes().Content, wornLen)
	}
	if want := fmt.Sprintf("content=%d ", mod.Sizes().Content); !strings.Contains(out, want) {
		t.Fatalf("the C# client did not print %q while playing %s (it must cut the content block out):\n%s", want, recording, out)
	}
	for _, want := range []string{"client   replay   seat 0 wears hat_party,grave_cross", "client   replay   seat 1 wears -"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the C# client did not print %q while playing %s:\n%s", want, recording, out)
		}
	}
	// 版本 2 的录像（帧后有内容块、没有"戴着什么"那一块 —— 装饰物之前落的那些局）：把版本 3 那份的末尾切掉、头部说成 2，
	// 也要放得出来：内容块照样切出来（content=N）、谁都不戴（没有 `seat … wears` 那几行）、终局哈希照样对得上。
	v2 := append([]byte(nil), file[:len(file)-wornLen]...)
	binary.LittleEndian.PutUint16(v2[simhost.ReplayFormatOffset:], simhost.ReplayFormatWithContent)
	v2Path := filepath.Join(c.dir, "version2.wrpl")
	if err := os.WriteFile(v2Path, v2, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel2()
	out2, err2 := exec.CommandContext(ctx2, exe, "-play-replay", v2Path).CombinedOutput()
	if err2 != nil {
		t.Fatalf("NetBridgeSmoke -play-replay (version 2): %v\n%s", err2, out2)
	}
	for _, want := range []string{"content=" + strconv.FormatUint(uint64(mod.Sizes().Content), 10) + " ", "verified=True"} {
		if !strings.Contains(string(out2), want) {
			t.Fatalf("the C# client did not print %q while playing the version-2 recording:\n%s", want, out2)
		}
	}
	if strings.Contains(string(out2), "client   replay   seat ") {
		t.Fatalf("the C# client named what seats wear while playing a version-2 recording (it has no worn block):\n%s", out2)
	}
	// 放一份放不出原样的录像要红：把头部记的终局哈希改掉。
	bad := append([]byte(nil), file...)
	bad[48] ^= 1
	broken := filepath.Join(c.dir, "broken.wrpl")
	if err := os.WriteFile(broken, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, exe, "-play-replay", broken).CombinedOutput(); err == nil {
		t.Fatalf("NetBridgeSmoke played a recording whose hash was tampered with and still exited 0:\n%s", out)
	} else if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		t.Fatalf("NetBridgeSmoke on a tampered recording: want exit code 1 (its own assertion), got %v:\n%s", err, out)
	} else if !strings.Contains(string(out), "verified=False") {
		t.Fatalf("the tampered recording was not reported as unverified:\n%s", out)
	}
	// 四条拒收（`Replay.Parse` 的判据；块的格式在 Go / Rust 那边逐条测过，这里只验 C# 读回来也是拒）：截了尾
	// （版本 1 的文件少 7 字节）、头部说的帧数多一帧、帧的 tick 乱了序、"戴着什么"的块坏了（席位数写成 9）。
	// 都是退出 1 + 一行 `client   FAIL`。
	header, frame := 128, int(mod.Sizes().InputFrame)
	plain := append([]byte(nil), file[:fileSize]...) // 只留头部 + 帧，当成版本 1
	binary.LittleEndian.PutUint16(plain[simhost.ReplayFormatOffset:], simhost.ReplayFormatPlain)
	truncated := plain[:len(plain)-7]
	frameCount := append([]byte(nil), file...)
	binary.LittleEndian.PutUint32(frameCount[12:], frames+1)
	outOfOrder := append([]byte(nil), file...)
	if t0 := binary.LittleEndian.Uint32(outOfOrder[header:]); t0 > 0 {
		binary.LittleEndian.PutUint32(outOfOrder[header+frame:], t0-1) // 第 1 帧排到第 0 帧前面
	} else {
		binary.LittleEndian.PutUint32(outOfOrder[header:], binary.LittleEndian.Uint32(outOfOrder[header+frame:])+1)
	}
	wornBad := append([]byte(nil), file...)
	wornBad[len(wornBad)-wornLen] = 9
	for _, bad := range []struct {
		name, want string
		data       []byte
	}{
		{"truncated", "not a multiple of", truncated},
		{"frame-count", "frames, its header says", frameCount},
		{"ticks-out-of-order", "before frame", outOfOrder},
		{"worn-block", "worn block does not parse", wornBad},
	} {
		path := filepath.Join(c.dir, bad.name+".wrpl")
		if err := os.WriteFile(path, bad.data, 0o644); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, exe, "-play-replay", path).CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			t.Fatalf("NetBridgeSmoke on the %s recording: want exit code 1, got %v:\n%s", bad.name, err, out)
		} else if !strings.Contains(string(out), "client   FAIL") || !strings.Contains(string(out), bad.want) {
			t.Fatalf("the %s recording was not refused with %q:\n%s", bad.name, bad.want, out)
		}
	}
}

// goldenHash 问本地那份 wasm：golden 那一局跑满 1000 tick 的哈希（闸表里的 GOLDEN 是同一个数）。
func goldenHash(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	mod, err := simhost.Load(ctx, simhost.DefaultWasmPath())
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(ctx)
	return fmt.Sprintf("0x%016x", mod.Sizes().GoldenHash)
}

// csharpChain 起一条账号模式的 gated + battled + matchd（C# 客户端是登录排队的，`-dev` 的 gated 没有
// `/v1/signin`）：房间的 tick 上限是 ticks，空席位 fillAfter 之后才补 bot。返回 gate / match 的地址。
func csharpChain(t *testing.T, ticks, fillAfter string) (gate, match string, c *chain) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	gate = c.startHTTP(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin",
		"-service-token", token, "-key", key)
	waitHTTP(t, gate+"/v1/whoami", http.StatusUnauthorized)

	bp := startBattled(t, c, bin, "battled", key, token)
	match = c.startHTTP(t, "matchd", bin["matchd"], "-battle", "http://"+bp.control, "-service-token", token,
		"-ticket-key", key+".pub", "-gate", gate,
		"-fill-after", fillAfter, "-abandon-after", "0", "-ticks", ticks)
	waitHTTP(t, match+"/v1/queue", http.StatusMethodNotAllowed)
	return gate, match, c
}

// csharpSmoke 起一条 gated + battled + matchd 的链，把 NetBridgeSmoke 带着额外参数跑一遍，核对收场的
// 那一行和 roomcli 那条测试同样的几项。返回冒烟的全部输出。
func csharpSmoke(t *testing.T, extra ...string) (string, *chain) {
	t.Helper()
	gate, match, c := csharpChain(t, "20000", "1s")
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
// （Wire / GateClient / RoomClient / OnlineSession）、放录像的（ReplayPlayer）、热座读键盘的（HotSeat）和冒烟程序本身。
var csharpSources = []string{
	"unity/Assets/BoomSquad/SimNative.cs",
	"unity/Assets/BoomSquad/SimMatch.cs",
	"unity/Assets/BoomSquad/Wire.cs",
	"unity/Assets/BoomSquad/GateClient.cs",
	"unity/Assets/BoomSquad/RoomClient.cs",
	"unity/Assets/BoomSquad/ReplayPlayer.cs",
	"unity/Assets/BoomSquad/OnlineSession.cs",
	"unity/Assets/BoomSquad/Hats.cs",
	"unity/Assets/BoomSquad/HotSeat.cs",
	"unity/Assets/BoomSquad/TouchButtons.cs",
	"unity/Assets/BoomSquad/HudScale.cs",
	"unity/Assets/BoomSquad/ServerEndpoints.cs",
	"unity/Assets/BoomSquad/BotSeat.cs",
	"unity/Assets/BoomSquad/ShopPanel.cs",
	"unity/Assets/BoomSquad/GatePanel.cs",
	"unity/Assets/BoomSquad/Hud.cs",
	"unity/Assets/BoomSquad/AimGuide.cs",
	"unity/Assets/BoomSquad/ProfilePanel.cs",
	"unity/Tests/NetBridgeSmoke.cs",
}

// shellSources 是 MonoBehaviour 那三个文件（场景里的壳和两个画画的）。它们要 UnityEngine，冒烟程序不编它们，
// 只有 TestUnityShellCompiles 拿手写的替身把它们编一遍。
var shellSources = []string{
	"unity/Assets/BoomSquad/BoomSquadRunner.cs",
	"unity/Assets/BoomSquad/TerrainPainter.cs",
	"unity/Assets/BoomSquad/WormDrawer.cs",
}

// MonoBehaviour 那三个文件只有 Unity 编辑器编得了，而这台机器没有 Unity。这里至少把它们**编一遍**：
// 先把最小的 UnityEngine 替身（`unity/Tests/UnityEngineStub.cs`）编成 dll，再拿它当引用，和联机那一族一起编。
// 抓得住"写错字、用错 `OnlineSession` / `SimMatch` 的成员"；抓不住"Unity 的签名记错了"（替身的签名也是照手册
// 手写的）—— 那一条要等编辑器。
func TestUnityShellCompiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; the Unity shell check runs only on Windows")
	}
	csc := findCsc(t)
	root := simhost.RepoRoot()
	dir := t.TempDir()
	// csc 的参数里以 .cs 结尾的按仓库根目录补全；`/nowarn:0649` 是因为 [SerializeField] 字段由 Unity 赋值，
	// Unity 自己编的时候也不报这条（它生成的工程里 NoWarn 含 0649）。
	run := func(out string, args ...string) {
		t.Helper()
		argv := []string{"/nologo", "/warnaserror+", "/out:" + out}
		argv = append(argv, args...)
		for i, a := range argv {
			if strings.HasSuffix(a, ".cs") {
				argv[i] = filepath.Join(root, filepath.FromSlash(a))
			}
		}
		if msg, err := exec.Command(csc, argv...).CombinedOutput(); err != nil {
			t.Fatalf("csc %s: %v\n%s", filepath.Base(out), err, msg)
		}
	}
	stub := filepath.Join(dir, "UnityEngineStub.dll")
	run(stub, "/target:library", "unity/Tests/UnityEngineStub.cs")
	run(filepath.Join(dir, "Shell.dll"), append([]string{"/target:library", "/platform:x64", "/nowarn:0649", "/r:" + stub},
		append(append([]string{}, csharpSources...), shellSources...)...)...)
}

// 移动端第 3 步：C# 这一侧的库名按平台走。Unity 的平台是编译符号（`UNITY_ANDROID` / `UNITY_IOS`，编辑器里是 `UNITY_EDITOR_*`），
// 这里把那几组符号喂给 csc，各编一个只打 `SimNative.Library` 的小程序。iOS 那边 `sim` 是静态链接进可执行文件的，
// P/Invoke 的库名必须是 `__Internal`；Android 和桌面一样写 `sim_ffi`（Android 的运行时自己补成 `libsim_ffi.so`）。
// 真机上加载得到加载不到，这里验不了 —— 没有 Unity，也没有 arm64 的机器；验的是"编译符号给对了，名字就换"。
func TestSimNativeLibraryNameFollowsThePlatform(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; the Unity shell check runs only on Windows")
	}
	csc := findCsc(t)
	root := simhost.RepoRoot()
	dir := t.TempDir()
	probe := filepath.Join(dir, "LibraryProbe.cs")
	// 不碰任何一个 P/Invoke：静态构造函数读环境变量、按平台调 kernel32，在这台 Windows 上两条路都走得到，但这里只问常量。
	src := "class LibraryProbe { static void Main() { System.Console.WriteLine(BoomSquad.SimNative.Library); } }\n"
	if err := os.WriteFile(probe, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ defines, want string }{
		{"", "sim_ffi"},
		{"UNITY_ANDROID;UNITY_ANDROID_64", "sim_ffi"},
		{"UNITY_IOS", "__Internal"},
		{"UNITY_IOS;UNITY_EDITOR;UNITY_EDITOR_OSX", "sim_ffi"}, // 编辑器里哪怕是 iOS 平台，也是宿主上的动态库
	} {
		exe := filepath.Join(dir, "probe"+strconv.Itoa(i)+".exe")
		args := []string{"/nologo", "/platform:x64", "/warnaserror+", "/out:" + exe, "/main:LibraryProbe"}
		if c.defines != "" {
			args = append(args, "/define:"+c.defines)
		}
		for _, s := range csharpSources {
			if s == "unity/Tests/NetBridgeSmoke.cs" {
				continue // 它有自己的 Main
			}
			args = append(args, filepath.Join(root, filepath.FromSlash(s)))
		}
		args = append(args, probe)
		if msg, err := exec.Command(csc, args...).CombinedOutput(); err != nil {
			t.Fatalf("csc (%s): %v\n%s", c.defines, err, msg)
		}
		out, err := exec.Command(exe).CombinedOutput()
		if err != nil {
			t.Fatalf("probe (%s): %v\n%s", c.defines, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != c.want {
			t.Errorf("defines %q: SimNative.Library = %q, want %q", c.defines, got, c.want)
		}
	}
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

// 版本归档（OVERVIEW §16.1）在 Unity 这一侧：`DllImport("sim_ffi")` 是编译期绑死的名字，运行时换不了 ——
// 但 Windows 找 DLL 的目录可以换：`SimNative` 的静态构造读 `BOOM_SQUAD_SIM_DIR`，设了就先 `SetDllDirectory`
// 指过去，之后 P/Invoke 从那里找 `sim_ffi.dll`。归档于是是"一个版本一个目录、文件名不变"：
// `<DIR>/v<N>/sim_ffi.dll`，N 是录像头部偏移 8 的 `SIM_VERSION`（`Replay.AbiVersion`）。
//
// 这一条钉的是机制本身：exe 旁边**没有** DLL、只有归档目录里有 —— 设了环境变量那一局照样打到收场
// （`SetDllDirectory` 真把搜索路径带过去了）；不设就是加载失败（对照）。今天归档里只有当前这一个版本，
// "旧版放旧录像"要等下一次升版本。
func TestCSharpLoadsTheSimFromTheArchiveDir(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	// 归档布局：一个版本一个目录。版本号问 wasm 那边（`worms.SimVersion` 和 DLL 的 `sim_version()` 是同一个数）。
	archive := filepath.Join(t.TempDir(), "v"+strconv.Itoa(worms.SimVersion))
	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "sim_ffi.dll"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archive, "sim_ffi.dll"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(exe), "sim_ffi.dll")); err != nil {
		t.Fatal(err)
	}

	// 对照：exe 旁边没有 DLL、也没指归档 → 加不起来（`DllNotFoundException`，退出码非零）。
	if out, err := exec.Command(exe, "-hotseat-bot", "7").CombinedOutput(); err == nil {
		t.Fatalf("the smoke ran without a DLL next to the exe and without BOOM_SQUAD_SIM_DIR:\n%s", out)
	}

	cmd := exec.Command(exe, "-hotseat-bot", "7")
	cmd.Env = append(os.Environ(), "BOOM_SQUAD_SIM_DIR="+archive)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -hotseat-bot 7 with BOOM_SQUAD_SIM_DIR=%s: %v\n%s", archive, err, out)
	}
	if !regexp.MustCompile(`client\s+botseat\s+done seed=7 ticks=\d+ frames=\d+ hash=0x[0-9a-f]{16}`).Match(out) {
		t.Fatalf("the bot-seat smoke did not finish from the archived DLL:\n%s", out)
	}
	if !strings.Contains(string(out), "client   simdir  "+archive) {
		t.Fatalf("the smoke did not say which directory it took the sim from:\n%s", out)
	}
}

// Editor/ 下的脚本只有 Unity 编辑器编得了；这里拿手写的 UnityEditor 替身（`unity/Tests/UnityEditorStub.cs`）
// 把它们编一遍（`UNITY_EDITOR` 是编辑器里一定有的符号）。MobilePlugins.cs 是移动端第 3 步的那一半：
// 把交叉编好的 `libsim_ffi.so` / `libsim_ffi.a` 装进 Plugins/ 并按平台、按 ABI 设好导入设置。
func TestUnityEditorScriptsCompile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; the Unity shell check runs only on Windows")
	}
	csc := findCsc(t)
	root := simhost.RepoRoot()
	dir := t.TempDir()
	run := func(out string, args ...string) {
		t.Helper()
		argv := []string{"/nologo", "/warnaserror+", "/out:" + out}
		argv = append(argv, args...)
		for i, a := range argv {
			if strings.HasSuffix(a, ".cs") {
				argv[i] = filepath.Join(root, filepath.FromSlash(a))
			}
		}
		if msg, err := exec.Command(csc, argv...).CombinedOutput(); err != nil {
			t.Fatalf("csc %s: %v\n%s", filepath.Base(out), err, msg)
		}
	}
	stubs := filepath.Join(dir, "UnityStubs.dll")
	run(stubs, "/target:library", "unity/Tests/UnityEngineStub.cs", "unity/Tests/UnityEditorStub.cs")
	// HotSeatScene.cs 用了 UnityEditorSceneManager / NewSceneSetup 这些替身里没有的，只编移动端这两个。
	run(filepath.Join(dir, "Editor.dll"), "/target:library", "/define:UNITY_EDITOR", "/r:"+stubs,
		"unity/Assets/BoomSquad/Editor/MobilePlugins.cs", "unity/Assets/BoomSquad/Editor/MobileBuild.cs")
}

// `MobileBuild.Configure()` 写进 PlayerSettings 的每一项（移动端第 5 步补的一条：手机上游戏是横屏的 —— HUD、按键、
// 热座分屏都按横屏摆，竖屏启动会全挤成一团）。替身的 PlayerSettings 把每次设置记在 `Log` 里，
// `unity/Tests/MobileBuildSmoke.cs` 调一次 Configure 再逐行打出来，这里按顺序核对：自动旋转、只许横屏（左右两边都行，
// 竖屏和倒竖屏都不行），加上原有的包名 / IL2CPP / 裁剪 / 两种 ABI。
func TestMobileBuildConfigureWritesAndroidSettings(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; the Unity shell check runs only on Windows")
	}
	csc := findCsc(t)
	root := simhost.RepoRoot()
	dir := t.TempDir()
	run := func(out string, args ...string) {
		t.Helper()
		argv := []string{"/nologo", "/warnaserror+", "/out:" + out}
		argv = append(argv, args...)
		for i, a := range argv {
			if strings.HasSuffix(a, ".cs") {
				argv[i] = filepath.Join(root, filepath.FromSlash(a))
			}
		}
		if msg, err := exec.Command(csc, argv...).CombinedOutput(); err != nil {
			t.Fatalf("csc %s: %v\n%s", filepath.Base(out), err, msg)
		}
	}
	stubs := filepath.Join(dir, "UnityStubs.dll")
	run(stubs, "/target:library", "unity/Tests/UnityEngineStub.cs", "unity/Tests/UnityEditorStub.cs")
	exe := filepath.Join(dir, "MobileBuildSmoke.exe")
	run(exe, "/target:exe", "/main:MobileBuildSmoke", "/define:UNITY_EDITOR", "/r:"+stubs,
		"unity/Assets/BoomSquad/Editor/MobilePlugins.cs", "unity/Assets/BoomSquad/Editor/MobileBuild.cs",
		"unity/Tests/MobileBuildSmoke.cs")
	out, err := exec.Command(exe).CombinedOutput()
	if err != nil {
		t.Fatalf("MobileBuildSmoke: %v\n%s", err, out)
	}
	want := []string{
		"mobilebuild  applicationIdentifier Android com.boomsquad.game",
		"mobilebuild  scriptingBackend Android IL2CPP",
		"mobilebuild  managedStrippingLevel Android Minimal",
		"mobilebuild  forceInternetPermission True", // 联机要连 gated / matchd：AndroidManifest 里必须有 INTERNET
		"mobilebuild  defaultScreenOrientation AutoRotation",
		"mobilebuild  allowedAutorotateToPortrait False",
		"mobilebuild  allowedAutorotateToPortraitUpsideDown False",
		"mobilebuild  allowedAutorotateToLandscapeLeft True",
		"mobilebuild  allowedAutorotateToLandscapeRight True",
		"mobilebuild  architectures ARM64, X86_64",
	}
	var got []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "mobilebuild  ") {
			got = append(got, strings.TrimRight(line, "\r"))
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("MobileBuild.Configure wrote the wrong PlayerSettings\n got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// 触屏（移动端第 4 步）：手机上没有键盘，屏幕上摆一组虚拟按键（归一化坐标，原点左上），`TouchButtons.Poll` 把这一帧的
// 手指变成热座那份 `Keys`（`HotSeat.Poll` 原样吃）。三条规则冒烟 `-touch` 各打一行、这里逐行核对：按下去落在哪个键里
// 就算哪个键，滑出矩形也不松（大拇指按着会漂）、抬手才松；`Pressed` 只在按下去的那一帧有；落在空处不算。
// 布局本身也查一遍：19 个键全在屏幕里、两两不重叠（重叠的手指按下去算哪个说不清），每个键都有字、字不重。
func TestCSharpTouchButtonsMapFingers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Unity side is a Windows DLL; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-touch", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -touch: %v\n%s", err, out)
	}
	for _, want := range []string{
		// 左下 ← 和右下开火同时按下；← 那根手指滑出矩形还按着；← 抬手；开火抬手、同时按下武器 4；落在空处；全部抬起。
		"client   touch  1  held=0x201 pressed=0x201",
		"client   touch  2  held=0x201 pressed=0x0",
		"client   touch  3  held=0x200 pressed=0x0",
		"client   touch  4  held=0x4000 pressed=0x4000",
		"client   touch  5  held=0x4000 pressed=0x0",
		"client   touch  6  held=0x0 pressed=0x0",
		// 中间那块瞄准 / 力度：上左抬高、下右减力度。
		"client   touch  7  held=0x4 pressed=0x4",
		"client   touch  8  held=0x40 pressed=0x40",
		// 商城 / 个人页两个键（HotKey.Shop 0x100000 / HotKey.Profile 0x200000）；面板开着时其余的键交给 sim 之前滤掉（WhilePanel）。
		"client   touch  9  held=0x100000 pressed=0x100000",
		"client   touch 10  held=0x200000 pressed=0x200000",
		"client   touch 11  held=0x0 pressed=0x0",
		"client   touch 12  held=0x100000 pressed=0x100000",
		"client   touch 13  held=0x100000 pressed=0x100000",
		// 放录像那张表：play/pause（Space 0x200）、+1（X 0x20）、-1（Z 0x40）、back（Profile 0x200000）；打局表里的开火位置在这里是空处。
		"client   touch  replay 1  held=0x200 pressed=0x200",
		"client   touch  replay 2  held=0x20 pressed=0x20",
		"client   touch  replay 3  held=0x40 pressed=0x40",
		"client   touch  replay 4  held=0x200000 pressed=0x200000",
		"client   touch  replay 5  held=0x0 pressed=0x0",
		"client   touch  layout 21 buttons, all inside the screen, no two overlapping",
		"client   touch  layout replay 4 buttons, all inside the screen, no two overlapping",
		"client   touch  labels replay 4 buttons, every one named, no two alike",
		"client   touch  labels 21 buttons, every one named, no two alike",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the touch smoke did not print %q:\n%s", want, out)
		}
	}
}

// 手机上的 HUD：桌面那套 OnGUI 按 1920×1080 写死，`HudScale.Uniform` 给一个等比缩放（取宽、高两个比里小的那个，
// 不拉伸）；有触屏时状态框下面那一列留给 HUD 的行（右边是瞄准 / 力度那块按键）。两个数手算：2400×1080（手机横屏 20:9）
// 高度顶满 → 1；1280×720 两个比都是 2/3。
func TestCSharpHudScaleIsUniform(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-touch", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -touch: %v\n%s", err, out)
	}
	for _, want := range []string{
		"client   touch  hudscale 2400x1080 -> 1.000",
		"client   touch  hudscale 1280x720 -> 0.667",
		"client   touch  hudscale 3840x2160 -> 2.000",
		// 画出来的方块：`TouchRect` 给的坐标乘上 scale 之后正好是归一化坐标 × 屏幕宽高（FIRE 在 0.88, 0.44，0.12 × 0.26）。
		// 1280×720：1126.4, 316.8，153.6 × 187.2；2400×1080（scale 1）：2112.0, 475.2，288.0 × 280.8。
		"client   touch  draw 1280x720 FIRE -> 1126.4,316.8 153.6x187.2",
		"client   touch  draw 2400x1080 FIRE -> 2112.0,475.2 288.0x280.8",
		"client   touch  draw 1280x720 every button lands where the finger does",
		"client   touch  draw 2400x1080 every button lands where the finger does",
		// 安全区：1280×720 上左边 100 像素是刘海 → X 0.078 W 0.922；刘海里的手指是负坐标（哪个键都不在）；安全区正中间 = 屏幕的 0.539；
		// FIRE 画在 1138.4，宽 0.12 × 0.922 × 1280 = 141.6。
		"client   safe  notch -> 0.078,0.000 0.922x1.000  finger 0.05,0.50 -> -0.031,0.500",
		"client   safe  middle -> 0.539,0.500",
		"client   safe  FIRE -> 1138.4,518.4 141.6x187.2",
		// 面板（商城 / 个人页）：有触屏时行高、按钮都按手指的尺寸来（桌面一行 24、按钮 90×20）；高 = 60 + 6 行 × 行高 + 50。
		"client   panel  mouse row 24 button 90x20 box 254",
		"client   panel  touch row 48 button 130x44 box 398",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the touch smoke did not print %q:\n%s", want, out)
		}
	}
}

// 手机上的包连不上场景里的 127.0.0.1（那是手机自己）：`ServerEndpoints` 把"一台机器的名字"变成三个服务的地址，
// 决定开局连哪台 —— 上次填过的优先，没填过用场景里的，触屏机器上场景里是本机就先问（`BoomSquadRunner` 画一个框让人填）。
func TestCSharpServerEndpoints(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; this smoke runs only on Windows")
	}
	exe := buildCSharp(t, &chain{dir: t.TempDir()})
	out, err := exec.Command(exe, "-touch", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("NetBridgeSmoke -touch: %v\n%s", err, out)
	}
	for _, want := range []string{
		"client   server  host http://127.0.0.1:7900 -> 127.0.0.1",
		"client   server  host http://192.168.1.5:7900/ -> 192.168.1.5",
		"client   server  host http://localhost:7900 -> localhost",
		"client   server  host  -> none",
		"client   server  normalize \" 192.168.1.5 \" -> 192.168.1.5",
		"client   server  normalize \"http://192.168.1.5:7900/\" -> 192.168.1.5",
		"client   server  normalize \"192.168.1.5:7900\" -> 192.168.1.5",
		"client   server  normalize \"pc.local\" -> pc.local",
		"client   server  normalize \"a b\" -> none",
		"client   server  normalize \"\" -> none",
		"client   server  normalize \"http://\" -> none",
		"client   server  loopback 127.0.0.1 -> True",
		"client   server  loopback localhost -> True",
		"client   server  loopback ::1 -> True",
		"client   server  loopback 10.0.0.2 -> False",
		"client   server  endpoints 192.168.1.5 -> http://192.168.1.5:7900 http://192.168.1.5:7950 http://192.168.1.5:7960",
		"client   server  pick saved=192.168.1.9 scene=http://127.0.0.1:7900 touch=True -> 192.168.1.9",
		"client   server  pick saved= scene=http://127.0.0.1:7900 touch=True -> ask",
		"client   server  pick saved= scene=http://127.0.0.1:7900 touch=False -> 127.0.0.1",
		"client   server  pick saved= scene=http://10.1.2.3:7900 touch=True -> 10.1.2.3",
		"client   server  pick saved= scene= touch=True -> ask",
		// 按钮在状态框（10,10 1100x90）右边；框在状态框下面，高 = 60 + 2 行 × 行高 + 50。
		"client   server  box mouse -> button 1115,10 90x20  box 10,110 740x158",
		"client   server  box touch -> button 1115,10 130x44  box 10,110 740x206",
		// 返回键关最上面那一块：server 框 > 个人页 > 商城；都没开就什么都不关。
		"client   back    server=1 profile=1 shop=1 -> server",
		"client   back    server=0 profile=1 shop=1 -> profile",
		"client   back    server=0 profile=0 shop=1 -> shop",
		"client   back    server=0 profile=0 shop=0 -> nothing",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the touch smoke did not print %q:\n%s", want, out)
		}
	}
}

// 替身终究是手抄的签名。这里拿**真的** UnityEngine / UnityEditor —— Unity 编辑器安装包里的托管 DLL（装编辑器不要许可证，
// 只有运行它才要）—— 当引用，把运行时的那几个文件和 Editor/ 下的几个一起编一遍，编译符号按编辑器里的样子
// （`UNITY_EDITOR` + Windows）。这是没有 Unity 编辑器时最接近"在编辑器里过一遍编译"的检查。
// 编辑器目录按 `UNITY_EDITOR_MANAGED`（`<编辑器>/Editor/Data/Managed`）找，没有就跳过：
// 安装包（`UnitySetup64-2022.3.62f1.exe /S /D=D:\Unity\2022.3.62f1`）要管理员权限，7-Zip 也抽不出里面的文件
// （载荷是一整块 NSIS 数据流），所以这台机器上得由人来装一次（见 HANDOFF §6）。
func TestUnityCompilesAgainstTheRealEditor(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("csc is Windows-only; the Unity shell check runs only on Windows")
	}
	managed := os.Getenv("UNITY_EDITOR_MANAGED")
	if managed == "" {
		for _, c := range []string{
			`D:\Unity\2022.3.62f1\Editor\Data\Managed`,
			`C:\Program Files\Unity\Hub\Editor\2022.3.62f1\Editor\Data\Managed`,
		} {
			if _, err := os.Stat(filepath.Join(c, "UnityEngine")); err == nil {
				managed = c
				break
			}
		}
	}
	if managed == "" {
		t.Skip("no Unity editor install on this machine; set UNITY_EDITOR_MANAGED to <editor>/Editor/Data/Managed")
	}
	csc := findCsc(t)
	root := simhost.RepoRoot()
	args := []string{"/nologo", "/nostdlib+", "/target:library", "/platform:x64", "/nowarn:0649", "/warnaserror-",
		"/define:UNITY_EDITOR;UNITY_EDITOR_WIN;UNITY_STANDALONE_WIN;UNITY_2022_3_OR_NEWER",
		"/out:" + filepath.Join(t.TempDir(), "Everything.dll")}
	refs := 0
	for _, pattern := range []string{"UnityEngine/*.dll", "UnityEditor/*.dll"} {
		files, _ := filepath.Glob(filepath.Join(managed, filepath.FromSlash(pattern)))
		for _, f := range files {
			args = append(args, "/r:"+f)
			refs++
		}
	}
	netstandard := filepath.Join(filepath.Dir(managed), "NetStandard", "ref", "2.1.0", "netstandard.dll")
	if _, err := os.Stat(netstandard); err != nil {
		t.Skip("no netstandard reference assembly next to the editor's Managed folder")
	}
	args = append(args, "/r:"+netstandard)
	if refs == 0 {
		t.Fatalf("no UnityEngine / UnityEditor DLLs under %s", managed)
	}
	sources := append(append([]string{}, csharpSources...), shellSources...)
	editor, _ := filepath.Glob(filepath.Join(root, "unity", "Assets", "BoomSquad", "Editor", "*.cs"))
	for _, e := range editor {
		sources = append(sources, filepath.ToSlash(strings.TrimPrefix(e, root+string(filepath.Separator))))
	}
	for _, s := range sources {
		args = append(args, filepath.Join(root, filepath.FromSlash(s)))
	}
	if msg, err := exec.Command(csc, args...).CombinedOutput(); err != nil {
		t.Fatalf("csc against the real UnityEngine (%d DLLs): %v\n%s", refs, err, msg)
	}
}
