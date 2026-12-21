// `apid` 是 api 服务的第一块：L1b 经济（M5 第四刀，OVERVIEW §20）。
//
// §17.1：数据库只有 api 服务碰（battle 不碰，matchd 不碰）。身份不在这里 ——
// apid 问 gated `whoami`，和 matchd 一样，不碰 L1a 的表。
//
//	GET  /v1/wallet                    Authorization: Session <hex>
//	POST /v1/purchase?sku=coins_100    Authorization: Session <hex>，Idempotency-Key: <任意>
//	POST /v1/dev/iap?gems=N&order=ID   （-allow-dev-iap 才开）"一张已经校验过的收据"
//	GET  /v1/cosmetics                 Authorization: Session <hex>：已有的装饰物，一行一个 id
//	GET  /v1/catalog                   同上：商城里卖的每一件 `id price owned`（商店界面）
//	POST /v1/cosmetic/buy?id=hat_party Idempotency-Key 必填，金币付
//	POST /v1/cosmetic/wear?id=hat_party Authorization: Session <hex>：戴上一件已有的（每种一件，再戴即换），回戴着的一览
//	GET  /v1/cosmetic/worn              同上：戴着的一览，一行一个 id
//	POST /v1/battle/start?battle=ID&players=1,2,0&worn=hat_party:grave_cross,  Authorization: Service（matchd）；worn 一个席位一条
//	POST /v1/battle/settle?battle=ID&winner=S&tick=T&hash=H Authorization: Service（roomd）
//	GET  /v1/health                                      不查凭据：活着、库连得上、起了多久（探活 / 探就绪）
//	GET  /v1/replay?battle=ID                            Authorization: Session <hex>：自己打过的那一局的录像（<battle>.wrpl）
//	GET  /v1/battle/roster?battle=ID                     同上：那一局每个席位坐的是谁、戴着什么（`<席位> <账号> <id,id… | ->`）
//	apid -reconcile [-record-dir D] [-reconcile-age 1h] [-reconcile-abort]
//	    对账一次：钱包和流水不符的、开了很久还停在 'running' 的对局，打印出来、退 1；
//	    带 -record-dir 时，卡住的对局有录像（<battle>.wrpl）就从录像里算出赢家、tick、
//	    哈希重新结算（结算事务是幂等的）；带 -reconcile-abort 时，找过录像目录而没有录像的
//	    标成 aborted（不发金币、不动等级分）
//	apid -reconcile-every 10m [-record-dir D] [-reconcile-age 1h] [-reconcile-abort]
//	    服务进程里每 10 分钟跑一遍同样的对账，报告记进日志；有问题的一轮记 WARNING
//
// battle 那两条是 OVERVIEW §17.9：开局时撮合器插一行 'running'（第 2 步），收场时
// 房间报事实、这里结算（第 5 步）。§17.9 的房间 → 结算是一条 Redis Stream；这里是
// roomd 直接 POST 并重试，结算的幂等闸门让重试安全 —— 那是替身。对账是第 6 步：重试
// 六次都被拒、或者房间连同机器一起没了的对局，由它兜底。
//
// **只连 PostgreSQL**（没有内存实现，见 `svc/econ`）。开发机上的库由 `scripts/pg-local.sh`
// 起（便携版，2026-12-18 起），所以这个服务和真的经济库接在一起在 CI 里和本机都跑
// （`hosts/matchd/settle_test.go`）；HTTP 这一层（参数怎么解析、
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
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/core"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/addrfile"
	"gitlab.papegames.com/xingyin/boom-squad/svc/econ"
	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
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
	WearCosmetic(ctx context.Context, player uint64, id string) ([]string, error) // 没有的回 econ.ErrNotOwned / ErrNoSuchCosmetic
	Worn(ctx context.Context, player uint64) ([]string, error)
	Profile(ctx context.Context, player uint64) (econ.Profile, error)
	Matches(ctx context.Context, player uint64, limit int) ([]econ.MatchRecord, error)
	BattlePlayers(ctx context.Context, battleID string) ([]uint64, error) // 没开过的局回 econ.ErrNoSuchBattle
	StartBattle(ctx context.Context, battleID string, players []uint64, worn []string) error
	BattleRoster(ctx context.Context, battleID string) (players []uint64, worn []string, err error) // 没开过的局回 econ.ErrNoSuchBattle
	Settle(ctx context.Context, o econ.Outcome) (settled bool, err error)
	// Ping 是"库还连得上吗"（`GET /v1/health` 问它）。
	Ping(ctx context.Context) error
}

