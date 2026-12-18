package worms

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// 录一份 120 tick、带真实输入的对局，再用 `ReplayOutcome` 在**另一个实例**上放一遍：
// 它报的三个事实（赢家、收场的 tick、终局哈希）必须和房间收场时报的一样，而且哈希和
// 头部记的相同。头部里的哈希被改过的话，它必须拒绝 —— 一份放出来对不上的录像不能
// 拿去结算。
func TestReplayOutcomeReproducesTheRoom(t *testing.T) {
	mod := testModule(t)
	sizes := mod.Sizes()
	const (
		ticks = 120
		hz    = 240
		room  = 9
	)
	spec := GoldenSpec(sizes.GoldenSeed)

	srv := testInstance(t, mod, "replay-room")
	cli := testInstance(t, mod, "replay-client")
	logic, err := NewLockstepRoom(srv, RoomConfig{
		RoomID: room, Seats: 1, Spec: spec, MapSeed: sizes.GoldenMapSeed, Ticks: ticks, Logf: t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "match.wrpl")
	rec := NewInputOnlyRecorder(srv, path, t.Logf)
	rec.SetScenario(spec, sizes.GoldenMapSeed, nil)
	host, err := core.NewRoomHost(core.RoomSpec{RoomID: room, Seats: 1, Ticks: ticks},
		logic, core.NewLockstepDriver(hz), rec, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	sc, cc := wire.Pipe()
	host.Join(sc)
	done := make(chan loopbackResult, 1)
	go func() { done <- loopbackClient(cc, cli, sizes, room, ticks) }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := host.Run(ctx)
	if err != nil {
		t.Fatalf("the room failed at tick %d: %v", out.Tick, err)
	}
	if got := <-done; got.err != nil {
		t.Fatalf("the client failed at tick %d: %v", got.tick, got.err)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	player := testInstance(t, mod, "replay-player")
	got, err := ReplayOutcome(player, file)
	if err != nil {
		t.Fatalf("replaying %s: %v", path, err)
	}
	if got != out {
		t.Fatalf("the replay reports %+v, the room reported %+v", got, out)
	}
	if want := binary.LittleEndian.Uint64(file[hdrExpectedHash:]); got.Hash != want {
		t.Fatalf("the replay ends at %#016x, its header records %#016x", got.Hash, want)
	}

	// 头部的哈希改掉一个字节：放出来还是同一局，但它和头部对不上，必须报错。
	tampered := append([]byte(nil), file...)
	tampered[hdrExpectedHash] ^= 0xff
	if _, err := ReplayOutcome(player, tampered); err == nil ||
		!strings.Contains(err.Error(), "header") {
		t.Fatalf("a recording whose header lies was accepted: %v", err)
	}
	// 少一帧：对不上头部说的帧数，不用放完就该拒绝。
	if got, err := ReplayOutcome(player, file[:len(file)-InputFrameBytes]); err == nil ||
		!strings.Contains(err.Error(), "frames") {
		t.Fatalf("a recording missing its last frame was accepted as %+v, err %v", got, err)
	}
}
