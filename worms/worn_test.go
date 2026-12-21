package worms

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 「戴着什么」那一块（容器版本 3 的末尾）：自己写的一块自己读得回来；截断、多一个字节、
// 席位太多、id 带空格、空的 id 都是拒绝 —— 和 `sim::replay::WornBlock` 同一张判据。
func TestWornBlockRoundTripsAndRefusesWhatIsBroken(t *testing.T) {
	worn := [][]string{{"hat_party", "grave_cross"}, {}, {"skin_gold"}}
	block := EncodeWornBlock(worn)
	// 3 席；席 0 两件：9 + 11 字节；席 1 零件；席 2 一件 9 字节
	if len(block) != 1+(1+10+12)+1+(1+10) {
		t.Fatalf("the block is %d bytes, want 36: % x", len(block), block)
	}
	if block[0] != 3 || block[1] != 2 || block[2] != 9 || string(block[3:12]) != "hat_party" {
		t.Fatalf("the block does not start with seats, count, length, id: % x", block)
	}
	got, err := ParseWornBlock(block)
	if err != nil {
		t.Fatalf("reading back our own block: %v", err)
	}
	if len(got) != 3 || strings.Join(got[0], ",") != "hat_party,grave_cross" || len(got[1]) != 0 ||
		strings.Join(got[2], ",") != "skin_gold" {
		t.Fatalf("read back %q, want %q", got, worn)
	}
	for name, bad := range map[string][]byte{
		"empty":            {},
		"truncated":        block[:len(block)-1],
		"an extra byte":    append(append([]byte(nil), block...), 0),
		"nine seats":       {9},
		"nine ids a seat":  {1, 9},
		"a space in an id": {1, 1, 4, 'a', 'b', 'c', ' '},
		"an empty id":      {1, 1, 0},
		"a long id":        append([]byte{1, 1, 33}, make([]byte, 33)...),
	} {
		if got, err := ParseWornBlock(bad); err == nil {
			t.Errorf("%s: accepted as %q", name, got)
		}
	}

	// 撮合器给的表（一席一段、id 用 : 连；空段 = 没戴）拆成一览；写不成一块的回 nil。
	list := WornList([]string{"hat_party:grave_cross", ""})
	if len(list) != 2 || strings.Join(list[0], ",") != "hat_party,grave_cross" || len(list[1]) != 0 {
		t.Fatalf("WornList read %q", list)
	}
	for name, parts := range map[string][]string{"nothing": nil, "a space": {"a b"}, "too many seats": make([]string, 9)} {
		if got := WornList(parts); got != nil {
			t.Errorf("%s: WornList gave %q, want nil", name, got)
		}
	}
}

// 录的时候告诉录像每个席位戴着什么，文件就是版本 3：头部记着那一块的长度，块在内容块之后
// （默认内容的房间也带上了内容块 —— 版本 3 的布局里它总在）；`ReplayOutcome` 照样把这一局放出来
// （戴着什么不影响物理）。头部说的长度切下来一块解不开的，必须拒绝。
func TestARecordingKeepsWhatEachSeatWore(t *testing.T) {
	file, out := recordARoom(t, "worn", [][]string{{"hat_party", "grave_cross"}})
	if v := binary.LittleEndian.Uint16(file[simhost.ReplayFormatOffset:]); v != simhost.ReplayFormatWithWorn {
		t.Fatalf("the recording says format %d, want %d", v, simhost.ReplayFormatWithWorn)
	}
	n := int(binary.LittleEndian.Uint16(file[simhost.ReplayWornLenOffset:]))
	if want := len(EncodeWornBlock([][]string{{"hat_party", "grave_cross"}})); n != want {
		t.Fatalf("the header says the worn block is %d bytes, want %d", n, want)
	}
	worn, err := ParseWornBlock(file[len(file)-n:])
	if err != nil {
		t.Fatalf("the worn block at the end of the file: %v", err)
	}
	if strings.Join(worn[0], ",") != "hat_party,grave_cross" {
		t.Fatalf("the recording says seat 0 wore %q", worn[0])
	}
	player := testInstance(t, testModule(t), "worn-player")
	// 只有带输入的 tick 才有帧（`order`）：帧数从头部读，不按 tick 数猜。
	frames := int(binary.LittleEndian.Uint32(file[12:]))
	if want := int(player.Sizes().ReplayHeader) + frames*InputFrameBytes + ContentBytes + n; len(file) != want {
		t.Fatalf("the file is %d bytes, want header + %d frames + content + worn = %d", len(file), frames, want)
	}
	if got, err := ReplayOutcome(player, file); err != nil {
		t.Fatalf("replaying a version-3 recording: %v", err)
	} else if got != out {
		t.Fatalf("the replay reports %+v, the room reported %+v", got, out)
	}

	// 头部说那一块少一个字节：切下来的是内容块的尾巴 + 块的头，解不开
	short := append([]byte(nil), file...)
	binary.LittleEndian.PutUint16(short[simhost.ReplayWornLenOffset:], uint16(n-1))
	if _, err := ReplayOutcome(player, short); err == nil || !strings.Contains(err.Error(), "worn") {
		t.Fatalf("a recording whose worn block does not parse was accepted: %v", err)
	}
	// 块自己坏了（席位数 9）
	bad := append([]byte(nil), file...)
	bad[len(bad)-n] = 9
	if _, err := ReplayOutcome(player, bad); err == nil || !strings.Contains(err.Error(), "worn") {
		t.Fatalf("a recording with a broken worn block was accepted: %v", err)
	}
	// 什么都没说：还是版本 1，头部里那两个字节是 0
	plain, _ := recordARoom(t, "plain", nil)
	if v := binary.LittleEndian.Uint16(plain[simhost.ReplayFormatOffset:]); v != 1 {
		t.Fatalf("a recording with nothing worn says format %d", v)
	}
}

// recordARoom 录一局 120 tick 的单席位房间，`worn` 是每个席位开局那刻戴着的（nil = 不记）；`name` 是实例名的前缀。
func recordARoom(t *testing.T, name string, worn [][]string) ([]byte, core.BattleOutcome) {
	t.Helper()
	mod := testModule(t)
	sizes := mod.Sizes()
	const (
		ticks = 120
		hz    = 240
		room  = 9
	)
	spec := GoldenSpec(sizes.GoldenSeed)
	srv := testInstance(t, mod, name+"-room")
	cli := testInstance(t, mod, name+"-client")
	logic, err := NewLockstepRoom(srv, RoomConfig{
		RoomID: room, Seats: 1, Spec: spec, MapSeed: sizes.GoldenMapSeed, Ticks: ticks, Logf: t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "match.wrpl")
	rec := NewInputOnlyRecorder(srv, path, t.Logf)
	rec.SetScenario(spec, sizes.GoldenMapSeed, nil)
	rec.SetWorn(worn)
	host, err := core.NewRoomHost(core.RoomSpec{RoomID: room, Seats: 1, Ticks: ticks},
		logic, core.NewLockstepDriver(hz), rec, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	sc, cc := wire.Pipe()
	host.Join(sc)
	done := make(chan loopbackResult, 1)
	go func() { done <- loopbackClient(cc, cli, sizes, room, ticks) }()
	out, err := host.Run(t.Context())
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
	return file, out
}
