// Package econ 是 L1b 经济（OVERVIEW §20）：钱包、流水、购买事务、真钱入口、对账。
//
// **只有 PostgreSQL 实现。** 这里的正确性就是 PG 的事务语义 —— 条件 UPDATE、
// 行锁、CHECK、ON CONFLICT —— 而一个用 mutex 模拟的内存版本在并发闸上永远是绿的。
//
// 每一次余额变动都在**同一个事务里**同时写 `player_currency` 和 `wallet_ledger`
// （§20.4），没有例外。
package econ

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Currency 是一种货币。它也是 `player_currency` 的列名，所以只许是这两个值 ——
// 拼进 SQL 之前由 `col` 守着。
type Currency string

const (
	Coins Currency = "coins"
	Gems  Currency = "gems"
)

func (c Currency) col() string {
	switch c {
	case Coins, Gems:
		return string(c)
	}
	panic(fmt.Sprintf("econ: %q is not a currency", string(c)))
}

// SKU 是一件可以买的东西：花多少什么，得到多少什么。
type SKU struct {
	ID         string
	PriceIn    Currency
	Price      int64
	GrantIn    Currency
	GrantCount int64
}

// SKUs 是商城。**`gems → coins` 允许，`coins → gems` 永久禁止**（§20.1）：
// 反向可兑换会让每一个软通货产出点都变成实质上的发钞权。
// `TestNoSkuSellsGemsForCoins` 守着这一条。
var SKUs = map[string]SKU{
	"coins_100":  {ID: "coins_100", PriceIn: Gems, Price: 10, GrantIn: Coins, GrantCount: 100},
	"coins_1200": {ID: "coins_1200", PriceIn: Gems, Price: 100, GrantIn: Coins, GrantCount: 1200},
}

var (
	// ErrDuplicate 是同一个幂等键已经处理过 —— 什么都没做，余额没动。
	ErrDuplicate = errors.New("econ: already processed (same idempotency key)")
	// ErrInsufficient 是余额不够。整个事务回滚，订单也不存在。
	ErrInsufficient = errors.New("econ: insufficient balance")
	// ErrNoSuchSKU 是商城里没有这件东西。
	ErrNoSuchSKU = errors.New("econ: no such sku")
)

// Econ 是经济服务的数据层。
type Econ struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Econ { return &Econ{pool: pool} }

// Ping 问库一次（apid 的 `GET /v1/health`）：连接池拿一条连接发一条空查询，`ctx` 到点就回它的错。
func (e *Econ) Ping(ctx context.Context) error { return e.pool.Ping(ctx) }

// Wallet 是一个玩家的余额。没有钱包行的玩家是 0 / 0。
type Wallet struct{ Coins, Gems int64 }

func (e *Econ) Wallet(ctx context.Context, player uint64) (Wallet, error) {
	var w Wallet
	err := e.pool.QueryRow(ctx,
		`SELECT coins, gems FROM player_currency WHERE player_id = $1`, int64(player)).Scan(&w.Coins, &w.Gems)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wallet{}, nil
	}
	return w, err
}

// Receipt 是一次购买的结果。
type Receipt struct {
	OrderID int64
	Wallet  Wallet
}

