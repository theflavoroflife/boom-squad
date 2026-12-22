// `roomcli` 是一个无头客户端：它连 `roomd`、跑自己那一份 sim、报每个
// 回合边界的哈希、跑完之后把终局哈希和 `sim_golden_hash()` 比。
//
// ## 它同时是这一刀的证伪工具
//
// 一条"必须绿"的闸如果没有能让它变红的开关，绿了也不说明任何事情。
// 所以下面每一个 `-bad-*` / `-drop-*` / `-skip-*` 都是**故意**造一种
// 错，并断言服务端响亮地发现它：
//
//	-bad-version    协议版本错 → Reject(VersionSkew)，退出码 2
//	-bad-behavior   行为哈希错 → Reject(BehaviorSkew)，退出码 2
//	-stamp-tick     往已经确认过的 tick 上预约 → Reject(BadStamp)
//	-spoof-seat N   帧里填别人的席位 → Reject(NotYourSeat)，而这一局照常收场
//	-drop-frame N   丢掉收到的第 N 个权威帧 → 下一个回合边界哈希不符
//	-skip-intent N  少发自己的第 N 条意图 → 终局哈希不符
//	-ticket-flip N  把票的第 N 个字节翻一位再发 → Reject(BadTicket)，退出码 2
//
// 不打局的时候它还是取录像的客户端：
//
//	roomcli -signin NAME -fetch-replay BATTLE [-api http://127.0.0.1:7960] [-o FILE]
//	    登录、向 apid 要自己打过的那一局的录像（`GET /v1/replay?battle=BATTLE`），写进 FILE
//	    （默认 `BATTLE.wrpl`）。apid 不给（不是自己的局、这台机器不留录像）→ 原话打出来，退出码 2。
//
// ## 退出码
//
//	0  全绿
//	1  这个客户端自己查的某条断言不成立（哈希不符 / 收到过 Reject）
//	2  这个程序没跑起来，或者握手级拒绝（它答不了那个问题）
//
// 两者分开是因为 `-bad-version` 那条闸断言的就是"客户端 2、服务端活着"。
package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// LeadTicks 是一条"按剧本在 tick X 生效"的意图提前多少 tick 发出去。
//
// ## 为什么需要它，以及为什么是 60
//
// golden 的 20 条输入落在固定的 tick 上（1、20、22…932），而这一刀的主闸
// 是"三方终局哈希 == `sim_golden_hash()`"。所以客户端必须能让一条意图
// **落在一个指定的 tick 上**，而那只有在它足够早到达时才可能：服务端的
// 调度窗口要求 `tick > confirmedUpto`，而 `confirmedUpto` 大约是
// 「服务端当前 tick + 11」。
//
// 60 tick 的提前量在 `-hz 120` 下是 500 ms 的传输余量，在 `-hz 60` 下是
// 1 秒。**不够早的后果不是一个错的哈希，是一次 `Reject(BadStamp)`** ——
// 响亮的，而不是悄悄算出一个别的答案。这正是这个常量可以被挑选而不必被
// 证明的原因。
const LeadTicks = 60

// spoofTick / stampTick 是两个证伪开关在哪个本地 tick 上开枪。
//
// 都挑在第一个回合内、且在任何剧本输入之后 —— 太早（开局前）会撞上
// "那时候 tick 1 确实还能预约"，于是 `-stamp-tick` 测不到任何东西。
const (
	spoofTick = 50
	stampTick = 30
)

type mark struct {
	hash uint64
	segs []uint64
}

type client struct {
	c     wire.Conn
	in    *simhost.Instance
	sizes simhost.Sizes

	addr string
	room uint64
	seat uint8

	// tick 是**下一个**要 step 的 tick，和服务端同一个约定。
	tick uint32
	// upto 是服务端最后一次许诺的 tick。-1 = 还没收到过 `Confirm`。
	upto int64
	log  map[uint32][]byte

	// script 是剧本里属于这个席位的那几条，按 tick 升序。
	script []worms.InputFrame
	sent   int

	srvMarks map[uint32]mark
	myMarks  map[uint32]mark
	// comparedTicks 是已经判过的回合边界。
	//
	// 用集合而不是计数器：一次重连可能把本地 tick 拨回到一个已经跑过
	// 的 tick（客户端被允许领先服务端 `Delay-1` 个 tick，所以服务端的
	// 恢复点可以比客户端手里的 tick 更早），于是同一个边界会被判第二次。
	// 计数器在那条路径上会数出 6 个边界而服务端只报了 5 个。
	comparedTicks map[uint32]bool

	snaps map[uint32][]byte
	// cmpState 是 `-cmp-at` 那个 tick 上本地的 `State` 字节。
	//
	// 两边都可能先到：客户端会跑在服务端前面，所以那一刻的快照还没来；
	// 而服务端在 tick 很早就发快照时客户端还没走到。所以两个方向都存
	// 一份，谁后到谁负责比。
	cmpState []byte
	cmpDone  bool

	// resuming 说下一条 `Snapshot` 是要**装进来**的，不是用来比的。
	resuming   bool
	resumedAt  uint32
	framesSeen int

	rejects   []string
	fails     []string
	done      bool
	byeWinner int32
	// over 是"我自己的事件流里出现过 GameOver"。见 `advance`。
	over bool

	// ticket 是 `-ticket` 那个文件的 104 个字节。nil = 不发 `Auth`。
	// 每一次握手（包括重连）都发同一张：票绑的是席位，不是连接。
	ticket []byte

	// 开关
	dropFrame  int
	skipIntent int
	spoofSeat  int
	stampBad   bool
	rejoinAt   uint32
	leaveAt    uint32
	cmpAt      uint32
	// noHashReport 是 `-no-hash-report`：照常打、照常和服务端的 `TurnHash`
	// 比，但一条 `HashReport` 都不往上发 —— 一个"服务端从没验过"的席位。
	noHashReport bool
	// idle 是 `-idle`：这个席位一条剧本输入都不发（一个站着不动的玩家）。golden 之外的图上
	// 剧本那一局可能提前分出胜负，剩下的输入就再也发不出去 —— 那不是客户端的错。
	idle    bool
	verbose bool
	logf    func(string, ...any)
}