type server struct {
	econ        economy
	who         whoFunc
	allowDevIAP bool
	service     []byte    // 服务凭据（和 gated / matchd 同一个文件）；nil = battle 接口关着
	since       time.Time // 进程起来的时刻（`/v1/health` 报起了多久）
	records     string    // matchd `-record-dir` 那个目录（`<battle>.wrpl`）；空 = 这台机器不留录像
}

// reconciler 是 `-reconcile` 要经济库做的全部事情（和 `economy` 分开：对账不走 HTTP 那一层，
// 测试换成一个假的）。
type reconciler interface {
	Reconcile(ctx context.Context) ([]econ.Mismatch, error)
	RunningBattles(ctx context.Context, olderThan time.Duration) ([]econ.RunningBattle, error)
	Settle(ctx context.Context, o econ.Outcome) (settled bool, err error)
	AbortBattle(ctx context.Context, battleID string) (aborted bool, err error)
}

// replayOpener 惰性地给一个 sim 实例：只有真的有录像要放的时候才去编译 wasm。
type replayOpener func() (*simhost.Instance, error)

// reconcileBattles 是 §17.9 第 6 步：开了超过 `age` 还停在 'running' 的对局，有录像的从录像
// 里算出三个事实、重新结算（`Settle` 的幂等闸门让"其实已经结掉了"无害）；录像在、放不出来
// 的报出来、交给人。没有录像的：`abort` 时标成 aborted（房间连同机器一起没了，没有结果可算；
// 不发金币、不动等级分），否则也只是报出来。`records` 是 matchd `-record-dir` 那个目录
// （`<battle>.wrpl`），空 = 不找录像，也就不标 aborted（没找过不能说没有）。回没能处理的局数。
func reconcileBattles(ctx context.Context, r reconciler, records string, age time.Duration, abort bool,
	open replayOpener, out io.Writer) (unresolved int, err error) {
	stuck, err := r.RunningBattles(ctx, age)
	if err != nil {
		return 0, err
	}
	var in *simhost.Instance
	settled, aborted := 0, 0
	for _, b := range stuck {
		fmt.Fprintf(out, "reconcile RUNNING battle=%s players=%v started=%s ago",
			b.BattleID, b.Players, time.Since(b.StartedAt).Round(time.Minute))
		path := filepath.Join(records, b.BattleID+".wrpl")
		if _, err := os.Stat(path); records == "" || err != nil {
			if abort && records != "" && os.IsNotExist(err) {
				// 查列表和标之间它自己结掉了（roomd 的最后一次重试到了）：无害。
				done, err := r.AbortBattle(ctx, b.BattleID)
				if err != nil {
					return unresolved, fmt.Errorf("cannot abort %s: %w", b.BattleID, err)
				}
				if done {
					aborted++
					fmt.Fprintln(out, "  ABORTED")
				} else {
					fmt.Fprintln(out, "  already settled")
				}
				continue
			}
			fmt.Fprintln(out, "  NO REPLAY")
			unresolved++
			continue
		}
		if in == nil {
			if in, err = open(); err != nil {
				return unresolved, fmt.Errorf("cannot load the sim to replay %s: %w", path, err)
			}
		}
		// 放不出来（文件坏了、和录它的 sim 不是同一个版本）和放出来对不上头部的，
		// 都不能拿去结算。
		file, err := os.ReadFile(path)
		if err == nil {
			var facts core.BattleOutcome
			if facts, err = worms.ReplayOutcome(in, file); err == nil {
				var did bool
				if did, err = settleReconciled(ctx, r, b.BattleID, facts, out); err == nil && did {
					settled++
				}
			}
		}
		if err != nil {
			fmt.Fprintf(out, "  REPLAY FAILED: %v\n", err)
			unresolved++
		}
	}
	fmt.Fprintf(out, "reconcile %d running battles: %d settled, %d aborted, %d unresolved\n",
		len(stuck), settled, aborted, unresolved)
	return unresolved, nil
}

