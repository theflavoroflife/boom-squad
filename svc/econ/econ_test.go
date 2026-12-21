package econ

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/content"
	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
)

// TestNoSkuSellsGemsForCoins：`coins → gems` 永久禁止（§20.1）。不要 PG。
func TestNoSkuSellsGemsForCoins(t *testing.T) {
	for id, s := range SKUs {
		if s.PriceIn == Coins && s.GrantIn == Gems {
			t.Errorf("sku %s sells gems for coins — every coin faucet would become a mint", id)
		}
		if s.ID != id || s.Price <= 0 || s.GrantCount <= 0 {
			t.Errorf("sku %s is malformed: %+v", id, s)
		}
	}
}

func setup(t *testing.T) (*Econ, func(gems int64) uint64) {
	t.Helper()
	url := pgschema.TestURL(t)
	ctx := context.Background()
	pool, err := pgschema.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := New(pool)
	n := 0
	newPlayer := func(gems int64) uint64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO player DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if gems > 0 {
			n++
			if _, err := e.GrantIAP(ctx, uint64(id), gems, fmt.Sprintf("%s-seed-%d-%d", t.Name(), id, n)); err != nil {
				t.Fatal(err)
			}
		}
		return uint64(id)
	}
	return e, newPlayer
}

// TestConcurrentPurchase 是 §20.10 的并发扣款闸：余额刚好够一次，50 路并发，
// 成功 = 1，gems = 0。
func TestConcurrentPurchase(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	p := newPlayer(SKUs["coins_100"].Price)
	const n = 50
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = e.Purchase(ctx, p, "coins_100", fmt.Sprintf("k%d", i))
		})
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrInsufficient):
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	w, _ := e.Wallet(ctx, p)
	if ok != 1 || w.Gems != 0 || w.Coins != 100 {
		t.Fatalf("%d purchases succeeded, wallet %+v; want exactly 1, gems 0, coins 100", ok, w)
	}
}

// TestDuplicateDelivery 是 §20.10 的重复投递闸：同一个幂等键第二次来
// （= Commit 之后连接断了、客户端重试），余额不变。
func TestDuplicateDelivery(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	p := newPlayer(50)
	if _, err := e.Purchase(ctx, p, "coins_100", "once"); err != nil {
		t.Fatal(err)
	}
	before, _ := e.Wallet(ctx, p)
	if _, err := e.Purchase(ctx, p, "coins_100", "once"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("a repeated key gave %v, want ErrDuplicate", err)
	}
	receipt := fmt.Sprintf("%s-r-%d", t.Name(), p)
	if _, err := e.GrantIAP(ctx, p, 7, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := e.GrantIAP(ctx, p, 7, receipt); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("a repeated receipt gave %v, want ErrDuplicate", err)
	}
	after, _ := e.Wallet(ctx, p)
	if after.Coins != before.Coins || after.Gems != before.Gems+7 {
		t.Fatalf("wallet went %+v → %+v; the duplicates must not have moved anything", before, after)
	}
}

// TestReconcileAfterWorkload 是 §20.10 的对账闸：一批混合负载之后，
// SUM(ledger) != balance 的行数 = 0。
func TestReconcileAfterWorkload(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	for i := range 5 {
		p := newPlayer(int64(30 + i*40))
		for j := range 6 {
			_, _ = e.Purchase(ctx, p, "coins_100", fmt.Sprintf("w%d", j))
		}
		_, _ = e.Purchase(ctx, p, "coins_1200", "big")
	}
	bad, err := e.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 0 {
		t.Fatalf("%d wallet rows disagree with their ledger: %+v", len(bad), bad)
	}
}

// TestSettleOnce：同一局的结果投递两次（Stream 重投 / roomd 重试），金币只发一次；
// 赢家 30、输家 10、bot 席位什么都不拿；对账仍然为 0。
func TestSettleOnce(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	battle := fmt.Sprintf("%s-%d", t.Name(), a)
	if err := e.StartBattle(ctx, battle, []uint64{a, b, 0}, nil); err != nil {
		t.Fatal(err)
	}
	o := Outcome{BattleID: battle, WinnerSeat: 1, EndTick: 6931, FinalHash: "0x1"}
	for i, want := range []bool{true, false} {
		got, err := e.Settle(ctx, o)
		if err != nil || got != want {
			t.Fatalf("settle #%d: settled=%v err=%v, want %v", i+1, got, err, want)
		}
	}
	wa, _ := e.Wallet(ctx, a)
	wb, _ := e.Wallet(ctx, b)
	if wa.Coins != RewardRest || wb.Coins != RewardWin {
		t.Fatalf("loser has %d coins, winner %d; want %d / %d", wa.Coins, wb.Coins, RewardRest, RewardWin)
	}
	if _, err := e.Settle(ctx, Outcome{BattleID: battle + "-never"}); err == nil {
		t.Error("settling a battle that was never started must be an error")
	}
	if bad, err := e.Reconcile(ctx); err != nil || len(bad) != 0 {
		t.Fatalf("reconcile after settlement: %v %+v", err, bad)
	}
}

