package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// 两个撮合器（两个 `Matcher`，就像两个进程）共用一条 Redis 里的队。
func newRedisPair(t *testing.T, fill time.Duration) (a, b *Matcher, f *fakeOpen, c *clock, rdb *redis.Client) {
	t.Helper()
	srv := miniredis.RunT(t)
	rdb = redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	f = &fakeOpen{}
	c = &clock{t: time.Unix(1_800_000_000, 0)}
	a, b = NewMatcher(2, fill, f.open), NewMatcher(2, fill, f.open)
	for _, m := range []*Matcher{a, b} {
		m.now = c.now
		if err := m.onRedis(rdb); err != nil {
			t.Fatal(err)
		}
	}
	return a, b, f, c, rdb
}

// spin 把几个撮合器各转几轮，中间留一点时间给开房的 goroutine：开房的那个把结果
// 发进流，等结果的那个人所在的撮合器下一轮从流里收。
func spin(ms ...*Matcher) {
	for i := 0; i < 40; i++ {
		for _, m := range ms {
			m.Tick()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestTwoMatchersShareOneQueue(t *testing.T) {
	a, b, f, _, _ := newRedisPair(t, 10*time.Second)
	var mu sync.Mutex
	var sessions [][]byte
	open := func(room uint64, seats []Seat) ([]Assignment, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range seats {
			sessions = append(sessions, s.Session)
		}
		return f.open(room, seats)
	}
	a.open, b.open = open, open
	wa, err := a.Enqueue(11, []byte{0x11})
	if err != nil {
		t.Fatal(err)
	}
	// 12 没有会话（-dev 模式）：过一遍 Redis 回来还得是 nil，不是空的 []byte ——
	// 开房的那个看的是"有没有会话"，不是"会话长不长"。
	wb, err := b.Enqueue(12, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 两个人各排在一个撮合器上；b 看到的是两个人，凑成了一局，a 的那个人的结果
	// 经流回到 a。
	spin(a, b)
	ra, rb := recv(t, wa), recv(t, wb)
	if ra.a.Room != rb.a.Room || ra.a.Seat != 0 || rb.a.Seat != 1 {
		t.Fatalf("got %+v and %+v, want seats 0 and 1 of one room", ra.a, rb.a)
	}
	if got := f.rooms[0]; got[0] != 11 || got[1] != 12 {
		t.Errorf("room opened with %v, want [11 12]", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sessions) != 2 || len(sessions[0]) != 1 || sessions[0][0] != 0x11 || sessions[1] != nil {
		t.Errorf("the room saw sessions %x (%#v), want [0x11] and nil — what each matcher was given", sessions, sessions)
	}
}

func TestADuplicateOnAnotherMatcherIsRefused(t *testing.T) {
	a, b, _, _, _ := newRedisPair(t, 10*time.Second)
	if _, err := a.Enqueue(41, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Enqueue(41, nil); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("the same account queued on another matcher gave %v, want ErrDuplicate", err)
	}
}

func TestLeavingOnOneMatcherTakesYouOutOfTheSharedQueue(t *testing.T) {
	a, b, f, _, _ := newRedisPair(t, 10*time.Second)
	wa, _ := a.Enqueue(51, nil)
	a.Leave(wa)
	b.Enqueue(52, nil)
	spin(a, b)
	if f.count() != 0 {
		t.Fatal("a room was opened with someone who had left the queue")
	}
	// 走了的人可以重新排队。
	if _, err := b.Enqueue(51, nil); err != nil {
		t.Fatalf("an account that left could not queue again: %v", err)
	}
	spin(a, b)
	waitFor(t, "one room", func() bool { return f.count() == 1 })
}

// 共用的队也遵守 fill-after：等够之前不填 bot。
func TestNoFillBeforeFillAfterOnASharedQueue(t *testing.T) {
	a, b, f, c, _ := newRedisPair(t, 10*time.Second)
	a.Enqueue(62, nil)
	c.t = c.t.Add(9 * time.Second)
	b.Tick()
	spin(a, b)
	if f.count() != 0 {
		t.Fatal("a bot was filled in before fill-after had passed")
	}
	c.t = c.t.Add(2 * time.Second)
	b.Tick()
	waitFor(t, "a room for account 62", func() bool { return f.count() == 1 })
	if got := f.rooms[0]; got[0] != 62 {
		t.Fatalf("room opened with %v, want account 62 in seat 0", got)
	}
}

// 撮合器重启不丢队列：新起来的那个看到的是"谁还在等、从什么时候开始等"。
func TestANewMatcherSeesWhoWasAlreadyWaiting(t *testing.T) {
	a, _, f, c, rdb := newRedisPair(t, 10*time.Second)
	if _, err := a.Enqueue(61, nil); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(11 * time.Second)
	// "重启"：a 不再转，另一个撮合器接手同一条队。
	reborn := NewMatcher(2, 10*time.Second, f.open)
	reborn.now = c.now
	if err := reborn.onRedis(rdb); err != nil {
		t.Fatal(err)
	}
	reborn.Tick()
	waitFor(t, "a room for account 61", func() bool { return f.count() == 1 })
	if got := f.rooms[0]; got[0] != 61 || got[1] != 0 {
		t.Fatalf("room opened with %v, want [61 0] (it had waited long enough, the rest is bots)", got)
	}
}

func TestRoomNumbersAreUniqueAcrossMatchers(t *testing.T) {
	a, b, f, _, _ := newRedisPair(t, 10*time.Second)
	var waiters []*waiter
	for i, m := range []*Matcher{a, b} {
		for j := 0; j < 2; j++ {
			w, err := m.Enqueue(uint64(71+2*i+j), nil)
			if err != nil {
				t.Fatal(err)
			}
			waiters = append(waiters, w)
		}
	}
	spin(a, b)
	if f.count() != 2 {
		t.Fatalf("%d rooms opened, want 2", f.count())
	}
	// 两个房间、四个席位：同一个房间的两个人拿到同一个号，另一间是另一个号。
	seen := map[uint64]int{}
	for _, w := range waiters {
		r := recv(t, w)
		seen[r.a.Room]++
	}
	if len(seen) != 2 {
		t.Fatalf("%d distinct room numbers, want 2", len(seen))
	}
	for room, n := range seen {
		if n != 2 {
			t.Fatalf("room %d was handed to %d people, want 2", room, n)
		}
	}
}

// 两个撮合器同时动手，每个人只会被凑进一局，没人被扣在队里。
func TestTwoMatchersTakingAtOnceGiveEachPersonOneSeat(t *testing.T) {
	a, b, f, _, _ := newRedisPair(t, 10*time.Second)
	var waiters []*waiter
	for i, m := range []*Matcher{a, b} {
		for j := 0; j < 2; j++ {
			w, err := m.Enqueue(uint64(81+2*i+j), nil)
			if err != nil {
				t.Fatal(err)
			}
			waiters = append(waiters, w)
		}
	}
	for i := 0; i < 4; i++ {
		var wg sync.WaitGroup
		for _, m := range []*Matcher{a, b} {
			wg.Add(1)
			go func(m *Matcher) { defer wg.Done(); m.Tick() }(m)
		}
		wg.Wait()
	}
	spin(a, b)
	if f.count() != 2 {
		t.Fatalf("%d rooms opened, want 2", f.count())
	}
	seen := map[uint64]bool{}
	for _, room := range f.rooms {
		for _, account := range room {
			if seen[account] {
				t.Fatalf("account %d was put in two rooms: %v", account, f.rooms)
			}
			seen[account] = true
		}
	}
	if len(seen) != 4 {
		t.Fatalf("%d people seated, want 4: %v", len(seen), f.rooms)
	}
	for _, w := range waiters {
		recv(t, w)
	}
	if n, err := a.line.(*redisLine).rdb.ZCard(t.Context(), queueKey).Result(); err != nil || n != 0 {
		t.Fatalf("%d people (err %v) are stuck in the queue, want 0", n, err)
	}
}

// refusingLine 是一条写不进去的队（Redis 连不上的时候就是这样）。
type refusingLine struct{ memLine }

func (l *refusingLine) Join(entry) error {
	return errors.New("dial tcp 127.0.0.1:6379: connection refused")
}

// 排队本身失败了要回 503，不是让 handler 崩掉。
func TestAQueueThatCannotBeWrittenAnswers503(t *testing.T) {
	m := NewMatcher(2, 0, nil)
	m.line = &refusingLine{}
	r := httptest.NewRequest(http.MethodPost, "/v1/queue?account=5", nil)
	w := httptest.NewRecorder()
	queue(w, r, m, true, "")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d %q, want 503", w.Code, w.Body)
	}
}
