#!/usr/bin/env bash
# 版本归档（OVERVIEW §16.1）：把**当前**这份 sim 的 wasm 按 `SIM_VERSION` 存一份，
# 以后升了版本，`roomcli -replay X.wrpl -archive DIR` 还能拿旧那份放旧录像。
#
# 什么时候跑：**改 `SIM_VERSION` 之前**（那时编出来的还是旧版），或者第一次搭归档。
# 升版之后跑没用 —— 存进去的是新版，旧版的 wasm 已经编不出来了。
#
# 用法：scripts/sim-archive.sh [DIR]      DIR 默认 target/sim-archive
# 存成 DIR/sim_ffi-v<N>.wasm，N 从 crates/sim/src/lib.rs 的 `SIM_VERSION` 读（不手抄）。
# 同一个版本已经有一份就不覆盖（归档是只增的），要换先手动删。

set -euo pipefail
cd "$(dirname "$0")/.."

DIR="${1:-target/sim-archive}"
VER=$(/usr/bin/grep -E '^pub const SIM_VERSION: u32 = ' crates/sim/src/lib.rs | sed -E 's/.*= ([0-9]+);.*/\1/')
[ -n "$VER" ] || { echo "sim-archive: cannot read SIM_VERSION from crates/sim/src/lib.rs" >&2; exit 1; }

OUT="$DIR/sim_ffi-v$VER.wasm"
if [ -f "$OUT" ]; then
	echo "sim-archive: $OUT already there -- not overwriting (remove it by hand to replace)"
	exit 0
fi

cargo build --release -q --locked -p sim-ffi --target wasm32-unknown-unknown
mkdir -p "$DIR"
cp target/wasm32-unknown-unknown/release/sim_ffi.wasm "$OUT"
echo "sim-archive: $OUT  ($(wc -c < "$OUT") bytes, SIM_VERSION $VER)"
