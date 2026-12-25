// Package pipeline 部署流水线：BEFORE → BUILD → ARTIFACT → UPLOAD(并行) → EXEC → HEALTH。
// 与 Rust 版语义一致：默认强制构建（可跳过）、多机并行（信号量）、失败汇总而非首错即停。
// 对应 Rust 版 src/pipeline.rs。
//
// Java 视角对照：
//   - context.Context 贯穿整条任务：类似可取消的执行上下文，用户点“停止”时取消子进程/远端命令。
//   - sync.WaitGroup 接近 Java CountDownLatch：等所有主机 goroutine 完成后再汇总结果。
//   - 带缓冲 channel struct{}{} 作为信号量，控制同时并行的主机数量（MaxParallel）。
//   - atomic.Bool 是无锁原子布尔，接近 AtomicBoolean，用于记录“是否全部成功”。
//   - 每个主机一个 goroutine；主机内部再按产物顺序上传/执行命令。
package pipeline

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"deploy-toolkit-go/internal/artifact"
	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/gitsync"
	"deploy-toolkit-go/internal/hook"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/ssh/sftp"
	"deploy-toolkit-go/internal/store"
)

// Deps 后台共享依赖（store/ssh/事件通道/目录/停止信号/insecure 开关）。
// 多个流水线任务和后台命令共享同一组依赖，避免每个任务重复持有数据库/连接池。
type Deps struct {
	Store    *store.Store        // 持久化层：配置、主机、运行记录、定时任务、设置
	SSH      *ssh.Pool           // SSH 连接池：复用客户端连接
	Evt      chan events.UiEvent // 后台 → UI 的事件通道；界面只消费事件，不直接回调后台
	DataDir  string              // 用户数据目录（~/.deploy-toolkit-rs）
	RunsDir  string              // 部署运行日志目录 logs/runs
	Insecure atomic.Bool         // 是否跳过主机密钥校验（设置页开关）
	Notify   *notify.Dispatcher  // 通知分发器（按规则推送到钉钉/企微/飞书/Webhook；nil 时仅走旧版 hook_url）

	// OnRunFinished 运行结束回调（远程打包机器人据此回复结果）；可选。
	OnRunFinished func(runID string, ok bool, config *model.DeployConfig, result string)

	// mu 保护 stopMap 与 finished；stopMap 记录 runID 到取消函数的映射。
	mu       sync.Mutex
	stopMap  map[string]context.CancelFunc
	finished map[string]bool // 已经有人认领收尾（落库 + 发结束事件）的 runID，防止重复收尾

	// 全局构建并发闸门：打包（含部署流水线的构建阶段）同时最多 MaxConcurrentBuilds 个，
	// 超出后按 FIFO 排队，避免一次性启动几十个 Maven/Java 进程把整机与界面拖垮。
	buildSem     chan struct{}
	buildQueueMu sync.Mutex
	buildQueue   []chan struct{} // FIFO 等待队列；队首被唤醒时直接继承已占用的槽位

	// 每个 run 的日志批处理器：高频逐行日志合并为批量事件 + 单次文件写入。
	logBatchMu sync.Mutex
	logBatches map[string]*logBatcher
}

// MaxConcurrentBuilds 同时进行的构建任务上限；超出后进入排队，有空位自动开始。
const MaxConcurrentBuilds = 2

// NewDeps 创建依赖集合。
func NewDeps(s *store.Store, pool *ssh.Pool, evt chan events.UiEvent, dataDir, runsDir string) *Deps {
	return &Deps{
		Store:    s,
		SSH:      pool,
		Evt:      evt,
		DataDir:  dataDir,
		RunsDir:  runsDir,
		stopMap:  map[string]context.CancelFunc{},
		buildSem: make(chan struct{}, MaxConcurrentBuilds),
	}
}

// RegisterStop 登记一次运行的停止信号。
func (d *Deps) RegisterStop(runID string, cancel context.CancelFunc) {
	d.mu.Lock()
	d.stopMap[runID] = cancel
	d.mu.Unlock()
}

// ClaimFinish 抢占一次运行的“收尾权”：只有第一个调用者返回 true。
//
// 一次运行有两种可能的收尾时机：
//  1. 正常执行完毕，由流水线 goroutine 在 finalizeRun / buildOnly 里收尾；
//  2. 用户点击「停止」，后台立即把运行标记为失败并通知 UI（不等构建进程真正退出），
//     保证界面状态和「部署/打包」按钮瞬间恢复可用。
//
// 两边都先调用 ClaimFinish，抢到的一方才写库、发 DeployFinished、发通知，另一方只做资源清理。
func (d *Deps) ClaimFinish(runID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished == nil {
		d.finished = map[string]bool{}
	}
	if d.finished[runID] {
		return false
	}
	d.finished[runID] = true
	return true
}

// ReleaseFinish 释放收尾标记（流水线 goroutine 彻底结束后调用，避免 map 无限增长）。
func (d *Deps) ReleaseFinish(runID string) {
	d.mu.Lock()
	delete(d.finished, runID)
	d.mu.Unlock()
}

// RemoveStop 移除运行的停止信号。
func (d *Deps) RemoveStop(runID string) {
	d.mu.Lock()
	delete(d.stopMap, runID)
	d.mu.Unlock()
}

// Stop 中止指定运行（未登记则忽略）。
func (d *Deps) Stop(runID string) {
	_ = d.StopRun(runID)
}

