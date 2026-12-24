// `roomd` 是一局爆爆小队的房间服务器（M4 第一刀，无头）。
//
// 它自己 listen、开一个房间、等席位坐满、跑完、打印终局哈希。
// gate / match / 大厅都是 M5 —— 这一刀里房间靠命令行开。
//
// ## 跑法
//
//	cargo build --release -p sim-ffi --target wasm32-unknown-unknown
//	go run ./hosts/roomd -v -expect golden
//	go run ./hosts/roomcli -seat 0 &
//	go run ./hosts/roomcli -seat 1
//
// `-v` 会打印 arena 布局、确认窗口、以及每个回合边界的哈希。那不是
// 调试噪声：§3.5 那条 —— 一个从不换手、谁也不掉血的场景的哈希一样
// 稳定，所以"这一局真的在打"需要人看一眼。
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/roomutil"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

func main() {
	wasmPath := flag.String("wasm", simhost.DefaultWasmPath(), "path to sim_ffi.wasm")
	listen := flag.String("listen", "127.0.0.1:7801", "address to listen on")
	addrFile := flag.String("addr-file", "",
		"write the address actually listening on to this file (for a parent that passed :0)")
	room := flag.Uint64("room", 1, "room id; clients must say the same one in Hello")
	seats := flag.Int("seats", 2, "how many seats this match has")
	hz := flag.Int("hz", worms.TickHz,
		"simulation rate; 0 = unthrottled (unsuitable for live intents)")
	ticks := flag.Uint("ticks", 0,
		"stop after this many ticks (0 = use sim_golden_ticks())")
	seed := flag.String("seed", "", "battle seed in hex (empty = sim_golden_seed())")
	mapSeed := flag.String("map-seed", "", "map seed in hex (empty = sim_golden_map_seed())")
	snapshotAt := flag.String("snapshot-at", "",
		"comma-separated ticks at which to broadcast a Snapshot (for the rejoin gate)")
	record := flag.String("record", "", "write the match to this .wrpl file")
	wornFlag := flag.String("worn", "", "what each seat wears when the match starts, from matchd: "+
		"seats separated by commas, one seat's cosmetic ids by colons (recorded as container version 3)")
	expect := flag.String("expect", "",
		`require this final hash: a hex value, or "golden" for sim_golden_hash()`)
	sizesOnly := flag.Bool("sizes", false,
		"check the host's protocol mirror against sim_*_size() and exit")
	allowTakeover := flag.Bool("allow-takeover", false,
		"let a fresh client take over a seat that is currently empty, mid-match. "+
			"Without -ticket-key this widens an existing hole (anyone can claim any "+
			"empty seat); with it, the taker's ticket must also carry the takeover "+
			"capability — see core.RoomSpec.AllowTakeover")
	ticketKey := flag.String("ticket-key", "",
		"the gate's public key file (hex, from `gated -genkey`); every client must "+
			"then send a ticket signed by it, for this room and its own seat")
	abandonAfter := flag.Duration("abandon-after", 0,
		"hand a seat to a bot once it has been disconnected this long after the match "+
			"started, or never showed up after the room opened (0 = never). Needs a -bot "+
			"ticket for every seat, and turns on -allow-takeover")
	botSeatExe := flag.String("bot-seat", "", "the bot-seat binary this room launches its bots with")
	// 前奏和应着都默认开（2026-12-18，用户定）：托管 bot 开火前会先走或跳一步，动之前算一遍
	// 对手的回击。粗网格上量过是正的（560 : 464），代价是一次决策最长约 83 ms（只站着打是
	// 几毫秒）；想的时间从提前量里扣。`-bot-preludes=false` / `-bot-reply=false` 关掉。
	botPreludes := flag.Bool("bot-preludes", true,
		"allow room-managed bots to move before firing; -bot-preludes=false turns it off")
	botReply := flag.Bool("bot-reply", true,
		"have room-managed bots search the opponent's best answer before moving (needs -bot-preludes, "+
			"and a -bot-nodes that covers the search or 0); -bot-reply=false turns it off")
	botRope := flag.Bool("bot-rope", false,
		"have room-managed bots also try a rope throw before firing (needs -bot-preludes)")
	botNodes := flag.Uint("bot-nodes", 0, "max rollouts per managed bot decision (0 = whole search)")
	botNoise := flag.Uint("bot-noise", 0, "shake the aim of room-managed bots by up to this many angle steps "+
		"(1024 steps to a circle; 0 = every shot lands where the search said). Measured 2026-12-21: a steady "+
		"bot beats one shaken by 8 in 91% of games, by 16 in 98% — this is the difficulty knob")
	bots := botTickets{}
	flag.Var(bots, "bot", "SEAT=TICKETFILE: the ticket a bot uses if it ever sits in this "+
		"seat (repeatable)")
	fill := flag.String("fill", "",
		"comma-separated seats that bots take from the start (each needs a -bot ticket)")
	rulesPath := flag.String("rules", "",
		"a rules and weapon settings file (`key = value` lines, see content/rules-example.txt) "+
			"applied over the default content and sent in Welcome")
	battleID := flag.String("battle-id", "", "this match's battle_record id (from matchd)")
	settleURL := flag.String("settle", "", "apid's address: report the outcome there when the match ends")
	serviceTok := flag.String("service-token", "", "the service credential for -settle")
	verbose := flag.Bool("v", false, "print the layout, the window and every turn hash")
	flag.Parse()
	if *botNodes > uint(^uint32(0)) {
		die("-bot-nodes must fit in 32 bits")
	}
	if *botNoise > uint(^uint16(0)) {
		die("-bot-noise must fit in 16 bits")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mod, err := simhost.Load(ctx, *wasmPath)
	if err != nil {
		die("%v", err)
	}
	defer mod.Close(context.Background())

	// §3.3：sim 不许有任何导入。宿主自己也查一遍 —— 这是 `imports`
	// 那道闸在 `roomd` 这条路径上的复查，而不是对它的替代。
	if imp := mod.Imports(); len(imp) != 0 {
		die("sim_ffi.wasm imports %d function(s): %s — it must import nothing",
			len(imp), strings.Join(imp, " "))
	}

	sizes := mod.Sizes()
	in, err := mod.Instance(ctx, "sim")
	if err != nil {
		die("%v", err)
	}

	if *sizesOnly {
		sizesGate(mod, in, sizes)
		return
	}

	cfg := worms.RoomConfig{
		RoomID:  *room,
		Seats:   *seats,
		Spec:    worms.GoldenSpec(pickSeed(*seed, sizes.GoldenSeed)),
		MapSeed: pickSeed(*mapSeed, sizes.GoldenMapSeed),
		Ticks:   uint32(*ticks),
		Verbose: *verbose,
		Logf:    logf,
	}
	if cfg.Ticks == 0 {
		cfg.Ticks = sizes.GoldenTicks
	}
	if *rulesPath != "" {
		text, err := os.ReadFile(*rulesPath)
		if err != nil {
			die("-rules: %v", err)
		}
		content, err := in.DefaultContent()
		if err != nil {
			die("%v", err)
		}
		if cfg.Content, err = in.ApplyRulesText(content, text); err != nil {
			die("-rules %s: %v", *rulesPath, err)
		}
		logf("rules    %s applied over the default content", *rulesPath)
	}
	cfg.SnapshotAt, err = parseTicks(*snapshotAt)
	if err != nil {
		die("-snapshot-at: %v", err)
	}

	logic, err := worms.NewLockstepRoom(in, cfg)
	if err != nil {
		die("%v", err)
	}

	var rec core.Recorder
	if *record != "" {
		r := worms.NewInputOnlyRecorder(in, *record, logf)
		r.SetScenario(cfg.Spec, cfg.MapSeed, cfg.Content)
		// 戴着什么跟着录像走（版本 3）。写不成一块的表不挡开局：当作不知道，录像仍是版本 1 / 2。
		if *wornFlag != "" {
			if worn := worms.WornList(strings.Split(*wornFlag, ",")); worn != nil {
				r.SetWorn(worn)
			} else {
				logf("worn     -worn %q cannot be recorded, ignored", *wornFlag)
			}
		}
		rec = r
	}

	// 托管的配置在开端口之前就查完：一个"会把席位交给 bot、但那个席位
	// 没有 bot 票"的房间，那条策略在那个席位上是一条永远不被执行的分支 ——
	// 而它在一局打到一半的时候才会被发现。
	fillSeats, err := parseSeats(*fill)
	if err != nil {
		die("-fill: %v", err)
	}
	for s := range fillSeats {
		if _, ok := bots[s]; !ok {
			die("-fill %d: that seat has no -bot ticket", s)
		}
	}
	if (*abandonAfter > 0 || len(bots) > 0) && *botSeatExe == "" {
		die("-abandon-after / -bot need -bot-seat (the binary to launch bots with)")
	}
	for s := range bots {
		if s >= cfg.Seats {
			die("-bot %d: this room has %d seats", s, cfg.Seats)
		}
	}
	if *abandonAfter > 0 {
		for s := 0; s < cfg.Seats; s++ {
			if _, ok := bots[s]; !ok {
				die("-abandon-after needs a -bot ticket for every seat; seat %d has none", s)
			}
		}
		*allowTakeover = true
	}

	var pub []byte
	if *ticketKey != "" {
		if pub, err = wire.LoadTicketPublicKey(*ticketKey); err != nil {
			die("-ticket-key: %v", err)
		}
	} else if *allowTakeover {
		// 不是 die：闸 18 就跑这个组合，它要验的是"能力在"。但这个组合
		// 一定要在日志里留下一句话 —— 一个安静的洞比一个吵的洞更糟。
		logf("WARNING  -allow-takeover without -ticket-key: anyone who can reach "+
			"%s can claim any empty seat mid-match", *listen)
	}

	host, err := core.NewRoomHost(core.RoomSpec{
		RoomID:        cfg.RoomID,
		Seats:         cfg.Seats,
		Ticks:         cfg.Ticks,
		Verbose:       *verbose,
		AllowTakeover: *allowTakeover,
		TicketKey:     pub,
		AbandonAfter:  *abandonAfter,
	}, logic, core.NewLockstepDriver(*hz), rec, logf)
	if err != nil {
		die("%v", err)
	}

	ln, err := wire.Listen(*listen)
	if err != nil {
		die("%v", err)
	}
	logf("listen   %s  room=%d seats=%d ticks=%d hz=%d takeover=%v tickets=%v",
		ln.Addr(), cfg.RoomID, cfg.Seats, cfg.Ticks, *hz, *allowTakeover, pub != nil)
	// 端口是内核挑的（`-listen 127.0.0.1:0`）时，父进程只能从这里知道地址：文件一出现就是在听的、
	// 而且是写完的（先写旁边的 `.tmp` 再改名过来，读的一方不会读到半个地址）。
	if *addrFile != "" {
		tmp := *addrFile + ".tmp"
		if err := os.WriteFile(tmp, []byte(ln.Addr().String()+"\n"), 0o600); err != nil {
			die("cannot write %s: %v", tmp, err)
		}
		if err := os.Rename(tmp, *addrFile); err != nil {
			die("cannot rename %s to %s: %v", tmp, *addrFile, err)
		}
	}
	if *verbose {
		base, total := in.Layout()
		logf("arena    base=%#x total=%d bytes  state=%d scratch=%d events=%d(cap %d)",
			base, total, sizes.State, sizes.Scratch, sizes.EventBuf, sizes.EventCap())
		logf("sim      version=%d behavior=%#016x segments=%d exports=%d",
			sizes.Version, sizes.GoldenHash, sizes.SegmentCount, mod.Exports())
	}
	go accept(ln, host)

	// bot 和这个房间在同一台机器上，它拨的地址要拨得通：听的是"所有网卡"（`0.0.0.0` / `[::]`）时 `ln.Addr()` 是那个
	// 没法拨的地址（Windows 上拨 `[::]:端口` 失败，bot 一个都进不来），换成 127.0.0.1 + 同一个端口。
	var workers *roomutil.Bots
	if len(bots) > 0 {
		workers = roomutil.NewBots(*botSeatExe, loopbackIfUnspecified(ln.Addr().String()), cfg.RoomID, bots,
			roomutil.BotOptions{Preludes: *botPreludes, Reply: *botReply, Rope: *botRope, Nodes: *botNodes, Noise: uint16(*botNoise)}, logf)
		// 开局之后断开的席位，bot 接手时要等快照；开局之前就没来的，bot 要说 `Ready`。
		host.OnAbandoned(func(seat int, started bool) { workers.Spawn(seat, started) })
		for s := range fillSeats {
			workers.Spawn(s, false)
		}
	}

	out, runErr := host.Run(ctx)
	_ = ln.Close()
	if workers != nil {
		// bot 收到 `Bye` 自己会退。等它们打完收场那几行，免得最后一行
		// （"server tick=…"）出现在 bot 的输出前面。
		workers.Stop(5 * time.Second)
	}

	fmt.Printf("server   tick=%d hash=%#016x winner=%d diverged=%d rejects=%d\n",
		out.Tick, out.Hash, out.Winner, logic.Diverged(), host.Rejects())
	if *settleURL != "" && *battleID != "" && runErr == nil {
		if cred, err := roomutil.ReadCredential(*serviceTok); err != nil {
			logf("settle   %s: %v", *battleID, err)
		} else {
			roomutil.Settle(logf, *settleURL, *battleID, cred, out)
		}
	}
	if runErr != nil {
		die("the match failed: %v", runErr)
	}
	if out.Timeout {
		die("the match was closed by a host gate, not by the game")
	}

	// 终局判据。`-expect golden` 比的是 **sim 里写死的那个常量**，不是
	// 服务端自己算出来的数 —— 一份自己算出期望答案再和自己比的东西
	// 永远通过。
	if *expect != "" {
		want, err := wantHash(*expect, sizes.GoldenHash)
		if err != nil {
			die("-expect: %v", err)
		}
		if out.Hash != want {
			fmt.Printf("server   FAIL  %#016x != %#016x\n", out.Hash, want)
			os.Exit(1)
		}
		fmt.Printf("server   hash  %#016x  OK\n", out.Hash)
	}
	if logic.Diverged() != 0 {
		fmt.Printf("server   FAIL  %d client hash report(s) did not match\n", logic.Diverged())
		os.Exit(1)
	}
}

// sizesGate 是 `sizes` 那道闸：宿主那份手抄的协议镜像和 `sim_*_size()`
// 逐个对，事件 kind 表两个方向都对。
//
// 它为什么存在：§5.4 的数据平面是 Pod 内存布局，没有翻译层，所以一个
// 宿主侧写错的尺寸不会报错 —— 它会让每一帧都偏移几个字节，而症状是一个
// 对不上的哈希。那条诊断指向物理（"网络不同步？"），而原因是一个常数。
//
// 它**不比对自己算出来的数**：每一条都和 sim 导出的那个函数比。
func sizesGate(mod *simhost.Module, in *simhost.Instance, sizes simhost.Sizes) {
	bad := worms.CheckMirror(sizes)
	bad = append(bad, worms.CheckKinds(in)...)
	if imp := mod.Imports(); len(imp) != 0 {
		bad = append(bad, fmt.Sprintf("sim_ffi.wasm imports %d function(s): %s",
			len(imp), strings.Join(imp, " ")))
	}
	fmt.Printf("sizes    version=%d input_frame=%d event=%d spec=%d events=%d(cap %d)\n",
		sizes.Version, sizes.InputFrame, sizes.Event, sizes.Spec,
		sizes.EventBuf, sizes.EventCap())
	fmt.Printf("sizes    state=%d scratch=%d teams=%d worms=%d weapons=%d segments=%d\n",
		sizes.State, sizes.Scratch, sizes.MaxTeams, sizes.MaxWorms,
		sizes.MaxWeapons, sizes.SegmentCount)
	fmt.Printf("sizes    golden ticks=%d seed=%#x map=%#x hash=%#016x\n",
		sizes.GoldenTicks, sizes.GoldenSeed, sizes.GoldenMapSeed, sizes.GoldenHash)
	if len(bad) != 0 {
		for _, b := range bad {
			fmt.Printf("sizes    FAIL  %s\n", b)
		}
		os.Exit(1)
	}
	fmt.Printf("sizes    %d exports, no imports, the mirror matches  OK\n", mod.Exports())
}

// accept 把每一条新连接交给房间。
//
// 它**不做握手**：席位占用是房间状态，而房间状态只属于 `Run` 那个
// goroutine（§7.2 第一层）。`Join` 只起读写两个 goroutine，让第一条
// `Hello` 自己走进队列。
func accept(ln net.Listener, host *core.RoomHost) {
	for {
		raw, err := ln.Accept()
		if err != nil {
			return // 房间收场时 listener 被关掉，这是正常退出。
		}
		host.Join(wire.NewConn(raw))
	}
}

func pickSeed(hex string, fallback uint64) uint64 {
	if hex == "" {
		return fallback
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(hex, "0x"), "0X"), 16, 64)
	if err != nil {
		die("%q is not a hex seed: %v", hex, err)
	}
	return v
}

