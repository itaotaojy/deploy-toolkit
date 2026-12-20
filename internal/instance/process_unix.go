//go:build !windows

package instance

import "syscall"

// ProcessAlive 判断指定 PID 的进程是否仍在运行（非 Windows 实现）。
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
