package main

// apid 的 HTTP 层：每个接口怎么解析参数、经济库的每一种结果回什么状态码。经济库本身
// （`svc/econ`，只有 PostgreSQL）由它自己的测试盖着；这里换成假的（`fakeEcon`）—— 开发机
// 上没有 PG，这一层要能在本机跑、本机做变异。真的接线（真 apid + PG + 一局打完）由
// `hosts/matchd/settle_test.go` 在 CI 里验。"这个会话是谁"也换成假的（`fakeWho`）。

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
)

// fakeEcon 是 economy 的假实现：每个方法都回同一个 err（nil = 成功），并记下收到的参数。
type fakeEcon struct {
	err       error // 每个方法回的错误
	settled   bool  // Settle 没有错时回它
	starts    []string
	players   [][]uint64
	wornOf    [][]string // 每次 StartBattle 收到的每个席位戴着的（和 players 对齐）
	outcomes  []econ.Outcome
	matches   []econ.MatchRecord  // Matches 回的战绩
	seats     map[string][]uint64 // 每一局里坐了谁（BattlePlayers 回的；没有的局 = 不认识）
	worn      map[string][]string // 每一局每个席位戴着什么（BattleRoster 回的；没有的局 = 每个席位都空）
	calls     []string            // 其余接口，"Wallet 5" 这样
	pingDelay time.Duration       // Ping 先把它拖满（探活不许跟着一起等）
}

