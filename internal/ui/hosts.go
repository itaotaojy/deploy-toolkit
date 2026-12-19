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
	commands := append([]string(nil), a.savedCommands...)
	editing := a.editingHost
	hostsTab := a.hostsTab
	probeRunning := a.probeRunning
	probeTotal, probeDone, probeOK, probeFail := a.probeTotal, a.probeDone, a.probeOK, a.probeFail
	a.mu.Unlock()

	ui.Column(c.Key("hosts-page")).Grow(1).FillWidth().Gap(16).Children(func() {
		// ---------- 头部：标题 + 数量 + 新增按钮 ----------
		ui.Row(c.Key("host-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			subtitle := "管理 SSH 主机、探测状态与复用命令"
			if len(hosts) > 0 {
				subtitle = fmt.Sprintf("共 %d 台主机 · 管理连接凭据与命令库", len(hosts))
			}
			pageTitle(c, p, "host-title", "主机管理", subtitle)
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

		// ---------- 批量探测状态条 ----------
		if probeRunning || probeTotal > 0 {
			a.probeStatusBar(c, p, probeRunning, probeTotal, probeDone, probeOK, probeFail)
		}

		// ---------- 内联编辑器 ----------
		if editing {
			a.hostEditor(c, t, p)
		}

		// ---------- 空状态 ----------
		if len(hosts) == 0 {
			emptyState(c, p, "host-empty", iconServer, "尚未添加主机", "点击右上角「新增主机」，添加第一台可部署的远程主机。")
			return
		}

		// ---------- 主机卡片：两列网格（minWidth=430），每张卡片含名称、连接信息与测试状态 ----------
		ui.GridView(c.Key("host-grid"), &a.hostGrid, len(hosts), 540, 94, func(i int) {
			h := hosts[i]
			a.hostCard(c, p, h, results[h.ID], probeRunning)
		}).Grow(1).FillWidth().Gap(12)
	})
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

		ui.Column(c.Key("cmd-list")).FillWidth().Gap(8).Children(func() {
			for i, cmd := range commands {
				cmd := cmd
				row := p.card(ui.Row(c.Key("cmd-row-"+strconv.Itoa(i)))).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
				row.Children(func() {
					tile(c, p, "cmd-tile-"+strconv.Itoa(i), "", iconTerminal, p.AccentTextSoft, p.AccentSoft)
					ui.Text(c.Key("cmd-text-"+strconv.Itoa(i)), cmd).FontSize(12.5).Font("monospace").TextColor(p.Text).Grow(1).Tooltip(cmd)
					if appBtn(c, p, "cmd-del-"+strconv.Itoa(i), "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash}).Clicked() {
						if err := a.store.DeleteSavedCommand(cmd); err != nil {
							a.toast("删除命令失败: "+err.Error(), false)
							return
						}
						a.post(a.reloadSnapshots)
						a.toast("命令已删除", true)
					}
				})
			}
		})
	})
}

// saveDraftCommand 把命令库草稿保存到 SQLite，并刷新界面快照。
func (a *App) saveDraftCommand() {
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

// hostCard 单台主机卡片：图标块 + 名称/标签 + 连接信息 + 测试状态 + 操作按钮。
func (a *App) hostCard(c *ui.Context, p appPalette, h model.Host, result string, probeRunning bool) {
	auth := h.AuthType
	authLabel := "密码认证"
	if auth == "private_key" {
		authLabel = "密钥认证"
	}

	row := p.cardInteractive(ui.Row(c.Key("host-"+h.ID))).Grow(1).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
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
					col := hostResultColor(p, result)
					ui.Box(c.Key("host-result-dot-"+h.ID)).Size(6, 6).Radius(3).Background(col)
					ui.Text(c.Key("host-result-"+h.ID), result).FontSize(12).TextColor(col).SingleLine().Tooltip(result)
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
					a.post(a.reloadSnapshots)
				}
			}
		})
	})
}

// hostResultColor 主机连通性测试结果的颜色：含成功 / ok 为绿色，否则为红色。
func hostResultColor(p appPalette, msg string) ui.Color {
	low := strings.ToLower(msg)
	if strings.Contains(msg, "成功") || strings.Contains(low, "ok") || strings.Contains(low, "success") {
		return p.SuccessText
	}
	return p.DangerText
}

