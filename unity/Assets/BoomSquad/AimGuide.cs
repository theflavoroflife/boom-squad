using System;

namespace BoomSquad
{
    // 准星线（开发窗口 `draw.rs` 那条瞄准虚线在 Unity 壳里的那一份）：从炮口出发、沿发射方向、长度看力度
    // （`48 + power >> 9` 格，和 `draw.rs` 同一个式子）。炮口和方向都**问 sim**（`sim_muzzle` / `sim_dir`，弹丸的出生点和
    // 初速度用的是同一份算法）—— 线指哪炮弹就往哪飞，壳里不算三角函数。只在瞄准相位画：炮弹在飞的时候画一条准星线，
    // 看起来像"还能再打一发"。不碰 UnityEngine：冒烟程序也编它，`WormDrawer` 拿它画。
    public struct AimGuide
    {
        // 力度 0 时的长度（格）；每满 512 力度（1/128）多一格，满力 65535 是 48 + 127 = 175 格。
        public const int BaseLength = 48;

        public bool Visible;
        // 整格（sim 坐标，y 朝下）：`From` 是炮口，`To` 是线尾。
        public int FromX, FromY, ToX, ToY, Length;

        public static int LengthOf(ushort power)
        {
            return BaseLength + (power >> 9);
        }

        // 从 (fromX, fromY) 沿 `dir`（Q16.16 的单位向量）走 `length` 格到哪：整格、向下取整（和 `draw.rs` 的 `floor_int` 一样）。
        public static void Extend(int fromX, int fromY, Vec2Fx dir, int length, out int toX, out int toY)
        {
            toX = fromX + ((dir.X * length) >> 16);
            toY = fromY + ((dir.Y * length) >> 16);
        }

        public static AimGuide Read(SimMatch match)
        {
            var guide = new AimGuide();
            TurnView t = match.Turn;
            if (t.Phase != Hud.Aiming)
                return guide;
            Vec2Fx muzzle = match.Muzzle(), dir = SimMatch.LaunchDirection(t.Aim);
            guide.Visible = true;
            guide.Length = LengthOf(t.Power);
            guide.FromX = muzzle.X >> 16;
            guide.FromY = muzzle.Y >> 16;
            Extend(guide.FromX, guide.FromY, dir, guide.Length, out guide.ToX, out guide.ToY);
            return guide;
        }
    }
}
