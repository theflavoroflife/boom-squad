// UnityEditor 的最小替身：只给 Editor/ 下的脚本做"编一遍"的检查用（和 UnityEngineStub.cs 同一个意思，
// 见 hosts/matchd/csharp_test.go 的 TestUnityShellCompiles）。签名照 Unity 手册手抄，真编辑器里不用这个文件。
using System;

namespace UnityEngine
{
    public static class Application
    {
        public static string dataPath = "";
    }
}

namespace UnityEditor
{
    using UnityEngine;

    public sealed class MenuItem : Attribute
    {
        public MenuItem(string path) { }
    }

    public abstract class AssetImporter : Object
    {
        public static AssetImporter GetAtPath(string path) { return null; }
        public virtual void SaveAndRecompute() { }
    }

    public sealed class PluginImporter : AssetImporter
    {
        public void SetCompatibleWithAnyPlatform(bool value) { }
        public void SetCompatibleWithEditor(bool value) { }
        public void SetCompatibleWithPlatform(BuildTarget platform, bool value) { }
        public void SetPlatformData(BuildTarget platform, string name, string value) { }
    }

    public static class AssetDatabase
    {
        public static void ImportAsset(string path) { }
    }

    // MobileBuild.cs 打 APK 用到的（`BuildPipeline.BuildPlayer` 和几项 PlayerSettings）。签名照 2022.3 的手册手抄。
    public enum BuildTarget
    {
        Android,
        iOS,
    }

    public enum BuildOptions
    {
        None,
    }

    public struct BuildPlayerOptions
    {
        public string[] scenes;
        public string locationPathName;
        public BuildTarget target;
        public BuildOptions options;
    }

    public static class BuildPipeline
    {
        public static Build.Reporting.BuildReport BuildPlayer(BuildPlayerOptions options) { return null; }
    }

    // 真的在 UnityEditor 命名空间下，不是 PlayerSettings 的嵌套类型。
    [System.Flags]
    public enum AndroidArchitecture
    {
        None, ARMv7, ARM64, X86, X86_64,
    }

    // 真的 PlayerSettings 把这些写进 ProjectSettings/；替身没有工程，就按调用顺序把"设了什么"记在 `Log` 里，
    // `unity/Tests/MobileBuildSmoke.cs` 打出来、Go 那边逐行核对（TestMobileBuildConfigureWritesAndroidSettings）。
    public static class PlayerSettings
    {
        public static readonly System.Collections.Generic.List<string> Log = new System.Collections.Generic.List<string>();

        public static void SetApplicationIdentifier(Build.NamedBuildTarget target, string id) { Log.Add("applicationIdentifier " + target + " " + id); }
        public static void SetScriptingBackend(Build.NamedBuildTarget target, ScriptingImplementation backend) { Log.Add("scriptingBackend " + target + " " + backend); }
        public static void SetManagedStrippingLevel(Build.NamedBuildTarget target, ManagedStrippingLevel level) { Log.Add("managedStrippingLevel " + target + " " + level); }

        // 屏幕方向（`PlayerSettings.defaultScreenOrientation` + 四个 allowedAutorotateTo*，都是静态属性）。
        public static UnityEngine.UIOrientation defaultScreenOrientation
        {
            get { return orientation; }
            set { orientation = value; Log.Add("defaultScreenOrientation " + value); }
        }
        private static UnityEngine.UIOrientation orientation;

        public static bool allowedAutorotateToPortrait { get { return rotate[0]; } set { rotate[0] = value; Log.Add("allowedAutorotateToPortrait " + value); } }
        public static bool allowedAutorotateToPortraitUpsideDown { get { return rotate[1]; } set { rotate[1] = value; Log.Add("allowedAutorotateToPortraitUpsideDown " + value); } }
        public static bool allowedAutorotateToLandscapeLeft { get { return rotate[2]; } set { rotate[2] = value; Log.Add("allowedAutorotateToLandscapeLeft " + value); } }
        public static bool allowedAutorotateToLandscapeRight { get { return rotate[3]; } set { rotate[3] = value; Log.Add("allowedAutorotateToLandscapeRight " + value); } }
        private static readonly bool[] rotate = new bool[4];

        public static class Android
        {
            public static AndroidArchitecture targetArchitectures { get; set; }
            public static bool forceInternetPermission { get { return internet; } set { internet = value; Log.Add("forceInternetPermission " + value); } }
            private static bool internet;
        }
    }

    public enum ScriptingImplementation
    {
        Mono2x, IL2CPP,
    }

    public enum ManagedStrippingLevel
    {
        Disabled, Low, Medium, High, Minimal,
    }
}

namespace UnityEditor.Build
{
    public enum NamedBuildTarget
    {
        Android,
        iOS,
        Standalone,
    }
}

namespace UnityEditor.Build.Reporting
{
    public enum BuildResult
    {
        Succeeded,
        Failed,
        Cancelled,
        Unknown,
    }

    public class BuildReport
    {
        public class Summary
        {
            public BuildResult result;
            public uint totalErrors;
        }
        public Summary summary = new Summary();
    }
}
