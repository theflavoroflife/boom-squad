package simhost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// WasmRelPath 是 `cargo build --release -p sim-ffi --target
// wasm32-unknown-unknown` 的产物位置，相对仓库根。
//
// 这个常量在 `.gitlab-ci.yml` 的 `wasm:build` artifact 列表里有一份
// 字面量的孪生。两边不一致的症状是 `roomd` 在 CI 里找不到文件而在本地
// 能跑 —— 所以那边也写了一句为什么路径必须一致。
const WasmRelPath = "target/wasm32-unknown-unknown/release/sim_ffi.wasm"

// RepoRoot 从当前目录往上找 `Cargo.toml`。
//
// 于是 `go run ./hosts/roomd` 和 `cd hosts/roomd && go run .` 等价。
// 找不到就返回 "."，让后面那次 `os.ReadFile` 去报一个带路径的错 ——
// 在这里 die 的话，错误信息里不会有人想知道的那个路径。
func RepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}

// DefaultWasmPath 是 `-wasm` 的默认值。
func DefaultWasmPath() string { return filepath.Join(RepoRoot(), WasmRelPath) }

// Load 读一份 wasm 并编译它。
//
// **编译一次，每房间一个实例**（§7.2 第三层）。所以进程里只该调一次
// 这个函数，而每个房间调一次 `Module.Instance`。
func Load(ctx context.Context, path string) (*Module, error) {
	code, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("simhost: cannot read %s: %w\n"+
			"  build it with: cargo build --release -p sim-ffi "+
			"--target wasm32-unknown-unknown", path, err)
	}
	return Compile(ctx, code)
}
