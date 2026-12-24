using System;
using UnityEditor;

// 编 Editor/ 下的脚本时一起编进去的入口（`UNITY_EDITOR`，引用 UnityEngine / UnityEditor 的替身）：调一次
// `BoomSquad.MobileBuild.Configure()`，把替身记下来的每一项设置按顺序打出来，一行一项。
// `hosts/matchd` 的 TestMobileBuildConfigureWritesAndroidSettings 逐行核对。Unity 自己不编这个文件（在 Assets/ 外面）。
class MobileBuildSmoke
{
    static int Main()
    {
        BoomSquad.MobileBuild.Configure();
        foreach (string line in PlayerSettings.Log)
            Console.WriteLine("mobilebuild  " + line);
        Console.WriteLine("mobilebuild  architectures " + PlayerSettings.Android.targetArchitectures);
        return 0;
    }
}
