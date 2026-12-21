// service_ui.go 设置页「后台服务」卡片、安装/卸载确认弹窗与全局「后台服务运行中」横幅。
package ui

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/svcdir"
	"deploy-toolkit-go/internal/winservice"
)

// serviceInstallForm 安装确认弹窗的表单字段。
type serviceInstallForm struct {
	Migrate   bool   // 是否迁移当前桌面数据
	StartType string // delayed | auto | manual
	Account   string // LocalSystem | LocalService
}

// serviceSnap 后台服务状态的只读快照（渲染前加锁拷贝）。
type serviceSnap struct {
	loaded    bool
	state     string
	startType string
	account   string
	pid       uint32
	ready     bool
	version   string
	startedAt string
	dataDir   string
	err       string
	busy      string
	actionErr string
}

func (a *App) serviceSnapshot() serviceSnap {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := serviceSnap{
		loaded: a.svcLoaded, state: a.svcState, startType: a.svcStartType, account: a.svcAccount,
		pid: a.svcPID, ready: a.svcReady, version: a.svcVersion, startedAt: a.svcStartedAt,
		dataDir: a.svcDataDir, err: a.svcErr, busy: a.svcBusy, actionErr: a.svcActionErr,
	}
	if s.state == "" {
		s.state = "unknown"
	}
	if s.startType == "" {
		s.startType = "unknown"
	}
	if s.account == "" {
		s.account = "unknown"
	}
	if s.dataDir == "" {
		s.dataDir = svcdir.Service()
	}
	if !s.loaded {
		s.state = "loading"
	}
	return s
}

// serviceRunning 后台服务当前是否运行中（GUI 进入只读管理前端）。
func (a *App) serviceRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.svcState == "running"
}

// writeBlocked 服务运行中拦截写操作并提示；返回 true 表示已拦截。
func (a *App) writeBlocked() bool {
	if a.serviceRunning() {
		a.toast("后台服务运行中，请先停止服务后再修改", false)
		return true
	}
	return false
}

// serviceBanner 全局横幅：后台服务运行中时展示在内容区顶部。
func (a *App) serviceBanner(c *ui.Context, p appPalette) {
	row := ui.Row(c.Key("svc-banner")).FillWidth().Padding(8, 12).Radius(8).Gap(8).AlignItems(ui.Center).
		Background(p.AccentSoft).Border(1, p.AccentBorder)
	row.Children(func() {
		ui.Icon(c, iconInfo).FontSize(14).TextColor(p.AccentTextSoft).Shrink(0)
		ui.Text(c.Key("svc-banner-text"), "后台服务运行中（DeployToolkit）· 部署与定时任务由服务执行；桌面端为只读管理前端，系统通知不可用").
			FontSize(12.5).TextColor(p.AccentTextSoft).SingleLine().Grow(1)
		if appBtn(c, p, "svc-banner-go", "查看服务设置", btnOpts{kind: btnGhost, small: true}).Clicked() {
			a.navTab = 3
			a.settingsTab = 4 // 后台服务位于「设置 → 维护」页签
			a.svcModal = ""
		}
	})
}

// stateColor 返回状态点与状态文字颜色。
func serviceStateColors(p appPalette, state string) (dot ui.Color, text ui.Color) {
	switch state {
	case "running":
		return p.Success, p.SuccessText
	case "start_pending", "stop_pending":
		return p.Warning, p.WarningText
	case "paused", "unknown", "error":
		return p.Danger, p.DangerText
	default:
		return p.TextMuted, p.TextSecondary
	}
}

// serviceCard 设置页「后台服务」卡片（Windows 服务安装 / 启停 / 卸载 / 状态展示）。
func (a *App) serviceCard(c *ui.Context, p appPalette) {
	snap := a.serviceSnapshot()

	card := p.card(ui.Column(c.Key("set-service"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("svc-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "svc-sec", "后台服务", "以 Windows 服务方式常驻运行，关闭窗口或注销后定时任务照常执行", iconServer).Grow(1)
			if winservice.Supported() {
				if appBtn(c, p, "svc-refresh", "刷新", btnOpts{kind: btnSecondary, icon: iconRefresh, small: true, disabled: snap.busy != "", tip: "重新查询服务状态"}).Clicked() {
					a.send(&events.ServiceStatusCmd{})
				}
			}
		})

		if !winservice.Supported() {
			ui.Text(c.Key("svc-unsupported"), "当前系统不支持 Windows 服务模式。").FontSize(12.5).TextColor(p.TextMuted)
			return
		}

		// 启动中 / 停止中：每 1.5s 自动重查一次状态
		if (snap.state == "start_pending" || snap.state == "stop_pending") && time.Now().After(a.svcNextPoll) {
			a.svcNextPoll = time.Now().Add(1500 * time.Millisecond)
			a.send(&events.ServiceStatusCmd{})
		}

		dot, stateFg := serviceStateColors(p, snap.state)
		panel := p.inset(ui.Column(c.Key("svc-panel"))).FillWidth().Padding(14, 16).Gap(8)
		panel.Children(func() {
			// 第一行：状态点 + 状态词 + 服务元信息
			ui.Row(c.Key("svc-line1")).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c.Key("svc-dot")).Size(9, 9).Radius(999).Background(dot).Shrink(0)
				stateLabel := winservice.StateText(snap.state)
				if !snap.loaded {
					stateLabel = "查询中…"
				}
				ui.Text(c.Key("svc-state"), stateLabel).FontSize(14).Bold().TextColor(stateFg).Shrink(0)
				meta := "服务 " + winservice.ServiceName
				if snap.loaded && snap.state != "not_installed" {
					account := snap.account
					if account == "" || account == "unknown" {
						account = "LocalSystem"
					}
					meta += " · " + winservice.StartTypeText(snap.startType) + " · " + account
				}
				ui.Text(c.Key("svc-meta"), meta).FontSize(12).TextColor(p.TextMuted).SingleLine()
			})

			// 第二行：数据目录
			ui.Text(c.Key("svc-datadir"), "数据目录 "+snap.dataDir).FontSize(12).TextColor(p.TextSecondary).SingleLine().Tooltip(snap.dataDir)

			// 第三行：状态说明 / ready 信息
			desc, descColor := serviceDesc(snap, p)
			ui.Text(c.Key("svc-desc"), desc).FontSize(12).TextColor(descColor).SingleLine().Tooltip(desc)

			// 操作按钮行（右对齐）
			ui.Row(c.Key("svc-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c.Key("svc-actions-sp")).Grow(1)
				disabled := snap.busy != ""
				logsBtn := appBtn(c, p, "svc-logs", "查看服务日志", btnOpts{kind: btnSecondary, small: true, icon: iconFolder, disabled: disabled, tip: "打开服务数据目录下的 logs 文件夹"})
				if logsBtn.Clicked() {
					dir := filepath.Join(snap.dataDir, "logs")
					if err := openFolder(dir); err != nil {
						a.toast("打开日志目录失败："+err.Error(), false)
					}
				}
				busyLabel := func(action, label string) string {
					if snap.busy == action {
						return "处理中…"
					}
					return label
				}
				startAction := func(action string) {
					a.mu.Lock()
					a.svcBusy = action
					a.svcActionErr = ""
					a.mu.Unlock()
					a.send(&events.ServiceActionCmd{Action: action})
				}
				switch snap.state {
				case "loading":
					// 尚未取得首次状态：不展示操作按钮
				case "not_installed":
					if appBtn(c, p, "svc-install-open", "安装为 Windows 服务", btnOpts{kind: btnPrimary, icon: iconDownload, disabled: disabled}).Clicked() {
						a.mu.Lock()
						a.svcModal = "install"
						a.svcActionErr = ""
						a.mu.Unlock()
						if a.svcInstall.StartType == "" {
							a.svcInstall.StartType = "delayed"
						}
						if a.svcInstall.Account == "" {
							a.svcInstall.Account = "LocalSystem"
						}
					}
				case "stopped":
					if appBtn(c, p, "svc-start", busyLabel("start", "启动服务"), btnOpts{kind: btnPrimary, icon: iconPlay, disabled: disabled}).Clicked() {
						startAction("start")
					}
					if appBtn(c, p, "svc-uninstall-open", "卸载服务", btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: disabled}).Clicked() {
						a.mu.Lock()
						a.svcModal = "uninstall"
						a.svcPurge = false
						a.svcActionErr = ""
						a.mu.Unlock()
					}
				case "running":
					if appBtn(c, p, "svc-stop", busyLabel("stop", "停止服务"), btnOpts{kind: btnSecondary, icon: iconPower, disabled: disabled}).Clicked() {
						startAction("stop")
					}
					if appBtn(c, p, "svc-restart", busyLabel("restart", "重启服务"), btnOpts{kind: btnPrimary, icon: iconRefresh, disabled: disabled}).Clicked() {
						startAction("restart")
					}
					if appBtn(c, p, "svc-uninstall-open", "卸载服务", btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: disabled}).Clicked() {
						a.mu.Lock()
						a.svcModal = "uninstall"
						a.svcPurge = false
						a.svcActionErr = ""
						a.mu.Unlock()
					}
				case "start_pending", "stop_pending":
					ui.Text(c.Key("svc-pending-text"), busyLabel("", "等待服务状态变更…")).FontSize(12).TextColor(p.TextMuted)
				default:
					// paused / unknown / error
					if appBtn(c, p, "svc-restart", busyLabel("restart", "重启服务"), btnOpts{kind: btnPrimary, icon: iconRefresh, disabled: disabled}).Clicked() {
						startAction("restart")
					}
					if appBtn(c, p, "svc-uninstall-open", "卸载服务", btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: disabled}).Clicked() {
						a.mu.Lock()
						a.svcModal = "uninstall"
						a.svcPurge = false
						a.svcActionErr = ""
						a.mu.Unlock()
					}
				}
			})
		})

		// 开机自动启动开关行（delayed_auto/auto ↔ manual）；仅已安装且空闲时可切换
		installed := snap.loaded && snap.state != "not_installed" && snap.state != "unknown" && snap.state != "loading"
		canToggle := installed && snap.busy == ""
		autoOn := installed && (snap.startType == "delayed_auto" || snap.startType == "auto")
		autoPtr := autoOn
		autoDesc := "修改后立即应用到已安装的服务；关闭则改为手动启动"
		if !installed {
			autoDesc = "安装服务后可用；修改后立即应用到已安装的服务"
		} else if !canToggle {
			autoDesc = "服务状态变更中，请稍候…"
		}
		settingToggleRow(c, p, "svc-auto", "开机自动启动（延迟启动）", autoDesc, "", &autoPtr)
		// Switch 切换后 autoPtr 与 autoOn 不一致时触发 set-start（仅在空闲时）
		if canToggle && autoPtr != autoOn {
			kind := "manual"
			if autoPtr {
				kind = "delayed"
			}
			a.mu.Lock()
			a.svcBusy = "set-start"
			a.svcActionErr = ""
			a.mu.Unlock()
			a.send(&events.ServiceActionCmd{Action: "set-start", StartType: kind})
		}

		if snap.actionErr != "" {
			ui.Text(c.Key("svc-action-err"), "操作失败："+snap.actionErr).FontSize(12).TextColor(p.DangerText)
		}
		ui.Text(c.Key("svc-hint"), "提示：安装/卸载/启停需要管理员权限，点击后系统将弹出 UAC 确认。").
			FontSize(11.5).TextColor(p.TextMuted)
	})
}

