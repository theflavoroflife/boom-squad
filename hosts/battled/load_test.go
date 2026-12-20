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
	l := newCPULoad(8, func() (float64, time.Time) { return seconds, now }, nil)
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

// 整机有数的时候以整机为准：battled 自己一个 CPU 秒都没花，可是同机的 roomd 把 8 个核里的 6 个吃满了 ——
// 量到的要是 750‰，不是进程自己的 0‰。整机的数不动（没走过）或者读不到的那一下，才退回进程的数。
func TestCPULoadPrefersTheWholeMachine(t *testing.T) {
	var seconds float64
	now := time.Unix(1_700_000_000, 0)
	var busy, total float64
	sysOK := true
	l := newCPULoad(8, func() (float64, time.Time) { return seconds, now },
		func() (float64, float64, bool) { return busy, total, sysOK })
	l.sample()       // 第一下只是记起点
	total += 8 * 100 // 整机：8 个核 × 100 秒
	busy += 6 * 100  // 其中 6 个核一直在忙
	now = now.Add(time.Second)
	if got := l.sample(); got != 750 {
		t.Fatalf("6 of 8 cores busy on the machine, the process idle: got %d‰, want 750", got)
	}
	seconds += 8 // 进程满载 1 秒；整机没有新数（total 没动）→ 用进程的数
	now = now.Add(time.Second)
	if got := l.sample(); got != 875 {
		t.Fatalf("the machine reported nothing new: got %d‰, want 875 (halfway from 750 to the process's 1000)", got)
	}
	sysOK = false // 整机读不到：还是用进程的数（进程又满载了 1 秒）
	seconds += 8
	now = now.Add(time.Second)
	if got := l.sample(); got != 938 {
		t.Fatalf("the machine unreadable: got %d‰, want 938 (halfway from 875 to 1000)", got)
	}
	sysOK = true // 整机回来了：数和上次能读到的那份一样（没走过），还是用进程的数（进程又满载了 1 秒）
	seconds += 8
	now = now.Add(time.Second)
	if got := l.sample(); got != 969 {
		t.Fatalf("the machine back: got %d‰, want 969 (halfway from 938 to 1000)", got)
	}
	total += 8 * 100
	busy += 0 // 整机空了 100 秒
	now = now.Add(time.Second)
	if got := l.sample(); got != 484 {
		t.Fatalf("the machine went idle: got %d‰, want 484 (halfway from 969 to 0)", got)
	}
}

// 真的读一次整机的 CPU 时间（Windows / Linux；别的平台跳过）：把自己所有的核烧起来之后，忙的份额要大。
func TestSystemCPUSeesABusyMachine(t *testing.T) {
	b0, t0, ok := systemCPU()
	if !ok {
		t.Skip("no whole-machine CPU counter on this platform")
	}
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
	b1, t1, ok := systemCPU()
	close(stop)
	wg.Wait()
	if !ok || t1 <= t0 {
		t.Fatalf("whole-machine CPU times did not advance: (%.0f, %.0f) → (%.0f, %.0f), ok=%v", b0, t0, b1, t1, ok)
	}
	busy := (b1 - b0) / (t1 - t0)
	if busy < 0.25 {
		t.Fatalf("burning every core for 1.5s: the machine was %.0f%% busy, want at least 25%%", busy*100)
	}
}

// Linux 的 /proc/stat 第一行：user nice system irq softirq steal 算忙，idle iowait 算闲；guest 两列已经算在 user / nice 里，不再加。
func TestParseProcStat(t *testing.T) {
	busy, total, ok := parseProcStat("cpu  100 0 100 700 50 10 20 20 30 0\ncpu0 50 0 50 350 25 5 10 10 0 0\n")
	if !ok || busy != 250 || total != 1000 {
		t.Fatalf("parseProcStat gave (%.0f, %.0f, %v), want (250, 1000, true)", busy, total, ok)
	}
	for _, bad := range []string{"", "procs_running 1\ncpu 1 1 1 1 1\n", "cpu 1 1 1 1\n", "cpu x 1 1 1 1"} {
		if _, _, ok := parseProcStat(bad); ok {
			t.Errorf("parseProcStat(%q) said ok", bad)
		}
	}
}

// 真的量一次进程的 CPU 时间：把所有的核烧起来数字大、闲下来数字往下走（不给整机的数，只看进程）。
func TestCPULoadSeesABusyProcess(t *testing.T) {
	l := newCPULoad(runtime.NumCPU(), processCPUSeconds, nil)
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