// 不要 PG：商城里的每一件装饰物都必须真的在 content/cosmetics.txt 里。
func TestCosmeticPricesNameRealCosmetics(t *testing.T) {
	for id, price := range CosmeticPrices {
		if content.CosmeticBit(id) < 0 {
			t.Errorf("%s is for sale but is not in content/cosmetics.txt", id)
		}
		if price <= 0 {
			t.Errorf("%s has price %d", id, price)
		}
	}
}

// 不要 PG：bitset 的两个小函数。
func TestBitset(t *testing.T) {
	var b []byte
	for _, i := range []int{0, 7, 8, 21} {
		b = setBit(b, i)
	}
	for i := range 24 {
		want := i == 0 || i == 7 || i == 8 || i == 21
		if hasBit(b, i) != want {
			t.Errorf("bit %d = %v, want %v", i, hasBit(b, i), want)
		}
	}
	if hasBit(nil, 0) || hasBit(b, 999) {
		t.Error("bits past the end must read as not owned")
	}
	cleared := clearBit(b, 7)
	for i := range 24 {
		want := i == 0 || i == 8 || i == 21
		if hasBit(cleared, i) != want {
			t.Errorf("after clearing bit 7, bit %d = %v, want %v", i, hasBit(cleared, i), want)
		}
	}
	if !hasBit(b, 7) {
		t.Error("clearBit must not touch the slice it was given")
	}
}

