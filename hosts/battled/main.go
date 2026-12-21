// `battled` 是 OVERVIEW §6.5 那个 battle 服务的第一版：**一个进程、一个游戏端口、
// 多个房间**。
//
// ## 它替掉的是什么
//
// `matchd` 现在是一局一个 `roomd` 子进程。这里房间住在同一个进程里（`core.Battle`
// 按客户端 `Hello` 里的房间号分流），撮合器通过控制端口说"开一局：这些席位、这些
// bot 票、录像叫什么、收场报给谁"。§6.5 里那是一次 gRPC `StartBattle`；这里是一次
// 带服务凭据的 HTTP POST，接口的形状一样（"开一局"），实现是替身。
//
// ## 它决定什么，不决定什么
//
// 和 `roomd` 一样：谁坐哪个席位是 matchd 在开局时一次性给的（§6.4 开局契约），
// 这里不回头问 matchd 任何事。"一个席位断开太久，交给 bot"是房间的判断
// （`abandon_after`）；bot 从哪来有两条路：`-bot-seat` 在本机 `exec`（替身），
// `-bot-queue redis://…` 把任务推进 Redis Stream、由 `hosts/botworker` 在别处跑
// （§6.5 的形状）。收场之后的事实报给 apid（`roomutil.Settle`）。
//
// ## 优雅收场
//
// Ctrl-C / SIGTERM 和 `POST /v1/shutdown`（带服务凭据）走同一条路：从那一刻起不再开房间
// （HTTP 503 / gRPC `Unavailable`），控制接口和游戏端口照常答 —— 编排器还能看开着的局、
// 叫停某一局，局里断线的人还能回来。开着的局打完、结算报出去，进程才以 0 退出。最多等
// `-shutdown-grace`（默认 30 秒），到点还没打完的局被叫停（不结算），然后照样以 0 退出。
// 宽限里等不及再按一次 Ctrl-C 就是直接退。
//
// ## 跑法
//
//	go build -o battled ./hosts/battled && cargo build --release -p bot-seat
//	go run ./hosts/battled -record-dir target/records -bot-seat target/release/bot-seat \
//	    -service-token service.token &
//	curl -s -H "Authorization: Service $(cat service.token)" \
//	    -d '{"room":7,"seats":2,"ticks":36000,"record":"b1","battle_id":"b1"}' \
//	    http://127.0.0.1:7851/v1/room/start
//	curl -s -X POST -H "Authorization: Service $(cat service.token)" \
//	    http://127.0.0.1:7851/v1/shutdown
//	curl -s http://127.0.0.1:7851/v1/health   # 探活，不要凭据：{"ok":true,"uptime_s":N,"draining":false}
package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/roomutil"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/taskqueue"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// startRequest 是 `POST /v1/room/start` 的正文：开局契约（§6.4）的替身版。
type startRequest struct {
	Room    uint64 `json:"room"`
	Seats   int    `json:"seats"`
	Ticks   uint32 `json:"ticks"`
	Seed    string `json:"seed"`     // hex；空 = golden
	MapSeed string `json:"map_seed"` // hex；空 = golden

	// Record 是这一局录像的名字（`-record-dir` 下的 `<record>.wrpl`）。空 = 用
	// `battle_id`（对账找的就是它）；两个都空 = 不录。
	Record string `json:"record"`
	// BattleID / Settle：收场之后把事实报给这个 apid（`/v1/battle/settle`）。两个
	// 要一起给，或者一起不给。
	BattleID string `json:"battle_id"`
	Settle   string `json:"settle"`

	// AbandonAfter 是"开局之后一个席位断开多久算被放弃"（比如 "15s"），也是开局之前
	// "排到了席位却多久没来算被放弃"；空或 "0" = 不判定。判定了就要求每个席位都有
	// bot 票（和 `roomd -abandon-after` 一样）。
	AbandonAfter string `json:"abandon_after"`
	// Bots 是每个席位的 bot：它的票（hex）和它是不是从开局就坐着。
	Bots []botRequest `json:"bots"`
	// Worn 是每个席位开局那刻戴着的装饰物（一席一段、id 用 : 连；"" = 没戴）：录进录像（容器版本 3）。
	Worn []string `json:"worn"`
}

type botRequest struct {
	Seat   int    `json:"seat"`
	Ticket string `json:"ticket"`
	Fill   bool   `json:"fill"`
}

