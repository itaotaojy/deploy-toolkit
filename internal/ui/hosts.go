// hosts.go 实现主机管理页：主机列表、连通性测试、新增/编辑/删除与凭据表单。
package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// hostsPage 主机管理页：标题区 + 内联编辑器（可选）+ 两列主机卡片。
func (a *App) hostsPage(c *ui.Context) {
	t := c.Theme()
	p := paletteFor(t.Dark)

	a.mu.Lock()
	// 拷出主机列表与测试结果的深拷贝：渲染过程中后台 HostTestResult 事件会写 a.testResult，
	// 若直接共享同一个 map 会在渲染读取时触发 “concurrent map read and map write” 导致进程崩溃。
	hosts := append([]model.Host(nil), a.hosts...)
	results := make(map[string]string, len(a.testResult))
	for k, v := range a.testResult {
		results[k] = v
	}
	resultOK := make(map[string]bool, len(a.testResultOK))
	for k, v := range a.testResultOK {
		resultOK[k] = v
	}
	commands := append([]string(nil), a.savedCommands...)
	editing := a.editingHost
	hostsTab := a.hostsTab
	probeRunning := a.probeRunning
	probeTotal, probeDone, probeOK, probeFail := a.probeTotal, a.probeDone, a.probeOK, a.probeFail
	a.mu.Unlock()

	ui.Column(c.Key("hosts-page")).Grow(1).FillWidth().Gap(16).Children(func() {
		// ---------- 头部：标题 + 数量 + 新增按钮 ----------
		ui.Row(c.Key("host-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			pageTitle(c, p, "host-title", "主机", "")
			// 标题旁一行摘要：主机数量 + 最近一次探测结果（探测进行中额外显示进度条）
			summary := fmt.Sprintf("共 %d 台主机", len(hosts))
			if hostsTab == "hosts" && probeTotal > 0 && !probeRunning {
				summary = fmt.Sprintf("%d 台 · 在线 %d · 异常 %d", len(hosts), probeOK, probeFail)
			} else if hostsTab == "hosts" && probeRunning {
				summary = fmt.Sprintf("%d 台 · 探测中 %d/%d", len(hosts), probeDone, probeTotal)
			}
			ui.Text(c.Key("host-summary"), summary).FontSize(12.5).TextColor(p.TextMuted).SingleLine()
			ui.Box(c.Key("host-spacer")).Grow(1)
			if hostsTab == "hosts" {
				if appBtn(c, p, "host-probe-all", "探测全部", btnOpts{kind: btnSecondary, icon: iconWifi, disabled: probeRunning || len(hosts) == 0, tip: "并发测试全部主机的 SSH 连通性"}).Clicked() {
					a.send(&events.ProbeAllHostsCmd{})
				}
				opts := btnOpts{kind: btnPrimary, icon: iconPlus}
				if editing {
					opts = btnOpts{kind: btnSecondary, icon: iconPlus}
				}
				if appBtn(c, p, "host-new", "新增主机", opts).Clicked() {
					a.newHostForm()
				}
				popoverMenu(c, p, "hosts", &a.hostsMoreOpen, []menuDef{
					{label: "导入主机", icon: iconArrowUp, fn: func() { a.importData(transferHosts) }},
					{label: "导出主机", icon: iconDownload, fn: func() { a.exportData(transferHosts) }},
				}, "更多操作")
			} else {
				popoverMenu(c, p, "commands", &a.hostsMoreOpen, []menuDef{
					{label: "导入命令", icon: iconArrowUp, fn: func() { a.importData(transferCommands) }},
					{label: "导出命令", icon: iconDownload, fn: func() { a.exportData(transferCommands) }},
				}, "更多操作")
			}
		})

		// ---------- 页签：主机 / 命令库 ----------
		tabRow := ui.Row(c.Key("host-tabs")).Gap(8).AlignItems(ui.Center)
		tabRow.Children(func() {
			hostsTabBtn := pillTab(c, p, "host-tab-hosts", hostsTab == "hosts")
			hostsTabBtn.Children(func() {
				ui.Text(c.Key("host-tab-hosts-text"), fmt.Sprintf("主机 %d", len(hosts))).FontSize(13).SingleLine()
			})
			if hostsTabBtn.Clicked() {
				a.mu.Lock()
				a.hostsTab = "hosts"
				a.mu.Unlock()
			}
			commandsTabBtn := pillTab(c, p, "host-tab-commands", hostsTab == "commands")
			commandsTabBtn.Children(func() {
				ui.Text(c.Key("host-tab-commands-text"), fmt.Sprintf("命令库 %d", len(commands))).FontSize(13).SingleLine()
			})
			if commandsTabBtn.Clicked() {
				a.mu.Lock()
				a.hostsTab = "commands"
				a.mu.Unlock()
			}
		})

		if hostsTab == "commands" {
			a.commandLibraryPage(c, p, commands)
			return
		}

		// ---------- 批量探测进度条（仅探测进行中显示；完成后的结果见标题旁摘要） ----------
		if probeRunning {
			a.probeStatusBar(c, p, probeRunning, probeTotal, probeDone, probeOK, probeFail)
		}

		// ---------- 内联编辑器 ----------
		if editing {
			a.hostEditor(c, t, p)
		}

		a.hostBulkToolbar(c, p, hosts, probeRunning)

		// ---------- 空状态 ----------
		if len(hosts) == 0 {
			emptyState(c, p, "host-empty", iconServer, "尚未添加主机", "点击右上角「新增主机」，添加第一台可部署的远程主机。")
			return
		}

		// ---------- 主机卡片：两列网格（minWidth=430），每张卡片含名称、连接信息与测试状态 ----------
		ui.GridView(c.Key("host-grid"), &a.hostGrid, len(hosts), 540, 94, func(i int) {
			h := hosts[i]
			a.hostCard(c, p, h, results[h.ID], resultOK[h.ID], probeRunning, a.selectedHostIDs[h.ID])
		}).Grow(1).FillWidth().Gap(12)
	})
}

