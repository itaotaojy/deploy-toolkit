package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

func TestSplitAllowEntries(t *testing.T) {
	users, chats := splitAllowEntries("feishu", "ou_a\nou_b, oc_group\nou_a")
	if len(users) != 2 || users[0] != "ou_a" || users[1] != "ou_b" {
		t.Errorf("feishu users=%v", users)
	}
	if len(chats) != 1 || chats[0] != "oc_group" {
		t.Errorf("feishu chats=%v", chats)
	}
	users, chats = splitAllowEntries("dingtalk", "staff_1，cid_abc；staff_2")
	if len(users) != 2 || len(chats) != 1 || chats[0] != "cid_abc" {
		t.Errorf("dingtalk users=%v chats=%v", users, chats)
	}
}

func TestRemoteBotDeletedConfigMarker(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.UpsertConfig(&model.DeployConfig{ID: "keep-cfg", Name: "保留配置"}); err != nil {
		t.Fatal(err)
	}
	bot := &model.IMBot{ID: "b-delcfg", Provider: "feishu", Name: "旧机器人", Enabled: true, AllowedUsers: []string{"ou_1"}}
	if err := app.store.SaveIMBot(bot, map[string]string{"app_id": "cli_abc", "app_secret": "sec"}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.SaveIMBotConfigs(bot.ID, []model.IMBotConfig{
		{BotID: bot.ID, ConfigID: "keep-cfg", Alias: "keep", Enabled: true},
		{BotID: bot.ID, ConfigID: "deleted-cfg", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	app.loadRemoteBots()
	fresh, err := app.store.GetIMBot(bot.ID)
	if err != nil || fresh == nil {
		t.Fatalf("GetIMBot: %v", err)
	}
	app.openEditRemoteBot(*fresh)
	var deletedIdx = -1
	for i := range app.remoteBotForm.ConfigRows {
		r := app.remoteBotForm.ConfigRows[i]
		switch r.ConfigID {
		case "deleted-cfg":
			deletedIdx = i
			if !r.Deleted || !r.Selected || r.Name != "" {
				t.Errorf("deleted row = %+v", r)
			}
		case "keep-cfg":
			if r.Deleted || !r.Selected {
				t.Errorf("keep row = %+v", r)
			}
		}
	}
	if deletedIdx < 0 {
		t.Fatalf("编辑表单应保留已删除配置的授权行: %+v", app.remoteBotForm.ConfigRows)
	}
	// 取消勾选已删除配置并保存 -> 授权行被清理
	app.remoteBotForm.ConfigRows[deletedIdx].Selected = false
	app.saveRemoteBotForm(false)
	auths, _ := app.store.ListIMBotConfigs(bot.ID)
	if len(auths) != 1 || auths[0].ConfigID != "keep-cfg" {
		t.Errorf("auths after cleanup = %+v (formOpen=%v errs=%v toast=%q)", auths, app.remoteBotFormOpen, app.remoteBotFormErrs, app.toastText)
	}
}

func TestSaveRemoteBotFormValidationAndPersist(t *testing.T) {
	app := newInteractionApp(t)
	app.remoteBotsLoaded = true
	app.remoteBots = nil
	app.newRemoteBotForm("feishu")
	if len(app.remoteBotForm.ConfigRows) == 0 {
		t.Skip("测试库没有配置，跳过表单保存测试")
	}
	first := app.remoteBotForm.ConfigRows[0].ConfigID

	// 必填缺失 + 白名单为空 + 未选配置
	app.remoteBotForm.Name = ""
	app.saveRemoteBotForm(false)
	for _, key := range []string{"name", "app_id", "secret", "allow", "configs"} {
		if app.remoteBotFormErrs[key] == "" {
			t.Errorf("期望字段错误 %s，实际 errors=%v", key, app.remoteBotFormErrs)
		}
	}
	if app.remoteBotFormOpen == false {
		t.Error("校验失败不应关闭表单")
	}

	// App ID 格式 & 非法别名 & 保留词
	app.remoteBotForm.Name = "发布助手"
	app.remoteBotForm.FeishuAppID = "bad-id"
	app.remoteBotForm.FeishuSecret = "sec"
	app.remoteBotForm.AllowText = "ou_1"
	app.remoteBotForm.ConfigRows[0].Selected = true
	app.remoteBotForm.ConfigRows[0].Alias = "帮助"
	app.saveRemoteBotForm(false)
	if !strings.Contains(app.remoteBotFormErrs["app_id"], "cli_") {
		t.Errorf("App ID 错误 = %q", app.remoteBotFormErrs["app_id"])
	}
	if !strings.Contains(app.remoteBotFormErrs["alias:"+first], "内置指令词") {
		t.Errorf("保留词错误 = %q", app.remoteBotFormErrs["alias:"+first])
	}
	app.remoteBotForm.FeishuAppID = "cli_abc"
	app.remoteBotForm.ConfigRows[0].Alias = "bad alias!"
	app.saveRemoteBotForm(false)
	if !strings.Contains(app.remoteBotFormErrs["alias:"+first], "字母、数字") {
		t.Errorf("非法字符错误 = %q", app.remoteBotFormErrs["alias:"+first])
	}

	// 合法保存（启用）
	app.remoteBotForm.FeishuAppID = "cli_abc"
	app.remoteBotForm.ConfigRows[0].Alias = "cmdb"
	app.remoteBotForm.AllowText = "ou_1\noc_group"
	app.remoteBotForm.Enabled = true
	app.saveRemoteBotForm(false)
	if len(app.remoteBotFormErrs) != 0 {
		t.Fatalf("合法表单不应有错误: %v", app.remoteBotFormErrs)
	}
	if app.remoteBotFormOpen {
		t.Error("保存成功后应关闭表单")
	}
	if app.toastText != "远程打包机器人已保存" || !app.toastOK {
		t.Errorf("toast = %q ok=%v", app.toastText, app.toastOK)
	}
	bots, err := app.store.ListIMBots()
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots=%v err=%v", bots, err)
	}
	b := bots[0]
	if b.Name != "发布助手" || b.Provider != "feishu" || !b.Enabled || b.Status != "connecting" {
		t.Errorf("bot = %+v", b)
	}
	if len(b.AllowedUsers) != 1 || b.AllowedUsers[0] != "ou_1" || len(b.AllowedChats) != 1 || b.AllowedChats[0] != "oc_group" {
		t.Errorf("allowed users=%v chats=%v", b.AllowedUsers, b.AllowedChats)
	}
	if !b.HasSecret() {
		t.Error("加密凭据未保存")
	}
	sec, _ := app.store.GetIMBotSecrets(b.ID)
	if sec["app_id"] != "cli_abc" || sec["app_secret"] != "sec" {
		t.Errorf("secrets = %v", sec)
	}
	auths, _ := app.store.ListIMBotConfigs(b.ID)
	if len(auths) != 1 || auths[0].ConfigID != first || auths[0].Alias != "cmdb" {
		t.Errorf("auths = %+v", auths)
	}
	// 编辑时 Secret 留空保留旧密钥，且不重复凭据
	app.openEditRemoteBot(b)
	if app.remoteBotForm.FeishuSecret != "" || !app.remoteBotForm.HasSavedSecret {
		t.Errorf("编辑表单不应回显密钥: secret=%q hasSaved=%v", app.remoteBotForm.FeishuSecret, app.remoteBotForm.HasSavedSecret)
	}
	if app.remoteBotForm.FeishuAppID != "cli_abc" {
		t.Errorf("编辑表单 App ID = %q", app.remoteBotForm.FeishuAppID)
	}
	app.remoteBotForm.FeishuSecret = ""
	app.saveRemoteBotForm(false)
	sec2, _ := app.store.GetIMBotSecrets(b.ID)
	if sec2["app_secret"] != "sec" {
		t.Errorf("留空 Secret 应保持旧密钥，实际 %v", sec2)
	}
	// 找到发出的 ReloadRemoteBotsCmd
	found := false
	for {
		select {
		case cmd := <-app.be.Cmd:
			if _, ok := cmd.(*events.ReloadRemoteBotsCmd); ok {
				found = true
			}
			continue
		default:
		}
		break
	}
	if !found {
		t.Error("保存后应发送 ReloadRemoteBotsCmd")
	}
}

func TestRemoteBotAllowAllNeedsSecondConfirm(t *testing.T) {
	app := newInteractionApp(t)
	app.remoteBotsLoaded = true
	app.remoteBots = nil
	app.newRemoteBotForm("feishu")
	if len(app.remoteBotForm.ConfigRows) == 0 {
		t.Skip("测试库没有配置")
	}
	f := &app.remoteBotForm
	f.Name = "全员机器人"
	f.FeishuAppID = "cli_x"
	f.FeishuSecret = "sec"
	f.AllowAll = true
	f.AllowText = ""
	f.ConfigRows[0].Selected = true
	app.saveRemoteBotForm(false)
	if !app.remoteBotAllowConfirm {
		t.Fatal("开启允许所有人后首次保存应进入二次确认")
	}
	if bots, _ := app.store.ListIMBots(); len(bots) != 0 {
		t.Fatalf("首次点击不应落库: %+v", bots)
	}
	if !strings.Contains(app.toastText, "再次点击") {
		t.Errorf("toast = %q", app.toastText)
	}
	app.saveRemoteBotForm(false)
	if app.remoteBotFormOpen {
		t.Errorf("二次确认后应保存成功，errors=%v", app.remoteBotFormErrs)
	}
	bots, _ := app.store.ListIMBots()
	if len(bots) != 1 || !bots[0].AllowAll {
		t.Fatalf("bots = %+v", bots)
	}
}

func TestRemoteBotSaveAndTestRequestsReconnect(t *testing.T) {
	app := newInteractionApp(t)
	app.remoteBotsLoaded = true
	app.remoteBots = nil
	app.newRemoteBotForm("feishu")
	if len(app.remoteBotForm.ConfigRows) == 0 {
		t.Skip("测试库没有配置")
	}
	f := &app.remoteBotForm
	f.Name = "测试连接机器人"
	f.FeishuAppID = "cli_save_test"
	f.FeishuSecret = "sec"
	f.AllowText = "ou_1"
	f.ConfigRows[0].Selected = true
	f.Enabled = true
	app.saveRemoteBotForm(true)
	if len(app.remoteBotFormErrs) != 0 {
		t.Fatalf("保存失败: %v", app.remoteBotFormErrs)
	}
	bots, _ := app.store.ListIMBots()
	if len(bots) != 1 {
		t.Fatalf("bots = %+v", bots)
	}
	if !app.remoteBotTesting[bots[0].ID] {
		t.Error("保存并测试应把该机器人标记为测试中")
	}
	found := false
	for {
		select {
		case cmd := <-app.be.Cmd:
			if rc, ok := cmd.(*events.ReloadRemoteBotsCmd); ok && rc.BotID == bots[0].ID && rc.Test && rc.Reconnect {
				found = true
			}
			continue
		default:
		}
		break
	}
	if !found {
		t.Error("保存并测试应发送带 BotID/Test/Reconnect 的 ReloadRemoteBotsCmd")
	}
}

func TestGitSummaryLineAndCurrentRun(t *testing.T) {
	app := newInteractionApp(t)
	if got := gitSummaryLine(model.DeployRun{Branch: "main"}); got != "分支：main" {
		t.Errorf("no commit: %q", got)
	}
	run := model.DeployRun{ID: "r-git", Branch: "release/1.2", CommitSHA: "a1b2c3d4e5f6a7"}
	if got := gitSummaryLine(run); got != "分支：release/1.2 · 提交：a1b2c3d" {
		t.Errorf("summary = %q", got)
	}
	if got := gitSummaryLine(model.DeployRun{}); got != "" {
		t.Errorf("empty summary = %q", got)
	}
	app.detail.runID = "r-git"
	app.detail.runs = []model.DeployRun{run}
	if got := app.currentDetailRunGitSummary(); got != "分支：release/1.2 · 提交：a1b2c3d" {
		t.Errorf("current summary = %q", got)
	}
	app.detail.runID = ""
	if got := app.currentDetailRunGitSummary(); got != "" {
		t.Errorf("no run summary = %q", got)
	}
}

func TestDetailGitFormValidationAndPersist(t *testing.T) {
	app := newInteractionApp(t)
	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 1
	app.detail.editEntries = nil
	f := &app.detail.form
	f.GitEnabled = true
	f.GitRemote = "-bad"
	f.GitBranch = "bad branch"
	f.GitTimeout = "0"
	app.saveDetailConfig()
	if app.detail.gitErrRemote == "" || !strings.Contains(app.detail.gitErrBranch, "分支名不合法") || app.detail.gitErrTimeout == "" {
		t.Fatalf("git errors remote=%q branch=%q timeout=%q", app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout)
	}
	// 非法值不得落库
	for _, c := range mustConfigs(t, app) {
		if c.ID == "cfg-beta" && c.GitEnabled {
			t.Fatal("非法 Git 配置不应保存")
		}
	}
	// 修正后保存成功
	f.GitRemote = "origin"
	f.GitBranch = "release/1.2"
	f.GitAllowBranchOverride = true
	f.GitTimeout = "300"
	app.saveDetailConfig()
	if app.detail.gitErrRemote != "" || app.detail.gitErrBranch != "" || app.detail.gitErrTimeout != "" {
		t.Fatalf("修正后仍有错误: %q %q %q", app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout)
	}
	var saved *model.DeployConfig
	for _, c := range mustConfigs(t, app) {
		if c.ID == "cfg-beta" {
			cc := c
			saved = &cc
		}
	}
	if saved == nil || !saved.GitEnabled || saved.GitRemote != "origin" || saved.GitBranch != "release/1.2" || !saved.GitAllowBranchOverride || saved.GitTimeoutSec != 300 {
		t.Fatalf("saved git config = %+v", saved)
	}
	// 关闭后不校验
	f.GitEnabled = false
	f.GitRemote = "-bad"
	f.GitBranch = "bad branch"
	f.GitTimeout = "0"
	app.saveDetailConfig()
	if app.detail.gitErrRemote != "" || app.detail.gitErrBranch != "" || app.detail.gitErrTimeout != "" {
		t.Fatalf("关闭 Git 时不应校验: %q %q %q", app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout)
	}
}

func mustConfigs(t *testing.T, app *App) []model.DeployConfig {
	t.Helper()
	list, err := app.store.ListConfigs()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestRemoteBotEventsApply(t *testing.T) {
	app := newInteractionApp(t)
	app.remoteBots = []model.IMBot{{ID: "b1", Provider: "feishu", Name: "机器人", Enabled: true, Status: "connecting"}}
	app.remoteBotTesting = map[string]bool{"b1": true}
	app.apply(events.RemoteBotStatus{BotID: "b1", Status: "connected", LastConnectedAt: "2026-12-21 10:20:00"})
	if app.remoteBots[0].Status != "connected" || app.remoteBots[0].LastConnectedAt != "2026-12-21 10:20:00" {
		t.Errorf("status apply = %+v", app.remoteBots[0])
	}
	app.apply(events.RemoteBotTestResult{BotID: "b1", OK: false, Err: "Client Secret 无效"})
	if app.remoteBots[0].Status != "error" || app.remoteBots[0].LastError != "Client Secret 无效" {
		t.Errorf("test fail = %+v", app.remoteBots[0])
	}
	if app.remoteBotTesting["b1"] {
		t.Error("测试结束后应清除 testing 标记")
	}
	if !strings.Contains(app.toastText, "连接失败：Client Secret 无效") {
		t.Errorf("toast = %q", app.toastText)
	}
	app.apply(events.RemoteBotTestResult{BotID: "b1", OK: true})
	if app.remoteBots[0].Status != "connected" || app.remoteBots[0].LastError != "" {
		t.Errorf("test ok = %+v", app.remoteBots[0])
	}
	if app.toastText != "连接成功，机器人已就绪" || !app.toastOK {
		t.Errorf("toast = %q ok=%v", app.toastText, app.toastOK)
	}
}

// TestSettingsTabsAndRemoteBotModalFilter 验证设置页四个子页签切换，以及机器人弹窗内的配置筛选与空匹配提示（Iter 13）。
func TestSettingsTabsAndRemoteBotModalFilter(t *testing.T) {
	app := newInteractionApp(t)
	tt := ui.NewTester(app.view, 1360, 900)
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click 设置: %v", err)
	}
	tt.Frame()
	if app.settingsTab != 0 || !tt.HasText("外观主题") || !tt.HasText("基础设置") {
		t.Fatalf("默认应展示「通用与构建」页签: tab=%d texts=%v", app.settingsTab, tt.Texts())
	}

	if err := tt.Click("通知"); err != nil {
		t.Fatalf("click 通知: %v", err)
	}
	tt.Frame()
	if app.settingsTab != 1 || !tt.HasText("系统通知") || tt.HasText("外观主题") {
		t.Fatalf("应切到「通知」页签且不显示通用卡片: tab=%d", app.settingsTab)
	}

	if err := tt.Click("集成与远程"); err != nil {
		t.Fatalf("click 集成与远程: %v", err)
	}
	tt.Frame()
	if app.settingsTab != 2 || !tt.HasText("远程打包机器人") || !tt.HasText("入站回调") || tt.HasText("外观主题") {
		t.Fatalf("应切到「集成与远程」页签: tab=%d", app.settingsTab)
	}

	if err := tt.Click("服务与维护"); err != nil {
		t.Fatalf("click 服务与维护: %v", err)
	}
	tt.Frame()
	if app.settingsTab != 3 || !tt.HasText("后台服务") || tt.HasText("外观主题") {
		t.Fatalf("应切到「服务与维护」页签: tab=%d", app.settingsTab)
	}

	// 打开机器人表单弹窗，应走模态弹窗而不是内联撑长页面
	app.settingsTab = 2
	app.remoteBotsLoaded = true
	app.newRemoteBotForm("feishu")
	tt.Frame()
	if !tt.HasText("新增远程打包机器人") || !tt.HasText("可触发配置") {
		t.Fatalf("机器人表单弹窗未渲染: %v", tt.Texts())
	}

	// 筛选无匹配
	app.remoteBotCfgFilter = "zzz-not-exist"
	tt.Frame()
	if !tt.HasText("没有匹配的配置") || !tt.HasText("显示 0 / 3") {
		t.Fatalf("无匹配筛选提示缺失: %v", tt.Texts())
	}

	// 按名称筛选只保留 alpha，并保留已勾选/别名状态
	app.remoteBotForm.ConfigRows[0].Selected = true
	app.remoteBotForm.ConfigRows[0].Alias = "a-alias"
	app.remoteBotCfgFilter = "ALPHA"
	tt.Frame()
	if !tt.HasText("显示 1 / 3") || tt.HasText("没有匹配的配置") {
		t.Fatalf("筛选 alpha 后计数不正确: %v", tt.Texts())
	}

	// 关闭弹窗清空筛选词并复位滚动
	app.closeRemoteBotForm()
	tt.Frame()
	if app.remoteBotFormOpen || app.remoteBotCfgFilter != "" || app.remoteBotModalScroll.Y != 0 {
		t.Fatalf("关闭后状态未复位: open=%v filter=%q scrollY=%v", app.remoteBotFormOpen, app.remoteBotCfgFilter, app.remoteBotModalScroll.Y)
	}
}