func (f *fakeEcon) Ping(ctx context.Context) error {
	f.calls = append(f.calls, "Ping")
	if f.pingDelay > 0 {
		select {
		case <-time.After(f.pingDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.err
}

var wallet = econ.Wallet{Coins: 30, Gems: 2}

func (f *fakeEcon) Wallet(ctx context.Context, player uint64) (econ.Wallet, error) {
	f.calls = append(f.calls, fmt.Sprintf("Wallet %d", player))
	return wallet, f.err
}

func (f *fakeEcon) Purchase(ctx context.Context, player uint64, sku, key string) (econ.Receipt, error) {
	f.calls = append(f.calls, fmt.Sprintf("Purchase %d %s %s", player, sku, key))
	return econ.Receipt{OrderID: 7, Wallet: wallet}, f.err
}

func (f *fakeEcon) GrantIAP(ctx context.Context, player uint64, gems int64, order string) (econ.Wallet, error) {
	f.calls = append(f.calls, fmt.Sprintf("GrantIAP %d %d %s", player, gems, order))
	return wallet, f.err
}

func (f *fakeEcon) StartBattle(ctx context.Context, battle string, players []uint64, worn []string) error {
	f.starts = append(f.starts, battle)
	f.players = append(f.players, players)
	f.wornOf = append(f.wornOf, worn)
	return f.err
}

func (f *fakeEcon) Settle(ctx context.Context, o econ.Outcome) (bool, error) {
	f.outcomes = append(f.outcomes, o)
	return f.settled, f.err
}

func (f *fakeEcon) Cosmetics(ctx context.Context, player uint64) ([]string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Cosmetics %d", player))
	return []string{"hat_party"}, f.err
}

func (f *fakeEcon) BuyCosmetic(ctx context.Context, player uint64, id, key string) (econ.Wallet, error) {
	f.calls = append(f.calls, fmt.Sprintf("BuyCosmetic %d %s %s", player, id, key))
	return wallet, f.err
}

func (f *fakeEcon) WearCosmetic(ctx context.Context, player uint64, id string) ([]string, error) {
	f.calls = append(f.calls, fmt.Sprintf("WearCosmetic %d %s", player, id))
	return []string{"hat_party"}, f.err
}

func (f *fakeEcon) Worn(ctx context.Context, player uint64) ([]string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Worn %d", player))
	return []string{"hat_party"}, f.err
}

func (f *fakeEcon) Profile(ctx context.Context, player uint64) (econ.Profile, error) {
	f.calls = append(f.calls, fmt.Sprintf("Profile %d", player))
	return econ.Profile{MMR: 1000, Games: 3, Wins: 2}, f.err
}

func (f *fakeEcon) Matches(ctx context.Context, player uint64, limit int) ([]econ.MatchRecord, error) {
	f.calls = append(f.calls, fmt.Sprintf("Matches %d %d", player, limit))
	return f.matches, f.err
}

func (f *fakeEcon) BattlePlayers(ctx context.Context, battle string) ([]uint64, error) {
	f.calls = append(f.calls, "BattlePlayers "+battle)
	if p, ok := f.seats[battle]; ok {
		return p, nil
	}
	return nil, econ.ErrNoSuchBattle
}

func (f *fakeEcon) BattleRoster(ctx context.Context, battle string) ([]uint64, []string, error) {
	f.calls = append(f.calls, "BattleRoster "+battle)
	if f.err != nil {
		return nil, nil, f.err
	}
	p, ok := f.seats[battle]
	if !ok {
		return nil, nil, econ.ErrNoSuchBattle
	}
	w := append([]string(nil), f.worn[battle]...)
	for len(w) < len(p) {
		w = append(w, "")
	}
	return p, w, f.err
}

// 四个会话：玩家 5、被门拒了的、门后面没有应答的、没打过这一局的玩家 7。
const (
	session  = "Session aa"
	banned   = "Session bb"
	nogate   = "Session cc"
	stranger = "Session dd"
)

// fakeWho：会话 aa 是玩家 5，bb 被门拒了（403），cc 的时候门不应答（502），dd 是玩家 7，别的不认识（401）。
func fakeWho(_ context.Context, s []byte) (uint64, int, error) {
	switch {
	case bytes.Equal(s, []byte{0xaa}):
		return 5, http.StatusOK, nil
	case bytes.Equal(s, []byte{0xbb}):
		return 0, http.StatusForbidden, errors.New("banned")
	case bytes.Equal(s, []byte{0xcc}):
		return 0, http.StatusBadGateway, errors.New("gate: connection refused")
	case bytes.Equal(s, []byte{0xdd}):
		return 7, http.StatusOK, nil
	}
	return 0, http.StatusUnauthorized, errors.New("unknown session")
}

// 服务凭据：32 个 0x11。
var (
	serviceKey  = bytes.Repeat([]byte{0x11}, 32)
	serviceAuth = "Service " + hex.EncodeToString(serviceKey)
)

// newAPI 起一个 apid：假的 who、假的经济库。`service` 是不是带了服务凭据（不带的话 battle
// 那两条接口关着）；`devIAP` 是不是开着 `/v1/dev/iap`。
func newAPI(t *testing.T, f *fakeEcon, service, devIAP bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	s := &server{econ: f, who: fakeWho, allowDevIAP: devIAP}
	if service {
		s.service = serviceKey
	}
	s.routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// do 发一次请求，回状态码和正文（去掉最后那个换行）。
func do(t *testing.T, srv *httptest.Server, method, path, auth, key string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, strings.TrimSuffix(string(body), "\n")
}

// row 是一次请求和它该得到的回答。`err` / `settled` 是假经济库这一次的回答。
type row struct {
	name    string
	method  string
	path    string
	auth    string
	key     string
	err     error
	settled bool
	want    int
	body    string
}

// runRows 每一行起一个新的 apid（服务凭据和 dev IAP 由调用方定），发那一次请求，核对回答。
func runRows(t *testing.T, rows []row, service, devIAP bool) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			srv := newAPI(t, &fakeEcon{err: r.err, settled: r.settled}, service, devIAP)
			if code, body := do(t, srv, r.method, r.path, r.auth, r.key); code != r.want || body != r.body {
				t.Fatalf("got %d %q, want %d %q", code, body, r.want, r.body)
			}
		})
	}
}