// newHostForm 清空表单准备新增。
func (a *App) newHostForm() {
	a.mu.Lock()
	a.editingHost = true
	a.hf = hostForm{Port: "22", Username: "root", AuthType: "password", Group: "Default"}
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
	a.mu.Unlock()
}

// hostEditor 主机编辑表单：卡片式面板，标签置顶、分三行排布，底部右对齐操作区。
func (a *App) hostEditor(c *ui.Context, t *ui.Theme, p appPalette) {
	title := "新增主机"
	subtitle := "填写 SSH 连接信息，凭据将加密保存在本机"
	if a.hf.ID != "" {
		title = "编辑主机"
		subtitle = "修改 " + a.hf.Name + " 的连接信息"
	}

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

	panel := p.card(ui.Column(c.Key("host-editor"))).FillWidth().Padding(18, 20).Gap(14)
	panel.Children(func() {
		sectionTitle(c, p, "ed-head", title, subtitle, iconServer)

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

		// 第二行：用户名 / 认证方式 / 标签 / 分组
		ui.Row(c.Key("hf-row2")).Gap(12).Children(func() {
			formCol(c, p, "hf-f-user", "用户名", "", func() ui.Element {
				return textIn("hf-user", &a.hf.Username, "root")
			})
			fixed("hf-f-auth", "认证方式", 150, func() ui.Element {
				return ui.Select(c.Key("hf-auth"), &a.hf.AuthType, []string{"password", "private_key"}).FillWidth()
			})
			formCol(c, p, "hf-f-tag", "标签", "用于按名称/标签匹配", func() ui.Element {
				return textIn("hf-tag", &a.hf.Tag, "例如 prod / v3.2.1")
			})
			formCol(c, p, "hf-f-group", "分组", "", func() ui.Element {
				return textIn("hf-group", &a.hf.Group, "Default")
			})
		})

		// 第三行：私钥路径 / 默认日志路径
		ui.Row(c.Key("hf-row3")).Gap(12).Children(func() {
			formCol(c, p, "hf-f-key", "私钥路径", "仅密钥认证时使用，留空则使用默认密钥", func() ui.Element {
				return textIn("hf-key", &a.hf.KeyPath, "~/.ssh/id_rsa")
			})
			formCol(c, p, "hf-f-log", "默认日志路径", "远程主机上的应用日志文件位置", func() ui.Element {
				return textIn("hf-log", &a.hf.LogPath, "/opt/app/logs/app.log")
			})
		})

		// 第四行：密码 / 私钥口令
		ui.Row(c.Key("hf-row4")).Gap(12).Children(func() {
			formCol(c, p, "hf-f-pw", "密码", "", func() ui.Element {
				return ui.TextInput(c.Key("hf-pw"), &a.hf.Password).Placeholder("留空则不修改").Password().FillWidth().Padding(7, 10).Radius(8)
			})
			formCol(c, p, "hf-f-ph", "私钥口令", "", func() ui.Element {
				return ui.TextInput(c.Key("hf-ph"), &a.hf.Passphrase).Placeholder("留空则不修改").Password().FillWidth().Padding(7, 10).Radius(8)
			})
		})

		// 底部分隔线 + 操作区
		ui.Box(c.Key("hf-divider")).FillWidth().Height(1).Background(p.Divider)
		ui.Row(c.Key("hf-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("hf-hint"), "保存后可在主机卡片上点击「测试」验证连通性").FontSize(12).TextColor(p.TextMuted)
			ui.Box(c.Key("hf-actions-sp")).Grow(1)
			if appBtn(c, p, "hf-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
				a.mu.Lock()
				a.editingHost = false
				a.mu.Unlock()
			}
			if appBtn(c, p, "hf-save", "保存主机", btnOpts{kind: btnPrimary, icon: iconCheck}).Clicked() {
				a.saveHost()
			}
		})
	})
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
	a.mu.Unlock()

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
	if pw := strings.TrimSpace(hf.Password); pw != "" {
		_ = a.store.SetPassword(id, &pw)
	}
	if ph := strings.TrimSpace(hf.Passphrase); ph != "" {
		_ = a.store.SetPassphrase(id, &ph)
	}
	a.mu.Lock()
	a.editingHost = false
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
