package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 开局之前撮合器拿着每个人的会话问 apid 戴着什么（`GET /v1/cosmetic/worn`），随 `/v1/battle/start`
// 一起记下（`worn=`：一个席位一条，id 用 : 连，bot 的席位是空的）；排队的回答里带对局号（`battle`），
// roomcli 拿它向 apid 换名册（`GET /v1/battle/roster`）并打印每个席位坐的是谁、戴着什么。
// 替身 apid 把 start 收到的 worn 原样当名册发回来：这里量的是这几段路都通，不是 apid 怎么存
// （那是 `hosts/apid` 的测试）。
func TestMatchCarriesWhatEachSeatWore(t *testing.T) {
	c := newChain(t, "")
	c.wornFor = func(string) (int, string) { return 0, "hat_party\ngrave_cross\n" }
	p, err := c.playAs(c.name)
	if err != nil {
		t.Fatalf("%v\n%s", err, c.log("matchd"))
	}
	starts, _ := c.calls()
	if len(starts) != 1 {
		t.Fatalf("apid recorded %d battle starts, want 1: %v", len(starts), starts)
	}
	got := starts[0]
	if want := "hat_party:grave_cross,"; got["worn"] != want {
		t.Fatalf("battle %s was started with worn %q, want %q (the human's ids, then the bot's seat empty)\n%s",
			got["battle"], got["worn"], want, c.log("matchd"))
	}
	if p.battle == "" || p.battle != got["battle"] {
		t.Fatalf("roomcli was queued into battle %q, but apid recorded %q", p.battle, got["battle"])
	}
	if want := fmt.Sprintf("0=%d:hat_party,grave_cross 1=0:-", p.player); p.roster != want {
		t.Fatalf("roomcli saw the roster %q, want %q", p.roster, want)
	}
}

// apid 答不上"戴着什么"不挡开局：那一局照常打，记成他什么都没戴。
func TestAMissingWornAnswerDoesNotBlockTheMatch(t *testing.T) {
	c := newChain(t, "")
	c.wornFor = func(string) (int, string) { return 500, "the shop is closed" }
	p, err := c.playAs(c.name)
	if err != nil {
		t.Fatalf("%v\n%s", err, c.log("matchd"))
	}
	starts, _ := c.calls()
	if len(starts) != 1 {
		t.Fatalf("apid recorded %d battle starts, want 1: %v", len(starts), starts)
	}
	if got := starts[0]["worn"]; got != "," {
		t.Fatalf("battle %s was started with worn %q, want \",\" (nothing worn on either seat)", starts[0]["battle"], got)
	}
	if want := fmt.Sprintf("0=%d:- 1=0:-", p.player); p.roster != want {
		t.Fatalf("roomcli saw the roster %q, want %q", p.roster, want)
	}
}

// 开局记下的"戴着什么"跟着录像走：roomd 收场时录的 `.wrpl` 是版本 3，末尾那一块说的就是开局那刻
// 每个席位戴的（撮合器用 `-worn` 递给 roomd：席位用 , 隔开、一席的 id 用 : 连）。戴着什么不影响
// 物理 —— 放出来还是那一局。
func TestTheRecordingCarriesWhatEachSeatWore(t *testing.T) {
	c := newChain(t, "")
	c.wornFor = func(string) (int, string) { return 0, "hat_party\ngrave_cross\n" }
	c.play(t)
	settles := c.awaitSettle(t, 1)
	battle := settles[0]["battle"]
	c.awaitLog(t, "matchd", `record\s+\S+`+regexp.QuoteMeta(battle+`.wrpl`)+`\s+\d+ bytes`)
	checkRecordedWorn(t, c, battle, "hat_party", "grave_cross")
}

