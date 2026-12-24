#if UNITY_EDITOR
using System;
using System.IO;
using UnityEditor;
using UnityEngine;
using UnityEditor.Build;
using UnityEditor.Build.Reporting;

namespace BoomSquad
{
    // 在 GitHub Actions 上打 APK（`.github/workflows/apk.yml`）：game-ci/unity-builder 打开 `unity/` 工程后执行的就是
    // `BuildApk`。这个工程从来没有在编辑器里打开过（仓库里连 ProjectSettings/ 都没有），所以 Android 那几项设置
    // 在这里用代码写，而不是靠谁记得去 Player Settings 里点：
    //   包名、脚本后端 IL2CPP（Google Play 只收 IL2CPP 的 arm64）、ARM64 + x86_64（真机 + 模拟器）、
    //   代码裁剪降到最低（P/Invoke 进来的东西裁剪器看不见引用）、只许横屏（自动旋转到左右两个横屏）、
    //   INTERNET 权限（联机要连 gated / matchd）。
    // 然后 `MobilePlugins.Install()` 把交叉编好的两份 libsim_ffi.so 从 target/ 装进 Plugins/Android/<ABI>/，
    // 再 Build 热座那个场景。本机没有 Unity，这个文件只验到"拿替身编得过"；第一次真的跑是 CI 上。
    public static class MobileBuild
    {
        public const string Scene = "Assets/BoomSquad/Scenes/HotSeat.unity";
        public const string DefaultApk = "build/Android/boom-squad.apk";
        public const string Package = "com.boomsquad.game";

        public static void BuildApk()
        {
            // unity-builder 用 `-buildPath <路径>` 告诉我们它要产物放哪；没给就用默认的。
            string apk = DefaultApk;
            string[] args = Environment.GetCommandLineArgs();
            for (int i = 0; i + 1 < args.Length; i++)
                if (args[i] == "-buildPath")
                    apk = args[i + 1];
            Directory.CreateDirectory(Path.GetDirectoryName(Path.GetFullPath(apk)));

            Configure();
            MobilePlugins.Install();

            BuildReport report = BuildPipeline.BuildPlayer(new BuildPlayerOptions
            {
                scenes = new[] { Scene },
                locationPathName = apk,
                target = BuildTarget.Android,
                options = BuildOptions.None,
            });
            if (report == null || report.summary.result != BuildResult.Succeeded)
                throw new Exception("Android build did not succeed (" + (report == null ? "no report" : report.summary.result + ", " + report.summary.totalErrors + " errors") + ")");
            Debug.Log("MobileBuild: " + apk);
        }

        public static void Configure()
        {
            PlayerSettings.SetApplicationIdentifier(NamedBuildTarget.Android, Package);
            PlayerSettings.SetScriptingBackend(NamedBuildTarget.Android, ScriptingImplementation.IL2CPP);
            PlayerSettings.SetManagedStrippingLevel(NamedBuildTarget.Android, ManagedStrippingLevel.Minimal);
            PlayerSettings.Android.targetArchitectures = AndroidArchitecture.ARM64 | AndroidArchitecture.X86_64;
            // 联机要连 gated / matchd：AndroidManifest 里得有 INTERNET（默认的 Auto 不保证）。
            PlayerSettings.Android.forceInternetPermission = true;
            // 横屏：HUD、触屏按键、热座分屏都按横屏摆。自动旋转但只许转横屏（左右两边都行），竖屏拿着手机也不会转成竖屏。
            PlayerSettings.defaultScreenOrientation = UIOrientation.AutoRotation;
            PlayerSettings.allowedAutorotateToPortrait = false;
            PlayerSettings.allowedAutorotateToPortraitUpsideDown = false;
            PlayerSettings.allowedAutorotateToLandscapeLeft = true;
            PlayerSettings.allowedAutorotateToLandscapeRight = true;
        }
    }
}
#endif
