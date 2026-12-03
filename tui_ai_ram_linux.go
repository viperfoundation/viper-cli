//go:build linux

package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// hostRAMOther is MemTotal from /proc/meminfo in GB, rounded up (0 when unknown).
func hostRAMOther() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			if err != nil {
				return 0
			}
			return int((kb<<10 + (1 << 30) - 1) >> 30)
		}
	}
	return 0
}
