#!/usr/bin/env bash
#
# econ-pairs.sh —— §20.10 经济那几道闸的配对验证：把机制拆掉，和它配对的测试必须变红。
#
#   scripts/econ-pairs.sh              # 全部（要 PG_TEST_URL；本机：scripts/pg-local.sh pairs）
#   scripts/econ-pairs.sh 'E1 '        # 只跑名字以 "E1 " 开头的那一条
#   scripts/econ-pairs.sh 'E2 ' 'A1 '  # 好几个前缀：名字以其中任何一个开头的都跑
#
# 为什么要有它：**一个永远通过的测试和没有测试是一回事**（OVERVIEW §20.10 末尾）。这里的每一条
# 改 `svc/econ` 或 `hosts/apid` 的一处源码 —— 条件 UPDATE、幂等闸门、写流水、结算闸门、对账循环
# 不停……—— 只跑和它配对的那几条测试，把红在哪一行抄下来，再把文件还原。一条没红（全绿、模式没命中、
# 改完编不过）= 这次验证失败，退出码 1。开头先在没改过的源码上把同样的测试跑一遍：那一遍不绿，
# 下面的红说明不了什么。
#
# 要求：被改的那五个文件没有未提交的改动（脚本会把它们还原到提交过的版本）；`PG_TEST_URL` 指着一个
# **可以随便清空的库** —— 每条之间 `DROP SCHEMA public CASCADE`，迁移由测试自己重跑（上一条变异留下的
# 行不能让下一条莫名其妙地红，比如对账看到一堆没流水的钱包）。清库用 `scripts/pgreset.go`（一个
# `go run` 的小程序，不依赖机器上有没有 `psql`：GitHub 的 runner 有，GitLab 的 golang 镜像没有）。
# 两边的 CI 每次都跑（postgres:17 容器）；本机 `scripts/pg-local.sh pairs`。
# 每条是 perl 的一行替换，**模式要正好命中一处**（没命中报 "MUTATION DID NOT APPLY"，改完编不过报
# "MUTATION DID NOT COMPILE"，都算不上一次验证）。模式里的换行写成 `\r?\n`：开发机上 git 检出的是
# CRLF（autocrlf），CI 的 runner 上是 LF；替换里不要凭空写 `\n`（会写出混合行尾，diff 就成了整份文件）。
# sim / bot / roomd 那边的同类脚本是 `sim-mutations.sh` / `bot-mutations.sh` / `roomd-gates.sh`。

set -u
cd "$(dirname "$0")/.." || exit 2

ECON=svc/econ/econ.go
BATTLE=svc/econ/battle.go
COSMETIC=svc/econ/cosmetic.go
RATING=svc/econ/rating.go
APID=hosts/apid/main.go
ONLY=("$@")

[ -n "${PG_TEST_URL:-}" ] || { echo "econ-pairs: PG_TEST_URL is not set (CI, or scripts/pg-local.sh pairs on the dev machine)" >&2; exit 2; }
# apid 的对账测试要 wasm 版的 sim 放录像；没有就是失败，不是跳过（不然 A1–A4 的红可能是"没东西放"）。
export WORMS_REQUIRE_WASM=1
for f in "$ECON" "$BATTLE" "$COSMETIC" "$RATING" "$APID"; do
	if ! git diff --quiet -- "$f"; then
		echo "econ-pairs: $f has uncommitted changes -- commit or stash them first" >&2
		exit 2
	fi
done
# 不管怎么退出（包括中途清库失败），被改的文件都还原到提交过的版本。
trap 'git checkout -q -- "$ECON" "$BATTLE" "$COSMETIC" "$RATING" "$APID" 2>/dev/null' EXIT

# reset 把库清成一张白纸；schema_version 一起没了，下一次 pgschema.Open 把迁移从头跑一遍。
reset() {
	local err
	err=$(go run scripts/pgreset.go "$PG_TEST_URL" 2>&1 >/dev/null) ||
		{ echo "econ-pairs: cannot reset the database at $PG_TEST_URL: $err" >&2; exit 2; }
}

# gotest 跑一个包里名字匹配的那些测试，回 0 = 红（有 --- FAIL），1 = 全绿，2 = 没编过 / 没跑起来。
gotest() {
	local pkg=$1 tests=$2 out
	out=$(go test -count=1 "$pkg" -run "$tests" 2>&1)
	if grep -qE '^\[(build|setup) failed\]' <<<"$out"; then
		echo "   MUTATION DID NOT COMPILE:"
		grep -E '^# |\.go:[0-9]+:[0-9]+: ' <<<"$out" | head -8
		return 2
	fi
	if grep -qE '^--- FAIL' <<<"$out"; then
		grep -E '^--- FAIL|_test\.go:[0-9]+:' <<<"$out" | head -12
		return 0
	fi
	echo "   all green -- nothing caught this mutation"
	grep -E '^(ok|FAIL|\?)' <<<"$out"
	return 1
}

