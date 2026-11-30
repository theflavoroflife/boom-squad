// Package content 是游戏内容文件的唯一入口（今天只有装饰物 id 表）。
//
// 内容是**数据**，不是代码：它们在仓库根的 `content/` 目录里，嵌进用到它们的
// 二进制。改内容不需要改任何 Go 代码 —— 但有规矩，见各个文件的头注释。
package content

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed cosmetics.txt
var cosmeticsTxt string

// Cosmetics 是装饰物 id 表。**下标就是 bitset 里的 bit 下标**（OVERVIEW §20.6）。
//
// 永久 append-only：`scripts/append-only.sh` 在 CI 里拿上一个提交的
// `cosmetics.txt` 来比，不是前缀就红。
var Cosmetics = mustParse(cosmeticsTxt)

func mustParse(txt string) []string {
	ids, err := Parse(txt)
	if err != nil {
		panic(err)
	}
	return ids
}

// Parse 解一份 id 表：一行一个，`#` 开头是注释，空行跳过。重复的 id 是错误。
func Parse(txt string) ([]string, error) {
	var ids []string
	seen := map[string]int{}
	for i, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsAny(line, " \t") {
			return nil, fmt.Errorf("cosmetics.txt:%d: an id has no spaces: %q", i+1, line)
		}
		if prev, dup := seen[line]; dup {
			return nil, fmt.Errorf("cosmetics.txt:%d: %q is already bit %d", i+1, line, prev)
		}
		seen[line] = len(ids)
		ids = append(ids, line)
	}
	return ids, nil
}

// CosmeticBit 是一个 id 的 bit 下标。不存在返回 -1。
func CosmeticBit(id string) int {
	for i, c := range Cosmetics {
		if c == id {
			return i
		}
	}
	return -1
}
