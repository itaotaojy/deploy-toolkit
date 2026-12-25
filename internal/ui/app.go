// Package ui 是 MyGo 原生界面层（无 WebView，全部由 MyGo 自绘控件组成）。
//
// 整体布局（v2）：
//
//	┌──────────────────────────────────────────────────────────────┐
//	│ Deploy Toolkit   [部署配置] [主机管理] [设置]      v0.1.0      │
//	├──────────────────────────────────────────────────────────────┤
//	│ 内容区：部署配置（卡片/列表） │ 配置详情页 │ 主机管理 │ 设置   │
//	├──────────────────────────────────────────────────────────────┤
//	│ 底部 toast 提示条（仅在有提示时出现）                          │
//	└──────────────────────────────────────────────────────────────┘
//
// 线程模型：
//   - 所有界面控件的读取、点击回调都发生在 MyGo 主线程（view 每帧构建）。
//   - 后台 goroutine（backend/pipeline/tail）只通过 Deps.Evt 通道发送 UiEvent；
//     pump() 在后台 goroutine 中接收事件并写入受 mu 保护的状态，然后 invalidate 重绘。
//   - 需要在主线程执行的逻辑（如弹 toast、刷新快照/详情数据）通过 queue 排队，
//     view() 每帧开头调用 drain() 统一执行。
//   - 主线程读取共享状态时统一加 mu 锁并拷出局部快照，避免与后台事件竞争。
//
// Java 视角对照：
//   - App 接近一个窗口控制器/ViewModel：持有界面状态、后台句柄和事件处理方法。
//   - MyGo 每帧重新构建控件树；界面字段直接绑定到控件（TextInput 传 *string）。
//   - queue []func() 类似“待主线程执行的 Runnable 队列”；后台 goroutine 只入队，
//     由下一帧在主线程执行，避免跨线程直接刷新控件。
package ui

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/updater"
)

// logLine 一条已接收的日志（部署过程日志或远程 tail 日志共用）。
type logLine struct {
	Text  string          // 日志原文（从文件载入的历史行带 "[HH:MM:SS] " 前缀）
	Level events.LogLevel // 用于着色的日志级别
}