// StopRun 中止指定运行并返回该运行是否仍在进行（登记在 stopMap 中）。
// 入站回调（cancel_run）等外部入口依赖返回值判断「运行已结束」。
func (d *Deps) StopRun(runID string) bool {
	d.mu.Lock()
	cancel, ok := d.stopMap[runID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
	return ok
}

// ActiveRuns 返回当前登记中的运行数量（含部署/构建/上传等）。
// TryAcquireBuildSlot 尝试立即占用一个全局构建并发槽位（不排队）。
func (d *Deps) TryAcquireBuildSlot() (func(), bool) {
	d.buildQueueMu.Lock()
	defer d.buildQueueMu.Unlock()
	if len(d.buildQueue) > 0 {
		return nil, false
	}
	select {
	case d.buildSem <- struct{}{}:
		return d.releaseBuildSlot, true
	default:
		return nil, false
	}
}

// WaitBuildSlot 按 FIFO 排队等待全局构建并发槽位；ctx 取消（用户停止）时退出并返回 false。
func (d *Deps) WaitBuildSlot(ctx context.Context) (func(), bool) {
	ch := make(chan struct{}, 1)
	d.buildQueueMu.Lock()
	d.buildQueue = append(d.buildQueue, ch)
	d.buildQueueMu.Unlock()

	select {
	case <-ch:
		return d.releaseBuildSlot, true
	case <-ctx.Done():
		d.buildQueueMu.Lock()
		found := false
		for i, w := range d.buildQueue {
			if w == ch {
				d.buildQueue = append(d.buildQueue[:i], d.buildQueue[i+1:]...)
				found = true
				break
			}
		}
		d.buildQueueMu.Unlock()
		if !found {
			// 已经轮到我们（release 已把槽位转交过来），立刻归还给下一个等待者。
			select {
			case <-ch:
				d.releaseBuildSlot()
			default:
			}
		}
		return nil, false
	}
}

// WaitBuildSlotQueued 排队等待构建槽位，并通过 DeployQueued 事件让 UI 在排队期间显示「待执行」。
// 获得槽位或 ctx 被取消（用户停止）后都会发送 Queued=false 清除排队状态。
func (d *Deps) WaitBuildSlotQueued(ctx context.Context, runID, configID string) (func(), bool) {
	emitDeployQueued(d, runID, configID, true)
	release, ok := d.WaitBuildSlot(ctx)
	emitDeployQueued(d, runID, configID, false)
	return release, ok
}

// emitDeployQueued 通知 UI 任务进入/离开构建排队队列（UI 据此把配置状态显示为「待执行」）。
func emitDeployQueued(deps *Deps, runID, configID string, queued bool) {
	if deps == nil || deps.Evt == nil {
		return
	}
	deps.Evt <- events.DeployQueued{RunID: runID, ConfigID: configID, Queued: queued}
}

// releaseBuildSlot 释放构建槽位：若队列中有等待者，直接把槽位转交给队首（保持 FIFO），
// 否则归还到信号量。
func (d *Deps) releaseBuildSlot() {
	d.buildQueueMu.Lock()
	for len(d.buildQueue) > 0 {
		ch := d.buildQueue[0]
		d.buildQueue = d.buildQueue[1:]
		select {
		case ch <- struct{}{}:
			d.buildQueueMu.Unlock()
			return
		default:
		}
	}
	<-d.buildSem
	d.buildQueueMu.Unlock()
}

func (d *Deps) ActiveRuns() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.stopMap)
}

// StopAll 取消全部登记中的运行，返回被取消的 runID 列表（服务优雅停机用）。
func (d *Deps) StopAll() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := make([]string, 0, len(d.stopMap))
	for id, cancel := range d.stopMap {
		cancel()
		ids = append(ids, id)
	}
	return ids
}

// WaitIdle 等待全部运行结束，最多等待 timeout；超时返回 false。
func (d *Deps) WaitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if d.ActiveRuns() == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// HostSummary 单台主机部署结果汇总。
type HostSummary struct {
	HostID     string
	HostName   string
	OK         bool
	Message    string
	DurationMS uint64
}

// runLog 运行日志文件（互斥写）。
type runLog struct {
	mu sync.Mutex
	f  *os.File
}

// logLine 写一行日志：UI 事件 + run 日志文件。
// 高频构建/部署日志不再逐行写入应用日志 dtk.log（slog），只在错误级别保留一份，
// 避免几十路构建同时输出时每条日志都经过 slog 文本格式化与全局写锁。
func logLine(deps *Deps, runID string, rl *runLog, line string, level events.LogLevel) {
	// 纯空白行一律丢弃：构建工具高频输出的空行只会把界面刷成一片 “[时间]”，并让日志文件暴涨。
	if strings.TrimSpace(line) == "" {
		return
	}
	// 有批处理器时走批量落盘 + 批量事件；已关闭/未注册时退回逐行直写。
	if deps.AddLogLine(runID, line, level) {
		if level == events.LevelError {
			slog.Error(line, "run", runID)
		}
		return
	}
	deps.Evt <- events.DeployLog{RunID: runID, Line: line, Level: level}
	if rl != nil {
		rl.mu.Lock()
		fmt.Fprintf(rl.f, "[%s] %s\n", time.Now().Format("15:04:05"), line)
		rl.mu.Unlock()
	}
	if level == events.LevelError {
		slog.Error(line, "run", runID)
	}
}

// uploadDirFileLogger 目录上传进度日志节流：大量小文件场景下不再每个文件刷一条日志
// （最多每 500ms 或每 20 个文件记一次），避免日志洪峰拖慢上传与界面。
func uploadDirFileLogger(deps *Deps, runID string, rl *runLog, hostName, artName string) func(rel string, size, count uint64) {
	var mu sync.Mutex
	var last time.Time
	return func(rel string, size, count uint64) {
		mu.Lock()
		now := time.Now()
		write := count == 1 || count%20 == 0 || now.Sub(last) >= 500*time.Millisecond
		if write {
			last = now
		}
		mu.Unlock()
		if write {
			logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] host=%s %s/%s (%dB，已完成 %d 个文件)", hostName, artName, rel, size, count), events.LevelInfo)
		}
	}
}

