package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 仓库里带了一份能直接 Play 的场景（`Assets/BoomSquad/Scenes/HotSeat.unity`，`Editor/HotSeatScene.cs` 生成的那一版）。
// 本机没 Unity、编不了编辑器脚本，这里能钉的是它最容易坏的几处：
//   - 相机、挂 `BoomSquadRunner` 的物体、挂 `TerrainPainter` / `WormDrawer` 的两个物体都在，`hotSeat: 1`；
//   - `m_Script` 的 guid 必须能在仓库里的 `.cs.meta` 找到 —— 对不上就是 "Missing Script"；
//   - 场景里写的字段名必须是那个脚本真有的 `[SerializeField]` 字段（改了名 Unity 会静默丢掉那个值）；
//   - Runner 的 `terrain` / `worms` 得指向挂着对应组件的物体（不挂能 Play，但屏幕上空）。
//
// 真的"在编辑器里打开它按 Play"要用户来（README「第一次打开 Unity」）。
func TestHotSeatSceneIsPlayable(t *testing.T) {
	root := simhost.RepoRoot()
	scene, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", "Scenes", "HotSeat.unity"))
	if err != nil {
		t.Fatal(err)
	}
	yaml := string(scene)
	for _, want := range []string{"m_Name: Main Camera", "m_Name: BoomSquad", "m_Name: Terrain", "m_Name: Worms", "orthographic: 1", "hotSeat: 1", "hotSeatOpponentBot: 1"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("the scene has no %q:\n%s", want, yaml)
		}
	}

	// 脚本名 -> guid（三个挂进场景的脚本）。场景里出现的 guid 必须都在这张表里。
	guidOf := map[string]string{}
	for _, name := range []string{"BoomSquadRunner", "TerrainPainter", "WormDrawer"} {
		meta, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", name+".cs.meta"))
		if err != nil {
			t.Fatal(err)
		}
		g := regexp.MustCompile(`guid: ([0-9a-f]{32})`).FindStringSubmatch(string(meta))
		if g == nil {
			t.Fatalf("%s.cs.meta has no guid:\n%s", name, meta)
		}
		guidOf[name] = g[1]
	}

	// MonoBehaviour 块：guid -> 块。
	blocks := map[string]string{}
	for _, doc := range strings.Split(yaml, "--- !u!") {
		if !strings.HasPrefix(doc, "114 &") {
			continue
		}
		body := doc[strings.Index(doc, "MonoBehaviour:"):]
		g := regexp.MustCompile(`m_Script: \{fileID: 11500000, guid: ([0-9a-f]{32}), type: 3\}`).FindStringSubmatch(body)
		if g == nil {
			t.Fatalf("a MonoBehaviour block has no m_Script:\n%s", body)
		}
		known := false
		for _, guid := range guidOf {
			if guid == g[1] {
				known = true
			}
		}
		if !known {
			t.Fatalf("the scene references script guid %s, which is none of the tracked .cs.meta files -- Missing Script", g[1])
		}
		blocks[g[1]] = body
	}

	for name, guid := range guidOf {
		block, ok := blocks[guid]
		if !ok {
			t.Fatalf("no object in the scene carries %s", name)
		}
		src, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", name+".cs"))
		if err != nil {
			t.Fatal(err)
		}
		fields := serializedFields(string(src))
		if len(fields) == 0 {
			t.Fatalf("found no [SerializeField] in %s.cs -- the regex is stale", name)
		}
		for _, line := range strings.Split(block, "\n") {
			kv := strings.SplitN(strings.TrimSpace(line), ":", 2)
			if len(kv) != 2 || kv[0] == "MonoBehaviour" || strings.HasPrefix(kv[0], "m_") || kv[0] == "" {
				continue
			}
			if !fields[kv[0]] {
				t.Fatalf("the scene sets %q on %s, which is not a [SerializeField] of that script -- Unity would silently drop it", kv[0], name)
			}
		}
	}

	// Runner 的 terrain / worms 指向挂着对应组件的物体：fileID -> 组件 guid。
	// 场景里画画的两个物体各自只有（Transform + 一个 MonoBehaviour），所以引用的 fileID 就是那个组件。
	refs := regexp.MustCompile(`\b(terrain|worms): \{fileID: (\d+)\}`)
	for _, m := range refs.FindAllStringSubmatch(blocks[guidOf["BoomSquadRunner"]], -1) {
		want := map[string]string{"terrain": guidOf["TerrainPainter"], "worms": guidOf["WormDrawer"]}[m[1]]
		header := "--- !u!114 &" + m[2] + "\n"
		if !strings.Contains(yaml, header) {
			t.Fatalf("runner.%s points at fileID %s, which is not a component in the scene", m[1], m[2])
		}
		i := strings.Index(yaml, header)
		end := i + 600
		if end > len(yaml) {
			end = len(yaml)
		}
		if !strings.HasPrefix(yaml[i+len(header):], "MonoBehaviour:") || !strings.Contains(yaml[i:end], "guid: "+want) {
			t.Fatalf("runner.%s points at fileID %s, which does not carry %s", m[1], m[2], want)
		}
	}
}

// `[SerializeField]` 的字段名（`[SerializeField]` 前后可能隔着 `[Tooltip(...)]` 之类的行；可以没有初值）。
func serializedFields(src string) map[string]bool {
	fields := map[string]bool{}
	re := regexp.MustCompile(`(?:\[(?:Tooltip|Range|Header)\b[^\n]*\]\s*)*\[SerializeField\](?:\s*\[(?:Tooltip|Range|Header)\b[^\n]*\]\s*)*[^\n]*?\b\w+\s+(\w+)\s*[=;]`)
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		fields[m[1]] = true
	}
	return fields
}
