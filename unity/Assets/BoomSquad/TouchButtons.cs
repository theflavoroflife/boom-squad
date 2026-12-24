using System.Collections.Generic;

namespace BoomSquad
{
    // 触屏上的一个虚拟按键：屏幕归一化坐标（0..1，原点左上，x 向右、y 向下），`Key` 是按着它等于按住的那个热座键。
    public struct TouchButton
    {
        public HotKey Key;
        public float X, Y, W, H;

        public TouchButton(HotKey key, float x, float y, float w, float h)
        {
            Key = key;
            X = x;
            Y = y;
            W = w;
            H = h;
        }

        public bool Contains(float x, float y)
        {
            return x >= X && x < X + W && y >= Y && y < Y + H;
        }
    }

    // 这一帧的一根手指。`Ended` 是抬手（Unity 的 `TouchPhase.Ended` / `Canceled`），坐标仍然带着；
    // `Id` 是 Unity 的 `fingerId` —— 同一根手指从按下到抬起用同一个号，中途位置会变。
    public struct TouchPoint
    {
        public int Id;
        public float X, Y;
        public bool Ended;

        public TouchPoint(int id, float x, float y, bool ended)
        {
            Id = id;
            X = x;
            Y = y;
            Ended = ended;
        }
    }

    // 触屏 → 热座那份 `Keys`（移动端第 4 步）。`HotSeat.Poll` 只认 `Keys`，不问键从哪来，所以这一层只做一件事：
    // 把这一帧的手指变成"哪些键按着、哪些键这一帧刚按下"。没有 Unity 的类型，冒烟 `-touch` 直接喂坐标。
    //
    //   按下去时落在哪个键里，这根手指就一直是那个键的 —— 滑出矩形也不松（大拇指按着会漂），抬手才松。
    //   落在空处（或者按在两个键的缝上）的手指不算任何键，之后滑进一个键里也不算。
    //   `Pressed` 只在按下去的那一帧有（和 `GetKeyDown` 一样）；两根手指按同一个键，一根抬了另一根还按着就还按着。
    //   Shift（瞄准 / 力度走大步）在手机上没有 —— 中间那一块的上左 / 上右 / 下左 / 下右就是抬高 / 压低 / 加力 / 减力，按住不放。
    public sealed class TouchButtons
    {
        readonly TouchButton[] buttons;
        // fingerId → 按键的下标（-1 = 落在空处）。
        readonly Dictionary<int, int> finger = new Dictionary<int, int>();
        HotKey previous;

        public TouchButtons(TouchButton[] buttons)
        {
            this.buttons = buttons;
        }

        // 手机横屏的默认布局（21 个键）：顶上（0.10 起，让开状态框）一排 1–9 选武器（0.19..1.00，左边留给 HUD 的行）；左下 ← →；
        // 右下 跳 / 后空翻 / 开火（最角上、最大），开火上面是结束回合；中间一块 瞄准（上左抬、上右压）/ 力度（下左加、下右减）；
        // 右边、结束回合左边是 商城 / 个人页（桌面上的 Tab / P）。
        // 冒烟 `-touch` 核对过：全在屏幕里、两两不重叠。HUD 照同一张表画。
        public static TouchButton[] Phone()
        {
            var list = new List<TouchButton>();
            for (int i = 0; i < 9; i++)
                list.Add(new TouchButton((HotKey)(1 << (11 + i)), 0.19f + i * 0.089f, 0.10f, 0.089f, 0.08f));
            list.Add(new TouchButton(HotKey.Shop, 0.64f, 0.20f, 0.11f, 0.20f));
            list.Add(new TouchButton(HotKey.Profile, 0.76f, 0.20f, 0.11f, 0.20f));
            list.Add(new TouchButton(HotKey.Left, 0.02f, 0.72f, 0.14f, 0.26f));
            list.Add(new TouchButton(HotKey.Right, 0.18f, 0.72f, 0.14f, 0.26f));
            list.Add(new TouchButton(HotKey.Up, 0.38f, 0.20f, 0.12f, 0.30f));
            list.Add(new TouchButton(HotKey.Down, 0.50f, 0.20f, 0.12f, 0.30f));
            list.Add(new TouchButton(HotKey.X, 0.38f, 0.50f, 0.12f, 0.30f));
            list.Add(new TouchButton(HotKey.Z, 0.50f, 0.50f, 0.12f, 0.30f));
            list.Add(new TouchButton(HotKey.Enter, 0.88f, 0.44f, 0.12f, 0.26f));
            list.Add(new TouchButton(HotKey.J, 0.64f, 0.72f, 0.11f, 0.26f));
            list.Add(new TouchButton(HotKey.B, 0.76f, 0.72f, 0.11f, 0.26f));
            list.Add(new TouchButton(HotKey.Space, 0.88f, 0.72f, 0.12f, 0.26f));
            return list.ToArray();
        }

