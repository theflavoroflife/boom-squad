package main

// `-battle`：房间不在本机，开房的是另一个进程（`hosts/battled`）。
//
// 次序和 roomd 那条路一模一样（`launcher.open`）：先向 gated 要这一局的每一张票，
// 要结算的话先向 apid 记一行 'running'，**然后**才开房。只有最后一步不同 ——
// 不是拉一个子进程等它的端口，而是把开局契约交给 battled 一次：battled 收到就把
// 房间挂进 `core.Battle`，回答里的地址是它唯一的游戏入口（房间靠 Hello 里的房间号
// 分流），所以回答回来，房间就已经在了。
//
// 两种传输：`-battle grpc://host:port` 是 OVERVIEW §6.5 那次 gRPC `StartBattle`
// （正式形状，`proto/battle/v1`）；`-battle http://…` 是控制接口的一次 POST（替身，
// 闸表和 curl 调试还走它）。两条路交的是同一份契约。
//
// `-battle` 还可以是一个逗号分隔的地址表（几种传输混着也行）：开房前先问各自的
// `ListRooms`，房间开在机器最闲的那个上 —— 先看它报的 CPU 忙碌程度（`GET /v1/rooms` 的
// `load`，忙到同一个十分位才算一样忙），一样忙才看开着的局数，再一样多才轮着开；连不上的
// 那个跳过 —— 几个 battle 进程就是这样用的。

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/battlepb"
)

// startRequest 是 battled `POST /v1/room/start` 的正文（开局契约，§6.4）。
type startRequest struct {
	Room    uint64 `json:"room"`
	Seats   int    `json:"seats"`
	Ticks   uint32 `json:"ticks"`
	MapSeed string `json:"map_seed"` // hex；空 = golden

	// BattleID / Settle 一起给或一起不给：给了，battled 把这一局录成 `<battle>.wrpl`
	// 并在收场后把事实报给那个 apid（对账找的就是这个名字）。
	BattleID string `json:"battle_id"`
	Settle   string `json:"settle"`

	// AbandonAfter："开局之后一个席位断开多久算被放弃"；"" = 不判定。
	AbandonAfter string `json:"abandon_after"`
	// Bots 是每个席位的 bot 票（hex）；Fill = 这个席位开局就是 bot 坐着。
	Bots []botRequest `json:"bots"`
	// Worn 是每个席位开局那刻戴着的装饰物（一席一段、id 用 : 连；"" = 没戴）：battle 把它录进录像
	// （容器版本 3）。不给 = 没问过，录像是版本 2。
	Worn []string `json:"worn"`
}

type botRequest struct {
	Seat   int    `json:"seat"`
	Ticket string `json:"ticket"`
	Fill   bool   `json:"fill"`
}

// battleTimeout 给开房那一次请求一个上限：一个卡住的 battle 不该把排队的
// 那个人永远挂在 `/v1/queue` 上。HTTP 和 gRPC 两条路都是它。
const battleTimeout = 15 * time.Second

// battleProbeTimeout 是问 ListRooms（按负载挑）那一次的上限：只是一个列表，不该让开房等太久。
const battleProbeTimeout = 3 * time.Second

var battleClient = &http.Client{Timeout: battleTimeout}

// openRemote 是 `-battle` 下的 `OpenFunc`。
func (l *launcher) openRemote(room uint64, seats []Seat) ([]Assignment, error) {
	s, err := l.seat(room, seats)
	if err != nil {
		return nil, err
	}
	if err := l.record(s, seats); err != nil {
		return nil, err
	}
	seed, err := l.mapSeedFor()
	if err != nil {
		return nil, err
	}
	logf("map      room %d seed %s", room, showSeed(seed))
	req := startRequest{Room: room, Seats: l.seats, Ticks: uint32(l.ticks), MapSeed: seed}
	if l.abandon > 0 {
		req.AbandonAfter = l.abandon.String()
	}
	for seat, bt := range s.bots {
		req.Bots = append(req.Bots, botRequest{Seat: seat, Ticket: hex.EncodeToString(bt),
			Fill: slices.Contains(s.fill, seat)})
	}
	if l.api != "" {
		req.BattleID, req.Settle = s.battle, l.api
	}
	if s.worn != nil {
		req.Worn = wornParts(s.worn)
	}
	addr, err := l.postStart(req)
	if err != nil {
		return nil, err
	}
	out := append([]Assignment(nil), s.human...)
	for i := range out {
		out[i].Addr = addr
	}
	logf("match    room %d on %s (battled), seats %v", room, addr, s.who)
	return out, nil
}

