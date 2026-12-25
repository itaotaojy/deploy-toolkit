// detail.go 实现配置详情页：日志、配置编辑、历史记录、定时任务与内联目标选择。
// 本文件与 app.go 同属 ui 包；detailState 是详情页的临时界面模型，
// 保存时再转换回 model 持久化结构。
package ui

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/gitsync"
	"deploy-toolkit-go/internal/model"
)

// detailState 部署配置详情页的全部界面状态（仅在主线程读写）。
// 对应参考截图的布局：顶部信息卡 + 操作栏 + [日志|配置详情|历史|定时任务|通知] 五个页签。
type detailState struct {
	cfg model.DeployConfig // 当前详情页对应的配置（保存后会同步更新）

	tab  int        // 当前页签：0=运行 1=配置 2=自动化 3=历史
	form configForm // 「配置」页签的可编辑表单

	// ---------- 「配置」页签：分组与未保存追踪 ----------
	advOpen       bool   // 「高级设置」折叠区是否展开
	dirtyBaseline string // 进入/保存时记录的编辑态签名，用于判断是否有未保存修改

	// 从存储加载的关联数据
	entries    []model.ArtifactEntry // 产物品目（只读展示）
	logSources []model.LogSource     // 该配置绑定的远程日志源
	runs       []model.DeployRun     // 全局运行记录（按 started_at 倒序，渲染时按 cfg.ID 过滤）
	schedules  []model.Schedule      // 全局定时任务（渲染时按 cfg.ID 过滤）

	// 「历史」页签内联日志：不切换页签，直接在当前页签内查看所选运行记录
	histRunID   string       // 历史页签当前展开日志的运行 ID（空=未展开）
	histLogList ui.ListState // 历史页签日志列表滚动状态

	// 执行操作栏
	runID     string // 日志页当前查看的运行 ID（默认最近一次/正在运行的）
	skipBuild bool   // “跳过构建”勾选：点「部署」时传给 StartDeployCmd

	// 动作按钮的目标主机内联选择面板（部署/重启/上传；打包不选择目标）
	targetAction     string          // 待执行动作：deploy/restart/upload；空 = 面板未展开
	targetPickerOpen bool            // 目标主机内联面板是否展开
	targetFilter     string          // 目标主机搜索关键字（主机名 / 地址）
	targetSel        map[string]bool // 已勾选的目标主机 ID

	// “配置详情”中可编辑的产物品目与目标主机
	editEntries []entryForm // 可编辑副本

	// ---------- 日志页签状态 ----------
	logView    int            // 0=部署过程；1..n 对应 openTails 下标
	openTails  []detailLogTab // 已打开的远程日志流
	pickerOpen bool           // 是否展开“+ 日志”选择面板
	logCfgOpen bool           // 是否展开“日志配置”面板
	filter     string         // 日志过滤关键字（不区分大小写子串匹配）
	autoScroll bool           // 自动滚动到最新
	paused     bool           // 是否暂停刷新显示（冻结当前行数）
	pausedAt   int            // 暂停时冻结的（过滤后）行数
	newLogHost string         // 日志配置：新增日志源选择的主机标签
	newLogPath string         // 日志配置：新增日志源的远程路径

	// 日志配置：远程服务器文件浏览器（手动选择远程日志）
	browseOpen    bool                // 是否展开远程文件浏览器
	browseHostID  string              // 正在浏览的主机 ID
	browsePath    string              // 当前所在远程目录
	browseInput   string              // 目录输入框（可手动输入后跳转）
	browseEntries []model.RemoteEntry // 当前目录条目
	browseLoading bool                // 是否正在读取目录
	browseErr     string              // 读取目录失败信息

	// 日志标签栏：新打开的标签需要在下一帧滚动到可见位置
	revealLogTab bool

	// 日志过滤结果缓存：避免每帧对全部行重复 ToLower 子串匹配。
	// 缓存按“过滤关键字 + 源切片版本号（行数与最后一行文本指纹）”判定是否可复用。
	filterCacheKey   string    // 缓存命中标识：关键字 + 源版本指纹
	filterCacheLines []logLine // 上一次过滤得到的结果（空关键字时等于源切片副本）

	// 日志文本选区自动复制
	selText   string    // 上一帧观察到的选区文本
	selCopied string    // 最近一次已复制到剪贴板的选区文本
	selAnchor time.Time // 选区最后一次变化的时间（用于防抖）
	selHint   string    // 工具栏提示，例如“已复制 42 字符”

	// ---------- 自动化页签状态（定时任务 + 日志源 + 通知规则） ----------
	newCron         string // 自定义 Cron 表达式
	newCronPreset   int    // 0=每天 1=每周 2=每小时 3=自定义
	newCronTime     string // 每天/每周/每小时预设的时间 HH:MM
	newCronWeekday  int    // 每周预设的星期下标（0=周日）
	newSchedEnabled bool   // 新增任务是否启用

	// ---------- 通知页签状态 ----------
	notifyRules    map[string]notifyRuleEdit // 事件 -> 可编辑规则（事件列表见 notify.AllEvents）
	notifyRulesFor string                    // 已加载规则的配置 ID
	notifyRulesErr string                    // 读取通知规则失败信息

	// ---------- 构建（多技术栈）状态 ----------
	buildOpts     map[string]any    // 当前构建类型的动态表单态（键同 build.Field.Key）
	buildOptsType string            // buildOpts 对应的构建插件 ID
	detectResults []build.Detection // 最近一次「重新识别」的候选结果
	detectPick    string            // 多候选时下拉选中的候选文案
	detectNote    string            // 识别/应用建议后的附加提示
	artifactHint  string            // 当前构建类型的默认产物 glob 提示
	// Java 系（Maven/Gradle）公共构建选项，独立于插件 schema 表单，
	// 持久化在 build_options 的 jdk-home / language-level 键中。
	javaJDK  string // 本配置选择的 JDK 根目录（空=跟随全局 JAVA_HOME）
	javaLang string // language level（空=不覆盖，跟随构建文件）

	// ---------- Git 仓库分支（详情页顶部动作栏） ----------
	gitDir           string   // 已读取分支的项目目录
	gitRepo          bool     // 项目目录是否为 Git 仓库
	gitBranch        string   // 当前实际检出的分支
	gitBranches      []string // 下拉选项：本地分支 + 远端独有分支
	gitBranchErr     string   // 读取分支失败原因（用于提示）
	gitBranchBusy    bool     // 正在异步切换分支
	gitBranchTarget  string   // 正在切换的目标分支
	gitBranchLoading bool     // 正在后台读取项目目录分支

	// ---------- Git 拉取与分支（Iter 12）表单校验错误 ----------
	gitErrRemote  string
	gitErrBranch  string
	gitErrTimeout string
}

// entryTargetForm 可编辑的目标主机（主机 + 远程目录）。
type entryTargetForm struct {
	HostID    string
	RemoteDir string
}

// entryForm 可编辑的产物品目（产物路径/命令/启用状态 + 多个目标主机）。
type entryForm struct {
	ID       string
	Artifact string
	AfterCmd string
	Enabled  bool
	Targets  []entryTargetForm

	// CommandPick 是命令库下拉框当前选中项；点击“填入”后才写入 AfterCmd。
	CommandPick string

	// 目标主机多选面板的临时 UI 状态（不持久化）
	pickerOpen   bool
	pickerFilter string
	pickerSel    map[string]bool
}

// detailLogTab 一个已打开的远程日志流（主机 + 解析后的完整路径）。
type detailLogTab struct {
	HostID string
	Path   string
}

// configForm “配置详情”页签的可编辑表单（与 model.DeployConfig 互转）。
type configForm struct {
	Name         string
	Color        string // 配置配色（#RRGGBB，空表示默认）
	Group        string // 配置分组（空表示未分组）
	ProjectDir   string
	BuildType    string
	BuildGoal    string
	PomPath      string
	ArtifactGlob string
	ArtifactPath string
	RemotePath   string
	HealthCmd    string
	LogPath      string
	HookURL      string
	BuildModules string
	SkipTests    bool
	Backup       bool
	BuildCache   bool
	BuildOffline bool
	BuildThreads float64          // 0 表示跟随构建工具默认
	MaxParallel  float64          // 1..32
	Before       string           // 多行文本：每行一条命令
	After        string           // 多行文本：每行一条命令
	PluginSteps  []pluginStepForm // 构建后执行的插件步骤

	// Git 拉取与分支（Iter 12）：构建前按配置同步远端分支
	GitEnabled             bool
	GitRemote              string
	GitBranch              string
	GitAllowBranchOverride bool
	GitTimeout             string // 1..3600 秒
}

// initBuildOpts 按当前配置的构建类型与 build_options 初始化动态表单态。
func (a *App) initBuildOpts() {
	f := a.detail.form
	plugin := build.ByID(f.BuildType)
	a.detail.buildOpts = build.FormFromJSON(plugin.ConfigSchema(), a.detail.cfg.BuildOptions)
	a.detail.buildOptsType = plugin.ID()
	a.detail.artifactHint = plugin.ArtifactHint()
	a.detail.detectResults = nil
	a.detail.detectPick = ""
	a.detail.detectNote = ""
	// Java 公共选项对所有类型都解析（仅 Maven/Gradle 显示），避免切换类型时丢失已存值。
	opts := build.ParseOptionsJSON(a.detail.cfg.BuildOptions)
	a.detail.javaJDK = build.OptString(opts, build.JDKOptionHome, "")
	a.detail.javaLang = build.NormalizeLanguageLevel(build.OptString(opts, build.OptionLanguageLevel, ""))
}

// openDetail 进入某个部署配置的详情页，并同步加载关联数据与该配置最近一次运行的日志。
func (a *App) openDetail(cfg model.DeployConfig) {
	a.detailOpen = true
	a.detail = detailState{
		cfg:             cfg,
		tab:             0, // 默认先看「运行」页签
		form:            configToForm(cfg),
		autoScroll:      true,
		newSchedEnabled: true,
		newCronTime:     "03:00",
	}
	a.initBuildOpts()
	a.loadDetailGitBranch(cfg.ProjectDir)
	// 从存储加载产物品目 / 日志源 / 当前配置的运行记录 / 定时任务
	a.refreshDetailData()
	a.loadEntryForms()
	a.initTargetSelection()

	// 选定日志页要展示的运行：仅限当前配置自身的运行（优先正在运行的，否则最近一次）
	a.ensureDeployRun()
	// 进入页面时记录编辑态基线：未做任何编辑不显示保存条
	a.detail.dirtyBaseline = a.detailDirtySignature()
}

// detailDirtySignature 当前「配置」页签编辑态签名，用于判断是否存在未保存修改。
func (a *App) detailDirtySignature() string {
	return fmt.Sprintf("%#v|%#v|%#v|%s|%s", a.detail.form, a.detail.editEntries, a.detail.buildOpts, a.detail.javaJDK, a.detail.javaLang)
}

// detailConfigDirty 「配置」页签是否有未保存修改。
func (a *App) detailConfigDirty() bool {
	return a.detail.dirtyBaseline != "" && a.detailDirtySignature() != a.detail.dirtyBaseline
}

// discardDetailChanges 放弃「配置」页签未保存的修改，恢复到已保存状态。
func (a *App) discardDetailChanges() {
	a.detail.form = configToForm(a.detail.cfg)
	a.initBuildOpts()
	a.loadEntryForms()
	a.detail.dirtyBaseline = a.detailDirtySignature()
}

// configSavedInSnapshot 判断配置是否已落库（列表快照中存在），用于禁用未保存配置的复制操作。
func (a *App) configSavedInSnapshot(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.configs {
		if c.ID == id {
			return true
		}
	}
	return false
}

// nextConfigCopyName 为克隆配置生成不重名的名称：优先「原名 - 副本」，
// 冲突时递增为「原名 - 副本 2 / 3…」；连续克隆副本时先剥离已有副本后缀再编号。
func (a *App) nextConfigCopyName(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "未命名配置"
	}
	const copySuffix = " - 副本"
	root := base
	if idx := strings.LastIndex(root, copySuffix); idx > 0 {
		suffix := strings.TrimSpace(root[idx+len(copySuffix):])
		numeric := suffix != ""
		for _, r := range suffix {
			if r < '0' || r > '9' {
				numeric = false
				break
			}
		}
		if suffix == "" || numeric {
			root = strings.TrimSpace(root[:idx])
		}
	}
	if root == "" {
		root = base
	}

	a.mu.Lock()
	existing := make(map[string]bool, len(a.configs))
	for _, c := range a.configs {
		existing[strings.TrimSpace(c.Name)] = true
	}
	a.mu.Unlock()

	candidate := root + copySuffix
	for n := 2; existing[candidate]; n++ {
		candidate = fmt.Sprintf("%s%s %d", root, copySuffix, n)
	}
	return candidate
}

