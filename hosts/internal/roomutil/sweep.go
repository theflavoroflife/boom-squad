package roomutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SweepReplays 是录像目录的留量：删掉 `dir` 顶层上比 `keep` 老的 `*.wrpl`，回删了几个。
//
// 只看顶层、只看 `.wrpl` 结尾的：目录里还有别的东西（matchd 的 `.write-check-*`、别的进程的临时文件、
// 子目录），不是录像的不碰。"老"看的是修改时间 —— 正在写的那一份修改时间是现在，不会被当成老的。
// `keep` 不为正就是不留量（没给开关），什么都不删。
func SweepReplays(dir string, keep time.Duration) (int, error) {
	if keep <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-keep)
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".wrpl") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue // 刚被别人删了 / 写到一半的，下一遍再说。
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed, nil
}

// KeepReplays 把留量挂在一个进程上：起来先扫一遍，之后每 `every` 一次，ctx 结束就返回。
// 只有删掉了东西才说一句（`logf` 可以为 nil）。
func KeepReplays(ctx context.Context, logf func(string, ...any), dir string, keep, every time.Duration) {
	sweep := func() {
		n, err := SweepReplays(dir, keep)
		if logf == nil || n == 0 && err == nil {
			return
		}
		if err != nil {
			logf("record  sweep %s: %v", dir, err)
			return
		}
		logf("record  sweep %s: removed %d recording(s) older than %s", dir, n, keep)
	}
	sweep()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}
