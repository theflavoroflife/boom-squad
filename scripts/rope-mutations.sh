#!/usr/bin/env bash
#
# rope-mutations.sh —— sim 里绳索第二版那几条闸（`tests/rope.rs` 的荡 / 松手部分）的变异验证，
# 做法和 `sim-mutations.sh`（钢梁）/ `bot-mutations.sh` 一样：每一条改 `crates/sim/src/` 里一个
# 文件的一处，跑一遍 `cargo test -p sim --test rope`，把红在哪一行抄下来，再把文件还原。
#
#   ./scripts/rope-mutations.sh             # 全部跑一遍（每条约 10 秒）
#   ./scripts/rope-mutations.sh 'R1 '       # 只跑名字以 "R1 " 开头的那一条
#   ./scripts/rope-mutations.sh 'R1 ' 'R3 ' # 好几个前缀
#
# 只跑 `rope.rs`：问的是"这几条闸抓不抓得住"，别的测试文件抓住了不算。要求：工作区里被改的那两个
# 文件没有未提交的改动。每条变异是 perl 的一行替换：模式要正好命中一处，没命中会报
# "MUTATION DID NOT APPLY"，改完编不过会报 "MUTATION DID NOT COMPILE"；一条都没红会明写
# "all green -- nothing caught this mutation"（那种写错没有闸抓得住，要记下来）。
#
# 第一版那几条（拉过去、落空、引信）没有单点可改的路径：`pull` / `fly` 和跳跃共用，改一处
# 一片测试都红，这里不列。

set -u
cd "$(dirname "$0")/.." || exit 2
STEP=crates/sim/src/step.rs
WORM=crates/sim/src/worm.rs
ONLY=("$@")
TEST=(--test rope)

for f in "$STEP" "$WORM"; do
	if ! git diff --quiet -- "$f"; then
		echo "rope-mutations: $f has uncommitted changes -- commit or stash them first" >&2
		exit 2
	fi
done