// hostBulkToolbar 主机批量选择工具栏：勾选任意主机后才出现（未勾选时不占位）。
func (a *App) hostBulkToolbar(c *ui.Context, p appPalette, hosts []model.Host, probeRunning bool) {
	if len(hosts) == 0 || len(a.selectedHostIDs) == 0 {
		return
	}
	selectable := make([]model.Host, 0, len(hosts))
	for _, h := range hosts {
		if !probeRunning {
			selectable = append(selectable, h)
		}
	}
	allSelected := len(selectable) > 0 && len(a.selectedHostIDs) == len(selectable)

	ui.Row(c.Key("host-bulk-bar")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		allBox := ui.Checkbox(c.Key("host-select-all"), &allSelected, "全选")
		if allBox.Changed() {
			if allSelected {
				for _, h := range selectable {
					a.selectedHostIDs[h.ID] = true
				}
			} else {
				a.selectedHostIDs = map[string]bool{}
			}
		}
		ui.Text(c.Key("host-selected-count"), fmt.Sprintf("已选 %d 台", len(a.selectedHostIDs))).FontSize(12.5).TextColor(p.TextSecondary)
		ui.Box(c.Key("host-bulk-spacer")).Grow(1)
		if appBtn(c, p, "host-bulk-clear", "清空", btnOpts{kind: btnGhost, small: true, disabled: len(a.selectedHostIDs) == 0}).Clicked() {
			a.selectedHostIDs = map[string]bool{}
		}
		label := fmt.Sprintf("删除 %d 台", len(a.selectedHostIDs))
		if appBtn(c, p, "host-bulk-delete", label, btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: len(a.selectedHostIDs) == 0 || probeRunning, tip: "删除勾选的主机"}).Clicked() {
			a.deleteSelectedHosts()
		}
	})
}

// deleteSelectedHosts 批量删除勾选的主机。
func (a *App) deleteSelectedHosts() {
	if a.writeBlocked() {
		return
	}
	if len(a.selectedHostIDs) == 0 {
		return
	}
	deleted, failed := 0, 0
	for id := range a.selectedHostIDs {
		if err := a.store.DeleteHost(id); err != nil {
			failed++
			continue
		}
		deleted++
	}
	a.selectedHostIDs = map[string]bool{}
	a.post(a.reloadSnapshots)
	switch {
	case deleted == 0:
		a.toast("主机删除失败", false)
	case failed > 0:
		a.toast(fmt.Sprintf("已删除 %d 台，%d 台失败", deleted, failed), false)
	default:
		a.toast(fmt.Sprintf("已删除 %d 台主机", deleted), true)
	}
}

// probeStatusBar 批量探测进度条：展示总数、已完成、成功、失败与当前状态。
func (a *App) probeStatusBar(c *ui.Context, p appPalette, running bool, total, done, ok, fail int) {
	state := "探测中"
	stateColor := p.AccentTextSoft
	bg := p.AccentSoft
	if !running {
		state = "探测完成"
		stateColor = p.SuccessText
		bg = p.SuccessSoft
	}
	bar := p.card(ui.Row(c.Key("probe-status"))).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
	bar.Children(func() {
		ui.Box(c.Key("probe-dot")).Size(8, 8).Radius(4).Background(bg)
		ui.Text(c.Key("probe-state"), state).FontSize(13).FontWeight(600).TextColor(stateColor)
		ui.Text(c.Key("probe-progress"), fmt.Sprintf("%d/%d 台", done, total)).FontSize(12.5).TextColor(p.TextSecondary)
		ui.Box(c.Key("probe-spacer")).Grow(1)
		chip(c, "probe-ok", fmt.Sprintf("成功 %d", ok), p.SuccessText, p.SuccessSoft, true)
		chip(c, "probe-fail", fmt.Sprintf("失败 %d", fail), p.DangerText, p.DangerSoft, true)
	})
}

// commandLibraryPage 命令库管理：新增、复用命令、删除历史命令。
func (a *App) commandLibraryPage(c *ui.Context, p appPalette, commands []string) {
	ui.Column(c.Key("cmd-lib-page")).Grow(1).FillWidth().Gap(12).Children(func() {
		addCard := p.card(ui.Column(c.Key("cmd-add-card"))).FillWidth().Gap(10).Padding(14, 16)
		addCard.Children(func() {
			sectionTitle(c, p, "cmd-add-head", "复用命令", "保存常用上传后命令，部署目标中可直接填入", iconTerminal)
			ui.Row(c.Key("cmd-add-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.TextInput(c.Key("cmd-draft"), &a.cmdDraft).Placeholder("例如 systemctl restart app.jar 或 /opt/app/restart.sh").Grow(1).Font("monospace").FontSize(12.5)
				if appBtn(c, p, "cmd-save", "保存命令", btnOpts{kind: btnPrimary, icon: iconSave, small: true}).Clicked() {
					a.saveDraftCommand()
				}
			})
		})

		if len(commands) == 0 {
			emptyState(c, p, "cmd-empty", iconTerminal, "命令库为空", "保存常用重启/脚本命令后，可在部署目标中快速选择。")
			return
		}

		a.cmdBulkToolbar(c, p, commands)

		// 命令数量较多时，列表区域独立纵向滚动；顶部“保存命令”卡片保持固定。
		ui.Scroll(c.Key("cmd-list-scroll")).Grow(1).FillWidth().Children(func() {
			ui.Column(c.Key("cmd-list")).FillWidth().Gap(8).Children(func() {
				for i, cmd := range commands {
					cmd := cmd
					row := p.card(ui.Row(c.Key("cmd-row-"+strconv.Itoa(i)))).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
					row.Children(func() {
						checked := a.selectedCmdIDs[cmd]
						ui.Checkbox(c.Key("cmd-check-"+strconv.Itoa(i)), &checked, "")
						if checked {
							a.selectedCmdIDs[cmd] = true
						} else {
							delete(a.selectedCmdIDs, cmd)
						}
						tile(c, p, "cmd-tile-"+strconv.Itoa(i), "", iconTerminal, p.AccentTextSoft, p.AccentSoft)
						ui.Text(c.Key("cmd-text-"+strconv.Itoa(i)), cmd).FontSize(12.5).Font("monospace").TextColor(p.Text).Grow(1).Tooltip(cmd)
						if appBtn(c, p, "cmd-del-"+strconv.Itoa(i), "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash}).Clicked() {
							if err := a.store.DeleteSavedCommand(cmd); err != nil {
								a.toast("删除命令失败: "+err.Error(), false)
								return
							}
							delete(a.selectedCmdIDs, cmd)
							a.post(a.reloadSnapshots)
							a.toast("命令已删除", true)
						}
					})
				}
			})
		})
	})
}

