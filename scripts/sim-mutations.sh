#!/usr/bin/env bash
#
# sim-mutations.sh —— sim 里钢梁那 11 条闸（`tests/girder.rs`）的变异验证，做法和
# `bot-mutations.sh` 一样：每一条改 `crates/sim/src/` 里一个文件的一处，跑一遍
# `cargo test -p sim --test girder`，把红在哪一行抄下来，再把文件还原。
#
#   ./scripts/sim-mutations.sh             # 全部跑一遍（每条约 10 秒）
#   ./scripts/sim-mutations.sh 'G3 '       # 只跑名字以 "G3 " 开头的那一条
#
# 只跑 `girder.rs`：问的是"这 11 条闸抓不抓得住"，别的测试文件抓住了不算（那一刀改坏的
# 也不止钢梁）。要求：工作区里被改的那几个文件没有未提交的改动。每条变异是 perl 的一行
# 替换：模式要正好命中一处，没命中会报 "MUTATION DID NOT APPLY"，改完编不过会报
# "MUTATION DID NOT COMPILE"；一条都没红会明写 "all green -- nothing caught this mutation"。
#
# 没有列进来的：投机回滚那一条里"根数也还原"靠的是 `UndoLog` 把 `State` 非地形的那一段整块
# 拷回来，没有一个"只忘了根数"的单点可改；地形那一半是 G15（`fill_rect` 不记撤销日志）。

set -u
cd "$(dirname "$0")/.." || exit 2
STEP=crates/sim/src/step.rs
WEAP=crates/sim/src/weapon.rs
VIEW=crates/sim/src/view.rs
STATE=crates/sim/src/state.rs
CONTENT=crates/sim/src/content.rs
TERRAIN=crates/sim/src/terrain.rs
ONLY=${1:-}

for f in "$STEP" "$WEAP" "$VIEW" "$STATE" "$CONTENT" "$TERRAIN"; do
	if ! git diff --quiet -- "$f"; then
		echo "sim-mutations: $f has uncommitted changes -- commit or stash them first" >&2
		exit 2
	fi
done

run() {
	local file=$1 name=$2 expr=$3 out
	case $name in
		"$ONLY"*) ;;
		*) return ;;
	esac
	git checkout -q -- "$file"
	perl -0pi -e "$expr" "$file"
	if git diff --quiet -- "$file"; then
		echo "== $name: MUTATION DID NOT APPLY"
		git checkout -q -- "$file"
		return
	fi
	echo "== $name"
	git diff -U0 -- "$file" | grep -E '^[-+][^-+]'
	out=$(cargo test -p sim --test girder 2>&1)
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
	git checkout -q -- "$file"
}

# ── 钢梁（2026-12-16 / 17）────────────────────────────────────────
run "$STEP" "G1 压着虫子也铺（girder_target 不看 any_body_in）" \
	's/\(!any_body_in\(&s\.worms, rect\)\)\.then_some\(rect\)/Some(rect)/'
run "$WEAP" "G2 钢梁出了世界也铺（girder_rect 不查出界）" \
	's/\(inside\(x0, x1, TW as i32\) && inside\(y0, y1, TH as i32\)\)\.then_some\(Rect \{/true.then_some(Rect {/'
run "$STEP" "G3 用掉的根数不记（girders_used 不加一）" \
	's/s\.girders_used\[team_of\(slot\) as usize\] \+= 1;/s.girders_used[team_of(slot) as usize] += 0;/'
run "$STEP" "G4 碰到水也铺（girder_target 不看水面）" \
	's/if water > 0 && rect\.y1 as i32 > water \{/if false {/'
run "$STEP" "G5 铺下去不算开火（fire_girder 不置 fired）" \
	's/(if lay_girder\(s, slot, w, s\.turn\.aim, s\.turn\.power, out, undo\) \{\r?\n\s+)s\.turn\.fired = 1;/$1\/\/ mutated/'
run "$STEP" "G6 根数用完了预览也说能铺（girder_target 不看 has_girder_left）" \
	's/if !s\.has_girder_left\(team_of\(slot\), w\) \{/if false {/'
run "$VIEW" "G7 视图里的剩余不减用掉的（girders_left = 上限）" \
	's/limit\.saturating_sub\(s\.girders_used\[t\]\)/limit/'
run "$VIEW" "G8 视图里不限量显示成 0（limit == 0 那一支去掉）" \
	's/\*left = if limit == 0 \{/\*left = if false {/'
run "$CONTENT" "G9 内容校验不查两把钢梁的根数一致" \
	's/if girder_fuse\.is_some_and\(\|f\| f != w\.fuse\) \{/if false {/'
run "$STATE" "G10 每队几根写死成不限（has_girder_left 永远为真）" \
	's/w\.fuse == 0 \|\| self\.girders_used\[team as usize\] < w\.fuse/true/'
run "$WEAP" "G11 钢梁的尺寸不是内容（半长、厚度写死成默认的 15 / 5）" \
	's/let \(half, thick\) = \(self\.blast_r as i32, self\.blast_core as i32\);/let (half, thick) = (15, 5);/'
run "$WEAP" "G12 竖放当横放（girder_rect 里 tall 那一支对调回来）" \
	's/\(thick \/ 2, half\)/(half, thick \/ 2)/'
run "$STATE" "G13 根数多给一根（has_girder_left 里 < 改成 <=）" \
	's/self\.girders_used\[team as usize\] < w\.fuse/self.girders_used[team as usize] <= w.fuse/'
run "$VIEW" "G14 视图里的剩余拿别队的用掉数去减（下标 +1）" \
	's/limit\.saturating_sub\(s\.girders_used\[t\]\)/limit.saturating_sub(s.girders_used[(t + 1) % 4])/'
run "$TERRAIN" "G15 铺钢梁不记撤销日志（fill_rect 里的 save_rect 去掉）" \
	's/(pub fn fill_rect\(.*?\}\r?\n\s+)undo\.save_rect\(&self\.cells, rect\);/$1\/\/ mutated/s'

echo "== done"
git status --short
