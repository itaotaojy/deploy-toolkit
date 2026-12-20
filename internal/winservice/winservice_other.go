//go:build !windows

package winservice

import "time"

// IsAdmin 非 Windows 平台恒为 false。
func IsAdmin() bool { return false }

// Query 非 Windows 平台返回未安装。
func Query() (Status, error) {
	return Status{Installed: false, State: "not_installed", StartType: "unknown", Account: "unknown"}, nil
}

// Install 非 Windows 平台不支持。
func Install(InstallOptions) error { return ErrUnsupported }

// Uninstall 非 Windows 平台不支持。
func Uninstall() error { return ErrUnsupported }

// Start 非 Windows 平台不支持。
func Start(time.Duration) error { return ErrUnsupported }

// Stop 非 Windows 平台不支持。
func Stop(time.Duration) error { return ErrUnsupported }

// Restart 非 Windows 平台不支持。
func Restart(time.Duration) error { return ErrUnsupported }

// SetStartType 非 Windows 平台不支持。
func SetStartType(string) error { return ErrUnsupported }

// SetAccount 非 Windows 平台不支持。
func SetAccount(string, string) error { return ErrUnsupported }

// WaitState 非 Windows 平台不支持。
func WaitState(string, time.Duration) (Status, error) { return Status{}, ErrUnsupported }

// LogEvent 非 Windows 平台为空操作。
func LogEvent(string, string) {}

// ServiceBinaryPath 非 Windows 平台返回空串。
func ServiceBinaryPath() string { return "" }
