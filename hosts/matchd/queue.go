package main

import (
	"errors"
	"sync"
	"time"
)

// Assignment 是交给一个排队者的东西：去哪、哪个房间、哪个席位、拿什么票。
type Assignment struct {
	Addr   string
	Room   uint64
	Seat   int
	Ticket []byte
}

// OpenFunc 开一个房间。`accounts[i]` 是席位 i 上的人，0 = 这个席位填 bot。
// 返回值的下标和 `accounts` 对齐（bot 席位那一格是零值）。
//
// 它慢（拉进程、等端口、要票），所以 Matcher **不持锁**调它。
type OpenFunc func(room uint64, accounts []uint64) ([]Assignment, error)

// ErrDuplicate 是同一个账号排第二次队。
//
// 一个账号一个席位：放它排两次的话，同一个人可能坐进同一局的两个席位，
// 自己和自己打 —— 而 gate 会给两个席位都签票，房间没有任何理由拒绝。
var ErrDuplicate = errors.New("this account is already in the queue")

type waiter struct {
	account uint64
	since   time.Time
	done    chan result // 容量 1：投递方不等接收方
}

type result struct {
	a   Assignment
	err error
}

// Matcher 是撮合的全部策略：凑满一局，或者等够了就用 bot 填。
//
// 它没有 MMR、没有组队、没有模式 —— 先有能凑一局的东西（这一刀刻意
// 不做的那张表）。
type Matcher struct {
	seats     int
	fillAfter time.Duration // 0 = 永远不填 bot
	open      OpenFunc
	now       func() time.Time

	mu       sync.Mutex
	queue    []*waiter
	nextRoom uint64
}

func NewMatcher(seats int, fillAfter time.Duration, open OpenFunc) *Matcher {
	return &Matcher{seats: seats, fillAfter: fillAfter, open: open, now: time.Now, nextRoom: 1}
}

// Enqueue 排队。返回的 waiter 上会来**恰好一个**结果。
func (m *Matcher) Enqueue(account uint64) (*waiter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.queue {
		if w.account == account {
			return nil, ErrDuplicate
		}
	}
	w := &waiter{account: account, since: m.now(), done: make(chan result, 1)}
	m.queue = append(m.queue, w)
	return w, nil
}

// Leave 把一个还在排队的人拿出来（客户端断开了）。已经被凑进一局的人
// 拿不出来 —— 那一局已经在开了，他的席位会空着，由房间自己的
// `ReadyTimeout` 收场。
func (m *Matcher) Leave(w *waiter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, q := range m.queue {
		if q == w {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			return
		}
	}
}

// Tick 做一轮撮合：能凑满的先凑满；凑不满的话，排在最前的那个人等够了
// `fillAfter` 就开一局，剩下的席位给 bot。周期性地调（`main` 里 100 ms 一次）。
func (m *Matcher) Tick() {
	for {
		room, group := m.take()
		if group == nil {
			return
		}
		go m.start(room, group)
	}
}

// take 在锁里决定下一局是谁，不开房间。
func (m *Matcher) take() (uint64, []*waiter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	switch {
	case len(m.queue) >= m.seats:
		n = m.seats
	case len(m.queue) > 0 && m.fillAfter > 0 && m.now().Sub(m.queue[0].since) >= m.fillAfter:
		n = len(m.queue)
	default:
		return 0, nil
	}
	group := append([]*waiter(nil), m.queue[:n]...)
	m.queue = m.queue[n:]
	room := m.nextRoom
	m.nextRoom++
	return room, group
}

func (m *Matcher) start(room uint64, group []*waiter) {
	accounts := make([]uint64, m.seats) // 排队的人按先后坐 0、1、…，其余是 bot
	for i, w := range group {
		accounts[i] = w.account
	}
	as, err := m.open(room, accounts)
	for i, w := range group {
		if err != nil {
			w.done <- result{err: err}
			continue
		}
		w.done <- result{a: as[i]}
	}
}
