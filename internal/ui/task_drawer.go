// task_drawer.go 右侧全局任务抽屉：从顶栏「运行中 N」胶囊打开，任意页面可用。
// 展示正在运行的任务（查看日志 / 停止）与最近完成的 5 条运行记录。
package ui

import (
	"fmt"
	"sort"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// taskDrawer 右侧任务抽屉（覆盖层）。仅在 a.taskDrawerOpen 为真时渲染。
func (a *App) taskDrawer(c *ui.Context, p appPalette) {
	if !a.taskDrawerOpen {
		return
	}
	a.mu.Lock()
	cfgNames := make(map[string]string, len(a.configs))
	for _, cfg := range a.configs {
		cfgNames[cfg.ID] = cfg.Name
	}
	runs := append([]model.DeployRun(nil), a.runs...)
	a.mu.Unlock()

	// activeRun 与 runStatus 由 logMu 保护；按是否排队拆成「待执行」与「运行中」两组
	type runningItem struct{ cfgID, runID string }
	queuedItems := make([]runningItem, 0)
	runningItems := make([]runningItem, 0)
	a.logMu.Lock()
	for cfgID, runID := range a.activeRun {
		if a.runStatus[runID] == "queued" {
			queuedItems = append(queuedItems, runningItem{cfgID, runID})
		} else {
			runningItems = append(runningItems, runningItem{cfgID, runID})
		}
	}
	a.logMu.Unlock()
	items := append(append([]runningItem(nil), queuedItems...), runningItems...)

	lessByName := func(list []runningItem) {
		sort.Slice(list, func(i, j int) bool {
			return cfgNames[list[i].cfgID] < cfgNames[list[j].cfgID]
		})
	}
	lessByName(queuedItems)
	lessByName(runningItems)

	// 最近完成：按时间倒序取 5 条已结束的运行
	done := make([]model.DeployRun, 0, 5)
	for _, r := range runs {
		if r.Status == "" || r.Status == "running" {
			// 仍在 activeRun 里的运行跳过；历史遗留 running 视为失败记录仍展出
			active := false
			for _, it := range items {
				if it.runID == r.ID {
					active = true
					break
				}
			}
			if active {
				continue
			}
		}
		active := false
		for _, it := range items {
			if it.runID == r.ID {
				active = true
				break
			}
		}
		if active {
			continue
		}
		done = append(done, r)
		if len(done) == 5 {
			break
		}
	}

	ui.Column(c.Key("task-drawer")).Absolute().Top(navBarHeight).Right(0).Bottom(0).Width(360).
		Background(p.Surface).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Shadow(-8, 0, 24, 0, p.Shadow).
		Padding(14, 16).Gap(12).Children(func() {
		ui.Row(c.Key("td-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("td-title"), "任务").FontSize(15).Bold().TextColor(p.Text)
			ui.Box(c.Key("td-head-sp")).Grow(1)
			closeBtn := ui.ButtonBase(c.Key("td-close")).Size(28, 28).Radius(8).AlignItems(ui.Center).Justify(ui.Center).
				Background(ui.Transparent).TextColor(p.TextMuted).Label("关闭任务抽屉").Tooltip("关闭")
			if closeBtn.Hovered() {
				closeBtn.Background(p.ControlHover).TextColor(p.Text)
			}
			closeBtn.Children(func() { ui.Icon(c, iconX).FontSize(13) })
			if closeBtn.Clicked() {
				a.taskDrawerOpen = false
			}
		})

		ui.Scroll(c.Key("td-scroll")).Grow(1).FillWidth().Children(func() {
			ui.Column(c.Key("td-col")).FillWidth().Gap(10).Padding(0, 0, 8, 0).Children(func() {
				renderItems := func(keyPrefix, title string, list []runningItem, status string) {
					ui.Text(c.Key(keyPrefix+"-title"), fmt.Sprintf("%s · %d", title, len(list))).FontSize(12).FontWeight(600).TextColor(p.TextMuted)
					if len(list) == 0 {
						if status == "queued" {
							return
						}
						ui.Text(c.Key("td-no-running"), "当前没有正在运行的任务").FontSize(12.5).TextColor(p.TextMuted)
					}
					for _, it := range list {
						it := it
						name := cfgNames[it.cfgID]
						if name == "" {
							name = it.cfgID
						}
						row := p.card(ui.Column(c.Key("td-run-"+it.runID))).FillWidth().Padding(10, 12).Gap(8)
						row.Children(func() {
							ui.Row(c.Key("td-run-top-" + it.runID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
								statusIndicator(c, p, "td-run-st-"+it.runID, status, "")
								ui.Text(c.Key("td-run-name-"+it.runID), name).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
							})
							ui.Row(c.Key("td-run-act-" + it.runID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c.Key("td-run-id-"+it.runID), shortID(it.runID)).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).Grow(1)
								if appBtn(c, p, "td-view-"+it.runID, "查看日志", btnOpts{kind: btnSecondary, small: true}).Clicked() {
									a.openRunFromDrawer(it.cfgID, it.runID)
								}
								if appBtn(c, p, "td-stop-"+it.runID, "停止", btnOpts{kind: btnDanger, small: true, tip: "停止该任务（排队中则移出队列）"}).Clicked() {
									a.send(&events.StopDeployCmd{RunID: it.runID})
								}
							})
						})
					}
				}
				// 排队等待构建槽位的任务单独列出，状态为「待执行」
				if len(queuedItems) > 0 {
					renderItems("td-queued", "待执行", queuedItems, "queued")
					ui.Box(c.Key("td-gap-queued")).Height(2)
				}
				renderItems("td-running", "运行中", runningItems, "running")

				ui.Box(c.Key("td-gap")).Height(2)
				ui.Text(c.Key("td-done-title"), "最近完成").FontSize(12).FontWeight(600).TextColor(p.TextMuted)
				if len(done) == 0 {
					ui.Text(c.Key("td-no-done"), "暂无已完成的运行").FontSize(12.5).TextColor(p.TextMuted)
				}
				for _, r := range done {
					r := r
					name := cfgNames[r.ConfigID]
					if name == "" {
						name = r.ConfigID
					}
					status := r.Status
					if status == "" {
						status = "fail"
					}
					row := p.cardInteractive(ui.Row(c.Key("td-done-"+r.ID))).FillWidth().Padding(9, 12).Gap(8).AlignItems(ui.Center)
					row.Children(func() {
						statusIndicator(c, p, "td-done-st-"+r.ID, status, "")
						ui.Column(c.Key("td-done-info-" + r.ID)).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c.Key("td-done-name-"+r.ID), name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
							meta := r.StartedAt
							if d := runDurationText(r.StartedAt, r.FinishedAt); d != "" {
								meta += " · " + d
							}
							ui.Text(c.Key("td-done-meta-"+r.ID), meta).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						})
						if appBtn(c, p, "td-done-view-"+r.ID, "查看日志", btnOpts{kind: btnGhost, small: true}).Clicked() {
							a.openRunFromDrawer(r.ConfigID, r.ID)
						}
					})
				}
			})
		})
	})
}

// openRunFromDrawer 从任务抽屉跳转到对应配置的「运行」页签并载入指定 run 的日志。
func (a *App) openRunFromDrawer(cfgID, runID string) {
	a.mu.Lock()
	var cfg *model.DeployConfig
	for i := range a.configs {
		if a.configs[i].ID == cfgID {
			cp := a.configs[i]
			cfg = &cp
			break
		}
	}
	a.mu.Unlock()
	if cfg == nil {
		a.toast("找不到对应配置", false)
		return
	}
	a.taskDrawerOpen = false
	a.navTab = 0
	a.openDetail(*cfg)
	a.detail.runID = runID
	a.detail.tab = 0
	a.detail.pickerOpen = false
	a.detail.logCfgOpen = false
	a.selectLogView(0)
}
