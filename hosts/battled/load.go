package main

// cpuLoad 是 battled 自己进程的 CPU 忙碌程度：所有核加起来有几分之几在忙（千分比，0–1000）。
// matchd 按负载挑房间开在谁那儿的时候看它（`GET /v1/rooms` 的 `load`）。
//
// 只看自己进程：房间和本机拉起的 bot 用的 CPU 正是 battled 自己花的；这台机器上别的进程的忙碌不在这儿。
// 进程的 CPU 时间问操作系统要（processcpu_*.go）：runtime/metrics 的 /cpu/classes/* 在 Windows 上一直是 0。gRPC 的 `ListRooms` 还没有这个字段（改 proto 要 protoc，
// 这台机器上没有），走 gRPC 的 battle 在 matchd 那边算"没报"。

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type cpuLoad struct {
	cores int
	cpu   func() (float64, time.Time) // 进程到此刻用掉的 CPU 秒数，和此刻

	mu       sync.Mutex
	lastCPU  float64
	lastAt   time.Time
	measured bool    // 量到过一次真的（两次取样之间时间走过）
	smoothed float64 // 平滑后的忙碌程度，0–1

	millis atomic.Int64 // 给外面读的千分比
}

// newCPULoad 量 `cores` 个核的进程；`cpu` 在测试里换成假的时钟。
func newCPULoad(cores int, cpu func() (float64, time.Time)) *cpuLoad {
	return &cpuLoad{cores: cores, cpu: cpu}
}

// sample 量一下：和上一次比，这段时间里平均几分之几的核在忙。第一下只记起点（回 0），第二下直接记下
// 量到的数，之后每次往新的数走一半（1 秒一次 → 约两秒的视野）。时间没走（两次量在同一刻）就原样回上次的数。
func (c *cpuLoad) sample() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	cpu, at := c.cpu()
	if c.lastAt.IsZero() || !at.After(c.lastAt) {
		c.lastCPU, c.lastAt = cpu, at
		return c.publish()
	}
	busy := (cpu - c.lastCPU) / at.Sub(c.lastAt).Seconds() / float64(c.cores)
	busy = math.Min(math.Max(busy, 0), 1)
	c.lastCPU, c.lastAt = cpu, at
	if c.measured {
		c.smoothed += 0.5 * (busy - c.smoothed)
	} else {
		c.smoothed, c.measured = busy, true
	}
	return c.publish()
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
