package main

// 每一局的地图。`-map-seed` 给一个十六进制的种子就是每一局都那一张图（空 = golden 那张）；
// `-map-seed random` 是每一局现抽一张 —— Worms 这类游戏的地图本来就该局局不同。
//
// 种子的最高字节是图的种类（`sim::terrain::MapKind::of`：1 = 岛屿，其他 = 经典），低 56 位是这张图的随机数；
// 种子经开局契约（roomd 的 `-map-seed` / battle 的 `map_seed`）到房间，房间放进 Welcome，每个客户端和录像
// 都从同一个种子长出同一张图 —— 抽在哪儿不重要，重要的是只抽一次、开局之后不再变。

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
)

// randomSeed 是 `-map-seed random`。
const randomSeed = "random"

// parseMapKinds 读 `-map-kinds`：逗号隔开的图的种类（种子的最高字节），`0` = 经典、`1` = 岛屿。
func parseMapKinds(s string) ([]uint64, error) {
	var kinds []uint64
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		v, err := strconv.ParseUint(f, 10, 8)
		if err != nil {
			return nil, fmt.Errorf("%q is not a map kind (a byte)", f)
		}
		kinds = append(kinds, v)
	}
	if len(kinds) == 0 {
		return nil, fmt.Errorf("no map kind given")
	}
	return kinds, nil
}

// mapSeedFor 是这一局的 `-map-seed`（十六进制、不带前缀；roomd 和 battle 都这么收）。
// `-map-seed random`：现抽一个 —— 种类从 `-map-kinds` 里等概率挑，低 56 位随机；别的值原样给每一局。
func (l *launcher) mapSeedFor() (string, error) {
	if l.mapSeed != randomSeed {
		return l.mapSeed, nil
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("random map seed: %w", err)
	}
	kind := l.mapKinds[int(buf[0])%len(l.mapKinds)]
	var low uint64
	for _, b := range buf[1:] {
		low = low<<8 | uint64(b)
	}
	return strconv.FormatUint(kind<<56|low, 16), nil
}

// showSeed 是日志里种子的写法（`0x…`，和客户端 Welcome 那一行 `map=%#x` 一个样）；空 = golden。
func showSeed(arg string) string {
	if arg == "" {
		return "golden"
	}
	return "0x" + strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(arg, "0x"), "0X"))
}
