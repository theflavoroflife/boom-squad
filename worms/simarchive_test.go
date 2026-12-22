package worms

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 版本归档（OVERVIEW §16.1）：一份录像头部写着录它时那个 sim 的 `abi_version`（偏移 8），
// 放它的人要加载**那一份** wasm，不是手边最新的那份 —— 用新版物理跑旧版输入，播出来的
// 不是当时那一局。这一组钉的是"按头部挑文件"这一步：
//   - `PeekAbiVersion` 从文件里读出那个数（magic 不对、文件比头部短都是错）；
//   - `ArchivePath` 把版本号拼成一个固定的文件名，同一目录下不同版本不打架；
//   - `LoadForReplay` 按它挑文件：归档里有就用归档的，没有、而且就是当前版本，退回手边那份。
//
// 真的"用旧版 wasm 放旧版录像"在本机验不了（归档里今天只有当前这一个版本）—— 那是
// `scripts/sim-archive.sh` 第一次改 `SIM_VERSION` 之后才有的事。这里能钉的是挑文件的逻辑。
func TestPeekAbiVersionReadsTheHeader(t *testing.T) {
	hdr := make([]byte, 128)
	copy(hdr, "WRPL")
	binary.LittleEndian.PutUint32(hdr[8:], 7)
	abi, err := PeekAbiVersion(hdr)
	if err != nil || abi != 7 {
		t.Fatalf("PeekAbiVersion = %d, %v; want 7, nil", abi, err)
	}

	if _, err := PeekAbiVersion(nil); err == nil {
		t.Fatal("an empty file must be refused")
	}
	// 只读头 12 个字节（magic + abi_version），不要求整份头部都在。
	if abi, err := PeekAbiVersion(hdr[:12]); err != nil || abi != 7 {
		t.Fatalf("PeekAbiVersion on 12 bytes = %d, %v; want 7, nil", abi, err)
	}
	if _, err := PeekAbiVersion(hdr[:11]); err == nil {
		t.Fatal("a file shorter than abi_version must be refused")
	}
	bad := append([]byte(nil), hdr...)
	copy(bad, "WRPX")
	if _, err := PeekAbiVersion(bad); err == nil {
		t.Fatal("a wrong magic must be refused")
	}
}

func TestArchivePathIsOneFilePerVersion(t *testing.T) {
	if got, want := ArchivePath(filepath.Join("a", "b"), 3), filepath.Join("a", "b", "sim_ffi-v3.wasm"); got != want {
		t.Fatalf("ArchivePath = %q, want %q", got, want)
	}
	if ArchivePath("d", 2) == ArchivePath("d", 3) {
		t.Fatal("two versions must not share one file")
	}
}

// 归档里有那一份就用它（版本 7 的文件），不管 `-wasm` 指的是哪份。
func TestLoadForReplayPrefersTheArchive(t *testing.T) {
	dir := t.TempDir()
	arch := t.TempDir()
	current := filepath.Join(dir, "sim_ffi.wasm")
	src, err := os.ReadFile(simhost.DefaultWasmPath())
	if err != nil {
		t.Skipf("no wasm built: %v", err)
	}
	if err := os.WriteFile(current, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ArchivePath(arch, SimVersion), src, 0o644); err != nil {
		t.Fatal(err)
	}
	hdr := make([]byte, 128)
	copy(hdr, "WRPL")
	binary.LittleEndian.PutUint32(hdr[8:], SimVersion)

	ctx := context.Background()
	mod, from, err := LoadForReplay(ctx, current, arch, hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(ctx)
	if from != ArchivePath(arch, SimVersion) {
		t.Fatalf("loaded %q, want the archived copy %q", from, ArchivePath(arch, SimVersion))
	}
}

// 归档里没有、而录像就是当前版本：退回 `-wasm` 那份，照旧放。
func TestLoadForReplayFallsBackToTheCurrentWasm(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "sim_ffi.wasm")
	src, err := os.ReadFile(simhost.DefaultWasmPath())
	if err != nil {
		t.Skipf("no wasm built: %v", err)
	}
	if err := os.WriteFile(current, src, 0o644); err != nil {
		t.Fatal(err)
	}
	hdr := make([]byte, 128)
	copy(hdr, "WRPL")
	binary.LittleEndian.PutUint32(hdr[8:], SimVersion)

	ctx := context.Background()
	mod, from, err := LoadForReplay(ctx, current, filepath.Join(dir, "archive"), hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer mod.Close(ctx)
	if from != current {
		t.Fatalf("loaded %q, want fallback %q", from, current)
	}
}

// 归档里没有、录像又是别的版本：报一个指向归档目录的错，**不**拿当前那份去试 ——
// 那正是"用 v2 的物理跑 v1 的输入"。
func TestLoadForReplayRefusesAVersionItDoesNotHave(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "sim_ffi.wasm")
	if err := os.WriteFile(current, []byte("not wasm"), 0o644); err != nil {
		t.Fatal(err)
	}
	hdr := make([]byte, 128)
	copy(hdr, "WRPL")
	binary.LittleEndian.PutUint32(hdr[8:], SimVersion+1)

	ctx := context.Background()
	_, _, err := LoadForReplay(ctx, current, filepath.Join(dir, "archive"), hdr)
	if err == nil {
		t.Fatal("a version the archive does not hold must be refused")
	}
	if !strings.Contains(err.Error(), "archive") || !strings.Contains(err.Error(), "sim_ffi-v") {
		t.Fatalf("error should name the archive file, got: %v", err)
	}
}
