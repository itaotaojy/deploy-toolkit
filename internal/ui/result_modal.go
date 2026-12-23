package ui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/notify"
)

// notifyModes 结果通知方式（顺序与设置页分段控件一致）。
var notifyModes = []string{"app", "popup", "toast", "off"}

// notifyModeLabels 结果通知方式展示名。
var notifyModeLabels = []string{"应用内弹窗", "Windows 弹窗", "系统 Toast", "关闭"}

// notifyRunFinished 在任务结束/失败时按设置弹出结果提示（主线程调用）。
func (a *App) notifyRunFinished(runID string, ok bool) {
	// 后台服务运行中：服务进程内无法显示桌面通知，直接跳过（仅 Webhook 渠道生效）
	if a.serviceRunning() {
		return
	}
	mode := a.setNotifyMode
	if mode == "" {
		mode = "app"
	}
	if mode == "off" {
		return
	}

	cfgID, cfgName, summary := "", "任务", ""
	runs, err := a.store.ListRuns(100)
	if err == nil {
		for _, r := range runs {
			if r.ID == runID {
				cfgID = r.ConfigID
				summary = r.Summary
				break
			}
		}
	}
	if cfgID != "" {
		for _, cf := range a.configs {
			if cf.ID == cfgID {
				cfgName = cf.Name
				break
			}
		}
	}
	if cfgName == "" {
		cfgName = "部署任务"
	}

	shortRun := runID
	if len(shortRun) > 8 {
		shortRun = shortRun[:8]
	}
	icon := "✅"
	title := "任务完成"
	body := fmt.Sprintf("配置「%s」已成功执行完成。", cfgName)
	if !ok {
		icon = "❌"
		title = "任务失败"
		body = fmt.Sprintf("配置「%s」执行失败，请查看部署过程日志排查原因。", cfgName)
	}
	if summary != "" {
		body += "\n结果：" + summary
	}
	if shortRun != "" {
		body += "\n运行：" + shortRun
	}

	// 系统通知方式（popup / toast）：直接由调用方 goroutine 弹出，不依赖主线程帧循环。
	if mode == "popup" {
		notify.Show(ok, icon+" "+title, body, notify.WindowsPopup)
		return
	}
	if mode == "toast" {
		notify.Show(ok, icon+" "+title, body, notify.Toast)
		return
	}

	// app 模式：应用内结果弹窗需要主线程操作控件；窗口不可见时先在后台补一条系统提示，
	// 窗口恢复后再在主线程补弹应用内弹窗。
	if !a.windowVisible() {
		notify.Show(ok, icon+" "+title, body, notify.Toast)
		a.mu.Lock()
		a.pendingResultNotify = append(a.pendingResultNotify, pendingResultNotify{RunID: runID, OK: ok})
		a.mu.Unlock()
		return
	}

	a.openResultModal(runID, cfgID, cfgName, summary, shortRun, icon, title, body, ok)
}

// notifyRunFinishedVisible 窗口已恢复可见后，直接在主线程补弹应用内结果弹窗（不再重复发系统 Toast）。
func (a *App) notifyRunFinishedVisible(runID string, ok bool) {
	if a.serviceRunning() {
		return
	}
	mode := a.setNotifyMode
	if mode == "" {
		mode = "app"
	}
	if mode == "off" || mode == "popup" || mode == "toast" {
		return // 非 app 模式在窗口不可见期间已直接弹过系统通知，这里不再补弹
	}
	cfgID, cfgName, summary := "", "任务", ""
	runs, err := a.store.ListRuns(100)
	if err == nil {
		for _, r := range runs {
			if r.ID == runID {
				cfgID = r.ConfigID
				summary = r.Summary
				break
			}
		}
	}
	if cfgID != "" {
		for _, cf := range a.configs {
			if cf.ID == cfgID {
				cfgName = cf.Name
				break
			}
		}
	}
	if cfgName == "" {
		cfgName = "部署任务"
	}
	shortRun := runID
	if len(shortRun) > 8 {
		shortRun = shortRun[:8]
	}
	icon := "✅"
	title := "任务完成"
	body := fmt.Sprintf("配置「%s」已成功执行完成。", cfgName)
	if !ok {
		icon = "❌"
		title = "任务失败"
		body = fmt.Sprintf("配置「%s」执行失败，请查看部署过程日志排查原因。", cfgName)
	}
	if summary != "" {
		body += "\n结果：" + summary
	}
	if shortRun != "" {
		body += "\n运行：" + shortRun
	}
	a.openResultModal(runID, cfgID, cfgName, summary, shortRun, icon, title, body, ok)
}

// openResultModal 填充并打开应用内结果弹窗（主线程操作控件）。
func (a *App) openResultModal(runID, cfgID, cfgName, summary, shortRun, icon, title, body string, ok bool) {
	a.modalOpen = true
	a.modalOK = ok
	a.modalTitle = title
	a.modalBody = body
	a.modalRunID = runID
	a.modalCfgID = cfgID
	if a.win != nil {
		if a.win.IsMinimized() {
			a.win.Restore()
		}
		a.win.FlashFrame(true)
	}
}

// notifyRunFinishedBackground 在后台 goroutine 直接处理任务结束通知（窗口不可见时调用）：
// 系统通知立即弹出；app 模式先补一条 Toast，并把结果挂到待补弹队列，等窗口恢复后在主线程展示应用内弹窗。
func (a *App) notifyRunFinishedBackground(runID string, ok bool) {
	a.notifyRunFinished(runID, ok)
}

// flushPendingResultNotifies 窗口恢复可见后，在主线程补弹之前挂起的应用内结果弹窗。
func (a *App) flushPendingResultNotifies() {
	a.mu.Lock()
	pending := a.pendingResultNotify
	a.pendingResultNotify = nil
	a.mu.Unlock()
	for _, p := range pending {
		// 窗口已恢复可见，直接走主线程应用内弹窗分支（不再补 Toast）。
		a.notifyRunFinishedVisible(p.RunID, p.OK)
	}
}

// closeResultModal 关闭结果弹窗并停止任务栏闪烁。
func (a *App) closeResultModal() {
	a.modalOpen = false
	if a.win != nil {
		a.win.FlashFrame(false)
	}
}

// resultModal 任务结束/失败的结果弹窗（全局遮罩，点击遮罩或按 Esc 也可关闭）。
func (a *App) resultModal(c *ui.Context, p appPalette) {
	if !a.modalOpen {
		return
	}
	open := a.modalOpen
	m := ui.Modal(c, &open, func() {
		toneText := p.SuccessText
		toneSoft := p.SuccessSoft
		icon := iconCheck
		headline := "任务完成"
		if !a.modalOK {
			toneText = p.DangerText
			toneSoft = p.DangerSoft
			icon = iconInfo
			headline = "任务失败"
		}
		panel := p.card(ui.Column(c.Key("result-modal-panel"))).Width(460).Padding(24, 26).Gap(16).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("result-modal-head")).FillWidth().AlignItems(ui.Center).Gap(14).Children(func() {
				badge := ui.Box(c.Key("result-modal-badge")).Size(42, 42).Radius(999).Background(toneSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() {
					ui.Icon(c, icon).FontSize(20).TextColor(toneText)
				})
				ui.Column(c.Key("result-modal-titles")).Grow(1).Gap(3).Children(func() {
					ui.Text(c.Key("result-modal-title"), a.modalTitle).FontSize(17).Bold().TextColor(p.Text)
					ui.Text(c.Key("result-modal-sub"), headline+" · "+time.Now().Format("15:04:05")).FontSize(12).TextColor(toneText)
				})
			})
			body := p.inset(ui.Column(c.Key("result-modal-body-box"))).FillWidth().Padding(12, 14)
			body.Children(func() {
				ui.Text(c.Key("result-modal-body"), a.modalBody).FontSize(13).TextColor(p.TextSecondary).LineHeight(1.6)
			})
			ui.Row(c.Key("result-modal-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				if a.modalCfgID != "" {
					if appBtn(c, p, "result-modal-view", "查看部署过程", btnOpts{kind: btnSecondary, icon: iconTerminal}).Clicked() {
						cfgID, runID := a.modalCfgID, a.modalRunID
						a.closeResultModal()
						a.navTab = 0
						for _, cf := range a.configs {
							if cf.ID == cfgID {
								a.openDetail(cf)
								a.detail.tab = 0
								a.detail.logView = 0
								if runID != "" {
									a.detail.runID = runID
									a.loadRunLog(runID)
								}
								break
							}
						}
					}
				}
				ui.Box(c.Key("result-modal-sp")).Grow(1)
				if appBtn(c, p, "result-modal-close", "知道了", btnOpts{kind: btnPrimary}).Clicked() {
					a.closeResultModal()
				}
			})
		})
	})
	if m.Dismissed() && a.modalOpen {
		a.closeResultModal()
	}
}

