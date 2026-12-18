package econ

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// battleName 是只属于这一次运行的对局名：同一个库再跑一遍（本机 `scripts/pg-local.sh`）时
// 上一次的行还在，固定的名字会让 `StartBattle` 说"已经记过了"。
func battleName(t *testing.T, label string) string {
	t.Helper()
	return fmt.Sprintf("%s-%s-%d", t.Name(), label, time.Now().UnixNano())
}

// TestRunningBattles 是 §17.9 第 6 步的第一半：开了、过了 `olderThan` 还停在 'running' 的对局。
// 刚开的还在打，不算；结掉了的不算；按开局时间从早到晚。CI 里几个包共用一个库，别的测试
// 可能也留着 'running' 的行，所以判的是"在不在列表里"，不是列表的长度。
func TestRunningBattles(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	old, fresh, done := battleName(t, "old"), battleName(t, "fresh"), battleName(t, "done")
	for id, players := range map[string][]uint64{old: {a, 0}, fresh: {b, 0}, done: {a, b}} {
		if err := e.StartBattle(ctx, id, players); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(ctx,
		`UPDATE battle_record SET started_at = now() - interval '2 hours' WHERE battle_id = $1`, old); err != nil {
		t.Fatal(err)
	}
	// CI 里几个包共用一个库：别的包的 `apid -reconcile -reconcile-abort` 会把"开了两小时还在
	// running"的局标成 aborted —— 走的时候把这一行的时间拨回来，别让它被别人动。
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `UPDATE battle_record SET started_at = now() WHERE battle_id = $1`, old)
	})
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

// 对账发现一局卡在 'running'、又没有录像（房间连同机器一起没了）：没有结果可算，标成
// 'aborted'（§17.9 第 6 步）—— 不发金币、不动等级分、不记战绩；之后房间再把结果报上来也
// 不结算（那一行已经不在 'running' 了）。结算过的局不能被标 aborted。
func TestAbortedBattlePaysNothing(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b, c, d := newPlayer(0), newPlayer(0), newPlayer(0), newPlayer(0)
	aborted, done := battleName(t, "aborted"), battleName(t, "done")
	for id, players := range map[string][]uint64{aborted: {a, b}, done: {c, d}} {
		if err := e.StartBattle(ctx, id, players); err != nil {
			t.Fatal(err)
		}
	}
	if settled, err := e.Settle(ctx, Outcome{BattleID: done, WinnerSeat: 0}); err != nil || !settled {
		t.Fatalf("settling %s: settled=%v err=%v", done, settled, err)
	}

	if got, err := e.AbortBattle(ctx, aborted); err != nil || !got {
		t.Fatalf("aborting %s: aborted=%v err=%v, want true / nil", aborted, got, err)
	}
	var status string
	var ended *time.Time
	if err := e.pool.QueryRow(ctx,
		`SELECT status, ended_at FROM battle_record WHERE battle_id = $1`, aborted).Scan(&status, &ended); err != nil {
		t.Fatal(err)
	}
	if status != "aborted" || ended == nil {
		t.Fatalf("battle_record for %s = %s, ended_at %v; want aborted with ended_at set", aborted, status, ended)
	}
	for _, p := range []uint64{a, b} {
		if w, err := e.Wallet(ctx, p); err != nil || w.Coins != 0 {
			t.Fatalf("player %d has %+v after an aborted battle (%v), want 0 coins", p, w, err)
		}
		if pr, err := e.Profile(ctx, p); err != nil || pr.Games != 0 || pr.MMR != MMRStart {
			t.Fatalf("player %d has profile %+v after an aborted battle (%v), want 0 games and the starting MMR", p, pr, err)
		}
	}
	if settled, err := e.Settle(ctx, Outcome{BattleID: aborted, WinnerSeat: 0}); err != nil || settled {
		t.Fatalf("settling an aborted battle: settled=%v err=%v, want false / nil", settled, err)
	}
	if got, err := e.AbortBattle(ctx, aborted); err != nil || got {
		t.Fatalf("aborting %s a second time: aborted=%v err=%v, want false / nil", aborted, got, err)
	}
	if got, err := e.AbortBattle(ctx, done); err != nil || got {
		t.Fatalf("aborting the settled battle %s: aborted=%v err=%v, want false / nil", done, got, err)
	}
	if got, err := e.AbortBattle(ctx, t.Name()+"-never-started"); err != nil || got {
		t.Fatalf("aborting a battle that never started: aborted=%v err=%v, want false / nil", got, err)
	}
	if running, err := e.RunningBattles(ctx, 0); err != nil {
		t.Fatal(err)
	} else {
		for _, b := range running {
			if b.BattleID == aborted {
				t.Fatalf("%s was aborted but is still listed as running", aborted)
			}
		}
	}
}
