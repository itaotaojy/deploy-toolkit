//go:build !windows

package servicehost

import (
	"errors"
	"time"
)

// ShutdownTimeout 优雅停机窗口。
const ShutdownTimeout = 30 * time.Second

// Run 非 Windows 平台不支持。
func Run(string) error { return errors.New("当前系统不支持 Windows 服务模式") }

// PreparePendingUpdate 非 Windows 平台为空操作。
func PreparePendingUpdate(string) {}
