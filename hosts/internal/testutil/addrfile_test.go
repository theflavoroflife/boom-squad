package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 子进程把地址写进文件可能晚一会儿：要等到每一个键都有了才回。
func TestReadAddrFileWaitsForEveryKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "addr")
	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = os.WriteFile(file+".tmp", []byte("game=127.0.0.1:1\ncontrol=127.0.0.1:2\n"), 0o600)
		_ = os.Rename(file+".tmp", file)
	}()
	got := ReadAddrFile(t, file, 5*time.Second, "game", "control")
	if got["game"] != "127.0.0.1:1" || got["control"] != "127.0.0.1:2" {
		t.Fatalf("got %v, want game=127.0.0.1:1 control=127.0.0.1:2", got)
	}
}

// 少一个键就等不到：到期是 Fatal，说的要是哪个文件少了哪个键。
func TestReadAddrFileGivesUpOnAMissingKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "addr")
	if err := os.WriteFile(file, []byte("game=127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ft := &fatalTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }() // Fatalf 用 panic 停下来
		ReadAddrFile(ft, file, 100*time.Millisecond, "game", "grpc")
	}()
	<-done
	if ft.fatal == "" {
		t.Fatal("ReadAddrFile came back although the file has no grpc= line; want it to give up")
	}
	if !strings.Contains(ft.fatal, "grpc") || !strings.Contains(ft.fatal, file) {
		t.Fatalf("gave up with %q, want it to name the file and the missing key", ft.fatal)
	}
}

// fatalTB 只接住 Fatalf（ReadAddrFile 等不到就调它）。
type fatalTB struct {
	testing.TB
	fatal string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.fatal = fmt.Sprintf(format, args...)
	panic(f.fatal)
}