// detailOpenDirTarget 返回「打开目录」要打开的路径：配置详情页优先使用当前输入框内容，
// 其它页签或输入框为空时回退到已保存配置的项目目录。
func (a *App) detailOpenDirTarget() string {
	if a.detail.tab == 1 {
		if d := strings.TrimSpace(a.detail.form.ProjectDir); d != "" {
			return d
		}
	}
	return strings.TrimSpace(a.detail.cfg.ProjectDir)
}

// openDetailProjectDir 在系统文件管理器中打开项目目录，失败时给出提示。
func (a *App) openDetailProjectDir(path string) {
	if err := openDirectory(path); err != nil {
		a.toast(err.Error(), false)
	}
}

// cloneCurrentConfig 克隆当前已保存的部署配置（含产物/目标主机/日志源/通知规则），
// 成功后切换到新副本的「配置详情」页签，便于继续修改。
func (a *App) cloneCurrentConfig() {
	if a.writeBlocked() {
		return
	}
	cfg := a.detail.cfg
	if !a.configSavedInSnapshot(cfg.ID) {
		a.toast("请先保存当前配置，再复制配置", false)
		return
	}
	name := a.nextConfigCopyName(cfg.Name)
	cloned, err := a.store.CloneConfig(cfg.ID, uuid.NewString(), name)
	if err != nil {
		slog.Error("复制配置失败", "source", cfg.ID, "err", err)
		a.toast("复制配置失败: "+err.Error(), false)
		return
	}
	a.closeDetail()
	a.reloadSnapshots()
	a.openDetail(*cloned)
	a.detail.tab = 1
	a.toast("已复制为「"+cloned.Name+"」", true)
}

// commandPick 计算命令库下拉框初始选中项：当前命令已在库中则选中它，否则取第一条历史命令。
func commandPick(current string, commands []string) string {
	current = strings.TrimSpace(current)
	if current != "" {
		for _, c := range commands {
			if c == current {
				return current
			}
		}
	}
	if len(commands) > 0 {
		return commands[0]
	}
	return ""
}

// loadEntryForms 把已保存的产物品目转换为可编辑表单副本（保留目标主机顺序）。
func (a *App) loadEntryForms() {
	forms := make([]entryForm, 0, len(a.detail.entries))
	for _, e := range a.detail.entries {
		f := entryForm{ID: e.ID, Artifact: e.Artifact, AfterCmd: e.AfterCmd, Enabled: e.Enabled, CommandPick: commandPick(e.AfterCmd, a.savedCommands)}
		for _, tg := range e.Targets {
			f.Targets = append(f.Targets, entryTargetForm{HostID: tg.Host.ID, RemoteDir: tg.RemoteDir})
		}
		forms = append(forms, f)
	}
	a.detail.editEntries = forms
}

// browseArtifact 通过系统文件对话框从项目目录中选择产物文件，自动转换为相对项目目录的路径。
func (a *App) browseArtifact(ef *entryForm, projectDir string) {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		a.toast("请先在基础信息中填写项目目录", false)
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "选择产物文件",
		DefaultPath: projectDir,
		ButtonLabel: "选择产物",
	})
	if err != nil {
		a.toast("选择产物失败: "+err.Error(), false)
		return
	}
	if len(paths) == 0 {
		return
	}
	selected := paths[0]
	rel, err := filepath.Rel(projectDir, selected)
	if err != nil || strings.HasPrefix(rel, "..") {
		ef.Artifact = filepath.ToSlash(selected)
		return
	}
	ef.Artifact = filepath.ToSlash(rel)
}

// browseProjectDir 通过系统文件夹对话框选择项目根目录。
func (a *App) browseProjectDir(f *configForm) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "选择项目目录",
		DefaultPath: strings.TrimSpace(f.ProjectDir),
		ButtonLabel: "选择目录",
		Directory:   true,
	})
	if err != nil {
		a.toast("选择目录失败: "+err.Error(), false)
		return
	}
	if len(paths) == 0 {
		return
	}
	f.ProjectDir = paths[0]
	// 项目目录变化后同步刷新顶部 Git 分支下拉
	a.loadDetailGitBranch(f.ProjectDir)
	// 选择目录后自动执行一次项目识别（US-B1）
	a.detectProject()
}

// applyEntryDrops 按待删除清单过滤条目与目标主机。必须在整帧渲染结束后调用，
// 不能在渲染循环里直接缩容切片，否则后续下标会越界。
func (a *App) applyEntryDrops(dropEntryIDs []string, dropTargetHosts map[string]map[string]bool) {
	if len(dropEntryIDs) > 0 {
		dropEntry := map[string]bool{}
		for _, id := range dropEntryIDs {
			dropEntry[id] = true
		}
		kept := a.detail.editEntries[:0]
		for _, e := range a.detail.editEntries {
			if !dropEntry[e.ID] {
				kept = append(kept, e)
			}
		}
		a.detail.editEntries = kept
	}
	if len(dropTargetHosts) > 0 {
		for i := range a.detail.editEntries {
			ef := &a.detail.editEntries[i]
			if drop, ok := dropTargetHosts[ef.ID]; ok && len(drop) > 0 {
				kept := ef.Targets[:0]
				for _, t := range ef.Targets {
					if !drop[t.HostID] {
						kept = append(kept, t)
					}
				}
				ef.Targets = kept
			}
		}
	}
}

// entriesFromForms 把编辑表单转换为持久化模型（保留现有条目 ID）。
func entriesFromForms(forms []entryForm) []model.ArtifactEntry {
	out := make([]model.ArtifactEntry, 0, len(forms))
	for _, f := range forms {
		e := model.ArtifactEntry{
			ID:       f.ID,
			Artifact: strings.TrimSpace(f.Artifact),
			AfterCmd: strings.TrimSpace(f.AfterCmd),
			Enabled:  f.Enabled,
		}
		for _, tg := range f.Targets {
			e.Targets = append(e.Targets, model.HostTarget{
				Host:      model.Host{ID: tg.HostID},
				RemoteDir: strings.TrimSpace(tg.RemoteDir),
			})
		}
		out = append(out, e)
	}
	return out
}

// closeDetail 退出详情页：停止详情页打开的远程 tail 流，释放 SSH 连接，并重置状态。
func (a *App) closeDetail() {
	for _, tt := range a.detail.openTails {
		path := tt.Path
		a.send(&events.StopTailCmd{HostID: tt.HostID, Path: &path})
	}
	a.detailOpen = false
	// 重置前先停止远程目录浏览请求，避免后台结果回到已经销毁的详情页状态。
	a.closeRemoteBrowser()
	a.detail = detailState{}
}

// refreshDetailData 从存储刷新详情页关联数据（主线程调用）。
func (a *App) refreshDetailData() {
	id := a.detail.cfg.ID
	// 记录刷新前的可编辑表单与目标勾选状态，供刷新后比对（避免后台刷新覆盖正在编辑的内容）。
	prevEdit := a.detail.editEntries
	prevSel := a.detail.targetSel

	// 产物品目
	if entries, err := a.store.EntriesOfConfig(id); err == nil {
		a.detail.entries = entries
	} else {
		slog.Error("加载产物品目失败", "config", id, "err", err)
	}
	// 日志源
	if srcs, err := a.store.ListLogSources(id); err == nil {
		a.detail.logSources = srcs
	} else {
		slog.Error("加载日志源失败", "config", id, "err", err)
	}
	// 运行记录：只加载当前配置自己的历史，保证部署日志按配置隔离
	if runs, err := a.store.ListRunsByConfig(id, 200); err == nil {
		a.detail.runs = runs
	} else {
		slog.Error("加载运行记录失败", "config", id, "err", err)
	}
	// 定时任务
	if schs, err := a.store.ListSchedules(); err == nil {
		a.detail.schedules = schs
	} else {
		slog.Error("加载定时任务失败", "config", id, "err", err)
	}
	// 通知规则：仅在切换配置或尚未加载时读取，避免任务结束刷新快照时覆盖用户正在编辑的规则
	if a.detail.notifyRules == nil || a.detail.notifyRulesFor != id {
		a.loadDetailNotifyRules(id)
	}

	// 后台事件（部署完成/进度刷新）会再次调用本方法：此时若用户已在「配置」页编辑了产物/目标，
	// 不能用落库快照覆盖可编辑表单；目标勾选状态也予以保留。
	if len(prevEdit) > 0 {
		a.detail.editEntries = prevEdit
	} else {
		a.loadEntryForms()
	}
	if len(prevSel) > 0 {
		a.detail.targetSel = prevSel
	}

	// 用最新快照刷新配置本身（名称/目录等可能刚被保存），并给日志配置表单选一个默认主机
	a.mu.Lock()
	for _, c := range a.configs {
		if c.ID == id {
			a.detail.cfg = c
			break
		}
	}
	hosts := a.hosts
	a.mu.Unlock()

	// 日志配置默认选中第一台主机（仅当当前选择无效时）
	if a.findHostByLabel(hosts, a.detail.newLogHost) == nil && len(hosts) > 0 {
		a.detail.newLogHost = hostLabel(hosts[0])
	}
}

// findHostByLabel 按 hostLabel 反查主机快照。
func (a *App) findHostByLabel(hosts []model.Host, label string) *model.Host {
	for i := range hosts {
		if hostLabel(hosts[i]) == label {
			return &hosts[i]
		}
	}
	return nil
}

// hostLabel 主机在下拉框中的展示文案。
func hostLabel(h model.Host) string {
	name := h.Name
	if strings.TrimSpace(name) == "" {
		name = h.Host
	}
	return name + " (" + h.Host + ")"
}

// hostNameOf 按 ID 找主机名（找不到时回退显示 ID 前 8 位）。
func hostNameOf(hosts []model.Host, id string) string {
	for _, h := range hosts {
		if h.ID == id {
			if h.Name != "" {
				return h.Name
			}
			return h.Host
		}
	}
	return shortID(id)
}

// hostDisplayName 主机展示名：名称为空时回退地址。
func hostDisplayName(h model.Host) string {
	if strings.TrimSpace(h.Name) != "" {
		return strings.TrimSpace(h.Name)
	}
	return h.Host
}

// hostInlineLabel 已选目标行的内联文案：名称与地址相同时只显示一次，避免「IP (IP)」重复。
func hostInlineLabel(hosts []model.Host, id string) string {
	for _, h := range hosts {
		if h.ID == id {
			if h.Name != "" && h.Name != h.Host {
				return h.Name + " (" + h.Host + ")"
			}
			return h.Host
		}
	}
	return shortID(id)
}

// hostAddrLine 主机次要信息行：地址:端口 · 用户名。
func hostAddrLine(h model.Host) string {
	return fmt.Sprintf("%s:%d · %s", h.Host, h.Port, h.Username)
}

// entryAvailableHosts 返回该条目尚未添加的主机。
func entryAvailableHosts(hosts []model.Host, targets []entryTargetForm) []model.Host {
	used := map[string]bool{}
	for _, tg := range targets {
		used[tg.HostID] = true
	}
	var out []model.Host
	for _, h := range hosts {
		if !used[h.ID] {
			out = append(out, h)
		}
	}
	return out
}

