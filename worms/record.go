package worms

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ── `.wrpl` 头部的字段偏移（§10）──────────────────────────────────
//
// 这几个偏移是宿主**手抄**的，而头部的长度和文件的总长度都不是：
// 前者来自 `sim_golden_replay_header()` 的字节数，后者来自
// `sim_replay_file_size()`。抄错一个偏移的症状是一份能通过 magic
// 检查但带着垃圾哈希的文件 —— 所以头部本身不是手拼的，是拿那份
// 模板再覆盖该变的字段（含内容的版本由录像器指定），
// 而 `Begin` 先断言模板至少装得下这几个偏移。
const (
	hdrFrameCount   = 12 // u32
	hdrTickCount    = 16 // u32
	hdrMapSeed      = 24 // u64
	hdrContentHash  = 32 // u64
	hdrTerrainHash  = 40 // u64
	hdrExpectedHash = 48 // u64
	hdrSpec         = 56 // SpecBytes
	// hdrSemver 刻意**不写** —— §16.1 那套版本归档还不存在，填一个假的
	// 会让人以为按那个字符串能加载到对应的 wasm。模板里它已经是零。
	hdrSemver = 80 // [16]u8
	hdrMin    = hdrSemver + 16
)

// SegContent / SegTerrain 是内容指纹和地形指纹取自哪一段。
//
// **按名字查**，不写死下标（§10）：`SEGMENT_NAMES` 重排的那天，写死的
// 下标会让 `content_hash` 开始装着地形的哈希 —— 两边都是合法的 u64，
// 每条检查都通过，只有诊断是反的。
const (
	SegContent = "content"
	SegTerrain = "terrain"
)

// InputOnlyRecorder 把一局写成一份 `.wrpl`（§10 / §18.4）。
//
// ## 一句必须诚实写下来的话
//
// 真实对局里服务端自己写进头部的 `expected_hash` 是**它看到了什么的
// 见证，不是一个独立的判据**。它抓得住"这份录像放出来和当时那一局不
// 一样"（取证、作弊复核、容器格式回归），抓不住物理回归 —— 物理变了
// 的那天，录和放都用新物理，两边一致。
//
// 真正的物理判据只在 golden 那一局成立（必须等于 `sim_golden_hash()`），
// 而那个常量住在 sim 里。所以 `replay` 那道闸跑的是**服务端录的真实
// 对局**，而 `3way` 那道闸才是物理判据 —— 两条闸问的不是同一件事。
//
// ## §18.6 列的 `SnapshotDeltaRecorder` 不在这里
//
// 「接口定义现在写，实现等第二个游戏再写」。只记输入的录像在锁步游戏
// 里是完备的（输入 + 开局契约 ⇒ 整局），所以第二个实现没有问题要解。
type InputOnlyRecorder struct {
	in   *simhost.Instance
	path string
	logf func(string, ...any)

	hdr    []byte
	frames []byte
	// contentHash / terrainHash 在**开局之后、第一次 step 之前**取。
	//
	// 这个时机是契约的一部分（`ReplayHeader::record` 里是同一个顺序）：
	// 它们是"这一局用的是哪一套内容"的指纹，而武器表和地形在第一次
	// step 之后仍然可能变（地形会被炸）。取晚了的症状是回放报
	// `TerrainHash` —— 一条指向"地图生成变了"的诊断，而真相是录的时候
	// 取错了时机。
	contentHash uint64
	terrainHash uint64

	// scenSpec / scenMapSeed 是这一局的开局契约和地图种子，由
	// `SetScenario` 填。
	//
	// 为什么录像器要自己记一份，而不从 `core.RoomSpec` 里拿：那个结构
	// 刻意不含任何游戏参数（`core` 连那 24 个字节的布局都不知道），而
	// 让它含上就是把游戏逻辑渗进 `core` 的第一步。
	scenSpec    []byte
	scenMapSeed uint64
	scenContent []byte
	// scenWorn 是每个席位开局那刻戴着什么（`SetWorn`；nil = 不记，录出来的就是版本 1 / 2）。
	scenWorn [][]string

	begun bool
}

// NewInputOnlyRecorder 建一个录像器。`path` 是要写的文件。
func NewInputOnlyRecorder(in *simhost.Instance, path string,
	logf func(string, ...any)) *InputOnlyRecorder {

	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &InputOnlyRecorder{in: in, path: path, logf: logf}
}

// Name 是给日志用的。
func (rec *InputOnlyRecorder) Name() string { return "input-only(" + filepath.Base(rec.path) + ")" }