// 同一件事换成正式的形状（`matchd -battle`）：录像由 battled 写，开局契约（HTTP 正文 / gRPC 的
// `StartBattleRequest`）里带着每个席位戴的，两种传输录出来都是版本 3。
func TestBattledRecordsWhatEachSeatWoreOverHTTP(t *testing.T) { battledRecordsWorn(t, "http") }
func TestBattledRecordsWhatEachSeatWoreOverGRPC(t *testing.T) { battledRecordsWorn(t, "grpc") }

func battledRecordsWorn(t *testing.T, via string) {
	c, bin := buildHosts(t)
	key, token := gateKeys(t, bin, c.dir)
	raw, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	c.service, c.name = strings.TrimSpace(string(raw)), "alice"
	c.gated = "http://" + freePort(t)
	c.start(t, "gated", bin["gated"], "-db", "memory", "-allow-dev-signin", "-service-token", token, "-key", key,
		"-listen", host(c.gated))
	waitHTTP(t, c.gated+"/v1/whoami", http.StatusUnauthorized)
	c.fakeApid(t)
	c.wornFor = func(string) (int, string) { return 0, "hat_party\ngrave_cross\n" }
	// matchd 带 `-api` 时会让 battled 录下每一局：给它一个目录（对账要在这里找 `<battle>.wrpl`）。
	c.records = filepath.Join(c.dir, "records")
	bp := startBattled(t, c, bin, "battled", key, token, "-record-dir", c.records)
	battle := "http://" + bp.control
	if via == "grpc" {
		battle = "grpc://" + bp.grpc
	}
	c.match = "http://" + freePort(t)
	c.start(t, "matchd", bin["matchd"], "-listen", host(c.match), "-battle", battle, "-api", c.api,
		"-service-token", token, "-gate", c.gated, "-ticket-key", key+".pub",
		"-fill-after", "1s", "-abandon-after", "0", "-ticks", "20000")
	waitHTTP(t, c.match+"/v1/queue", http.StatusMethodNotAllowed)
	if _, err := c.playAs(c.name); err != nil {
		t.Fatalf("%v\n--- matchd:\n%s\n--- battled:\n%s", err, c.log("matchd"), c.log("battled"))
	}
	starts, _ := c.calls()
	if len(starts) != 1 {
		t.Fatalf("apid recorded %d battle starts, want 1: %v", len(starts), starts)
	}
	battleID := starts[0]["battle"]
	c.awaitLog(t, "battled", `record\s+\S+`+regexp.QuoteMeta(battleID+`.wrpl`)+`\s+\d+ bytes`)
	checkRecordedWorn(t, c, battleID, "hat_party", "grave_cross")
}

// checkRecordedWorn 读 `records/<battle>.wrpl` 并切开来：必须是版本 3，末尾那一块说席 0 戴着 `ids`、
// 席 1（bot）没戴。
func checkRecordedWorn(t *testing.T, c *chain, battle string, ids ...string) {
	t.Helper()
	file, err := os.ReadFile(filepath.Join(c.records, battle+".wrpl"))
	if err != nil {
		t.Fatalf("%s was not recorded: %v\n%s", battle, err, c.log("matchd")+c.log("battled"))
	}
	mod, err := simhost.Load(context.Background(), c.wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(context.Background())
	in, err := mod.Instance(context.Background(), "worn-reader")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	_, _, _, worn, err := worms.SplitReplay(in, file)
	if err != nil {
		t.Fatalf("reading %s: %v", battle, err)
	}
	if len(worn) != 2 || strings.Join(worn[0], ",") != strings.Join(ids, ",") || len(worn[1]) != 0 {
		t.Fatalf("the recording says the seats wore %q, want seat 0 in %q and the bot bare (version %d)",
			worn, ids, binary.LittleEndian.Uint16(file[simhost.ReplayFormatOffset:]))
	}
	if out, err := worms.ReplayOutcome(in, file); err != nil {
		t.Fatalf("replaying %s: %v", battle, err)
	} else if out.Winner != 0 && out.Winner != 1 {
		t.Fatalf("the recording replays to winner %d", out.Winner)
	}
}
