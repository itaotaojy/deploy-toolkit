// Package backend 后台命令循环：接收 UI 命令，调度 SSH / 流水线 / 调度器 / 更新器任务。
// 对应 Rust 版 src/backend.rs。
//
// Java 视角对照：
//   - Cmd 是带缓冲通道，接近“有界阻塞队列”；UI 把命令放入通道，后台循环读取。
//   - loop 是后台 goroutine（Go 轻量级线程），类似 Java 后台线程，但由 Go 调度。
//   - 每个部署/测试/下载命令再用 go func() 启动独立 goroutine，避免长任务阻塞命令循环。
//   - sync.Mutex 接近 Java synchronized/ReentrantLock；被保护的 map 即缓存表。
//   - 本层只做“命令分发 + 选择配置/条目 + 调流水线”，不直接拼装 SSH 细节。
package backend

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/gitsync"
	"deploy-toolkit-go/internal/inbound"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/remotebot"
	"deploy-toolkit-go/internal/scheduler"
	"deploy-toolkit-go/internal/ssh/sftp"
	"deploy-toolkit-go/internal/tail"
	"deploy-toolkit-go/internal/updater"
)

// Backend 后台调度入口。它持有共享依赖、tail 管理器、定时调度器和命令通道。
type Backend struct {
	Deps       *pipeline.Deps      // 共享依赖：存储、SSH 池、事件通道、日志目录、停止信号
	Tail       *tail.Manager       // 远程日志 tail 流管理器
	Sched      *scheduler.Manager  // cron 调度器
	Inbound    *inbound.Server     // 入站回调 HTTP 服务（IM 卡片回调 + 通用入站通知）
	RemoteBots *remotebot.Manager  // 远程打包机器人（飞书/钉钉长连接）
	Cmd        chan events.Command // UI 投递命令的入站通道（有缓冲，避免阻塞界面线程）

	// mu 保护 buildLog；Java 中可理解为守护这段 map 的锁。
	mu       sync.Mutex
	buildLog map[string]*os.File // 仅打包命令的日志文件句柄：runID -> file
}

// New 创建后台调度器。
func New(deps *pipeline.Deps) *Backend {
	b := &Backend{
		Deps:     deps,
		Cmd:      make(chan events.Command, 16),
		buildLog: map[string]*os.File{},
	}
	b.Tail = tail.NewManager()
	b.Sched = scheduler.NewManager(deps, b.fireSchedule)
	// 未显式注入通知分发器时默认创建（使用同一个 Store），保证流水线通知可用
	if deps.Notify == nil {
		deps.Notify = notify.NewDispatcher(deps.Store)
	}
	deps.Notify.SetPluginNotifier(b.pluginNotify)
	deps.Notify.SetActionLinkBuilder(b.notifyActionLinks)
	b.Inbound = inbound.New(inbound.Deps{
		Store:         deps.Store,
		Pipe:          deps,
		TriggerDeploy: b.redeployFromCallback,
		OnChange: func() {
			if deps.Notify != nil {
				deps.Notify.NotifyChanged()
			}
		},
	})
	b.RemoteBots = remotebot.NewManager(deps.Store, b.startRemoteBotDeploy)
	b.RemoteBots.StopRun = deps.StopRun
	b.RemoteBots.Emit = func(e events.UiEvent) {
		if deps.Evt != nil {
			deps.Evt <- e
		}
	}
	deps.OnRunFinished = func(runID string, ok bool, config *model.DeployConfig, result string) {
		if b.RemoteBots != nil {
			b.RemoteBots.OnRunFinished(runID, ok, config, result)
		}
	}
	return b
}

// startRemoteBotDeploy 由远程机器人指令触发：按配置全部条目发起部署（可带指令指定分支）。
func (b *Backend) startRemoteBotDeploy(configID, branch, trigger string) (string, error) {
	config, err := b.configByID(configID)
	if err != nil {
		return "", err
	}
	entries, err := b.selectEntries(configID, nil, nil)
	if err != nil {
		return "", err
	}
	return pipeline.StartDeployWithOptions(b.Deps, config, entries, false, trigger, pipeline.RunOptions{Branch: branch})
}

