// 本机没有 Unity：为了至少把三个 MonoBehaviour 文件**编一遍**（语法、类型、对 `OnlineSession` / `SimMatch` 的调用），
// 照着 Unity 2022 的签名手写一个最小的 UnityEngine 替身。签名照的是手册，不是 Unity 的程序集 ——
// 它能抓住"写错字 / 用错自己这边的成员"，抓不住"我把 Unity 的签名也记错了"（那一条留在 README「没验的」）。
// 用它的是 `hosts/matchd` 的 TestUnityShellCompiles：先把这个替身编成 dll，再拿它当引用把三个 MonoBehaviour
// 文件和联机那一族一起编一遍。Unity 自己不编这个文件（它在 `Assets/` 外面）。
using System;

namespace UnityEngine
{
    public class Object
    {
        public string name { get; set; }
        public static void Destroy(Object obj) { }
    }

    public class Component : Object
    {
        public Transform transform { get { return new Transform(); } }
        public GameObject gameObject { get { return new GameObject(); } }
        public T GetComponent<T>() where T : class { return default(T); }
    }

    public class Behaviour : Component { public bool enabled { get; set; } }

    public class MonoBehaviour : Behaviour
    {
        public void StartCoroutine(System.Collections.IEnumerator routine) { }
    }

    public class Transform : Component
    {
        public Vector3 position { get; set; }
        public Vector3 localPosition { get; set; }
        public Vector3 localScale { get; set; }
        public void SetParent(Transform parent, bool worldPositionStays) { }
    }

    public sealed class GameObject : Object
    {
        public bool activeSelf { get { return true; } }
        public static GameObject CreatePrimitive(PrimitiveType type) { return new GameObject(); }
        public void SetActive(bool value) { }
        public T GetComponent<T>() where T : class { return default(T); }
        public Transform transform { get { return new Transform(); } }
    }

    public struct Quaternion
{
    public static Quaternion identity { get { return new Quaternion(); } }
}

public struct Matrix4x4
{
    public static Matrix4x4 TRS(Vector3 position, Quaternion rotation, Vector3 scale) { return new Matrix4x4(); }
}

public struct Vector3
    {
        public float x, y, z;
        public Vector3(float x, float y, float z) { this.x = x; this.y = y; this.z = z; }
        public static Vector3 forward { get { return new Vector3(0f, 0f, 1f); } }
        public static Vector3 zero { get { return new Vector3(0f, 0f, 0f); } }
        public static Vector3 operator *(Vector3 v, float d) { return v; }
        public static Vector3 operator +(Vector3 a, Vector3 b) { return a; }
    }

    public struct Color
    {
        public float r, g, b, a;
        public Color(float r, float g, float b) { this.r = r; this.g = g; this.b = b; a = 1f; }
        public Color(float r, float g, float b, float a) { this.r = r; this.g = g; this.b = b; this.a = a; }
        public static Color white { get { return new Color(1f, 1f, 1f, 1f); } }
    }

    public struct Color32
    {
        public byte r, g, b, a;
        public Color32(byte r, byte g, byte b, byte a) { this.r = r; this.g = g; this.b = b; this.a = a; }
    }

    public class Renderer : Component { public Material material { get; set; } }
    public class Collider : Component { }

    public class Shader : Object { public static Shader Find(string name) { return null; } }

    public class Material : Object
    {
        public Material(Shader shader) { }
        public Shader shader { get; set; }
        public Texture mainTexture { get; set; }
        public Color color { get; set; }
    }

    public class Texture : Object { }

    public sealed class Texture2D : Texture
    {
        public Texture2D(int width, int height, TextureFormat format, bool mipChain) { }
        public FilterMode filterMode { get; set; }
        public TextureWrapMode wrapMode { get; set; }
        public void SetPixels32(int x, int y, int blockWidth, int blockHeight, Color32[] colors) { }
        public void Apply(bool updateMipmaps, bool makeNoLongerReadable) { }
    }

    public enum PrimitiveType { Sphere, Cube, Quad }
    public enum FilterMode { Point, Bilinear }
    public enum TextureWrapMode { Repeat, Clamp }
    public enum TextureFormat { Alpha8, RGBA32 }

