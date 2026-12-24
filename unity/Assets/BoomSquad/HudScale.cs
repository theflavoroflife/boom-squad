using System;

namespace BoomSquad
{
    // 桌面那套 IMGUI（状态框、HUD 的行、回放条、商城 / 个人页面板）是按 1920 × 1080 写死的像素坐标。手机上屏幕小得多、
    // 长宽比也不是 16:9，所以 `BoomSquadRunner.OnGUI` 先设 `GUI.matrix` 把整套等比缩放 —— 这里的两个数就是给它算的。
    // 不拉伸：取宽、高两个比里小的那个，屏幕比 16:9 更宽（手机横屏通常是 20:9）时右边多出来的地方正好给触屏按键。
    public static class HudScale
    {
        public const float DesignWidth = 1920f;
        public const float DesignHeight = 1080f;

        public static float Uniform(float width, float height)
        {
            if (width <= 0f || height <= 0f)
                return 1f;
            return Math.Min(width / DesignWidth, height / DesignHeight);
        }

        // HUD 的行（每队血、轮到谁）画在哪：桌面上在状态框右边（x 760）；有触屏时那一块是瞄准 / 力度按键，
        // 挪到状态框下面那一列（x 10，从 y 100 起一行 22 像素 —— 设计坐标，`GUI.matrix` 再整体缩放）。
        public static void HudLine(bool touch, int row, out float x, out float y)
        {
            x = touch ? 10f : 760f;
            y = touch ? 100f + 22f * row : 36f + 22f * row;
        }

        // 触屏按键的方块：`TouchButtons.Phone()` 的坐标是相对**安全区**的（手指落在哪就是哪），而 `OnGUI` 已经设了
        // `GUI.matrix` 等比缩放，画出去的坐标会被乘上 `scale`。这里把方块换算成"乘上 scale 之后正好落在手指那块"的坐标。
        public static void TouchRect(TouchButton b, float width, float height, float scale, SafeArea safe, out float x, out float y, out float w, out float h)
        {
            if (scale <= 0f)
                scale = 1f;
            float nx, ny;
            safe.ToScreen(b.X, b.Y, out nx, out ny);
            x = nx * width / scale;
            y = ny * height / scale;
            w = b.W * safe.W * width / scale;
            h = b.H * safe.H * height / scale;
        }

        // 问服务端地址的那个框（`BoomSquadRunner.DrawServer`，手机上第一次开局自己弹出来）和打开它的按钮：设计坐标。
        // 按钮在状态框（10,10 1100×90）右边；框在状态框下面，两行（地址一栏、connect 一行），高按 `PanelMetrics.BoxHeight(2)`。
        public static void ServerButton(bool touch, out float x, out float y, out float w, out float h)
        {
            PanelMetrics pm = PanelMetrics.For(touch);
            x = 1115f;
            y = 10f;
            w = pm.ButtonW;
            h = pm.ButtonH;
        }

        public static void ServerBox(bool touch, out float x, out float y, out float w, out float h)
        {
            x = 10f;
            y = 110f;
            w = 740f;
            h = PanelMetrics.For(touch).BoxHeight(2);
        }
    }

    // 屏幕的"安全区"：去掉刘海、圆角、手势条那一圈之后手指真够得着的矩形。Unity 给的是像素、原点左下（`Screen.safeArea`），
    // 这里换成相对整块屏幕的归一化坐标、原点左上（`FromPixels`）。触屏按键的坐标都相对安全区：`ReadTouches` 把手指换进来
    // （落在刘海里的手指是负坐标，哪个键都不在），`TouchRect` 把方块换出去。没有刘海的手机安全区就是整块屏幕（`Full`）。
    public struct SafeArea
    {
        public float X, Y, W, H;
        public static readonly SafeArea Full = new SafeArea { X = 0f, Y = 0f, W = 1f, H = 1f };

        public static SafeArea FromPixels(float px, float py, float pw, float ph, float screenW, float screenH)
        {
            if (pw <= 0f || ph <= 0f || screenW <= 0f || screenH <= 0f)
                return Full;
            return new SafeArea { X = px / screenW, Y = 1f - (py + ph) / screenH, W = pw / screenW, H = ph / screenH };
        }

        // 整块屏幕的归一化坐标 → 安全区坐标。
        public void ToSafe(float x, float y, out float sx, out float sy)
        {
            sx = (x - X) / W;
            sy = (y - Y) / H;
        }

        // 安全区坐标 → 整块屏幕的归一化坐标。
        public void ToScreen(float sx, float sy, out float x, out float y)
        {
            x = X + sx * W;
            y = Y + sy * H;
        }
    }

    // 面板（商城 / 个人页）的尺寸，设计坐标（和 HUD 一样过 `GUI.matrix` 缩放）。桌面上是鼠标点：一行 24、按钮 90 × 20；
    // 有触屏时手指点不中 20 像素高的东西：一行 48、按钮 130 × 44。面板的高跟着行数走。
    public struct PanelMetrics
    {
        public readonly float Row, ButtonW, ButtonH;

        PanelMetrics(float row, float buttonW, float buttonH)
        {
            Row = row;
            ButtonW = buttonW;
            ButtonH = buttonH;
        }

        public static PanelMetrics For(bool touch)
        {
            return touch ? new PanelMetrics(48f, 130f, 44f) : new PanelMetrics(24f, 90f, 20f);
        }

        // 60（标题和钱包 / 战绩那一行）+ 行数 × 行高 + 50（被拒时写在最下面的那一行）。
        public float BoxHeight(int rows)
        {
            return 60f + rows * Row + 50f;
        }
    }
}
