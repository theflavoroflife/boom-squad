package roomutil

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
)

// recordingQueue 是一条只记不送的队列：bot 任务推进来了没有、推进来的是什么。
type recordingQueue struct{ pushes [][]byte }

func (r *recordingQueue) Push(_ context.Context, body []byte) (string, error) {
	r.pushes = append(r.pushes, body)
	return "1-0", nil
}
func (r *recordingQueue) Next(context.Context) (taskqueue.Task, error) {
	panic("not used")
}
func (r *recordingQueue) Ack(context.Context, string) error { return nil }
func (r *recordingQueue) Pending(context.Context) (int64, error) {
	return int64(len(r.pushes)), nil
}
func (r *recordingQueue) Len(context.Context) (int64, error) { return int64(len(r.pushes)), nil }

// 房间说"席位 N 要一个 bot"：走队列的那一份把它变成一条 `BotTask` 推进队列 ——
// 票是 hex（开局契约里给的样子），botworker 自己落成文件。
func TestQueuedBotsPushesABotTask(t *testing.T) {
	q := &recordingQueue{}
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	b := NewQueuedBots(q, "127.0.0.1:7850", 7, map[int]string{0: "aabb", 1: "ccdd"},
		BotOptions{Preludes: true, Reply: true, Rope: true, Nodes: 500, Noise: 16}, logf)
	b.Spawn(1, true)
	b.Spawn(0, false)
	b.Spawn(5, false)   // 没有票的席位：和本机那一份一样，说一声、不推
	b.Stop(time.Second) // bot 不在这个进程里：没什么可等的

	if len(q.pushes) != 2 {
		t.Fatalf("%d tasks were pushed, want 2:\n%s", len(q.pushes), strings.Join(logs, "\n"))
	}
	var got []BotTask
	for _, body := range q.pushes {
		var task BotTask
		if err := json.Unmarshal(body, &task); err != nil {
			t.Fatalf("pushed %q, which is not a BotTask: %v", body, err)
		}
		got = append(got, task)
	}
	want := []BotTask{
		{Addr: "127.0.0.1:7850", Room: 7, Seat: 1, Ticket: "ccdd", Resume: true, Preludes: true, Reply: true, Rope: true, Nodes: 500, Noise: 16},
		{Addr: "127.0.0.1:7850", Room: 7, Seat: 0, Ticket: "aabb", Preludes: true, Reply: true, Rope: true, Nodes: 500, Noise: 16},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed\n%+v\nwant\n%+v", got, want)
	}
	if len(logs) != 3 || !strings.Contains(logs[2], "seat 5 has no ticket") {
		t.Fatalf("logged %q, want two queued lines and one about seat 5 having no ticket", logs)
	}
}

// `BotTask` 落到 `bot-seat` 的参数，和本机那一份拼出来的一样（`Bots` 走的也是它）。
func TestBotTaskBecomesBotSeatArguments(t *testing.T) {
	got := BotTask{Addr: "a:1", Room: 7, Seat: 2, Resume: true, Preludes: true, Nodes: 9, Noise: 16}.Args("t.ticket")
	want := []string{"--addr", "a:1", "--room", "7", "--seat", "2", "--ticket", "t.ticket", "--resume", "--preludes", "--nodes", "9", "--noise", "16"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// 不认身份的房间：没有票就不带 `--ticket`。
	got = BotTask{Addr: "a:1"}.Args("")
	if !reflect.DeepEqual(got, []string{"--addr", "a:1", "--room", "0", "--seat", "0"}) {
		t.Fatalf("args without a ticket = %q", got)
	}
}
