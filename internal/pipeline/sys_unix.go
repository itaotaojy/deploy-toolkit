//go:build !windows

package pipeline

import "os/exec"

func applyNoWindow(cmd *exec.Cmd) {}
