// Package taskqueue 是 OVERVIEW §6.5 那条 `battle → botworker` 的队列：battle 往里
// 扔"席位 N 要一个 bot"，另一组机器上的 botworker 消费（ARCHITECTURE.md「消息队列
// 选型」）。两条实现、一个形状：
//
//   - `Redis`：Redis Stream + consumer group，正式的形状。`XADD … MAXLEN ~ N`，溢出
//     丢最老的（丢一个 bot 任务 = 那一回合没人动，远好于 Redis 被撑爆）；读了不
//     认领（`XACK`）的任务过一阵会被别的消费者拿走（`XAUTOCLAIM`），所以是
//     at-least-once。
//   - `Memory`：进程内的那一份，测试和单机用。形状一样，只是没有网络。
//
// 任务是什么这里不知道（正文原样进出）；bot 任务的正文见 `roomutil.BotTask`。
//
// ## 重投递的另一半在房间里
//
// 一个 bot 进程中途死了，房间看到的是"这个席位断开了"—— 和人掉线一模一样，
// `core.RoomSpec.AbandonAfter` 到了，房间会**再要一个 bot**。所以 botworker 只
// 需要在 bot **起来之后**认领；起来之前挂掉的那一份由这里的认领超时兜底。
package taskqueue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// DefaultMaxLen 是队列最多留多少条任务（ARCHITECTURE.md：`MAXLEN ~ 10000`）。
const DefaultMaxLen = 10000

// bot 任务那条流和它的消费组：battled 往里推，`hosts/botworker` 读。
const (
	DefaultStream = "bot-tasks"
	DefaultGroup  = "bots"
)

// Task 是一条从队列里读出来的任务：`ID` 用来认领，`Body` 是推进去时的正文。
type Task struct {
	ID   string
	Body []byte
}

// Queue 是一条任务队列（ARCHITECTURE.md 里的 `TaskQueue`，多一个认领）。
type Queue interface {
	// Push 放进去一条任务，回来的是它在队列里的编号。
	Push(ctx context.Context, body []byte) (string, error)
	// Next 拿下一条任务，没有就等。读出来**不等于**认领：认领是 `Ack`。`ctx` 结束
	// 时带着 `ctx.Err()` 回来。
	Next(ctx context.Context) (Task, error)
	// Ack 说这条任务办完了。没认领的任务过一阵（claim-after）会换个人拿到。
	Ack(ctx context.Context, id string) error
	// Pending 是读过、还没认领的条数（`XPENDING`）。
	Pending(ctx context.Context) (int64, error)
	// Len 是队列里现在有多少条（`XLEN`）。
	Len(ctx context.Context) (int64, error)
}

// ── Redis ──────────────────────────────────────────────────────────────────

// Redis 是 Redis Stream + consumer group 那一份。`consumer` 是这个进程报给队列的
// 名字（主机名 + pid 就行）：同一个组里两个消费者平分任务。
type Redis struct {
	rdb        redis.UniversalClient
	stream     string
	group      string
	consumer   string
	maxLen     int64
	claimAfter time.Duration
	block      time.Duration // 一次 XREADGROUP 最多等多久；超时就去看有没有该认领的
}

// NewRedis 连上一条流。流和组不存在就在第一次读的时候建（`NewRedis` 不碰网络，
// 建连失败在 `Push` / `Next` 上报）。
func NewRedis(rdb redis.UniversalClient, stream, group, consumer string, maxLen int64,
	claimAfter time.Duration) *Redis {
	if maxLen <= 0 {
		maxLen = DefaultMaxLen
	}
	if claimAfter <= 0 {
		claimAfter = 30 * time.Second
	}
	return &Redis{rdb: rdb, stream: stream, group: group, consumer: consumer, maxLen: maxLen,
		claimAfter: claimAfter, block: 200 * time.Millisecond}
}

func (r *Redis) Push(ctx context.Context, body []byte) (string, error) {
	return r.rdb.XAdd(ctx, &redis.XAddArgs{Stream: r.stream, MaxLen: r.maxLen, Approx: true,
		Values: map[string]any{"body": body}}).Result()
}

func (r *Redis) Next(ctx context.Context) (Task, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Task{}, err
		}
		res, err := r.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{Group: r.group, Consumer: r.consumer,
			Streams: []string{r.stream, ">"}, Count: 1, Block: r.block}).Result()
		switch {
		case err == nil:
			for _, s := range res {
				for _, m := range s.Messages {
					return Task{ID: m.ID, Body: bodyOf(m.Values)}, nil
				}
			}
		case ctx.Err() != nil:
			return Task{}, ctx.Err()
		case strings.Contains(err.Error(), "NOGROUP"):
			// 组没了（Redis 重启过、流被清了）：建回来再读。
			if err := r.rdb.XGroupCreateMkStream(ctx, r.stream, r.group, "0").Err(); err != nil &&
				!strings.Contains(err.Error(), "BUSYGROUP") {
				return Task{}, err
			}
			continue
		case !errors.Is(err, redis.Nil):
			return Task{}, err
		}
		// 这一阵没有新的：看看有没有谁读了没认领、已经过了 claim-after 的。
		msgs, _, err := r.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: r.stream, Group: r.group,
			Consumer: r.consumer, MinIdle: r.claimAfter, Start: "0-0", Count: 1}).Result()
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return Task{}, ctx.Err()
		case strings.Contains(err.Error(), "NOGROUP"):
			continue
		default:
			return Task{}, err
		}
		for _, m := range msgs {
			return Task{ID: m.ID, Body: bodyOf(m.Values)}, nil
		}
	}
}

