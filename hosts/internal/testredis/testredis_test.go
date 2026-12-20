package testredis

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// 没设 REDIS_TEST_URL：一个 miniredis，能 PING，URL 是 redis://127.0.0.1:<端口>/0。
func TestWithoutTheVariableItStartsAMiniredis(t *testing.T) {
	t.Setenv("REDIS_TEST_URL", "") // CI 里这个变量是设着的（真 Redis）；空 = 没设
	url, rdb := Open(t)
	if !strings.HasPrefix(url, "redis://127.0.0.1:") || !strings.HasSuffix(url, "/0") {
		t.Fatalf("Open gave %s, want redis://127.0.0.1:<port>/0", url)
	}
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("cannot ping what Open started: %v", err)
	}
}

// 设了 REDIS_TEST_URL：用它，带这个包自己的 DB 编号（0–15，同一个包每次都是同一个）；进去之前留在那个 DB 里的
// 东西被清掉 —— 每个测试从白纸开始。
func TestWithTheVariableItUsesThatServerAndItsOwnDatabase(t *testing.T) {
	srv := miniredis.RunT(t)
	t.Setenv("REDIS_TEST_URL", "redis://"+srv.Addr())

	url, rdb := Open(t)
	i := strings.LastIndex(url, "/")
	n, err := strconv.Atoi(url[i+1:])
	if err != nil || n < 0 || n > 15 || !strings.HasPrefix(url[:i], "redis://"+srv.Addr()) {
		t.Fatalf("Open gave %s, want redis://%s/<0-15>", url, srv.Addr())
	}
	if err := rdb.Set(context.Background(), "left-behind", "x", 0).Err(); err != nil {
		t.Fatal(err)
	}
	again, rdb2 := Open(t)
	if again != url {
		t.Fatalf("the same package got %s then %s; a package must always land on the same database", url, again)
	}
	if v, err := rdb2.Get(context.Background(), "left-behind").Result(); err != redis.Nil {
		t.Fatalf("a key left in db %d survived a second Open: %q %v", n, v, err)
	}
}

// 指到一台连不上的 Redis：是一个错误（`Open` 把它变成红），而不是悄悄退回 miniredis。
func TestAnUnreachableVariableIsAnError(t *testing.T) {
	if _, rdb, err := openReal("redis://127.0.0.1:1", "x.test"); err == nil {
		_ = rdb.Close()
		t.Fatal("openReal accepted a Redis it cannot reach")
	}
	if _, _, err := openReal("not a url", "x.test"); err == nil {
		t.Fatal("openReal accepted a URL that does not parse")
	}
}