// cmdBulkToolbar 命令库批量选择工具栏：全选、已选数量、清空与批量删除。
func (a *App) cmdBulkToolbar(c *ui.Context, p appPalette, commands []string) {
	allSelected := len(commands) > 0 && len(a.selectedCmdIDs) == len(commands)

	ui.Row(c.Key("cmd-bulk-bar")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		allBox := ui.Checkbox(c.Key("cmd-select-all"), &allSelected, "全选")
		if allBox.Changed() {
			if allSelected {
				for _, cmd := range commands {
					a.selectedCmdIDs[cmd] = true
				}
			} else {
				a.selectedCmdIDs = map[string]bool{}
			}
		}
		ui.Text(c.Key("cmd-selected-count"), fmt.Sprintf("已选 %d 条", len(a.selectedCmdIDs))).FontSize(12.5).TextColor(p.TextSecondary)
		ui.Box(c.Key("cmd-bulk-spacer")).Grow(1)
		if appBtn(c, p, "cmd-bulk-clear", "清空", btnOpts{kind: btnGhost, small: true, disabled: len(a.selectedCmdIDs) == 0}).Clicked() {
			a.selectedCmdIDs = map[string]bool{}
		}
		label := fmt.Sprintf("删除 %d 条", len(a.selectedCmdIDs))
		if appBtn(c, p, "cmd-bulk-delete", label, btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: len(a.selectedCmdIDs) == 0, tip: "删除勾选的命令"}).Clicked() {
			a.deleteSelectedCommands()
		}
	})
}

// deleteSelectedCommands 批量删除勾选的命令库条目。
func (a *App) deleteSelectedCommands() {
	if a.writeBlocked() {
		return
	}
	if len(a.selectedCmdIDs) == 0 {
		return
	}
	deleted, failed := 0, 0
	for cmd := range a.selectedCmdIDs {
		if err := a.store.DeleteSavedCommand(cmd); err != nil {
			failed++
			continue
		}
		deleted++
	}
	a.selectedCmdIDs = map[string]bool{}
	a.post(a.reloadSnapshots)
	switch {
	case deleted == 0:
		a.toast("命令删除失败", false)
	case failed > 0:
		a.toast(fmt.Sprintf("已删除 %d 条，%d 条失败", deleted, failed), false)
	default:
		a.toast(fmt.Sprintf("已删除 %d 条命令", deleted), true)
	}
}

// saveDraftCommand 把命令库草稿保存到 SQLite，并刷新界面快照。
func (a *App) saveDraftCommand() {
	if a.writeBlocked() {
		return
	}
	cmd := strings.TrimSpace(a.cmdDraft)
	if cmd == "" {
		a.toast("命令内容不能为空", false)
		return
	}
	if err := a.store.AddSavedCommand(cmd); err != nil {
		a.toast("保存命令失败: "+err.Error(), false)
		return
	}
	a.mu.Lock()
	a.cmdDraft = ""
	a.mu.Unlock()
	a.post(a.reloadSnapshots)
	a.toast("命令已保存", true)
}

// saveCurrentCommand 保存详情页当前产物命令到命令库（复用）。
func (a *App) saveCurrentCommand(cmd string) {
	if a.writeBlocked() {
		return
	}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		a.toast("命令内容不能为空", false)
		return
	}
	if err := a.store.AddSavedCommand(cmd); err != nil {
		a.toast("保存命令失败: "+err.Error(), false)
		return
	}
	a.post(a.reloadSnapshots)
	a.toast("命令已加入命令库", true)
}

// hostCard 单台主机卡片：选择框 + 图标块 + 名称/标签 + 连接信息 + 测试状态 + 操作按钮。
func (a *App) hostCard(c *ui.Context, p appPalette, h model.Host, result string, ok bool, probeRunning, selected bool) {
	auth := h.AuthType
	authLabel := "密码认证"
	if auth == "private_key" {
		authLabel = "密钥认证"
	}

	row := p.cardInteractive(ui.Row(c.Key("host-"+h.ID))).Grow(1).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
		if probeRunning {
			ui.Box(c.Key("host-check-sp-"+h.ID)).Size(20, 20)
		} else {
			checked := selected
			ui.Checkbox(c.Key("host-check-"+h.ID), &checked, "")
			if checked {
				a.selectedHostIDs[h.ID] = true
			} else {
				delete(a.selectedHostIDs, h.ID)
			}
		}

		tile(c, p, "host-tile-"+h.ID, "", iconServer, p.AccentTextSoft, p.AccentSoft)

		// 中间信息区
		ui.Column(c.Key("host-info-" + h.ID)).Grow(1).Gap(4).Children(func() {
			// 第一行：名称 + 标签胶囊
			ui.Row(c.Key("host-name-row-" + h.ID)).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c.Key("host-name-"+h.ID), h.Name).FontSize(14.5).Bold().TextColor(p.Text).SingleLine().
					MaxWidth(240).Tooltip(h.Name)
				if h.Tag != "" {
					chip(c, "host-tag-"+h.ID, h.Tag, p.AccentTextSoft, p.AccentSoft, false)
				}
			})
			// 第二行：地址:端口 · 用户名 · 认证方式
			ui.Row(c.Key("host-addr-row-" + h.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c.Key("host-addr-"+h.ID), h.Host+":"+strconv.FormatInt(h.Port, 10)).FontSize(12).Font("monospace").TextColor(p.TextSecondary).SingleLine()
				ui.Text(c.Key("host-sep1-"+h.ID), "·").FontSize(12).TextColor(p.TextMuted)
				ui.Text(c.Key("host-user-"+h.ID), h.Username).FontSize(12).TextColor(p.TextMuted).SingleLine()
				ui.Text(c.Key("host-sep2-"+h.ID), "·").FontSize(12).TextColor(p.TextMuted)
				ui.Text(c.Key("host-auth-"+h.ID), authLabel).FontSize(12).TextColor(p.TextMuted).SingleLine()
			})
			// 第三行：连通性测试状态（未测试也占位，保证卡片高度一致）
			ui.Row(c.Key("host-result-row-" + h.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
				if probeRunning && result == "" {
					ui.Box(c.Key("host-result-dot-"+h.ID)).Size(6, 6).Radius(3).Background(p.Accent)
					ui.Text(c.Key("host-result-"+h.ID), "探测中…").FontSize(12).TextColor(p.AccentTextSoft).SingleLine()
				} else if result == "" {
					ui.Box(c.Key("host-result-dot-"+h.ID)).Size(6, 6).Radius(3).Border(1, p.TextMuted)
					ui.Text(c.Key("host-result-"+h.ID), "未测试").FontSize(12).TextColor(p.TextMuted).SingleLine()
				} else {
					hostResultBadge(c, p, h.ID, result, ok)
				}
			})
		})

		// 右侧操作区：测试（次级）/ 编辑（幽灵）/ 删除（危险，悬停才显红底）
		ui.Row(c.Key("host-actions-" + h.ID)).Gap(2).AlignItems(ui.Center).Children(func() {
			if appBtn(c, p, "test-"+h.ID, "测试", btnOpts{kind: btnSecondary, icon: iconWifi, small: true, tip: "测试 SSH 连通性"}).Clicked() {
				a.send(&events.TestHostCmd{HostID: h.ID})
			}
			if appBtn(c, p, "edit-"+h.ID, "编辑", btnOpts{kind: btnGhost, icon: iconPencil, small: true}).Clicked() {
				a.editHostForm(h)
			}
			if appBtn(c, p, "del-"+h.ID, "删除", btnOpts{kind: btnDanger, icon: iconTrash, small: true}).Clicked() {
				if err := a.store.DeleteHost(h.ID); err == nil {
					delete(a.selectedHostIDs, h.ID)
					a.post(a.reloadSnapshots)
				}
			}
		})
	})
}

