using System.Collections.Generic;
using UnityEngine;

namespace BoomSquad
{
    // 把 `SimMatch` 里的虫子和炮弹画出来：每个槽位一个 Unity 自带的几何体，每帧按 sim 里的位置挪一下，
    // 死掉的虫子 / 没在飞的炮弹藏起来。没有动画、没有贴图 —— 先能看见谁在哪、炮弹往哪飞。
    //
    // 装饰物（`SetWorn`，一席一段、下标 = 队伍，联机那一路来自 `OnlineSession.Worn`、放录像那一路来自 `Replay.Worn`）：
    // 每只虫子头顶上一排小几何体，`Hats.Of`
    // 挑形状和颜色（帽 = 帽檐 + 帽身两个方块、十字 = 两个细方块、皮肤 = 把球队本身调色、别的 = 一个小方块），
    // 和开发窗口 `draw.rs` 画的是同一张表、同一个答案。没拿到名册就是什么都不戴。
    //
    // 准星线（`AimGuide`，2026-12-21 起）：轮到的那只虫子的炮口到线尾一串小方块（虚线，和开发窗口一样），力度越大越长；
    // 不在瞄准相位整串藏起来。两端也是 sim 说的（`sim_muzzle` / `sim_dir`），壳里只负责把它们之间的点摆出来。
    //
    // 风力条（2026-12-22 起）：场地上沿一条底 + 一条从正中往风的那个方向长出来的亮条（`sim_wind` + `Hud.BarPixels`，
    // 和开发窗口同一条、同一个长度）；没有风的一局不画。
    //
    // 位置全部来自 `Match.Worm(i)` / `Match.Projectile(i)`（sim 写出来的视图，不是猜的）；"每帧调一次"是
    // `BoomSquadRunner.Update` 的事。联机那一路喂的是 `session.Match`，放录像那一路（`BoomSquadRunner` 填了
    // `replayFile`）直接喂 `ReplayPlayer.Match` —— 同一个 sim 视图，画法一样。本机没装 Unity，这个文件没有在
    // 编辑器里编过、跑过（README「没验的」）。
    public sealed class WormDrawer : MonoBehaviour
    {
        [Tooltip("一个 sim 格子在世界里多大（要和 TerrainPainter 的一样）")]
        [SerializeField] float cellSize = 0.05f;

        // 画在地形前面一点：相机在 -z 这边看着 +z，越小越靠前。
        const float WormZ = -0.2f, ShotZ = -0.3f, AimZ = -0.25f;
        // 准星线上相邻两个小方块隔几格。
        const int AimDotGap = 8;
        // 风力条：宽 160 格，正中在第 96 格、离场地上沿 34 格（`sim-dev` 的 `draw.rs`）。
        const int WindBarWidth = 160, WindBarCentreX = 96, WindBarY = 34;

        static readonly Color[] TeamColors =
        {
            new Color(0.9f, 0.2f, 0.2f), new Color(0.2f, 0.4f, 1f),
            new Color(1f, 0.9f, 0.2f), new Color(0.3f, 0.9f, 0.3f),
        };

        GameObject[] worms;
        GameObject[] shots;
        // 每队开局戴着的（下标 = 队伍）；null = 没拿到名册。
        string[][] worn;
        // hats[i]：第 i 只虫子头顶上那一排（一件一到两个方块）。表换了才重建（`SetWorn`），每帧只挪位置。
        GameObject[][] hats;
        // 准星线的那串小方块：第一次 `Sync` 建够满力那么长（175 格 ÷ 间隔 + 1），每帧只用前面那几个。
        GameObject[] aimDots;
        // 风力条（和开发窗口 `draw.rs` 同一条）：一条 160 格宽的底、一条从正中往左 / 右长出来的亮条（`Hud.BarPixels` 格）。每帧只挪亮条。
        GameObject windBack, windFill;
        readonly List<Material> materials = new List<Material>();

        // 联机那一路。
        public void Sync(OnlineSession session)
        {
            Sync(session.Match);
        }

