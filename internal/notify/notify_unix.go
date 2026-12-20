//go:build !windows

package notify

import "log/slog"

// showToast 非 Windows 平台没有系统 Toast，返回 false 由调用方回退。
func showToast(ok bool, title, body string) bool {
	slog.Info("系统通知（当前平台不支持系统 Toast）", "title", title, "body", body)
	return false
}

// showMessageBox 非 Windows 平台没有原生 MessageBox，仅记录日志。
func showMessageBox(ok bool, title, body string) {
	slog.Info("系统通知（当前平台不支持 Windows 弹窗）", "title", title, "body", body)
}
