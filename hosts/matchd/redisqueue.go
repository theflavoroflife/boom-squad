package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// 多个 matchd 共用一条队（`-queue redis://…`）。Redis 里的键：
//
//	match-queue          有序集合：成员是账号，分是排队序号（谁先来谁在前）
//	match-queue:since    哈希：账号 → 从什么时候开始等（微秒）
//	match-queue:session  哈希：账号 → 会话（十六进制）
//	match-queue:seq      计数器：下一个排队序号
//	match-queue:room     计数器：下一个房间号（几个撮合器共用，所以不重号）
//	match-results        流：开好的局的结果；每个 matchd 各自从流里读，不消费组
//
// 排队、离队、凑一局各是一段 Lua：几个撮合器同时动手的时候，一个人只会被
// 凑进一局、一个房间号只发一次。
const (
	queueKey     = "match-queue"
	sinceKey     = "match-queue:since"
	sessionKey   = "match-queue:session"
	seqKey       = "match-queue:seq"
	roomKey      = "match-queue:room"
	resultStream = "match-results"
	resultMaxLen = 10000
	resultField  = "result"
	redisTimeout = 5 * time.Second
)

var joinScript = redis.NewScript(`
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then return 0 end
local seq = redis.call('INCR', KEYS[4])
redis.call('ZADD', KEYS[1], seq, ARGV[1])
redis.call('HSET', KEYS[2], ARGV[1], ARGV[2])
redis.call('HSET', KEYS[3], ARGV[1], ARGV[3])
return 1
`)

// takeScript 回 {}（没人能凑）或 {房间号, 账号, 开始等的微秒, 会话十六进制, …}。
var takeScript = redis.NewScript(`
local n = redis.call('ZCARD', KEYS[1])
local seats, fillAfter, now = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local take = 0
if n >= seats then
  take = seats
elseif n > 0 and fillAfter > 0 then
  local head = redis.call('ZRANGE', KEYS[1], 0, 0)
  if now - tonumber(redis.call('HGET', KEYS[2], head[1])) >= fillAfter then take = n end
end
if take == 0 then return {} end
local out = {redis.call('INCR', KEYS[4])}
local ids = redis.call('ZRANGE', KEYS[1], 0, take - 1)
for i, id in ipairs(ids) do
  out[#out + 1] = id
  out[#out + 1] = redis.call('HGET', KEYS[2], id)
  out[#out + 1] = redis.call('HGET', KEYS[3], id) or ''
end
redis.call('ZREMRANGEBYRANK', KEYS[1], 0, take - 1)
redis.call('HDEL', KEYS[2], unpack(ids))
redis.call('HDEL', KEYS[3], unpack(ids))
return out
`)

// redisLine 是 Redis 里的那条队。
type redisLine struct {
	rdb redis.UniversalClient
}

var _ line = (*redisLine)(nil)

func (l *redisLine) Join(e entry) error {
	ok, err := joinScript.Run(context.Background(), l.rdb,
		[]string{queueKey, sinceKey, sessionKey, seqKey},
		strconv.FormatUint(e.account, 10), e.since.UnixMicro(), hex.EncodeToString(e.session)).Int()
	if err != nil {
		return err
	}
	if ok == 0 {
		return ErrDuplicate
	}
	return nil
}

func (l *redisLine) Leave(account uint64) error {
	id := strconv.FormatUint(account, 10)
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	pipe := l.rdb.Pipeline()
	pipe.ZRem(ctx, queueKey, id)
	pipe.HDel(ctx, sinceKey, id)
	pipe.HDel(ctx, sessionKey, id)
	_, err := pipe.Exec(ctx)
	return err
}

