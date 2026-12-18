#!/usr/bin/env bash
#
# sim-dev-mutations.sh —— sim-dev 里钢梁余量那一条闸（`girder_pips_show_how_many_are_left`）的
# 变异验证，做法和 `sim-mutations.sh` / `bot-mutations.sh` 一样：每一条改
# `crates/sim-dev/src/draw.rs` 的一处，跑一遍 `cargo test -p sim-dev`，把红在哪一行抄下来，
# 再把文件还原。
#
#   ./scripts/sim-dev-mutations.sh            # 全部跑一遍（每条约 20 秒）
#   ./scripts/sim-dev-mutations.sh 'H2 '      # 只跑名字以 "H2 " 开头的那一条
#
# 要求：工作区里 `draw.rs` 没有未提交的改动。每条变异是 perl 的一行替换：模式要正好命中一处，
# 没命中会报 "MUTATION DID NOT APPLY"，改完编不过会报 "MUTATION DID NOT COMPILE"；一条都没红
# 会明写 "all green -- nothing caught this mutation"。
#
# 没有列进来的：数字从哪儿来（`girders_left` 是视图按上限减用掉数算的）是 sim 的事，
# 由 `sim-mutations.sh` 的 G7 / G8 / G14 盯着；这里只问"拿到数之后画得对不对"。

set -u
cd "$(dirname "$0")/.." || exit 2
DRAW=crates/sim-dev/src/draw.rs
ONLY=${1:-}

if ! git diff --quiet -- "$DRAW"; then
	echo "sim-dev-mutations: $DRAW has uncommitted changes -- commit or stash them first" >&2
	exit 2
fi

run() {
	local name=$1 expr=$2 out
	case $name in
		"$ONLY"*) ;;
		*) return ;;
	esac
	git checkout -q -- "$DRAW"
	perl -0pi -e "$expr" "$DRAW"
	if git diff --quiet -- "$DRAW"; then
		echo "== $name: MUTATION DID NOT APPLY"
		git checkout -q -- "$DRAW"
		return
	fi
	echo "== $name"
	git diff -U0 -- "$DRAW" | grep -E '^[-+][^-+]'
	out=$(cargo test -p sim-dev 2>&1)
	if grep -qE '^error\[E[0-9]+\]|^error: could not compile' <<<"$out"; then
		echo "   MUTATION DID NOT COMPILE:"
		grep -E '^error' -A6 <<<"$out" | head -12
	elif grep -qE '^test .*FAILED' <<<"$out"; then
		grep -E "^test .*FAILED|^test result|panicked at" -A3 <<<"$out" |
			grep -vE '^--$|^note: run with'
	else
		echo "   all green -- nothing caught this mutation"
		grep -E "^test result" <<<"$out"
	fi
	git checkout -q -- "$DRAW"
}

# ── 钢梁余量的小方块（2026-12-18）──────────────────────────────────
run "H1 用完了什么都不画（left == 0 那一支去掉）" \
	's/if left == 0 \{/if false {/'
run "H2 用完了画一个实线的框（outline 的虚线画成实线）" \
	's/(y1: \(GIRDER_Y \+ GIRDER_H\) as u16,\r?\n\s+\},\r?\n\s+C_GIRDER,\r?\n\s+)true,/$1false,/'
run "H3 不限量画成一排方块（unlimited 那一支去掉）" \
	's/if unlimited \{/if false {/'
run "H4 不限量的长条只有一个方块宽" \
	's/\(2 \* GIRDER_W\) as i32,/GIRDER_W as i32,/'
run "H5 多画一个方块（剩 2 根画 3 个）" \
	's/for i in 0\.\.\(left as usize\)\.min\(16\) \{/for i in 0..(left as usize).saturating_add(1).min(16) {/'
run "H6 少画一个方块（剩 2 根画 1 个）" \
	's/for i in 0\.\.\(left as usize\)\.min\(16\) \{/for i in 0..(left as usize).saturating_sub(1).min(16) {/'
run "H7 方块全叠在第一格（间隔去掉）" \
	's/\(GIRDER_X \+ i \* GIRDER_PITCH\) as i32,/GIRDER_X as i32,/'
run "H8 不限量和限量画反（unlimited 的判定取反）" \
	's/if unlimited \{/if !unlimited {/'

echo "== done"
git status --short