func wantHash(spec string, golden uint64) (uint64, error) {
	if spec == "golden" {
		return golden, nil
	}
	return strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(spec, "0x"), "0X"), 16, 64)
}

func parseSeats(csv string) (map[int]bool, error) {
	out := map[int]bool{}
	for part := range strings.SplitSeq(csv, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 {
			return nil, fmt.Errorf("%q is not a seat", part)
		}
		out[v] = true
	}
	return out, nil
}

func parseTicks(csv string) ([]uint32, error) {
	if csv == "" {
		return nil, nil
	}
	var out []uint32
	for part := range strings.SplitSeq(csv, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%q is not a tick: %w", part, err)
		}
		out = append(out, uint32(v))
	}
	return out, nil
}

// logf 带毫秒时间戳 —— 一次重连的诊断第一句话是"它什么时候掉的"。
func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n",
		time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

// die 是宿主自己没跑起来时的出口（退出码 2）。
//
// 和闸失败（退出码 1）的区别：1 说"sim 或者协议不对"，2 说"这个程序
// 没法回答那个问题"。证伪闸要求区分这两件事 —— `-bad-version` 那条闸
// 断言客户端 exit 2 **而服务端活着**，而如果两种失败共用一个退出码，
// 那条断言就没有意义。
func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "roomd: %s\n", fmt.Sprintf(format, args...))
	os.Exit(2)
}

// loopbackIfUnspecified 把"所有网卡"的监听地址换成 127.0.0.1（端口不变）；别原样。给同一台机器上的进程拨（bot）。
func loopbackIfUnspecified(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (host != "" && host != "0.0.0.0" && host != "::") {
		return addr
	}
	return net.JoinHostPort("127.0.0.1", port)
}
