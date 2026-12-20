//go:build ignore

// pgreset 把一个**可以随便清空的** PostgreSQL 测试库清成一张白纸：
// `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`（迁移由之后的 pgschema.Open 从头跑）。
//
// 给 scripts/econ-pairs.sh 用：每条变异之间清一次库，这样不依赖机器上有没有 `psql`（GitHub 的
// runner 有，GitLab 的 golang:bookworm 镜像没有）。一个文件、`go run` 跑，所以不进任何包。
//
//	go run scripts/pgreset.go "$PG_TEST_URL"
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run scripts/pgreset.go <postgres-url>")
		os.Exit(2)
	}
	if err := reset(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "pgreset:", err)
		os.Exit(1)
	}
}

func reset(ctx context.Context, url string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(ctx) //nolint:errcheck // 只是个测试库，关不上也无所谓
	_, err = conn.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public;")
	return err
}
