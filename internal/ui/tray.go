// tray.go 托盘模式与退出流程（T-S-08）。
//
//	托盘图标：点击弹出菜单（打开主窗口 / 暂停定时任务 / 立即执行全部… / 退出）；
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
	"sort"

	"github.com/egoist/mygo"
	ximage "golang.org/x/image/draw"

	"deploy-toolkit-go/internal/events"
)

// trayAction 托盘菜单项动作。
type trayAction int

const (
	trayActShow        trayAction = iota // 打开主窗口
	trayActTogglePause                   // 暂停/恢复定时任务（复选）
	trayActRunAll                        // 立即执行全部…
	trayActQuit                          // 退出
)

// trayRunAllItem 「立即执行全部」确认弹窗中的一条配置（启用定时任务去重后）。
type trayRunAllItem struct {
	ID   string
	Name string
}

// trayMenuSpec 托盘菜单描述（纯数据，便于单测）。
type trayMenuSpec struct {
	Action   trayAction
	Label    string
	Checkbox bool
	Checked  bool
	SepAfter bool
}

// buildTrayMenuSpec 按当前暂停状态生成托盘菜单描述。
func buildTrayMenuSpec(paused bool) []trayMenuSpec {
	return []trayMenuSpec{
		{Action: trayActShow, Label: "打开主窗口"},
		{Action: trayActTogglePause, Label: "暂停定时任务", Checkbox: true, Checked: paused},
		{Action: trayActRunAll, Label: "立即执行全部…", SepAfter: true},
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
	spec := buildTrayMenuSpec(a.schedPaused)
	items := make([]*mygo.MenuItem, 0, len(spec)+1)
	for _, sp := range spec {
		sp := sp
		it := &mygo.MenuItem{
			Label: sp.Label,
			Click: func(*mygo.MenuItem, *mygo.Window) { a.onTrayAction(sp.Action) },
		}
		if sp.Checkbox {
			it.Type = mygo.MenuItemCheckbox
			it.ID = "scheduler-pause"
			it.Checked = sp.Checked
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
	case trayActTogglePause:
		// 后台服务运行中：桌面端为只读管理前端，暂停设置不落库（避免误以为已暂停服务内的调度器）
		if a.writeBlocked() {
			return
		}
		a.toggleSchedulerPaused()
	case trayActRunAll:
		a.openTrayRunAll()
	case trayActQuit:
		a.requestQuit()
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

// openTrayRunAll 托盘菜单「立即执行全部…」：唤起主窗口并准备确认弹窗。
func (a *App) openTrayRunAll() {
	a.showMainWindow()
	var list []trayRunAllItem
	if a.store != nil {
		schs, err := a.store.ListActiveSchedules()
		if err != nil {
			a.toast("读取定时任务失败: "+err.Error(), false)
			a.invalidate()
			return
		}
		seen := map[string]bool{}
		for _, s := range schs {
			if s.ConfigID == "" || seen[s.ConfigID] {
				continue
			}
			seen[s.ConfigID] = true
			name := s.ConfigName
			if name == "" {
				name = s.ConfigID
			}
			list = append(list, trayRunAllItem{ID: s.ConfigID, Name: name})
		}
	}
	if len(list) == 0 {
		a.toast("没有启用中的定时任务", true)
		a.invalidate()
		return
	}
	a.trayRunAll = list
	a.trayModal = "runall"
	a.invalidate()
}

// confirmTrayRunAll 「立即执行全部」确认：对未在运行的配置逐一触发手动部署。
func (a *App) confirmTrayRunAll() {
	items := a.trayRunAll
	a.trayModal = ""
	a.trayRunAll = nil
	triggered, skipped := 0, 0
	for _, it := range items {
		a.mu.Lock()
		running := a.activeRun[it.ID] != ""
		a.mu.Unlock()
		if running {
			skipped++
			continue
		}
		if a.be != nil {
			a.send(&events.StartDeployCmd{ConfigID: it.ID})
			triggered++
		}
	}
	if skipped > 0 {
		a.toast(fmt.Sprintf("已触发 %d 个配置的立即部署（跳过 %d 个运行中）", triggered, skipped), true)
	} else {
		a.toast(fmt.Sprintf("已触发 %d 个配置的立即部署", triggered), true)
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