// roomParams 是交给 `RoomOpener` 的宿主参数（`core.StartRequest.Arg`），外加开房
// 之前就算好的几样。
type roomParams struct {
	rec     string         // .wrpl 的路径；空 = 不录
	seed    uint64         // 开局种子
	mapSeed uint64         // 地图种子
	abandon time.Duration  // 0 = 不判定
	tickets map[int]string // 席位 → bot 票：本机那条路是票文件，队列那条是 hex
	fill    map[int]bool   // 开局就坐着的 bot 席位
	dir     string         // 那些票文件的目录（队列那条路不用）；收场时删
	worn    [][]string     // 每个席位开局那刻戴着的（nil = 不知道；录像里就没有那一块）
}

type server struct {
	mod     *simhost.Module
	sizes   simhost.Sizes
	content []byte // 开局内容（-rules 之后的）；nil = 每个房间自己取默认
	pub     []byte // gate 的公钥；nil = 房间不认身份
	opts    roomutil.BotOptions
	record  string // -record-dir
	botSeat string // 本机拉起 bot 的那条路；空 = 不走这条路
	rdb     *redis.Client
	queue   taskqueue.Queue // -bot-queue：bot 任务推进去；nil = 不走这条路
	cred    []byte          // 服务凭据：验 matchd 的请求，也拿去报结算
	load    *cpuLoad        // 自己进程的 CPU 忙碌程度，每秒量一次（`/v1/rooms` 报它）
	work    string
	game    string // 游戏端口的地址（bot 连它）
	grpc    string // gRPC 端口真正在听的地址（没开是空）
	// 优雅收场（shutdown）：draining 之后不再开房；drainStarted 在收场开始时关上（main 等它）；
	// live 数着还没收场的房间；roomCtx 是房间的命 —— 宽限到了才取消。listener 等局收完才关。
	draining     atomic.Bool
	drainStarted chan struct{}
	live         sync.WaitGroup
	roomCtx      context.Context
	roomCancel   context.CancelFunc
	grace        time.Duration
	gameLn       net.Listener
	stopRPC      func()
	control      *http.Server
	shutdownWhy  string
	since        time.Time // 进程起来的时刻（`/v1/health` 报起了多久）
	battle       *core.Battle
	logf         func(string, ...any)
}

// errDraining：收场开始了，这个 battle 不再开新房间（HTTP 503 / gRPC Unavailable）。
var errDraining = errors.New("this battle is shutting down and no longer opens rooms")

