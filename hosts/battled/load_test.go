package main

// battled 报自己进程的 CPU 忙碌程度（千分比：所有核加起来有几分之几在忙），matchd 按负载挑房间开在谁那儿的时候看它。

import (
	"encoding/json"
	"net/http"
	"runtime"
	"sync"
	"testing"
	"time"
)

// 用假的 CPU 时钟和假的核数：数字都是算得出来的。
func TestCPULoadFollowsTheProcessCPU(t *testing.T) {
	var seconds float64
	now := time.Unix(1_700_000_000, 0)
	l := newCPULoad(8, func() (float64, time.Time) { return seconds, now })
	l.sample() // 第一下只是记起点
	steps := []struct {
		cpu  float64 // 这 1 秒里进程用了几秒 CPU
		want int     // 平滑之后的千分比
	}{
		{4, 500},  // 8 个核用了一半
		{0, 250},  // 空闲 1 秒：往 0 走一半
		{8, 625},  // 满载 1 秒：往 1000 走一半
		{40, 813}, // 超过满载（别的 goroutine 刚起来的那一下）按满载算：625 → 1000 的中点 812.5，四舍五入
	}
	for _, s := range steps {
		seconds += s.cpu
		now = now.Add(time.Second)
		if got := l.sample(); got != s.want {
			t.Fatalf("after %.0f cpu-seconds on 8 cores in 1s: got %d‰, want %d", s.cpu, got, s.want)
		}
	}
	if got := l.sample(); got != 813 {
		t.Fatalf("a sample with no time passed moved the load: got %d‰, want 813", got)
	}
}

// 真的量一次：runtime/metrics 的那个键存在，忙的时候数字大、闲下来数字往下走。
func TestCPULoadSeesABusyProcess(t *testing.T) {
	l := newCPULoad(runtime.NumCPU(), processCPUSeconds)
	l.sample()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
			}
		})
	}
	time.Sleep(1500 * time.Millisecond)
	busy := l.sample()
	close(stop)
	wg.Wait()
	if busy < 250 {
		t.Fatalf("burning every core for 1.5s read %d‰, want at least 250", busy)
	}
	for range 2 {
		time.Sleep(time.Second)
		l.sample()
	}
	if idle := int(l.millis.Load()); idle >= busy {
		t.Fatalf("2s idle later the load did not fall: busy %d‰, now %d‰", busy, idle)
	}
}

// `/v1/rooms` 多报一个 `load`：0–1000 的整数。
func TestRoomsReportTheLoad(t *testing.T) {
	b := newTestBattle(t)
	code, out := b.call(t, http.MethodGet, "/v1/rooms", "", true)
	if code != http.StatusOK {
		t.Fatalf("/v1/rooms gave %d %q", code, out)
	}
	var got struct {
		Rooms []uint64 `json:"rooms"`
		Load  *int     `json:"load"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("/v1/rooms answered %q: %v", out, err)
	}
	if got.Load == nil || *got.Load < 0 || *got.Load > 1000 {
		t.Fatalf("/v1/rooms answered %q, want a load in 0..1000", out)
	}
}
