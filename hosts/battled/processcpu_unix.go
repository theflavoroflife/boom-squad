//go:build unix

package main

import (
	"syscall"
	"time"
)

// processCPUSeconds 是进程到此刻用掉的 CPU 秒数（用户态 + 内核态，所有线程）。
func processCPUSeconds() (float64, time.Time) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, time.Now()
	}
	return float64(ru.Utime.Sec) + float64(ru.Utime.Usec)/1e6 + float64(ru.Stime.Sec) + float64(ru.Stime.Usec)/1e6, time.Now()
}
