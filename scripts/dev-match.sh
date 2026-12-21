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
DIR=target/dev-match
mkdir -p "$DIR"

echo "dev-match: building (the first time takes a minute)"
cargo build --release -q -p sim-ffi --target wasm32-unknown-unknown || exit 2
cargo build --release -q -p bot-seat || exit 2
EXE=
[ "$(go env GOOS)" = windows ] && EXE=.exe
for b in gated matchd roomd; do
	go build -o "$DIR/$b$EXE" "./hosts/$b" || exit 2
done
BOT_SEAT=target/release/bot-seat$EXE
WASM=target/wasm32-unknown-unknown/release/sim_ffi.wasm

# 钥匙跨次保留：换钥匙会让手上的票全部作废，而开发时没有理由那么做。
[ -f "$DIR/gate.key" ] || "$DIR/gated$EXE" -genkey "$DIR/gate.key" >/dev/null || exit 2
[ -f "$DIR/service.token" ] || "$DIR/gated$EXE" -gen-service-token "$DIR/service.token" >/dev/null || exit 2

"$DIR/gated$EXE" -db memory -allow-dev-signin -service-token "$DIR/service.token" \
	-key "$DIR/gate.key" -listen 127.0.0.1:7900 &
GATED=$!
"$DIR/matchd$EXE" -listen 127.0.0.1:7950 -gate http://127.0.0.1:7900 \
	-service-token "$DIR/service.token" \
	-ticket-key "$DIR/gate.key.pub" -roomd "$DIR/roomd$EXE" -wasm "$WASM" \
	-bot-seat "$BOT_SEAT" -fill-after "$FILL_AFTER" -abandon-after "$ABANDON_AFTER" \
	${MAP_SEED:+-map-seed "$MAP_SEED"} ${RULES:+-rules "$RULES"} ${RECORD_DIR:+-record-dir "$RECORD_DIR"} \
	${BOT_PRELUDES_ARG:+$BOT_PRELUDES_ARG} ${BOT_REPLY_ARG:+$BOT_REPLY_ARG} ${BOT_ROPE_ARG:+-bot-rope} \
	-bot-nodes "$BOT_NODES" ${BOT_NOISE_ARG:+$BOT_NOISE_ARG} &
MATCHD=$!
trap 'kill $MATCHD $GATED 2>/dev/null' EXIT INT TERM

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
cat <<EOF

dev-match: ready. In another terminal:

  cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --name alice

  alone            → a bot sits down after $FILL_AFTER
  --name bob too   → two windows, one match
  close a window   → after $ABANDON_AFTER a bot takes that seat

Ctrl-C here stops everything.

EOF
wait
