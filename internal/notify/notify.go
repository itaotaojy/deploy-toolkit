// Package notify 系统级通知：Windows 原生弹窗（MessageBox）/ 系统 Toast / 关闭。
// 对应 Rust 版 src/notify.rs。
package notify

import "log/slog"

// Mode 系统通知方式（持久化到 SQLite 的 notify_mode）。
type Mode string

const (
	// WindowsPopup Windows 原生 MessageBox，最可靠，会短暂置顶并需要点「确定」。
	WindowsPopup Mode = "popup"
	// Toast 系统通知中心 Toast，不抢焦点，但绿色版可能被 Windows 丢弃。
	Toast Mode = "toast"
	// Off 关闭系统级通知（仅应用内提示）。
	Off Mode = "off"
)

// All 全部通知方式。
var All = []Mode{WindowsPopup, Toast, Off}

// FromStr 解析通知方式（空/未知回退 popup）。
func FromStr(s string) Mode {
	switch s {
	case "toast":
		return Toast
	case "off":
		return Off
	default:
		return WindowsPopup
	}
}

// Label 展示名。
func (m Mode) Label() string {
	switch m {
	case Toast:
		return "🔔 系统通知"
	case Off:
		return "🚫 关闭"
	default:
		return "🪟 Windows 弹窗"
	}
}

// Show 按用户设置的模式发送系统通知。
func Show(ok bool, title, body string, mode Mode) {
	switch mode {
	case WindowsPopup:
		showMessageBox(ok, title, body)
	case Toast:
		showToast(ok, title, body)
	default:
	}
}

func showToast(ok bool, title, body string) {
	slog.Info("系统通知（未接入系统 Toast 通道）", "title", title, "body", body)
}
