// `botworker` 是 OVERVIEW §6.5 那条 `battle → botworker` 的消费者：从队列里拿
// "席位 N 要一个 bot"，在**这台机器上**拉起一个 `bot-seat`，等它起来就认领。
//
// ## 它决定什么，不决定什么
//
// 一个任务对应一个 bot 进程。bot 起来**之后**这条任务就认领了（`XACK`）—— bot 中途
// 死了不是 botworker 的事：房间看到"这个席位断开了"，`abandon_after` 到了会再要
// 一个，那是一条新任务。起来**之前**挂掉的（这个进程被杀、bot-seat 起不来）不认领，
// 过了 `-claim-after` 别的 botworker 会拿到它 —— 所以是 at-least-once，而多跑起来
// 的那一个 bot 会在握手时撞 `SeatTaken` 然后退掉，房间里不会多出一个人。拉不起 bot
// 的那一个 worker 在这之后让开一个 `-claim-after`：不然它会每隔 claim-after 把同一条
// 任务再认领一次（认领会把"闲置了多久"清零），别人就一直拿不到它。
//
// ## 跑法
//
//	go build -o botworker ./hosts/botworker && cargo build --release -p bot-seat
//	./botworker -queue redis://127.0.0.1:6379 -bot-seat target/release/bot-seat
//
// Ctrl-C：不再拿新任务，等正在跑的 bot 最多 `-stop-within`，然后杀掉。
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/roomutil"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
)

type worker struct {
	queue      taskqueue.Queue
	botSeat    string
	work       string // 票文件落在这里
	slots      chan struct{}
	retryAfter time.Duration // 一条任务没拉起来之后让开多久（= claim-after）
	logf       func(string, ...any)

	mu    sync.Mutex
	procs []botProc
}

type botProc struct {
	cmd  *exec.Cmd
	done chan struct{} // Wait 返回之后关掉
}

func main() {
	queueURL := flag.String("queue", "", "the Redis the bot tasks are queued in (redis://host:port)")
	botSeatExe := flag.String("bot-seat", "", "the bot-seat binary this worker runs bots with")
	stream := flag.String("stream", taskqueue.DefaultStream,
		"the Redis Stream battle pushes bot tasks onto (battled's -bot-queue side)")
	group := flag.String("group", taskqueue.DefaultGroup,
		"the consumer group: workers in one group share the tasks")
	claimAfter := flag.Duration("claim-after", 30*time.Second,
		"a task read but not acknowledged for this long is handed to another worker")
	maxBots := flag.Int("max-bots", 32, "how many bots this worker runs at once (0 = no limit)")
	stopWithin := flag.Duration("stop-within", 10*time.Second,
		"on Ctrl-C: wait this long for the running bots to leave, then kill them")
	flag.Parse()
	if *queueURL == "" || *botSeatExe == "" {
		roomutil.Die("botworker", "-queue and -bot-seat are required")
	}
	opts, err := redis.ParseURL(*queueURL)
	if err != nil {
		roomutil.Die("botworker", "-queue: %v", err)
	}
	host, _ := os.Hostname()
	w := &worker{botSeat: *botSeatExe, slots: make(chan struct{}, limit(*maxBots)), retryAfter: *claimAfter,
		logf: roomutil.Logf}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rdb := redis.NewClient(opts)
	defer rdb.Close()
	w.queue = taskqueue.NewRedis(rdb, *stream, *group, fmt.Sprintf("%s-%d", host, os.Getpid()), 0, *claimAfter)
	if w.work, err = os.MkdirTemp("", "botworker-"); err != nil {
		roomutil.Die("botworker", "%v", err)
	}
	defer os.RemoveAll(w.work)
	w.logf("listen   queue=%s stream=%s group=%s consumer=%s-%d bot-seat=%s claim-after=%s max-bots=%d",
		opts.Addr, *stream, *group, host, os.Getpid(), *botSeatExe, *claimAfter, *maxBots)

	for {
		select {
		case <-ctx.Done():
			w.stop(*stopWithin)
			return
		case w.slots <- struct{}{}:
		}
		task, err := w.queue.Next(ctx)
		if err != nil {
			<-w.slots
			if ctx.Err() != nil {
				w.stop(*stopWithin)
				return
			}
			w.logf("queue    %v; retrying in a second", err)
			if !sleep(ctx, time.Second) {
				w.stop(*stopWithin)
				return
			}
			continue
		}
		if !w.run(task) {
			<-w.slots
			// 没拉起来：这条任务还挂在**自己**名下。马上再去读，下一轮 XAUTOCLAIM 拿到的
			// 第一条就是它（流里最老的那条没认领的），而认领会把它的"闲置了多久"清零 ——
			// 别的 worker 于是看不到它闲置满 claim-after，这条任务就一直在这里打转
			// （本机复现：另一个 worker 90 秒都没拿到）。让开一个 claim-after，别人先拿。
			if !sleep(ctx, w.retryAfter) {
				w.stop(*stopWithin)
				return
			}
		}
	}
}