func TestBattleStartAnswers(t *testing.T) {
	runRows(t, []row{
		{"GET is not allowed", "GET", "/v1/battle/start?battle=b1&players=5,0", serviceAuth, "", nil, false, 405, "POST only"},
		{"no credential", "POST", "/v1/battle/start?battle=b1&players=5,0", "", "", nil, false, 401, "a service credential is required"},
		{"wrong credential", "POST", "/v1/battle/start?battle=b1&players=5,0", "Service 22", "", nil, false, 401, "a service credential is required"},
		{"a session is not a service credential", "POST", "/v1/battle/start?battle=b1&players=5,0", session, "", nil, false, 401, "a service credential is required"},
		{"players must be ids", "POST", "/v1/battle/start?battle=b1&players=5,x", serviceAuth, "", nil, false, 400, "players is a comma-separated list of player ids (0 = bot)"},
		{"a negative id is not an id", "POST", "/v1/battle/start?battle=b1&players=-1", serviceAuth, "", nil, false, 400, "players is a comma-separated list of player ids (0 = bot)"},
		{"players is required", "POST", "/v1/battle/start?battle=b1", serviceAuth, "", nil, false, 400, "players is a comma-separated list of player ids (0 = bot)"},
		{"battle is required", "POST", "/v1/battle/start?players=5,0", serviceAuth, "", nil, false, 400, "battle and players are required"},
		{"worn has more entries than seats", "POST", "/v1/battle/start?battle=b1&players=5,0&worn=hat_party,,x", serviceAuth, "", nil, false, 400,
			"worn is one entry per seat: cosmetic ids joined by :"},
		{"a worn entry is not ids", "POST", "/v1/battle/start?battle=b1&players=5,0&worn=hat%20party", serviceAuth, "", nil, false, 400,
			"worn is one entry per seat: cosmetic ids joined by :"},
		{"started", "POST", "/v1/battle/start?battle=b1&players=5,0", serviceAuth, "", nil, false, 200, "started"},
		{"started with what each seat wore", "POST", "/v1/battle/start?battle=b1&players=5,0&worn=hat_party:grave_cross,", serviceAuth, "", nil, false, 200, "started"},
		{"a second start of the same battle", "POST", "/v1/battle/start?battle=b1&players=5,0", serviceAuth, "", econ.ErrAlreadyStarted, false, 409, "battle already started"},
		{"storage failure", "POST", "/v1/battle/start?battle=b1&players=5,0", serviceAuth, "", errors.New("boom"), false, 500, "internal error"},
	}, true, true)
	runRows(t, []row{
		{"closed without -service-token", "POST", "/v1/battle/start?battle=b1&players=5,0", serviceAuth, "", nil, false, 401, "a service credential is required"},
	}, false, true)
}

// 解析出来的参数原样交给经济库：battle id、每个席位上的号码（0 = bot）和每个席位戴着什么
// （`worn=`：一个席位一条、id 用 `+` 连；不给的话每个席位都是空的 —— 老的撮合器）。
func TestBattleStartHandsThePlayersToEcon(t *testing.T) {
	f := &fakeEcon{}
	srv := newAPI(t, f, true, true)
	if code, body := do(t, srv, "POST", "/v1/battle/start?battle=b1&players=5,0,7", serviceAuth, ""); code != 200 || body != "started" {
		t.Fatalf("got %d %q", code, body)
	}
	if code, body := do(t, srv, "POST", "/v1/battle/start?battle=b2&players=5,0&worn=hat_party:grave_cross,", serviceAuth, ""); code != 200 || body != "started" {
		t.Fatalf("with worn: got %d %q", code, body)
	}
	if fmt.Sprint(f.starts) != "[b1 b2]" {
		t.Fatalf("econ was asked to start %v, want [b1 b2]", f.starts)
	}
	want := [][]uint64{{5, 0, 7}, {5, 0}}
	if fmt.Sprint(f.players) != fmt.Sprint(want) {
		t.Fatalf("econ got players %v, want %v", f.players, want)
	}
	if fmt.Sprint(f.wornOf) != fmt.Sprint([][]string{{"", "", ""}, {"hat_party:grave_cross", ""}}) {
		t.Fatalf("econ got worn %q, want one empty entry per seat, then the ids given", f.wornOf)
	}
	if len(f.calls) != 0 {
		t.Fatalf("start touched the wallet endpoints: %v", f.calls)
	}
}

func TestBattleSettleAnswers(t *testing.T) {
	const ok = "/v1/battle/settle?battle=b1&winner=1&tick=1640&hash=0xe6528f9e451d4512"
	runRows(t, []row{
		{"no credential", "POST", ok, "", "", nil, true, 401, "a service credential is required"},
		{"winner is required", "POST", "/v1/battle/settle?battle=b1&tick=1640&hash=0x1", serviceAuth, "", nil, true, 400, "battle, winner and tick are required"},
		{"tick must be a number", "POST", "/v1/battle/settle?battle=b1&winner=1&tick=soon&hash=0x1", serviceAuth, "", nil, true, 400, "battle, winner and tick are required"},
		{"tick does not fit in 32 bits", "POST", "/v1/battle/settle?battle=b1&winner=1&tick=4294967296&hash=0x1", serviceAuth, "", nil, true, 400, "battle, winner and tick are required"},
		{"battle is required", "POST", "/v1/battle/settle?winner=1&tick=1640&hash=0x1", serviceAuth, "", nil, true, 400, "battle, winner and tick are required"},
		{"settled", "POST", ok, serviceAuth, "", nil, true, 200, "settled"},
		{"a retry after the settle", "POST", ok, serviceAuth, "", nil, false, 200, "already settled"},
		{"a battle that never started", "POST", ok, serviceAuth, "", fmt.Errorf(`econ: no battle %q was ever started`, "b1"), false, 400, `econ: no battle "b1" was ever started`},
	}, true, true)
	runRows(t, []row{
		{"closed without -service-token", "POST", ok, serviceAuth, "", nil, true, 401, "a service credential is required"},
	}, false, true)
}

