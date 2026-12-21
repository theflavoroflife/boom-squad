using System;
using System.Text;

namespace BoomSquad
{
    // 一局此刻"看一眼就懂"的数字：每队活着的虫子几只、血加起来多少、轮到哪一队。只读 `SimMatch` 的视图（`Worm(slot)` /
    // `AcceptsInput(team)`），不碰 UnityEngine —— Unity 壳的 OnGUI 把 `Describe()` 的几行画出来，冒烟把它打成 `hud` 行。
    public sealed class Hud
    {
        public struct Team
        {
            public byte Index;
            // 活着的虫子几只、它们的血加起来（死了的不算）。
            public int Alive;
            public ushort Hp;
        }

        // 没有人能输入（开局那一步、收场之后）：`OnTurn` 是这个数。
        public const byte Nobody = 255;

        // 按队号排好（下标 = 队伍），每队的 `Index` 就是自己的下标。
        public Team[] Teams { get; private set; }
        // 轮到哪一队（那一队能输入）；没人能输入是 `Nobody`。
        public byte OnTurn { get; private set; }
        // 回合那一行：第几个回合、相位、瞄准相位还剩几秒、瞄准角、力度。
        public Clock Turn { get; private set; }
        // 收场了没有、谁赢了（收场之后还有虫子活着的那一队；同归于尽是 `Nobody`；没收场时 `Winner` 也是 `Nobody`）。
        public bool Over { get; private set; }
        public byte Winner { get; private set; }

        public struct Clock
        {
            // 第几个回合（第一个真正的回合是 1）。
            public uint Index;
            // 相位：1 瞄准（能输入）、2 弹丸在飞、3 尘埃落定、4 收场。
            public byte Phase;
            // 选中的武器槽。
            public byte Weapon;
            // 瞄准相位还剩几秒（向上取整）；不在瞄准相位、或者不限时（`TurnTicks` = 0）是 0，`Timed` 是 false。
            public uint SecondsLeft;
            public bool Timed;
            // 瞄准角（度，0–359）和力度（0–99）。
            public int AimDegrees, PowerPercent;
            // 此刻的风和这一局的上限（`sim_wind` 给的 Q16.16 原始位，`ReadClock` 顺带读）。`ClockOf` 只看 `TurnView`，拿不到风，
            // 两个都留 0 = 没有风可显示（`wind=-`）。
            public int WindBits, WindMaxBits;
        }

        public static Hud Read(SimMatch match)
        {
            var teams = new Team[match.TeamCapacity];
            for (byte i = 0; i < teams.Length; i++)
                teams[i].Index = i;
            for (int slot = 0; slot < match.WormCapacity; slot++)
            {
                WormView w = match.Worm(slot);
                if (w.Alive == 0 || w.Team >= teams.Length)
                    continue;
                teams[w.Team].Alive++;
                teams[w.Team].Hp += w.Hp;
            }
            var hud = new Hud();
            hud.Teams = teams;
            hud.Turn = ReadClock(match);
            hud.OnTurn = Nobody;
            hud.Over = match.IsOver;
            hud.Winner = Nobody;
            if (hud.Over)
                hud.Winner = WinnerOf(teams);
            for (byte i = 0; i < teams.Length; i++)
            {
                if (match.AcceptsInput(i))
                {
                    hud.OnTurn = i;
                    break;
                }
            }
            return hud;
        }

        // 收场之后还有虫子活着的那一队（至多一队，从低号找；和 sim `advance_turn` 的 `alive_teams` 同一条判据）；
        // 一支都没有是同归于尽，`Nobody`。单独拿出来是为了能定死几个点验它（冒烟自己那一局走不到平局）。
        public static byte WinnerOf(Team[] teams)
        {
            for (int i = 0; i < teams.Length; i++)
            {
                if (teams[i].Alive > 0)
                    return (byte)i;
            }
            return Nobody;
        }

        // 赢家的队号；`Nobody`（平局 / 没收场）是 `-`。
        public static string DescribeWinner(byte winner)
        {
            return winner == Nobody ? "-" : winner.ToString();
        }

        // 收场那一行：`game over   team N wins`，平局 `game over   draw`。
        public static string GameOverLine(byte winner)
        {
            return winner == Nobody ? "game over   draw" : "game over   team " + winner + " wins";
        }

        public static Clock ReadClock(SimMatch match)
        {
            Clock clock = ClockOf(match.Turn, match.TurnTicks);
            Vec2Fx wind = match.Wind();
            clock.WindBits = wind.X;
            clock.WindMaxBits = wind.Y;
            return clock;
        }

