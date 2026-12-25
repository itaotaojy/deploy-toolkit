// Package appinit 抽取桌面端（GUI）与服务端（headless）共用的启动初始化逻辑：
// 数据目录锁 → 日志 → SQLite → 设置/清理 → SSH 池 → 部署引擎/调度器/通知队列。
// 不依赖 MyGo UI，可被 cmd/toolkit（GUI）与 cmd/dtk（服务/前台无头）直接复用。
package appinit

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/logging"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/svcdir"
	"deploy-toolkit-go/internal/updater"
)

// 数据目录相关常量（与 svcdir 保持一致）。
const (
	// DesktopDirName 桌面端默认数据目录（位于用户主目录下）。
	DesktopDirName = svcdir.DesktopDirName
	// ServiceDirName 服务端默认数据目录名（位于 ProgramData 下）。
	ServiceDirName = svcdir.ServiceDirName
	// DBFileName SQLite 数据库文件名。
	DBFileName = svcdir.DBFileName
)

// DesktopDataDir 桌面端默认数据目录：%USERPROFILE%\.deploy-toolkit-rs。
func DesktopDataDir() string { return svcdir.Desktop() }

// ServiceDataDir 服务端默认数据目录：Windows 为 %ProgramData%\DeployToolkit，其他平台退化为桌面目录。
func ServiceDataDir() string { return svcdir.Service() }

// Options 初始化选项。
type Options struct {
	DataDir     string // 数据目录（空 = 按 ServiceMode 取默认）
	ServiceMode bool   // true=无头服务模式：事件通道由后台消费、写 service.ready、不弹出任何界面
	Owner       string // 锁持有者标识：gui | service（空 = 按 ServiceMode 推导）
}

// Core 初始化完成后的核心运行时句柄。
type Core struct {
	DataDir     string
	LogsDir     string
	RunsDir     string
	ServiceMode bool

	DB      *store.Store
	Deps    *pipeline.Deps
	Backend *backend.Backend

	lock       *instance.Lock
	cleanupLog func()
	stopOnce   sync.Once
}

// Init 按顺序完成全部初始化；任一步失败会回滚已获取的资源。
func Init(opts Options) (*Core, error) {
	if opts.DataDir == "" {
		if opts.ServiceMode {
			opts.DataDir = ServiceDataDir()
		} else {
			opts.DataDir = DesktopDataDir()
		}
	}
	owner := opts.Owner
	if owner == "" {
		if opts.ServiceMode {
			owner = instance.OwnerService
		} else {
			owner = instance.OwnerGUI
		}
	}
	dataDir := opts.DataDir
	logsDir := filepath.Join(dataDir, "logs")
	runsDir := filepath.Join(logsDir, "runs")

	lock, err := instance.Acquire(dataDir, owner)
	if err != nil {
		return nil, err
	}
	rollback := func() {
		if lock != nil {
			lock.Release()
		}
	}

	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		rollback()
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}

	cleanupLog, logErr := logging.Init(logsDir)
	var cleanup func()
	if logErr == nil {
		cleanup = cleanupLog
	} else {
		// 日志初始化失败不阻断核心功能（桌面端原有行为）
		fmt.Fprintln(os.Stderr, "初始化日志失败:", logErr)
	}
	updater.CleanupStaleOldBinary()

	fileCfg := LoadConfig(dataDir)
	if fileCfg.LogLevel != "" {
		logging.SetLevel(fileCfg.LogLevel)
	}

	db, err := store.New(filepath.Join(dataDir, DBFileName))
	if err != nil {
		slog.Error("初始化 SQLite 失败", "err", err)
		if cleanup != nil {
			cleanup()
		}
		rollback()
		return nil, err
	}
	ApplyFileConfig(db, fileCfg)

	// 部署运行日志按设置页配置的天数清理；软件自身日志在 CleanupOldLogs 内固定按 3 天清理。
	if retention, _ := db.GetSettingInt64("log_retention_days", 14); retention >= 0 {
		logging.CleanupOldLogs(logsDir, runsDir, retention)
	}

	// 上次进程退出时遗留的 running 记录已不可能再收到结束事件：启动时立即标记为失败，避免界面卡在“运行中”。
	if n, rerr := db.RecoverInterruptedRuns("应用已重启，上次任务被中断"); rerr != nil {
		slog.Warn("收口遗留运行记录失败", "err", rerr)
	} else if n > 0 {
		slog.Warn("已把遗留的运行中记录标记为失败", "count", n)
	}

	evt := make(chan events.UiEvent, 256)
	if opts.ServiceMode {
		// 无头模式没有 UI 消费者，必须由后台协程持续排空事件通道，否则流水线写事件会阻塞。
		go drainEvents(evt)
	}
	pool := ssh.NewPool(filepath.Join(dataDir, "known_hosts"))
	deps := pipeline.NewDeps(db, pool, evt, dataDir, runsDir)
	if v, _ := db.GetSetting("insecure_hostkey"); v == "1" {
		deps.Insecure.Store(true)
	}
	be := backend.New(deps)
	be.Start()

	core := &Core{
		DataDir:     dataDir,
		LogsDir:     logsDir,
		RunsDir:     runsDir,
		ServiceMode: opts.ServiceMode,
		DB:          db,
		Deps:        deps,
		Backend:     be,
		lock:        lock,
		cleanupLog:  cleanup,
	}

	if opts.ServiceMode {
		now := StartedAt().Format("2006-01-02 15:04:05")
		info := instance.ReadyInfo{PID: os.Getpid(), Version: updater.Version, StartedAt: now, DataDir: dataDir}
		if werr := instance.WriteReady(dataDir, info); werr != nil {
			slog.Warn("写入 service.ready 失败", "err", werr)
		}
		slog.Info("后台服务已就绪", "pid", os.Getpid(), "version", updater.Version, "data_dir", dataDir)
	} else {
		slog.Info("启动 Deploy Toolkit", "data_dir", dataDir)
	}
	return core, nil
}

