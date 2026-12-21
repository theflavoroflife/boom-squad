package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
)

// pgStore 是 `Store` 的 PostgreSQL 实现。表和迁移在 `svc/pgschema`（和 apid 的
// 经济表是同一条迁移序列）。
//
// **这条路径在开发机上不跑**（本机不装 PG，是一个决定）。它在 CI 里跑：
// 一致性测试在 `PG_REQUIRED=1` 时没有 PG 就判失败，闸表的 gated 在
// CI 里连的是一个 PG 服务容器。
type pgStore struct {
	pool *pgxpool.Pool
}

func openPG(ctx context.Context, url string) (*pgStore, error) {
	pool, err := pgschema.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	return &pgStore{pool: pool}, nil
}

// SignIn：先查；没有就在**一个事务里**建 player 并认领 (platform, external_id)。
// 认领输给了并发的另一次首登（`ON CONFLICT DO NOTHING` 插了 0 行）就回滚 ——
// 连同刚建的那个 player 一起，于是不留孤儿 —— 再查一次，拿到赢家的那个。
func (s *pgStore) SignIn(ctx context.Context, platform, externalID string) (uint64, bool, error) {
	const find = `SELECT player_id FROM player_auth WHERE platform = $1 AND external_id = $2`
	var id int64
	err := s.pool.QueryRow(ctx, find, platform, externalID).Scan(&id)
	if err == nil {
		return uint64(id), false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `INSERT INTO player DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		return 0, false, err
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO player_auth (platform, external_id, player_id) VALUES ($1, $2, $3)
		 ON CONFLICT (platform, external_id) DO NOTHING`, platform, externalID, id)
	if err != nil {
		return 0, false, err
	}
	if tag.RowsAffected() == 1 {
		if err := tx.Commit(ctx); err != nil {
			return 0, false, err
		}
		return uint64(id), true, nil
	}
	_ = tx.Rollback(ctx)
	if err := s.pool.QueryRow(ctx, find, platform, externalID).Scan(&id); err != nil {
		return 0, false, err
	}
	return uint64(id), false, nil
}

func (s *pgStore) NewSession(ctx context.Context, player uint64, ttl time.Duration, now time.Time) ([]byte, error) {
	t, h, err := newToken()
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO player_session (token_hash, player_id, expires_at) VALUES ($1, $2, $3)`,
		h[:], int64(player), now.Add(ttl))
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Session 用调用方给的 `now`，不用数据库的 `now()`：两种实现必须对"过期"
// 有同一个定义，否则一致性测试比的是两台机器的时钟。
func (s *pgStore) Session(ctx context.Context, token []byte, now time.Time) (uint64, error) {
	h := sha256.Sum256(token)
	var id int64
	err := s.pool.QueryRow(ctx,
		`SELECT player_id FROM player_session WHERE token_hash = $1 AND expires_at > $2`,
		h[:], now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoSession
	}
	if err != nil {
		return 0, err
	}
	return uint64(id), nil
}

// Ping 问库一次（`GET /v1/health`）：连接池拿一条连接发一条空查询，`ctx` 到点就回它的错。
func (s *pgStore) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *pgStore) Close() { s.pool.Close() }
