package worms

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishReplay(t *testing.T) {
	t.Run("replace a completed recording", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "match.wrpl")
		if err := publishReplay(path, []byte("before")); err != nil {
			t.Fatal(err)
		}
		if err := publishReplay(path, []byte("after")); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "after" {
			t.Fatalf("read %q: got %q, err %v", path, got, err)
		}
	})

	t.Run("leave the destination intact when the move fails", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "match.wrpl")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := publishReplay(path, []byte("recording")); err == nil {
			t.Fatal("replaced a directory with a recording")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || !entries[0].IsDir() || entries[0].Name() != "match.wrpl" {
			t.Fatalf("expected only the original directory, got %v, err %v", entries, err)
		}
	})
}