// App 持有后台句柄与全部界面状态。
type App struct {
	be    *backend.Backend // 后台命令通道 / 依赖（SSH、存储、日志目录等）
	store *store.Store     // 存储层（主线程也会做少量同步读写）

	win *mygo.Window // 主窗口（Run 内创建；自绘标题栏按钮调用其最小化/最大化/关闭）

	// 跨线程共享状态统一由 mu 保护
	mu       sync.Mutex
	services ui.Services // 由 view 注入，用于从后台 goroutine 请求重绘
	queue    []func()    // 待主线程执行的任务队列

	// logMu 保护运行态/日志缓存（logs、logLoaded、activeRun、runStatus、runStages、
	// tailLines、tailActive）。与主 mu 拆分：高频日志事件后台持锁追加时，不再和
	// 主线程读取配置/主机快照的主 mu 互相阻塞，降低渲染帧被抢锁卡住的概率。
	logMu sync.Mutex

	// 日志事件节流：高频 DeployLog/TailLine 不逐条请求重绘，而是按批次刷新，
	// 避免每条日志都触发一次整帧构建。
	logFlushDue time.Time     // 距上次批量刷新的时间
	logFlushMax time.Duration // 批量刷新的最大间隔（距上一帧刷新）

	// 当前界面真正在看的日志目标（主线程写入、pump goroutine 读取，由 logMu 保护）：
	// 只有目标匹配的日志事件才请求重绘；且正在运行（有 Spinner 持续出帧）时不再额外
	// Invalidate，由动画帧顺带刷出最新日志，实现日志刷新与 loading 动画解耦。
	logViewKind int    // logViewNone / logViewRun / logViewTail
	logViewKey  string // runID 或 tailKey(hostID,path)

	// ---------- 顶部导航与页面切换 ----------
	navTab         int      // 顶部页签：0=部署 1=主机 2=插件（旧入口，保留兼容）3=设置
	settingsTab    int      // 设置页子页签：0=通用 1=扩展 2=通知 3=集成 4=维护
	scene          viewMode // 部署配置页的展示方式：卡片（默认）/ 列表
	cfgFilter      string   // 部署配置页状态筛选：""=全部 running success fail idle
	cfgSearch      string   // 部署配置页搜索关键字（按配置名 / 项目路径过滤）
	homeMoreOpen   bool     // 首页「⋯」更多菜单（导入 / 导出配置）
	hostsMoreOpen  bool     // 主机页「更多」菜单（导入 / 导出主机或命令）
	detailMoreOpen bool     // 配置页信息卡「更多」菜单（删除配置）
	delCfgConfirm  bool     // 删除配置确认弹窗
	taskDrawerOpen bool     // 右侧全局任务抽屉是否展开

	// ---------- 首页配置卡片/列表的动作目标选择弹窗 ----------
	homeTargetOpen   bool                      // 是否显示目标勾选弹窗
	homeTargetCfg    model.DeployConfig        // 当前操作的配置
	homeTargetAction string                    // deploy | restart | upload
	homeTargetOpts   []actionTargetItem        // 可勾选的「产物 × 主机」目标
	homeTargetSel    map[string]bool           // 目标勾选表
	homeTargetFilter string                    // 目标搜索关键字
	runStages        map[string]map[string]int // runID -> 阶段(BUILD/UPLOAD/EXEC/HEALTH) -> 0 进行中 / 1 完成 / 2 失败
	wizard           newConfigWizardState      // 新建配置 3 步向导状态

	// ---------- 批量选择（仅界面态，主线程读写） ----------
	selectedCfgIDs  map[string]bool // 列表模式下勾选的部署配置 ID
	selectedHostIDs map[string]bool // 主机管理页勾选的主机 ID
	selectedCmdIDs  map[string]bool // 命令库勾选的命令内容（按命令原文匹配）

	// ---------- 存储快照（主线程加锁读取） ----------
	configs       []model.DeployConfig // 全部部署配置
	hosts         []model.Host         // 全部主机
	runs          []model.DeployRun    // 最近 100 条运行记录（全局，按开始时间倒序）
	savedCommands []string             // 命令库：上传后命令历史，可在详情页复用

	// ---------- 运行态缓存（主线程加锁读取） ----------
	logs         map[string][]logLine // runID -> 本进程收到的部署日志（最多保留 2000 行）
	logLoaded    map[string]bool      // runID -> 是否已从 logs/runs/<runID>.log 载入过历史日志
	runStatus    map[string]string    // runID -> queued | running | done | failed
	activeRun    map[string]string    // configID -> 正在运行的 runID
	testResult   map[string]string    // hostID -> 主机连通性测试结果文本
	testResultOK map[string]bool      // hostID -> 最近一次探测是否成功（用于结果上色，避免靠文本猜测）
	tailLines    map[string][]logLine // tailKey(hostID,path) -> 远程日志行（最多 2000 行）
	tailActive   map[string]bool      // tailKey -> 远程日志流是否仍在运行

	// ---------- 主机管理页：批量探测与页签 ----------
	hostsTab     string // 主机管理内页签：hosts=主机，commands=命令库
	cmdDraft     string // 命令库新增命令草稿
	probeRunning bool   // 是否正在批量探测全部主机
	probeTotal   int    // 本次批量探测主机总数
	probeDone    int    // 已返回结果的主机数
	probeOK      int    // 探测成功数量
	probeFail    int    // 探测失败数量

	// ---------- 底部提示条 ----------
	toastText string    // 提示文本
	toastOK   bool      // true=成功（绿色），false=失败（红色）
	toastExp  time.Time // 过期时间，过期后不再显示

	// ---------- 任务结束/失败结果弹窗（结果通知） ----------
	modalOpen  bool   // 是否显示结果弹窗
	modalOK    bool   // 成功 / 失败
	modalTitle string // 弹窗标题
	modalBody  string // 弹窗正文
	modalRunID string // 对应运行 ID（用于“查看日志”）
	modalCfgID string // 对应配置 ID

	// ---------- 滚动状态（由 MyGo 维护，需跨帧保存） ----------
	cfgList  ui.ListState // 部署配置列表模式
	cardGrid ui.GridState // 部署配置卡片模式（未分组时）
	hostList ui.ListState // 主机列表（旧列表模式保留）
	hostGrid ui.GridState // 主机卡片网格
	runList  ui.ListState // 详情页“历史”页签的运行记录列表
	logList  ui.ListState // 详情页“日志”页签的日志列表

	// ---------- 设置页表单 ----------
	cfgGroups          configGroupsState // 部署页「分组管理」弹窗状态（仅主线程读写）
	themePref          string            // 外观主题：system=跟随系统 light=浅色 dark=深色
	setInsecure        bool
	setExecTimeout     float64
	setMavenPath       string
	setJavaHome        string
	setMavenHeap       string // 守护进程堆上限，如 768m；空=工具默认
	setMavenStopDaemon bool   // 构建后停止 mvnd 守护进程
	setLogRetention    float64
	setEnvPrefix       string
	setLoginShell      bool
	setNotifyMode      string // 任务结果通知：app=应用内弹窗 popup=Windows 弹窗 toast=系统 Toast off=关闭
	setGradlePath      string // 工具链：Gradle 路径（留空自动探测）
	setGoPath          string // 工具链：Go 路径
	setNodePath        string // 工具链：Node.js 路径
	setPythonPath      string // 工具链：Python 路径
	// toolProbe 最近一次「检测」的结果：kind 或 jdk:<id> -> 展示文本（受 a.mu 保护；工具链 kind 结果持久化到设置项）
	toolProbe map[string]string
	// 设置页 UI 折叠态（仅主线程读写）：高级设置是否展开、工具链「自定义路径」是否展开
	setAdvOpen   bool
	setToolsOpen bool
	// JDK 列表（设置 → 工具链）：命名 JDK 多行编辑态，保存到 settings.jdk_list。
	setJDKs []jdkForm
	jdkSeq  int // 行内稳定控件 ID 分配器（仅 UI 运行期）

	// ---------- 托盘与退出（T-S-08，仅主线程读写；trayAvailable 供截图测试预置） ----------
	setCloseAction string     // 关闭窗口行为：tray=最小化到托盘（默认） quit=退出应用
	schedPaused    bool       // 定时任务全局暂停（与设置 scheduler_paused 同步）
	tray           *mygo.Tray // 托盘图标（Run 就绪后创建；nil=不可用）
	trayAvailable  bool       // 托盘是否可用（创建成功；不可用时关闭窗口退化为退出）
	exitRunning    []string   // 退出确认弹窗打开时的运行中配置名（最多 4 个）
	exitTotal      int        // 退出确认弹窗打开时的运行中任务总数
	trayModal      string     // "" | exit | about
	quitting       bool       // 已确认退出：放行窗口关闭并结束事件循环

	// ---------- 设置页「后台服务」状态（受 a.mu 保护，由 ServiceStatusResult / ServiceActionResult 更新） ----------
	svcLoaded    bool               // 是否已收到过一次状态查询结果
	svcState     string             // not_installed | stopped | start_pending | running | stop_pending | paused | error | unknown
	svcStartType string             // delayed_auto | auto | manual | disabled | unknown
	svcAccount   string             // 运行账户
	svcPID       uint32             // 服务进程 PID
	svcReady     bool               // service.ready 是否有效
	svcVersion   string             // ready 中的版本
	svcStartedAt string             // ready 中的启动时间
	svcDataDir   string             // 服务数据目录
	svcErr       string             // 状态查询错误
	svcBusy      string             // 正在执行的服务操作 action（空=空闲；UI 显示「处理中…」并禁用按钮）
	svcActionErr string             // 最近一次服务操作失败信息（展示在卡片/弹窗内）
	svcNextPoll  time.Time          // 启动中/停止中下一次自动重查时间（主线程读写）
	svcPollLeft  int                // 启动中/停止中自动重查剩余次数（受 a.mu 保护）
	svcModal     string             // 确认弹窗："" | install | uninstall
	svcInstall   serviceInstallForm // 安装确认弹窗表单
	svcPurge     bool               // 卸载确认弹窗：同时删除数据目录

	// ---------- 主机管理内联编辑表单 ----------
	editingHost  bool
	hf           hostForm
	hostTags     []string // 主机标签库（持久化在 settings.host_tags）
	hfTagAddOpen bool     // 表单：是否展开「新增标签」输入行
	hfNewTag     string   // 表单：「新增标签」输入内容
	hfShowPw     bool     // 表单：密码是否明文显示（眼睛按钮切换）
	hfShowPh     bool     // 表单：私钥口令是否明文显示
	hfTesting    bool     // 表单：“测试连接”是否进行中
	hfTestDone   bool     // 表单：是否已有一次测试结果（用于展示内联结果）
	hfTestOK     bool     // 表单：最近一次测试是否通过
	hfTestMsg    string   // 表单：最近一次测试结果文案
	hfTestSig    string   // 表单：发起测试时的表单签名（字段改动后旧结果自动视为过期）

	// ---------- 部署配置详情页状态 ----------
	detailOpen   bool        // 是否正在显示详情页（部署配置页签内）
	detail       detailState // 详情页的全部界面状态
	detailGitSeq int         // 详情页后台读取 Git 分支的请求序号（跨详情页开关保持递增，丢弃过期结果）

	// ---------- 设置页“版本更新”状态 ----------
	upd updateState

	// ---------- 设置页“软件运行日志”预览状态（仅主线程读写） ----------
	appLogLoaded     bool     // 是否已读取过 logs/dtk.log 末尾内容
	appLogLines      []string // logs/dtk.log 末尾最近 200 行（展示用）
	appLogLastCopied string   // 上一次自动复制到剪贴板的选区文本（用于去重）
	appLogCopied     string   // 当前选区已自动复制的文本（空=无选区）

	// ---------- 设置页“通知渠道”状态（仅主线程读写） ----------
	notifyChLoaded     bool                  // 是否已从存储加载过渠道列表
	notifyChannels     []model.NotifyChannel // 通知渠道列表（脱敏视图）
	notifyChErr        string                // 读取渠道失败信息
	notifyFormOpen     bool                  // 新增/编辑内联表单是否展开
	notifyFormEditID   string                // 正在编辑的渠道 ID（空=新增）
	notifyFormN        notifyChannelForm     // 表单字段
	notifyFormErr      string                // 表单校验错误文案
	notifyFormErrField string                // 出错字段：name | url
	notifyFormErrSig   string                // 出错时的表单签名（字段改动后错误失效）
	notifyTesting      map[string]bool       // 渠道 ID -> 测试消息发送中
	notifyConfirmDel   string                // 待二次确认删除的渠道 ID

	// ---------- 设置页「通知发送策略」状态（T-N-09，仅主线程读写） ----------
	notifyPolicyLoaded bool   // 是否已从设置 notify_quiet_hours 初始化输入框
	notifyPolicyInput  string // 静默时段输入框内容（"23:00-07:00" 或空）
	notifyPolicySaved  string // 上次已保存的规范化值
	notifyPolicyBad    string // 出错时的输入值（输入改动后清除错误）
	notifyPolicyErr    string // 校验错误文案

	// ---------- 设置页「入站回调」状态（T-N-10，仅主线程读写） ----------
	inboundLoaded       bool   // 是否已从设置初始化表单
	inboundVisible      bool   // 是否展开「外网回调（高级）」配置（Iter 13.3，默认收起）
	inboundEnabled      bool   // 启用本机入站回调监听
	inboundPort         string // 监听端口输入框（默认 8787）
	inboundPublicURL    string // 卡片按钮对外可达地址（反向代理/公网 HTTPS，留空回退 127.0.0.1）
	inboundHasSecret    bool   // 设置中是否已配置入站密钥
	inboundSecretReveal string // 本次会话刚生成的明文密钥（仅显示一次，关闭/重启后清空）
	inboundSecretMask   string // 未展示明文时的占位文案
	inboundErr          string // 校验/保存错误文案
	inboundBad          string // 出错时的端口输入（改动后清除错误）
	inboundStatusGot    bool   // 是否收到过后台 InboundStatus
	inboundStatusAddr   string // 后台回传：实际监听地址
	inboundStatusErr    string // 后台回传：监听失败原因

	// ---------- 设置页「远程打包机器人」与「远程指令记录」状态（Iter 12，仅主线程读写） ----------
	remoteBots            []model.IMBot  // 机器人列表（脱敏视图，不含明文凭据）
	remoteBotsLoaded      bool           // 是否已从存储加载
	remoteBotsErr         string         // 加载失败信息
	remoteBotFormOpen     bool           // 新增/编辑模态弹窗是否打开
	remoteBotModalScroll  ui.ScrollState // 机器人表单弹窗滚动位置（打开/关闭归零）
	remoteBotForm         remoteBotForm  // 表单字段
	remoteBotCfgFilter    string         // 可触发配置筛选词（弹窗内）
	remoteBotFormErrs     map[string]string
	remoteBotFormErr      string // 表单顶部错误块（连接错误等）
	remoteBotTesting      map[string]bool
	remoteBotConfirmDel   string    // 待二次确认删除的机器人 ID
	remoteBotDelAt        time.Time // 首次点击删除的时间（8 秒复位）
	remoteBotAllowConfirm bool      // 「允许所有人」保存二次确认
	remoteBotErrAt        time.Time // 测试/连接错误块出现时间
	remoteBotCfgList      []model.DeployConfig
	remoteLogs            []model.IMCommandLog // 远程指令记录
	remoteLogsLoaded      bool
	remoteLogsErr         string
	remoteLogsFilter      string // ""=全部 ok rejected fail

	// ---------- 插件页与插件市场状态（P4，受 a.mu 保护；测试/截图可预置） ----------
	pluginInstalled       []plugin.InstalledPlugin // 已安装聚合列表
	pluginInstalledLoaded bool                     // 是否已从存储加载
	pluginInstalledErr    string
	pluginIndex           *plugin.Index // 本地缓存索引（不自动联网）
	pluginIndexLoaded     bool
	pluginIndexErr        string // 最近一次索引刷新失败原因（有缓存时仍展示缓存）
	pluginIndexStale      bool   // 当前索引为刷新失败后的回退缓存
	pluginIndexFetchedAt  string
	pluginIndexLoading    bool // 正在刷新索引
	pluginQuery           string
	pluginDetailName      string // 详情弹窗当前插件名
	pluginDetailVersion   string // 详情弹窗选中的版本
	pluginModal           string // "" | detail | confirm | error | uninstall
	pluginModalTitle      string
	pluginPlan            *plugin.InstallPlan // 安装确认弹窗计划
	pluginInstallErr      string              // 弹窗内错误/说明
	pluginInstalling      bool                // 安装执行中
	pluginModalForce      bool                // 确认弹窗“覆盖重装（--force）”
	pluginConfirmRemove   string              // 待确认强制卸载的插件名
	pluginRemoveRefs      []string            // 卸载被引用的配置列表
	pluginBusy            string              // "install:name" | "upgrade:name" | "remove:name" | "enable:name"

	// ---------- 设置页“通知记录”状态（仅主线程读写） ----------
	notifyLogs       []model.NotifyLog // 最近的通知发送记录
	notifyLogsLoaded bool              // 是否已读取过记录列表
	notifyLogsSeen   int               // 已读取到的变更计数（与 Stamp 不一致时重读）
	notifyLogsStamp  int               // 通知分发器变更计数（后台 OnChange 递增）
	notifyLogsFilter string            // 状态筛选：""=全部 success failed
	notifyLogsErr    string            // 读取记录失败信息

	// ---------- 通知去重：窗口不可见期间由后台 goroutine 直接弹出的结果通知 ----------
	pendingResultNotify []pendingResultNotify // 等待窗口恢复后在主线程补弹的应用内结果弹窗

	// ---------- 未读结果标亮（类微信/QQ 未读：任务结束后任务栏图标标亮，打开主窗口后清除） ----------
	unreadResult bool // 有尚未被用户查看的部署结果（mu 保护）
}

