//go:build !windows

package build

import (
	"os"
	"os/exec"
	"syscall"
)

func osStat(dir string) (os.FileInfo, error) { return os.Stat(dir) }

// applySysProcAttr 让子进程成为新进程组组长，便于整组强杀（覆盖 sh → gradle → java 等孙进程）。
func applySysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// attachProcessJob / releaseProcessJob 在 Unix 下无需额外处理：killProcess 靠 Setpgid + kill(-pid) 整组强杀。
func attachProcessJob(*exec.Cmd)  {}
func releaseProcessJob(*exec.Cmd) {}

// killProcess 先杀整个进程组（-pid），失败或已退出时回退到单进程 Kill。
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}
