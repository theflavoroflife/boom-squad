#if UNITY_EDITOR
using UnityEditor;
using UnityEditor.SceneManagement;
using UnityEngine;

namespace BoomSquad
{
    // 一个能直接 Play 的场景：正交相机框住整张地形（1024 × 512 格 × `cellSize` 0.05 = 51.2 × 25.6 个世界单位），
    // 一个空物体挂 `BoomSquadRunner`（勾 `hotSeat`、对手是 bot），下面两个子物体挂着画画的 `TerrainPainter` /
    // `WormDrawer`（Runner 的 `terrain` / `worms` 指向它们；不挂的话能 Play 但屏幕上什么都没有）。虫子、准星、
    // 风力条是 `Start()` 之后 `WormDrawer` 自己建的，场景里不用先摆。
    //
    // 菜单：Boom Squad → Make hot-seat scene。仓库里已经带了一份生成好的（`Scenes/HotSeat.unity`），
    // 这个脚本是为了那一版对不上（Unity 升了、序列化格式变了）时一键重做，也让"场景里到底有什么"是代码说的。
    public static class HotSeatScene
    {
        public const string Path = "Assets/BoomSquad/Scenes/HotSeat.unity";
        public const float CellSize = 0.05f;
        public const float CellsWide = 1024f, CellsHigh = 512f;

        [MenuItem("Boom Squad/Make hot-seat scene")]
        public static void Make()
        {
            var scene = EditorSceneManager.NewScene(NewSceneSetup.EmptyScene, NewSceneMode.Single);

            var cam = new GameObject("Main Camera");
            var camera = cam.AddComponent<Camera>();
            camera.orthographic = true;
            camera.orthographicSize = CellsHigh * CellSize * 0.5f + 1f;
            camera.clearFlags = CameraClearFlags.SolidColor;
            camera.backgroundColor = new Color(0.08f, 0.10f, 0.16f);
            cam.transform.position = new Vector3(CellsWide * CellSize * 0.5f, CellsHigh * CellSize * 0.5f, -10f);
            cam.tag = "MainCamera";
            cam.AddComponent<AudioListener>();

            var rig = new GameObject("BoomSquad");
            var runner = rig.AddComponent<BoomSquadRunner>();

            // 两个画画的挂在 Runner 下面：位置都是按格子算的，物体自己停在原点。
            var terrain = Child(rig, "Terrain").AddComponent<TerrainPainter>();
            var worms = Child(rig, "Worms").AddComponent<WormDrawer>();

            // 用序列化对象改，不走反射：这些字段都是 private [SerializeField]。
            var so = new SerializedObject(runner);
            so.FindProperty("hotSeat").boolValue = true;
            so.FindProperty("terrain").objectReferenceValue = terrain;
            so.FindProperty("worms").objectReferenceValue = worms;
            so.ApplyModifiedPropertiesWithoutUndo();

            EditorSceneManager.SaveScene(scene, Path);
            Debug.Log("BoomSquad: wrote " + Path + " (camera + BoomSquadRunner + TerrainPainter + WormDrawer, hotSeat on). Press Play.");
        }

        static GameObject Child(GameObject parent, string name)
        {
            var go = new GameObject(name);
            go.transform.SetParent(parent.transform, false);
            return go;
        }
    }
}
#endif