// pendingResultNotify 一条在后台直接触发的部署结果通知（窗口恢复后用于补弹应用内弹窗）。
type pendingResultNotify struct {
	RunID string
	OK    bool
}

// remoteBotForm 新增/编辑远程机器人内联表单字段。
type remoteBotForm struct {
	EditID           string
	Name             string
	Provider         string // feishu | dingtalk
	FeishuAppID      string
	FeishuSecret     string
	DingClientID     string
	DingSecret       string
	DingRobotCode    string
	AllowText        string
	AllowAll         bool
	Enabled          bool
	ShowSecret       bool              // 是否明文显示当前输入的 Secret
	ConfigRows       []remoteBotCfgRow // 可触发配置勾选与别名（随表单持久引用，供输入框绑定）
	OriginalProvider string            // 编辑时原平台（用于判断切换平台后凭据需重填）
	HasSavedSecret   bool              // 编辑时原平台已配置密钥（Secret 留空表示不变）
}

// remoteBotCfgRow 表单里一行可触发配置的勾选/别名状态。
type remoteBotCfgRow struct {
	ConfigID       string
	Name           string
	Deleted        bool // 授权配置已被删除（仅编辑旧机器人时出现，用于提示并可取消勾选）
	GitEnabled     bool
	GitAllowBranch bool
	Selected       bool
	Alias          string
}

// hostForm 主机编辑表单的临时字段（保存时再转换回 model.Host）。
type hostForm struct {
	ID         string
	Name       string
	Addr       string
	Port       string
	Username   string
	AuthType   string
	KeyPath    string
	Tag        string
	Group      string
	LogPath    string
	Desc       string
	Password   string
	Passphrase string
}

// NewApp 创建界面应用并初始化各缓存表。
func NewApp(be *backend.Backend, s *store.Store) *App {
	a := &App{
		be:              be,
		store:           s,
		logFlushMax:     200 * time.Millisecond, // 日志批量刷新间隔：约 5fps（运行中由 Spinner 帧顺带刷新）
		navTab:          0,
		scene:           viewModeCard, // 需求：默认卡片展示
		hostsTab:        "hosts",
		savedCommands:   []string{},
		selectedCfgIDs:  map[string]bool{},
		selectedHostIDs: map[string]bool{},
		selectedCmdIDs:  map[string]bool{},
		logs:            map[string][]logLine{},
		logLoaded:       map[string]bool{},
		runStatus:       map[string]string{},
		activeRun:       map[string]string{},
		testResult:      map[string]string{},
		testResultOK:    map[string]bool{},
		tailLines:       map[string][]logLine{},
		tailActive:      map[string]bool{},
		notifyTesting:   map[string]bool{},
		svcInstall:      serviceInstallForm{Migrate: true, StartType: "delayed", Account: "LocalSystem"},
	}
	a.loadSettingsForm()
	// 通知分发器入队/发送结果变化时，排队到主线程刷新通知记录并重绘
	if be != nil && be.Deps != nil && be.Deps.Notify != nil {
		be.Deps.Notify.SetOnChange(func() {
			a.post(func() { a.notifyLogsStamp++ })
		})
	}
	go a.pump()
	// 启动后查询一次 Windows 服务状态（未安装时卡片显示「未安装」）
	if be != nil {
		a.send(&events.ServiceStatusCmd{})
	}
	return a
}

// Run 启动 MyGo 事件循环并打开主窗口。
// 无系统标题栏：隐藏系统标题栏与窗口按钮（HideWindowButtons），保留窗口阴影、
// 圆角与可拖拽缩放边缘；顶栏本身即标题栏（DragWindow 支持拖动与双击最大化），
// 右上角的最小化/最大化/关闭由界面自绘（见 windowControls）。
func (a *App) Run() error {
	mygo.App.SetName("Deploy Toolkit")
	// 单实例：托盘常驻时再次启动只唤起已有窗口（入口 main 已提前申请锁，这里幂等）
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	mygo.App.OnSecondInstance(func([]string, string) { a.showMainWindow() })
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             "Deploy Toolkit",
			Width:             1360, // 比 v1 更宽，方便卡片模式一屏放 3 列
			Height:            860,
			MinWidth:          980,
			MinHeight:         620,
			TitleBarStyle:     mygo.TitleBarHidden,
			TitleBarHeight:    int(navBarHeight),
			HideWindowButtons: true,
			Content:           ui.View(a.view),
		})
		a.win = win
		// 设置窗口图标：Windows/Linux 任务栏与标题栏使用应用 Logo
		if err := win.SetIcon(appIconPNG); err != nil {
			slog.Warn("设置窗口图标失败", "err", err)
		}
		// 关闭拦截：close_action=tray 时隐藏到托盘；否则按退出流程（有运行中任务先确认）
		win.OnClose(a.onWindowClose)
		// 最大化 / 还原后重绘，切换最大化与还原图标
		win.OnMaximize(func() { a.invalidate() })
		win.OnUnmaximize(func() { a.invalidate() })
		// 窗口获得焦点或从最小化还原时，视为用户已查看结果，清除任务栏未读标亮
		win.OnFocus(func() { a.clearUnreadResult() })
		win.OnRestore(func() { a.clearUnreadResult() })
		a.setupTray()
	})
	// 退出前销毁托盘图标
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if a.tray != nil {
			a.tray.Destroy()
			a.tray = nil
			a.trayAvailable = false
		}
	})
	return mygo.App.Run()
}

// post 在主线程下一帧执行 fn，可从任意 goroutine 调用。
func (a *App) post(fn func()) {
	a.mu.Lock()
	a.queue = append(a.queue, fn)
	sv := a.services
	a.mu.Unlock()
	sv.Invalidate()
}

// invalidate 请求重绘，可从任意 goroutine 调用。
func (a *App) invalidate() {
	a.mu.Lock()
	sv := a.services
	a.mu.Unlock()
	sv.Invalidate()
}

