// `matchd` 是撮合器的第一版（M5 第二刀）：排队、凑一局、开房间、发票。
//
// ## 它决定什么，不决定什么
//
// OVERVIEW §2：数据流是 `match → battle → api`，**battle 从不回头查询
// match**。所以 matchd 只在开局那一刻说话 —— 谁坐哪个席位、哪些席位是 bot、
// 每个席位的票 —— 然后就不再管这一局。"一个席位断开太久了，交给 bot"是
// **房间**的判断（`core.RoomSpec.AbandonAfter`），因为只有房间知道一个席位
// 断了多久；而 bot 要用的票，matchd 在开局时就一次性给了（§6.4 开局契约
// "一次性、不可变地交给 battle"）。
//
// ## 替身
//
// §6.5 的 `match → battle` 是一次 gRPC `StartBattle`，打到一个多房间的
// battle 进程上。这里是**一局一个 roomd 子进程**，开局契约走命令行参数。
// 接口的形状一样（"开一局：这些席位、这些票"），实现是替身。
//
// ## 跑法
//
//	go run ./hosts/gated -genkey gate.key
//	go run ./hosts/gated -dev -key gate.key &
//	go build -o roomd ./hosts/roomd && cargo build --release -p bot-seat
//	go run ./hosts/matchd -ticket-key gate.key.pub -roomd ./roomd \
//	    -bot-seat target/release/bot-seat &
//	go run ./hosts/roomcli -match http://127.0.0.1:7950 -account 1 -expect ""
//
// 一个人排队，`-fill-after` 之后对面坐进来一个 bot。`scripts/dev-match.sh`
// 把这几步包成了一条命令。
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// botAccount 是 bot 的账号：最高的那两位里的第二位置 1，再编进房间号和席位。
//
// 不是 0（`VerifyTicket` 拒 0），也不会和真账号撞（真账号来自将来的账号
// 存储，从 1 往上数）。编进房间号和席位是为了让日志里的
// `as account 4611686018427388161` 能被反解出来：这是第几局、哪个席位的 bot。
func botAccount(room uint64, seat int) uint64 {
	return 1<<62 | room<<8 | uint64(seat)
}

// BotTicketTTL 是 bot 票的有效期。
//
// 它要盖住**一整局**：接手可能发生在一局的任何时刻，而房间只在握手时验
// 时效。和 `core.MatchHardLimit`（一局的绝对上限）同一个数。
const BotTicketTTL = 60 * time.Minute

type launcher struct {
	gate        string
	ticketKey   string
	roomd       string
	wasm        string
	botSeat     string
	botPreludes bool
	botReply    bool
	botRope     bool
	botNodes    uint
	seats       int
	hz          int
	ticks       uint
	abandon     time.Duration
	mapSeed     string
	rulesPath   string
	recordDir   string
	workDir     string
	nextPort    atomic.Int64
	// service 是向 gated 要 **bot** 票的凭据（账号模式）。nil = `-dev` 模式：
	// gated 谁问就给谁签，matchd 直接报账号号码。
	service     []byte
	serviceFile string
	// api 是结算服务（apid）。空 = 不结算：开局不记 battle_record，房间收场也不报。
	api string
}

