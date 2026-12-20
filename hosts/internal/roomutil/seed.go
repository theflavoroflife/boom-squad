package roomutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ParseSeed 读一个十六进制的种子（`0x` 可有可无）；空串 = 用 `fallback`。
func ParseSeed(s string, fallback uint64) (uint64, error) {
	if s == "" {
		return fallback, nil
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"), 16, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a hex seed", s)
	}
	return v, nil
}

// PrepareDir 把一个目录准备好放录像：绝对路径、建出来、试一下能建文件。
// 在玩家能排队之前就做，一个开不了录像文件的 battle 进程不该接局。
func PrepareDir(path string) (string, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	probe, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return "", err
	}
	return dir, errors.Join(probe.Close(), os.Remove(probe.Name()))
}
