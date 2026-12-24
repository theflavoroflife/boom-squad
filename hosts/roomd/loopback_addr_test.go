package main

import "testing"

// 听"所有网卡"时 `ln.Addr()` 是 0.0.0.0 / [::]，那个地址拨不通（Windows 上拨 [::]:端口 失败）：bot 和房间在同一台机器上，
// 给它的要是 127.0.0.1 + 同一个端口。别的地址原样。
func TestBotsGetAnAddressTheyCanDial(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:29849":     "127.0.0.1:29849",
		"[::]:29849":        "127.0.0.1:29849",
		":29849":            "127.0.0.1:29849",
		"127.0.0.1:29849":   "127.0.0.1:29849",
		"192.168.1.5:29849": "192.168.1.5:29849",
		"localhost:29849":   "localhost:29849",
		"nonsense":          "nonsense",
	} {
		if got := loopbackIfUnspecified(in); got != want {
			t.Errorf("loopbackIfUnspecified(%q) = %q, want %q", in, got, want)
		}
	}
}