func main() {
	wasmPath := flag.String("wasm", simhost.DefaultWasmPath(), "path to sim_ffi.wasm")
	listen := flag.String("listen", "127.0.0.1:7850",
		"the game port: clients connect here and say their room in Hello")
	control := flag.String("control", "127.0.0.1:7851", "the control port (HTTP): where matchd opens rooms")
	grpcAddr := flag.String("grpc", "",
		"also serve the control plane over gRPC on this address (host:port): the formal StartBattle (proto/battle/v1); empty = HTTP only")
	addrFile := flag.String("addr-file", "",
		"write the addresses actually listening on to this file (one key=address per line: game, control, grpc) for a parent that passed :0")
	pubFile := flag.String("ticket-key", "", "the gate's public key file (hex, from `gated -genkey`)")
	recordDir := flag.String("record-dir", "", "save completed rooms as .wrpl files in this directory")
	recordKeep := flag.Duration("record-keep", 0,
		"with -record-dir: delete .wrpl files older than this (swept at startup, then once per this interval; 0 = keep everything)")
	botSeatExe := flag.String("bot-seat", "", "the bot-seat binary rooms launch their bots with")
	botQueue := flag.String("bot-queue", "",
		"instead of -bot-seat: push bot tasks onto this Redis Stream (redis://host:port) for hosts/botworker to run")
	// 和 roomd / matchd 一样的默认（2026-12-18，用户定）。
	botPreludes := flag.Bool("bot-preludes", true,
		"allow bots to move before firing; -bot-preludes=false turns it off")
	botReply := flag.Bool("bot-reply", true,
		"have bots search the opponent's best answer before moving (needs -bot-preludes); "+
			"-bot-reply=false turns it off")
	botRope := flag.Bool("bot-rope", false,
		"have bots also try a rope throw before firing (needs -bot-preludes)")
	botNodes := flag.Uint("bot-nodes", 0, "max rollouts per bot decision (0 = whole search)")
	botNoise := flag.Uint("bot-noise", 0, "shake the aim of bots by up to this many angle steps "+
		"(1024 steps to a circle; 0 = every shot lands where the search said) — the difficulty knob")
	hz := flag.Int("hz", worms.TickHz, "simulation rate of every room (0 = unthrottled)")
	rulesPath := flag.String("rules", "",
		"a rules file (`key = value` lines) applied over the default content of every room")
	serviceTok := flag.String("service-token", "",
		"the service credential file: matchd must present it to open a room, and battled "+
			"presents it to apid when a match settles")
	shutdownGrace := flag.Duration("shutdown-grace", 30*time.Second,
		"after a shutdown (Ctrl-C, SIGTERM, POST /v1/shutdown): how long open rooms may keep playing "+
			"before they are aborted")
	flag.Parse()
	if *botNodes > uint(^uint32(0)) {
		die("-bot-nodes must fit in 32 bits")
	}
	if *botNoise > uint(^uint16(0)) {
		die("-bot-noise must fit in 16 bits")
	}
	if *serviceTok == "" {
		die("-service-token is required")
	}
	cred, err := roomutil.ReadCredential(*serviceTok)
	if err != nil {
		die("-service-token: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mod, err := simhost.Load(ctx, *wasmPath)
	if err != nil {
		die("%v", err)
	}
	defer mod.Close(context.Background())
	// §3.3：sim 不许有任何导入。宿主自己也查一遍。
	if imp := mod.Imports(); len(imp) != 0 {
		die("sim_ffi.wasm imports %d function(s): %s — it must import nothing", len(imp), strings.Join(imp, " "))
	}
	s := &server{mod: mod, sizes: mod.Sizes(), record: *recordDir, botSeat: *botSeatExe, cred: cred, grace: *shutdownGrace,
		drainStarted: make(chan struct{}), load: newCPULoad(runtime.NumCPU(), processCPUSeconds, systemCPU),
		opts:  roomutil.BotOptions{Preludes: *botPreludes, Reply: *botReply, Rope: *botRope, Nodes: *botNodes, Noise: uint16(*botNoise)},
		since: time.Now(), logf: logf}
	go s.load.run(ctx)
	// 房间的命不挂在信号上：Ctrl-C 来了先走优雅收场（下面的 goroutine），宽限到了才取消它。
	s.roomCtx, s.roomCancel = context.WithCancel(context.Background())
	defer s.roomCancel()
	if *botQueue != "" {
		// 队列那一侧不碰网络：连不上 Redis 在第一次推任务时报。
		opts, err := redis.ParseURL(*botQueue)
		if err != nil {
			die("-bot-queue: %v", err)
		}
		s.rdb = redis.NewClient(opts)
		defer s.rdb.Close()
		s.queue = taskqueue.NewRedis(s.rdb, taskqueue.DefaultStream, taskqueue.DefaultGroup,
			fmt.Sprintf("battled-%d", os.Getpid()), 0, 0)
	}
	if *pubFile != "" {
		if s.pub, err = wire.LoadTicketPublicKey(*pubFile); err != nil {
			die("-ticket-key: %v", err)
		}
	}
	if *recordDir != "" {
		if s.record, err = roomutil.PrepareDir(*recordDir); err != nil {
			die("-record-dir %s: %v", *recordDir, err)
		}
		if *recordKeep > 0 {
			// 录像目录的留量（和 matchd 同一段）：起来扫一遍，之后每个 keep 一次。正在写的那一份
			// 修改时间是现在，不会被当成老的 —— 不管写的是这个进程还是别的。
			go roomutil.KeepReplays(context.Background(), logf, s.record, *recordKeep, *recordKeep)
		}
	}
	if s.work, err = os.MkdirTemp("", "battled-"); err != nil {
		die("%v", err)
	}
	defer os.RemoveAll(s.work)
	if *rulesPath != "" {
		if s.content, err = s.rulesContent(*rulesPath); err != nil {
			die("-rules: %v", err)
		}
		logf("rules    %s applied over the default content", *rulesPath)
	}
	s.battle = core.NewBattle(s.pub, worms.HelloRoom, s.open, logf)
	s.battle.Clock = func(int) core.TickDriver { return core.NewLockstepDriver(*hz) }

	ln, err := wire.Listen(*listen)
	if err != nil {
		die("%v", err)
	}
	s.game = ln.Addr().String()
	s.gameLn = ln
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return // 进程收场时 listener 被关掉，这是正常退出。
			}
			s.battle.Join(wire.NewConn(raw))
		}
	}()
	if *grpcAddr != "" {
		// 占不住端口就在这里退出，不是一个不带 gRPC 的 battle 悄悄跑起来。
		stop, err := s.listenGRPC(*grpcAddr)
		if err != nil {
			die("-grpc %s: %v", *grpcAddr, err)
		}
		s.stopRPC = stop
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/room/start", s.start)
	mux.HandleFunc("/v1/room/abort", s.abort)
	mux.HandleFunc("/v1/rooms", s.rooms)
	mux.HandleFunc("/v1/health", s.health)
	mux.HandleFunc("/v1/shutdown", s.shutdownRequest)
	ctl, err := net.Listen("tcp", *control)
	if err != nil {
		die("%v", err)
	}
	s.control = &http.Server{Handler: mux}
	// 三个端口都是真正在听的地址（`-listen 127.0.0.1:0` 时不是递进来的那个）。
	logf("listen   %s (game)  %s (control)  hz=%d tickets=%v recorder=%s bots=%s",
		s.game, ctl.Addr().String(), *hz, s.pub != nil, s.record, s.botMode())
	// 端口是内核挑的（`-listen 127.0.0.1:0` 这些）时，父进程只能从这里知道地址：三个都听上了才写，而且写完才改名过来
	// （读的一方不会读到半行；roomd 的 `-addr-file` 是同一个意思，它只有一个地址）。
	if *addrFile != "" {
		lines := "game=" + s.game + "\ncontrol=" + ctl.Addr().String() + "\n"
		if s.grpc != "" {
			lines += "grpc=" + s.grpc + "\n"
		}
		if err := os.WriteFile(*addrFile+".tmp", []byte(lines), 0o600); err != nil {
			die("cannot write %s.tmp: %v", *addrFile, err)
		}
		if err := os.Rename(*addrFile+".tmp", *addrFile); err != nil {
			die("cannot rename %s.tmp to %s: %v", *addrFile, *addrFile, err)
		}
	}
	// 信号和 `POST /v1/shutdown` 走同一条收场。stop() 让第二个 Ctrl-C 回到默认行为：宽限里
	// 等不及的话再按一次就直接退。
	go func() {
		<-ctx.Done()
		stop()
		s.beginShutdown("signal")
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.control.Serve(ctl) }()
	select {
	case err := <-serveErr:
		die("%v", err) // 控制接口自己倒了（没被关过就是这个错）：没有它 battle 没法被指挥。
	case <-s.drainStarted:
		// 收场开始了：控制接口照常答（开房 503，ListRooms / Abort 还能用），等局收完。
		s.drain()
		if s.stopRPC != nil {
			s.stopRPC()
		}
		// 关 listener、等手上的请求答完；控制接口的请求都是一问一答，不用等太久。
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.control.Shutdown(shutdownCtx)
		<-serveErr
		return // defer 会收掉 sim 模块和工作目录，然后进程以 0 退出。
	}
}

