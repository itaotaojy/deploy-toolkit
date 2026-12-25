// Package events 定义 UI 与后台任务之间的命令 / 事件通道类型。
// 对应 Rust 版 src/events.rs。
//
// Java 视角对照：
//   - Command / UiEvent 是 Go 接口，作用接近 Java 接口，但没有显式 implements；
//     只要类型实现了 commandKind()/eventKind() 方法，就自动满足接口。
//   - 后端收到命令后用类型断言 + 类型分支（cmd.(type)）区分具体命令，
//     类似 Java 的 instanceof 多层 if/else 或 sealed 分支。
//   - []string 接近 Java List<String>；*string 是可空字符串引用（nil 表示未选择）。
//   - iota 用于枚举序号，LevelInfo/LevelSuccess 等从 0 开始依次递增。
package events

import (
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/plugin"
)

// LogLevel 日志行级别。
type LogLevel int

const (
	LevelInfo LogLevel = iota
	LevelSuccess
	LevelWarn
	LevelError
)

// FromLine 按行内容粗分类：ERROR 红、WARN 黄、含"成功"绿、其余常规。
func FromLine(line string) LogLevel {
	switch {
	case contains(line, "ERROR") || contains(line, "失败"):
		return LevelError
	case contains(line, "WARN"):
		return LevelWarn
	case contains(line, "成功"):
		return LevelSuccess
	default:
		return LevelInfo
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// StageStatus 阶段状态。
type StageStatus int

const (
	StageRunning StageStatus = iota
	StageDone
	StageFailed
)

// Command 后台命令（UI -> 后台）。
type Command interface {
	commandKind() string
}

// TestHostCmd 测试主机连通性（连接 + 认证 + echo ok）。
type TestHostCmd struct{ HostID string }

// TestHostFormCmd 用主机编辑表单中当前填写（尚未保存）的连接信息和凭据测试连通性。
// Password / Passphrase 为空且 Host.ID 非空时，后台会回退使用数据库里已保存的凭据。
type TestHostFormCmd struct {
	Host       model.Host
	Password   string
	Passphrase string
}

// ProbeAllHostsCmd 一键探测全部已保存主机；逐台结果通过 HostTestResult 回传，汇总通过 ProbeAllFinished。
type ProbeAllHostsCmd struct{}

// StartDeployCmd 启动一次部署。EntryIDs 非空 = 弹窗勾选的精确条目集合；空 = 全部启用条目。
// TargetHostIDs 非空 = 只对这些目标主机执行（在配置好的目标主机中多选）。
// Targets 非空 = 精确勾选的“产物-主机”目标项（entry_id + host_id），优先级高于 EntryIDs/TargetHostIDs。
type StartDeployCmd struct {
	ConfigID      string
	SkipBuild     bool
	EntryIDs      []string
	TargetHostIDs []string
	Targets       []TargetPick
}

// TargetPick 一个被勾选的执行目标：指定产物条目 + 目标主机。
type TargetPick struct {
	EntryID string
	HostID  string
}

// BuildOnlyCmd 仅执行 Maven 构建（不部署）。ForceClean = goal 未含 clean 时强制加 clean。
type BuildOnlyCmd struct {
	ConfigID      string
	ForceClean    bool
	TargetHostIDs []string
}

// RestartOnlyCmd 仅重启：不构建、不上传，只在目标主机执行各产物的「上传后命令」。
type RestartOnlyCmd struct {
	ConfigID      string
	EntryIDs      []string
	TargetHostIDs []string
	Targets       []TargetPick
}

// UploadOnlyCmd 仅上传：跳过构建、上传后命令与健康检查，只把已有产物上传到目标主机。
type UploadOnlyCmd struct {
	ConfigID      string
	EntryIDs      []string
	TargetHostIDs []string
	Targets       []TargetPick
}

// StopDeployCmd 中止一次部署。
type StopDeployCmd struct{ RunID string }

// StartTailCmd 远程日志 tail（Path 为空用主机默认日志路径）。
type StartTailCmd struct {
	HostID string
	Path   *string
}

// StopTailCmd 停止 tail：Path 非空停止单个 (host,path) 流；空停止该主机全部流。
type StopTailCmd struct {
	HostID string
	Path   *string
}

// ListRemoteDirCmd 通过 SFTP 列出远程目录（日志文件选择器用）。
type ListRemoteDirCmd struct {
	HostID string
	Path   string
}

// ReloadSchedulesCmd 定时任务变化后重建调度器。
type ReloadSchedulesCmd struct{}

// SetSchedulerPausedCmd 托盘菜单「暂停定时任务」：全局暂停/恢复 cron 触发（不改动各任务 Enabled）。
type SetSchedulerPausedCmd struct{ Paused bool }

// CheckUpdatesCmd 检查更新（GitHub Releases）。
type CheckUpdatesCmd struct{}

// DownloadUpdateCmd 下载新版安装包。
type DownloadUpdateCmd struct {
	AssetURL  string
	AssetName string
}

// ProbeToolchainCmd 设置页「工具链 → 检测」：探测指定工具链并回传版本。
type ProbeToolchainCmd struct {
	Kind string // gradle | go | node | python | maven | java
	Path string // 当前输入框中的路径（可空=自动探测）
	// Tag 可选的结果分组标识（如 JDK 列表多行时的 "jdk:<id>"）；原样随结果回传，
	// 为空时 UI 按 Kind 存储结果。
	Tag string
}

func (*ProbeToolchainCmd) commandKind() string { return "ProbeToolchain" }

// ServiceStatusCmd 设置页「后台服务」：查询 Windows 服务状态与 ready 信息。
type ServiceStatusCmd struct{}

func (*ServiceStatusCmd) commandKind() string { return "ServiceStatus" }

// ServiceActionCmd 设置页「后台服务」：安装/卸载/启停/重启/切换启动类型（UAC 提权执行 dtk CLI）。
type ServiceActionCmd struct {
	Action    string // install | uninstall | start | stop | restart | set-start
	DataDir   string // 安装时的数据目录（空=默认 C:\ProgramData\DeployToolkit）
	Migrate   bool   // 安装时迁移当前桌面数据
	StartType string // auto | delayed | manual
	Account   string // LocalSystem | LocalService | 自定义账号
	Purge     bool   // 卸载时同时删除数据目录
}

func (*ServiceActionCmd) commandKind() string { return "ServiceAction" }

// ServiceStatusResult Windows 服务状态查询结果。
type ServiceStatusResult struct {
	Installed bool   // 是否已安装 DeployToolkit 服务
	State     string // not_installed | stopped | start_pending | running | stop_pending | paused | unknown
	StartType string // auto | delayed_auto | manual | disabled | unknown
	Account   string // 运行账户
	PID       uint32 // 服务进程 PID
	Ready     bool   // service.ready 是否有效且 PID 一致
	Version   string // ready 中的版本
	StartedAt string // ready 中的启动时间
	DataDir   string // 服务数据目录
	Error     string // 查询失败信息（非空时表示查询本身失败）
}

func (ServiceStatusResult) eventKind() string { return "ServiceStatusResult" }

// ServiceActionResult 服务操作（提权 CLI）执行结果。
type ServiceActionResult struct {
	Action  string
	OK      bool
	Message string
}

func (ServiceActionResult) eventKind() string { return "ServiceActionResult" }

// ToolchainProbeResult 工具链检测结果（保留最近一次结果用于汇总展示，并按 Kind 持久化）。
type ToolchainProbeResult struct {
	Kind     string
	Tag      string // 对应 ProbeToolchainCmd.Tag（JDK 列表多行检测）；为空按 Kind 归位
	OK       bool
	Message  string
	Resolved string // 实际探测到的可执行文件路径（用于自动填充空的工具链路径输入框）
}

func (ToolchainProbeResult) eventKind() string { return "ToolchainProbeResult" }

func (*TestHostCmd) commandKind() string           { return "TestHost" }
func (*TestHostFormCmd) commandKind() string       { return "TestHostForm" }
func (*ProbeAllHostsCmd) commandKind() string      { return "ProbeAllHosts" }
func (*StartDeployCmd) commandKind() string        { return "StartDeploy" }
func (*BuildOnlyCmd) commandKind() string          { return "BuildOnly" }
func (*RestartOnlyCmd) commandKind() string        { return "RestartOnly" }
func (*UploadOnlyCmd) commandKind() string         { return "UploadOnly" }
func (*StopDeployCmd) commandKind() string         { return "StopDeploy" }
func (*StartTailCmd) commandKind() string          { return "StartTail" }
func (*StopTailCmd) commandKind() string           { return "StopTail" }
func (*ListRemoteDirCmd) commandKind() string      { return "ListRemoteDir" }
func (*ReloadSchedulesCmd) commandKind() string    { return "ReloadSchedules" }
func (*SetSchedulerPausedCmd) commandKind() string { return "SetSchedulerPaused" }
func (*CheckUpdatesCmd) commandKind() string       { return "CheckUpdates" }
func (*DownloadUpdateCmd) commandKind() string     { return "DownloadUpdate" }

// UiEvent 后台事件（后台 -> UI）。
type UiEvent interface {
	eventKind() string
}

// DeployLog 部署日志行（同时已写入 run 日志文件）。
type DeployLog struct {
	RunID string
	Line  string
	Level LogLevel
}

// DeployLogItem 批量部署日志中的一条。
type DeployLogItem struct {
	Line  string
	Level LogLevel
}

// DeployLogBatch 批量部署日志（构建工具高频输出时按时间/条数合并，一条事件携带多行）。
type DeployLogBatch struct {
	RunID string
	Items []DeployLogItem
}

// Stage 某主机进入/离开某阶段。Stage: BUILD|UPLOAD|EXEC|HEALTH。
type Stage struct {
	RunID  string
	HostID string
	Stage  string
	Status StageStatus
}

// HostResult 单台主机部署结果。
type HostResult struct {
	RunID      string
	HostID     string
	OK         bool
	Message    string
	DurationMS uint64
}

// DeployStarted 部署/构建已创建并开始（UI 据此绑定日志流）。
type DeployStarted struct {
	RunID    string
	ConfigID string
}

// DeployQueued 任务因构建并发闸门进入/离开排队队列：
// Queued=true 表示进入待执行队列，false 表示已获得构建槽位、开始执行（或排队被中止）。
type DeployQueued struct {
	RunID    string
	ConfigID string
	Queued   bool
}

// DeployFinished 整次部署结束。
type DeployFinished struct {
	RunID string
	OK    bool
}

// HostTestResult 主机连通性测试结果。
type HostTestResult struct {
	HostID  string
	OK      bool
	Message string
}

// TestHostFormResult 主机编辑表单“测试连接”的结果（仅展示在表单内，不写入主机列表状态）。
type TestHostFormResult struct {
	OK      bool
	Message string
}

// ProbeAllStarted 批量探测开始：Total 为本次参与探测的主机数量。
type ProbeAllStarted struct {
	Total int
}

// ProbeAllFinished 批量探测结束：汇总成功/失败数量。
type ProbeAllFinished struct {
	Total     int
	OKCount   int
	FailCount int
}

// TailLine 远程 tail 日志行（按 HostID + Path 定位到具体日志标签）。
type TailLine struct {
	HostID string
	Path   string
	Line   string
	Level  LogLevel
}

// TailStopped 远程 tail 任务已结束（含断线/EOF），UI 据此清除连接标记。
type TailStopped struct {
	HostID string
	Path   string
}

// RemoteDirListed SFTP 目录列表结果（远程文件选择器用）。
type RemoteDirListed struct {
	HostID  string
	Path    string
	Entries []model.RemoteEntry
	Error   *string
}

// Toast 通用提示（UI toast）。
type Toast struct {
	OK      bool
	Message string
}

// UpdateCheckResult 更新检查结果：Latest 非空表示发现新版本；Error 非空表示检查失败。
type UpdateCheckResult struct {
	Latest *model.UpdateRelease
	Error  *string
}

// UpdateDownloadProgress 更新包下载进度（received/total 字节）。
type UpdateDownloadProgress struct {
	Received uint64
	Total    uint64
}

// UpdateDownloadDone 更新包下载结束：OK=false 时 Message 为错误信息；ExePath 为新程序路径（macOS 为解压目录）。
type UpdateDownloadDone struct {
	OK      bool
	ExePath *string
	Message string
}

func (DeployLog) eventKind() string              { return "DeployLog" }
func (DeployLogBatch) eventKind() string         { return "DeployLogBatch" }
func (Stage) eventKind() string                  { return "Stage" }
func (HostResult) eventKind() string             { return "HostResult" }
func (DeployStarted) eventKind() string          { return "DeployStarted" }
func (DeployQueued) eventKind() string           { return "DeployQueued" }
func (DeployFinished) eventKind() string         { return "DeployFinished" }
func (HostTestResult) eventKind() string         { return "HostTestResult" }
func (TestHostFormResult) eventKind() string     { return "TestHostFormResult" }
func (ProbeAllStarted) eventKind() string        { return "ProbeAllStarted" }
func (ProbeAllFinished) eventKind() string       { return "ProbeAllFinished" }
func (TailLine) eventKind() string               { return "TailLine" }
func (TailStopped) eventKind() string            { return "TailStopped" }
func (RemoteDirListed) eventKind() string        { return "RemoteDirListed" }
func (Toast) eventKind() string                  { return "Toast" }
func (UpdateCheckResult) eventKind() string      { return "UpdateCheckResult" }
func (UpdateDownloadProgress) eventKind() string { return "UpdateDownloadProgress" }
func (UpdateDownloadDone) eventKind() string     { return "UpdateDownloadDone" }

// ---------- 插件市场（P4）命令 / 事件 ----------

// PluginRefreshIndexCmd 刷新插件索引（Force=true 强制联网；false 仅重载本地缓存）。
type PluginRefreshIndexCmd struct{ Force bool }

// PluginIndexUpdated 索引刷新结果（ErrorText 非空时若 Count>0 表示显示的是回退缓存）。
type PluginIndexUpdated struct {
	FetchedAt string
	FromCache bool
	Stale     bool
	Count     int
	ErrorText string
}

// PluginPlanCmd 生成安装计划（供权限确认弹窗展示）。
type PluginPlanCmd struct {
	Name      string
	Version   string
	LocalPath string
	Force     bool
}

// PluginPlanResult 安装计划结果。
type PluginPlanResult struct {
	Plan      *plugin.InstallPlan
	ErrorText string
}

// PluginInstallCmd 确认后执行安装。
type PluginInstallCmd struct {
	Name      string
	Version   string
	LocalPath string
	Force     bool
}

// PluginUpgradeCmd 升级已安装插件到最新兼容版本。
type PluginUpgradeCmd struct{ Name string }

// PluginRemoveCmd 卸载插件；Force=false 时会先检查配置引用。
type PluginRemoveCmd struct {
	Name  string
	Force bool
}

// PluginRemoveBlocked 卸载被配置引用拦截（UI 弹窗展示 Refs 并提供“仍然卸载”）。
type PluginRemoveBlocked struct {
	Name    string
	Message string
	Refs    []string
}

// PluginSetEnabledCmd 启用/禁用已安装插件。
type PluginSetEnabledCmd struct {
	Name    string
	Enabled bool
}

// PluginOpResult 插件写操作（install/upgrade/remove/enable/disable）结果。
type PluginOpResult struct {
	Op      string
	Name    string
	Version string
	Message string
	OK      bool
}

func (*PluginRefreshIndexCmd) commandKind() string { return "PluginRefreshIndexCmd" }
func (*PluginPlanCmd) commandKind() string         { return "PluginPlanCmd" }
func (*PluginInstallCmd) commandKind() string      { return "PluginInstallCmd" }
func (*PluginUpgradeCmd) commandKind() string      { return "PluginUpgradeCmd" }
func (*PluginRemoveCmd) commandKind() string       { return "PluginRemoveCmd" }
func (*PluginSetEnabledCmd) commandKind() string   { return "PluginSetEnabledCmd" }

func (PluginIndexUpdated) eventKind() string  { return "PluginIndexUpdated" }
func (PluginPlanResult) eventKind() string    { return "PluginPlanResult" }
func (PluginRemoveBlocked) eventKind() string { return "PluginRemoveBlocked" }
func (PluginOpResult) eventKind() string      { return "PluginOpResult" }

// ---------- 入站回调（T-N-10）命令 / 事件 ----------

// ReloadInboundCmd 入站回调设置变更后，按最新设置启停/重启本机 HTTP 监听。
type ReloadInboundCmd struct{}

func (*ReloadInboundCmd) commandKind() string { return "ReloadInbound" }

// InboundStatus 入站回调监听状态（后台 Reload 后回传，供设置页卡片回显）。
type InboundStatus struct {
	Enabled bool   // 是否按设置启用
	Addr    string // 实际监听地址（如 127.0.0.1:8787）；未启用为空
	Err     string // 监听失败原因（非空表示启动/绑定失败）
}

func (InboundStatus) eventKind() string { return "InboundStatus" }

// InboundNotify 收到外部系统经通用入站接口推送的消息（UI 据此按系统通知设置提醒）。
type InboundNotify struct {
	Title string // 标题
	Text  string // 正文
	Level string // info | warn | error
	LogID string // 对应通知记录 ID
}

func (InboundNotify) eventKind() string { return "InboundNotify" }

// OpenRunLog IM 回调 view_log：让 GUI 打开对应配置详情、切到日志页签并选中该运行。
type OpenRunLog struct {
	ConfigID string
	RunID    string
}

func (OpenRunLog) eventKind() string { return "OpenRunLog" }

// ---------- 远程打包机器人（Iter 12）命令 / 事件 ----------

// ReloadRemoteBotsCmd 远程机器人设置变更后同步连接：
//   - BotID 为空：按最新配置重载全部机器人（启停/删除/开关变更）；
//   - BotID 非空且 Reconnect=true：只重连该机器人（保存并测试 / 重试连接）；
//   - BotID 非空且 Reconnect=false：不重连，仅 Test 时做凭据/连通性测试（列表「测试」按钮）。
type ReloadRemoteBotsCmd struct {
	BotID     string
	Test      bool
	Reconnect bool
}

func (*ReloadRemoteBotsCmd) commandKind() string { return "ReloadRemoteBots" }

// RemoteBotStatus 单个机器人的连接状态回传（设置页卡片据此更新状态 chip）。
type RemoteBotStatus struct {
	BotID           string
	Status          string // disabled | connecting | connected | error
	LastError       string
	LastConnectedAt string
}

func (RemoteBotStatus) eventKind() string { return "RemoteBotStatus" }

// RemoteBotTestResult 「保存并测试连接」/「重试」的测试结果。
type RemoteBotTestResult struct {
	BotID string
	OK    bool
	Err   string
}

func (RemoteBotTestResult) eventKind() string { return "RemoteBotTestResult" }