// reconcileRun 是一遍完整的对账：先钱包和流水不符的，再是卡住的对局。回不符的钱包数和没解决的
// 对局数 —— 命令行那一次（`-reconcile`）拿它们定退出码，定时跑的那个循环拿它们定记不记 WARNING。
func reconcileRun(ctx context.Context, r reconciler, records string, age time.Duration, abort bool,
	open replayOpener, out io.Writer) (mismatches, unresolved int, err error) {
	bad, err := r.Reconcile(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, m := range bad {
		fmt.Fprintf(out, "reconcile MISMATCH player=%d %s balance=%d ledger=%d\n",
			m.Player, m.Currency, m.Balance, m.LedgerSum)
	}
	unresolved, err = reconcileBattles(ctx, r, records, age, abort, open, out)
	return len(bad), unresolved, err
}

// reconcileLoop 每 `every` 跑一遍对账，直到 ctx 结束（§17.9 第 6 步说的"每 10 分钟一次"）。
// 一轮出错只记一行、不停 —— 下一轮再来；有钱包不符或有没解决的对局记 WARNING，干净的一轮记一行
// 普通的。`run` 由调用方绑好报告写到哪。
func reconcileLoop(ctx context.Context, every time.Duration,
	run func(context.Context) (mismatches, unresolved int, err error), log func(string, ...any)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m, u, err := run(ctx)
			switch {
			case err != nil:
				log("WARNING  reconcile: %v", err)
			case m > 0 || u > 0:
				log("WARNING  reconcile: %d wallet mismatches, %d battles unresolved", m, u)
			default:
				log("reconcile  %d wallet mismatches, %d battles unresolved", m, u)
			}
		}
	}
}

// logLines 把对账报告一行一行写进服务日志（定时跑的那一轮没有 stdout 可写）：报告自己以
// "reconcile" 开头的行原样记，细节行缩进记在它后面。
type logLines struct{}

func (logLines) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(string(p), "\n") {
		s := strings.TrimSpace(line)
		switch {
		case s == "":
		case strings.HasPrefix(s, "reconcile"):
			logf("%s", s)
		default:
			logf("reconcile   %s", s)
		}
	}
	return len(p), nil
}

// settleReconciled 用录像里的三个事实走房间本来要走的那条路。回它是不是这一次结算的。
func settleReconciled(ctx context.Context, r reconciler, battle string, facts core.BattleOutcome, out io.Writer) (bool, error) {
	o := econ.Outcome{BattleID: battle, WinnerSeat: int(facts.Winner), EndTick: facts.Tick,
		FinalHash: fmt.Sprintf("%#016x", facts.Hash)}
	settled, err := r.Settle(ctx, o)
	if err != nil {
		return false, err
	}
	if settled {
		fmt.Fprintf(out, "  SETTLED winner=%d tick=%d hash=%s\n", o.WinnerSeat, o.EndTick, o.FinalHash)
	} else {
		// 查列表和结算之间它自己结掉了（roomd 的最后一次重试到了）。
		fmt.Fprintln(out, "  already settled")
	}
	return settled, nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7960", "address to listen on")
	addrFile := flag.String("addr-file", "",
		"write the address actually listening on to this file (one line http=address) for a parent that passed :0")
	db := flag.String("db", "", "postgres:// URL (required)")
	gate := flag.String("gate", "http://127.0.0.1:7900", "where gated answers whoami")
	allowDevIAP := flag.Bool("allow-dev-iap", false,
		"accept /v1/dev/iap: credit gems for any platform order id, no receipt check")
	reconcile := flag.Bool("reconcile", false, "reconcile every wallet against its ledger, and every battle still 'running', once, then exit")
	reconcileAge := flag.Duration("reconcile-age", time.Hour,
		"with -reconcile: battles still 'running' this long after they started are listed and settled from their replay")
	recordDir := flag.String("record-dir", "",
		"with -reconcile: matchd's -record-dir; a stuck battle with a <battle>.wrpl here is settled from it")
	abort := flag.Bool("reconcile-abort", false,
		"with -reconcile: a stuck battle with no recording under -record-dir is marked aborted (no rewards, MMR untouched) instead of only being reported")
	reconcileEvery := flag.Duration("reconcile-every", 0,
		"also run the reconciliation inside the server every this long (0 = never; e.g. 10m); uses -record-dir / -reconcile-age / -reconcile-abort")
	wasmPath := flag.String("wasm", simhost.DefaultWasmPath(), "the sim_ffi.wasm used to replay recordings during -reconcile")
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

	// 对账（§17.9 第 6 步）：命令行那一次（-reconcile）和服务进程里定时跑的那个（-reconcile-every）
	// 共用一个 opener —— wasm 只在真有录像要放的时候才编译。
	var mod *simhost.Module
	open := replayOpener(func() (*simhost.Instance, error) {
		if mod == nil {
			if mod, err = simhost.Load(ctx, *wasmPath); err != nil {
				return nil, err
			}
		}
		return mod.Instance(ctx, "reconcile")
	})

	if *reconcile {
		mismatches, unresolved, err := reconcileRun(ctx, e, *recordDir, *reconcileAge, *abort, open, os.Stdout)
		if err != nil {
			die("%v", err)
		}
		if mismatches > 0 || unresolved > 0 {
			os.Exit(1)
		}
		fmt.Println("reconcile 0 mismatches  OK")
		return
	}

	if *allowDevIAP {
		logf("WARNING  -allow-dev-iap: /v1/dev/iap credits gems with no receipt check")
	}
	s := &server{econ: e, who: gatedWho(*gate), allowDevIAP: *allowDevIAP, since: time.Now(), records: *recordDir}
	if *serviceTok != "" {
		raw, err := os.ReadFile(*serviceTok)
		if err != nil {
			die("-service-token: %v", err)
		}
		if s.service, err = hex.DecodeString(strings.TrimSpace(string(raw))); err != nil {
			die("-service-token: not hex")
		}
	}
	if *reconcileEvery > 0 {
		logf("reconcile every %s (record-dir %q, abort %v)", *reconcileEvery, *recordDir, *abort)
		go reconcileLoop(ctx, *reconcileEvery, func(ctx context.Context) (int, int, error) {
			return reconcileRun(ctx, e, *recordDir, *reconcileAge, *abort, open, logLines{})
		}, logf)
	}
	s.routes(http.DefaultServeMux)
	// 端口可以是内核挑的（`-listen 127.0.0.1:0`）：日志和 `-addr-file` 报的都是真正在听的地址，不是递进来的那个。
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		die("%v", err)
	}
	logf("listen   %s", ln.Addr())
	if *addrFile != "" {
		if err := addrfile.Write(*addrFile, "http", ln.Addr().String()); err != nil {
			die("%v", err)
		}
	}
	if err := http.Serve(ln, nil); err != nil {
		die("%v", err)
	}
}