func (l *redisLine) Take(seats int, fillAfter time.Duration, now time.Time) (uint64, []entry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	raw, err := takeScript.Run(ctx, l.rdb, []string{queueKey, sinceKey, sessionKey, roomKey},
		seats, fillAfter.Microseconds(), now.UnixMicro()).Result()
	if err != nil {
		return 0, nil, err
	}
	flat, _ := raw.([]interface{})
	if len(flat) == 0 {
		return 0, nil, nil
	}
	room, err := strconv.ParseUint(luaString(flat[0]), 10, 64)
	if err != nil {
		return 0, nil, err
	}
	group := make([]entry, 0, (len(flat)-1)/3)
	for i := 1; i+2 < len(flat); i += 3 {
		account, err := strconv.ParseUint(luaString(flat[i]), 10, 64)
		if err != nil {
			return 0, nil, err
		}
		since, err := strconv.ParseInt(luaString(flat[i+1]), 10, 64)
		if err != nil {
			return 0, nil, err
		}
		// 没有会话（-dev）存的是空串：回来还得是 nil，不是空的 []byte ——
		// 开房的那个看的是"有没有会话"（`Seat.Session != nil`）。
		var session []byte
		if s := luaString(flat[i+2]); s != "" {
			if session, err = hex.DecodeString(s); err != nil {
				return 0, nil, err
			}
		}
		group = append(group, entry{account: account, session: session, since: time.UnixMicro(since)})
	}
	return room, group, nil
}

// luaString 把 Lua 数组里的一格变成字符串：整数回的是 int64，字符串回的是 string。
func luaString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(v)
	}
}

// redisMailbox 把结果写进 `match-results` 流。每个 matchd 记着自己读到了哪，
// 每轮从那里往下读：所有结果每个 matchd 都看得到，各自挑出自己这里有人在等的。
// 没有确认：读漏了（结果被 MAXLEN 挤掉之前一直没读）只是让等的人等到客户端超时。
type redisMailbox struct {
	rdb  redis.UniversalClient
	last string // 读到了流的哪里
}

var _ mailbox = (*redisMailbox)(nil)

// resultMsg 是流里一条结果的正文。`Error` 非空 = 房间没开成。
type resultMsg struct {
	Account uint64 `json:"account"`
	Addr    string `json:"addr,omitempty"`
	Room    uint64 `json:"room,omitempty"`
	Seat    int    `json:"seat,omitempty"`
	Ticket  string `json:"ticket,omitempty"`
	Error   string `json:"error,omitempty"`
}

// newRedisMailbox 从流的末尾开始读：这个进程启动之前送出的结果，不是给这个进程里的人的。
func newRedisMailbox(rdb redis.UniversalClient) (*redisMailbox, error) {
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	last := "0-0"
	ids, err := rdb.XRevRangeN(ctx, resultStream, "+", "-", 1).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	if len(ids) == 1 {
		last = ids[0].ID
	}
	return &redisMailbox{rdb: rdb, last: last}, nil
}

func (b *redisMailbox) Send(account uint64, r result) error {
	m := resultMsg{Account: account}
	if r.err != nil {
		m.Error = r.err.Error()
	} else {
		m.Addr, m.Room, m.Seat, m.Ticket = r.a.Addr, r.a.Room, r.a.Seat, hex.EncodeToString(r.a.Ticket)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	return b.rdb.XAdd(ctx, &redis.XAddArgs{Stream: resultStream, MaxLen: resultMaxLen, Approx: true,
		Values: map[string]interface{}{resultField: string(body)}}).Err()
}

func (b *redisMailbox) Receive() ([]delivery, error) {
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	// Block 要显式给 -1：go-redis 的零值是 0 = 永远等下去，Tick 就卡在这里了。
	streams, err := b.rdb.XRead(ctx, &redis.XReadArgs{Streams: []string{resultStream, b.last}, Count: 100, Block: -1}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []delivery
	for _, s := range streams {
		for _, msg := range s.Messages {
			b.last = msg.ID
			raw, _ := msg.Values[resultField].(string)
			var m resultMsg
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				continue
			}
			r := result{}
			if m.Error != "" {
				r.err = errors.New(m.Error)
			} else {
				ticket, _ := hex.DecodeString(m.Ticket)
				r.a = Assignment{Addr: m.Addr, Room: m.Room, Seat: m.Seat, Ticket: ticket}
			}
			out = append(out, delivery{account: m.Account, r: r})
		}
	}
	return out, nil
}

// onRedis 让这个撮合器用 Redis 里的那条队：多个 matchd 共用一条队和一个房间号
// 计数器，别处开的局的结果经流送回这个人所在的 matchd。连不上就回错。
func (m *Matcher) onRedis(rdb redis.UniversalClient) error {
	mail, err := newRedisMailbox(rdb)
	if err != nil {
		return err
	}
	m.line, m.mail = &redisLine{rdb: rdb}, mail
	return nil
}