// targetHostSelectOptions 目标主机下拉选项（展示标签 → HostID）：
// 当前目标的主机始终保留（即使主机已被删除），其它已用于同一产物的主机不重复出现，避免重复部署到同一主机。
func targetHostSelectOptions(hosts []model.Host, targets []entryTargetForm, idx int) (options []string, labelToID map[string]string, currentLabel string) {
	labelToID = map[string]string{}
	seenLabel := map[string]bool{}
	curID := ""
	usedElse := map[string]bool{}
	if idx >= 0 && idx < len(targets) {
		curID = targets[idx].HostID
	}
	for i, tg := range targets {
		if i != idx && tg.HostID != "" {
			usedElse[tg.HostID] = true
		}
	}
	add := func(id, base string) {
		base = strings.TrimSpace(base)
		if base == "" {
			return
		}
		label := base
		if seenLabel[label] {
			label = base + " · " + shortID(id)
		}
		for n := 2; seenLabel[label]; n++ {
			label = fmt.Sprintf("%s · %s-%d", base, shortID(id), n)
		}
		seenLabel[label] = true
		options = append(options, label)
		labelToID[label] = id
		if id == curID && currentLabel == "" {
			currentLabel = label
		}
	}
	if curID == "" {
		options = append(options, "请选择主机")
		labelToID["请选择主机"] = ""
		currentLabel = "请选择主机"
	} else {
		add(curID, hostInlineLabel(hosts, curID))
	}
	for _, h := range hosts {
		if h.ID == curID || usedElse[h.ID] {
			continue
		}
		add(h.ID, hostInlineLabel(hosts, h.ID))
	}
	return options, labelToID, currentLabel
}

// filterHosts 按主机名 / 地址关键字过滤；空关键字返回全部。
func filterHosts(hosts []model.Host, q string) []model.Host {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return hosts
	}
	out := make([]model.Host, 0, len(hosts))
	for _, h := range hosts {
		if strings.Contains(strings.ToLower(h.Name), q) || strings.Contains(strings.ToLower(h.Host), q) {
			out = append(out, h)
		}
	}
	return out
}

// detailPage 详情页整体布局：顶部信息卡 -> 下划线页签栏 -> 对应页签内容。
func (a *App) detailPage(c *ui.Context, t *ui.Theme) {
	p := paletteFor(t.Dark)
	ui.Column(c.Key("detail")).Grow(1).FillWidth().Gap(14).Children(func() {
		a.detailHeader(c, t, p)
		a.detailTargetInline(c, p)
		a.detailTabs(c, t, p)
		switch a.detail.tab {
		case 1:
			a.detailConfigTab(c, t, p)
		case 2:
			a.detailAutomationTab(c, t, p)
		case 3:
			a.detailHistoryTab(c, t, p)
		default:
			a.detailLogsTab(c, t)
		}
	})
}

// detailHeader 顶部信息卡：
//
//	第一行：← 返回 | 配置名 | 状态胶囊 | run xxxxxxxx ……… [打开目录] [复制配置] [部署过程 →]
//	分隔线
//	操作栏：执行 | [部署] [重启] [上传] [打包] [停止] [跳过构建]
func (a *App) detailHeader(c *ui.Context, t *ui.Theme, p appPalette) {
	cfg := a.detail.cfg

	// 取运行状态（加锁读取）
	status := a.detailRunStatus(cfg.ID, a.detail.runID)
	running := status == "running"
	active := running || status == "queued"

	panel := p.card(ui.Column(c.Key("detail-head"))).FillWidth().Padding(16, 18).Gap(10)
	panel.Children(func() {
		// ---------- 第一行：返回 + 名称 + 状态 + 运行 ID + 部署过程快捷入口 ----------
		ui.Row(c.Key("dh-row1")).AlignItems(ui.Center).Gap(10).Children(func() {
			if appBtn(c, p, "detail-back", "返回", btnOpts{kind: btnGhost, icon: iconArrowLeft, small: true}).Clicked() {
				a.closeDetail()
			}
			ui.Box(c.Key("dh-sep0")).Width(1).Height(18).Background(p.Border)
			ui.Text(c.Key("dh-name"), cfg.Name).FontSize(19).Bold().TextColor(p.Text).SingleLine()
			a.statusBadge(c, "dh-status", status, "")
			if a.detail.runID != "" {
				idPill := ui.Row(c.Key("dh-runid-pill")).Padding(3, 9).Radius(6).Background(p.Control).Border(1, p.Border).AlignItems(ui.Center)
				idPill.Children(func() {
					ui.Text(c.Key("dh-runid"), "run "+shortID(a.detail.runID)).FontSize(11.5).Font("monospace").TextColor(p.TextMuted)
				})
			}
			ui.Box(c.Key("dh-row1-spacer")).Grow(1)
			openDirPath := a.detailOpenDirTarget()
			openDirTip := "在资源管理器中打开项目目录"
			if openDirPath == "" {
				openDirTip = "项目目录为空，请先在配置详情中填写项目目录"
			}
			if appBtn(c, p, "dh-open-dir", "打开目录", btnOpts{kind: btnGhost, small: true, icon: iconExternal, disabled: openDirPath == "", tip: openDirTip}).Clicked() {
				a.openDetailProjectDir(openDirPath)
			}
			canClone := a.configSavedInSnapshot(cfg.ID)
			cloneTip := "复制当前配置及其产物、目标主机、日志源和通知规则"
			if !canClone {
				cloneTip = "请先保存配置后再复制"
			}
			if appBtn(c, p, "dh-clone", "复制配置", btnOpts{kind: btnGhost, small: true, icon: iconCopy, disabled: !canClone, tip: cloneTip}).Clicked() {
				a.cloneCurrentConfig()
			}
			// 「更多」：仅放删除配置（危险项）
			a.detailMoreMenu(c, p, cfg)
		})

		ui.Box(c.Key("dh-divider")).FillWidth().Height(1).Background(p.Divider)

		// ---------- 执行操作栏 ----------
		a.detailActionBar(c, t, p, cfg, active)
	})
}

// ---------- 动作按钮的部署目标多选 ----------

// actionTargetItem 面板中一条可勾选的执行目标：某产物条目下的某台主机（含远程目录）。
type actionTargetItem struct {
	EntryID   string
	EntryNo   int    // 产物序号（1 起），用于展示
	Artifact  string // 产物路径（截断展示）
	HostID    string
	HostName  string
	Addr      string
	RemoteDir string
}

// targetKey 勾选表的键：条目 ID + 主机 ID。
func targetKey(entryID, hostID string) string { return entryID + "\x00" + hostID }

// truncateMiddle 长路径中段省略：保留前后各若干字符，中间用 … 连接。
func truncateMiddle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	keep := (max - 1) / 2
	return string(r[:keep]) + "…" + string(r[len(r)-keep:])
}

// actionTargets 按「产物条目 × 目标主机」列出本次动作可执行的目标项。
// 优先取「配置」页正在编辑的产物目标（editEntries）；尚未编辑时回退已保存快照（detail.entries）。
func (a *App) actionTargets() []actionTargetItem {
	hosts := a.snapshotHosts()
	hostLabel := func(id string) (name, addr string) {
		for _, h := range hosts {
			if h.ID == id {
				if strings.TrimSpace(h.Name) != "" {
					name = h.Name
				} else {
					name = h.Host
				}
				return name, h.Host
			}
		}
		return shortID(id), ""
	}
	var items []actionTargetItem

	type srcEntry struct {
		id       string
		artifact string
		targets  []struct {
			hostID    string
			remoteDir string
		}
	}
	var src []srcEntry
	if len(a.detail.editEntries) > 0 {
		for _, ef := range a.detail.editEntries {
			e := srcEntry{id: ef.ID, artifact: ef.Artifact}
			for _, tg := range ef.Targets {
				e.targets = append(e.targets, struct {
					hostID    string
					remoteDir string
				}{hostID: tg.HostID, remoteDir: tg.RemoteDir})
			}
			src = append(src, e)
		}
	} else {
		for _, e := range a.detail.entries {
			se := srcEntry{id: e.ID, artifact: e.Artifact}
			for _, tg := range e.Targets {
				se.targets = append(se.targets, struct {
					hostID    string
					remoteDir string
				}{hostID: tg.Host.ID, remoteDir: tg.RemoteDir})
			}
			src = append(src, se)
		}
	}
	for i, e := range src {
		for _, t := range e.targets {
			name, addr := hostLabel(t.hostID)
			items = append(items, actionTargetItem{
				EntryID:   e.id,
				EntryNo:   i + 1,
				Artifact:  e.artifact,
				HostID:    t.hostID,
				HostName:  name,
				Addr:      addr,
				RemoteDir: t.remoteDir,
			})
		}
	}
	return items
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func actionTitle(action string) string {
	switch action {
	case "deploy":
		return "部署"
	case "restart":
		return "重启"
	case "build":
		return "打包"
	case "upload":
		return "上传"
	}
	return action
}

// initTargetSelection 初始化部署目标勾选状态；保留上次勾选，未记录过的目标项默认勾选。
func (a *App) initTargetSelection() {
	if a.detail.targetSel == nil {
		a.detail.targetSel = map[string]bool{}
	}
	for _, it := range a.actionTargets() {
		if _, ok := a.detail.targetSel[targetKey(it.EntryID, it.HostID)]; !ok {
			a.detail.targetSel[targetKey(it.EntryID, it.HostID)] = true
		}
	}
}

// openTargetPicker 展开部署目标内联选择面板，并记录本次要执行的动作。
func (a *App) openTargetPicker(action string) {
	opts := a.actionTargets()
	if len(opts) == 0 {
		a.toast("该配置还没有部署目标，请先到「配置详情」添加目标", false)
		return
	}
	a.initTargetSelection()
	a.detail.targetAction = action
	a.detail.targetPickerOpen = true
}

// closeTargetPicker 收起部署目标内联选择面板。
func (a *App) closeTargetPicker() {
	a.detail.targetAction = ""
	a.detail.targetPickerOpen = false
	a.detail.targetFilter = ""
}

// filteredActionTargets 按主机名 / 地址 / 产物路径关键字过滤目标项；空关键字返回全部。
func (a *App) filteredActionTargets(opts []actionTargetItem) []actionTargetItem {
	q := strings.ToLower(strings.TrimSpace(a.detail.targetFilter))
	if q == "" {
		return opts
	}
	out := make([]actionTargetItem, 0, len(opts))
	for _, o := range opts {
		if strings.Contains(strings.ToLower(o.HostName), q) || strings.Contains(strings.ToLower(o.Addr), q) ||
			strings.Contains(strings.ToLower(o.Artifact), q) {
			out = append(out, o)
		}
	}
	return out
}

// confirmTargetAction 按勾选的部署目标项发送对应动作命令。
func (a *App) confirmTargetAction() {
	action := a.detail.targetAction
	opts := a.actionTargets()
	var picks []events.TargetPick
	for _, o := range opts {
		if a.detail.targetSel[targetKey(o.EntryID, o.HostID)] {
			picks = append(picks, events.TargetPick{EntryID: o.EntryID, HostID: o.HostID})
		}
	}
	if len(picks) == 0 {
		a.toast("请至少选择一个部署目标", false)
		return
	}
	cfgID := a.detail.cfg.ID
	switch action {
	case "deploy":
		a.send(&events.StartDeployCmd{ConfigID: cfgID, SkipBuild: a.detail.skipBuild, Targets: picks})
	case "restart":
		a.send(&events.RestartOnlyCmd{ConfigID: cfgID, Targets: picks})
	case "upload":
		a.send(&events.UploadOnlyCmd{ConfigID: cfgID, Targets: picks})
	}
	a.closeTargetPicker()
}

// detailTargetInline 动作栏下方的部署目标内联面板：按「产物 × 主机」逐项勾选，确认后再执行。
func (a *App) detailTargetInline(c *ui.Context, p appPalette) {
	if !a.detail.targetPickerOpen {
		return
	}
	opts := a.actionTargets()
	filtered := a.filteredActionTargets(opts)

	panel := p.card(ui.Column(c.Key("target-inline"))).FillWidth().Padding(12, 14).Gap(10)
	panel.Children(func() {
		ui.Row(c.Key("ti-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, iconServer).FontSize(13).TextColor(p.AccentTextSoft).Shrink(0)
			ui.Text(c.Key("ti-title"), "部署目标").FontSize(13).Bold().TextColor(p.Text).Shrink(0)
			selected := 0
			for _, o := range opts {
				if a.detail.targetSel[targetKey(o.EntryID, o.HostID)] {
					selected++
				}
			}
			ui.Text(c.Key("ti-count"), fmt.Sprintf("已选 %d / %d", selected, len(opts))).FontSize(12).TextColor(p.TextMuted).Shrink(0)
			ui.Box(c.Key("ti-spacer")).Grow(1)
			ui.TextInput(c.Key("target-filter"), &a.detail.targetFilter).Placeholder("搜索主机名 / 地址 / 产物").Width(220).Padding(7, 10).Radius(8)
			if appBtn(c, p, "ti-all", "全选", btnOpts{kind: btnGhost, small: true}).Clicked() {
				for _, o := range opts {
					a.detail.targetSel[targetKey(o.EntryID, o.HostID)] = true
				}
			}
			if appBtn(c, p, "ti-none", "清空", btnOpts{kind: btnGhost, small: true}).Clicked() {
				a.detail.targetSel = map[string]bool{}
			}
			if appBtn(c, p, "ti-close", "收起", btnOpts{kind: btnGhost, small: true}).Clicked() {
				a.closeTargetPicker()
			}
		})

		if len(opts) == 0 {
			ui.Text(c.Key("ti-empty"), "尚未配置部署目标，请先到「配置详情」添加。").FontSize(12).TextColor(p.TextMuted)
			return
		}
		if len(filtered) == 0 {
			ui.Text(c.Key("ti-no-match"), "没有匹配的目标，可调整搜索关键字。").FontSize(12).TextColor(p.TextMuted)
			return
		}

		ui.Column(c.Key("ti-options")).FillWidth().Gap(8).Children(func() {
			for _, o := range filtered {
				o := o
				key := targetKey(o.EntryID, o.HostID)
				sel := a.detail.targetSel[key]
				label := o.HostName
				if o.Addr != "" {
					label += " (" + o.Addr + ")"
				}
				btn := ui.ButtonBase(c.Key("ti-opt-"+key)).FillWidth().Padding(9, 11).Radius(9).Gap(10).AlignItems(ui.Center).
					Border(1, p.Border).Background(p.Inset)
				if sel {
					btn.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft).FontWeight(600)
				} else {
					btn.TextColor(p.TextSecondary)
					if btn.Hovered() {
						btn.Background(p.ControlHover)
					}
				}
				btn.Children(func() {
					if sel {
						ui.Icon(c, iconCheck).FontSize(12).TextColor(p.AccentTextSoft).Shrink(0)
					} else {
						ui.Box(c.Key("ti-opt-dot-"+key)).Size(12, 12).Radius(6).Border(1.5, p.BorderStrong).Shrink(0)
					}
					// 左侧：产物序号 + 主机名/地址；右侧：远程目录
					ui.Column(c.Key("ti-opt-main-" + key)).Grow(1).Gap(2).Children(func() {
						ui.Row(c.Key("ti-opt-host-row-" + key)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c.Key("ti-opt-host-"+key), label).FontSize(12.5).SingleLine()
							ui.Text(c.Key("ti-opt-art-"+key), fmt.Sprintf("#%d %s", o.EntryNo, truncateMiddle(o.Artifact, 34))).
								FontSize(11).Font("monospace").TextColor(p.TextMuted).SingleLine()
						})
						if rd := strings.TrimSpace(o.RemoteDir); rd != "" {
							ui.Text(c.Key("ti-opt-dir-"+key), rd).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
						}
					})
				})
				if btn.Clicked() {
					if a.detail.targetSel == nil {
						a.detail.targetSel = map[string]bool{}
					}
					a.detail.targetSel[key] = !a.detail.targetSel[key]
				}
			}
		})

		ui.Row(c.Key("ti-footer")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("ti-hint"), "仅对勾选的部署目标执行；未勾选的产物-主机不会被上传或重启。").FontSize(11.5).TextColor(p.TextMuted)
			ui.Box(c.Key("ti-foot-sp")).Grow(1)
			if appBtn(c, p, "ti-cancel", "取消", btnOpts{kind: btnGhost, small: true}).Clicked() {
				a.closeTargetPicker()
			}
			label := "确认" + actionTitle(a.detail.targetAction)
			if appBtn(c, p, "ti-confirm", label, btnOpts{kind: btnPrimary, small: true, icon: iconPlay}).Clicked() {
				a.confirmTargetAction()
			}
		})
	})
}

