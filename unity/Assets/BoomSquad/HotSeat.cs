using System;

namespace BoomSquad
{
    // 热座的按键。`Held` 是这一 tick 按着的，`Pressed` 是这一 tick 刚按下的（不含按住后的重复）——
    // 走路 / 瞄准 / 力度看 `Held`（持续状态），选武器 / 跳 / 开火 / 结束回合看 `Pressed`（一次性动作）。
    [Flags]
    public enum HotKey : uint
    {
        None = 0,
        Left = 1 << 0,
        Right = 1 << 1,
        Up = 1 << 2,
        Down = 1 << 3,
        Shift = 1 << 4,
        X = 1 << 5,
        Z = 1 << 6,
        J = 1 << 7,
        B = 1 << 8,
        Space = 1 << 9,
        Enter = 1 << 10,
        Key1 = 1 << 11,
        Key2 = 1 << 12,
        Key3 = 1 << 13,
        Key4 = 1 << 14,
        Key5 = 1 << 15,
        Key6 = 1 << 16,
        Key7 = 1 << 17,
        Key8 = 1 << 18,
        Key9 = 1 << 19,
        // 不是 sim 的输入，是界面上的两个键（桌面上的 Tab / P）：触屏上按了它们就开 / 关商城、个人页面板。
        // `HotSeat.Poll` 不看这两位；`BoomSquadRunner.Update` 把它们从交给 sim 的那份里摘出来。
        Shop = 1 << 20,
        Profile = 1 << 21,
    }

    public struct Keys
    {
        public HotKey Held, Pressed;

        public Keys(HotKey held, HotKey pressed)
        {
            Held = held;
            Pressed = pressed;
        }
    }

    // 键盘 → 意图，sim-dev `controls.rs` 那一份映射的 C# 版（热座用；联机那一路的意图由 `OnlineSession` 按服务端的许可发）。
    // 纯函数，没有任何模拟量：基准全部取自 `SimMatch` 此刻的 `Turn`。
    //
    //   ← →      走路：**持续状态**，按下发一帧 ±1、松开发一帧 0（和 `Turn.Walk` 不同才发）
    //   ↑ ↓      瞄准：绝对值；↑ 永远是抬高炮口，所以跟着虫子的朝向翻（角度 0=右、256=下、512=左、768=上，整圈 1024 步）
    //   Shift    瞄准一步 8（否则 1）、力度一步 2000（否则 400）
    //   X / Z    力度加 / 减，钳在 0..65535
    //   1–9      选武器：1–4 对槽 0–3（槽 4 是集束炸弹的子弹，选不了），5–9 对槽 5–9
    //   J / B    往前跳 / 后空翻
    //   空格     开火（角度、力度、武器已经在 sim 里，帧里不带）
    //   回车     结束回合
    //
    // 轮不到本地席位时一帧也不发（问 sim：`SimMatch.AcceptsInput`，不自己比相位）。帧的 `Tick` 是此刻的 tick
    // （马上就要 step 的那一个，和录像里帧的 tick 同一个含义）。
    public sealed class HotSeat
    {
        public const int AngleSteps = 1024;
        // 最多 15 帧：走 + 瞄 + 9 个数字 + 跳 ×2 + 开火 + 结束回合。
        public const int MaxFrames = 15;

        // 上一次 `Poll` / `AutoPass` 发出的帧（只有前 `Count` 个有效）。调用方原样交给 `SimMatch.Step`。
        public SimInput[] Frames { get; } = new SimInput[MaxFrames];
        public int Count { get; private set; }

        // 对手那一队没有人按键：轮到它之后过这么多 tick 就替它结束回合（0 = 不替，等它 turn_ticks 超时 —— 本地开局
        // 1,800 tick，30 秒）。结束回合之后还要 Settling 至少 60 tick 才换手，所以 60 等于"对手每回合停两秒"。
        public int AutoPassAfter { get; set; } = 60;
        int waiting;

        // 轮不到本地席位时替对手结束回合：别的席位能输入了就数着，数满 `AutoPassAfter` 发一帧它的 EndTurn
        // （结算中 / 轮到本地时把数的清零，下次从它自己的回合开头数）。返回这一 tick 的帧数（0 或 1，帧在 `Frames`）。
        public int AutoPass(SimMatch match, byte slot, byte seats)
        {
            Count = 0;
            byte other = byte.MaxValue;
            for (byte s = 0; s < seats; s++)
            {
                if (s != slot && match.AcceptsInput(s))
                {
                    other = s;
                    break;
                }
            }
            if (other == byte.MaxValue || AutoPassAfter <= 0)
            {
                waiting = 0;
                return 0;
            }
            if (++waiting < AutoPassAfter)
                return 0;
            waiting = 0;
            Add(match.Tick, other, Intent.EndTurn);
            return 1;
        }

        // 读一次键盘，返回这一 tick 要送进 sim 的帧数（帧在 `Frames`）。
        public int Poll(SimMatch match, byte slot, Keys keys)
        {
            Count = 0;
            if (!match.AcceptsInput(slot))
                return 0;
            TurnView turn = match.Turn;
            uint tick = match.Tick;
            HotKey held = keys.Held, pressed = keys.Pressed;

            int want = (held & HotKey.Right) != 0 ? 1 : 0;
            if ((held & HotKey.Left) != 0)
                want -= 1;
            if (want != turn.Walk)
                Add(tick, slot, Intent.Move, x: (short)want);

            bool fast = (held & HotKey.Shift) != 0;
            int astep = fast ? 8 : 1, pstep = fast ? 2000 : 400;
            int facing = match.Worm(turn.Worm).Facing;
            if (facing == 0)
                facing = 1;
            int aim = turn.Aim, power = turn.Power;
            if ((held & HotKey.Up) != 0)
                aim -= astep * facing;
            if ((held & HotKey.Down) != 0)
                aim += astep * facing;
            aim = ((aim % AngleSteps) + AngleSteps) % AngleSteps;
            if ((held & HotKey.X) != 0)
                power = Math.Min(ushort.MaxValue, power + pstep);
            if ((held & HotKey.Z) != 0)
                power = Math.Max(0, power - pstep);
            // 没变就不发：按住键不动的那一 tick 和松开的那一 tick 没有区别。
            if (aim != turn.Aim || power != turn.Power)
                Add(tick, slot, Intent.Aim, angle: (ushort)aim, power: (ushort)power);

            for (int key = 0; key < 9; key++)
            {
                HotKey keyBit = (HotKey)((uint)HotKey.Key1 << key);
                if ((pressed & keyBit) != 0)
                    Add(tick, slot, Intent.UseItem, weapon: (ushort)(key < 4 ? key : key + 1));
            }
            if ((pressed & HotKey.J) != 0)
                Add(tick, slot, Intent.Jump, x: 0);
            if ((pressed & HotKey.B) != 0)
                Add(tick, slot, Intent.Jump, x: 1);
            if ((pressed & HotKey.Space) != 0)
                Add(tick, slot, Intent.Fire);
            if ((pressed & HotKey.Enter) != 0)
                Add(tick, slot, Intent.EndTurn);
            return Count;
        }

        void Add(uint tick, byte slot, Intent kind, ushort angle = 0, ushort power = 0, short x = 0, ushort weapon = 0)
        {
            SimInput f = default(SimInput);
            f.Tick = tick;
            f.Slot = slot;
            f.Kind = kind;
            f.Angle = angle;
            f.Power = power;
            f.X = x;
            f.Weapon = weapon;
            Frames[Count++] = f;
        }
    }
}
