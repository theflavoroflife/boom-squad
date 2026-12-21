package main

import (
	"fmt"
	"testing"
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
