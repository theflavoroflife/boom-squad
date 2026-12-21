package main

import (
	"errors"
	"math"
	"sort"
	"sync"
	"time"
)

// Assignment 是交给一个排队者的东西：去哪、哪个房间、哪个席位、拿什么票。
type Assignment struct {
	Addr   string
	Room   uint64
	Seat   int
	Ticket []byte
	// Battle 是这一局的对局号：客户端拿它向 apid 换名册（`GET /v1/battle/roster`，带自己的会话）——
	// 对手是谁、戴着什么。对局号本来就是录像和结算用的那一个。
	Battle string
}

// Seat 是一局里一个席位上的人。`Account == 0` = 这个席位填 bot。
//
// `Session` 是这个人的会话（账号模式）：matchd **转交**它去向 gated 要这个人
// 的票，自己不持有任何能替真人签票的凭据。`-dev` 模式下它是 nil。
type Seat struct {
	Account uint64
	Session []byte
}

// OpenFunc 开一个房间。`seats[i]` 是席位 i 上的人。
// 返回值的下标和 `seats` 对齐（bot 席位那一格是零值）。
//
// 它慢（拉进程、等端口、要票），所以 Matcher **不持锁**调它。
type OpenFunc func(room uint64, seats []Seat) ([]Assignment, error)

// ErrDuplicate 是同一个账号排第二次队。
//
// 一个账号一个席位：放它排两次的话，同一个人可能坐进同一局的两个席位，
// 自己和自己打 —— 而 gate 会给两个席位都签票，房间没有任何理由拒绝。
var ErrDuplicate = errors.New("this account is already in the queue")

// entry 是排队里的一个人：从什么时候开始等、他的等级分（0 = 不知道：`-dev` 模式、或者 apid 没答上来 ——
// 不知道的人和谁都合得来，见 `pick`）。
type entry struct {
	account uint64
	session []byte
	since   time.Time
	mmr     int
}

// RatingFunc 给出一个排队者的等级分（matchd 问的是 apid 的 `GET /v1/profile`，带这个人的会话）。
type RatingFunc func(account uint64, session []byte) (int, error)

// mmrPolicy 是配对窗口的两个数（`-mmr-window` / `-mmr-widen`）：等级分差在窗口里的两个人才算同伴，窗口随排在
// 最前面的那个人等的时间变宽 —— 等得越久越愿意将就。`DefaultMMR` 是占位值，没按真人数过。
type mmrPolicy struct {
	window    int // 一开始允许的等级分差
	perSecond int // 每等一秒再放宽多少
}

var DefaultMMR = mmrPolicy{window: 200, perSecond: 100}

// at 是等了这么久之后允许的差。
func (p mmrPolicy) at(waited time.Duration) int {
	return p.window + p.perSecond*int(waited/time.Second)
}

type result struct {
	a   Assignment
	err error
}

type waiter struct {
	account uint64
	mmr     int         // 排队时问到的等级分（0 = 不知道）：只是给日志看的
	done    chan result // 容量 1：投递方不等接收方
	taken   bool        // 已经被 `Take` 拿去开房：收场时不给他 503，他的结果照常送来
}

// line 是排队的那条队。进程里是一个切片（`memLine`）；多个撮合器共用一条队的
// 时候是 Redis 里的一个有序集合（`redisLine`，redisqueue.go）—— 谁排在哪、从什么
// 时候开始等、下一个房间号是几，都放在队里，不放在某一个撮合器的内存里。
type line interface {
	// Join 排到队尾。已经在队里（任何一个撮合器收到的）回 `ErrDuplicate`。
	Join(e entry) error
	// Leave 把一个还在队里的人拿出来。
	Leave(account uint64) error
	// Take 决定下一局是谁、把他们从队里拿走、给一个房间号；没人能凑就回空的。
	// 挑人的策略是 `pick`，`mmr` 是它的窗口。
	Take(seats int, fillAfter time.Duration, now time.Time, mmr mmrPolicy) (room uint64, group []entry, err error)
}

// mailbox 是"你被分到哪了"怎么送到**别的进程**里排队的人手里。进程内的撮合器
// 没有它（mailbox 为 nil）：结果直接塞进等结果的那个通道。共用一条队的撮合器
// 把结果写进一条流，排队的人所在的那个撮合器从流里收 —— 开房的和等结果的
// 可能不是同一个进程。
type mailbox interface {
	Send(account uint64, r result) error
	Receive() ([]delivery, error)
}

type delivery struct {
	account uint64
	r       result
}

