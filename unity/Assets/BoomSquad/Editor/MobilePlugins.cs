#if UNITY_EDITOR
using System.IO;
using UnityEditor;
using UnityEngine;

namespace BoomSquad
{
    // 把交叉编好的 sim 原生库装成 Unity 的原生插件（移动端第 3 步，OVERVIEW §0.5）。`SimNative` 那边的
    // P/Invoke 在 Android 上还是写 `sim_ffi`，运行时找的是 APK 里 `lib/<ABI>/libsim_ffi.so` —— 这一份就是它；
    // iOS 上写的是 `__Internal`，要的是一份静态库（`libsim_ffi.a`），Unity 把它链进可执行文件。
    //
    // 菜单：Boom Squad → Install mobile sim plugin。先把库编出来，再点：
    //   Android（Windows / Linux / Mac 都行）：bash scripts/android.sh build
    //     → target/aarch64-linux-android/release/libsim_ffi.so（真机）、target/x86_64-linux-android/release/（模拟器）
    //   iOS（要 Mac）：cargo rustc --release -p sim-ffi --target aarch64-apple-ios --crate-type staticlib
    //     → target/aarch64-apple-ios/release/libsim_ffi.a
    //   （`staticlib` 不写进 Cargo.toml：crate-type 不分目标，而 wasm 那两个目标不认 staticlib，写进去 wasm 就编不出来。）
    // 某一份不在就跳过那一个平台并打一行警告 —— 只装 Android 不该被"这台机器不是 Mac"挡住。
    // 库文件本身不进 git：它是 `cargo build` 的产物，和 `Plugins/x86_64/sim_ffi.dll` 一样改过 `sim` 就要重装一次。
    //
    // 导入设置用代码设而不是手写 .meta：两个 ABI 各一个目录、目录名就是 ABI，CPU 那一栏要和目录一致，
    // "Any platform" 和 Editor 都要关掉 —— 不然 Windows 的编辑器会去加载一份 .so。这一段就是那几条规则的出处。
    public static class MobilePlugins
    {
        public const string AndroidPluginDir = "Assets/Plugins/Android";
        public const string IosPluginDir = "Assets/Plugins/iOS";

        [MenuItem("Boom Squad/Install mobile sim plugin")]
        public static void Install()
        {
            // `Assets` 的上两级是仓库根（`<仓库>/unity/Assets`）。
            string repo = Path.GetFullPath(Path.Combine(Application.dataPath, "..", ".."));
            string target = Path.Combine(repo, "target");

            InstallAndroid(Application.dataPath, Path.Combine(target, "aarch64-linux-android", "release", "libsim_ffi.so"), "ARM64", "ARM64");
            InstallAndroid(Application.dataPath, Path.Combine(target, "x86_64-linux-android", "release", "libsim_ffi.so"), "x86_64", "X86_64");
            InstallIos(Application.dataPath, Path.Combine(target, "aarch64-apple-ios", "release", "libsim_ffi.a"));
        }

        // 每一个 ABI 一个目录（Unity 按目录名分 ABI：ARM64 / x86_64），CPU 那一栏写同一个名字。
        private static void InstallAndroid(string assets, string source, string abi, string cpu)
        {
            if (!File.Exists(source))
            {
                Debug.LogWarning("MobilePlugins: no " + source + " — run `bash scripts/android.sh build` first");
                return;
            }
            string dir = Path.Combine(assets, "Plugins", "Android", abi);
            Directory.CreateDirectory(dir);
            string file = Path.Combine(dir, "libsim_ffi.so");
            File.Copy(source, file, true);
            PluginImporter importer = Import(file, assets);
            importer.SetCompatibleWithPlatform(BuildTarget.Android, true);
            importer.SetPlatformData(BuildTarget.Android, "CPU", cpu);
            importer.SaveAndRecompute();
            Debug.Log("MobilePlugins: Android " + abi + " <- " + source);
        }

        private static void InstallIos(string assets, string source)
        {
            if (!File.Exists(source))
            {
                Debug.LogWarning("MobilePlugins: no " + source + " — on a Mac: cargo rustc --release -p sim-ffi --target aarch64-apple-ios --crate-type staticlib");
                return;
            }
            string dir = Path.Combine(assets, "Plugins", "iOS");
            Directory.CreateDirectory(dir);
            string file = Path.Combine(dir, "libsim_ffi.a");
            File.Copy(source, file, true);
            PluginImporter importer = Import(file, assets);
            importer.SetCompatibleWithPlatform(BuildTarget.iOS, true);
            importer.SaveAndRecompute();
            Debug.Log("MobilePlugins: iOS <- " + source);
        }

        // 复制进去、让 Unity 导入一次（这一步会生成 .meta），再拿导入器关掉"任何平台"和编辑器。
        private static PluginImporter Import(string file, string assets)
        {
            string relative = file.Substring(assets.Length + 1).Replace('\\', '/');
            AssetDatabase.ImportAsset(relative);
            PluginImporter importer = (PluginImporter)AssetImporter.GetAtPath(relative);
            importer.SetCompatibleWithAnyPlatform(false);
            importer.SetCompatibleWithEditor(false);
            return importer;
        }
    }
}
#endif
