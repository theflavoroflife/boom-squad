#!/usr/bin/env bash
#
# dev-match.sh —— 一条命令起一套本机撮合环境：gated（签票）+ matchd（排队、
# 开房间）。然后另开一个终端，用窗口去排队：
#
#   cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --name alice
#
# `--name` 在 gated 登录（dev 平台：报名字就行），号码由账号存储分配，
# 窗口带着会话去排队。一个人排队的话，10 秒后对面坐进来一个 bot；开两个
# 窗口（--name alice 和 --name bob）就是人对人。打到一半关掉一个窗口，
# 15 秒后那个席位由 bot 接手。
#
# Ctrl-C 收掉 gated 和 matchd（以及它们开着的房间）。
#
# 环境变量（都可选）：
#   FILL_AFTER     等多久填 bot（默认 10s，0 = 永远不填）
#   ABANDON_AFTER  掉线多久交给 bot（默认 15s，0 = 永远不交）
#   MAP            random（默认，2026-12-21 起：每局现抽一张图，经典和岛屿都有）、classic（golden
#                  那张图）或 islands（固定的岛屿图）
#   RULES          规则文件路径（默认使用内建规则）
#   RECORD_DIR     将完成的对局保存到此目录（默认不录制）
#   BOT_PRELUDES   设为 0 时，补位和接管的 bot 不在开火前走或跳（默认 1）
#   BOT_REPLY      设为 0 时，这些 bot 动之前不替对手搜回击（默认 1，跟着 BOT_PRELUDES 生效）
#   BOT_ROPE       设为 1 时，这些 bot 开火前也试一次甩绳（要同时设 BOT_PRELUDES=1）
#   BOT_NODES      每次决策的推演上限（默认 0，搜索整张网格）
#   BOT_NOISE      这些 bot 出炮那一步的手抖（角度步，一圈 1024 步；默认 0 = 指哪打哪）。这是难度
#                  旋钮：离线量过，手稳的 bot 对抖 8 的赢 91%、对抖 16 的赢 98%、对抖 32 以上全赢
#   LISTEN          听哪个地址（默认 127.0.0.1，只有本机）。0.0.0.0 = 所有网卡：手机在同一个 Wi-Fi 下连这台
#                  机器（脚本会打印地址）。gated、matchd 和每一局的房间都跟着它
#   ROOM_ADVERTISE  派给客户端的房间地址（只在 LISTEN=0.0.0.0 时用；默认 = 这台机器的第一个局域网地址，
#                  有 VPN / 虚拟网卡时指定手机连得上的那个）
#   DEV_MATCH_PLAN  设为 1 只打印要起的两条命令就退出（hosts/matchd 的测试用）
#
# **这是一个开发工具，不是部署方式**：账号存在内存里（Ctrl-C 就没了），
# dev 平台谁报什么名字就是谁，钥匙和服务凭据放在 target/dev-match/ 里。

set -u
cd "$(dirname "$0")/.." || exit 2