// battleRef 是 `-battle` 表里的一个：地址，和（`grpc://` 时）现成的客户端。
type battleRef struct {
	addr string
	rpc  battlepb.BattleClient
}

// battleDown 是"这个 battle 没答应"（连不上、挂了）：`postStart` 据此试表里的下一个。
// 其余的错（房间号开着、正文有毛病、超时）都是 battle 给的答案，不换人。
type battleDown struct {
	addr string
	err  error
}

func (d *battleDown) Error() string { return fmt.Sprintf("battle %s: %v", d.addr, d.err) }

// postStart 把开局契约交给 battle，回这一局的入口地址：`grpc://` 走 gRPC 的 `StartBattle`
// （正式形状），`http://` 走 `POST /v1/room/start`（替身）。两条都要带服务凭据；
// 房间号开着、正文有毛病都是开不了这一局的理由，原样报给撮合器。表里有几个的时候按
// `pickBattles` 排的顺序试，连不上的跳过。
func (l *launcher) postStart(req startRequest) (string, error) {
	n := len(l.battles)
	if n == 0 {
		return "", errors.New("battle: no -battle given")
	}
	var last error
	for _, k := range l.pickBattles() {
		ref := l.battles[k]
		addr, err := l.startOn(ref, req)
		if err == nil {
			// 下一局从答应的那个的后面开始（一样多的时候才用得上轮转）：跳过的那个不占
			// 轮次。几个房间同时开的时候各数各的，轮转只是尽量均匀。
			l.nextBattle.Store(int64(k + 1))
			return addr, nil
		}
		var down *battleDown
		if !errors.As(err, &down) {
			return "", err
		}
		last = err
		logf("battle   %s did not answer: %v", ref.addr, down.err)
	}
	return "", last
}

// pickBattles 给表里的 battle 排一个"先问谁"的顺序（下标）。一个 battle 就是它自己。几个
// 的时候先各自问一遍 ListRooms（同时问）：开着的局少的在前，一样多的按轮转顺序（从上一次
// 答应的那个的后面开始），没答应 ListRooms 的排在最后 —— 它多半连不上，但还是要试一次，
// 由 StartBattle 那一步说了算。
func (l *launcher) pickBattles() []int {
	n := len(l.battles)
	first := int(l.nextBattle.Add(1)-1) % n
	order := make([]int, n)
	for i := range n {
		order[i] = (first + i) % n
	}
	if n == 1 {
		return order
	}
	rooms, loads, ok := make([]int, n), make([]int, n), make([]bool, n)
	var wg sync.WaitGroup
	for i := range l.battles {
		wg.Go(func() { rooms[i], loads[i], ok[i] = l.roomsOn(l.battles[i]) })
	}
	wg.Wait()
	parts := make([]string, n)
	for i, ref := range l.battles {
		switch {
		case !ok[i]:
			parts[i] = ref.addr + "=?"
		case loads[i] >= 0:
			parts[i] = fmt.Sprintf("%s=%d (%d%% busy)", ref.addr, rooms[i], (loads[i]+5)/10)
		default:
			parts[i] = fmt.Sprintf("%s=%d", ref.addr, rooms[i])
		}
	}
	logf("battle   table: %s", strings.Join(parts, " "))
	key := loadKeys(rooms, loads, ok)
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(key[a], key[b]) })
	return order
}