func main() {
	wasmPath := flag.String("wasm", simhost.DefaultWasmPath(), "path to sim_ffi.wasm")
	addr := flag.String("addr", "127.0.0.1:7801", "roomd address")
	room := flag.Uint64("room", 1, "room id to say in Hello")
	seat := flag.Int("seat", 0, "which seat to take")
	expect := flag.String("expect", "golden",
		`require this final hash: a hex value, "golden", or "" to skip the check`)
	replay := flag.String("replay", "", "play this .wrpl instead of connecting")
	archive := flag.String("archive", "", "with -replay: directory holding sim_ffi-v<N>.wasm per abi_version (OVERVIEW §16.1); "+
		"the wasm is picked from the recording's header instead of -wasm")

	badVersion := flag.Bool("bad-version", false, "say the wrong sim_version in Hello")
	badBehavior := flag.Bool("bad-behavior", false, "say the wrong behavior hash in Hello")
	stampTickFlag := flag.Bool("stamp-tick", false,
		"schedule an intent onto an already-confirmed tick")
	spoofSeat := flag.Int("spoof-seat", -1, "put this seat number in an intent (-1 = off)")
	dropFrame := flag.Int("drop-frame", 0, "drop the Nth authoritative frame received (0 = off)")
	skipIntent := flag.Int("skip-intent", 0, "do not send the Nth of my own intents (0 = off)")
	noHashReport := flag.Bool("no-hash-report", false,
		"never send a HashReport: a seat the server never verifies (its own checks still run)")
	neverReady := flag.Bool("never-ready", false,
		"say Hello and then never say Ready: a seat that is connected but stuck (0 = off)")
	idle := flag.Bool("idle", false,
		"send none of the script's inputs — a player who just stands there (on a map other than golden "+
			"the script's game can end before its last input, which is no fault of the client)")
	rejoinAt := flag.Uint("rejoin-at", 0, "disconnect and rejoin at this local tick (0 = off)")
	leaveAt := flag.Uint("leave-at", 0,
		"disconnect at this local tick and exit 0, without coming back (0 = off)")
	cmpAt := flag.Uint("cmp-at", 0,
		"compare the whole State against the server's Snapshot at this tick (0 = off)")
	ticketPath := flag.String("ticket", "",
		"send this ticket (from gated) in an Auth before every Hello")
	ticketFlip := flag.Int("ticket-flip", -1,
		"flip one bit of byte N of the ticket before sending it (-1 = off)")
	matchURL := flag.String("match", "",
		"queue at this matchd (e.g. http://127.0.0.1:7950) instead of using -addr/-room/-seat/-ticket")
	account := flag.Uint64("account", 0,
		"the account to queue as (with -match, for a matchd running -dev)")
	gateURL := flag.String("gate", "http://127.0.0.1:7900", "where to sign in (with -signin)")
	signinName := flag.String("signin", "",
		"sign in at -gate as this name (dev platform) and queue with the session instead of -account")
	apiURL := flag.String("api", "http://127.0.0.1:7960", "where apid is (with -fetch-replay)")
	fetchReplay := flag.String("fetch-replay", "",
		"sign in at -gate as -signin, fetch this battle's .wrpl from -api, write it to -o and exit (no match)")
	replayOut := flag.String("o", "", "where -fetch-replay writes the file (default <battle>.wrpl)")
	play := flag.Bool("play", false,
		"with -fetch-replay: after saving the file, play it like -replay would (-archive and -expect apply)")
	at := flag.Int("at", -1, "with -replay: stop at this tick and print the hash there instead of playing to the end")
	verbose := flag.Bool("v", false, "print every turn hash")
	flag.Parse()

	// 拿录像不打局：登录、向 apid 要、落盘，不连房间；不带 -play 时也不装 wasm。
	if *fetchReplay != "" {
		if *signinName == "" || *matchURL != "" {
			die("-fetch-replay needs -signin and cannot be combined with -match")
		}
		_, session, code := signIn(*gateURL, *signinName)
		if code != 0 {
			os.Exit(code)
		}
		out := *replayOut
		if out == "" {
			out = *fetchReplay + ".wrpl"
		}
		if code := saveReplay(*apiURL, session, *fetchReplay, out); code != 0 {
			os.Exit(code)
		}
		if !*play {
			return
		}
		// 接着放：落盘那个文件交给下面 `-replay` 那条路（同一个入口、同样的抬头和收场，
		// `-archive` 照样按头部挑 wasm）。这一段之后 wasm 会装一次 —— 只拿录像不 `-play` 时不装。
		*replay = out
	}

	// 排队拿到的就是 -addr / -room / -seat / -ticket 这四样（和对局号），所以它在一切
	// 之前做完，后面的代码不知道这个客户端是排队来的还是被直接指过去的。
	var queued []byte
	if *matchURL != "" {
		if *ticketPath != "" {
			die("-match hands out its own ticket; do not also pass -ticket")
		}
		var session []byte
		who := *account
		if *signinName != "" {
			if *account != 0 {
				die("-signin and -account are two different identities; pick one")
			}
			var code int
			who, session, code = signIn(*gateURL, *signinName)
			if code != 0 {
				os.Exit(code)
			}
			fmt.Printf("client   signed in as %q: player %d\n", *signinName, who)
		}
		sim := uint32(worms.SimVersion)
		if *badVersion {
			sim++ // 排队时就说错：matchd 当场拒，不等房间握手
		}
		a, code := queueAt(*matchURL, *account, session, sim)
		if code != 0 {
			os.Exit(code)
		}
		*addr, *room, *seat, queued = a.addr, a.room, a.seat, a.ticket
		fmt.Printf("client   queued as account %d: room %d seat %d at %s battle %s\n",
			who, a.room, a.seat, a.addr, a.battle)
		// 排到了就拿对局号换名册：对手是谁、戴着什么。换不到（没登录、apid 不在）不挡打局。
		if a.battle != "" && session != nil {
			if seats, err := rosterAt(*apiURL, session, a.battle); err != nil {
				fmt.Printf("client   roster %s unavailable: %v\n", a.battle, err)
			} else {
				fmt.Printf("client   roster battle %s: %s\n", a.battle, strings.Join(seats, " "))
			}
		}
	}

	if *replay != "" && *at >= 0 {
		// 停在哪一刻只看头部 20 个字节（@16 是 tick_count）：超范围的在装 wasm 之前就拒。
		head := make([]byte, 20)
		var rerr error
		if f, oerr := os.Open(*replay); oerr == nil {
			_, rerr = io.ReadFull(f, head)
			f.Close()
		} else {
			rerr = oerr
		}
		if rerr != nil {
			die("%s: %v", *replay, rerr)
		}
		if uint32(*at) > binary.LittleEndian.Uint32(head[16:]) {
			die("-at %d is beyond the recording's %d ticks", *at, binary.LittleEndian.Uint32(head[16:]))
		}
	}

	ctx := context.Background()
	var mod *simhost.Module
	// 版本归档（§16.1）：放录像时按录像头部写的 `abi_version` 挑 wasm —— 归档里有那一份就用它，
	// 没有而录像就是当前版本就退回 `-wasm`，没有又是别的版本就拒绝（不拿新版物理跑旧版输入）。
	// 只有 `-replay` + `-archive` 走这条路；打局永远是 `-wasm` 那一份。
	if *replay != "" && *archive != "" {
		hdr := make([]byte, 12)
		f, rerr := os.Open(*replay)
		if rerr != nil {
			die("cannot read %s: %v", *replay, rerr)
		}
		_, rerr = io.ReadFull(f, hdr)
		f.Close()
		if rerr != nil {
			die("%s: %v", *replay, rerr)
		}
		var lerr error
		mod, *wasmPath, lerr = worms.LoadForReplay(ctx, *wasmPath, *archive, hdr)
		if lerr != nil {
			die("%s: %v", *replay, lerr)
		}
		fmt.Printf("replay   %s  sim %d  wasm %s\n", *replay, binary.LittleEndian.Uint32(hdr[8:]), *wasmPath)
	} else {
		var lerr error
		mod, lerr = simhost.Load(ctx, *wasmPath)
		if lerr != nil {
			die("%v", lerr)
		}
	}
	defer mod.Close(ctx)

	in, err := mod.Instance(ctx, "sim")
	if err != nil {
		die("%v", err)
	}
	sizes := mod.Sizes()

	if *replay != "" {
		playReplay(in, sizes, *replay, *expect, *at)
		return
	}

	cl := &client{
		in: in, sizes: sizes,
		addr: *addr, room: *room, seat: uint8(*seat),
		upto:     -1,
		log:      map[uint32][]byte{},
		srvMarks: map[uint32]mark{},
		myMarks:  map[uint32]mark{},
		snaps:    map[uint32][]byte{},

		comparedTicks: map[uint32]bool{},

		dropFrame: *dropFrame, skipIntent: *skipIntent, spoofSeat: *spoofSeat,
		stampBad: *stampTickFlag, rejoinAt: uint32(*rejoinAt), cmpAt: uint32(*cmpAt),
		leaveAt:      uint32(*leaveAt),
		noHashReport: *noHashReport,
		idle:         *idle,
		verbose:      *verbose,
		logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "%s  seat %d  %s\n",
				time.Now().Format("15:04:05.000"), *seat, fmt.Sprintf(format, args...))
		},
	}

	if *cmpAt > 0 && *rejoinAt >= *cmpAt && *rejoinAt > 0 {
		// 重连点在比较点之后（或同一 tick）的话，那次比较比的是一份刚
		// 装进来的快照和它自己 —— 一条永远通过的断言，而它正好长得像
		// rejoin 那道闸。
		die("-rejoin-at %d is not before -cmp-at %d, so the comparison would be vacuous",
			*rejoinAt, *cmpAt)
	}

	// `-leave-at` 是"走了不回来"，另外两个是"回来"和"待会儿比一下"。
	// 组合起来的那条路没有任何断言会被执行，而一条没有断言的闸是绿的。
	if *leaveAt > 0 && (*rejoinAt > 0 || *cmpAt > 0) {
		die("-leave-at cannot be combined with -rejoin-at or -cmp-at: " +
			"this client never comes back, so neither of those would ever run")
	}

	cl.ticket = queued
	if *ticketPath != "" {
		t, err := os.ReadFile(*ticketPath)
		if err != nil {
			die("-ticket: %v", err)
		}
		cl.ticket = t
	}
	if *ticketFlip >= 0 {
		// 证伪开关要有东西可翻。没有票的 `-ticket-flip` 什么都不做，
		// 而一条什么都不做的必须红的闸是绿的。
		if *ticketFlip >= len(cl.ticket) {
			die("-ticket-flip %d needs a -ticket of more than %d bytes (got %d)",
				*ticketFlip, *ticketFlip, len(cl.ticket))
		}
		cl.ticket[*ticketFlip] ^= 1
	}

	version := uint32(worms.SimVersion)
	if *badVersion {
		version++
	}
	behavior := sizes.GoldenHash
	if *badBehavior {
		behavior ^= 1
	}

	cl.connect(version, behavior, 0)
	if *neverReady {
		// 连上了却一直不说 `Ready`：一个握手之后卡住的客户端（还在读盘、或者只想占着席位）。
		// 坐着不动收服务端的帧，直到服务端收掉这条连接（开局前交接席位的时候它会这么做）。
		fmt.Printf("client   seat %d connected, never saying Ready\n", cl.seat)
		for {
			if _, err := cl.c.Recv(); err != nil {
				fmt.Printf("client   the server closed the connection (%v); leaving without having said Ready\n", err)
				return
			}
		}
	}
	cl.pickScript()
	cl.presend()
	cl.send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgReady})
	cl.run(version, behavior)
	cl.finish(*expect)
}