// send 向后端投递命令（非阻塞；通道满时仅记日志，避免卡死 UI 线程）。
func (a *App) send(cmd events.Command) {
	select {
	case a.be.Cmd <- cmd:
	default:
		slog.Warn("后台命令通道已满，命令被丢弃", "cmd", cmd)
	}
}

// pump 订阅后台事件，写入状态后请求重绘（运行在独立 goroutine）。
// 日志类高频事件（DeployLog / TailLine / HostResult）合并到同一刷新批次：
// 不逐条 Invalidate，避免每条日志都触发一次整帧构建，把主线程帧耗时推高。
func (a *App) pump() {
	for evt := range a.be.Deps.Evt {
		kind := a.apply(evt)
		if kind == eventKindLog {
			t := logTargetOf(evt)
			a.markLogDirty(t.kind, t.key)
		} else {
			a.invalidate()
		}
	}
}

// eventKind 标识事件类别，供 pump 决定是否走日志批量刷新。
type eventKind int

const (
	eventKindOther eventKind = iota // 普通状态变化：立即请求重绘
	eventKindLog                    // 日志行追加：节流批量刷新
)

// 日志查看目标类别（与 logViewKind 对应）。
const (
	logViewNone = iota // 当前界面没有展示日志区
	logViewRun         // 详情页「运行」→ 部署过程日志（按 runID）
	logViewTail        // 详情页远程日志 tail（按 tailKey）
)

type logTarget struct {
	kind int
	key  string
}

// logTargetOf 从日志类事件里取出它影响的目标，用于判断是否需要刷新当前界面。
func logTargetOf(evt events.UiEvent) logTarget {
	switch e := evt.(type) {
	case events.DeployLog:
		return logTarget{kind: logViewRun, key: e.RunID}
	case events.DeployLogBatch:
		return logTarget{kind: logViewRun, key: e.RunID}
	case events.HostResult:
		return logTarget{kind: logViewRun, key: e.RunID}
	case events.TailLine:
		return logTarget{kind: logViewTail, key: detailTailKey(e.HostID, e.Path)}
	default:
		return logTarget{kind: logViewNone}
	}
}

// setLogViewTarget 由主线程在构建界面的过程中调用，记录当前正在展示的日志目标。
func (a *App) setLogViewTarget(kind int, key string) {
	a.logMu.Lock()
	a.logViewKind, a.logViewKey = kind, key
	a.logMu.Unlock()
}

// markLogDirty 处理一条日志事件后的重绘：
//   - 只有日志属于当前界面正在查看的日志目标时才需要重绘（首页/设置页/查看别的 run 的
//     日志更新一律只入缓存，不触发整帧重建）；
//   - 正在运行的任务页面有 Spinner 持续出帧，日志直接搭动画帧顺带刷新，不再额外
//     Invalidate，实现日志刷新与 loading 动画解耦；
//   - 其它情况（远程 tail 等）按 logFlushMax 节流合并刷新。
func (a *App) markLogDirty(kind int, key string) {
	a.logMu.Lock()
	active := kind != logViewNone && a.logViewKind == kind && a.logViewKey == key
	animating := kind == logViewRun && a.runStatus[key] == "running"
	due := a.logFlushDue
	now := time.Now()
	if active && !animating && (due.IsZero() || now.Sub(due) >= a.logFlushMax) {
		a.logFlushDue = now
		a.logMu.Unlock()
		a.invalidate()
		return
	}
	a.logMu.Unlock()
}