// notifyCard 设置页“系统通知”卡片：选择任务结束/失败时的提示方式，并可发送测试弹窗。
func (a *App) notifyCard(c *ui.Context, p appPalette) {
	idx := 0
	for i, mode := range notifyModes {
		if mode == a.setNotifyMode {
			idx = i
			break
		}
	}

	card := p.card(ui.Column(c.Key("notify-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("notify-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "notify-sec", "系统通知", "任务结束或失败时进行弹窗提示，可自定义通知方式", iconWifi).Grow(1)
			if appBtn(c, p, "notify-test", "发送测试弹窗", btnOpts{kind: btnSecondary, icon: iconPlay, small: true, tip: "按当前选择的方式发送一条测试弹窗"}).Clicked() {
				switch a.setNotifyMode {
				case "off":
					a.toast("当前已关闭结果通知，未发送测试弹窗", false)
				case "popup":
					notify.Show(true, "✅ 测试弹窗", "这是一条来自 Deploy Toolkit 的测试弹窗。", notify.WindowsPopup)
				case "toast":
					notify.Show(true, "✅ 测试弹窗", "这是一条来自 Deploy Toolkit 的测试弹窗。", notify.Toast)
				default:
					a.modalOpen = true
					a.modalOK = true
					a.modalTitle = "测试弹窗"
					a.modalBody = "这是一条来自 Deploy Toolkit 的测试弹窗。\n任务结束或失败时，会这样提醒你。"
					a.modalRunID = ""
					a.modalCfgID = ""
				}
			}
		})

		ui.Row(c.Key("notify-row")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c.Key("notify-label"), "通知方式").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			seg := ui.SegmentedBase(c.Key("notify-seg"), &idx, len(notifyModes))
			seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("通知方式").Shrink(0).Children(func() {
				for i, label := range notifyModeLabels {
					s := seg.Segment(i).Padding(5, 14).Radius(8).FocusRing(false)
					on := i == idx
					if on {
						s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border).Shadow(0, 1, 2, 0, p.Shadow)
					} else {
						s.TextColor(p.TextMuted)
						if s.Hovered() {
							s.TextColor(p.TextSecondary)
						}
					}
					s.Children(func() {
						ui.Text(c, label).FontSize(12.5).SingleLine()
					})
				}
			})
		})

		desc := "应用内弹窗：任务结束或失败时弹出结果弹窗，可直接点击「查看部署过程」跳转到日志。"
		switch a.setNotifyMode {
		case "popup":
			desc = "Windows 弹窗：调用系统原生 MessageBox，最小化或切换到其他窗口时也能看到，需要点「确定」关闭。"
		case "toast":
			desc = "系统 Toast：通过 Windows 通知中心弹出横幅，不抢焦点、不打断操作；系统关闭通知或发送失败时自动回退为 Windows 弹窗。"
		case "off":
			desc = "关闭：任务结束或失败时不弹窗，仅在应用内保留底部提示条与部署日志。"
		}
		ui.Text(c.Key("notify-desc"), desc).FontSize(11.5).TextColor(p.TextMuted).MaxLines(2)
		if a.serviceRunning() {
			ui.Text(c.Key("notify-svc-note"), "后台服务运行中：服务进程内无法显示桌面通知（应用内弹窗 / Windows 弹窗 / Toast），仅 Webhook 通知渠道生效。").
				FontSize(11.5).TextColor(p.WarningText)
		}
	})

	// 分段控件切换：立即保存并持久化
	if idx >= 0 && idx < len(notifyModes) && notifyModes[idx] != a.setNotifyMode {
		a.setNotifyMode = notifyModes[idx]
		_ = a.store.SetSetting("notify_mode", a.setNotifyMode)
		a.invalidate()
	}
}
