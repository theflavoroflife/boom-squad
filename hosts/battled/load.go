package main

// cpuLoad 是这台机器的 CPU 忙碌程度：所有核加起来有几分之几在忙（千分比，0–1000）。
// matchd 按负载挑房间开在谁那儿的时候看它（`GET /v1/rooms` 的 `load`）。
//
// 整机有数（Windows / Linux，syscpu_*.go）的时候看整机：房间和本机拉起的 bot 跑在别的进程（roomd）里，
// 只看 battled 自己的进程会把自己当成闲的。整机没有数（别的平台）或者那一下读不到的时候退回自己进程的 CPU
// （processcpu_*.go；runtime/metrics 的 /cpu/classes/* 在 Windows 上一直是 0）。
// gRPC 的 `ListRooms` 还没有这个字段（改 proto 要 protoc，这台机器上没有），走 gRPC 的 battle 在 matchd 那边算"没报"。

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type cpuLoad struct {
	cores int
	cpu   func() (float64, time.Time)           // 进程到此刻用掉的 CPU 秒数，和此刻
	sys   func() (busy, total float64, ok bool) // 整机到此刻忙了几个 CPU 秒、一共有几个 CPU 秒；nil = 没有

	mu        sync.Mutex
	lastCPU   float64
	lastAt    time.Time
	lastBusy  float64
	lastTotal float64
	haveSys   bool    // 整机的数记过一份可比的
	measured  bool    // 量到过一次真的（两次取样之间时间走过）
	smoothed  float64 // 平滑后的忙碌程度，0–1

	millis atomic.Int64 // 给外面读的千分比
}

// newCPULoad 量 `cores` 个核的机器；`cpu` / `sys` 在测试里换成假的（`sys` 可以是 nil）。
func newCPULoad(cores int, cpu func() (float64, time.Time), sys func() (float64, float64, bool)) *cpuLoad {
	return &cpuLoad{cores: cores, cpu: cpu, sys: sys}
}

// sample 量一下：和上一次比，这段时间里平均几分之几的核在忙。第一下只记起点（回 0），第二下直接记下
// 量到的数，之后每次往新的数走一半（1 秒一次 → 约两秒的视野）。时间没走（两次量在同一刻）就原样回上次的数。
func (c *cpuLoad) sample() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	cpu, at := c.cpu()
	if c.lastAt.IsZero() || !at.After(c.lastAt) {
		c.lastCPU, c.lastAt = cpu, at
		c.baselineSystem()
		return c.publish()
	}
	busy := (cpu - c.lastCPU) / at.Sub(c.lastAt).Seconds() / float64(c.cores)
	busy = c.systemBusy(busy)
	busy = math.Min(math.Max(busy, 0), 1)
	c.lastCPU, c.lastAt = cpu, at
	if c.measured {
		c.smoothed += 0.5 * (busy - c.smoothed)
	} else {
		c.smoothed, c.measured = busy, true
	}
	return c.publish()
}

// systemBusy 在整机有数的时候用整机的忙碌程度换掉 `busy`（进程的）：和上一份整机的数比。
// 整机读不到、或者总数和上一份一样（没走过）就原样回进程的数。
func (c *cpuLoad) systemBusy(busy float64) float64 {
	if c.sys == nil {
		return busy
	}
	b, t, ok := c.sys()
	if !ok {
		return busy
	}
	if c.haveSys && t > c.lastTotal {
		busy = (b - c.lastBusy) / (t - c.lastTotal)
	}
	c.lastBusy, c.lastTotal, c.haveSys = b, t, true
	return busy
}

// baselineSystem 只记整机的起点，不算。
func (c *cpuLoad) baselineSystem() {
	if c.sys == nil {
		return
	}
	if b, t, ok := c.sys(); ok {
		c.lastBusy, c.lastTotal, c.haveSys = b, t, true
	}
}

func (c *cpuLoad) publish() int {
	n := int(c.smoothed*1000 + 0.5)
	c.millis.Store(int64(n))
	return n
}

// run 每秒量一次，直到 ctx 结束。
func (c *cpuLoad) run(ctx context.Context) {
	c.sample()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.sample()
		}
	}
}
