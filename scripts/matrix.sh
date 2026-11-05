#!/usr/bin/env bash
# 本地跑确定性矩阵里**这台机器能跑的那些格**。
#
# 完整矩阵是 4 个目标 × 3 种 scratch 预填 = 12 格（OVERVIEW §3.5）。
# 一台开发机只能跑它自己那个原生目标 + wasm 两列（= 6 格）；
# 剩下两列要 CI 的 runner（见 .github/workflows/ci.yml）。
#
#   ./scripts/matrix.sh            # 原生 + wasm，golden 的那个 tick 数
#   ./scripts/matrix.sh 10000      # 换 tick 数（验收 ③ 用 10000）
#
# 退出码非零 = 有格子不一致。
set -euo pipefail
cd "$(dirname "$0")/.."

TICKS="${1:-}"
ARGS=()
if [ -n "$TICKS" ]; then ARGS=(-ticks "$TICKS"); fi

echo "== fmt + clippy =="
cargo fmt --all --check
cargo clippy --all-targets -- -D warnings

echo
echo "== tests (debug) =="
cargo test --quiet

# release 也跑一遍，而且必须给出同一组哈希。
# 理由：overflow-checks 在两个 profile 里取同一个值（Cargo.toml），
# 而"debug 过了 release 不同步"正是那条设置要排除的 bug 类型。
echo
echo "== tests (release) =="
cargo test --quiet --release

echo
echo "== native column =="
cargo build --quiet --release -p sim-check
NATIVE_ARGS=()
if [ -n "$TICKS" ]; then NATIVE_ARGS=(--ticks "$TICKS"); fi
native_out="$(cargo run --quiet --release -p sim-check -- -v "${NATIVE_ARGS[@]}")"
printf '%s\n' "$native_out"

# 换了 tick 数之后 golden 哈希就不可比了（它只对 golden 的那个 tick 数有意义），
# 于是下面那条 FFI 列需要一个别的判据：原生这一列的哈希。
# 取 `cell zero` 那一行 —— 列名和判定词是 sim-check 的稳定接口
# （见它的头注释：只有散文随语言变）。
NATIVE_HASH="$(printf '%s\n' "$native_out" | awk '$1=="cell" && $2=="zero" {print $3}')"
if [ -z "$NATIVE_HASH" ]; then
  echo "matrix.sh: cannot read the native hash out of sim-check's output" >&2
  exit 2
fi

echo
echo "== wasm column vs native =="
rustup target add wasm32-wasip1 >/dev/null 2>&1 || true
cargo build --quiet --release -p sim-check --target wasm32-wasip1
go run ./hosts/wazero-check -v "${ARGS[@]}"

# 验收 ③ 的后半：同一个 sim，但这次宿主拿的是**指针**，不是 stdout。
# 上面那一列证明「wasm 里的 sim 算出同一个哈希」；这一列证明
# 「经 FFI 驱动它的那条管线没把输入填错、没把地形读错」——
# 两件不同的事，所以是两个程序（见 hosts/wazero-ffi/main.go 的头注释）。
echo
echo "== wasm column via the FFI pointer path =="
rustup target add wasm32-unknown-unknown >/dev/null 2>&1 || true
cargo build --quiet --release -p sim-ffi --target wasm32-unknown-unknown
go run ./hosts/wazero-ffi -expect "$NATIVE_HASH" "${ARGS[@]}"
