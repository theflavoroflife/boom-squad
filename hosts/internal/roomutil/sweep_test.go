package roomutil

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func writeFileAt(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// 录像目录的留量：只删顶层上比 `keep` 老的 `*.wrpl`。别的文件、子目录里的、还没过期的都不动；再扫一遍是 0。
// `keep` 不为正 = 不扫（和 `-record-keep` 没给一个意思）。
func TestSweepReplaysDeletesOnlyOldRecordings(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	now := time.Now()
	files := map[string]time.Time{"old.wrpl": old, "new.wrpl": now, "old.txt": old, "old.wrpl.tmp": old,
		filepath.Join("sub", "older.wrpl"): old, ".write-check-1": old}
	for name, at := range files {
		writeFileAt(t, filepath.Join(dir, name), at)
	}
	// 一个叫 `x.wrpl` 的空目录不是录像（老的也不删）。
	if err := os.Mkdir(filepath.Join(dir, "empty.wrpl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, "empty.wrpl"), old, old); err != nil {
		t.Fatal(err)
	}
	n, err := SweepReplays(dir, 24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("SweepReplays = %d, %v; want 1 (old.wrpl)", n, err)
	}
	for name := range files {
		if got, want := exists(filepath.Join(dir, name)), name != "old.wrpl"; got != want {
			t.Fatalf("%s exists = %v, want %v", name, got, want)
		}
	}
	if !exists(filepath.Join(dir, "empty.wrpl")) {
		t.Fatal("SweepReplays removed a directory whose name ends in .wrpl")
	}
	if n, err := SweepReplays(dir, 24*time.Hour); err != nil || n != 0 {
		t.Fatalf("a second sweep removed %d (%v), want 0", n, err)
	}
	writeFileAt(t, filepath.Join(dir, "old2.wrpl"), old)
	if n, err := SweepReplays(dir, 0); err != nil || n != 0 || !exists(filepath.Join(dir, "old2.wrpl")) {
		t.Fatalf("SweepReplays with keep 0 = %d, %v, old2.wrpl exists %v; want 0 and the file left alone", n, err, exists(filepath.Join(dir, "old2.wrpl")))
	}
	if _, err := SweepReplays(filepath.Join(dir, "no-such-dir"), time.Hour); err == nil {
		t.Fatal("SweepReplays on a directory that is not there: want an error")
	}
}

// `KeepReplays` 是把它挂在进程上的那层：起来先扫一遍，之后每 `every` 一次，ctx 结束就返回。
func TestKeepReplaysSweepsUntilCanceled(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	writeFileAt(t, filepath.Join(dir, "first.wrpl"), old)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var mu sync.Mutex
	var lines []string
	go func() {
		KeepReplays(ctx, func(format string, args ...any) { mu.Lock(); lines = append(lines, format); mu.Unlock() }, dir, 24*time.Hour, 20*time.Millisecond)
		close(done)
	}()
	gone := func(name string) bool {
		deadline := time.Now().Add(3 * time.Second)
		for exists(filepath.Join(dir, name)) {
			if time.Now().After(deadline) {
				return false
			}
			time.Sleep(10 * time.Millisecond)
		}
		return true
	}
	if !gone("first.wrpl") {
		t.Fatal("the recording that was old before start is still there")
	}
	writeFileAt(t, filepath.Join(dir, "second.wrpl"), old)
	if !gone("second.wrpl") {
		t.Fatal("a recording that got old after start was not swept on a later pass")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("KeepReplays did not return after the context was canceled")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) < 2 {
		t.Fatalf("KeepReplays logged %d lines (%v), want one per sweep that removed something", len(lines), lines)
	}
}
