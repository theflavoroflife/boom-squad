package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Store 是 L1a 的身份那一半（OVERVIEW §20.2）：player + player_auth + 会话。
//
// ## 没有密码
//
// §20.2：L1a 在 Steam 下"这一整块被 Steamworks 替掉"，而这个项目的范围是
// PC / Steam。所以这里的形状是**平台担保了一个外部 ID** → 找到或建出那个
// player → 发一个会话。今天只有 `dev` 平台（外部 ID = 你说的名字）；`steam`
// 平台（`AuthenticateUserTicket`）插进同一个 `SignIn`，链上别的东西不用改。
//
// ## 只有 gated 碰它
//
// §17.1：battle 进程不连数据库。matchd 也不连 —— 它问 gated `whoami`。
type Store interface {
	// SignIn 找到或建出 (platform, externalID) 对应的 player。
	// 同一对并发首登多少次都**恰好**建一个 player。
	SignIn(ctx context.Context, platform, externalID string) (player uint64, created bool, err error)
	// NewSession 发一个会话。返回的 token 是唯一一份明文：库里只存它的 sha256。
	NewSession(ctx context.Context, player uint64, ttl time.Duration, now time.Time) (token []byte, err error)
	// Session 是这个 token 属于谁。不存在或过期都是 ErrNoSession ——
	// 对调用方说的是同一句话（"重新登录"），不给伪造者区分两者的信号。
	Session(ctx context.Context, token []byte, now time.Time) (player uint64, err error)
	// Ping 是"库还连得上吗"（`GET /v1/health` 问它）；内存的那份永远连得上。
	Ping(ctx context.Context) error
	Close()
}

// ErrNoSession 是"这个会话不存在或者过期了"。
var ErrNoSession = errors.New("no such session (unknown or expired)")

// BotAccountBase 是 bot 账号区间的下界（matchd 的 `botAccount` 是
// `1<<62 | room<<8 | seat`）。真账号**必须**在它下面：PG 那边是一条
// `CHECK`，内存那边是 `SignIn` 里一个响亮的错误。今天之前这条隔离只是一句注释。
const BotAccountBase = uint64(1) << 62

// SessionTokenBytes 是会话 token 的长度。
const SessionTokenBytes = 32

func newToken() ([]byte, [32]byte, error) {
	t := make([]byte, SessionTokenBytes)
	if _, err := rand.Read(t); err != nil {
		return nil, [32]byte{}, err
	}
	return t, sha256.Sum256(t), nil
}

// ── 内存实现：本机和闸表用。进程退出 = 账号全没 ────────────────────

type memSession struct {
	player  uint64
	expires time.Time
}

type memStore struct {
	mu       sync.Mutex
	next     uint64
	auth     map[[2]string]uint64
	sessions map[[32]byte]memSession
}

func newMemStore() *memStore {
	return &memStore{next: 1, auth: map[[2]string]uint64{}, sessions: map[[32]byte]memSession{}}
}

func (m *memStore) SignIn(_ context.Context, platform, externalID string) (uint64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := [2]string{platform, externalID}
	if id, ok := m.auth[k]; ok {
		return id, false, nil
	}
	if m.next >= BotAccountBase {
		return 0, false, fmt.Errorf("player ids reached the bot range (%d)", BotAccountBase)
	}
	id := m.next
	m.next++
	m.auth[k] = id
	return id, true, nil
}

func (m *memStore) NewSession(_ context.Context, player uint64, ttl time.Duration, now time.Time) ([]byte, error) {
	t, h, err := newToken()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.sessions[h] = memSession{player: player, expires: now.Add(ttl)}
	m.mu.Unlock()
	return t, nil
}

func (m *memStore) Session(_ context.Context, token []byte, now time.Time) (uint64, error) {
	h := sha256.Sum256(token)
	m.mu.Lock()
	s, ok := m.sessions[h]
	m.mu.Unlock()
	if !ok || !now.Before(s.expires) {
		return 0, ErrNoSession
	}
	return s.player, nil
}

func (m *memStore) Ping(context.Context) error { return nil }

func (m *memStore) Close() {}
