package econ

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// ErrWornPerSeat 是 `StartBattle` 收到的 `worn` 和 `players` 对不上（一个席位一条才存得下标 = 席位）。
var ErrWornPerSeat = errors.New("econ: worn needs one entry per seat")

// ErrNoSuchBattle 是库里从来没有开过的 battle_id（录像接口靠它把"没有这一局"和"库连不上"分开）。
var ErrNoSuchBattle = errors.New("econ: no such battle")

// BattlePlayers 是一局里每个席位上坐的人（席位 i 在 `[i]`，0 = bot），和 `StartBattle` 收的一样。
// 没开过的局回 ErrNoSuchBattle；别的错（库连不上、ctx 到点）原样回。
func (e *Econ) BattlePlayers(ctx context.Context, battleID string) ([]uint64, error) {
	var ids []int64
	err := e.pool.QueryRow(ctx, `SELECT player_ids FROM battle_record WHERE battle_id = $1`, battleID).Scan(&ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoSuchBattle
	}
	if err != nil {
		return nil, err
	}
	players := make([]uint64, len(ids))
	for i, id := range ids {
		players[i] = uint64(id)
	}
	return players, nil
}

// BattleRoster 是一局的席位表：每个席位坐的是谁（同 `BattlePlayers`）和开局那刻戴着什么
// （`worn[i]`，id 用 `:` 连起来；"" = 没戴 / bot）。老的行（加这一列之前开的局）存的是空的，
// 读出来按每个席位补齐。没开过的局回 ErrNoSuchBattle。
func (e *Econ) BattleRoster(ctx context.Context, battleID string) (players []uint64, worn []string, err error) {
	var ids []int64
	err = e.pool.QueryRow(ctx, `SELECT player_ids, worn FROM battle_record WHERE battle_id = $1`, battleID).
		Scan(&ids, &worn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNoSuchBattle
	}
	if err != nil {
		return nil, nil, err
	}
	players = make([]uint64, len(ids))
	for i, id := range ids {
		players[i] = uint64(id)
	}
	for len(worn) < len(players) {
		worn = append(worn, "")
	}
	return players, worn, nil
}

// StartBattle 是 §17.9 第 2 步：开局之前插一行 'running'。`players[i]` 是席位 i
// 上的人，0 = bot。`worn[i]` 是席位 i 那一刻戴着的装饰物（id 用 `:` 连起来；"" = 没戴 / bot），
// 由撮合器开局前带着每个人的会话问来的（`GET /v1/cosmetic/worn`）—— 房间里和对手眼里
// 显示的就是这一份，之后换了的算下一局。不给 `worn`（老的撮合器）每个席位都是空的；给了就要
// 一个席位一条（`ErrWornPerSeat`）。由撮合器（经 apid）调用，不是房间。
func (e *Econ) StartBattle(ctx context.Context, battleID string, players []uint64, worn []string) error {
	if len(worn) > 0 && len(worn) != len(players) {
		return ErrWornPerSeat
	}
	if worn == nil {
		worn = make([]string, len(players))
	}
	ids := make([]int64, len(players))
	for i, p := range players {
		ids[i] = int64(p)
	}
	tag, err := e.pool.Exec(ctx,
		`INSERT INTO battle_record (battle_id, status, player_ids, worn) VALUES ($1, 'running', $2, $3)
		 ON CONFLICT (battle_id) DO NOTHING`, battleID, ids, worn)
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

// AbortBattle 是 §17.9 第 6 步的后一种：一局开着很久还停在 'running'、又没有录像，没有结果
// 可算 —— 标成 'aborted'，不发金币、不动等级分、不记战绩。和 `Settle` 同一个闸门
// （`WHERE status = 'running'`）：结算过的不能再标 aborted，标过的也不能再结算（房间晚到
// 的那一次上报会得到 settled=false，和"已经结算过了"同一个回答）。
func (e *Econ) AbortBattle(ctx context.Context, battleID string) (aborted bool, err error) {
	tag, err := e.pool.Exec(ctx,
		`UPDATE battle_record SET status = 'aborted', ended_at = now()
		WHERE battle_id = $1 AND status = 'running'`, battleID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RunningBattle 是一局开了、到现在还没结算的对局（§17.9 第 6 步要找的那种行）。
type RunningBattle struct {
	BattleID  string
	Players   []uint64 // 席位 i 上的人，0 = bot（和 StartBattle 收的一样）
	StartedAt time.Time
}

// RunningBattles 列出还停在 running、而且开局长于 `olderThan` 的对局，按开局时间从早到晚。
//
// §17.9 第 6 步：一局最长不会超过一小时，所以对账时这里出现的每一行都是漏网的 —— 结果
// 没报上来（roomd 六次都被拒或者它自己没了），或者房间连同它所在的机器一起没了。刚开的
// 还在打，不算。
func (e *Econ) RunningBattles(ctx context.Context, olderThan time.Duration) ([]RunningBattle, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT battle_id, player_ids, started_at FROM battle_record
		WHERE status = 'running' AND started_at < $1
		ORDER BY started_at, battle_id`, time.Now().Add(-olderThan))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunningBattle
	for rows.Next() {
		var b RunningBattle
		var ids []int64
		if err := rows.Scan(&b.BattleID, &ids, &b.StartedAt); err != nil {
			return nil, err
		}
		b.Players = make([]uint64, len(ids))
		for i, id := range ids {
			b.Players[i] = uint64(id)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// MatchRecord 是 `battle_record` 的一行，按某个玩家看（战绩接口）。
type MatchRecord struct {
	BattleID   string
	Status     string   // running / settled / aborted
	Players    []uint64 // 席位 i 上的人，0 = bot
	Seat       int      // 这个玩家坐在几号席位
	StartedAt  time.Time
	EndedAt    time.Time // 零 = 还没结束
	WinnerSeat int       // -1 = 没有赢家（还在打 / 平局 / 中止）
	EndTick    uint32
}

// Matches 列出 `player` 最近打过的局（他在任何一个席位上），新到旧，最多 `limit` 条。
// 中止的和还在打的也在里面：玩家要能知道"那一局没算"，不用等通知系统。
func (e *Econ) Matches(ctx context.Context, player uint64, limit int) ([]MatchRecord, error) {
	if limit < 1 {
		limit = 1
	}
	rows, err := e.pool.Query(ctx, `
		SELECT battle_id, status, player_ids, started_at, ended_at, winner_seat, end_tick
		FROM battle_record WHERE player_ids @> ARRAY[$1]::bigint[]
		ORDER BY started_at DESC, battle_id DESC LIMIT $2`, int64(player), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MatchRecord
	for rows.Next() {
		var m MatchRecord
		var ids []int64
		var ended *time.Time // 三个可以为 NULL 的列：NULL = 还没结束 / 没有赢家 / 没 tick
		var winner *int
		var tick *int64
		if err := rows.Scan(&m.BattleID, &m.Status, &ids, &m.StartedAt, &ended, &winner, &tick); err != nil {
			return nil, err
		}
		m.Players = make([]uint64, len(ids))
		m.Seat = -1
		for i, id := range ids {
			m.Players[i] = uint64(id)
			if uint64(id) == player {
				m.Seat = i
			}
		}
		if ended != nil {
			m.EndedAt = *ended
		}
		if winner != nil {
			m.WinnerSeat = *winner
		} else {
			m.WinnerSeat = -1
		}
		if tick != nil {
			m.EndTick = uint32(*tick)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
