//go:build windows

package main

import (
	osexec "os/exec"
	"syscall"
	"unsafe"
)

func setProcGroup(*osexec.Cmd) {}

func killProcGroup(c *osexec.Cmd) { _ = c.Process.Kill() }

// diskFree: free bytes for the caller on dir's volume (GetDiskFreeSpaceExW).
func diskFree(dir string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free, total, totalFree uint64
	r, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW").Call(
		uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return 0, e
	}
	return int64(free), nil
}
