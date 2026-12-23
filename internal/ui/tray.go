// tray.go 托盘模式与退出流程（T-S-08）。
//
//	托盘图标：点击弹出菜单（打开主窗口 / 运行中任务 / 打开日志·数据目录 / 设置 / 关于 / 检查更新 / 退出）；
//	关闭拦截：close_action=tray 且托盘可用时隐藏主窗口继续运行，否则走退出流程；
//	退出确认：有运行中任务时不直接退出，弹出确认弹窗（取消 / 最小化到托盘 / 仍然退出）；
//	单实例：再次启动只唤起已运行实例的主窗口，不新开进程。
package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"sort"

	"github.com/egoist/mygo"
	ximage "golang.org/x/image/draw"

	"deploy-toolkit-go/internal/events"
)

// trayAction 托盘菜单项动作。
type trayAction int

const (
	trayActShow         trayAction = iota // 打开主窗口
	trayActRunningTasks                   // 查看运行中任务（展开右侧任务抽屉）
	trayActOpenLogs                       // 打开日志目录
	trayActOpenData                       // 打开数据目录
	trayActSettings                       // 打开设置页
	trayActAbout                          // 本地「关于 Deploy Toolkit」弹窗
	trayActCheckUpdates                   // 打开维护页并检查更新
	trayActQuit                           // 退出
)

// trayMenuSpec 托盘菜单描述（纯数据，便于单测）。
type trayMenuSpec struct {
	Action   trayAction
	Label    string
	Disabled bool
	SepAfter bool
}

// buildTrayMenuSpec 按当前运行中任务数生成托盘菜单描述。
// 托盘只提供状态查看、页面跳转与目录打开，不再放批量部署与全局暂停等高风险/低频操作。
func buildTrayMenuSpec(running int) []trayMenuSpec {
	runLabel := "暂无运行中任务"
	runDisabled := true
	if running > 0 {
		runLabel = fmt.Sprintf("运行中任务（%d）", running)
		runDisabled = false
	}
	return []trayMenuSpec{
		{Action: trayActShow, Label: "打开主窗口"},
		{Action: trayActRunningTasks, Label: runLabel, Disabled: runDisabled, SepAfter: true},
		{Action: trayActOpenLogs, Label: "打开日志目录"},
		{Action: trayActOpenData, Label: "打开数据目录", SepAfter: true},
		{Action: trayActSettings, Label: "设置…"},
		{Action: trayActAbout, Label: "关于 Deploy Toolkit…"},
		{Action: trayActCheckUpdates, Label: "检查更新…", SepAfter: true},
		{Action: trayActQuit, Label: "退出"},
	}
}

// trayToolTip 托盘悬停提示：按暂停/运行中状态拼接附加信息。
func trayToolTip(paused bool, running int) string {
	tip := "Deploy Toolkit"
	if paused {
		tip += " · 定时任务已暂停"
	}
	if running > 0 {
		tip += fmt.Sprintf(" · %d 个任务运行中", running)
	}
	return tip
}

// trayIconPNG 把嵌入的应用图标缩放到 32×32 PNG（托盘图标尺寸）。
// 解码/缩放失败时退回原始 PNG（仍可显示）。
func trayIconPNG() []byte {
	src, err := png.Decode(bytes.NewReader(appIconPNG))
	if err != nil {
		return appIconPNG
	}
	dst := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	ximage.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), ximage.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return appIconPNG
	}
	return buf.Bytes()
}

// ClaimSingleInstance 在入口尽早申请单实例锁（须在启动数据库/调度器之前调用）。
// 已有实例运行时返回 false：本次启动的参数已转发给原实例，原实例会唤起主窗口。
func ClaimSingleInstance() bool {
	mygo.App.SetName("Deploy Toolkit")
	return mygo.App.RequestSingleInstanceLock()
}

// runningCount 当前运行中的任务数（任意 goroutine 可调用）。
func (a *App) runningCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.activeRun)
}

// setupTray 在应用就绪后创建托盘图标（主线程调用）。
func (a *App) setupTray() {
	tooltip := trayToolTip(a.schedPaused, a.runningCount())
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "deploy-toolkit",
		Icon:    trayIconPNG(),
		ToolTip: tooltip,
		Menu:    a.buildTrayMenu(),
	})
	if err != nil {
		slog.Warn("创建托盘图标失败，关闭窗口将直接退出", "err", err)
		a.trayAvailable = false
		return
	}
	a.tray = tray
	a.trayAvailable = true
	a.syncTray()
}

// buildTrayMenu 按当前状态构建 mygo 托盘菜单（主线程调用）。
func (a *App) buildTrayMenu() *mygo.Menu {
	spec := buildTrayMenuSpec(a.runningCount())
	items := make([]*mygo.MenuItem, 0, len(spec)+3)
	for _, sp := range spec {
		sp := sp
		it := &mygo.MenuItem{
			Label:    sp.Label,
			Disabled: sp.Disabled,
			Click:    func(*mygo.MenuItem, *mygo.Window) { a.onTrayAction(sp.Action) },
		}
		items = append(items, it)
		if sp.SepAfter {
			items = append(items, mygo.Separator())
		}
	}
	return mygo.NewMenu(items)
}

// syncTray 刷新托盘 ToolTip 与菜单勾选状态（仅主线程调用；托盘不可用时无操作）。
func (a *App) syncTray() {
	if a.tray == nil {
		return
	}
	a.tray.SetToolTip(trayToolTip(a.schedPaused, a.runningCount()))
	a.tray.SetMenu(a.buildTrayMenu())
}

