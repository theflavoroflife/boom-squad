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
            hud.OnTurn = Nobody;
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

        // `0=200/2 1=200/2 on=0`：每队 `队号=血/活着几只`，轮到谁 `on=队号`（没人 `on=-`）。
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
            return sb.ToString();
        }

        // OnGUI 的一行一队：`team 0   200 hp   2 worms   ◀ on turn`（轮不到的最后那一段没有）。
        public string[] Lines()
        {
            var lines = new string[Teams.Length];
            for (int i = 0; i < Teams.Length; i++)
                lines[i] = "team " + Teams[i].Index + "   " + Teams[i].Hp + " hp   " + Teams[i].Alive + (Teams[i].Alive == 1 ? " worm" : " worms") +
                    (OnTurn == Teams[i].Index ? "   < on turn" : "");
            return lines;
        }
    }
}
