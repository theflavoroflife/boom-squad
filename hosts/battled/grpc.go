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
	"sync"
	"time"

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
	tn := &trackedListener{Listener: ln, conns: map[net.Conn]struct{}{}}
	gs := grpc.NewServer()
	battlepb.RegisterBattleServer(gs, battleServer{s: s})
	go func() {
		if err := gs.Serve(tn); err != nil {
			die("grpc: %v", err)
		}
	}()
	s.grpc = ln.Addr().String() // 真正在听的（`-grpc 127.0.0.1:0` 时不是递进来的那个）
	logf("listen   %s (grpc)", s.grpc)
	return func() { stopGRPC(gs, tn) }, nil
}

// stopGRPC 是收场的最后一步：不再接新连接，等手上的请求答完再关 —— 一条已经算出回包的 RPC
// 不许被掐成 `Unavailable EOF`（第 62 次 CI 运行红在这里：叫停最后一个局的那条 AbortBattle，回包还没
// 写出去，`drain` 就因为局收完而返回、硬停先到了）。超过 5 秒还没答完就硬停：一个卡住的客户端不许拦住
// 进程退出 —— 和控制接口那边的 `Shutdown` + 5 秒是同一个意思。
func stopGRPC(gs *grpc.Server, ln *trackedListener) {
	stopGRPCWithin(gs, ln, 5*time.Second)
}

func stopGRPCWithin(gs *grpc.Server, ln *trackedListener, waitFor time.Duration) {
	done := make(chan struct{})
	go func() {
		gs.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(waitFor):
		// 硬停：我们自己掐断每一条连接（listener 上面那一步已经关了，不会有新的），客户端那边是一次
		// 失败。**不能调 `gs.Stop()`**：它和 GracefulStop 要的是同一把锁，而 GracefulStop 等连接都
		// 收完之后，是握着这把锁等处理函数回来的（grpc `Server.stop` 里 `handlersWG.Wait()` 在
		// `s.mu` 里面）—— 这时 `Stop()` 就永远卡在拿锁上（第 71 次 CI 运行红在这里）。也不等上面
		// 那个 GracefulStop 了：一个永远不回的处理函数正是走到这里的原因，那个 goroutine 留着，进程
		// 马上就退了。
		ln.closeAll()
	}
}

// trackedListener 记下每一条接进来的连接：硬停的时候由我们掐断它们（见 stopGRPCWithin）。
type trackedListener struct {
	net.Listener
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func (l *trackedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.conns[c] = struct{}{}
	l.mu.Unlock()
	return &trackedConn{Conn: c, l: l}, nil
}

// closeAll 掐断所有还开着的连接。
func (l *trackedListener) closeAll() {
	l.mu.Lock()
	for c := range l.conns {
		c.Close()
	}
	l.mu.Unlock()
}

// trackedConn 关的时候把自己从表里摘掉（表不能随连接数长）。
type trackedConn struct {
	net.Conn
	l    *trackedListener
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.l.mu.Lock()
		delete(c.l.conns, c.Conn)
		c.l.mu.Unlock()
	})
	return c.Conn.Close()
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
		BattleID: in.BattleId, Settle: in.Settle, AbandonAfter: in.AbandonAfter, Worn: in.Worn}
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

// ListRooms 是开着的房间号，加上这台机器多忙（千分比，和 HTTP `GET /v1/rooms` 的 `load` 是同一个数）：
// matchd 几个 battle 里挑一个的时候看它。
func (b battleServer) ListRooms(ctx context.Context, _ *battlepb.ListRoomsRequest) (*battlepb.ListRoomsResponse, error) {
	if err := b.auth(ctx); err != nil {
		return nil, err
	}
	load := int32(b.s.load.millis.Load())
	return &battlepb.ListRoomsResponse{Rooms: b.s.battle.Rooms(), Load: &load}, nil
}