RED=0
BAD=0
run() {
	local file=$1 name=$2 expr=$3 pkg=$4 tests=$5 picked=0 o
	for o in "${ONLY[@]}"; do
		case $name in "$o"*) picked=1 ;; esac
	done
	[ "$picked" = 1 ] || [ ${#ONLY[@]} -eq 0 ] || return
	git checkout -q -- "$file" 2>/dev/null
	perl -0pi -e "$expr" "$file"
	if git diff --quiet -- "$file"; then
		echo "== $name: MUTATION DID NOT APPLY"
		BAD=$((BAD + 1))
		return
	fi
	echo "== $name"
	git diff -U0 -- "$file" 2>/dev/null | grep -E '^[-+][^-+]'
	reset
	if gotest "$pkg" "$tests"; then
		RED=$((RED + 1))
	else
		BAD=$((BAD + 1))
	fi
	git checkout -q -- "$file" 2>/dev/null
}

# ── 先证明没改过的源码是绿的 ─────────────────────────────────────
if [ ${#ONLY[@]} -eq 0 ]; then
	echo "== baseline: the unmutated tests must be green"
	reset
	if ! out=$(go test -count=1 ./svc/econ/ ./hosts/apid/ 2>&1); then
		grep -E '^(ok|FAIL|---|\?)|_test\.go:[0-9]+:' <<<"$out" | head -20
		echo "econ-pairs: the baseline is not green -- fix that first; the pairs below would prove nothing" >&2
		exit 1
	fi
	grep -E '^(ok|\?)' <<<"$out"
fi

# ── svc/econ：钱的四道闸 ─────────────────────────────────────────
run "$ECON" "E1 条件 UPDATE 去掉（扣款不再看余额，§20.10 的 TOCTOU 行）" \
	's/WHERE player_id = \$1 AND %\[1\]s \+ \$2 >= 0/WHERE player_id = \$1/' \
	./svc/econ/ '^TestConcurrentPurchase$'
run "$ECON" "E2 购买的幂等闸门去掉（订单 ON CONFLICT DO NOTHING）" \
	's/\r?\n\s*ON CONFLICT \(player_id, idempotency_key\) DO NOTHING//' \
	./svc/econ/ '^TestDuplicateDelivery$'
run "$ECON" "E3 真钱入口的幂等闸门去掉（收据 ON CONFLICT DO NOTHING）" \
	's/ ON CONFLICT \(platform_order_id\) DO NOTHING//' \
	./svc/econ/ '^TestDuplicateDelivery$'
run "$ECON" "E4 写流水去掉（move 只改余额，不写 wallet_ledger）" \
	's/INSERT INTO wallet_ledger \(.*?\)\s+VALUES \(\$1, \$2, \$3, \$4, \$5, \$6, \$7\)/SELECT \$1::bigint, \$2::text, \$3::bigint, \$4::bigint, \$5::text, \$6::text, \$7::text WHERE false/s' \
	./svc/econ/ '^TestReconcileAfterWorkload$'
run "$BATTLE" "E5 结算的幂等闸门去掉（WHERE status = 'running'）" \
	's/ AND status = \x27running\x27(?=\r?\n\s+RETURNING player_ids)//' \
	./svc/econ/ '^TestSettleOnce$'
run "$BATTLE" "E6 结算时 bot 席位也发金币（p == 0 不跳过）" \
	's/\t\tif p == 0 \{\r?\n\t\t\tcontinue \/\/ bot\r?\n\t\t\}\r?\n//' \
	./svc/econ/ '^TestSettleOnce$'
run "$COSMETIC" "E7 买过的还能再买（已拥有的闸门去掉）" \
	's/if hasBit\(owned, bit\) \{/if false {/' \
	./svc/econ/ '^TestBuyCosmetic$'
run "$RATING" "E8 有 bot 的局也计分（"只有全员真人"那一段去掉）" \
	's/\tfor _, p := range ids \{\r?\n\t\tif p == 0 \{\r?\n\t\t\trated = false\r?\n\t\t\}\r?\n\t\}\r?\n//' \
	./svc/econ/ '^TestSettleRates$'

# ── hosts/apid：对账和 HTTP 层 ───────────────────────────────────
run "$APID" "A1 对账循环出错就停（一轮出错后 return）" \
	's/case err != nil:(\r?\n\s+)log\("WARNING  reconcile: %v", err\)/case err != nil:$1return/' \
	./hosts/apid/ '^TestReconcileLoopKeepsGoing$'
run "$APID" "A2 有不符不记 WARNING（m > 0 || u > 0 那一支去掉）" \
	's/case m > 0 \|\| u > 0:/case false:/' \
	./hosts/apid/ '^TestReconcileLoopKeepsGoing$'
run "$APID" "A3 没录像的不标 aborted（abort 那一支去掉）" \
	's/if abort && records != "" && os\.IsNotExist\(err\) \{/if false {/' \
	./hosts/apid/ '^TestReconcileAbortsBattlesWithoutAReplay$'
run "$APID" "A4 录像放不出来的也拿去结算（ReplayOutcome 的错不看）" \
	's/if facts, err = worms\.ReplayOutcome\(in, file\); err == nil \{/if facts, err = worms.ReplayOutcome(in, file); true {/' \
	./hosts/apid/ '^TestReconcileBattles$'
run "$APID" "A5 dev IAP 的闸门去掉（-allow-dev-iap 不看）" \
	's/if !s\.allowDevIAP \{/if false {/' \
	./hosts/apid/ '^TestSessionEndpointsAnswers$'
run "$APID" "A6 没带幂等键的购买不拒（key == "" 那一支去掉）" \
	's/case err != nil && key == "":/case false:/' \
	./hosts/apid/ '^TestSessionEndpointsAnswers$'

# ── 收尾：库留给后面的人是干净的 ────────────────────────────────
reset
echo "== done: $RED red, $BAD not red"
git status --short
[ "$BAD" = 0 ] || exit 1
[ "$RED" -gt 0 ] || exit 1