        // 风占上限的几成，截断、带符号：`+22%`（往右吹）/ `-22%`（往左）/ `0%`。上限是 0（这局没有风）是 `-`。
        public static string DescribeWind(int windBits, int windMaxBits)
        {
            if (windMaxBits <= 0)
                return "-";
            int percent = windBits * 100 / windMaxBits;
            return (percent > 0 ? "+" : "") + percent + "%";
        }

        // 开发窗口那条风力条的长度（`sim-dev` 的 `draw.rs`：`wind × 80 / wind_max` 像素，-80..80，往左为负）；上限是 0 是 0。
        public static int BarPixels(int windBits, int windMaxBits)
        {
            return windMaxBits <= 0 ? 0 : windBits * 80 / windMaxBits;
        }

        // 回合那一行：瞄准相位里按时限算还剩几秒（60 tick 一秒，向上取整：1,800 tick 的最后一 tick 还算 1 秒）。
        public static Clock ClockOf(TurnView t, uint turnTicks)
        {
            var clock = new Clock
            {
                Index = t.Index,
                Phase = t.Phase,
                Weapon = t.Weapon,
                AimDegrees = (int)(t.Aim * 45u / 128u),
                PowerPercent = (int)((ulong)t.Power * 100u / 65536u),
            };
            clock.Timed = t.Phase == Aiming && turnTicks != 0;
            if (clock.Timed)
                clock.SecondsLeft = (turnTicks - Math.Min(t.PhaseTicks, turnTicks) + 59) / 60;
            return clock;
        }

        // `TurnPhase::Aiming` 的数值（`crates/sim/src/turn.rs`）：唯一接受玩家意图的相位，也是唯一计时的相位。
        public const byte Aiming = 1;

        // `index=1 phase=1 weapon=0 left=30s aim=90 power=0 wind=+22%`（不计时是 `left=-`；没有风是 `wind=-`）。
        public string DescribeTurn()
        {
            return DescribeClock(Turn);
        }

        public static string DescribeClock(Clock c)
        {
            return "index=" + c.Index + " phase=" + c.Phase + " weapon=" + c.Weapon +
                " left=" + (c.Timed ? c.SecondsLeft + "s" : "-") + " aim=" + c.AimDegrees + " power=" + c.PowerPercent +
                " wind=" + DescribeWind(c.WindBits, c.WindMaxBits);
        }

        // `0=200/2 1=200/2 on=0 over=-`：每队 `队号=血/活着几只`，轮到谁 `on=队号`（没人 `on=-`），收场 `over=赢的队号`（没收场 / 平局 `over=-`）。
        public string Describe()
        {
            var sb = new StringBuilder();
            for (int i = 0; i < Teams.Length; i++)
            {
                if (i > 0)
                    sb.Append(' ');
                sb.Append(Teams[i].Index).Append('=').Append(Teams[i].Hp).Append('/').Append(Teams[i].Alive);
            }
            sb.Append(" on=").Append(OnTurn == Nobody ? "-" : OnTurn.ToString());
            sb.Append(" over=").Append(DescribeWinner(Winner));
            return sb.ToString();
        }

        // OnGUI 的几行：一队一行 `team 0   200 hp   2 worms   < on turn`（轮不到的最后那一段没有），然后是回合
        // `turn 3   weapon 1   29 s left   aim 45°   power 50%   wind +22%`（不计时时中间那一段是 `no clock`；没有风的一局
        // 末尾那一段没有），收场之后再多一行
        // `game over   team 0 wins`（平局 `game over   draw`）。
        public string[] Lines()
        {
            var lines = new string[Teams.Length + 1 + (Over ? 1 : 0)];
            for (int i = 0; i < Teams.Length; i++)
                lines[i] = "team " + Teams[i].Index + "   " + Teams[i].Hp + " hp   " + Teams[i].Alive + (Teams[i].Alive == 1 ? " worm" : " worms") +
                    (OnTurn == Teams[i].Index ? "   < on turn" : "");
            lines[Teams.Length] = "turn " + Turn.Index + "   weapon " + Turn.Weapon + "   " +
                (Turn.Timed ? Turn.SecondsLeft + " s left" : "no clock") + "   aim " + Turn.AimDegrees + "°   power " + Turn.PowerPercent + "%" +
                (Turn.WindMaxBits > 0 ? "   wind " + DescribeWind(Turn.WindBits, Turn.WindMaxBits) : "");
            if (Over)
                lines[Teams.Length + 1] = GameOverLine(Winner);
            return lines;
        }
    }
}
