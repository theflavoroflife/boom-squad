package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
)

// settle 把这一局的事实报给 apid（OVERVIEW §17.9 第 4 步的替身）。
//
// §17.9 里这是一次 `XADD stream:battle_outcome`，由结算消费者至少一次地读。
// 这里是一次 HTTP POST，失败了退避重试 —— 至少一次的语义靠重试拿到，"只结算
// 一次"靠 apid 那边 `UPDATE … WHERE status = 'running'` 的幂等闸门拿到，所以
// 重试是安全的。
//
// 它在 `host.Run` 返回**之后**跑：房间 goroutine 绝不做 I/O（§17.9 第 1 步）。
// 全部重试都失败的话这一局没有结算 —— battle_record 停在 'running'，那正是
// 对账锚点要找出来的那种行。
func settle(api, battle, serviceFile string, out core.BattleOutcome) {
	raw, err := os.ReadFile(serviceFile)
	if err != nil {
		logf("settle   %s: cannot read the service credential: %v", battle, err)
		return
	}
	cred, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		logf("settle   %s: the service credential is not hex", battle)
		return
	}
	url := fmt.Sprintf("%s/v1/battle/settle?battle=%s&winner=%d&tick=%d&hash=%#016x",
		api, battle, out.Winner, out.Tick, out.Hash)
	postOutcome(battle, url, cred, out, time.Sleep)
}

// postOutcome 是那最多 6 次尝试：间隔 1、2、4、8、16 秒，apid 回了 200 或 4xx 就停，
// 最后一次失败之后不再等。`pause` 是等待（测试换成一个只记时间的）。回试了几次。
func postOutcome(battle, url string, cred []byte, out core.BattleOutcome, pause func(time.Duration)) (attempts int) {
	delay := time.Second
	for attempt := 1; attempt <= 6; attempt++ {
		attempts = attempt
		req, err := http.NewRequest(http.MethodPost, url, nil)
		if err != nil {
			logf("settle   %s: %v", battle, err)
			return
		}
		req.Header.Set("Authorization", "Service "+hex.EncodeToString(cred))
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			msg := strings.TrimSpace(string(body))
			switch {
			case resp.StatusCode == http.StatusOK:
				logf("settle   %s: %s (winner seat %d)", battle, msg, out.Winner)
				return
			case resp.StatusCode >= 400 && resp.StatusCode < 500:
				// 4xx 不是暂时的：凭据错了、这一局没开过。重试只会重复同一个错。
				logf("settle   %s: refused: %s %s", battle, resp.Status, msg)
				return
			}
			err = fmt.Errorf("%s %s", resp.Status, msg)
		}
		if attempt == 6 {
			// 最后一次：等了也没有下一次了，直接交给对账。
			logf("settle   %s: attempt %d failed: %v (no attempts left)", battle, attempt, err)
			break
		}
		logf("settle   %s: attempt %d failed: %v (retrying in %v)", battle, attempt, err, delay)
		pause(delay)
		delay *= 2
	}
	logf("settle   %s: GAVE UP — battle_record stays 'running' for reconciliation", battle)
	return attempts
}