// detailActionBar 详情页操作栏：
// 「执行」区：部署（带跳过构建开关）/ 重启 / 上传 / 打包 / 运行中显示“停止”。
func (a *App) detailActionBar(c *ui.Context, t *ui.Theme, p appPalette, cfg model.DeployConfig, running bool) {
	ui.Row(c.Key("dh-actions")).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c.Key("dh-exec-label"), "执行").FontSize(12).TextColor(p.TextMuted).Width(40)

		// 部署：携带“跳过构建”选项；在内联面板中勾选目标主机后执行
		if appBtn(c, p, "detail-deploy", "部署", btnOpts{kind: btnPrimary, icon: iconPlay, disabled: running, tip: "构建并发布到所选目标主机（受右侧「跳过构建」影响）"}).Clicked() {
			a.openTargetPicker("deploy")
		}

		// 重启：跳过构建/上传，直接执行远程重启命令
		if appBtn(c, p, "detail-restart", "重启", btnOpts{kind: btnSecondary, icon: iconRestart, disabled: running, tip: "在内联面板选择目标主机，仅执行上传后命令"}).Clicked() {
			a.openTargetPicker("restart")
		}

		// 上传：跳过构建、上传后命令与健康检查，只上传已有产物
		if appBtn(c, p, "detail-upload", "上传", btnOpts{kind: btnSecondary, icon: iconArrowUp, disabled: running, tip: "在内联面板选择目标主机，只把已有产物上传到这些目标"}).Clicked() {
			a.openTargetPicker("upload")
		}

		// 打包：只做本地构建，不需要选择目标主机
		if appBtn(c, p, "detail-build", "打包", btnOpts{kind: btnSecondary, icon: iconPackage, disabled: running, tip: "仅做本地构建，不上传、不重启目标主机"}).Clicked() {
			a.send(&events.BuildOnlyCmd{ConfigID: cfg.ID})
		}

		// 运行中/排队中才显示「停止」，避免误点
		if running {
			if appBtn(c, p, "detail-stop", "停止", btnOpts{kind: btnDanger, tip: "立即中止当前排队或运行的任务"}).Clicked() {
				// 优先停止该配置当前的 activeRun（防止详情页停留在历史 run 时点停止找不到目标任务）
				runID := a.detail.runID
				a.logMu.Lock()
				if rid := a.activeRun[cfg.ID]; rid != "" {
					runID = rid
				}
				a.logMu.Unlock()
				a.send(&events.StopDeployCmd{RunID: runID})
			}
		}

		// 右侧：当前项目目录 Git 分支 + 跳过构建开关
		ui.Box(c.Key("dh-actions-spacer")).Grow(1)
		a.detailBranchControl(c, p)
		// 跳过构建开关
		ui.Checkbox(c.Key("detail-skip"), &a.detail.skipBuild, "跳过构建").Tooltip("勾选后点「部署」将跳过本地构建阶段")
	})
}

// detailRunStatus 计算详情页当前查看的 run 的状态。
// 若该 run 仍在 activeRun 中则按 runStatus 返回 running / queued；
// 否则从详情页运行记录里取（遗留的 running 视为异常中断 → fail）。
func (a *App) detailRunStatus(cfgID, runID string) string {
	if runID == "" {
		return ""
	}
	a.logMu.Lock()
	activeID := a.activeRun[cfgID]
	queued := activeID == runID && a.runStatus[runID] == "queued"
	a.logMu.Unlock()
	if activeID == runID {
		if queued {
			return "queued"
		}
		return "running"
	}
	for _, r := range a.detail.runs {
		if r.ID == runID {
			if r.Status == "running" {
				return "fail"
			}
			return r.Status
		}
	}
	return ""
}

// runDisplayStatus 运行记录展示状态：当前仍在排队中的任务显示 queued，其余沿用落库状态。
func (a *App) runDisplayStatus(cfgID, runID, stored string) string {
	a.logMu.Lock()
	queued := a.activeRun[cfgID] == runID && a.runStatus[runID] == "queued"
	a.logMu.Unlock()
	if queued {
		return "queued"
	}
	return stored
}

// detailTabs 配置页的四个页签：运行 / 配置 / 自动化 / 历史。
// 采用下划线式页签（选中项加粗 + 底部强调色指示条），与操作按钮明显区分。
func (a *App) detailTabs(c *ui.Context, t *ui.Theme, p appPalette) {
	labels := []string{"运行", "配置", "自动化", "历史"}
	tabs := ui.TabsBase(c.Key("detail-tabs"), &a.detail.tab, len(labels))
	tabs.List.Gap(4).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		for i, label := range labels {
			i, label := i, label
			tab := tabs.Tab(i).Padding(6, 14).Radius(8).FocusRing(false)
			on := a.detail.tab == i
			if on {
				tab.TextColor(p.Text).FontWeight(600)
			} else {
				tab.TextColor(p.TextMuted)
				if tab.Hovered() {
					tab.TextColor(p.TextSecondary)
				}
			}
			tab.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				if on {
					h := float32(2.5)
					pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + r.H - h, W: r.W - 24, H: h}, p.Accent, h/2)
				}
			})
			tab.Children(func() {
				ui.Text(c, label).FontSize(13.5).SingleLine()
			})
		}
	})
}

// ensureDeployRun 确保 detail.runID 是当前配置自己的运行：
// 优先正在运行的 run，其次最近一次运行；若当前 runID 属于别的配置则纠正。
// 返回值表示是否存在可用运行。
func (a *App) ensureDeployRun() bool {
	cfgID := a.detail.cfg.ID
	a.logMu.Lock()
	active := a.activeRun[cfgID]
	a.logMu.Unlock()
	pick := ""
	if active != "" {
		pick = active
	} else {
		for _, r := range a.detail.runs {
			if r.ConfigID == cfgID {
				pick = r.ID
				break
			}
		}
	}
	if pick == "" {
		a.detail.runID = ""
		return false
	}
	if a.detail.runID != pick {
		a.detail.runID = pick
	}
	a.loadRunLog(pick)
	return true
}

// viewDeployLog 从详情页头卡跳转到「日志」→「部署过程」，展示当前配置自己的部署日志。
// 若该配置有正在运行的任务，始终优先切到运行中的 run（即使之前停留在同配置的历史运行上）。
func (a *App) viewDeployLog() {
	cfgID := a.detail.cfg.ID
	if cfgID != "" {
		a.logMu.Lock()
		active := a.activeRun[cfgID]
		a.logMu.Unlock()
		switch {
		case active != "":
			if a.detail.runID != active {
				a.detail.runID = active
			}
			a.loadRunLog(active)
		case a.detail.runID == "" || !a.runOwnedByCurrentConfig(a.detail.runID):
			a.ensureDeployRun()
		default:
			a.loadRunLog(a.detail.runID)
		}
	}
	a.detail.tab = 0
	a.detail.pickerOpen = false
	a.detail.logCfgOpen = false
	a.selectLogView(0)
}

// runOwnedByCurrentConfig 判断 runID 是否属于当前详情配置（防止串看其他配置的部署日志）。
func (a *App) runOwnedByCurrentConfig(runID string) bool {
	if runID == "" || a.detail.cfg.ID == "" {
		return false
	}
	cfgID := a.detail.cfg.ID
	a.logMu.Lock()
	active := a.activeRun[cfgID]
	a.logMu.Unlock()
	if active == runID {
		return true
	}
	a.mu.Lock()
	owned := false
	for _, r := range a.runs {
		if r.ID == runID {
			owned = r.ConfigID == cfgID
			break
		}
	}
	a.mu.Unlock()
	if owned {
		return true
	}
	for _, r := range a.detail.runs {
		if r.ID == runID {
			return r.ConfigID == cfgID
		}
	}
	return false
}

// ---------- 配置表单与 model 互转 ----------

// buildTypeOptions 构建类型下拉选项（来自已注册的构建插件）。
func buildTypeOptions() []string {
	var out []string
	for _, p := range build.All() {
		out = append(out, p.ID())
	}
	if len(out) == 0 {
		out = []string{"maven"}
	}
	return out
}

// normalizeBuildType 把未知/空的构建类型归一化为已注册插件的 ID（默认 maven）。
func normalizeBuildType(v string) string {
	opts := buildTypeOptions()
	for _, o := range opts {
		if o == v {
			return v
		}
	}
	return opts[0]
}

