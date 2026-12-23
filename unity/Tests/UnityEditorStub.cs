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
    public enum AndroidArchitecture
    {
        None, ARMv7, ARM64, X86, X86_64,
    }

    public static class PlayerSettings
    {
        public static void SetApplicationIdentifier(Build.NamedBuildTarget target, string id) { }
        public static void SetScriptingBackend(Build.NamedBuildTarget target, ScriptingImplementation backend) { }
        public static void SetManagedStrippingLevel(Build.NamedBuildTarget target, ManagedStrippingLevel level) { }

        public static class Android
        {
            public static AndroidArchitecture targetArchitectures { get; set; }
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
