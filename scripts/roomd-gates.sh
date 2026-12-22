#!/usr/bin/env bash
#
# roomd-gates.sh —— M4 的闸表。
#
# 退出码非零 = 有闸坏了。**包括那二十一条必须红的** —— 它们红不了，上面那
# 二十四条绿就不说明任何事情（§3.5 那条：一个永远通过的测试和没有测试是
# 一回事）。
#
# 跑法：
#   cargo build --release -p sim-ffi --target wasm32-unknown-unknown
#   cargo build --release -p roomnet -p bot-seat
#   ./scripts/roomd-gates.sh
#
# 环境变量：
#   WASM        sim_ffi.wasm 的路径（默认 target/wasm32-.../release/sim_ffi.wasm）
#   ROOM_CHECK  room-check 的路径（默认 target/release/room-check）
#   BOT_SEAT    bot-seat 的路径（默认 target/release/bot-seat）
#   HZ          模拟频率（默认 120 —— 见下面那段"为什么不是 60"）
#   BOT_HZ      bot 那几局的频率（默认 480 —— 见下面那段"为什么它更快"）
#
# ## 两种客户端，不是一种
#
# `roomcli` 跑 wasm 里的 sim，协议是 Go 手抄的；`room-check` 跑**原生**
# sim，协议是 Rust 手抄的。后四条闸用的是第二种 —— 12 格确定性矩阵比的
# 是离线哈希，而 `mixed` / `statebytes` 比的是一条真实 TCP 连接上的
# 原生 vs wasm。
#
# 第 17–19 条是第三种：`bot-seat`，原生 sim + Rust 协议 + 一个**自己决定
# 发什么**的客户端。前 16 条里每一条输入都来自 `sim_golden_*()` 那份剧本。
# 第 39 条也是这一种（开火前先动一步的那一局），第 41 条也是（动之前替对手
# 搜一遍回击的那一局），第 42 条也是（开火前先甩一根绳的那一局，地图是挑过的），
# 第 45 条也是（手抖 16 的那一局，`-bot-noise`），第 46 条也是（挑过的图上主动结束回合的那一局，
# `-map-seed 0xa17e0024`），第 47 条也是（绳索 + 应着都开着的那一局，`-map-seed 0xa17e0002`）。
#
# 第 20–26 条是票据（M5 第一刀）：一个 `gated -dev` 签票、房间带
# `-ticket-key` 验票。它们要 `curl`（向 gate 要票）。
#
# 第 43 条是一个从不自报哈希的席位（`roomcli -no-hash-report`）：服务端收场时
# 得把它指名道姓地说出来，而不是 `diverged=0` 地放过去。
#
# 第 27–31 条和第 40 条是撮合器（M5 第二刀）：`matchd` 排队、凑局、开房间，房间自己
# 判定掉线的席位被放弃、交给 bot。
#
# 第 32–37 条是账号（M5 第三刀）：一个 `-db` 的 gated（`GATED_DB`，默认
# memory；CI 里是一个 PostgreSQL 服务容器的连接串），身份从会话来。
#
# ## 为什么是 120 Hz 而不是 TickHz
#
# 这张表要跑十几局 1000 tick，60 Hz 下就是四分多钟的等待。120 Hz 不改变
# 任何被断言的东西：锁步的确认窗口是按 **tick** 数的，墙上时间只决定
# 一局跑多久。真正和速率有关的那个数是客户端的 `LeadTicks`，而它也是
# 按 tick 算的。
#
# 一局**不**跑成"尽可能快"（`-hz 0`）：那样服务端会在客户端连上来之前
# 就把 1000 tick 跑完，于是这张表测的是录像回放而不是联机。
#
# ## 为什么 bot 那几局更快（BOT_HZ=480）
#
# 它们不跑 golden 那 1000 tick，它们**打到有人赢**：实测一局 bot 对战是
# 6,900–6,950 tick、41 个回合。120 Hz 下那是一分钟一局。480 Hz 下是 14 秒，
# 而被量过的两个数说明这个频率没有把锁步拖垮：bot 一次搜索最多 12 ms，
# 客户端落后服务端最多 4 tick（见 `bot      lag` 那一行，它每局都打印）。

set -u

cd "$(dirname "$0")/.." || exit 2
ROOT=$(pwd)

WASM=${WASM:-$ROOT/target/wasm32-unknown-unknown/release/sim_ffi.wasm}
ROOM_CHECK=${ROOM_CHECK:-$ROOT/target/release/room-check}
BOT_SEAT=${BOT_SEAT:-$ROOT/target/release/bot-seat}
HZ=${HZ:-120}
BOT_HZ=${BOT_HZ:-480}
GOLDEN=0xfafc2545691994d2
# golden 那一局的 tick 数（`sim::golden::M0_TICKS`）。matchd 开出来的那几局拿它当
# 上限：那些局要跑到终局哈希，上限比它小的话一局就是"跑满了上限"而不是"打完了"。
M_TICKS=1000

# bot 那两局打到有人赢，所以 tick 上限只是一道保险（实测 6,900–6,950）。
# 它**不能**正好卡在实测值附近：那样一局跑得稍微久一点就不是"打完了"，
# 而是"跑满了上限"，于是 `winner=` 那条断言红在一个和 bot 无关的理由上。
BOT_TICKS=20000
# 第 19 条反过来：它要的恰恰是"按 tick 上限收场"。1,200 tick @ 120 Hz = 10 秒
# —— 够接手的那个进程起来被拒（席位 1 在 tick 162 ≈ 1.4 秒时掉线），
# 又不至于等一局打完。
OFF_TICKS=1200

# TURNS 是 golden 那一局里的回合边界数。
#
# **这个数是量出来的，不是算出来的**：golden 跑 1000 tick，而第 8 个回合
# 在那时还没结束，所以它不是"回合数"。实测的七个边界在 tick 169、245、
# 384、455、815、923、994。理由同 `golden.rs` 的 `T2`/`T3`/`T4`/`T6`/`T7`：
# 没量过的数不写进判据。
TURNS=7

# REJOIN_AT / CMP_AT 是 rejoin 那道闸的两个 tick。
#
# `CMP_AT` 必须**大于** `REJOIN_AT`，否则逐字节比发生在断线之前，而那
# 条断言和重连没有任何关系（`roomcli` 自己也会拒绝这种组合）。
REJOIN_AT=162
CMP_AT=279

if [ ! -f "$WASM" ]; then
	echo "roomd-gates: $WASM is missing" >&2
	echo "  build it with: cargo build --release -p sim-ffi --target wasm32-unknown-unknown" >&2
	exit 2
fi

# Windows 上那个产物带 `.exe`，而这张表在开发机上也要能跑。
if [ ! -x "$ROOM_CHECK" ] && [ -x "$ROOM_CHECK.exe" ]; then
	ROOM_CHECK=$ROOM_CHECK.exe
fi
if [ ! -x "$ROOM_CHECK" ]; then
	echo "roomd-gates: $ROOM_CHECK is missing" >&2
	echo "  build it with: cargo build --release -p roomnet" >&2
	exit 2
fi
if [ ! -x "$BOT_SEAT" ] && [ -x "$BOT_SEAT.exe" ]; then
	BOT_SEAT=$BOT_SEAT.exe
fi
if [ ! -x "$BOT_SEAT" ]; then
	echo "roomd-gates: $BOT_SEAT is missing" >&2
	echo "  build it with: cargo build --release -p bot-seat" >&2
	exit 2
fi

# 票据那七条用 `curl` 向 gate 要票。没有它的话那七条会各自红在一句
# "gated did not issue ..." 上，而真正的原因是这台机器缺一个工具。
if ! command -v curl >/dev/null 2>&1; then
	echo "roomd-gates: curl is missing (gates 20–26 ask gated for tickets with it)" >&2
	exit 2
fi

WORK=$(mktemp -d) || exit 2
# gated 是这张表里唯一一个跨好几局活着的进程。表半路死掉的话它不能
# 留下来占着端口 —— 下一次跑这张表的人会撞上一个"端口被占"。
GATED_PID=
MATCHD_PID=
ACCT_PID=
trap 'for p in $GATED_PID $MATCHD_PID $ACCT_PID; do kill "$p" 2>/dev/null; done; rm -rf "$WORK"' EXIT

# Windows 上要带 `.exe`：bash 跑得起一个没有扩展名的 PE 文件，Go 的
# `os/exec` 跑不起（`CreateProcess` 会自己补 `.exe`）。matchd 要 exec roomd、
# roomd 要 exec bot-seat，所以这件事从这一刀起才露出来。
EXE=
[ "$(go env GOOS)" = windows ] && EXE=.exe
ROOMD=$WORK/roomd$EXE
ROOMCLI=$WORK/roomcli$EXE
go build -o "$ROOMD" ./hosts/roomd || exit 2
go build -o "$ROOMCLI" ./hosts/roomcli || exit 2
GATED=$WORK/gated$EXE
go build -o "$GATED" ./hosts/gated || exit 2
MATCHD=$WORK/matchd$EXE
go build -o "$MATCHD" ./hosts/matchd || exit 2

# 每一局换一个端口：上一局的 listener 可能还在 TIME_WAIT 里，而一次
# "端口被占"长得和"服务端没起来"一模一样。
PORT=7830
#
# `port` 把下一个端口放进 `$P`。**不许写成 `P=$(port)`**：命令替换跑在
# 子 shell 里，`PORT` 的自增留不下来，于是每一局拿到的都是同一个端口。
# 这张表从 M4 到 M4.5 一直就是那么跑的（全部 19 局都在 7831 上），没人
# 发现，因为每个 roomd 都在下一个起来之前退出了 —— 上面那句"每一局换
# 一个端口"是一句假话。第一个跨局活着的进程（M5 的 `gated`）一来，它就
# 成了一次"端口被占"，长得和"服务端没起来"一模一样。
port() {
	PORT=$((PORT + 1))
	P=$PORT
}

# 一局最多跑多久。1000 tick @ 120 Hz ≈ 8.3 秒，所以 60 秒是"卡住了"而
# 不是"慢"。没有这一下的那天，一次死锁表现为 CI 跑满它自己的超时。
LIMIT=60
# bot 那几局长得多（实测 6,900–6,950 tick @ 480 Hz ≈ 15 秒），而且
# `bot-seat` 自己还有一道 90 秒的"什么都没发生"看门狗 —— 这个数要比
# 那道大，不然一次死锁的全部症状又回到了"CI 跑满超时"。
BOT_LIMIT=180

pass=0
fail=0
ok() { printf 'gate     %-12s %s  OK\n' "$1" "$2"; pass=$((pass + 1)); }
no() { printf 'gate     %-12s FAIL  %s\n' "$1" "$2"; fail=$((fail + 1)); }

# want 断言一段输出里有某一行。
want() { # want <gate> <file> <pattern> <说明>
	if grep -qF -- "$3" "$2"; then
		return 0
	fi
	no "$1" "$4 (no line matching: $3)"
	sed 's/^/           | /' "$2" >&2
	return 1
}

# zero / nonzero 断言退出码。
zero() { # zero <gate> <code> <说明>
	[ "$2" -eq 0 ] && return 0
	no "$1" "$3 exited $2, want 0"
	return 1
}
nonzero() { # nonzero <gate> <code> <说明>
	[ "$2" -ne 0 ] && return 0
	no "$1" "$3 exited 0, but this gate must be RED"
	return 1
}

# field 从一段输出里取最后一次出现的 `key=value` 的 value。
#
# 它存在是因为 bot 那几局**没有一个写死的期望哈希可比** —— 两个 bot 打
# 出来的局面不是 golden，而且连"同一份二进制跑两遍"都不保证同一局：
# 一个 bot 在哪个 tick 上注意到新回合取决于调度（实测两次 6943 / 6931）。
# 于是判据变成"三个进程算出的是**同一个**数"，而那个数要从服务端那一行
# 里抠出来，不是从一个常量里取。
field() { # field <file> <key>
	grep -oE "(^|[[:space:]])$2=[^[:space:]]+" "$1" | tail -1 | cut -d= -f2
}

# wait_http <gate> <url>：等一个 HTTP 服务真的在听。
#
# 不睡一个固定的 1 秒：机器一忙，服务起得比 1 秒慢，第一个请求就撞上一次
# "连接被拒绝" —— 那条红和被测的东西毫无关系（实测过一次：岛屿地图那一刀的
# 整表重跑里 match-pair 红在这上面）。roomd 不用它：房间的客户端自己会重试拨号；
# 而 curl 和排队请求不重试。curl 不带 -f：404 也说明它在听。
wait_http() {
	local i
	for i in $(seq 1 100); do
		curl -s -o /dev/null "$2/" && return 0
		sleep 0.1
	done
	no "$1" "nothing started listening on $2"
	return 1
}

echo "roomd-gates: $WASM at ${HZ} Hz"
echo "roomd-gates: $ROOM_CHECK (native client)"
echo "roomd-gates: $BOT_SEAT (bot client, ${BOT_HZ} Hz)"

# ── 1/2. imports + sizes ────────────────────────────────────────
#
# 一次调用，两条断言。`-sizes` 不开端口，所以这两条不受时序影响。