// ── 排队 ────────────────────────────────────────────────────────

type queuedSeat struct {
	addr   string
	room   uint64
	seat   int
	ticket []byte
	battle string // 对局号：拿它向 apid 换名册
}

// queueAt 在 matchd 排队，一直等到被凑进一局。第二个返回值是退出码：
// 被拒（重复排队、房间没开起来）是 2 —— 和握手级拒绝同一类：这个客户端
// 没有"答不上来"之外的结论可给。
//
// `session != nil`：带会话排队，**不报账号**（账号模式的 matchd 从会话里查是谁）。
// 否则报 `?account=`（只有 `-dev` 的 matchd 收它，别的会回 401 —— 那正是
// `acct-spoof` 那道闸要的）。两种都带 `?sim=`（客户端说的协议版本）：matchd 发现和自己的不一样
// 就当场回 426，这里退 2 —— 和握手级的 `VersionSkew` 同一类结论。
func queueAt(base string, account uint64, session []byte, sim uint32) (queuedSeat, int) {
	target := base + fmt.Sprintf("/v1/queue?sim=%d", sim)
	if session == nil {
		if account == 0 {
			die("-match needs -signin NAME or -account N")
		}
		target += fmt.Sprintf("&account=%d", account)
	}
	req, err := http.NewRequest(http.MethodPost, target, nil)
	if err != nil {
		die("%v", err)
	}
	if session != nil {
		req.Header.Set("Authorization", "Session "+hex.EncodeToString(session))
	}
	hc := &http.Client{Timeout: 5 * time.Minute}
	resp, err := hc.Do(req)
	if err != nil {
		die("cannot queue at %s: %v", base, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		die("reading the queue answer: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Printf("client   queue refused: %s  %s\n", resp.Status, strings.TrimSpace(string(body)))
		return queuedSeat{}, 2
	}
	var q queuedSeat
	var th string
	for line := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n") {
		k, v, _ := strings.Cut(line, " ")
		switch k {
		case "addr":
			q.addr = v
		case "room":
			q.room, err = strconv.ParseUint(v, 10, 64)
		case "seat":
			q.seat, err = strconv.Atoi(v)
		case "ticket":
			th = v
		case "battle":
			q.battle = v
		}
		if err != nil {
			die("the queue answer has a bad %s line: %q", k, line)
		}
	}
	if q.ticket, err = hex.DecodeString(th); err != nil || q.addr == "" || len(q.ticket) == 0 {
		die("the queue answer is incomplete: %q", body)
	}
	return q, 0
}

// rosterAt 向 apid 要一局的名册（`GET /v1/battle/roster?battle=`，带自己的会话）：每个席位一行
// `<席位> <账号> <id,id… 或 ->`，这里改成 `<席位>=<账号>:<…>` 印出来。
func rosterAt(api string, session []byte, battle string) ([]string, error) {
	req, err := http.NewRequest(http.MethodGet, api+"/v1/battle/roster?battle="+url.QueryEscape(battle), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Session "+hex.EncodeToString(session))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s  %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var seats []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n") {
		seat, rest, _ := strings.Cut(line, " ")
		who, look, _ := strings.Cut(rest, " ")
		if seat == "" || who == "" || look == "" {
			return nil, fmt.Errorf("the roster does not parse: %q", line)
		}
		seats = append(seats, seat+"="+who+":"+look)
	}
	return seats, nil
}

// signIn 在 gated 以 `dev` 平台登录，返回 player id 和会话。被拒是退出码 2。
func signIn(gate, name string) (uint64, []byte, int) {
	resp, err := http.Post(gate+"/v1/signin?platform=dev&id="+url.QueryEscape(name), "", nil)
	if err != nil {
		die("cannot sign in at %s: %v", gate, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Printf("client   signin refused: %s  %s\n", resp.Status, strings.TrimSpace(string(body)))
		return 0, nil, 2
	}
	var player uint64
	var sess string
	if _, err := fmt.Sscanf(string(body), "player %d\nsession %s", &player, &sess); err != nil {
		die("the signin answer does not parse: %q", body)
	}
	s, err := hex.DecodeString(sess)
	if err != nil || player == 0 {
		die("the signin answer is malformed: %q", body)
	}
	return player, s, 0
}

// saveReplay 是 `-fetch-replay`：拿着登录拿到的会话向 apid 要 `battle` 那一局的录像
// （`GET /v1/replay?battle=…`，只有打过那局的人拿得到），原样写进 `out`。
// apid 不给（不是自己的局、这台机器不留录像…）就把它的原话打出来、退 2 —— 和登录被拒同一个意思：
// 这个程序没拿到它要的东西，不是哪条闸没过。
func saveReplay(api string, session []byte, battle, out string) int {
	if out == "" {
		out = battle + ".wrpl"
	}
	req, err := http.NewRequest(http.MethodGet, api+"/v1/replay?battle="+url.QueryEscape(battle), nil)
	if err != nil {
		die("cannot build the replay request: %v", err)
	}
	req.Header.Set("Authorization", "Session "+hex.EncodeToString(session))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		die("cannot reach apid at %s: %v", api, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Printf("client   replay %s refused: %s  %s\n", battle, resp.Status, strings.TrimSpace(string(body)))
		return 2
	}
	if err := os.WriteFile(out, body, 0o644); err != nil {
		die("cannot write %s: %v", out, err)
	}
	fmt.Printf("client   replay %s saved to %s (%d bytes)\n", battle, out, len(body))
	return 0
}

// ── 握手 ────────────────────────────────────────────────────────

// connect 连上去并走完一次握手。`haveTick > 0` = 这是一次重连。
func (cl *client) connect(version uint32, behavior uint64, haveTick uint32) {
	// 重连时服务端可能还没收掉上一条连接（它要先看到 EOF），所以
	// `SeatTaken` 在这条路径上是**可重试**的，不是失败。等不到才是失败。
	// 认票的房间里同一个人的重连会顶掉旧连接（`RoomHost.reclaims`），走不到这里；
	// 这条留给不认票的房间。
	for attempt := range 20 {
		if attempt > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		c, err := wire.Dial(cl.addr, 5*time.Second)
		if err != nil {
			if attempt == 19 {
				die("cannot dial %s: %v", cl.addr, err)
			}
			continue
		}
		c.SetDeadlines(120*time.Second, 15*time.Second)
		cl.c = c

		// 票在 `Hello` 之前，而且**不等回执**：一张坏票换来的那条
		// `Reject` 会作为对 `Hello` 的回答被下面读到。
		if cl.ticket != nil {
			cl.send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgAuth, Payload: cl.ticket})
		}
		cl.send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHello,
			Payload: worms.Hello{
				SimVersion:   version,
				BehaviorHash: behavior,
				Room:         cl.room,
				Seat:         cl.seat,
				HaveTick:     haveTick,
			}.Encode()})

		f, err := cl.c.Recv()
		if err != nil {
			die("the server closed the connection before Welcome: %v", err)
		}
		switch f.Type {
		case wire.MsgWelcome:
			w, ok := worms.DecodeWelcome(f.Payload)
			if !ok {
				die("the Welcome is %d bytes and does not decode", len(f.Payload))
			}
			if w.Seat != cl.seat {
				die("the server seated us at %d, we asked for %d", w.Seat, cl.seat)
			}
			if haveTick == 0 {
				cl.open(w)
			} else {
				cl.resuming = true
			}
			cl.logf("welcome  seat=%d start_tick=%d map=%#x", w.Seat, w.StartTick, w.MapSeed)
			return
		case wire.MsgReject:
			r, perr := wire.ParseReject(f.Payload)
			if perr != nil {
				die("%v", perr)
			}
			if r == wire.RejectSeatTaken && haveTick > 0 {
				_ = cl.c.Close()
				continue
			}
			// 握手级拒绝。这是 §5.6 要的那一次响亮失败 —— 退出码 2，
			// 因为这个客户端没有"答不上来"之外的结论可给。
			fmt.Printf("client   Reject %s  (handshake refused)\n", r)
			os.Exit(2)
		default:
			die("the server answered Hello with %s", f.Type)
		}
	}
	die("seat %d was still taken after 20 attempts", cl.seat)
}