        // 放录像时的表（4 个键，右下角，和打局的表同一个角落）：play / pause = Space，+1 tick = X，-1 tick = Z，
        // back = Profile（关掉录像回到局面；桌面上是 Esc）。键位沿用 `HotKey` 里已有的位，`BoomSquadRunner.Update` 在放录像
        // 那一段读它们。
        public static TouchButton[] Replay()
        {
            return new[]
            {
                new TouchButton(HotKey.Z, 0.64f, 0.72f, 0.11f, 0.26f),
                new TouchButton(HotKey.X, 0.76f, 0.72f, 0.11f, 0.26f),
                new TouchButton(HotKey.Space, 0.88f, 0.72f, 0.12f, 0.26f),
                new TouchButton(HotKey.Profile, 0.88f, 0.44f, 0.12f, 0.26f),
            };
        }

        // 这一组按键是按哪张表建的（画的时候照它画）。
        public TouchButton[] Layout
        {
            get { return buttons; }
        }

        // 上一次 `Poll` 之后按着的键（画按键时给按着的那个换个样子）。
        public HotKey Held
        {
            get { return previous; }
        }

        // 开 / 关商城、个人页的那两个键。
        public const HotKey Panels = HotKey.Shop | HotKey.Profile;

        // 面板（商城 / 个人页）开着的时候，手指按在别的键上不算 —— 面板盖在按键上面，点面板里的按钮（买、戴、看录像）
        // 不能顺便开火、跳。只有开 / 关面板的两个键照旧交给界面。面板没开着原样返回。
        public static Keys WhilePanel(Keys keys, bool panelOpen)
        {
            if (!panelOpen)
                return keys;
            return new Keys(keys.Held & Panels, keys.Pressed & Panels);
        }

        // 画在按键上的字。键和字一一对应（冒烟 `-touch` 核对过）。放录像那张表（`replay`）里同样几个位是别的意思。
        public static string Label(HotKey key, bool replay)
        {
            if (replay)
            {
                switch (key)
                {
                    case HotKey.Space: return "play/pause";
                    case HotKey.X: return "+1";
                    case HotKey.Z: return "-1";
                    case HotKey.Profile: return "back";
                    default: return "";
                }
            }
            switch (key)
            {
                case HotKey.Left: return "<";
                case HotKey.Right: return ">";
                case HotKey.Up: return "aim ^";
                case HotKey.Down: return "aim v";
                case HotKey.X: return "pow +";
                case HotKey.Z: return "pow -";
                case HotKey.J: return "jump";
                case HotKey.B: return "flip";
                case HotKey.Space: return "FIRE";
                case HotKey.Enter: return "end";
                case HotKey.Key1: return "1";
                case HotKey.Key2: return "2";
                case HotKey.Key3: return "3";
                case HotKey.Key4: return "4";
                case HotKey.Key5: return "5";
                case HotKey.Key6: return "6";
                case HotKey.Key7: return "7";
                case HotKey.Key8: return "8";
                case HotKey.Key9: return "9";
                case HotKey.Shop: return "shop";
                case HotKey.Profile: return "me";
                default: return "";
            }
        }

        // 喂这一帧的 `count` 根手指，返回交给 `HotSeat.Poll` 的 `Keys`。
        public Keys Poll(TouchPoint[] touches, int count)
        {
            // 先收抬手的，再认新按下的（同一帧一根抬了、另一根落在同一个键上要算按着）。
            for (int i = 0; i < count; i++)
                if (touches[i].Ended)
                    finger.Remove(touches[i].Id);
            for (int i = 0; i < count; i++)
            {
                TouchPoint t = touches[i];
                if (t.Ended || finger.ContainsKey(t.Id))
                    continue;
                int hit = -1;
                for (int b = 0; b < buttons.Length; b++)
                    if (buttons[b].Contains(t.X, t.Y))
                    {
                        hit = b;
                        break;
                    }
                finger[t.Id] = hit;
            }
            HotKey held = HotKey.None;
            foreach (int b in finger.Values)
                if (b >= 0)
                    held |= buttons[b].Key;
            Keys keys = new Keys(held, held & ~previous);
            previous = held;
            return keys;
        }
    }
}

// 手机上的返回键（Android 的 back，Unity 里是 `KeyCode.Escape`）：默认按一下就退出程序 —— 打着一局按错一下就没了。
// `BoomSquadRunner.Start` 把它改成不退出（`Input.backButtonLeavesApp = false`），按一下关最上面那一块：
// server 框 > 个人页 > 商城。都没开着返回 null（调用方决定：放录像时关录像，打着的时候什么都不做）。
public static class BackKey
{
    public static string Close(bool server, bool profile, bool shop)
    {
        if (server)
            return "server";
        if (profile)
            return "profile";
        if (shop)
            return "shop";
        return null;
    }
}