// 房间报上来的三个事实原样交给结算：赢家席位（-1 是没有赢家）、第几 tick、终局哈希。
func TestBattleSettleHandsTheFactsToEcon(t *testing.T) {
	f := &fakeEcon{settled: true}
	srv := newAPI(t, f, true, true)
	for _, path := range []string{
		"/v1/battle/settle?battle=b1&winner=1&tick=1640&hash=0xe6528f9e451d4512",
		"/v1/battle/settle?battle=b2&winner=-1&tick=20000&hash=0x0",
	} {
		if code, body := do(t, srv, "POST", path, serviceAuth, ""); code != 200 || body != "settled" {
			t.Fatalf("%s: got %d %q", path, code, body)
		}
	}
	want := []econ.Outcome{
		{BattleID: "b1", WinnerSeat: 1, EndTick: 1640, FinalHash: "0xe6528f9e451d4512"},
		{BattleID: "b2", WinnerSeat: -1, EndTick: 20000, FinalHash: "0x0"},
	}
	if fmt.Sprint(f.outcomes) != fmt.Sprint(want) {
		t.Fatalf("econ settled %v, want %v", f.outcomes, want)
	}
}

func TestSessionEndpointsAnswers(t *testing.T) {
	runRows(t, []row{
		{"a session is required", "GET", "/v1/wallet", "", "", nil, false, 401, "Authorization: Session <hex> is required"},
		{"not hex", "GET", "/v1/wallet", "Session zz", "", nil, false, 401, "Authorization: Session <hex> is required"},
		{"a service credential is not a session", "GET", "/v1/wallet", serviceAuth, "", nil, false, 401, "Authorization: Session <hex> is required"},
		{"the gate refuses", "GET", "/v1/wallet", banned, "", nil, false, 403, "banned"},
		{"the gate does not answer", "GET", "/v1/wallet", nogate, "", nil, false, 502, "gate: connection refused"},
		{"wallet", "GET", "/v1/wallet", session, "", nil, false, 200, "coins 30\ngems 2"},
		{"wallet storage failure", "GET", "/v1/wallet", session, "", errors.New("boom"), false, 500, "internal error"},
		{"profile", "GET", "/v1/profile", session, "", nil, false, 200, "mmr 1000\ngames 3\nwins 2"},
		{"cosmetics", "GET", "/v1/cosmetics", session, "", nil, false, 200, "hat_party"},
		{"catalog", "GET", "/v1/catalog", session, "", nil, false, 200,
			"grave_cross 150 0\ngrave_rock 150 0\nhat_crown 500 0\nhat_party 200 1\nskin_gold 1000 0"},
		{"catalog storage failure", "GET", "/v1/catalog", session, "", errors.New("boom"), false, 500, "internal error"},
		{"matches", "GET", "/v1/matches", session, "", nil, false, 200, ""},
		{"matches: limit must be a number", "GET", "/v1/matches?limit=many", session, "", nil, false, 400, "limit must be 1..100"},
		{"matches: limit must be at least 1", "GET", "/v1/matches?limit=0", session, "", nil, false, 400, "limit must be 1..100"},
		{"matches: limit is at most 100", "GET", "/v1/matches?limit=101", session, "", nil, false, 400, "limit must be 1..100"},
		{"matches storage failure", "GET", "/v1/matches", session, "", errors.New("boom"), false, 500, "internal error"},

		{"purchase is POST only", "GET", "/v1/purchase?sku=coins_100", session, "", nil, false, 405, "POST only"},
		{"purchase needs an idempotency key", "POST", "/v1/purchase?sku=coins_100", session, "", errors.New("no key"), false, 400, "Idempotency-Key header is required"},
		{"a repeated purchase is a success", "POST", "/v1/purchase?sku=coins_100", session, "k1", econ.ErrDuplicate, false, 200, "duplicate"},
		{"purchase: insufficient", "POST", "/v1/purchase?sku=coins_100", session, "k1", econ.ErrInsufficient, false, 402, "insufficient balance"},
		{"purchase: no such sku", "POST", "/v1/purchase?sku=nope", session, "k1", econ.ErrNoSuchSKU, false, 404, "no such sku"},
		{"purchase: storage failure", "POST", "/v1/purchase?sku=coins_100", session, "k1", errors.New("boom"), false, 500, "internal error"},
		{"purchased", "POST", "/v1/purchase?sku=coins_100", session, "k1", nil, false, 200, "order 7\ncoins 30\ngems 2"},

		{"dev iap needs gems and an order", "POST", "/v1/dev/iap?gems=0&order=o1", session, "", nil, false, 400, "gems > 0 and order are required"},
		{"dev iap: a repeated receipt is a success", "POST", "/v1/dev/iap?gems=50&order=o1", session, "", econ.ErrDuplicate, false, 200, "duplicate"},
		{"dev iap credited", "POST", "/v1/dev/iap?gems=50&order=o1", session, "", nil, false, 200, "coins 30\ngems 2"},

		{"cosmetic buy is POST only", "GET", "/v1/cosmetic/buy?id=hat_party", session, "", nil, false, 405, "POST only"},
		{"cosmetic buy needs an idempotency key", "POST", "/v1/cosmetic/buy?id=hat_party", session, "", errors.New("no key"), false, 400, "Idempotency-Key header is required"},
		{"cosmetic: already owned", "POST", "/v1/cosmetic/buy?id=hat_party", session, "h1", econ.ErrAlreadyOwned, false, 409, "already owned"},
		{"cosmetic: not for sale", "POST", "/v1/cosmetic/buy?id=nope", session, "h1", econ.ErrNotForSale, false, 404, "not for sale"},
		{"cosmetic: insufficient", "POST", "/v1/cosmetic/buy?id=hat_party", session, "h1", econ.ErrInsufficient, false, 402, "insufficient balance"},
		{"cosmetic bought", "POST", "/v1/cosmetic/buy?id=hat_party", session, "h1", nil, false, 200, "coins 30\ngems 2"},

		{"worn", "GET", "/v1/cosmetic/worn", session, "", nil, false, 200, "hat_party"},
		{"worn storage failure", "GET", "/v1/cosmetic/worn", session, "", errors.New("boom"), false, 500, "internal error"},
		{"cosmetic wear is POST only", "GET", "/v1/cosmetic/wear?id=hat_party", session, "", nil, false, 405, "POST only"},
		{"cosmetic wear needs an id", "POST", "/v1/cosmetic/wear", session, "", nil, false, 400, "id is required"},
		{"cosmetic: not owned", "POST", "/v1/cosmetic/wear?id=skin_gold", session, "", econ.ErrNotOwned, false, 404, "not owned"},
		{"cosmetic: no such cosmetic to wear", "POST", "/v1/cosmetic/wear?id=nope", session, "", econ.ErrNoSuchCosmetic, false, 404, "no such cosmetic"},
		{"cosmetic: wear storage failure", "POST", "/v1/cosmetic/wear?id=hat_party", session, "", errors.New("boom"), false, 500, "internal error"},
		{"cosmetic worn", "POST", "/v1/cosmetic/wear?id=hat_party", session, "", nil, false, 200, "hat_party"},

		{"roster is GET only", "POST", "/v1/battle/roster?battle=b1", session, "", nil, false, 405, "GET only"},
		{"roster: the id must be safe", "GET", "/v1/battle/roster?battle=a%2Fb", session, "", nil, false, 400, "battle must be 1..64 letters, digits, _ or -"},
		{"roster of a battle that never was", "GET", "/v1/battle/roster?battle=b1", session, "", nil, false, 404, "no such battle"},
		{"roster storage failure", "GET", "/v1/battle/roster?battle=b1", session, "", errors.New("boom"), false, 500, "internal error"},
	}, true, true)
	runRows(t, []row{
		{"dev iap is off by default", "POST", "/v1/dev/iap?gems=50&order=o1", session, "", nil, false, 403, "dev IAP is off (apid -allow-dev-iap)"},
	}, true, false)
}

