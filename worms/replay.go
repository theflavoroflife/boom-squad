package worms

import (
	"encoding/binary"
	"fmt"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ReplayOutcome 把一份 `.wrpl`（`InputOnlyRecorder` 写的）从头放到尾，回这一局的三个
// 事实：赢家、收场的 tick、终局哈希（OVERVIEW §17.9 第 6 步："结果是可重算的"）。
// 对账拿它把一局录了像、却没结算成的对局重新报上去。
//
// 和 `simhost.ReplayRun` 的区别：那一个在 sim 里整份放完、只回哈希（`replay` 那道闸用
// 它）；赢家只在 `GameOver` 那条事件里，宿主要自己一个 tick 一个 tick 地喂才看得见
// （§4.1：不扫 `RenderView` 自己数）。放完算出来的哈希必须等于头部记的那个，否则报错 ——
// 一份放出来对不上的录像不能拿去结算。
//
// `in` 会被它接管（`Open` 重置这个实例）；没走到 `GameOver` 的录像（被宿主的闸收掉的
// 那一局）赢家是 -1，和房间当时报的一样。
func ReplayOutcome(in *simhost.Instance, file []byte) (core.BattleOutcome, error) {
	out := core.BattleOutcome{Winner: -1}
	// 版本 3 末尾的"戴着什么"在 `SplitReplay` 里切掉、验过；放录像用不到它。
	hdr, body, content, _, err := SplitReplay(in, file)
	if err != nil {
		return out, err
	}
	ticks := binary.LittleEndian.Uint32(hdr[hdrTickCount:])
	expect := binary.LittleEndian.Uint64(hdr[hdrExpectedHash:])

	// 没带内容块的录像用的是 sim 的默认内容（roomd 录的都带，这一支是给手工录的）。
	if len(content) == 0 {
		if content, err = in.DefaultContent(); err != nil {
			return out, err
		}
	}
	if err = in.Open(hdr[hdrSpec:hdrSpec+SpecBytes], binary.LittleEndian.Uint64(hdr[hdrMapSeed:]), content); err != nil {
		return out, err
	}
	// 帧按 tick 非降序（`InputOnlyRecorder.order`），所以一个游标就够：每一 tick 喂的
	// 是盖着这个 tick 的那一段，和房间当时从它的日志里取的是同一批（`LockstepRoom.Step`）。
	next := 0
	for tick := range ticks {
		start := next
		for next*InputFrameBytes < len(body) &&
			binary.LittleEndian.Uint32(body[next*InputFrameBytes:]) == tick {
			next++
		}
		evs, err := in.Step(body[start*InputFrameBytes : next*InputFrameBytes])
		if err != nil {
			return out, fmt.Errorf("tick %d: %w", tick, err)
		}
		for _, e := range evs {
			if e.Kind == EvGameOver {
				out.Winner = e.Param
			}
		}
	}
	out.Tick, out.Hash = ticks, in.Hash()
	if out.Hash != expect {
		return out, fmt.Errorf("worms: the recording replays to %#016x, its header says %#016x", out.Hash, expect)
	}
	return out, nil
}