// beginShutdown 是收场的第一步（信号和 `POST /v1/shutdown` 都到这）：从现在起不开新房间。
// 控制接口和游戏端口都照常开着 —— 编排器还能看开着的局、叫停某一局，局里断线的人还能
// 回来（resume）。等局收完是 `drain` 的事，listener 在那里关。
func (s *server) beginShutdown(why string) {
	if s.draining.Swap(true) {
		return // 已经在收场了。
	}
	s.shutdownWhy = why
	logf("shutdown  %s: no new rooms; %d room(s) still running, grace %s", why, len(s.battle.Rooms()), s.grace)
	close(s.drainStarted)
}

// drain 等开着的局收场，最多一个宽限；到点就把它们叫停。叫停的局也会走到 OnDone，
// 所以 live 一定会数到零。最后一个局收完才关游戏端口。
//
// 叫停之后的那段等待也有上限：局已经打完、结算却卡住（apid 收下请求不答）的，`roomCancel`
// 碰不到它 —— 不设上限的话进程会挂在这里直到被杀。没结算的局是对账（`apid -reconcile`）的事。
func (s *server) drain() {
	done := make(chan struct{})
	go func() {
		s.live.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(s.grace):
		n := len(s.battle.Rooms())
		s.roomCancel()
		select {
		case <-done:
			logf("shutdown  grace (%s) ran out; %d room(s) aborted", s.grace, n)
		case <-time.After(s.grace):
			logf("shutdown  grace (%s) ran out; %d room(s) aborted; some settle(s) still pending after another %s — leaving them to the reconcile loop",
				s.grace, n, s.grace)
		}
	}
	_ = s.gameLn.Close()
	logf("shutdown  bye (%s): every room is closed", s.shutdownWhy)
}

