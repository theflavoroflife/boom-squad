//go:build windows

package main

import (
	"time"

	"golang.org/x/sys/windows"
)

// processCPUSeconds 是进程到此刻用掉的 CPU 秒数（用户态 + 内核态，所有线程）。
func processCPUSeconds() (float64, time.Time) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
		return 0, time.Now()
	}
	// FILETIME 以 100 纳秒为单位。
	ticks := uint64(kernel.LowDateTime) + uint64(kernel.HighDateTime)<<32 + uint64(user.LowDateTime) + uint64(user.HighDateTime)<<32
	return float64(ticks) / 1e7, time.Now()
}
