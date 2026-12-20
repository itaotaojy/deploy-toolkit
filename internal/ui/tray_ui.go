// tray_ui.go 托盘与退出的界面部分（T-S-08）：
//   - 设置页「关闭窗口行为」卡片（set-close-action）；
//   - 退出确认弹窗（tray-exit-modal，有运行中任务时）；
//   - 「立即执行全部定时任务」确认弹窗（tray-runall-modal）。
package ui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// closeActionLabels 关闭窗口行为展示名（与 closeActionPrefs 一一对应）。
var closeActionLabels = []string{"最小化到托盘（推荐）", "退出应用"}

// closeBehaviorCard 设置页「关闭窗口行为」卡片：点击分段立即保存生效。
func (a *App) closeBehaviorCard(c *ui.Context, p appPalette) {
	prefs := []string{"tray", "quit"}
	idx := 0
	if a.setCloseAction == "quit" {
		idx = 1
	}
	blocked := a.serviceRunning()

	card := p.card(ui.Column(c.Key("set-close-action"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("close-row")).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			sectionTitle(c, p, "close-sec", "关闭窗口行为", "关闭主窗口时的动作；最小化到托盘后定时任务与运行中任务继续执行", iconWinMin).Grow(1)
			seg := ui.SegmentedBase(c.Key("close-seg"), &idx, len(prefs))
			seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("关闭窗口行为").Shrink(0).Children(func() {
				for i, label := range closeActionLabels {
					s := seg.Segment(i).Padding(5, 14).Radius(8).FocusRing(false)
					if blocked {
						s.Disabled(true)
					}
					on := i == idx
					if on {
						s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border).Shadow(0, 1, 2, 0, p.Shadow)
					} else {
						s.TextColor(p.TextMuted)
						if s.Hovered() && !blocked {
							s.TextColor(p.TextSecondary)
						}
						if blocked {
							s.TextColor(p.TextMuted)
						}
					}
					s.Children(func() {
						ui.Text(c, label).FontSize(12.5).SingleLine()
					})
				}
			})
		})

		// 说明行
		hint := func(key any, text string) {
			ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0).Padding(1, 0, 0, 0)
				ui.Text(c, text).FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5).Grow(1)
			})
		}
		hint("close-hint-tray", "选择「最小化到托盘」后，点击窗口关闭按钮或按 Alt+F4 只隐藏主窗口：任务栏按钮消失，托盘图标常驻通知区域，定时任务与运行中任务继续执行；点击托盘图标可打开主窗口、暂停定时任务、立即执行全部或退出。")
		hint("close-hint-quit", "选择「退出应用」且当前有任务运行中时，会先弹出退出确认（取消 / 最小化到托盘 / 仍然退出）；托盘不可用时关闭窗口直接退出。")
	})

	// 分段控件状态已更新：切换后立即写入设置并刷新托盘菜单
	if idx >= 0 && idx < len(prefs) && prefs[idx] != a.setCloseAction {
		if blocked {
			a.writeBlocked()
			return
		}
		a.setCloseAction = prefs[idx]
		_ = a.store.SetSetting("close_action", a.setCloseAction)
		a.syncTray()
		a.toast("关闭窗口行为已保存", true)
		a.invalidate()
	}
}

// trayModals 托盘相关全局弹窗入口（在 app.view 末尾调用）。
func (a *App) trayModals(c *ui.Context, p appPalette) {
	if a.trayModal == "" {
		return
	}
	open := true
	switch a.trayModal {
	case "exit":
		a.trayExitModal(c, p, &open)
	case "runall":
		a.trayRunAllModal(c, p, &open)
	}
	if !open && a.trayModal != "" {
		a.trayModal = ""
	}
}

