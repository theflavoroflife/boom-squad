//go:build linux

package main

import "os"

// systemCPU 是整机到此刻的 CPU 秒数：忙了多少、一共有多少（所有核加起来）。读 `/proc/stat` 的第一行。
func systemCPU() (busy, total float64, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	return parseProcStat(string(b))
}