// apply 在后台 goroutine 中处理一条 UiEvent；返回事件类别（日志类走批量刷新）。
// 运行态/日志缓存用 logMu 保护，其余界面快照用主 mu 保护。
func (a *App) apply(evt events.UiEvent) eventKind {
	switch e := evt.(type) {
	case events.DeployLog:
		// 部署过程日志行：追加到对应 run 的缓存
		a.appendLogLocked(e.RunID, e.Line, e.Level)
		return eventKindLog
	case events.DeployLogBatch:
		// 批量日志：一次加锁追加多行，降低高频构建日志下的锁竞争
		a.appendLogBatch(e.RunID, e.Items)
		return eventKindLog

	case events.DeployStarted:
		// 部署/打包/重启开始：记录运行态，并让详情页切到这次运行
		a.logMu.Lock()
		if a.runStatus == nil {
			a.runStatus = map[string]string{}
		}
		// 排队事件可能先于 DeployStarted 到达：排队状态已标记时不要覆盖回「运行中」
		if a.runStatus[e.RunID] != "queued" {
			a.runStatus[e.RunID] = "running"
		}
		if a.runStages == nil {
			a.runStages = map[string]map[string]int{}
		}
		a.runStages[e.RunID] = map[string]int{}
		if a.activeRun == nil {
			a.activeRun = map[string]string{}
		}
		if e.ConfigID != "" {
			a.activeRun[e.ConfigID] = e.RunID
		}
		a.logMu.Unlock()
		cfgID := e.ConfigID
		runID := e.RunID
		a.queue = append(a.queue, func() {
			// 详情页正在看这个配置：自动切换到新 run 的“部署过程”日志
			if !a.detailOpen || a.detail.cfg.ID != cfgID {
				return
			}
			a.detail.runID = runID
			a.detail.logView = 0
			a.detail.paused = false
			a.detail.pausedAt = 0
			a.detail.autoScroll = true
			a.detail.filter = ""
			a.logList.ScrollToEnd()
		})
		// 运行中任务数变化：主线程刷新托盘 ToolTip
		a.queue = append(a.queue, a.syncTray)

	case events.DeployQueued:
		// 构建并发闸门：进入队列显示「待执行」，获得槽位后恢复「运行中」
		a.logMu.Lock()
		if a.runStatus == nil {
			a.runStatus = map[string]string{}
		}
		if e.Queued {
			a.runStatus[e.RunID] = "queued"
		} else if a.runStatus[e.RunID] == "queued" {
			a.runStatus[e.RunID] = "running"
		}
		a.logMu.Unlock()
		a.queue = append(a.queue, a.syncTray)

	case events.DeployFinished:
		// 运行结束：更新状态、清理 activeRun，并排队刷新快照与详情数据
		a.logMu.Lock()
		if a.runStatus == nil {
			a.runStatus = map[string]string{}
		}
		if e.OK {
			a.runStatus[e.RunID] = "done"
		} else {
			a.runStatus[e.RunID] = "failed"
		}
		for cid, rid := range a.activeRun {
			if rid == e.RunID {
				delete(a.activeRun, cid)
			}
		}
		a.logMu.Unlock()
		runID, ok := e.RunID, e.OK
		// 标记存在未读结果：任务结束（无论成功失败）后任务栏图标标亮，等用户打开主窗口再清除。
		a.markUnreadResult()
		// 窗口可见：在主线程队列里刷新快照/详情并弹应用内结果弹窗；
		// 窗口不可见（隐藏到托盘 / 最小化）：主线程队列不会在帧循环外执行，
		// 直接由后台 goroutine 触发系统通知，避免通知被攒到重新打开界面才弹出。
		if a.windowVisible() {
			a.queue = append(a.queue, func() {
				a.reloadSnapshots()
				if a.detailOpen {
					a.refreshDetailData()
					// 若详情页当前停留在这次运行上，顺序补读一次完整日志文件（拿到历史行时间戳）
					if a.detail.runID == runID {
						a.loadRunLog(runID)
					}
				}
				a.notifyRunFinished(runID, ok)
			})
		} else {
			a.notifyRunFinishedBackground(runID, ok)
			a.queue = append(a.queue, func() {
				a.reloadSnapshots()
				if a.detailOpen {
					a.refreshDetailData()
					if a.detail.runID == runID {
						a.loadRunLog(runID)
					}
				}
			})
		}
		a.queue = append(a.queue, a.syncTray)

	case events.HostTestResult:
		// 主机测试结果：保存文本供主机列表展示；批量探测中同步累计进度。
		a.mu.Lock()
		a.testResult[e.HostID] = e.Message
		a.testResultOK[e.HostID] = e.OK
		if a.probeRunning {
			a.probeDone++
			if e.OK {
				a.probeOK++
			} else {
				a.probeFail++
			}
		}
		a.mu.Unlock()

	case events.TestHostFormResult:
		// 主机编辑表单“测试连接”结果：只更新表单内联状态，不影响主机卡片上的测试结果。
		a.mu.Lock()
		a.hfTesting = false
		a.hfTestDone = true
		a.hfTestOK = e.OK
		a.hfTestMsg = e.Message
		a.mu.Unlock()

	case events.ProbeAllStarted:
		// 批量探测开始：清空旧结果，卡片进入“探测中”状态。
		a.mu.Lock()
		a.probeRunning = true
		a.probeTotal = e.Total
		a.probeDone, a.probeOK, a.probeFail = 0, 0, 0
		a.testResult = map[string]string{}
		a.testResultOK = map[string]bool{}
		a.mu.Unlock()

	case events.ProbeAllFinished:
		a.mu.Lock()
		a.probeRunning = false
		a.probeTotal, a.probeOK, a.probeFail = e.Total, e.OKCount, e.FailCount
		a.probeDone = e.Total
		a.mu.Unlock()

	case events.Toast:
		// 后台主动提示（如 tail 异常）
		a.setToastLocked(e.Message, e.OK)

	case events.HostResult:
		// 单主机结果：按事件携带的 RunID 归入对应运行的日志流，避免串到其他配置
		a.appendLogLocked(e.RunID, hostResultLine(e), events.LevelInfo)
		return eventKindLog

	case events.Stage:
		// 阶段事件：记录每个阶段的进行中 / 完成 / 失败，供「运行」页签阶段进度条展示。
		a.logMu.Lock()
		if a.runStages == nil {
			a.runStages = map[string]map[string]int{}
		}
		if a.runStages[e.RunID] == nil {
			a.runStages[e.RunID] = map[string]int{}
		}
		a.runStages[e.RunID][e.Stage] = int(e.Status)
		a.logMu.Unlock()

	case events.TailLine:
		// 远程日志 tail 行：按 (hostID, path) 追加
		a.logMu.Lock()
		if a.tailLines == nil {
			a.tailLines = map[string][]logLine{}
		}
		if a.tailActive == nil {
			a.tailActive = map[string]bool{}
		}
		key := detailTailKey(e.HostID, e.Path)
		lines := a.tailLines[key]
		lines = append(lines, logLine{Text: e.Line, Level: e.Level})
		if len(lines) > 2000 {
			lines = lines[len(lines)-2000:]
		}
		a.tailLines[key] = lines
		a.tailActive[key] = true
		a.logMu.Unlock()
		return eventKindLog

	case events.TailStopped:
		// 远程日志流结束（用户关闭或连接断开）
		a.logMu.Lock()
		delete(a.tailActive, detailTailKey(e.HostID, e.Path))
		a.logMu.Unlock()

	case events.RemoteDirListed:
		// 远程文件浏览器结果：主线程队列里写入详情页状态（忽略过期请求）
		hostID, pathStr, entries, errStr := e.HostID, e.Path, e.Entries, e.Error
		a.mu.Lock()
		a.queue = append(a.queue, func() {
			if !a.detailOpen || !a.detail.browseOpen {
				return
			}
			if a.detail.browseHostID != hostID || a.detail.browsePath != pathStr {
				return
			}
			a.detail.browseLoading = false
			if errStr != nil {
				a.detail.browseErr = *errStr
				a.detail.browseEntries = nil
				return
			}
			a.detail.browseErr = ""
			a.detail.browseEntries = entries
		})
		a.mu.Unlock()

	case events.ToolchainProbeResult:
		a.mu.Lock()
		if a.toolProbe == nil {
			a.toolProbe = map[string]string{}
		}
		// JDK 列表多行检测带 Tag，结果按行归位；普通工具链行按 Kind 归位。
		key := e.Kind
		if e.Tag != "" {
			key = e.Tag
		}
		if e.OK {
			a.toolProbe[key] = "✓ " + e.Message
			a.setToastLocked("检测通过："+e.Message, true)
		} else {
			a.toolProbe[key] = "✗ " + e.Message
			a.setToastLocked("检测失败："+e.Message, false)
		}
		// 持久化工具链（非 JDK 行）的最近检测结果，重启后仍能保留汇总状态。
		snapshot := make(map[string]string, len(a.toolProbe))
		for k, v := range a.toolProbe {
			if strings.HasPrefix(k, "jdk:") || v == "" || v == "检测中…" {
				continue
			}
			snapshot[k] = v
		}
		data, jerr := json.Marshal(snapshot)
		raw := string(data)
		kind, resolved, okRes := e.Kind, e.Resolved, e.OK && e.Tag == "" && strings.TrimSpace(e.Resolved) != ""
		a.queue = append(a.queue, func() {
			// 主线程落库最近检测结果，重启后仍保留；检测成功且解析到路径时，仅在输入框为空时自动填充。
			if jerr == nil && a.store != nil {
				if serr := a.store.SetSetting(toolProbeSettingKey, raw); serr != nil {
					slog.Warn("保存工具链检测结果失败", "err", serr)
				}
			}
			if okRes {
				a.applyToolchainAutoFill(kind, resolved)
			}
		})
		a.mu.Unlock()

	case events.ServiceStatusResult:
		// 后台服务状态查询结果（进入设置页、每次服务操作后自动刷新）
		a.mu.Lock()
		a.svcLoaded = true
		a.svcState = e.State
		a.svcStartType = e.StartType
		a.svcAccount = e.Account
		a.svcPID = e.PID
		a.svcReady = e.Ready
		a.svcVersion = e.Version
		a.svcStartedAt = e.StartedAt
		a.svcDataDir = e.DataDir
		a.svcErr = e.Error
		if e.State != "start_pending" && e.State != "stop_pending" {
			a.svcPollLeft = 0
		}
		// 服务运行中：桌面端进入只读管理前端（首页顶部横幅 + 写操作拦截）
		if e.State == "running" {
			a.svcPollLeft = 0
		}
		a.mu.Unlock()

	case events.ServiceActionResult:
		// 服务操作（提权 CLI）结果：清除处理中状态、提示并收场弹窗
		a.mu.Lock()
		a.svcBusy = ""
		a.svcActionErr = ""
		if e.OK {
			a.svcModal = ""
			a.setToastLocked("服务操作："+e.Message, true)
		} else {
			a.svcActionErr = e.Message
			a.setToastLocked("服务操作失败："+e.Message, false)
		}
		a.mu.Unlock()

	case events.UpdateCheckResult:
		// “检查更新”结果：写入设置页版本更新状态，并弹一条 toast
		a.mu.Lock()
		a.upd.checking = false
		if e.Error != nil {
			a.upd.err = *e.Error
			a.upd.latest = nil
			a.setToastLocked("检查更新失败: "+*e.Error, false)
		} else if e.Latest != nil {
			a.upd.err = ""
			a.upd.latest = e.Latest
			a.upd.downloading = false
			a.upd.donePath = ""
			a.upd.doneMsg = ""
			a.setToastLocked("发现新版本: "+e.Latest.Tag, true)
		} else {
			a.upd.err = ""
			a.upd.latest = nil
			a.setToastLocked("已是最新版本", true)
		}
		a.mu.Unlock()

	case events.UpdateDownloadProgress:
		// 更新包下载进度
		a.mu.Lock()
		a.upd.downloading = true
		a.upd.received = e.Received
		a.upd.total = e.Total
		a.mu.Unlock()

	case events.UpdateDownloadDone:
		// 更新包下载结束（仅下载并解压，不做自动安装）
		a.mu.Lock()
		a.upd.downloading = false
		a.upd.doneOK = e.OK
		a.upd.doneMsg = e.Message
		if e.ExePath != nil {
			a.upd.donePath = *e.ExePath
		} else {
			a.upd.donePath = ""
		}
		if e.OK {
			a.setToastLocked("更新包已下载", true)
		} else {
			a.setToastLocked("下载更新失败: "+e.Message, false)
		}
		a.mu.Unlock()

	case events.PluginIndexUpdated:
		// 插件索引刷新结果：重新读取本地缓存并记录错误/回退状态
		a.mu.Lock()
		a.pluginIndexLoading = false
		a.pluginIndexLoaded = true
		if idx, fa := a.pluginManager().CachedIndex(); idx != nil {
			a.pluginIndex = idx
			if e.FetchedAt == "" && fa != "" {
				a.pluginIndexFetchedAt = fa
			}
		}
		if e.FetchedAt != "" {
			a.pluginIndexFetchedAt = e.FetchedAt
		}
		if e.ErrorText != "" {
			a.pluginIndexErr = e.ErrorText
			a.pluginIndexStale = e.Count > 0
			if e.Count == 0 {
				a.pluginIndex = nil
				a.setToastLocked("索引刷新失败："+e.ErrorText, false)
			} else {
				a.setToastLocked("索引刷新失败，当前显示缓存", false)
			}
		} else {
			a.pluginIndexErr = ""
			a.pluginIndexStale = false
			a.setToastLocked(fmt.Sprintf("索引已更新（%d 个插件）", e.Count), true)
		}
		a.mu.Unlock()

	case events.PluginPlanResult:
		// 安装计划结果：成功打开确认弹窗，失败打开错误弹窗
		a.mu.Lock()
		a.pluginInstalling = false
		a.pluginBusy = ""
		if e.ErrorText != "" {
			a.pluginModal = "error"
			a.pluginModalTitle = "无法安装插件"
			a.pluginInstallErr = e.ErrorText
			a.pluginPlan = nil
		} else {
			a.pluginPlan = e.Plan
			a.pluginModal = "confirm"
			a.pluginInstallErr = ""
			a.pluginModalForce = e.Plan != nil && e.Plan.AlreadyInstalled && e.Plan.Force
		}
		a.mu.Unlock()

	case events.PluginOpResult:
		// 插件写操作结果：清理处理中状态，成功后失效已安装缓存
		a.mu.Lock()
		a.pluginInstalling = false
		a.pluginBusy = ""
		a.pluginInstalledLoaded = false
		if e.Op == "remove" {
			a.pluginConfirmRemove = ""
			a.pluginRemoveRefs = nil
		}
		if e.OK {
			if a.pluginModal == "confirm" || a.pluginModal == "uninstall" {
				a.pluginModal = ""
				a.pluginInstallErr = ""
				a.pluginPlan = nil
			}
			a.setToastLocked(e.Message, true)
		} else {
			switch e.Op {
			case "install":
				a.pluginModal = "error"
				a.pluginModalTitle = "安装失败"
				a.pluginInstallErr = e.Message
				a.pluginPlan = nil
			case "upgrade":
				a.pluginModal = "error"
				a.pluginModalTitle = "升级失败"
				a.pluginInstallErr = e.Message
			case "remove":
				a.pluginModal = "error"
				a.pluginModalTitle = "卸载失败"
				a.pluginInstallErr = e.Message
			default:
				a.setToastLocked(e.Message, false)
			}
		}
		a.mu.Unlock()

	case events.PluginRemoveBlocked:
		// 卸载被配置引用拦截：弹出“仍然卸载”确认弹窗
		a.mu.Lock()
		a.pluginBusy = ""
		a.pluginConfirmRemove = e.Name
		a.pluginRemoveRefs = e.Refs
		a.pluginInstallErr = ""
		a.pluginModal = "uninstall"
		a.mu.Unlock()

	case events.InboundStatus:
		// 入站回调监听状态回传：更新设置页卡片状态文案
		a.mu.Lock()
		a.inboundStatusGot = true
		a.inboundStatusAddr = e.Addr
		a.inboundStatusErr = e.Err
		a.mu.Unlock()

	case events.InboundNotify:
		// 通用入站通知：刷新通知记录，并按系统通知设置提醒（主线程执行）
		a.mu.Lock()
		a.notifyLogsStamp++
		ev := e
		// 窗口不可见时由后台 goroutine 直接弹系统通知，不排队到主线程帧循环；
		// 窗口可见时仍走主线程回调，保持现有应用内提示行为。
		if a.windowVisible() {
			a.queue = append(a.queue, func() { a.showInboundNotify(ev) })
		} else {
			a.showInboundNotifyBackground(ev)
		}
		a.mu.Unlock()

	case events.OpenRunLog:
		// IM 回调 view_log：主线程打开对应配置详情日志页签
		cfgID, runID := e.ConfigID, e.RunID
		a.mu.Lock()
		a.queue = append(a.queue, func() { a.openRunLogMain(cfgID, runID) })
		a.mu.Unlock()

	case events.RemoteBotStatus:
		// 远程机器人连接状态变化：更新设置页列表行状态与错误摘要
		a.mu.Lock()
		for i := range a.remoteBots {
			if a.remoteBots[i].ID != e.BotID {
				continue
			}
			a.remoteBots[i].Status = e.Status
			if e.Status == "connected" {
				a.remoteBots[i].LastError = ""
				if e.LastConnectedAt != "" {
					a.remoteBots[i].LastConnectedAt = e.LastConnectedAt
				}
			} else if e.LastError != "" {
				a.remoteBots[i].LastError = e.LastError
			}
			break
		}
		if e.Status == "error" && e.LastError != "" {
			a.remoteBotFormErr = e.LastError
			a.remoteBotErrAt = time.Now()
		}
		a.mu.Unlock()

	case events.RemoteBotTestResult:
		// 测试连接结果：更新行状态、按钮状态并 toast 提示
		a.mu.Lock()
		delete(a.remoteBotTesting, e.BotID)
		for i := range a.remoteBots {
			if a.remoteBots[i].ID != e.BotID {
				continue
			}
			if e.OK {
				a.remoteBots[i].Status = "connected"
				a.remoteBots[i].LastError = ""
				a.remoteBots[i].LastConnectedAt = model.Now()
			} else {
				a.remoteBots[i].Status = "error"
				a.remoteBots[i].LastError = e.Err
			}
			break
		}
		if e.OK {
			a.remoteBotFormErr = ""
			a.setToastLocked("连接成功，机器人已就绪", true)
		} else {
			a.remoteBotFormErr = e.Err
			a.remoteBotErrAt = time.Now()
			a.setToastLocked("连接失败："+e.Err, false)
		}
		a.mu.Unlock()

	default:
		slog.Debug("未处理的后台事件", "kind", evt)
	}
	return eventKindOther
}

