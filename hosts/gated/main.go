// `gated` 是 gate 的第一版：它只做一件事，签票（M5 第一刀）。
//
// ## 它回答的问题
//
// "账号 A 可以坐房间 R 的席位 N 吗。"回答的方式是签一张 `wire.Ticket`，
// 而房间（`roomd -ticket-key`）只验签名。于是"谁可以坐哪里"只有这一个
// 地方能决定 —— 房间只负责不让人坐到别处去。
//
// ## 这一版**不**回答的问题
//
// "这个人真的是账号 A 吗。"那要一个账号存储（密码、会话、Steam 票据），
// 而它和 PostgreSQL 一起属于经济那一刀。所以今天只有 `-dev` 模式：
// **谁问就给谁签**，问什么签什么。不带 `-dev` 这个程序拒绝启动 ——
// 一个看起来在做身份检查、其实什么都不查的 gate，比一个明说自己不查的
// gate 更危险。
//
// ## 跑法
//
//	go run ./hosts/gated -genkey gate.key          # 写 gate.key + gate.key.pub，然后退出
//	go run ./hosts/gated -dev -key gate.key &
//	go run ./hosts/roomd -ticket-key gate.key.pub &
//	curl -sf -X POST 'http://127.0.0.1:7900/v1/ticket?account=1&room=1&seat=0' -o t0.bin
//	go run ./hosts/roomcli -seat 0 -ticket t0.bin
//
// ## 为什么是 HTTP + 查询参数
//
// §5.4 说控制平面将来是 protobuf，这里不预判它，只用最小的东西占位。
// 请求不签名、不进任何哈希，所以没有 JSON 的那个规范化问题；**签名的那
// 104 个字节**才要求无歧义，而它们是定长的（`core/wire/ticket.go`）。
package main

import (
	"crypto/ed25519"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// DefaultTTL 是一张票的默认有效期。
//
// 它要盖住"拿到票 → 连上房间"之间的那段路，**以及**一次重连：客户端
// 掉线之后拿同一张票再走一次握手（`roomcli -rejoin-at`）。五分钟对前者
// 宽得多，对后者够用；更长的话，一张泄漏的票能用得更久。
const DefaultTTL = 5 * time.Minute

func main() {
	listen := flag.String("listen", "127.0.0.1:7900", "address to listen on")
	keyPath := flag.String("key", "", "the private key file (hex seed, from -genkey)")
	genkey := flag.String("genkey", "",
		"write a new key pair to FILE and FILE.pub, then exit (refuses to overwrite)")
	dev := flag.Bool("dev", false,
		"sign a ticket for whatever account/room/seat a caller asks for, with no "+
			"identity check at all. Required: this gate has no other mode yet")
	flag.Parse()

	if *genkey != "" {
		pub, err := wire.GenerateTicketKey(*genkey)
		if err != nil {
			die("-genkey: %v", err)
		}
		fmt.Printf("gated    wrote %s (private, 0600) and %s.pub\n", *genkey, *genkey)
		fmt.Printf("gated    public key %x\n", []byte(pub))
		return
	}
	if !*dev {
		die("there is no account store yet, so the only mode is -dev " +
			"(sign anything for anyone). Refusing to start without saying so")
	}
	if *keyPath == "" {
		die("-key is required (make one with -genkey FILE)")
	}
	priv, err := wire.LoadTicketPrivateKey(*keyPath)
	if err != nil {
		die("-key: %v", err)
	}

	logf("WARNING  -dev: this gate signs a ticket for ANY account, room and seat " +
		"it is asked for. Do not let a public roomd trust its key")
	logf("key      public %x", []byte(priv.Public().(ed25519.PublicKey)))

	http.HandleFunc("/v1/ticket", func(w http.ResponseWriter, r *http.Request) {
		issue(w, r, priv)
	})
	logf("listen   %s", *listen)
	if err := http.ListenAndServe(*listen, nil); err != nil {
		die("%v", err)
	}
}

// issue 签一张票。
//
// 参数：`account`（非零）、`room`、`seat`、`takeover=1`（可选，给
// `wire.CapTakeover`）、`ttl`（秒，可选，默认 `DefaultTTL`）。
//
// `ttl` 允许是负数：那会签出一张**已经过期**的票，而这正是闸表里
// `expired` 那条必须红的闸要的东西。拒绝签它的应该是……没有人 ——
// 判断过期是房间的事（`wire.VerifyTicket`），gate 在这里替房间把关的话，
// 房间那条检查就成了一条永远不被执行的拒绝分支。
func issue(w http.ResponseWriter, r *http.Request, priv ed25519.PrivateKey) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	account, err1 := strconv.ParseUint(q.Get("account"), 10, 64)
	room, err2 := strconv.ParseUint(q.Get("room"), 10, 64)
	seat, err3 := strconv.ParseUint(q.Get("seat"), 10, 8)
	if err := firstErr(err1, err2, err3); err != nil {
		http.Error(w, "account, room and seat are required integers: "+err.Error(),
			http.StatusBadRequest)
		return
	}
	if account == 0 {
		// 房间会拒掉 account 0（`VerifyTicket`）。在这里先说出来，
		// 好过让调用方拿着一张注定被拒的票去查房间。
		http.Error(w, "account 0 is not an account", http.StatusBadRequest)
		return
	}
	ttl := DefaultTTL
	if s := q.Get("ttl"); s != "" {
		secs, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			http.Error(w, "ttl must be an integer number of seconds", http.StatusBadRequest)
			return
		}
		ttl = time.Duration(secs) * time.Second
	}
	var caps uint8
	switch q.Get("takeover") {
	case "", "0":
	case "1":
		caps |= wire.CapTakeover
	default:
		http.Error(w, "takeover must be 0 or 1", http.StatusBadRequest)
		return
	}

	now := time.Now()
	t := wire.Ticket{Caps: caps, Seat: uint8(seat), Account: account, Room: room,
		IssuedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix()}
	raw := wire.SignTicket(priv, t)
	logf("ticket   account=%d room=%d seat=%d takeover=%v ttl=%v",
		account, room, seat, caps&wire.CapTakeover != 0, ttl)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(raw)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gated: "+format+"\n", args...)
	os.Exit(2)
}
