// Package testutil 是几个宿主的测试共用的小东西：拿空端口（FreePort），和读子进程听 `:0` 之后报出来的地址
// （ReadAddrFile —— 能用后者的就用后者，前者拿到的号在子进程去听之前还可能被别人占）。
package testutil

import (
	"net"
	"testing"
)

// used 是给出去过的号。内核会把刚关掉的号再发回来（CI 第 91 次运行：连着两次拿到同一个号；
// 第 94 次：第 77 次又拿到了给过的号），所以给过一次的就不再给。
var used = map[string]bool{}

// FreePort 给一个现在没人听的本机端口（`127.0.0.1:N`），给测试里要起的真进程去听。
//
// 不是"听一下、关掉、还回去"就完事：关掉之后内核可能把同一个号再发一次（Linux 会），两个进程就会
// 撞在同一个号上（`bind: address already in use`）。这里给出去过的号记着，内核再发回来就换下一个。
//
// 进程真的去听之前还有一段没人听的空档，别的进程理论上能抢 —— 这一点谁都挡不住，只管住我们自己
// 不和自己撞。
func FreePort(t testing.TB) string {
	t.Helper()
	return freePort(func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		_ = l.Close()
		return addr
	})
}

// freePort 是 FreePort 的芯：`offer` 是内核给的一个号，给出去过的不要，再要一个。
func freePort(offer func() string) string {
	for {
		addr := offer()
		if !used[addr] {
			used[addr] = true
			return addr
		}
	}
}