// open 是 `OpenFunc` 的真实现：要票、拉 roomd、等它的端口通了再返回。
func (l *launcher) open(room uint64, seats []Seat) ([]Assignment, error) {
	dir := filepath.Join(l.workDir, fmt.Sprintf("room-%d", room))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	port := l.nextPort.Add(1) - 1
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	// battle_id 要全局唯一（房间号在 matchd 重启之后会从 1 再数一遍）。
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	battle := fmt.Sprintf("b%d-%d-%x", time.Now().Unix(), room, nonce)

	out := make([]Assignment, len(seats))
	args := []string{"-listen", addr, "-room", strconv.FormatUint(room, 10),
		"-seats", strconv.Itoa(l.seats), "-hz", strconv.Itoa(l.hz),
		"-ticks", strconv.FormatUint(uint64(l.ticks), 10), "-ticket-key", l.ticketKey,
		"-bot-seat", l.botSeat}
	if l.wasm != "" {
		args = append(args, "-wasm", l.wasm)
	}
	if l.mapSeed != "" {
		args = append(args, "-map-seed", l.mapSeed)
	}
	if l.rulesPath != "" {
		args = append(args, "-rules", l.rulesPath)
	}
	if l.recordDir != "" {
		args = append(args, "-record", filepath.Join(l.recordDir, battle+".wrpl"))
	}
	if l.abandon > 0 {
		args = append(args, "-abandon-after", l.abandon.String())
	}
	// 前奏和应着都默认开（和 roomd 一样，2026-12-18），所以关掉的那一半也要递下去：
	// 不递的话房间用的是它自己的默认值。
	if l.botPreludes {
		args = append(args, "-bot-preludes")
	} else {
		args = append(args, "-bot-preludes=false")
	}
	if l.botReply {
		args = append(args, "-bot-reply")
	} else {
		args = append(args, "-bot-reply=false")
	}
	if l.botRope {
		args = append(args, "-bot-rope")
	}
	if l.botNodes != 0 {
		args = append(args, "-bot-nodes", strconv.FormatUint(uint64(l.botNodes), 10))
	}
	var fill []string
	var who []string
	for seat, person := range seats {
		// 每个席位都要一张 bot 票：开局就是 bot 的席位用它坐下，人的席位
		// 在被放弃时由 bot 拿它接手（`roomd -abandon-after` 要求每个席位都有）。
		bt, err := l.botTicket(botAccount(room, seat), room, seat)
		if err != nil {
			return nil, err
		}
		f := filepath.Join(dir, fmt.Sprintf("bot%d.ticket", seat))
		if err := os.WriteFile(f, bt, 0o600); err != nil {
			return nil, err
		}
		args = append(args, "-bot", fmt.Sprintf("%d=%s", seat, f))
		if person.Account == 0 {
			fill = append(fill, strconv.Itoa(seat))
			who = append(who, "bot")
			continue
		}
		t, err := l.humanTicket(person, room, seat)
		if err != nil {
			return nil, err
		}
		out[seat] = Assignment{Addr: addr, Room: room, Seat: seat, Ticket: t}
		who = append(who, strconv.FormatUint(person.Account, 10))
	}
	if len(fill) > 0 {
		args = append(args, "-fill", strings.Join(fill, ","))
	}
	if l.api != "" {
		// §17.9 第 2 步：开局之前插一行 'running'。插不进去就不开这一局 ——
		// 一局开了却没有记录，它的结果就无处可结算。
		ids := make([]string, len(seats))
		for i, p := range seats {
			ids[i] = strconv.FormatUint(p.Account, 10)
		}
		if err := l.startBattle(battle, strings.Join(ids, ",")); err != nil {
			return nil, err
		}
		args = append(args, "-battle-id", battle, "-settle", l.api, "-service-token", l.serviceFile)
	}

	cmd := exec.Command(l.roomd, args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start %s: %w", l.roomd, err)
	}
	logf("match    room %d on %s, seats %v", room, addr, who)
	go func() {
		relay(fmt.Sprintf("room %d   | ", room), pipe)
		err := cmd.Wait()
		logf("match    room %d closed: %s", room, exitText(err))
		_ = os.RemoveAll(dir)
	}()

	// 端口通了才把分配交出去。不靠客户端重试：一个连上来时房间还没起来的
	// 客户端，看到的是一次"连接被拒绝"，和"房间挂了"长得一模一样。
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return out, nil
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("room %d never opened %s", room, addr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startBattle 告诉 apid 这一局开始了（`POST /v1/battle/start`，服务凭据）。
func (l *launcher) startBattle(battle, players string) error {
	req, err := http.NewRequest(http.MethodPost,
		fmt.Sprintf("%s/v1/battle/start?battle=%s&players=%s", l.api, battle, players), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Service "+hex.EncodeToString(l.service))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("api: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("api: start %s: %s %s", battle, resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

// humanTicket 是一个排队的人的票。账号模式下 matchd **转交那个人的会话**，
// 请求里不报账号 —— gated 从会话里读出是谁，matchd 替不了任何人说话。
func (l *launcher) humanTicket(s Seat, room uint64, seat int) ([]byte, error) {
	if s.Session != nil {
		return ticket(fmt.Sprintf("%s/v1/ticket?room=%d&seat=%d", l.gate, room, seat),
			"Session "+hex.EncodeToString(s.Session))
	}
	return ticket(fmt.Sprintf("%s/v1/ticket?account=%d&room=%d&seat=%d", l.gate, s.Account, room, seat), "")
}

// botTicket 是一个 bot 席位的票：带 `takeover=1`、活一整局。账号模式下
// 用服务凭据 —— 它在 gated 那边只能签 bot 区间的账号。
func (l *launcher) botTicket(account, room uint64, seat int) ([]byte, error) {
	url := fmt.Sprintf("%s/v1/ticket?account=%d&room=%d&seat=%d&takeover=1&ttl=%d",
		l.gate, account, room, seat, int64(BotTicketTTL/time.Second))
	auth := ""
	if l.service != nil {
		auth = "Service " + hex.EncodeToString(l.service)
	}
	return ticket(url, auth)
}

// ticket 向 gate 要一张票。matchd **不持有私钥** —— 签票只有 gate 能做。
func ticket(url, auth string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		return nil, err
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gate answered %s: %s", resp.Status, b)
	}
	return b, nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7950", "address to listen on")
	gate := flag.String("gate", "http://127.0.0.1:7900", "where gated signs tickets")
	ticketKey := flag.String("ticket-key", "", "the gate's public key file, passed on to every room")
	roomd := flag.String("roomd", "", "the roomd binary to start a room with")
	wasm := flag.String("wasm", "", "sim_ffi.wasm for the rooms (empty = roomd's default)")
	botSeat := flag.String("bot-seat", "", "the bot-seat binary rooms launch their bots with")
	botPreludes := flag.Bool("bot-preludes", true,
		"allow bots in these rooms to move before firing; -bot-preludes=false turns it off")
	botReply := flag.Bool("bot-reply", true,
		"have bots in these rooms search the opponent's best answer before moving (needs -bot-preludes); "+
			"-bot-reply=false turns it off")
	botRope := flag.Bool("bot-rope", false,
		"have bots in these rooms also try a rope throw before firing (needs -bot-preludes)")
	botNodes := flag.Uint("bot-nodes", 0, "max rollouts per bot decision (0 = whole search)")
	seats := flag.Int("seats", 2, "seats per match")
	hz := flag.Int("hz", 60, "simulation rate of each room")
	ticks := flag.Uint("ticks", 36000, "tick limit of each room (36000 = 10 minutes at 60 Hz)")
	fillAfter := flag.Duration("fill-after", 10*time.Second,
		"fill the empty seats with bots once the first person has waited this long (0 = never)")
	abandon := flag.Duration("abandon-after", 15*time.Second,
		"rooms hand a seat to a bot once it has been disconnected this long (0 = never)")
	portBase := flag.Int("room-ports", 7840, "the first port rooms listen on; each room takes the next")
	mapSeed := flag.String("map-seed", "",
		"map seed (hex) for every room; the top byte is the map kind (0x01… = islands). Empty = the golden map")
	rules := flag.String("rules", "", "a rules and weapon settings file checked at startup and applied to every room")
	recordDir := flag.String("record-dir", "", "save completed rooms as .wrpl files in this directory")
	dev := flag.Bool("dev", false,
		"trust ?account=N from whoever queues (gated must be -dev too). Without it, "+
			"queueing needs a session and bot tickets need -service-token")
	serviceTok := flag.String("service-token", "", "the credential for bot tickets (gated -gen-service-token)")
	api := flag.String("api", "",
		"apid's address: record each battle there and have the room settle it (empty = no settlement)")
	flag.Parse()
	if *botNodes > uint(^uint32(0)) {
		die("-bot-nodes must fit in 32 bits")
	}

	for name, v := range map[string]string{"-ticket-key": *ticketKey, "-roomd": *roomd, "-bot-seat": *botSeat} {
		if v == "" {
			die("%s is required", name)
		}
	}
	var rulesText []byte
	if *rules != "" {
		var err error
		rulesText, err = validatedRules(*rules, *wasm)
		if err != nil {
			die("-rules %s: %v", *rules, err)
		}
	}
	if *recordDir != "" {
		dir, err := prepareRecordDir(*recordDir)
		if err != nil {
			die("-record-dir %s: %v", *recordDir, err)
		}
		*recordDir = dir
	}
	work, err := os.MkdirTemp("", "matchd-")
	if err != nil {
		die("%v", err)
	}
	defer os.RemoveAll(work)

	l := &launcher{gate: *gate, ticketKey: *ticketKey, roomd: *roomd, wasm: *wasm,
		botSeat: *botSeat, botPreludes: *botPreludes, botReply: *botReply, botRope: *botRope, botNodes: *botNodes,
		seats: *seats, hz: *hz, ticks: *ticks, abandon: *abandon,
		mapSeed: *mapSeed, recordDir: *recordDir, workDir: work}
	if l.recordDir != "" {
		logf("record  saving completed rooms to %s", l.recordDir)
	}
	if *rules != "" {
		// 房间共用启动时校验过的原文，源文件修改只在 matchd 重启后生效。
		l.rulesPath = filepath.Join(work, "rules.txt")
		if err := os.WriteFile(l.rulesPath, rulesText, 0o600); err != nil {
			_ = os.RemoveAll(work)
			die("-rules: cannot save the validated file: %v", err)
		}
		logf("rules    %s validated for every room", *rules)
	}
	l.nextPort.Store(int64(*portBase))
	if !*dev {
		if *serviceTok == "" {
			die("without -dev, -service-token is required (bot tickets need it)")
		}
		raw, err := os.ReadFile(*serviceTok)
		if err != nil {
			die("-service-token: %v", err)
		}
		if l.service, err = hex.DecodeString(strings.TrimSpace(string(raw))); err != nil {
			die("-service-token: not hex")
		}
		l.serviceFile = *serviceTok
		l.api = *api
	} else {
		logf("WARNING  -dev: queueing trusts ?account=N — anyone can queue as anyone")
		if *api != "" {
			die("-api needs the account mode (no -dev): settlement pays real players")
		}
	}
	m := NewMatcher(*seats, *fillAfter, l.open)
	go func() {
		for range time.Tick(100 * time.Millisecond) {
			m.Tick()
		}
	}()

	http.HandleFunc("/v1/queue", func(w http.ResponseWriter, r *http.Request) {
		queue(w, r, m, *dev, *gate)
	})
	logf("listen   %s  seats=%d fill-after=%v abandon-after=%v", *listen, *seats, *fillAfter, *abandon)
	if err := http.ListenAndServe(*listen, nil); err != nil {
		die("%v", err)
	}
}

// prepareRecordDir checks that a room can create a file before players can queue.
func prepareRecordDir(path string) (string, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	probe, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return "", err
	}
	return dir, errors.Join(probe.Close(), os.Remove(probe.Name()))
}

// validatedRules 用房间将加载的同一份 sim 检查配置，避免排到一局才发现规则无效。
func validatedRules(path, wasm string) ([]byte, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if wasm == "" {
		wasm = simhost.DefaultWasmPath()
	}
	ctx := context.Background()
	mod, err := simhost.Load(ctx, wasm)
	if err != nil {
		return nil, err
	}
	defer mod.Close(ctx)
	in, err := mod.Instance(ctx, "rules")
	if err != nil {
		return nil, err
	}
	content, err := in.DefaultContent()
	if err != nil {
		return nil, err
	}
	if _, err := in.ApplyRulesText(content, text); err != nil {
		return nil, err
	}
	return text, nil
}

// queue 是 `POST /v1/queue?account=N`：一直等到被凑进一局。
//
// 回答是四行定长文本（`addr` / `room` / `seat` / `ticket`），不是 JSON：
// 两个客户端（Go 的 roomcli、Rust 的 roomnet）各自要解它，而四行
// `key value` 不需要任何一边多一个解析器。
func queue(w http.ResponseWriter, r *http.Request, m *Matcher, dev bool, gate string) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var account uint64
	var session []byte
	if dev {
		a, err := strconv.ParseUint(r.URL.Query().Get("account"), 10, 64)
		if err != nil || a == 0 {
			http.Error(w, "account must be a non-zero integer", http.StatusBadRequest)
			return
		}
		account = a
	} else {
		// 账号只能来自会话。`?account=` 不是被忽略，是被拒：安静忽略的话，
		// 一个以为自己在指定账号的客户端会被当成另一个人。
		if r.URL.Query().Has("account") {
			logf("queue    refused ?account=: this matchd takes identities from sessions only")
			http.Error(w, "this matchd does not take ?account= — sign in and send "+
				"Authorization: Session <hex>", http.StatusUnauthorized)
			return
		}
		kind, v, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		s, err := hex.DecodeString(strings.TrimSpace(v))
		if !ok || kind != "Session" || err != nil {
			http.Error(w, "Authorization: Session <hex> is required", http.StatusUnauthorized)
			return
		}
		a, code, err := whoami(gate, s)
		if err != nil {
			logf("queue    whoami failed: %v", err)
			http.Error(w, err.Error(), code)
			return
		}
		account, session = a, s
	}
	wt, err := m.Enqueue(account, session)
	if errors.Is(err, ErrDuplicate) {
		logf("queue    account %d refused: already queued", account)
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	logf("queue    account %d waiting", account)
	select {
	case res := <-wt.done:
		if res.err != nil {
			logf("queue    account %d: the room did not open: %v", account, res.err)
			http.Error(w, res.err.Error(), http.StatusServiceUnavailable)
			return
		}
		a := res.a
		fmt.Fprintf(w, "addr %s\nroom %d\nseat %d\nticket %s\n",
			a.Addr, a.Room, a.Seat, hex.EncodeToString(a.Ticket))
	case <-r.Context().Done():
		m.Leave(wt)
		logf("queue    account %d left", account)
	}
}

// whoami 问 gated 这个会话是谁。matchd 不连数据库（§17.1 那条的精神：
// 身份只有 gated 知道）。返回的状态码原样回给排队的人。
func whoami(gate string, session []byte) (uint64, int, error) {
	req, err := http.NewRequest(http.MethodGet, gate+"/v1/whoami", nil)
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
	var player uint64
	if _, err := fmt.Sscanf(string(body), "player %d", &player); err != nil || player == 0 {
		return 0, http.StatusBadGateway, fmt.Errorf("gate answered whoami with %q", body)
	}
	return player, http.StatusOK, nil
}

func relay(prefix string, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fmt.Fprintf(os.Stderr, "%s%s\n", prefix, sc.Text())
	}
}

func exitText(err error) string {
	if err == nil {
		return "exit 0"
	}
	return err.Error()
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "matchd: "+format+"\n", args...)
	os.Exit(2)
}