// botMode 是日志里"bot 从哪来"：本机 exec、队列，或者这个 battle 不跑 bot。
func (s *server) botMode() string {
	switch {
	case s.queue != nil:
		return "queue"
	case s.botSeat != "":
		return "local"
	}
	return "off"
}

// isService 验 `Authorization: Service <hex>`：和 apid 收的是同一份凭据。
func (s *server) isService(w http.ResponseWriter, r *http.Request) bool {
	if !s.serviceOK(r.Header.Get("Authorization")) {
		http.Error(w, "a service credential is required", http.StatusUnauthorized)
		return false
	}
	return true
}

// serviceOK 验一份 "Service <hex>"（HTTP 的头、gRPC 的 metadata 都是这一个形状）。
func (s *server) serviceOK(authorization string) bool {
	kind, v, ok := strings.Cut(authorization, " ")
	b, err := hex.DecodeString(strings.TrimSpace(v))
	return ok && kind == "Service" && err == nil && subtle.ConstantTimeCompare(b, s.cred) == 1
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// start 开一个房间：`POST /v1/room/start`。房间号开着时 409；收场开始了 503；正文有毛病 400。
func (s *server) start(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	var req startRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	addr, err := s.openRoom(req)
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, core.ErrRoomExists):
			code = http.StatusConflict
		case errors.Is(err, errDraining):
			code = http.StatusServiceUnavailable
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"addr": addr})
}

// shutdownRequest 是 `POST /v1/shutdown`：编排器（或者手）让这个 battle 收场 —— 和 Ctrl-C
// 走同一条路。回 200 和还开着的局数；控制接口之后照常答，直到进程退出。
func (s *server) shutdownRequest(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draining": true, "rooms": len(s.battle.Rooms())})
	s.beginShutdown("POST /v1/shutdown")
}

// openRoom 是开一个房间的全部（HTTP 和 gRPC 两条路都到这里）：查正文、起房间、
// 让开局就坐着的 bot 坐下。回答是游戏端口的地址；房间号开着时回 `core.ErrRoomExists`，
// 收场开始了回 `errDraining`，其余的错都是正文有毛病。
func (s *server) openRoom(req startRequest) (string, error) {
	if s.draining.Load() {
		return "", errDraining
	}
	p, err := s.prepare(req)
	if err != nil {
		return "", err
	}
	spec := core.RoomSpec{RoomID: req.Room, Seats: req.Seats, Ticks: req.Ticks,
		AllowTakeover: p.abandon > 0, AbandonAfter: p.abandon}
	sr := core.StartRequest{Spec: spec, Arg: p, OnDone: func(out core.BattleOutcome, err error) {
		defer s.live.Done()
		switch {
		case err != nil:
			// 被叫停、被闸收掉、录像落盘失败：没有可以结算的事实。
			logf("battle   room %d was not settled: %v", req.Room, err)
		case req.BattleID != "":
			roomutil.Settle(logf, req.Settle, req.BattleID, s.cred, out)
		}
		_ = os.RemoveAll(p.dir)
	}}
	var workers roomutil.Spawner
	if len(req.Bots) > 0 {
		// 两条路：本机 `exec`（-bot-seat），或者推进队列让 botworker 在别处跑（-bot-queue）。
		if s.queue != nil {
			workers = roomutil.NewQueuedBots(s.queue, s.game, req.Room, p.tickets, s.opts, logf)
		} else {
			workers = roomutil.NewBots(s.botSeat, s.game, req.Room, p.tickets, s.opts, logf)
		}
		// 开局之后断开的席位，bot 接手时要等快照；开局之前就没来的，bot 要说 `Ready`。
		sr.OnAbandoned = func(seat int, started bool) { workers.Spawn(seat, started) }
	}
	// live 在 Start 之前加一：收场的 drain 不许在"房间已经在跑、还没人数它"的缝里退出。
	s.live.Add(1)
	if s.draining.Load() {
		// 查过 draining 之后、数上来之前收场开始了：这个房间不开，drain 不用等它。
		s.live.Done()
		_ = os.RemoveAll(p.dir)
		return "", errDraining
	}
	if err := s.battle.Start(s.roomCtx, sr); err != nil {
		s.live.Done()
		_ = os.RemoveAll(p.dir)
		return "", err
	}
	for seat, fill := range p.fill {
		// 开局就坐着的 bot（其余的票只在被放弃时才用）。不等它坐下：它走的是和
		// 任何客户端一样的握手。
		if fill {
			workers.Spawn(seat, false)
		}
	}
	logf("battle   room %d opened by matchd: seats=%d ticks=%d bots=%d record=%s settle=%v",
		req.Room, req.Seats, req.Ticks, len(p.tickets), req.Record, req.Settle != "")
	return s.game, nil
}

