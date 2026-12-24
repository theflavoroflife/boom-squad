#!/usr/bin/env bash
#
# unity.sh —— 装了 Unity 编辑器之后，在本机打 APK（GitHub 那一路 `.github/workflows/apk.yml` 要许可证的 secret；这一路用
# 本机 Hub 里激活过的许可证，不用 secret）。第一次真的用 Unity 编这个工程多半有要改的（替身是手抄的签名）。
#
#   bash scripts/unity.sh where             找编辑器，报它能不能打 Android（Android Build Support 模块在不在）
#   bash scripts/unity.sh build [apk]       先 `scripts/android.sh build` 编两份 libsim_ffi.so，再让编辑器执行
#                                           BoomSquad.MobileBuild.BuildApk（batchmode，不弹窗口），日志在 target/unity-build.log
#   bash scripts/unity.sh install [apk]     adb install -r 到连着的手机 / 模拟器（scripts/android.sh avd 起一个 x86_64 的）
#   bash scripts/unity.sh logcat            跟着看游戏打的日志（com.boomsquad.game 那一进程的）
#
# 编辑器在哪：`UNITY_HOME`（Editor 目录或 Unity.exe 本身），不然在 Hub 的目录里找：
#   C:\Program Files\Unity\Hub\Editor\<版本>\Editor\Unity.exe（取版本号最大的那个）
# Android 模块是 Hub 里另加的（Installs → 齿轮 → Add modules → Android Build Support，勾上 SDK & NDK Tools 和 OpenJDK）；
# 只有编辑器没有模块时 `build` 会在这里停下来说明，不是编到一半才报。
#
# `UNITY_PLAN=1`：只打印要跑的编辑器命令行就退出（hosts/matchd 的测试核对它）。

set -u
cd "$(dirname "$0")/.." || exit 2

APK=build/Android/boom-squad.apk
CMD=${1:-}
[ $# -ge 2 ] && APK=$2

find_unity() {
	if [ -n "${UNITY_HOME:-}" ]; then
		if [ -d "$UNITY_HOME" ]; then
			[ -f "$UNITY_HOME/Unity.exe" ] && { echo "$UNITY_HOME/Unity.exe"; return 0; }
			[ -f "$UNITY_HOME/Editor/Unity.exe" ] && { echo "$UNITY_HOME/Editor/Unity.exe"; return 0; }
			echo "unity.sh: UNITY_HOME=$UNITY_HOME has no Unity.exe" >&2
			return 2
		fi
		[ -f "$UNITY_HOME" ] && { echo "$UNITY_HOME"; return 0; }
		echo "unity.sh: UNITY_HOME=$UNITY_HOME is not there" >&2
		return 2
	fi
	local best= f
	for f in "/c/Program Files/Unity/Hub/Editor/"*/Editor/Unity.exe "/c/Program Files/Unity/Editor/Unity.exe"; do
		[ -f "$f" ] || continue
		best=$f
	done
	[ -n "$best" ] || return 1
	echo "$best"
}

# 编辑器目录里有没有 Android 模块：`Editor/Data/PlaybackEngines/AndroidPlayer`。
has_android() {
	local exe=$1
	[ -d "$(dirname "$exe")/Data/PlaybackEngines/AndroidPlayer" ]
}

case "$CMD" in
where)
	if UNITY=$(find_unity); then
		echo "unity.sh: editor  $UNITY"
		if has_android "$UNITY"; then
			echo "unity.sh: android yes (Android Build Support is installed)"
		else
			echo "unity.sh: android no  - in Unity Hub: Installs -> the gear on this version -> Add modules -> Android Build Support (SDK & NDK Tools, OpenJDK)"
			exit 3
		fi
	else
		echo "unity.sh: no Unity editor found - set UNITY_HOME=<Editor dir> (the one holding Unity.exe), or install one with Unity Hub (2022.3.62f1 is what CI uses)"
		exit 2
	fi
	;;
build)
	UNITY=$(find_unity) || { echo "unity.sh: no Unity editor found (bash scripts/unity.sh where says what it looked for)" >&2; exit 2; }
	if ! has_android "$UNITY"; then
		echo "unity.sh: this editor has no Android Build Support module (bash scripts/unity.sh where says how to add it)" >&2
		exit 3
	fi
	ROOT=$PWD
	ARG=(-batchmode -nographics -quit -projectPath "$ROOT/unity" -executeMethod BoomSquad.MobileBuild.BuildApk \
		-buildPath "$ROOT/$APK" -logFile "$ROOT/target/unity-build.log")
	if [ "${UNITY_PLAN:-0}" = 1 ]; then
		echo "unity.sh: $UNITY ${ARG[*]}"
		exit 0
	fi
	bash scripts/android.sh build || exit 2
	mkdir -p target "$(dirname "$APK")"
	echo "unity.sh: building (a few minutes the first time; log: target/unity-build.log)"
	"$UNITY" "${ARG[@]}"
	rc=$?
	if [ $rc -ne 0 ]; then
		echo "unity.sh: the editor exited $rc - errors in target/unity-build.log:" >&2
		grep -n "error CS\|Error building\|Exception:\|MobileBuild" target/unity-build.log | head -20 >&2
		exit 1
	fi
	[ -f "$APK" ] || { echo "unity.sh: the editor said nothing but there is no $APK" >&2; exit 1; }
	echo "unity.sh: apk  $APK ($(wc -c <"$APK") bytes)"
	;;
install)
	[ -f "$APK" ] || { echo "unity.sh: no $APK - build it first (bash scripts/unity.sh build)" >&2; exit 2; }
	adb install -r "$APK" || { echo "unity.sh: adb install failed - is a phone / emulator connected (adb devices)?" >&2; exit 1; }
	echo "unity.sh: installed; start it with  adb shell am start -n com.boomsquad.game/com.unity3d.player.UnityPlayerActivity"
	;;
logcat)
	adb logcat -s Unity
	;;
*)
	sed -n '3,9p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac
