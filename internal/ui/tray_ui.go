// tray_ui.go 托盘与退出的界面部分（T-S-08）：
//   - 设置页「定时任务调度」卡片（set-sched-pause，原托盘「暂停定时任务」迁入维护页）；
//   - 设置页「关闭窗口行为」卡片（set-close-action）；
//   - 退出确认弹窗（tray-exit-modal，有运行中任务时）；
//   - 本地「关于 Deploy Toolkit」弹窗（tray-about-modal，托盘菜单「关于…」打开）。
package ui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/updater"
)

// closeActionLabels 关闭窗口行为展示名（与 closeActionPrefs 一一对应）。
var closeActionLabels = []string{"最小化到托盘（推荐）", "退出应用"}

// schedulerPauseCard 设置页「维护 → 定时任务调度」卡片：全局暂停/恢复全部定时任务。
// 原托盘菜单「暂停定时任务」迁到这里，避免托盘误触，同时保留 scheduler_paused 设置兼容。
func (a *App) schedulerPauseCard(c *ui.Context, p appPalette) {
	blocked := a.serviceRunning()
	paused := a.schedPaused
	card := p.card(ui.Column(c.Key("set-sched-pause"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("sched-pause-row")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			sectionTitle(c, p, "sched-pause-sec", "定时任务调度", "全局暂停后到期的定时任务不会触发；手动部署、打包与远程指令不受影响", iconClock).Grow(1)
			if paused {
				chip(c, "sched-pause-state", "已暂停", p.WarningText, p.WarningSoft, true)
			} else {
				chip(c, "sched-pause-state", "正常调度", p.SuccessText, p.SuccessSoft, true)
			}
			ui.Text(c.Key("sched-pause-label"), "暂停全部定时任务").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			sw := ui.Switch(c.Key("set-sched-paused"), &paused)
			if blocked {
				sw.Disabled(true)
			}
		})
		hint := "开启后所有定时计划暂停触发，状态会持久化保存；关闭后立即恢复按计划执行。"
		if paused {
			hint = "当前已暂停全部定时任务；关闭右侧开关即可恢复按计划执行。"
		}
		if blocked {
			hint = "后台服务运行中，桌面端为只读管理前端，暂停状态由后台服务控制；如需修改请先停止服务。"
		}
		ui.Row(c.Key("sched-pause-hint-row")).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
			ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0).Padding(1, 0, 0, 0)
			ui.Text(c.Key("sched-pause-hint"), hint).FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5).Grow(1)
		})
	})
	if paused != a.schedPaused {
		if blocked {
			a.writeBlocked()
			return
		}
		a.toggleSchedulerPaused()
	}
}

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
		hint("close-hint-tray", "选择「最小化到托盘」后，点击窗口关闭按钮或按 Alt+F4 只隐藏主窗口：任务栏按钮消失，托盘图标常驻通知区域，定时任务与运行中任务继续执行；右键托盘可打开主窗口、查看运行中任务、打开日志/数据目录、进入设置或关于、检查更新或退出。")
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
	case "about":
		a.trayAboutModal(c, p, &open)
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

// trayAboutModal 本地「关于 Deploy Toolkit」弹窗：版本、简介、数据目录，不依赖网络。
func (a *App) trayAboutModal(c *ui.Context, p appPalette, open *bool) {
	ver := updater.Version
	if ver == "" {
		ver = "dev"
	}
	dataDir := a.appDataDir()
	m := ui.Modal(c, open, func() {
		panel := p.card(ui.Column(c.Key("tray-about-modal"))).Width(500).Padding(24, 26).Gap(16).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("tray-about-head")).FillWidth().AlignItems(ui.Center).Gap(14).Children(func() {
				badge := ui.Box(c.Key("tray-about-badge")).Size(46, 46).Radius(12).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() {
					ui.Icon(c, iconLayers).FontSize(22).TextColor(p.AccentTextSoft)
				})
				ui.Column(c.Key("tray-about-titles")).Grow(1).Gap(3).Children(func() {
					ui.Row(c.Key("tray-about-title-row")).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("tray-about-title"), "Deploy Toolkit").FontSize(17).Bold().TextColor(p.Text)
						chip(c, "tray-about-version-chip", "v"+ver, p.AccentTextSoft, p.AccentSoft, false)
					})
					ui.Text(c.Key("tray-about-sub"), "本地部署与远程构建工具").FontSize(12).TextColor(p.TextMuted)
				})
			})

			body := p.inset(ui.Column(c.Key("tray-about-body"))).FillWidth().Padding(14, 16).Gap(8)
			body.Children(func() {
				ui.Text(c.Key("tray-about-desc"), "用于管理部署配置、定时任务、远程打包机器人与通知渠道，支持本地构建打包、日志查看和版本更新。").FontSize(12.5).TextColor(p.TextSecondary).LineHeight(1.6)
				infoRow := func(key, label, value, font string) {
					ui.Row(c.Key(key + "-row")).FillWidth().AlignItems(ui.Start).Gap(10).Children(func() {
						ui.Text(c.Key(key+"-label"), label).Width(70).FontSize(12).TextColor(p.TextMuted).Shrink(0)
						t := ui.Text(c.Key(key+"-value"), value).FontSize(12).TextColor(p.Text).Grow(1).LineHeight(1.5)
						if font != "" {
							t.Font(font)
						}
					})
				}
				infoRow("tray-about-version", "版本", "v"+ver, "monospace")
				infoRow("tray-about-id", "应用标识", "com.deploytoolkit.app", "monospace")
				infoRow("tray-about-publisher", "发布者", "itaotaojy", "")
				if dataDir != "" {
					infoRow("tray-about-datadir", "数据目录", dataDir, "monospace")
				}
			})

			ui.Row(c.Key("tray-about-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				if dataDir != "" {
					if appBtn(c, p, "tray-about-open-data", "打开数据目录", btnOpts{kind: btnSecondary, icon: iconFolder}).Clicked() {
						a.openAppDirectory("")
					}
				}
				ui.Box(c.Key("tray-about-sp")).Grow(1)
				if appBtn(c, p, "tray-about-close", "关闭", btnOpts{kind: btnPrimary}).Clicked() {
					a.trayModal = ""
				}
			})
		})
	})
	if m.Dismissed() && a.trayModal == "about" {
		a.trayModal = ""
	}
}
