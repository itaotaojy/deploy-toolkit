package ui

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/events"
)

// TestBuildTrayMenuSpec 托盘菜单描述：状态分组、动态运行中任务项、禁用态与分隔线符合设计。
func TestBuildTrayMenuSpec(t *testing.T) {
	wantLabels := []string{"打开主窗口", "暂无运行中任务", "打开日志目录", "打开数据目录", "设置…", "关于 Deploy Toolkit…", "检查更新…", "退出"}
	wantActions := []trayAction{trayActShow, trayActRunningTasks, trayActOpenLogs, trayActOpenData, trayActSettings, trayActAbout, trayActCheckUpdates, trayActQuit}
	spec := buildTrayMenuSpec(0)
	if len(spec) != len(wantLabels) {
		t.Fatalf("菜单项数量 = %d，期望 %d", len(spec), len(wantLabels))
	}
	for i := range spec {
		if spec[i].Label != wantLabels[i] || spec[i].Action != wantActions[i] {
			t.Errorf("第 %d 项 = %q/%v，期望 %q/%v", i, spec[i].Label, spec[i].Action, wantLabels[i], wantActions[i])
		}
		if spec[i].SepAfter != (i == 1 || i == 3 || i == 6) {
			t.Errorf("第 %d 项分隔线 = %v", i, spec[i].SepAfter)
		}
	}
	if !spec[1].Disabled {
		t.Error("无运行中任务时「暂无运行中任务」应禁用")
	}
	spec = buildTrayMenuSpec(3)
	if spec[1].Label != "运行中任务（3）" || spec[1].Disabled {
		t.Errorf("运行中任务项 = %q disabled=%v，期望 运行中任务（3）/false", spec[1].Label, spec[1].Disabled)
	}
	for i, sp := range spec {
		if i != 1 && sp.Disabled {
			t.Errorf("第 %d 项不应禁用", i)
		}
	}
}

func TestTrayToolTip(t *testing.T) {
	cases := []struct {
		paused  bool
		running int
		want    string
	}{
		{false, 0, "Deploy Toolkit"},
		{true, 0, "Deploy Toolkit · 定时任务已暂停"},
		{false, 2, "Deploy Toolkit · 2 个任务运行中"},
		{true, 1, "Deploy Toolkit · 定时任务已暂停 · 1 个任务运行中"},
	}
	for _, c := range cases {
		if got := trayToolTip(c.paused, c.running); got != c.want {
			t.Errorf("trayToolTip(%v,%d) = %q，期望 %q", c.paused, c.running, got, c.want)
		}
	}
}