// reloadRemoteBots 同步机器人连接：BotID 为空重载全部；Reconnect 为真只重连指定机器人；
// 需要时再测试指定机器人连通性（列表「测试」按钮只测试，不重连其他机器人）。
func (b *Backend) reloadRemoteBots(botID string, test, reconnect bool) {
	if b.RemoteBots == nil {
		return
	}
	switch {
	case reconnect && botID != "":
		b.RemoteBots.ReloadBot(botID)
	case !test && botID == "":
		b.RemoteBots.Reload()
	}
	if test && botID != "" {
		b.RemoteBots.TestBot(botID)
	}
}

// redeployFromCallback 供入站 IM 回调 redeploy 动作调用：按原运行的配置重新发起一次部署。
func (b *Backend) redeployFromCallback(configID string) (string, error) {
	runID, err := b.startDeployByConfig(configID, false, nil, nil, "im_callback")
	if err != nil {
		slog.Error("IM 回调重新部署失败", "config", configID, "err", err)
		return "", err
	}
	b.Deps.Evt <- events.DeployStarted{RunID: runID, ConfigID: configID}
	return runID, nil
}

// reloadInbound 按最新设置启停/重启入站回调监听，并把结果回传 UI。
func (b *Backend) reloadInbound() {
	if b.Inbound == nil {
		return
	}
	err := b.Inbound.Reload()
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "入站回调监听失败: " + err.Error()}
	}
}

// Start 启动调度器与后台循环。
func (b *Backend) Start() {
	// 托盘菜单「暂停定时任务」持久化在设置 scheduler_paused；启动时恢复，服务模式同样生效。
	if b.Deps != nil && b.Deps.Store != nil {
		if v, err := b.Deps.Store.GetSetting("scheduler_paused"); err == nil && v == "1" {
			b.Sched.SetPaused(true)
			slog.Info("定时任务处于暂停状态（scheduler_paused=1），恢复前不触发计划")
		}
	}
	b.Sched.Start()
	b.Deps.Notify.Start()
	if b.Inbound != nil {
		if err := b.Inbound.Reload(); err != nil {
			slog.Warn("入站回调启动监听失败", "err", err)
		}
	}
	if b.RemoteBots != nil {
		b.RemoteBots.Start()
	}
	go b.loop()
}

// Stop 停止全部后台任务。
func (b *Backend) Stop() {
	if b.RemoteBots != nil {
		b.RemoteBots.Stop()
	}
	if b.Inbound != nil {
		b.Inbound.Stop()
	}
	b.Sched.Stop()
	b.Deps.Notify.Stop()
	b.Tail.StopAll()
	b.Deps.SSH.DisconnectAll()
}

// loop 持续从命令通道读取命令并分发；通道关闭后循环退出。
func (b *Backend) loop() {
	for cmd := range b.Cmd {
		b.dispatch(cmd)
	}
}

// dispatch 按命令类型分发到对应处理函数。
// 长耗时任务在处理函数内部再启动 goroutine，当前循环只负责接单。
func (b *Backend) dispatch(cmd events.Command) {
	switch c := cmd.(type) {
	case *events.TestHostCmd:
		go b.testHost(c.HostID)
	case *events.TestHostFormCmd:
		go b.testHostForm(c)
	case *events.ProbeAllHostsCmd:
		go b.probeAllHosts()
	case *events.StartDeployCmd:
		go b.startDeploy(c.ConfigID, c.SkipBuild, c.EntryIDs, c.TargetHostIDs, "manual")
	case *events.BuildOnlyCmd:
		go b.buildOnly(c.ConfigID, c.ForceClean, c.TargetHostIDs)
	case *events.RestartOnlyCmd:
		go b.restartOnly(c.ConfigID, c.EntryIDs, c.TargetHostIDs)
	case *events.UploadOnlyCmd:
		go b.uploadOnly(c.ConfigID, c.EntryIDs, c.TargetHostIDs)
	case *events.StopDeployCmd:
		b.Deps.Stop(c.RunID)
		b.Deps.Evt <- events.Toast{OK: true, Message: "已请求中止 run=" + c.RunID}
	case *events.StartTailCmd:
		go b.startTail(c.HostID, c.Path)
	case *events.StopTailCmd:
		b.Tail.StopTail(c.HostID, c.Path)
	case *events.ListRemoteDirCmd:
		go b.listRemoteDir(c.HostID, c.Path)
	case *events.ReloadSchedulesCmd:
		b.Sched.Reload()
	case *events.SetSchedulerPausedCmd:
		b.Sched.SetPaused(c.Paused)
		slog.Info("定时任务全局暂停状态已更新", "paused", c.Paused)
	case *events.ReloadInboundCmd:
		go b.reloadInbound()
	case *events.ReloadRemoteBotsCmd:
		go b.reloadRemoteBots(c.BotID, c.Test, c.Reconnect)
	case *events.CheckUpdatesCmd:
		go b.checkUpdates()
	case *events.DownloadUpdateCmd:
		go b.downloadUpdate(c.AssetURL, c.AssetName)
	case *events.ProbeToolchainCmd:
		go b.probeToolchain(c.Kind, c.Path)
	case *events.ServiceStatusCmd:
		go b.serviceStatus()
	case *events.ServiceActionCmd:
		go b.serviceAction(c)
	case *events.PluginRefreshIndexCmd:
		go b.pluginRefreshIndex(c.Force)
	case *events.PluginPlanCmd:
		go b.pluginPlan(c)
	case *events.PluginInstallCmd:
		go b.pluginInstall(c)
	case *events.PluginUpgradeCmd:
		go b.pluginUpgrade(c)
	case *events.PluginRemoveCmd:
		go b.pluginRemove(c)
	case *events.PluginSetEnabledCmd:
		go b.pluginSetEnabled(c)
	default:
		slog.Warn("未知后台命令", "kind", cmd)
	}
}

