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
// ## 两种开法
//
// 不带 `-battle`：§6.5 的 `match → battle` 的**替身** —— 一局一个 roomd 子进程，
// 开局契约走命令行参数。
//
// 带 `-battle http://…` 或 `-battle grpc://…`：开房的是另一个进程（`hosts/battled`），
// 开局契约是一次带服务凭据的请求 —— gRPC 的 `StartBattle` 是 §6.5 的正式形状，HTTP POST
// 是替身（闸表、curl 走它）。逗号分开是一个地址表：几个 battle 进程，房间开在开着的局
// 最少的那个上（一样多才轮着开），连不上的跳过。
// 速率、wasm、规则文件、录像目录、bot 的搜索开关都是**那一边**的启动参数 ——
// 撮合器只说这一局是谁、多少 tick、什么种子、报给谁。
//
// ## 一条队
//
// 排队的人默认记在这个进程里（matchd 重启 = 队列清空）。带 `-queue redis://…`
// 的时候队放在 Redis 里（redisqueue.go）：几个 matchd 共用一条队和一个房间号
// 计数器，在哪个上排队都行，开房的可以是另一个 —— 结果经 `match-results` 流
// 送回排队的人所在的那个。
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
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/addrfile"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/battlepb"
	"gitlab.papegames.com/xingyin/boom-squad/hosts/internal/roomutil"
	"gitlab.papegames.com/xingyin/boom-squad/worms"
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

// gateTimeout 是向 gated / apid 发的每一次请求（要票、问会话、记开局）最多等多久（测试会把它调短）。
var gateTimeout = 5 * time.Second

// gateDo 发一次带上限的请求。不用 `http.DefaultClient`：它没有超时 —— gated 收下请求不答的时候，
// 开房的那个 goroutine 会卡到进程被杀，排队的人只能等自己的超时。
func gateDo(req *http.Request) (*http.Response, error) {
	return (&http.Client{Timeout: gateTimeout}).Do(req)
}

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
	botNoise    uint16 // 托管 bot 出炮那一步的手抖（角度步）；0 = 不传
	seats       int
	hz          int
	ticks       uint
	abandon     time.Duration
	mapSeed     string
	mapKinds    []uint64 // `-map-seed random` 时每一局的图从这几种里挑（种子的最高字节）
	rulesPath   string
	recordDir   string
	workDir     string
	portBase    int64 // `-room-ports`；0 = 每个房间都听 `:0`，端口内核挑
	// roomListen 是 roomd 绑的主机名（`-room-listen`，默认 127.0.0.1）；roomAdvertise 非空时派单里写它（`-room-advertise`）——
	// 手机上的客户端连得到 matchd，却连不上 127.0.0.1 上的房间：让它听 0.0.0.0、把本机的局域网地址派出去。
	roomListen    string
	roomAdvertise string
	nextPort      atomic.Int64
	// rooms 是这个 matchd 拉起来的、还在跑的 roomd 子进程（收场时等它们，见 shutdown.go）。
	rooms *roomSet
	// battles 非空 = 房间由表里的 battle 服务开（`-battle`，见 battle.go），按负载挑；
	// 空 = 一局一个 roomd 子进程。
	battles    []battleRef
	nextBattle atomic.Int64
	dev        bool
	// service 是服务凭据：账号模式下向 gated 要 **bot** 票用它，`-battle` 下向
	// battle 证明"我是撮合器"也用它。nil = `-dev` 且不带 `-battle`：gated 谁问
	// 就给谁签，matchd 直接报账号号码。
	service     []byte
	serviceFile string
	// api 是结算服务（apid）。空 = 不结算：开局不记 battle_record，房间收场也不报。
	api string
}

// seating 是开局那一刻定下来的东西（§6.4 开局契约）：对局号、每个席位的 bot 票、
// 人的席位各自的票。两种开法（roomd 子进程 / battle 服务）都从它出发。
type seating struct {
	battle string       // battle_id：全局唯一（房间号在 matchd 重启之后会从 1 再数一遍）
	bots   [][]byte     // 每个席位一张 bot 票
	human  []Assignment // 人的席位：席位号和票；开局就是 bot 的席位是零值
	fill   []int        // 开局就坐着的 bot 席位
	who    []string     // 日志用：每个席位是谁
	worn   [][]string   // 每个席位开局那刻戴着的 id（`record` 问 apid 来的；nil = 没问过，不带 -api）
}