"$ROOMD" -wasm "$WASM" -sizes >"$WORK/sizes.out" 2>&1
code=$?
if zero sizes "$code" "roomd -sizes"; then
	want sizes "$WORK/sizes.out" "the mirror matches  OK" \
		"the host's protocol mirror does not match sim_*_size()" &&
		ok sizes "$(grep -c '^sizes' "$WORK/sizes.out") lines checked"
fi
want imports "$WORK/sizes.out" "no imports" \
	"sim_ffi.wasm must import nothing (§3.3)" &&
	ok imports "sim_ffi.wasm imports nothing"

# ── 3/4. 3way + turnhash ────────────────────────────────────────
#
# 同一局的两组断言：三个终局哈希都等于 `sim_golden_hash()`（3way），
# 而且两个客户端各自比过全部 TURNS 个回合边界、零不符（turnhash）。
#
# 为什么必须有 turnhash：§3.5 那条 —— 一个从不换手、谁也不掉血的场景
# 的终局哈希一样稳定。只看终局的那天，一个"从头到尾什么都没发生"的
# bug 会让 3way 全绿。

port
REPLAY=$WORK/match.wrpl
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -v \
	-expect golden -record "$REPLAY" >"$WORK/3way.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	>"$WORK/3way.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/3way.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

three=1
zero 3way "$srvcode" "roomd" || three=0
zero 3way "$c0code" "seat 0" || three=0
zero 3way "$c1code" "seat 1" || three=0
for f in srv c0 c1; do
	want 3way "$WORK/3way.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash()" || three=0
done
want 3way "$WORK/3way.srv" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || three=0
[ $three -eq 1 ] && ok 3way "server + seat 0 + seat 1 all on $GOLDEN"

turn=1
for f in c0 c1; do
	want turnhash "$WORK/3way.$f" "$TURNS turns  OK" \
		"$f did not compare $TURNS turn boundaries" || turn=0
done
seen=$(grep -c '^[0-9:.]*  turn     tick=' "$WORK/3way.srv")
if [ "$seen" -ne "$TURNS" ]; then
	no turnhash "the room broadcast $seen turn hashes, want $TURNS"
	turn=0
fi
[ $turn -eq 1 ] && ok turnhash "$TURNS boundaries, both seats agreed on every one"

# ── 5. replay ───────────────────────────────────────────────────
#
# **另一个进程、另一个 wazero 实例。** 同进程里放的话，上一局留在实例
# 里的字节可能正好补上录像里缺的东西 —— 那样这道闸证明的是"这台机器
# 现在能放它"，不是"这份录像是自足的"。

if [ -f "$REPLAY" ]; then
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$REPLAY" -expect golden \
		>"$WORK/replay.out" 2>&1
	code=$?
	if zero replay "$code" "roomcli -replay"; then
		want replay "$WORK/replay.out" "hash  $GOLDEN  OK" \
			"the recording did not replay to sim_golden_hash()" &&
			ok replay "$(stat -c %s "$REPLAY") bytes replayed in a fresh process"
	fi
else
	no replay "roomd never wrote $REPLAY"
fi

# ── 6. rejoin ───────────────────────────────────────────────────
#
# 席位 1 在 tick REJOIN_AT 掉线、重连、收快照 + 后续全部权威帧，然后在
# tick CMP_AT 上和服务端广播的那份 `State` **逐字节**比。
#
# 逐字节而不是比哈希：哈希只覆盖 `SEGMENT_BOUNDS` 圈住的字节，而这道闸
# 要问的恰恰是"有没有字节不在任何分段里"。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" \
	-expect golden -snapshot-at "$CMP_AT" >"$WORK/rejoin.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	>"$WORK/rejoin.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-rejoin-at "$REJOIN_AT" -cmp-at "$CMP_AT" >"$WORK/rejoin.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

rj=1
zero rejoin "$srvcode" "roomd" || rj=0
zero rejoin "$c0code" "seat 0" || rj=0
zero rejoin "$c1code" "seat 1" || rj=0
want rejoin "$WORK/rejoin.c1" "cmp   tick=$CMP_AT" \
	"seat 1 never compared State at tick $CMP_AT" || rj=0
want rejoin "$WORK/rejoin.c1" "bytes identical  OK" \
	"the resumed seat's State is not byte-for-byte the server's" || rj=0
want rejoin "$WORK/rejoin.c1" "hash  $GOLDEN  OK" \
	"the resumed seat did not finish on sim_golden_hash()" || rj=0
[ $rj -eq 1 ] && ok rejoin "seat 1 dropped at $REJOIN_AT, identical at $CMP_AT"

# ── 7/8. 握手级拒绝（必须红）───────────────────────────────────
#
# 这两条的形状是"坏客户端死了，**而服务端活着**"：一个把每一次坏握手
# 都变成一局崩掉的服务端，和一个什么都不检查的服务端一样坏。
#
# 所以坏客户端先跑完（它在握手上就退 2，不占席位），然后两个正常客户端
# 把这一局打完 —— 服务端那个 `OK` 就是"它活着"的证据。

handshake_red() { # handshake_red <gate> <flag> <reason>
	local gate=$1 flag=$2 reason=$3
	local p
	port
	p=$P
	"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$p" -hz "$HZ" -expect golden \
		>"$WORK/$gate.srv" 2>&1 &
	local srv=$!
	sleep 1
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$p" -seat 0 "$flag" \
		>"$WORK/$gate.bad" 2>&1
	local badcode=$?
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$p" -seat 0 \
		>"$WORK/$gate.c0" 2>&1 &
	local c0=$!
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$p" -seat 1 \
		>"$WORK/$gate.c1" 2>&1
	local c1code=$?
	wait $c0
	local c0code=$?
	wait $srv
	local srvcode=$?

	local good=1
	nonzero "$gate" "$badcode" "the bad client" || good=0
	if [ "$badcode" -ne 2 ]; then
		no "$gate" "the bad client exited $badcode, want 2 (a handshake refusal)"
		good=0
	fi
	want "$gate" "$WORK/$gate.bad" "Reject $reason" \
		"the server did not answer with Reject($reason)" || good=0
	zero "$gate" "$srvcode" "roomd (it must survive a bad handshake)" || good=0
	zero "$gate" "$c0code" "seat 0" || good=0
	zero "$gate" "$c1code" "seat 1" || good=0
	want "$gate" "$WORK/$gate.srv" "hash  $GOLDEN  OK" \
		"the match did not finish after the bad handshake" || good=0
	[ $good -eq 1 ] && ok "$gate" "Reject($reason), client exit 2, the match still ran"
}

handshake_red bad-version -bad-version VersionSkew
handshake_red bad-behavior -bad-behavior BehaviorSkew

# ── 9/10. 局中拒绝（必须红）────────────────────────────────────
#
# 这两条的形状是"被拒绝的那一帧**没有**进权威日志"：客户端退 1（它收到
# 了 Reject，而一个行为正确的客户端从来不会），而这一局仍然以
# `sim_golden_hash()` 结束。
#
# 后半句是重点。一条被拒绝的意图如果照样进了日志，这一局会以另一个
# 哈希结束 —— 而那意味着任何客户端都能靠发坏帧改变别人的对局。

inmatch_red() { # inmatch_red <gate> <flag...> <reason>
	local gate=$1 flag=$2 reason=$3
	local p
	port
	p=$P
	"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$p" -hz "$HZ" -expect golden \
		>"$WORK/$gate.srv" 2>&1 &
	local srv=$!
	sleep 1
	# shellcheck disable=SC2086
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$p" -seat 0 $flag \
		>"$WORK/$gate.c0" 2>&1 &
	local c0=$!
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$p" -seat 1 \
		>"$WORK/$gate.c1" 2>&1
	local c1code=$?
	wait $c0
	local c0code=$?
	wait $srv
	local srvcode=$?

	local good=1
	nonzero "$gate" "$c0code" "seat 0" || good=0
	if [ "$c0code" -ne 1 ]; then
		no "$gate" "seat 0 exited $c0code, want 1 (a self-checked failure)"
		good=0
	fi
	want "$gate" "$WORK/$gate.c0" "Reject $reason" \
		"the server did not answer with Reject($reason)" || good=0
	# 这一局照样打完，而且照样是 golden —— 被拒的帧不进日志。
	zero "$gate" "$srvcode" "roomd" || good=0
	zero "$gate" "$c1code" "seat 1" || good=0
	want "$gate" "$WORK/$gate.srv" "hash  $GOLDEN  OK" \
		"a rejected frame changed the match" || good=0
	want "$gate" "$WORK/$gate.c0" "hash  $GOLDEN  OK" \
		"the rejected seat's own match changed" || good=0
	[ $good -eq 1 ] && ok "$gate" "Reject($reason), exit 1, the match stayed on $GOLDEN"
}

inmatch_red stamp-tick -stamp-tick BadStamp
inmatch_red spoof-seat "-spoof-seat 1" NotYourSeat

# ── 11. drop-frame（必须红）────────────────────────────────────
#
# 客户端扔掉一条收到的权威帧 → 它的世界和服务端的分道扬镳。断言的不是
# "它失败了"，而是**失败说出了哪一段** —— §3.5b 的分段哈希就是为这一刻
# 存在的：一句"总哈希不等"只能说明散了。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	>"$WORK/drop.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 -drop-frame 1 \
	>"$WORK/drop.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/drop.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

dr=1
nonzero drop-frame "$c0code" "seat 0" || dr=0
want drop-frame "$WORK/drop.c0" "diverged segments:" \
	"the failure did not name the segments that differ (§3.5b)" || dr=0
# 服务端也必须报出来：一个只有客户端自己知道的分叉等于没人知道。
nonzero drop-frame "$srvcode" "roomd" || dr=0
want drop-frame "$WORK/drop.srv" "client hash report(s) did not match" \
	"the room did not notice the divergence" || dr=0
# 席位 1 没动过，它的那一局必须照样是 golden —— 一个客户端的分叉不许
# 传染给别人。
zero drop-frame "$c1code" "seat 1 (an untouched seat must stay green)" || dr=0
[ $dr -eq 1 ] && ok drop-frame "both sides reported the divergence, by segment name"

# ── 12. skip-intent（必须红）───────────────────────────────────
#
# 少发一条意图 → 这一局和 golden 不是同一局了，而且**三方一致地**不是。
# 所以断言的是"`-expect golden` 红了"，不是"三方对不上" —— 后者反而
# 必须仍然成立，因为锁步还在工作。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	>"$WORK/skip.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 -skip-intent 1 \
	>"$WORK/skip.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/skip.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

sk=1
nonzero skip-intent "$srvcode" "roomd" || sk=0
want skip-intent "$WORK/skip.srv" "FAIL" \
	"the room finished on sim_golden_hash() with an input missing" || sk=0
nonzero skip-intent "$c0code" "seat 0" || sk=0
nonzero skip-intent "$c1code" "seat 1" || sk=0
# 锁步仍然成立：服务端看到的分叉次数必须是 0。三方一致地跑了另一局，
# 不是三方各跑了一局。
want skip-intent "$WORK/skip.srv" "diverged=0" \
	"a missing intent must change the match, not desynchronise it" || sk=0
[ $sk -eq 1 ] && ok skip-intent "a missing intent changed the hash, lockstep held"

# ── 13. mixed ───────────────────────────────────────────────────
#
# 同一局里：服务端跑 wasm，席位 0 是 `roomcli`（wasm + Go 协议），席位 1 是
# `room-check`（**原生 sim** + Rust 协议）。
#
# 12 格确定性矩阵比的是**离线**哈希 —— 同一台机器跑完再比文件。这一条比的
# 是三个进程、两种构建方式、一条真实 TCP 连接。原生和 wasm 的浮点、布局、
# 以及两份手抄的协议，必须在同一局里收敛到同一个数。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -v -expect golden \
	>"$WORK/mixed.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	>"$WORK/mixed.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 1 \
	>"$WORK/mixed.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

mx=1
zero mixed "$srvcode" "roomd" || mx=0
zero mixed "$c0code" "seat 0 (roomcli, wasm)" || mx=0
zero mixed "$c1code" "seat 1 (room-check, native)" || mx=0
for f in srv c0 c1; do
	want mixed "$WORK/mixed.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash()" || mx=0
done
# 回合边界也要两边都比过：只看终局的那天，一局"什么都没发生"也是绿的。
for f in c0 c1; do
	want mixed "$WORK/mixed.$f" "$TURNS turns  OK" \
		"$f did not compare $TURNS turn boundaries" || mx=0
done
want mixed "$WORK/mixed.srv" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || mx=0
[ $mx -eq 1 ] && ok mixed "wasm seat 0 + native seat 1 both on $GOLDEN"

# ── 14. statebytes ──────────────────────────────────────────────
#
# 服务端在 tick CMP_AT 广播整份 `State`，原生客户端拿自己的结构体和它
# **逐字节**比。531,248 字节，一个不许不一样。
#
# 为什么它比 `mixed` 强：哈希只覆盖 `SEGMENT_BOUNDS` 圈住的字节，而这一条
# 问的是"不属于任何分段的字节也一样吗" —— 一次 `#[repr(C)]` 的填充差异、
# 一次 wasm32 和 x86-64 之间的对齐差异，最可能就藏在那里，而且不会影响
# 哈希。**这是第一条跨语言的布局闸。**

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" \
	-expect golden -snapshot-at "$CMP_AT" >"$WORK/bytes.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	>"$WORK/bytes.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 1 --cmp-at "$CMP_AT" \
	>"$WORK/bytes.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

