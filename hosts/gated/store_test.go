package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"
)

// stores 是要跑一致性测试的全部实现。
//
// 内存那份永远跑。PG 那份在设了 `GATED_PG`（一个连接串）时跑；
// `GATED_REQUIRE_PG=1` 时**没设就是失败**，不是跳过 —— 这个仓库在开发机上
// 不装 PG（一个决定），所以 PG 路径唯一跑的地方是 CI，而一个在 CI 里也只是
// 跳过的测试等于没有测试（`WORMS_REQUIRE_WASM` 的同一条机制）。
func stores(t *testing.T) map[string]Store {
	t.Helper()
	out := map[string]Store{"memory": newMemStore()}
	url := os.Getenv("GATED_PG")
	if url == "" {
		if os.Getenv("GATED_REQUIRE_PG") == "1" {
			t.Fatal("GATED_REQUIRE_PG=1 but GATED_PG is not set: the PostgreSQL store would go untested")
		}
		return out
	}
	pg, err := openPG(context.Background(), url)
	if err != nil {
		t.Fatalf("GATED_PG is set but: %v", err)
	}
	t.Cleanup(pg.Close)
	out["postgres"] = pg
	return out
}

// uniq 让每次运行用新的外部 ID：PG 那份库在一个 CI job 里是共享的、
// 不清空的，而测试不许依赖"这个名字以前没人用过"之外的任何状态。
func uniq(t *testing.T) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return t.Name() + "-" + hex.EncodeToString(b)
}

var testNow = time.Unix(1_800_000_000, 0)

func TestSignInIsStable(t *testing.T) {
	ctx := context.Background()
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			who := uniq(t)
			a, created, err := s.SignIn(ctx, "dev", who)
			if err != nil || !created {
				t.Fatalf("first sign-in: id=%d created=%v err=%v", a, created, err)
			}
			b, created, err := s.SignIn(ctx, "dev", who)
			if err != nil || created || b != a {
				t.Fatalf("second sign-in: id=%d created=%v err=%v, want %d / false", b, created, err, a)
			}
			// 另一个平台上的同一个字符串是另一个人。
			c, _, err := s.SignIn(ctx, "steam", who)
			if err != nil || c == a {
				t.Errorf("the same id on another platform gave %d (err %v), want a new player", c, err)
			}
			if a == 0 || a >= BotAccountBase || c >= BotAccountBase {
				t.Errorf("player ids %d / %d must be in 1..1<<62 (the bot range is above)", a, c)
			}
		})
	}
}

// TestConcurrentFirstSignIn 是 §20.10 并发扣款那条闸的同一种：同一个外部 ID
// 50 路并发首登，**恰好一个** player，而且恰好一路说"是我建的"。
//
// 两种实现靠的不是同一个东西 —— 内存那份靠锁，PG 那份靠主键 + ON CONFLICT
// —— 所以这条要两边都跑。
func TestConcurrentFirstSignIn(t *testing.T) {
	ctx := context.Background()
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			who := uniq(t)
			const n = 50
			ids := make([]uint64, n)
			made := make([]bool, n)
			errs := make([]error, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ids[i], made[i], errs[i] = s.SignIn(ctx, "dev", who)
				}()
			}
			wg.Wait()
			creators := 0
			for i := range n {
				if errs[i] != nil {
					t.Fatalf("sign-in %d: %v", i, errs[i])
				}
				if ids[i] != ids[0] {
					t.Fatalf("sign-in %d got player %d, sign-in 0 got %d: one person, two players", i, ids[i], ids[0])
				}
				if made[i] {
					creators++
				}
			}
			if creators != 1 {
				t.Errorf("%d sign-ins said they created the player, want exactly 1", creators)
			}
		})
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			p, _, err := s.SignIn(ctx, "dev", uniq(t))
			if err != nil {
				t.Fatal(err)
			}
			tok, err := s.NewSession(ctx, p, time.Hour, testNow)
			if err != nil {
				t.Fatal(err)
			}
			if len(tok) != SessionTokenBytes {
				t.Fatalf("token is %d bytes, want %d", len(tok), SessionTokenBytes)
			}
			if got, err := s.Session(ctx, tok, testNow); err != nil || got != p {
				t.Fatalf("session round trip: %d, %v (want %d)", got, err, p)
			}
			// 到期那一刻就不算了（和票据同一个半开区间）。
			if _, err := s.Session(ctx, tok, testNow.Add(time.Hour)); !errors.Is(err, ErrNoSession) {
				t.Errorf("a session at its expiry instant gave %v, want ErrNoSession", err)
			}
			forged := append([]byte(nil), tok...)
			forged[0] ^= 1
			if _, err := s.Session(ctx, forged, testNow); !errors.Is(err, ErrNoSession) {
				t.Errorf("a token with one flipped bit gave %v, want ErrNoSession", err)
			}
			if _, err := s.Session(ctx, nil, testNow); !errors.Is(err, ErrNoSession) {
				t.Errorf("an empty token gave %v, want ErrNoSession", err)
			}
		})
	}
}