// seat 向 gated 要这一局的每一张票。matchd **不持有私钥** —— 签票只有 gate 能做。
func (l *launcher) seat(room uint64, seats []Seat) (*seating, error) {
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	s := &seating{battle: fmt.Sprintf("b%d-%d-%x", time.Now().Unix(), room, nonce),
		bots: make([][]byte, len(seats)), human: make([]Assignment, len(seats))}
	for seat, person := range seats {
		// 每个席位都要一张 bot 票：开局就是 bot 的席位用它坐下，人的席位
		// 在被放弃时由 bot 拿它接手（房间要求每个席位都有）。
		bt, err := l.botTicket(botAccount(room, seat), room, seat)
		if err != nil {
			return nil, err
		}
		s.bots[seat] = bt
		if person.Account == 0 {
			s.fill = append(s.fill, seat)
			s.who = append(s.who, "bot")
			continue
		}
		t, err := l.humanTicket(person, room, seat)
		if err != nil {
			return nil, err
		}
		s.human[seat] = Assignment{Room: room, Seat: seat, Ticket: t, Battle: s.battle}
		s.who = append(s.who, strconv.FormatUint(person.Account, 10))
	}
	return s, nil
}

// record 在开局之前向 apid 记一行 'running'（§17.9 第 2 步）。不结算时什么都不做。
func (l *launcher) record(s *seating, seats []Seat) error {
	if l.api == "" {
		return nil
	}
	// 插不进去就不开这一局 —— 一局开了却没有记录，它的结果就无处可结算。
	ids := make([]string, len(seats))
	s.worn = make([][]string, len(seats))
	for i, p := range seats {
		ids[i] = strconv.FormatUint(p.Account, 10)
		s.worn[i] = l.wornOf(p)
	}
	return l.startBattle(s.battle, strings.Join(ids, ","), strings.Join(wornParts(s.worn), ","))
}

// wornParts 把每个席位的 id 一览写成"一席一段、id 用 : 连"的表：apid `worn=` 的正文（再用 , 连起来），
// 也是 roomd 的 `-worn` 和开局契约里的 `worn`。
func wornParts(worn [][]string) []string {
	parts := make([]string, len(worn))
	for seat, ids := range worn {
		parts[seat] = strings.Join(ids, ":")
	}
	return parts
}