// setToastLocked 设置底部提示（调用方须持有 a.mu）。
func (a *App) setToastLocked(msg string, ok bool) {
	a.toastText = msg
	a.toastOK = ok
	a.toastExp = time.Now().Add(3 * time.Second)
}

// hostResultLine 把 HostResult 事件转成一行日志文本。
func hostResultLine(e events.HostResult) string {
	status := "成功"
	if !e.OK {
		status = "失败"
	}
	return "[HOST] " + e.HostID + " " + status + " " + e.Message
}

// appendLogLocked 追加部署日志到缓存（调用方须持有 a.logMu）。
// 只接受带明确 RunID 的事件，不再兜底写入“当前正在查看的运行”，避免不同配置的日志互相污染。
func (a *App) appendLogLocked(runID, line string, level events.LogLevel) {
	if runID == "" || isBlankLogLine(line) {
		return
	}
	a.logMu.Lock()
	if a.logs == nil {
		a.logs = map[string][]logLine{}
	}
	lines := a.logs[runID]
	lines = append(lines, logLine{Text: line, Level: level})
	if len(lines) > 2000 {
		lines = lines[len(lines)-2000:]
	}
	a.logs[runID] = lines
	a.logMu.Unlock()
}

// appendLogBatch 批量追加部署日志：与逐行追加保持相同的过滤/2000 行上限，但整批只加一次锁。
func (a *App) appendLogBatch(runID string, items []events.DeployLogItem) {
	if runID == "" || len(items) == 0 {
		return
	}
	a.logMu.Lock()
	if a.logs == nil {
		a.logs = map[string][]logLine{}
	}
	lines := a.logs[runID]
	for _, it := range items {
		if isBlankLogLine(it.Line) {
			continue
		}
		lines = append(lines, logLine{Text: it.Line, Level: it.Level})
	}
	if len(lines) > 2000 {
		lines = lines[len(lines)-2000:]
	}
	a.logs[runID] = lines
	a.logMu.Unlock()
}

// reloadSnapshots 刷新存储快照（自己加锁，供主线程队列调用）。
func (a *App) reloadSnapshots() {
	a.mu.Lock()
	a.loadSnapshotsLocked()
	a.mu.Unlock()
}

// loadSnapshotsLocked 从存储刷新配置/主机/运行记录快照（调用方须持有锁）。
func (a *App) loadSnapshotsLocked() {
	cfgs, err := a.store.ListConfigs()
	if err != nil {
		slog.Error("加载配置失败", "err", err)
	} else {
		a.configs = cfgs
	}
	hosts, err := a.store.ListHosts()
	if err != nil {
		slog.Error("加载主机失败", "err", err)
	} else {
		a.hosts = hosts
	}
	if tags, err := a.store.ListHostTags(); err != nil {
		slog.Error("加载主机标签库失败", "err", err)
	} else {
		a.hostTags = tags
	}
	runs, err := a.store.ListRuns(100)
	if err != nil {
		slog.Error("加载运行记录失败", "err", err)
	} else {
		a.runs = runs
	}
	if cmds, err := a.store.ListSavedCommands(); err != nil {
		slog.Error("加载命令库失败", "err", err)
	} else {
		a.savedCommands = cmds
	}

	// 清理已失效的批量勾选状态：配置/主机/命令删除后，避免残留无效 ID。
	validCfg := make(map[string]bool, len(a.configs))
	for _, cfg := range a.configs {
		validCfg[cfg.ID] = true
	}
	for id := range a.selectedCfgIDs {
		if !validCfg[id] {
			delete(a.selectedCfgIDs, id)
		}
	}
	validHost := make(map[string]bool, len(a.hosts))
	for _, h := range a.hosts {
		validHost[h.ID] = true
	}
	for id := range a.selectedHostIDs {
		if !validHost[id] {
			delete(a.selectedHostIDs, id)
		}
	}
	validCmd := make(map[string]bool, len(a.savedCommands))
	for _, cmd := range a.savedCommands {
		validCmd[cmd] = true
	}
	for cmd := range a.selectedCmdIDs {
		if !validCmd[cmd] {
			delete(a.selectedCmdIDs, cmd)
		}
	}
}