func (s *server) routes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/wallet", s.wallet)
	mux.HandleFunc("/v1/purchase", s.purchase)
	mux.HandleFunc("/v1/dev/iap", s.devIAP)
	mux.HandleFunc("/v1/cosmetics", s.cosmetics)
	mux.HandleFunc("/v1/cosmetic/worn", s.worn)
	mux.HandleFunc("/v1/cosmetic/wear", s.wearCosmetic)
	mux.HandleFunc("/v1/catalog", s.catalog)
	mux.HandleFunc("/v1/profile", s.profile)
	mux.HandleFunc("/v1/matches", s.matches)
	mux.HandleFunc("/v1/replay", s.replay)
	mux.HandleFunc("/v1/cosmetic/buy", s.buyCosmetic)
	mux.HandleFunc("/v1/battle/start", s.battleStart)
	mux.HandleFunc("/v1/battle/roster", s.battleRoster)
	mux.HandleFunc("/v1/battle/settle", s.battleSettle)
	mux.HandleFunc("/v1/health", s.health)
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

// matches 是 `GET /v1/matches?limit=N`（默认 20，最多 100）：这个玩家最近的局，新到旧，一行一局 ——
//
//	battle <id> <status> <result> <seat> <players> <started> <ended> <end_tick>
//
// `status` 是库里的三种（running / settled / aborted）；`result` 是对这个人来说的（ongoing / win / loss / draw / aborted）；
// `seat` 是他坐的席位；`players` 按席位列号码（0 = bot）；时间是 UTC（RFC 3339），没结束 / 没 tick 的是 `-`。
// 中止的那一局也在里面：没有通知系统，这是玩家知道"那局没算"的唯一途径（§17.9 第 6 步）。
func (s *server) matches(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	limit := 20
	if r.URL.Query().Has("limit") {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 100 {
			http.Error(w, "limit must be 1..100", http.StatusBadRequest)
			return
		}
		limit = n
	}
	ms, err := s.econ.Matches(r.Context(), p, limit)
	if err != nil {
		fail(w, err)
		return
	}
	for _, m := range ms {
		players := make([]string, len(m.Players))
		for i, id := range m.Players {
			players[i] = strconv.FormatUint(id, 10)
		}
		ended, tick := "-", "-"
		if !m.EndedAt.IsZero() {
			ended = m.EndedAt.UTC().Format(time.RFC3339)
		}
		if m.Status == "settled" {
			tick = strconv.FormatUint(uint64(m.EndTick), 10)
		}
		fmt.Fprintf(w, "battle %s %s %s %d %s %s %s %s\n", m.BattleID, m.Status, matchResult(m), m.Seat,
			strings.Join(players, ","), m.StartedAt.UTC().Format(time.RFC3339), ended, tick)
	}
}