// prepare 把正文中能错的都查一遍、能算的都算出来：种子、录像路径、abandon、bot 票。
// 每一条都在开房**之前**说清楚 —— 一个"会把席位交给 bot、但那个席位没有 bot 票"的
// 房间，那条策略在那个席位上是一条永远不被执行的分支，而它在一局打到一半的时候才
// 会被发现。
func (s *server) prepare(req startRequest) (*roomParams, error) {
	if req.Seats <= 0 || req.Seats > int(s.sizes.MaxTeams) {
		return nil, fmt.Errorf("seats must be 1..%d", s.sizes.MaxTeams)
	}
	if (req.BattleID == "") != (req.Settle == "") {
		return nil, errors.New("battle_id and settle go together")
	}
	p := &roomParams{tickets: map[int]string{}, fill: map[int]bool{}}
	var err error
	if p.seed, err = roomutil.ParseSeed(req.Seed, s.sizes.GoldenSeed); err != nil {
		return nil, err
	}
	if p.mapSeed, err = roomutil.ParseSeed(req.MapSeed, s.sizes.GoldenMapSeed); err != nil {
		return nil, err
	}
	// 录像名：没说就用对局号 —— 对账（`apid -reconcile`）在录像目录里找的就是
	// `<battle>.wrpl`。
	if name := req.Record; name == "" {
		if req.BattleID != "" {
			p.rec = req.BattleID
		}
	} else {
		p.rec = name
	}
	if p.rec != "" {
		if s.record == "" {
			return nil, errors.New("this battle has no -record-dir, so it cannot record")
		}
		p.rec = filepath.Join(s.record, p.rec+".wrpl")
	}
	if req.AbandonAfter != "" && req.AbandonAfter != "0" {
		if p.abandon, err = time.ParseDuration(req.AbandonAfter); err != nil || p.abandon < 0 {
			return nil, fmt.Errorf("abandon_after %q is not a duration", req.AbandonAfter)
		}
	}
	for _, b := range req.Bots {
		if b.Seat < 0 || b.Seat >= req.Seats {
			return nil, fmt.Errorf("bot seat %d is outside 0..%d", b.Seat, req.Seats-1)
		}
		if _, dup := p.tickets[b.Seat]; dup {
			return nil, fmt.Errorf("seat %d has two bots", b.Seat)
		}
		raw, err := hex.DecodeString(b.Ticket)
		if err != nil {
			return nil, fmt.Errorf("bot seat %d: the ticket is not hex", b.Seat)
		}
		// 票可以为空：不认身份的房间（没有 -ticket-key）里 bot 不带票坐下。
		if len(raw) == 0 && s.pub != nil {
			_ = os.RemoveAll(p.dir)
			return nil, fmt.Errorf("bot seat %d needs a ticket: this battle checks tickets (-ticket-key)", b.Seat)
		}
		if len(raw) == 0 {
			p.tickets[b.Seat] = ""
		} else if s.queue != nil {
			// 走队列：票是 hex，跟着正文走，落到文件是 botworker 的事。
			p.tickets[b.Seat] = b.Ticket
		} else {
			if p.dir == "" {
				if p.dir, err = os.MkdirTemp(s.work, fmt.Sprintf("room-%d-", req.Room)); err != nil {
					return nil, err
				}
			}
			f := filepath.Join(p.dir, fmt.Sprintf("bot%d.ticket", b.Seat))
			if err := os.WriteFile(f, raw, 0o600); err != nil {
				_ = os.RemoveAll(p.dir)
				return nil, err
			}
			p.tickets[b.Seat] = f
		}
		p.fill[b.Seat] = b.Fill
	}
	if len(req.Worn) > req.Seats {
		return nil, fmt.Errorf("worn lists %d seats, the room has %d", len(req.Worn), req.Seats)
	}
	// 写不成一块的表（席位太多、id 超限）当作没给：录像仍是版本 2。
	p.worn = worms.WornList(req.Worn)
	if len(p.tickets) > 0 && s.botSeat == "" && s.queue == nil {
		_ = os.RemoveAll(p.dir)
		return nil, errors.New("this battle has no -bot-seat and no -bot-queue, so it cannot run bots")
	}
	if p.abandon > 0 {
		for seat := 0; seat < req.Seats; seat++ {
			if _, ok := p.tickets[seat]; !ok {
				_ = os.RemoveAll(p.dir)
				return nil, fmt.Errorf("abandon_after needs a bot for every seat; seat %d has none", seat)
			}
		}
	}
	return p, nil
}

