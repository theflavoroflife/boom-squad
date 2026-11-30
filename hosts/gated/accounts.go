package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core/wire"
)

// 账号模式（M5 第三刀）：`gated -db memory|postgres://…`。
//
// ## 三种签票权，各自只能替一种人说话
//
//	POST /v1/signin?platform=dev&id=NAME   无凭据（-allow-dev-signin 才开）→ 一个会话
//	GET  /v1/whoami                        Authorization: Session <hex> → player id
//	POST /v1/ticket?room&seat              Authorization: Session <hex> → **会话那个人**的票
//	POST /v1/ticket?account&room&seat&…    Authorization: Service <hex> → **只有 bot** 的票
//
// 会话签票**不收** `account` 参数（收到就 400）：账号只能来自会话。服务凭据
// （matchd 持有）**只能**签 bot 区间（≥ 1<<62）的账号：matchd 被打穿，能拿到的
// 只有"签 bot 票"，而那本来就是它的合法权力。
//
// 于是"你是谁"沿着 客户端 → matchd → gated → 票 → 房间 走下去，链上没有
// 任何一环能替别人说话。今天仍然是 dev 的只剩 `dev` 平台"信任名字"这一样
// —— 它被 `steam` 平台替换时，这个文件里别的东西不用改。

// SessionTTL 是一个会话的有效期。
const SessionTTL = 24 * time.Hour

// MaxTicketTTL 是账号模式下一张票最长能活多久：一局的绝对上限
// （`core.MatchHardLimit`）。bot 的接手票要盖住一整局。
const MaxTicketTTL = 60 * time.Minute

type accounts struct {
	store        Store
	priv         ed25519.PrivateKey
	service      []byte // nil = 没有服务凭据：bot 票一张都签不出
	allowDevSign bool
	steam        steamConfig // 零值 = steam 平台没开
}

// GenerateServiceToken 写一个新的服务凭据（32 字节，十六进制，0600）。
func GenerateServiceToken(path string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(hex.EncodeToString(b) + "\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// LoadServiceToken 读服务凭据。gated 和 matchd 读的是同一个文件。
func LoadServiceToken(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("%s: not a 32-byte hex service token", path)
	}
	return b, nil
}

// credential 解 `Authorization: <kind> <hex>`。
func credential(r *http.Request) (kind string, secret []byte, ok bool) {
	k, v, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found {
		return "", nil, false
	}
	b, err := hex.DecodeString(strings.TrimSpace(v))
	if err != nil {
		return "", nil, false
	}
	return k, b, true
}

func (a *accounts) routes() {
	http.HandleFunc("/v1/signin", a.signin)
	http.HandleFunc("/v1/whoami", a.whoami)
	http.HandleFunc("/v1/ticket", a.ticket)
}

func (a *accounts) signin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	platform := q.Get("platform")
	ctx := r.Context()
	// 每个平台只回答一件事：它担保的外部 ID 是什么。之后全部一样（`Store.SignIn`）。
	var id string
	switch platform {
	case "dev":
		if !a.allowDevSign {
			http.Error(w, "the dev platform is off (gated -allow-dev-signin)", http.StatusForbidden)
			return
		}
		id = q.Get("id")
		if id == "" || len(id) > 64 {
			http.Error(w, "id must be 1..64 characters", http.StatusBadRequest)
			return
		}
	case "steam":
		if !a.steam.enabled() {
			http.Error(w, "the steam platform is off (gated -steam-key / -steam-appid)", http.StatusForbidden)
			return
		}
		sid, err := a.steam.authenticate(ctx, q.Get("ticket"))
		switch {
		case errors.Is(err, errSteamBanned):
			logf("signin   steam refused: %v", err)
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		case errors.Is(err, errSteamRefused):
			logf("signin   steam refused: %v", err)
			http.Error(w, "steam did not accept the ticket — get a new one", http.StatusUnauthorized)
			return
		case err != nil:
			logf("signin   steam: %v", err)
			http.Error(w, "cannot reach steam right now", http.StatusBadGateway)
			return
		}
		id = sid
	default:
		http.Error(w, fmt.Sprintf("platform %q is not supported", platform), http.StatusBadRequest)
		return
	}
	player, created, err := a.store.SignIn(ctx, platform, id)
	if err != nil {
		a.fail(w, "signin", err)
		return
	}
	tok, err := a.store.NewSession(ctx, player, SessionTTL, time.Now())
	if err != nil {
		a.fail(w, "signin", err)
		return
	}
	logf("signin   %s:%s → player %d (new=%v)", platform, id, player, created)
	fmt.Fprintf(w, "player %d\nsession %s\n", player, hex.EncodeToString(tok))
}

