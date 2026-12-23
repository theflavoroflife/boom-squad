#!/usr/bin/env bash
#
# android.sh —— 把 sim 编成 Android 的原生库，并在模拟器上跑一遍确定性检查。
#
#   scripts/android.sh build            arm64-v8a + x86_64 两份 libsim_ffi.so（release）
#   scripts/android.sh check [hash]     起/用一个已经开着的模拟器，推 x86_64 的 sim-check 上去跑 golden，
#                                       哈希要等于 hash（默认 0xfafc2545691994d2）；连不上模拟器就退 3
#
# 要 Rust 的 aarch64-linux-android / x86_64-linux-android 两个目标和 Android NDK：
#   rustup target add aarch64-linux-android x86_64-linux-android
# NDK 目录按 ANDROID_NDK_HOME / ANDROID_NDK / $ANDROID_HOME/ndk/<最新一个> 找（Windows 上 ANDROID_HOME 通常在 D:\Android\Sdk）。
# 链接器用 NDK 自带的 clang 包装（API 30 起），不另装 cargo-ndk。
#
# 产物给 Unity 当原生插件（ARCHITECTURE §2.5 那条路）：arm64-v8a 是真机的，x86_64 是模拟器的。
set -u
cd "$(dirname "$0")/.." || exit 2

ANDROID_HOME=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}
ndk="${ANDROID_NDK_HOME:-${ANDROID_NDK:-}}"
if [ -z "$ndk" ] && [ -n "$ANDROID_HOME" ]; then
	ndk=$(ls -d "$ANDROID_HOME"/ndk/* 2>/dev/null | sort -V | tail -1)
fi
if [ -z "$ndk" ] || [ ! -d "$ndk" ]; then
	echo "android.sh: no Android NDK (set ANDROID_NDK_HOME, or ANDROID_HOME with ndk/ under it)" >&2
	exit 2
fi
case "$(uname -s)" in
MINGW* | MSYS*)
	host=windows-x86_64
	wrap=.cmd
	;;
*)
	host=linux-x86_64
	wrap=
	;;
esac
bindir="$ndk/toolchains/llvm/prebuilt/$host/bin"
GOLDEN=${GOLDEN:-0xfafc2545691994d2}
ANDROID_ABI=${ANDROID_ABI:-x86_64}

build() {
	local abi target out=0
	for abi in arm64-v8a x86_64; do
		case $abi in
		arm64-v8a) target=aarch64-linux-android ;;
		x86_64) target=x86_64-linux-android ;;
		esac
		local arch=${target%%-*}
		export CARGO_TARGET_${arch^^}_LINUX_ANDROID_LINKER="$bindir/$arch-linux-android30-clang$wrap"
		echo "android  build $abi  linker $arch-linux-android30-clang"
		cargo build --release -p sim-ffi --target "$target" || out=1
		ls -la "target/$target/release/libsim_ffi.so" 2>/dev/null | awk '{print "android  " $5 " bytes  " $9}'
	done
	return $out
}

check() {
	# Git Bash 会把 /data/local/tmp 这种参数改写成 Windows 路径；关掉。
	export MSYS_NO_PATHCONV=1
	local adb="$ANDROID_HOME/platform-tools/adb"
	if [ ! -x "$adb" ] && [ ! -f "$adb.exe" ]; then
		echo "android.sh: no adb under ANDROID_HOME=$ANDROID_HOME" >&2
		return 2
	fi
	[ -f "$adb" ] || adb="$adb.exe"
	# 模拟器没开就开一个（无窗口）；已经开着的直接用。
	if ! "$adb" devices 2>/dev/null | grep -q -E '^emulator-[0-9]+\s+device'; then
		# `-list-avds` 在有的机器上一行都不给（CI 第一次：avdmanager 建好了，它却列成空，stderr 还被吞了）：
		# 那一行原样打出来，空的话退回去数 ~/.android/avd/*.ini。
		local avds avd
		avds=$("$ANDROID_HOME/emulator/emulator" -list-avds 2>&1)
		echo "android  avds: $avds" | head -3
		avd=${avds%%$'\n'*}
		case $avd in '' | *ERROR* | *error*)
			avd=$(ls "$HOME"/.android/avd/*.ini 2>/dev/null | head -1)
			avd=${avd##*/}
			avd=${avd%.ini}
			;;
		esac
		[ -n "$avd" ] || { echo "android.sh: no AVD" >&2; return 2; }
		"$ANDROID_HOME/emulator/emulator" -avd "$avd" -no-window -no-audio -no-boot-anim -gpu swiftshader_indirect >/dev/null 2>&1 &
		echo "android  emulator $avd booting"
		local i
		for i in $(seq 1 60); do
			sleep 5
			"$adb" wait-for-device shell getprop sys.boot_completed 2>/dev/null | grep -q 1 && break
		done
	fi
	"$adb" shell getprop sys.boot_completed 2>/dev/null | grep -q 1 || { echo "android.sh: emulator never finished booting" >&2; return 3; }
	local arch=${ANDROID_ABI%%-*}
	local linker="$bindir/$arch-linux-android30-clang$wrap"
	export CARGO_TARGET_${arch^^}_LINUX_ANDROID_LINKER="$linker"
	cargo build --release -p sim-check --target "$arch-linux-android" || return 1
	"$adb" push "target/$arch-linux-android/release/sim-check" /data/local/tmp/sim-check >/dev/null || return 1
	local report
	report=$("$adb" shell 'chmod 755 /data/local/tmp/sim-check; /data/local/tmp/sim-check --lang en; echo exit=$?' 2>&1 | tr -d '\r')
	echo "$report" | sed 's/^/android  /'
	echo "$report" | grep -q -E '^exit=0$' || return 1
	echo "$report" | grep -q -i "$GOLDEN" || { echo "android.sh: no $GOLDEN in the report" >&2; return 1; }
	echo "android  check  golden $GOLDEN on $ANDROID_ABI  OK"
}

case "${1:-build}" in
build) build ;;
check) check "${2:-}" ;;
*)
	echo "usage: scripts/android.sh build | check [hash]" >&2
	exit 2
	;;
esac