// Purchase 买一件东西。§20.5 的形状，逐行：
//
//  1. 幂等闸门是**第一条语句**：订单 `ON CONFLICT DO NOTHING`，0 行 = 处理过了
//  2. 扣款的 `WHERE gems >= $2` 兼做余额检查 —— 先 SELECT 再判断再 UPDATE 是
//     TOCTOU（两个并发请求都读到够、都扣）；放进 WHERE 里，并发安全由行锁白送
//  3. 扣钱和发货在**一个事务**里：不存在"扣了没发"这个状态
func (e *Econ) Purchase(ctx context.Context, player uint64, skuID, idemKey string) (Receipt, error) {
	sku, ok := SKUs[skuID]
	if !ok {
		return Receipt{}, ErrNoSuchSKU
	}
	if idemKey == "" || len(idemKey) > 128 {
		return Receipt{}, errors.New("econ: an idempotency key of 1..128 characters is required")
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer tx.Rollback(ctx)

	// 1. 幂等闸门。
	var order int64
	err = tx.QueryRow(ctx, `
		INSERT INTO purchase_order (player_id, sku, price_currency, price_amount, idempotency_key, status)
		VALUES ($1, $2, $3, $4, $5, 'pending')
		ON CONFLICT (player_id, idempotency_key) DO NOTHING
		RETURNING order_id`,
		int64(player), sku.ID, string(sku.PriceIn), sku.Price, idemKey).Scan(&order)
	if errors.Is(err, pgx.ErrNoRows) {
		return Receipt{}, ErrDuplicate
	}
	if err != nil {
		return Receipt{}, err
	}
	if err := ensureWallet(ctx, tx, player); err != nil {
		return Receipt{}, err
	}

	// 2. 扣款：条件 UPDATE 兼做余额检查。
	ref := strconv.FormatInt(order, 10)
	if _, err := move(ctx, tx, player, sku.PriceIn, -sku.Price, "purchase", "order", ref); err != nil {
		return Receipt{}, err
	}
	// 3. 发货，同一个事务。
	if _, err := move(ctx, tx, player, sku.GrantIn, sku.GrantCount, "purchase", "order", ref); err != nil {
		return Receipt{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE purchase_order SET status = 'done' WHERE order_id = $1`, order); err != nil {
		return Receipt{}, err
	}
	w, err := walletIn(ctx, tx, player)
	if err != nil {
		return Receipt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Receipt{}, err
	}
	return Receipt{OrderID: order, Wallet: w}, nil
}

// GrantIAP 是真钱入口：一张**已经校验过**的平台收据，加 gems。
//
// 收据校验是一次外部 HTTP 调用，在事务之外、之前（§20.5 末段）—— 这一刀没有
// 平台，所以 apid 的 `-allow-dev-iap` 直接信任调用方，那是替身。平台订单号就是
// 幂等键：同一张收据来两次，第二次什么都不做。
func (e *Econ) GrantIAP(ctx context.Context, player uint64, gems int64, platformOrderID string) (Wallet, error) {
	if gems <= 0 || platformOrderID == "" {
		return Wallet{}, errors.New("econ: a receipt needs gems > 0 and a platform order id")
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return Wallet{}, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`INSERT INTO iap_receipt (platform_order_id, player_id, gems) VALUES ($1, $2, $3)
		 ON CONFLICT (platform_order_id) DO NOTHING`, platformOrderID, int64(player), gems)
	if err != nil {
		return Wallet{}, err
	}
	if tag.RowsAffected() == 0 {
		return Wallet{}, ErrDuplicate
	}
	if err := ensureWallet(ctx, tx, player); err != nil {
		return Wallet{}, err
	}
	if _, err := move(ctx, tx, player, Gems, gems, "iap", "receipt", platformOrderID); err != nil {
		return Wallet{}, err
	}
	w, err := walletIn(ctx, tx, player)
	if err != nil {
		return Wallet{}, err
	}
	return w, tx.Commit(ctx)
}

// Mismatch 是对账发现的一处不符：流水的和不等于钱包里那一列。
type Mismatch struct {
	Player    uint64
	Currency  Currency
	Balance   int64
	LedgerSum int64
}

// Reconcile 是 §20.4 那条不变式的检查：`SUM(ledger.delta) == balance`。
// 返回每一处不符；空 = 经济没有出 bug（就这两张表能说的范围而言）。
func (e *Econ) Reconcile(ctx context.Context) ([]Mismatch, error) {
	var out []Mismatch
	for _, c := range []Currency{Coins, Gems} {
		rows, err := e.pool.Query(ctx, fmt.Sprintf(`
			SELECT pc.player_id, pc.%[1]s, COALESCE(SUM(l.delta), 0)
			FROM player_currency pc
			LEFT JOIN wallet_ledger l ON l.player_id = pc.player_id AND l.currency = '%[1]s'
			GROUP BY pc.player_id, pc.%[1]s
			HAVING pc.%[1]s <> COALESCE(SUM(l.delta), 0)`, c.col()))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var m Mismatch
			var p int64
			if err := rows.Scan(&p, &m.Balance, &m.LedgerSum); err != nil {
				rows.Close()
				return nil, err
			}
			m.Player, m.Currency = uint64(p), c
			out = append(out, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ensureWallet 让这个玩家有一行钱包（首次使用时建）。
func ensureWallet(ctx context.Context, tx pgx.Tx, player uint64) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO player_currency (player_id) VALUES ($1) ON CONFLICT (player_id) DO NOTHING`, int64(player))
	return err
}

// move 是唯一一处改余额的代码：一次条件 UPDATE + 一条流水，同一个事务。
// 扣款（delta < 0）时 `WHERE col >= -delta` 兼做余额检查；0 行 = ErrInsufficient。
func move(ctx context.Context, tx pgx.Tx, player uint64, c Currency, delta int64,
	reason, refKind, refID string) (int64, error) {
	col := c.col()
	var after int64
	err := tx.QueryRow(ctx, fmt.Sprintf(`
		UPDATE player_currency SET %[1]s = %[1]s + $2, updated_at = now()
		WHERE player_id = $1 AND %[1]s + $2 >= 0
		RETURNING %[1]s`, col), int64(player), delta).Scan(&after)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrInsufficient
	}
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO wallet_ledger (player_id, currency, delta, balance_after, reason, ref_kind, ref_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		int64(player), string(c), delta, after, reason, refKind, refID)
	return after, err
}

func walletIn(ctx context.Context, tx pgx.Tx, player uint64) (Wallet, error) {
	var w Wallet
	err := tx.QueryRow(ctx,
		`SELECT coins, gems FROM player_currency WHERE player_id = $1`, int64(player)).Scan(&w.Coins, &w.Gems)
	return w, err
}
