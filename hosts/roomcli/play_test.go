package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// `roomcli -fetch-replay <battle> -play`：登录、向 apid 要、落盘，然后**接着放**（以前到落盘就退出，
// 要再跑一次 `-replay` 那个文件）。
// 放的那一段和 `-replay` 是同一条路径：同样的 `replay   <file>  sim N  wasm …` 抬头、同样的
// `hash  <期望>  OK` 收场（期望来自录像头部）；`-archive` 照样可用。
//
// gate 和 apid 都是替身（`httptest`）：signin 回 `player 7\nsession <hex>`，`GET /v1/replay?battle=`
// 回一份真的录像（`golden` 那一局，头部期望 `0xfafc2545691994d2`）。
func TestFetchReplayPlaysInsteadOfSaving(t *testing.T) {
	// `testdata/golden.wrpl` 是 golden 那一局的录像（20 帧、1,000 tick，头部期望 `0xfafc2545691994d2`）：
	// 它放得回去就说明这份文件没坏；golden 变了的话重新用 `roomd -record` 录一份换掉。
	replay, err := os.ReadFile(filepath.Join("testdata", "golden.wrpl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(replay) != 528 {
		t.Fatalf("testdata/golden.wrpl is %d bytes, want 528", len(replay))
	}
	var asked string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/replay" {
			http.NotFound(w, r)
			return
		}
		asked = r.URL.Query().Get("battle")
		if r.Header.Get("Authorization") != "Session 0a0b" {
			http.Error(w, "no session", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(replay)
	}))
	defer api.Close()
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "player 7\nsession 0a0b\n")
	}))
	defer gate.Close()

	bin := filepath.Join(t.TempDir(), "roomcli.exe")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("build roomcli: %v\n%s", err, out)
	}
	dir := t.TempDir()
	cmd := exec.Command(bin, "-fetch-replay", "b-42", "-play",
		"-gate", gate.URL, "-signin", "alice", "-api", api.URL)
	cmd.Dir = dir
	// 工作目录是空的：wasm 按绝对路径给（`DefaultWasmPath` 是相对仓库根的）。
	cmd.Args = append(cmd.Args, "-wasm", simhost.DefaultWasmPath())
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli -fetch-replay -play: %v\n%s", err, out)
	}
	report := string(out)
	if asked != "b-42" {
		t.Fatalf("apid was asked for battle %q, want b-42", asked)
	}
	for _, want := range []string{"client   replay b-42 saved to b-42.wrpl (528 bytes)", "replay   b-42.wrpl  20 frames", "hash  0xfafc2545691994d2  OK"} {
		if !strings.Contains(report, want) {
			t.Fatalf("the report lacks %q:\n%s", want, report)
		}
	}
	// 落盘的那个文件就是放的那个：两处说的是同一个路径。
	if _, err := os.Stat(filepath.Join(dir, "b-42.wrpl")); err != nil {
		t.Fatalf("-play did not save the file it played: %v", err)
	}
}