// Shutdown 优雅停机：停止调度 → 取消运行中任务并等待（最多 timeout）→ 停止通知/连接池 → 关库 → 删 ready → 释放锁。
// 可安全重复调用。
func (c *Core) Shutdown(timeout time.Duration) {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		slog.Info("开始优雅停机", "timeout", timeout.String())
		if c.Backend != nil {
			// 1) 不再触发新的定时任务
			c.Backend.Sched.Stop()
			// 2) 取消所有运行中的部署/构建，等待其落库结束
			if ids := c.Deps.StopAll(); len(ids) > 0 {
				slog.Info("正在取消运行中的任务", "count", len(ids), "runs", ids)
				if !c.Deps.WaitIdle(timeout) {
					slog.Warn("等待运行中任务结束超时，强制继续停机", "timeout", timeout.String(), "active", c.Deps.ActiveRuns())
				}
			}
			// 3) 停止通知队列（进行中的发送最多等待 sendTimeout；未发完的保持 pending 下次启动恢复）
			c.Backend.Stop()
		}
		// 应用退出：清理尚未到空闲超时的 mvnd 守护进程，避免残留常驻内存。
		build.StopMavenDaemonOnExit(2 * time.Second)
		instance.RemoveReady(c.DataDir)
		if c.DB != nil {
			_ = c.DB.Close()
		}
		if c.lock != nil {
			c.lock.Release()
		}
		slog.Info("后台服务已停止")
		if c.cleanupLog != nil {
			c.cleanupLog()
		}
	})
}

// drainEvents 服务模式下的 UI 事件消费者：只把关键事件写入文件日志，不阻塞生产者。
func drainEvents(evt <-chan events.UiEvent) {
	for e := range evt {
		switch v := e.(type) {
		case events.DeployStarted:
			slog.Info("任务开始", "run", v.RunID, "config", v.ConfigID)
		case events.DeployQueued:
			if v.Queued {
				slog.Info("任务进入排队，待执行", "run", v.RunID, "config", v.ConfigID)
			} else {
				slog.Info("任务离开排队，开始执行", "run", v.RunID, "config", v.ConfigID)
			}
		case events.DeployFinished:
			slog.Info("任务结束", "run", v.RunID, "ok", v.OK)
		case events.Toast:
			if v.OK {
				slog.Info("后台提示", "msg", v.Message)
			} else {
				slog.Warn("后台提示", "msg", v.Message)
			}
		case events.HostResult:
			if !v.OK {
				slog.Warn("主机执行失败", "run", v.RunID, "host", v.HostID, "msg", v.Message)
			}
		case events.DeployLog:
			// 流水线已通过 slog 写入同一条日志，这里不重复记录
		case events.DeployLogBatch:
			// 批量日志同上：服务模式无需逐行落应用日志
		}
	}
}
