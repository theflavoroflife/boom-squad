package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/worms"
)

// fakeOpen 记下每一次开房间，不拉任何进程。
type fakeOpen struct {
	mu    sync.Mutex
	rooms [][]uint64
}

func (f *fakeOpen) open(room uint64, seats []Seat) ([]Assignment, error) {
	accounts := make([]uint64, len(seats))
	for i, st := range seats {
		accounts[i] = st.Account
	}
	f.mu.Lock()
	f.rooms = append(f.rooms, accounts)
	f.mu.Unlock()
	out := make([]Assignment, len(accounts))
	for i, a := range accounts {
		if a != 0 {
			out[i] = Assignment{Addr: "test", Room: room, Seat: i}
		}
	}
	return out, nil
}

func (f *fakeOpen) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rooms)
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTest(fill time.Duration) (*Matcher, *fakeOpen, *clock) {
	f := &fakeOpen{}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	m := NewMatcher(2, fill, f.open)
	m.now = c.now
	return m, f, c
}

func recv(t *testing.T, w *waiter) result {
	t.Helper()
	select {
	case r := <-w.done:
		return r
	case <-time.After(2 * time.Second):
		t.Fatalf("account %d never got an assignment", w.account)
		return result{}
	}
}

func TestTwoPeopleMakeAMatch(t *testing.T) {
	m, f, _ := newTest(10 * time.Second)
	a, _ := m.Enqueue(11, nil)
	b, _ := m.Enqueue(12, nil)
	m.Tick()
	ra, rb := recv(t, a), recv(t, b)
	if ra.a.Seat != 0 || rb.a.Seat != 1 || ra.a.Room != rb.a.Room {
		t.Fatalf("got %+v and %+v, want seats 0 and 1 of one room", ra.a, rb.a)
	}
	if got := f.rooms[0]; got[0] != 11 || got[1] != 12 {
		t.Errorf("room opened with %v, want [11 12] (no bot)", got)
	}
}

// TestFillWaitsAndThenFills 断言两件事，而第一件和第二件一样重要：
// 等够之前**不许**填 —— 否则每一局都是人对 bot，而撮合器看起来在工作。
func TestFillWaitsAndThenFills(t *testing.T) {
	m, f, c := newTest(10 * time.Second)
	a, _ := m.Enqueue(21, nil)
	c.t = c.t.Add(9 * time.Second)
	m.Tick()
	if f.count() != 0 {
		t.Fatal("a bot was filled in before fill-after had passed")
	}
	c.t = c.t.Add(time.Second)
	m.Tick()
	r := recv(t, a)
	if r.a.Seat != 0 {
		t.Errorf("the person got seat %d, want 0", r.a.Seat)
	}
	if got := f.rooms[0]; got[0] != 21 || got[1] != 0 {
		t.Errorf("room opened with %v, want [21 0] (seat 1 is a bot)", got)
	}
}

func TestNoFillMeansWait(t *testing.T) {
	m, f, c := newTest(0)
	m.Enqueue(31, nil)
	c.t = c.t.Add(time.Hour)
	m.Tick()
	if f.count() != 0 {
		t.Error("fill-after 0 means never fill, but a room was opened")
	}
}

