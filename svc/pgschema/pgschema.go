// Package pgschema 是全部 PostgreSQL 表的唯一一条迁移序列。
//
// gated（L1a 身份）和 apid（L1b 经济）共用它：L1b 的表 `REFERENCES player`
// （OVERVIEW §20.3），所以两边的表必须在同一个库里、按同一个顺序建。两个服务
// 各自迁移各自的表的话，"apid 先启动、player 表还不存在"就是一次启动失败。
package pgschema

import (
	"context"
	"embed"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema/*.sql
var schema embed.FS

// Open 连上库、确认它活着、把迁移跑到最新。
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// Migrate 按文件名顺序应用还没应用过的迁移，全部在一个事务里。
//
// 不引入迁移工具：要的只是"按顺序、每个只跑一次"。`pg_advisory_xact_lock`
// 让两个同时启动的服务排队，而不是一起建同一张表。
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	files, err := schema.ReadDir("schema")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name())
	}
	sort.Strings(names)

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7900)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS schema_version (version INT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	var have int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_version`).Scan(&have); err != nil {
		return err
	}
	for _, name := range names {
		v, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("schema/%s: a migration must start with its number", name)
		}
		if v <= have {
			continue
		}
		body, err := schema.ReadFile("schema/" + name)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			return fmt.Errorf("schema/%s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_version (version) VALUES ($1)`, v); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TestURL 是测试要连的那个库（`PG_TEST_URL`）。
//
// 没设的时候：`PG_REQUIRED=1` 就是一次失败，否则跳过并说明原因。CI 里是一个
// postgres:17 的容器；开发机上 `scripts/pg-local.sh` 起一个便携版的 17（2026-12-18 起；
// 之前开发机不装 PG，这条路径只在 CI 里跑）。一个在 CI 里也只是跳过的测试等于没有
// 测试（`WORMS_REQUIRE_WASM` 的同一条机制），所以两边都设 PG_REQUIRED=1。
func TestURL(t testing.TB) string {
	t.Helper()
	url := os.Getenv("PG_TEST_URL")
	if url == "" {
		if os.Getenv("PG_REQUIRED") == "1" {
			t.Fatal("PG_REQUIRED=1 but PG_TEST_URL is not set: the PostgreSQL path would go untested")
		}
		t.Skip("no PG_TEST_URL: this test needs PostgreSQL (CI, or scripts/pg-local.sh on the dev machine)")
	}
	return url
}