// configToForm 把配置转换为可编辑表单。
func configToForm(cfg model.DeployConfig) configForm {
	threads := 0.0
	if cfg.BuildThreads != nil {
		threads = float64(*cfg.BuildThreads)
	}
	parallel := cfg.MaxParallel
	if parallel <= 0 {
		parallel = 1
	}
	gitRemote := strings.TrimSpace(cfg.GitRemote)
	if gitRemote == "" {
		gitRemote = "origin"
	}
	gitBranch := strings.TrimSpace(cfg.GitBranch)
	if gitBranch == "" {
		gitBranch = "main"
	}
	gitTimeout := cfg.GitTimeoutSec
	if gitTimeout <= 0 {
		gitTimeout = 120
	}
	return configForm{
		Name:         cfg.Name,
		Color:        normalizeConfigColor(cfg.Color),
		Group:        cfg.Group,
		ProjectDir:   cfg.ProjectDir,
		BuildType:    normalizeBuildType(cfg.BuildType),
		BuildGoal:    cfg.BuildGoal,
		PomPath:      cfg.PomPath,
		ArtifactGlob: cfg.ArtifactGlob,
		ArtifactPath: cfg.ArtifactPath,
		RemotePath:   cfg.RemotePath,
		HealthCmd:    cfg.HealthCmd,
		LogPath:      cfg.LogPath,
		HookURL:      cfg.HookURL,
		BuildModules: cfg.BuildModules,
		SkipTests:    cfg.SkipTests,
		Backup:       cfg.Backup,
		BuildCache:   cfg.BuildCache,
		BuildOffline: cfg.BuildOffline,
		BuildThreads: threads,
		MaxParallel:  float64(parallel),
		Before:       strings.Join(cfg.Before, "\n"),
		After:        strings.Join(cfg.After, "\n"),
		PluginSteps:  pluginStepsToForm(cfg.PluginSteps),

		GitEnabled:             cfg.GitEnabled,
		GitRemote:              gitRemote,
		GitBranch:              gitBranch,
		GitAllowBranchOverride: cfg.GitAllowBranchOverride,
		GitTimeout:             fmt.Sprintf("%d", gitTimeout),
	}
}

// formToConfig 把表单写回配置副本（保留 ID/CreatedAt 等不可编辑字段）。
func formToConfig(base model.DeployConfig, f configForm) model.DeployConfig {
	out := base
	out.Name = strings.TrimSpace(f.Name)
	out.Color = normalizeConfigColor(f.Color)
	out.Group = strings.TrimSpace(f.Group)
	out.ProjectDir = strings.TrimSpace(f.ProjectDir)
	out.BuildType = normalizeBuildType(f.BuildType)
	out.BuildGoal = strings.TrimSpace(f.BuildGoal)
	out.PomPath = strings.TrimSpace(f.PomPath)
	out.ArtifactGlob = strings.TrimSpace(f.ArtifactGlob)
	out.ArtifactPath = strings.TrimSpace(f.ArtifactPath)
	out.RemotePath = strings.TrimSpace(f.RemotePath)
	out.HealthCmd = strings.TrimSpace(f.HealthCmd)
	out.LogPath = strings.TrimSpace(f.LogPath)
	out.HookURL = strings.TrimSpace(f.HookURL)
	out.BuildModules = strings.TrimSpace(f.BuildModules)
	out.SkipTests = f.SkipTests
	out.Backup = f.Backup
	out.BuildCache = f.BuildCache
	out.BuildOffline = f.BuildOffline
	if f.BuildThreads > 0 {
		v := int64(f.BuildThreads)
		out.BuildThreads = &v
	} else {
		out.BuildThreads = nil
	}
	mp := int64(f.MaxParallel)
	if mp <= 0 {
		mp = 1
	}
	out.MaxParallel = mp
	out.Before = splitCommandLines(f.Before)
	out.After = splitCommandLines(f.After)
	out.PluginSteps = formPluginStepsJSON(f.PluginSteps)
	out.GitEnabled = f.GitEnabled
	if f.GitEnabled {
		out.GitRemote = strings.TrimSpace(f.GitRemote)
		out.GitBranch = strings.TrimSpace(f.GitBranch)
		out.GitAllowBranchOverride = f.GitAllowBranchOverride
		if sec, err := strconv.ParseInt(strings.TrimSpace(f.GitTimeout), 10, 64); err == nil && sec >= 1 && sec <= 3600 {
			out.GitTimeoutSec = sec
		} else if out.GitTimeoutSec <= 0 {
			out.GitTimeoutSec = 120
		}
	} else {
		// 关闭时保留默认值，便于下次开启
		if strings.TrimSpace(f.GitRemote) != "" {
			out.GitRemote = strings.TrimSpace(f.GitRemote)
		}
		if strings.TrimSpace(f.GitBranch) != "" {
			out.GitBranch = strings.TrimSpace(f.GitBranch)
		}
		if sec, err := strconv.ParseInt(strings.TrimSpace(f.GitTimeout), 10, 64); err == nil && sec >= 1 && sec <= 3600 {
			out.GitTimeoutSec = sec
		} else if out.GitTimeoutSec <= 0 {
			out.GitTimeoutSec = 120
		}
	}
	out.UpdatedAt = model.Now()
	return out
}

// splitCommandLines 把多行命令文本拆成非空行切片。
func splitCommandLines(s string) []string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// saveDetailConfig 校验并保存“配置详情”表单（含产物与多个目标主机配置）。
func (a *App) saveDetailConfig() {
	if a.writeBlocked() {
		return
	}
	f := a.detail.form
	if strings.TrimSpace(f.Name) == "" {
		a.toast("配置名称不能为空", false)
		return
	}
	if strings.TrimSpace(f.ProjectDir) == "" {
		a.toast("项目目录不能为空", false)
		return
	}
	// Git 拉取与分支（Iter 12）：仅启用时校验远端、默认分支与超时
	a.detail.gitErrRemote, a.detail.gitErrBranch, a.detail.gitErrTimeout = "", "", ""
	if f.GitEnabled {
		remote := strings.TrimSpace(f.GitRemote)
		if !gitRemoteValid(remote) {
			a.detail.gitErrRemote = "远端名称需以字母或数字开头，仅可包含字母、数字、._/-"
		}
		branch := strings.TrimSpace(f.GitBranch)
		if err := gitsync.ValidateBranch(branch); err != nil {
			a.detail.gitErrBranch = "分支名不合法，请使用如 main、release/1.2 的分支名"
		}
		sec, err := strconv.Atoi(strings.TrimSpace(f.GitTimeout))
		if err != nil || sec < 1 || sec > 3600 {
			a.detail.gitErrTimeout = "超时需为 1–3600 的整数"
		}
		if a.detail.gitErrRemote != "" || a.detail.gitErrBranch != "" || a.detail.gitErrTimeout != "" {
			a.invalidate()
			return
		}
	}
	for i, ef := range a.detail.editEntries {
		if strings.TrimSpace(ef.Artifact) == "" {
			a.toast(fmt.Sprintf("产物 #%d 未填写路径或 glob", i+1), false)
			return
		}
		if len(ef.Targets) == 0 {
			a.toast(fmt.Sprintf("产物 #%d 至少需要一个目标主机", i+1), false)
			return
		}
	}
	updated := formToConfig(a.detail.cfg, f)
	// 新构建插件：校验并序列化动态选项；Maven 旧表单无 schema，基础 JSON 为空。
	baseOptsJSON := ""
	if schema := build.ByID(updated.BuildType).ConfigSchema(); len(schema) > 0 {
		optsJSON, oerr := build.JSONFromForm(schema, a.detail.buildOpts)
		if oerr != nil {
			a.toast("构建选项校验失败："+oerr.Error(), false)
			return
		}
		baseOptsJSON = optsJSON
	}
	// 合并 Maven/Gradle 专有的 per-config JDK / language level（空值不落库）。
	finalOptsJSON, merr := build.MergeJavaOptions(baseOptsJSON, updated.BuildType, a.detail.javaJDK, a.detail.javaLang)
	if merr != nil {
		a.toast("构建选项序列化失败："+merr.Error(), false)
		return
	}
	updated.BuildOptions = finalOptsJSON
	// 插件步骤：校验已安装/启用/版本/参数 Schema，并规范化（回填默认参数与解析版本）
	stepsJSON, perr := a.buildPluginSteps()
	if perr != nil {
		a.toast(perr.Error(), false)
		return
	}
	updated.PluginSteps = stepsJSON
	if err := a.store.UpsertConfig(&updated); err != nil {
		a.toast("保存配置失败: "+err.Error(), false)
		return
	}
	if err := a.store.SaveArtifactEntries(updated.ID, entriesFromForms(a.detail.editEntries)); err != nil {
		a.toast("保存目标配置失败: "+err.Error(), false)
		return
	}
	// 保存配置时顺带把非空上传后命令加入命令库，便于下次复用；重复命令会自动置顶去重。
	for _, ef := range a.detail.editEntries {
		if cmd := strings.TrimSpace(ef.AfterCmd); cmd != "" {
			if err := a.store.AddSavedCommand(cmd); err != nil {
				slog.Warn("保存命令到命令库失败", "err", err)
			}
		}
	}
	// 同步详情页与列表快照
	a.detail.cfg = updated
	a.reloadSnapshots()
	a.refreshDetailData()
	a.loadEntryForms()
	a.initTargetSelection()
	a.detail.form = configToForm(a.detail.cfg)
	a.initBuildOpts()
	a.loadEntryForms()
	a.detail.dirtyBaseline = a.detailDirtySignature()
	a.loadDetailGitBranch(a.detail.cfg.ProjectDir)
	a.toast("配置已保存", true)
}

// ---------- “配置详情”页签 ----------

// detailField 表单行：左侧固定宽度标签 + 右侧控件（构建器闭包）。
func (a *App) detailField(c *ui.Context, t *ui.Theme, label string, build func() ui.Element) {
	p := paletteFor(t.Dark)
	ui.Row(c.Key("dcf-" + label)).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c.Key("dcf-label-"+label), label).Width(110).FontSize(12.5).TextColor(p.TextSecondary)
		build()
	})
}