func TestDuplicateIsRefused(t *testing.T) {
	m, _, _ := newTest(10 * time.Second)
	if _, err := m.Enqueue(41, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Enqueue(41, nil); !errors.Is(err, ErrDuplicate) {
		t.Errorf("second enqueue of the same account gave %v, want ErrDuplicate", err)
	}
}

func TestLeaveTakesYouOut(t *testing.T) {
	m, f, _ := newTest(10 * time.Second)
	a, _ := m.Enqueue(51, nil)
	m.Leave(a)
	b, _ := m.Enqueue(52, nil)
	m.Tick()
	if f.count() != 0 {
		t.Fatal("a room was opened with someone who had left the queue")
	}
	c, _ := m.Enqueue(53, nil)
	m.Tick()
	if rb, rc := recv(t, b), recv(t, c); rb.a.Seat != 0 || rc.a.Seat != 1 {
		t.Errorf("got seats %d and %d, want 0 and 1", rb.a.Seat, rc.a.Seat)
	}
	// 走了的人可以重新排队：重复检查看的是队列，不是"见过这个账号"。
	if _, err := m.Enqueue(51, nil); err != nil {
		t.Errorf("an account that left could not queue again: %v", err)
	}
}

// 收场（`Stop`）：还在等的人拿到 ErrShuttingDown，新来的排不上，之后 Tick 不再开房。
func TestStopReleasesThePeopleStillWaiting(t *testing.T) {
	m, f, c := newTest(0) // 永远不填 bot：一个人等不到第二个人
	a, _ := m.Enqueue(61, nil)
	m.Tick()
	m.Stop()
	if r := recv(t, a); !errors.Is(r.err, ErrShuttingDown) {
		t.Fatalf("the person still waiting got %v, want ErrShuttingDown", r.err)
	}
	if _, err := m.Enqueue(62, nil); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("queueing after Stop gave %v, want ErrShuttingDown", err)
	}
	c.t = c.t.Add(time.Hour)
	m.Tick()
	if f.count() != 0 {
		t.Fatal("a room was opened after Stop")
	}
}

// 收场不许动已经被 `Take` 拿去开房的人：他们的房间正在开，分配照常送到。
func TestStopKeepsTheMatchesAlreadyOpening(t *testing.T) {
	gate := make(chan struct{})
	f := &fakeOpen{}
	m := NewMatcher(2, 0, func(room uint64, seats []Seat) ([]Assignment, error) {
		<-gate
		return f.open(room, seats)
	})
	a, _ := m.Enqueue(71, nil)
	b, _ := m.Enqueue(72, nil)
	m.Tick() // 两个人凑满了一局：Take 拿走了他们，开房卡在 gate 上
	m.Stop()
	select {
	case r := <-a.done:
		t.Fatalf("a person whose room was being opened was told %v", r.err)
	default:
	}
	close(gate)
	if ra, rb := recv(t, a), recv(t, b); ra.err != nil || rb.err != nil || ra.a.Seat != 0 || rb.a.Seat != 1 {
		t.Fatalf("got %+v and %+v, want seats 0 and 1 of the room that was opening", ra, rb)
	}
}

// 排队带上协议版本（`?sim=`，OVERVIEW §16.1 "匹配按 sim_version 分桶"）：说的不是这个宿主的版本就当场拒
// （426），不排到房间门口才被 `Reject(VersionSkew)`；不带 `?sim=` 的老客户端照旧放行，房间还会查一遍。
func TestAQueueThatSpeaksAnotherSimVersionIsRefusedAtOnce(t *testing.T) {
	m, _, _ := newTest(0)
	defer m.Stop()
	for _, c := range []struct {
		query string
		want  int
	}{
		{"account=1&sim=" + strconv.FormatUint(worms.SimVersion-1, 10), http.StatusUpgradeRequired},
		{"account=1&sim=abc", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		queue(w, httptest.NewRequest(http.MethodPost, "/v1/queue?"+c.query, nil), m, true, "")
		if w.Code != c.want {
			t.Errorf("?%s: got %d %q, want %d", c.query, w.Code, w.Body.String(), c.want)
		}
	}
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		queue(w, httptest.NewRequest(http.MethodPost, "/v1/queue?account=1&sim="+strconv.FormatUint(worms.SimVersion, 10), nil), m, true, "")
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		n := len(m.waiting)
		m.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a client that speaks this host's sim_version was not queued")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.Stop() // 它已经过了版本那道闸、在等凑局：收场让它拿到 503
	<-done
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("the right sim_version got %d %q, want to pass the version gate (503 from the shutdown)", w.Code, w.Body.String())
	}
}
