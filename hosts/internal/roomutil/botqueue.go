package roomutil

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
)

// BotTask 是队列里一条"席位 N 要一个 bot"的正文：battle 推进去，`botworker` 读出来。
// 字段就是 `bot-seat` 的参数（`Args`），票是开局契约给的 hex —— 落成文件是读到它的
// 那一边的事。
type BotTask struct {
	Addr   string `json:"addr"` // 房间所在 battle 的游戏端口（Hello 里带房间号分流）
	Room   uint64 `json:"room"`
	Seat   int    `json:"seat"`
	Ticket string `json:"ticket"` // hex；空 = 不带票坐下
	Resume bool   `json:"resume"` // 接手一个打到一半的席位

	Preludes bool   `json:"preludes"`
	Reply    bool   `json:"reply"`
	Rope     bool   `json:"rope"`
	Nodes    uint   `json:"nodes"`
	Noise    uint16 `json:"noise"` // 出炮那一步的手抖（角度步）；0 = 不带 `--noise`
}

// args 是这一条任务落到 `bot-seat` 上的参数；`ticket` 是票**文件**的路径（空 = 不带）。
func (t BotTask) Args(ticket string) []string {
	args := []string{"--addr", t.Addr, "--room", strconv.FormatUint(t.Room, 10), "--seat", strconv.Itoa(t.Seat)}
	if ticket != "" {
		args = append(args, "--ticket", ticket)
	}
	if t.Resume {
		args = append(args, "--resume")
	}
	if t.Preludes {
		args = append(args, "--preludes")
	}
	if t.Reply {
		args = append(args, "--reply")
	}
	if t.Rope {
		args = append(args, "--rope")
	}
	if t.Nodes != 0 {
		args = append(args, "--nodes", strconv.FormatUint(uint64(t.Nodes), 10))
	}
	if t.Noise != 0 {
		args = append(args, "--noise", strconv.FormatUint(uint64(t.Noise), 10))
	}
	return args
}

// Spawner 是"给一个席位要一个 bot"的两种办法的共同形状：本机 `exec`（`Bots`）
// 或者扔进队列（`QueuedBots`）。房间只认这个形状。
type Spawner interface {
	Spawn(seat int, resume bool)
	Stop(within time.Duration)
}

// QueuedBots 是 §6.5 那条 `battle → botworker` 的正式形状：bot 任务推进队列
// （`taskqueue.Queue`），另一组机器上的 `botworker` 消费。和本机的 `Bots` 不一样，
// bot 和房间不同生共死 —— 所以 `Stop` 没什么可等的；bot 中途没了由房间的
// `OnAbandoned` 再要一个。
type QueuedBots struct {
	queue   taskqueue.Queue
	addr    string
	room    uint64
	tickets map[int]string // seat → 票（hex）
	opts    BotOptions
	logf    func(string, ...any)
}

// NewQueuedBots 建一组往队列里要的 bot。`addr` 是这个 battle 的游戏端口。
func NewQueuedBots(queue taskqueue.Queue, addr string, room uint64, tickets map[int]string,
	opts BotOptions, logf func(string, ...any)) *QueuedBots {
	return &QueuedBots{queue: queue, addr: addr, room: room, tickets: tickets, opts: opts, logf: logf}
}

// Spawn 把"席位 `seat` 要一个 bot"推进队列。它不等 botworker 来拿。
func (q *QueuedBots) Spawn(seat int, resume bool) {
	ticket, ok := q.tickets[seat]
	if !ok {
		// 开房的时候已经查过每个可能被交出去的席位都有票。走到这里
		// 是那条检查漏了，而那是一个要被看见的 bug，不是一个要被吞掉的情况。
		q.logf("botworker seat %d has no ticket — cannot queue it", seat)
		return
	}
	body, err := json.Marshal(BotTask{Addr: q.addr, Room: q.room, Seat: seat, Ticket: ticket, Resume: resume,
		Preludes: q.opts.Preludes, Reply: q.opts.Reply, Rope: q.opts.Rope, Nodes: q.opts.Nodes, Noise: q.opts.Noise})
	if err != nil {
		q.logf("botworker seat %d: %v", seat, err)
		return
	}
	id, err := q.queue.Push(context.Background(), body)
	if err != nil {
		q.logf("botworker seat %d: cannot queue the bot: %v", seat, err)
		return
	}
	q.logf("botworker seat %d: queued as %s (resume=%v)", seat, id, resume)
}

// Stop 什么都不做：bot 不在这个进程里，`botworker` 收场是它自己的事。
func (q *QueuedBots) Stop(time.Duration) {}

var (
	_ Spawner = (*Bots)(nil)
	_ Spawner = (*QueuedBots)(nil)
)
