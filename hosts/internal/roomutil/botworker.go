package roomutil

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Bots 是 OVERVIEW §6.5 那条 `battle → botworker`（Redis Stream + consumer group）
// 的**替身**：它在本机 `exec` 一个 `bot-seat`。正式的形状是 `QueuedBots`（botqueue.go）：
// 任务推进队列，`hosts/botworker` 在别处消费。
//
// 替身的边界要说清楚：这里房间自己拉起子进程，于是 bot 和房间同生共死。
// 它够用的原因是接口一样（`Spawner`）—— 房间只说"席位 N 要一个 bot，这是它的
// 票"，不管 bot 在哪跑。
//
// 票是开局契约的一部分（matchd 开局时一次性给的，§6.4），所以房间不需要
// 回头问任何人要票 —— 箭头只朝一个方向（§2）。
type Bots struct {
	exe     string
	addr    string
	room    uint64
	tickets map[int]string // seat → 票据文件
	opts    BotOptions
	logf    func(string, ...any)

	mu    sync.Mutex
	procs []botProc
}

// BotOptions 是托管 bot 的搜索开关，原样变成 `bot-seat` 的参数。
type BotOptions struct {
	Preludes bool
	Reply    bool
	Rope     bool
	Nodes    uint
	// Noise 是出炮那一步的手抖（角度步，1024 步一圈；力度按同一个数放大）。0 = 枪枪都准。
	// 量过（2026-12-21，`bot-match --foe-noise`，128 局）：不抖的 bot 对抖 8 步的赢 91%、
	// 对抖 16 步的赢 98%，所以它是难度旋钮，不是"手感微调"。
	Noise uint16
}

type botProc struct {
	cmd  *exec.Cmd
	done chan struct{} // Wait 返回之后关掉
}

// NewBots 建一组归一个房间的 bot。`addr` 是**这个房间**的地址（battled 上每个
// 房间报的都是同一个入口，分流靠 Hello 里的房间号）。
func NewBots(exe, addr string, room uint64, tickets map[int]string, opts BotOptions,
	logf func(string, ...any)) *Bots {
	return &Bots{exe: exe, addr: addr, room: room, tickets: tickets, opts: opts, logf: logf}
}

// Spawn 拉起一个坐在 `seat` 上的 bot。`resume` = 接手一个打到一半的席位。
//
// 它**不等** bot 坐下来：调用它的是房间那个 goroutine（`OnAbandoned`），
// 而房间的时钟不等人。bot 进来之后走的是和任何客户端一样的握手。
func (w *Bots) Spawn(seat int, resume bool) {
	ticket, ok := w.tickets[seat]
	if !ok {
		// 开房的时候已经查过每个可能被交出去的席位都有票。走到这里
		// 是那条检查漏了，而那是一个要被看见的 bug，不是一个要被吞掉的情况。
		w.logf("botworker seat %d has no ticket — cannot hand it to a bot", seat)
		return
	}
	// 票可以为空：不认身份的房间（没有 -ticket-key）里 bot 不带票坐下。
	task := BotTask{Addr: w.addr, Room: w.room, Seat: seat, Resume: resume,
		Preludes: w.opts.Preludes, Reply: w.opts.Reply, Rope: w.opts.Rope, Nodes: w.opts.Nodes, Noise: w.opts.Noise}
	cmd := exec.Command(w.exe, task.Args(ticket)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		w.logf("botworker seat %d: %v", seat, err)
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		w.logf("botworker seat %d: cannot start %s: %v", seat, w.exe, err)
		return
	}
	w.logf("botworker seat %d: started %s (pid %d, resume=%v)", seat, w.exe, cmd.Process.Pid, resume)
	p := botProc{cmd: cmd, done: make(chan struct{})}
	w.mu.Lock()
	w.procs = append(w.procs, p)
	w.mu.Unlock()
	go func() {
		// 先读完再 Wait：`os/exec` 的文档说在管道读完之前调 Wait 是错的
		// —— 它会关掉管道，而被丢掉的恰好是 bot 收场时打的那几行。
		Relay(fmt.Sprintf("bot %d    | ", seat), out)
		err := cmd.Wait()
		w.logf("botworker seat %d: pid %d exited: %s", seat, cmd.Process.Pid, ExitText(err))
		close(p.done)
	}()
}

// Stop 等 bot 自己收场（它们收到 `Bye` 就会退），等不到就杀掉。
func (w *Bots) Stop(within time.Duration) {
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

// Relay 把子进程的输出逐行加前缀转到这个进程的 stderr —— **不加时间戳**：
// bot 的那几行有它们自己的格式（`bot think …`、`client seat=… tick=…`），
// 闸表按 `^bot N    | ` 原样抠它们。
func Relay(prefix string, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fmt.Fprintf(os.Stderr, "%s%s\n", prefix, sc.Text())
	}
}

// ExitText 是 `cmd.Wait` 的结果在日志里的样子。
func ExitText(err error) string {
	if err == nil {
		return "exit 0"
	}
	return err.Error()
}
