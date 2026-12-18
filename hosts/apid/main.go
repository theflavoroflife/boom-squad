// `apid` 是 api 服务的第一块：L1b 经济（M5 第四刀，OVERVIEW §20）。
//
// §17.1：数据库只有 api 服务碰（battle 不碰，matchd 不碰）。身份不在这里 ——
// apid 问 gated `whoami`，和 matchd 一样，不碰 L1a 的表。
//
//	GET  /v1/wallet                    Authorization: Session <hex>
//	POST /v1/purchase?sku=coins_100    Authorization: Session <hex>，Idempotency-Key: <任意>
//	POST /v1/dev/iap?gems=N&order=ID   （-allow-dev-iap 才开）"一张已经校验过的收据"
//	POST /v1/battle/start?battle=ID&players=1,2,0          Authorization: Service（matchd）
//	POST /v1/battle/settle?battle=ID&winner=S&tick=T&hash=H Authorization: Service（roomd）
//	apid -reconcile                    对账一次：有不符就打印、退 1
//
// battle 那两条是 OVERVIEW §17.9：开局时撮合器插一行 'running'（第 2 步），收场时
// 房间报事实、这里结算（第 5 步）。§17.9 的房间 → 结算是一条 Redis Stream；这里是
// roomd 直接 POST 并重试，结算的幂等闸门让重试安全 —— 那是替身。
//
// **只连 PostgreSQL**（没有内存实现，见 `svc/econ`）。开发机不装 PG，所以这个服务和真的
// 经济库接在一起只在 CI 里跑过（`hosts/matchd/settle_test.go`）；HTTP 这一层（参数怎么解析、
// 每种结果回什么码）用假的经济库在本机也跑（`main_test.go`）。
package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
)

// whoFunc 是"这个会话是谁"。真实现问 gated；测试换成一个假的。
type whoFunc func(ctx context.Context, session []byte) (uint64, int, error)

// economy 是这个服务要经济库做的全部事情。真的实现只有 `*econ.Econ`（只有 PostgreSQL）；
// 测试换成一个假的 —— HTTP 这一层（参数怎么解析、每种结果回什么码）要能在没有 PG 的
// 开发机上跑。
type economy interface {
	Wallet(ctx context.Context, player uint64) (econ.Wallet, error)
	Purchase(ctx context.Context, player uint64, skuID, idemKey string) (econ.Receipt, error)
	GrantIAP(ctx context.Context, player uint64, gems int64, platformOrderID string) (econ.Wallet, error)
	Cosmetics(ctx context.Context, player uint64) ([]string, error)
	BuyCosmetic(ctx context.Context, player uint64, id, idemKey string) (econ.Wallet, error)
	Profile(ctx context.Context, player uint64) (econ.Profile, error)
	StartBattle(ctx context.Context, battleID string, players []uint64) error
	Settle(ctx context.Context, o econ.Outcome) (settled bool, err error)
}

type server struct {
	econ        economy
	who         whoFunc
	allowDevIAP bool
	service     []byte // 服务凭据（和 gated / matchd 同一个文件）；nil = battle 接口关着
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7960", "address to listen on")
	db := flag.String("db", "", "postgres:// URL (required)")
	gate := flag.String("gate", "http://127.0.0.1:7900", "where gated answers whoami")
	allowDevIAP := flag.Bool("allow-dev-iap", false,
		"accept /v1/dev/iap: credit gems for any platform order id, no receipt check")
	reconcile := flag.Bool("reconcile", false, "reconcile every wallet against its ledger once, then exit")
	serviceTok := flag.String("service-token", "",
		"the service credential (gated -gen-service-token) matchd and roomd use for /v1/battle/*")
	flag.Parse()

	if *db == "" {
		die("-db postgres://… is required (the economy has no in-memory store)")
	}
	ctx := context.Background()
	pool, err := pgschema.Open(ctx, *db)
	if err != nil {
		die("%v", err)
	}
	defer pool.Close()
	e := econ.New(pool)

	if *reconcile {
		bad, err := e.Reconcile(ctx)
		if err != nil {
			die("%v", err)
		}
		for _, m := range bad {
			fmt.Printf("reconcile MISMATCH player=%d %s balance=%d ledger=%d\n",
				m.Player, m.Currency, m.Balance, m.LedgerSum)
		}
		if len(bad) > 0 {
			os.Exit(1)
		}
		fmt.Println("reconcile 0 mismatches  OK")
		return
	}

	if *allowDevIAP {
		logf("WARNING  -allow-dev-iap: /v1/dev/iap credits gems with no receipt check")
	}
	s := &server{econ: e, who: gatedWho(*gate), allowDevIAP: *allowDevIAP}
	if *serviceTok != "" {
		raw, err := os.ReadFile(*serviceTok)
		if err != nil {
			die("-service-token: %v", err)
		}
		if s.service, err = hex.DecodeString(strings.TrimSpace(string(raw))); err != nil {
			die("-service-token: not hex")
		}
	}
	s.routes(http.DefaultServeMux)
	logf("listen   %s", *listen)
	if err := http.ListenAndServe(*listen, nil); err != nil {
		die("%v", err)
	}
}

