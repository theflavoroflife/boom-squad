package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// `scripts/dev-match.sh` 默认只听 127.0.0.1 —— 手机上的包连不上它（127.0.0.1 是手机自己）。`LISTEN=0.0.0.0` 让 gated 和 matchd
// 听所有网卡，手机在同一个 Wi-Fi 下连电脑的局域网地址。这里不真起服务：`DEV_MATCH_PLAN=1` 让脚本只把它要起的两条命令打印出来就退出
// （不编译）。核对：听的是 `LISTEN`；matchd 问票据的 `-gate` 还是 127.0.0.1（它和 gated 在同一台机器上，拨 0.0.0.0 不保证通）；
// 听所有网卡时"给手机看的地址"那一行里的 IP 是这台机器的（四个 0–255 的数），默认那一跑没有这一行。
func TestDevMatchScriptBindsWhereListenSays(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash on this machine")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "dev-match.sh"))
	if err != nil {
		t.Fatal(err)
	}
	plan := func(env ...string) string {
		t.Helper()
		cmd := exec.Command(bash, script)
		cmd.Env = append(append(os.Environ(), "DEV_MATCH_PLAN=1"), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dev-match.sh %v DEV_MATCH_PLAN=1: %v\n%s", env, err, out)
		}
		return string(out)
	}
	plan2 := func(listen, advertise string) string {
		t.Helper()
		return plan("LISTEN="+listen, "ROOM_ADVERTISE="+advertise)
	}
	ip := regexp.MustCompile(`^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}$`)
	// Go 的正则没有反向引用，所以"三个地址是同一个 IP"用拆开比对（RE2 不认 `\1`）。
	phoneOK := func(line string) bool {
		f := strings.Fields(line)
		if len(f) != 8 || f[2] != "gate" || f[4] != "match" || f[6] != "api" {
			return false
		}
		host, ok := strings.CutPrefix(f[3], "http://")
		return ok && strings.HasSuffix(host, ":7900") && ip.MatchString(strings.TrimSuffix(host, ":7900")) &&
			f[5] == "http://"+strings.TrimSuffix(host, ":7900")+":7950" && f[7] == "http://"+strings.TrimSuffix(host, ":7900")+":7960"
	}

	for _, c := range []struct{ listen, gated, matchd string }{
		{"", "-listen 127.0.0.1:7900", "-listen 127.0.0.1:7950 -gate http://127.0.0.1:7900"},
		{"0.0.0.0", "-listen 0.0.0.0:7900", "-listen 0.0.0.0:7950 -gate http://127.0.0.1:7900"},
		{"192.168.1.5", "-listen 192.168.1.5:7900", "-listen 192.168.1.5:7950 -gate http://192.168.1.5:7900"},
	} {
		out := plan("LISTEN=" + c.listen)
		if !strings.Contains(out, "dev-match: gated  ") || !strings.Contains(out, c.gated) {
			t.Errorf("LISTEN=%q: gated does not listen where told (%s):\n%s", c.listen, c.gated, out)
		}
		// 房间（roomd，真正打局的 TCP 连接）也跟着 `LISTEN` 听；派给客户端的地址是 `ROOM_ADVERTISE`：只在本机时不设，
		// 听所有网卡时是和 phone 那一行同一个地址（可以用 ROOM_ADVERTISE 指定）。
		room := "-room-listen " + map[string]string{"": "127.0.0.1", "0.0.0.0": "0.0.0.0", "192.168.1.5": "192.168.1.5"}[c.listen]
		if !regexp.MustCompile(regexp.QuoteMeta(room) + `(\s|$)`).MatchString(out) {
			t.Errorf("LISTEN=%q: rooms do not listen on it (%s missing):\n%s", c.listen, room, out)
		}
		if c.listen == "0.0.0.0" {
			if !strings.Contains(out, "-room-advertise ") || strings.Contains(out, "-room-advertise 0.0.0.0 ") {
				t.Errorf("LISTEN=0.0.0.0: rooms are handed out as something a phone cannot dial:\n%s", out)
			}
		} else if strings.Contains(out, "-room-advertise") {
			t.Errorf("LISTEN=%q: rooms advertise an address although nothing listens on all interfaces:\n%s", c.listen, out)
		}
		if !strings.Contains(out, "dev-match: matchd  "+c.matchd) {
			t.Errorf("LISTEN=%q: matchd does not listen where told:\n%s", c.listen, out)
		}
		phone := false
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "dev-match: phone ") {
				phone = true
				if !phoneOK(line) {
					t.Errorf("LISTEN=%q: the phone line is not this machine's address three times:\n%s", c.listen, line)
				}
			}
		}
		if c.listen == "0.0.0.0" && !phone && runtime.GOOS != "windows" {
			t.Errorf("LISTEN=0.0.0.0: no `dev-match: phone` line (the address a phone types into the game):\n%s", out)
		}
		if c.listen != "0.0.0.0" && phone {
			t.Errorf("LISTEN=%q: printed a phone line, but only 0.0.0.0 is reachable from a phone:\n%s", c.listen, out)
		}
		if c.listen == "0.0.0.0" && phone {
			// 派给客户端的房间地址和 phone 那一行是同一台机器。
			ip := strings.Fields(strings.Split(strings.Split(out, "dev-match: phone ")[1], "\n")[0])[1]
			advertised := regexp.MustCompile(`-room-advertise (\S+)`).FindStringSubmatch(out)
			if advertised == nil || advertised[1] != strings.TrimSuffix(strings.TrimPrefix(ip, "http://"), ":7900") {
				t.Errorf("LISTEN=0.0.0.0: the room address handed to clients is not the one on the phone line (%s):\n%s", ip, out)
			}
		}
	}
	// 有 VPN / 虚拟网卡时人指定手机连得上的那个。
	if out := plan2("0.0.0.0", "192.168.9.9"); !strings.Contains(out, "-room-listen 0.0.0.0 -room-advertise 192.168.9.9") {
		t.Errorf("ROOM_ADVERTISE is not passed to matchd:\n%s", out)
	}
}

