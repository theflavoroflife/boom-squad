package worms

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// ── 版本归档（OVERVIEW §16.1）─────────────────────────────────────────
//
// 一份录像头部写着录它时那个 sim 的 `abi_version`（偏移 8）。放它的人要加载**那一份**
// wasm，不是手边最新的那份 —— 用新版物理跑旧版输入，播出来的不是当时那一局，而 sim
// 自己的闸（`ReplayHeader::validate`）会在加载之后拒绝。这一层是闸之前的那一步：
// 按头部挑文件。
//
// 归档就是一个目录，一个版本一个文件：`sim_ffi-v<N>.wasm`。`scripts/sim-archive.sh`
// 在改 `SIM_VERSION` **之前**把当时那份 wasm 放进去；今天归档里只有当前这一个版本，
// 所以本机能验的只有"挑文件"这一步，"旧 wasm 放旧录像"要等下一次升版本。

// hdrAbiVersion 是 `.wrpl` 头部里 `abi_version`（u32）的偏移。和 `record.go` 里那几个
// 一样是手抄的：magic 4 + format_ver 2 + pad 2。
const hdrAbiVersion = 8

// PeekAbiVersion 读一份录像头部里"录它时那个 sim 的版本"。只看头 12 个字节，不装 wasm。
func PeekAbiVersion(file []byte) (uint32, error) {
	if len(file) < hdrAbiVersion+4 {
		return 0, fmt.Errorf("worms: the recording is %d bytes, the abi_version alone needs %d", len(file), hdrAbiVersion+4)
	}
	if string(file[:4]) != "WRPL" {
		return 0, fmt.Errorf("worms: the recording starts with %q, not \"WRPL\"", file[:4])
	}
	return binary.LittleEndian.Uint32(file[hdrAbiVersion:]), nil
}

// ArchivePath 是版本 `abi` 在归档目录 `dir` 里的文件名。
func ArchivePath(dir string, abi uint32) string {
	return filepath.Join(dir, fmt.Sprintf("sim_ffi-v%d.wasm", abi))
}

// LoadForReplay 按一份录像的头部挑 wasm 并编译：
//   - 归档里有这个版本的文件 → 加载它（返回的 `from` 是归档里那条路径）；
//   - 归档里没有、而录像就是当前版本 → 退回 `current`（`-wasm` 那份）；
//   - 归档里没有、录像又是别的版本 → 报错，**不**拿当前那份去试。
//
// `hdr` 是整份录像的开头（至少 12 字节）。
func LoadForReplay(ctx context.Context, current, archive string, hdr []byte) (mod *simhost.Module, from string, err error) {
	abi, err := PeekAbiVersion(hdr)
	if err != nil {
		return nil, "", err
	}
	p := ArchivePath(archive, abi)
	if _, statErr := os.Stat(p); statErr == nil {
		mod, err = simhost.Load(ctx, p)
		return mod, p, err
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, "", fmt.Errorf("worms: archive %s: %w", p, statErr)
	}
	if abi != SimVersion {
		return nil, "", fmt.Errorf("worms: the recording was made by sim %d and the archive has no %s; "+
			"archive that wasm with scripts/sim-archive.sh before bumping SIM_VERSION", abi, filepath.Base(p))
	}
	mod, err = simhost.Load(ctx, current)
	return mod, current, err
}
