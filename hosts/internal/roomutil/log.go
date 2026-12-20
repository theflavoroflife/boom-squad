package roomutil

import (
	"fmt"
	"os"
	"time"
)

// Logf 带毫秒时间戳打一行到 stderr —— 一次重连的诊断第一句话是"它什么时候掉的"。
func Logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

// Die 是宿主自己没跑起来时的出口（退出码 2）。`name` 是程序名。
//
// 和闸失败（退出码 1）的区别：1 说"sim 或者协议不对"，2 说"这个程序
// 没法回答那个问题"。证伪闸要求区分这两件事 —— `-bad-version` 那条闸
// 断言客户端 exit 2 **而服务端活着**，而如果两种失败共用一个退出码，
// 那条断言就没有意义。
func Die(name, format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", name, fmt.Sprintf(format, args...))
	os.Exit(2)
}