// TestTrayIconPNG 托盘图标由嵌入 PNG 缩放为 32×32。
func TestTrayIconPNG(t *testing.T) {
	raw := trayIconPNG()
	if len(raw) == 0 {
		t.Fatal("托盘图标为空")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("托盘图标不是合法 PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("托盘图标尺寸 = %dx%d，期望 32x32", b.Dx(), b.Dy())
	}
}

// TestShouldMinimizeToTray 关闭策略组合：仅 tray + 托盘可用时隐藏到托盘。
func TestShouldMinimizeToTray(t *testing.T) {
	cases := []struct {
		action    string
		available bool
		want      bool
	}{
		{"tray", true, true},
		{"tray", false, false},
		{"quit", true, false},
		{"quit", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		app := &App{setCloseAction: c.action, trayAvailable: c.available}
		if got := app.shouldMinimizeToTray(); got != c.want {
			t.Errorf("closeAction=%q trayAvailable=%v: shouldMinimizeToTray = %v，期望 %v", c.action, c.available, got, c.want)
		}
	}
}

// TestToggleSchedulerPaused 设置页「暂停全部定时任务」：状态持久化、发送后台命令、可再次恢复。
func TestToggleSchedulerPaused(t *testing.T) {
	app := newInteractionApp(t)
	drainCmd := func() {
		for len(app.be.Cmd) > 0 {
			<-app.be.Cmd
		}
	}
	drainCmd()

	app.toggleSchedulerPaused()
	if !app.schedPaused {
		t.Fatal("切换后应处于暂停状态")
	}
	if v, _ := app.store.GetSetting("scheduler_paused"); v != "1" {
		t.Fatalf("设置 scheduler_paused = %q，期望 1", v)
	}
	select {
	case c := <-app.be.Cmd:
		cmd, ok := c.(*events.SetSchedulerPausedCmd)
		if !ok || !cmd.Paused {
			t.Fatalf("后台命令 = %#v，期望 SetSchedulerPausedCmd{Paused:true}", c)
		}
	default:
		t.Fatal("未发送 SetSchedulerPausedCmd")
	}
	if app.toastText != "定时任务已暂停" {
		t.Errorf("toast = %q，期望 定时任务已暂停", app.toastText)
	}

	app.toggleSchedulerPaused()
	if app.schedPaused {
		t.Fatal("再次切换后应恢复")
	}
	if v, _ := app.store.GetSetting("scheduler_paused"); v != "0" {
		t.Fatalf("设置 scheduler_paused = %q，期望 0", v)
	}
	select {
	case c := <-app.be.Cmd:
		cmd, ok := c.(*events.SetSchedulerPausedCmd)
		if !ok || cmd.Paused {
			t.Fatalf("后台命令 = %#v，期望 SetSchedulerPausedCmd{Paused:false}", c)
		}
	default:
		t.Fatal("未发送 SetSchedulerPausedCmd")
	}
	if app.toastText != "定时任务已恢复" {
		t.Errorf("toast = %q，期望 定时任务已恢复", app.toastText)
	}
	drainCmd()
}

// TestTrayActions 托盘菜单跳转：运行中任务、设置、关于、检查更新与无任务禁用。
func TestTrayActions(t *testing.T) {
	app := newInteractionApp(t) // 内置 activeRun: cfg-beta

	// 运行中任务：展开右侧任务抽屉
	app.onTrayAction(trayActRunningTasks)
	if !app.taskDrawerOpen {
		t.Fatal("运行中任务动作应展开任务抽屉")
	}

	// 设置：进入设置页「通用」
	app.settingsTab = 3
	app.onTrayAction(trayActSettings)
	if app.navTab != 3 || app.settingsTab != 0 {
		t.Fatalf("设置动作后 navTab=%d settingsTab=%d，期望 3/0", app.navTab, app.settingsTab)
	}

	// 关于：本地弹窗
	app.onTrayAction(trayActAbout)
	if app.trayModal != "about" {
		t.Fatalf("关于动作后 trayModal=%q，期望 about", app.trayModal)
	}

	// 检查更新：进入维护页并发送 CheckUpdatesCmd
	for len(app.be.Cmd) > 0 {
		<-app.be.Cmd
	}
	app.onTrayAction(trayActCheckUpdates)
	if app.navTab != 3 || app.settingsTab != 4 {
		t.Fatalf("检查更新后 navTab=%d settingsTab=%d，期望 3/4", app.navTab, app.settingsTab)
	}
	select {
	case c := <-app.be.Cmd:
		if _, ok := c.(*events.CheckUpdatesCmd); !ok {
			t.Fatalf("后台命令 = %#v，期望 CheckUpdatesCmd", c)
		}
	default:
		t.Fatal("未发送 CheckUpdatesCmd")
	}

	// 无运行中任务：运行中任务动作不改变抽屉
	app.taskDrawerOpen = false
	app.activeRun = map[string]string{}
	app.onTrayAction(trayActRunningTasks)
	if app.taskDrawerOpen {
		t.Fatal("无运行中任务时不应展开任务抽屉")
	}
}

// TestRequestQuitWithRunning 有运行中任务时退出先弹确认；无任务直接退出。
func TestRequestQuitWithRunning(t *testing.T) {
	app := newInteractionApp(t) // 内置 activeRun: cfg-beta
	app.requestQuit()
	if app.quitting {
		t.Fatal("有运行中任务时不应直接退出")
	}
	if app.trayModal != "exit" || app.exitTotal != 1 {
		t.Fatalf("trayModal=%q exitTotal=%d，期望 exit/1", app.trayModal, app.exitTotal)
	}
	if len(app.exitRunning) != 1 || app.exitRunning[0] != "beta" {
		t.Fatalf("exitRunning = %v，期望 [beta]", app.exitRunning)
	}

	// 无运行中任务：直接进入退出
	app.trayModal = ""
	app.exitRunning = nil
	app.activeRun = map[string]string{}
	app.requestQuit()
	if !app.quitting {
		t.Fatal("无运行中任务时应直接退出")
	}
}

// TestRunningConfigNames 运行中配置名：按名称排序、去重并按 limit 截断。
func TestRunningConfigNames(t *testing.T) {
	app := newInteractionApp(t)
	app.activeRun = map[string]string{"cfg-gamma": "r1", "cfg-beta": "r2", "cfg-alpha": "r3", "cfg-unknown": "r4"}
	names, total := app.runningConfigNames(2)
	if total != 4 {
		t.Fatalf("total = %d，期望 4", total)
	}
	if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Fatalf("names = %v，期望 [alpha beta]", names)
	}
	all, _ := app.runningConfigNames(0)
	want := []string{"alpha", "beta", "cfg-unknown", "gamma"}
	if strings.Join(all, ",") != strings.Join(want, ",") {
		t.Fatalf("全部名称 = %v，期望 %v", all, want)
	}
}
