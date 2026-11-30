package econ

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// 对局结算（OVERVIEW §17.9）。

// Reward 是一局给一个真人的金币：赢了多，输了 / 平局少。bot 不拿。
//
// 这两个数是占位，不是平衡性结论 —— 平衡性要 bot-match 那条线量出来。
const (
	RewardWin  int64 = 30
	RewardRest int64 = 10
)

// ErrAlreadyStarted 是同一个 battle_id 开第二次。
var ErrAlreadyStarted = errors.New("econ: battle already recorded")

// StartBattle 是 §17.9 第 2 步：开局之前插一行 'running'。`players[i]` 是席位 i
// 上的人，0 = bot。由撮合器（经 apid）调用，不是房间。
func (e *Econ) StartBattle(ctx context.Context, battleID string, players []uint64) error {
	ids := make([]int64, len(players))
	for i, p := range players {
		ids[i] = int64(p)
	}
	tag, err := e.pool.Exec(ctx,
		`INSERT INTO battle_record (battle_id, status, player_ids) VALUES ($1, 'running', $2)
		 ON CONFLICT (battle_id) DO NOTHING`, battleID, ids)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAlreadyStarted
	}
	return nil
}

// Outcome 是房间报上来的事实（§6.4：battle 只产出事实，不产出派生量）。
type Outcome struct {
	BattleID   string
	WinnerSeat int // -1 = 没有赢家
	EndTick    uint32
	FinalHash  string
}

// Settle 是 §17.9 第 5 步：唯一碰钱的结算事务。
//
// 第一句是幂等闸门 `UPDATE … WHERE status = 'running'` —— 重复投递时 0 行，
// 什么都不做（返回 settled=false, err=nil：那不是错误，是"已经结算过了"）。
// 之后发金币、写流水，全部在同一个事务里。
func (e *Econ) Settle(ctx context.Context, o Outcome) (settled bool, err error) {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var ids []int64
	err = tx.QueryRow(ctx, `
		UPDATE battle_record
		SET status = 'settled', ended_at = now(), winner_seat = $2, end_tick = $3, final_hash = $4
		WHERE battle_id = $1 AND status = 'running'
		RETURNING player_ids`, o.BattleID, o.WinnerSeat, int64(o.EndTick), o.FinalHash).Scan(&ids)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err != nil {
		// 0 行：要么已经结算过，要么根本没开过这一局。两者对调用方一样
		// （停止重试），但后者值得一行日志 —— 由调用方区分。
		var exists bool
		if qerr := e.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM battle_record WHERE battle_id = $1)`, o.BattleID).Scan(&exists); qerr == nil && !exists {
			return false, fmt.Errorf("econ: no battle %q was ever started", o.BattleID)
		}
		return false, nil
	}
	for seat, p := range ids {
		if p == 0 {
			continue // bot
		}
		r := RewardRest
		if seat == o.WinnerSeat {
			r = RewardWin
		}
		if err := ensureWallet(ctx, tx, uint64(p)); err != nil {
			return false, err
		}
		if _, err := move(ctx, tx, uint64(p), Coins, r, "battle_reward", "battle", o.BattleID); err != nil {
			return false, err
		}
	}
	// 等级分和战绩：同一个事务（§17.9 第 5 步）。
	if err := rate(ctx, tx, o.BattleID, ids, o.WinnerSeat); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
