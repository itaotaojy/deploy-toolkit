//go:build !windows

package gitsync

import "os/exec"

func applyNoWindow(cmd *exec.Cmd) {}