// Begin 取头部模板和两个内容指纹。
func (rec *InputOnlyRecorder) Begin(spec core.RoomSpec) error {
	hdr := rec.in.GoldenReplayHeader()
	if len(hdr) < hdrMin {
		return fmt.Errorf("worms: the replay header is %d bytes, the fields alone need %d",
			len(hdr), hdrMin)
	}
	// 模板给的是 golden 那一局的头部，场景信息在 End 里覆盖。漏掉一个的
	// 症状是一份带着**别的一局**的哈希的文件，而那会被当成一次回归。
	rec.hdr = hdr

	segs := rec.in.Segments()
	ci, ok := rec.in.SegmentIndex(SegContent)
	if !ok {
		return fmt.Errorf("worms: sim has no hash segment named %q", SegContent)
	}
	ti, ok := rec.in.SegmentIndex(SegTerrain)
	if !ok {
		return fmt.Errorf("worms: sim has no hash segment named %q", SegTerrain)
	}
	rec.contentHash, rec.terrainHash = segs[ci], segs[ti]
	rec.begun = true
	return nil
}

// Frames 收下一批已经定下来的权威帧。
func (rec *InputOnlyRecorder) Frames(frames []byte) error {
	if !rec.begun {
		return fmt.Errorf("worms: the recorder got frames before Begin")
	}
	if len(frames)%InputFrameBytes != 0 {
		return fmt.Errorf("worms: %d bytes is not a whole number of %d-byte frames",
			len(frames), InputFrameBytes)
	}
	rec.frames = append(rec.frames, frames...)
	return nil
}

// SetWorn 告诉录像器每个席位开局那刻戴着什么（`worn[seat]`，id 一件一个；bot 的席位是空的）。
// 调了它录出来的就是版本 3：内容块之后多一块自描述的"戴着什么"（`EncodeWornBlock`），
// 头部预留区的前两个字节记它的长度。戴着什么不影响物理，只是让一份录像自己就能画出那一局的帽子。
func (rec *InputOnlyRecorder) SetWorn(worn [][]string) {
	rec.scenWorn = slices.Clone(worn)
	for seat := range rec.scenWorn {
		rec.scenWorn[seat] = slices.Clone(rec.scenWorn[seat])
	}
}

// End 把文件写出来。
func (rec *InputOnlyRecorder) End(out core.BattleOutcome) error {
	if !rec.begun {
		return fmt.Errorf("worms: the recorder got an outcome before Begin")
	}
	if len(rec.scenSpec) != SpecBytes {
		// 没调 `SetScenario`。写出去的话 `map_seed` 和 `spec` 都是零，
		// 而那份文件回放时报 `TerrainHash` —— 一条指向地图生成的诊断。
		return fmt.Errorf("worms: SetScenario was never called, "+
			"the recorder has %d spec bytes instead of %d", len(rec.scenSpec), SpecBytes)
	}
	if n := len(rec.scenContent); n != 0 && n != int(rec.in.Sizes().Content) {
		return fmt.Errorf("worms: the recorder got %d content bytes, want %d", n, rec.in.Sizes().Content)
	}
	frames := rec.order(out.Tick)

	hdr := append([]byte(nil), rec.hdr...)
	n := uint32(len(frames) / InputFrameBytes)
	binary.LittleEndian.PutUint32(hdr[hdrFrameCount:], n)
	binary.LittleEndian.PutUint32(hdr[hdrTickCount:], out.Tick)
	binary.LittleEndian.PutUint64(hdr[hdrMapSeed:], rec.scenMapSeed)
	binary.LittleEndian.PutUint64(hdr[hdrContentHash:], rec.contentHash)
	binary.LittleEndian.PutUint64(hdr[hdrTerrainHash:], rec.terrainHash)
	binary.LittleEndian.PutUint64(hdr[hdrExpectedHash:], out.Hash)
	copy(hdr[hdrSpec:hdrSpec+SpecBytes], rec.scenSpec)
	content := rec.scenContent
	var worn []byte
	switch {
	case rec.scenWorn != nil:
		// 版本 3：戴着那一块排在内容块**之后**，所以内容块总要在 —— 默认内容的房间
		// 就把内建内容写进去（320 字节），放的时候 `Open` 拿到的是同一份东西。
		if len(content) == 0 {
			var err error
			if content, err = rec.in.DefaultContent(); err != nil {
				return fmt.Errorf("worms: a recording with worn cosmetics needs the content block: %w", err)
			}
		}
		if worn = EncodeWornBlock(rec.scenWorn); worn == nil {
			return fmt.Errorf("worms: what the seats wore cannot be encoded: %q", rec.scenWorn)
		}
		binary.LittleEndian.PutUint16(hdr[simhost.ReplayFormatOffset:], simhost.ReplayFormatWithWorn)
		binary.LittleEndian.PutUint16(hdr[simhost.ReplayWornLenOffset:], uint16(len(worn)))
	case len(rec.scenContent) != 0:
		binary.LittleEndian.PutUint16(hdr[simhost.ReplayFormatOffset:], simhost.ReplayFormatWithContent)
	}
	// `sim_semver` 留零（见 hdrSemver）。模板已经是零，这里只是不去碰它。

	// 文件长度**向 sim 问**，不自己算 `128 + 20*n`：算错的症状是读最后
	// 一帧时少 20 个字节 —— 一局少放一次开火，然后回放报 `StateHash`，
	// 一条指向物理的诊断。`ReplayFileSize` 是版本 1 的，后面两块自己加。
	want := uint64(rec.in.ReplayFileSize(n)) + uint64(len(content)) + uint64(len(worn))
	file := append(append(hdr, frames...), content...)
	file = append(file, worn...)
	if uint64(len(file)) != want {
		return fmt.Errorf("worms: the recording is %d bytes, expected %d frames to occupy %d bytes including header, content and worn",
			len(file), n, want)
	}
	if err := publishReplay(rec.path, file); err != nil {
		return fmt.Errorf("worms: cannot write %s: %w", rec.path, err)
	}
	rec.logf("record   %s  %d bytes  %d frames  %d ticks  expected=%#016x",
		rec.path, len(file), n, out.Tick, out.Hash)
	return nil
}

