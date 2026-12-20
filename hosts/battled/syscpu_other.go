//go:build !windows && !linux

package main

// systemCPU：这台平台没有现成的整机 CPU 时间（macOS 要走 mach 的 host_statistics，没有做），回 ok = false，
// cpuLoad 退回自己进程的数。
func systemCPU() (busy, total float64, ok bool) {
	return 0, 0, false
}
