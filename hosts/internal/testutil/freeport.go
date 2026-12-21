// Package testutil 是几个宿主的测试共用的小东西（现在只有拿空端口这一样）。
package testutil

import (
	"net"
	"testing"
)

// pool 是一起绑好、还开着的一批本机端口；给出去一个才关一个。
var pool []net.Listener

// FreePort 给一个现在没人听的本机端口（`127.0.0.1:N`），给测试里要起的真进程去听。
//
// 不是一个一个"听一下、关掉、还回去"：那样连续要两个的时候，关掉之后内核可能把同一个号再发一次
// （CI 第 91 次运行：battled 的 game 和 control 拿到同一个号，`bind: address already in use`）。
// 这里一次先绑好一批、都开着，给出去一个才关一个 —— 同一批里的号一定互不相同；一批只剩一个的时候
// 留着它再去绑下一批，两批之间也就撞不上（新的一批是趁它还开着的时候绑的）。
//
// 进程真的去听之前还有一段没人听的空档，别的进程理论上能抢 —— 这一点谁都挡不住，只管住我们自己
// 不和自己撞。
func FreePort(t testing.TB) string {
	t.Helper()
	for len(pool) <= 1 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		pool = append(pool, l)
	}
	l := pool[0]
	pool = pool[1:]
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}