// ---------- 命令处理 ----------

// testHost 测试单台主机并把结果通过事件回传 UI。
func (b *Backend) testHost(hostID string) {
	msg, err := b.testHostResult(hostID)
	if err != nil {
		b.Deps.Evt <- events.HostTestResult{HostID: hostID, OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.HostTestResult{HostID: hostID, OK: true, Message: msg}
}

// testHostResult 单台主机探测的纯执行逻辑：供单测与批量探测复用，不直接发送事件。
func (b *Backend) testHostResult(hostID string) (string, error) {
	host, err := b.Deps.Store.GetHost(hostID)
	insecure := b.Deps.Insecure.Load()
	if err != nil {
		return "", err
	}
	if host == nil {
		return "", fmt.Errorf("主机不存在")
	}
	msg, err := b.Deps.SSH.TestHost(b.Deps.Store, host, insecure)
	if err != nil {
		slog.Error("测试连接失败", "host", host.Name, "err", err)
		return "", err
	}
	slog.Info("测试连接成功", "host", host.Name, "msg", msg)
	return msg, nil
}

// testHostForm 测试主机编辑表单里当前填写（可能尚未保存）的连接信息。
// 编辑已有主机时，密码/口令留空表示“不修改”，这里回退读取数据库里已保存的凭据再测试。
func (b *Backend) testHostForm(c *events.TestHostFormCmd) {
	host := c.Host
	password := strings.TrimSpace(c.Password)
	passphrase := strings.TrimSpace(c.Passphrase)
	if host.ID != "" {
		if cred, err := b.Deps.Store.GetCredential(host.ID); err == nil {
			if password == "" && cred.Password != nil {
				password = *cred.Password
			}
			if passphrase == "" && cred.Passphrase != nil {
				passphrase = *cred.Passphrase
			}
		}
	}
	insecure := b.Deps.Insecure.Load()
	msg, err := b.Deps.SSH.TestHostForm(b.Deps.Store, &host, password, passphrase, insecure)
	if err != nil {
		b.Deps.Evt <- events.TestHostFormResult{OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.TestHostFormResult{OK: true, Message: msg}
}

// probeAllHosts 并发探测全部主机：最多同时 5 台，逐台结果复用 HostTestResult，结束后发汇总事件。
func (b *Backend) probeAllHosts() {
	hosts, err := b.Deps.Store.ListHosts()
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "读取主机列表失败: " + err.Error()}
		return
	}
	total := len(hosts)
	b.Deps.Evt <- events.ProbeAllStarted{Total: total}

	sem := make(chan struct{}, 5) // 并发槽位：避免一次对 20 台主机同时建立连接
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount, failCount := 0, 0

	for i := range hosts {
		host := hosts[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			msg, err := b.testHostResult(host.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failCount++
				b.Deps.Evt <- events.HostTestResult{HostID: host.ID, OK: false, Message: err.Error()}
				return
			}
			okCount++
			b.Deps.Evt <- events.HostTestResult{HostID: host.ID, OK: true, Message: msg}
		}()
	}
	wg.Wait()
	b.Deps.Evt <- events.ProbeAllFinished{Total: total, OKCount: okCount, FailCount: failCount}
}

func (b *Backend) startDeploy(configID string, skipBuild bool, entryIDs []string, targetHostIDs []string, trigger string) {
	runID, err := b.startDeployByConfig(configID, skipBuild, entryIDs, targetHostIDs, trigger)
	if err != nil {
		slog.Error("启动部署失败", "config", configID, "err", err)
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动部署失败: " + err.Error()}
		return
	}
	b.Deps.Evt <- events.DeployStarted{RunID: runID, ConfigID: configID}
}

// startDeployByConfig 按配置 id 启动部署（manual / schedule 共用）。
func (b *Backend) startDeployByConfig(configID string, skipBuild bool, entryIDs []string, targetHostIDs []string, trigger string) (string, error) {
	config, err := b.configByID(configID)
	if err != nil {
		return "", err
	}
	entries, err := b.selectEntries(configID, entryIDs, targetHostIDs)
	if err != nil {
		return "", err
	}
	return pipeline.StartDeploy(b.Deps, config, entries, skipBuild, trigger)
}

func (b *Backend) restartOnly(configID string, entryIDs []string, targetHostIDs []string) {
	runID, err := b.restartOnlyByConfig(configID, entryIDs, targetHostIDs)
	if err != nil {
		slog.Error("启动仅重启失败", "config", configID, "err", err)
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动重启失败: " + err.Error()}
		return
	}
	b.Deps.Evt <- events.DeployStarted{RunID: runID, ConfigID: configID}
	b.Deps.Evt <- events.Toast{OK: true, Message: "已发起重启 run=" + runID}
}

func (b *Backend) restartOnlyByConfig(configID string, entryIDs []string, targetHostIDs []string) (string, error) {
	config, err := b.configByID(configID)
	if err != nil {
		return "", err
	}
	entries, err := b.selectEntries(configID, entryIDs, targetHostIDs)
	if err != nil {
		return "", err
	}
	return pipeline.StartRestart(b.Deps, config, entries, "restart")
}

// uploadOnly 仅上传：不构建、不执行远端命令，只上传已有产物。
func (b *Backend) uploadOnly(configID string, entryIDs []string, targetHostIDs []string) {
	config, err := b.configByID(configID)
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动上传失败: " + err.Error()}
		return
	}
	entries, err := b.selectEntries(configID, entryIDs, targetHostIDs)
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动上传失败: " + err.Error()}
		return
	}
	runID, err := pipeline.StartUpload(b.Deps, config, entries, "upload")
	if err != nil {
		slog.Error("启动仅上传失败", "config", configID, "err", err)
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动上传失败: " + err.Error()}
		return
	}
	b.Deps.Evt <- events.DeployStarted{RunID: runID, ConfigID: configID}
	b.Deps.Evt <- events.Toast{OK: true, Message: "已发起上传 run=" + runID}
}

