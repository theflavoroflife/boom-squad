package main

import (
	"strconv"
	"strings"
)

// parseProcStat 读 Linux `/proc/stat` 的第一行（所有核加起来）：
//
//	cpu user nice system idle iowait irq softirq steal guest guest_nice
//
// user nice system irq softirq steal 算忙，idle iowait 算闲；guest / guest_nice 已经算在 user / nice 里，不再加。
// 放在不带 build tag 的文件里，是为了能在 Windows 上测。
func parseProcStat(text string) (busy, total float64, ok bool) {
	line, _, _ := strings.Cut(text, "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var idle float64
	for i, f := range fields[1:9] {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	return total - idle, total, true
}