// matchResult 是这一局对坐在 `m.Seat` 的人来说的结果。
func matchResult(m econ.MatchRecord) string {
	switch m.Status {
	case "running":
		return "ongoing"
	case "aborted":
		return "aborted"
	}
	switch {
	case m.WinnerSeat < 0:
		return "draw"
	case m.WinnerSeat == m.Seat:
		return "win"
	}
	return "loss"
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

// catalog 是 `GET /v1/catalog`：商城里卖的每一件装饰物，一行 `id price owned`
// （价格是金币，`owned` 是 1 / 0），按 id 排序。商店界面要的就是这一张表 ——
// `/v1/cosmetics` 只回"已经有了的"，而"不卖的"（活动送的）不在商城里，所以这里不列。
func (s *server) catalog(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	owned, err := s.econ.Cosmetics(r.Context(), p)
	if err != nil {
		fail(w, err)
		return
	}
	ids := make([]string, 0, len(econ.CosmeticPrices))
	for id := range econ.CosmeticPrices {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		has := "0"
		if slices.Contains(owned, id) {
			has = "1"
		}
		fmt.Fprintf(w, "%s %d %s\n", id, econ.CosmeticPrices[id], has)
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

// worn 是 `GET /v1/cosmetic/worn`：戴着的一览，一行一个 id（每种最多一件）。
func (s *server) worn(w http.ResponseWriter, r *http.Request) {
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	ids, err := s.econ.Worn(r.Context(), p)
	if err != nil {
		fail(w, err)
		return
	}
	for _, id := range ids {
		fmt.Fprintln(w, id)
	}
}

// wearCosmetic 是 `POST /v1/cosmetic/wear?id=hat_party`：戴上一件**已经拥有**的装饰物（同一种只戴一件，
// 戴另一件就是换下来），回戴上的一览，一行一个 id。不扣钱，所以不要幂等键。
func (s *server) wearCosmetic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := s.player(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	ids, err := s.econ.WearCosmetic(r.Context(), p, id)
	switch {
	case errors.Is(err, econ.ErrNotOwned):
		http.Error(w, "not owned", http.StatusNotFound)
	case errors.Is(err, econ.ErrNoSuchCosmetic):
		http.Error(w, "no such cosmetic", http.StatusNotFound)
	case err != nil:
		fail(w, err)
	default:
		logf("cosmetic player=%d wear=%s", p, id)
		for _, id := range ids {
			fmt.Fprintln(w, id)
		}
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
	worn, ok := parseWorn(w, q.Get("worn"), len(players))
	if !ok {
		return
	}
	switch err := s.econ.StartBattle(r.Context(), id, players, worn); {
	case errors.Is(err, econ.ErrAlreadyStarted):
		http.Error(w, "battle already started", http.StatusConflict)
	case err != nil:
		fail(w, err)
	default:
		logf("battle   %s started, players %v", id, players)
		fmt.Fprintln(w, "started")
	}
}

// wornID 是 `worn=` 里一个装饰物 id 的样子：撮合器转的是 `GET /v1/cosmetic/worn` 的原话，而那个接口
// 只会回 `content/cosmetics.txt` 里的行 —— 这里的检查只为不让奇怪的东西进库。
var wornID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// parseWorn 读 `worn=`：一个席位一条（席位 i 在第 i 条），每条是那个席位戴着的 id 用 `+` 连起来的，
// 空 = 没戴 / bot。不给（老的撮合器）= 每个席位都空。条数比席位多、或者 id 的样子不对，回 400。
// 少的补空（`worn=hat_party` 配三个席位 = 后两个没戴）。
func parseWorn(w http.ResponseWriter, param string, seats int) ([]string, bool) {
	var worn []string
	if param != "" {
		worn = strings.Split(param, ",")
		if len(worn) > seats {
			http.Error(w, "worn is one entry per seat: cosmetic ids joined by :", http.StatusBadRequest)
			return nil, false
		}
		for _, entry := range worn {
			for id := range strings.SplitSeq(entry, ":") {
				if id != "" && !wornID.MatchString(id) {
					http.Error(w, "worn is one entry per seat: cosmetic ids joined by :", http.StatusBadRequest)
					return nil, false
				}
			}
		}
	}
	for len(worn) < seats {
		worn = append(worn, "")
	}
	return worn, true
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