// open 按服务端给的那 24 个字节建局。
//
// 客户端**不自己拼** spec：收到的字节原样喂给 `sim_init`（§6.4）。自己
// 拼出来的那份和服务端差一个字节的症状就是整局不同步。
func (cl *client) open(w worms.Welcome) {
	// scratch 刷成垃圾，**而服务端那边是零**。
	//
	// 这不是防御性编程，是一道免费的闸：sim 保证从不读 scratch（§3.4），
	// 所以两边的 scratch 不同而终局哈希相同是那条保证的一次真实检验。
	// 两边都填零的那天，一次 scratch 漏读会让这一局照样全绿。
	cl.in.FillScratch()
	if err := cl.in.Open(w.Spec, w.MapSeed, w.Content); err != nil {
		die("%v", err)
	}
	cl.tick = w.StartTick
}

// pickScript 从 `sim_golden_script` 里挑出属于这个席位的那几条。
//
// 剧本的字节**走一遍生产的编解码**（`DecodeInputFrame` 解、
// `InputFrame.Encode` 编）而不是原样转发：那样第四份手抄的 20 字节布局
// 就不存在了，而字段层面的比对由 `sizes` 那道闸负责。
//
// `slot` 是**席位＝队伍**，不是虫子槽位（`turn.rs:149` `accepts_from`：
// `slot == team_of(self.worm)`），所以这个过滤就是 golden 那一局在两个
// 玩家之间天然的分工。
func (cl *client) pickScript() {
	if cl.idle {
		cl.logf("script   off (-idle): this seat sends nothing")
		return
	}
	raw := cl.in.GoldenScript()
	for off := 0; off+worms.InputFrameBytes <= len(raw); off += worms.InputFrameBytes {
		f := worms.DecodeInputFrame(raw[off : off+worms.InputFrameBytes])
		if f.Slot == cl.seat {
			cl.script = append(cl.script, f)
		}
	}
	slices.SortStableFunc(cl.script, func(a, b worms.InputFrame) int {
		return int(a.Tick) - int(b.Tick)
	})
	if len(cl.script) == 0 {
		die("sim_golden_script has no input for seat %d", cl.seat)
	}
	if cl.skipIntent > len(cl.script) {
		die("-skip-intent %d, but seat %d only has %d inputs",
			cl.skipIntent, cl.seat, len(cl.script))
	}
	ticks := make([]string, len(cl.script))
	for i, f := range cl.script {
		ticks[i] = strconv.FormatUint(uint64(f.Tick), 10)
	}
	cl.logf("script   %d input(s) at tick %s", len(cl.script), strings.Join(ticks, ","))
}