// Matcher 是撮合的全部策略：凑满一局（等级分相近的优先，见 `pick`），或者等够了就用 bot 填。
//
// 它没有组队、没有模式 —— 先有能凑一局的东西（这一刀刻意
// 不做的那张表）。
type Matcher struct {
	seats     int
	fillAfter time.Duration // 0 = 永远不填 bot
	open      OpenFunc
	now       func() time.Time
	logf      func(string, ...any)
	line      line
	mail      mailbox
	rating    RatingFunc // nil = 不问，谁的等级分都不知道
	mmr       mmrPolicy  // 配对窗口（-mmr-window / -mmr-widen）

	mu       sync.Mutex
	stopping bool               // 收场开始了（`Stop`）：不再凑新的局、不再收排队的人
	waiting  map[uint64]*waiter // 这个进程里还在等结果的人
}

func NewMatcher(seats int, fillAfter time.Duration, open OpenFunc) *Matcher {
	return &Matcher{seats: seats, fillAfter: fillAfter, open: open, now: time.Now, mmr: DefaultMMR,
		logf: func(string, ...any) {}, line: &memLine{nextRoom: 1}, waiting: map[uint64]*waiter{}}
}

// Stop 是收场的第一步：不再凑新的局；在这个进程里等结果、还没被 `Take` 拿去开房的人各拿到
// 一个 `ErrShuttingDown`，也从队里拿出来（共用一条队的时候别的撮合器不会再把他们凑进去）。
// 已经被拿去开房的人不在此列：他们的结果照常送来。
func (m *Matcher) Stop() {
	m.mu.Lock()
	m.stopping = true
	var release []*waiter
	for account, w := range m.waiting {
		if w.taken {
			continue
		}
		release = append(release, w)
		delete(m.waiting, account)
	}
	m.mu.Unlock()
	for _, w := range release {
		if err := m.line.Leave(w.account); err != nil {
			m.logf("queue    account %d: cannot drop it from the queue: %v", w.account, err)
		}
		w.done <- result{err: ErrShuttingDown}
	}
}

// Enqueue 排队。返回的 waiter 上会来**恰好一个**结果。`session` 见 `Seat`。
//
// 排队的人的等级分在这时问一次（不持锁：那是一次 HTTP）。问不到不是不能玩 —— 按不知道处理，
// 他和谁都合得来。
func (m *Matcher) Enqueue(account uint64, session []byte) (*waiter, error) {
	var mmr int
	if m.rating != nil {
		var err error
		if mmr, err = m.rating(account, session); err != nil {
			m.logf("queue    account %d: no rating (%v); it will match anyone", account, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return nil, ErrShuttingDown
	}
	if _, dup := m.waiting[account]; dup {
		return nil, ErrDuplicate
	}
	if err := m.line.Join(entry{account: account, session: session, since: m.now(), mmr: mmr}); err != nil {
		return nil, err
	}
	w := &waiter{account: account, mmr: mmr, done: make(chan result, 1)}
	m.waiting[account] = w
	return w, nil
}

// Leave 把一个还在排队的人拿出来（客户端断开了）。已经被凑进一局的人
// 拿不出来 —— 那一局已经在开了，他的席位会空着，由房间自己的
// `ReadyTimeout` 收场。
func (m *Matcher) Leave(w *waiter) {
	if err := m.line.Leave(w.account); err != nil {
		m.logf("queue    account %d left, but the queue would not drop it: %v", w.account, err)
	}
	m.mu.Lock()
	delete(m.waiting, w.account)
	m.mu.Unlock()
}

// waiters 是在这个进程里等撮合结果的人数：排着队的，和刚被拿去开房、还没拿到座位的
// （`GET /v1/status` 报它）。共用一条队的时候别处排的人不在这个数里。
func (m *Matcher) waiters() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.waiting)
}

// Tick 做一轮撮合：能凑满的先凑满；凑不满的话，排在最前的那个人等够了
// `fillAfter` 就开一局，剩下的席位给 bot。然后把别处开好的局的结果交给在这个
// 进程里等的人。周期性地调（`main` 里 100 ms 一次）。收场开始之后不再凑新的局
// （`Stop`），别处开好的局的结果照样送。
func (m *Matcher) Tick() {
	for {
		m.mu.Lock()
		if m.stopping {
			m.mu.Unlock()
			break
		}
		room, group, err := m.line.Take(m.seats, m.fillAfter, m.now(), m.mmr)
		if err != nil {
			m.mu.Unlock()
			m.logf("queue    %v", err)
			break
		}
		for _, e := range group {
			if w := m.waiting[e.account]; w != nil {
				w.taken = true
			}
		}
		m.mu.Unlock()
		if len(group) == 0 {
			break
		}
		go m.start(room, group)
	}
	m.drain()
}