// loadKeys 给表里的每个 battle 一个"多忙"的排序键，小的先试：没答应 ListRooms 的最忙；其余的先看
// CPU 忙到几个十分位（千分比 / 100），十分位一样才看开着的局数。没报 CPU 的（gRPC 的 `ListRooms`
// 还没有这个字段）当成报了的里面最忙的那个十分位 —— 都没报就是 0，回到只看局数。
func loadKeys(rooms, loads []int, ok []bool) []int {
	top := 0
	for i, load := range loads {
		if ok[i] && load >= 0 && load/100 > top {
			top = load / 100
		}
	}
	keys := make([]int, len(loads))
	for i, load := range loads {
		switch {
		case !ok[i]:
			keys[i] = int(^uint(0) >> 1)
		case load < 0:
			keys[i] = top<<20 + rooms[i]
		default:
			keys[i] = load/100<<20 + rooms[i]
		}
	}
	return keys
}

// roomsOn 问一个 battle 开着几个房间、机器多忙（HTTP `GET /v1/rooms` / gRPC `ListRooms`，两边都报
// 千分比；没带 `load` 字段的回 -1 = 没报）；没答应回 ok = false。
func (l *launcher) roomsOn(ref battleRef) (int, int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), battleProbeTimeout)
	defer cancel()
	if ref.rpc != nil {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Service "+hex.EncodeToString(l.service))
		got, err := ref.rpc.ListRooms(ctx, &battlepb.ListRoomsRequest{})
		if err != nil {
			return 0, 0, false
		}
		if got.Load == nil {
			return len(got.Rooms), -1, true
		}
		return len(got.Rooms), int(*got.Load), true
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.addr+"/v1/rooms", nil)
	if err != nil {
		return 0, 0, false
	}
	r.Header.Set("Authorization", "Service "+hex.EncodeToString(l.service))
	resp, err := battleClient.Do(r)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false
	}
	var got struct {
		Rooms []uint64 `json:"rooms"`
		Load  *int     `json:"load"` // 千分比；没有这个字段 = -1
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return 0, 0, false
	}
	if got.Load == nil || *got.Load < 0 {
		return len(got.Rooms), -1, true
	}
	return len(got.Rooms), *got.Load, true
}

func (l *launcher) startOn(ref battleRef, req startRequest) (string, error) {
	if ref.rpc != nil {
		return l.rpcStart(ref, req)
	}
	return l.httpStart(ref.addr, req)
}

// rpcStart 是 gRPC 的 `StartBattle`：和 HTTP 那次 POST 一样的上限（15 秒），凭据放 metadata。
func (l *launcher) rpcStart(ref battleRef, req startRequest) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), battleTimeout)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Service "+hex.EncodeToString(l.service))
	in := &battlepb.StartBattleRequest{Room: req.Room, Seats: int32(req.Seats), Ticks: req.Ticks,
		MapSeed: req.MapSeed, BattleId: req.BattleID, Settle: req.Settle, AbandonAfter: req.AbandonAfter, Worn: req.Worn}
	for _, b := range req.Bots {
		in.Bots = append(in.Bots, &battlepb.BotSeat{Seat: int32(b.Seat), Ticket: b.Ticket, Fill: b.Fill})
	}
	got, err := ref.rpc.StartBattle(ctx, in)
	if err != nil {
		if status.Code(err) == codes.Unavailable {
			return "", &battleDown{ref.addr, err}
		}
		return "", fmt.Errorf("battle %s: start room %d: %s", ref.addr, req.Room, status.Convert(err).Message())
	}
	if got.Addr == "" {
		return "", fmt.Errorf("battle %s: start room %d answered without an address", ref.addr, req.Room)
	}
	return got.Addr, nil
}

// httpStart 是 `POST /v1/room/start`：带服务凭据，要回 200 和这一局的入口地址。
// 409（房间号开着）、400（正文有毛病）都是开不了这一局的理由，原样报给撮合器。
func (l *launcher) httpStart(addr string, req startRequest) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	r, err := http.NewRequest(http.MethodPost, addr+"/v1/room/start", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	r.Header.Set("Authorization", "Service "+hex.EncodeToString(l.service))
	r.Header.Set("Content-Type", "application/json")
	resp, err := battleClient.Do(r)
	if err != nil {
		return "", &battleDown{addr, err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("battle: start room %d: %s %s", req.Room, resp.Status,
			strings.TrimSpace(string(b)))
	}
	var got struct {
		Addr string `json:"addr"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || got.Addr == "" {
		return "", fmt.Errorf("battle: start room %d answered without an address", req.Room)
	}
	return got.Addr, nil
}