// loadSettingsForm 把设置读入表单字段（启动时调用一次）。
func (a *App) loadSettingsForm() {
	get := func(key, def string) string {
		v, _ := a.store.GetSetting(key)
		if v == "" {
			return def
		}
		return v
	}
	a.setInsecure = get("insecure_hostkey", "0") == "1"
	a.setExecTimeout = float64(a.settingInt("exec_timeout_secs", 120))
	a.setMavenPath = get("maven_path", "")
	a.setJavaHome = get("java_home", "")
	a.setMavenHeap = get("maven_heap", "")
	a.setMavenStopDaemon = get("maven_stop_daemon", "1") == "1"
	a.setGradlePath = get("gradle_path", "")
	a.setGoPath = get("go_path", "")
	a.setNodePath = get("node_path", "")
	a.setPythonPath = get("python_path", "")
	a.loadJDKList(get("jdk_list", ""))
	a.setLogRetention = float64(a.settingInt("log_retention_days", 14))
	a.setEnvPrefix = get("remote_env_prefix", "")
	a.setLoginShell = get("remote_login_shell", "1") == "1"
	a.themePref = get("app_theme", "system")
	if a.themePref != "light" && a.themePref != "dark" {
		a.themePref = "system"
	}
	a.setNotifyMode = get("notify_mode", "app")
	if a.setNotifyMode != "app" && a.setNotifyMode != "popup" && a.setNotifyMode != "toast" && a.setNotifyMode != "off" {
		a.setNotifyMode = "app"
	}
	a.setCloseAction = get("close_action", "tray")
	if a.setCloseAction != "tray" && a.setCloseAction != "quit" {
		a.setCloseAction = "tray"
	}
	a.schedPaused = get("scheduler_paused", "0") == "1"
	// 恢复上次保存的工具链检测结果（汇总状态与展开行文本）
	if raw := get(toolProbeSettingKey, ""); strings.TrimSpace(raw) != "" {
		loaded := map[string]string{}
		if json.Unmarshal([]byte(raw), &loaded) == nil {
			if a.toolProbe == nil {
				a.toolProbe = map[string]string{}
			}
			for k, v := range loaded {
				if strings.TrimSpace(v) != "" {
					a.toolProbe[k] = v
				}
			}
		}
	}
}

// settingInt 读取整型设置项，缺失时返回默认值。
func (a *App) settingInt(key string, def int64) int64 {
	v, _ := a.store.GetSettingInt64(key, def)
	return v
}

// view 每帧构建整个窗口界面（MyGo 声明式 UI：状态变化后重建视图树）。
func (a *App) view(c *ui.Context) {
	a.drain()                      // 先执行后台排队的任务（刷新快照、切换详情等）
	a.flushPendingResultNotifies() // 窗口恢复可见后，补弹挂起的应用内结果弹窗
	// 主窗口可见且有未读结果时，视为用户已在查看，兜底清除任务栏标亮（聚焦/还原监听之外的保险）
	if a.windowVisible() && a.hasUnreadResult() {
		a.clearUnreadResult()
	}

	a.mu.Lock()
	a.services = c.Services()
	if a.configs == nil {
		// 首次渲染时同步加载一次快照，避免列表首帧为空
		a.loadSnapshotsLocked()
	}
	a.mu.Unlock()

	t, p := a.theme(c)
	// 每帧开始时先清空“正在查看的日志目标”，由本帧实际渲染的 logViewport 重新登记；
	// 未展示日志区的页面（首页/设置页等）就不会被后台日志刷新拖着重绘。
	a.setLogViewTarget(logViewNone, "")

	ui.Column(c.Key("root")).Fill().Background(p.Canvas).Children(func() {
		// 1) 顶部栏：品牌标识 + 页签轨道（部署配置 / 主机管理 / 设置）+ 运行态与版本号
		a.topNav(c, t, p)

		// 2) 内容区：按当前页签渲染对应页面
		ui.Column(c.Key("content")).Grow(1).FillWidth().Padding(20, 24).Children(func() {
			// 全局横幅：后台服务运行中（只读管理前端提示）
			if a.serviceRunning() {
				a.serviceBanner(c, p)
			}
			switch a.navTab {
			case 1:
				a.hostsPage(c)
			case 2:
				a.pluginsPage(c, t)
			case 3:
				a.settingsPage(c)
			default:
				if a.detailOpen {
					a.detailPage(c, t) // 部署配置 -> 详情页
				} else {
					a.homePage(c, t) // 部署配置 -> 卡片/列表
				}
			}
			// 3) 底部 toast 提示条
			a.toastBar(c, p)
			// 3.1) 右侧全局任务抽屉（覆盖在内容区上方）
			a.taskDrawer(c, p)
		})
		// 4) 任务结束/失败结果弹窗（全局遮罩层）
		a.resultModal(c, p)
		// 5) 后台服务安装/卸载确认弹窗
		a.serviceModals(c, p)
		// 6) 插件市场弹窗（详情 / 安装确认 / 卸载确认 / 错误）
		a.pluginModals(c, p)
		// 6.1) 远程打包机器人新增/编辑弹窗（Iter 13）
		a.remoteBotModal(c, p)
		// 6.2) 部署配置分组统一管理弹窗（部署页 / 配置详情页共用）
		a.configGroupModal(c, p)
		// 7) 托盘相关弹窗（退出确认 / 部署全部确认）
		a.trayModals(c, p)
		// 8) 删除配置确认弹窗 / 新建配置向导
		a.delConfigModal(c, p)
		a.newConfigWizardModal(c, p)
		// 9) 首页配置动作的部署目标勾选弹窗
		a.homeTargetModal(c, p)
	})
}

// navBarHeight 顶栏（兼作窗口标题栏）高度。
const navBarHeight float32 = 48

