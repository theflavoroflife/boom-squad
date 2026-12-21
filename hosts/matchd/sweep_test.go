package main

import (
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

// `-record-keep`：录像目录只留这么久。起来先扫一遍 —— 比它老的 `.wrpl` 没了、新的还在，日志里说删了几个；
// 没给开关就什么都不删（录像目录只长不短是原来的样子，这是用户要不要留量的决定）。
func TestMatchdSweepsOldRecordingsOnStart(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	writeReplayAt(t, filepath.Join(dir, "old.wrpl"), old)
	writeReplayAt(t, filepath.Join(dir, "fresh.wrpl"), time.Now())
	e := newDrainEnv(t, "-record-dir", dir, "-record-keep", "24h")
	e.c.awaitLog(t, "matchd", `record\s+sweep .*removed 1 recording`)
	if _, err := os.Stat(filepath.Join(dir, "old.wrpl")); err == nil {
		t.Fatalf("-record-keep 24h left a 3-day-old recording in place:\n%s", e.c.log("matchd"))
	}
	if _, err := os.Stat(filepath.Join(dir, "fresh.wrpl")); err != nil {
		t.Fatalf("-record-keep 24h removed a fresh recording: %v", err)
	}
	if code, out := e.shutdown(true); code != 200 {
		t.Fatalf("POST /v1/shutdown got %d %s", code, out)
	}
	select {
	case err := <-e.exited:
		if err != nil {
			t.Fatalf("matchd exited with %v, want nil:\n%s", err, e.c.log("matchd"))
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("matchd did not exit after the shutdown:\n%s", e.c.log("matchd"))
	}

	// 没给 -record-keep：老录像原样留着。
	dir2 := t.TempDir()
	writeReplayAt(t, filepath.Join(dir2, "old.wrpl"), old)
	e2 := newDrainEnv(t, "-record-dir", dir2)
	time.Sleep(time.Second)
	if _, err := os.Stat(filepath.Join(dir2, "old.wrpl")); err != nil {
		t.Fatalf("without -record-keep a recording went away: %v", err)
	}
	if code, out := e2.shutdown(true); code != 200 {
		t.Fatalf("POST /v1/shutdown got %d %s", code, out)
	}
	<-e2.exited
}
