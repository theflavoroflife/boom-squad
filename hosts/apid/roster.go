package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
)

// battleRoster 是 `GET /v1/battle/roster?battle=ID`：那一局每个席位坐的是谁、开局那刻戴着什么，一行一个席位
// `<席位> <账号> <id,id… 或 ->`（账号 0 = bot）。只有打过这一局的人能拿（带会话）—— 准入和录像接口
// 同一个规矩：库里没有这一局、或者这个人不在任何一个席位上，回同一句 404。客户端排到队之后、握手之前
// 问它，对手戴的帽子就有得画；对局号在排队那一次的回答里（`battle <id>`）。
func (s *server) battleRoster(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("battle")
	if !replayID.MatchString(id) {
		http.Error(w, "battle must be 1..64 letters, digits, _ or -", http.StatusBadRequest)
		return
	}
	players, worn, err := s.econ.BattleRoster(r.Context(), id)
	if errors.Is(err, econ.ErrNoSuchBattle) {
		http.Error(w, "no such battle", http.StatusNotFound)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if !slices.Contains(players, p) {
		http.Error(w, "no such battle", http.StatusNotFound)
		return
	}
	for seat, who := range players {
		look := "-"
		if seat < len(worn) && worn[seat] != "" {
			look = strings.ReplaceAll(worn[seat], ":", ",")
		}
		fmt.Fprintf(w, "%d %d %s\n", seat, who, look)
	}
}
