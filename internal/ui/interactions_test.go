package ui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
)

// newInteractionApp 构造一个带少量示例数据的最小 App，用于交互回归测试。
func newInteractionApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	for _, name := range []string{"alpha", "beta", "gamma"} {
		if err := db.UpsertConfig(&model.DeployConfig{ID: "cfg-" + name, Name: name, ProjectDir: `D:\code\` + name, BuildGoal: "clean package", BuildType: "maven"}); err != nil {
			t.Fatal(err)
		}
	}
	// alpha 成功，beta 运行中，gamma 未运行
	rid, _ := db.CreateRun("cfg-alpha", "manual")
	_ = db.FinishRun(rid, true, "ok")

	if err := db.UpsertHost(&model.Host{ID: "h1", Name: "web-01", Host: "10.0.0.1", Port: 22, Username: "root", AuthType: "password", Tag: "prod"}); err != nil {
		t.Fatal(err)
	}

	evt := make(chan events.UiEvent, 16)
	pool := ssh.NewPool(filepath.Join(dir, "known_hosts"))
	deps := pipeline.NewDeps(db, pool, evt, dir, filepath.Join(dir, "logs", "runs"))
	app := NewApp(backend.New(deps), db)
	// 丢弃启动时的服务状态查询命令（测试关注后续交互命令）
	select {
	case <-app.be.Cmd:
	default:
	}
	app.activeRun = map[string]string{"cfg-beta": "run-running-1"}
	app.reloadSnapshots()
	return app
}

// TestInteractions 验证重做后的自定义控件（页签轨道、分段控件、筛选胶囊、按钮）点击仍然生效。
func TestInteractions(t *testing.T) {
	app := newInteractionApp(t)
	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(true)
	tt.Frame()

	// 1) 顶部页签轨道：点击「主机管理」应切换 navTab
	if err := tt.Click("主机"); err != nil {
		t.Fatalf("click 主机管理: %v", err)
	}
	tt.Frame()
	if app.navTab != 1 {
		t.Fatalf("navTab=%d, want 1", app.navTab)
	}

	// 2) 点击「部署配置」切回，并点击视图分段控件「列表」
	if err := tt.Click("部署"); err != nil {
		t.Fatalf("click 部署: %v", err)
	}
	tt.Frame()
	if app.navTab != 0 || app.detailOpen {
		t.Fatalf("navTab=%d detailOpen=%v, want 0/false", app.navTab, app.detailOpen)
	}
	if err := tt.Click("列表"); err != nil {
		t.Fatalf("click 列表: %v", err)
	}
	tt.Frame()
	if app.scene != viewModeList {
		t.Fatalf("scene=%q, want list", app.scene)
	}

	// 3) 状态筛选胶囊：点击「成功 1」只保留 alpha
	if err := tt.Click("卡片"); err != nil {
		t.Fatalf("click 卡片: %v", err)
	}
	tt.Frame()
	if err := tt.Click("成功 1"); err != nil {
		t.Fatalf("click 筛选 成功 1: %v", err)
	}
	tt.Frame()
	if app.cfgFilter != "success" {
		t.Fatalf("cfgFilter=%q, want success", app.cfgFilter)
	}
	if !tt.HasText("alpha") || tt.HasText("gamma") {
		t.Fatalf("筛选后应只显示 alpha；当前文本: %v", tt.Texts())
	}
	// 点「全部 3」恢复
	if err := tt.Click("全部 3"); err != nil {
		t.Fatalf("click 全部 3: %v", err)
	}
	tt.Frame()
	if app.cfgFilter != "" {
		t.Fatalf("cfgFilter=%q, want empty", app.cfgFilter)
	}

	// 4) 点击卡片中的配置名称 → 进入详情页
	if err := tt.Click("alpha"); err != nil {
		t.Fatalf("click 配置名称 alpha: %v", err)
	}
	tt.Frame()
	if !app.detailOpen {
		t.Fatalf("detailOpen=false, want true")
	}
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("click 历史: %v", err)
	}
	tt.Frame()
	if app.detail.tab != 3 {
		t.Fatalf("detail.tab=%d, want 3", app.detail.tab)
	}

	// 5) 返回列表 → 主机管理 → 新增主机 → 取消
	if err := tt.Click("返回"); err != nil {
		t.Fatalf("click 返回: %v", err)
	}
	tt.Frame()
	if app.detailOpen {
		t.Fatalf("detailOpen=true, want false")
	}
	tt.Click("主机")
	tt.Frame()
	if err := tt.Click("新增主机"); err != nil {
		t.Fatalf("click 新增主机: %v", err)
	}
	tt.Frame()
	if !app.editingHost {
		t.Fatalf("editingHost=false, want true")
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if app.editingHost {
		t.Fatalf("editingHost=true, want false")
	}

	// 6) 设置页：保存设置后应出现成功 toast（设置页可滚动，测试直接调用保存动作）
	tt.Click("设置")
	tt.Frame()
	if app.navTab != 3 {
		t.Fatalf("navTab=%d, want 2", app.navTab)
	}
	app.saveSettings()
	tt.Frame()
	tt.Frame() // 队列中的 toast 在下一帧 drain 后渲染
	if !tt.HasText("设置已保存") {
		t.Fatalf("保存设置后未出现 toast；文本: %v", tt.Texts())
	}

	// 7) 外观主题：切到浅色立即生效并持久化，再切回跟随系统
	if err := tt.Click("浅色"); err != nil {
		t.Fatalf("click 浅色: %v", err)
	}
	tt.Frame()
	if app.themePref != "light" {
		t.Fatalf("themePref=%q, want light", app.themePref)
	}
	if v, _ := app.store.GetSetting("app_theme"); v != "light" {
		t.Fatalf("app_theme=%q, want light", v)
	}
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatalf("click 跟随系统: %v", err)
	}
	tt.Frame()
	if app.themePref != "system" {
		t.Fatalf("themePref=%q, want system", app.themePref)
	}
}

// TestResultNotification 验证任务结束/失败弹窗：事件触发弹窗、关闭按钮、关闭通知模式。
func TestResultNotification(t *testing.T) {
	app := newInteractionApp(t)
	app.setNotifyMode = "app"

	rid, err := app.store.CreateRun("cfg-alpha", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.store.FinishRun(rid, false, "mvn 构建失败"); err != nil {
		t.Fatal(err)
	}
	app.apply(events.DeployFinished{RunID: rid, OK: false})
	app.drain()

	if !app.modalOpen || app.modalOK {
		t.Fatalf("modalOpen=%v modalOK=%v, want open + failed", app.modalOpen, app.modalOK)
	}
	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()
	if !tt.HasText("任务失败") || !tt.HasText("查看部署过程") {
		t.Fatalf("失败弹窗未显示预期内容；文本: %v", tt.Texts())
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatalf("click 知道了: %v", err)
	}
	tt.Frame()
	if app.modalOpen {
		t.Fatal("点击知道了后弹窗未关闭")
	}

	// 设置页“系统通知”卡片 + 关闭模式不弹窗
	app.setNotifyMode = "off"
	rid2, _ := app.store.CreateRun("cfg-alpha", "manual")
	_ = app.store.FinishRun(rid2, true, "部署成功")
	app.apply(events.DeployFinished{RunID: rid2, OK: true})
	app.drain()
	if app.modalOpen {
		t.Fatal("notify_mode=off 时不应弹出结果弹窗")
	}
	app.navTab = 3
	app.settingsTab = 2 // 系统通知卡片位于「通知」页签
	tt.Frame()
	if !tt.HasText("系统通知") || !tt.HasText("Windows 弹窗") || !tt.HasText("发送测试弹窗") {
		t.Fatalf("设置页缺少系统通知卡片；文本: %v", tt.Texts())
	}
}

// TestLogInteractions 验证日志页：点击日志源整行直接打开、配置面板浏览入口、工具函数。
func TestLogInteractions(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.SaveLogSources("cfg-alpha", []model.LogSource{
		{HostID: "h1", Path: "/var/log/app.log"},
		{HostID: "h1", Path: "/var/log/error.log"},
	}); err != nil {
		t.Fatal(err)
	}
	var cfg *model.DeployConfig
	for i := range app.configs {
		if app.configs[i].ID == "cfg-alpha" {
			cfg = &app.configs[i]
			break
		}
	}
	if cfg == nil {
		t.Fatal("cfg-alpha not found")
	}
	app.openDetail(*cfg)

	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(true)
	tt.Frame()
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	for _, txt := range tt.Texts() {
		if txt == "打开" {
			t.Fatalf("日志选择面板不应再有「打开」按钮；文本: %v", tt.Texts())
		}
	}

	// 展开日志选择面板，点击文件名整行即直接打开
	app.detail.pickerOpen = true
	tt.Frame()
	if !app.detail.pickerOpen {
		t.Fatal("pickerOpen=false, want true")
	}
	if err := tt.Click("app.log"); err != nil {
		t.Fatalf("click app.log: %v", err)
	}
	tt.Frame()
	if len(app.detail.openTails) != 1 || app.detail.openTails[0].Path != "/var/log/app.log" {
		t.Fatalf("openTails=%+v, want /var/log/app.log", app.detail.openTails)
	}
	if app.detail.pickerOpen || app.detail.logView != 1 {
		t.Fatalf("pickerOpen=%v logView=%d, want false/1", app.detail.pickerOpen, app.detail.logView)
	}
	if !tt.HasText("app.log") {
		t.Fatalf("打开后页签应显示 app.log；文本: %v", tt.Texts())
	}

	// 日志配置面板：点击「浏览」展开远程文件浏览器
	if err := tt.Click("日志配置"); err != nil {
		t.Fatalf("click 日志配置: %v", err)
	}
	tt.Frame()
	if !app.detail.logCfgOpen {
		t.Fatal("logCfgOpen=false, want true")
	}
	if err := tt.Click("浏览"); err != nil {
		t.Fatalf("click 浏览: %v", err)
	}
	tt.Frame()
	if !app.detail.browseOpen || app.detail.browseHostID != "h1" {
		t.Fatalf("browseOpen=%v host=%q, want true/h1", app.detail.browseOpen, app.detail.browseHostID)
	}
	if app.detail.browsePath != "/" {
		t.Fatalf("browsePath=%q, want /", app.detail.browsePath)
	}

	// 工具函数
	if got := normalizeRemoteDir("  /opt/app/logs/../logs/ "); got != "/opt/app/logs" {
		t.Fatalf("normalizeRemoteDir=%q", got)
	}
	if got := normalizeRemoteDir(""); got != "/" {
		t.Fatalf("normalizeRemoteDir(empty)=%q", got)
	}
	parts := []ui.SelectedText{
		{Text: "hello world", Start: 6, End: 11},
		{Text: "日志行", Start: 0, End: 2},
	}
	if got := selectedLogString(parts); got != "world\n日志" {
		t.Fatalf("selectedLogString=%q, want world\\n日志", got)
	}
}

// TestHistoryViewLogStaysInHistoryTab 历史页签点击「查看日志」应在当前页签内联展示日志，不跳转到运行页签。
func TestHistoryViewLogStaysInHistoryTab(t *testing.T) {
	app := newInteractionApp(t)
	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-alpha" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 3
	rid := ""
	for _, r := range app.detail.runs {
		if r.ConfigID == "cfg-alpha" {
			rid = r.ID
			break
		}
	}
	if rid == "" {
		t.Fatal("测试前置：cfg-alpha 应有运行记录")
	}
	app.mu.Lock()
	app.logs[rid] = []logLine{{Text: "HISTORY INLINE LOG", Level: events.LevelInfo}}
	app.logLoaded[rid] = true
	app.mu.Unlock()
	beforeRunID := app.detail.runID

	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()
	if err := tt.Click("查看日志"); err != nil {
		t.Fatalf("click 查看日志: %v", err)
	}
	tt.Frame()
	if app.detail.tab != 3 {
		t.Fatalf("点击历史查看日志后 tab=%d，期望仍为历史页签 3", app.detail.tab)
	}
	if app.detail.histRunID != rid {
		t.Fatalf("histRunID=%q，期望 %q", app.detail.histRunID, rid)
	}
	if app.detail.runID != beforeRunID {
		t.Fatalf("历史内联查看日志不应改动运行页签 runID：%q -> %q", beforeRunID, app.detail.runID)
	}
	for _, want := range []string{"运行日志", "HISTORY INLINE LOG", "收起日志"} {
		if !tt.HasText(want) {
			t.Fatalf("历史页内联日志缺少文本 %q；文本: %v", want, tt.Texts())
		}
	}

	// 运行中的历史记录日志应实时追加显示
	app.apply(events.DeployLog{RunID: rid, Line: "HISTORY LIVE APPEND", Level: events.LevelInfo})
	tt.Frame()
	if !tt.HasText("HISTORY LIVE APPEND") {
		t.Fatalf("历史内联日志未实时追加；文本: %v", tt.Texts())
	}

	// 再次点击「收起日志」：留在历史页签，仅收起日志面板
	if err := tt.Click("收起日志"); err != nil {
		t.Fatalf("click 收起日志: %v", err)
	}
	tt.Frame()
	if app.detail.tab != 3 || app.detail.histRunID != "" {
		t.Fatalf("收起日志后 tab=%d histRunID=%q，期望 3/空", app.detail.tab, app.detail.histRunID)
	}
	if tt.HasText("HISTORY INLINE LOG") {
		t.Fatalf("收起后不应再显示内联日志")
	}
}

// TestViewDeployLogSwitchesToActiveRun 用户停留在同配置的历史运行日志上时，点击「部署过程」应立即切到正在运行的任务日志。
func TestViewDeployLogSwitchesToActiveRun(t *testing.T) {
	app := newInteractionApp(t)
	// newInteractionApp 内置 activeRun["cfg-beta"] = "run-running-1"
	active := app.activeRun["cfg-beta"]
	if active == "" {
		t.Fatal("测试前置：cfg-beta 应有正在运行的 run")
	}
	oldRunID, err := app.store.CreateRun("cfg-beta", "manual")
	if err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.logs[active] = []logLine{{Text: "ACTIVE LOG LINE", Level: events.LevelInfo}}
	app.logLoaded[active] = true
	app.logs[oldRunID] = []logLine{{Text: "OLD HISTORY LINE", Level: events.LevelInfo}}
	app.logLoaded[oldRunID] = true
	app.mu.Unlock()

	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.runID = oldRunID // 模拟查看历史运行日志
	app.detail.logView = 0
	tt := ui.NewTester(app.view, 1360, 860)
	tt.Frame()
	if !tt.HasText("OLD HISTORY LINE") {
		t.Fatalf("前置：应显示历史日志；文本: %v", tt.Texts())
	}
	if err := tt.Click("部署过程"); err != nil {
		t.Fatalf("click 部署过程: %v", err)
	}
	tt.Frame()
	if app.detail.runID != active {
		t.Fatalf("runID=%q，期望切换到运行中的 %q", app.detail.runID, active)
	}
	if app.detail.logView != 0 || app.detail.logCfgOpen || app.detail.pickerOpen {
		t.Fatalf("日志视图未复位: logView=%d logCfgOpen=%v pickerOpen=%v", app.detail.logView, app.detail.logCfgOpen, app.detail.pickerOpen)
	}
	if !tt.HasText("ACTIVE LOG LINE") || tt.HasText("OLD HISTORY LINE") {
		t.Fatalf("未立即显示运行中日志；文本: %v", tt.Texts())
	}

	// 无运行中任务时，查看历史日志后点击「部署过程」仍保留当前历史运行
	app.mu.Lock()
	delete(app.activeRun, "cfg-beta")
	app.mu.Unlock()
	app.detail.runID = oldRunID
	app.viewDeployLog()
	if app.detail.runID != oldRunID {
		t.Fatalf("无运行任务时不应丢失历史运行选择：runID=%q，期望 %q", app.detail.runID, oldRunID)
	}
}

// TestDetailHeaderAndLogIsolation 验证详情页头卡的「最新日志/部署过程」跳转与不同配置的部署日志隔离。
func TestDetailHeaderAndLogIsolation(t *testing.T) {
	app := newInteractionApp(t)
	// 只看已落库的运行，清空 activeRun
	app.mu.Lock()
	app.activeRun = map[string]string{}
	app.mu.Unlock()

	runsA, err := app.store.ListRunsByConfig("cfg-alpha", 10)
	if err != nil || len(runsA) == 0 {
		t.Fatalf("alpha runs=%v err=%v", runsA, err)
	}
	ridA := runsA[0].ID
	ridB, err := app.store.CreateRun("cfg-beta", "manual")
	if err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.logs[ridA] = []logLine{{Text: "[10:00:00] ALPHA 部署日志", Level: events.LevelInfo}}
	app.logs[ridB] = []logLine{{Text: "[10:00:01] BETA 部署日志", Level: events.LevelInfo}}
	app.mu.Unlock()

	findCfg := func(id string) model.DeployConfig {
		for _, c := range app.configs {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("config %s not found", id)
		return model.DeployConfig{}
	}

	// alpha 详情：部署过程日志只显示 alpha 自己的行
	app.openDetail(findCfg("cfg-alpha"))
	app.reloadSnapshots()
	if lines := app.rawLogLines(); len(lines) != 1 || lines[0].Text != "[10:00:00] ALPHA 部署日志" {
		t.Fatalf("alpha lines=%+v", lines)
	}

	// 切到 beta：必须切换成 beta 自己的最近运行日志
	if err := app.store.SaveArtifactEntries("cfg-beta", []model.ArtifactEntry{
		{Artifact: "target/beta.jar", Enabled: true, Targets: []model.HostTarget{{Host: model.Host{ID: "h1"}, RemoteDir: "/opt/beta"}}},
	}); err != nil {
		t.Fatal(err)
	}
	app.openDetail(findCfg("cfg-beta"))
	if app.detail.runID != ridB {
		t.Fatalf("beta runID=%q, want %q", app.detail.runID, ridB)
	}
	if lines := app.rawLogLines(); len(lines) != 1 || lines[0].Text != "[10:00:01] BETA 部署日志" {
		t.Fatalf("beta lines=%+v", lines)
	}

	// host result 事件必须按自身 RunID 归位，不能污染正在查看的配置
	app.apply(events.HostResult{RunID: ridA, HostID: "h1", OK: true, Message: "ok"})
	app.mu.Lock()
	betaLen := len(app.logs[ridB])
	alphaLen := len(app.logs[ridA])
	app.mu.Unlock()
	if betaLen != 1 || alphaLen != 2 {
		t.Fatalf("after host result betaLen=%d alphaLen=%d, want 1/2", betaLen, alphaLen)
	}

	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(true)
	tt.Frame()
	if tt.HasText("产物目录") {
		t.Fatalf("头卡不应再出现「产物目录」；文本: %v", tt.Texts())
	}
	// 处于其他页签时，点击「运行」页签应回到部署日志（头卡已移除「部署过程 →」链接）
	app.detail.tab = 1
	app.detail.logCfgOpen = true
	tt.Frame()
	if err := tt.Click("运行"); err != nil {
		t.Fatalf("click 运行: %v", err)
	}
	tt.Frame()
	if app.detail.tab != 0 {
		t.Fatalf("tab=%d, want 0", app.detail.tab)
	}
	// 直接切到「部署过程」：收起日志配置并显示当前 run 的日志
	app.detail.tab = 2
	app.detail.logCfgOpen = true
	tt.Frame()
	app.viewDeployLog()
	tt.Frame()
	if app.detail.tab != 0 || app.detail.logView != 0 || app.detail.logCfgOpen {
		t.Fatalf("tab=%d logView=%d logCfgOpen=%v, want 0/0/false", app.detail.tab, app.detail.logView, app.detail.logCfgOpen)
	}
	if !tt.HasText("[10:00:01] BETA 部署日志") {
		t.Fatalf("部署过程未显示 beta 日志；文本: %v", tt.Texts())
	}

	// 操作栏「上传」：展开内联目标主机面板，确认后发送 UploadOnlyCmd（带勾选目标）
	if err := tt.Click("上传"); err != nil {
		t.Fatalf("click 上传: %v", err)
	}
	tt.Frame()
	if app.detail.targetAction != "upload" || !app.detail.targetPickerOpen {
		t.Fatalf("targetAction=%q targetPickerOpen=%v, want upload/true", app.detail.targetAction, app.detail.targetPickerOpen)
	}
	if !tt.HasText("目标主机") || !tt.HasText("已选 1 / 1") {
		t.Fatalf("未显示内联目标选择面板；文本: %v", tt.Texts())
	}
	if err := tt.Click("确认上传"); err != nil {
		t.Fatalf("click 确认上传: %v", err)
	}
	select {
	case cmd := <-app.be.Cmd:
		up, ok := cmd.(*events.UploadOnlyCmd)
		if !ok {
			t.Fatalf("cmd=%T, want *events.UploadOnlyCmd", cmd)
		}
		if up.ConfigID != "cfg-beta" || len(up.TargetHostIDs) != 1 || up.TargetHostIDs[0] != "h1" {
			t.Fatalf("UploadOnlyCmd=%+v, want cfg-beta targets [h1]", up)
		}
	default:
		t.Fatal("确认上传后未发送命令")
	}
	if app.detail.targetAction != "" || app.detail.targetPickerOpen {
		t.Fatalf("确认后 targetAction=%q targetPickerOpen=%v, want empty/false", app.detail.targetAction, app.detail.targetPickerOpen)
	}

	// 配置详情：可编辑多个产物与多个目标主机并持久化
	app.detail.editEntries = append(app.detail.editEntries, entryForm{
		Artifact: "target/beta2.jar", Enabled: true,
		Targets: []entryTargetForm{{HostID: "h1", RemoteDir: "/opt/beta2"}},
	})
	app.saveDetailConfig()
	saved, err := app.store.EntriesOfConfig("cfg-beta")
	if err != nil || len(saved) != 2 {
		t.Fatalf("saved entries=%+v err=%v, want 2 entries", saved, err)
	}
}

// 回归：删除目标主机 / 删除产物条目时，不能在渲染循环里直接缩容切片，
// 否则后续下标访问会越界导致软件崩溃；应先记录待删项，整帧渲染完再统一过滤。
func TestDetailEntryAndTargetDeletes(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.UpsertHost(&model.Host{ID: "h2", Name: "web-02", Host: "10.0.0.2", Port: 22, Username: "root", AuthType: "password"}); err != nil {
		t.Fatal(err)
	}

	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 1
	app.detail.editEntries = []entryForm{{
		ID: "e1", Artifact: "target/a.jar", Enabled: true,
		Targets: []entryTargetForm{{HostID: "h1", RemoteDir: "/opt/a"}, {HostID: "h2", RemoteDir: "/opt/b"}},
	}}

	// 详情构建区含按配置的 JDK / Language level 字段，使用更高视口避免目标条目按钮落在屏外；
	// 真实界面为可滚动区域，本用例只验证条目/主机删除逻辑。
	tt := ui.NewTester(app.view, 1360, 1280)
	tt.SetDark(true)
	tt.Frame()

	if got := len(app.detail.editEntries[0].Targets); got != 2 {
		t.Fatalf("before targets=%d, want 2", got)
	}

	// 移除第一台目标主机
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(app.detail.editEntries[0].Targets); got != 1 {
		t.Fatalf("after remove target=%d, want 1", got)
	}
	if app.detail.editEntries[0].Targets[0].HostID != "h2" {
		t.Fatalf("remaining host=%s, want h2", app.detail.editEntries[0].Targets[0].HostID)
	}

	// 删除整条产物
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(app.detail.editEntries); got != 0 {
		t.Fatalf("after delete entry=%d, want 0", got)
	}
}

// 回归：日志源与远程日志标签按「主机 + 路径」身份移除，不依赖易变的渲染下标。
func TestLogSourceAndTailCloseIdentity(t *testing.T) {
	app := newInteractionApp(t)

	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-alpha" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.logSources = []model.LogSource{
		{HostID: "h1", Path: "/var/log/a.log"},
		{HostID: "h1", Path: "/var/log/b.log"},
	}
	app.detail.openTails = []detailLogTab{
		{HostID: "h1", Path: "/var/log/a.log"},
		{HostID: "h1", Path: "/var/log/b.log"},
	}

	app.removeLogSource(model.LogSource{HostID: "h1", Path: "/var/log/a.log"})
	if len(app.detail.logSources) != 1 || app.detail.logSources[0].Path != "/var/log/b.log" {
		t.Fatalf("logSources=%+v, want only b.log", app.detail.logSources)
	}

	app.closeTailTab(detailLogTab{HostID: "h1", Path: "/var/log/a.log"})
	if len(app.detail.openTails) != 1 || app.detail.openTails[0].Path != "/var/log/b.log" {
		t.Fatalf("openTails=%+v, want only b.log", app.detail.openTails)
	}
}

// TestHostEditorForm 验证主机详情表单：认证方式切换、标签快选、测试连接的校验/提交/结果内联展示。
func TestHostEditorForm(t *testing.T) {
	app := newInteractionApp(t)
	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(false)
	tt.Frame()

	if err := tt.Click("主机"); err != nil {
		t.Fatalf("click 主机管理: %v", err)
	}
	tt.Frame()
	if err := tt.Click("新增主机"); err != nil {
		t.Fatalf("click 新增主机: %v", err)
	}
	tt.Frame()

	// 1) 默认密码认证：显示密码框，不显示私钥路径
	if !tt.HasText("密码") || tt.HasText("私钥路径") {
		t.Fatalf("密码认证下应只显示密码字段；texts=%v", tt.Texts())
	}
	// 2) 切换到私钥认证：认证凭据区切换为私钥路径 + 私钥口令
	if err := tt.Click("私钥认证"); err != nil {
		t.Fatalf("click 私钥认证: %v", err)
	}
	tt.Frame()
	if app.hf.AuthType != "private_key" {
		t.Fatalf("AuthType=%q, want private_key", app.hf.AuthType)
	}
	if !tt.HasText("私钥路径") || !tt.HasText("私钥口令") {
		t.Fatalf("私钥认证下应显示私钥路径与私钥口令；texts=%v", tt.Texts())
	}
	if err := tt.Click("密码认证"); err != nil {
		t.Fatalf("click 密码认证: %v", err)
	}
	tt.Frame()

	// 3) 标签快选：点已有主机的标签 “prod” 填入，再点一次取消
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click tag prod: %v", err)
	}
	tt.Frame()
	if app.hf.Tag != "prod" {
		t.Fatalf("Tag=%q, want prod", app.hf.Tag)
	}
	if err := tt.Click("prod"); err != nil {
		t.Fatalf("click tag prod again: %v", err)
	}
	tt.Frame()
	if app.hf.Tag != "" {
		t.Fatalf("Tag=%q, want empty after toggle", app.hf.Tag)
	}

	// 4) 测试连接：地址为空时拦截并提示
	if err := tt.Click("测试连接"); err != nil {
		t.Fatalf("click 测试连接: %v", err)
	}
	tt.Frame()
	if app.hfTesting {
		t.Fatal("地址为空时不应发起测试")
	}
	if !tt.HasText("请先填写主机地址") {
		t.Fatalf("缺少校验提示；texts=%v", tt.Texts())
	}

	// 5) 填好表单后测试：应向后端投递 TestHostFormCmd，并进入“测试中”
	app.mu.Lock()
	app.hf.Addr = "10.0.0.9"
	app.hf.Port = "2222"
	app.hf.Username = "deploy"
	app.hf.Password = "secret"
	app.mu.Unlock()
	tt.Frame()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatalf("click 测试连接(有效): %v", err)
	}
	tt.Frame()
	if !app.hfTesting {
		t.Fatal("发起测试后 hfTesting 应为 true")
	}
	select {
	case cmd := <-app.be.Cmd:
		c, ok := cmd.(*events.TestHostFormCmd)
		if !ok {
			t.Fatalf("command=%T, want *events.TestHostFormCmd", cmd)
		}
		if c.Host.Host != "10.0.0.9" || c.Host.Port != 2222 || c.Host.Username != "deploy" || c.Password != "secret" {
			t.Fatalf("command=%+v, want 表单当前值", c)
		}
	default:
		t.Fatal("未收到 TestHostFormCmd")
	}
	if !tt.HasText("正在测试连接") {
		t.Fatalf("测试中应显示状态文案；texts=%v", tt.Texts())
	}

	// 6) 结果事件回传后内联展示“测试通过”；修改地址后旧结果自动过期
	app.apply(events.TestHostFormResult{OK: true, Message: "连接正常 10.0.0.9:2222"})
	tt.Frame()
	if !tt.HasText("测试通过") || !tt.HasText("连接正常") {
		t.Fatalf("应展示测试通过结果；texts=%v", tt.Texts())
	}
	app.mu.Lock()
	app.hf.Addr = "10.0.0.10"
	app.mu.Unlock()
	tt.Frame()
	if tt.HasText("测试通过") {
		t.Fatal("修改表单后旧测试结果应隐藏")
	}
}

// TestHostTagsManage 验证主机表单的标签区：展示全部标签（不截断为 6 个）、可新增标签、
// 每个标签右上角的 × 可删除标签（同时从主机与标签库移除）。
func TestHostTagsManage(t *testing.T) {
	app := newInteractionApp(t)
	for i := 1; i <= 8; i++ {
		tg := "tag" + string(rune('0'+i))
		if err := app.store.UpsertHost(&model.Host{
			ID: "h-" + tg, Name: "node-" + tg, Host: "10.0.1." + string(rune('0'+i)),
			Port: 22, Username: "root", AuthType: "password", Tag: tg,
		}); err != nil {
			t.Fatal(err)
		}
	}
	app.reloadSnapshots()

	tt := ui.NewTester(app.view, 1360, 960)
	tt.SetDark(false)
	tt.Frame()
	if err := tt.Click("主机"); err != nil {
		t.Fatalf("click 主机管理: %v", err)
	}
	tt.Frame()
	if err := tt.Click("新增主机"); err != nil {
		t.Fatalf("click 新增主机: %v", err)
	}
	tt.Frame()

	// 1) 「常用标签」改为「所有标签」，且 8 个主机标签 + prod 全部展示
	if !tt.HasText("所有标签") || tt.HasText("常用标签") {
		t.Fatalf("标签区标题应为「所有标签」；texts=%v", tt.Texts())
	}
	for _, tg := range []string{"prod", "tag1", "tag2", "tag3", "tag4", "tag5", "tag6", "tag7", "tag8"} {
		if !tt.HasText(tg) {
			t.Fatalf("所有标签应包含 %q；texts=%v", tg, tt.Texts())
		}
	}

	// 2) 新增标签：展开输入行 → 输入 staging → 添加：写入标签库并应用到当前表单
	if err := tt.Click("新增标签"); err != nil {
		t.Fatalf("click 新增标签: %v", err)
	}
	tt.Frame()
	if !app.hfTagAddOpen {
		t.Fatal("点击新增标签后应展开输入行")
	}
	app.mu.Lock()
	app.hfNewTag = "staging"
	app.mu.Unlock()
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click 添加: %v", err)
	}
	tt.Frame()
	if app.hf.Tag != "staging" {
		t.Fatalf("新增后 hf.Tag=%q, want staging", app.hf.Tag)
	}
	if app.hfTagAddOpen {
		t.Fatal("添加成功后输入行应收起")
	}
	stored, err := app.store.ListHostTags()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tg := range stored {
		if tg == "staging" {
			found = true
		}
	}
	if !found {
		t.Fatalf("标签库应已持久化 staging；got=%v", stored)
	}
	if !tt.HasText("staging") {
		t.Fatalf("所有标签应展示新增的 staging；texts=%v", tt.Texts())
	}

	// 3) 新增重名标签（大小写不敏感）：不重复入库，直接选中已有写法
	if err := tt.Click("新增标签"); err != nil {
		t.Fatalf("click 新增标签(重复): %v", err)
	}
	tt.Frame()
	app.mu.Lock()
	app.hfNewTag = "PROD"
	app.mu.Unlock()
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click 添加(重复): %v", err)
	}
	tt.Frame()
	if app.hf.Tag != "prod" {
		t.Fatalf("重名标签应选中已有写法 prod；got hf.Tag=%q", app.hf.Tag)
	}
	stored, _ = app.store.ListHostTags()
	for _, tg := range stored {
		if tg == "PROD" {
			t.Fatalf("重名标签不应写入标签库；got=%v", stored)
		}
	}

	// 4) 删除标签：点标签右上角的 ×，从标签库与主机上移除，并清空当前表单引用
	if err := tt.Click("删除标签「staging」"); err != nil {
		t.Fatalf("click 删除标签 staging: %v", err)
	}
	tt.Frame()
	if app.hf.Tag == "staging" {
		t.Fatal("删除当前表单使用的标签后 hf.Tag 应清空")
	}
	stored, _ = app.store.ListHostTags()
	for _, tg := range stored {
		if tg == "staging" {
			t.Fatalf("staging 应从标签库移除；got=%v", stored)
		}
	}
	tt.Frame()
	if _, ok := tt.Find("staging"); ok {
		t.Fatalf("staging 删除后不应再展示为标签；texts=%v", tt.Texts())
	}

	// 删除主机在用的标签 tag1：对应主机 tag 字段被清空
	if err := tt.Click("删除标签「tag1」"); err != nil {
		t.Fatalf("click 删除标签 tag1: %v", err)
	}
	tt.Frame()
	tt.Frame() // 执行 post(reloadSnapshots) 后刷新快照
	hosts, err := app.store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		if h.ID == "h-tag1" && h.Tag != "" {
			t.Fatalf("删除标签后 h-tag1 的 Tag=%q, want empty", h.Tag)
		}
	}
}
