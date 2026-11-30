package wire

import (
	"crypto/ed25519"
	"encoding/binary"
	"time"
)

// Ticket 是 gate 签发、房间验证的入场凭证（M5 第一刀）。
//
// ## 它回答的是哪一个问题
//
// `Hello` 说的是"我想坐席位 N"，而在这一刀之前谁都可以这么说 ——
// `RoomSpec.AllowTakeover` 的注释里那句实话。票据把这句话换成"**gate 说**
// 账号 A 可以坐房间 R 的席位 N，到某个时刻为止"，而房间只验那个签名。
// 「谁可以坐哪里」这件事于是只有一个地方能决定。
//
// ## 为什么是非对称签名
//
// 房间只拿**公钥**。一台 roomd 被打穿，拿到的东西验得了票、签不出票 ——
// 对称密钥（HMAC）的话，它拿到的是"伪造任何人"的能力，而 roomd 会有
// 很多台。Ed25519 在 Go 标准库里，不加依赖。
//
// ## 为什么是定长字节，不是 JWT / JSON
//
// 签名要的是一段**没有歧义**的字节。JSON 有规范化问题：两个编码器对同一个
// 对象给出不同的字节，于是签名时对、验签时错，症状是随机失败。定长字节
// 没有这个问题，和 `Hello` / `Intent` 同一条规矩。
//
// ## 布局（小端，104 字节）
//
//	 0  magic      u32  "WTK1" —— 喂进来的别的东西当场拒
//	 4  caps       u8   能力位，见 CapTakeover。未定义的位必须为零
//	 5  seat       u8
//	 6  _pad       u16  必须为零
//	 8  account    u64  非零
//	16  room       u64
//	24  issued_at  i64  Unix 秒
//	32  expires_at i64  Unix 秒
//	40  sig        [64]u8  Ed25519，签的是前 40 个字节
//
// room 和 seat **签进票里**：一张偷来的"房间 1 席位 0"的票，坐不了席位 1，
// 也走不进别的房间。
const (
	TicketMagic     = 0x314b5457 // "WTK1"，小端
	TicketBodyBytes = 40
	TicketBytes     = TicketBodyBytes + ed25519.SignatureSize // 104
)

// CapTakeover 允许这张票在**开局之后**空手接手一个空席位（掉线托管）。
//
// 没有它的票只能做两件事：开局前入座，或者重连（`Hello.haveTick > 0`）。
// 房间那边还要 `RoomSpec.AllowTakeover` —— 两个条件都要：房间开了这扇门，
// **并且**这张票被允许走这扇门。
const CapTakeover uint8 = 1 << 0

// capsKnown 是全部已定义的能力位。
//
// 未定义的位非零就拒，理由和 `RejectPadNotZero` 一样：否则那几位就成了一条
// 安静的将来不兼容通道 —— 新 gate 签了一个老房间不认识的能力，老房间照样
// 放行，而两边对那张票能做什么的理解不同。
const capsKnown = CapTakeover

// Ticket 是解开之后的那张票。
type Ticket struct {
	Caps      uint8
	Seat      uint8
	Account   uint64
	Room      uint64
	IssuedAt  int64
	ExpiresAt int64
}

func (t Ticket) body() []byte {
	b := make([]byte, TicketBodyBytes)
	binary.LittleEndian.PutUint32(b[0:], TicketMagic)
	b[4] = t.Caps
	b[5] = t.Seat
	binary.LittleEndian.PutUint64(b[8:], t.Account)
	binary.LittleEndian.PutUint64(b[16:], t.Room)
	binary.LittleEndian.PutUint64(b[24:], uint64(t.IssuedAt))
	binary.LittleEndian.PutUint64(b[32:], uint64(t.ExpiresAt))
	return b
}

// SignTicket 用 gate 的私钥签一张票，返回 104 个字节。**只有 gate 调它。**
func SignTicket(priv ed25519.PrivateKey, t Ticket) []byte {
	body := t.body()
	return append(body, ed25519.Sign(priv, body)...)
}

// VerifyTicket 验一张票。返回 `RejectNone` = 签名、格式、时效都对。
//
// 它**不**判断这张票能不能坐某个席位 —— 那要知道房间号和席位号，是房间的事
// （`RoomHost.hello`）。这里只回答"这 104 个字节是不是那把私钥签的、
// 现在还有没有效"。
//
// 过期和伪造是**两个**拒绝原因，不是一个：过期是最常见、最良性的失败
// （客户端拿着票等太久了），伪造是攻击。混成一个的话，运维在日志里分不清
// "该让玩家重新登录"和"有人在试探"。
func VerifyTicket(pub ed25519.PublicKey, raw []byte, now time.Time) (Ticket, RejectReason) {
	if len(raw) != TicketBytes {
		return Ticket{}, RejectBadTicket
	}
	body := raw[:TicketBodyBytes]
	// 签名先验：格式检查在一张伪造的票上给出的任何诊断都是在替伪造者调试。
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, body, raw[TicketBodyBytes:]) {
		return Ticket{}, RejectBadTicket
	}
	if binary.LittleEndian.Uint32(body[0:]) != TicketMagic ||
		body[6]|body[7] != 0 || body[4]&^capsKnown != 0 {
		return Ticket{}, RejectBadTicket
	}
	t := Ticket{
		Caps:      body[4],
		Seat:      body[5],
		Account:   binary.LittleEndian.Uint64(body[8:]),
		Room:      binary.LittleEndian.Uint64(body[16:]),
		IssuedAt:  int64(binary.LittleEndian.Uint64(body[24:])),
		ExpiresAt: int64(binary.LittleEndian.Uint64(body[32:])),
	}
	if t.Account == 0 {
		return Ticket{}, RejectBadTicket
	}
	if now.Unix() >= t.ExpiresAt {
		return t, RejectTicketExpired
	}
	return t, RejectNone
}
