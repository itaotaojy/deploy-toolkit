//go:build !windows

package build

import (
	"os"
	"os/exec"
)

func osStat(dir string) (os.FileInfo, error) { return os.Stat(dir) }

func applySysProcAttr(cmd *exec.Cmd) {}

func killProcess(cmd *exec.Cmd) error { return cmd.Process.Kill() }
