package worms

import (
	"fmt"
	"slices"
	"strings"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ── 时钟与确认窗口 ──────────────────────────────────────────────

const (
	// TickHz 是模拟频率。
	TickHz = 60

	// Delay 是一条"尽快"意图从到达到生效的延迟，单位 tick。
	//
	// 6 tick = 100 ms @ 60 Hz。**可靠性论证一句话**：任何在 tick T 或
	// 之后到达的意图都被盖上 ≥ T+Delay，所以在 tick T 这一刻，
	// "tick < T+Delay 的帧集合"已经终局 —— `upto = T+Delay-1` 是一个
	// 服务端守得住的许诺。
	//
	// 没有预测、没有回滚（`sim_begin_speculation` 按 §16.4 留到 M4.5），
	// 所以**自己的准星也有这 100 ms 延迟**。回合制游戏里可接受，但这是
	// 一个要说出来的事实，不是一个让人自己发现的现象。
	Delay = 6

	// ConfirmEvery 是多少 tick 广播一次 `Confirm`（6 = 10 Hz）。
	ConfirmEvery = 6

	// MaxSchedule 是一条意图最多能预约到多远的将来（见 `Accept` 的
	// 调度语义）。240 tick = 4 秒 —— 比最长的回合（300 tick）短，
	// 所以它不可能用来预约下一个回合里的动作。
	MaxSchedule = 240
)

// ── 房间 ────────────────────────────────────────────────────────

// RoomConfig 是开一局爆爆小队要的游戏参数。
type RoomConfig struct {
	// RoomID 必须和客户端在 `Hello` 里报的那个一致。
	RoomID uint64
	// Seats 是席位数。上界是 `sim_max_teams()` —— `InputFrame.slot`
	// 是**席位＝队伍**，不是虫子槽位（`turn.rs:149` `accepts_from`：
	// `slot == team_of(self.worm)`）。
	Seats int
	// Spec 是开局契约（§6.4），由服务端决定。
	Spec BattleSpec
	// MapSeed 是 `sim_load_test_map` 的种子。
	MapSeed uint64
	// Content 是这一局的内容（武器表 + 规则表，`sim_content_size()` 字节）。
	// nil = sim 的默认内容。它原样进 `Welcome`，客户端装的是同一份字节。
	Content []byte
	// Ticks 是跑满多少 tick 收场。0 = 一直跑到 `GameOver`。
	Ticks uint32
	// SnapshotAt 是要在哪几个 tick 广播一次 `Snapshot`。
	//
	// 这不是一个调试开关：rejoin 那道闸要的就是"服务端在某个确定的
	// tick 上说出它的状态字节"，否则客户端拿不到任何可以逐字节比的
	// 东西。真实运行里这个列表是空的（重连时按需发，见 `Resume`）。
	SnapshotAt []uint32
	// Verbose 让房间把每个回合边界的哈希打出来。
	Verbose bool
	// Logf 是日志出口。nil = 不打。
	Logf func(string, ...any)
}

// turnMark 是某个 tick 上服务端自己算出来的哈希。
type turnMark struct {
	hash uint64
	segs []uint64
}

// claim 是一条**还不能判**的客户端自报。
//
// ## 客户端会跑在服务端前面，这不是 bug
//
// `Confirm{upto = T + Delay - 1}` 是一个许可，所以一个一收到就 step 到底
// 的客户端最多可以**领先服务端 Delay-1 个 tick**。于是一条回合边界的
// 自报完全可以在服务端自己走到那个 tick 之前到达。
//
// 把"我这里没有这个 tick 的哈希"直接记成分叉的那天，每一局都会报出
// 几次假分叉（实测：golden 那一局 5 个回合边界全部如此），而真正的分叉
// 会淹在里面。所以超前的自报先存着，等服务端走到那一刻再判。
type claim struct {
	seat int
	hash uint64
	segs []uint64
}

// LockstepRoom 是爆爆小队的一局，实现 `core.RoomLogic`。
//
// **它不含任何并发**：每一个方法都只在 `core.RoomHost.Run` 那个 goroutine
// 里被调（§7.2 第一层）。所以这里没有锁，所以这里没有锁 bug。
//
// ## 和计划相比的三处偏差，以及为什么
//
// 计划里 `Intent` 的 `tick` 和 `slot` 都必须是零，服务端盖 `cur + Delay`。
// `slot` 那一半照做了（非零 = `Reject(NotYourSeat)`）。`tick` 那一半
// **改成了"客户端提议的最早生效 tick"**，理由是一条可证伪性上的硬伤：
//
// 这一刀的主闸是"三方终局哈希 == `sim_golden_hash()`"，而 golden 的
// 20 条输入落在 tick 1、20、22…932 上。只有"尽快"语义的话，第一条意图
// 最早也只能落在 tick 6 —— 于是那一局**在网络上根本不可复现**，主闸
// 要么换一个自己算出来的期望答案（永远通过），要么不存在。
//
// 改动不放松任何安全性质：`slot` 仍然必须是 0，预约窗口有界
// （`confirmedUpto < tick <= cur + MaxSchedule`），服务端仍然是唯一的
// 定序者，而"轮不到你"仍然由 sim 自己判（`Turn::accepts_from`）。
// 它放弃的只有一句"客户端完全不能表达时间"。
//
// 另外两处：
//
//	0A Ready   新增一条消息。房间等全部席位 Ready 才开局 —— 这既让
//	           tick 1 可预约（开局前 confirmedUpto = -1），也本来就是对的：
//	           没人会在客户端还没装完的时候开球。
//	05/06      `TurnHash` / `HashReport` 从 16 字节变成 16 + 8n，带上分段
//	           哈希。`-drop-frame` 那道闸要求报出分叉的**分段名**，而只有
//	           总哈希的话一次分叉的全部信息就是"散了"。
type LockstepRoom struct {
	in    *simhost.Instance
	sizes simhost.Sizes
	cfg   RoomConfig
	logf  func(string, ...any)

	// tick 是**下一个**要 step 的 tick（= 已经 step 过的 tick 数）。
	tick uint32

	// log 是权威输入日志，按 tick 分桶。一局 1000 tick、二十条输入，
	// 一个 map 比一个 1000 长的切片省事，而它不在热路径上。
	log map[uint32][]byte

	// confirmedUpto 是最后一次 `Confirm` 许诺的 tick。
	//
	// **开局前是 -1**，所以 tick 0 和 tick 1 是可预约的。用 int64 而不是
	// uint32 + 一个 bool：一个"还没确认过"的哨兵值如果和一个合法 tick
	// 共用同一个类型，迟早有人把 0 当成"确认到 tick 0 了"。
	confirmedUpto int64

	// pending 是自上次 `Confirm` 之后新进日志的帧字节，按进来的顺序。
	pending []byte
	// recorded 是上一次 `Step` 交给录像的那一批（见 `Recorded`）。
	recorded []byte

	// marks 是服务端在每个回合边界算出来的哈希，用来和客户端自报的比。
	marks map[uint32]turnMark
	// claims 是跑在服务端前面的那些自报（见 `claim`）。
	claims map[uint32][]claim

	over     bool
	outcome  core.BattleOutcome
	diverged int

	// judged 是每个席位**判过**的自报数（一致的 + 分叉的都算：一条分叉的
	// 自报也算报过，它的问题记在 `diverged` 里）。收场时和 `UnderReported`
	// 的"该报的数"对着看，少报的席位指名道姓 —— 一个从不自报的席位
	// 否则在两边都不留痕：`judge` 只数报了的。
	judged []int

	// seatTaken 记哪个席位被占过。重连要能回到同一个席位，而
	// `core` 只知道"这个席位现在有没有连接"。
	seatTaken []bool

	// snapshotAt 是 `SnapshotAt` 的集合形式。
	snapshotAt map[uint32]bool
}

// NewLockstepRoom 建一局。
func NewLockstepRoom(in *simhost.Instance, cfg RoomConfig) (*LockstepRoom, error) {
	sizes := in.Sizes()
	if cfg.Seats <= 0 || uint32(cfg.Seats) > sizes.MaxTeams {
		return nil, fmt.Errorf("worms: %d seats is outside 1..%d (sim_max_teams)",
			cfg.Seats, sizes.MaxTeams)
	}
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Content == nil {
		c, err := in.DefaultContent()
		if err != nil {
			return nil, err
		}
		cfg.Content = c
	}
	r := &LockstepRoom{
		in: in, sizes: sizes, cfg: cfg, logf: logf,
		log:           map[uint32][]byte{},
		confirmedUpto: -1,
		marks:         map[uint32]turnMark{},
		claims:        map[uint32][]claim{},
		judged:        make([]int, cfg.Seats),
		seatTaken:     make([]bool, cfg.Seats),
		snapshotAt:    map[uint32]bool{},
	}
	for _, t := range cfg.SnapshotAt {
		r.snapshotAt[t] = true
	}
	return r, nil
}

// Caps 是容量承诺。每一个数都来自 sim 的查询，宿主不写死。
func (r *LockstepRoom) Caps() core.RoomCaps {
	return core.RoomCaps{
		MaxSeats:       int(r.sizes.MaxTeams),
		TickHz:         TickHz,
		SnapshotBytes:  int(r.sizes.State),
		MaxIntentBytes: int(r.sizes.InputFrame),
		Drop:           DropPolicy,
	}
}

// DropPolicy 是 §6.7 的丢弃策略。
//
// **一个纯函数**：只看这一帧的字节。它在读 goroutine 里跑（队列满正是
// 因为房间那个 goroutine 没在排空），所以它不可能看房间状态。
//
//	Aim      可丢 —— 下一帧瞄准就覆盖了它，而瞄准是绝对值不是增量
//	         （`input.rs` 的 `aim`），所以丢掉中间那一帧不改变终态。
//	其余     绝不可丢。`Fire` / `UseItem` / `EndTurn` / `Move` 每一条都
//	         改变这一局：`Move` 是**持续状态**（按下发 ±1、松开发 0），
//	         丢掉那个 0 的后果是虫子一直走到死。
func DropPolicy(f wire.Frame) bool {
	if f.Type != wire.MsgIntent || len(f.Payload) != InputFrameBytes {
		return false
	}
	return f.Payload[14] == IntentAim
}

// Handshake 校验一条 `Hello`。
//
// 版本号和行为哈希都在这里比，而且**两个都比**：版本号说"协议变了"，
// 哈希说"行为变了"，两件事互不蕴含。§5.6 —— 这是唯一一次响亮的握手
// 失败机会，之后的任何不一致都只会表现为局中不同步。
func (r *LockstepRoom) Handshake(payload []byte) (int, uint32, wire.RejectReason) {
	h, padZero := DecodeHello(payload)
	if len(payload) != HelloBytes {
		return 0, 0, wire.RejectBadLength
	}
	if !padZero {
		return 0, 0, wire.RejectPadNotZero
	}
	if h.SimVersion != SimVersion {
		r.logf("room     %d: Hello says sim_version=%d, this host is %d",
			r.cfg.RoomID, h.SimVersion, SimVersion)
		return 0, 0, wire.RejectVersionSkew
	}
	if h.BehaviorHash != r.sizes.GoldenHash {
		r.logf("room     %d: Hello says behavior=%#016x, this host is %#016x",
			r.cfg.RoomID, h.BehaviorHash, r.sizes.GoldenHash)
		return 0, 0, wire.RejectBehaviorSkew
	}
	if h.Room != r.cfg.RoomID {
		return 0, 0, wire.RejectNoSuchRoom
	}
	if int(h.Seat) >= r.cfg.Seats {
		return 0, 0, wire.RejectNotYourSeat
	}
	return int(h.Seat), h.HaveTick, wire.RejectNone
}

// Welcome 是开局契约交给这个席位的那一份。
func (r *LockstepRoom) Welcome(seat int) []byte {
	r.seatTaken[seat] = true
	return Welcome{
		Seat:      uint8(seat),
		StartTick: r.tick,
		MapSeed:   r.cfg.MapSeed,
		Spec:      r.cfg.Spec.Encode(),
		Content:   r.cfg.Content,
	}.Encode()
}

// Open 铺这一局。
func (r *LockstepRoom) Open(spec core.RoomSpec) error {
	if err := r.in.Open(r.cfg.Spec.Encode(), r.cfg.MapSeed, r.cfg.Content); err != nil {
		return err
	}
	if spec.Verbose || r.cfg.Verbose {
		r.cfg.Verbose = true
		r.logf("spec     seed=%#x map=%#x gravity=%d wind=%d turn_ticks=%d teams=%d",
			r.cfg.Spec.Seed, r.cfg.MapSeed, r.cfg.Spec.Gravity, r.cfg.Spec.WindMax,
			r.cfg.Spec.TurnTicks, r.cfg.Spec.Teams)
		r.logf("window   delay=%d confirm_every=%d max_schedule=%d",
			Delay, ConfirmEvery, MaxSchedule)
	}
	return nil
}

// Accept 校验并收下一条意图。
//
// ## 校验清单（§5.4：Pod 给你内存安全，不给你业务正确性）
//
//	长度         == sim_input_frame_size()        —— `core` 已经查过
//	_pad         必须全零                          RejectPadNotZero
//	kind         ∈ 1..=5                           RejectBadIntent
//	slot         必须是 0（服务端填）               RejectNotYourSeat
//	weapon       < sim_max_weapons()               RejectBadIntent
//	tick         0 = 尽快；否则 confirmedUpto < tick <= cur + MaxSchedule
//	                                               RejectBadStamp
//	同一 tick 的帧数 <= MaxInputsPerTick            RejectFlooded
//
// **角度不校验**：`Angle` 是环绕语义（`from_steps` 和 1023 取掩码），
// 不存在超范围的角度，所以一条"校验"在那里只会是一句永远成立的空话。
//
// **"这个席位现在能不能操作"也不校验**：那由 sim 自己判
// （`Turn::accepts_from`，§4.1），而且它**不是拒绝条件** —— 轮不到的
// 意图照样进权威日志，否则录像和实际跑的不是同一串输入，而那种录像
// 放出来的哈希照样对。
func (r *LockstepRoom) Accept(seat int, payload []byte) wire.RejectReason {
	if !PadIsZero(payload) {
		return wire.RejectPadNotZero
	}
	f := DecodeInputFrame(payload)
	if f.Kind < intentMin || f.Kind > intentMax {
		return wire.RejectBadIntent
	}
	if f.Slot != 0 {
		// 席位归属是服务端的职责（§5.2）。写成"服务端覆盖掉客户端填的值"
		// 也能跑，但那样一个以为自己能冒充别人的客户端是**安静**地被
		// 忽略；写成必须为零，它是一次指名道姓的拒绝。
		return wire.RejectNotYourSeat
	}
	if uint32(f.Weapon) >= r.sizes.MaxWeapons {
		return wire.RejectBadIntent
	}

	target, ok := r.stamp(f.Tick)
	if !ok {
		return wire.RejectBadStamp
	}
	if uint32(len(r.log[target]))/InputFrameBytes >= simhost.MaxInputsPerTick {
		// 截断一个 tick 的输入会让两边的 sim 吃到不同的东西 —— 一次由
		// 服务端自己造成的不同步。响亮地拒绝。
		return wire.RejectFlooded
	}

	f.Tick, f.Slot = target, uint8(seat)
	buf := make([]byte, InputFrameBytes)
	f.Encode(buf)
	r.log[target] = append(r.log[target], buf...)
	r.pending = append(r.pending, buf...)
	return wire.RejectNone
}

// stamp 把客户端提议的 tick 变成权威 tick。
//
//	0        = 尽快 → cur + Delay
//	非零     = 预约。只有"还没被确认过"且"不太远"的 tick 可以预约。
//
// 下界用 `confirmedUpto` 而不是 `cur`：一旦 `Confirm{upto}` 发出去，
// "tick <= upto 的帧集合"就是一个已经许诺过的事实，再往里加一帧就是
// 服务端自己撕毁那个许诺 —— 而症状是客户端比服务端少吃一帧输入。
func (r *LockstepRoom) stamp(proposed uint32) (uint32, bool) {
	cur := r.tick
	if proposed == 0 {
		return cur + Delay, true
	}
	if int64(proposed) <= r.confirmedUpto {
		return 0, false
	}
	if proposed > cur+MaxSchedule {
		return 0, false
	}
	return proposed, true
}

// Step 推进一 tick。
//
// 顺序是**先确认、后推进**：`Confirm` 许诺的是"tick <= upto 的帧集合
// 已经终局"，而那个集合里包含为这一 tick 预约的帧。先推进的话，服务端
// 吃过的一帧要等到下一个窗口才告诉客户端 —— 一个 100 ms 的、只在
// 预约路径上出现的落后。
func (r *LockstepRoom) Step() ([]core.Outbound, error) {
	var outs []core.Outbound
	t := r.tick

	// 1. 窗口边界：广播确认。
	if t%ConfirmEvery == 0 {
		outs = append(outs, r.confirm(r.windowUpto(t)))
	}

	// 2. 这一 tick 的权威输入。按 tick 分桶，所以这里不排序 ——
	//    同一 tick 内的顺序就是到达顺序，而那是服务端定的序。
	frames := r.log[t]
	evs, err := r.in.Step(frames)
	if err != nil {
		return outs, err
	}
	r.tick = t + 1

	// 3. sim 自己记的 tick 必须和房间数的一致。
	//
	//    两条独立的通道：房间数的是"我 step 了几次"，sim 报的是"我走到
	//    哪了"。它们不一致意味着有一次 step 没发生或者发生了两次 ——
	//    一个没人会去怀疑的 bug，所以它必须有一条自己的闸。
	if st := r.in.SimTick(); st != r.tick {
		return outs, fmt.Errorf("worms: the room stepped %d ticks but sim says %d", r.tick, st)
	}

	// 4. 快照（rejoin 那道闸要的那几个确定的 tick）。
	if r.snapshotAt[r.tick] {
		outs = append(outs, core.Broadcast(wire.Frame{
			Channel: wire.ChanData, Type: wire.MsgSnapshot,
			Payload: EncodeSnapshot(r.tick, r.in.StateBytes()),
		}))
	}

	// 5. 事件。回合边界和收场**靠事件认，不靠宿主猜**。
	for _, e := range evs {
		switch e.Kind {
		case EvTurnEnded:
			outs = append(outs, r.turnHash(r.tick))
		case EvGameOver:
			// `param` 就是获胜队伍（-1 = 平局）。`BattleOutcome.Winner`
			// 直接来自事件 —— 宿主扫 `RenderView` 自己数的那天，"谁赢了"
			// 会有两个答案，而它们不一致的时候没有任何一次失败指向这件事
			// （§4.1）。
			r.over = true
			r.outcome = core.BattleOutcome{Tick: r.tick, Winner: e.Param}
		}
	}
	r.sweepClaims()

	// 6. 收场：最后一条 `Confirm` 必须许诺到最后一个 tick，而且必须把
	//    还压在手里的帧带出去，否则客户端永远差最后几 tick 没跑 ——
	//    而那表现为一个"差一点"的哈希，一条指向物理的诊断。
	last := r.over || (r.cfg.Ticks > 0 && r.tick >= r.cfg.Ticks)
	if last {
		r.outcome.Tick = r.tick
		r.outcome.Hash = r.in.Hash()
		if int64(r.tick)-1 > r.confirmedUpto || len(r.pending) > 0 {
			outs = append(outs, r.confirm(uint32(max(int64(r.tick)-1, r.confirmedUpto))))
		}
	}

	return outs, nil
}

// windowUpto 是 tick t 这个窗口能许诺到哪。
//
// `Ticks > 0` 时夹到 `Ticks-1`：客户端不知道这一局要跑多少 tick
// （`Welcome` 没带这个数），所以一个越过终点的 `upto` 会让它多跑几 tick
// 然后报一个"差一点"的哈希。另一条路是把 `Ticks` 写进 `Welcome` ——
// 那样客户端就有了第二份"这一局多长"的真相，而 §4.1 说派生数据只该
// 有一份实现。所以夹在服务端。
//
// `Ticks == 0`（跑到 `GameOver`）时没有已知终点，客户端靠**它自己的**
// 事件流认 `GameOver` 并停下。那不是一个额外的约定：它本来就必须这么做，
// 因为 `Bye` 是一条可能比最后一条 `Confirm` 先到的消息。
func (r *LockstepRoom) windowUpto(t uint32) uint32 {
	upto := t + Delay - 1
	if r.cfg.Ticks > 0 && upto > r.cfg.Ticks-1 {
		upto = r.cfg.Ticks - 1
	}
	return upto
}

// confirm 拼一条 `Confirm`，把 `pending` 交出去，并记一份给录像。
//
// **这是 `pending` 唯一的出口。** 写成"每个 tick 末尾把 pending 挪给
// 录像"的那天，六分之五的 tick 上新定下来的帧会进录像而**不进广播** ——
// 录像是对的，每个客户端都少吃了大部分输入，而症状是一个谁也对不上的
// 终局哈希。`RoomLogic.Recorded` 那句"和广播出去的是同一批"因此不是
// 一句叮嘱，它是这个函数的形状。
//
// 注意 `Confirm` 里的帧**可以带着超过 `upto` 的 tick**：`upto` 是一个
// 许可（"你可以跑到这"），帧是一批事实（"这些已经定下来了"）。预约
// 路径上这两者天然错开，而把帧按 `upto` 截断会让它们在下一个窗口里
// 重发 —— 一批重复的帧是一条比延迟坏得多的 bug。
func (r *LockstepRoom) confirm(upto uint32) core.Outbound {
	r.confirmedUpto = int64(upto)
	batch := r.pending
	r.pending = nil
	// 一次 `Step` 里可能确认两次（窗口边界 + 收场那一条），所以是追加
	// 而不是覆盖 —— 覆盖会让其中一批从录像里消失。
	r.recorded = append(r.recorded, batch...)
	return core.Broadcast(wire.Frame{
		Channel: wire.ChanData, Type: wire.MsgConfirm,
		Payload: EncodeConfirm(upto, batch),
	})
}

// turnHash 记下并广播一个回合边界的哈希，并判掉在等它的那些自报。
func (r *LockstepRoom) turnHash(tick uint32) core.Outbound {
	h, segs := r.in.Hash(), r.in.Segments()
	r.marks[tick] = turnMark{hash: h, segs: segs}
	if r.cfg.Verbose {
		r.logf("turn     tick=%-5d hash=%#016x", tick, h)
	}
	for _, c := range r.claims[tick] {
		r.judge(c.seat, tick, c.hash, c.segs)
	}
	delete(r.claims, tick)
	return core.Broadcast(wire.Frame{
		Channel: wire.ChanData, Type: wire.MsgTurnHash,
		Payload: EncodeHashReport(tick, h, segs),
	})
}

// sweepClaims 判掉那些服务端已经走过、却没有回合边界的自报。
//
// 它们是真分叉：客户端在那个 tick 上收到了 `TurnEnded`，服务端没有。
func (r *LockstepRoom) sweepClaims() {
	for tick, cs := range r.claims {
		if tick > r.tick {
			continue
		}
		for _, c := range cs {
			r.diverged++
			r.logf("room     %d: seat %d reported a turn boundary at tick %d, "+
				"but this host stepped past it without one",
				r.cfg.RoomID, c.seat, tick)
		}
		delete(r.claims, tick)
	}
}

// Recorded 见 `core.RoomLogic.Recorded`。
func (r *LockstepRoom) Recorded() []byte {
	b := r.recorded
	r.recorded = nil
	return b
}

// Tick 是已经 step 过的 tick 数。
func (r *LockstepRoom) Tick() uint32 { return r.tick }

// Outcome 这局结束了吗。
//
// 即使返回 false 也把 `Tick` 和 `Hash` 填上：`core` 在跑满 `Ticks` 的
// 那条路径上会拿一个 `ok == false` 的结果当最终结果用（那一局**没有**
// `GameOver`，它只是到点了 —— golden 那一局就是这样，1000 tick 时回合 8
// 还在进行中）。
func (r *LockstepRoom) Outcome() (core.BattleOutcome, bool) {
	if r.over {
		return r.outcome, true
	}
	return core.BattleOutcome{Tick: r.tick, Winner: -1, Hash: r.in.Hash()}, false
}

// Resume 是 §7.2 第五层：快照 + 快照之后的全部权威帧。
//
// 发的是**当前**的状态字节，不是客户端手里那个 tick 的 —— 服务端不留
// 历史快照（531 KB × 1000 tick 是个荒谬的数字），而"从现在开始"对一个
// 重连的客户端完全够用：它要的是回到同一条时间线上，不是补看错过的那一段。
//
// `haveTick` 只进日志，不参与决定发什么。它的用途是让一次失败能说出
// "它手里有 162，服务端在 171" —— 而那是诊断一次坏重连的第一句话。
func (r *LockstepRoom) Resume(seat int, haveTick uint32) ([]core.Outbound, error) {
	if !r.seatTaken[seat] {
		return nil, fmt.Errorf("worms: seat %d never joined, it cannot resume", seat)
	}
	outs := []core.Outbound{core.ToSeat(seat, wire.Frame{
		Channel: wire.ChanData, Type: wire.MsgSnapshot,
		Payload: EncodeSnapshot(r.tick, r.in.StateBytes()),
	})}

	// 快照之后的全部权威帧。它们已经被录过了（`Recorded`），所以这条
	// 路径不碰 `pending` —— 重连不该让录像里多出一批重复的帧。
	ticks := make([]uint32, 0, len(r.log))
	for t := range r.log {
		if t >= r.tick {
			ticks = append(ticks, t)
		}
	}
	slices.Sort(ticks)
	var frames []byte
	for _, t := range ticks {
		frames = append(frames, r.log[t]...)
	}
	upto := max(r.confirmedUpto, int64(r.tick)-1)
	outs = append(outs, core.ToSeat(seat, wire.Frame{
		Channel: wire.ChanData, Type: wire.MsgConfirm,
		Payload: EncodeConfirm(uint32(upto), frames),
	}))
	return outs, nil
}

// Report 收下一条客户端的哈希自报。
//
// 返回 false = 不一致。**不中断这一局**：一次分叉的全部诊断价值在于它
// 之后还发生了什么（下一个回合边界是同一个分段还是别的？分叉在扩散还是
// 停住了？）。中断掉的那天，每一次分叉的报告都只有一行。
//
// 一条**超前**的自报（客户端已经 step 到了服务端还没走到的 tick，见
// `claim`）先存着，返回 true —— 那不是"一致"，是"还不知道"。两者在这个
// 返回值上合流是刻意的：`core` 拿它只做一件事（打一行日志），而真正的
// 计数在 `diverged` 里，由 `judge` 和 `sweepClaims` 维护。
func (r *LockstepRoom) Report(seat int, payload []byte) bool {
	tick, hash, segs, err := DecodeHashReport(payload)
	if err != nil {
		r.logf("room     %d: seat %d sent a malformed hash report: %v",
			r.cfg.RoomID, seat, err)
		r.diverged++
		return false
	}
	if _, ok := r.marks[tick]; !ok {
		if tick > r.tick {
			r.claims[tick] = append(r.claims[tick], claim{seat: seat, hash: hash, segs: segs})
			return true
		}
		// 服务端已经走过那个 tick，而且那里没有回合边界。
		r.diverged++
		r.logf("room     %d: seat %d reported tick %d, which is not a turn boundary here",
			r.cfg.RoomID, seat, tick)
		return false
	}
	return r.judge(seat, tick, hash, segs)
}

// judge 比一条自报和服务端那份。
func (r *LockstepRoom) judge(seat int, tick uint32, hash uint64, segs []uint64) bool {
	r.judged[seat]++
	mark := r.marks[tick]
	if mark.hash == hash {
		return true
	}
	r.diverged++
	r.logf("room     %d: seat %d diverged at tick %d: %#016x != %#016x",
		r.cfg.RoomID, seat, tick, hash, mark.hash)
	r.logf("         %s", r.nameDivergence(mark.segs, segs))
	return false
}

// nameDivergence 说出**哪一段**不一样。
//
// §3.5b 的分段哈希就是为这一刻存在的：一句"总哈希不等"只能说明散了，
// 一句"terrain 不一样"直接指向写错的那一行。
func (r *LockstepRoom) nameDivergence(mine, theirs []uint64) string {
	if len(mine) != len(theirs) {
		return fmt.Sprintf("the report carries %d segments, this host has %d",
			len(theirs), len(mine))
	}
	var bad []string
	for i := range mine {
		if mine[i] != theirs[i] {
			bad = append(bad, fmt.Sprintf("%s %#016x vs %#016x",
				r.in.SegmentName(i), theirs[i], mine[i]))
		}
	}
	if len(bad) == 0 {
		// 总哈希不同但每一段都相同 ⇒ 有字节不属于任何分段。
		// 那是 `SEGMENT_BOUNDS` 漏了一块，比不同步本身更严重。
		return "the total hashes differ but every segment matches " +
			"— SEGMENT_BOUNDS misses bytes"
	}
	return fmt.Sprintf("diverged segments: %s", strings.Join(bad, "  "))
}

// Diverged 是到目前为止有几次哈希不一致。
//
// **收场时还没判掉的超前自报不计入。** 它们只可能落在最后一个 tick
// 之后：客户端被允许领先 `Delay-1` 个 tick（见 `claim`），所以它可能
// 在服务端收场之后还 step 了几 tick 并在那里看到一个回合边界。那不是
// 不确定性的证据，是两边停在了不同的地方 —— 把它记成红的会让
// `GameOver` 那条路径随机变红，而一条随机变红的闸等于没有闸。
// `Close` 会把它们打出来，所以它们也不是无声的。
//
// **少报的也不计入。** 一个从不自报的席位不是分叉：`bot-seat` 不自报，
// 算进来的话每一局 bot 对战都是红的。它是"这个席位没被验过"，由
// `Close` 按席位打出来（见 `UnderReported`）。
func (r *LockstepRoom) Diverged() int { return r.diverged }

// UnderReported 列出比该报的少自报了的席位（从小到大），以及该报的数。
//
// "该报的"是终局那个 tick **之前**的回合边界数。`GameOver` 和 `TurnEnded`
// 可以落在同一个 tick 上，而那一条自报要等客户端 step 过终局那个 tick 才会有 ——
// 那一步靠的是和 `Bye` 同一批发出的最后一条 `Confirm`，一个收到 `Bye` 就停的
// 客户端不会报它。把它算进来的话，一局恰好这样收场的对局会少报一个，而两边其实都对。
//
// 它在收场之后还有第二个用处：`core` 在 `Bye` 之后会再收一小会儿自报
// （`RoomHost.settleReports`），靠它知道"没有在线的席位还在少报"而提前结束。
func (r *LockstepRoom) UnderReported() (seats []int, expected int) {
	for tick := range r.marks {
		if tick < r.tick {
			expected++
		}
	}
	for seat, n := range r.judged {
		if n < expected {
			seats = append(seats, seat)
		}
	}
	return seats, expected
}

// Close 放掉这一局的 wazero 实例。
//
// 收场前先把自报的账打出来：谁比该报的少报了几个回合边界。`judge` 只数
// 报了的，所以一个从不自报的席位要到这里才留痕 —— 它照样打完、照样
// `diverged=0`，而服务端对它那一份 sim 的全部了解是零。
func (r *LockstepRoom) Close() error {
	for tick, cs := range r.claims {
		for _, c := range cs {
			r.logf("room     %d: seat %d reported tick %d, which is past the end "+
				"of this match (it ran %d tick(s) ahead)",
				r.cfg.RoomID, c.seat, tick, tick-r.tick)
		}
	}
	if seats, expected := r.UnderReported(); len(seats) > 0 {
		for _, seat := range seats {
			r.logf("room     %d: seat %d reported %d of %d turn boundaries",
				r.cfg.RoomID, seat, r.judged[seat], expected)
		}
	}
	return r.in.Close()
}

// 编译期断言：这个类型真的实现了那个接缝。
var _ core.RoomLogic = (*LockstepRoom)(nil)
