#!/usr/bin/env bash
#
# pick-map.sh —— 给闸表第 42 / 46 / 47 条重新挑图。
#
# 那三条闸的非空性（"这一局真的甩了绳" / "真的有人主动结束回合"）靠的是一张**挑过的图**
# （`roomd -map-seed`）。随机地图上 bot 很少站到那种位置；搜索、武器表、评分一变，原来那张
# 可能就不再触发 —— 那时该做的是重新挑一张，不是把非空性拿掉。这个脚本就是那一步：
#
#   ./scripts/pick-map.sh rope        # 第 42 条：只开绳索、关应着（`--rope --foe-reply off`），席位 0 的 ropes ≥ 1
#   ./scripts/pick-map.sh rope-reply  # 第 47 条：绳索 + 应着都开（`--rope --foe-rope on`），ropes ≥ 1
#   ./scripts/pick-map.sh pass        # 第 46 条：默认对默认（`--foe-preludes on`），passes ≥ 1
#
# 每张图换边打两局；两局都触发的图才列出来（闸表只对一侧断言非空性，但两局都触发的图更稳）。
# 输出的每一行是 `map <seed>  turns N`，回合数居中的那张就是原来挑的那张。
# 数的是"这一局里出现过"（`match` 行的 `ropes` / `passes`），不是"第一步就是"—— 第 42 条注释里
# "前 64 张里第一步就是绳索的只有 3 张"说的是后者，口径不同，两边都没错。
#
# 要先 `cargo build --release -p bot --bin bot-match`。默认 64 张（和闸表注释里那次一样），
# `SEEDS=N` 改。

set -euo pipefail
cd "$(dirname "$0")/.."

MODE=${1:-}
SEEDS=${SEEDS:-64}
BIN=${BOT_MATCH:-target/release/bot-match}
[ -x "$BIN" ] || BIN=$BIN.exe
if [ ! -x "$BIN" ]; then
	echo "pick-map: $BIN not found -- cargo build --release -p bot --bin bot-match first" >&2
	exit 2
fi

case $MODE in
rope) ARGS=(--rope --foe-reply off) ;;
rope-reply) ARGS=(--rope --foe-rope on) ;;
pass) ARGS=(--foe-preludes on) ;;
*)
	echo "usage: $0 rope|rope-reply|pass   (SEEDS=N to change the number of maps)" >&2
	exit 2
	;;
esac

echo "pick-map $MODE: $SEEDS maps x 2 sides, ${ARGS[*]}" >&2
"$BIN" --seeds "$SEEDS" "${ARGS[@]}" 2>/dev/null |
	awk -v mode="$MODE" '
		/^match / {
			map = $3; seat = $6
			for (i = 1; i <= NF; i++) {
				if ($i == "turns") turns = $(i + 1)
				if ($i == "ropes") ropes = $(i + 1)
				if ($i == "passes") passes = $(i + 1)
			}
			hit = (mode == "pass") ? passes > 0 : ropes > 0
			if (hit) seen[map]++
			count[map]++
			if (!(map in first)) first[map] = turns
		}
		END {
			for (m in seen)
				if (seen[m] == count[m]) printf "map %s  turns %s\n", m, first[m]
		}' | sort