// detailConfigTab 「配置」页签：基础 / 构建与部署 / 高级设置（折叠）+ 底部浮动保存条。
func (a *App) detailConfigTab(c *ui.Context, t *ui.Theme, p appPalette) {
	f := &a.detail.form
	cfg := a.detail.cfg
	dirty := a.detailConfigDirty()

	// 待删除的条目 / 目标主机先记录，整帧渲染完再统一过滤，避免在渲染循环里直接缩容切片导致下标越界。
	var dropEntryIDs []string
	dropTargetHosts := map[string]map[string]bool{}

	ui.Column(c.Key("detail-config-wrap")).Grow(1).FillWidth().Gap(10).Children(func() {
		ui.Scroll(c.Key("detail-config-scroll")).Grow(1).FillWidth().Children(func() {
			ui.Column(c.Key("detail-config-col")).FillWidth().Gap(14).Padding(0, 2, 12, 0).Children(func() {
				// ===== 基础 =====
				basic := p.card(ui.Column(c.Key("dc-basic"))).FillWidth().Gap(12).Padding(16, 18)
				basic.Children(func() {
					sectionTitle(c, p, "dc-basic-head", "基础", "", iconSliders)
					a.detailField(c, t, "名称", func() ui.Element {
						return ui.TextInput(c.Key("dc-name"), &f.Name).FillWidth()
					})
					a.detailField(c, t, "分组", func() ui.Element {
						return a.configGroupPicker(c, p, f)
					})
					a.detailField(c, t, "颜色", func() ui.Element {
						return a.configColorPicker(c, p, &f.Color)
					})
					a.detailField(c, t, "项目目录", func() ui.Element {
						return ui.Row(c.Key("dc-dir-row")).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c.Key("dc-dir"), &f.ProjectDir).Placeholder("本地项目根目录，例如 D:\\code\\my-app").Grow(1)
							if appBtn(c, p, "dc-dir-browse", "浏览", btnOpts{kind: btnSecondary, small: true, icon: iconFolder, tip: "从文件夹选择项目目录（选择后自动识别技术栈）"}).Clicked() {
								a.browseProjectDir(f)
							}
							if appBtn(c, p, "dc-dir-open", "打开", btnOpts{kind: btnSecondary, small: true, icon: iconExternal, disabled: strings.TrimSpace(f.ProjectDir) == "", tip: "在资源管理器中打开当前填写的项目目录"}).Clicked() {
								a.openDetailProjectDir(f.ProjectDir)
							}
							if appBtn(c, p, "dc-dir-detect", "重新识别", btnOpts{kind: btnSecondary, small: true, tip: "扫描项目目录及最多 3 层子目录，识别 Gradle/Go/NPM/Python/Maven 并填入建议值"}).Clicked() {
								a.detectProject()
							}
						})
					})
				})

				// ===== 构建与部署 =====
				buildDeploy := p.card(ui.Column(c.Key("dc-build-deploy"))).FillWidth().Gap(12).Padding(16, 18)
				buildDeploy.Children(func() {
					sectionTitle(c, p, "dc-bd-head", "构建与部署", "", iconPackage)
					a.detailBuildSection(c, t, p)
					ui.Box(c.Key("dc-targets-div")).FillWidth().Height(1).Background(p.Divider)

					// ===== 部署目标：可编辑多个产物品目 + 每个产物多个目标主机 =====
					targetsCard := ui.Column(c.Key("dc-entries")).FillWidth().Gap(12)
					targetsCard.Children(func() {
						sectionTitle(c, p, "dc-entries-head", "部署目标", "每个产物选择目标主机并填写远程目录；主机可随时切换，已填目录会保留", iconServer)
						hosts := a.snapshotHosts()
						if len(a.detail.editEntries) == 0 {
							ui.Text(c.Key("dc-entries-empty"), "该配置还没有产物与目标主机，点击下方「新增产物」添加。").FontSize(12.5).TextColor(p.TextMuted)
						}
						for ei := range a.detail.editEntries {
							ei := ei
							ef := &a.detail.editEntries[ei]
							eid := ef.ID
							if eid == "" {
								eid = fmt.Sprintf("new-%d", ei)
							}
							entry := ui.Column(c.Key("dc-entry-"+strconv.Itoa(ei))).FillWidth().Gap(10).Padding(12, 14).Background(p.Inset).Border(1, p.Border).Radius(10)
							entry.Children(func() {
								// 条目头：启用状态 + 产物路径 + 浏览/删除
								ui.Row(c.Key("dc-entry-head-" + strconv.Itoa(ei))).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
									ui.Text(c.Key("dc-entry-no-"+strconv.Itoa(ei)), fmt.Sprintf("#%d", ei+1)).FontSize(12).TextColor(p.TextMuted).Shrink(0)
									ui.Checkbox(c.Key("dc-entry-en-"+strconv.Itoa(ei)), &ef.Enabled, "启用")
									ui.TextInput(c.Key("dc-entry-art-"+strconv.Itoa(ei)), &ef.Artifact).Placeholder("产物路径或 glob，如 monitor-manager/target/*.jar").Grow(1).Font("monospace").FontSize(12.5)
									if appBtn(c, p, "dc-entry-browse-"+strconv.Itoa(ei), "浏览", btnOpts{kind: btnSecondary, small: true, icon: iconFolder, tip: "从项目文件夹中选择产物文件"}).Clicked() {
										a.browseArtifact(ef, f.ProjectDir)
									}
									if appBtn(c, p, "dc-entry-del-"+strconv.Itoa(ei), "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash, tip: "删除产物"}).Clicked() {
										dropEntryIDs = append(dropEntryIDs, ef.ID)
									}
								})
								// 上传后命令：支持手工填写，也可从命令库下拉选择并填入。
								ui.Row(c.Key("dc-entry-after-row-" + strconv.Itoa(ei))).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
									ui.Text(c.Key("dc-entry-after-l-"+strconv.Itoa(ei)), "命令").FontSize(12).TextColor(p.TextMuted).Width(60).Shrink(0)
									ui.TextInput(c.Key("dc-entry-after-"+strconv.Itoa(ei)), &ef.AfterCmd).Placeholder("可选，上传后在目标主机执行").Grow(1).Font("monospace").FontSize(12.5)
									if len(a.savedCommands) > 0 {
										ui.Select(c.Key("dc-entry-cmd-pick-"+strconv.Itoa(ei)), &ef.CommandPick, a.savedCommands).Width(180)
										if appBtn(c, p, "dc-entry-cmd-apply-"+strconv.Itoa(ei), "填入", btnOpts{kind: btnGhost, small: true, icon: iconChevron, tip: "使用命令库选中的命令"}).Clicked() {
											ef.AfterCmd = ef.CommandPick
										}
									}
									if appBtn(c, p, "dc-entry-cmd-save-"+strconv.Itoa(ei), "存入库", btnOpts{kind: btnGhost, small: true, icon: iconSave, tip: "保存当前命令到命令库"}).Clicked() {
										a.saveCurrentCommand(ef.AfterCmd)
									}
								})

								// 目标主机：标题 + 展开多选面板的入口
								avail := entryAvailableHosts(hosts, ef.Targets)
								open := ef.pickerOpen
								ui.Row(c.Key("dc-targets-head-" + strconv.Itoa(ei))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c.Key("dc-targets-title-"+strconv.Itoa(ei)), fmt.Sprintf("目标主机 · %d", len(ef.Targets))).FontSize(12).TextColor(p.TextSecondary).FontWeight(600).Shrink(0)
									ui.Box(c.Key("dc-targets-sp-" + strconv.Itoa(ei))).Grow(1)
									if len(hosts) == 0 {
										ui.Text(c.Key("dc-targets-no-host-"+strconv.Itoa(ei)), "暂无主机，请到主机管理新增").FontSize(11.5).TextColor(p.TextMuted)
									} else if len(avail) == 0 {
										ui.Text(c.Key("dc-add-target-none-"+strconv.Itoa(ei)), "所有主机已添加").FontSize(11.5).TextColor(p.TextMuted)
									} else {
										toggleLabel, toggleIcon := "＋ 添加主机", iconPlus
										if open {
											toggleLabel, toggleIcon = "收起面板", iconWinMin
										}
										if appBtn(c, p, "dc-picker-toggle-"+eid, toggleLabel, btnOpts{kind: btnSecondary, small: true, icon: toggleIcon, tip: "勾选一台或多台主机加入目标"}).Clicked() {
											ef.pickerOpen = !open
										}
									}
								})

								// 已添加的目标主机：可直接切换主机（保留远程目录）+ 移除
								if len(ef.Targets) == 0 {
									ui.Text(c.Key("dc-targets-empty-"+strconv.Itoa(ei)), "尚未添加目标主机，点击右上角「添加主机」选择。").FontSize(11.5).TextColor(p.TextMuted)
								}
								for tj := range ef.Targets {
									tj := tj
									tg := &ef.Targets[tj]
									ui.Row(c.Key("dc-tg-"+strconv.Itoa(ei)+"-"+strconv.Itoa(tj))).FillWidth().AlignItems(ui.Center).Gap(10).Padding(2, 0).Children(func() {
										options, labelToID, currentLabel := targetHostSelectOptions(hosts, ef.Targets, tj)
										pick := currentLabel
										ui.Select(c.Key("dc-tg-host-"+strconv.Itoa(ei)+"-"+strconv.Itoa(tj)), &pick, options).Width(230).
											Tooltip("切换目标主机，已填写的远程目录会保留")
										if newID, ok := labelToID[pick]; ok && newID != "" && newID != tg.HostID {
											tg.HostID = newID
										}
										ui.TextInput(c.Key("dc-tg-dir-"+strconv.Itoa(ei)+"-"+strconv.Itoa(tj)), &tg.RemoteDir).Placeholder("远程目录（留空用默认：" + cfg.RemotePath + "）").Grow(1).Font("monospace").FontSize(12.5)
										if appBtn(c, p, "dc-tg-del-"+strconv.Itoa(ei)+"-"+strconv.Itoa(tj), "移除", btnOpts{kind: btnGhost, small: true, icon: iconTrash, tip: "移除目标主机"}).Clicked() {
											if dropTargetHosts[ef.ID] == nil {
												dropTargetHosts[ef.ID] = map[string]bool{}
											}
											dropTargetHosts[ef.ID][tg.HostID] = true
										}
									})
								}

								// 多选面板：搜索 + 卡片勾选 + 批量添加
								if open {
									if ef.pickerSel == nil {
										ef.pickerSel = map[string]bool{}
									}
									sel := ef.pickerSel
									filtered := filterHosts(avail, ef.pickerFilter)
									checked := 0
									for _, h := range filtered {
										if sel[h.ID] {
											checked++
										}
									}
									panel := ui.Column(c.Key("dc-picker-panel-"+eid)).FillWidth().Gap(10).Padding(10, 12).Background(p.Control).Border(1, p.Border).Radius(8)
									panel.Children(func() {
										// 工具条：搜索 + 已选计数 + 全选 / 清空 + 批量添加
										ui.Row(c.Key("dc-picker-bar-" + eid)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
											ui.TextInput(c.Key("dc-picker-filter-"+eid), &ef.pickerFilter).Placeholder("搜索主机名 / 地址").Grow(1).Padding(7, 10).Radius(8)
											ui.Box(c.Key("dc-picker-sp-" + eid)).Grow(1)
											if checked > 0 {
												ui.Text(c.Key("dc-picker-count-"+eid), fmt.Sprintf("已选 %d 台", checked)).FontSize(12).TextColor(p.TextMuted).Shrink(0)
											}
											if appBtn(c, p, "dc-picker-all-"+eid, "全选", btnOpts{kind: btnGhost, small: true, disabled: len(filtered) == 0}).Clicked() {
												for _, h := range filtered {
													sel[h.ID] = true
												}
											}
											if appBtn(c, p, "dc-picker-clear-"+eid, "清空", btnOpts{kind: btnGhost, small: true, disabled: checked == 0}).Clicked() {
												ef.pickerSel = map[string]bool{}
												sel = ef.pickerSel
											}
											if appBtn(c, p, "dc-picker-add-"+eid, fmt.Sprintf("添加所选 (%d)", checked), btnOpts{kind: btnPrimary, small: true, icon: iconPlus, disabled: checked == 0, tip: "把勾选的主机加入目标"}).Clicked() {
												already := map[string]bool{}
												for _, tg := range ef.Targets {
													already[tg.HostID] = true
												}
												for _, h := range hosts {
													if sel[h.ID] && !already[h.ID] {
														ef.Targets = append(ef.Targets, entryTargetForm{HostID: h.ID})
														already[h.ID] = true
													}
												}
												ef.pickerSel = map[string]bool{}
											}
										})
										if len(filtered) == 0 {
											ui.Text(c.Key("dc-picker-empty-"+eid), "没有匹配的可用主机，可调整搜索关键字。").FontSize(12).TextColor(p.TextMuted)
											return
										}
										// 主机卡片网格：整张卡片可点击切换勾选
										ui.Row(c.Key("dc-picker-chips-" + eid)).FillWidth().Wrap().Gap(8).Children(func() {
											for _, h := range filtered {
												h := h
												active := sel[h.ID]
												card := ui.ButtonBase(c.Key("dc-picker-chip-"+h.ID)).MinWidth(230).Grow(1).Padding(9, 11).Radius(9).Gap(10).AlignItems(ui.Center).Border(1, p.Border)
												if active {
													card.Background(p.AccentSoft).BorderColor(p.AccentBorder)
												} else {
													card.Background(p.Inset)
													if card.Hovered() {
														card.Background(p.ControlHover)
													}
												}
												card.Children(func() {
													// 方形勾选框：选中为强调底 + 对勾，未选中为描边方框
													box := ui.Box(c.Key("dc-picker-box-"+h.ID)).Size(16, 16).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
													if active {
														box.Background(p.Accent)
														box.Children(func() {
															ui.Icon(c, iconCheck).FontSize(11).TextColor(p.AccentText)
														})
													} else {
														box.Border(1.5, p.BorderStrong)
													}
													// 名称 + 地址信息
													col := ui.Column(c.Key("dc-picker-info-" + h.ID)).Grow(1).Gap(2)
													col.Children(func() {
														ui.Row(c.Key("dc-picker-name-row-" + h.ID)).AlignItems(ui.Center).Gap(6).Children(func() {
															nameColor := p.Text
															if active {
																nameColor = p.AccentTextSoft
															}
															ui.Text(c.Key("dc-picker-name-"+h.ID), hostDisplayName(h)).FontSize(13).FontWeight(600).TextColor(nameColor).SingleLine().MaxWidth(180)
															if h.Tag != "" {
																chip(c, "dc-picker-tag-"+h.ID, h.Tag, p.AccentTextSoft, p.AccentSoft, false)
															}
														})
														ui.Text(c.Key("dc-picker-addr-"+h.ID), hostAddrLine(h)).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
													})
												})
												if card.Clicked() {
													sel[h.ID] = !sel[h.ID]
												}
											}
										})
									})
								}
							})
						}
						addEntryRow := ui.Row(c.Key("dc-add-entry-row")).FillWidth().Justify(ui.Start)
						addEntryRow.Children(func() {
							if appBtn(c, p, "dc-add-entry", "新增产物", btnOpts{kind: btnSecondary, small: true, icon: iconPlus}).Clicked() {
								a.detail.editEntries = append(a.detail.editEntries, entryForm{ID: uuid.NewString(), Enabled: true, CommandPick: commandPick("", a.savedCommands)})
							}
						})
						ui.Text(c.Key("dc-targets-hint"), "保存配置后生效；执行动作时还可勾选本次操作的目标。").FontSize(11.5).TextColor(p.TextMuted)
					})
				})

				// ===== 高级设置（折叠：Git 拉取与分支 / 插件步骤） =====
				advanced := p.card(ui.Column(c.Key("dc-advanced"))).FillWidth().Padding(12, 16)
				advanced.Children(func() {
					ui.Collapsible(c.Key("dc-advanced-collapsible"), "高级设置：Git 拉取与分支 / 插件步骤", &a.detail.advOpen, func() {
						ui.Column(c.Key("dc-advanced-body")).FillWidth().Gap(12).Padding(6, 0, 0, 0).Children(func() {
							a.detailGitSection(c, t, p)
							a.detailPluginStepsCard(c, p)
						})
					})
				})

				// 应用待删除：先过滤条目，再按条目过滤目标主机
				a.applyEntryDrops(dropEntryIDs, dropTargetHosts)
			})
		})

		// ===== 底部浮动保存条：仅在存在未保存修改时出现 =====
		if dirty {
			bar := ui.Row(c.Key("dc-save-bar")).FillWidth().AlignItems(ui.Center).Gap(10).Padding(10, 14).Radius(10).
				Background(p.Surface).Border(1, p.Border).Shadow(0, 4, 14, 0, p.Shadow)
			bar.Children(func() {
				ui.Box(c.Key("dc-save-dot")).Size(6, 6).Radius(3).Background(p.Accent)
				ui.Text(c.Key("dc-save-text"), "有未保存的修改").FontSize(12.5).TextColor(p.Text).Grow(1)
				if appBtn(c, p, "dc-discard", "放弃", btnOpts{kind: btnGhost, small: true}).Clicked() {
					a.discardDetailChanges()
				}
				if appBtn(c, p, "dc-save", "保存配置", btnOpts{kind: btnPrimary, small: true, icon: iconSave}).Clicked() {
					a.saveDetailConfig()
				}
			})
		}
	})
}