// topNav 顶部导航栏：左侧品牌与版本号、居中主导航、右侧运行态与窗口控制按钮。
// 窗口使用隐藏系统标题栏，本栏即窗口标题栏：空白处可按住拖动、双击最大化/还原。
// 左右两侧等宽（右侧含窗口按钮额外宽度），保证主导航在窗口内真正居中。
func (a *App) topNav(c *ui.Context, t *ui.Theme, p appPalette) {
	ui.Row(c.Key("topnav")).FillWidth().Padding(0, 0, 0, 20).Height(navBarHeight).AlignItems(ui.Center).
		Background(p.Surface).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).DragWindow().Children(func() {
		// ---------- 左：品牌标识 + 版本号 ----------
		ui.Row(c.Key("brand-group")).Width(258).AlignItems(ui.Center).Gap(10).Children(func() {
			logo := ui.Box(c.Key("brand-logo")).Size(28, 28).Radius(8).Gradient(p.BrandFrom, p.BrandTo, 140).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
			logo.Children(func() {
				ui.Icon(c, iconLayers).FontSize(15).TextColor(ui.Hex("#ffffff"))
			})
			ui.Text(c.Key("brand"), "Deploy Toolkit").FontSize(15).Bold().TextColor(p.Text).SingleLine()
			ver := ui.Row(c.Key("version-pill")).Padding(3, 9).Radius(999).Background(p.Control).AlignItems(ui.Center).Shrink(0)
			ver.Children(func() {
				ui.Text(c.Key("version"), "v"+updater.Version).FontSize(11.5).Font("monospace").TextColor(p.TextMuted)
			})
		})

		// ---------- 中：主导航页签（部署 / 主机 / 设置；插件并入 设置 → 扩展） ----------
		ui.Row(c.Key("nav-center")).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			labels := []string{"部署", "主机", "设置"}
			prevTab := a.navTab
			// 内部 navTab 仍为 0=部署 1=主机 2=插件 3=设置：插件页归在「设置」高亮下。
			idx := 0
			switch a.navTab {
			case 1:
				idx = 1
			case 2, 3:
				idx = 2
			}
			tabs := ui.TabsBase(c.Key("nav-tabs"), &idx, len(labels))
			homeClicked := false
			tabs.List.Gap(4).AlignItems(ui.Center).Label("主导航").Children(func() {
				for i, label := range labels {
					i, label := i, label
					tab := tabs.Tab(i).Padding(6, 14).Radius(8).FocusRing(false)
					on := idx == i
					if on {
						tab.Background(p.AccentSoft).TextColor(p.AccentTextSoft).FontWeight(600)
					} else {
						tab.TextColor(p.TextSecondary)
						if tab.Hovered() {
							tab.Background(p.ControlHover).TextColor(p.Text)
						}
					}
					tab.Children(func() {
						ui.Text(c, label).FontSize(13.5).SingleLine()
					})
					// 已在「部署」页（含配置详情页）时再次点击「部署」：一键回到部署配置首页
					if i == 0 && tab.Clicked() {
						homeClicked = true
					}
				}
			})
			switch idx {
			case 0:
				a.navTab = 0
			case 1:
				a.navTab = 1
			case 2:
				a.navTab = 3
			}
			// 点击顶栏「部署」或从其它页签切回「部署」时，总是回到配置列表并刷新快照
			if a.navTab == 0 && (prevTab != 0 || homeClicked) {
				a.closeDetail()
				a.reloadSnapshots()
			}
		})

		// ---------- 右：运行中/待执行任务胶囊（有活动任务时显示，点击打开任务抽屉）+ 自绘窗口控制按钮 ----------
		ui.Row(c.Key("topnav-right")).Width(278).Height(navBarHeight).Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
			a.logMu.Lock()
			activeN := len(a.activeRun)
			queuedN := 0
			for _, rid := range a.activeRun {
				if a.runStatus[rid] == "queued" {
					queuedN++
				}
			}
			a.logMu.Unlock()
			runningN := activeN - queuedN
			a.mu.Lock()
			drawerOn := a.taskDrawerOpen
			a.mu.Unlock()
			if activeN > 0 {
				label := fmt.Sprintf("运行中 %d", runningN)
				if runningN == 0 {
					label = fmt.Sprintf("待执行 %d", queuedN)
				} else if queuedN > 0 {
					label = fmt.Sprintf("运行中 %d · 待执行 %d", runningN, queuedN)
				}
				pill := ui.ButtonBase(c.Key("nav-running")).Padding(4, 11).Radius(999).Gap(6).AlignItems(ui.Center).
					Background(p.AccentSoft).Border(1, p.AccentBorder).TextColor(p.AccentTextSoft).
					Label(label).Tooltip("查看正在运行或排队待执行的任务")
				if runningN == 0 {
					pill.Background(p.WarningSoft).BorderColor(p.WarningText.Alpha(0.35)).TextColor(p.WarningText)
				}
				if drawerOn {
					if runningN == 0 {
						pill.Background(p.WarningText).TextColor(p.WarningSoft)
					} else {
						pill.Background(p.Accent).TextColor(p.AccentText)
					}
				} else if pill.Hovered() {
					pill.Background(p.Accent.Alpha(0.22))
				}
				// 有任务在运行时用转圈 loading；纯待执行时用静态圆点，避免误以为正在执行。
				spinnerColor := p.AccentTextSoft
				if drawerOn {
					spinnerColor = p.AccentText
				}
				if runningN == 0 {
					spinnerColor = p.WarningText
				}
				pill.Children(func() {
					if runningN > 0 {
						ui.Spinner(c).TextColor(spinnerColor)
					} else {
						ui.Box(c).Size(6, 6).Radius(3).Background(spinnerColor)
					}
					ui.Text(c, label).FontSize(12).FontWeight(600).SingleLine()
				})
				if pill.Clicked() {
					a.taskDrawerOpen = !a.taskDrawerOpen
				}
			}
			a.windowControls(c, p)
		})
	})
}

// windowControls 顶栏右上角的自绘窗口控制按钮：最小化、最大化/还原、关闭。
// 系统标题栏已隐藏，按钮紧贴窗口右上角，尺寸与顶栏一致。
func (a *App) windowControls(c *ui.Context, p appPalette) {
	maxed := a.win != nil && a.win.IsMaximized()
	ui.Row(c.Key("win-controls")).Height(navBarHeight).AlignItems(ui.Center).Shrink(0).Children(func() {
		minBtn := windowBtn(c, p, "win-min", iconWinMin, "最小化", false)
		if minBtn.Clicked() && a.win != nil {
			a.win.Minimize()
		}
		maxIcon, maxKey, maxTip := iconWinMax, "win-max", "最大化"
		if maxed {
			maxIcon, maxKey, maxTip = iconWinRestore, "win-restore", "还原"
		}
		// MaximizeButton 让鼠标悬停在最大化按钮上时弹出 Windows 11 贴靠布局
		maxBtn := windowBtn(c, p, maxKey, maxIcon, maxTip, false).MaximizeButton()
		if maxBtn.Clicked() && a.win != nil {
			a.win.ToggleMaximize()
		}
		closeBtn := windowBtn(c, p, "win-close", iconWinClose, "关闭", true)
		if closeBtn.Clicked() && a.win != nil {
			a.win.Close()
		}
	})
}

// windowBtn 单个窗口控制按钮：44×顶栏高度的透明点击区，悬停出现底色；
// 关闭按钮悬停为系统习惯的红底白图标。
func windowBtn(c *ui.Context, p appPalette, key any, icon *ui.SVG, tip string, closeBtn bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Size(44, navBarHeight).Padding(0).Radius(0).Border(0, ui.Transparent).
		AlignItems(ui.Center).Justify(ui.Center).Background(ui.Transparent).TextColor(p.TextSecondary).
		FocusRing(false).Tooltip(tip).Label(tip)
	if closeBtn {
		if b.Pressed() {
			b.Background(ui.Hex("#b93136")).TextColor(ui.Hex("#ffffff"))
		} else if b.Hovered() {
			b.Background(ui.Hex("#e5484d")).TextColor(ui.Hex("#ffffff"))
		}
	} else {
		if b.Pressed() {
			b.Background(p.ControlPressed).TextColor(p.Text)
		} else if b.Hovered() {
			b.Background(p.ControlHover).TextColor(p.Text)
		}
	}
	b.Children(func() {
		ui.Icon(c, icon).FontSize(14)
	})
	return b
}

// drain 执行后台排队到主线程的任务（仅在 view 开头调用）。
func (a *App) drain() {
	for {
		a.mu.Lock()
		q := a.queue
		a.queue = nil
		a.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

// windowVisible 主窗口当前是否可见且未最小化。窗口隐藏到托盘 / 最小化 / 被遮挡时
// MyGo 不会持续重绘，主线程队列里的任务不会在帧循环外执行；通知需要在后台直接触发。
func (a *App) windowVisible() bool {
	if a.win == nil {
		return true
	}
	if a.win.IsMinimized() {
		return false
	}
	return a.win.IsVisible()
}

// markUnreadResult 标记存在未读部署结果：后台线程可调用；任务结束后任务栏图标标亮，
// 直到用户把主窗口切到前台再清除。重复标记幂等。
func (a *App) markUnreadResult() {
	a.mu.Lock()
	a.unreadResult = true
	a.mu.Unlock()
	if a.win != nil {
		a.win.FlashFrame(true)
	}
}

// clearUnreadResult 清除未读标亮（用户打开/聚焦主窗口后调用），停止任务栏闪烁。
func (a *App) clearUnreadResult() {
	a.mu.Lock()
	had := a.unreadResult
	a.unreadResult = false
	a.mu.Unlock()
	if had && a.win != nil {
		a.win.FlashFrame(false)
	}
}

// hasUnreadResult 是否存在未读部署结果。
func (a *App) hasUnreadResult() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.unreadResult
}

// toastBar 底部浮动提示条（3 秒后自动消失）：居中、带状态色描边与阴影。
func (a *App) toastBar(c *ui.Context, p appPalette) {
	a.mu.Lock()
	msg, ok := a.toastText, a.toastOK
	exp := a.toastExp
	a.mu.Unlock()
	if msg == "" {
		return
	}
	if time.Now().After(exp) {
		a.mu.Lock()
		a.toastText = ""
		a.mu.Unlock()
		return
	}
	color := p.SuccessText
	if !ok {
		color = p.DangerText
	}
	ui.Row(c.Key("toast-wrap")).FillWidth().Justify(ui.Center).Padding(8, 0, 0, 0).Children(func() {
		ui.Row(c.Key("toast")).Padding(8, 14).Gap(8).AlignItems(ui.Center).Background(p.Surface).
			Border(1, color.Alpha(0.35)).Radius(10).Shadow(0, 6, 18, 0, p.Shadow).Children(func() {
			ui.Box(c.Key("toast-dot")).Size(8, 8).Radius(4).Background(color)
			ui.Text(c.Key("toast-msg"), msg).FontSize(13).TextColor(p.Text)
		})
	})
}
