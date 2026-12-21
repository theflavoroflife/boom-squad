// `gated` 是 gate：它签票（M5 第一刀），并且是唯一知道"你是谁"的进程
// （M5 第三刀，账号模式）。
//
// ## 它回答的问题
//
// "账号 A 可以坐房间 R 的席位 N 吗。"回答的方式是签一张 `wire.Ticket`，
// 而房间（`roomd -ticket-key`）只验签名。于是"谁可以坐哪里"只有这一个
// 地方能决定 —— 房间只负责不让人坐到别处去。
//
// ## 两种模式，必须二选一
//
//   - `-dev`：**谁问就给谁签**，问什么签什么。闸表的前 31 条用它。
//   - `-db memory|postgres://…`：账号模式（`accounts.go`）。号码由库分配，
//     票只能凭会话（替会话那个人）或服务凭据（替 bot）签。
//
// 两个都不带、或者两个都带，这个程序拒绝启动 —— 一个看起来在做身份检查、
// 其实什么都不查的 gate，比一个明说自己不查的 gate 更危险。
//
// 账号模式下仍然是 dev 的只有一样：`dev` 平台（`-allow-dev-signin`）信任
// 你报的名字。`steam` 平台换掉它的时候，链上别的东西不用改（`store.go`）。
//
// ## 跑法
//
//	go run ./hosts/gated -genkey gate.key          # 写 gate.key + gate.key.pub，然后退出
//	go run ./hosts/gated -gen-service-token svc    # matchd 要 bot 票用的凭据
//	go run ./hosts/gated -db memory -allow-dev-signin -service-token svc -key gate.key &
//	# 或者，老的那种：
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
	"context"
	"crypto/ed25519"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/addrfile"
)

// DefaultTTL 是一张票的默认有效期。
//
// 它要盖住"拿到票 → 连上房间"之间的那段路，**以及**一次重连：客户端
// 掉线之后拿同一张票再走一次握手（`roomcli -rejoin-at`）。五分钟对前者
// 宽得多，对后者够用；更长的话，一张泄漏的票能用得更久。
const DefaultTTL = 5 * time.Minute

func main() {
	listen := flag.String("listen", "127.0.0.1:7900", "address to listen on")
	addrFile := flag.String("addr-file", "",
		"write the address actually listening on to this file (one line http=address) for a parent that passed :0")
	keyPath := flag.String("key", "", "the private key file (hex seed, from -genkey)")
	genkey := flag.String("genkey", "",
		"write a new key pair to FILE and FILE.pub, then exit (refuses to overwrite)")
	dev := flag.Bool("dev", false,
		"sign a ticket for whatever account/room/seat a caller asks for, with no "+
			"identity check at all (exclusive with -db)")
	db := flag.String("db", "",
		"account mode: memory, or a postgres:// URL. Tickets then need a session or the service credential")
	allowDevSignin := flag.Bool("allow-dev-signin", false,
		"account mode: let /v1/signin?platform=dev sign anyone in by name (no proof)")
	serviceTok := flag.String("service-token", "",
		"account mode: the credential matchd uses for bot tickets (from -gen-service-token)")
	genService := flag.String("gen-service-token", "", "write a new service credential to FILE, then exit")
	steamKey := flag.String("steam-key", "",
		"account mode: a file holding the Steam publisher Web API key (enables platform=steam)")
	steamApp := flag.String("steam-appid", "", "account mode: the Steam App ID (with -steam-key)")
	steamAPI := flag.String("steam-api", "https://partner.steam-api.com",
		"account mode: the Steam Web API root (tests point it at a fake)")
	flag.Parse()

	if *genService != "" {
		if err := GenerateServiceToken(*genService); err != nil {
			die("-gen-service-token: %v", err)
		}
		fmt.Printf("gated    wrote %s (0600)\n", *genService)
		return
	}

	if *genkey != "" {
		pub, err := wire.GenerateTicketKey(*genkey)
		if err != nil {
			die("-genkey: %v", err)
		}
		fmt.Printf("gated    wrote %s (private, 0600) and %s.pub\n", *genkey, *genkey)
		fmt.Printf("gated    public key %x\n", []byte(pub))
		return
	}
	if *dev == (*db != "") {
		die("pick exactly one mode: -dev (sign anything for anyone) or -db (accounts)")
	}
	if *keyPath == "" {
		die("-key is required (make one with -genkey FILE)")
	}
	priv, err := wire.LoadTicketPrivateKey(*keyPath)
	if err != nil {
		die("-key: %v", err)
	}

	logf("key      public %x", []byte(priv.Public().(ed25519.PublicKey)))

	var store Store // 账号模式的库；`-dev` 时是 nil（`/v1/health` 答 `db: none`）
	if *dev {
		logf("WARNING  -dev: this gate signs a ticket for ANY account, room and seat " +
			"it is asked for. Do not let a public roomd trust its key")
		http.HandleFunc("/v1/ticket", func(w http.ResponseWriter, r *http.Request) {
			issue(w, r, priv)
		})
	} else {
		var err error
		store, err = openStore(context.Background(), *db)
		if err != nil {
			die("-db: %v", err)
		}
		defer store.Close()
		a := &accounts{store: store, priv: priv, allowDevSign: *allowDevSignin}
		if a.steam, err = loadSteamConfig(*steamAPI, *steamKey, *steamApp); err != nil {
			die("steam: %v", err)
		}
		if a.steam.enabled() {
			logf("steam    platform on, app %s", *steamApp)
		}
		if *serviceTok != "" {
			if a.service, err = LoadServiceToken(*serviceTok); err != nil {
				die("-service-token: %v", err)
			}
		} else {
			logf("note     no -service-token: no bot ticket can be signed")
		}
		if *allowDevSignin {
			logf("WARNING  -allow-dev-signin: anyone can sign in as any name on the dev platform")
		}
		logf("accounts store=%s", storeName(*db))
		a.routes()
	}
	// 探活 / 探就绪两种模式都有，见 health.go。
	http.HandleFunc("/v1/health", health(store, time.Now()))
	// 端口可以是内核挑的（`-listen 127.0.0.1:0`）：日志和 `-addr-file` 报的都是真正在听的地址，不是递进来的那个。
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		die("%v", err)
	}
	logf("listen   %s", ln.Addr())
	if *addrFile != "" {
		if err := addrfile.Write(*addrFile, "http", ln.Addr().String()); err != nil {
			die("%v", err)
		}
	}
	if err := http.Serve(ln, nil); err != nil {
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

// storeName 是日志里那个库的名字 —— 不打印连接串（里面有密码）。
func storeName(db string) string {
	if db == "memory" {
		return "memory"
	}
	return "postgres"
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
