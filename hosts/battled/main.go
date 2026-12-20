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
// ## 还没有的
//
// 优雅收场：Ctrl-C 会掐断正在打的局（ctx 取消，`OnDone` 拿到一个错误，不结算）。
// 等所有局打完再退、以及 battle 进程之间怎么分房间，是上线前的事。
//
// ## 跑法
//
//	go build -o battled ./hosts/battled && cargo build --release -p bot-seat
//	go run ./hosts/battled -record-dir target/records -bot-seat target/release/bot-seat \
//	    -service-token service.token &
//	curl -s -H "Authorization: Service $(cat service.token)" \
//	    -d '{"room":7,"seats":2,"ticks":36000,"record":"b1","battle_id":"b1"}' \
//	    http://127.0.0.1:7851/v1/room/start
package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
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

	// AbandonAfter 是"开局之后一个席位断开多久算被放弃"（比如 "15s"）；空或 "0" =
	// 不判定。判定了就要求每个席位都有 bot 票（和 `roomd -abandon-after` 一样）。
	AbandonAfter string `json:"abandon_after"`
	// Bots 是每个席位的 bot：它的票（hex）和它是不是从开局就坐着。
	Bots []botRequest `json:"bots"`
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
	work    string
	game    string // 游戏端口的地址（bot 连它）
	ctx     context.Context
	battle  *core.Battle
	logf    func(string, ...any)
}

func main() {
	wasmPath := flag.String("wasm", simhost.DefaultWasmPath(), "path to sim_ffi.wasm")
	listen := flag.String("listen", "127.0.0.1:7850",
		"the game port: clients connect here and say their room in Hello")
	control := flag.String("control", "127.0.0.1:7851", "the control port (HTTP): where matchd opens rooms")
	grpcAddr := flag.String("grpc", "",
		"also serve the control plane over gRPC on this address (host:port): the formal StartBattle (proto/battle/v1); empty = HTTP only")
	pubFile := flag.String("ticket-key", "", "the gate's public key file (hex, from `gated -genkey`)")
	recordDir := flag.String("record-dir", "", "save completed rooms as .wrpl files in this directory")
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
	hz := flag.Int("hz", worms.TickHz, "simulation rate of every room (0 = unthrottled)")
	rulesPath := flag.String("rules", "",
		"a rules file (`key = value` lines) applied over the default content of every room")
	serviceTok := flag.String("service-token", "",
		"the service credential file: matchd must present it to open a room, and battled "+
			"presents it to apid when a match settles")
	flag.Parse()
	if *botNodes > uint(^uint32(0)) {
		die("-bot-nodes must fit in 32 bits")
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
	s := &server{mod: mod, sizes: mod.Sizes(), record: *recordDir, botSeat: *botSeatExe, cred: cred, ctx: ctx,
		opts: roomutil.BotOptions{Preludes: *botPreludes, Reply: *botReply, Rope: *botRope, Nodes: *botNodes},
		logf: logf}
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
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return // 进程收场时 listener 被关掉，这是正常退出。
			}
			s.battle.Join(wire.NewConn(raw))
		}
	}()
	logf("listen   %s (game)  %s (control)  hz=%d tickets=%v recorder=%s bots=%s",
		s.game, *control, *hz, s.pub != nil, s.record, s.botMode())
	if *grpcAddr != "" {
		// 占不住端口就在这里退出，不是一个不带 gRPC 的 battle 悄悄跑起来。
		if _, err := s.listenGRPC(*grpcAddr); err != nil {
			die("-grpc %s: %v", *grpcAddr, err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/room/start", s.start)
	mux.HandleFunc("/v1/room/abort", s.abort)
	mux.HandleFunc("/v1/rooms", s.rooms)
	if err := http.ListenAndServe(*control, mux); err != nil {
		die("%v", err)
	}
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

// start 开一个房间：`POST /v1/room/start`。房间号开着时 409；正文有毛病 400。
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
		if errors.Is(err, core.ErrRoomExists) {
			code = http.StatusConflict
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"addr": addr})
}

// openRoom 是开一个房间的全部（HTTP 和 gRPC 两条路都到这里）：查正文、起房间、
// 让开局就坐着的 bot 坐下。回答是游戏端口的地址；房间号开着时回 `core.ErrRoomExists`，
// 其余的错都是正文有毛病。
func (s *server) openRoom(req startRequest) (string, error) {
	p, err := s.prepare(req)
	if err != nil {
		return "", err
	}
	spec := core.RoomSpec{RoomID: req.Room, Seats: req.Seats, Ticks: req.Ticks,
		AllowTakeover: p.abandon > 0, AbandonAfter: p.abandon}
	sr := core.StartRequest{Spec: spec, Arg: p, OnDone: func(out core.BattleOutcome, err error) {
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
		sr.OnAbandoned = func(seat int) { workers.Spawn(seat, true) }
	}
	if err := s.battle.Start(s.ctx, sr); err != nil {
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
	writeJSON(w, http.StatusOK, map[string][]uint64{"rooms": s.battle.Rooms()})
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
