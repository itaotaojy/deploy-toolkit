// Package winservice 封装 Windows 服务控制管理器（SCM）操作：
// 安装 / 卸载 / 启停 / 重启 / 状态查询 / 故障恢复策略 / 事件日志源与事件写入。
// 非 Windows 平台提供同名桩函数（返回不支持），保证跨平台编译。
package winservice

import (
	"errors"
	"runtime"
	"time"
)

const (
	// ServiceName 服务名（SCM 内部标识）。
	ServiceName = "DeployToolkit"
	// DisplayName 服务显示名。
	DisplayName = "Deploy Toolkit Service"
	// Description 服务描述。
	Description = "Deploy Toolkit 后台服务：无人值守执行定时部署、构建与通知推送"
	// EventSource Windows 事件日志源（Application 日志）。
	EventSource = "DeployToolkit"
)

var (
	// ErrAlreadyInstalled 同名服务已存在。
	ErrAlreadyInstalled = errors.New("已安装 DeployToolkit 服务")
	// ErrNotInstalled 服务尚未安装。
	ErrNotInstalled = errors.New("未安装 DeployToolkit 服务")
	// ErrNotAdmin 当前进程没有管理员权限。
	ErrNotAdmin = errors.New("需要管理员权限，请右键以管理员身份运行")
	// ErrUnsupported 当前系统不支持 Windows 服务。
	ErrUnsupported = errors.New("当前系统不支持 Windows 服务模式")
)

// Status 服务当前状态快照。
type Status struct {
	Installed bool   // 是否已安装
	State     string // not_installed | stopped | start_pending | running | stop_pending | paused | unknown
	StartType string // delayed_auto | auto | manual | disabled | unknown
	Account   string // 运行账户
	PID       uint32 // 服务进程 PID（仅 running 等状态有效）
	DataDir   string // 服务的 --data-dir 参数（从服务二进制路径解析；可能为空）
	Error     string // 查询失败信息
}

// InstallOptions 安装服务参数。
type InstallOptions struct {
	Exe         string        // 服务可执行文件（绝对路径）
	DataDir     string        // 数据目录
	StartType   string        // auto | delayed | manual（默认 delayed）
	Account     string        // LocalSystem | LocalService | DOMAIN\user（默认 LocalSystem）
	Password    string        // 自定义账户密码（不落盘）
	NoStart     bool          // 安装后不启动
	WaitTimeout time.Duration // 等待启动就绪超时（默认 30s）
}

// Supported 当前平台是否支持 Windows 服务。
func Supported() bool { return runtime.GOOS == "windows" }

// StateText 服务状态的中文展示文案。
func StateText(state string) string {
	switch state {
	case "not_installed":
		return "未安装"
	case "stopped":
		return "已停止"
	case "start_pending":
		return "启动中"
	case "stop_pending":
		return "停止中"
	case "running":
		return "运行中"
	case "paused":
		return "已暂停"
	default:
		return "异常"
	}
}

// StartTypeText 启动类型的中文展示文案。
func StartTypeText(t string) string {
	switch t {
	case "delayed_auto":
		return "延迟自动启动"
	case "auto":
		return "自动启动"
	case "manual":
		return "手动启动"
	case "disabled":
		return "已禁用"
	default:
		return "未知"
	}
}

// NormalizeStartType 把用户输入归一为 delayed | auto | manual。
func NormalizeStartType(s string) string {
	switch s {
	case "auto", "automatic":
		return "auto"
	case "manual", "demand":
		return "manual"
	default:
		return "delayed"
	}
}