// serviceDesc 状态说明文案与颜色。
func serviceDesc(snap serviceSnap, p appPalette) (string, ui.Color) {
	if !snap.loaded && snap.err == "" {
		return "正在查询 Windows 服务状态…", p.TextMuted
	}
	if snap.err != "" {
		return "状态查询失败：" + snap.err, p.DangerText
	}
	switch snap.state {
	case "running":
		if snap.ready {
			dur := instance.RunningDurationText(snap.startedAt, time.Now())
			parts := ""
			if snap.version != "" {
				parts += "v" + snap.version + " · "
			}
			if snap.pid != 0 {
				parts += fmt.Sprintf("PID %d · ", snap.pid)
			}
			if dur != "" {
				parts += "已运行 " + dur + " · "
			}
			return parts + "服务模式下系统通知不可用", p.TextSecondary
		}
		return "服务运行中，等待就绪信息…", p.TextMuted
	case "stopped":
		return "服务未运行，当前由桌面程序接管。", p.TextMuted
	case "not_installed":
		return "安装后由服务托管执行，数据默认迁移到 " + svcdir.Service(), p.TextMuted
	case "start_pending":
		return "正在启动服务，等待状态变更…", p.TextMuted
	case "stop_pending":
		return "正在停止服务，等待状态变更…", p.TextMuted
	case "paused":
		return "服务已暂停，建议重启服务；仍异常请查看 Windows 事件日志（来源 DeployToolkit）。", p.DangerText
	default:
		return "服务状态异常，建议查看服务日志或 Windows 事件日志（来源 DeployToolkit）。", p.DangerText
	}
}