// presend 在 `Ready` 之前发掉提前量够不上的那几条。
//
// 它们**必须**在 `Ready` 之前发出去：服务端一旦开始 step，第一个窗口
// 边界就把 `confirmedUpto` 推到 11，而 golden 的第一条输入在 tick 1 上。
func (cl *client) presend() {
	for cl.sent < len(cl.script) && cl.script[cl.sent].Tick <= LeadTicks {
		cl.offer()
	}
}

// ── 主循环 ──────────────────────────────────────────────────────

func (cl *client) run(version uint32, behavior uint64) {
	for !cl.done {
		f, err := cl.c.Recv()
		if err != nil {
			if cl.done {
				return
			}
			die("the connection died at tick %d: %v", cl.tick, err)
		}
		if f.Channel != wire.ChanData {
			die("the server used channel %d, which this client does not speak", f.Channel)
		}
		cl.handle(f)
		cl.advance()
		cl.pump()
		if cl.rejoinAt > 0 && cl.tick >= cl.rejoinAt {
			cl.rejoin(version, behavior)
		}
		if cl.leaveAt > 0 && cl.tick >= cl.leaveAt {
			cl.leave()
		}
	}
}

// leave 在 `-leave-at` 那个 tick 上掉线，**而且不回来**。
//
// 它存在是为了托管那道闸：一个席位空出来，然后别人接管它。已有的
// `-rejoin-at` 是"断了再回来"，而用 shell 在合适的时候 kill 掉一个进程
// 是按墙上时间掐的 —— 那种闸会飘，而且飘的时候长得像托管坏了。
//
// 直接 `os.Exit(0)`，**不落回收场那一套判据**：这个客户端没有收场。
// 终局哈希、剧本有没有发完、回合边界比过几个 —— 每一条对一次正确的
// "走了不回来"都是红的，所以把它们跑一遍只会教人去忽略它们。
func (cl *client) leave() {
	fmt.Printf("cli      leave tick=%d  OK\n", cl.tick)
	_ = cl.c.Close()
	os.Exit(0)
}

func (cl *client) handle(f wire.Frame) {
	switch f.Type {
	case wire.MsgConfirm:
		upto, frames, err := worms.DecodeConfirm(f.Payload)
		if err != nil {
			die("%v", err)
		}
		cl.absorb(frames)
		if int64(upto) > cl.upto {
			cl.upto = int64(upto)
		}

	case wire.MsgTurnHash:
		tick, hash, segs, err := worms.DecodeHashReport(f.Payload)
		if err != nil {
			die("%v", err)
		}
		cl.srvMarks[tick] = mark{hash: hash, segs: segs}
		if m, ok := cl.myMarks[tick]; ok {
			cl.compare(tick, m, cl.srvMarks[tick])
		}

	case wire.MsgSnapshot:
		tick, state, err := worms.DecodeSnapshot(f.Payload)
		if err != nil {
			die("%v", err)
		}
		if cl.resuming {
			cl.load(tick, state)
			return
		}
		cl.snaps[tick] = append([]byte(nil), state...)
		if tick == cl.cmpAt && cl.cmpState != nil && !cl.cmpDone {
			cl.compareState(tick)
		}

	case wire.MsgReject:
		r, perr := wire.ParseReject(f.Payload)
		if perr != nil {
			die("%v", perr)
		}
		cl.rejects = append(cl.rejects, r.String())
		fmt.Printf("client   Reject %s\n", r)
		if r.Fatal() {
			os.Exit(2)
		}

	case wire.MsgBye:
		timeout, winner, err := worms.DecodeBye(f.Payload)
		if err != nil {
			die("%v", err)
		}
		cl.byeWinner, cl.done = winner, true
		cl.logf("bye      winner=%d timeout=%v at tick %d", winner, timeout, cl.tick)

	default:
		// 服务端发来一个只该由客户端发的类型，或者一个没人认识的类型码。
		// 安静忽略的那天，一个把方向搞反了的服务端会以为自己在工作。
		die("the server sent %s, which only a client sends", f.Type)
	}
}