    public static class Debug
    {
        public static void Log(object message) { }
        public static void Log(object message, Object context) { }
        public static void LogWarning(object message) { }
        public static void LogException(Exception exception) { }
    }

    public static class Time
    {
        public static float deltaTime { get { return 0f; } }
    }

    // 热座读键盘用到的键（`BoomSquadRunner.ReadKeys`）。真实的 KeyCode 有几百个，这里只列用到的。
    public enum KeyCode
    {
        LeftArrow, RightArrow, UpArrow, DownArrow, LeftShift, RightShift,
        X, Z, J, B, Space, Return,
        Alpha1, Alpha2, Alpha3, Alpha4, Alpha5, Alpha6, Alpha7, Alpha8, Alpha9,
        Period, Comma,   // 放录像：`.` 前进一个 tick，`,` 退一个 tick
        Tab,             // 商城面板开 / 关
        P,               // 个人页开 / 关
        Escape,          // 放录像时关掉录像
    }

    public static class Input
    {
        public static bool GetKey(KeyCode key) { return false; }
        public static bool GetKeyDown(KeyCode key) { return false; }

        // 触屏（`BoomSquadRunner.ReadTouches`）：这一帧按着的手指，像素坐标、原点左下。
        public static int touchCount { get { return 0; } }
        public static Touch[] touches { get { return new Touch[0]; } }
        // 这台机器有没有触屏（手机 / 平板上有；`BoomSquadRunner` 用它决定开局前要不要问服务端的地址）。
        public static bool touchSupported { get { return false; } }
        // Android 的返回键按一下要不要退出程序（`BoomSquadRunner.Start` 设成 false，返回键改去关面板）。
        public static bool backButtonLeavesApp { get; set; }
    }

    public struct Vector2
    {
        public float x, y;
    }

    public enum TouchPhase { Began, Moved, Stationary, Ended, Canceled }

    // 屏幕方向（`PlayerSettings.defaultScreenOrientation`）。
    public enum UIOrientation { Portrait, PortraitUpsideDown, LandscapeLeft, LandscapeRight, AutoRotation }

    public struct Touch
    {
        public int fingerId;
        public Vector2 position;
        public TouchPhase phase;
    }

    public static class Screen
    {
        public static int width { get { return 1; } }
        public static int height { get { return 1; } }
        // 安全区（`Screen.safeArea`，像素、原点左下）：替身里就是整块屏幕。
        public static Rect safeArea { get { return new Rect(0f, 0f, width, height); } }
        // 多久没碰屏幕就休眠（`Screen.sleepTimeout`；`SleepTimeout.NeverSleep` = -1，打局的时候不该灭屏）。
        public static int sleepTimeout { get; set; }
    }

    public static class SleepTimeout
    {
        public const int NeverSleep = -1;
        public const int SystemSetting = -2;
    }

    public struct Rect
    {
        public float x, y, width, height;
        public Rect(float left, float top, float width, float height) { x = left; y = top; this.width = width; this.height = height; }
    }

    public static class GUI
    {
        public static Color color { get; set; }
        // OnGUI 开头设一次，整套 IMGUI 等比缩放（`HudScale.Uniform`）。
        public static Matrix4x4 matrix { get; set; }
        public static void Label(Rect position, string text) { }
        public static void Box(Rect position, string text) { }
        // 放录像的进度条和两个按钮。
        public static float HorizontalSlider(Rect position, float value, float leftValue, float rightValue) { return value; }
        public static bool Button(Rect position, string text) { return false; }
        public static string TextField(Rect position, string text) { return text; }
    }

    // 跨次启动记着的东西（`BoomSquadRunner` 记上一次填的服务端地址）。替身里就是一个进程内的字典。
    public static class PlayerPrefs
    {
        static readonly System.Collections.Generic.Dictionary<string, string> values = new System.Collections.Generic.Dictionary<string, string>();
        public static string GetString(string key, string defaultValue)
        {
            string v;
            return values.TryGetValue(key, out v) ? v : defaultValue;
        }
        public static void SetString(string key, string value) { values[key] = value; }
    }

    public class SerializeField : Attribute { }
    public class HeaderAttribute : Attribute { public HeaderAttribute(string header) { } }
    public class TooltipAttribute : Attribute { public TooltipAttribute(string tooltip) { } }
}