// hostResultBadge 探测结果徽章：成功绿底、失败红底的柔和胶囊，文案由结果归类，原始错误作为提示。
func hostResultBadge(c *ui.Context, p appPalette, hostID, result string, ok bool) {
	label, fg, bg, detail := hostResultStyle(p, result, ok)
	badge := ui.Row(c.Key("host-result-badge-"+hostID)).Gap(6).AlignItems(ui.Center).Shrink(0).
		Padding(2, 9).Radius(999).Background(bg)
	if detail != "" {
		badge.Tooltip(detail)
	}
	badge.Children(func() {
		ui.Box(c.Key("host-result-dot-"+hostID)).Size(6, 6).Radius(3).Background(fg)
		ui.Text(c.Key("host-result-"+hostID), label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
	})
}

// hostResultStyle 按探测结果（成功/失败 + 原始消息）归类展示文案与配色；
// 返回 (文案, 前景色, 底色, 详情提示)。判定以 ok 为准，不再靠文本关键字猜测。
func hostResultStyle(p appPalette, msg string, ok bool) (label string, fg, bg ui.Color, detail string) {
	if ok {
		return "连接正常", p.SuccessText, p.SuccessSoft, msg
	}
	label, detail = classifyHostFail(msg)
	return label, p.DangerText, p.DangerSoft, detail
}

// classifyHostFail 把底层 SSH/网络错误归类为友好的失败文案；原始错误放入 detail 作为悬停提示。
func classifyHostFail(msg string) (label, detail string) {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "未填写密码"):
		return "缺少密码", msg
	case strings.Contains(low, "未填写私钥") || strings.Contains(low, "私钥路径"):
		return "缺少私钥", msg
	case strings.Contains(low, "未填写") && strings.Contains(low, "私钥"):
		return "缺少私钥", msg
	case strings.Contains(low, "认证") || strings.Contains(low, "auth") || strings.Contains(low, "password") ||
		strings.Contains(low, "permission denied") || strings.Contains(low, "publickey"):
		return "认证失败", msg
	case strings.Contains(low, "i/o timeout") || strings.Contains(low, "timeout") || strings.Contains(low, "timed out"):
		return "连接超时", msg
	case strings.Contains(low, "refused"):
		return "连接被拒绝", msg
	case strings.Contains(low, "no such host") || strings.Contains(low, "resolve") || strings.Contains(low, "dns"):
		return "主机无法解析", msg
	case strings.Contains(low, "连接失败") || strings.Contains(low, "dial tcp") || strings.Contains(low, "connect"):
		return "无法连接", msg
	default:
		return "连接失败", msg
	}
}

// resetHostFormState 重置编辑表单的临时 UI 状态（明文显示开关、测试连接状态、新增标签输入）。
func (a *App) resetHostFormState() {
	a.hfShowPw = false
	a.hfShowPh = false
	a.hfTesting = false
	a.hfTestDone = false
	a.hfTestOK = false
	a.hfTestMsg = ""
	a.hfTestSig = ""
	a.hfTagAddOpen = false
	a.hfNewTag = ""
}

// hostFormTestSig 把表单里参与 SSH 连接的字段拼成签名，用来判断测试结果是否已过期：
// 用户在测试后修改了地址、端口、用户名、认证方式或凭据，旧结果不再展示。
func hostFormTestSig(hf hostForm) string {
	return strings.Join([]string{hf.Addr, hf.Port, hf.Username, hf.AuthType, hf.KeyPath, hf.Password, hf.Passphrase}, "\x00")
}

// newHostForm 清空表单准备新增。
func (a *App) newHostForm() {
	a.mu.Lock()
	a.editingHost = true
	a.hf = hostForm{Port: "22", Username: "root", AuthType: "password"}
	a.resetHostFormState()
	a.mu.Unlock()
}

