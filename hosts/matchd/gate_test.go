package main

// 向 gated / apid 发的每一次请求（要票、问会话是谁、记一行开局、问每个席位戴了什么）都有自己的上限：那边收下请求不答的时候，
// 这边要拿到一个错、把 503 交给排队的人 —— 不能让开房的 goroutine 卡到进程被杀。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAGateThatNeverAnswersDoesNotHangTheMatcher(t *testing.T) {
	old := gateTimeout
	gateTimeout = 100 * time.Millisecond
	t.Cleanup(func() { gateTimeout = old })
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) }) // 先放开 handler，srv.Close 才回得来（cleanup 是后进的先跑）

	l := &launcher{api: srv.URL, service: []byte{0x11}}
	calls := []struct {
		name string
		call func() error
	}{
		{"ticket", func() error { _, err := ticket(srv.URL+"/v1/ticket", ""); return err }},
		{"whoami", func() error { _, _, err := whoami(srv.URL, nil); return err }},
		{"startBattle", func() error { return l.startBattle("b1", "1,2", ",") }},
		{"wornOf", func() error {
			// wornOf 把失败记进日志、当作没戴：回到这里本身就说明它没卡在 apid 上。
			l.wornOf(Seat{Session: []byte{0x01}})
			return errors.New("came back")
		}},
	}
	for _, c := range calls {
		done := make(chan error, 1)
		go func() { done <- c.call() }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a gate that never answers gave no error", c.name)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s is still waiting on a gate that never answers", c.name)
		}
	}
}
