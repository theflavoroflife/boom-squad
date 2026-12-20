package main

// matchd 的收场：Ctrl-C / SIGTERM 和 `POST /v1/shutdown`（带服务凭据）走同一条路 —— 从那一刻起
// 不再撮合新的局（新排队的、还在这个进程里等的都回 503），开着的 roomd 子进程打完、结算、自己
// 退了之后进程才以 0 退出；最多等 `-shutdown-grace`，到点还没打完的局被杀（不结算 —— 对账
// 会把它标成 aborted）。`-battle` 开出去的局不归这里管：它们在 battle 进程里，那边有自己的收场。
//
// 为什么不直接退：roomd 子进程的 stdout 接在 matchd 的一根管子上，matchd 一退管子就断，roomd
// 下一次打日志就被 SIGPIPE 带走 —— 一局打到一半的玩家看到的是"房间挂了"，这一局也不会结算。

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// ErrShuttingDown：收场开始了，不再排队。
var ErrShuttingDown = errors.New("matchd is shutting down")

// roomSet 是这个 matchd 拉起来的、还在跑的 roomd 子进程。
type roomSet struct {
	mu     sync.Mutex
	cmds   map[*exec.Cmd]struct{}
	closed bool // 收场开始了：还没 Start 的房间不许再登记
	live   sync.WaitGroup
}

func newRoomSet() *roomSet {
	return &roomSet{cmds: map[*exec.Cmd]struct{}{}}
}

// add 登记一个刚起来的房间；收场已经开始的话不登记、回 false（调用方把它杀掉）。
func (r *roomSet) add(cmd *exec.Cmd) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.live.Add(1)
	r.cmds[cmd] = struct{}{}
	return true
}

func (r *roomSet) remove(cmd *exec.Cmd) {
	r.mu.Lock()
	delete(r.cmds, cmd)
	r.mu.Unlock()
	r.live.Done()
}

func (r *roomSet) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cmds)
}

// close 从现在起不再登记新房间；回还开着的房间数。
func (r *roomSet) close() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return len(r.cmds)
}

// killAll 杀掉还开着的房间（宽限到了），回杀了几个。
func (r *roomSet) killAll() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for cmd := range r.cmds {
		_ = cmd.Process.Kill()
	}
	return len(r.cmds)
}

// shutdown 是收场的状态：`draining` 之后不再撮合；`started` 在收场开始时关上（main 等它）。
type shutdown struct {
	m        *Matcher
	rooms    *roomSet
	grace    time.Duration
	token    []byte // 服务凭据；空 = `-dev` 且没给 -service-token，谁都能叫它收场
	why      string
	draining atomic.Bool
	started  chan struct{}
}

// begin 是收场的第一步（信号和 `POST /v1/shutdown` 都到这）：不再撮合，在这里等结果的人
// 各拿到一个 503；开着的局照常打。
func (s *shutdown) begin(why string) {
	if s.draining.Swap(true) {
		return // 已经在收场了。
	}
	s.why = why
	n := s.rooms.close()
	s.m.Stop()
	logf("shutdown  %s: no new matches; %d room(s) still running, grace %s", why, n, s.grace)
	close(s.started)
}

// request 是 `POST /v1/shutdown`：回 `{"draining":true,"rooms":N}`。
func (s *shutdown) request(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if len(s.token) > 0 && r.Header.Get("Authorization") != "Service "+hex.EncodeToString(s.token) {
		logf("shutdown  refused: no service credential")
		http.Error(w, "a service credential is required", http.StatusUnauthorized)
		return
	}
	s.begin("POST /v1/shutdown")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"draining": true, "rooms": s.rooms.count()})
}

// drain 等开着的局收场，最多一个宽限；到点就把它们杀掉（那一局不结算，对账的事）。
func (s *shutdown) drain() {
	done := make(chan struct{})
	go func() {
		s.rooms.live.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(s.grace):
		n := s.rooms.killAll()
		logf("shutdown  grace (%s) ran out; %d room(s) aborted", s.grace, n)
		<-done // 杀掉的进程 Wait 立刻回来；房间登记是在 Wait 之后才销的，所以这里一定等得到。
	}
	logf("shutdown  bye (%s): every room is closed", s.why)
}