// editHostForm 把主机填入表单。
func (a *App) editHostForm(h model.Host) {
	cred, _ := a.store.GetCredential(h.ID)
	a.mu.Lock()
	a.editingHost = true
	a.hf = hostForm{
		ID:       h.ID,
		Name:     h.Name,
		Addr:     h.Host,
		Port:     strconv.FormatInt(h.Port, 10),
		Username: h.Username,
		AuthType: h.AuthType,
		KeyPath:  h.PrivateKeyPath,
		Tag:      h.Tag,
		Group:    h.Group,
		LogPath:  h.LogPath,
		Desc:     h.Description,
	}
	if cred.Password != nil {
		a.hf.Password = *cred.Password
	}
	if cred.Passphrase != nil {
		a.hf.Passphrase = *cred.Passphrase
	}
	a.resetHostFormState()
	a.mu.Unlock()
}

// hostAllTags 合并「标签库」与各主机正在使用的标签（以及当前表单里已填写的标签），
// 去重（大小写不敏感）并保持顺序，用于「所有标签」完整展示（不再限制数量）。
func hostAllTags(registry []string, hosts []model.Host, current string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(registry)+len(hosts)+1)
	add := func(raw string) {
		tg := strings.TrimSpace(raw)
		if tg == "" {
			return
		}
		key := strings.ToLower(tg)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, tg)
	}
	for _, t := range registry {
		add(t)
	}
	for _, h := range hosts {
		add(h.Tag)
	}
	add(current)
	return out
}

// maxHostTagLen 标签名称的最大字符数（按 rune 计）。
const maxHostTagLen = 24

// hostTagChip 可点选的标签胶囊：点击胶囊本体选中/取消，右上角叠放一个小 × 按钮用于删除该标签。
func hostTagChip(c *ui.Context, p appPalette, key string, tag string, active bool, onPick, onDelete func()) ui.Element {
	// 外层容器：顶部与右侧各留 6px，给右上角探出的删除按钮留出位置。
	outer := ui.Box(c.Key(key + "-wrap")).Padding(0, 6, 0, 0)
	outer.Children(func() {
		b := ui.ButtonBase(c.Key(key)).Padding(5, 12).Radius(999).AlignItems(ui.Center).Gap(6).Border(1, ui.Transparent)
		if active {
			b.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft)
		} else {
			b.Background(p.Control).BorderColor(p.Border).TextColor(p.TextSecondary)
			if b.Pressed() {
				b.Background(p.ControlPressed)
			} else if b.Hovered() {
				b.Background(p.ControlHover).BorderColor(p.BorderStrong).TextColor(p.Text)
			}
		}
		b.Children(func() { ui.Text(c, tag).FontSize(12).SingleLine() })
		if b.Clicked() {
			onPick()
		}

		del := ui.ButtonBase(c.Key(key + "-del")).Absolute().Top(0).Right(0).Size(15, 15).Radius(8).
			AlignItems(ui.Center).Justify(ui.Center).Background(p.Surface).Border(1, p.BorderStrong).
			TextColor(p.TextMuted).FocusRing(false)
		del.Label("删除标签「" + tag + "」").Tooltip("删除标签「" + tag + "」")
		if del.Hovered() {
			del.Background(p.DangerSoft).BorderColor(p.DangerText).TextColor(p.DangerText)
		}
		del.Children(func() { ui.Icon(c, iconX).FontSize(9) })
		if del.Clicked() {
			onDelete()
		}
	})
	return outer
}

// addHostFormTag 「新增标签」输入行的确认动作：把新标签写入标签库并应用到当前主机表单。
func (a *App) addHostFormTag() {
	name := strings.TrimSpace(a.hfNewTag)
	if name == "" {
		a.toast("请输入标签名称", false)
		return
	}
	if len([]rune(name)) > maxHostTagLen {
		a.toast(fmt.Sprintf("标签名称不能超过 %d 个字符", maxHostTagLen), false)
		return
	}
	if a.writeBlocked() {
		return
	}

	a.mu.Lock()
	registry := append([]string(nil), a.hostTags...)
	hosts := append([]model.Host(nil), a.hosts...)
	existing := ""
	for _, t := range hostAllTags(registry, hosts, "") {
		if strings.EqualFold(t, name) {
			existing = t
			break
		}
	}
	if existing != "" {
		// 已有同名标签（忽略大小写）：不重复写入标签库，直接选中它。
		a.hf.Tag = existing
		a.hfTagAddOpen = false
		a.hfNewTag = ""
		a.mu.Unlock()
		a.toast("标签「"+existing+"」已存在，已选中", true)
		return
	}
	next := append(append([]string(nil), registry...), name)
	a.mu.Unlock()

	if err := a.store.SaveHostTags(next); err != nil {
		a.toast("新增标签失败: "+err.Error(), false)
		return
	}
	a.mu.Lock()
	a.hostTags = next
	a.hf.Tag = name
	a.hfTagAddOpen = false
	a.hfNewTag = ""
	a.mu.Unlock()
	a.toast("已新增标签「"+name+"」", true)
}

// deleteHostTag 删除标签：从标签库移除，并清空所有使用该标签的主机标签；当前表单正在使用该标签时一并清空。
func (a *App) deleteHostTag(tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return
	}
	if a.writeBlocked() {
		return
	}

	a.mu.Lock()
	registry := append([]string(nil), a.hostTags...)
	formTag := strings.TrimSpace(a.hf.Tag)
	a.mu.Unlock()

	kept := make([]string, 0, len(registry))
	for _, t := range registry {
		if !strings.EqualFold(strings.TrimSpace(t), tag) {
			kept = append(kept, t)
		}
	}
	if err := a.store.SaveHostTags(kept); err != nil {
		a.toast("删除标签失败: "+err.Error(), false)
		return
	}
	affected, err := a.store.DeleteHostTag(tag)
	if err != nil {
		a.toast("删除标签失败: "+err.Error(), false)
		return
	}
	a.mu.Lock()
	a.hostTags = kept
	if strings.EqualFold(formTag, tag) {
		a.hf.Tag = ""
	}
	a.mu.Unlock()
	a.post(a.reloadSnapshots)
	if affected > 0 {
		a.toast(fmt.Sprintf("已删除标签「%s」，并从 %d 台主机移除", tag, affected), true)
	} else {
		a.toast("已删除标签「"+tag+"」", true)
	}
}