// absorb 把一批权威帧按 tick 装进本地日志。
//
// 帧**可以带着超过 `upto` 的 tick**：`upto` 是一个许可，帧是一批事实
// （见 `worms.LockstepRoom.confirm`）。所以这里按帧自己的 tick 入桶，
// 不看 `upto`。
func (cl *client) absorb(frames []byte) {
	for off := 0; off+worms.InputFrameBytes <= len(frames); off += worms.InputFrameBytes {
		b := frames[off : off+worms.InputFrameBytes]
		cl.framesSeen++
		if cl.dropFrame == cl.framesSeen {
			cl.logf("drop     frame %d (tick %d) — on purpose",
				cl.framesSeen, binary.LittleEndian.Uint32(b))
			continue
		}
		t := binary.LittleEndian.Uint32(b)
		if t < cl.tick {
			// 服务端许诺过"tick <= upto 的集合已经终局"，所以一帧落在
			// 已经 step 过的 tick 上意味着那个许诺被撕毁了。响亮地说。
			die("an authoritative frame is stamped for tick %d, which this client "+
				"already stepped (it is at %d)", t, cl.tick)
		}
		cl.log[t] = append(cl.log[t], b...)
	}
}

// advance 在许可范围内 step 到底 —— 或者到这一局结束为止。
//
// ## 为什么循环条件里有 `!cl.over`
//
// 许可（`upto`）可以指到这一局结束之后：`worms.LockstepRoom.windowUpto`
// 只在 `RoomConfig.Ticks > 0` 时把许可夹到终点，而一局**在 tick 上限
// 之前**就被 `GameOver` 结束掉的时候，服务端早就许诺到了更远的地方。
// 那段注释写的正是这件事：客户端靠**它自己的**事件流认 `GameOver`
// 并停下。
//
// 在 bot 上线之前没有一局会走到这里 —— golden 跑满 1000 tick 收场，
// 从来不 `GameOver`。症状是客户端比服务端多跑几个 tick，而那几个 tick
// 里服务端一帧权威输入都不会再发，于是客户端算的是一个没有任何人认可
// 的局面，表现为一个"差一点"的终局哈希。
func (cl *client) advance() {
	for int64(cl.tick) <= cl.upto && !cl.over {
		t := cl.tick
		evs, err := cl.in.Step(cl.log[t])
		if err != nil {
			die("%v", err)
		}
		cl.tick = t + 1
		if st := cl.in.SimTick(); st != cl.tick {
			die("this client stepped %d ticks but sim says %d", cl.tick, st)
		}
		delete(cl.log, t)

		for _, e := range evs {
			if e.Kind == worms.EvTurnEnded {
				cl.turnBoundary(cl.tick)
			}
		}
		cl.checkSnapshot(cl.tick)
		// 刹车在回合边界**之后**：`GameOver` 和 `TurnEnded` 可以落在同一个
		// tick 上，而少自报一个边界的后果是收场时那条"服务端报了 N 个，
		// 只比了 N-1 个" —— 一次指向"客户端没跑到那里"的红，而原因是
		// 这几行的顺序。
		for _, e := range evs {
			if e.Kind == worms.EvGameOver {
				cl.over = true
			}
		}
	}
}

// turnBoundary 自报这个 tick 的哈希，并和服务端那份比。
func (cl *client) turnBoundary(tick uint32) {
	m := mark{hash: cl.in.Hash(), segs: cl.in.Segments()}
	cl.myMarks[tick] = m
	if !cl.noHashReport {
		cl.send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgHashReport,
			Payload: worms.EncodeHashReport(tick, m.hash, m.segs)})
	}
	if cl.verbose {
		cl.logf("turn     tick=%-5d hash=%#016x", tick, m.hash)
	}
	if s, ok := cl.srvMarks[tick]; ok {
		cl.compare(tick, m, s)
	}
}

// compare 比一个回合边界，并在不符时说出**哪一段**不一样。
//
// §3.5b 的分段哈希就是为这一刻存在的：一句"总哈希不等"只能说明散了。
func (cl *client) compare(tick uint32, mine, theirs mark) {
	if cl.comparedTicks[tick] {
		return
	}
	cl.comparedTicks[tick] = true
	if mine.hash == theirs.hash {
		return
	}
	cl.fail("tick %d: my hash %#016x != the server's %#016x", tick, mine.hash, theirs.hash)
	if len(mine.segs) != len(theirs.segs) {
		cl.fail("tick %d: the server reported %d segments, this client has %d",
			tick, len(theirs.segs), len(mine.segs))
		return
	}
	var bad []string
	for i := range mine.segs {
		if mine.segs[i] != theirs.segs[i] {
			bad = append(bad, fmt.Sprintf("%s %#016x vs %#016x",
				cl.in.SegmentName(i), mine.segs[i], theirs.segs[i]))
		}
	}
	if len(bad) == 0 {
		cl.fail("tick %d: the totals differ but every segment matches "+
			"— SEGMENT_BOUNDS misses bytes", tick)
		return
	}
	cl.fail("tick %d diverged segments: %s", tick, strings.Join(bad, "  "))
}