// ---------- “历史”页签 ----------

// triggerLabel 运行触发来源的中文标签。
func triggerLabel(trigger string) string {
	switch trigger {
	case "manual":
		return "手动"
	case "schedule":
		return "定时"
	case "build":
		return "打包"
	case "restart":
		return "重启"
	case "upload":
		return "上传"
	default:
		if trigger == "" {
			return "未知"
		}
		return trigger
	}
}

// runHostSummary 运行记录 summary 字段里的单台主机结果（与 pipeline.summarizeJSON 的序列化结构一致）。
type runHostSummary struct {
	HostName string `json:"host_name"`
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
}

// parseRunSummary 解析 summary JSON；空数组、空串或解析失败时返回 nil。
func parseRunSummary(s string) []runHostSummary {
	s = strings.TrimSpace(s)
	if s == "" || s == "[]" {
		return nil
	}
	var out []runHostSummary
	if json.Unmarshal([]byte(s), &out) != nil {
		return nil
	}
	return out
}

// runDurationText 计算起止时间之间的耗时；未结束显示“进行中”，无法解析返回空串。
func runDurationText(start, finish string) string {
	if finish == "" {
		return "进行中"
	}
	const layout = "2006-01-02 15:04:05"
	st, err1 := time.ParseInLocation(layout, start, time.Local)
	ft, err2 := time.ParseInLocation(layout, finish, time.Local)
	if err1 != nil || err2 != nil {
		return ""
	}
	d := ft.Sub(st)
	if d < 0 {
		return ""
	}
	if d < time.Second {
		return "<1 秒"
	}
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分 %02d 秒", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d 小时 %02d 分", int(d.Hours()), int(d.Minutes())%60)
}

// detailHistoryTab “历史”页签：该配置的运行记录，可在当前页签内联查看日志或删除记录。
func (a *App) detailHistoryTab(c *ui.Context, t *ui.Theme, p appPalette) {
	cfg := a.detail.cfg
	// 过滤出当前配置的运行记录（保持 started_at 倒序）
	var runs []model.DeployRun
	for _, r := range a.detail.runs {
		if r.ConfigID == cfg.ID {
			runs = append(runs, r)
		}
	}
	// 选中的历史运行若已被删除/切换配置则自动收起日志面板
	if a.detail.histRunID != "" {
		found := false
		for _, r := range runs {
			if r.ID == a.detail.histRunID {
				found = true
				break
			}
		}
		if !found {
			a.detail.histRunID = ""
		}
	}

	ui.Column(c.Key("detail-history")).Grow(1).FillWidth().Gap(12).Children(func() {
		ui.Row(c.Key("hist-head")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("hist-title"), "运行历史").FontSize(14.5).Bold().TextColor(p.Text)
			chip(c, "hist-count", strconv.Itoa(len(runs))+" 条", p.TextSecondary, p.NeutralSoft, false)
			ui.Box(c.Key("hist-head-sp")).Grow(1)
			if a.detail.histRunID == "" {
				ui.Text(c.Key("hist-head-tip"), "点击「查看日志」在当前页签内展开").FontSize(11.5).TextColor(p.TextMuted)
			}
		})

		if len(runs) == 0 {
			emptyState(c, p, "hist-empty", iconRefresh, "暂无运行历史", "点击顶部「部署」开始第一次部署。")
			return
		}

		// 统计区：只保留近 14 天部署情况
		a.detailFreqChart(c, p, runs)

		a.runList.FollowEnd = false
		runList := ui.List(c.Key("run-list"), &a.runList, len(runs), func(i int) {
			r := runs[i]
			hosts := parseRunSummary(r.Summary)
			duration := runDurationText(r.StartedAt, r.FinishedAt)
			selected := a.detail.histRunID == r.ID
			runStatus := a.runDisplayStatus(r.ConfigID, r.ID, r.Status)
			// 外层包裹容器用于在虚拟列表项之间留出间距
			wrap := ui.Column(c.Key("run-wrap-"+r.ID)).FillWidth().Padding(0, 0, 8, 0)
			wrap.Children(func() {
				card := p.cardInteractive(ui.Column(c.Key("run-"+r.ID))).FillWidth().Gap(8).Padding(12, 14)
				if selected {
					card.BorderColor(p.AccentBorder).Background(p.AccentSoft)
				}
				card.Children(func() {
					// 第一行：状态 · 触发 · 编号 · 耗时 · 操作
					ui.Row(c.Key("run-top-" + r.ID)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						a.statusBadge(c, "run-badge-"+r.ID, runStatus, "")
						chip(c, "run-trig-"+r.ID, triggerLabel(r.Trigger), p.TextSecondary, p.NeutralSoft, false)
						ui.Text(c.Key("run-id-"+r.ID), shortID(r.ID)).Font("monospace").FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						ui.Box(c.Key("run-id-sp-" + r.ID)).Grow(1)
						if duration != "" {
							ui.Text(c.Key("run-dur-"+r.ID), duration).FontSize(12).TextColor(p.TextSecondary).SingleLine()
						}
						viewLabel := "查看日志"
						if selected {
							viewLabel = "收起日志"
						}
						if appBtn(c, p, "run-view-"+r.ID, viewLabel, btnOpts{kind: btnSecondary, small: true}).Clicked() {
							if selected {
								a.detail.histRunID = ""
							} else {
								a.logMu.Lock()
								if len(a.logs[r.ID]) == 0 {
									// 之前可能被清屏/尚未落盘：允许从日志文件重新读取
									delete(a.logLoaded, r.ID)
								}
								a.logMu.Unlock()
								a.loadRunLog(r.ID)
								a.detail.histRunID = r.ID
								a.detail.histLogList.ScrollToEnd()
							}
						}
						if appBtn(c, p, "run-del-"+r.ID, "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash}).Clicked() {
							if err := a.store.DeleteRun(r.ID); err != nil {
								a.toast("删除运行记录失败: "+err.Error(), false)
							} else {
								if a.detail.runID == r.ID {
									a.detail.runID = ""
								}
								if a.detail.histRunID == r.ID {
									a.detail.histRunID = ""
								}
								a.refreshDetailData()
								a.reloadSnapshots()
								a.toast("运行记录已删除", true)
							}
						}
					})
					// 第二行：起止时间 + 主机结果
					ui.Row(c.Key("run-sub-" + r.ID)).FillWidth().AlignItems(ui.Center).Gap(14).Children(func() {
						ui.Text(c.Key("run-start-"+r.ID), "开始 "+r.StartedAt).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						fin := r.FinishedAt
						if fin == "" {
							fin = "—"
						}
						ui.Text(c.Key("run-end-"+r.ID), "结束 "+fin).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						if len(hosts) > 0 {
							hostRow := ui.Row(c.Key("run-hosts-" + r.ID)).Grow(1).Wrap().Gap(6).AlignItems(ui.Center)
							hostRow.Children(func() {
								for _, hs := range hosts {
									dot := p.SuccessText
									if !hs.OK {
										dot = p.DangerText
									}
									hc := ui.Row(c.Key("run-host-"+r.ID+"-"+hs.HostName)).Padding(2, 8).Radius(999).Background(p.NeutralSoft).Gap(5).AlignItems(ui.Center)
									hc.Children(func() {
										ui.Box(c.Key("run-host-dot-"+r.ID+"-"+hs.HostName)).Size(6, 6).Radius(3).Background(dot)
										ui.Text(c.Key("run-host-name-"+r.ID+"-"+hs.HostName), hs.HostName).FontSize(11).TextColor(p.TextSecondary).SingleLine().Tooltip(hs.Message)
									})
								}
							})
						} else if r.Status == "running" {
							localText := "执行中…"
							if runStatus == "queued" {
								localText = "排队等待执行…"
							}
							ui.Text(c.Key("run-local-"+r.ID), localText).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						} else {
							ui.Text(c.Key("run-local-"+r.ID), "本地构建，无目标主机").FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						}
					})
					// 第三行：Git 分支与短提交（仅在启用 Git 同步时展示）
					if gitLine := gitSummaryLine(r); gitLine != "" {
						ui.Row(c.Key("run-git-" + r.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							chip(c, "run-git-chip-"+r.ID, "Git", p.AccentTextSoft, p.AccentSoft, false)
							ui.Text(c.Key("run-git-text-"+r.ID), gitLine).FontSize(11.5).Font("monospace").TextColor(p.TextSecondary).Grow(1).SingleLine().Tooltip(gitLine)
						})
					}
				})
			})
		})
		if a.detail.histRunID != "" {
			// 展开日志时列表固定为可滚动的紧凑高度，日志面板紧跟其下，保持同一页签内上下文
			runList = runList.Height(200).Shrink(0)
		} else {
			runList = runList.Grow(1)
		}
		runList.FillWidth()

		if a.detail.histRunID != "" {
			status := "success"
			for _, r := range runs {
				if r.ID == a.detail.histRunID {
					status = a.runDisplayStatus(r.ConfigID, r.ID, r.Status)
					break
				}
			}
			a.detailHistoryLogPanel(c, t, p, a.detail.histRunID, status)
		}
	})
}

