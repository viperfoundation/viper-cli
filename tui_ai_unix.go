//go:build !windows

package main

import (
	osexec "os/exec"
	"syscall"
)

func setProcGroup(c *osexec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killProcGroup(c *osexec.Cmd) { _ = syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }

func diskFree(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
