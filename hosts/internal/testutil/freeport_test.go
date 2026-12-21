package testutil

import "testing"

// 连要 200 个不能重号（CI 第 94 次运行：Linux 内核把给出去过的号又发了回来）。
func TestFreePortHandsOutDistinctPorts(t *testing.T) {
	seen := map[string]int{}
	for i := 1; i <= 200; i++ {
		addr := FreePort(t)
		if call, again := seen[addr]; again {
			t.Fatalf("FreePort handed out %s twice (call %d, first at %d): a second process would get bind: address already in use", addr, i, call)
		}
		seen[addr] = i
	}
}

// 内核把给出去过的号再发回来（Linux 会）时不要，换下一个：这里用假的"内核"把它变成每次都能复现的事。
func TestFreePortRefusesARepeatedOffer(t *testing.T) {
	if got := freePort(func() string { return "p" }); got != "p" {
		t.Fatalf("the first offer was refused: got %q", got)
	}
	offers := []string{"p", "p", "q"}
	if got := freePort(func() string { s := offers[0]; offers = offers[1:]; return s }); got != "q" {
		t.Fatalf("a port that was already handed out was handed out again: got %q, want q", got)
	}
}
