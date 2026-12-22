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
// 本机没 Unity、编不了编辑器脚本，这里能钉的是它最容易坏的三处：
//   - 相机和挂 `BoomSquadRunner` 的物体都在，`hotSeat: 1`（不勾就什么都不会发生）；
//   - `m_Script` 的 guid 必须等于 `BoomSquadRunner.cs.meta` 里那一个 —— 对不上就是 "Missing Script"；
//   - 场景里写的字段名必须是 runner 真有的 `[SerializeField]` 字段（改了名 Unity 会静默丢掉那个值）。
//
// 真的"在编辑器里打开它按 Play"要用户来（README「第一次打开 Unity」）。
func TestHotSeatSceneIsPlayable(t *testing.T) {
	root := simhost.RepoRoot()
	scene, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", "Scenes", "HotSeat.unity"))
	if err != nil {
		t.Fatal(err)
	}
	yaml := string(scene)
	for _, want := range []string{"m_Name: Main Camera", "m_Name: BoomSquad", "orthographic: 1", "hotSeat: 1", "hotSeatOpponentBot: 1"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("the scene has no %q:\n%s", want, yaml)
		}
	}
	meta, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", "BoomSquadRunner.cs.meta"))
	if err != nil {
		t.Fatal(err)
	}
	guid := regexp.MustCompile(`guid: ([0-9a-f]{32})`).FindStringSubmatch(string(meta))
	if guid == nil {
		t.Fatalf("BoomSquadRunner.cs.meta has no guid:\n%s", meta)
	}
	if !strings.Contains(yaml, "m_Script: {fileID: 11500000, guid: "+guid[1]+", type: 3}") {
		t.Fatalf("the scene's m_Script guid does not match BoomSquadRunner.cs.meta (%s) -- Unity would show Missing Script", guid[1])
	}
	// 场景里写的每个字段都得是 runner 的序列化字段。
	runner, err := os.ReadFile(filepath.Join(root, "unity", "Assets", "BoomSquad", "BoomSquadRunner.cs"))
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]bool{}
	// 字段前面可能有一行 `[Tooltip(...)]`（在 `[SerializeField]` 之前或之后）。
	for _, m := range regexp.MustCompile(`(?:\[(?:Tooltip|Range|Header)\b[^\n]*\]\s*)*\[SerializeField\](?:\s*\[(?:Tooltip|Range|Header)\b[^\n]*\]\s*)*[^\n]*?\b(string|bool|ulong|int|float|KeyCode)\s+(\w+)\s*[=;]`).FindAllStringSubmatch(string(runner), -1) {
		fields[m[2]] = true
	}
	body := yaml[strings.Index(yaml, "MonoBehaviour:"):]
	for _, line := range strings.Split(body, "\n") {
		kv := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(kv) != 2 || strings.HasPrefix(kv[0], "m_") || kv[0] == "" || strings.HasPrefix(line, "---") || kv[0] == "MonoBehaviour" {
			continue
		}
		if !fields[kv[0]] {
			t.Fatalf("the scene sets %q, which is not a [SerializeField] of BoomSquadRunner -- Unity would silently drop it", kv[0])
		}
	}
}
