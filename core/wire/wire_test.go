package wire

import (
	"bytes"
	"errors"
	"testing"
)

// TestRejectNameCoversEveryReason 是 §10 那条「这张表盖住了每一个
// ReplayErrorKind」的同一件事，搬到线格式上。
//
// 一族拒绝原因的全部用途是在出事那天说出出了什么事。新加一个原因而忘了
// 给它名字，它会被印成 `reject[15]` —— 恰好在最需要可读性的那一刻。
// 所以"忘了"必须是一次失败，不是一次沉默。
func TestRejectNameCoversEveryReason(t *testing.T) {
	for r := RejectReason(0); r <= rejectMax; r++ {
		name := r.String()
		if name == "" || name[0] == 'r' && len(name) > 7 && name[:7] == "reject[" {
			t.Errorf("RejectReason(%d) has no name", r)
		}
	}
	// 反向：表里不许有超出 rejectMax 的条目（那意味着有人加了原因却
	// 没把 rejectMax 跟着加，于是上面那个循环根本没检查到它）。
	for r := range rejectNames {
		if r > rejectMax {
			t.Errorf("rejectNames has %s = %d > rejectMax = %d — bump rejectMax", r, r, rejectMax)
		}
	}
	if len(rejectNames) != int(rejectMax)+1 {
		t.Errorf("rejectNames has %d entries, reasons 0..%d is %d",
			len(rejectNames), rejectMax, rejectMax+1)
	}
	// 名字必须互不相同。两个原因共用一个名字 = 日志指不出是哪一个。
	seen := map[string]RejectReason{}
	for r, n := range rejectNames {
		if prev, dup := seen[n]; dup {
			t.Errorf("%d and %d are both named %q", prev, r, n)
		}
		seen[n] = r
	}
}

// TestMsgNameCoversEveryType 同上，对消息类型。
func TestMsgNameCoversEveryType(t *testing.T) {
	for m := MsgHello; m <= msgMax; m++ {
		if !m.Valid() {
			t.Errorf("MsgType(%#02x) has no name", uint8(m))
		}
	}
	if len(msgNames) != int(msgMax) {
		t.Errorf("msgNames has %d entries, types 0x01..%#02x is %d",
			len(msgNames), uint8(msgMax), msgMax)
	}
	// 0 不是一个消息类型。一个全零的载荷不该解成一条合法消息 ——
	// 那是"对端发了一块没初始化的内存"最可能的样子。
	if MsgType(0).Valid() {
		t.Error("MsgType(0) must not be a valid type")
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := []Frame{
		{Channel: ChanData, Type: MsgReady},
		{Channel: ChanData, Type: MsgIntent, Payload: bytes.Repeat([]byte{0xAB}, 20)},
		{Channel: ChanControl, Type: MsgHello, Flags: 0x1234,
			Payload: bytes.Repeat([]byte{0x7F}, 32)},
	}
	for _, want := range cases {
		b := Encode(nil, want)
		if len(b) != LenBytes+EnvelopeBytes+len(want.Payload) {
			t.Fatalf("%s encoded to %d bytes", want.Type, len(b))
		}
		got, err := Decode(b[LenBytes:])
		if err != nil {
			t.Fatalf("%s: %v", want.Type, err)
		}
		if got.Channel != want.Channel || got.Type != want.Type || got.Flags != want.Flags ||
			!bytes.Equal(got.Payload, want.Payload) {
			t.Errorf("%s round trip: %+v != %+v", want.Type, got, want)
		}
	}
}

// TestReadFrameRejectsBadLength 验那条上限真的拦得住。
//
// 一条永远不被执行的拒绝分支和一条写对了的拒绝分支在任何正常运行里
// 都一模一样 —— 两者都安静（§10 那条理由的第 n 次出现）。
func TestReadFrameRejectsBadLength(t *testing.T) {
	// 长度 = 0：比信封还短。
	_, _, err := readFrame(bytes.NewReader([]byte{0, 0, 0, 0}), nil)
	if !errors.Is(err, ErrFrameTooLong) {
		t.Errorf("len=0 gave %v, want ErrFrameTooLong", err)
	}
	// 长度 = 0xFFFFFFFF：没有上限的话这里会替对端分配 4 GiB。
	_, _, err = readFrame(bytes.NewReader([]byte{0xFF, 0xFF, 0xFF, 0xFF}), nil)
	if !errors.Is(err, ErrFrameTooLong) {
		t.Errorf("len=0xFFFFFFFF gave %v, want ErrFrameTooLong", err)
	}
}

// TestPipeCarriesFrames 验 loopback 和 TCP 走的是同一份分帧代码。
func TestPipeCarriesFrames(t *testing.T) {
	a, b := Pipe()
	defer a.Close()
	defer b.Close()

	want := Frame{Channel: ChanData, Type: MsgConfirm, Payload: []byte{1, 2, 3, 4, 5, 6, 7, 8}}
	done := make(chan error, 1)
	go func() { done <- a.Send(want) }()

	got, err := b.Recv()
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("send: %v", err)
	}
	if got.Type != want.Type || !bytes.Equal(got.Payload, want.Payload) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
