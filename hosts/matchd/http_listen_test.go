package main

import (
	"net"
	"regexp"
	"strings"
	"testing"

	"gitlab.papegames.com/xingyin/boom-squad/svc/pgschema"
)

// gated / apid / matchd 三个 HTTP 宿主的端口也让内核挑（§6 第 34 条的最后三半）：`chain.startHTTP` 用 `-listen 127.0.0.1:0
// -addr-file <文件>` 起它们，宿主听上之后把真正在听的地址写进文件（一行 `http=…`）。核对：链路里用的地址（`c.gated` /
// `c.match`，apid 是真的时还有 `c.api`）就是文件里的那一个，端口不小于 1024（不是递进去的 `:0`），日志 `listen` 那一行报的
// 也是它。apid 的那一半只在设了 `PG_TEST_URL` 时跑（CI，本机 `scripts/pg-local.sh`）。
func TestHTTPHostsListenOnPortsTheKernelChose(t *testing.T) {
	c := newChain(t, "")
	checkHTTPListen(t, c, "gated", c.gated)
	checkHTTPListen(t, c, "matchd", c.match)
	if db := pgschema.TestURL(t); db != "" {
		c = newChain(t, db)
		checkHTTPListen(t, c, "gated", c.gated)
		checkHTTPListen(t, c, "apid", c.api)
		checkHTTPListen(t, c, "matchd", c.match)
	}
}

// 手机上的包连得到 matchd，却连不上它派给客户端的房间：roomd 默认听 127.0.0.1，`Assignment.Addr` 原样就是它（手机上的
// 127.0.0.1 是手机自己）。`-room-listen` 是 roomd 绑的地址，`-room-advertise` 是写进派单里的主机名（端口还是 roomd 真听的那个）。
// 这里 roomd 听 0.0.0.0、派单写 localhost：客户端照派单连得上（这一局打完），matchd 的日志里派出去的是 localhost:<端口>，
// roomd 自己的日志里听的是 0.0.0.0:<同一个端口>。
func TestMatchdHandsOutTheAdvertisedRoomHost(t *testing.T) {
	c := newChainOpts(t, "", 1000, "0", nil, []string{"-room-listen", "0.0.0.0", "-room-advertise", "localhost"})
	c.play(t)
	log := c.log("matchd")
	handed := regexp.MustCompile(`match\s+room 1 on localhost:(\d+)`).FindStringSubmatch(log)
	if handed == nil {
		t.Fatalf("matchd did not hand out the room on the advertised host:\n%s", log)
	}
	// "所有网卡"在日志里的写法看平台：Linux 是 0.0.0.0:端口，Windows 是双栈的 [::]:端口。端口要和派出去的一样。
	if !regexp.MustCompile(`listen   (0\.0\.0\.0|\[::\]):` + handed[1] + ` `).MatchString(log) {
		t.Fatalf("roomd does not listen on every interface, port %s (the port matchd handed out):\n%s", handed[1], log)
	}
	if strings.Contains(log, "match    room 1 on 0.0.0.0:") {
		t.Fatalf("matchd handed out the address roomd binds (0.0.0.0), which no client can dial:\n%s", log)
	}
}

func checkHTTPListen(t *testing.T, c *chain, name, base string) {
	t.Helper()
	addr := strings.TrimPrefix(base, "http://")
	_, port, err := net.SplitHostPort(addr)
	if err != nil || atoi(t, port) < 1024 {
		t.Fatalf("%s is at %q in the chain, want 127.0.0.1:<a port the kernel chose>", name, base)
	}
	if c.addrs[name] != addr {
		t.Fatalf("%s wrote %q into its addr file but the chain talks to %q", name, c.addrs[name], addr)
	}
	if !strings.Contains(c.log(name), "listen   "+addr) {
		t.Fatalf("%s logged no `listen   %s` line (the address it really listens on):\n%s", name, addr, c.log(name))
	}
}