// detailHistoryLogPanel 「历史」页签内联日志面板：展示所选运行记录的部署日志，支持滚动与实时追加。
func (a *App) detailHistoryLogPanel(c *ui.Context, t *ui.Theme, p appPalette, runID, status string) {
	panel := ui.Column(c.Key("hist-log-panel")).FillWidth().Grow(1).Gap(8).Padding(12, 14).Background(p.Surface).Border(1, p.Border).Radius(12)
	panel.Children(func() {
		ui.Row(c.Key("hist-log-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, iconTerminal).FontSize(14).TextColor(p.AccentTextSoft).Shrink(0)
			ui.Text(c.Key("hist-log-title"), "运行日志").FontSize(13).Bold().TextColor(p.Text)
			ui.Text(c.Key("hist-log-runid"), "run "+shortID(runID)).Font("monospace").FontSize(11.5).TextColor(p.TextMuted)
			a.statusBadge(c, "hist-log-badge-"+runID, status, "")
			ui.Box(c.Key("hist-log-sp")).Grow(1)
			if appBtn(c, p, "hist-log-close", "收起", btnOpts{kind: btnGhost, small: true, tip: "收起当前历史运行日志"}).Clicked() {
				a.detail.histRunID = ""
			}
		})

		a.logMu.Lock()
		lines := append([]logLine(nil), a.logs[runID]...)
		a.logMu.Unlock()
		if len(lines) == 0 {
			empty := p.inset(ui.Row(c.Key("hist-log-empty"))).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center)
			empty.Children(func() {
				ui.Text(c.Key("hist-log-empty-text"), "该次运行暂无日志输出").FontSize(12.5).TextColor(p.TextMuted)
			})
			return
		}
		a.detail.histLogList.FollowEnd = status == "running"
		p.inset(ui.List(c.Key("hist-log-list"), &a.detail.histLogList, len(lines), func(i int) {
			l := lines[i]
			col := levelColor(t, l.Level)
			ui.Row(c.Key("hl-"+strconv.Itoa(i))).Padding(1, 8).FillWidth().Children(func() {
				ui.Text(c.Key("hl-text-"+strconv.Itoa(i)), l.Text).FontSize(12).Font("monospace").TextColor(col).FillWidth()
			})
		})).Grow(1).FillWidth().Background(p.Inset).Border(1, p.Border).Radius(10).Padding(8, 6)
	})
}

// ---------- 「自动化」页签中的定时任务区 ----------

// cronWeekdayLabels 每周预设的星期选项（下标即 cron 周字段 0=周日）。
var cronWeekdayLabels = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// detailSchedulesContent 定时任务区：预设（每天/每周/每小时/自定义）+ 已有一行一条。
// 每次修改后都会发送 ReloadSchedulesCmd 让后台调度器重建任务表。
func (a *App) detailSchedulesContent(c *ui.Context, t *ui.Theme, p appPalette) {
	cfg := a.detail.cfg
	if a.detail.newCronTime == "" {
		a.detail.newCronTime = "03:00"
	}

	ui.Column(c.Key("detail-sched-col")).FillWidth().Gap(12).Children(func() {
		// ---- 新增表单卡片 ----
		addCard := p.card(ui.Column(c.Key("sched-add-card"))).FillWidth().Gap(12).Padding(16, 18)
		addCard.Children(func() {
			sectionTitle(c, p, "sched-add-head", "定时任务", "", iconPlus)
			ui.Row(c.Key("sched-add-row")).AlignItems(ui.Center).Gap(12).Wrap().Children(func() {
				presets := []string{"每天", "每周", "每小时", "自定义"}
				for i, label := range presets {
					i, label := i, label
					active := a.detail.newCronPreset == i
					btn := ui.ButtonBase(c.Key("sched-preset-"+strconv.Itoa(i))).Padding(5, 12).Radius(8).
						Border(1, p.Border).Background(p.Control).TextColor(p.TextSecondary).FontSize(12.5)
					if active {
						btn.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft).FontWeight(600)
					} else if btn.Hovered() {
						btn.Background(p.ControlHover)
					}
					btn.Children(func() { ui.Text(c, label).FontSize(12.5).SingleLine() })
					if btn.Clicked() {
						a.detail.newCronPreset = i
					}
				}
				switch a.detail.newCronPreset {
				case 0, 1:
					ui.TextInput(c.Key("sched-time"), &a.detail.newCronTime).Placeholder("HH:MM").Width(100).Padding(7, 10).Radius(8)
					ui.Text(c.Key("sched-time-hint"), "时间（24 小时制）").FontSize(11.5).TextColor(p.TextMuted)
					if a.detail.newCronPreset == 1 {
						cur := cronWeekdayLabel(a.detail.newCronWeekday)
						next := cur
						ui.Select(c.Key("sched-weekday"), &next, cronWeekdayLabels).Width(110)
						if next != cur {
							for i, l := range cronWeekdayLabels {
								if l == next {
									a.detail.newCronWeekday = i
									break
								}
							}
						}
					}
				case 2:
					ui.TextInput(c.Key("sched-time"), &a.detail.newCronTime).Placeholder("HH:MM，取分钟").Width(140).Padding(7, 10).Radius(8)
					ui.Text(c.Key("sched-time-hint"), "每小时的第几分执行").FontSize(11.5).TextColor(p.TextMuted)
				default:
					ui.TextInput(c.Key("sched-cron"), &a.detail.newCron).Placeholder("0 0 3 * * *").Width(240).Font("monospace").Padding(7, 10).Radius(8)
					ui.Text(c.Key("sched-cron-hint"), "6 段：秒 分 时 日 月 周").FontSize(11.5).TextColor(p.TextMuted)
				}
				ui.Checkbox(c.Key("sched-enabled"), &a.detail.newSchedEnabled, "启用")
				ui.Box(c.Key("sched-add-sp")).Grow(1)
				if appBtn(c, p, "sched-add-btn", "添加定时任务", btnOpts{kind: btnPrimary, small: true, icon: iconPlus}).Clicked() {
					a.addSchedule()
				}
			})
			if preview, err := a.detailNewCron(); err == nil && preview != "" {
				ui.Text(c.Key("sched-preview"), "将添加："+cronToHuman(preview)+"  （"+preview+"）").FontSize(11.5).TextColor(p.TextMuted)
			}
		})

		// ---- 已有任务列表（一行一条） ----
		count := 0
		for _, sch := range a.detail.schedules {
			if sch.ConfigID != cfg.ID {
				continue
			}
			count++
			sch := sch // 拷贝一份供闭包使用
			last := sch.LastRunAt
			if last == "" {
				last = "从未执行"
			}
			row := p.cardInteractive(ui.Row(c.Key("sched-"+sch.ID))).FillWidth().Padding(10, 14).Gap(12).AlignItems(ui.Center)
			row.Children(func() {
				ui.Text(c.Key("sched-human-"+sch.ID), cronToHuman(sch.Cron)).FontSize(13).FontWeight(600).TextColor(p.Text).Shrink(0)
				ui.Text(c.Key("sched-cron-"+sch.ID), sch.Cron).Font("monospace").FontSize(11.5).TextColor(p.TextMuted).Shrink(0).Tooltip("Cron 表达式")
				if sch.Enabled {
					statusIndicator(c, p, "sched-st-"+sch.ID, "success", "启用")
				} else {
					statusIndicator(c, p, "sched-st-"+sch.ID, "", "已停用")
				}
				ui.Text(c.Key("sched-last-"+sch.ID), "上次执行: "+last).FontSize(12).TextColor(p.TextMuted).Grow(1).SingleLine()
				// 启停切换
				toggleLabel := "停用"
				if !sch.Enabled {
					toggleLabel = "启用"
				}
				if appBtn(c, p, "sched-toggle-"+sch.ID, toggleLabel, btnOpts{kind: btnSecondary, small: true}).Clicked() {
					a.toggleSchedule(sch)
				}
				if appBtn(c, p, "sched-del-"+sch.ID, "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash}).Clicked() {
					a.deleteSchedule(sch)
				}
			})
		}
		if count == 0 {
			ui.Text(c.Key("sched-empty"), "该配置还没有定时任务，可在上方添加第一条。").FontSize(12.5).TextColor(p.TextMuted).Padding(4, 2)
		}
	})
}

func cronWeekdayLabel(i int) string {
	if i < 0 || i >= len(cronWeekdayLabels) {
		return cronWeekdayLabels[0]
	}
	return cronWeekdayLabels[i]
}

// detailNewCron 按当前新增表单（预设或自定义）生成 Cron 表达式；自定义时返回用户输入。
func (a *App) detailNewCron() (string, error) {
	switch a.detail.newCronPreset {
	case 0, 1, 2:
		raw := strings.TrimSpace(a.detail.newCronTime)
		parts := strings.Split(raw, ":")
		if len(parts) != 2 {
			return "", fmt.Errorf("时间格式需为 HH:MM")
		}
		h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return "", fmt.Errorf("时间格式需为 HH:MM（00:00–23:59）")
		}
		switch a.detail.newCronPreset {
		case 0:
			return fmt.Sprintf("0 %d %d * * *", m, h), nil
		case 1:
			return fmt.Sprintf("0 %d %d * * %d", m, h, a.detail.newCronWeekday), nil
		default:
			return fmt.Sprintf("0 %d * * * *", m), nil
		}
	default:
		return strings.TrimSpace(a.detail.newCron), nil
	}
}

// cronToHuman 把常见 6 段 Cron 翻译为「每天 03:00」「每周一 09:30」「每小时第 15 分」等可读文案；无法识别时原样返回。
func cronToHuman(expr string) string {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 6 {
		return strings.TrimSpace(expr)
	}
	sec, min, hour, dom, mon, dow := fields[0], fields[1], fields[2], fields[3], fields[4], fields[5]
	if !(sec == "0" || sec == "*") || mon != "*" {
		return strings.TrimSpace(expr)
	}
	m, errM := strconv.Atoi(min)
	if errM != nil || m < 0 || m > 59 {
		return strings.TrimSpace(expr)
	}
	if hour == "*" && dom == "*" && dow == "*" {
		if m == 0 {
			return "每小时整点"
		}
		return fmt.Sprintf("每小时第 %d 分", m)
	}
	h, errH := strconv.Atoi(hour)
	if errH != nil || h < 0 || h > 23 || dom != "*" {
		return strings.TrimSpace(expr)
	}
	if dow == "*" {
		return fmt.Sprintf("每天 %02d:%02d", h, m)
	}
	wd, errW := strconv.Atoi(dow)
	if errW != nil || wd < 0 || wd > 7 {
		return strings.TrimSpace(expr)
	}
	if wd == 7 {
		wd = 0
	}
	return fmt.Sprintf("每%s %02d:%02d", cronWeekdayLabel(wd), h, m)
}

// addSchedule 校验并新增一条定时任务。
func (a *App) addSchedule() {
	if a.writeBlocked() {
		return
	}
	cronExpr, cerr := a.detailNewCron()
	if cerr != nil {
		a.toast(cerr.Error(), false)
		return
	}
	if cronExpr == "" {
		a.toast("请填写 Cron 表达式", false)
		return
	}
	// 用与调度器相同的解析规则做一次本地校验（6 段：秒 分 时 日 月 周）
	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	if _, err := parser.Parse(cronExpr); err != nil {
		a.toast("Cron 表达式无效: "+err.Error(), false)
		return
	}
	cfg := a.detail.cfg
	sch := &model.Schedule{
		ID:         uuid.NewString(),
		ConfigID:   cfg.ID,
		ConfigName: cfg.Name,
		Cron:       cronExpr,
		Enabled:    a.detail.newSchedEnabled,
	}
	if err := a.store.UpsertSchedule(sch); err != nil {
		a.toast("保存定时任务失败: "+err.Error(), false)
		return
	}
	a.detail.newCron = ""
	a.send(&events.ReloadSchedulesCmd{})
	a.refreshDetailData()
	a.toast("定时任务已添加", true)
}

// toggleSchedule 切换定时任务的启用/停用状态。
func (a *App) toggleSchedule(sch model.Schedule) {
	if a.writeBlocked() {
		return
	}
	sch.Enabled = !sch.Enabled
	if err := a.store.UpsertSchedule(&sch); err != nil {
		a.toast("更新定时任务失败: "+err.Error(), false)
		return
	}
	a.send(&events.ReloadSchedulesCmd{})
	a.refreshDetailData()
	if sch.Enabled {
		a.toast("定时任务已启用", true)
	} else {
		a.toast("定时任务已停用", true)
	}
}

// deleteSchedule 删除定时任务。
func (a *App) deleteSchedule(sch model.Schedule) {
	if a.writeBlocked() {
		return
	}
	if err := a.store.DeleteSchedule(sch.ID); err != nil {
		a.toast("删除定时任务失败: "+err.Error(), false)
		return
	}
	a.send(&events.ReloadSchedulesCmd{})
	a.refreshDetailData()
	a.toast("定时任务已删除", true)
}
