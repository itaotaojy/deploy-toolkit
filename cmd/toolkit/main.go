// Deploy Toolkit —— Go + MyGo 重构版桌面部署工具。
// 入口：初始化数据目录 / 日志 / SQLite / SSH 连接池 / 后台调度（见 internal/appinit），再启动 MyGo 界面。
// 若以 `service …` 参数启动（GUI 提权安装/管理服务时复用本可执行文件），则转交控制台 CLI 处理。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"deploy-toolkit-go/internal/appinit"
	"deploy-toolkit-go/internal/cli"
	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/logging"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/ui"
)

func main() {
	args := os.Args[1:]
	// 控制台子命令（service / run）走 CLI 实现：GUI 通过 UAC 提权自身执行 `service install` 等操作。
	if len(args) > 0 && (args[0] == "service" || args[0] == "run") {
		os.Exit(cli.Main(args, os.Stdout, os.Stderr))
	}

	// 单实例：已有桌面实例（可能最小化在托盘）时只唤起它的主窗口，不新开进程、不重复初始化数据目录。
	if !ui.ClaimSingleInstance() {
		return
	}

	core, err := appinit.Init(appinit.Options{ServiceMode: false, Owner: instance.OwnerGUI})
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
	// defer 后进先出：先注册 Shutdown，再注册 RecoverAndExit，
	// 保证 panic 时日志仍在打开状态就被写入。
	defer core.Shutdown(10 * time.Second)
	defer logging.RecoverAndExit()

	// 提前注册系统 Toast 所需的 AUMID 快捷方式，确保首次发送通知即可正常弹出。
	notify.EnsureToastReady()

	// 仅当 DTK_PPROF=1 时开启本地 pprof，用于排查高 CPU / UI 空转。
	startPprofIfEnabled()

	app := ui.NewApp(core.Backend, core.DB)
	if err := app.Run(); err != nil {
		slog.Error("界面退出", "err", err)
		os.Exit(1)
	}
}
