// Package testutil 是几个宿主的测试共用的小东西：读子进程听 `:0` 之后报出来的地址（ReadAddrFile）。写的那一半在
// `hosts/internal/addrfile`。以前还有个 FreePort（先拿一个号再递给子进程去听），2026-12-21 删了：拿到的号在子进程去听之前
// 可能被别的连接当源端口占掉（HANDOFF §6 第 34 条），现在每个宿主都自己听 `:0`、把真地址写进 `-addr-file`。
package testutil

import (
	"os"
	"strings"
	"testing"
	"time"
)

// ReadAddrFile 等一个子进程用 `-addr-file` 写下它的地址，直到 `keys` 每一个都有了才回。文件每行 `key=address`
// （roomd 只有一行地址、没有键：那种直接读文件，不用这里）；子进程是先写旁边的 `.tmp` 再改名过来的，所以读到的
// 一定是写完的，等不到只是因为它还没听上。到期是 Fatal，说是哪个文件少了哪个键。
//
// 这是"让子进程自己听 `:0` 再把端口报出来"的读的那一半（HANDOFF §6 第 34 条）：测试先拿一个号再递给子进程去听，
// 中间那段空档里别的连接可以把号当源端口占掉。
func ReadAddrFile(t testing.TB, file string, timeout time.Duration, keys ...string) map[string]string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := map[string]string{}
		if b, err := os.ReadFile(file); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
					got[k] = v
				}
			}
		}
		complete := true
		for _, k := range keys {
			if got[k] == "" {
				complete = false
			}
		}
		if complete {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s does not name %s (every key, one key=address per line) within %s", file, strings.Join(keys, ", "), timeout)
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}