// rememberHostTag 把主机保存时填写的标签补进标签库（已存在则忽略），保证之后在「所有标签」里可选。
func (a *App) rememberHostTag(tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return
	}
	a.mu.Lock()
	for _, t := range a.hostTags {
		if strings.EqualFold(strings.TrimSpace(t), tag) {
			a.mu.Unlock()
			return
		}
	}
	next := append(append([]string(nil), a.hostTags...), tag)
	a.mu.Unlock()
	if err := a.store.SaveHostTags(next); err != nil {
		return
	}
	a.mu.Lock()
	a.hostTags = next
	a.mu.Unlock()
}

// secretInput 密码类输入框：右侧带“眼睛”按钮，点击切换明文 / 密文显示。
// MyGo 约定：本帧调用 .Password() 即隐藏内容，不调用则恢复明文，因此这里按 show 条件调用。
func (a *App) secretInput(c *ui.Context, p appPalette, key string, val *string, show *bool, placeholder string) ui.Element {
	row := ui.Row(c.Key(key + "-row")).FillWidth().AlignItems(ui.Center).Gap(6)
	row.Children(func() {
		in := ui.TextInput(c.Key(key), val).Placeholder(placeholder).Grow(1).Padding(7, 10).Radius(8)
		if !*show {
			in.Password()
		}
		icon, tip := iconEye, "显示明文"
		if *show {
			icon, tip = iconEyeOff, "隐藏明文"
		}
		if appIconBtn(c, p, key+"-eye", icon, tip, *show).Clicked() {
			*show = !*show
		}
	})
	return row
}

