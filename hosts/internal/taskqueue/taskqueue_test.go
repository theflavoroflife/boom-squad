package taskqueue

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// implementations 是每一条队列实现各开一份的办法。`consumer` 是这份实现报给队列的
// 名字：同一个队列被两个名字读，才看得到"没人认领的任务换个人拿到"。
func implementations(t *testing.T) map[string]func(consumer string) Queue {
	t.Helper()
	return implementationsAfter(t, 2*time.Second)
}

// implementationsAfter 同上，claim-after 由测试定。
func implementationsAfter(t *testing.T, claimAfter time.Duration) map[string]func(consumer string) Queue {
	t.Helper()
	srv := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	mem := NewMemory(100, claimAfter)
	return map[string]func(string) Queue{
		"memory": func(consumer string) Queue { return mem.Consumer(consumer) },
		"redis": func(consumer string) Queue {
			return NewRedis(rdb, "bot-tasks", "bots", consumer, 100, claimAfter)
		},
	}
}

func TestTasksArriveInOrderAndLeaveWhenAcked(t *testing.T) {
	for name, open := range implementations(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			q := open("a")
			for _, body := range []string{"one", "two", "three"} {
				if _, err := q.Push(ctx, []byte(body)); err != nil {
					t.Fatalf("push %s: %v", body, err)
				}
			}
			if n, err := q.Pending(ctx); err != nil || n != 0 {
				t.Fatalf("before anything is read %d tasks are pending (%v), want 0", n, err)
			}
			for _, want := range []string{"one", "two", "three"} {
				task, err := q.Next(ctx)
				if err != nil {
					t.Fatalf("next: %v", err)
				}
				if string(task.Body) != want || task.ID == "" {
					t.Fatalf("got %q as %q, want %q with an id", task.Body, task.ID, want)
				}
			}
			if n, err := q.Pending(ctx); err != nil || n != 3 {
				t.Fatalf("after reading %d tasks are pending (%v), want 3: reading is not acknowledging", n, err)
			}
			// 再读一条：都读过了，不该有新的。
			read, stop := context.WithTimeout(ctx, 50*time.Millisecond)
			defer stop()
			if _, err := q.Next(read); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("a fourth Next returned %v, want a timeout", err)
			}
			for _, body := range []string{"one", "two", "three"} {
				task, err := q.Next(ctx)
				if err != nil {
					t.Fatalf("next again: %v", err)
				}
				if string(task.Body) != body {
					t.Fatalf("got %q, want %q", task.Body, body)
				}
				if err := q.Ack(ctx, task.ID); err != nil {
					t.Fatalf("ack %s: %v", task.ID, err)
				}
			}
			if n, err := q.Pending(ctx); err != nil || n != 0 {
				t.Fatalf("after acking %d tasks are pending (%v), want 0", n, err)
			}
		})
	}
}

// 一个消费者读了任务没认领就没了（进程挂了）：过了 claim-after，另一个消费者
// 要能拿到它 —— 这是 at-least-once 的那一半。
func TestAnUnacknowledgedTaskIsHandedToAnotherConsumer(t *testing.T) {
	for name, open := range implementations(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			first := open("first")
			if _, err := first.Push(ctx, []byte("one")); err != nil {
				t.Fatal(err)
			}
			if _, err := first.Next(ctx); err != nil {
				t.Fatal(err)
			}
			second := open("second")
			early, stop := context.WithTimeout(ctx, 50*time.Millisecond)
			defer stop()
			if _, err := second.Next(early); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("before claim-after the second consumer got %v, want a timeout", err)
			}
			late, stop2 := context.WithTimeout(ctx, 9*time.Second)
			defer stop2()
			task, err := second.Next(late)
			if err != nil {
				t.Fatalf("after claim-after: %v", err)
			}
			if string(task.Body) != "one" {
				t.Fatalf("the second consumer got %q, want the first consumer's task", task.Body)
			}
			if err := second.Ack(ctx, task.ID); err != nil {
				t.Fatal(err)
			}
			if n, err := first.Pending(ctx); err != nil || n != 0 {
				t.Fatalf("%d tasks are pending (%v), want 0", n, err)
			}
		})
	}
}

// 重投的顺序就是流里的顺序（`XAUTOCLAIM` 从头扫）：同一拍里读出去的三条，过了
// claim-after 还是先"one"再"two"再"three"。连着跑几遍是因为进程内那一份头一版
// 拿交出去的时间比先后，同一拍里的几条读数相同，先后就乱了（头一版这里红过）。
func TestRedeliveryFollowsTheQueueOrder(t *testing.T) {
	for name, open := range implementationsAfter(t, 300*time.Millisecond) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			for round := 0; round < 8; round++ {
				q := open("a" + strconv.Itoa(round))
				for _, body := range []string{"one", "two", "three"} {
					if _, err := q.Push(ctx, []byte(body)); err != nil {
						t.Fatal(err)
					}
				}
				for range 3 {
					if _, err := q.Next(ctx); err != nil {
						t.Fatal(err)
					}
				}
				for _, want := range []string{"one", "two", "three"} {
					task, err := q.Next(ctx)
					if err != nil {
						t.Fatalf("round %d: %v", round, err)
					}
					if string(task.Body) != want {
						t.Fatalf("round %d: got %q, want %q", round, task.Body, want)
					}
					if err := q.Ack(ctx, task.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// 队列满了就丢最老的（ARCHITECTURE.md：`XADD … MAXLEN`，溢出即丢）。Redis 的 `~` 是
// 近似的 —— 按整百条丢，所以留下来的是 100 到 199 条之间；进程内那份是精确的。
func TestTheQueueKeepsOnlyTheNewestTasks(t *testing.T) {
	for name, open := range implementations(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			q := open("a")
			for i := 1; i <= 250; i++ {
				if _, err := q.Push(ctx, []byte(strconv.Itoa(i))); err != nil {
					t.Fatal(err)
				}
			}
			n, err := q.Len(ctx)
			if err != nil || n < 100 || n > 199 {
				t.Fatalf("%d tasks are in the queue (%v), want 100..199 (250 were pushed, the limit is 100)", n, err)
			}
			task, err := q.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if v, _ := strconv.Atoi(string(task.Body)); v < 51 {
				t.Fatalf("the oldest task left is #%s, want nothing older than #51", task.Body)
			}
		})
	}
}

func TestNextGivesUpWhenTheContextEnds(t *testing.T) {
	for name, open := range implementations(t) {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			q := open("a")
			done := make(chan error, 1)
			go func() {
				_, err := q.Next(ctx)
				done <- err
			}()
			time.Sleep(50 * time.Millisecond)
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Next returned %v, want context.Canceled", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Next did not return after its context was cancelled")
			}
		})
	}
}
