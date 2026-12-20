package ui

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// TestBuildTrayMenuSpec 托盘菜单描述：项顺序、复选项与分隔线符合设计。
func TestBuildTrayMenuSpec(t *testing.T) {
	wantLabels := []string{"打开主窗口", "暂停定时任务", "立即执行全部…", "退出"}
	wantActions := []trayAction{trayActShow, trayActTogglePause, trayActRunAll, trayActQuit}
	for _, paused := range []bool{false, true} {
		spec := buildTrayMenuSpec(paused)
		if len(spec) != len(wantLabels) {
			t.Fatalf("paused=%v: 菜单项数量 = %d，期望 %d", paused, len(spec), len(wantLabels))
		}
		for i := range spec {
			if spec[i].Label != wantLabels[i] || spec[i].Action != wantActions[i] {
				t.Errorf("paused=%v: 第 %d 项 = %q/%v，期望 %q/%v", paused, i, spec[i].Label, spec[i].Action, wantLabels[i], wantActions[i])
			}
			if spec[i].SepAfter != (i == 2) {
				t.Errorf("paused=%v: 第 %d 项分隔线 = %v", paused, i, spec[i].SepAfter)
			}
		}
		if !spec[1].Checkbox || spec[1].Checked != paused {
			t.Errorf("paused=%v: 暂停项复选状态 = checkbox:%v checked:%v", paused, spec[1].Checkbox, spec[1].Checked)
		}
		if spec[0].Checkbox || spec[2].Checkbox || spec[3].Checkbox {
			t.Errorf("paused=%v: 只有暂停项应为复选项", paused)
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

// TestToggleSchedulerPaused 托盘「暂停定时任务」：状态持久化、发送后台命令、可再次恢复。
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

// TestOpenTrayRunAll 「立即执行全部…」：无启用定时任务只 toast；多计划按配置去重并忽略停用计划。
func TestOpenTrayRunAll(t *testing.T) {
	app := newInteractionApp(t)

	app.openTrayRunAll()
	if app.trayModal != "" {
		t.Fatalf("无启用定时任务时不应打开弹窗，trayModal=%q", app.trayModal)
	}
	if app.toastText != "没有启用中的定时任务" {
		t.Errorf("toast = %q，期望 没有启用中的定时任务", app.toastText)
	}

	scheds := []model.Schedule{
		{ID: "s1", ConfigID: "cfg-alpha", Cron: "0 0 3 * * *", Enabled: true},
		{ID: "s2", ConfigID: "cfg-alpha", Cron: "0 0 4 * * *", Enabled: true},
		{ID: "s3", ConfigID: "cfg-beta", Cron: "0 0 5 * * *", Enabled: false},
		{ID: "s4", ConfigID: "cfg-gamma", Cron: "0 0 6 * * *", Enabled: true},
	}
	for i := range scheds {
		if err := app.store.UpsertSchedule(&scheds[i]); err != nil {
			t.Fatal(err)
		}
	}
	app.openTrayRunAll()
	if app.trayModal != "runall" {
		t.Fatalf("trayModal = %q，期望 runall", app.trayModal)
	}
	if len(app.trayRunAll) != 2 {
		t.Fatalf("去重后配置数 = %d，期望 2：%+v", len(app.trayRunAll), app.trayRunAll)
	}
	if app.trayRunAll[0].ID != "cfg-alpha" || app.trayRunAll[0].Name != "alpha" {
		t.Errorf("第 1 项 = %+v，期望 cfg-alpha/alpha", app.trayRunAll[0])
	}
	if app.trayRunAll[1].ID != "cfg-gamma" || app.trayRunAll[1].Name != "gamma" {
		t.Errorf("第 2 项 = %+v，期望 cfg-gamma/gamma", app.trayRunAll[1])
	}
}

// TestConfirmTrayRunAll 确认立即执行：跳过运行中的配置，其余逐一发送 StartDeployCmd。
func TestConfirmTrayRunAll(t *testing.T) {
	app := newInteractionApp(t)
	for len(app.be.Cmd) > 0 {
		<-app.be.Cmd
	}
	app.activeRun = map[string]string{"cfg-beta": "run-1"}
	app.trayRunAll = []trayRunAllItem{
		{ID: "cfg-alpha", Name: "alpha"},
		{ID: "cfg-beta", Name: "beta"},
		{ID: "cfg-gamma", Name: "gamma"},
	}
	app.trayModal = "runall"

	app.confirmTrayRunAll()
	if app.trayModal != "" || app.trayRunAll != nil {
		t.Fatalf("确认后应关闭弹窗并清空列表：modal=%q list=%v", app.trayModal, app.trayRunAll)
	}
	var got []string
loop:
	for {
		select {
		case c := <-app.be.Cmd:
			if cmd, ok := c.(*events.StartDeployCmd); ok {
				got = append(got, cmd.ConfigID)
			}
		default:
			break loop
		}
	}
	if strings.Join(got, ",") != "cfg-alpha,cfg-gamma" {
		t.Fatalf("触发的配置 = %v，期望 [cfg-alpha cfg-gamma]", got)
	}
	if app.toastText != "已触发 2 个配置的立即部署（跳过 1 个运行中）" {
		t.Errorf("toast = %q", app.toastText)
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