// checkSnapshot 记下 `-cmp-at` 那个 tick 上本地的 `State`，并在服务端那
// 一份已经到了的时候当场比。
//
// 两个方向都要能先到：客户端被允许领先服务端 `Delay-1` 个 tick，所以它
// 走到 `cmp_at` 的时候那条 `Snapshot` 常常还在路上。写成"到了那个 tick
// 快照必须已经在手里"的那天，这道闸会在一个完全正确的实现上变红 ——
// 而一条会假阳的闸最后总是被人加上 `|| true`。
func (cl *client) checkSnapshot(tick uint32) {
	if cl.cmpAt == 0 || tick != cl.cmpAt || cl.cmpDone {
		return
	}
	// `StateBytes` 指向线性内存，下一次 `Step` 就会改写它 —— 必须拷。
	cl.cmpState = append([]byte(nil), cl.in.StateBytes()...)
	if _, ok := cl.snaps[tick]; ok {
		cl.compareState(tick)
	}
}

// compareState 和服务端的快照逐字节比。
//
// **逐字节**，不是比哈希：哈希只覆盖 `SEGMENT_BOUNDS` 圈住的那些字节，
// 而 rejoin 那道闸要问的恰恰是"有没有字节不在任何分段里"（一次跨局
// 残留最可能就藏在那里）。
func (cl *client) compareState(tick uint32) {
	cl.cmpDone = true
	want, got := cl.snaps[tick], cl.cmpState
	if len(got) != len(want) {
		cl.fail("tick %d: the snapshot is %d bytes, State is %d", tick, len(want), len(got))
		return
	}
	diff, first := 0, -1
	for i := range got {
		if got[i] != want[i] {
			diff++
			if first < 0 {
				first = i
			}
		}
	}
	if diff != 0 {
		cl.fail("tick %d: %d of %d State bytes differ, the first at offset %d",
			tick, diff, len(got), first)
		return
	}
	fmt.Printf("client   cmp   tick=%d  %d bytes identical  OK\n", tick, len(got))
}

// pump 把到期的剧本意图发出去。
func (cl *client) pump() {
	for cl.sent < len(cl.script) {
		if cl.script[cl.sent].Tick > cl.tick+LeadTicks {
			break
		}
		cl.offer()
	}
	// 两个证伪开关。都发**额外**的一帧，不改剧本里的任何一条 ——
	// `-spoof-seat` 那道闸要求"这一局仍然以 M0_HASH 结束"，而被拒绝的
	// 帧不进权威日志，所以终局哈希本来就不该变。
	if cl.spoofSeat >= 0 && cl.tick >= spoofTick {
		cl.sendRaw(worms.InputFrame{Kind: worms.IntentAim, Slot: uint8(cl.spoofSeat)})
		cl.spoofSeat = -1
	}
	if cl.stampBad && cl.tick >= stampTick {
		cl.sendRaw(worms.InputFrame{Tick: 1, Kind: worms.IntentAim})
		cl.stampBad = false
	}
}

// offer 把剧本里下一条交出去 —— 或者，如果它正是 `-skip-intent` 指名的
// 那一条，刻意不交。
//
// **两条发送路径（`presend` 和 `pump`）共用这一个决定。** 各自判一次的
// 那天，`-skip-intent 1` 在 `presend` 那条路上被忽略（golden 里席位 0 的
// 前五条输入都在 tick 60 以内，所以第一条总是走 presend），而症状是一道
// **必须红**的闸安静地变绿 —— 实测如此。
//
// `slot` 填 0：定序和席位归属是服务端的职责（§5.2），客户端填非零值会
// 换来一次 `Reject(NotYourSeat)`，而那正是 `-spoof-seat` 那道闸的内容。
func (cl *client) offer() {
	f := cl.script[cl.sent]
	cl.sent++
	if cl.skipIntent == cl.sent {
		cl.logf("skip     intent %d (tick %d) — on purpose", cl.sent, f.Tick)
		return
	}
	f.Slot = 0
	cl.sendRaw(f)
}

func (cl *client) sendRaw(f worms.InputFrame) {
	b := make([]byte, worms.InputFrameBytes)
	f.Encode(b)
	cl.send(wire.Frame{Channel: wire.ChanData, Type: wire.MsgIntent, Payload: b})
}

func (cl *client) send(f wire.Frame) {
	if err := cl.c.Send(f); err != nil {
		die("cannot send %s at tick %d: %v", f.Type, cl.tick, err)
	}
}

// ── 重连（§7.2 第五层的客户端那一半）──────────────────────────

func (cl *client) rejoin(version uint32, behavior uint64) {
	at := cl.tick
	cl.rejoinAt = 0
	cl.logf("rejoin   dropping the connection at tick %d", at)
	_ = cl.c.Close()
	// 服务端在这期间**继续 step**。那正是这道闸的内容：重连拿到的不是
	// 一份暂停的世界，是一份已经往前走了的世界。
	cl.connect(version, behavior, at)
	cl.pickUpState()
}

// load 装一份服务端快照。
func (cl *client) load(tick uint32, state []byte) {
	// 装之前把 scratch 刷成垃圾：一份快照要能在一个**脏实例**上接着跑。
	cl.in.FillScratch()
	if err := cl.in.LoadState(state); err != nil {
		die("%v", err)
	}
	if st := cl.in.SimTick(); st != tick {
		die("the snapshot says tick %d but the State in it says %d", tick, st)
	}
	cl.tick, cl.resuming, cl.resumedAt = tick, false, tick
	cl.upto = int64(tick) - 1
	cl.log = map[uint32][]byte{}
	cl.logf("resume   loaded %d bytes at tick %d", len(state), tick)
}

// pickUpState 读到重连那一刻的 `Snapshot` + `Confirm` 为止。
//
// 这两条是服务端在 `Resume` 里一起发的，所以这里刻意**不**回主循环：
// 主循环会在收到 `Confirm` 之后立刻开始 step，而那要求状态已经装好了。
func (cl *client) pickUpState() {
	for cl.resuming || cl.upto < int64(cl.tick) {
		f, err := cl.c.Recv()
		if err != nil {
			die("the server closed the connection during resume: %v", err)
		}
		cl.handle(f)
		if cl.done {
			return
		}
	}
}

// ── 收场 ────────────────────────────────────────────────────────

