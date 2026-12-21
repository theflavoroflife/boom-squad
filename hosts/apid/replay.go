package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
)

// replayID 是 `GET /v1/replay` 认的 battle id：它直接拼成文件名（`<battle>.wrpl`），所以只许字母、数字、
// 下划线、横线，最多 64 个 —— matchd 起的名字（`b<unix>-<room>-<nonce>`）都在这里面，路径分隔符和点
// 都进不来。
var replayID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// replay 是 `GET /v1/replay?battle=ID`：这一局收场时录下的 `.wrpl`（`sim-dev --replay` 放得出来），只有
// 打过这一局的人能拿（带会话）。库里没有这一局、或者这个人不在任何一个席位上，回同一句 404 ——
// 不给探测的人区分"没有这一局"和"不是你的局"的信号。这台机器没配 `-record-dir` 的回 404 说清楚
// "这里不留录像"；配了但文件不在（roomd 还没收场、或者收场时没录上）也是 404，话不一样。
//
// 录像目录是 matchd / battled 写的（和对账用的同一个），apid 只读。
func (s *server) replay(w http.ResponseWriter, r *http.Request) {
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
	players, err := s.econ.BattlePlayers(r.Context(), id)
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
	if s.records == "" {
		http.Error(w, "replays are not kept on this host", http.StatusNotFound)
		return
	}
	file, err := os.ReadFile(filepath.Join(s.records, id+".wrpl"))
	if errors.Is(err, os.ErrNotExist) {
		http.Error(w, "no replay for this battle", http.StatusNotFound)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.wrpl"`)
	_, _ = w.Write(file)
}