FILL_AFTER=${FILL_AFTER:-10s}
ABANDON_AFTER=${ABANDON_AFTER:-15s}
# 每一局现抽一张图（`matchd -map-seed random`）；要 golden 那张图就 MAP=classic。
MAP_SEED=random
[ "${MAP:-random}" = classic ] && MAP_SEED=
[ "${MAP:-random}" = islands ] && MAP_SEED=0x01000000a17e0001
RULES=${RULES:-}
RECORD_DIR=${RECORD_DIR:-}
BOT_PRELUDES_ARG=-bot-preludes
[ "${BOT_PRELUDES:-1}" = 0 ] && BOT_PRELUDES_ARG=-bot-preludes=false
BOT_REPLY_ARG=-bot-reply
[ "${BOT_REPLY:-1}" = 0 ] && BOT_REPLY_ARG=-bot-reply=false
BOT_ROPE_ARG=
[ "${BOT_ROPE:-0}" = 1 ] && BOT_ROPE_ARG=-bot-rope
BOT_NODES=${BOT_NODES:-0}
BOT_NOISE_ARG=
[ "${BOT_NOISE:-0}" != 0 ] && BOT_NOISE_ARG="-bot-noise $BOT_NOISE"
# 听哪个地址。默认只有本机；`LISTEN=0.0.0.0` 听所有网卡 —— 手机上的包要连这一套就得这样（手机上的 127.0.0.1 是手机自己）。
# 房间（roomd，真正打局的那条 TCP 连接）也跟着听所有网卡，派给客户端的地址是 `ROOM_ADVERTISE`（默认 = 这台机器的第一个
# 局域网地址；有 VPN / 虚拟网卡时用 `ROOM_ADVERTISE=<手机连得上的那个>` 指定）。
# 听所有网卡意味着同一个网络里谁都能登录（-allow-dev-signin）、名字随他报：只在信得过的 Wi-Fi 下这么起。
LISTEN=${LISTEN:-127.0.0.1}
# matchd 拿票据去问 gated 的地址：gated 和它在同一台机器上，听 0.0.0.0 时也拨 127.0.0.1。
GATE_HOST=$LISTEN
[ "$LISTEN" = 0.0.0.0 ] && GATE_HOST=127.0.0.1
# `API=1`：连账号服务（apid）一起起 —— 商城、个人页、结算都要它，而它要 PostgreSQL（本机 `scripts/pg-local.sh up`，
# 连接串是 `API_DB` 的默认值）。账号也进同一个库（gated `-db`，不再 `-db memory`）：钱包那一行引用 player(id)，
# 登录的人得在同一个库里。matchd 带 `-api`，并给每一局留录像（`RECORD_DIR`，默认 target/dev-match/records；结算从录像放）。
API=${API:-0}
API_DB=${API_DB:-postgres://postgres@127.0.0.1:5499/postgres?sslmode=disable}
STORE=memory
APID_ARGS=()
[ "$API" = 1 ] && STORE=$API_DB
[ "$API" = 1 ] && [ -z "$RECORD_DIR" ] && RECORD_DIR=target/dev-match/records
DIR=target/dev-match
mkdir -p "$DIR"
EXE=
[ "$(go env GOOS)" = windows ] && EXE=.exe
WASM=target/wasm32-unknown-unknown/release/sim_ffi.wasm
BOT_SEAT=target/release/bot-seat$EXE
GATED_ARGS=(-db "$STORE" -allow-dev-signin -service-token "$DIR/service.token" -key "$DIR/gate.key" -listen "$LISTEN:7900")
MATCHD_ARGS=(-listen "$LISTEN:7950" -gate "http://$GATE_HOST:7900" -service-token "$DIR/service.token" \
	-ticket-key "$DIR/gate.key.pub" -roomd "$DIR/roomd$EXE" -wasm "$WASM" -bot-seat "$BOT_SEAT" \
	-fill-after "$FILL_AFTER" -abandon-after "$ABANDON_AFTER" ${MAP_SEED:+-map-seed "$MAP_SEED"} ${RULES:+-rules "$RULES"} \
	${RECORD_DIR:+-record-dir "$RECORD_DIR"} ${BOT_PRELUDES_ARG:+$BOT_PRELUDES_ARG} ${BOT_REPLY_ARG:+$BOT_REPLY_ARG} \
	${BOT_ROPE_ARG:+-bot-rope} -bot-nodes "$BOT_NODES" ${BOT_NOISE_ARG:+$BOT_NOISE_ARG} -room-listen "$LISTEN")
# apid 和 matchd 问票据一样走本机（同一台机器上），对外只有 -listen。
[ "$API" = 1 ] && MATCHD_ARGS+=(-api "http://$GATE_HOST:7960")
[ "$API" = 1 ] && APID_ARGS=(-listen "$LISTEN:7960" -db "$API_DB" -gate "http://$GATE_HOST:7900" \
	-service-token "$DIR/service.token" -record-dir "$RECORD_DIR" -allow-dev-iap)
ROOM_ADVERTISE=${ROOM_ADVERTISE:-}
# 这台机器的局域网地址（可能有好几个网卡，一行一个）：Windows 是 ipconfig，Linux 是 hostname -I，macOS 是 ipconfig getifaddr。
lan_ip() {
	case "$(uname -s)" in
	Linux) hostname -I 2>/dev/null | tr ' ' '\n' ;;
	Darwin) ipconfig getifaddr en0 2>/dev/null ;;
	*) ipconfig 2>/dev/null | awk '/IPv4/ {print $NF}' ;;
	esac
}
[ "$LISTEN" = 0.0.0.0 ] && [ -z "$ROOM_ADVERTISE" ] && ROOM_ADVERTISE=$(lan_ip | head -1)
[ -n "$ROOM_ADVERTISE" ] && MATCHD_ARGS+=(-room-advertise "$ROOM_ADVERTISE")
announce() {
	[ "$LISTEN" = 0.0.0.0 ] || return 0
	local ip=$ROOM_ADVERTISE
	if [ -n "$ip" ]; then
		echo "dev-match: phone  gate http://$ip:7900 match http://$ip:7950 api http://$ip:7960"
	else
		echo "dev-match: phone  could not find this machine's LAN address (ipconfig / ip addr); use it, not 127.0.0.1"
	fi
}