func (s *server) routes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/wallet", s.wallet)
	mux.HandleFunc("/v1/purchase", s.purchase)
	mux.HandleFunc("/v1/dev/iap", s.devIAP)
	mux.HandleFunc("/v1/cosmetics", s.cosmetics)
	mux.HandleFunc("/v1/profile", s.profile)
	mux.HandleFunc("/v1/cosmetic/buy", s.buyCosmetic)
	mux.HandleFunc("/v1/battle/start", s.battleStart)
	mux.HandleFunc("/v1/battle/settle", s.battleSettle)
}

// profile 是 `GET /v1/profile`：等级分和战绩。
func (s *server) profile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	pr, err := s.econ.Profile(r.Context(), p)
	if err != nil {
		fail(w, err)
		return
	}
	fmt.Fprintf(w, "mmr %d\ngames %d\nwins %d\n", pr.MMR, pr.Games, pr.Wins)
}

// cosmetics 是 `GET /v1/cosmetics`：拥有的装饰物 id，一行一个。
func (s *server) cosmetics(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	ids, err := s.econ.Cosmetics(r.Context(), p)
	if err != nil {
		fail(w, err)
		return
	}
	for _, id := range ids {
		fmt.Fprintln(w, id)
	}
}

// buyCosmetic 是 `POST /v1/cosmetic/buy?id=hat_party`（`Idempotency-Key` 必填），金币付。
func (s *server) buyCosmetic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	id, key := r.URL.Query().Get("id"), r.Header.Get("Idempotency-Key")
	wal, err := s.econ.BuyCosmetic(r.Context(), p, id, key)
	switch {
	case errors.Is(err, econ.ErrDuplicate):
		fmt.Fprintln(w, "duplicate")
	case errors.Is(err, econ.ErrAlreadyOwned):
		http.Error(w, "already owned", http.StatusConflict)
	case errors.Is(err, econ.ErrNotForSale):
		http.Error(w, "not for sale", http.StatusNotFound)
	case errors.Is(err, econ.ErrInsufficient):
		http.Error(w, "insufficient balance", http.StatusPaymentRequired)
	case err != nil && key == "":
		http.Error(w, "Idempotency-Key header is required", http.StatusBadRequest)
	case err != nil:
		fail(w, err)
	default:
		logf("cosmetic player=%d id=%s", p, id)
		fmt.Fprintf(w, "coins %d\ngems %d\n", wal.Coins, wal.Gems)
	}
}

// isService 是"这个请求带着服务凭据"。失败时已经写好了回答。
func (s *server) isService(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return false
	}
	kind, v, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	b, err := hex.DecodeString(strings.TrimSpace(v))
	if s.service == nil || !ok || kind != "Service" || err != nil ||
		subtle.ConstantTimeCompare(b, s.service) != 1 {
		http.Error(w, "a service credential is required", http.StatusUnauthorized)
		return false
	}
	return true
}

func (s *server) battleStart(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	q := r.URL.Query()
	id := q.Get("battle")
	var players []uint64
	for part := range strings.SplitSeq(q.Get("players"), ",") {
		p, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			http.Error(w, "players is a comma-separated list of player ids (0 = bot)", http.StatusBadRequest)
			return
		}
		players = append(players, p)
	}
	if id == "" || len(players) == 0 {
		http.Error(w, "battle and players are required", http.StatusBadRequest)
		return
	}
	switch err := s.econ.StartBattle(r.Context(), id, players); {
	case errors.Is(err, econ.ErrAlreadyStarted):
		http.Error(w, "battle already started", http.StatusConflict)
	case err != nil:
		fail(w, err)
	default:
		logf("battle   %s started, players %v", id, players)
		fmt.Fprintln(w, "started")
	}
}