// `API=1`：连账号服务（apid）一起起 —— 商城、个人页、结算都要它，而它要 PostgreSQL（本机 `scripts/pg-local.sh up`）。
// 账号也进同一个库（gated `-db`，不再 `-db memory`）：钱包那一行引用 player(id)，登录的人得在同一个库里。apid 和 matchd 自己
// 问票据一样走 127.0.0.1（同一台机器），对外只有 `-listen`；matchd 带 `-api` 和一个录像目录（结算要从录像放）。
func TestDevMatchScriptCanStartApidWithPostgres(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash on this machine")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "dev-match.sh"))
	if err != nil {
		t.Fatal(err)
	}
	plan := func(env ...string) string {
		t.Helper()
		cmd := exec.Command(bash, script)
		cmd.Env = append(append(os.Environ(), "DEV_MATCH_PLAN=1"), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dev-match.sh %v DEV_MATCH_PLAN=1: %v\n%s", env, err, out)
		}
		return string(out)
	}
	const db = "postgres://postgres@127.0.0.1:5499/postgres?sslmode=disable"
	if out := plan(); strings.Contains(out, "apid") || !strings.Contains(out, "-db memory") {
		t.Errorf("without API=1 there should be no apid and accounts in memory:\n%s", out)
	}
	for _, c := range []struct{ listen, apiListen string }{{"127.0.0.1", "127.0.0.1"}, {"0.0.0.0", "0.0.0.0"}} {
		out := plan("API=1", "LISTEN="+c.listen, "API_DB="+db)
		if !strings.Contains(out, "dev-match: gated  -db "+db+" -allow-dev-signin ") {
			t.Errorf("API=1 LISTEN=%s: gated does not keep accounts in postgres:\n%s", c.listen, out)
		}
		apid := regexp.MustCompile(`(?m)^dev-match: apid  (.*)$`).FindStringSubmatch(out)
		if apid == nil {
			t.Fatalf("API=1 LISTEN=%s: no apid line:\n%s", c.listen, out)
		}
		for _, want := range []string{"-listen " + c.apiListen + ":7960 ", "-db " + db + " ", "-gate http://127.0.0.1:7900 ",
			"-service-token target/dev-match/service.token ", "-record-dir target/dev-match/records ", "-allow-dev-iap"} {
			if !strings.Contains(apid[1]+" ", want) {
				t.Errorf("API=1 LISTEN=%s: apid's line lacks %q:\n%s", c.listen, want, out)
			}
		}
		if !regexp.MustCompile(`-api http://127\.0\.0\.1:7960(\s|$)`).MatchString(out) || !strings.Contains(out, "-record-dir target/dev-match/records") {
			t.Errorf("API=1 LISTEN=%s: matchd does not settle through apid / record for it:\n%s", c.listen, out)
		}
	}
	if out := plan("API=1", "LISTEN=0.0.0.0", "API_DB="+db, "RECORD_DIR=target/my-rec"); !strings.Contains(out, "-record-dir target/my-rec") || strings.Contains(out, "target/dev-match/records") {
		t.Errorf("API=1 with RECORD_DIR: matchd should record there:\n%s", out)
	}
}

// `scripts/unity.sh`：装了编辑器之后在本机打 APK。这里不跑 Unity：`UNITY_HOME` 指向临时目录里搭的一个假编辑器（只有
// `Editor/Unity.exe` 和 `Editor/Data/PlaybackEngines/AndroidPlayer/` 两个空文件），核对它找得到、认得出 Android 模块、
// 没有模块时报的是那一句、`UNITY_PLAN=1` 打印的命令行带着工程和产物（真的 build 要编辑器，这里不跑）。
func TestUnityScriptFindsTheEditor(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash on this machine")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "unity.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(args []string, env ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bash, append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("unity.sh %v %v: %v\n%s", args, env, err, out)
		}
		return string(out), code
	}
	fake := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fake, "2022.3.62f1", "Editor", "Data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "2022.3.62f1", "Editor", "Unity.exe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	home := filepath.ToSlash(filepath.Join(fake, "2022.3.62f1"))
	if out, code := run([]string{"where"}, "UNITY_HOME="+home); code != 3 || !strings.Contains(out, "Editor/Unity.exe") || !strings.Contains(out, "android no") {
		t.Errorf("where without the Android module: code %d\n%s", code, out)
	}
	if err := os.MkdirAll(filepath.Join(fake, "2022.3.62f1", "Editor", "Data", "PlaybackEngines", "AndroidPlayer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := run([]string{"where"}, "UNITY_HOME="+home); code != 0 || !strings.Contains(out, "android yes") {
		t.Errorf("where with the Android module: code %d\n%s", code, out)
	}
	out, code := run([]string{"build", "target/x.apk"}, "UNITY_HOME="+home, "UNITY_PLAN=1")
	if code != 0 || !strings.Contains(out, "-batchmode -nographics -quit -projectPath ") || !strings.Contains(out, "/unity -executeMethod BoomSquad.MobileBuild.BuildApk -buildPath ") ||
		!strings.Contains(out, "/target/x.apk -logFile ") {
		t.Errorf("UNITY_PLAN=1 build: code %d\n%s", code, out)
	}
	if out, code := run([]string{"where"}, "UNITY_HOME="+filepath.ToSlash(filepath.Join(fake, "nope"))); code != 2 || !strings.Contains(out, "no Unity editor found") {
		t.Errorf("where with no editor: code %d\n%s", code, out)
	}
}
