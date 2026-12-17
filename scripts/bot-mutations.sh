#!/usr/bin/env bash
#
# bot-mutations.sh —— bot 那几条闸的变异验证：每一条改 bot 的源码一处（`lib.rs` 或
# `driver.rs`），跑一遍 `tests/bot.rs` 和 `lib.rs` 里的单元测试，把红在哪一行抄下来，再把
# 文件还原。
#
#   ./scripts/bot-mutations.sh                 # 全部跑一遍（每条约 10 秒）
#   ./scripts/bot-mutations.sh 'M7 '           # 只跑名字以 "M7 " 开头的那一条
#
# 为什么要有它：一条闸"红过"不够，要知道它**红在哪一句**——红在前提断言上和红在
# 被验的那一句上说的是两件事。全绿也是一种结果：那种写错没有闸抓得住，要记下来
# （README「绳索（默认关）」那张表的最后一列）。
#
# 要求：工作区里被改的那两个文件没有未提交的改动（脚本会把它们还原到提交过的版本）。
# 每条变异是perl 的一行替换：**模式要正好命中一处**，没命中会报 "MUTATION DID NOT APPLY"，
# 改完编不过会报 "MUTATION DID NOT COMPILE"（都算不上一次验证）。单元测试红了照样接着跑
# `tests/bot.rs`（`--no-fail-fast`）；一条都没红会明写 "all green -- nothing caught this mutation"。
# sim 那边的钢梁闸是另一个脚本（`sim-mutations.sh`）。

set -u
cd "$(dirname "$0")/.." || exit 2
LIB=crates/bot/src/lib.rs
DRV=crates/bot/src/driver.rs
ONLY=${1:-}

for f in "$LIB" "$DRV"; do
	if ! git diff --quiet -- "$f"; then
		echo "bot-mutations: $f has uncommitted changes -- commit or stash them first" >&2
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
	# --no-fail-fast：单元测试红了也要接着跑 tests/bot.rs，不然"红在哪一行"只看得到前一半。
	out=$(cargo test -p bot --tests --no-fail-fast 2>&1)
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

# ── 绳索（2026-12-15）────────────────────────────────────────────
run "$LIB" "M1 绳索层不搜（rope_landings 的结果不接进前奏表）" \
	's/moves\.extend\(rope_landings\(arena, cfg, &mut rep, t0\)\);/moves.extend(Vec::<Prelude>::new());/'
run "$LIB" "M2 落点不去重（离出发点 8 像素内的也搜）" \
	's/<= ROPE_SPOT_RADIUS/<= -1/'
run "$LIB" "M3 search_size 不算绳索那一层" \
	's/n = plain \+ PRELUDES\.len\(\) as u32 \* coarse \+ ropes \* \(1 \+ coarse\);/n = plain + PRELUDES.len() as u32 * coarse;/'
run "$LIB" "M4 探路不计节点（rope_landings 里的 rep.nodes += 1 去掉）" \
	's/(for prelude in plain\.into_iter\(\)\.chain\(swings\.into_iter\(\)\.flatten\(\)\) \{.*?\}\r?\n\s+)rep\.nodes \+= 1;/$1\/\/ mutated/s'
run "$LIB" "M5 选前奏只看伤害（位置那一项不比）" \
	's/landing\.filter\(\|\(v, _\)\| best\.is_some_and\(\|\(b, _\)\| \*v > b\)\)/landing.filter(|(v, _)| best.is_some_and(|(b, _)| v.damage > b.damage))/'
run "$LIB" "M6 推演里不等虫子落稳就开火（arrive 的等待循环不转）" \
	's/accepts_from\(seat\) && mid_prelude\(r\.view\(\)\) \{/accepts_from(seat) \&\& false {/'

# ── 甩了绳就不开火（2026-12-15）──────────────────────────────────
run "$LIB" "M7 弃权时一帧都不发（去掉 EndTurn）" \
	's/out\.push\(InputFrame::end_turn\(0, seat\)\);/\/\/ mutated/'
run "$LIB" "M8 只在伤害 < 0 时才弃权（0 分的那一炮照打）" \
	's/if mem\.used && v\.damage <= 0 && v\.position <= 0 \{/if mem.used \&\& v.damage < 0 \&\& v.position <= 0 {/'
run "$LIB" "M9 站着不动也弃权（去掉 mem.used 那个条件）" \
	's/if mem\.used && v\.damage <= 0 && v\.position <= 0 \{/if v.damage <= 0 \&\& v.position <= 0 {/'

# ── 荡 + 松手、只有荡才过得去、分牌记账、钟摆（2026-12-17）──────────
run "$LIB" "M10 荡的牌一张都不搜（rope_landings 把 cfg.swings 当成关）" \
	's/let swings = cfg\.swings\.then\(\|/let swings = false.then(|/'
run "$LIB" "M11 只搜拉着拉着松手的四张（按住方向键的四张不探）" \
	's/\.map\(move \|\&\(dir, grip, release\)\| Prelude::Swing \{/.filter(|\&\&(dir, _, _)| dir == 0).map(move |\&(dir, grip, release)| Prelude::Swing {/'
run "$LIB" "M12 松手那一帧不发（第二次开火去掉）" \
	's/f\.push\(InputFrame::fire\(u32::from\(release\), seat\)\);/\/\/ mutated/'
run "$LIB" "M13 按住方向键那一帧不发（walk grip 去掉）" \
	's/f\.push\(InputFrame::walk\(u32::from\(grip\), seat, dir\)\);/\/\/ mutated/'
run "$LIB" "M14 松手之后方向键不松开（walk release 去掉）" \
	's/f\.push\(InputFrame::walk\(u32::from\(release\), seat, 0\)\);/\/\/ mutated/'
run "$LIB" "M15 绳在松手之前就没了也不作废（arrive 里的 on_rope 检查去掉）" \
	's/if swings && fed < frames\.len\(\) && !on_rope\(r\.view\(\)\) \{/if false {/'
run "$LIB" "M16 swing_card 不看 grip（按住左、按住右的牌记成同一张）" \
	's/\(dir == 0 \|\| g == grip\)/(true)/'
run "$LIB" "M17 search_size 不算荡的牌（rope_probes 当成 0 张）" \
	's/let cards = if cfg\.swings \{ SWINGS\.len\(\) as u32 \} else \{ 0 \};/let cards = 0;/'
run "$DRV" "M18 选中的荡记在第 0 张名下（swing_cards[card] → swing_cards[0]）" \
	's/out\.swing_cards\[card\] \+= 1;/out.swing_cards[0] += 1;/'
run "$DRV" "M19 reach 的第三问等于第二问（ask((true, true, true)) → (true, true, false)）" \
	's/\} else if ask\(\(true, true, true\)\) \{/} else if ask((true, true, false)) {/'
run "$DRV" "M20 hits 不把 swings 传下去（BotConfig 里写成关）" \
	's/^(\s+)swings,\r?$/$1swings: false,/m'

echo "== done"
git status --short
