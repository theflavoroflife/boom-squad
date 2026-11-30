package wire

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

var ticketNow = time.Unix(1_800_000_000, 0)

func goodTicket() Ticket {
	return Ticket{Caps: CapTakeover, Seat: 1, Account: 42, Room: 7,
		IssuedAt: ticketNow.Unix(), ExpiresAt: ticketNow.Unix() + 300}
}

func TestTicketRoundTrip(t *testing.T) {
	pub, priv := testKey(t)
	want := goodTicket()
	raw := SignTicket(priv, want)
	if len(raw) != TicketBytes {
		t.Fatalf("signed ticket is %d bytes, want %d", len(raw), TicketBytes)
	}
	got, r := VerifyTicket(pub, raw, ticketNow)
	if r != RejectNone {
		t.Fatalf("a freshly signed ticket was rejected as %s", r)
	}
	if got != want {
		t.Errorf("round trip: %+v != %+v", got, want)
	}
}

// TestTicketEveryBitIsSigned 是这个文件里最强的一条：104 个字节里**每一位**
// 翻一下都必须被拒。
//
// 只翻签名区的一位证明不了正文被签了 —— 一个只验签名格式、或者签错了范围
// 的实现照样拒。只翻正文的一位又证明不了签名被验了 —— 一个只看 magic 的
// 实现照样拒（magic 那几位）。逐位翻 832 次，两种半吊子实现都过不去。
func TestTicketEveryBitIsSigned(t *testing.T) {
	pub, priv := testKey(t)
	raw := SignTicket(priv, goodTicket())
	for i := range raw {
		for bit := 0; bit < 8; bit++ {
			bad := append([]byte(nil), raw...)
			bad[i] ^= 1 << bit
			if _, r := VerifyTicket(pub, bad, ticketNow); r != RejectBadTicket {
				t.Fatalf("flipping byte %d bit %d gave %s, want BadTicket", i, bit, r)
			}
		}
	}
}

func TestTicketRejects(t *testing.T) {
	pub, priv := testKey(t)
	otherPub, _ := testKey(t)

	expired := goodTicket()
	expired.ExpiresAt = ticketNow.Unix()
	zeroAccount := goodTicket()
	zeroAccount.Account = 0
	unknownCap := goodTicket()
	unknownCap.Caps = 1 << 7

	raw := SignTicket(priv, goodTicket())
	cases := []struct {
		name string
		pub  ed25519.PublicKey
		raw  []byte
		want RejectReason
	}{
		{"another gate's key", otherPub, raw, RejectBadTicket},
		{"no key at all", nil, raw, RejectBadTicket},
		{"one byte short", pub, raw[:TicketBytes-1], RejectBadTicket},
		{"one byte long", pub, append(append([]byte(nil), raw...), 0), RejectBadTicket},
		// 签名是对的 —— 拒绝它的只能是那条格式检查，不是签名。
		{"account 0", pub, SignTicket(priv, zeroAccount), RejectBadTicket},
		{"a cap bit nobody defined", pub, SignTicket(priv, unknownCap), RejectBadTicket},
		// 到期那一秒就不算了（`>=`）：有效期是半开区间，否则"300 秒"其实是 301 秒。
		{"expired this very second", pub, SignTicket(priv, expired), RejectTicketExpired},
	}
	for _, c := range cases {
		if _, r := VerifyTicket(c.pub, c.raw, ticketNow); r != c.want {
			t.Errorf("%s: got %s, want %s", c.name, r, c.want)
		}
	}
}