run() {
	local file=$1 name=$2 expr=$3 out picked=0 o
	for o in "${ONLY[@]}"; do
		case $name in "$o"*) picked=1 ;; esac
	done
	[ "$picked" = 1 ] || [ ${#ONLY[@]} -eq 0 ] || return
	git checkout -q -- "$file"
	perl -0pi -e "$expr" "$file"
	if git diff --quiet -- "$file"; then
		echo "== $name: MUTATION DID NOT APPLY"
		git checkout -q -- "$file"
		return
	fi
	echo "== $name"
	git diff -U0 -- "$file" | grep -E '^[-+][^-+]'
	out=$(cargo test -p sim "${TEST[@]}" 2>&1)
	if grep -qE '^error\[E[0-9]+\]|^error: could not compile' <<<"$out"; then
		echo "   MUTATION DID NOT COMPILE:"
		grep -E '^error' -A6 <<<"$out" | head -12
	elif grep -qE '^test .*FAILED' <<<"$out"; then
		grep -E "^test .*FAILED|panicked at" -A3 <<<"$out" |
			grep -vE '^--$|^note: run with'
	elif grep -qE '^test result: ok' <<<"$out"; then
		echo "   all green -- nothing caught this mutation"
	else
		echo "   (no test result line -- check the build)"
		grep -E '^error|warning: unused' <<<"$out" | head -6
	fi
	git checkout -q -- "$file"
}

# 第一版那几条路（钩住、沿直线拉、身体撞上停、落地伤害从停住的地方算、一回合一次）的闸在 golden 剧本
# 那一边（`tests/turn.rs::golden_covers_the_rope`：剧本回合 4 甩一次绳）和 `tests/rope.rs` 的前 9 条。
run_v1() {
	TEST=(--test turn --test rope)
	run "$@"
	TEST=(--test rope)
}

# ── 荡（绳索第二版）────────────────────────────────────────
run "$STEP" "R1 按住方向键不当荡（第一 tick 不把绳长定住）" \
	's/if s\.rope_len == Fx::ZERO \{\r?\n(\s+)let centre = s\.worms\[i\]\.fly_pos/if false {\n$1let centre = s.worms[i].fly_pos/'
run "$STEP" "R2 荡的那一 tick 不清速度（拉着的速度被带进荡）" \
	's/s\.worms\[i\]\.fly_vel = Vec2::ZERO;\r?\n(\s+)\}/s.worms[i].fly_vel = s.worms[i].fly_vel;\n$1}/'
run "$WORM" "R3 荡不受重力" \
	's/vel\.y \+= gravity;\r?\n(\s+)vel\.x \+= r\.rope_pump/\/\/ mutated\n$1vel.x += r.rope_pump/'
run "$WORM" "R4 按键不推（rope_pump 不加）" \
	's/vel\.x \+= r\.rope_pump\.mul_int\(push\);/\/\/ mutated/'
run "$WORM" "R5 绳不拉长（d > len 那一支去掉）" \
	's/if d > len \{/if false {/'
run "$WORM" "R6 径向速度不去掉（outward 那四行去掉）" \
	's/(if d > len \{.*?let outward = vel\.x \* n\.x \+ vel\.y \* n\.y;\r?\n)(\s+)if outward > Fx::ZERO \{/$1$2if false {/s'
run "$STEP" "R7 松开方向键不恢复拉（rope_len 不清）" \
	's/if on_rope && s\.rope_len != Fx::ZERO \{/if false {/'
run "$STEP" "R8 挂在绳上按开火不松手（当普通开火）" \
	's/if s\.worms\[slot\]\.flying == FLY_ROPE \{\r?\n(\s+)release_rope/if false {\n$1release_rope/'
run "$STEP" "R9 松手不带速度（fly_vel 清零）" \
	's/worm\.fall_from = worm\.y;\r?\n(\s+)rope_done\(s\);/worm.fall_from = worm.y;\n$1worm.fly_vel = Vec2::ZERO;\n$1rope_done(s);/'
run "$STEP" "R10 被炸到不断绳" \
	's/if dmg > 0 && s\.worms\[i\]\.flying == FLY_ROPE \{/if false {/'
run "$STEP" "R11 擦个边也断绳（没伤到也算）" \
	's/if dmg > 0 && s\.worms\[i\]\.flying == FLY_ROPE \{/if s.worms[i].flying == FLY_ROPE {/'

# ── 第一版：拉、停、一回合一次 ─────────────────────────────────────
run_v1 "$STEP" "V5 钩住了不发事件（RopeAttached 不 push）" \
	's/out\.push\(Event::new\(EventKind::RopeAttached, slot, pos, d as i32\)\);/let _ = (slot, pos, d);/'
run_v1 "$WORM" "V1 拉的速度是 0（rope_speed 不乘）" \
	's/r\.rope_speed\.mul_int\(dx\)\.div_int\(d\),\r?\n(\s+)r\.rope_speed\.mul_int\(dy\)/Fx::ZERO,\n$1r.rope_speed.mul_int(dy)/'
run_v1 "$WORM" "V2 绳上受重力（fly 里去掉那个例外）" \
	's/if self\.flying != FLY_ROPE \{\r?\n(\s+)self\.fly_vel\.y \+= gravity;\r?\n(\s+)\}/{\n$1self.fly_vel.y += gravity;\n$2}/'
run_v1 "$WORM" "V3 撞停后落地伤害从原来的地方算（fall_from 不更新）" \
	's/if self\.flying == FLY_ROPE \{\r?\n(\s+)self\.fall_from = self\.y;\r?\n(\s+)\}/if false {\n$1self.fall_from = self.y;\n$2}/'
run_v1 "$STEP" "V4 一回合可以甩第二根绳（rope_used 不看）" \
	's/if s\.turn\.rope_used != 0 \{\r?\n(\s+)return;/if false {\n$1return;/'

echo "== done"
