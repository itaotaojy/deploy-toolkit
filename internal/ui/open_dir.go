package ui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// openDirectory 用系统文件管理器打开指定目录（Windows 资源管理器 / macOS Finder / Linux 默认文件管理器）。
// 只校验目录存在性，不阻塞 UI 线程等待文件管理器退出。
func openDirectory(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("项目目录为空，请先在配置详情中填写项目目录")
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("项目目录不存在: %s", path)
		}
		return fmt.Errorf("无法访问项目目录: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("项目目录不是文件夹: %s", path)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开目录失败: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