func (cl *client) finish(expect string) {
	hash := cl.in.Hash()
	compared := len(cl.comparedTicks)
	fmt.Printf("client   seat=%d tick=%d hash=%#016x winner=%d turns=%d rejects=%d\n",
		cl.seat, cl.tick, hash, cl.byeWinner, compared, len(cl.rejects))

	// 服务端报过的每一个回合边界都必须被比过。少比一个的那天，一次
	// 分叉会因为"客户端没跑到那里"而无声无息。
	if compared != len(cl.srvMarks) {
		cl.fail("the server reported %d turn boundaries but only %d were compared",
			len(cl.srvMarks), compared)
	}
	if compared == 0 {
		cl.fail("not a single turn boundary was compared — " +
			"a match with no turn change has a perfectly stable hash")
	}
	if cl.cmpAt > 0 && cl.tick < cl.cmpAt {
		cl.fail("-cmp-at %d never happened, this client stopped at tick %d",
			cl.cmpAt, cl.tick)
	}
	if cl.cmpAt > 0 && !cl.cmpDone {
		cl.fail("-cmp-at %d asked for a byte-for-byte comparison but the server "+
			"never sent a Snapshot for that tick (run roomd -snapshot-at %d)",
			cl.cmpAt, cl.cmpAt)
	}
	if cl.sent != len(cl.script) {
		cl.fail("only %d of %d script inputs were sent", cl.sent, len(cl.script))
	}
	if expect != "" {
		want, err := wantHash(expect, cl.sizes.GoldenHash)
		if err != nil {
			die("-expect: %v", err)
		}
		if hash != want {
			cl.fail("the final hash is %#016x, want %#016x", hash, want)
		} else {
			fmt.Printf("client   hash  %#016x  OK\n", hash)
		}
	}
	// 一个行为正确的客户端**从来不会**收到 Reject。收到过就是红的 ——
	// 哪怕它是某个证伪开关故意换来的（那正是那条闸的内容）。
	for _, r := range cl.rejects {
		cl.fail("the server rejected a message: %s", r)
	}

	if len(cl.fails) > 0 {
		for _, f := range cl.fails {
			fmt.Printf("client   FAIL  %s\n", f)
		}
		os.Exit(1)
	}
	fmt.Printf("client   seat %d  %d turns  OK\n", cl.seat, compared)
}

func (cl *client) fail(format string, args ...any) {
	cl.fails = append(cl.fails, fmt.Sprintf(format, args...))
}

// ── `-replay`：在另一个进程里放一份录像 ────────────────────────

// replayWorn 打出录像里每个席位开局那刻戴着什么（版本 3 才有；一席一行，没戴是 `-`）。
func replayWorn(worn [][]string) {
	for seat, ids := range worn {
		look := "-"
		if len(ids) > 0 {
			look = strings.Join(ids, ",")
		}
		fmt.Printf("replay   seat %d wears %s\n", seat, look)
	}
}

// playReplay 是 `replay` 那道闸的后半：服务端录的 `.wrpl` 在一个**全新
// 的进程、全新的 wazero 实例**上放出同一个哈希。
//
// 同进程里放的话，它证明不了"录像是自足的" —— 上一局留在实例里的字节
// 可能正好补上了录像里缺的东西。
func playReplay(in *simhost.Instance, sizes simhost.Sizes, path, expect string, at int) {
	file, err := os.ReadFile(path)
	if err != nil {
		die("cannot read %s: %v", path, err)
	}
	if uint64(len(file)) > uint64(^uint32(0)) {
		die("%s exceeds the maximum WASM replay size", path)
	}
	hdr, body, content, worn, err := worms.SplitReplay(in, file)
	if err != nil {
		die("%s: %v", path, err)
	}
	n := uint32(len(body) / worms.InputFrameBytes)

	if at >= 0 {
		// 停在第 N tick：同一条 drive，只是 until 不同。不比头部的期望哈希 —— 那是终局的。
		code, a, b := in.ReplayOpen(hdr, body, content)
		if code < 0 {
			fmt.Printf("replay   FAIL  %s  %s (%#016x vs %#016x)\n", path, in.ReplayErrorName(code), a, b)
			os.Exit(1)
		}
		stopped := in.ReplayDriveUntil(body, uint32(at))
		fmt.Printf("replay   stopped at tick %d  hash=%#016x  (%s, %d frames)\n", stopped, in.Hash(), path, n)
		wormLine(in)
		replayWorn(worn)
		return
	}

	code, got, exp := in.ReplayRun(hdr, body, content)
	if code < 0 {
		fmt.Printf("replay   FAIL  %s  header says %#016x, sim computed %#016x\n",
			in.ReplayErrorName(code), got, exp)
		os.Exit(1)
	}
	fmt.Printf("replay   %s  %d frames  %d ticks  hash=%#016x\n",
		path, n, binary.LittleEndian.Uint32(file[16:]), got)
	replayWorn(worn)

	// 头部自己声明的 `expected_hash` 已经由 `sim_replay_run` 比过了
	// （那是容器格式的自洽性）。`-expect golden` 比的是另一件事：
	// **那一局是不是 golden 那一局** —— 一个住在 sim 里的常量。
	if expect != "" {
		want, err := wantHash(expect, sizes.GoldenHash)
		if err != nil {
			die("-expect: %v", err)
		}
		if got != want {
			fmt.Printf("replay   FAIL  %#016x != %#016x\n", got, want)
			os.Exit(1)
		}
	}
	fmt.Printf("replay   hash  %#016x  OK\n", got)
}

// wormLine 打出这一刻活着的虫子：每队一行，`t0: s0 100hp@(x,y) …`。
func wormLine(in *simhost.Instance) {
	byTeam := map[int][]simhost.WormSummary{}
	for _, w := range in.Worms() {
		byTeam[w.Team] = append(byTeam[w.Team], w)
	}
	teams := make([]int, 0, len(byTeam))
	for t := range byTeam {
		teams = append(teams, t)
	}
	sort.Ints(teams)
	for _, t := range teams {
		parts := make([]string, 0, len(byTeam[t]))
		for _, w := range byTeam[t] {
			parts = append(parts, fmt.Sprintf("s%d %dhp@(%d,%d)", w.Slot, w.Hp, w.X, w.Y))
		}
		fmt.Printf("replay   worms  t%d: %s\n", t, strings.Join(parts, " "))
	}
}

func wantHash(spec string, golden uint64) (uint64, error) {
	if spec == "golden" {
		return golden, nil
	}
	return strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(spec, "0x"), "0X"), 16, 64)
}

// die 是"这个程序答不了那个问题"（退出码 2）。闸失败是 1，见文件顶部。
func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "roomcli: %s\n", fmt.Sprintf(format, args...))
	os.Exit(2)
}