// trayExitModal 退出确认弹窗：有运行中任务时阻止直接退出。
func (a *App) trayExitModal(c *ui.Context, p appPalette, open *bool) {
	n := a.exitTotal
	if n <= 0 {
		n = len(a.exitRunning)
	}
	m := ui.Modal(c, open, func() {
		panel := p.card(ui.Column(c.Key("tray-exit-modal"))).Width(520).Padding(24, 26).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			// 标题行：警示徽标 + 标题/副标题
			ui.Row(c.Key("tray-exit-head")).AlignItems(ui.Center).Gap(12).Children(func() {
				badge := ui.Box(c.Key("tray-exit-badge")).Size(38, 38).Radius(10).Background(p.WarningSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() {
					ui.Icon(c, iconPower).FontSize(18).TextColor(p.WarningText)
				})
				ui.Column(c.Key("tray-exit-titles")).Gap(2).Grow(1).Children(func() {
					ui.Text(c.Key("tray-exit-title"), fmt.Sprintf("有 %d 个任务正在执行", n)).FontSize(16.5).Bold().TextColor(p.Text)
					ui.Text(c.Key("tray-exit-sub"), "退出将中断它们，未完成的部署可能停留在中间状态").FontSize(12).TextColor(p.TextMuted)
				})
			})

			// 运行中配置名列表（最多 4 项，超出显示共 N 个）
			list := p.inset(ui.Column(c.Key("tray-exit-list"))).FillWidth().Padding(10, 12).Gap(4)
			list.Children(func() {
				for i, name := range a.exitRunning {
					ui.Row(c.Key("tray-exit-item-" + fmt.Sprint(i))).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c.Key("tray-exit-dot-"+fmt.Sprint(i))).Size(6, 6).Radius(999).Background(p.Warning).Shrink(0)
						ui.Text(c.Key("tray-exit-name-"+fmt.Sprint(i)), name).FontSize(12.5).TextColor(p.Text).SingleLine().Grow(1)
					})
				}
				if n > len(a.exitRunning) {
					ui.Text(c.Key("tray-exit-more"), fmt.Sprintf("… 等共 %d 个任务", n)).FontSize(12).TextColor(p.TextMuted)
				}
				if len(a.exitRunning) == 0 {
					ui.Text(c.Key("tray-exit-empty"), fmt.Sprintf("%d 个部署任务正在执行中", n)).FontSize(12.5).TextColor(p.Text)
				}
			})

			// 建议提示
			hintText := "选择「最小化到托盘」可让任务继续在后台执行，完成后再从托盘退出。"
			if !a.trayAvailable {
				hintText = "当前托盘不可用，退出将直接中断上述任务。"
			}
			ui.Row(c.Key("tray-exit-hint-row")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c.Key("tray-exit-hint"), hintText).FontSize(11.5).TextColor(p.TextMuted).Grow(1)
			})

			// 操作按钮：取消 / 最小化到托盘 / 仍然退出
			ui.Row(c.Key("tray-exit-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("tray-exit-sp")).Grow(1)
				if appBtn(c, p, "tray-exit-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
					a.trayModal = ""
				}
				if a.trayAvailable {
					if appBtn(c, p, "tray-exit-tray", "最小化到托盘", btnOpts{kind: btnSecondary}).Clicked() {
						a.trayModal = ""
						a.hideToTray()
					}
				}
				if appBtn(c, p, "tray-exit-quit", "仍然退出", btnOpts{kind: btnDanger, icon: iconPower}).Clicked() {
					a.quitNow()
				}
			})
		})
	})
	if m.Dismissed() && a.trayModal == "exit" {
		a.trayModal = ""
	}
}

// trayRunAllModal 「立即执行全部定时任务」确认弹窗。
func (a *App) trayRunAllModal(c *ui.Context, p appPalette, open *bool) {
	total := len(a.trayRunAll)
	const maxShow = 6
	m := ui.Modal(c, open, func() {
		panel := p.card(ui.Column(c.Key("tray-runall-modal"))).Width(520).Padding(24, 26).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("tray-runall-head")).AlignItems(ui.Center).Gap(12).Children(func() {
				badge := ui.Box(c.Key("tray-runall-badge")).Size(38, 38).Radius(10).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() {
					ui.Icon(c, iconPlay).FontSize(17).TextColor(p.AccentTextSoft)
				})
				ui.Column(c.Key("tray-runall-titles")).Gap(2).Grow(1).Children(func() {
					ui.Text(c.Key("tray-runall-title"), "立即执行全部定时任务").FontSize(16.5).Bold().TextColor(p.Text)
					ui.Text(c.Key("tray-runall-sub"), fmt.Sprintf("将对 %d 个启用定时任务的配置立即触发一次部署", total)).FontSize(12).TextColor(p.TextMuted)
				})
			})

			list := p.inset(ui.Column(c.Key("tray-runall-list"))).FillWidth().Padding(10, 12).Gap(4)
			list.Children(func() {
				show := total
				if show > maxShow {
					show = maxShow
				}
				for i := 0; i < show; i++ {
					ui.Row(c.Key("tray-runall-item-" + fmt.Sprint(i))).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c.Key("tray-runall-dot-"+fmt.Sprint(i))).Size(6, 6).Radius(999).Background(p.Accent).Shrink(0)
						ui.Text(c.Key("tray-runall-name-"+fmt.Sprint(i)), a.trayRunAll[i].Name).FontSize(12.5).TextColor(p.Text).SingleLine().Grow(1)
					})
				}
				if total > show {
					ui.Text(c.Key("tray-runall-more"), fmt.Sprintf("… 等共 %d 个配置", total)).FontSize(12).TextColor(p.TextMuted)
				}
			})

			ui.Row(c.Key("tray-runall-hint-row")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c.Key("tray-runall-hint"), "正在运行的配置会自动跳过；本次手动触发不改变定时计划。").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
			})

			ui.Row(c.Key("tray-runall-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("tray-runall-sp")).Grow(1)
				if appBtn(c, p, "tray-runall-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
					a.trayModal = ""
					a.trayRunAll = nil
				}
				if appBtn(c, p, "tray-runall-confirm", "立即执行", btnOpts{kind: btnPrimary, icon: iconPlay}).Clicked() {
					a.confirmTrayRunAll()
				}
			})
		})
	})
	if m.Dismissed() && a.trayModal == "runall" {
		a.trayModal = ""
	}
}