func (s *server) battleSettle(w http.ResponseWriter, r *http.Request) {
	if !s.isService(w, r) {
		return
	}
	q := r.URL.Query()
	winner, err1 := strconv.Atoi(q.Get("winner"))
	tick, err2 := strconv.ParseUint(q.Get("tick"), 10, 32)
	o := econ.Outcome{BattleID: q.Get("battle"), WinnerSeat: winner, EndTick: uint32(tick), FinalHash: q.Get("hash")}
	if err1 != nil || err2 != nil || o.BattleID == "" {
		http.Error(w, "battle, winner and tick are required", http.StatusBadRequest)
		return
	}
	settled, err := s.econ.Settle(r.Context(), o)
	switch {
	case err != nil:
		logf("battle   %s settle failed: %v", o.BattleID, err)
		http.Error(w, err.Error(), http.StatusBadRequest)
	case !settled:
		// 已经结算过：这正是重试要的回答 —— 200，停止重试。
		fmt.Fprintln(w, "already settled")
	default:
		logf("battle   %s settled, winner seat %d at tick %d", o.BattleID, winner, tick)
		fmt.Fprintln(w, "settled")
	}
}

// player 是这个请求的会话属于谁。失败时已经写好了回答。
func (s *server) player(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	kind, v, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	sess, err := hex.DecodeString(strings.TrimSpace(v))
	if !ok || kind != "Session" || err != nil {
		http.Error(w, "Authorization: Session <hex> is required", http.StatusUnauthorized)
		return 0, false
	}
	p, code, err := s.who(r.Context(), sess)
	if err != nil {
		http.Error(w, err.Error(), code)
		return 0, false
	}
	return p, true
}

func (s *server) wallet(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	wal, err := s.econ.Wallet(r.Context(), p)
	if err != nil {
		fail(w, err)
		return
	}
	fmt.Fprintf(w, "coins %d\ngems %d\n", wal.Coins, wal.Gems)
}

func (s *server) purchase(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	sku, key := r.URL.Query().Get("sku"), r.Header.Get("Idempotency-Key")
	rc, err := s.econ.Purchase(r.Context(), p, sku, key)
	switch {
	case errors.Is(err, econ.ErrDuplicate):
		// 处理过了：不是错误，是"你上次那次成功了"。回 200，客户端可以安心重试。
		fmt.Fprintf(w, "duplicate\n")
	case errors.Is(err, econ.ErrInsufficient):
		http.Error(w, "insufficient balance", http.StatusPaymentRequired)
	case errors.Is(err, econ.ErrNoSuchSKU):
		http.Error(w, "no such sku", http.StatusNotFound)
	case err != nil && key == "":
		http.Error(w, "Idempotency-Key header is required", http.StatusBadRequest)
	case err != nil:
		fail(w, err)
	default:
		logf("purchase player=%d sku=%s order=%d", p, sku, rc.OrderID)
		fmt.Fprintf(w, "order %d\ncoins %d\ngems %d\n", rc.OrderID, rc.Wallet.Coins, rc.Wallet.Gems)
	}
}

func (s *server) devIAP(w http.ResponseWriter, r *http.Request) {
	if !s.allowDevIAP {
		http.Error(w, "dev IAP is off (apid -allow-dev-iap)", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	gems, err := strconv.ParseInt(r.URL.Query().Get("gems"), 10, 64)
	order := r.URL.Query().Get("order")
	if err != nil || gems <= 0 || order == "" {
		http.Error(w, "gems > 0 and order are required", http.StatusBadRequest)
		return
	}
	wal, err := s.econ.GrantIAP(r.Context(), p, gems, order)
	switch {
	case errors.Is(err, econ.ErrDuplicate):
		fmt.Fprintf(w, "duplicate\n")
	case err != nil:
		fail(w, err)
	default:
		logf("iap      player=%d gems=%d order=%s", p, gems, order)
		fmt.Fprintf(w, "coins %d\ngems %d\n", wal.Coins, wal.Gems)
	}
}

// gatedWho 问 gated 这个会话是谁（和 matchd 的 `whoami` 同一个调用）。
func gatedWho(gate string) whoFunc {
	return func(ctx context.Context, session []byte) (uint64, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, gate+"/v1/whoami", nil)
		if err != nil {
			return 0, http.StatusInternalServerError, err
		}
		req.Header.Set("Authorization", "Session "+hex.EncodeToString(session))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, http.StatusBadGateway, fmt.Errorf("gate: %w", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return 0, resp.StatusCode, fmt.Errorf("gate: %s", strings.TrimSpace(string(body)))
		}
		var p uint64
		if _, err := fmt.Sscanf(string(body), "player %d", &p); err != nil || p == 0 {
			return 0, http.StatusBadGateway, fmt.Errorf("gate answered whoami with %q", body)
		}
		return p, http.StatusOK, nil
	}
}

func fail(w http.ResponseWriter, err error) {
	logf("error    %v", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "apid: "+format+"\n", args...)
	os.Exit(2)
}