func (d *Deps) settingString(key, def string) string {
	v, err := d.Store.GetSetting(key)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// RunOptions 单次运行的可选参数（远程指令指定分支等）。
type RunOptions struct {
	Branch string // 仅当配置启用 Git 且允许指定分支时生效（调用方负责校验）
}

// prepareRun 创建运行记录、日志文件与停止信号。
func prepareRun(deps *Deps, config *model.DeployConfig, trigger string) (string, *runLog, context.Context, context.CancelFunc, error) {
	return prepareRunWithBranch(deps, config, trigger, "")
}

func prepareRunWithBranch(deps *Deps, config *model.DeployConfig, trigger, branch string) (string, *runLog, context.Context, context.CancelFunc, error) {
	if err := os.MkdirAll(deps.RunsDir, 0o700); err != nil {
		return "", nil, nil, nil, fmt.Errorf("创建运行日志目录失败: %w", err)
	}
	runID, err := deps.Store.CreateRunWithBranch(config.ID, trigger, branch)
	if err != nil {
		return "", nil, nil, nil, err
	}
	logPath := filepath.Join(deps.RunsDir, runID+".log")
	if err := deps.Store.SetRunLogPath(runID, logPath); err != nil {
		return "", nil, nil, nil, err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, nil, nil, fmt.Errorf("打开 run 日志失败: %w", err)
	}
	rl := &runLog{f: f}
	deps.RegisterLogBatch(runID, f)
	ctx, cancel := context.WithCancel(context.Background())
	deps.RegisterStop(runID, cancel)
	return runID, rl, ctx, cancel, nil
}

// finalizeRun 写结果 / 通知 / UI 事件（部署、仅上传与仅重启共用）。
// action：动作名（部署 / 上传 / 重启）；trigger：触发方式（manual / schedule / ...）。
func finalizeRun(deps *Deps, config *model.DeployConfig, runID string, rl *runLog, summaries []HostSummary, resErr error, action, trigger string) {
	// 用户已点击「停止」时，后台已经提前完成落库与 DeployFinished 通知；
	// 这里构建进程稍后退出，只负责关闭日志文件，不再重复写库/发事件/发通知。
	if !deps.ClaimFinish(runID) {
		deps.RemoveStop(runID)
		deps.CloseLogBatch(runID)
		if rl != nil && rl.f != nil {
			_ = rl.f.Close()
		}
		// 远程机器人触发的运行被「停止」提前收尾：同样回调 OnRunFinished，
		// 让机器人把原任务会话的受理消息更新为“已停止”（非机器人触发的运行由回调内部忽略）。
		if deps.OnRunFinished != nil {
			deps.OnRunFinished(runID, false, config, "用户已中止")
		}
		deps.ReleaseFinish(runID)
		slog.Info("运行已提前收尾，跳过重复 finalize", "run", runID)
		return
	}
	defer deps.ReleaseFinish(runID)

	var ok bool
	var summary, detail string
	switch {
	case resErr != nil:
		msg := resErr.Error()
		logLine(deps, runID, rl, "[ERROR] "+msg, events.LevelError)
		slog.Error("run 任务失败", "run", runID, "err", resErr)
		ok = false
		detail = msg
	default:
		ok = true
		for _, h := range summaries {
			if !h.OK {
				ok = false
			}
			state := "成功"
			if !h.OK {
				state = "失败"
			}
			detail += fmt.Sprintf("%s %s(%dms)、", h.HostName, state, h.DurationMS)
		}
		detail = strings.TrimSuffix(detail, "、")
		summary = summarizeJSON(summaries)
	}
	if err := deps.Store.FinishRun(runID, ok, summary); err != nil {
		slog.Error("写入运行结果失败", "run", runID, "err", err)
	}
	deps.RemoveStop(runID)

	// 通知分发（规则 + 模板 + 渠道队列）：同步入队，后台 worker 异步发送与重试。
	result := strings.TrimSpace(detail)
	if result == "" {
		if ok {
			result = "执行完成"
		} else {
			result = "执行失败"
		}
	}
	if deps.OnRunFinished != nil {
		deps.OnRunFinished(runID, ok, config, result)
	}
	// 失败摘要要读日志文件末尾几行，先刷出批处理中尚未落盘的日志。
	deps.FlushLogBatch(runID)
	if deps.Notify != nil {
		var logTail []string
		if !ok && rl != nil && rl.f != nil {
			logTail = tailFileLines(rl.f.Name(), 10)
		}
		evType := notify.EventRunFailed
		if ok {
			evType = notify.EventRunSuccess
		}
		queued := deps.Notify.Notify(notify.Event{
			Type:       evType,
			ConfigID:   config.ID,
			ConfigName: config.Name,
			Action:     action,
			RunID:      runID,
			Trigger:    trigger,
			Status:     statusText(ok),
			Result:     result,
			LogTail:    logTail,
			Time:       time.Now(),
		})
		if queued > 0 && rl != nil {
			logLine(deps, runID, rl, fmt.Sprintf("[NOTIFY] 已排队通知渠道 %d 个", queued), events.LevelInfo)
		}
	}

	// 旧版兼容：配置仍带 hook_url（如从 .deploy.yml 导入）时按旧逻辑直接推送一次。
	if hookURL := strings.TrimSpace(config.HookURL); hookURL != "" {
		hookDetail := result
		if hookDetail == "" {
			hookDetail = "-"
		}
		hookText := fmt.Sprintf("【Deploy Toolkit】%s %s%s：%s", config.Name, action, statusText(ok), hookDetail)
		go func() {
			if s, err := hook.Send(hookURL, hookText); err != nil {
				slog.Error("webhook 通知失败", "run", runID, "err", err)
				logLine(deps, runID, rl, "[HOOK] [ERROR] 通知失败: "+err.Error(), events.LevelError)
			} else {
				slog.Info("webhook 通知已发送", "run", runID, "resp", s)
				logLine(deps, runID, rl, "[HOOK] 通知已发送 ("+s+")", events.LevelInfo)
			}
		}()
	}
	// 先关闭批处理器（刷出剩余日志并停止定时器），再关文件、发结束事件，保证顺序。
	deps.CloseLogBatch(runID)
	if rl != nil {
		_ = rl.f.Close()
	}
	deps.Evt <- events.DeployFinished{RunID: runID, OK: ok}
}

// tailFileLines 读取运行日志文件末尾 n 行（用于失败通知摘要）。
func tailFileLines(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func statusText(ok bool) string {
	if ok {
		return "成功"
	}
	return "失败"
}

// summarizeJSON 主机结果序列化（与 Rust 版 summary 字段一致）。
func summarizeJSON(list []HostSummary) string {
	var b strings.Builder
	b.WriteString("[")
	for i, h := range list {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"host_id":%q,"host_name":%q,"ok":%t,"message":%q,"duration_ms":%d}`,
			h.HostID, h.HostName, h.OK, h.Message, h.DurationMS)
	}
	b.WriteString("]")
	return b.String()
}

// StartDeploy 部署入口：创建 run 记录、准备日志文件与停止信号，后台执行。
func StartDeploy(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, skipBuild bool, trigger string) (string, error) {
	return StartDeployWithOptions(deps, config, entries, skipBuild, trigger, RunOptions{})
}

// StartDeployWithOptions 同 StartDeploy，可指定本次运行参数（如远端指令指定分支）。
func StartDeployWithOptions(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, skipBuild bool, trigger string, opts RunOptions) (string, error) {
	if len(entries) == 0 {
		return "", fmt.Errorf("部署配置「%s」未关联任何主机", config.Name)
	}
	branch := strings.TrimSpace(opts.Branch)
	if config.GitEnabled && branch == "" {
		branch = strings.TrimSpace(config.GitBranch)
	}
	if !config.GitEnabled {
		branch = ""
	}
	runID, rl, ctx, cancel, err := prepareRunWithBranch(deps, config, trigger, branch)
	if err != nil {
		return "", err
	}
	go func() {
		summaries, resErr := execute(deps, config, entries, skipBuild, trigger, runID, rl, ctx, opts)
		finalizeRun(deps, config, runID, rl, summaries, resErr, "部署", trigger)
		cancel()
	}()
	return runID, nil
}

// entryTarget 记录一个产物条目与某台主机的对应关系：
// idx 是 entries 切片下标，remoteDir 是该主机独立的远端目录。
type entryTarget struct {
	idx       int
	remoteDir string
}

// hostGroup 把多个产物条目按主机聚合：同一台主机上的所有上传/重启命令归到一组并发任务。
type hostGroup struct {
	host  model.Host
	items []entryTarget
}

// execute 实际执行部署流水线。
func execute(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, skipBuild bool, trigger, runID string, rl *runLog, ctx context.Context, opts RunOptions) ([]HostSummary, error) {
	t0 := time.Now()
	defer func() { _ = t0 }()
	// 同一项目目录的 Git 同步/构建互斥：避免两个配置并发 checkout 互相踩踏。
	// 停止后用户可能立刻重新打包，这里给 8s 宽限等待上一次任务释放锁（通常几百毫秒内释放）。
	if strings.TrimSpace(config.ProjectDir) != "" {
		release, ok := gitsync.AcquireRepoWait(config.ProjectDir, 8*time.Second)
		if !ok {
			return nil, fmt.Errorf("项目目录正在被另一任务使用（%s）", config.ProjectDir)
		}
		defer release()
	}
	logLine(deps, runID, rl, fmt.Sprintf("=== 部署开始 config=%s trigger=%s 产物品目=%d 构建=%s",
		config.Name, trigger, len(entries), skipState(skipBuild)), events.LevelInfo)

	// ---- GIT（可选：拉取远端并切到指定分支）----
	if config.GitEnabled {
		branch := strings.TrimSpace(opts.Branch)
		if branch == "" {
			branch = strings.TrimSpace(config.GitBranch)
		}
		remote := strings.TrimSpace(config.GitRemote)
		if remote == "" {
			remote = "origin"
		}
		timeout := time.Duration(config.GitTimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 120 * time.Second
		}
		logLine(deps, runID, rl, fmt.Sprintf("[GIT] Git 同步开始：remote=%s branch=%s", remote, branch), events.LevelInfo)
		gres, gerr := gitsync.Sync(ctx, gitsync.Options{ProjectDir: config.ProjectDir, Remote: remote, Branch: branch, Timeout: timeout}, func(line string, errLine bool) {
			lv := events.LevelInfo
			if errLine {
				lv = events.LevelError
			}
			logLine(deps, runID, rl, line, lv)
		})
		if gerr != nil {
			return nil, fmt.Errorf("[GIT] %w", gerr)
		}
		if err := deps.Store.SetRunGit(runID, gres.Branch, gres.Commit); err != nil {
			slog.Warn("回填 Git 结果失败", "run", runID, "err", err)
		}
		logLine(deps, runID, rl, fmt.Sprintf("[GIT] Git 同步完成：%s/%s @ %s", remote, gres.Branch, gres.Short), events.LevelInfo)
	}

	// ---- BEFORE（本地前置命令）----
	if len(config.Before) > 0 {
		logLine(deps, runID, rl, "[BEFORE] 执行本地前置命令...", events.LevelInfo)
		for _, cmd := range config.Before {
			if strings.TrimSpace(cmd) == "" {
				continue
			}
			logLine(deps, runID, rl, "[BEFORE] $ "+cmd, events.LevelInfo)
			if err := runLocalShell(deps, runID, rl, cmd, ctx); err != nil {
				return nil, fmt.Errorf("[BEFORE] %w", err)
			}
		}
	}

	// ---- BUILD ----
	if skipBuild {
		logLine(deps, runID, rl, "[BUILD] 已跳过构建（skip-build）", events.LevelInfo)
	} else {
		if err := func() error {
			// 与「仅打包」共用全局构建并发闸门：超过上限时排队，避免同时起大量 Maven/Java 进程。
			releaseSlot, acquired := deps.TryAcquireBuildSlot()
			if !acquired {
				logLine(deps, runID, rl, fmt.Sprintf("[BUILD] 当前已有 %d 个构建任务在运行，本次已进入排队，等待空闲后自动开始…", MaxConcurrentBuilds), events.LevelInfo)
				releaseSlot, acquired = deps.WaitBuildSlotQueued(ctx, runID, config.ID)
				if !acquired {
					return fmt.Errorf("[BUILD] 排队期间已被中止")
				}
			}
			defer releaseSlot()

			plugin := build.ByID(config.BuildType)
			desc := fmt.Sprintf("type=%s dir=%s", plugin.ID(), config.ProjectDir)
			if len(plugin.ConfigSchema()) == 0 {
				desc = "goal=" + strings.TrimSpace(config.BuildGoal)
			}
			logLine(deps, runID, rl, fmt.Sprintf("[BUILD] 构建开始（%s）%s", plugin.Label(), desc), events.LevelInfo)
			req := build.RequestFromConfig(config, func(k string) string { return deps.settingString(k, "") }, runID, func(line string) {
				logLine(deps, runID, rl, line, events.FromLine(line))
			}, ctx)
			if err := plugin.Run(req); err != nil {
				return fmt.Errorf("[BUILD] %w", err)
			}
			logLine(deps, runID, rl, "[BUILD] 构建完成", events.LevelInfo)
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	// ---- PLUGIN：构建成功后依次执行配置的插件步骤 ----
	if err := RunPluginSteps(deps, config, runID, func(line string, level events.LogLevel) {
		logLine(deps, runID, rl, line, level)
	}, ctx); err != nil {
		return nil, err
	}

	// ---- ARTIFACT：逐条目解析产物 ----
	artifacts := make([]string, 0, len(entries))
	for i, e := range entries {
		p, err := resolveEntryArtifact(deps, runID, rl, config.ProjectDir, strings.TrimSpace(e.Artifact))
		if err != nil {
			return nil, fmt.Errorf("[ARTIFACT] 产物#%d %w", i+1, err)
		}
		artifacts = append(artifacts, p)
	}

	// ---- 按主机分组 ----
	groups := groupByHost(entries)
	if len(groups) == 0 {
		return nil, fmt.Errorf("所有产物品目都没有绑定目标主机")
	}

	execTimeout := clampInt64(deps.settingInt64("exec_timeout_secs", 120), 1, 3600)
	parallel := int(config.MaxParallel)
	if parallel < 1 {
		parallel = 1
	}
	// sem 是容量为 parallel 的通道：先取一个槽位才能启动主机 goroutine，
	// 任务结束后释放槽位；效果等同信号量限流。
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup // 等待所有主机 goroutine 结束后再汇总结果
	var okAll atomic.Bool // 所有主机是否成功；任一主机失败即置为 false
	okAll.Store(true)
	results := make([]HostSummary, len(groups))
	insecure := deps.Insecure.Load()

	for gi, g := range groups {
		wg.Add(1)
		sem <- struct{}{}
		go func(gi int, g hostGroup) {
			defer wg.Done()
			defer func() { <-sem }()
			hostID := g.host.ID
			hostName := g.host.Name
			started := time.Now()
			stage := func(stage string, st events.StageStatus) {
				deps.Evt <- events.Stage{RunID: runID, HostID: hostID, Stage: stage, Status: st}
			}

			msg, execErr := func() (string, error) {
				client, err := deps.SSH.Get(deps.Store, &g.host, insecure)
				if err != nil {
					return "", fmt.Errorf("[UPLOAD] %w", err)
				}
				for _, item := range g.items {
					entry := &entries[item.idx]
					artifactPath := artifacts[item.idx]
					remoteDir := strings.TrimSuffix(strings.TrimSpace(item.remoteDir), "/")
					if remoteDir == "" {
						remoteDir = strings.TrimSuffix(strings.TrimSpace(config.RemotePath), "/")
					}
					artName := filepath.Base(artifactPath)

					// UPLOAD
					stage("UPLOAD", events.StageRunning)
					if config.Backup && fileIsFile(artifactPath) {
						remoteTarget := remoteDir + "/" + artName
						bak := remoteTarget + ".bak"
						cmd := fmt.Sprintf("if [ -f '%s' ]; then mv -f '%s' '%s'; fi", remoteTarget, remoteTarget, bak)
						finalCmd := ssh.PrepareCommand(deps.Store, cmd)
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 备份远端旧文件 host=%s %s -> %s", hostName, artName, bak), events.LevelInfo)
						if _, err := deps.SSH.Exec(deps.Store, &g.host, finalCmd, 30, insecure); err != nil {
							logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] [WARN] 备份失败（忽略并继续）: %v", err), events.LevelWarn)
						}
					}
					if fileIsDir(artifactPath) {
						count, total, err := sftp.UploadDir(client, hostName, artifactPath, remoteDir,
							uploadDirFileLogger(deps, runID, rl, hostName, artName))
						if err != nil {
							return "", fmt.Errorf("[UPLOAD] %w", err)
						}
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 目录上传完成 host=%s %s %d 个文件 %d 字节", hostName, artName, count, total), events.LevelInfo)
					} else {
						remoteTarget := remoteDir + "/" + artName
						var lastPct uint64
						_, err := sftp.UploadFile(client, hostName, artifactPath, remoteTarget, func(done, total uint64) {
							if total > 0 {
								pct := done * 100 / total
								if pct >= lastPct+10 {
									lastPct = pct
									logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] host=%s %s 进度 %d%% (%d/%dB)", hostName, artName, pct, done, total), events.LevelInfo)
								}
							}
						})
						if err != nil {
							return "", fmt.Errorf("[UPLOAD] %w", err)
						}
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 上传完成 host=%s %s -> %s", hostName, artName, remoteDir), events.LevelInfo)
					}
					stage("UPLOAD", events.StageDone)

					// EXEC（条目级上传后命令）
					if hasAfterCmd(entry.AfterCmd) {
						stage("EXEC", events.StageRunning)
						if err := execEntryAfterCmds(deps, runID, rl, &g.host, hostName, entry, remoteDir, execTimeout); err != nil {
							return "", err
						}
						stage("EXEC", events.StageDone)
					}
				}

				// HEALTH（配置级，该主机所有产物传完后执行一次）
				if strings.TrimSpace(config.HealthCmd) != "" {
					stage("HEALTH", events.StageRunning)
					remoteCmd := ssh.WithRemoteCwd(strings.TrimSpace(config.HealthCmd), config.RemotePath)
					finalCmd := ssh.PrepareCommand(deps.Store, remoteCmd)
					logLine(deps, runID, rl, fmt.Sprintf("[HEALTH] host=%s $ %s", hostName, finalCmd), events.LevelInfo)
					res, err := deps.SSH.Exec(deps.Store, &g.host, finalCmd, execTimeout, insecure)
					if err != nil {
						return "", fmt.Errorf("[HEALTH] %w", err)
					}
					for _, line := range strings.Split(res.Stdout, "\n") {
						if line != "" {
							logLine(deps, runID, rl, line, events.FromLine(line))
						}
					}
					if res.ExitCode != 0 {
						for _, line := range strings.Split(res.Stderr, "\n") {
							if line != "" {
								logLine(deps, runID, rl, line, events.LevelError)
							}
						}
						msg := fmt.Sprintf("健康检查失败 exit=%d: %s", res.ExitCode, finalCmd)
						logLine(deps, runID, rl, fmt.Sprintf("[HEALTH] [ERROR] host=%s %s", hostName, msg), events.LevelError)
						return "", fmt.Errorf("[HEALTH] %s", msg)
					}
					stage("HEALTH", events.StageDone)
				}
				return fmt.Sprintf("成功（%d 个产物）", len(g.items)), nil
			}()

			durationMS := uint64(time.Since(started).Milliseconds())
			ok := true
			message := msg
			if execErr != nil {
				ok = false
				message = execErr.Error()
				slog.Warn("host 部署失败", "host", hostName, "err", execErr)
			}
			if !ok {
				okAll.Store(false)
			}
			level := events.LevelInfo
			if !ok {
				level = events.LevelError
			}
			logLine(deps, runID, rl, fmt.Sprintf("=== host=%s %s (%dms) %s", hostName, statusText(ok), durationMS, message), level)
			deps.Evt <- events.HostResult{RunID: runID, HostID: hostID, OK: ok, Message: message, DurationMS: durationMS}
			results[gi] = HostSummary{HostID: hostID, HostName: hostName, OK: ok, Message: message, DurationMS: durationMS}
		}(gi, g)
	}
	wg.Wait()

	ok := okAll.Load()
	logLine(deps, runID, rl, fmt.Sprintf("=== 部署结束 %s 总耗时 %dms", statusText(ok), time.Since(t0).Milliseconds()), levelByOK(ok))
	return results, nil
}

// StartUpload 仅上传入口：不构建、不执行上传后命令与健康检查，只上传已有产物。
func StartUpload(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, trigger string) (string, error) {
	if len(entries) == 0 {
		return "", fmt.Errorf("部署配置「%s」未关联任何主机", config.Name)
	}
	runID, rl, ctx, cancel, err := prepareRun(deps, config, trigger)
	if err != nil {
		return "", err
	}
	go func() {
		summaries, resErr := executeUpload(deps, config, entries, trigger, runID, rl, ctx)
		finalizeRun(deps, config, runID, rl, summaries, resErr, "上传", trigger)
		cancel()
	}()
	return runID, nil
}

// executeUpload 仅上传流水线：解析已有产物并按主机上传（含可选远端备份）。
func executeUpload(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, trigger, runID string, rl *runLog, ctx context.Context) ([]HostSummary, error) {
	t0 := time.Now()
	logLine(deps, runID, rl, fmt.Sprintf("=== 上传开始 config=%s trigger=%s 产物品目=%d", config.Name, trigger, len(entries)), events.LevelInfo)

	artifacts := make([]string, 0, len(entries))
	for i, e := range entries {
		p, err := resolveEntryArtifact(deps, runID, rl, config.ProjectDir, strings.TrimSpace(e.Artifact))
		if err != nil {
			return nil, fmt.Errorf("[ARTIFACT] 产物#%d %w", i+1, err)
		}
		artifacts = append(artifacts, p)
	}

	groups := groupByHost(entries)
	if len(groups) == 0 {
		return nil, fmt.Errorf("所有产物品目都没有绑定目标主机")
	}
	parallel := int(config.MaxParallel)
	if parallel < 1 {
		parallel = 1
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	var okAll atomic.Bool
	okAll.Store(true)
	results := make([]HostSummary, len(groups))
	insecure := deps.Insecure.Load()

	for gi, g := range groups {
		wg.Add(1)
		sem <- struct{}{}
		go func(gi int, g hostGroup) {
			defer wg.Done()
			defer func() { <-sem }()
			hostID := g.host.ID
			hostName := g.host.Name
			started := time.Now()
			msg, execErr := func() (string, error) {
				client, err := deps.SSH.Get(deps.Store, &g.host, insecure)
				if err != nil {
					return "", fmt.Errorf("[UPLOAD] %w", err)
				}
				for _, item := range g.items {
					// 上传前检查是否已中止
					if err := ctx.Err(); err != nil {
						return "", fmt.Errorf("[UPLOAD] 已中止")
					}
					artifactPath := artifacts[item.idx]
					remoteDir := strings.TrimSuffix(strings.TrimSpace(item.remoteDir), "/")
					if remoteDir == "" {
						remoteDir = strings.TrimSuffix(strings.TrimSpace(config.RemotePath), "/")
					}
					artName := filepath.Base(artifactPath)

					deps.Evt <- events.Stage{RunID: runID, HostID: hostID, Stage: "UPLOAD", Status: events.StageRunning}
					if config.Backup && fileIsFile(artifactPath) {
						remoteTarget := remoteDir + "/" + artName
						bak := remoteTarget + ".bak"
						cmd := fmt.Sprintf("if [ -f '%s' ]; then mv -f '%s' '%s'; fi", remoteTarget, remoteTarget, bak)
						finalCmd := ssh.PrepareCommand(deps.Store, cmd)
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 备份远端旧文件 host=%s %s -> %s", hostName, artName, bak), events.LevelInfo)
						if _, err := deps.SSH.Exec(deps.Store, &g.host, finalCmd, 30, insecure); err != nil {
							logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] [WARN] 备份失败（忽略并继续）: %v", err), events.LevelWarn)
						}
					}
					if fileIsDir(artifactPath) {
						count, total, err := sftp.UploadDir(client, hostName, artifactPath, remoteDir,
							uploadDirFileLogger(deps, runID, rl, hostName, artName))
						if err != nil {
							return "", fmt.Errorf("[UPLOAD] %w", err)
						}
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 目录上传完成 host=%s %s %d 个文件 %d 字节", hostName, artName, count, total), events.LevelInfo)
					} else {
						remoteTarget := remoteDir + "/" + artName
						var lastPct uint64
						_, err := sftp.UploadFile(client, hostName, artifactPath, remoteTarget, func(done, total uint64) {
							if total > 0 {
								pct := done * 100 / total
								if pct >= lastPct+10 {
									lastPct = pct
									logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] host=%s %s 进度 %d%% (%d/%dB)", hostName, artName, pct, done, total), events.LevelInfo)
								}
							}
						})
						if err != nil {
							return "", fmt.Errorf("[UPLOAD] %w", err)
						}
						logLine(deps, runID, rl, fmt.Sprintf("[UPLOAD] 上传完成 host=%s %s -> %s", hostName, artName, remoteDir), events.LevelInfo)
					}
					deps.Evt <- events.Stage{RunID: runID, HostID: hostID, Stage: "UPLOAD", Status: events.StageDone}
				}
				return fmt.Sprintf("成功（%d 个产物）", len(g.items)), nil
			}()

			durationMS := uint64(time.Since(started).Milliseconds())
			ok := execErr == nil
			message := msg
			if execErr != nil {
				message = execErr.Error()
				okAll.Store(false)
				slog.Warn("host 仅上传失败", "host", hostName, "err", execErr)
			}
			level := levelByOK(ok)
			logLine(deps, runID, rl, fmt.Sprintf("=== host=%s %s (%dms) %s", hostName, statusText(ok), durationMS, message), level)
			deps.Evt <- events.HostResult{RunID: runID, HostID: hostID, OK: ok, Message: message, DurationMS: durationMS}
			results[gi] = HostSummary{HostID: hostID, HostName: hostName, OK: ok, Message: message, DurationMS: durationMS}
		}(gi, g)
	}
	wg.Wait()

	ok := okAll.Load()
	logLine(deps, runID, rl, fmt.Sprintf("=== 上传结束 %s 总耗时 %dms", statusText(ok), time.Since(t0).Milliseconds()), levelByOK(ok))
	return results, nil
}

// StartRestart 仅重启入口：不构建、不上传，只执行各产物的上传后命令。
func StartRestart(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, trigger string) (string, error) {
	hasCmd := false
	for _, e := range entries {
		if hasAfterCmd(e.AfterCmd) && len(e.Targets) > 0 {
			hasCmd = true
			break
		}
	}
	if !hasCmd {
		return "", fmt.Errorf("配置「%s」没有配置「上传后命令」的目标产物，无法重启", config.Name)
	}
	runID, rl, ctx, cancel, err := prepareRun(deps, config, trigger)
	if err != nil {
		return "", err
	}
	go func() {
		summaries, resErr := executeRestart(deps, config, entries, trigger, runID, rl, ctx)
		finalizeRun(deps, config, runID, rl, summaries, resErr, "重启", trigger)
		cancel()
	}()
	return runID, nil
}

// executeRestart 仅重启：按主机并行，只跑上传后命令（EXEC 阶段）。
func executeRestart(deps *Deps, config *model.DeployConfig, entries []model.ArtifactEntry, trigger, runID string, rl *runLog, ctx context.Context) ([]HostSummary, error) {
	t0 := time.Now()
	logLine(deps, runID, rl, fmt.Sprintf("=== 重启开始 config=%s trigger=%s 产物品目=%d", config.Name, trigger, len(entries)), events.LevelInfo)

	parallel := int(config.MaxParallel)
	if parallel < 1 {
		parallel = 1
	}
	execTimeout := clampInt64(deps.settingInt64("exec_timeout_secs", 120), 1, 3600)
	groups := groupByHostFiltered(entries, func(e *model.ArtifactEntry) bool { return hasAfterCmd(e.AfterCmd) })
	if len(groups) == 0 {
		return nil, fmt.Errorf("配置「%s」的「上传后命令」没有绑定目标主机", config.Name)
	}

	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	var okAll atomic.Bool
	okAll.Store(true)
	results := make([]HostSummary, len(groups))

	for gi, g := range groups {
		wg.Add(1)
		sem <- struct{}{}
		go func(gi int, g hostGroup) {
			defer wg.Done()
			defer func() { <-sem }()
			hostID := g.host.ID
			hostName := g.host.Name
			started := time.Now()
			stage := func(stage string, st events.StageStatus) {
				deps.Evt <- events.Stage{RunID: runID, HostID: hostID, Stage: stage, Status: st}
			}

			result := func() error {
				stage("EXEC", events.StageRunning)
				for _, item := range g.items {
					remoteDir := strings.TrimSuffix(strings.TrimSpace(item.remoteDir), "/")
					if remoteDir == "" {
						remoteDir = strings.TrimSuffix(strings.TrimSpace(config.RemotePath), "/")
					}
					if err := execEntryAfterCmds(deps, runID, rl, &g.host, hostName, &entries[item.idx], remoteDir, execTimeout); err != nil {
						return err
					}
				}
				stage("EXEC", events.StageDone)
				return nil
			}()

			durationMS := uint64(time.Since(started).Milliseconds())
			ok := true
			message := fmt.Sprintf("成功（%d 个命令项）", len(g.items))
			if result != nil {
				ok = false
				message = result.Error()
				slog.Warn("host 仅重启失败", "host", hostName, "err", result)
			}
			if !ok {
				okAll.Store(false)
			}
			level := events.LevelInfo
			if !ok {
				level = events.LevelError
			}
			logLine(deps, runID, rl, fmt.Sprintf("=== host=%s %s (%dms) %s", hostName, statusText(ok), durationMS, message), level)
			deps.Evt <- events.HostResult{RunID: runID, HostID: hostID, OK: ok, Message: message, DurationMS: durationMS}
			results[gi] = HostSummary{HostID: hostID, HostName: hostName, OK: ok, Message: message, DurationMS: durationMS}
		}(gi, g)
	}
	wg.Wait()

	ok := okAll.Load()
	logLine(deps, runID, rl, fmt.Sprintf("=== 重启结束 %s 总耗时 %dms", statusText(ok), time.Since(t0).Milliseconds()), levelByOK(ok))
	return results, nil
}

// execEntryAfterCmds 在指定主机执行一个产物的上传后命令（部署与仅重启共用）。
func execEntryAfterCmds(deps *Deps, runID string, rl *runLog, host *model.Host, hostName string, entry *model.ArtifactEntry, remoteDir string, execTimeout uint64) error {
	afterCmds := nonEmptyLines(entry.AfterCmd)
	if len(afterCmds) == 0 {
		return nil
	}
	insecure := deps.Insecure.Load()
	for _, cmd := range afterCmds {
		remoteCmd := ssh.WithRemoteCwd(cmd, remoteDir)
		finalCmd := ssh.PrepareCommand(deps.Store, remoteCmd)
		logLine(deps, runID, rl, fmt.Sprintf("[EXEC] host=%s $ %s", hostName, finalCmd), events.LevelInfo)
		res, err := deps.SSH.Exec(deps.Store, host, finalCmd, execTimeout, insecure)
		if err != nil {
			return fmt.Errorf("[EXEC] %w", err)
		}
		for _, line := range strings.Split(res.Stdout, "\n") {
			if line != "" {
				logLine(deps, runID, rl, line, events.FromLine(line))
			}
		}
		for _, line := range strings.Split(res.Stderr, "\n") {
			if line != "" {
				logLine(deps, runID, rl, line, events.LevelError)
			}
		}
		if res.ExitCode != 0 {
			msg := fmt.Sprintf("命令失败 exit=%d: %s", res.ExitCode, finalCmd)
			logLine(deps, runID, rl, fmt.Sprintf("[EXEC] [ERROR] host=%s %s", hostName, msg), events.LevelError)
			return fmt.Errorf("[EXEC] %s", msg)
		}
	}
	return nil
}

// resolveEntryArtifact 解析条目的 jar 位置：路径存在→文件/目录（目录取最新 jar）；否则按 glob 匹配。
func resolveEntryArtifact(deps *Deps, runID string, rl *runLog, projectDir, spec string) (string, error) {
	if strings.TrimSpace(spec) == "" {
		return "", fmt.Errorf("未填写 jar 位置")
	}
	p := spec
	if !filepath.IsAbs(p) {
		p = filepath.Join(projectDir, p)
	}
	if info, err := os.Stat(p); err == nil {
		logLine(deps, runID, rl, "[ARTIFACT] 使用指定产物 "+spec, events.LevelInfo)
		if info.IsDir() {
			jar, err := artifact.FindLatestJarIn(p)
			if err != nil {
				return "", err
			}
			logLine(deps, runID, rl, fmt.Sprintf("[ARTIFACT] 目录模式：取最新产物 %s", jar), events.LevelInfo)
			return jar, nil
		}
		return p, nil
	}
	logLine(deps, runID, rl, "[ARTIFACT] 路径不存在，按 glob 查找："+spec, events.LevelInfo)
	a, err := artifact.FindArtifact(projectDir, spec)
	if err != nil {
		return "", err
	}
	logLine(deps, runID, rl, "[ARTIFACT] 使用产物 "+a, events.LevelInfo)
	return a, nil
}

// runLocalShell 本地 shell 命令（Windows: cmd /c；其他: bash -lc），输出流式写日志。
// 停止信号触发后杀掉子进程并中止。
func runLocalShell(deps *Deps, runID string, rl *runLog, command string, ctx context.Context) error {
	var prog string
	var args []string
	if runtime.GOOS == "windows" {
		prog = "cmd"
		args = []string{"/c", command}
	} else {
		prog = "bash"
		args = []string{"-lc", command}
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	applyNoWindow(cmd)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动本地命令失败: %s: %w", command, err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			logLine(deps, runID, rl, sc.Text(), events.FromLine(sc.Text()))
		}
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			logLine(deps, runID, rl, sc.Text(), events.LevelError)
		}
	}()
	err := cmd.Wait()
	wg.Wait()
	if ctx.Err() != nil {
		slog.Error("本地前置命令被用户中止", "cmd", command)
		return fmt.Errorf("本地命令已被用户中止")
	}
	if err != nil {
		code := -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		slog.Error("本地前置命令失败", "exit", code, "cmd", command)
		return fmt.Errorf("本地命令失败 exit=%d: %s", code, command)
	}
	return nil
}

// groupByHost 按主机分组条目目标（保持条目首次出现顺序）。
func groupByHost(entries []model.ArtifactEntry) []hostGroup {
	return groupByHostFiltered(entries, func(*model.ArtifactEntry) bool { return true })
}

func groupByHostFiltered(entries []model.ArtifactEntry, keep func(*model.ArtifactEntry) bool) []hostGroup {
	var groups []hostGroup
	for idx := range entries {
		e := &entries[idx]
		if !keep(e) {
			continue
		}
		for _, t := range e.Targets {
			placed := false
			for gi := range groups {
				if groups[gi].host.ID == t.Host.ID {
					groups[gi].items = append(groups[gi].items, entryTarget{idx: idx, remoteDir: t.RemoteDir})
					placed = true
					break
				}
			}
			if !placed {
				groups = append(groups, hostGroup{host: t.Host, items: []entryTarget{{idx: idx, remoteDir: t.RemoteDir}}})
			}
		}
	}
	return groups
}

// settingInt64 读取数值设置；读取失败时回退默认值。
func (d *Deps) settingInt64(key string, def int64) int64 {
	v, _ := d.Store.GetSettingInt64(key, def)
	return v
}

// settingBool 读取布尔设置；缺失/非法回退 default。
func (d *Deps) settingBool(key string, def bool) bool {
	v, err := d.Store.GetSetting(key)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	return v == "1" || strings.EqualFold(v, "true")
}

// ---------- helpers ----------

// skipState 把“是否跳过构建”转成日志展示文案。
func skipState(skip bool) string {
	if skip {
		return "跳过"
	}
	return "执行"
}

// levelByOK 按整体成功/失败选择日志级别。
func levelByOK(ok bool) events.LogLevel {
	if ok {
		return events.LevelInfo
	}
	return events.LevelError
}

// hasAfterCmd 判断上传后命令是否包含有效命令行。
func hasAfterCmd(after string) bool {
	return len(nonEmptyLines(after)) > 0
}

// nonEmptyLines 把多行命令文本拆成非空命令行；每行作为一条远程命令执行。
func nonEmptyLines(after string) []string {
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// splitCSV 按逗号拆分模块列表并去除空白。
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// clampInt64 将数值限制在 [lo, hi] 区间并转成无符号秒/计数。
func clampInt64(v, lo, hi int64) uint64 {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	return uint64(v)
}

// fileIsFile 判断本地路径是否存在且为普通文件。
func fileIsFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// fileIsDir 判断本地路径是否存在且为目录。
func fileIsDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