// 会话是谁，经济库就收到谁；购买、装饰物、收据连同幂等键 / 订单号一起收到。
func TestSessionEndpointsHandThePlayerToEcon(t *testing.T) {
	f := &fakeEcon{}
	srv := newAPI(t, f, true, true)
	for _, r := range []struct{ method, path, key string }{
		{"GET", "/v1/wallet", ""},
		{"GET", "/v1/profile", ""},
		{"GET", "/v1/cosmetics", ""},
		{"POST", "/v1/purchase?sku=coins_100", "k1"},
		{"POST", "/v1/dev/iap?gems=50&order=o1", ""},
		{"POST", "/v1/cosmetic/buy?id=hat_party", "h1"},
		{"GET", "/v1/cosmetic/worn", ""},
		{"POST", "/v1/cosmetic/wear?id=hat_party", ""},
	} {
		if code, _ := do(t, srv, r.method, r.path, session, r.key); code != 200 {
			t.Fatalf("%s %s: got %d", r.method, r.path, code)
		}
	}
	// 没有会话的请求不该碰到经济库。
	do(t, srv, "GET", "/v1/wallet", "", "")
	do(t, srv, "GET", "/v1/wallet", banned, "")
	want := []string{"Wallet 5", "Profile 5", "Cosmetics 5", "Purchase 5 coins_100 k1", "GrantIAP 5 50 o1", "BuyCosmetic 5 hat_party h1",
		"Worn 5", "WearCosmetic 5 hat_party"}
	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("econ was called:\n%s\nwant:\n%s", strings.Join(f.calls, "\n"), strings.Join(want, "\n"))
	}
}

