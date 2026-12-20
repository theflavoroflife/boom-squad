// Package testredis 给要 Redis 的测试一台 Redis。
//
// `REDIS_TEST_URL` 没设（本机默认）：起一个 miniredis，一个测试一台 —— 和真 Redis 的差别见 README
// 「替身」那张表。设了（CI 的闸表作业带一个 redis 容器）：用那台真的。真 Redis 是几个包共用的，而流名是
// 写死的（`taskqueue.DefaultStream`……），`go test ./...` 又并行跑几个包，所以按**测试程序的名字**给每个包
// 分一个 DB（0–15；2026-12-21 用到 Redis 的五个包是 5 / 12 / 10 / 3 / 6，不撞），进去之前和测试结束之后都
// `FLUSHDB` 自己这个 DB。**`REDIS_TEST_URL` 指的必须是可以随便清空的测试 Redis**（和 `PG_TEST_URL` 一样）。
package testredis

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// databases 是一台默认配置的 Redis 带的 DB 个数。
const databases = 16

// Open 返回这个测试该用的 Redis：一个 URL（给那些只收 `-queue redis://…` 的程序）和一个连上它的客户端
// （测试结束时关掉）。
func Open(t testing.TB) (string, *redis.Client) {
	t.Helper()
	if raw := os.Getenv("REDIS_TEST_URL"); raw != "" {
		// 连不上就红：不悄悄退回 miniredis —— 那样 CI 会在一台谁也没看过的替身上永远绿。
		url, rdb, err := openReal(raw, testBinary())
		if err != nil {
			t.Fatalf("REDIS_TEST_URL %s: %v", raw, err)
		}
		t.Cleanup(func() { _ = rdb.Close() })
		t.Cleanup(func() { _ = rdb.FlushDB(context.Background()).Err() })
		return url, rdb
	}
	srv := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return "redis://" + srv.Addr() + "/0", rdb
}

// openReal 连上 `raw` 那台，DB 按 `binary`（测试程序的名字）分，进去之前先把它清空。
func openReal(raw, binary string) (string, *redis.Client, error) {
	opts, err := redis.ParseURL(raw)
	if err != nil {
		return "", nil, err
	}
	opts.DB = databaseFor(binary)
	rdb := redis.NewClient(opts)
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		_ = rdb.Close()
		return "", nil, fmt.Errorf("cannot flush db %d: %w", opts.DB, err)
	}
	return fmt.Sprintf("redis://%s/%d", opts.Addr, opts.DB), rdb, nil
}

// databaseFor 把测试程序的名字（`battled.test`）变成一个 DB 编号。按名字不按路径：路径在每台机器上都不同。
func databaseFor(binary string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(binary))
	return int(h.Sum32() % databases)
}

// testBinary 是这个测试程序的名字，不带目录和 `.exe`。
func testBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSuffix(filepath.Base(exe), ".exe")
}