# `DEV_MATCH_PLAN=1`：只打印要起的两条命令（和给手机看的那一行）就退出，不编译、不起服务 —— `hosts/matchd` 的测试核对它听在哪。
if [ "${DEV_MATCH_PLAN:-0}" = 1 ]; then
	echo "dev-match: gated  ${GATED_ARGS[*]}"
	echo "dev-match: matchd  ${MATCHD_ARGS[*]}"
	[ "$API" = 1 ] && echo "dev-match: apid  ${APID_ARGS[*]}"
	announce
	exit 0
fi

echo "dev-match: building (the first time takes a minute)"
cargo build --release -q -p sim-ffi --target wasm32-unknown-unknown || exit 2
cargo build --release -q -p bot-seat || exit 2
BINS="gated matchd roomd"
[ "$API" = 1 ] && BINS="$BINS apid"
for b in $BINS; do
	go build -o "$DIR/$b$EXE" "./hosts/$b" || exit 2
done
# 钥匙跨次保留：换钥匙会让手上的票全部作废，而开发时没有理由那么做。
[ -f "$DIR/gate.key" ] || "$DIR/gated$EXE" -genkey "$DIR/gate.key" >/dev/null || exit 2
[ -f "$DIR/service.token" ] || "$DIR/gated$EXE" -gen-service-token "$DIR/service.token" >/dev/null || exit 2

"$DIR/gated$EXE" "${GATED_ARGS[@]}" &
GATED=$!
APID=
if [ "$API" = 1 ]; then
	"$DIR/apid$EXE" "${APID_ARGS[@]}" &
	APID=$!
fi
"$DIR/matchd$EXE" "${MATCHD_ARGS[@]}" &
MATCHD=$!
trap 'kill $MATCHD $GATED ${APID:+$APID} 2>/dev/null' EXIT INT TERM

wait_for_port() {
	local pid=$1 port=$2 service=$3
	local tries=0
	while kill -0 "$pid" 2>/dev/null && [ "$tries" -lt 100 ]; do
		if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
			return 0
		fi
		sleep 0.1
		tries=$((tries + 1))
	done
	echo "dev-match: $service did not start on port $port" >&2
	return 1
}
wait_for_port "$GATED" 7900 gated && wait_for_port "$MATCHD" 7950 matchd || exit 2
if [ "$API" = 1 ]; then
	wait_for_port "$APID" 7960 apid || { echo "dev-match: API=1 needs PostgreSQL - scripts/pg-local.sh up, then API_DB=<its PG_TEST_URL>" >&2; exit 2; }
fi
cat <<EOF

dev-match: ready. In another terminal:

  cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --name alice

  alone            → a bot sits down after $FILL_AFTER
  --name bob too   → two windows, one match
  close a window   → after $ABANDON_AFTER a bot takes that seat

Ctrl-C here stops everything.
$( [ "$API" = 1 ] && echo "apid is on :7960 (accounts, shop, profile, settle) - accounts live in $API_DB" || echo "apid is NOT running: the shop / profile boxes say the account service is unreachable. API=1 starts it (needs scripts/pg-local.sh up)." )

EOF
# 手机（同一个 Wi-Fi 下，包里"server"那一栏填这台机器的地址）：听所有网卡时才有这一段。
if [ "$LISTEN" = 0.0.0.0 ]; then
	announce
	cat <<EOF
  The phone types that address into the game's server box on first start (it asks when the scene says 127.0.0.1).
  Rooms (the TCP connection the match itself runs on) listen on every interface too and hand out that same address.
  Windows may ask once whether to let gated / matchd through the firewall — allow it, on private networks.
  Anyone on this network can sign in under any name (dev sign-in): only on a Wi-Fi you trust.
  Other addresses on this machine, if the one above is a VPN / virtual adapter:
EOF
	lan_ip | sed 's/^/    /'
fi
wait
