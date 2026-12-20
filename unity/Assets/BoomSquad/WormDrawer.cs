using System.Collections.Generic;
using UnityEngine;

namespace BoomSquad
{
    // 把 `SimMatch` 里的虫子和炮弹画出来：每个槽位一个 Unity 自带的几何体，每帧按 sim 里的位置挪一下，
    // 死掉的虫子 / 没在飞的炮弹藏起来。没有动画、没有贴图 —— 先能看见谁在哪、炮弹往哪飞。
    //
    // 位置全部来自 `Match.Worm(i)` / `Match.Projectile(i)`（sim 写出来的视图，不是猜的）；"每帧调一次"是
    // `BoomSquadRunner.Update` 的事。本机没装 Unity，这个文件没有在编辑器里编过、跑过（README「没验的」）。
    public sealed class WormDrawer : MonoBehaviour
    {
        [Tooltip("一个 sim 格子在世界里多大（要和 TerrainPainter 的一样）")]
        [SerializeField] float cellSize = 0.05f;

        // 画在地形前面一点：相机在 -z 这边看着 +z，越小越靠前。
        const float WormZ = -0.2f, ShotZ = -0.3f;

        static readonly Color[] TeamColors =
        {
            new Color(0.9f, 0.2f, 0.2f), new Color(0.2f, 0.4f, 1f),
            new Color(1f, 0.9f, 0.2f), new Color(0.3f, 0.9f, 0.3f),
        };

        GameObject[] worms;
        GameObject[] shots;
        readonly List<Material> materials = new List<Material>();

        public void Sync(OnlineSession session)
        {
            SimMatch match = session.Match;
            if (worms == null)
            {
                worms = new GameObject[match.WormCapacity];
                shots = new GameObject[match.ProjectileCapacity];
                for (int i = 0; i < worms.Length; i++)
                    worms[i] = Spawn(PrimitiveType.Sphere, "Worm " + i, cellSize * 1.5f, TeamColors[match.Worm(i).Team % TeamColors.Length], WormZ);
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
            for (int i = 0; i < shots.Length; i++)
            {
                // 炮弹的位置是 Q16.16 定点数：小数点在第 16 位上。
                ProjectileView p = match.Projectile(i);
                shots[i].SetActive(p.Alive != 0);
                if (p.Alive != 0)
                    shots[i].transform.localPosition = Board.CellToWorld(match, p.X / 65536f, p.Y / 65536f, cellSize) + Vector3.forward * ShotZ;
            }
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
