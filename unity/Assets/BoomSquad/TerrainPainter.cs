using System.Collections.Generic;
using UnityEngine;

namespace BoomSquad
{
    // 一个 sim 格子在 Unity 世界里的位置：sim 的 y 朝下（屏幕坐标），Unity 的 y 朝上，所以整体上下翻一次。
    // 原点在地图左下角，一个格子 cellSize 个世界单位。
    public static class Board
    {
        public static Vector3 CellToWorld(SimMatch match, float x, float y, float cellSize)
        {
            TerrainRect b = match.MapBounds;
            return new Vector3((x - b.X0) * cellSize, (b.Y1 - 1 - (y - b.Y0)) * cellSize, 0f);
        }
    }

    // 把 `SimMatch` 里的地形画成一张贴图：一个格子一个像素，亮度 = 密度（>= `SolidThreshold` 的是实心）。
    //
    //   第一帧        整张画（`ReadTerrain(MapBounds)`）
    //   装过快照      整张重画（`RoomClient.TerrainDirty`，画完清掉）
    //   每一帧        只重画这一帧挖掉的那几块（`RoomClient.CarvedThisFrame`，矩形是 sim 自己报的；
    //                 放录像那一路是 `ReplayPlayer.CarvedThisFrame`，没有快照所以不会整体脏）
    //
    // "哪几块该重画"是 `RoomClient` 的事，那边有 Go 测试对着真跑的一局验；这里只有 Unity 的那几行：
    // 一张 `Texture2D` 铺在一个 Quad 上，用的 API（CreatePrimitive / SetPixels32 / Shader.Find）十年没变过。
    // 本机没装 Unity，这个文件没有在编辑器里编过、跑过（README「没验的」）。
    public sealed class TerrainPainter : MonoBehaviour
    {
        [Tooltip("一个 sim 格子在世界里多大")]
        [SerializeField] float cellSize = 0.05f;

        Texture2D texture;
        Material material;
        byte[] cells;

        // 画图用的 Quad：一个格子一个像素，所以是 Point 采样、不要 mipmap。
        static Texture2D NewTexture(int w, int h)
        {
            var t = new Texture2D(w, h, TextureFormat.RGBA32, false);
            t.filterMode = FilterMode.Point;
            t.wrapMode = TextureWrapMode.Clamp;
            return t;
        }

        // 内置管线叫 Unlit/Texture，URP 那个 Unlit 的主贴图字段名不一样但 `mainTexture` 两边都认。
        static Material NewMaterial()
        {
            Shader shader = Shader.Find("Unlit/Texture");
            if (shader == null)
                shader = Shader.Find("Universal Render Pipeline/Unlit");
            if (shader == null)
                return null;
            return new Material(shader);
        }

        // 联机那一路：挖过的块和"整体脏了"都在 `RoomClient` 上；画完把脏标记清掉（块是 `RoomClient.Pump` 开头清的）。
        public void Sync(OnlineSession session)
        {
            Sync(session.Match, session.Room.CarvedThisFrame, session.Room.TerrainDirty);
            session.Room.TerrainDirty = false;
        }

        // 放录像那一路（`BoomSquadRunner` 填了 `replayFile`）：`ReplayPlayer.CarvedThisFrame`，`dirty` 传 false。
        public void Sync(SimMatch match, List<TerrainRect> carved, bool dirty)
        {
            TerrainRect b = match.MapBounds;
            if (texture == null)
            {
                texture = NewTexture(b.Width, b.Height);
                cells = new byte[checked(b.Width * b.Height)];
                var quad = GameObject.CreatePrimitive(PrimitiveType.Quad);
                quad.name = "Terrain";
                Collider collider = quad.GetComponent<Collider>();
                if (collider != null)
                    Destroy(collider);
                quad.transform.SetParent(transform, false);
                quad.transform.localScale = new Vector3(b.Width * cellSize, b.Height * cellSize, 1f);
                quad.transform.localPosition = new Vector3(b.Width * cellSize / 2, b.Height * cellSize / 2, 0f);
                material = NewMaterial();
                if (material != null)
                {
                    material.mainTexture = texture;
                    quad.GetComponent<Renderer>().material = material;
                }
                else
                {
                    Debug.LogWarning("TerrainPainter: no Unlit shader found — the terrain quad will be pink");
                }
                Paint(match, b);
                texture.Apply(false, false);
                return;
            }
            bool changed = false;
            if (dirty)
            {
                Paint(match, b);
                changed = true;
            }
            // 挖掉的矩形会在下一帧的 CarvedThisFrame 里消失，所以这一帧就得画。
            for (int i = 0; i < carved.Count; i++)
            {
                Paint(match, carved[i]);
                changed = true;
            }
            if (changed)
                texture.Apply(false, false);
        }

        // 把 sim 坐标里的一块读出来写进贴图。sim 的行从 Y0 往下数，贴图的行从下往上数，所以块内上下翻。
        void Paint(SimMatch match, TerrainRect r)
        {
            TerrainRect b = match.MapBounds;
            int w = r.Width, h = r.Height;
            if (w == 0 || h == 0)
                return;
            int need = checked(w * h);
            if (cells.Length < need)
                cells = new byte[need];
            match.ReadTerrain(r, cells);
            var block = new Color32[need];
            for (int row = 0; row < h; row++)
            {
                int src = (h - 1 - row) * w;       // 贴图的第 row 行（自下而上）= sim 的倒数第 row 行
                int dst = row * w;
                for (int col = 0; col < w; col++)
                {
                    byte v = cells[src + col];
                    block[dst + col] = new Color32(v, v, v, 255);
                }
            }
            texture.SetPixels32(r.X0 - b.X0, b.Y1 - r.Y1, w, h, block);
        }

        void OnDestroy()
        {
            // 脚本 new 出来的贴图和材质不跟 GameObject 一起走，得自己收。
            if (texture != null)
                Destroy(texture);
            if (material != null)
                Destroy(material);
        }
    }
}
