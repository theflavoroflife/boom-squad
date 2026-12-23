// UnityEditor 的最小替身：只给 Editor/ 下的脚本做"编一遍"的检查用（和 UnityEngineStub.cs 同一个意思，
// 见 hosts/matchd/csharp_test.go 的 TestUnityShellCompiles）。签名照 Unity 手册手抄，真编辑器里不用这个文件。
using System;

namespace UnityEngine
{
    public static class Application
    {
        public static string dataPath = "";
    }

    public enum BuildTarget
    {
        Android,
        iOS,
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
}
