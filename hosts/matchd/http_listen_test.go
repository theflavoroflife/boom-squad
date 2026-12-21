package main

import (
	"net"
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
