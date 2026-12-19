//go:build windows

package build

import (
	"os"
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func osStat(dir string) (os.FileInfo, error) { return os.Stat(dir) }

func applySysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

func killProcess(cmd *exec.Cmd) error { return cmd.Process.Kill() }