// wornOf 是开局这一刻 `p` 戴着的装饰物（id 一件一个；nil = 没戴、bot、或者 apid 没答上来）。
// 带着那个人的会话问 apid（`GET /v1/cosmetic/worn`），和要票一样：matchd 自己不持有任何能替真人
// 说话的凭据。答不上来不挡开局 —— 那一局就当他什么都没戴（对手眼里少一顶帽子，好过开不了局）。
// 这一份在开局时定下来：之后再换的算下一局。
func (l *launcher) wornOf(p Seat) []string {
	if p.Session == nil {
		return nil
	}
	req, err := http.NewRequest(http.MethodGet, l.api+"/v1/cosmetic/worn", nil)
	if err != nil {
		logf("worn     account %d: %v", p.Account, err)
		return nil
	}
	req.Header.Set("Authorization", "Session "+hex.EncodeToString(p.Session))
	resp, err := gateDo(req)
	if err != nil {
		logf("worn     account %d: %v", p.Account, err)
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		logf("worn     account %d: %v", p.Account, err)
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		logf("worn     account %d: %s %s", p.Account, resp.Status, strings.TrimSpace(string(body)))
		return nil
	}
	var ids []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n") {
		if id := strings.TrimSpace(line); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// open 是 `OpenFunc` 的真实现：要票、拉 roomd、等它的端口通了再返回。
// 带了 `-battle` 的话房间不在这儿起（`openRemote`）。
func (l *launcher) open(room uint64, seats []Seat) ([]Assignment, error) {
	if len(l.battles) > 0 {
		return l.openRemote(room, seats)
	}
	s, err := l.seat(room, seats)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(l.workDir, fmt.Sprintf("room-%d", room))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// `-room-ports 0`（默认）：端口让内核挑 —— roomd 听 `127.0.0.1:0`，把真地址写进这个文件（`-addr-file`）。
	// 自己数着给（基数往上加一）的话，数到的号没人保证是空的：给出去到 roomd 去听之间，别的连接可以把它
	// 当源端口占掉（CI 第 119 次运行 room 4 `bind: address already in use`）；内核挑的没有这一步。
	port := int64(0)
	if l.portBase != 0 {
		port = l.nextPort.Add(1) - 1
	}
	addr := net.JoinHostPort(l.roomListen, strconv.FormatInt(port, 10))
	addrFile := ""
	if port == 0 {
		addrFile = filepath.Join(dir, "addr")
	}

	args := []string{"-listen", addr, "-room", strconv.FormatUint(room, 10),
		"-seats", strconv.Itoa(l.seats), "-hz", strconv.Itoa(l.hz),
		"-ticks", strconv.FormatUint(uint64(l.ticks), 10), "-ticket-key", l.ticketKey,
		"-bot-seat", l.botSeat}
	if addrFile != "" {
		args = append(args, "-addr-file", addrFile)
	}
	if l.wasm != "" {
		args = append(args, "-wasm", l.wasm)
	}
	seed, err := l.mapSeedFor()
	if err != nil {
		return nil, err
	}
	if seed != "" {
		args = append(args, "-map-seed", seed)
	}
	logf("map      room %d seed %s", room, showSeed(seed))
	if l.rulesPath != "" {
		args = append(args, "-rules", l.rulesPath)
	}
	if l.recordDir != "" {
		args = append(args, "-record", filepath.Join(l.recordDir, s.battle+".wrpl"))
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
	if l.botNoise != 0 {
		args = append(args, "-bot-noise", strconv.FormatUint(uint64(l.botNoise), 10))
	}
	for seat, bt := range s.bots {
		f := filepath.Join(dir, fmt.Sprintf("bot%d.ticket", seat))
		if err := os.WriteFile(f, bt, 0o600); err != nil {
			return nil, err
		}
		args = append(args, "-bot", fmt.Sprintf("%d=%s", seat, f))
	}
	if len(s.fill) > 0 {
		fill := make([]string, len(s.fill))
		for i, seat := range s.fill {
			fill[i] = strconv.Itoa(seat)
		}
		args = append(args, "-fill", strings.Join(fill, ","))
	}
	if err := l.record(s, seats); err != nil {
		return nil, err
	}
	// 问过 apid 戴着什么（带了 -api）又在录像：让 roomd 把它录进去（容器版本 3）。
	if l.recordDir != "" && s.worn != nil {
		args = append(args, "-worn", strings.Join(wornParts(s.worn), ","))
	}
	if l.api != "" {
		args = append(args, "-battle-id", s.battle, "-settle", l.api, "-service-token", l.serviceFile)
	}

	out := append([]Assignment(nil), s.human...)
	cmd := exec.Command(l.roomd, args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start %s: %w", l.roomd, err)
	}
	if !l.rooms.add(cmd) {
		// 收场已经开始了，这个房间没赶上：立刻收掉它，排队的人拿到 503（见 shutdown.go）。
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
		return nil, ErrShuttingDown
	}
	go func() {
		relay(fmt.Sprintf("room %d   | ", room), pipe)
		err := cmd.Wait()
		l.rooms.remove(cmd)
		logf("match    room %d closed: %s", room, exitText(err))
		_ = os.RemoveAll(dir)
	}()

	// 端口通了才把分配交出去。不靠客户端重试：一个连上来时房间还没起来的
	// 客户端，看到的是一次"连接被拒绝"，和"房间挂了"长得一模一样。
	if addrFile != "" {
		var err error
		if addr, err = awaitAddr(addrFile, cmd); err != nil {
			return nil, fmt.Errorf("room %d: %w", room, err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("room %d never opened %s", room, addr)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 探活拨的是 roomd 真听的那个地址；派给客户端的可以是另一个主机名（`-room-advertise`），端口不变。
	if l.roomAdvertise != "" {
		if _, port, err := net.SplitHostPort(addr); err == nil {
			addr = net.JoinHostPort(l.roomAdvertise, port)
		}
	}
	logf("match    room %d on %s, seats %v", room, addr, s.who)
	for i := range out {
		out[i].Addr = addr
	}
	return out, nil
}

// awaitAddr 等 roomd 把它真正在听的地址写进文件（`-addr-file`，端口是内核挑的时候才有这一步）。
// roomd 先退了也不等了：等到期限为止。
func awaitAddr(file string, cmd *exec.Cmd) (string, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(file); err == nil {
			if addr := strings.TrimSpace(string(b)); addr != "" {
				return addr, nil
			}
		} else if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return "", fmt.Errorf("never reported the address it listens on (%s)", file)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startBattle 告诉 apid 这一局开始了（`POST /v1/battle/start`，服务凭据）。`players` 是逗号隔开的
// 账号（0 = bot），`worn` 和它一一对齐（每个席位戴着的 id 用 : 连，空 = 没戴）。经 `url.Values`
// 拼，`:` 和 `,` 都转义掉，apid 那边 `Query()` 解回来还是原来的样子。
func (l *launcher) startBattle(battle, players, worn string) error {
	q := url.Values{"battle": {battle}, "players": {players}, "worn": {worn}}
	req, err := http.NewRequest(http.MethodPost, l.api+"/v1/battle/start?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Service "+hex.EncodeToString(l.service))
	resp, err := gateDo(req)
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
	if !l.dev {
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
	resp, err := gateDo(req)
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
	addrFile := flag.String("addr-file", "",
		"write the address actually listening on to this file (one line http=address) for a parent that passed :0")
	gate := flag.String("gate", "http://127.0.0.1:7900", "where gated signs tickets")
	ticketKey := flag.String("ticket-key", "", "the gate's public key file, passed on to every room")
	roomd := flag.String("roomd", "", "the roomd binary to start a room with")
	battle := flag.String("battle", "",
		"open rooms on a battle service instead of starting roomd processes: http://host:port (the control "+
			"port) or grpc://host:port (StartBattle); a comma-separated table opens each room on the battle "+
			"with the fewest open rooms and skips one that does not answer. matchd must present -service-token to it, "+
			"and the rate, wasm, rules, recordings and bot options are that service's own flags")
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
	botNoise := flag.Uint("bot-noise", 0, "shake the aim of bots in these rooms by up to this many angle steps "+
		"(1024 steps to a circle; 0 = every shot lands where the search said) — the difficulty knob; "+
		"only rooms this process starts itself (-battle gets its own -bot-noise from battled)")
	seats := flag.Int("seats", 2, "seats per match")
	hz := flag.Int("hz", 60, "simulation rate of each room")
	ticks := flag.Uint("ticks", 36000, "tick limit of each room (36000 = 10 minutes at 60 Hz)")
	fillAfter := flag.Duration("fill-after", 10*time.Second,
		"fill the empty seats with bots once the first person has waited this long (0 = never)")
	abandon := flag.Duration("abandon-after", 15*time.Second,
		"rooms hand a seat to a bot once it has been disconnected this long, or never showed up after the room opened (0 = never)")
	portBase := flag.Int("room-ports", 0,
		"the first port rooms listen on; each room takes the next. 0 (default): the kernel picks each room's port")
	roomListen := flag.String("room-listen", "127.0.0.1",
		"the address rooms (roomd) bind to. 0.0.0.0 = every interface, for clients on other machines (a phone on the Wi-Fi)")
	roomAdvertise := flag.String("room-advertise", "",
		"the host handed to clients in the assignment instead of the one rooms bind to (e.g. this machine's LAN address with -room-listen 0.0.0.0); "+
			"the port is always the one the room really listens on. Empty = hand out the bound address")
	mapSeed := flag.String("map-seed", "",
		"map seed (hex) for every room; the top byte is the map kind (0x01… = islands). Empty = the golden map; "+
			"random = a fresh map for every room, its kind picked from -map-kinds")
	mapKinds := flag.String("map-kinds", "0,1",
		"with -map-seed random: the map kinds (the seed's top byte) each room's map is picked from, comma-separated "+
			"(0 = classic, 1 = islands)")
	rules := flag.String("rules", "", "a rules and weapon settings file checked at startup and applied to every room")
	recordDir := flag.String("record-dir", "", "save completed rooms as .wrpl files in this directory")
	recordKeep := flag.Duration("record-keep", 0,
		"with -record-dir: delete .wrpl files older than this (swept at startup, then once per this interval; 0 = keep everything)")
	dev := flag.Bool("dev", false,
		"trust ?account=N from whoever queues (gated must be -dev too). Without it, "+
			"queueing needs a session and bot tickets need -service-token")
	serviceTok := flag.String("service-token", "",
		"the service credential (gated -gen-service-token): bot tickets in the account mode, "+
			"and -battle opens rooms only for a matcher that presents it")
	api := flag.String("api", "",
		"apid's address: record each battle there and have the room settle it (empty = no settlement); "+
			"also where a queueing player's rating comes from (GET /v1/profile) — close ratings pair first")
	queueURL := flag.String("queue", "",
		"redis://host:port: keep the queue in Redis so that several matchd share it (empty = in this process)")
	mmrWindow := flag.Int("mmr-window", DefaultMMR.window,
		"with -api: two queueing players whose ratings differ by at most this pair at once; wider gaps wait until the window widens "+
			"(-mmr-widen); -1 = do not ask for ratings at all (pairing in arrival order)")
	mmrWiden := flag.Int("mmr-widen", DefaultMMR.perSecond,
		"with -api: how many more rating points the pairing window allows per second the longest-waiting player has waited")
	shutdownGrace := flag.Duration("shutdown-grace", 30*time.Second,
		"on Ctrl-C / SIGTERM / POST /v1/shutdown: no new matches; wait this long for running rooms to finish, then kill them")
	flag.Parse()
	if *botNodes > uint(^uint32(0)) {
		die("-bot-nodes must fit in 32 bits")
	}
	if *botNoise > uint(^uint16(0)) {
		die("-bot-noise must fit in 16 bits")
	}
	if *ticks > uint(^uint32(0)) {
		die("-ticks must fit in 32 bits")
	}
	kinds, err := parseMapKinds(*mapKinds)
	if err != nil {
		die("-map-kinds %s: %v", *mapKinds, err)
	}
	var refs []battleRef
	if *battle != "" {
		// 速率、wasm、规则、录像目录都是那一边的启动参数：这里给了也不会被用到，
		// 安静忽略的话，一个以为设了录像目录的 matchd 会在对账时找不到录像。
		for name, v := range map[string]string{"-rules": *rules, "-record-dir": *recordDir, "-wasm": *wasm} {
			if v != "" {
				die("%s is the battle's own flag when -battle is given (see battled)", name)
			}
		}
		// 两种传输：`http://` 是控制接口的 POST（替身），`grpc://` 是 §6.5 的 `StartBattle`；
		// 逗号分开的是一个表，按负载挑。
		var addrs []string
		for _, a := range strings.Split(*battle, ",") {
			a = strings.TrimRight(strings.TrimSpace(a), "/")
			if !strings.HasPrefix(a, "http://") && !strings.HasPrefix(a, "grpc://") {
				die("-battle must start with http:// or grpc:// (got %q)", a)
			}
			addrs = append(addrs, a)
			ref := battleRef{addr: a}
			if addr, ok := strings.CutPrefix(a, "grpc://"); ok {
				// grpc.NewClient 不连：连不连得上在第一次 StartBattle 时才知道（有上限）。
				conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
				if err != nil {
					die("-battle %s: %v", a, err)
				}
				ref.rpc = battlepb.NewBattleClient(conn)
			}
			refs = append(refs, ref)
		}
		*battle = strings.Join(addrs, ",")
	} else {
		for name, v := range map[string]string{"-ticket-key": *ticketKey, "-roomd": *roomd, "-bot-seat": *botSeat} {
			if v == "" {
				die("%s is required", name)
			}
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
		botNoise: uint16(*botNoise),
		seats:    *seats, hz: *hz, ticks: *ticks, abandon: *abandon,
		mapSeed: *mapSeed, mapKinds: kinds, recordDir: *recordDir, workDir: work, battles: refs, dev: *dev}
	if l.recordDir != "" {
		logf("record  saving completed rooms to %s", l.recordDir)
		if *recordKeep > 0 {
			// 录像目录的留量：起来扫一遍，之后每个 keep 一次。删的和写的是同一台机器上的同一个目录，
			// 正在写的那一份修改时间是现在，不会被当成老的。
			go roomutil.KeepReplays(context.Background(), logf, l.recordDir, *recordKeep, *recordKeep)
		}
	}
	if len(l.battles) > 0 {
		logf("battle   opening rooms on %s", *battle)
		if len(l.battles) > 1 {
			logf("battle   %d battle services in the table; each room goes to the one with the fewest open rooms, one that does not answer is skipped",
				len(l.battles))
		}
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
	l.portBase = int64(*portBase)
	l.roomListen = *roomListen
	l.roomAdvertise = *roomAdvertise
	l.nextPort.Store(int64(*portBase))
	l.rooms = newRoomSet()
	// 凭据：账号模式要它签 bot 票；`-battle` 下连 `-dev` 也要它 —— battle 只替
	// 拿得出凭据的撮合器开房，和排队的信不信 `?account=` 无关。给了就读（`-dev` 下
	// 只有 `POST /v1/shutdown` 查它）；没给的话，`-dev` 且不带 `-battle` 才行得通。
	if *serviceTok == "" {
		if !*dev || *battle != "" {
			why := "bot tickets need it"
			if *battle != "" {
				why = "the battle opens rooms only for a matcher that presents it"
			}
			die("-service-token is required: %s", why)
		}
	} else {
		raw, err := os.ReadFile(*serviceTok)
		if err != nil {
			die("-service-token: %v", err)
		}
		if l.service, err = hex.DecodeString(strings.TrimSpace(string(raw))); err != nil {
			die("-service-token: not hex")
		}
		l.serviceFile = *serviceTok
	}
	if !*dev {
		l.api = *api
	} else {
		logf("WARNING  -dev: queueing trusts ?account=N — anyone can queue as anyone")
		if *api != "" {
			die("-api needs the account mode (no -dev): settlement pays real players")
		}
	}
	m := NewMatcher(*seats, *fillAfter, l.open)
	m.logf = logf
	if *api != "" && *mmrWindow >= 0 {
		// 有人排队就问 apid 他的等级分：撮合按分数相近优先（`pick`）；没给 -api（-dev）谁的等级分都不知道，
		// 还是先来后到；-mmr-window -1 也不问（按等级分配对整个关掉）。
		m.rating = ratingFrom(*api)
		m.mmr = mmrPolicy{window: *mmrWindow, perSecond: *mmrWiden}
	} else if *mmrWindow < 0 {
		logf("queue    ratings are off (-mmr-window %d): close ratings do not pair first", *mmrWindow)
	}
	if *queueURL != "" {
		opts, err := redis.ParseURL(*queueURL)
		if err != nil {
			die("-queue %s: %v", *queueURL, err)
		}
		rdb := redis.NewClient(opts)
		defer rdb.Close()
		if err := m.onRedis(rdb); err != nil {
			die("-queue %s: %v", *queueURL, err)
		}
		logf("queue    %s  (shared: every matchd on this Redis sees one queue)", *queueURL)
	}
	go func() {
		for range time.Tick(100 * time.Millisecond) {
			m.Tick()
		}
	}()

	// 信号和 `POST /v1/shutdown` 走同一条收场（shutdown.go）。stop() 让第二个 Ctrl-C 回到默认
	// 行为：宽限里等不及的话再按一次就直接退。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sd := &shutdown{m: m, rooms: l.rooms, grace: *shutdownGrace, token: l.service, since: time.Now(),
		started: make(chan struct{})}
	go func() {
		<-ctx.Done()
		stop()
		sd.begin("signal")
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/queue", func(w http.ResponseWriter, r *http.Request) {
		queue(w, r, m, *dev, *gate)
	})
	mux.HandleFunc("/v1/shutdown", sd.request)
	mux.HandleFunc("/v1/status", sd.status)
	mux.HandleFunc("/v1/health", sd.health)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		die("%v", err)
	}
	logf("listen   %s  seats=%d fill-after=%v abandon-after=%v", ln.Addr(), *seats, *fillAfter, *abandon)
	// 端口是内核挑的（`-listen 127.0.0.1:0`）时父进程只能从这里知道地址（它起的 roomd 是同一个办法，`-room-ports 0`）。
	if *addrFile != "" {
		if err := addrfile.Write(*addrFile, "http", ln.Addr().String()); err != nil {
			die("%v", err)
		}
	}
	srv := &http.Server{Handler: mux}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	select {
	case err := <-serveErr:
		die("%v", err) // 监听自己倒了（没被关过就是这个错）：没有它没人排得上队。
	case <-sd.started:
		// 收场开始了：接口照常答（排队 503），等开着的局收完。
		sd.drain()
		// 关 listener、等手上的请求答完；一问一答的接口不用等太久。
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		<-serveErr
		// defer 会收掉工作目录和 Redis 连接，然后进程以 0 退出。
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

// queue 是 `POST /v1/queue?account=N&sim=V`：一直等到被凑进一局。
//
// 回答是五行定长文本（`addr` / `room` / `seat` / `ticket` / `battle`），不是 JSON：
// 两个客户端（Go 的 roomcli、Rust 的 roomnet）各自要解它，而几行
// `key value` 不需要任何一边多一个解析器。`battle` 是对局号，客户端拿它向 apid 换名册
// （`GET /v1/battle/roster`）；老的撮合器不给这一行，客户端当作没有。
//
// `?sim=` 是客户端说的协议版本（OVERVIEW §16.1 "匹配按 sim_version 分桶"）：和这个宿主的不一样
// 就当场回 426，不排 —— 排到了也只会在房间门口被 `Reject(VersionSkew)`，白等一趟；客户端拿到
// 426 该去更新。不带 `?sim=` 的老客户端照旧放行，房间握手时还会查一遍。
func queue(w http.ResponseWriter, r *http.Request, m *Matcher, dev bool, gate string) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Has("sim") {
		s, err := strconv.ParseUint(r.URL.Query().Get("sim"), 10, 32)
		if err != nil {
			http.Error(w, "sim must be a non-negative integer", http.StatusBadRequest)
			return
		}
		if s != worms.SimVersion {
			logf("queue    refused: client says sim_version=%d, this host is %d", s, worms.SimVersion)
			http.Error(w, fmt.Sprintf("version skew: client %d, host %d", s, worms.SimVersion), http.StatusUpgradeRequired)
			return
		}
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
	if errors.Is(err, ErrShuttingDown) {
		logf("queue    account %d refused: %v", account, err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		// 只有共用一条队（-queue）的时候会走到这里：Redis 不答应。
		logf("queue    account %d: cannot queue: %v", account, err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if m.rating != nil {
		logf("queue    account %d waiting (mmr %d)", account, wt.mmr)
	} else {
		logf("queue    account %d waiting", account)
	}
	select {
	case res := <-wt.done:
		if res.err != nil {
			logf("queue    account %d: the room did not open: %v", account, res.err)
			http.Error(w, res.err.Error(), http.StatusServiceUnavailable)
			return
		}
		a := res.a
		fmt.Fprintf(w, "addr %s\nroom %d\nseat %d\nticket %s\nbattle %s\n",
			a.Addr, a.Room, a.Seat, hex.EncodeToString(a.Ticket), a.Battle)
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
	resp, err := gateDo(req)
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