// buildOnly 仅打包：独立执行构建（不部署）。
func (b *Backend) buildOnly(configID string, forceClean bool, targetHostIDs []string) {
	config, err := b.configByID(configID)
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动构建失败: " + err.Error()}
		return
	}
	plugin := build.ByID(config.BuildType)
	modules := splitCSV(config.BuildModules)
	buildDesc := fmt.Sprintf("type=%s dir=%s", plugin.ID(), config.ProjectDir)
	if len(plugin.ConfigSchema()) == 0 {
		buildDesc = "goal=" + plugin.ComposeGoal(config.BuildGoal, modules, forceClean)
	}

	branch := ""
	if config.GitEnabled {
		branch = strings.TrimSpace(config.GitBranch)
		if branch == "" {
			branch = "main"
		}
	}
	runID, err := b.Deps.Store.CreateRunWithBranch(config.ID, "build", branch)
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "启动构建失败: " + err.Error()}
		return
	}
	logPath := filepath.Join(b.Deps.RunsDir, runID+".log")
	_ = b.Deps.Store.SetRunLogPath(runID, logPath)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		b.Deps.Evt <- events.Toast{OK: false, Message: "打开构建日志失败: " + err.Error()}
		return
	}
	b.mu.Lock()
	b.buildLog[runID] = f
	b.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	b.Deps.RegisterStop(runID, cancel)

	go func() {
		defer cancel()
		defer b.Deps.RemoveStop(runID)
		defer b.closeBuildLog(runID)

		label := ""
		if forceClean {
			label = "（强制 clean，全量重编译）"
		}
		targetDesc := "全部目标主机"
		if len(targetHostIDs) > 0 {
			var names []string
			for _, hid := range targetHostIDs {
				if h, e := b.Deps.Store.GetHost(hid); e == nil && h != nil {
					if strings.TrimSpace(h.Name) != "" {
						names = append(names, h.Name)
					} else {
						names = append(names, h.Host)
					}
				}
			}
			targetDesc = "目标主机: " + strings.Join(names, "、")
		}
		b.writeBuildLine(runID, f, fmt.Sprintf("[BUILD] 打包模式%s（%s）%s（%s）", label, plugin.Label(), buildDesc, targetDesc), events.LevelInfo)

		var runErr error
		// 同一项目目录的 Git 同步/构建互斥（与标准部署流水线共用锁）。
		if dir := strings.TrimSpace(config.ProjectDir); dir != "" {
			release, ok := gitsync.AcquireRepo(dir)
			if !ok {
				runErr = fmt.Errorf("项目目录正在被另一任务使用（%s）", dir)
			} else {
				defer release()
			}
		}
		// 构建前 Git 同步（与部署流水线语义一致：不 reset / stash / 强推）。
		if runErr == nil && config.GitEnabled {
			remote := strings.TrimSpace(config.GitRemote)
			if remote == "" {
				remote = "origin"
			}
			timeout := time.Duration(config.GitTimeoutSec) * time.Second
			if timeout <= 0 {
				timeout = 120 * time.Second
			}
			b.writeBuildLine(runID, f, fmt.Sprintf("[GIT] Git 同步开始：remote=%s branch=%s", remote, branch), events.LevelInfo)
			gres, gerr := gitsync.Sync(ctx, gitsync.Options{ProjectDir: config.ProjectDir, Remote: remote, Branch: branch, Timeout: timeout}, func(line string, errLine bool) {
				lv := events.LevelInfo
				if errLine {
					lv = events.LevelError
				}
				b.writeBuildLine(runID, f, line, lv)
			})
			if gerr != nil {
				runErr = fmt.Errorf("[GIT] %w", gerr)
			} else {
				if err := b.Deps.Store.SetRunGit(runID, gres.Branch, gres.Commit); err != nil {
					slog.Warn("回填 Git 结果失败", "run", runID, "err", err)
				}
				b.writeBuildLine(runID, f, fmt.Sprintf("[GIT] Git 同步完成：%s/%s @ %s", remote, gres.Branch, gres.Short), events.LevelInfo)
			}
		}
		if runErr == nil {
			req := build.RequestFromConfig(config, func(k string) string { return b.settingString(k) }, runID, func(line string) {
				b.writeBuildLine(runID, f, line, events.FromLine(line))
			}, ctx)
			if forceClean {
				req.ForceClean = true
			}
			runErr = plugin.Run(req)
			if runErr == nil {
				b.writeBuildLine(runID, f, "[BUILD] 构建成功", events.LevelInfo)
				// 仅打包模式同样执行插件步骤
				if perr := pipeline.RunPluginSteps(b.Deps, config, runID, func(line string, lv events.LogLevel) {
					b.writeBuildLine(runID, f, line, lv)
				}, ctx); perr != nil {
					runErr = perr
				}
			}
		}
		if runErr != nil {
			b.writeBuildLine(runID, f, "[BUILD] [ERROR] 构建失败: "+runErr.Error(), events.LevelError)
			_ = b.Deps.Store.FinishRun(runID, false, "[]")
			b.Deps.Evt <- events.Toast{OK: false, Message: "构建失败: " + runErr.Error()}
			b.notifyBuildResult(config, runID, logPath, false, runErr.Error())
		} else {
			_ = b.Deps.Store.FinishRun(runID, true, "[]")
			b.Deps.Evt <- events.Toast{OK: true, Message: "构建成功"}
			b.notifyBuildResult(config, runID, logPath, true, "构建成功")
		}
		b.Deps.Evt <- events.DeployFinished{RunID: runID, OK: true}
	}()
	b.Deps.Evt <- events.DeployStarted{RunID: runID, ConfigID: configID}
	b.Deps.Evt <- events.Toast{OK: true, Message: "构建已启动 run=" + runID}
}