// TestBuyCosmetic：用对局奖励的金币买一顶帽子；再买一次被拒且不扣钱；对账为 0。
func TestBuyCosmetic(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	p := newPlayer(30)
	if _, err := e.Purchase(ctx, p, "coins_100", "gems-to-coins"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Purchase(ctx, p, "coins_100", "gems-to-coins-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.BuyCosmetic(ctx, p, "hat_party", "hat-1"); err != nil {
		t.Fatal(err)
	}
	before, _ := e.Wallet(ctx, p)
	if _, err := e.BuyCosmetic(ctx, p, "hat_party", "hat-2"); !errors.Is(err, ErrAlreadyOwned) {
		t.Fatalf("buying an owned hat gave %v, want ErrAlreadyOwned", err)
	}
	after, _ := e.Wallet(ctx, p)
	if after != before {
		t.Fatalf("a refused purchase moved the wallet: %+v → %+v", before, after)
	}
	owned, err := e.Cosmetics(ctx, p)
	if err != nil || len(owned) != 1 || owned[0] != "hat_party" {
		t.Fatalf("owned = %v (%v), want [hat_party]", owned, err)
	}
	if bad, err := e.Reconcile(ctx); err != nil || len(bad) != 0 {
		t.Fatalf("reconcile: %v %+v", err, bad)
	}
}

// TestWearCosmetic：只能戴拥有的；同一种（id 的前缀：hat / grave / skin）只戴一件，再戴一件就换下来；
// 不存在的 id、没买过的都是错，而且什么都没改；没戴过的玩家回空；戴不改变拥有。
func TestWearCosmetic(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	p := newPlayer(50)
	for i := range 5 {
		if _, err := e.Purchase(ctx, p, "coins_100", fmt.Sprintf("gems-to-coins-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for id, key := range map[string]string{"hat_party": "h1", "grave_cross": "g1", "grave_rock": "g2"} {
		if _, err := e.BuyCosmetic(ctx, p, id, key); err != nil {
			t.Fatal(err)
		}
	}
	if worn, err := e.Worn(ctx, p); err != nil || len(worn) != 0 {
		t.Fatalf("a fresh player wears %v (%v), want nothing", worn, err)
	}
	if _, err := e.WearCosmetic(ctx, p, "skin_gold"); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("wearing an unowned skin gave %v, want ErrNotOwned", err)
	}
	if _, err := e.WearCosmetic(ctx, p, "hat_nothing"); !errors.Is(err, ErrNoSuchCosmetic) {
		t.Fatalf("wearing an id that does not exist gave %v, want ErrNoSuchCosmetic", err)
	}
	if worn, err := e.Worn(ctx, p); err != nil || len(worn) != 0 {
		t.Fatalf("a refused wear changed what is worn: %v (%v)", worn, err)
	}
	worn, err := e.WearCosmetic(ctx, p, "hat_party")
	if err != nil || fmt.Sprint(worn) != "[hat_party]" {
		t.Fatalf("after wearing hat_party: %v (%v), want [hat_party]", worn, err)
	}
	if worn, err = e.WearCosmetic(ctx, p, "grave_cross"); err != nil || fmt.Sprint(worn) != "[hat_party grave_cross]" {
		t.Fatalf("after also wearing grave_cross: %v (%v), want [hat_party grave_cross]", worn, err)
	}
	if worn, err = e.WearCosmetic(ctx, p, "grave_rock"); err != nil || fmt.Sprint(worn) != "[hat_party grave_rock]" {
		t.Fatalf("wearing another grave must replace the first: %v (%v), want [hat_party grave_rock]", worn, err)
	}
	if again, err := e.Worn(ctx, p); err != nil || fmt.Sprint(again) != "[hat_party grave_rock]" {
		t.Fatalf("Worn: %v (%v), want [hat_party grave_rock]", again, err)
	}
	if owned, err := e.Cosmetics(ctx, p); err != nil || fmt.Sprint(owned) != "[hat_party grave_cross grave_rock]" {
		t.Fatalf("wearing changed what is owned: %v (%v)", owned, err)
	}
	if bad, err := e.Reconcile(ctx); err != nil || len(bad) != 0 {
		t.Fatalf("reconcile: %v %+v", err, bad)
	}
}

// 不要 PG：Elo 的几条性质。
func TestElo(t *testing.T) {
	got := Elo([]int{1000, 1000}, 0)
	if got[0] != 1016 || got[1] != 984 {
		t.Errorf("even 1v1, seat 0 wins: %v, want [1016 984]", got)
	}
	if d := Elo([]int{1000, 1000}, -1); d[0] != 1000 || d[1] != 1000 {
		t.Errorf("even draw moved ratings: %v", d)
	}
	// 爆冷：低分赢高分，挪得比平分对局多。
	up := Elo([]int{800, 1200}, 0)
	if up[0]-800 <= 16 {
		t.Errorf("an upset win moved only %d points", up[0]-800)
	}
	// 两人局总分守恒。
	for _, c := range [][]int{{1000, 1000}, {1234, 987}, {1500, 900}} {
		for w := -1; w < 2; w++ {
			r := Elo(c, w)
			if r[0]+r[1] != c[0]+c[1] {
				t.Errorf("Elo(%v, %d) = %v: the total moved", c, w, r)
			}
		}
	}
}

// TestSettleRates：真人对真人的局动 MMR、记战绩；有 bot 的局只记战绩不动 MMR。
func TestSettleRates(t *testing.T) {
	e, newPlayer := setup(t)
	ctx := context.Background()
	a, b := newPlayer(0), newPlayer(0)
	pvp := fmt.Sprintf("%s-pvp-%d", t.Name(), a)
	if err := e.StartBattle(ctx, pvp, []uint64{a, b}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Settle(ctx, Outcome{BattleID: pvp, WinnerSeat: 0}); err != nil {
		t.Fatal(err)
	}
	pa, _ := e.Profile(ctx, a)
	pb, _ := e.Profile(ctx, b)
	if pa.MMR != 1016 || pb.MMR != 984 || pa.Wins != 1 || pb.Games != 1 {
		t.Fatalf("after a rated win: a=%+v b=%+v", pa, pb)
	}
	bot := fmt.Sprintf("%s-bot-%d", t.Name(), a)
	if err := e.StartBattle(ctx, bot, []uint64{a, 0}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Settle(ctx, Outcome{BattleID: bot, WinnerSeat: 0}); err != nil {
		t.Fatal(err)
	}
	pa2, _ := e.Profile(ctx, a)
	if pa2.MMR != pa.MMR || pa2.Games != 2 || pa2.Wins != 2 {
		t.Fatalf("a win against a bot moved MMR or skipped the stats: %+v → %+v", pa, pa2)
	}
}
