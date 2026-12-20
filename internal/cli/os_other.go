//go:build !windows

package cli

import "errors"

// applyDirACL 非 Windows 平台为空操作。
func applyDirACL(string, bool) {}

// queryEventLog 非 Windows 平台不支持 Windows 事件日志。
func queryEventLog(int) (string, error) {
	return "", errors.New("当前系统不支持 Windows 事件日志")
}
