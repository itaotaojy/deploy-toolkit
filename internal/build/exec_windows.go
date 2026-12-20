//go:build windows

package build

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

func osStat(dir string) (os.FileInfo, error) { return os.Stat(dir) }

func applySysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// killProcess 终止子进程及其进程树：优先 taskkill /T /F（覆盖 cmd.exe → gradlew.bat → java、
// node 等孙进程），失败再回退到直接 Kill 当前进程。
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	tk := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	tk.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = tk.Run()
	return cmd.Process.Kill()
}
