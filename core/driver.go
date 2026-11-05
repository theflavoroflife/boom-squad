package core

import (
	"context"
	"time"
)

// TickDriver 决定"什么时候 step 一次"。
//
// 它只回答这一个问题。它不 step、不知道 step 是什么，也拿不到房间状态
// —— 于是"时钟"和"模拟"这两件事不可能互相渗透。
type TickDriver interface {
	Name() string
	// Next 阻塞到下一次该 step 的时刻。返回 false = ctx 结束了。
	Next(ctx context.Context) bool
	// Behind 是到目前为止落后了多少 tick（诊断用）。
	//
	// 这个数不是统计口味的东西：它一直涨就意味着这台机器喂不动这个
	// 房间数，而那是扩容信号唯一的来源（§7.3）。
	Behind() int
}

// LockstepDriver 是 60 Hz 的**截止时间**循环。
//
// ## 为什么不是 time.Ticker
//
// `Ticker` 的周期是"上一次触发之后再过 16.666 ms"，所以每一次处理耗时
// 都会**累积**成漂移 —— 一个房间跑十五分钟会慢出好几百 tick，而所有
// 客户端的 `Confirm` 都跟着慢。这里的 `next` 是绝对时刻的累加，处理慢了
// 下一次就等得短一点，漂移不累积。
//
// ## 落后的时候不追
//
// 真落后了（`next` 已经是过去），这里**立刻**返回，不 sleep，但也不
// 一次补上好几 tick —— 补帧会让一次 GC 停顿变成一次"所有人同时卡一下
// 然后世界瞬移"。落后的量记在 `Behind()` 里，让它成为一个可观测的数，
// 而不是一个被悄悄吸收掉的现象。
type LockstepDriver struct {
	period time.Duration
	next   time.Time
	behind int
	timer  *time.Timer
}

// NewLockstepDriver 建一个 hz Hz 的驱动。
//
// `hz <= 0` = **不限速**：有多快跑多快。这条路径是给那些不含真实时序的
// 闸用的（录像回放、尺寸比对）—— 但它**不适合**任何要在半局中途发意图
// 的闸，因为不限速下服务端一毫秒能跑几百 tick，一条真实到达的消息
// 永远赶不上它要预约的那个 tick。闸脚本里哪一条用哪个，见
// `scripts/roomd-gates.sh`。
func NewLockstepDriver(hz int) *LockstepDriver {
	d := &LockstepDriver{}
	if hz > 0 {
		d.period = time.Second / time.Duration(hz)
	}
	return d
}

func (d *LockstepDriver) Name() string {
	if d.period == 0 {
		return "lockstep(unthrottled)"
	}
	return "lockstep(" + d.period.String() + ")"
}

func (d *LockstepDriver) Behind() int { return d.behind }

func (d *LockstepDriver) Next(ctx context.Context) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	if d.period == 0 {
		return true
	}
	now := time.Now()
	if d.next.IsZero() {
		d.next = now
	}
	d.next = d.next.Add(d.period)
	wait := d.next.Sub(now)
	if wait <= 0 {
		// 落后了。记下来，立刻返回，不追帧（见类型注释）。
		d.behind += int(-wait/d.period) + 1
		return true
	}
	if d.timer == nil {
		d.timer = time.NewTimer(wait)
	} else {
		d.timer.Reset(wait)
	}
	select {
	case <-d.timer.C:
		return true
	case <-ctx.Done():
		if !d.timer.Stop() {
			<-d.timer.C
		}
		return false
	}
}

// FixedRateDriver 是 §18.6 列的第二种时钟：固定步长但不要求全员确认
// （实时动作游戏）。
//
// **刻意只有一行。** §18.6 的原话是「接口定义现在写，实现等第二个游戏
// 再写」，而一个似是而非的实现比一个 panic 坏得多：它会被人当成能用的
// 东西接上去，然后在一个完全不同的地方暴露。
func FixedRateDriver() TickDriver {
	panic("core: FixedRateDriver is not implemented — it waits for the second game (§18.6)")
}

// EventDriver 是第三种：没有固定时钟，有事件才推进（纯回合制、异步对局）。
// 同上，刻意只有一行。
func EventDriver() TickDriver {
	panic("core: EventDriver is not implemented — it waits for the second game (§18.6)")
}