sb=1
zero statebytes "$srvcode" "roomd" || sb=0
zero statebytes "$c0code" "seat 0" || sb=0
zero statebytes "$c1code" "seat 1 (room-check, native)" || sb=0
want statebytes "$WORK/bytes.c1" "cmp   tick=$CMP_AT" \
	"the native seat never compared State at tick $CMP_AT" || sb=0
want statebytes "$WORK/bytes.c1" "bytes identical  OK" \
	"the native State is not byte-for-byte the wasm server's" || sb=0
want statebytes "$WORK/bytes.c1" "hash  $GOLDEN  OK" \
	"the native seat did not finish on sim_golden_hash()" || sb=0
[ $sb -eq 1 ] && ok statebytes "native State == wasm State at tick $CMP_AT, byte for byte"

# ── 15. rust-drop-frame（必须红）───────────────────────────────
#
# 上面两条绿不了就不说明任何事情。原生客户端扔掉一条收到的权威帧 → 它和
# 服务端分道扬镳，而断言的不是"它失败了"，是**失败说出了哪一段**。
#
# 席位 0：golden 席位 0 的前几条输入都在 `LEAD_TICKS` 以内，所以这条路上
# 走的是 `presend` —— 第一刀里恰好悄悄错掉的那一条。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	>"$WORK/rdrop.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 0 --drop-frame 1 \
	>"$WORK/rdrop.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/rdrop.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

rd=1
nonzero rust-drop-frame "$c0code" "seat 0 (room-check)" || rd=0
want rust-drop-frame "$WORK/rdrop.c0" "diverged segments:" \
	"the failure did not name the segments that differ (§3.5b)" || rd=0
nonzero rust-drop-frame "$srvcode" "roomd" || rd=0
want rust-drop-frame "$WORK/rdrop.srv" "client hash report(s) did not match" \
	"the room did not notice the native client's divergence" || rd=0
# 没动过的那个席位必须照样绿：一个客户端的分叉不许传染给别人。
zero rust-drop-frame "$c1code" "seat 1 (an untouched seat must stay green)" || rd=0
[ $rd -eq 1 ] && ok rust-drop-frame "the native client's divergence was named, by segment"

# ── 16. rust-skip-intent（必须红）──────────────────────────────
#
# 原生客户端少发一条意图 → 这一局不是 golden 了，而且**三方一致地**不是。
# 所以断言的是"`-expect golden` 红了"**加上**"`diverged=0` 仍然成立"：
# 锁步还在工作，只是在打另一局。
#
# 同样用席位 0，理由同上一条。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	>"$WORK/rskip.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 0 --skip-intent 1 \
	>"$WORK/rskip.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/rskip.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

rs=1
nonzero rust-skip-intent "$srvcode" "roomd" || rs=0
want rust-skip-intent "$WORK/rskip.srv" "FAIL" \
	"the room finished on sim_golden_hash() with an input missing" || rs=0
nonzero rust-skip-intent "$c0code" "seat 0 (room-check)" || rs=0
nonzero rust-skip-intent "$c1code" "seat 1" || rs=0
want rust-skip-intent "$WORK/rskip.srv" "diverged=0" \
	"a missing intent must change the match, not desynchronise it" || rs=0
[ $rs -eq 1 ] && ok rust-skip-intent "a missing native intent changed the hash, lockstep held"

# ── 17. bot-fill ────────────────────────────────────────────────
#
# 两个 `bot-seat` 把一局打完。**这是这张表里第一局没有剧本的对战** ——
# 输入不来自 `sim_golden_*()`，来自两个进程各自的搜索。
#
# 于是判据不能是一个常量，而换来的四条比常量强（见 OVERVIEW §8.5）：
# 服务端那一行的 `diverged=0`（三个进程算出同一局）、`rejects=0`
# （bot 盖的 tick 够远）、`winner=` ∈ {0,1}（这一局真的在打，不是跑满
# 上限）、以及最后那份录像能在另一个进程里放回同一个哈希
# （**一局 bot 对战仍然是它那份输入日志的函数** —— 原则二的本体）。

bot_endgame() { # bot_endgame <gate> <srv-file> <client-file>...
	local gate=$1 srvf=$2
	shift 2
	local good=1 h t w f turns nodes
	h=$(field "$srvf" hash)
	t=$(field "$srvf" tick)
	w=$(field "$srvf" winner)
	want "$gate" "$srvf" "diverged=0 rejects=0" \
		"the room saw a divergence or a rejection" || good=0
	case $w in
	0 | 1) ;;
	*)
		no "$gate" "the match ended on winner=$w — nobody won, it just ran out of ticks"
		good=0
		;;
	esac
	for f in "$@"; do
		# 客户端那一行和服务端那一行**逐字符**对上 tick + hash。
		# 只比哈希的话，一个提前几百 tick 停下的客户端照样能撞上同一个数
		# 吗 —— 不能，但那条推理要我自己来保证，而这里不需要它。
		want "$gate" "$f" "tick=$t hash=$h" \
			"a bot client did not end where the server did (tick=$t hash=$h)" || good=0
		turns=$(field "$f" turns)
		nodes=$(field "$f" nodes)
		if [ "${turns:-0}" -lt 2 ] || [ "${nodes:-0}" -le 0 ]; then
			no "$gate" "a bot client reported turns=$turns nodes=$nodes — it was not playing"
			good=0
		fi
	done
	[ $good -eq 1 ]
}

port
BOT_REPLAY=$WORK/bot.wrpl
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-record "$BOT_REPLAY" >"$WORK/bot.srv" 2>&1 &
srv=$!
sleep 1
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 0 >"$WORK/bot.c0" 2>&1 &
c0=$!
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 1 >"$WORK/bot.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

