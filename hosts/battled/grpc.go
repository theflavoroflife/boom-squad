package main

// gRPC 那一面（`-grpc host:port`，`proto/battle/v1/battle.proto`）：和 HTTP 控制接口是
// 同一套开房 / 收掉 / 列表，都走到 `server.openRoom` 那里 —— 两条路只差传输。凭据还是
// `Service <hex>`，放在 metadata 的 `authorization` 里。
//
// HTTP 那条留着：闸表、测试和 curl 调试都走它。§6.5 里 match → battle 的正式形状是这里的
// `StartBattle`；matchd 用 `-battle grpc://host:port` 选它。

import (
	"context"
	"errors"
	"net"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/battlepb"
)

type battleServer struct {
	battlepb.UnimplementedBattleServer
	s *server
}

// listenGRPC 占住端口（占不住就回错，启动失败），然后在 goroutine 里服务。
func (s *server) listenGRPC(addr string) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	gs := grpc.NewServer()
	battlepb.RegisterBattleServer(gs, battleServer{s: s})
	go func() {
		if err := gs.Serve(ln); err != nil {
			die("grpc: %v", err)
		}
	}()
	logf("listen   %s (grpc)", addr)
	return gs.Stop, nil
}

func (b battleServer) auth(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	if !b.s.serviceOK(strings.Join(md.Get("authorization"), " ")) {
		return status.Error(codes.Unauthenticated, "a service credential is required")
	}
	return nil
}

func (b battleServer) StartBattle(ctx context.Context, in *battlepb.StartBattleRequest) (*battlepb.StartBattleResponse, error) {
	if err := b.auth(ctx); err != nil {
		return nil, err
	}
	req := startRequest{Room: in.Room, Seats: int(in.Seats), Ticks: in.Ticks,
		Seed: in.Seed, MapSeed: in.MapSeed, Record: in.Record,
		BattleID: in.BattleId, Settle: in.Settle, AbandonAfter: in.AbandonAfter}
	for _, bot := range in.Bots {
		req.Bots = append(req.Bots, botRequest{Seat: int(bot.Seat), Ticket: bot.Ticket, Fill: bot.Fill})
	}
	addr, err := b.s.openRoom(req)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrRoomExists):
			return nil, status.Error(codes.AlreadyExists, err.Error())
		case errors.Is(err, errDraining):
			// 收场中的 battle 和连不上的 battle 在 matchd 那边是一个待遇（换下一个）。
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &battlepb.StartBattleResponse{Addr: addr}, nil
}

func (b battleServer) AbortBattle(ctx context.Context, in *battlepb.AbortBattleRequest) (*battlepb.AbortBattleResponse, error) {
	if err := b.auth(ctx); err != nil {
		return nil, err
	}
	return &battlepb.AbortBattleResponse{Aborted: b.s.battle.Abort(in.Room)}, nil
}

func (b battleServer) ListRooms(ctx context.Context, _ *battlepb.ListRoomsRequest) (*battlepb.ListRoomsResponse, error) {
	if err := b.auth(ctx); err != nil {
		return nil, err
	}
	return &battlepb.ListRoomsResponse{Rooms: b.s.battle.Rooms()}, nil
}
