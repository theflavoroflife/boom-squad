//go:build windows

package main

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getSystemTimes = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemTimes")

// systemCPU 是整机到此刻的 CPU 秒数：忙了多少、一共有多少（所有核加起来）。
// `GetSystemTimes` 的 kernel 里含着 idle，所以忙 = (kernel − idle) + user，总 = kernel + user。
func systemCPU() (busy, total float64, ok bool) {
	var idle, kernel, user windows.Filetime
	r, _, _ := getSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if r == 0 {
		return 0, 0, false
	}
	i, k, u := filetimeSeconds(idle), filetimeSeconds(kernel), filetimeSeconds(user)
	return k - i + u, k + u, true
}

// FILETIME 以 100 纳秒为单位。
func filetimeSeconds(f windows.Filetime) float64 {
	return float64(uint64(f.LowDateTime)+uint64(f.HighDateTime)<<32) / 1e7
}
