package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// `-reconcile` 的后半（OVERVIEW §17.9 第 6 步）：开了很久还停在 'running' 的对局，有录像的
// 从录像里算出三个事实重新结算，没有录像（或者录像放不出来）的报出来、交给人。经济库是
// 假的；录像是真的 —— 一份 0 帧的 `.wrpl`，真 sim 录的、真 sim 放的 —— 所以"从录像里算
// 事实"这一步在本机也真的走到了。打完一局的录像是另一回事，由 `hosts/matchd` 的两条测试盖着。

type fakeReconciler struct {
	running []econ.RunningBattle
	settles []econ.Outcome
	aborts  []string
}

func (f *fakeReconciler) Reconcile(context.Context) ([]econ.Mismatch, error) { return nil, nil }

func (f *fakeReconciler) RunningBattles(context.Context, time.Duration) ([]econ.RunningBattle, error) {
	return f.running, nil
}

func (f *fakeReconciler) Settle(_ context.Context, o econ.Outcome) (bool, error) {
	f.settles = append(f.settles, o)
	return true, nil
}

func (f *fakeReconciler) AbortBattle(_ context.Context, battle string) (bool, error) {
	f.aborts = append(f.aborts, battle)
	return true, nil
}

func TestReconcileBattles(t *testing.T) {
	dir := t.TempDir()
	hash := writeRecording(t, dir, "b-replayed")
	if err := os.WriteFile(filepath.Join(dir, "b-corrupt.wrpl"), []byte("not a recording"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &fakeReconciler{running: []econ.RunningBattle{
		{BattleID: "b-replayed", Players: []uint64{7, 0}, StartedAt: time.Now().Add(-2 * time.Hour)},
		{BattleID: "b-corrupt", Players: []uint64{7, 0}, StartedAt: time.Now().Add(-90 * time.Minute)},
		{BattleID: "b-noreplay", Players: []uint64{0, 7}, StartedAt: time.Now().Add(-time.Hour)},
	}}

	var out bytes.Buffer
	unresolved, err := reconcileBattles(context.Background(), r, dir, time.Hour, false, testReplayOpener(t), &out)
	if err != nil {
		t.Fatal(err)
	}
	if unresolved != 2 {
		t.Fatalf("%d battles left unresolved, want 2 (the corrupt and the missing recording):\n%s", unresolved, out.String())
	}
	want := econ.Outcome{BattleID: "b-replayed", WinnerSeat: -1, EndTick: 0, FinalHash: fmt.Sprintf("0x%016x", hash)}
	if len(r.settles) != 1 || r.settles[0] != want {
		t.Fatalf("the economy was asked to settle %+v, want exactly %+v", r.settles, want)
	}
	for _, line := range []string{
		"reconcile RUNNING battle=b-replayed players=[7 0] started=2h0m0s ago",
		"  SETTLED winner=-1 tick=0 hash=" + fmt.Sprintf("%#016x", hash),
		"reconcile RUNNING battle=b-corrupt players=[7 0] started=1h30m0s ago",
		"  REPLAY FAILED:",
		"reconcile RUNNING battle=b-noreplay players=[0 7] started=1h0m0s ago",
		"  NO REPLAY",
		"reconcile 3 running battles: 1 settled, 0 aborted, 2 unresolved",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the report lacks %q:\n%s", line, out.String())
		}
	}
}

// 没有 `-record-dir` 就不找录像，也不去编译 wasm；没有卡住的对局同样不编译。
func TestReconcileBattlesWithoutReplays(t *testing.T) {
	never := func() (*simhost.Instance, error) {
		t.Fatal("the sim was loaded although nothing needed a replay")
		return nil, nil
	}
	r := &fakeReconciler{running: []econ.RunningBattle{
		{BattleID: "b1", Players: []uint64{7}, StartedAt: time.Now().Add(-2 * time.Hour)},
	}}
	var out bytes.Buffer
	unresolved, err := reconcileBattles(context.Background(), r, "", time.Hour, false, never, &out)
	if err != nil || unresolved != 1 {
		t.Fatalf("unresolved=%d err=%v, want 1 / nil:\n%s", unresolved, err, out.String())
	}
	if len(r.settles) != 0 {
		t.Fatalf("without a record dir nothing may be settled, got %+v", r.settles)
	}
	if !strings.Contains(out.String(), "reconcile 1 running battles: 0 settled, 0 aborted, 1 unresolved") {
		t.Fatalf("the report lacks the summary:\n%s", out.String())
	}

	r = &fakeReconciler{}
	out.Reset()
	if unresolved, err := reconcileBattles(context.Background(), r, "some/dir", time.Hour, false, never, &out); err != nil || unresolved != 0 {
		t.Fatalf("nothing is running: unresolved=%d err=%v", unresolved, err)
	}
	if !strings.Contains(out.String(), "reconcile 0 running battles: 0 settled, 0 aborted, 0 unresolved") {
		t.Fatalf("the report lacks the summary:\n%s", out.String())
	}
}

// `-reconcile-abort`：找过录像目录、那里没有这一局的录像（房间连同机器一起没了），就标成
// aborted（不发金币、不动 MMR，那是经济库的事）—— 这算处理掉了，不再算"没解决"。录像在、
// 放不出来的仍然交给人；没给 `-record-dir` 时根本没找过录像，也不标。
func TestReconcileAbortsBattlesWithoutAReplay(t *testing.T) {
	dir := t.TempDir()
	writeRecording(t, dir, "b-replayed")
	if err := os.WriteFile(filepath.Join(dir, "b-corrupt.wrpl"), []byte("not a recording"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &fakeReconciler{running: []econ.RunningBattle{
		{BattleID: "b-replayed", Players: []uint64{7, 0}, StartedAt: time.Now().Add(-2 * time.Hour)},
		{BattleID: "b-corrupt", Players: []uint64{7, 0}, StartedAt: time.Now().Add(-90 * time.Minute)},
		{BattleID: "b-noreplay", Players: []uint64{0, 7}, StartedAt: time.Now().Add(-time.Hour)},
	}}

	var out bytes.Buffer
	unresolved, err := reconcileBattles(context.Background(), r, dir, time.Hour, true, testReplayOpener(t), &out)
	if err != nil {
		t.Fatal(err)
	}
	if unresolved != 1 {
		t.Fatalf("%d battles left unresolved, want 1 (the corrupt recording):\n%s", unresolved, out.String())
	}
	if len(r.aborts) != 1 || r.aborts[0] != "b-noreplay" {
		t.Fatalf("the economy was asked to abort %v, want exactly [b-noreplay]", r.aborts)
	}
	if len(r.settles) != 1 || r.settles[0].BattleID != "b-replayed" {
		t.Fatalf("the economy was asked to settle %+v, want only b-replayed", r.settles)
	}
	for _, line := range []string{
		"reconcile RUNNING battle=b-noreplay players=[0 7] started=1h0m0s ago",
		"  ABORTED",
		"  REPLAY FAILED:",
		"reconcile 3 running battles: 1 settled, 1 aborted, 1 unresolved",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the report lacks %q:\n%s", line, out.String())
		}
	}

	// 没给 -record-dir：没找过录像，不标。
	never := func() (*simhost.Instance, error) {
		t.Fatal("the sim was loaded although nothing needed a replay")
		return nil, nil
	}
	r = &fakeReconciler{running: []econ.RunningBattle{
		{BattleID: "b-noreplay", Players: []uint64{7}, StartedAt: time.Now().Add(-2 * time.Hour)},
	}}
	out.Reset()
	if unresolved, err := reconcileBattles(context.Background(), r, "", time.Hour, true, never, &out); err != nil || unresolved != 1 {
		t.Fatalf("without a record dir: unresolved=%d err=%v, want 1 / nil:\n%s", unresolved, err, out.String())
	}
	if len(r.aborts) != 0 {
		t.Fatalf("without a record dir nothing may be aborted, got %v", r.aborts)
	}
	if !strings.Contains(out.String(), "  NO REPLAY") {
		t.Fatalf("the report lacks NO REPLAY:\n%s", out.String())
	}
}

// loadModule 编译一次 wasm；找不到产物时跳过（CI 的闸表作业里跳过就是失败）。
func loadModule(t *testing.T) *simhost.Module {
	t.Helper()
	path := simhost.DefaultWasmPath()
	if _, err := os.Stat(path); err != nil {
		msg := filepath.ToSlash(path) + " is missing; build it with: " +
			"cargo build --release -p sim-ffi --target wasm32-unknown-unknown"
		if os.Getenv("WORMS_REQUIRE_WASM") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	mod, err := simhost.Load(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return mod
}

// testReplayOpener 给一个干净的 sim 实例（对账只在没有实例时才要一个）。
func testReplayOpener(t *testing.T) func() (*simhost.Instance, error) {
	t.Helper()
	return func() (*simhost.Instance, error) {
		in, err := loadModule(t).Instance(context.Background(), "reconcile-test")
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = in.Close() })
		return in, nil
	}
}

// writeRecording 用真的录像器写一份 0 帧的 `.wrpl`（一局一步都没走就被收掉了），回它记的
// 终局哈希。
func writeRecording(t *testing.T, dir, battle string) uint64 {
	t.Helper()
	mod := loadModule(t)
	in, err := mod.Instance(context.Background(), "recorder")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	content, err := in.DefaultContent()
	if err != nil {
		t.Fatal(err)
	}
	spec := worms.GoldenSpec(mod.Sizes().GoldenSeed)
	if err := in.Open(spec.Encode(), mod.Sizes().GoldenMapSeed, content); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, battle+".wrpl")
	rec := worms.NewInputOnlyRecorder(in, path, t.Logf)
	if err := rec.Begin(core.RoomSpec{}); err != nil {
		t.Fatal(err)
	}
	rec.SetScenario(spec, mod.Sizes().GoldenMapSeed, content)
	if err := rec.End(core.BattleOutcome{Winner: -1, Hash: in.Hash()}); err != nil {
		t.Fatal(err)
	}
	return in.Hash()
}