// serviceModals 安装 / 卸载确认弹窗（全局遮罩，由 view 调用）。
func (a *App) serviceModals(c *ui.Context, p appPalette) {
	if a.svcModal == "" {
		return
	}
	snap := a.serviceSnapshot()
	switch a.svcModal {
	case "install":
		a.serviceInstallModal(c, p, snap)
	case "uninstall":
		a.serviceUninstallModal(c, p, snap)
	}
}

func (a *App) serviceInstallModal(c *ui.Context, p appPalette, snap serviceSnap) {
	open := a.svcModal == "install"
	m := ui.Modal(c, &open, func() {
		busy := snap.busy == "install"
		panel := p.card(ui.Column(c.Key("svc-inst-modal"))).Width(520).Padding(24, 26).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("svc-inst-head")).AlignItems(ui.Center).Gap(10).Children(func() {
				badge := ui.Box(c.Key("svc-inst-badge")).Size(36, 36).Radius(10).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconServer).FontSize(18).TextColor(p.AccentTextSoft) })
				ui.Column(c.Key("svc-inst-titles")).Gap(2).Grow(1).Children(func() {
					ui.Text(c.Key("svc-inst-title"), "安装后台服务").FontSize(16.5).Bold().TextColor(p.Text)
					ui.Text(c.Key("svc-inst-sub"), "以 Windows 服务方式常驻运行，开机自启（无需登录）").FontSize(12).TextColor(p.TextMuted)
				})
			})

			info := p.inset(ui.Column(c.Key("svc-inst-info"))).FillWidth().Padding(10, 12).Gap(4)
			info.Children(func() {
				ui.Text(c.Key("svc-inst-k1"), "服务名："+winservice.ServiceName+"　显示名："+winservice.DisplayName).FontSize(12.5).TextColor(p.TextSecondary)
				ui.Text(c.Key("svc-inst-k2"), "数据目录："+svcdir.Service()).FontSize(12.5).TextColor(p.TextSecondary).SingleLine().Tooltip(svcdir.Service())
			})

			ui.Checkbox(c.Key("svc-inst-migrate"), &a.svcInstall.Migrate, "迁移当前桌面数据（数据库 / 密钥 / 主机指纹 / 日志，不删除原数据）")

			// 启动类型分段
			startVals := []string{"delayed", "auto", "manual"}
			startLabels := []string{"延迟启动", "自动启动", "手动"}
			sIdx := 0
			for i, v := range startVals {
				if v == a.svcInstall.StartType {
					sIdx = i
				}
			}
			ui.Row(c.Key("svc-inst-start-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("svc-inst-start-label"), "启动类型").FontSize(12.5).TextColor(p.TextSecondary).Width(72).Shrink(0)
				seg := ui.SegmentedBase(c.Key("svc-inst-start-seg"), &sIdx, len(startVals))
				seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("启动类型")
				seg.Track.Children(func() {
					for i, label := range startLabels {
						s := seg.Segment(i).Padding(5, 12).Radius(8).FocusRing(false)
						if i == sIdx {
							s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border)
						} else {
							s.TextColor(p.TextMuted)
						}
						s.Children(func() { ui.Text(c, label).FontSize(12.5).SingleLine() })
					}
				})
			})
			if sIdx >= 0 && sIdx < len(startVals) && startVals[sIdx] != a.svcInstall.StartType {
				a.svcInstall.StartType = startVals[sIdx]
			}

			// 运行账户分段
			accVals := []string{"LocalSystem", "LocalService"}
			accLabels := []string{"LocalSystem（推荐）", "LocalService"}
			aIdx := 0
			if a.svcInstall.Account == "LocalService" {
				aIdx = 1
			}
			ui.Row(c.Key("svc-inst-acc-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("svc-inst-acc-label"), "运行账户").FontSize(12.5).TextColor(p.TextSecondary).Width(72).Shrink(0)
				seg := ui.SegmentedBase(c.Key("svc-inst-acc-seg"), &aIdx, len(accVals))
				seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("运行账户")
				seg.Track.Children(func() {
					for i, label := range accLabels {
						s := seg.Segment(i).Padding(5, 12).Radius(8).FocusRing(false)
						if i == aIdx {
							s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border)
						} else {
							s.TextColor(p.TextMuted)
						}
						s.Children(func() { ui.Text(c, label).FontSize(12.5).SingleLine() })
					}
				})
			})
			if aIdx >= 0 && aIdx < len(accVals) && accVals[aIdx] != a.svcInstall.Account {
				a.svcInstall.Account = accVals[aIdx]
			}

			if snap.actionErr != "" {
				ui.Text(c.Key("svc-inst-err"), snap.actionErr).FontSize(12.5).TextColor(p.DangerText)
			}
			ui.Text(c.Key("svc-inst-uac"), "此操作需要管理员权限，点击后请在系统弹窗中确认。").FontSize(12).TextColor(p.TextMuted)

			ui.Row(c.Key("svc-inst-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("svc-inst-sp")).Grow(1)
				if appBtn(c, p, "svc-inst-cancel", "取消", btnOpts{kind: btnGhost, disabled: busy}).Clicked() {
					a.svcModal = ""
				}
				label := "安装并启动"
				if busy {
					label = "处理中…"
				}
				if appBtn(c, p, "svc-inst-confirm", label, btnOpts{kind: btnPrimary, icon: iconDownload, disabled: busy}).Clicked() {
					a.mu.Lock()
					a.svcBusy = "install"
					a.svcActionErr = ""
					a.mu.Unlock()
					a.send(&events.ServiceActionCmd{
						Action:    "install",
						DataDir:   svcdir.Service(),
						Migrate:   a.svcInstall.Migrate,
						StartType: a.svcInstall.StartType,
						Account:   a.svcInstall.Account,
					})
				}
			})
		})
	})
	if m.Dismissed() && a.svcModal == "install" && snap.busy != "install" {
		a.svcModal = ""
	}
}

func (a *App) serviceUninstallModal(c *ui.Context, p appPalette, snap serviceSnap) {
	open := a.svcModal == "uninstall"
	m := ui.Modal(c, &open, func() {
		busy := snap.busy == "uninstall"
		panel := p.card(ui.Column(c.Key("svc-uninst-modal"))).Width(500).Padding(24, 26).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("svc-uninst-head")).AlignItems(ui.Center).Gap(10).Children(func() {
				badge := ui.Box(c.Key("svc-uninst-badge")).Size(36, 36).Radius(10).Background(p.DangerSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconTrash).FontSize(17).TextColor(p.DangerText) })
				ui.Column(c.Key("svc-uninst-titles")).Gap(2).Grow(1).Children(func() {
					ui.Text(c.Key("svc-uninst-title"), "卸载后台服务").FontSize(16.5).Bold().TextColor(p.Text)
					ui.Text(c.Key("svc-uninst-sub"), "服务将被停止并移除，定时任务在服务模式下不再执行").FontSize(12).TextColor(p.TextMuted)
				})
			})
			body := p.inset(ui.Column(c.Key("svc-uninst-body"))).FillWidth().Padding(10, 12).Gap(4)
			body.Children(func() {
				ui.Text(c.Key("svc-uninst-text"), "数据目录 "+snap.dataDir+" 默认保留；勾选“同时删除数据”才会清除。").FontSize(12.5).TextColor(p.TextSecondary).LineHeight(1.6)
			})
			ui.Checkbox(c.Key("svc-uninst-purge"), &a.svcPurge, "同时删除数据目录（配置、主机、运行记录与日志将全部清除）")
			if snap.actionErr != "" {
				ui.Text(c.Key("svc-uninst-err"), snap.actionErr).FontSize(12.5).TextColor(p.DangerText)
			}
			ui.Row(c.Key("svc-uninst-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("svc-uninst-sp")).Grow(1)
				if appBtn(c, p, "svc-uninst-cancel", "取消", btnOpts{kind: btnGhost, disabled: busy}).Clicked() {
					a.svcModal = ""
				}
				label := "卸载"
				if busy {
					label = "处理中…"
				}
				if a.svcPurge {
					label = "卸载并删除数据"
					if busy {
						label = "处理中…"
					}
				}
				if appBtn(c, p, "svc-uninst-confirm", label, btnOpts{kind: btnDanger, icon: iconTrash, disabled: busy}).Clicked() {
					a.mu.Lock()
					a.svcBusy = "uninstall"
					a.svcActionErr = ""
					a.mu.Unlock()
					a.send(&events.ServiceActionCmd{Action: "uninstall", DataDir: snap.dataDir, Purge: a.svcPurge})
				}
			})
		})
	})
	if m.Dismissed() && a.svcModal == "uninstall" && snap.busy != "uninstall" {
		a.svcModal = ""
	}
}
