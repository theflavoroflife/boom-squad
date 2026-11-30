#!/usr/bin/env bash
#
# dev-match.sh —— 一条命令起一套本机撮合环境：gated（签票）+ matchd（排队、
# 开房间）。然后另开一个终端，用窗口去排队：
#
#   cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --account 1
#
# 一个人排队的话，10 秒后对面坐进来一个 bot；开两个窗口（--account 1 和
# --account 2）就是人对人。打到一半关掉一个窗口，15 秒后那个席位由 bot 接手。
#
# Ctrl-C 收掉 gated 和 matchd（以及它们开着的房间）。
#
# 环境变量（都可选）：
#   FILL_AFTER     等多久填 bot（默认 10s，0 = 永远不填）
#   ABANDON_AFTER  掉线多久交给 bot（默认 15s，0 = 永远不交）
#
# **这是一个开发工具，不是部署方式**：gated 是 `-dev`（谁问就给谁签），
# 钥匙放在 target/dev-match/ 里。

set -u
cd "$(dirname "$0")/.." || exit 2

FILL_AFTER=${FILL_AFTER:-10s}
ABANDON_AFTER=${ABANDON_AFTER:-15s}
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

"$DIR/gated$EXE" -dev -key "$DIR/gate.key" -listen 127.0.0.1:7900 &
GATED=$!
"$DIR/matchd$EXE" -listen 127.0.0.1:7950 -gate http://127.0.0.1:7900 \
	-ticket-key "$DIR/gate.key.pub" -roomd "$DIR/roomd$EXE" -wasm "$WASM" \
	-bot-seat "$BOT_SEAT" -fill-after "$FILL_AFTER" -abandon-after "$ABANDON_AFTER" &
MATCHD=$!
trap 'kill $MATCHD $GATED 2>/dev/null' EXIT INT TERM

sleep 1
cat <<EOF

dev-match: ready. In another terminal:

  cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --account 1

  alone            → a bot sits down after $FILL_AFTER
  --account 2 too  → two windows, one match
  close a window   → after $ABANDON_AFTER a bot takes that seat

Ctrl-C here stops everything.

EOF
wait