        // 放录像那一路（也可以给任何拿着 `SimMatch` 的调用方）。
        public void Sync(SimMatch match)
        {
            if (worms == null)
            {
                worms = new GameObject[match.WormCapacity];
                shots = new GameObject[match.ProjectileCapacity];
                teamOf = new int[worms.Length];
                for (int i = 0; i < worms.Length; i++)
                {
                    teamOf[i] = match.Worm(i).Team;
                    worms[i] = Spawn(PrimitiveType.Sphere, "Worm " + i, cellSize * 1.5f, TeamColors[teamOf[i] % TeamColors.Length], WormZ);
                }
                for (int i = 0; i < shots.Length; i++)
                    shots[i] = Spawn(PrimitiveType.Cube, "Shot " + i, cellSize * 0.6f, Color.white, ShotZ);
            }
            for (int i = 0; i < worms.Length; i++)
            {
                WormView w = match.Worm(i);
                worms[i].SetActive(w.Alive != 0);
                if (w.Alive != 0)
                    worms[i].transform.localPosition = Board.CellToWorld(match, w.X + 0.5f, w.Y + 0.5f, cellSize) + Vector3.forward * WormZ;
            }
            if (hats == null && worn != null)
                BuildHats();
            // 装饰物跟着虫子走：一排以身体中线居中，件与件之间隔开一点。死掉的虫子那一排一起藏起来。
            if (hats != null)
            {
                for (int i = 0; i < hats.Length; i++)
                {
                    GameObject[] row = hats[i];
                    if (row == null)
                        continue;
                    for (int k = 0; k < row.Length; k++)
                    {
                        row[k].SetActive(worms[i].activeSelf);
                        if (worms[i].activeSelf)
                            row[k].transform.localPosition = worms[i].transform.localPosition +
                                new Vector3((k - (row.Length - 1) * 0.5f) * cellSize * 0.9f, cellSize * 1.1f, 0f);
                    }
                }
            }
            if (aimDots == null)
            {
                int most = (AimGuide.LengthOf(ushort.MaxValue) + AimDotGap - 1) / AimDotGap + 1;
                aimDots = new GameObject[most];
                float s = cellSize * 0.6f;
                for (int i = 0; i < aimDots.Length; i++)
                    aimDots[i] = SpawnBox("Aim dot " + i, new Vector3(s, s, s), Color.white);
            }
            // 第 k 个在第 k / n 段的末尾（n = 这条线分几段）：第 0 个在炮口、最后一个落在线尾上。
            AimGuide guide = AimGuide.Read(match);
            for (int i = 0; i < aimDots.Length; i++)
                aimDots[i].SetActive(false);
            if (guide.Visible)
            {
                int n = (guide.Length + AimDotGap - 1) / AimDotGap;
                for (int k = 0; k <= n; k++)
                {
                    float x = guide.FromX + (guide.ToX - guide.FromX) * (float)k / n;
                    float y = guide.FromY + (guide.ToY - guide.FromY) * (float)k / n;
                    aimDots[k].SetActive(true);
                    aimDots[k].transform.localPosition = Board.CellToWorld(match, x, y, cellSize) + Vector3.forward * AimZ;
                }
            }
            // 风力条贴在场地上沿（格子 16..176 × 32..36，和开发窗口同一个位置）；这一局没有风（上限 0）就整条不画。
            if (windBack == null)
            {
                windBack = SpawnBox("Wind", new Vector3(WindBarWidth * cellSize, 4 * cellSize, cellSize * 0.2f), new Color(0.25f, 0.25f, 0.3f));
                windFill = SpawnBox("Wind fill", new Vector3(cellSize, 4 * cellSize, cellSize * 0.2f), new Color(0.3f, 0.9f, 1f));
            }
            Vec2Fx wind = match.Wind();
            int bar = Hud.BarPixels(wind.X, wind.Y);
            bool windy = wind.Y > 0;
            windBack.SetActive(windy);
            windFill.SetActive(windy && bar != 0);
            if (windy)
            {
                Vector3 c = Board.CellToWorld(match, WindBarCentreX, WindBarY, cellSize) + Vector3.forward * AimZ;
                windBack.transform.localPosition = c;
                // 亮条从正中（格子 96）往风的那个方向长：中心落在 96 + bar / 2，长度 |bar| 格。
                windFill.transform.localPosition = Board.CellToWorld(match, WindBarCentreX + bar * 0.5f, WindBarY, cellSize) + Vector3.forward * AimZ;
                windFill.transform.localScale = new Vector3(System.Math.Abs(bar) * cellSize, 4 * cellSize, cellSize * 0.2f);
            }
            for (int i = 0; i < shots.Length; i++)
            {
                // 炮弹的位置是 Q16.16 定点数：小数点在第 16 位上。
                ProjectileView p = match.Projectile(i);
                shots[i].SetActive(p.Alive != 0);
                if (p.Alive != 0)
                    shots[i].transform.localPosition = Board.CellToWorld(match, p.X / 65536f, p.Y / 65536f, cellSize) + Vector3.forward * ShotZ;
            }
        }

        // 告诉画画的每一队开局戴着什么（`OnlineSession.Worn`）。表和上一张一样就什么都不做 —— 每帧都可以调。
        // 传 null 是"不戴了"。
        public void SetWorn(string[][] table)
        {
            if (SameWorn(worn, table))
                return;
            worn = table;
            hats = null;
            // 虫子还没建（`Sync` 没跑过）的话，`Sync` 建完虫子会自己建那一排。
            if (worms != null)
                BuildHats();
        }

        static bool SameWorn(string[][] a, string[][] b)
        {
            if (a == null || b == null)
                return a == b;
            if (a.Length != b.Length)
                return false;
            for (int i = 0; i < a.Length; i++)
            {
                if (a[i] == null || b[i] == null)
                {
                    if (a[i] != b[i])
                        return false;
                    continue;
                }
                if (a[i].Length != b[i].Length)
                    return false;
                for (int k = 0; k < a[i].Length; k++)
                    if (a[i][k] != b[i][k])
                        return false;
            }
            return true;
        }