// probeToolchain 设置页「工具链 → 检测」：解析并执行 --version 后回传结果。
func (b *Backend) probeToolchain(kind, path string) {
	msg, err := build.ProbeToolchain(kind, path)
	if err != nil {
		b.Deps.Evt <- events.ToolchainProbeResult{Kind: kind, OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.ToolchainProbeResult{Kind: kind, OK: true, Message: msg}
}

// notifyBuildResult 仅打包结束后按通知规则分发（失败时附日志末尾）。
func (b *Backend) notifyBuildResult(config *model.DeployConfig, runID, logPath string, ok bool, result string) {
	if b.Deps.Notify == nil {
		return
	}
	evType := notify.EventRunFailed
	if ok {
		evType = notify.EventRunSuccess
	}
	ev := notify.Event{
		Type: evType, ConfigID: config.ID, ConfigName: config.Name, Action: "打包",
		RunID: runID, Trigger: "build", Result: result,
	}
	if ok {
		ev.Status = "成功"
	} else {
		ev.Status = "失败"
		if data, err := os.ReadFile(logPath); err == nil {
			lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
				lines = lines[:len(lines)-1]
			}
			if len(lines) > 10 {
				lines = lines[len(lines)-10:]
			}
			ev.LogTail = lines
		}
	}
	b.Deps.Notify.Notify(ev)
}

func (b *Backend) startTail(hostID string, path *string) {
	host, err := b.Deps.Store.GetHost(hostID)
	if err != nil || host == nil {
		slog.Error("tail 目标主机不存在", "host", hostID)
		return
	}
	b.Tail.Start(b.Deps, host, path)
}

func (b *Backend) listRemoteDir(hostID, path string) {
	insecure := b.Deps.Insecure.Load()
	var entries []model.RemoteEntry
	var errStr string
	host, err := b.Deps.Store.GetHost(hostID)
	switch {
	case err != nil:
		errStr = err.Error()
	case host == nil:
		errStr = "主机不存在"
	default:
		client, err := b.Deps.SSH.Get(b.Deps.Store, host, insecure)
		if err != nil {
			errStr = "连接失败: " + err.Error()
		} else {
			list, err := sftp.ListDir(client, host.Name, path)
			if err != nil {
				errStr = err.Error()
			} else {
				entries = list
			}
		}
	}
	if errStr != "" {
		slog.Error("列远程目录失败", "host", hostID, "path", path, "err", errStr)
	}
	b.Deps.Evt <- events.RemoteDirListed{HostID: hostID, Path: path, Entries: entries, Error: strPtr(errStr)}
}

func (b *Backend) checkUpdates() {
	rel, err := updater.FetchLatest()
	if err != nil {
		slog.Error("检查更新失败", "err", err)
		b.Deps.Evt <- events.UpdateCheckResult{Latest: nil, Error: strPtr(err.Error())}
		return
	}
	if rel == nil {
		slog.Info("已是最新版本")
		b.Deps.Evt <- events.UpdateCheckResult{Latest: nil, Error: nil}
		return
	}
	slog.Info("发现新版本", "tag", rel.Tag)
	b.Deps.Evt <- events.UpdateCheckResult{Latest: rel, Error: nil}
}

func (b *Backend) downloadUpdate(assetURL, assetName string) {
	updatesDir := filepath.Join(b.Deps.DataDir, "updates")
	archive, err := updater.Download(assetURL, assetName, updatesDir, func(received, total uint64) {
		b.Deps.Evt <- events.UpdateDownloadProgress{Received: received, Total: total}
	})
	if err != nil {
		b.Deps.Evt <- events.UpdateDownloadDone{OK: false, Message: err.Error()}
		return
	}
	path, err := updater.Extract(archive, updatesDir)
	if err != nil {
		b.Deps.Evt <- events.UpdateDownloadDone{OK: false, Message: err.Error()}
		return
	}
	slog.Info("更新包下载完成", "path", path)
	b.Deps.Evt <- events.UpdateDownloadDone{OK: true, ExePath: &path, Message: ""}
}

// fireSchedule 定时计划命中后触发部署。
func (b *Backend) fireSchedule(deps *pipeline.Deps, sched *model.Schedule) {
	slog.Info("定时计划触发", "config", sched.ConfigName, "cron", sched.Cron)
	if err := b.Deps.Store.TouchSchedule(sched.ID); err != nil {
		slog.Error("更新定时任务执行时间失败", "err", err)
	}
	if _, err := b.startDeployByConfig(sched.ConfigID, false, nil, nil, "schedule"); err != nil {
		slog.Error("定时部署失败", "config", sched.ConfigName, "err", err)
	}
}

// ---------- helpers ----------

// configByID 从配置列表中按 ID 查找配置；找不到时返回错误。
func (b *Backend) configByID(configID string) (*model.DeployConfig, error) {
	configs, err := b.Deps.Store.ListConfigs()
	if err != nil {
		return nil, err
	}
	for i := range configs {
		if configs[i].ID == configID {
			return &configs[i], nil
		}
	}
	return nil, fmt.Errorf("部署配置不存在 id=%s", configID)
}

// selectEntries 按选择结果过滤条目与目标主机：
// entryIDs 非空 = 精确条目集合，空 = 只看启用条目；
// targetHostIDs 非空 = 只保留这些目标主机（勾选多选），空 = 保留全部目标。
func (b *Backend) selectEntries(configID string, entryIDs []string, targetHostIDs []string) ([]model.ArtifactEntry, error) {
	entries, err := b.Deps.Store.EntriesOfConfig(configID)
	if err != nil {
		return nil, err
	}
	var targetSet map[string]bool
	if len(targetHostIDs) > 0 {
		targetSet = map[string]bool{}
		for _, id := range targetHostIDs {
			targetSet[id] = true
		}
	}
	var out []model.ArtifactEntry
	if len(entryIDs) == 0 {
		for _, e := range entries {
			if e.Enabled {
				out = append(out, e)
			}
		}
	} else {
		set := map[string]bool{}
		for _, id := range entryIDs {
			set[id] = true
		}
		for _, e := range entries {
			if set[e.ID] {
				out = append(out, e)
			}
		}
	}
	if targetSet != nil {
		for i := range out {
			var kept []model.HostTarget
			for _, tg := range out[i].Targets {
				if targetSet[tg.Host.ID] {
					kept = append(kept, tg)
				}
			}
			out[i].Targets = kept
		}
		// 过滤后没有目标主机的条目不再执行
		filtered := out[:0]
		for _, e := range out {
			if len(e.Targets) > 0 {
				filtered = append(filtered, e)
			}
		}
		out = filtered
	} else {
		filtered := out[:0]
		for _, e := range out {
			if len(e.Targets) > 0 {
				filtered = append(filtered, e)
			}
		}
		out = filtered
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有可执行的产物品目或目标主机（可能均未勾选、已停用或未配置目标）")
	}
	return out, nil
}

// settingString 读取字符串设置；读取失败时返回空字符串，不阻断命令执行。
func (b *Backend) settingString(key string) string {
	v, _ := b.Deps.Store.GetSetting(key)
	return v
}

// settingBool 读取布尔设置；缺失/非法回退 default。
func (b *Backend) settingBool(key string, def bool) bool {
	v, err := b.Deps.Store.GetSetting(key)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	return v == "1" || strings.EqualFold(v, "true")
}

// writeBuildLine 把仅打包日志同时推送到 UI 事件通道和日志文件。
func (b *Backend) writeBuildLine(runID string, f *os.File, line string, level events.LogLevel) {
	b.Deps.Evt <- events.DeployLog{RunID: runID, Line: line, Level: level}
	if f != nil {
		fmt.Fprintf(f, "[%s] %s\n", fmtTime(), line)
		_ = f.Sync()
	}
}

// closeBuildLog 关闭并清理某条仅打包运行的日志句柄，避免文件句柄泄漏。
func (b *Backend) closeBuildLog(runID string) {
	b.mu.Lock()
	if f, ok := b.buildLog[runID]; ok {
		_ = f.Close()
		delete(b.buildLog, runID)
	}
	b.mu.Unlock()
}

// splitCSV 按逗号拆分字符串并去除空白；空项会被忽略。
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// strPtr 把字符串转为可空指针；空串返回 nil，用于事件中的“可选错误信息”。
func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// fmtTime 取当前时间的时分秒部分，用于日志行时间戳。
func fmtTime() string { return model.Now()[11:] }
