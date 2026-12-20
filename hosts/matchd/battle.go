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

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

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
}

type botRequest struct {
	Seat   int    `json:"seat"`
	Ticket string `json:"ticket"`
	Fill   bool   `json:"fill"`
}

// battleTimeout 给开房那一次请求一个上限：一个卡住的 battle 不该把排队的
// 那个人永远挂在 `/v1/queue` 上。HTTP 和 gRPC 两条路都是它。
const battleTimeout = 15 * time.Second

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
	req := startRequest{Room: room, Seats: l.seats, Ticks: uint32(l.ticks), MapSeed: l.mapSeed}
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

// postStart 把开局契约交给 battle：`-battle grpc://…` 走 gRPC 的 `StartBattle`（正式形状），
// 否则 `POST /v1/room/start`（替身）。两条都要带服务凭据，都要回这一局的入口地址；
// 房间号开着、正文有毛病都是开不了这一局的理由，原样报给撮合器。
func (l *launcher) postStart(req startRequest) (string, error) {
	if l.rpc != nil {
		return l.rpcStart(req)
	}
	return l.httpStart(req)
}

// rpcStart 是 gRPC 的 `StartBattle`：和 HTTP 那次 POST 一样的上限（15 秒），凭据放 metadata。
func (l *launcher) rpcStart(req startRequest) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), battleTimeout)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Service "+hex.EncodeToString(l.service))
	in := &battlepb.StartBattleRequest{Room: req.Room, Seats: int32(req.Seats), Ticks: req.Ticks,
		MapSeed: req.MapSeed, BattleId: req.BattleID, Settle: req.Settle, AbandonAfter: req.AbandonAfter}
	for _, b := range req.Bots {
		in.Bots = append(in.Bots, &battlepb.BotSeat{Seat: int32(b.Seat), Ticket: b.Ticket, Fill: b.Fill})
	}
	got, err := l.rpc.StartBattle(ctx, in)
	if err != nil {
		return "", fmt.Errorf("battle: start room %d: %s", req.Room, status.Convert(err).Message())
	}
	if got.Addr == "" {
		return "", fmt.Errorf("battle: start room %d answered without an address", req.Room)
	}
	return got.Addr, nil
}

// httpStart 是 `POST /v1/room/start`：带服务凭据，要回 200 和这一局的入口地址。
// 409（房间号开着）、400（正文有毛病）都是开不了这一局的理由，原样报给撮合器。
func (l *launcher) httpStart(req startRequest) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	r, err := http.NewRequest(http.MethodPost, l.battle+"/v1/room/start", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	r.Header.Set("Authorization", "Service "+hex.EncodeToString(l.service))
	r.Header.Set("Content-Type", "application/json")
	resp, err := battleClient.Do(r)
	if err != nil {
		return "", fmt.Errorf("battle: %w", err)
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
