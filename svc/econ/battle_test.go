package econ

import (
	"context"
	"errors"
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

// TestPingAsksTheDatabase 是 apid `GET /v1/health` 的后一半：Ping 在真库上回 nil；`ctx` 已经到点就回它的错，
// 不自己去连一次。
func TestPingAsksTheDatabase(t *testing.T) {
	e, _ := setup(t)
	if err := e.Ping(context.Background()); err != nil {
		t.Fatalf("Ping on a live database: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.Ping(ctx); err == nil {
		t.Fatal("Ping with a context that is already over answered nil")
	}
}

// TestBattlePlayersNamesTheSeats 是 apid `GET /v1/replay` 的准入判断：这一局里坐了谁（席位顺序、bot 是 0），
// 没开过的局回 ErrNoSuchBattle —— 和"库连不上"分开，接口才知道该回 404 还是 502。
func TestBattlePlayersNamesTheSeats(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	id := battleName(t, "seats")
	if err := e.StartBattle(ctx, id, []uint64{a, 0, b}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := e.BattlePlayers(ctx, id)
	if err != nil || len(got) != 3 || got[0] != a || got[1] != 0 || got[2] != b {
		t.Fatalf("BattlePlayers(%q) = %v, %v; want [%d 0 %d]", id, got, err, a, b)
	}
	if _, err := e.BattlePlayers(ctx, battleName(t, "never-started")); !errors.Is(err, ErrNoSuchBattle) {
		t.Fatalf("a battle that was never started: %v, want ErrNoSuchBattle", err)
	}
	over, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.BattlePlayers(over, id); err == nil || errors.Is(err, ErrNoSuchBattle) {
		t.Fatalf("a context that is already over: %v, want some other error (not ErrNoSuchBattle)", err)
	}
}

// TestBattleRosterKeepsWhatEachSeatWore 是 `GET /v1/battle/roster` 的后一半：开局那刻每个席位戴着什么
// （`StartBattle` 收的 `worn[i]`，和 `players` 对齐；bot 的席位是空的），和坐的是谁一起读回来。
// 不给 `worn` 的（老的撮合器）每个席位都是空的；给了就得一个席位一条。没开过的局回 ErrNoSuchBattle。
func TestBattleRosterKeepsWhatEachSeatWore(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	id := battleName(t, "roster")
	if err := e.StartBattle(ctx, id, []uint64{a, 0, b}, []string{"hat_party:grave_cross", "", "skin_gold"}); err != nil {
		t.Fatal(err)
	}
	players, worn, err := e.BattleRoster(ctx, id)
	if err != nil || len(players) != 3 || players[0] != a || players[1] != 0 || players[2] != b {
		t.Fatalf("BattleRoster(%q) players = %v, %v; want [%d 0 %d]", id, players, err, a, b)
	}
	if len(worn) != 3 || worn[0] != "hat_party:grave_cross" || worn[1] != "" || worn[2] != "skin_gold" {
		t.Fatalf("BattleRoster(%q) worn = %q; want [hat_party:grave_cross \"\" skin_gold]", id, worn)
	}
	plain := battleName(t, "plain")
	if err := e.StartBattle(ctx, plain, []uint64{a, 0}, nil); err != nil {
		t.Fatal(err)
	}
	if _, worn, err := e.BattleRoster(ctx, plain); err != nil || len(worn) != 2 || worn[0] != "" || worn[1] != "" {
		t.Fatalf("a battle started without worn: %q, %v; want one empty entry per seat", worn, err)
	}
	if err := e.StartBattle(ctx, battleName(t, "skew"), []uint64{a}, []string{"hat_party", "skin_gold"}); !errors.Is(err, ErrWornPerSeat) {
		t.Fatalf("StartBattle with two worn entries for one seat: %v, want ErrWornPerSeat", err)
	}
	if _, _, err := e.BattleRoster(ctx, battleName(t, "never-started")); !errors.Is(err, ErrNoSuchBattle) {
		t.Fatalf("a battle that was never started: %v, want ErrNoSuchBattle", err)
	}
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
		if err := e.StartBattle(ctx, id, players, nil); err != nil {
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
	if err := e.StartBattle(ctx, battle, []uint64{a, 0}, nil); err != nil {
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
		if err := e.StartBattle(ctx, id, players, nil); err != nil {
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

// 战绩：一个玩家最近打过的局，新到旧，带状态、每个席位上的人、他自己坐的席位；中止的那局也在里面
// （玩家知道"那局没算"的唯一途径），还没打完的也在（没结束时间）。`limit` 管几条。
func TestMatchesListsAPlayersBattles(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	first, second, aborted, other := battleName(t, "first"), battleName(t, "second"), battleName(t, "aborted"), battleName(t, "other")
	for id, players := range map[string][]uint64{first: {a, b}, second: {a, 0}, aborted: {b, a}, other: {b, 0}} {
		if err := e.StartBattle(ctx, id, players, nil); err != nil {
			t.Fatal(err)
		}
	}
	// 开局时间拨开：first 两分钟前、aborted 一分钟前、second 刚开（CI 里同一个库被别的包的测试共用，
	// 所以不比较整张列表，只看这几个 id 的相对顺序）。
	for id, ago := range map[string]string{first: "2 minutes", aborted: "1 minute"} {
		if _, err := e.pool.Exec(ctx,
			`UPDATE battle_record SET started_at = now() - $2::interval WHERE battle_id = $1`, id, ago); err != nil {
			t.Fatal(err)
		}
	}
	if settled, err := e.Settle(ctx, Outcome{BattleID: first, WinnerSeat: 1, EndTick: 900, FinalHash: "0x1"}); err != nil || !settled {
		t.Fatalf("settling %s: settled=%v err=%v", first, settled, err)
	}
	if settled, err := e.Settle(ctx, Outcome{BattleID: second, WinnerSeat: 0, EndTick: 1000, FinalHash: "0x2"}); err != nil || !settled {
		t.Fatalf("settling %s: settled=%v err=%v", second, settled, err)
	}
	if done, err := e.AbortBattle(ctx, aborted); err != nil || !done {
		t.Fatalf("aborting %s: aborted=%v err=%v", aborted, done, err)
	}

	got, err := e.Matches(ctx, a, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range got {
		ids = append(ids, m.BattleID)
	}
	// a 打过的：second、aborted、first；other 是 b 和 bot 的，不在。
	var want []string
	for _, m := range got {
		switch m.BattleID {
		case second, aborted, first:
			want = append(want, m.BattleID)
		}
		if m.BattleID == other {
			t.Fatalf("%s does not have player %d in it, but it is listed: %+v", other, a, got)
		}
	}
	if fmt.Sprint(want) != fmt.Sprint([]string{second, aborted, first}) {
		t.Fatalf("player %d's battles came out as %v (of %v), want newest first [second aborted first]", a, want, ids)
	}
	byID := map[string]MatchRecord{}
	for _, m := range got {
		byID[m.BattleID] = m
	}
	if m := byID[second]; m.Status != "settled" || m.Seat != 0 || len(m.Players) != 2 || m.Players[0] != a || m.Players[1] != 0 ||
		m.WinnerSeat != 0 || m.EndTick != 1000 || m.EndedAt.IsZero() || m.StartedAt.After(time.Now()) {
		t.Fatalf("%s came out as %+v", second, m)
	}
	if m := byID[aborted]; m.Status != "aborted" || m.Seat != 1 || len(m.Players) != 2 || m.Players[0] != b || m.Players[1] != a ||
		m.WinnerSeat != -1 || m.EndTick != 0 || m.EndedAt.IsZero() {
		t.Fatalf("%s came out as %+v", aborted, m)
	}
	if m := byID[first]; m.Status != "settled" || m.Seat != 0 || m.WinnerSeat != 1 || m.EndTick != 900 { // a 是 0 号席位，b 赢了
		t.Fatalf("%s came out as %+v", first, m)
	}

	// limit 管几条：只要最新的那一条。
	got, err = e.Matches(ctx, a, 1)
	if err != nil || len(got) != 1 || got[0].BattleID != second {
		t.Fatalf("Matches(limit 1) gave %+v (%v), want just %s", got, err, second)
	}
	// b 的：other 还在打（没有结束时间、没有赢家）、aborted 他是 0 号席位。
	got, err = e.Matches(ctx, b, 100)
	if err != nil {
		t.Fatal(err)
	}
	byID = map[string]MatchRecord{}
	for _, m := range got {
		byID[m.BattleID] = m
	}
	if m, ok := byID[other]; !ok || m.Status != "running" || m.Seat != 0 || !m.EndedAt.IsZero() || m.WinnerSeat != -1 || m.EndTick != 0 {
		t.Fatalf("%s came out as %+v (ok=%v)", other, m, ok)
	}
	if m, ok := byID[aborted]; !ok || m.Seat != 0 {
		t.Fatalf("%s came out as %+v (ok=%v), want player %d on seat 0", aborted, m, ok, b)
	}
	// 没打过的人什么都没有。
	c := newPlayer(0)
	if got, err = e.Matches(ctx, c, 10); err != nil || len(got) != 0 {
		t.Fatalf("a player with no battles got %+v (%v)", got, err)
	}
}
