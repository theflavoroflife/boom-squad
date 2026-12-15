package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// botworker 是 OVERVIEW §6.5 那条 `battle → botworker`（Redis Stream +
// consumer group）的**替身**：它在本机 `exec` 一个 `bot-seat`。
//
// 替身的边界要说清楚：真的 botworker 是另一组机器上的消费者，房间往队列里
// 扔一个任务就走；这里房间自己拉起子进程，于是 bot 和房间同生共死。
// 它够用的原因是接口一样 —— 房间只说"席位 N 要一个 bot，这是它的票"，
// 不管 bot 在哪跑。
//
// 票是开局契约的一部分（matchd 开局时一次性给的，§6.4），所以房间不需要
// 回头问任何人要票 —— 箭头只朝一个方向（§2）。
type botworker struct {
	exe      string
	addr     string
	room     uint64
	tickets  map[int]string // seat → 票据文件
	preludes bool
	reply    bool
	rope     bool
	nodes    uint

	mu    sync.Mutex
	procs []botProc
}

type botProc struct {
	cmd  *exec.Cmd
	done chan struct{} // Wait 返回之后关掉
}

// botTickets 是 `-bot SEAT=FILE` 那个可重复的参数。
type botTickets map[int]string

func (b botTickets) String() string {
	var parts []string
	for s, f := range b {
		parts = append(parts, fmt.Sprintf("%d=%s", s, f))
	}
	return strings.Join(parts, ",")
}

func (b botTickets) Set(v string) error {
	seat, file, ok := strings.Cut(v, "=")
	if !ok || file == "" {
		return fmt.Errorf("want SEAT=TICKETFILE, got %q", v)
	}
	s, err := strconv.Atoi(seat)
	if err != nil || s < 0 {
		return fmt.Errorf("%q is not a seat", seat)
	}
	if _, dup := b[s]; dup {
		return fmt.Errorf("seat %d has two bot tickets", s)
	}
	b[s] = file
	return nil
}

// spawn 拉起一个坐在 `seat` 上的 bot。`resume` = 接手一个打到一半的席位。
//
// 它**不等** bot 坐下来：调用它的是房间那个 goroutine（`OnAbandoned`），
// 而房间的时钟不等人。bot 进来之后走的是和任何客户端一样的握手。
func (w *botworker) spawn(seat int, resume bool) {
	ticket, ok := w.tickets[seat]
	if !ok {
		// 启动时已经查过每个可能被交出去的席位都有票（`main`）。走到这里
		// 是那条检查漏了，而那是一个要被看见的 bug，不是一个要被吞掉的情况。
		logf("botworker seat %d has no ticket — cannot hand it to a bot", seat)
		return
	}
	args := []string{"--addr", w.addr, "--room", strconv.FormatUint(w.room, 10),
		"--seat", strconv.Itoa(seat), "--ticket", ticket}
	if resume {
		args = append(args, "--resume")
	}
	if w.preludes {
		args = append(args, "--preludes")
	}
	if w.reply {
		args = append(args, "--reply")
	}
	if w.rope {
		args = append(args, "--rope")
	}
	if w.nodes != 0 {
		args = append(args, "--nodes", strconv.FormatUint(uint64(w.nodes), 10))
	}
	cmd := exec.Command(w.exe, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		logf("botworker seat %d: %v", seat, err)
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		logf("botworker seat %d: cannot start %s: %v", seat, w.exe, err)
		return
	}
	logf("botworker seat %d: started %s (pid %d, resume=%v)", seat, w.exe, cmd.Process.Pid, resume)
	p := botProc{cmd: cmd, done: make(chan struct{})}
	w.mu.Lock()
	w.procs = append(w.procs, p)
	w.mu.Unlock()
	go func() {
		// 先读完再 Wait：`os/exec` 的文档说在管道读完之前调 Wait 是错的
		// —— 它会关掉管道，而被丢掉的恰好是 bot 收场时打的那几行。
		relay(fmt.Sprintf("bot %d    | ", seat), out)
		err := cmd.Wait()
		logf("botworker seat %d: pid %d exited: %v", seat, cmd.Process.Pid, exitText(err))
		close(p.done)
	}()
}

// stop 等 bot 自己收场（它们收到 `Bye` 就会退），等不到就杀掉。
func (w *botworker) stop(within time.Duration) {
	deadline := time.Now().Add(within)
	w.mu.Lock()
	procs := append([]botProc(nil), w.procs...)
	w.mu.Unlock()
	for _, p := range procs {
		select {
		case <-p.done:
		case <-time.After(time.Until(deadline)):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}
}

// relay 把子进程的输出逐行加前缀转到这个进程的 stderr。
func relay(prefix string, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fmt.Fprintf(os.Stderr, "%s%s\n", prefix, sc.Text())
	}
}

func exitText(err error) string {
	if err == nil {
		return "exit 0"
	}
	return err.Error()
}
