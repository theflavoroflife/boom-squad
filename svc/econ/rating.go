package econ

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5"
)

// 等级分（OVERVIEW §17.9 第 5 步）。在结算事务里算、在结算事务里写。
//
// 这里用浮点没问题：MMR 在确定性边界之外 —— 它是 api 用数据库状态算出来的派生量，
// battle 从不读它（§6.4：battle 只产出事实）。

// MMRStart 是新玩家的等级分。
const MMRStart = 1000

// EloK 是一局最多挪多少分。占位值。
const EloK = 32.0

// Elo 算一局之后每个席位的新分。`mmr[i]` 是席位 i 的旧分，`winner` 是赢的席位
// （-1 = 平局 / 没有赢家）。多于两人时按两两对局平均：每一对算一次期望，
// 结果除以对手数，于是四人局和两人局挪动的幅度在同一个量级。
func Elo(mmr []int, winner int) []int {
	n := len(mmr)
	out := make([]int, n)
	if n < 2 {
		copy(out, mmr)
		return out
	}
	for i := range mmr {
		var delta float64
		for j := range mmr {
			if i == j {
				continue
			}
			expect := 1 / (1 + math.Pow(10, float64(mmr[j]-mmr[i])/400))
			var score float64
			switch {
			case winner < 0:
				score = 0.5
			case winner == i:
				score = 1
			case winner == j:
				score = 0
			default:
				// 第三方赢了：i 和 j 对彼此是平局。
				score = 0.5
			}
			delta += EloK * (score - expect)
		}
		out[i] = mmr[i] + int(math.Round(delta/float64(n-1)))
	}
	return out
}

// Profile 是一个玩家的等级分和战绩。
type Profile struct {
	MMR, Games, Wins int
}

func (e *Econ) Profile(ctx context.Context, player uint64) (Profile, error) {
	p := Profile{MMR: MMRStart}
	err := e.pool.QueryRow(ctx,
		`SELECT mmr, games, wins FROM player_rating WHERE player_id = $1`, int64(player)).
		Scan(&p.MMR, &p.Games, &p.Wins)
	if err == pgx.ErrNoRows {
		return p, nil
	}
	return p, err
}

// rate 在结算事务里更新等级分、写逐局战绩。`ids[i]` 是席位 i 的玩家（0 = bot）。
//
// **只有全员是真人的局计分**：bot 填过席位的局不动 MMR —— 否则刷 bot 就能刷分。
// 战绩照样记（rated = false）。
func rate(ctx context.Context, tx pgx.Tx, battle string, ids []int64, winner int) error {
	rated := len(ids) >= 2
	for _, p := range ids {
		if p == 0 {
			rated = false
		}
	}
	before := make([]int, len(ids))
	for i, p := range ids {
		before[i] = MMRStart
		if p == 0 {
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO player_rating (player_id) VALUES ($1) ON CONFLICT (player_id) DO NOTHING`, p); err != nil {
			return err
		}
		// FOR UPDATE：两局同时结算、同一个人在两局里 —— 后一个等前一个提交，
		// 读到的是已经更新过的分，而不是两个都从同一个旧分算起。
		if err := tx.QueryRow(ctx,
			`SELECT mmr FROM player_rating WHERE player_id = $1 FOR UPDATE`, p).Scan(&before[i]); err != nil {
			return err
		}
	}
	after := before
	if rated {
		after = Elo(before, winner)
	}
	for i, p := range ids {
		if p == 0 {
			continue
		}
		won := i == winner
		win := 0
		if won {
			win = 1
		}
		if _, err := tx.Exec(ctx, `
			UPDATE player_rating SET mmr = $2, games = games + 1, wins = wins + $3, updated_at = now()
			WHERE player_id = $1`, p, after[i], win); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO player_battle_stats (battle_id, player_id, seat, won, rated, mmr_before, mmr_after)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, battle, p, i, won, rated, before[i], after[i]); err != nil {
			return err
		}
	}
	return nil
}
