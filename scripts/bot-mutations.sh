#!/usr/bin/env bash
#
# bot-mutations.sh —— bot 那几条闸的变异验证：每一条改 bot 的源码一处（`lib.rs`、
# `driver.rs` 或 `bin/bot-match.rs`），跑一遍 `tests/bot.rs` 和 `lib.rs` 里的单元测试，把红在
# 哪一行抄下来，再把文件还原。
#
#   ./scripts/bot-mutations.sh                 # 全部跑一遍（每条约 10 秒）
#   ./scripts/bot-mutations.sh 'M7 '           # 只跑名字以 "M7 " 开头的那一条
#   ./scripts/bot-mutations.sh 'M21 ' 'M3 '    # 好几个前缀：名字以其中任何一个开头的都跑
#
# 为什么要有它：一条闸"红过"不够，要知道它**红在哪一句**——红在前提断言上和红在
# 被验的那一句上说的是两件事。全绿也是一种结果：那种写错没有闸抓得住，要记下来
# （README「绳索（默认关）」那张表的最后一列）。
#
# 要求：工作区里被改的那三个文件没有未提交的改动（脚本会把它们还原到提交过的版本）。
# 每条变异是perl 的一行替换：**模式要正好命中一处**，没命中会报 "MUTATION DID NOT APPLY"，
# 改完编不过会报 "MUTATION DID NOT COMPILE"（都算不上一次验证）。单元测试红了照样接着跑
# `tests/bot.rs`（`--no-fail-fast`）；一条都没红会明写 "all green -- nothing caught this mutation"。
# sim 那边的钢梁闸是另一个脚本（`sim-mutations.sh`）。

set -u
cd "$(dirname "$0")/.." || exit 2
LIB=crates/bot/src/lib.rs
DRV=crates/bot/src/driver.rs
MATCH=crates/bot/src/bin/bot-match.rs
ONLY=("$@")

for f in "$LIB" "$DRV" "$MATCH"; do
	if ! git diff --quiet -- "$f"; then
		echo "bot-mutations: $f has uncommitted changes -- commit or stash them first" >&2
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
run "$LIB" "M9 站着不动时不结束回合（只管动过之后，把 mem.used 那半句加回去）" \
	's/if v\.damage <= 0 && v\.position <= 0 \{/if mem.used \&\& v.damage <= 0 \&\& v.position <= 0 {/'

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

# ── 数一数桥位（2026-12-18）───────────────────────────────────────
run "$DRV" "M21 不铺时只量站着打的那一炮（now 里动一步那一遍去掉）" \
	's/let now = \[\(false, false, false\), \(true, false, false\)\]/let now = [(false, false, false)]/'
run "$DRV" "M22 铺完不动步，只量站着打的那一炮（after 里的 (true, false, false) 改成站着）" \
	's/(seat,\r?\n\s+cfg,\r?\n\s+)\(true, false, false\)(,\r?\n\s+\)\r?\n\s+\.unwrap_or\(0\);)/$1(false, false, false)$2/s'
run "$DRV" "M23 竖放的钢梁也当落脚处试（girder_tall 那半句去掉）" \
	's/if !weapon\.girder\(\) \|\| weapon\.girder_tall\(\) \{/if !weapon.girder() {/'
run "$DRV" "M24 每一根都从上一根铺过的局面铺起（循环里的那份拷贝去掉）" \
	's/(\/\/ 每一根都从原局面铺起：[^\n]*\n\s+)bytemuck::bytes_of_mut\(&mut \*st\)\.copy_from_slice\(bytemuck::bytes_of\(state\)\);/$1\/\/ mutated/'
run "$DRV" "M25 同一个矩形问好几遍（laid 的去重去掉）" \
	's/if laid\.contains\(&rect\) \{/if false {/'
run "$DRV" "M26 opens 不看原本打不到（now == 0 那半句去掉）" \
	's/u32::from\(now == 0 && after > 0\)/u32::from(after > 0)/'
run "$DRV" "M27 double 不看更狠（after > now 那半句去掉）" \
	's/u32::from\(after >= 2 \* now && after > now\)/u32::from(after >= 2 * now)/'
run "$DRV" "M28 more 用 >=（不更狠的也算更狠）" \
	's/self\.more \+= u32::from\(after > now\);/self.more += u32::from(after >= now);/'
run "$DRV" "M29 best_gain 取最小而不是最大" \
	's/self\.best_gain = self\.best_gain\.max\(after - now\);/self.best_gain = self.best_gain.min(after - now);/'
run "$DRV" "M30 没铺成的也算铺得下去（Nothing 记进 footing）" \
	's/Bridge::Nothing => return,/Bridge::Nothing => (0, 0),/'
run "$DRV" "M31 没问过桥的决策也算进 asked（decisions 挪到 bridge 判空之前）" \
	's/(pub fn add\(&mut self, s: TurnStart\) \{\r?\n\s+)let Some\(bridge\) = s\.bridge else \{ return \};\r?\n(\s+)self\.decisions \+= 1;/$1self.decisions += 1;\n$2let Some(bridge) = s.bridge else { return };/'
run "$DRV" "M32 一个位置都不问桥（turn_starts_with 里 bridge 恒为 None）" \
	's/bridge: bridges\.then\(\|\| bridged\(&state, seat as u8, cfg\)\),/bridge: None,/'
run "$DRV" "M33 不真铺，直接量（lay_girder 那一步永远不执行）" \
	's/if !sim::step::lay_girder\(/if false \&\& !sim::step::lay_girder(/'
run "$DRV" "M34 只试最近的那个距离（GIRDER_DISTS 只剩 16）" \
	's/const GIRDER_DISTS: \[u32; 5\] = \[16, 24, 32, 40, 48\];/const GIRDER_DISTS: [u32; 1] = [16];/'
run "$DRV" "M35 头顶正上那个方向不试（GIRDER_ANGLES 去掉 768）" \
	's/const GIRDER_ANGLES: \[u16; 9\] = \[768, /const GIRDER_ANGLES: [u16; 8] = [/'
run "$MATCH" "M36 合计那一行不合计（bridged_all.add 去掉）" \
	's/bridged_all\.add\(s\);/\/\/ mutated/'
run "$MATCH" "M37 报告里 asked 和 footing 对调（bridged_line 的前两个数换位）" \
	's/b\.decisions, b\.footing, b\.more, b\.opens, b\.double/b.footing, b.decisions, b.more, b.opens, b.double/'

# ── 数"被墙封死"的位置（2026-12-15；三问的顺序 2026-12-22 钉住）──
run "$DRV" "M38 reach 三问的顺序错了（先问动一步，再问站着）" \
	's/if ask\(\(false, false, false\)\) \{\r?\n\s+Reach::Standing\r?\n\s+\} else if ask\(\(true, false, false\)\) \{\r?\n\s+Reach::ByMoving/if ask((true, false, false)) {\n        Reach::ByMoving\n    } else if ask((false, false, false)) {\n        Reach::Standing/'
run "$DRV" "M39 reach 把荡那一问漏掉（最后一问恒为假）" \
	's/else if ask\(\(true, true, true\)\) \{/else if false {/'
run "$DRV" "M40 reach 把绳索那一问漏掉（第二问恒为假）" \
	's/else if ask\(\(true, true, false\)\) \{/else if false {/'
echo "== done"
git status --short
