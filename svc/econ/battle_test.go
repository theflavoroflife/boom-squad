package econ

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestRunningBattles 是 §17.9 第 6 步的第一半：开了、过了 `olderThan` 还停在 'running' 的对局。
// 刚开的还在打，不算；结掉了的不算；按开局时间从早到晚。CI 里几个包共用一个库，别的测试
// 可能也留着 'running' 的行，所以判的是"在不在列表里"，不是列表的长度。
func TestRunningBattles(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	old, fresh, done := t.Name()+"-old", t.Name()+"-fresh", t.Name()+"-done"
	for id, players := range map[string][]uint64{old: {a, 0}, fresh: {b, 0}, done: {a, b}} {
		if err := e.StartBattle(ctx, id, players); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(ctx,
		`UPDATE battle_record SET started_at = now() - interval '2 hours' WHERE battle_id = $1`, old); err != nil {
		t.Fatal(err)
	}
	if settled, err := e.Settle(ctx, Outcome{BattleID: done, WinnerSeat: 0}); err != nil || !settled {
		t.Fatalf("settling %s: settled=%v err=%v", done, settled, err)
	}

	ids := func(battles []RunningBattle) map[string]RunningBattle {
		m := map[string]RunningBattle{}
		for _, b := range battles {
			m[b.BattleID] = b
		}
		return m
	}

	got, err := e.RunningBattles(ctx, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	m := ids(got)
	oldRow, ok := m[old]
	if !ok {
		t.Fatalf("%s started two hours ago and is still running, but RunningBattles(1h) listed %+v", old, got)
	}
	if len(oldRow.Players) != 2 || oldRow.Players[0] != a || oldRow.Players[1] != 0 {
		t.Fatalf("%s lists players %v, want [%d 0]", old, oldRow.Players, a)
	}
	if oldRow.StartedAt.After(time.Now().Add(-time.Hour)) {
		t.Fatalf("%s is listed as started at %s, want over an hour ago", old, oldRow.StartedAt)
	}
	if _, ok := m[fresh]; ok {
		t.Errorf("%s just started, RunningBattles(1h) must not list it", fresh)
	}
	if _, ok := m[done]; ok {
		t.Errorf("%s is settled, RunningBattles(1h) must not list it", done)
	}

	got, err = e.RunningBattles(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	m = ids(got)
	if _, ok := m[fresh]; !ok {
		t.Fatalf("%s just started, RunningBattles(0) must list it: %+v", fresh, got)
	}
	if _, ok := m[done]; ok {
		t.Errorf("%s is settled, RunningBattles(0) must not list it", done)
	}
	at := map[string]int{}
	for i, b := range got {
		at[b.BattleID] = i
	}
	if _, ok := at[old]; !ok {
		t.Fatalf("%s is missing from RunningBattles(0): %+v", old, got)
	}
	if at[fresh] < at[old] {
		t.Fatalf("%s was started after %s but is listed before it: %+v", fresh, old, got)
	}
}

// 一局卡在 'running' 的对局，由对账用录像里算出来的事实结算：和房间报上来走的是同一个
// 事务 —— 金币只发一次，再报一次是"已经结算过了"。
func TestReconciledBattleSettlesOnce(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a := newPlayer(0)
	battle := fmt.Sprintf("%s-%d", t.Name(), a)
	if err := e.StartBattle(ctx, battle, []uint64{a, 0}); err != nil {
		t.Fatal(err)
	}
	o := Outcome{BattleID: battle, WinnerSeat: 0, EndTick: 4321, FinalHash: "0xabc"}
	for i, want := range []bool{true, false} {
		got, err := e.Settle(ctx, o)
		if err != nil || got != want {
			t.Fatalf("settle #%d: settled=%v err=%v, want %v", i+1, got, err, want)
		}
	}
	if w, _ := e.Wallet(ctx, a); w.Coins != RewardWin {
		t.Fatalf("the winner has %d coins, want %d", w.Coins, RewardWin)
	}
	if running, err := e.RunningBattles(ctx, 0); err != nil {
		t.Fatal(err)
	} else {
		for _, b := range running {
			if b.BattleID == battle {
				t.Fatalf("%s was settled but is still listed as running", battle)
			}
		}
	}
}
