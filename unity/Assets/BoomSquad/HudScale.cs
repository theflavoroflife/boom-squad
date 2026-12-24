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
    }
}
