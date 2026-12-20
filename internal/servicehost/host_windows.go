//go:build windows

// Package servicehost Windows 服务宿主：把 appinit.Core 的生命周期接入 SCM（ServiceMain / 控制请求）。
package servicehost

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows/svc"

	"deploy-toolkit-go/internal/appinit"
	"deploy-toolkit-go/internal/updater"
	"deploy-toolkit-go/internal/winservice"
)

// ShutdownTimeout 收到停止信号后的优雅停机窗口（秒）。
const ShutdownTimeout = 30 * time.Second

type handler struct {
	dataDir string
}

// Run 以 Windows 服务方式运行（由 SCM 启动，命令行应为 `… service run --data-dir <dir>`）。
func Run(dataDir string) error {
	if dataDir == "" {
		dataDir = appinit.ServiceDataDir()
	}
	return svc.Run(winservice.ServiceName, &handler{dataDir: dataDir})
}

// Execute 实现 svc.Handler：报告状态、初始化核心、阻塞等待 STOP/SHUTDOWN 并优雅退出。
func (h *handler) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending}
	slog.Info("服务启动中", "data_dir", h.dataDir)
	winservice.LogEvent("info", "Deploy Toolkit 服务正在启动")

	core, err := appinit.Init(appinit.Options{DataDir: h.dataDir, ServiceMode: true, Owner: "service"})
	if err != nil {
		slog.Error("服务初始化失败", "err", err)
		winservice.LogEvent("error", "服务初始化失败: "+err.Error())
		changes <- svc.Status{State: svc.Stopped}
		return false, 1
	}

	changes <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	winservice.LogEvent("info", fmt.Sprintf("Deploy Toolkit 服务已启动（PID %d，版本 %s）", os.Getpid(), updater.Version))

	for {
		c := <-r
		switch c.Cmd {
		case svc.Interrogate:
			changes <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			slog.Info("收到服务停止信号", "cmd", c.Cmd)
			changes <- svc.Status{State: svc.StopPending}
			winservice.LogEvent("info", "Deploy Toolkit 服务正在停止")
			core.Shutdown(ShutdownTimeout)
			PreparePendingUpdate(core.DataDir)
			winservice.LogEvent("info", "Deploy Toolkit 服务已停止")
			changes <- svc.Status{State: svc.Stopped}
			return false, 0
		}
	}
}

// PreparePendingUpdate 若存在待替换升级（updates/pending-update.json），在服务退出前
// 启动一个脱离服务进程组的临时副本 helper（`service apply-pending`），等本进程退出后
// 替换 exe 并重新启动服务。失败时仅记录日志，pending 文件保留待下次重试。
func PreparePendingUpdate(dataDir string) {
	p := updater.ReadPendingUpdate(dataDir)
	if p == nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		slog.Warn("待替换升级：获取当前程序路径失败", "err", err)
		return
	}
	target := p.TargetExe
	if target == "" {
		target = exe
	}
	tmpExe := filepath.Join(os.TempDir(), fmt.Sprintf("dtk-update-%d-%d.exe", os.Getpid(), time.Now().UnixNano()))
	if err := copySelf(exe, tmpExe); err != nil {
		slog.Warn("待替换升级：准备 helper 失败", "err", err)
		return
	}
	cmd := exec.Command(tmpExe, "service", "apply-pending",
		"--data-dir", dataDir,
		"--wait-pid", strconv.Itoa(os.Getpid()),
		"--target", target)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		slog.Warn("待替换升级：启动 helper 失败", "err", err)
		return
	}
	slog.Info("待替换升级：已启动更新 helper，将在服务退出后替换程序并重启服务", "helper", tmpExe, "target", target)
	_ = cmd.Process.Release()
}

func copySelf(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
