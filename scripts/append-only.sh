#!/usr/bin/env bash
#
# append-only.sh —— 装饰物 id 表只许在末尾加行（OVERVIEW §20.6 / §20.10 第五道闸）。
#
# bit 下标 = content/cosmetics.txt 里的行号（不算注释和空行）。玩家拥有什么存成
# 一个 bitset，所以重排、删除、复用一个 id 会让已经买了某件东西的玩家**变成拥有
# 另一件** —— 不会报错，只会有人的帽子变成了别人的墓碑。
#
# 判据：基准版本（默认是上一个提交）的 id 序列必须是现在这一份的前缀。
#
#   scripts/append-only.sh              # 和 HEAD~1 比
#   BASE=origin/main scripts/append-only.sh
#
# 基准版本里没有这个文件 = 第一次加，通过。**基准版本本身拿不到**（浅克隆）是
# 失败，不是跳过 —— 一个在 CI 里拿不到历史就安静通过的闸等于没有闸。
set -u
cd "$(dirname "$0")/.." || exit 2

FILE=content/cosmetics.txt
BASE=${BASE:-HEAD~1}

ids() { grep -v '^[[:space:]]*#' | sed 's/[[:space:]]//g' | grep -v '^$'; }

if ! git rev-parse --verify -q "$BASE^{commit}" >/dev/null; then
	echo "append-only: cannot resolve $BASE — is this a shallow clone? (fetch at least 2 commits)" >&2
	exit 2
fi
if ! git cat-file -e "$BASE:$FILE" 2>/dev/null; then
	echo "append-only: $FILE does not exist at $BASE — first version, nothing to compare  OK"
	exit 0
fi

old=$(git show "$BASE:$FILE" | ids)
new=$(ids <"$FILE")
n_old=$(printf '%s\n' "$old" | grep -c .)
n_new=$(printf '%s\n' "$new" | grep -c .)

if [ "$(printf '%s\n' "$new" | head -n "$n_old")" != "$old" ]; then
	echo "append-only: FAIL  the first $n_old ids of $FILE changed since $BASE" >&2
	echo "  ids are bit indices into every player's owned-cosmetics bitset; only appending is allowed." >&2
	diff <(printf '%s\n' "$old") <(printf '%s\n' "$new" | head -n "$n_old") | sed 's/^/  /' >&2
	exit 1
fi
echo "append-only: $FILE $n_old → $n_new ids, the old ones untouched  OK"