// drain 把流里新到的结果交给在这个进程里等的人（进程内的那份没有流，什么都不做）。
func (m *Matcher) drain() {
	if m.mail == nil {
		return
	}
	ds, err := m.mail.Receive()
	if err != nil {
		m.logf("queue    results: %v", err)
		return
	}
	for _, d := range ds {
		m.hand(d.account, d.r) // 等的人已经不在这里了（断开了）：结果丢掉，等的人早就走了。
	}
}

// hand 把一个结果交给在这个进程里等它的人；回这个人是不是在这里等。
func (m *Matcher) hand(account uint64, r result) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.waiting[account]
	if w == nil {
		return false // 等的人不在这个进程里（已经断开了，或者在别的撮合器上）
	}
	select {
	case w.done <- r:
	default: // 已经有过一个结果了：第一个算数。
	}
	delete(m.waiting, account)
	return true
}

func (m *Matcher) start(room uint64, group []entry) {
	seats := make([]Seat, m.seats) // 排队的人按先后坐 0、1、…，其余是 bot
	for i, e := range group {
		seats[i] = Seat{Account: e.account, Session: e.session}
	}
	as, err := m.open(room, seats)
	for i, e := range group {
		r := result{err: err}
		if err == nil {
			r = result{a: as[i]}
		}
		if m.hand(e.account, r) || m.mail == nil {
			continue
		}
		if err := m.mail.Send(e.account, r); err != nil {
			// 开房的那一边说不出话：这里只能喊一声。等的人最后由客户端的超时收场。
			m.logf("queue    account %d: cannot deliver its assignment: %v", e.account, err)
		}
	}
}

// ── 进程内的队 ───────────────────────────────────────────────────────────────

// memLine 是一个撮合器自己的一条队：一个切片、一个房间号计数器。
type memLine struct {
	queue    []entry
	nextRoom uint64
}

func (l *memLine) Join(e entry) error {
	for _, q := range l.queue {
		if q.account == e.account {
			return ErrDuplicate
		}
	}
	l.queue = append(l.queue, e)
	return nil
}

func (l *memLine) Leave(account uint64) error {
	for i, q := range l.queue {
		if q.account == account {
			l.queue = append(l.queue[:i], l.queue[i+1:]...)
			return nil
		}
	}
	return nil
}

func (l *memLine) Take(seats int, fillAfter time.Duration, now time.Time, mmr mmrPolicy) (uint64, []entry, error) {
	group := pick(l.queue, seats, fillAfter, now, mmr)
	if len(group) == 0 {
		return 0, nil, nil
	}
	chosen := make(map[uint64]bool, len(group))
	for _, e := range group {
		chosen[e.account] = true
	}
	var rest []entry
	for _, e := range l.queue {
		if !chosen[e.account] {
			rest = append(rest, e)
		}
	}
	l.queue = rest
	room := l.nextRoom
	l.nextRoom++
	return room, group, nil
}

// pick 是撮合的策略本身（进程内的队和 Redis 里的队共用它）：排在最前面的那个人当锚 —— 他等得最久，
// 他等的时间决定他愿意和差多少分的人一局（`mmr.at`）；合得来的人按分数差从小到大挑。凑不满一局、
// 锚也没等够 `fillAfter`：谁也不动（回空）。等级分不知道的（0）和谁都合得来，那样就是先来后到 ——
// `-dev` 模式下和从前一模一样。
//
// 只看锚和别人的差，不看被挑中的人彼此的差：锚 1000、窗口 300 的时候 700 和 1300 都合得来，
// 他们俩差 600。先这样：三个以上真人同时排队的情形现在本来就少。
func pick(q []entry, seats int, fillAfter time.Duration, now time.Time, mmr mmrPolicy) []entry {
	if len(q) == 0 {
		return nil
	}
	head := q[0]
	window := mmr.at(now.Sub(head.since))
	near := make([]entry, 0, len(q)-1)
	for _, e := range q[1:] {
		if e.mmr == 0 || head.mmr == 0 || abs(e.mmr-head.mmr) <= window {
			near = append(near, e)
		}
	}
	if len(near)+1 < seats && (fillAfter <= 0 || now.Sub(head.since) < fillAfter) {
		return nil
	}
	// 稳定排序：分数差一样的（或者都不知道的）保持先来后到。
	sort.SliceStable(near, func(i, j int) bool { return distance(head, near[i]) < distance(head, near[j]) })
	if len(near) > seats-1 {
		near = near[:seats-1]
	}
	return append([]entry{head}, near...)
}

// distance 是两个人等级分的差；有一个不知道就是"说不清"，排在所有知道的人后面。
func distance(a, b entry) int {
	if a.mmr == 0 || b.mmr == 0 {
		return math.MaxInt
	}
	return abs(a.mmr - b.mmr)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