bf=1
zero bot-fill "$srvcode" "roomd" || bf=0
zero bot-fill "$c0code" "seat 0 (bot)" || bf=0
zero bot-fill "$c1code" "seat 1 (bot)" || bf=0
bot_endgame bot-fill "$WORK/bot.srv" "$WORK/bot.c0" "$WORK/bot.c1" || bf=0
# 另一个进程、另一个 wazero 实例 —— 和闸 5 同一段理由。期望值是**服务端
# 自己报的那个哈希**，不是一个写死的常量：这一局没有常量。
BOT_HASH=$(field "$WORK/bot.srv" hash)
if [ -f "$BOT_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$BOT_REPLAY" \
		-expect "$BOT_HASH" >"$WORK/bot.replay" 2>&1
	code=$?
	zero bot-fill "$code" "roomcli -replay" || bf=0
	want bot-fill "$WORK/bot.replay" "hash  $BOT_HASH  OK" \
		"the recording of a bot match did not replay to the same hash" || bf=0
else
	no bot-fill "roomd never wrote $BOT_REPLAY"
	bf=0
fi
[ $bf -eq 1 ] && ok bot-fill "$(field "$WORK/bot.srv" tick) ticks, winner=$(field "$WORK/bot.srv" winner), replayed to $BOT_HASH"

# ── 18. takeover ────────────────────────────────────────────────
#
# 席位 1 在 tick REJOIN_AT 掉线**而且不回来**，一个 bot 进程接上去，
# 这一局打完。这是掉线托管的能力闸 —— 编排（谁决定交出席位、谁把 bot
# 拉起来）是 M5 的活，这里由这张表的两行 shell 扮演。
#
# `-leave-at` 而不是 shell 里 kill 一个进程：后者按墙上时间掐，而那种闸
# 会飘。掉线发生在一个**确定的 tick** 上。
#
# 最后那条重放仍然是这道闸最强的部分：**一局中途换过手的对战，仍然是
# 它那份输入日志的函数。**接手的进程没有给日志里添任何新东西 ——
# 它只是从某个 tick 起开始往里写 Intent。

port
TK_REPLAY=$WORK/tk.wrpl
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-allow-takeover -record "$TK_REPLAY" >"$WORK/tk.srv" 2>&1 &
srv=$!
sleep 1
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 0 >"$WORK/tk.c0" 2>&1 &
c0=$!
# 席位 1 的前半段：一个普通的 wasm 客户端，打到 tick REJOIN_AT 就走。
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-leave-at "$REJOIN_AT" >"$WORK/tk.c1a" 2>&1
c1acode=$?
# 后半段：一个 bot 接手这个席位。`--resume` = "我是中途进来的，等快照"。
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 1 --resume \
	>"$WORK/tk.c1b" 2>&1
c1bcode=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

tk=1
zero takeover "$srvcode" "roomd" || tk=0
zero takeover "$c0code" "seat 0 (bot)" || tk=0
zero takeover "$c1acode" "seat 1 (roomcli, the one that leaves)" || tk=0
zero takeover "$c1bcode" "seat 1 (bot, the one that takes over)" || tk=0
want takeover "$WORK/tk.c1a" "leave tick=$REJOIN_AT  OK" \
	"seat 1 did not leave at tick $REJOIN_AT" || tk=0
# `(it had 0)` 是"这个进程真的一帧都没有"：一个撒谎说自己有历史的客户端
# 会走另一条路，而那条路这一刀没有验过。
want takeover "$WORK/tk.srv" "seat 1 resumed at tick" \
	"the server never resumed seat 1" || tk=0
want takeover "$WORK/tk.srv" "(it had 0)" \
	"the taking-over client claimed to already have frames" || tk=0
want takeover "$WORK/tk.c1b" "resumed  tick=" \
	"the bot never loaded a snapshot (it would have diverged at the next boundary)" || tk=0
# 这一条是"少掉的那次检查必须被说出来"（§3.5）：从 0 开始的那份日志
# 这个进程没有，于是 `verify_replay` 不适用 —— 而把"不适用"打印成
# "通过"的收场报告，和一个没有那条检查的收场报告是一回事。
want takeover "$WORK/tk.c1b" "the from-zero replay check does not apply" \
	"the resumed client did not say which check no longer applies" || tk=0
# 不带票的托管必须**响亮地**承认它是什么：谁都能认领一个空席位。
# 第 21 条断言反过来那件事 —— 带票时这行话不许出现。
want takeover "$WORK/tk.srv" "WARNING  -allow-takeover without -ticket-key" \
	"an open takeover (no tickets) did not warn about itself" || tk=0
bot_endgame takeover "$WORK/tk.srv" "$WORK/tk.c0" "$WORK/tk.c1b" || tk=0
TK_HASH=$(field "$WORK/tk.srv" hash)
if [ -f "$TK_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$TK_REPLAY" \
		-expect "$TK_HASH" >"$WORK/tk.replay" 2>&1
	code=$?
	zero takeover "$code" "roomcli -replay" || tk=0
	want takeover "$WORK/tk.replay" "hash  $TK_HASH  OK" \
		"a match with a mid-game takeover did not replay to the same hash" || tk=0
else
	no takeover "roomd never wrote $TK_REPLAY"
	tk=0
fi
[ $tk -eq 1 ] && ok takeover "seat 1 left at $REJOIN_AT, a bot finished it, replayed to $TK_HASH"

# ── 19. takeover-off（必须红）──────────────────────────────────
#
# 同一个场景，**不带** `-allow-takeover`。形状和闸 7/8 一样是"坏客户端
# 死了，**而服务端活着**"。
#
# 它为什么必须在这里：`-allow-takeover` 默认关，而一条永远不被执行的
# 拒绝分支和一条写对了的拒绝分支在正常运行里一模一样。没有这道闸的
# 那天，把 `core/host.go` 里那个 `if !h.spec.AllowTakeover` 删掉
# （= 任何人随时可以认领任何一个空席位）不会让任何东西变红。
#
# 这一局按 tick 上限收场，不等人赢：`AllGoneGrace` 关掉的那种收场会把
# `out.Timeout` 置上，于是 `roomd` 退 1 —— 那条红就红错了原因。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -ticks "$OFF_TICKS" \
	>"$WORK/off.srv" 2>&1 &
srv=$!
sleep 1
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 0 >"$WORK/off.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-leave-at "$REJOIN_AT" >"$WORK/off.c1a" 2>&1
c1acode=$?
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 1 --resume \
	>"$WORK/off.c1b" 2>&1
c1bcode=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

off=1
nonzero takeover-off "$c1bcode" "the bot that tried to take over" || off=0
if [ "$c1bcode" -ne 2 ]; then
	no takeover-off "the taking-over bot exited $c1bcode, want 2 (a handshake refusal)"
	off=0
fi
want takeover-off "$WORK/off.c1b" "Reject NotReady" \
	"the server did not answer with Reject(NotReady)" || off=0
# 服务端活着，而且它**自己**也记下了这次拒绝。
zero takeover-off "$srvcode" "roomd (it must survive a refused takeover)" || off=0
zero takeover-off "$c1acode" "seat 1 (roomcli, the one that leaves)" || off=0
zero takeover-off "$c0code" "seat 0 (an untouched seat must stay green)" || off=0
want takeover-off "$WORK/off.srv" "diverged=0 rejects=1" \
	"the room did not record exactly one rejection" || off=0
[ $off -eq 1 ] && ok takeover-off "without -allow-takeover: Reject(NotReady), exit 2, the room ran on"

# ── 20–26. 票据（M5 第一刀）──────────────────────────────────────
#
# 一个 `gated -dev` 签票，房间带 `-ticket-key` 验票。两条绿 + 五条必须红。
#
# 绿的那两条问的是"票据这条路**不改变**任何已经被证明的东西"：带票打
# golden 那一局，哈希还是那个常量；带票托管，一局还是打得完。红的那五条
# 问的是"每一条拒绝分支都真的会被执行" —— 一条永远不被执行的拒绝分支
# 和一条写对了的拒绝分支在正常运行里一模一样（§10）。
#
# 票用 `curl` 拿：这张表扮演的是 M5 撮合器那个"向 gate 要票、把票递给
# 客户端"的角色，和第 18 条里那两行 shell 扮演托管编排是同一回事。

port
GATED_PORT=$P
"$GATED" -genkey "$WORK/gate.key" >"$WORK/genkey.out" 2>&1 ||
	no ticketed "gated -genkey failed: $(cat "$WORK/genkey.out")"
"$GATED" -dev -key "$WORK/gate.key" -listen "127.0.0.1:$GATED_PORT" \
	>"$WORK/gated.log" 2>&1 &
GATED_PID=$!
wait_http gated "http://127.0.0.1:$GATED_PORT"

# ticket <out> <account> <seat> [<更多查询参数，以 & 开头>]
ticket() {
	curl -sf -X POST \
		"http://127.0.0.1:$GATED_PORT/v1/ticket?account=$2&room=1&seat=$3${4:-}" \
		-o "$WORK/$1" || no ticket "gated did not issue $1 (account=$2 seat=$3 ${4:-})"
}
ticket t.a101.s0 101 0
ticket t.a202.s1 202 1
ticket t.a303.s1.tk 303 1 "&takeover=1"
ticket t.a303.s1 303 1
# ttl=-1：一张**已经过期**的票。gate 愿意签它是刻意的（`hosts/gated`
# 的 `issue` 那段注释）：判断过期是房间的事。
ticket t.a101.s0.exp 101 0 "&ttl=-1"
KEY_PUB=$WORK/gate.key.pub

# ── 20. ticketed ────────────────────────────────────────────────
#
# 带票的 golden 那一局。席位 0 是 `roomcli`（Go 发 `Auth`），席位 1 是
# `room-check`（Rust 发 `Auth`） —— 两份手抄的协议都要会发这一条。
# 席位 0 还在 tick REJOIN_AT 断线重连：**同一张票**要能再走一次握手，
# 因为票绑的是席位，不是连接。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	-ticket-key "$KEY_PUB" >"$WORK/tkt.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	-ticket "$WORK/t.a101.s0" -rejoin-at "$REJOIN_AT" >"$WORK/tkt.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 1 \
	--ticket "$WORK/t.a202.s1" >"$WORK/tkt.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

tg=1
zero ticketed "$srvcode" "roomd" || tg=0
zero ticketed "$c0code" "seat 0 (roomcli, with a rejoin)" || tg=0
zero ticketed "$c1code" "seat 1 (room-check)" || tg=0
for f in srv c0 c1; do
	want ticketed "$WORK/tkt.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash() with tickets on" || tg=0
done
want ticketed "$WORK/tkt.srv" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || tg=0
want ticketed "$WORK/tkt.srv" "as account 202" \
	"the room did not say who seat 1 is (the Rust client's Auth went nowhere)" || tg=0
# 101 出现两次：入座一次、重连一次。只出现一次的话，重连那次握手没带上票
# —— 而房间放它进来了。
n=$(grep -c "as account 101" "$WORK/tkt.srv")
if [ "$n" -ne 2 ]; then
	no ticketed "account 101 appears $n time(s) in the room's log, want 2 (join + rejoin)"
	tg=0
fi
[ $tg -eq 1 ] && ok ticketed "Go + Rust clients signed in, seat 0 rejoined on the same ticket, $GOLDEN"

# ── 21. ticket-takeover ─────────────────────────────────────────
#
# 第 18 条的那个场景，换成带票：席位 1 掉线，账号 303 拿着一张
# `takeover=1` 的票接手。这一条是 `-allow-takeover` 欠下的那笔账的
# 绿的一半 —— 有了身份之后托管还能用。红的一半是第 26 条。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-allow-takeover -ticket-key "$KEY_PUB" >"$WORK/ttk.srv" 2>&1 &
srv=$!
sleep 1
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 0 \
	--ticket "$WORK/t.a101.s0" >"$WORK/ttk.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-ticket "$WORK/t.a202.s1" -leave-at "$REJOIN_AT" >"$WORK/ttk.c1a" 2>&1
c1acode=$?
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 1 --resume \
	--ticket "$WORK/t.a303.s1.tk" >"$WORK/ttk.c1b" 2>&1
c1bcode=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

tt=1
zero ticket-takeover "$srvcode" "roomd" || tt=0
zero ticket-takeover "$c0code" "seat 0 (bot)" || tt=0
zero ticket-takeover "$c1acode" "seat 1 (roomcli, the one that leaves)" || tt=0
zero ticket-takeover "$c1bcode" "seat 1 (bot, account 303, the one that takes over)" || tt=0
want ticket-takeover "$WORK/ttk.srv" "(it had 0) as account 303" \
	"the room did not record account 303 taking over seat 1" || tt=0
# 带票的房间**不许**打那行警告：那行话说的是"谁都能认领空席位"，
# 而这里不再是真的。反过来第 18 条断言它**必须**打。
if grep -q "WARNING" "$WORK/ttk.srv"; then
	no ticket-takeover "the room warned about an open takeover although it checks tickets"
	tt=0
fi
bot_endgame ticket-takeover "$WORK/ttk.srv" "$WORK/ttk.c0" "$WORK/ttk.c1b" || tt=0
[ $tt -eq 1 ] && ok ticket-takeover "account 303 took over seat 1 on a takeover ticket, winner=$(field "$WORK/ttk.srv" winner)"

# ── 22–25. 坏票（必须红）────────────────────────────────────────
#
# 闸 7/8 的形状："坏客户端死了，**而服务端活着**"。四个坏客户端排队撞
# 同一个房间（每个都在握手上退 2、不占席位），然后两个好客户端把 golden
# 那一局打完。
#
# 一个房间而不是四个：每条闸自己的断言只看**自己那一种**拒绝在服务端
# 日志里出现恰好一次，所以拆掉其中一条检查只会让它自己那条闸红，不会
# 把别的闸拖下水 —— 变异验证要的就是这个。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	-ticket-key "$KEY_PUB" >"$WORK/bad.srv" 2>&1 &
srv=$!
sleep 1
bad_ticket() { # bad_ticket <gate> <roomcli args...>
	local gate=$1
	shift
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" "$@" \
		>"$WORK/$gate.bad" 2>&1
	echo $? >"$WORK/$gate.code"
}
bad_ticket no-ticket -seat 0
# 第 70 个字节在**签名**里（正文是 0..40）。翻正文的一位也会被拒，但
# 翻签名的一位才证明"签名被验了" —— 一个只看格式的房间拒不了它。
bad_ticket bad-sig -seat 0 -ticket "$WORK/t.a101.s0" -ticket-flip 70
# 一张真的、没过期的票，但它是给席位 1 的。
bad_ticket wrong-seat -seat 0 -ticket "$WORK/t.a202.s1"
bad_ticket expired -seat 0 -ticket "$WORK/t.a101.s0.exp"
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 \
	-ticket "$WORK/t.a101.s0" >"$WORK/bad.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-ticket "$WORK/t.a202.s1" >"$WORK/bad.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

for pair in no-ticket:NoTicket bad-sig:BadTicket wrong-seat:TicketScope expired:TicketExpired; do
	gate=${pair%%:*}
	reason=${pair#*:}
	good=1
	code=$(cat "$WORK/$gate.code")
	nonzero "$gate" "$code" "the bad client" || good=0
	if [ "$code" -ne 2 ]; then
		no "$gate" "the bad client exited $code, want 2 (a handshake refusal)"
		good=0
	fi
	want "$gate" "$WORK/$gate.bad" "Reject $reason" \
		"the client was not answered with Reject($reason)" || good=0
	# 服务端那一侧**恰好一次**：零次 = 这条检查没在服务端发生；两次 =
	# 流水线发的那条 `Hello` 又被拒了一遍（`seatConn.refused` 那段注释）。
	n=$(grep -c "Reject $reason to seat" "$WORK/bad.srv")
	if [ "$n" -ne 1 ]; then
		no "$gate" "the room logged Reject $reason $n time(s), want exactly 1"
		good=0
	fi
	zero "$gate" "$srvcode" "roomd (it must survive a bad ticket)" || good=0
	zero "$gate" "$c0code" "seat 0" || good=0
	zero "$gate" "$c1code" "seat 1" || good=0
	want "$gate" "$WORK/bad.srv" "hash  $GOLDEN  OK" \
		"the match did not finish after the bad tickets" || good=0
	[ $good -eq 1 ] && ok "$gate" "Reject($reason), client exit 2, the match still ran"
done

# ── 26. takeover-no-cap（必须红）────────────────────────────────
#
# 第 21 条的场景，但接手那张票**没有** `takeover=1`。房间开着
# `-allow-takeover` —— 门是开的，这张票没被允许走它。
#
# 没有这一条的那天，把 `core/host.go` 里查 `CapTakeover` 的那一行删掉
# 不会让任何东西变红：第 21 条照样绿（它的票本来就有那一位），而
# "任何一张这个席位的票都能接手"就悄悄成真了。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -ticks "$OFF_TICKS" \
	-allow-takeover -ticket-key "$KEY_PUB" >"$WORK/nocap.srv" 2>&1 &
srv=$!
sleep 1
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 0 \
	--ticket "$WORK/t.a101.s0" >"$WORK/nocap.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	-ticket "$WORK/t.a202.s1" -leave-at "$REJOIN_AT" >"$WORK/nocap.c1a" 2>&1
c1acode=$?
timeout $BOT_LIMIT "$BOT_SEAT" --addr "127.0.0.1:$P" --seat 1 --resume \
	--ticket "$WORK/t.a303.s1" >"$WORK/nocap.c1b" 2>&1
c1bcode=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

nc=1
nonzero takeover-no-cap "$c1bcode" "the bot that tried to take over" || nc=0
if [ "$c1bcode" -ne 2 ]; then
	no takeover-no-cap "the taking-over bot exited $c1bcode, want 2 (a handshake refusal)"
	nc=0
fi
want takeover-no-cap "$WORK/nocap.c1b" "Reject TicketScope" \
	"the server did not answer with Reject(TicketScope)" || nc=0
zero takeover-no-cap "$srvcode" "roomd (it must survive a refused takeover)" || nc=0
zero takeover-no-cap "$c1acode" "seat 1 (roomcli, the one that leaves)" || nc=0
zero takeover-no-cap "$c0code" "seat 0 (an untouched seat must stay green)" || nc=0
want takeover-no-cap "$WORK/nocap.srv" "diverged=0 rejects=1" \
	"the room did not record exactly one rejection" || nc=0
[ $nc -eq 1 ] && ok takeover-no-cap "-allow-takeover on, ticket without takeover=1: Reject(TicketScope), exit 2"

# ── 27–31. 撮合器（M5 第二刀）────────────────────────────────────
#
# 一个 `matchd` 排队、凑局、开房间（`exec roomd`）、向 gated 要票。
# 前 26 条里"谁坐哪里、谁来接手"都是这张表自己用 shell 演的；这几条里
# 它们是服务做的，这张表只排队。
#
# 每条闸一个 matchd：它们的参数不同（tick 上限、填 bot 的等待、放弃的
# 宽限），而一个跨闸活着的撮合器会让一条闸的队列漏进下一条。

# start_matchd <name> <matchd 参数...>：起一个 matchd，`$MATCH` = 它的地址。
# 它开的房间不用这里给端口：matchd 的默认（`-room-ports 0`）让每个 roomd 听 `:0`，
# 内核挑号、roomd 把真地址报给 matchd（2026-12-21，HANDOFF §6 第 34 条）。
start_matchd() {
	local name=$1
	shift
	port
	MATCH=http://127.0.0.1:$P
	"$MATCHD" -listen "127.0.0.1:$P" -gate "${MATCH_GATE:-http://127.0.0.1:$GATED_PORT}" \
		-ticket-key "$KEY_PUB" -roomd "$ROOMD" -wasm "$WASM" -bot-seat "$BOT_SEAT" \
		"$@" >"$WORK/$name.match" 2>&1 &
	MATCHD_PID=$!
	wait_http matchd "$MATCH"
}
stop_matchd() {
	# 等它开的房间自己收场（roomd 退出之后 matchd 会打一行 `closed`），
	# 再收掉 matchd 本身。
	local i
	for i in $(seq 1 50); do
		grep -q "closed:" "$WORK/$1.match" && break
		sleep 0.2
	done
	kill "$MATCHD_PID" 2>/dev/null
	wait "$MATCHD_PID" 2>/dev/null
	MATCHD_PID=
}

# ── 27. match-pair ──────────────────────────────────────────────
#
# 两个人排队 → 凑成一局。开局是 golden 那一局（matchd 不换种子），于是
# 判据仍然是那个常量 —— 撮合器开出来的房间和闸 3 手开的房间是同一个东西。

RECORDINGS="$WORK/match recordings"
start_matchd pair -dev -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 0 -record-dir "$RECORDINGS"
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 11 \
	>"$WORK/pair.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 12 \
	>"$WORK/pair.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
stop_matchd pair

mp=1
zero match-pair "$c0code" "account 11" || mp=0
zero match-pair "$c1code" "account 12" || mp=0
for f in c0 c1; do
	want match-pair "$WORK/pair.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash()" || mp=0
done
# 两个人进了**同一个**房间、各坐一个席位（谁先谁后不定）。
if ! grep -qE "match +room 1 on .*seats \[1[12] 1[12]\]" "$WORK/pair.match"; then
	no match-pair "matchd did not open one room for accounts 11 and 12"
	mp=0
fi
want match-pair "$WORK/pair.match" "winner=-1 diverged=0 rejects=0" \
	"the room matchd opened saw a divergence or a rejection" || mp=0
recordings=("$RECORDINGS"/*.wrpl)
PAIR_RECORD=
if [ "${#recordings[@]}" -eq 1 ] && [ -f "${recordings[0]}" ]; then
	PAIR_RECORD=${recordings[0]}
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$PAIR_RECORD" -expect golden >"$WORK/pair.replay" 2>&1
	zero match-pair "$?" "replay from the archive after stopping matchd" || mp=0
	want match-pair "$WORK/pair.replay" "hash  $GOLDEN  OK" "archived match did not replay" || mp=0
else
	no match-pair "expected one recorded match after stopping matchd"
	mp=0
fi
[ $mp -eq 1 ] && ok match-pair "accounts 11 + 12 queued, matched into one room, archived and replayed $GOLDEN"

# ── 28. match-fill ──────────────────────────────────────────────
#
# 一个人独自排队，2 秒之后对面坐进来一个 bot（开局就在，不是接手）。
# 一局打到有人赢 —— 撮合器填进来的 bot 是在打，不是在占座。

start_matchd fill -dev -hz "$BOT_HZ" -ticks "$BOT_TICKS" -fill-after 2s -abandon-after 0 \
	-bot-nodes 900
timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 21 -expect "" \
	>"$WORK/fill.c0" 2>&1
c0code=$?
stop_matchd fill

mf=1
zero match-fill "$c0code" "account 21" || mf=0
want match-fill "$WORK/fill.match" "seats [21 bot]" \
	"matchd did not fill seat 1 with a bot" || mf=0
want match-fill "$WORK/fill.match" "seat 1 joined from" \
	"the bot never sat down" || mf=0
# 这一局的预算（900）盖不住开着应着的搜索（988 + 9 × 108），所以这里验的是
# **默认值传到了**（welcome 那一行），不是应着真的搜了 —— 那是第 41 条的事。
# 2026-12-18 起前奏和应着都默认开：撮合器这里两个开关都没给，补位的 bot 也必须是
# `preludes=true reply=true`。关掉的那一半（两个 `-bot-…=false` 一路传到接手的 bot）是第 29 条。
if ! grep -Eq 'bot 1 +\| bot +welcome .*budget=900 preludes=true reply=true' "$WORK/fill.match"; then
	no match-fill "the bot that filled seat 1 did not get the default preludes and reply with the requested budget"
	mf=0
fi
want match-fill "$WORK/fill.match" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || mf=0
w=$(field "$WORK/fill.match" winner)
case $w in
0 | 1) ;;
*)
	no match-fill "the match ended on winner=$w — nobody won"
	mf=0
	;;
esac
[ $mf -eq 1 ] && ok match-fill "account 21 alone, a bot with the default preludes and reply filled seat 1, winner=$w"

# ── 29. match-takeover ──────────────────────────────────────────
#
# 两个人的一局，其中一个在 tick REJOIN_AT 走了、不回来。2 秒后**房间自己**
# 判定那个席位被放弃，用 matchd 开局时给它的那张 bot 票拉起一个 bot 接手
# —— 撮合器在开局之后一句话都没说（箭头只朝一个方向，OVERVIEW §2）。

start_matchd mtk -dev -hz "$BOT_HZ" -ticks "$BOT_TICKS" -fill-after 0 -abandon-after 2s \
	-bot-preludes=false -bot-reply=false
timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 31 -expect "" \
	>"$WORK/mtk.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 32 \
	-leave-at "$REJOIN_AT" >"$WORK/mtk.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
stop_matchd mtk

mt=1
zero match-takeover "$c0code" "account 31 (stays)" || mt=0
zero match-takeover "$c1code" "account 32 (leaves)" || mt=0
want match-takeover "$WORK/mtk.match" "abandoned at tick" \
	"the room never judged the empty seat abandoned" || mt=0
want match-takeover "$WORK/mtk.match" "(it had 0) as account 46116860184273" \
	"no bot took over the abandoned seat" || mt=0
# 被放弃的是哪个席位，以房间自己那一行为准。两个客户端是同时排队的，谁排
# 在前面不一定 —— 实测 49 局里有 2 局是 32 排到了前面、坐的是 0 号席位，而
# bot 的每一行输出带的是**它坐的那个**席位号。写死 `bot 1` 的那天，这样的一局
# 红在 "did not enable preludes" 上，而那一局里 preludes 是开着的（GitHub
# Actions 第 16 轮，2026-12-14，本机 49 局里复现 2 局）。
#
# 2026-12-18 起前奏和应着都默认开（第 28 条验的是那一半）。这一条两个都显式关掉，验的是
# **关掉也传到了**：撮合器得把两个"关"递给房间，房间再不把 `--preludes` / `--reply` 递给
# 子进程 —— 接手的那个 bot 的 welcome 那一行要是 `preludes=false reply=false`。
mtk_seat=$(sed -nE 's/^.*seat ([0-9]+) abandoned at tick [0-9]+.*/\1/p' "$WORK/mtk.match" | head -1)
if [ -n "$mtk_seat" ] && ! grep -Eq "bot $mtk_seat +\| bot +welcome .*preludes=false reply=false" "$WORK/mtk.match"; then
	no match-takeover "the bot that took over seat $mtk_seat did not get both switches passed as off"
	sed 's/^/           | /' "$WORK/mtk.match" >&2
	mt=0
fi
want match-takeover "$WORK/mtk.match" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || mt=0
w=$(field "$WORK/mtk.match" winner)
case $w in
0 | 1) ;;
*)
	no match-takeover "the match ended on winner=$w — nobody won"
	mt=0
	;;
esac
[ $mt -eq 1 ] && ok match-takeover "account 32 left at $REJOIN_AT, a bot with preludes and replies switched off took over, winner=$w"

# ── 30. match-grace ─────────────────────────────────────────────
#
# 反过来：断开约 150 ms 就回来了，而宽限是 3 秒 —— 这个席位**不许**被交出去。
# 没有这一条的那天，"回来了的人"和"走了的人"在房间眼里是一回事，而那时
# 撞上 `SeatTaken` 的是 bot。

start_matchd grace -dev -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 3s
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 41 \
	>"$WORK/grace.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 42 \
	-rejoin-at "$REJOIN_AT" >"$WORK/grace.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
# 宽限 3 秒，而这一局 1000 tick @ 120 Hz 只有 8.3 秒：判定要是错的，它会在
# 局里发生，不会被收场盖掉。
stop_matchd grace

mg=1
zero match-grace "$c0code" "account 41" || mg=0
zero match-grace "$c1code" "account 42 (rejoins)" || mg=0
for f in c0 c1; do
	want match-grace "$WORK/grace.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash()" || mg=0
done
want match-grace "$WORK/grace.match" "as account 42" \
	"the room never saw account 42" || mg=0
if [ "$(grep -c "as account 42" "$WORK/grace.match")" -ne 2 ]; then
	no match-grace "account 42 did not join and then rejoin (want 2 lines naming it)"
	mg=0
fi
if grep -q "abandoned" "$WORK/grace.match"; then
	no match-grace "a seat that came back within the grace period was handed to a bot"
	mg=0
fi
want match-grace "$WORK/grace.match" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || mg=0
[ $mg -eq 1 ] && ok match-grace "account 42 dropped at $REJOIN_AT and came back, nobody took the seat"

# ── 31. match-dup（必须红）──────────────────────────────────────
#
# 同一个账号排两次队。第二次必须被拒（`409`，客户端退 2），第一次照常 ——
# 然后第三个人来把那一局凑满打完，证明撮合器活着。
#
# 一个账号一个席位：放它排两次的话，同一个人可能坐进同一局的两个席位，
# 而 gate 会给两个席位都签票，房间没有任何理由拒绝。

start_matchd dup -dev -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 0
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 51 \
	>"$WORK/dup.c0" 2>&1 &
c0=$!
sleep 0.5
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 51 \
	>"$WORK/dup.bad" 2>&1
badcode=$?
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 52 \
	>"$WORK/dup.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
stop_matchd dup

md=1
nonzero match-dup "$badcode" "the second queue of account 51" || md=0
if [ "$badcode" -ne 2 ]; then
	no match-dup "the duplicate exited $badcode, want 2 (a refusal)"
	md=0
fi
want match-dup "$WORK/dup.bad" "queue refused: 409" \
	"matchd did not refuse the duplicate with 409" || md=0
zero match-dup "$c0code" "account 51 (the first one)" || md=0
zero match-dup "$c1code" "account 52" || md=0
want match-dup "$WORK/dup.c0" "hash  $GOLDEN  OK" \
	"the first account 51 did not finish its match" || md=0
[ $md -eq 1 ] && ok match-dup "account 51 queued twice: 409, exit 2, the first one still played"

# ── 44. match-bad-version（必须红）────────────────────────────
#
# 协议版本不对的客户端在**排队**这一步就被拒（`426`，客户端退 2），不用排到房间门口
# 才被 `Reject(VersionSkew)`（第 2 条）：它说 `?sim=4`，这个宿主是 3。
# 不带 `?sim=` 的老客户端照旧放行，房间握手时还会查一遍。

start_matchd badver -dev -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 0
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 53 -bad-version 	>"$WORK/badver.c" 2>&1
badcode=$?
stop_matchd badver

bv=1
if [ "$badcode" -ne 2 ]; then
	no match-bad-version "the client exited $badcode, want 2 (a refusal)"
	bv=0
fi
want match-bad-version "$WORK/badver.c" "queue refused: 426" 	"matchd did not refuse the wrong sim_version with 426" || bv=0
want match-bad-version "$WORK/badver.c" "version skew: client 4, host 3" 	"the refusal does not say which version is which" || bv=0
want match-bad-version "$WORK/badver.match" "refused: client says sim_version=4, this host is 3" 	"matchd's log does not name the refusal" || bv=0
if grep -qF "queued as account" "$WORK/badver.c"; then
	no match-bad-version "the client got a seat before being refused"
	bv=0
fi
[ $bv -eq 1 ] && ok match-bad-version "a client speaking sim_version 4 was refused at the queue: 426, exit 2, no room"

# ── 40. match-rules（复用这里还在运行的 dev gated）─────────────

port
printf 'weapon.0.damage = -1\n' >"$WORK/match-rules-invalid.txt"
timeout "$LIMIT" "$MATCHD" -dev -listen "127.0.0.1:$P" -ticket-key "$KEY_PUB" \
	-roomd "$ROOMD" -wasm "$WASM" -bot-seat "$BOT_SEAT" -rules "$WORK/match-rules-invalid.txt" \
	>"$WORK/match-rules-invalid.log" 2>&1
badcode=$?
mr=1
if [ "$badcode" -ne 2 ]; then
	no match-rules "invalid rules exited $badcode, want 2"
	mr=0
fi
want match-rules "$WORK/match-rules-invalid.log" "rules text: the result is out of range" \
	"invalid rules were not diagnosed by sim" || mr=0

port
timeout "$LIMIT" "$MATCHD" -dev -listen "127.0.0.1:$P" -ticket-key "$KEY_PUB" \
	-roomd "$ROOMD" -wasm "$WASM" -bot-seat "$BOT_SEAT" -record-dir "$WORK/match-rules-invalid.txt" \
	>"$WORK/match-record-invalid.log" 2>&1
badcode=$?
if [ "$badcode" -ne 2 ]; then
	no match-rules "a file used as a recording directory exited $badcode, want 2"
	mr=0
fi
want match-rules "$WORK/match-record-invalid.log" "matchd: -record-dir" \
	"the invalid recording directory was not diagnosed" || mr=0

cp content/rules-example.txt "$WORK/match rules.txt"
start_matchd match-rules -dev -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 0 \
	-rules "$WORK/match rules.txt" -record-dir "$RECORDINGS"
# 修改源文件后，已启动的 matchd 仍用校验过的原文。
printf 'fall_speed = 0\n' >"$WORK/match rules.txt"
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 61 -expect "" \
	>"$WORK/match-rules.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 62 -expect "" \
	>"$WORK/match-rules.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
stop_matchd match-rules
zero match-rules "$c0code" "account 61" || mr=0
zero match-rules "$c1code" "account 62" || mr=0
want match-rules "$WORK/match-rules.match" "diverged=0 rejects=0" "the room diverged or rejected an input" || mr=0
MRH=$(field "$WORK/match-rules.match" hash)
MRT=$(field "$WORK/match-rules.match" tick)
if [ -z "$MRH" ] || [ "$MRH" = "$GOLDEN" ]; then
	no match-rules "the room did not finish with the custom rules hash"
	mr=0
fi
for f in c0 c1; do
	want match-rules "$WORK/match-rules.$f" "tick=$MRT hash=$MRH" \
		"$f did not finish on the same tick and hash as roomd" || mr=0
done
recordings=("$RECORDINGS"/*.wrpl)
if [ "${#recordings[@]}" -eq 2 ] && [ -f "$PAIR_RECORD" ]; then
	for recording in "${recordings[@]}"; do
		[ "$recording" = "$PAIR_RECORD" ] && continue
		timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$recording" -expect "$MRH" >"$WORK/match-rules.replay" 2>&1
		zero match-rules "$?" "replay of the second archived room 1" || mr=0
		want match-rules "$WORK/match-rules.replay" "hash  $MRH  OK" "archived custom match did not replay" || mr=0
	done
else
	no match-rules "expected two distinct recordings across matchd restarts"
	mr=0
fi
[ $mr -eq 1 ] && ok match-rules "rejected invalid rules and archive path, replayed custom rules from the archive: $MRH"

# ── 32–37. 账号（M5 第三刀）──────────────────────────────────────
#
# 一个**账号模式**的 gated（`-db`：本机 memory，CI 里是 PG 服务容器 ——
# `GATED_DB`），一个不带 `-dev` 的 matchd。身份从会话来，号码由库分配。
#
# 一条绿 + 五条必须红。五条红全部用 `curl` 直接断言状态码，33 之外都不经过
# 客户端：它们验的是 gated / matchd 的门，不是哪个客户端的礼貌。

GATED_DB=${GATED_DB:-memory}
"$GATED" -gen-service-token "$WORK/svc" >/dev/null || no acct-play "gated -gen-service-token failed"
port
ACCT_GATE=http://127.0.0.1:$P
"$GATED" -db "$GATED_DB" -allow-dev-signin -service-token "$WORK/svc" -key "$WORK/gate.key" \
	-listen "127.0.0.1:$P" >"$WORK/acct.gated" 2>&1 &
ACCT_PID=$!
wait_http acct-gated "$ACCT_GATE"
echo "roomd-gates: account store = ${GATED_DB%%://*}"

# code <curl 参数...>：只要状态码。
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
# signin_session <name>：登录，打印会话的十六进制。
signin_session() {
	curl -s -X POST "$ACCT_GATE/v1/signin?platform=dev&id=$1" | sed -n 's/^session //p'
}
signin_player() {
	curl -s -X POST "$ACCT_GATE/v1/signin?platform=dev&id=$1" | sed -n 's/^player //p'
}

MATCH_GATE=$ACCT_GATE start_matchd acct -hz "$HZ" -ticks "$M_TICKS" -fill-after 0 -abandon-after 0 \
	-service-token "$WORK/svc"

# ── 32. acct-play ───────────────────────────────────────────────
#
# alice 和 bob 登录、带会话排队、打 golden。号码是**库给的**，不是谁报的；
# alice 再登录一次拿到的还是同一个号码。

timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -gate "$ACCT_GATE" -signin alice -match "$MATCH" \
	>"$WORK/acct.a" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -gate "$ACCT_GATE" -signin bob -match "$MATCH" \
	>"$WORK/acct.b" 2>&1
c1code=$?
wait $c0
c0code=$?

ap=1
zero acct-play "$c0code" "alice" || ap=0
zero acct-play "$c1code" "bob" || ap=0
for f in a b; do
	want acct-play "$WORK/acct.$f" "hash  $GOLDEN  OK" \
		"$f did not finish on sim_golden_hash()" || ap=0
done
ALICE=$(sed -n 's/^client   signed in as "alice": player //p' "$WORK/acct.a")
BOB=$(sed -n 's/^client   signed in as "bob": player //p' "$WORK/acct.b")
if [ -z "$ALICE" ] || [ -z "$BOB" ] || [ "$ALICE" = "$BOB" ]; then
	no acct-play "alice and bob did not get two different players (alice=$ALICE bob=$BOB)"
	ap=0
fi
want acct-play "$WORK/acct.match" "as account $ALICE" \
	"the room never saw alice's player id" || ap=0
again=$(signin_player alice)
if [ "$again" != "$ALICE" ]; then
	no acct-play "alice signed in again as player $again, the first time she was $ALICE"
	ap=0
fi
want acct-play "$WORK/acct.gated" "ticket   session account=$ALICE" \
	"alice's ticket was not signed from her session" || ap=0
[ $ap -eq 1 ] && ok acct-play "alice=$ALICE bob=$BOB (store: ${GATED_DB%%://*}), signed in, matched, $GOLDEN"

# ── 33. acct-spoof（必须红）─────────────────────────────────────
#
# 不带 `-dev` 的 matchd 收到 `?account=12`：401，客户端退 2。安静忽略的话，
# 一个以为自己在报号码的客户端会被当成另一个人。

timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -match "$MATCH" -account 12 >"$WORK/acct.spoof" 2>&1
sc=$?
as=1
if [ "$sc" -ne 2 ]; then
	no acct-spoof "a client naming its own account exited $sc, want 2 (refused)"
	as=0
fi
want acct-spoof "$WORK/acct.spoof" "queue refused: 401" \
	"matchd did not refuse ?account= with 401" || as=0
[ $as -eq 1 ] && ok acct-spoof "?account=12 at a non-dev matchd: 401, exit 2"

stop_matchd acct

# ── 34–37. gated 的门（必须红）────────────────────────────────────

ALICE_S=$(signin_session alice)
BOT_ACCOUNT=$((1 << 62))
SVC=$(cat "$WORK/svc")

expect_code() { # expect_code <gate> <want> <说明> <curl 参数...>
	local gate=$1 want_code=$2 what=$3
	shift 3
	local got
	got=$(code "$@")
	if [ "$got" = "$want_code" ]; then
		ok "$gate" "$what: $got"
	else
		no "$gate" "$what: got $got, want $want_code"
	fi
}

# 一个随机的会话 —— 64 个十六进制字符，格式完全对，只是不存在。
FORGED=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
expect_code acct-forged 401 "a made-up session" \
	-H "Authorization: Session $FORGED" "$ACCT_GATE/v1/whoami"
# 会话签票不收 account：账号只能来自会话。
expect_code acct-other 400 "alice's session asking for bob's ticket" \
	-X POST -H "Authorization: Session $ALICE_S" "$ACCT_GATE/v1/ticket?account=$BOB&room=1&seat=0"
# 服务凭据只能签 bot 区间。
expect_code acct-service-human 403 "the service credential signing a person" \
	-X POST -H "Authorization: Service $SVC" "$ACCT_GATE/v1/ticket?account=$ALICE&room=1&seat=0"
# 一个**伪造的**服务凭据，不是没有凭据：没有 Authorization 头的请求在走到
# 凭据比对之前就被拒了，于是把比对那一行删掉这条闸照样绿 —— 写这张表的时候
# 它一开始就是那么写的，变异验证之前被发现。
expect_code acct-no-service 401 "a bot ticket with a forged service credential" \
	-X POST -H "Authorization: Service $FORGED" "$ACCT_GATE/v1/ticket?account=$BOT_ACCOUNT&room=1&seat=0"

kill "$ACCT_PID" 2>/dev/null
wait "$ACCT_PID" 2>/dev/null
ACCT_PID=

# ── 38. custom-rules ────────────────────────────────────────────
#
# 内容（武器表 + 规则表）是开局契约的一部分：服务端用 `-rules` 换了两张表的数值，
# 客户端从 `Welcome` 里拿到**同一份字节**装进去。席位 0 是 roomcli（wasm），
# 席位 1 是 room-check（原生）—— 两种构建、两份手抄的协议，都要装对。
#
# 判据：三方终局哈希一致、`diverged=0 rejects=0`，而且那个哈希**不是** golden
# 再检查录像里的火箭伤害确实是示例文件的 24。
# 只看"没分叉"的话，一个把规则悄悄丢掉、三方都用默认值的实现照样绿。

port
RULES_INPUT=$WORK/custom-rules.txt
RULES_REPLAY=$WORK/custom-rules.wrpl
cp content/rules-example.txt "$RULES_INPUT"
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -rules "$RULES_INPUT" -record "$RULES_REPLAY" \
	>"$WORK/rules.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 -expect "" \
	>"$WORK/rules.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOM_CHECK" --addr "127.0.0.1:$P" --seat 1 --expect "" \
	>"$WORK/rules.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

cr=1
zero custom-rules "$srvcode" "roomd" || cr=0
zero custom-rules "$c0code" "seat 0 (roomcli, wasm)" || cr=0
zero custom-rules "$c1code" "seat 1 (room-check, native)" || cr=0
want custom-rules "$WORK/rules.srv" "custom-rules.txt applied" \
	"roomd did not apply the rules file" || cr=0
want custom-rules "$WORK/rules.srv" "diverged=0 rejects=0" \
	"the room saw a divergence or a rejection" || cr=0
RH=$(field "$WORK/rules.srv" hash)
RT=$(field "$WORK/rules.srv" tick)
for f in c0 c1; do
	want custom-rules "$WORK/rules.$f" "tick=$RT hash=$RH" \
		"$f did not end where the server did (tick=$RT hash=$RH)" || cr=0
done
if [ "$RH" = "$GOLDEN" ]; then
	no custom-rules "the match ended on the golden hash — the rules file changed nothing"
	cr=0
fi
if [ -n "$MRH" ] && [ "$MRH" != "$RH" ]; then
	no custom-rules "direct roomd and matchd-launched roomd disagreed: $RH vs $MRH"
	cr=0
fi
rm -f "$RULES_INPUT"
if [ "$cr" -eq 1 ]; then
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$RULES_REPLAY" -expect "$RH" >"$WORK/rules.replay" 2>&1
	zero custom-rules "$?" "roomcli -replay without the source rules file" || cr=0
	want custom-rules "$WORK/rules.replay" "hash  $RH  OK" "custom-content replay disagreed" || cr=0
	# V2 文件的最后 320 字节是 Content，火箭槽的伤害位于偏移 8，
	# 用两个独立字节检查小端布局。
	damage_bytes=$(tail -c 320 "$RULES_REPLAY" | od -An -j 8 -N 2 -t u1 | xargs)
	if [ "$damage_bytes" != "24 0" ]; then
		no custom-rules "the archived rocket damage is not the configured 24 (bytes: $damage_bytes)"
		cr=0
	fi
	head -c 128 "$RULES_REPLAY" >"$WORK/rules-truncated.wrpl"
	timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$WORK/rules-truncated.wrpl" \
		>"$WORK/rules-truncated.log" 2>&1
	nonzero custom-rules "$?" "replaying a version 2 header with no content" || cr=0
	want custom-rules "$WORK/rules-truncated.log" "replay content block" \
		"the missing content block was not diagnosed" || cr=0
fi
[ $cr -eq 1 ] && ok custom-rules "Welcome and standalone replay used the configured rules and rocket damage, all on $RH"

# ── 39. bot-move ────────────────────────────────────────────────
#
# 两个**默认配置**的托管 bot 把一局打完（2026-12-18 起前奏和应着都默认开：`roomd` 这里
# 什么开关都没给）。下面的非空性"每个 bot 至少动过一次"同时验的是默认值真的到了子进程
# —— 一个只站着打的 bot 会在 "never moved before firing" 上红。开火前先跳 / 先走的那几帧也要提前
# `LEAD_TICKS` 盖戳，走路"松开"的那一帧盖在更远的 tick 上，而且**一个回合
# 只动一次** —— 落稳之后那一次搜索不许再想"跳一下更好"（那会一直跳到回合
# 超时，这一局就没有赢家）。这一条验的是联机那一侧：`crates/bot` 的闸里没有
# 一个 socket，盖戳和等待都只在这儿发生。
#
# 判据 = 第 17 条的四条，加一条非空性：**每个 bot 至少动过一次**。没有它，
# 两个从没想过要动的 bot 照样全绿，而这一条就什么都没验。
#
# 那一条会不会碰巧红（这一局正好没有值得先动的回合）？实测连打 12 局
# （2026-12-10，本机 release）：每一局每个 bot 都是 2 次（7–8 次决策里）。
# 同一天把位置价值的默认值改成 0（得分只剩伤害差）之后又连打 12 局：还是 2 次。

port
MV_REPLAY=$WORK/mv.wrpl
ticket mv.t0 501 0
ticket mv.t1 502 1
ticket rp.t0 511 0
ticket rp.t1 512 1
ticket ro.t0 521 0
ticket ro.t1 522 1
# Tickets are signed. Stop the gate and wait for Windows to release its executable.
kill "$GATED_PID" 2>/dev/null
wait "$GATED_PID" 2>/dev/null
GATED_PID=
mt0=$WORK/mv.t0
mt1=$WORK/mv.t1
if [ "$EXE" = .exe ]; then
	mt0=$(cygpath -m "$mt0")
	mt1=$(cygpath -m "$mt1")
fi
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-record "$MV_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" \
	-fill 0,1 -bot "0=$mt0" -bot "1=$mt1" >"$WORK/mv.srv" 2>&1
srvcode=$?

mv=1
zero bot-move "$srvcode" "roomd" || mv=0
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/mv.srv" >"$WORK/mv.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/mv.srv"; then
		no bot-move "seat $seat did not report a clean exit"
		mv=0
	fi
done
bot_endgame bot-move "$WORK/mv.srv" "$WORK/mv.c0" "$WORK/mv.c1" || mv=0
# 保留两边的最大决策耗时和锁步落后量，供 runner 与本机对照。
# `bot      preludes N of M decisions` 那一行里的 N。
moved=
for f in c0 c1; do
	if ! awk -v seat="$f" '
		$1 == "bot" && $2 == "think" { think = $0 }
		$1 == "bot" && $2 == "lag" { lag = $0 }
		END {
			if (!think || !lag) exit 1
			printf "         bot-move %s  %s\n         bot-move %s  %s\n", seat, think, seat, lag
		}
	' "$WORK/mv.$f"; then
		no bot-move "$f did not report think and lag metrics"
		mv=0
	fi
	n=$(grep -oE 'preludes [0-9]+' "$WORK/mv.$f" | tail -1 | cut -d' ' -f2)
	if [ "${n:-0}" -ge 1 ]; then
		moved="$moved $f=$n"
	else
		no bot-move "$f never moved before firing — the prelude path was not exercised"
		mv=0
	fi
done
MV_HASH=$(field "$WORK/mv.srv" hash)
if [ -f "$MV_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$MV_REPLAY" \
		-expect "$MV_HASH" >"$WORK/mv.replay" 2>&1
	code=$?
	zero bot-move "$code" "roomcli -replay" || mv=0
	want bot-move "$WORK/mv.replay" "hash  $MV_HASH  OK" \
		"the recording of a match with preludes did not replay to the same hash" || mv=0
else
	no bot-move "roomd never wrote $MV_REPLAY"
	mv=0
fi
[ $mv -eq 1 ] && ok bot-move "$(field "$WORK/mv.srv" tick) ticks, winner=$(field "$WORK/mv.srv" winner), replayed to $MV_HASH, moved$moved"

# ── 41. bot-reply ───────────────────────────────────────────────
#
# 两个 `bot-seat --preludes --reply` 把一局打完：动之前替对手搜一遍回击的那一局。
# 应着让一次决策从 988 次推演涨到平均约 2,200 次，而想的时间是从提前量里扣的 ——
# 这一条看的就是它在 480 Hz 下仍然盖得出够远的戳（`diverged=0 rejects=0`）、
# 这一局仍然有人赢、录像在另一个进程里放得回来。
#
# 非空性：每个 bot 的 `replies N of M decisions` 里 N ≥ 1 —— 一次回击都没搜的话，
# 要么开关没传到，要么预算不够。括号里的 K（回击大于 0 的次数）只打印、不断言：
# 试跑里 6 次回击只有 2 次大于 0，对手一局都打不着的那些局会让它自然为 0，
# 而"算过回击之后改主意"本身是 `crates/bot` 里那条手搭场景的闸验的。
#
# 票（`rp.t0` / `rp.t1`）是在上一条关掉 gated 之前签的。

port
RP_REPLAY=$WORK/rp.wrpl
rpt0=$WORK/rp.t0
rpt1=$WORK/rp.t1
if [ "$EXE" = .exe ]; then
	rpt0=$(cygpath -m "$rpt0")
	rpt1=$(cygpath -m "$rpt1")
fi
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-record "$RP_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" -bot-preludes -bot-reply \
	-fill 0,1 -bot "0=$rpt0" -bot "1=$rpt1" >"$WORK/rp.srv" 2>&1
srvcode=$?

rp=1
zero bot-reply "$srvcode" "roomd" || rp=0
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/rp.srv" >"$WORK/rp.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/rp.srv"; then
		no bot-reply "seat $seat did not report a clean exit"
		rp=0
	fi
	if ! grep -Eq '^bot +welcome .*preludes=true reply=true' "$WORK/rp.c$seat"; then
		no bot-reply "seat $seat did not start with the opponent's answer switched on"
		rp=0
	fi
done
bot_endgame bot-reply "$WORK/rp.srv" "$WORK/rp.c0" "$WORK/rp.c1" || rp=0
# 和第 39 条一样保留两边的最大决策耗时和锁步落后量。
answered=
for f in c0 c1; do
	if ! awk -v seat="$f" '
		$1 == "bot" && $2 == "think" { think = $0 }
		$1 == "bot" && $2 == "lag" { lag = $0 }
		END {
			if (!think || !lag) exit 1
			printf "         bot-reply %s  %s\n         bot-reply %s  %s\n", seat, think, seat, lag
		}
	' "$WORK/rp.$f"; then
		no bot-reply "$f did not report think and lag metrics"
		rp=0
	fi
	n=$(grep -oE 'replies [0-9]+' "$WORK/rp.$f" | tail -1 | cut -d' ' -f2)
	k=$(grep -oE '\([0-9]+ with a threat\)' "$WORK/rp.$f" | tail -1 | tr -dc '0-9')
	if [ "${n:-0}" -ge 1 ]; then
		answered="$answered $f=$n/$k"
	else
		no bot-reply "$f searched ${n:-0} answers — the reply path was not exercised"
		rp=0
	fi
done
RP_HASH=$(field "$WORK/rp.srv" hash)
if [ -f "$RP_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$RP_REPLAY" \
		-expect "$RP_HASH" >"$WORK/rp.replay" 2>&1
	code=$?
	zero bot-reply "$code" "roomcli -replay" || rp=0
	want bot-reply "$WORK/rp.replay" "hash  $RP_HASH  OK" \
		"the recording of a match with replies did not replay to the same hash" || rp=0
else
	no bot-reply "roomd never wrote $RP_REPLAY"
	rp=0
fi
[ $rp -eq 1 ] && ok bot-reply "$(field "$WORK/rp.srv" tick) ticks, winner=$(field "$WORK/rp.srv" winner), replayed to $RP_HASH, answered$answered"

# ── 42. bot-rope ─────────────────────────────────────────────────
#
# 两个 `bot-seat --preludes --rope` 把一局打完，而且**这一局里真的甩了绳**。
#
# 绳索的前奏和跳、走不是一回事：三帧盖在同一个 tick 上（选绳索、瞄准、开火），
# 之后虫子要被拉最多 80 个 tick（荡 + 松手的牌最晚到第 88 个 tick 才松手）才落稳，
# 开火那一次决策才轮得到 —— 两次发送各要一份提前量，装不下的那些决策干脆不搜绳
# （`bot-seat` 的 `ROPE_TRAVEL_TICKS`）。
# 这一段只在联机那一侧发生：`crates/bot` 的闸里没有时钟，也没有 socket。
#
# 数的是"选了绳索的决策"（`ropes N of M decisions`），不是"钩住了"：钩子钩没钩住
# 是服务端的事件，客户端只收到哈希。"钩住了、虫子被拉出坑、再打到人"是
# `crates/bot/tests/bot.rs` 里手搭的深坑场景那条闸验的。
#
# 地图是挑过的（`-map-seed 0xa17e0003`，经典图的第 3 张）。不挑的话这一条的非空性
# 时红时绿：随机地图上绳索很少被选中 —— 同一个 bot 在经典图前 64 张的开局上，
# 第一步就是绳索的只有 3 张（第 2、3、47 张）。这一张上先手的 bot 朝上甩一根绳
# 再打是 200 分（满伤害），站着打不到这个数。换了搜索、武器表或者评分之后这张图
# 可能不再甩绳 —— 那时这条会红在 "never chose a rope" 上，该做的是重新挑图
# （`scripts/pick-map.sh rope`），不是把非空性拿掉。
#
# 非空性只对席位 0（先手）断言：它的第一步是开局局面的函数，和两个进程的快慢
# 无关。席位 1 的次数只打印。
#
# 2026-12-18 起应着默认跟着前奏走，但这一条**显式关掉它**（`-bot-reply=false`，welcome 那
# 一行验的就是 `reply=false`）：开着应着时先手在这一张上不再甩绳 —— 实测（2026-12-18，
# 本机）两个 bot 都 `reply=true` 的那一局席位 0 一次绳都没选，红在 "never chose a rope" 上。
# 这是对的行为：绳索把虫子拉到一个没遮挡的地方，算上对手的回击之后它赢不了站着打。
# 这一条要的是绳索那一条路被走到，所以关掉应着，而不是把非空性拿掉。同一局里一次决策
# 最长 116 ms、想完落后 53 tick（提前量是 60 tick；只开绳索是 68 ms、29 tick）。
# 绳索 + 应着这个组合联机里没有闸（离线在默认网格上量过：126 : 130、128 : 128，在噪声里，
# 见 BOT-POSITION.md「换到默认配置的网格，并和应着一起开」）。
#
# 票（`ro.t0` / `ro.t1`）是在第 39 条关掉 gated 之前签的。

port
RO_REPLAY=$WORK/ro.wrpl
rot0=$WORK/ro.t0
rot1=$WORK/ro.t1
if [ "$EXE" = .exe ]; then
	rot0=$(cygpath -m "$rot0")
	rot1=$(cygpath -m "$rot1")
fi
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-map-seed 0xa17e0003 -record "$RO_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" \
	-bot-preludes -bot-rope -bot-reply=false -fill 0,1 -bot "0=$rot0" -bot "1=$rot1" >"$WORK/ro.srv" 2>&1
srvcode=$?

ro=1
zero bot-rope "$srvcode" "roomd" || ro=0
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/ro.srv" >"$WORK/ro.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/ro.srv"; then
		no bot-rope "seat $seat did not report a clean exit"
		ro=0
	fi
	if ! grep -Eq '^bot +welcome .*preludes=true reply=false rope=true' "$WORK/ro.c$seat"; then
		no bot-rope "seat $seat did not start with the rope layer on and the reply switched off"
		ro=0
	fi
done
bot_endgame bot-rope "$WORK/ro.srv" "$WORK/ro.c0" "$WORK/ro.c1" || ro=0
# 和第 39 条一样保留两边的最大决策耗时和锁步落后量。
roped=
for f in c0 c1; do
	if ! awk -v seat="$f" '
		$1 == "bot" && $2 == "think" { think = $0 }
		$1 == "bot" && $2 == "lag" { lag = $0 }
		END {
			if (!think || !lag) exit 1
			printf "         bot-rope %s  %s\n         bot-rope %s  %s\n", seat, think, seat, lag
		}
	' "$WORK/ro.$f"; then
		no bot-rope "$f did not report think and lag metrics"
		ro=0
	fi
	n=$(grep -oE 'ropes +[0-9]+' "$WORK/ro.$f" | tail -1 | tr -dc '0-9')
	roped="$roped $f=${n:-0}"
	if [ "$f" = c0 ] && [ "${n:-0}" -lt 1 ]; then
		no bot-rope "$f never chose a rope — the rope path was not exercised"
		ro=0
	fi
done
RO_HASH=$(field "$WORK/ro.srv" hash)
if [ -f "$RO_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$RO_REPLAY" \
		-expect "$RO_HASH" >"$WORK/ro.replay" 2>&1
	code=$?
	zero bot-rope "$code" "roomcli -replay" || ro=0
	want bot-rope "$WORK/ro.replay" "hash  $RO_HASH  OK" \
		"the recording of a match with a rope did not replay to the same hash" || ro=0
else
	no bot-rope "roomd never wrote $RO_REPLAY"
	ro=0
fi
[ $ro -eq 1 ] && ok bot-rope "$(field "$WORK/ro.srv" tick) ticks, winner=$(field "$WORK/ro.srv" winner), replayed to $RO_HASH, ropes$roped"

# ── 45. bot-noise ─────────────────────────────────────────────────
#
# 两个 `bot-seat --noise 16` 把一局打完，而且**这一局里真的抖过**。
#
# `-bot-noise 16` 是难度旋钮：托管 bot 出炮那一步的角度和力度各被挪一个
# ±16 步的随机量（一圈 1024 步）。离线量过（2026-12-21，`bot-match --foe-noise`，
# 经典图 128 局）：手稳的 bot 对抖 8 的赢 91%，对抖 16 的赢 98%，对抖 32 以上
# 的 128 : 0 —— 它值多少见 README 的 bot 一节。噪声是**局面的函数**（种子取自
# `State.rng` 的副本，不推进它），所以同一个局面永远抖出同一炮：录像必须照旧
# 在另一个进程里放回同一个哈希，这是本条最重要的一条。
#
# 三件事分开验：开关传到了（两个席位的 `welcome` 那一行写着 `noise=16`）、
# 它真的动了炮（每个席位 `shaken N of M decisions` 里 N ≥ 1，而且这一局的哈希
# 不等于第 41 条那一局 —— 那一局的旗子和这一条只差一个 `-bot-noise`，票也是
# 同一批）、录像还是录像（`roomcli -replay` 放回 `$BN_HASH`）。
#
# 票（`ro.t0` / `ro.t1`）是在第 39 条关掉 gated 之前签的，第 42 条已经转成了
# Windows 上的路径（`$rot0` / `$rot1`）。

port
BN_REPLAY=$WORK/bn.wrpl
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-record "$BN_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" -bot-preludes -bot-reply \
	-bot-noise 16 -fill 0,1 -bot "0=$rot0" -bot "1=$rot1" >"$WORK/bn.srv" 2>&1
srvcode=$?

bn=1
zero bot-noise "$srvcode" "roomd" || bn=0
shook=
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/bn.srv" >"$WORK/bn.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/bn.srv"; then
		no bot-noise "seat $seat did not report a clean exit"
		bn=0
	fi
	if ! grep -Eq '^bot +welcome .*noise=16$' "$WORK/bn.c$seat"; then
		no bot-noise "seat $seat did not start with --noise 16"
		bn=0
	fi
	n=$(grep -oE '^bot +shaken +[0-9]+' "$WORK/bn.c$seat" | tail -1 | tr -dc '0-9')
	shook="$shook c$seat=$(grep -oE '^bot +shaken +[0-9]+ of [0-9]+' "$WORK/bn.c$seat" | sed -E 's/^bot +shaken +//')"
	if [ "${n:-0}" -lt 1 ]; then
		no bot-noise "seat $seat never shook a shot — the noise was not applied"
		bn=0
	fi
done
bot_endgame bot-noise "$WORK/bn.srv" "$WORK/bn.c0" "$WORK/bn.c1" || bn=0
BN_HASH=$(field "$WORK/bn.srv" hash)
if [ -z "$BN_HASH" ]; then
	no bot-noise "roomd did not print a final hash"
	bn=0
elif [ "$BN_HASH" = "$RP_HASH" ]; then
	no bot-noise "the shaken match ($BN_HASH) is the same game as gate 41's steady one — the noise changed nothing"
	bn=0
fi
if [ -f "$BN_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$BN_REPLAY" \
		-expect "$BN_HASH" >"$WORK/bn.replay" 2>&1
	code=$?
	zero bot-noise "$code" "roomcli -replay" || bn=0
	want bot-noise "$WORK/bn.replay" "hash  $BN_HASH  OK" \
		"the recording of a shaken match did not replay to the same hash" || bn=0
else
	no bot-noise "roomd never wrote $BN_REPLAY"
	bn=0
fi
[ $bn -eq 1 ] && ok bot-noise "$(field "$WORK/bn.srv" tick) ticks, winner=$(field "$WORK/bn.srv" winner), shaken$shook, $BN_HASH ≠ steady $RP_HASH, replayed OK"

# ── 46. bot-pass ─────────────────────────────────────────────────
#
# 两个默认的 bot 在一张**挑过的图**上把一局打完，而且**这一局里真的有人主动结束了回合**。
#
# "动完之后发现没有炮值得开，就结束回合"（`driver::Outcome::passes`，深坑那条闸的
# 变异 M9 红）只在离线量具里见过 —— 随机地图上 bot 站到那种位置的次数很少，第 39 / 41 /
# 42 / 45 条那几局的 `passes` 都是 0。这张图（`-map-seed 0xa17e0024`）是 `bot-match
# --foe-preludes on --seeds 64` 里数出来的：默认对默认、两边换边各 1 次 pass（2026-12-22，
# 13 个回合、11,3xx 次推演），是五张里回合数居中的一张。图不触发了就 `scripts/pick-map.sh pass` 重挑。
#
# 三件事分开验：两个席位 `passes` 合计 ≥ 1（哪一侧都行 —— 换边后是同一只虫子站在
# 同一个坑里）、这一局和第 41 条不是同一局（`-map-seed` 换了图，哈希必然不同）、
# 录像还是录像。票和前几条一样是第 39 条关掉 gated 之前签的那一批。

port
BP_REPLAY=$WORK/bp.wrpl
if [ "$EXE" = .exe ]; then
	bpt0=$(cygpath -m "$WORK/ro.t0")
	bpt1=$(cygpath -m "$WORK/ro.t1")
else
	bpt0=$WORK/ro.t0
	bpt1=$WORK/ro.t1
fi
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-map-seed 0xa17e0024 -record "$BP_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" -bot-preludes -bot-reply \
	-fill 0,1 -bot "0=$bpt0" -bot "1=$bpt1" >"$WORK/bp.srv" 2>&1
srvcode=$?

bp=1
zero bot-pass "$srvcode" "roomd" || bp=0
passed=0
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/bp.srv" >"$WORK/bp.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/bp.srv"; then
		no bot-pass "seat $seat did not report a clean exit"
		bp=0
	fi
	n=$(grep -oE '^bot +passes +[0-9]+' "$WORK/bp.c$seat" | tail -1 | tr -dc '0-9')
	passed=$((passed + ${n:-0}))
done
bot_endgame bot-pass "$WORK/bp.srv" "$WORK/bp.c0" "$WORK/bp.c1" || bp=0
if [ "$passed" -lt 1 ]; then
	no bot-pass "neither seat passed a turn — the map no longer puts a worm where nothing is worth firing"
	bp=0
fi
BP_HASH=$(field "$WORK/bp.srv" hash)
if [ -z "$BP_HASH" ]; then
	no bot-pass "roomd did not print a final hash"
	bp=0
elif [ "$BP_HASH" = "$RP_HASH" ]; then
	no bot-pass "the picked map ($BP_HASH) played the same game as gate 41's golden map"
	bp=0
fi
if [ -f "$BP_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$BP_REPLAY" \
		-expect "$BP_HASH" >"$WORK/bp.replay" 2>&1
	code=$?
	zero bot-pass "$code" "roomcli -replay" || bp=0
	want bot-pass "$WORK/bp.replay" "hash  $BP_HASH  OK" \
		"the recording of a match with a passed turn did not replay to the same hash" || bp=0
else
	no bot-pass "roomd never wrote $BP_REPLAY"
	bp=0
fi
[ $bp -eq 1 ] && ok bot-pass "$(field "$WORK/bp.srv" tick) ticks, winner=$(field "$WORK/bp.srv" winner), passes $passed, $BP_HASH, replayed OK"

# ── 47. bot-rope-reply ──────────────────────────────────────────
#
# 两个 `bot-seat --preludes --rope --reply` 把一局打完，而且**这一局里真的甩了绳**。
#
# 第 42 条显式关了应着（开着时那张图上先手不甩绳：绳索把虫子拉到没遮挡的地方，算上回击它
# 赢不了站着打）。"绳索 + 应着"这个组合此前联机里没有闸，只在离线量过（默认网格上
# 126 : 130、128 : 128，在噪声里）。这一条补上：两边都开着绳索和应着，图是
# `bot-match --rope --foe-rope on --seeds 64` 里数出来的（2026-12-22：128 局里 60 局甩过绳，
# 挑了 `0xa17e0002`，10 个回合、ropes 1）。
#
# 非空性和第 42 条一样只对席位 0 断言。换了搜索 / 武器表 / 评分之后这张图可能不再甩绳 ——
# 那时该做的是重新挑图（`scripts/pick-map.sh rope-reply`），不是把非空性拿掉。

port
RR_REPLAY=$WORK/rr.wrpl
if [ "$EXE" = .exe ]; then
	rrt0=$(cygpath -m "$WORK/ro.t0")
	rrt1=$(cygpath -m "$WORK/ro.t1")
else
	rrt0=$WORK/ro.t0
	rrt1=$WORK/ro.t1
fi
timeout "$BOT_LIMIT" "$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$BOT_HZ" -ticks "$BOT_TICKS" \
	-map-seed 0xa17e0002 -record "$RR_REPLAY" -ticket-key "$KEY_PUB" -bot-seat "$BOT_SEAT" \
	-bot-preludes -bot-rope -bot-reply -fill 0,1 -bot "0=$rrt0" -bot "1=$rrt1" >"$WORK/rr.srv" 2>&1
srvcode=$?

rr=1
zero bot-rope-reply "$srvcode" "roomd" || rr=0
for seat in 0 1; do
	sed -n "s/^bot $seat    | //p" "$WORK/rr.srv" >"$WORK/rr.c$seat"
	if ! grep -Eq "botworker seat $seat: pid [0-9]+ exited: exit 0" "$WORK/rr.srv"; then
		no bot-rope-reply "seat $seat did not report a clean exit"
		rr=0
	fi
	if ! grep -Eq '^bot +welcome .*preludes=true reply=true rope=true' "$WORK/rr.c$seat"; then
		no bot-rope-reply "seat $seat did not start with the rope layer and the reply both on"
		rr=0
	fi
done
bot_endgame bot-rope-reply "$WORK/rr.srv" "$WORK/rr.c0" "$WORK/rr.c1" || rr=0
roped=
answered=
for f in c0 c1; do
	n=$(grep -oE 'ropes +[0-9]+' "$WORK/rr.$f" | tail -1 | tr -dc '0-9')
	roped="$roped $f=${n:-0}"
	if [ "$f" = c0 ] && [ "${n:-0}" -lt 1 ]; then
		no bot-rope-reply "$f never chose a rope with the reply on — this map no longer wants one"
		rr=0
	fi
	k=$(grep -oE 'replies [0-9]+' "$WORK/rr.$f" | tail -1 | cut -d' ' -f2)
	if [ "${k:-0}" -lt 1 ]; then
		no bot-rope-reply "$f searched ${k:-0} replies — the reply pass was not exercised"
		rr=0
	fi
	if [ "$f" = c1 ] && [ "${n:-0}" -ge 1 ]; then
		answered="$answered $f roped too"
	fi
done
RR_HASH=$(field "$WORK/rr.srv" hash)
if [ -z "$RR_HASH" ]; then
	no bot-rope-reply "roomd did not print a final hash"
	rr=0
elif [ "$RR_HASH" = "$RO_HASH" ]; then
	no bot-rope-reply "the rope+reply match ($RR_HASH) is the same game as gate 42's rope-only one"
	rr=0
fi
if [ -f "$RR_REPLAY" ]; then
	timeout $BOT_LIMIT "$ROOMCLI" -wasm "$WASM" -replay "$RR_REPLAY" \
		-expect "$RR_HASH" >"$WORK/rr.replay" 2>&1
	code=$?
	zero bot-rope-reply "$code" "roomcli -replay" || rr=0
	want bot-rope-reply "$WORK/rr.replay" "hash  $RR_HASH  OK" \
		"the recording of a rope+reply match did not replay to the same hash" || rr=0
else
	no bot-rope-reply "roomd never wrote $RR_REPLAY"
	rr=0
fi
[ $rr -eq 1 ] && ok bot-rope-reply "$(field "$WORK/rr.srv" tick) ticks, winner=$(field "$WORK/rr.srv" winner), replayed to $RR_HASH, ropes$roped$answered"

# ── 43. silent-client ───────────────────────────────────────────
#
# 一个**从不自报**的席位：`roomcli -no-hash-report` 照常打 golden 那一局，照常拿
# 服务端的 `TurnHash` 和自己的比（所以它自己那一头是绿的），但一条 `HashReport`
# 都不往上发。服务端此前对这种席位毫无察觉 —— `judge` 只数报了的，它照样打完、
# 照样 `diverged=0` 收场，而服务端对它那一份 sim 的全部了解是零（C# 那条冒烟的
# `no-hash-report` 变异就是这么绿掉的）。从这一刀起 `Close` 把账打出来：席位 0 报了
# 0 / 7；席位 1 一条不少，所以**不**被点名。
#
# 不断言 roomd 非零退出：少报不是分叉 —— `bot-seat` 不自报，算进 `diverged` 的话
# 每一局 bot 对战都是红的。这条闸要的是那一句指名道姓的日志。

port
"$ROOMD" -wasm "$WASM" -listen "127.0.0.1:$P" -hz "$HZ" -expect golden \
	>"$WORK/silent.srv" 2>&1 &
srv=$!
sleep 1
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 0 -no-hash-report \
	>"$WORK/silent.c0" 2>&1 &
c0=$!
timeout $LIMIT "$ROOMCLI" -wasm "$WASM" -addr "127.0.0.1:$P" -seat 1 \
	>"$WORK/silent.c1" 2>&1
c1code=$?
wait $c0
c0code=$?
wait $srv
srvcode=$?

silent=1
zero silent-client "$srvcode" "roomd" || silent=0
want silent-client "$WORK/silent.srv" "hash  $GOLDEN  OK" \
	"the match with a silent seat did not finish on sim_golden_hash()" || silent=0
zero silent-client "$c0code" "seat 0 (-no-hash-report)" || silent=0
zero silent-client "$c1code" "seat 1" || silent=0
# 不自报的客户端自己那一头照样全绿：它拿服务端的 TurnHash 和自己的比过全部 TURNS 个边界。
want silent-client "$WORK/silent.c0" "$TURNS turns  OK" \
	"the silent client did not compare $TURNS turn boundaries" || silent=0
want silent-client "$WORK/silent.srv" "seat 0 reported 0 of $TURNS turn boundaries" \
	"the server did not name the seat that never reported" || silent=0
if grep -qF -- "seat 1 reported" "$WORK/silent.srv"; then
	no silent-client "the server named seat 1, which reported every boundary"
	silent=0
fi
want silent-client "$WORK/silent.srv" "diverged=0 rejects=0" \
	"a silent seat was counted as a divergence or a rejection" || silent=0
[ $silent -eq 1 ] && ok silent-client "seat 0 never reported and the server said so; seat 1 was not named"

# ── 收场 ────────────────────────────────────────────────────────

echo
if [ $fail -ne 0 ]; then
	echo "roomd-gates: $pass passed, $fail FAILED"
	exit 1
fi
echo "roomd-gates: $pass gates passed"