// hostEditor 主机新增/编辑详情表单：
// 自上而下分为「连接信息」（名称/地址/端口/凭据方式/标签）与「认证凭据」两段，
// 认证字段随认证方式自适应显示；底部提供内联测试结果与 取消 / 测试连接 / 保存主机 操作。
// 分组与默认日志路径属于历史兼容字段，不在新增/编辑表单中暴露。
func (a *App) hostEditor(c *ui.Context, t *ui.Theme, p appPalette) {
	title := "新增主机"
	subtitle := "填写 SSH 连接信息，凭据将加密保存在本机"
	if a.hf.ID != "" {
		title = "编辑主机"
		subtitle = "修改 " + a.hf.Name + " 的连接信息"
	}

	// 拷出渲染需要的只读状态：测试状态与已有标签（避免渲染过程中后台 goroutine 写 map/slice）
	a.mu.Lock()
	testing := a.hfTesting
	testDone := a.hfTestDone && a.hfTestSig == hostFormTestSig(a.hf)
	testOK := a.hfTestOK
	testMsg := a.hfTestMsg
	hostsCopy := append([]model.Host(nil), a.hosts...)
	registryCopy := append([]string(nil), a.hostTags...)
	tagAddOpen := a.hfTagAddOpen
	a.mu.Unlock()

	// 固定宽度列（用于端口、认证方式等短字段）
	fixed := func(key, label string, w float32, control func() ui.Element) ui.Element {
		cc := formCol(c, p, key, label, "", control)
		cc.Width(w).Grow(0)
		return cc
	}
	// 更高更舒展的输入框
	textIn := func(key any, val *string, ph string) ui.Element {
		return ui.TextInput(c.Key(key), val).Placeholder(ph).FillWidth().Padding(7, 10).Radius(8)
	}
	// 分节标题：小号文字 + 右侧延伸的细分隔线，不额外套框
	secHead := func(key, label string) ui.Element {
		row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(10)
		row.Children(func() {
			ui.Text(c.Key(key+"-t"), label).FontSize(12).FontWeight(600).TextColor(p.TextMuted).SingleLine()
			ui.Box(c.Key(key + "-line")).Grow(1).Height(1).Background(p.Divider)
		})
		return row
	}

	panel := p.card(ui.Column(c.Key("host-editor"))).FillWidth().Padding(18, 20).Gap(14)
	panel.Children(func() {
		sectionTitle(c, p, "ed-head", title, subtitle, iconServer)

		// ===== 连接信息 =====
		secHead("hf-sec-conn", "连接信息")
		// 第一行：名称 / 地址 / 端口
		ui.Row(c.Key("hf-row1")).Gap(12).Children(func() {
			formCol(c, p, "hf-f-name", "名称", "", func() ui.Element {
				return textIn("hf-name", &a.hf.Name, "例如 web-prod-01")
			})
			formCol(c, p, "hf-f-addr", "地址", "", func() ui.Element {
				return textIn("hf-addr", &a.hf.Addr, "192.168.1.10")
			})
			fixed("hf-f-port", "端口", 96, func() ui.Element {
				return textIn("hf-port", &a.hf.Port, "22")
			})
		})

		// 第二行：用户名 / 认证方式（分段切换：密码认证 / 私钥认证）
		ui.Row(c.Key("hf-row2")).Gap(12).Children(func() {
			formCol(c, p, "hf-f-user", "用户名", "", func() ui.Element {
				return textIn("hf-user", &a.hf.Username, "root")
			})
			authCol := ui.Column(c.Key("hf-f-auth")).Width(216).Grow(0).Gap(6)
			authCol.Children(func() {
				fieldLabel(c, p, "hf-f-auth-l", "认证方式")
				seg := ui.Row(c.Key("hf-auth-seg")).FillWidth().Padding(3).Gap(3).Radius(9).Background(p.Inset).Border(1, p.Border)
				seg.Children(func() {
					for _, opt := range []struct{ val, label string }{{"password", "密码认证"}, {"private_key", "私钥认证"}} {
						active := a.hf.AuthType == opt.val
						b := ui.ButtonBase(c.Key("hf-auth-"+opt.val)).Grow(1).Padding(5, 8).Radius(7).AlignItems(ui.Center).Justify(ui.Center).Border(1, ui.Transparent)
						if active {
							b.Background(p.Surface).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft).FontWeight(600)
						} else {
							b.Background(ui.Transparent).TextColor(p.TextSecondary)
							if b.Pressed() {
								b.Background(p.ControlPressed)
							} else if b.Hovered() {
								b.Background(p.ControlHover).TextColor(p.Text)
							}
						}
						b.Children(func() { ui.Text(c, opt.label).FontSize(12.5).SingleLine() })
						if b.Clicked() {
							a.hf.AuthType = opt.val
							// 切换认证方式后旧的测试结果不再可信，清空提示
							a.hfTestDone = false
							a.hfTestMsg = ""
						}
					}
				})
			})
		})

		// 第三行：标签 / 别名（自由输入 + 常用标签快选 + 一键清除）
		formCol(c, p, "hf-f-tag", "标签 / 别名", "用于按名称或标签匹配主机；留空时按主机名匹配", func() ui.Element {
			row := ui.Row(c.Key("hf-tag-row")).FillWidth().AlignItems(ui.Center).Gap(8)
			row.Children(func() {
				textIn("hf-tag", &a.hf.Tag, "例如 prod、v3.2.1")
				if strings.TrimSpace(a.hf.Tag) != "" {
					if appBtn(c, p, "hf-tag-clear", "清除", btnOpts{kind: btnGhost, small: true, tip: "清空标签"}).Clicked() {
						a.hf.Tag = ""
					}
				}
			})
			return row
		})
		// 所有标签：完整展示标签库与主机在用的全部标签（每个标签右上角带 × 可删除），末尾可新增标签
		ui.Row(c.Key("hf-tag-sug-row")).FillWidth().AlignItems(ui.Center).Wrap().Gap(6).Children(func() {
			ui.Text(c.Key("hf-tag-sug-label"), "所有标签").FontSize(12).TextColor(p.TextMuted).Shrink(0)
			tags := hostAllTags(registryCopy, hostsCopy, a.hf.Tag)
			if len(tags) == 0 {
				ui.Text(c.Key("hf-tag-sug-empty"), "暂无标签").FontSize(12).TextColor(p.TextMuted).SingleLine()
			}
			for i, tg := range tags {
				tg := tg
				active := strings.EqualFold(strings.TrimSpace(a.hf.Tag), tg)
				hostTagChip(c, p, "hf-tag-sug-"+strconv.Itoa(i), tg, active, func() {
					// 再次点击已选中的标签 = 取消选择
					if active {
						a.hf.Tag = ""
					} else {
						a.hf.Tag = tg
					}
				}, func() {
					a.deleteHostTag(tg)
				})
			}
			if !tagAddOpen {
				if appBtn(c, p, "hf-tag-add", "新增标签", btnOpts{kind: btnGhost, small: true, icon: iconPlus, tip: "新增一个标签"}).Clicked() {
					a.hfTagAddOpen = true
					a.hfNewTag = ""
				}
			}
		})
		if tagAddOpen {
			ui.Row(c.Key("hf-tag-add-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				in := ui.TextInput(c.Key("hf-newtag"), &a.hfNewTag).Placeholder("输入新标签名称，例如 prod").
					Width(260).Padding(6, 10).Radius(8).AutoFocus()
				in.OnSubmit(func() { a.addHostFormTag() })
				if appBtn(c, p, "hf-newtag-ok", "添加", btnOpts{kind: btnPrimary, small: true}).Clicked() {
					a.addHostFormTag()
				}
				if appBtn(c, p, "hf-newtag-cancel", "取消", btnOpts{kind: btnGhost, small: true}).Clicked() {
					a.hfTagAddOpen = false
					a.hfNewTag = ""
				}
			})
		}

		// ===== 认证凭据 =====
		secHead("hf-sec-auth", "认证凭据")
		if a.hf.AuthType == "private_key" {
			// 私钥认证：私钥路径 + 私钥口令（带眼睛按钮）
			ui.Row(c.Key("hf-row-key")).Gap(12).Children(func() {
				keyCol := formCol(c, p, "hf-f-key", "私钥路径", "留空则使用默认密钥 ~/.ssh/id_rsa", func() ui.Element {
					return textIn("hf-key", &a.hf.KeyPath, "~/.ssh/id_rsa")
				})
				keyCol.Grow(1.6)
				phHint := "私钥有口令时填写，无口令可留空"
				phPlaceholder := "无口令可留空"
				if a.hf.ID != "" {
					phHint = "留空则不修改已保存的私钥口令"
					phPlaceholder = "留空则不修改"
				}
				formCol(c, p, "hf-f-ph", "私钥口令", phHint, func() ui.Element {
					return a.secretInput(c, p, "hf-ph", &a.hf.Passphrase, &a.hfShowPh, phPlaceholder)
				})
			})
		} else {
			// 密码认证：密码（带眼睛按钮）
			pwHint := "保存时使用本机密钥加密存储"
			pwPlaceholder := "请输入 SSH 密码"
			if a.hf.ID != "" {
				pwHint = "留空则不修改已保存的密码"
				pwPlaceholder = "留空则不修改"
			}
			ui.Row(c.Key("hf-row-pw")).Gap(12).Children(func() {
				pwCol := formCol(c, p, "hf-f-pw", "密码", pwHint, func() ui.Element {
					return a.secretInput(c, p, "hf-pw", &a.hf.Password, &a.hfShowPw, pwPlaceholder)
				})
				pwCol.Width(480).Grow(0)
			})
		}

		// 底部分隔线 + 操作区：左侧展示测试连接的状态/结果，右侧为 取消 / 测试连接 / 保存主机
		ui.Box(c.Key("hf-divider")).FillWidth().Height(1).Background(p.Divider)
		ui.Row(c.Key("hf-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			switch {
			case testing:
				ui.Box(c.Key("hf-test-dot")).Size(7, 7).Radius(4).Background(p.Accent)
				ui.Text(c.Key("hf-test-running"), "正在测试连接…").FontSize(12.5).TextColor(p.AccentTextSoft).SingleLine()
			case testDone:
				// 与主机卡片探测结果统一：成功绿徽章「连接正常」，失败按类型归类的红徽章，原始错误作悬停提示。
				label, fg, bg, detail := hostResultStyle(p, testMsg, testOK)
				badge := ui.Row(c.Key("hf-test-chip")).Gap(6).AlignItems(ui.Center).Shrink(0).
					Padding(2, 9).Radius(999).Background(bg)
				if detail != "" {
					badge.Tooltip(detail)
				}
				badge.Children(func() {
					ui.Box(c.Key("hf-test-dot")).Size(6, 6).Radius(3).Background(fg)
					ui.Text(c.Key("hf-test-label"), label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
				})
				ui.Text(c.Key("hf-test-msg"), testMsg).FontSize(12).TextColor(p.TextMuted).SingleLine().Grow(1).Tooltip(testMsg)
			default:
				ui.Text(c.Key("hf-hint"), "可先测试当前填写的信息，确认连通后再保存").FontSize(12).TextColor(p.TextMuted).SingleLine()
			}
			ui.Box(c.Key("hf-actions-sp")).Grow(1)
			if appBtn(c, p, "hf-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
				a.mu.Lock()
				a.editingHost = false
				a.resetHostFormState()
				a.mu.Unlock()
			}
			testLabel := "测试连接"
			if testing {
				testLabel = "测试中…"
			}
			if appBtn(c, p, "hf-test", testLabel, btnOpts{kind: btnSecondary, icon: iconWifi, disabled: testing, tip: "用当前填写的主机信息与凭据测试 SSH 连通性（无需先保存）"}).Clicked() {
				a.testHostForm()
			}
			if appBtn(c, p, "hf-save", "保存主机", btnOpts{kind: btnPrimary, icon: iconCheck}).Clicked() {
				a.saveHost()
			}
		})
	})
}

