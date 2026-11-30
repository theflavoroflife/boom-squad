package econ

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"gitlab.papegames.com/xingyin/boom-squad/content"
)

// 装饰性解锁（OVERVIEW §20.6）：皮肤 / 帽子 / 墓碑。只有"有 / 没有"两态，
// 所以一个玩家一个 bitset 列，不是一行一件。

// CosmeticPrices 是商城里卖的装饰物（金币价）。id 必须在 content/cosmetics.txt
// 里 —— `TestCosmeticPricesNameRealCosmetics` 守着。表里有、这里没有的 id
// 是"不卖"（活动送的、成就给的）。
var CosmeticPrices = map[string]int64{
	"hat_party":   200,
	"hat_crown":   500,
	"grave_cross": 150,
	"grave_rock":  150,
	"skin_gold":   1000,
}

var (
	// ErrAlreadyOwned 是已经有了。在扣钱**之前**判断：重复买一件不该扣钱。
	ErrAlreadyOwned = errors.New("econ: already owned")
	// ErrNotForSale 是这个 id 不在商城里（或者根本不存在）。
	ErrNotForSale = errors.New("econ: not for sale")
)

// BuyCosmetic 用金币买一件装饰物。和 `Purchase` 同一个形状：幂等闸门是第一句，
// 扣款是条件 UPDATE，发货（置位）在同一个事务里。
func (e *Econ) BuyCosmetic(ctx context.Context, player uint64, id, idemKey string) (Wallet, error) {
	price, ok := CosmeticPrices[id]
	bit := content.CosmeticBit(id)
	if !ok || bit < 0 {
		return Wallet{}, ErrNotForSale
	}
	if idemKey == "" || len(idemKey) > 128 {
		return Wallet{}, errors.New("econ: an idempotency key of 1..128 characters is required")
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return Wallet{}, err
	}
	defer tx.Rollback(ctx)

	var order int64
	err = tx.QueryRow(ctx, `
		INSERT INTO purchase_order (player_id, sku, price_currency, price_amount, idempotency_key, status)
		VALUES ($1, $2, 'coins', $3, $4, 'pending')
		ON CONFLICT (player_id, idempotency_key) DO NOTHING
		RETURNING order_id`, int64(player), "cosmetic:"+id, price, idemKey).Scan(&order)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wallet{}, ErrDuplicate
	}
	if err != nil {
		return Wallet{}, err
	}

	// 先锁住这一行、看有没有，**再**扣钱。
	if _, err := tx.Exec(ctx,
		`INSERT INTO player_cosmetic (player_id) VALUES ($1) ON CONFLICT (player_id) DO NOTHING`, int64(player)); err != nil {
		return Wallet{}, err
	}
	var owned []byte
	if err := tx.QueryRow(ctx,
		`SELECT owned FROM player_cosmetic WHERE player_id = $1 FOR UPDATE`, int64(player)).Scan(&owned); err != nil {
		return Wallet{}, err
	}
	if hasBit(owned, bit) {
		return Wallet{}, ErrAlreadyOwned
	}

	if err := ensureWallet(ctx, tx, player); err != nil {
		return Wallet{}, err
	}
	if _, err := move(ctx, tx, player, Coins, -price, "cosmetic", "order", strconv.FormatInt(order, 10)); err != nil {
		return Wallet{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE player_cosmetic SET owned = $2, updated_at = now() WHERE player_id = $1`,
		int64(player), setBit(owned, bit)); err != nil {
		return Wallet{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE purchase_order SET status = 'done' WHERE order_id = $1`, order); err != nil {
		return Wallet{}, err
	}
	w, err := walletIn(ctx, tx, player)
	if err != nil {
		return Wallet{}, err
	}
	return w, tx.Commit(ctx)
}

// Cosmetics 是一个玩家拥有的装饰物 id（按 bit 下标排序）。
func (e *Econ) Cosmetics(ctx context.Context, player uint64) ([]string, error) {
	var owned []byte
	err := e.pool.QueryRow(ctx,
		`SELECT owned FROM player_cosmetic WHERE player_id = $1`, int64(player)).Scan(&owned)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for i, id := range content.Cosmetics {
		if hasBit(owned, i) {
			out = append(out, id)
		}
	}
	return out, nil
}

func hasBit(b []byte, i int) bool {
	return i/8 < len(b) && b[i/8]&(1<<(i%8)) != 0
}

// setBit 返回置了第 i 位的**新**切片（需要时加长）。
func setBit(b []byte, i int) []byte {
	out := append([]byte(nil), b...)
	for len(out) <= i/8 {
		out = append(out, 0)
	}
	out[i/8] |= 1 << (i % 8)
	return out
}
