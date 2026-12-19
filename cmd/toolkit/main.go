// Deploy Toolkit —— Go + MyGo 重构版桌面部署工具。
// 入口：初始化数据目录 / 日志 / SQLite / SSH 连接池 / 后台调度，再启动 MyGo 界面。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/logging"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/ui"
	"deploy-toolkit-go/internal/updater"
)

func main() {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	dataDir := filepath.Join(home, ".deploy-toolkit-rs")
	logsDir := filepath.Join(dataDir, "logs")
	runsDir := filepath.Join(logsDir, "runs")
	_ = os.MkdirAll(runsDir, 0o700)

	// 初始化软件自身日志：logs/dtk.log 按天滚动，logs/crash.log 记录运行时崩溃堆栈；
	// 软件自身日志最多保留 3 天（启动时与滚动时自动清理）。
	cleanupLog, err := logging.Init(logsDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化日志失败:", err)
	} else {
		// 先注册清理，再注册崩溃捕获：defer 为后进先出，
		// 这样 panic 时 RecoverAndExit 会先于 cleanupLog 执行，日志文件仍处于打开状态。
		defer cleanupLog()
	}
	// 捕获主线程（含 MyGo 界面事件循环回调）的未捕获 panic：写入日志后以退出码 2 退出。
	defer logging.RecoverAndExit()
	updater.CleanupStaleOldBinary()

	db, err := store.New(filepath.Join(dataDir, "deploy-toolkit-rs.db"))
	if err != nil {
		slog.Error("初始化 SQLite 失败", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	// 部署运行日志按设置页配置的天数清理；软件自身日志在 CleanupOldLogs 内固定按 3 天清理。
	if retention, _ := db.GetSettingInt64("log_retention_days", 14); retention >= 0 {
		logging.CleanupOldLogs(logsDir, runsDir, retention)
	}

	evt := make(chan events.UiEvent, 256)
	pool := ssh.NewPool(filepath.Join(dataDir, "known_hosts"))
	deps := pipeline.NewDeps(db, pool, evt, dataDir, runsDir)
	if v, _ := db.GetSetting("insecure_hostkey"); v == "1" {
		deps.Insecure.Store(true)
	}

	be := backend.New(deps)
	be.Start()
	defer be.Stop()

	app := ui.NewApp(be, db)
	slog.Info("启动 Deploy Toolkit", "data_dir", dataDir)
	if err := app.Run(); err != nil {
		slog.Error("界面退出", "err", err)
		os.Exit(1)
	}
}