// open 是 `core.RoomOpener`：给一个房间起它自己的 sim 实例和录像。
func (s *server) open(spec core.RoomSpec, arg any) (core.RoomLogic, core.Recorder, error) {
	p := arg.(*roomParams)
	// 实例名只要在这个模块里唯一：房间号 + 纳秒。
	in, err := s.mod.Instance(context.Background(), fmt.Sprintf("room-%d-%d", spec.RoomID, time.Now().UnixNano()))
	if err != nil {
		return nil, nil, err
	}
	cfg := worms.RoomConfig{RoomID: spec.RoomID, Seats: spec.Seats, Spec: worms.GoldenSpec(p.seed),
		MapSeed: p.mapSeed, Ticks: spec.Ticks, Content: s.content, Logf: logf}
	logic, err := worms.NewLockstepRoom(in, cfg)
	if err != nil {
		_ = in.Close()
		return nil, nil, err
	}
	if p.rec == "" {
		return logic, nil, nil
	}
	rec := worms.NewInputOnlyRecorder(in, p.rec, logf)
	rec.SetScenario(cfg.Spec, cfg.MapSeed, cfg.Content)
	if p.worn != nil {
		rec.SetWorn(p.worn)
	}
	return logic, rec, nil
}

func (s *server) abort(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	room, err := strconv.ParseUint(r.URL.Query().Get("room"), 10, 64)
	if err != nil {
		http.Error(w, "room must be a number", http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"aborted": s.battle.Abort(room)})
}

func (s *server) rooms(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	// load 是这个进程的 CPU 忙碌程度（千分比，见 load.go）：matchd 按负载挑的时候看。
	writeJSON(w, http.StatusOK, map[string]any{"rooms": s.battle.Rooms(), "load": s.load.millis.Load()})
}

// health 是 `GET /v1/health`：不查凭据的探活 —— `{"ok":true,"uptime_s":N,"draining":bool}`，给进程看护用
// （和 gated / apid / matchd 的同一个形状）。开着的局要看 `/v1/rooms`（要凭据）。收场开始之后照样 200：
// 进程还活着、局还在打、断线的人还能回来；`draining` 告诉编排器别再往这儿开局。
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"uptime_s": int(time.Since(s.since).Seconds()),
		"draining": s.draining.Load(),
	})
}

// rulesContent 把规则文件应用在默认内容上，给每个房间用同一份。
func (s *server) rulesContent(path string) ([]byte, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	in, err := s.mod.Instance(context.Background(), "content")
	if err != nil {
		return nil, err
	}
	defer in.Close()
	c, err := in.DefaultContent()
	if err != nil {
		return nil, err
	}
	if c, err = in.ApplyRulesText(c, text); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return c, nil
}

func logf(format string, args ...any) { roomutil.Logf(format, args...) }

func die(format string, args ...any) { roomutil.Die("battled", format, args...) }