func (r *Redis) Ack(ctx context.Context, id string) error {
	return r.rdb.XAck(ctx, r.stream, r.group, id).Err()
}

func (r *Redis) Pending(ctx context.Context) (int64, error) {
	p, err := r.rdb.XPending(ctx, r.stream, r.group).Result()
	if err != nil {
		if strings.Contains(err.Error(), "NOGROUP") {
			return 0, nil // 组还没建 = 没人读过
		}
		return 0, err
	}
	return p.Count, nil
}

func (r *Redis) Len(ctx context.Context) (int64, error) {
	return r.rdb.XLen(ctx, r.stream).Result()
}

// bodyOf 取出正文：go-redis 把字段的值给成 string。
func bodyOf(values map[string]any) []byte {
	switch v := values["body"].(type) {
	case string:
		return []byte(v)
	case []byte:
		return v
	}
	return nil
}

// ── Memory ─────────────────────────────────────────────────────────────────

// Memory 是进程内的那一份：一个切片、一张"谁读了什么、什么时候"的表。
type Memory struct {
	state *memState
	name  string
}

type memState struct {
	mu         sync.Mutex
	wake       chan struct{}      // Push 之后踢一下等着的 Next
	next       int64              // 下一个编号
	bodies     map[string][]byte  // 编号 → 正文
	order      []string           // 还没交出去的，老的在前
	inflight   map[string]handOut // 交出去了、没认领的
	maxLen     int
	claimAfter time.Duration
}

// handOut 是一条交出去了的任务：什么时候交的（算 claim-after），以及它在流里的
// 位置。位置单独记是因为同一拍里交出去的好几条 `time.Now()` 读数一样（Windows 的
// 时钟一拍才走一次），重投的时候要按流里的先后，不能靠比时间。
type handOut struct {
	at  time.Time
	seq int64
}

// NewMemory 建一条进程内的队列。
func NewMemory(maxLen int, claimAfter time.Duration) *Memory {
	return &Memory{state: &memState{wake: make(chan struct{}, 1), bodies: map[string][]byte{},
		inflight: map[string]handOut{}, maxLen: maxLen, claimAfter: claimAfter}}
}

// Consumer 是同一个队列的另一个读者（名字只用来看）。
func (m *Memory) Consumer(name string) Queue {
	return &Memory{state: m.state, name: name}
}

func (m *Memory) Push(_ context.Context, body []byte) (string, error) {
	s := m.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	id := fmt.Sprintf("%d-0", s.next)
	s.bodies[id] = append([]byte(nil), body...)
	s.order = append(s.order, id)
	// 满了丢最老的：先丢没交出去的，再丢交出去了没人认领的（都按流里的先后）。
	for len(s.order)+len(s.inflight) > s.maxLen {
		if len(s.order) > 0 {
			s.drop(s.order[0])
			s.order = s.order[1:]
			continue
		}
		oldest := ""
		for id, h := range s.inflight {
			if oldest == "" || h.seq < s.inflight[oldest].seq {
				oldest = id
			}
		}
		s.drop(oldest)
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return id, nil
}

func (s *memState) drop(id string) {
	delete(s.bodies, id)
	delete(s.inflight, id)
}

// seqOf 是编号里流的位置（`Push` 写的 `<n>-0`）。
func seqOf(id string) int64 {
	n, _ := strconv.ParseInt(id[:strings.IndexByte(id, '-')], 10, 64)
	return n
}

func (m *Memory) Next(ctx context.Context) (Task, error) {
	s := m.state
	for {
		if err := ctx.Err(); err != nil {
			return Task{}, err
		}
		s.mu.Lock()
		if len(s.order) > 0 {
			id := s.order[0]
			s.order = s.order[1:]
			s.inflight[id] = handOut{at: time.Now(), seq: seqOf(id)}
			task := Task{ID: id, Body: append([]byte(nil), s.bodies[id]...)}
			s.mu.Unlock()
			return task, nil
		}
		// 没有新的：交出去太久、没人认领的再交一次 —— 流里靠前的先（`XAUTOCLAIM`
		// 从头扫，也是这个顺序）。
		var stale string
		var oldestAt time.Time
		for id, h := range s.inflight {
			if time.Since(h.at) >= s.claimAfter && (stale == "" || h.seq < s.inflight[stale].seq) {
				stale = id
			}
			if oldestAt.IsZero() || h.at.Before(oldestAt) {
				oldestAt = h.at
			}
		}
		if stale != "" {
			s.inflight[stale] = handOut{at: time.Now(), seq: s.inflight[stale].seq}
			task := Task{ID: stale, Body: append([]byte(nil), s.bodies[stale]...)}
			s.mu.Unlock()
			return task, nil
		}
		wait := time.Hour
		if !oldestAt.IsZero() {
			wait = s.claimAfter - time.Since(oldestAt)
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return Task{}, ctx.Err()
		case <-s.wake:
		case <-time.After(wait):
		}
	}
}

func (m *Memory) Ack(_ context.Context, id string) error {
	s := m.state
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bodies, id)
	delete(s.inflight, id)
	return nil
}

func (m *Memory) Pending(_ context.Context) (int64, error) {
	s := m.state
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.inflight)), nil
}

func (m *Memory) Len(_ context.Context) (int64, error) {
	s := m.state
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.order) + len(s.inflight)), nil
}
