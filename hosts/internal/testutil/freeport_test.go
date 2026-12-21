package testutil

import "testing"

// 连续要很多个空端口，不许有重号：CI 第 91 次运行里"听一下、关掉、还回去"的拿法让 battled 的 game 和
// control 拿到了同一个号（45177），进程 `bind: address already in use`。
func TestFreePortHandsOutDistinctPorts(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		p := FreePort(t)
		if seen[p] {
			t.Fatalf("FreePort handed out %s twice (call %d): a second process would get bind: address already in use", p, i)
		}
		seen[p] = true
	}
}
