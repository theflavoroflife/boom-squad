#!/usr/bin/env bash
#
# bot-mutations.sh —— bot 那几条闸的变异验证：每一条改 `crates/bot/src/lib.rs` 一处，
# 跑一遍 `tests/bot.rs`，把红在哪一行抄下来，再把文件还原。
#
#   ./scripts/bot-mutations.sh                 # 全部跑一遍（每条约 10 秒）
#   ./scripts/bot-mutations.sh 'M7 '           # 只跑名字以 "M7 " 开头的那一条
#
# 为什么要有它：一条闸"红过"不够，要知道它**红在哪一句**——红在前提断言上和红在
# 被验的那一句上说的是两件事。全绿也是一种结果：那种写错没有闸抓得住，要记下来
# （README「绳索（默认关）」那张表的最后一列）。
#
# 要求：工作区里 `lib.rs` 没有未提交的改动（脚本会把它还原到提交过的版本）。
# 每条变异是perl 的一行替换：**模式要正好命中一处**，没命中会报 "MUTATION DID NOT APPLY"
# （文件里是 CRLF 换行，跨行的模式要写 `\r?\n`）。

set -u
cd "$(dirname "$0")/.." || exit 2
LIB=crates/bot/src/lib.rs
ONLY=${1:-}

if ! git diff --quiet -- "$LIB"; then
	echo "bot-mutations: $LIB has uncommitted changes -- commit or stash them first" >&2
	exit 2
fi

run() {
	local name=$1 expr=$2
	case $name in
		"$ONLY"*) ;;
		*) return ;;
	esac
	git checkout -q -- "$LIB"
	perl -0pi -e "$expr" "$LIB"
	if git diff --quiet -- "$LIB"; then
		echo "== $name: MUTATION DID NOT APPLY"
		git checkout -q -- "$LIB"
		return
	fi
	echo "== $name"
	git diff -U0 -- "$LIB" | grep -E '^[-+][^-+]'
	cargo test -p bot --test bot 2>&1 |
		grep -E "^test .*FAILED|^test result|panicked at|^error" -A3 |
		grep -vE '^--$|^note: run with'
	git checkout -q -- "$LIB"
}

# ── 绳索（2026-12-15）────────────────────────────────────────────
run "M1 绳索层不搜（rope_landings 的结果不接进前奏表）" \
	's/moves\.extend\(rope_landings\(arena, cfg, &mut rep, t0\)\);/moves.extend(Vec::<Prelude>::new());/'
run "M2 落点不去重（离出发点 8 像素内的也搜）" \
	's/<= ROPE_SPOT_RADIUS/<= -1/'
run "M3 search_size 不算绳索那一层" \
	's/n = plain \+ PRELUDES\.len\(\) as u32 \* coarse \+ ropes \* \(1 \+ coarse\);/n = plain + PRELUDES.len() as u32 * coarse;/'
run "M4 探路不计节点（rope_landings 里的 rep.nodes += 1 去掉）" \
	's/(for angle in rope_angles\(cfg\) \{.*?\}\r?\n\s+)rep\.nodes \+= 1;/$1\/\/ mutated/s'
run "M5 选前奏只看伤害（位置那一项不比）" \
	's/landing\.filter\(\|\(v, _\)\| best\.is_some_and\(\|\(b, _\)\| \*v > b\)\)/landing.filter(|(v, _)| best.is_some_and(|(b, _)| v.damage > b.damage))/'
run "M6 推演里不等虫子落稳就开火（arrive 的等待循环不转）" \
	's/accepts_from\(seat\) && mid_prelude\(r\.view\(\)\) \{/accepts_from(seat) \&\& false {/'

# ── 甩了绳就不开火（2026-12-15）──────────────────────────────────
run "M7 弃权时一帧都不发（去掉 EndTurn）" \
	's/out\.push\(InputFrame::end_turn\(0, seat\)\);/\/\/ mutated/'
run "M8 只在伤害 < 0 时才弃权（0 分的那一炮照打）" \
	's/if mem\.used && v\.damage <= 0 && v\.position <= 0 \{/if mem.used \&\& v.damage < 0 \&\& v.position <= 0 {/'
run "M9 站着不动也弃权（去掉 mem.used 那个条件）" \
	's/if mem\.used && v\.damage <= 0 && v\.position <= 0 \{/if v.damage <= 0 \&\& v.position <= 0 {/'

echo "== done"
git status --short