// onTrayAction 托盘菜单点击分发（主线程调用）。
func (a *App) onTrayAction(act trayAction) {
	switch act {
	case trayActShow:
		a.showMainWindow()
	case trayActRunningTasks:
		if a.runningCount() == 0 {
			return
		}
		a.showMainWindow()
		a.taskDrawerOpen = true
		a.invalidate()
	case trayActOpenLogs:
		a.openAppDirectory("logs")
	case trayActOpenData:
		a.openAppDirectory("")
	case trayActSettings:
		a.navTab = 3
		a.settingsTab = 0
		a.showMainWindow()
	case trayActAbout:
		a.showMainWindow()
		a.trayModal = "about"
		a.invalidate()
	case trayActCheckUpdates:
		a.navTab = 3
		a.settingsTab = 4
		a.showMainWindow()
		a.mu.Lock()
		checking := a.upd.checking
		a.mu.Unlock()
		if !checking {
			a.send(&events.CheckUpdatesCmd{})
		}
		a.invalidate()
	case trayActQuit:
		a.requestQuit()
	}
}

// appDataDir 返回应用数据目录（测试/托盘不可用时为空）。
func (a *App) appDataDir() string {
	if a.be != nil && a.be.Deps != nil {
		return a.be.Deps.DataDir
	}
	return ""
}

// openAppDirectory 打开数据目录（rel 为空）或其子目录（如 logs）；目录不存在时自动创建。
// 打开失败时唤起主窗口并 toast 提示，避免窗口隐藏时提示不可见。
func (a *App) openAppDirectory(rel string) {
	base := a.appDataDir()
	if base == "" {
		a.showMainWindow()
		a.toast("无法获取应用数据目录", false)
		a.invalidate()
		return
	}
	dir := base
	if rel != "" {
		dir = filepath.Join(base, rel)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		a.showMainWindow()
		a.toast("创建目录失败: "+err.Error(), false)
		a.invalidate()
		return
	}
	if err := openFolder(dir); err != nil {
		a.showMainWindow()
		a.toast("打开目录失败: "+err.Error(), false)
		a.invalidate()
	}
}

// toggleSchedulerPaused 切换定时任务全局暂停并持久化（托盘菜单复选项 / 也可被设置页调用）。
func (a *App) toggleSchedulerPaused() {
	a.schedPaused = !a.schedPaused
	if a.store != nil {
		if err := a.store.SetSetting("scheduler_paused", boolStr(a.schedPaused)); err != nil {
			slog.Error("保存定时任务暂停状态失败", "err", err)
		}
	}
	if a.be != nil {
		a.send(&events.SetSchedulerPausedCmd{Paused: a.schedPaused})
	}
	a.syncTray()
	if a.schedPaused {
		a.toast("定时任务已暂停", true)
	} else {
		a.toast("定时任务已恢复", true)
	}
	a.invalidate()
}

// onWindowClose 窗口关闭请求拦截（主线程调用）。
func (a *App) onWindowClose(e *mygo.CloseEvent) {
	if a.quitting {
		return // 已确认退出：放行
	}
	e.PreventDefault()
	if a.shouldMinimizeToTray() {
		a.hideToTray()
		return
	}
	a.requestQuit()
}

// shouldMinimizeToTray 当前关闭窗口是否应最小化到托盘。
// 托盘不可用（创建失败/非桌面环境）时退化为退出流程，避免窗口隐藏后无法找回。
func (a *App) shouldMinimizeToTray() bool {
	return a.setCloseAction != "quit" && a.trayAvailable
}

// hideToTray 隐藏主窗口到托盘（任务栏按钮隐藏，任务继续执行）。
func (a *App) hideToTray() {
	if a.win != nil {
		a.win.Hide()
	}
	a.invalidate()
}

// showMainWindow 还原（最小化/隐藏状态）并聚焦主窗口。
func (a *App) showMainWindow() {
	if a.win == nil {
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	a.win.Focus()
	a.clearUnreadResult() // 用户主动打开主窗口，清除未读标亮
	a.invalidate()
}

// runningConfigNames 返回当前运行中任务的配置名（排序后，最多 limit 个；total 为总数）。
func (a *App) runningConfigNames(limit int) (names []string, total int) {
	a.mu.Lock()
	seen := map[string]bool{}
	for cfgID := range a.activeRun {
		name := cfgID
		for _, cf := range a.configs {
			if cf.ID == cfgID {
				name = cf.Name
				break
			}
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	a.mu.Unlock()
	sort.Strings(names)
	total = len(names)
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}
	return names, total
}

// requestQuit 发起退出：有运行中任务时打开退出确认弹窗，否则直接退出。
func (a *App) requestQuit() {
	if a.quitting {
		return
	}
	n := a.runningCount()
	if n > 0 {
		names, _ := a.runningConfigNames(4)
		a.exitRunning = names
		a.exitTotal = n
		a.trayModal = "exit"
		a.showMainWindow()
		return
	}
	a.quitNow()
}

// quitNow 确认退出：放行窗口关闭并结束事件循环（托盘在 OnWillQuit 销毁）。
func (a *App) quitNow() {
	a.quitting = true
	a.trayModal = ""
	if a.win != nil {
		mygo.App.Quit()
	}
}
