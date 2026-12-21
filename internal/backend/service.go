package backend

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/winservice"
)

// Shutdown 优雅停机：停止调度器 → 取消运行中的部署/构建并等待（最多 timeout）→ 停止通知/连接池。
func (b *Backend) Shutdown(timeout time.Duration) {
	b.Sched.Stop()
	if ids := b.Deps.StopAll(); len(ids) > 0 {
		slog.Info("正在取消运行中的任务", "runs", ids)
		if !b.Deps.WaitIdle(timeout) {
			slog.Warn("等待运行中任务结束超时", "timeout", timeout.String(), "active", b.Deps.ActiveRuns())
		}
	}
	b.Stop()
}

// serviceStatus 查询 Windows 服务状态并回传 UI。
func (b *Backend) serviceStatus() {
	st := winservice.QueryFullStatus("")
	b.Deps.Evt <- events.ServiceStatusResult{
		Installed: st.State != "not_installed",
		State:     st.State,
		StartType: st.StartType,
		Account:   st.Account,
		PID:       st.PID,
		Ready:     st.Ready,
		Version:   st.Version,
		StartedAt: st.StartedAt,
		DataDir:   st.DataDir,
		Error:     st.Error,
	}
}

// serviceAction 以管理员身份（UAC 提权）执行 `dtk service <action>`，完成后刷新状态。
func (b *Backend) serviceAction(c *events.ServiceActionCmd) {
	res := events.ServiceActionResult{Action: c.Action}
	defer func() {
		b.Deps.Evt <- res
		b.serviceStatus()
	}()

	if !winservice.Supported() {
		res.Message = winservice.ErrUnsupported.Error()
		return
	}
	exe := findServiceExe()
	if exe == "" {
		res.Message = "无法定位当前程序路径，请重新安装完整发布包后再试"
		return
	}
	args := []string{"service", c.Action}
	switch c.Action {
	case "install":
		if c.DataDir != "" {
			args = append(args, "--data-dir", c.DataDir)
		}
		if c.StartType != "" {
			args = append(args, "--start", c.StartType)
		}
		if c.Account != "" {
			args = append(args, "--account", c.Account)
		}
		if c.Migrate {
			args = append(args, "--migrate", "--allow-busy")
		}
	case "uninstall":
		if c.DataDir != "" {
			args = append(args, "--data-dir", c.DataDir)
		}
		if c.Purge {
			args = append(args, "--purge", "--yes")
		}
	case "set-start", "restart", "start", "stop":
		if c.Action == "set-start" && c.StartType != "" {
			args = append(args, c.StartType)
		}
	}
	slog.Info("提权执行服务操作", "action", c.Action, "exe", exe, "args", args)
	code, err := winservice.RunElevated(exe, args)
	if err != nil {
		res.Message = err.Error()
		return
	}
	if code != 0 {
		res.Message = fmt.Sprintf("%s 失败（退出码 %d）", serviceActionText(c.Action), code)
		if hint := serviceCodeHint(code); hint != "" {
			res.Message += "：" + hint
		}
		return
	}
	res.OK = true
	res.Message = serviceActionText(c.Action) + "成功"
}

func serviceActionText(action string) string {
	switch action {
	case "install":
		return "安装服务"
	case "uninstall":
		return "卸载服务"
	case "start":
		return "启动服务"
	case "stop":
		return "停止服务"
	case "restart":
		return "重启服务"
	case "set-start":
		return "修改启动类型"
	default:
		return action
	}
}

func serviceCodeHint(code uint32) string {
	switch code {
	case 3:
		return "服务已安装或未安装，请刷新状态"
	case 5:
		return "未获得管理员权限"
	case 1:
		return "详见服务日志（设置页「查看服务日志」或 dtk service logs）"
	default:
		return ""
	}
}

// findServiceExe 返回提权执行 `service <action>` 的可执行文件。
// GUI（cmd/toolkit）自身支持 service/run 子命令：通过 UAC 提权自身即可完成服务安装与管理，
// 不依赖发布包中是否附带 dtk.exe；服务注册的命令行也使用当前程序，便于后续原地更新。
func findServiceExe() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	if info, err := os.Stat(exe); err == nil && !info.IsDir() {
		return exe
	}
	return ""
}