// testHostForm 校验表单并向后端投递“表单直连测试”命令；结果通过 TestHostFormResult 事件回传到表单内联展示。
func (a *App) testHostForm() {
	a.mu.Lock()
	hf := a.hf
	a.mu.Unlock()

	addr := strings.TrimSpace(hf.Addr)
	if addr == "" {
		a.toast("请先填写主机地址", false)
		return
	}
	port := int64(22)
	if p := strings.TrimSpace(hf.Port); p != "" {
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil || v <= 0 || v > 65535 {
			a.toast("端口格式不正确，请输入 1-65535", false)
			return
		}
		port = v
	}
	username := strings.TrimSpace(hf.Username)
	if username == "" {
		a.toast("请填写用户名", false)
		return
	}
	authType := hf.AuthType
	if authType == "" {
		authType = "password"
	}
	// 新增主机时没有已保存的凭据可回退，必须先填写对应的认证信息
	if hf.ID == "" {
		if authType == "private_key" && strings.TrimSpace(hf.KeyPath) == "" {
			a.toast("请填写私钥路径", false)
			return
		}
		if authType != "private_key" && strings.TrimSpace(hf.Password) == "" {
			a.toast("请填写密码", false)
			return
		}
	}

	host := model.Host{
		ID:             hf.ID,
		Name:           strings.TrimSpace(hf.Name),
		Host:           addr,
		Port:           port,
		Username:       username,
		AuthType:       authType,
		PrivateKeyPath: strings.TrimSpace(hf.KeyPath),
	}
	if host.Name == "" {
		host.Name = addr
	}

	a.mu.Lock()
	a.hfTesting = true
	a.hfTestDone = false
	a.hfTestMsg = ""
	a.hfTestSig = hostFormTestSig(hf)
	a.mu.Unlock()
	a.invalidate()
	a.send(&events.TestHostFormCmd{Host: host, Password: hf.Password, Passphrase: hf.Passphrase})
}

// formField 标签 + 输入控件一行（供设置页等复用）。
func (a *App) formField(c *ui.Context, label string, build func(in *ui.Element)) {
	ui.Row(c.Key("field-" + label)).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c.Key("field-label-"+label), label).Width(90).TextColor(c.Theme().TextMuted)
		var in ui.Element
		build(&in)
	})
}

// saveHost 持久化主机与凭据。
func (a *App) saveHost() {
	a.mu.Lock()
	hf := a.hf
	blocked := a.svcState == "running"
	a.mu.Unlock()
	if blocked {
		a.post(func() { a.toast("后台服务运行中，请先停止服务后再修改", false) })
		return
	}

	if strings.TrimSpace(hf.Name) == "" || strings.TrimSpace(hf.Addr) == "" {
		a.post(func() {
			a.toast("名称和地址不能为空", false)
		})
		return
	}
	port := int64(22)
	if p := strings.TrimSpace(hf.Port); p != "" {
		if v, err := strconv.ParseInt(p, 10, 64); err == nil {
			port = v
		}
	}
	id := hf.ID
	if id == "" {
		id = uuid.NewString()
	}
	h := &model.Host{
		ID:             id,
		Name:           strings.TrimSpace(hf.Name),
		Host:           strings.TrimSpace(hf.Addr),
		Port:           port,
		Username:       strings.TrimSpace(hf.Username),
		AuthType:       hf.AuthType,
		PrivateKeyPath: strings.TrimSpace(hf.KeyPath),
		Tag:            strings.TrimSpace(hf.Tag),
		Group:          strings.TrimSpace(hf.Group),
		LogPath:        strings.TrimSpace(hf.LogPath),
		Description:    strings.TrimSpace(hf.Desc),
	}
	if err := a.store.UpsertHost(h); err != nil {
		a.post(func() { a.toast("保存主机失败: "+err.Error(), false) })
		return
	}
	// 手动填写的新标签同步写入标签库，之后在「所有标签」里可直接点选。
	a.rememberHostTag(h.Tag)
	if pw := strings.TrimSpace(hf.Password); pw != "" {
		_ = a.store.SetPassword(id, &pw)
	}
	if ph := strings.TrimSpace(hf.Passphrase); ph != "" {
		_ = a.store.SetPassphrase(id, &ph)
	}
	a.mu.Lock()
	a.editingHost = false
	a.resetHostFormState()
	a.mu.Unlock()
	a.post(a.reloadSnapshots)
	a.post(func() { a.toast("主机已保存", true) })
}

// toast 在主线程设置提示。
func (a *App) toast(msg string, ok bool) {
	a.mu.Lock()
	a.toastText = msg
	a.toastOK = ok
	a.toastExp = time.Now().Add(3 * time.Second)
	a.mu.Unlock()
	a.invalidate()
}
