//go:build !linux

package main

// hostRAMOther: unknown off Linux and macOS (0 = unknown; Windows RAM detection is not written yet).
func hostRAMOther() int { return 0 }