// 战绩一行一局，新到旧：id、状态、对这个人来说的结果、他坐的席位、每个席位上的人（0 = bot）、开局和结束的
// 时间（UTC）、第几 tick 结束（没结束 / 中止的是 `-`）。被中止的那一局也在里面 —— 这是玩家知道"那局没算"的唯一途径。
func TestMatchesListsThePlayersBattles(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	f := &fakeEcon{matches: []econ.MatchRecord{
		{BattleID: "b3", Status: "running", Players: []uint64{5, 0}, Seat: 0, StartedAt: at, WinnerSeat: -1},
		{BattleID: "b2", Status: "aborted", Players: []uint64{0, 5}, Seat: 1, StartedAt: at.Add(time.Minute), EndedAt: at.Add(2 * time.Minute), WinnerSeat: -1},
		{BattleID: "b1", Status: "settled", Players: []uint64{7, 5}, Seat: 1, StartedAt: at.Add(3 * time.Minute), EndedAt: at.Add(4 * time.Minute), WinnerSeat: 1, EndTick: 1000},
	}}
	srv := newAPI(t, f, true, true)
	code, body := do(t, srv, "GET", "/v1/matches?limit=3", session, "")
	want := "battle b3 running ongoing 0 5,0 2026-12-21T10:00:00Z - -\n" +
		"battle b2 aborted aborted 1 0,5 2026-12-21T10:01:00Z 2026-12-21T10:02:00Z -\n" +
		"battle b1 settled win 1 7,5 2026-12-21T10:03:00Z 2026-12-21T10:04:00Z 1000"
	if code != 200 || body != want {
		t.Fatalf("got %d %q, want 200 %q", code, body, want)
	}
	if len(f.calls) != 1 || f.calls[0] != "Matches 5 3" {
		t.Fatalf("econ was called %v, want [Matches 5 3]", f.calls)
	}

	// 输了、平局；不给 limit 是 20；没有局就是空的。
	f = &fakeEcon{matches: []econ.MatchRecord{
		{BattleID: "b0", Status: "settled", Players: []uint64{5, 7}, Seat: 0, StartedAt: at, EndedAt: at, WinnerSeat: 1, EndTick: 5},
		{BattleID: "b-1", Status: "settled", Players: []uint64{5, 7}, Seat: 0, StartedAt: at, EndedAt: at, WinnerSeat: -1, EndTick: 7},
	}}
	srv = newAPI(t, f, true, true)
	_, body = do(t, srv, "GET", "/v1/matches", session, "")
	want = "battle b0 settled loss 0 5,7 2026-12-21T10:00:00Z 2026-12-21T10:00:00Z 5\n" +
		"battle b-1 settled draw 0 5,7 2026-12-21T10:00:00Z 2026-12-21T10:00:00Z 7"
	if body != want {
		t.Fatalf("got %q, want %q", body, want)
	}
	if f.calls[0] != "Matches 5 20" {
		t.Fatalf("econ was called %v, want the default limit 20", f.calls)
	}
	f = &fakeEcon{}
	srv = newAPI(t, f, true, true)
	if code, body := do(t, srv, "GET", "/v1/matches", session, ""); code != 200 || body != "" {
		t.Fatalf("no battles: got %d %q, want 200 and an empty body", code, body)
	}
}