// who 是这个请求的会话属于谁。失败时已经写好了回答。
func (a *accounts) who(w http.ResponseWriter, r *http.Request, secret []byte) (uint64, bool) {
	player, err := a.store.Session(r.Context(), secret, time.Now())
	if errors.Is(err, ErrNoSession) {
		http.Error(w, "no such session — sign in again", http.StatusUnauthorized)
		return 0, false
	}
	if err != nil {
		a.fail(w, "session", err)
		return 0, false
	}
	return player, true
}

func (a *accounts) whoami(w http.ResponseWriter, r *http.Request) {
	kind, secret, ok := credential(r)
	if !ok || kind != "Session" {
		http.Error(w, "Authorization: Session <hex> is required", http.StatusUnauthorized)
		return
	}
	if player, ok := a.who(w, r, secret); ok {
		fmt.Fprintf(w, "player %d\n", player)
	}
}

func (a *accounts) ticket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	room, err1 := strconv.ParseUint(q.Get("room"), 10, 64)
	seat, err2 := strconv.ParseUint(q.Get("seat"), 10, 8)
	if err := firstErr(err1, err2); err != nil {
		http.Error(w, "room and seat are required integers", http.StatusBadRequest)
		return
	}
	ttl := DefaultTTL
	if s := q.Get("ttl"); s != "" {
		secs, err := strconv.ParseInt(s, 10, 64)
		ttl = time.Duration(secs) * time.Second
		// 账号模式下不签已经过期的票（`-dev` 签，那是 `expired` 那道闸要的）。
		if err != nil || ttl <= 0 || ttl > MaxTicketTTL {
			http.Error(w, fmt.Sprintf("ttl must be 1..%d seconds", int64(MaxTicketTTL/time.Second)),
				http.StatusBadRequest)
			return
		}
	}

	kind, secret, ok := credential(r)
	if !ok {
		http.Error(w, "Authorization: Session <hex> or Service <hex> is required", http.StatusUnauthorized)
		return
	}
	var account uint64
	var caps uint8
	switch kind {
	case "Session":
		// 账号只能来自会话。收到 account 参数不是忽略它 —— 安静忽略的话，
		// 一个以为自己在指定账号的调用方会拿到一张别人的票而不自知。
		if q.Has("account") || q.Has("takeover") {
			http.Error(w, "a session ticket is for the session's own player: "+
				"account and takeover are not accepted", http.StatusBadRequest)
			return
		}
		p, ok := a.who(w, r, secret)
		if !ok {
			return
		}
		account = p
	case "Service":
		if a.service == nil || subtle.ConstantTimeCompare(secret, a.service) != 1 {
			http.Error(w, "bad service credential", http.StatusUnauthorized)
			return
		}
		acc, err := strconv.ParseUint(q.Get("account"), 10, 64)
		if err != nil {
			http.Error(w, "account is required with a service credential", http.StatusBadRequest)
			return
		}
		// 服务凭据只能替 bot 说话。matchd 要一张真人的票，必须拿着那个人的会话来。
		if acc < BotAccountBase {
			http.Error(w, fmt.Sprintf("a service credential signs bot accounts only (>= %d)", BotAccountBase),
				http.StatusForbidden)
			return
		}
		account = acc
		if q.Get("takeover") == "1" {
			caps |= wire.CapTakeover
		}
	default:
		http.Error(w, "Authorization must be Session or Service", http.StatusUnauthorized)
		return
	}

	now := time.Now()
	raw := wire.SignTicket(a.priv, wire.Ticket{Caps: caps, Seat: uint8(seat), Account: account,
		Room: room, IssuedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix()})
	logf("ticket   %s account=%d room=%d seat=%d takeover=%v ttl=%v",
		strings.ToLower(kind), account, room, seat, caps&wire.CapTakeover != 0, ttl)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(raw)
}

// fail 是存储层出错：500，并且把原因打进日志而不是回给调用方。
func (a *accounts) fail(w http.ResponseWriter, what string, err error) {
	logf("error    %s: %v", what, err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func openStore(ctx context.Context, db string) (Store, error) {
	if db == "memory" {
		return newMemStore(), nil
	}
	if !strings.HasPrefix(db, "postgres://") && !strings.HasPrefix(db, "postgresql://") {
		return nil, fmt.Errorf("-db wants memory or a postgres:// URL, got %q", db)
	}
	return openPG(ctx, db)
}