// Publish the file only after its complete contents have been written. Keep
// the temporary file in the same directory so the final move stays on one volume.
func publishReplay(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".replay-"+rand.Text()+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// order 把帧按 tick 排序并去掉跑完之后才生效的那些。
//
// ## 两件事都是容器格式的要求，不是游戏规则
//
// **排序**：`.wrpl` 要求帧按 tick 非降序（`FramesOutOfOrder`），而权威
// 日志里的顺序是**到达顺序** —— 一条预约到 tick 20 的意图可以比一条
// 盖在 tick 8 的意图先到。所以这里按 tick 稳定排序：跨 tick 由 tick
// 决定，同一 tick 内保持到达顺序（那才是服务端定的序，改了它就等于
// 改了这一局）。
//
// **截断**：确认窗口会提前把帧发出去（`Confirm` 里的帧可以带着超过
// `upto` 的 tick），所以日志里可能有 tick >= `tick_count` 的帧，而
// `.wrpl` 会因此整份被拒（`FrameBeyondEnd`）。去掉它们**不是悄悄丢
// 数据**：那几帧的 tick 从来没有被 step 过，sim 在这一局里一次都没有
// 吃到它们。去掉了多少条会打出来。
func (rec *InputOnlyRecorder) order(tickCount uint32) []byte {
	n := len(rec.frames) / InputFrameBytes
	idx := make([]int, 0, n)
	beyond := 0
	for i := range n {
		if binary.LittleEndian.Uint32(rec.frames[i*InputFrameBytes:]) >= tickCount {
			beyond++
			continue
		}
		idx = append(idx, i)
	}
	slices.SortStableFunc(idx, func(a, b int) int {
		ta := binary.LittleEndian.Uint32(rec.frames[a*InputFrameBytes:])
		tb := binary.LittleEndian.Uint32(rec.frames[b*InputFrameBytes:])
		switch {
		case ta < tb:
			return -1
		case ta > tb:
			return 1
		}
		return 0
	})
	if beyond > 0 {
		rec.logf("record   dropped %d frame(s) scheduled past tick %d "+
			"(the confirmation window runs ahead of the match)", beyond, tickCount)
	}
	out := make([]byte, 0, len(idx)*InputFrameBytes)
	for _, i := range idx {
		out = append(out, rec.frames[i*InputFrameBytes:(i+1)*InputFrameBytes]...)
	}
	return out
}

// SetScenario 告诉录像器这一局的开局契约、地图种子及可选的自定义内容。
//
// **必须在 `End` 之前调。** 它是一个单独的方法而不是构造参数，因为
// 录像器的构造发生在 `roomd` 的命令行解析那一层，而契约是房间的东西。
// 没调的症状是一份 `map_seed = 0`、`spec` 全零的文件 —— 所以 `End`
// 会在那种情况下响亮地失败，而不是写出一份放不出来的录像。
func (rec *InputOnlyRecorder) SetScenario(spec BattleSpec, mapSeed uint64, content []byte) {
	rec.scenSpec, rec.scenMapSeed = spec.Encode(), mapSeed
	rec.scenContent = slices.Clone(content)
}

// 编译期断言：这个类型真的实现了那个接缝。
var _ core.Recorder = (*InputOnlyRecorder)(nil)
