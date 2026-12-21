// Package addrfile 是 `-addr-file` 写的那一半（读的那一半是 `testutil.ReadAddrFile`，只在测试里用）。
//
// 宿主听 `127.0.0.1:0` 时端口是内核挑的，父进程只能从文件里知道地址（HANDOFF §6 第 34 条：测试先拿一个号再递给
// 子进程去听，中间那段空档里别的连接可以把号当源端口占掉）。文件一行一个 `key=address`，先写旁边的 `.tmp` 再改名过来 ——
// 文件一出现就是写完的，读的一方不会读到半行。roomd 的 `-addr-file` 是同一个意思，但它只写一个地址、没有键（matchd 直接读）。
package addrfile

import (
	"fmt"
	"os"
	"strings"
)

// Write 把 `pairs`（键、地址交替着给）写进 `file`；键的个数是奇数是调用方的错。
func Write(file string, pairs ...string) error {
	if len(pairs)%2 != 0 {
		return fmt.Errorf("addrfile.Write %s: %d arguments, want key/address pairs", file, len(pairs))
	}
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		b.WriteString(pairs[i])
		b.WriteByte('=')
		b.WriteString(pairs[i+1])
		b.WriteByte('\n')
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("cannot write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, file); err != nil {
		return fmt.Errorf("cannot rename %s to %s: %w", tmp, file, err)
	}
	return nil
}
