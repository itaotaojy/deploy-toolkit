package ui

import (
	"os/exec"
	"runtime"
)

// openFolder 用系统文件管理器打开指定本地目录（非阻塞）。
//   - Windows: explorer.exe <dir>
//   - macOS:   open <dir>
//   - Linux:   xdg-open <dir>
func openFolder(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}