        // 按表重建每一排。队伍按槽位记在 `teamOf` 里（`Sync` 建虫子时填）。皮肤类的装饰物没有几何体：把那只虫子的球
        // 调成队色和装饰物颜色的一半一半；重建时先都调回队色，不戴了就恢复原样。
        void BuildHats()
        {
            if (hats != null)
            {
                foreach (GameObject[] row in hats)
                    if (row != null)
                        foreach (GameObject g in row)
                            Destroy(g);
            }
            hats = new GameObject[worms.Length][];
            for (int i = 0; i < worms.Length; i++)
            {
                int team = teamOf[i];
                Renderer ball = worms[i].GetComponent<Renderer>();
                if (ball != null && ball.material != null)
                    ball.material.color = TeamColors[team % TeamColors.Length];
                string[] ids = Hats.OfTeam(worn, team);
                var row = new List<GameObject>();
                foreach (string id in ids)
                {
                    Hat h = Hats.Of(id);
                    Color c = PaletteColor(h.Colour);
                    float s = cellSize * 0.5f;
                    switch (h.Kind)
                    {
                        case HatKind.Hat:
                            row.Add(SpawnBox("Hat brim " + i, new Vector3(2.2f * s, 0.3f * s, 2.2f * s), c));
                            row.Add(SpawnBox("Hat crown " + i, new Vector3(1.2f * s, 1.0f * s, 1.2f * s), c));
                            break;
                        case HatKind.Cross:
                            row.Add(SpawnBox("Cross up " + i, new Vector3(0.3f * s, 2.0f * s, 0.3f * s), c));
                            row.Add(SpawnBox("Cross arm " + i, new Vector3(1.6f * s, 0.3f * s, 0.3f * s), c));
                            break;
                        case HatKind.Ring:
                            Renderer r = worms[i].GetComponent<Renderer>();
                            if (r != null && r.material != null)
                                r.material.color = new Color(
                                    (TeamColors[team % TeamColors.Length].r + c.r) * 0.5f,
                                    (TeamColors[team % TeamColors.Length].g + c.g) * 0.5f,
                                    (TeamColors[team % TeamColors.Length].b + c.b) * 0.5f);
                            break;
                        default:
                            row.Add(SpawnBox("Trinket " + i, new Vector3(0.6f * s, 0.6f * s, 0.6f * s), c));
                            break;
                    }
                }
                hats[i] = row.ToArray();
            }
        }

        // 虫子的队伍按槽位记一份（`Sync` 第一次建虫子时填）：`BuildHats` 从 `SetWorn` 进来时手里没有 `Match`。
        int[] teamOf;

        static Color PaletteColor(int index)
        {
            int c = Hats.Palette[index % Hats.Palette.Length];
            return new Color(((c >> 16) & 255) / 255f, ((c >> 8) & 255) / 255f, (c & 255) / 255f);
        }

        // 一个任意尺寸的方块（装饰物用），和球一样挂在画画的这个物件下、藏起来等 `Sync` 挪位置。
        GameObject SpawnBox(string name, Vector3 scale, Color color)
        {
            var g = GameObject.CreatePrimitive(PrimitiveType.Cube);
            g.name = name;
            g.transform.SetParent(transform, false);
            g.transform.localScale = scale;
            g.transform.localPosition = Vector3.forward * WormZ;
            Collider collider = g.GetComponent<Collider>();
            if (collider != null)
                Destroy(collider);
            Material mat = ColorMaterial(color);
            if (mat != null)
            {
                materials.Add(mat);
                g.GetComponent<Renderer>().material = mat;
            }
            g.SetActive(false);
            return g;
        }

        // Unity 自带的几何体带着一个碰撞体，画图用不上，摘掉。
        GameObject Spawn(PrimitiveType kind, string name, float size, Color color, float z)
        {
            var g = GameObject.CreatePrimitive(kind);
            g.name = name;
            g.transform.SetParent(transform, false);
            g.transform.localScale = new Vector3(size, size, size);
            g.transform.localPosition = Vector3.forward * z;
            Collider collider = g.GetComponent<Collider>();
            if (collider != null)
                Destroy(collider);
            Material mat = ColorMaterial(color);
            if (mat != null)
            {
                materials.Add(mat);
                g.GetComponent<Renderer>().material = mat;
            }
            g.SetActive(false);
            return g;
        }

        // 内置管线叫 Unlit/Color，URP 那个 Unlit 的颜色字段名不一样但 `material.color` 两边都认。
        static Material ColorMaterial(Color c)
        {
            Shader shader = Shader.Find("Unlit/Color");
            if (shader == null)
                shader = Shader.Find("Universal Render Pipeline/Unlit");
            if (shader == null)
                return null;
            var m = new Material(shader);
            m.color = c;
            return m;
        }

        void OnDestroy()
        {
            // 脚本 new 出来的材质不跟 GameObject 一起走，得自己收。
            for (int i = 0; i < materials.Count; i++)
                Destroy(materials[i]);
            materials.Clear();
        }
    }
}