// run 拉起一条任务里的 bot。拉起来了就认领，回来 true；没拉起来不认领（这条任务
// 过了 claim-after 会换个人拿到），回来 false。看不懂的任务认领掉 —— 不然它会被
// 永远重投。
func (w *worker) run(task taskqueue.Task) bool {
	var t roomutil.BotTask
	ticket := ""
	if err := json.Unmarshal(task.Body, &t); err != nil {
		w.logf("bot      task %s is not a bot task (%v) — acknowledging it so it stops coming back: %q", task.ID, err, task.Body)
		_ = w.queue.Ack(context.Background(), task.ID)
		return false
	}
	if t.Ticket != "" {
		raw, err := hex.DecodeString(t.Ticket)
		if err != nil {
			w.logf("bot      task %s: seat %d's ticket is not hex — acknowledging it so it stops coming back", task.ID, t.Seat)
			_ = w.queue.Ack(context.Background(), task.ID)
			return false
		}
		ticket = filepath.Join(w.work, fmt.Sprintf("bot-%s.ticket", strings.ReplaceAll(task.ID, "-", "_")))
		if err := os.WriteFile(ticket, raw, 0o600); err != nil {
			w.logf("bot      seat %d: cannot write the ticket: %v — not acknowledged", t.Seat, err)
			return false
		}
	}
	cmd := exec.Command(w.botSeat, t.Args(ticket)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		w.removeTicket(ticket)
		w.logf("bot      seat %d: %v — not acknowledged", t.Seat, err)
		return false
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		w.removeTicket(ticket)
		w.logf("bot      seat %d: cannot start %s: %v — not acknowledged; another worker gets it after claim-after",
			t.Seat, w.botSeat, err)
		return false
	}
	p := botProc{cmd: cmd, done: make(chan struct{})}
	w.mu.Lock()
	w.procs = append(w.procs, p)
	w.mu.Unlock()
	// 认领不跟着 ctx 走：Ctrl-C 的时候 bot 已经起来了，这条任务就该算办完。
	ackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = w.queue.Ack(ackCtx, task.ID)
	cancel()
	if err != nil {
		w.logf("bot      seat %d: started (pid %d) but acknowledging %s failed: %v — it will be handed to another worker",
			t.Seat, cmd.Process.Pid, task.ID, err)
	} else {
		w.logf("bot      room %d seat %d: started (pid %d), acked %s (resume=%v)", t.Room, t.Seat, cmd.Process.Pid, task.ID, t.Resume)
	}
	go func() {
		// 先读完再 Wait（`os/exec` 的文档：管道读完之前调 Wait 是错的）。
		roomutil.Relay(fmt.Sprintf("room %d  bot %d | ", t.Room, t.Seat), out)
		err := cmd.Wait()
		w.removeTicket(ticket)
		w.logf("bot      room %d seat %d: pid %d exited: %s", t.Room, t.Seat, cmd.Process.Pid, roomutil.ExitText(err))
		close(p.done)
		<-w.slots
	}()
	return true
}

func (w *worker) removeTicket(ticket string) {
	if ticket != "" {
		_ = os.Remove(ticket)
	}
}

// stop 不再拿任务；等正在跑的 bot 自己退（它们收到 `Bye` 就会退），等不到就杀掉。
func (w *worker) stop(within time.Duration) {
	w.mu.Lock()
	procs := append([]botProc(nil), w.procs...)
	w.mu.Unlock()
	deadline := time.Now().Add(within)
	for _, p := range procs {
		select {
		case <-p.done:
		case <-time.After(time.Until(deadline)):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}
}

// sleep 等 `d`；ctx 先结束就回 false。
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func limit(n int) int {
	if n <= 0 {
		return 1 << 20
	}
	return n
}
