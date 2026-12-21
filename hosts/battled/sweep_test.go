package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeReplayAt(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte("REPLAY"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// `-record-keep`：录像目录只留这么久（和 matchd 同一个开关、同一段 `roomutil.KeepReplays`）。起来先扫一遍 ——
// 比它老的 `.wrpl` 没了、新的还在，日志里说删了几个；没给开关就什么都不删。
func TestBattledSweepsOldRecordingsOnStart(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	writeReplayAt(t, filepath.Join(dir, "old.wrpl"), old)
	writeReplayAt(t, filepath.Join(dir, "fresh.wrpl"), time.Now())
	b := newTestBattle(t, "-record-dir", dir, "-record-keep", "24h")
	awaitLog(t, b, "removed 1 recording(s) older than 24h0m0s")
	if _, err := os.Stat(filepath.Join(dir, "old.wrpl")); err == nil {
		t.Fatalf("-record-keep 24h left a 3-day-old recording in place:\n%s", b.output())
	}
	if _, err := os.Stat(filepath.Join(dir, "fresh.wrpl")); err != nil {
		t.Fatalf("-record-keep 24h removed a fresh recording: %v", err)
	}
	if code, out := b.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b.output())
	}
	select {
	case err := <-b.exited:
		if err != nil {
			t.Fatalf("battled exited with %v, want nil:\n%s", err, b.output())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("battled did not exit after the shutdown:\n%s", b.output())
	}

	// 没给 -record-keep：老录像原样留着。
	dir2 := t.TempDir()
	writeReplayAt(t, filepath.Join(dir2, "old.wrpl"), old)
	b2 := newTestBattle(t, "-record-dir", dir2)
	time.Sleep(time.Second)
	if _, err := os.Stat(filepath.Join(dir2, "old.wrpl")); err != nil {
		t.Fatalf("without -record-keep a recording went away: %v", err)
	}
	if code, out := b2.call(t, http.MethodPost, "/v1/shutdown", "", true); code != http.StatusOK {
		t.Fatalf("POST /v1/shutdown got %d %s\n%s", code, out, b2.output())
	}
	<-b2.exited
}
