// remotebot_ui.go 设置页「远程打包机器人」与「远程指令记录」卡片（Iter 12，见 docs/ui-design.md 第 10 节）。
package ui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/gitsync"
	"deploy-toolkit-go/internal/model"
)

var remoteAliasRe = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)

// remoteAliasReserved 别名不能与任何远程指令名冲突；包含客户端操作名（部署/重启/上传/打包/停止）
// 及兼容别名（构建/重新打包/取消）和英文写法。
var remoteAliasReserved = map[string]bool{
	"部署": true, "deploy": true, "重启": true, "restart": true, "上传": true, "upload": true,
	"打包": true, "构建": true, "build": true, "重新打包": true, "rebuild": true,
	"停止": true, "取消": true, "stop": true, "cancel": true,
	"列表": true, "配置": true, "list": true, "状态": true, "status": true,
	"日志": true, "log": true, "logs": true, "帮助": true, "help": true, "?": true, "？": true,
}

// ensureRemoteBotsLoaded 设置页首次进入时懒加载机器人列表。
func (a *App) ensureRemoteBotsLoaded() {
	if a.remoteBotsLoaded {
		return
	}
	a.loadRemoteBots()
}

func (a *App) loadRemoteBots() {
	a.remoteBotsLoaded = true
	a.remoteBotsErr = ""
	if a.store == nil {
		a.remoteBots = nil
		return
	}
	bots, err := a.store.ListIMBots()
	if err != nil {
		a.remoteBotsErr = "读取远程机器人失败：" + err.Error()
		return
	}
	a.remoteBots = bots
	a.loadRemoteBotConfigs()
	if a.remoteBotTesting == nil {
		a.remoteBotTesting = map[string]bool{}
	}
}

func (a *App) loadRemoteLogs() {
	a.remoteLogsLoaded = true
	a.remoteLogsErr = ""
	if a.store == nil {
		a.remoteLogs = nil
		return
	}
	logs, err := a.store.ListIMCommandLogs(a.remoteLogsFilter, 500)
	if err != nil {
		a.remoteLogsErr = "读取远程指令记录失败：" + err.Error()
		return
	}
	a.remoteLogs = logs
}

func (a *App) loadRemoteBotConfigs() []model.DeployConfig {
	var cfgs []model.DeployConfig
	if a.store != nil {
		if list, err := a.store.ListConfigs(); err == nil {
			cfgs = list
		}
	}
	sort.SliceStable(cfgs, func(i, j int) bool { return strings.ToLower(cfgs[i].Name) < strings.ToLower(cfgs[j].Name) })
	a.remoteBotCfgList = cfgs
	return cfgs
}

// newRemoteBotForm 初始化新增表单（默认勾选启用关闭、配置按当前列表生成空行）。
func (a *App) newRemoteBotForm(provider string) {
	if provider != "dingtalk" {
		provider = "feishu"
	}
	cfgs := a.loadRemoteBotConfigs()
	rows := make([]remoteBotCfgRow, 0, len(cfgs))
	for _, c := range cfgs {
		rows = append(rows, remoteBotCfgRow{
			ConfigID: c.ID, Name: c.Name, GitEnabled: c.GitEnabled, GitAllowBranch: c.GitAllowBranchOverride,
		})
	}
	a.remoteBotForm = remoteBotForm{Provider: provider, ConfigRows: rows, Enabled: false}
	a.remoteBotCfgFilter = ""
	a.remoteBotFormOpen = true
	a.remoteBotModalScroll.Y = 0
	a.remoteBotFormErrs = map[string]string{}
	a.remoteBotFormErr = ""
	a.remoteBotAllowConfirm = false
	a.remoteBotConfirmDel = ""
}

// openEditRemoteBot 用已保存机器人填充编辑表单（不显示明文凭据）。
func (a *App) openEditRemoteBot(bot model.IMBot) {
	cfgs := a.loadRemoteBotConfigs()
	existingAuth := map[string]model.IMBotConfig{}
	if list, err := a.store.ListIMBotConfigs(bot.ID); err == nil {
		for _, ac := range list {
			existingAuth[ac.ConfigID] = ac
		}
	}
	rows := make([]remoteBotCfgRow, 0, len(cfgs)+len(existingAuth))
	for _, c := range cfgs {
		row := remoteBotCfgRow{ConfigID: c.ID, Name: c.Name, GitEnabled: c.GitEnabled, GitAllowBranch: c.GitAllowBranchOverride}
		if ac, ok := existingAuth[c.ID]; ok {
			row.Selected = true
			row.Alias = ac.Alias
		}
		rows = append(rows, row)
	}
	// 配置被删除后，授权行仍保留并标记「配置已删除」，方便用户查看并取消勾选清理。
	seen := map[string]bool{}
	for _, c := range cfgs {
		seen[c.ID] = true
	}
	var deletedIDs []string
	for id := range existingAuth {
		if !seen[id] {
			deletedIDs = append(deletedIDs, id)
		}
	}
	sort.Strings(deletedIDs)
	for _, id := range deletedIDs {
		ac := existingAuth[id]
		rows = append(rows, remoteBotCfgRow{ConfigID: id, Deleted: true, Selected: ac.Enabled, Alias: ac.Alias})
	}
	allowLines := append(append([]string{}, bot.AllowedUsers...), bot.AllowedChats...)
	meta := bot.ConfigMeta
	if meta == nil {
		meta = map[string]string{}
	}
	appID := meta["feishu_app_id"]
	clientID := meta["dingtalk_client_id"]
	robotCode := meta["dingtalk_robot_code"]
	if a.store != nil {
		if sec, err := a.store.GetIMBotSecrets(bot.ID); err == nil && sec != nil {
			if appID == "" {
				appID = sec["app_id"]
			}
			if clientID == "" {
				clientID = sec["client_id"]
			}
			if robotCode == "" {
				robotCode = sec["robot_code"]
			}
		}
	}
	a.remoteBotForm = remoteBotForm{
		EditID:           bot.ID,
		Name:             bot.Name,
		Provider:         bot.Provider,
		FeishuAppID:      appID,
		DingClientID:     clientID,
		DingRobotCode:    robotCode,
		AllowText:        strings.Join(allowLines, "\n"),
		AllowAll:         bot.AllowAll,
		Enabled:          bot.Enabled,
		ConfigRows:       rows,
		OriginalProvider: bot.Provider,
		HasSavedSecret:   bot.HasSecret(),
	}
	a.remoteBotCfgFilter = ""
	a.remoteBotFormOpen = true
	a.remoteBotModalScroll.Y = 0
	a.remoteBotFormErrs = map[string]string{}
	a.remoteBotAllowConfirm = false
	a.remoteBotConfirmDel = ""
	if bot.LastError != "" {
		a.remoteBotFormErr = bot.LastError
		a.remoteBotErrAt = time.Now()
	} else {
		a.remoteBotFormErr = ""
	}
}

func (a *App) closeRemoteBotForm() {
	a.remoteBotFormOpen = false
	a.remoteBotModalScroll.Y = 0
	a.remoteBotCfgFilter = ""
	a.remoteBotFormErrs = map[string]string{}
	a.remoteBotFormErr = ""
	a.remoteBotAllowConfirm = false
}

// remoteBotStatusView 连接状态 → 文案、前后景色、是否带圆点。
func remoteBotStatusView(p appPalette, status string) (string, ui.Color, ui.Color, bool) {
	switch status {
	case "connected":
		return "已连接", p.SuccessText, p.SuccessSoft, true
	case "connecting":
		return "连接中…", p.AccentTextSoft, p.AccentSoft, false
	case "error":
		return "连接错误", p.DangerText, p.DangerSoft, true
	default:
		return "已停用", p.TextMuted, p.NeutralSoft, false
	}
}

func providerLabel(provider string) string {
	if provider == "dingtalk" {
		return "钉钉"
	}
	return "飞书"
}

func accessModeLabel(provider string) string {
	if provider == "dingtalk" {
		return "Stream"
	}
	return "长连接"
}

func providerGlyph(provider string) string {
	if provider == "dingtalk" {
		return "钉"
	}
	return "飞"
}

// remoteBotCard 设置页「远程打包机器人」卡片。
func (a *App) remoteBotCard(c *ui.Context, p appPalette) {
	a.ensureRemoteBotsLoaded()
	readonly := a.serviceRunning()

	// 二次点击删除超过 8 秒自动复位
	if a.remoteBotConfirmDel != "" && !a.remoteBotDelAt.IsZero() && time.Since(a.remoteBotDelAt) > 8*time.Second {
		a.remoteBotConfirmDel = ""
	}

	card := p.card(ui.Column(c.Key("rbot-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("rbot-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "rbot-sec", "远程打包机器人", "在飞书、钉钉里 @机器人发送「部署 / 重启 / 上传 / 打包 / 停止 配置名」，操作名称与客户端一致", iconRobot).Grow(1)
			if !a.remoteBotFormOpen && len(a.remoteBots) > 0 {
				if appBtn(c, p, "rbot-add-top", "新增机器人", btnOpts{kind: btnPrimary, icon: iconPlus, small: true, disabled: readonly, tip: "新增飞书或钉钉远程打包机器人"}).Clicked() {
					if a.writeBlocked() {
						a.invalidate()
						return
					}
					a.newRemoteBotForm("feishu")
					a.invalidate()
				}
			}
		})

		if readonly {
			ui.Row(c.Key("rbot-readonly")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c.Key("rbot-readonly-t"), "后台服务运行中，机器人由服务托管；修改配置请先停止服务").FontSize(12).TextColor(p.TextMuted)
			})
		}
		if a.remoteBotsErr != "" {
			ui.Text(c.Key("rbot-load-err"), a.remoteBotsErr).FontSize(12).TextColor(p.DangerText)
		}
		if !a.remoteBotsLoaded || (a.remoteBotsLoaded && a.remoteBotsErr == "" && len(a.remoteBots) == 0 && false) {
			ui.Text(c.Key("rbot-loading"), "加载中…").FontSize(12.5).TextColor(p.TextMuted)
			return
		}

		if len(a.remoteBots) == 0 {
			box := p.inset(ui.Column(c.Key("rbot-empty-box"))).FillWidth().Padding(16, 16).Gap(12)
			box.Children(func() {
				emptyState(c, p, "rbot-empty", iconRobot, "尚未接入远程打包机器人", "接入飞书或钉钉机器人后，在聊天里发送「部署 / 重启 / 上传 / 打包 / 停止 配置名」即可远程操作（发送「帮助」查看全部指令）")
				ui.Row(c.Key("rbot-empty-actions")).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					if appBtn(c, p, "rbot-add-empty", "新增机器人", btnOpts{kind: btnPrimary, icon: iconPlus, small: true, disabled: readonly}).Clicked() {
						if a.writeBlocked() {
							a.invalidate()
							return
						}
						a.newRemoteBotForm("feishu")
						a.invalidate()
					}
				})
			})
		} else {
			list := p.inset(ui.Column(c.Key("rbot-list"))).FillWidth().Padding(2, 2).Gap(0)
			list.Children(func() {
				for i := range a.remoteBots {
					bot := &a.remoteBots[i]
					if i > 0 {
						ui.Box(c.Key("rbot-div-" + bot.ID)).FillWidth().Height(1).Background(p.Divider)
					}
					row := ui.Column(c.Key("rbot-row-"+bot.ID)).FillWidth().Gap(6).Padding(10, 12)
					row.Children(func() {
						// 标题行
						ui.Row(c.Key("rbot-row1-" + bot.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							glyph := ui.Box(c.Key("rbot-glyph-"+bot.ID)).Size(34, 34).Radius(9).Background(p.Inset).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
							glyph.Children(func() {
								ui.Text(c.Key("rbot-glyph-t-"+bot.ID), providerGlyph(bot.Provider)).FontSize(13).FontWeight(600).TextColor(p.AccentTextSoft).SingleLine()
							})
							ui.Text(c.Key("rbot-name-"+bot.ID), bot.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
							chip(c, "rbot-chip-prov-"+bot.ID, providerLabel(bot.Provider), p.AccentTextSoft, p.AccentSoft, false)
							chip(c, "rbot-chip-mode-"+bot.ID, accessModeLabel(bot.Provider), p.TextSecondary, p.NeutralSoft, false)
							ui.Box(c.Key("rbot-row1-sp-" + bot.ID)).Grow(1)
							stText, stFg, stBg, stDot := remoteBotStatusView(p, bot.Status)
							chip(c, "rbot-chip-status-"+bot.ID, stText, stFg, stBg, stDot)

							enabled := bot.Enabled
							sw := ui.Switch(c.Key("rbot-sw-"+bot.ID), &enabled)
							if enabled != bot.Enabled {
								if a.writeBlocked() {
									// 只读：不修改
								} else if err := a.store.SetIMBotEnabled(bot.ID, enabled); err != nil {
									a.toast("更新机器人状态失败："+err.Error(), false)
								} else {
									bot.Enabled = enabled
									if !enabled {
										bot.Status = "disabled"
										bot.LastError = ""
									} else {
										bot.Status = "connecting"
									}
									a.send(&events.ReloadRemoteBotsCmd{})
								}
								a.invalidate()
							}
							_ = sw
						})

						// 副标题行
						ui.Row(c.Key("rbot-row-sub-" + bot.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							auths, _ := a.store.ListIMBotConfigs(bot.ID)
							exists := map[string]bool{}
							for _, c := range a.remoteBotCfgList {
								exists[c.ID] = true
							}
							nCfg, nDel := 0, 0
							for _, ac := range auths {
								if ac.Enabled {
									if exists[ac.ConfigID] {
										nCfg++
									} else {
										nDel++
									}
								}
							}
							sub := fmt.Sprintf("可触发 %d 个配置 · 允许 %d 人 / %d 群", nCfg, len(bot.AllowedUsers), len(bot.AllowedChats))
							if bot.AllowAll {
								sub = fmt.Sprintf("可触发 %d 个配置 · 允许所有人/群", nCfg)
							}
							ui.Text(c.Key("rbot-sub-"+bot.ID), sub).FontSize(12).TextColor(p.TextMuted).SingleLine().Shrink(0)
							if nDel > 0 {
								chip(c, "rbot-chip-delcfg-"+bot.ID, fmt.Sprintf("含 %d 个已删除配置", nDel), p.DangerText, p.DangerSoft, false)
							}
							if bot.AllowAll {
								chip(c, "rbot-chip-all-"+bot.ID, "允许所有人/群", p.WarningText, p.WarningSoft, false)
							}
							if bot.LastError != "" {
								errLine := "· 错误：" + bot.LastError
								ui.Text(c.Key("rbot-sub-err-"+bot.ID), errLine).FontSize(12).TextColor(p.DangerText).SingleLine().Grow(1).Tooltip(bot.LastError)
							} else {
								ui.Box(c.Key("rbot-sub-sp-" + bot.ID)).Grow(1)
							}
							if bot.LastConnectedAt != "" {
								ui.Text(c.Key("rbot-sub-conn-"+bot.ID), "· 最近连接 "+shortClock(bot.LastConnectedAt)).FontSize(12).TextColor(p.TextMuted).SingleLine().Shrink(0).Tooltip("最近连接：" + bot.LastConnectedAt)
							}
						})

						// 操作行
						ui.Row(c.Key("rbot-row2-" + bot.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Box(c.Key("rbot-row2-sp-" + bot.ID)).Grow(1)
							testing := a.remoteBotTesting[bot.ID]
							testLabel := "测试"
							testDisabled := readonly || testing || bot.Status == "connecting"
							if testing || bot.Status == "connecting" {
								testLabel = "连接中…"
							}
							if appBtn(c, p, "rbot-test-"+bot.ID, testLabel, btnOpts{kind: btnSecondary, small: true, icon: iconPlay, disabled: testDisabled, tip: "校验凭据并测试平台连通性"}).Clicked() {
								if a.writeBlocked() {
									a.invalidate()
									return
								}
								if a.remoteBotTesting == nil {
									a.remoteBotTesting = map[string]bool{}
								}
								a.remoteBotTesting[bot.ID] = true
								a.remoteBotFormErr = ""
								a.send(&events.ReloadRemoteBotsCmd{BotID: bot.ID, Test: true})
								a.invalidate()
							}
							if appBtn(c, p, "rbot-edit-"+bot.ID, "编辑", btnOpts{kind: btnGhost, small: true, icon: iconPencil, disabled: readonly}).Clicked() {
								if a.writeBlocked() {
									a.invalidate()
									return
								}
								a.openEditRemoteBot(*bot)
								a.invalidate()
							}
							if a.remoteBotConfirmDel == bot.ID {
								if appBtn(c, p, "rbot-del-confirm-"+bot.ID, "确认删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: readonly}).Clicked() {
									a.remoteBotConfirmDel = ""
									if a.writeBlocked() {
										a.invalidate()
										return
									}
									if err := a.store.DeleteIMBot(bot.ID); err != nil {
										a.toast("删除失败："+err.Error(), false)
									} else {
										if a.remoteBotFormOpen && a.remoteBotForm.EditID == bot.ID {
											a.closeRemoteBotForm()
										}
										a.loadRemoteBots()
										a.send(&events.ReloadRemoteBotsCmd{})
										a.toast("已删除远程打包机器人", true)
									}
									a.invalidate()
								}
							} else if appBtn(c, p, "rbot-del-"+bot.ID, "删除", btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: readonly}).Clicked() {
								if a.writeBlocked() {
									a.invalidate()
									return
								}
								a.remoteBotConfirmDel = bot.ID
								a.remoteBotDelAt = time.Now()
								a.toast("再次点击「确认删除」将移除该机器人", true)
								a.invalidate()
							}
						})
					})
				}
			})
		}
	})
}

// remoteBotModal 新增/编辑远程打包机器人的模态弹窗（Iter 13：替代原内联表单，避免撑长设置页）。
func (a *App) remoteBotModal(c *ui.Context, p appPalette) {
	if !a.remoteBotFormOpen {
		return
	}
	open := a.remoteBotFormOpen
	readonly := a.writeBlocked()
	title := "新增远程打包机器人"
	if a.remoteBotForm.EditID != "" {
		title = "编辑远程打包机器人"
	}
	m := ui.Modal(c, &open, func() {
		panel := p.card(ui.Column(c.Key("rbot-modal-panel"))).Width(780).Padding(16, 18).Gap(10).Radius(14).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("rbot-modal-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c.Key("rbot-modal-title"), title).FontSize(16).Bold().TextColor(p.Text).Grow(1).SingleLine()
				if appIconBtn(c, p, "rbot-modal-close", iconWinClose, "关闭", false).Clicked() {
					a.closeRemoteBotForm()
					a.invalidate()
				}
			})
			ui.Box(c.Key("rbot-modal-div")).FillWidth().Height(1).Background(p.Border)
			ui.Scroll(c.Key("rbot-modal-scroll")).Height(560).FillWidth().TrackScroll(&a.remoteBotModalScroll).Children(func() {
				ui.Column(c.Key("rbot-modal-body")).FillWidth().Padding(0, 8).Children(func() {
					a.remoteBotFormView(c, p, readonly)
				})
			})
		})
	})
	if m.Dismissed() && a.remoteBotFormOpen {
		a.closeRemoteBotForm()
		a.invalidate()
	}
}

func shortClock(ts string) string {
	ts = strings.TrimSpace(ts)
	if len(ts) >= 16 && strings.Contains(ts, " ") {
		return ts[11:16]
	}
	return ts
}

// remoteBotFormView 新增/编辑机器人表单内容（渲染在模态弹窗的滚动区内，Iter 13）。
func (a *App) remoteBotFormView(c *ui.Context, p appPalette, readonly bool) {
	f := &a.remoteBotForm
	editing := f.EditID != ""
	errText := func(field string) {
		if msg := a.remoteBotFormErrs[field]; msg != "" {
			ui.Text(c.Key("rbot-err-"+field), msg).FontSize(11.5).TextColor(p.DangerText)
		}
	}

	form := ui.Column(c.Key("rbot-form")).FillWidth().Gap(12)
	form.Children(func() {
		if a.remoteBotFormErr != "" && editing {
			errBox := p.inset(ui.Row(c.Key("rbot-form-err-row"))).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
				Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3))
			errBox.Children(func() {
				ui.Icon(c, iconAlert).FontSize(13).TextColor(p.DangerText).Shrink(0)
				ui.Text(c.Key("rbot-form-err"), a.remoteBotFormErr).FontSize(12).TextColor(p.DangerText).Grow(1).Tooltip(a.remoteBotFormErr)
				if appBtn(c, p, "rbot-retry", "重试连接", btnOpts{kind: btnSecondary, small: true, icon: iconRefresh, disabled: readonly}).Clicked() {
					if a.remoteBotTesting == nil {
						a.remoteBotTesting = map[string]bool{}
					}
					a.remoteBotTesting[f.EditID] = true
					a.remoteBotFormErr = ""
					a.send(&events.ReloadRemoteBotsCmd{BotID: f.EditID, Test: true, Reconnect: true})
					a.invalidate()
				}
			})
		}

		// 名称
		formCol(c, p, "rbot-f-name", "名称", "", func() ui.Element {
			return ui.TextInput(c.Key("rbot-name"), &f.Name).Placeholder("例如：发布助手").FillWidth().Padding(7, 10).Radius(8).Disabled(readonly)
		})
		errText("name")

		// 平台二段控件
		ui.Row(c.Key("rbot-f-provider")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("rbot-f-provider-l"), "平台").Width(72).FontSize(12).FontWeight(600).TextColor(p.TextSecondary).Shrink(0)
			idx := 0
			if f.Provider == "dingtalk" {
				idx = 1
			}
			provs := []string{"feishu", "dingtalk"}
			labels := []string{"飞书", "钉钉"}
			seg := ui.SegmentedBase(c.Key("rbot-provider"), &idx, 2)
			seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("平台").Shrink(0).Children(func() {
				for i, label := range labels {
					s := seg.Segment(i).Padding(5, 16).Radius(8).FocusRing(false).Disabled(readonly)
					if i == idx {
						s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border)
					} else {
						s.TextColor(p.TextMuted)
					}
					s.Children(func() { ui.Text(c, label).FontSize(12.5).SingleLine() })
				}
			})
			if idx >= 0 && idx < len(provs) && provs[idx] != f.Provider {
				f.Provider = provs[idx]
				// 切换平台清空未保存的专属字段
				f.FeishuAppID, f.FeishuSecret = "", ""
				f.DingClientID, f.DingSecret, f.DingRobotCode = "", "", ""
				f.ShowSecret = false
				f.HasSavedSecret = editing && f.OriginalProvider == f.Provider && f.HasSavedSecret
				if f.OriginalProvider != f.Provider {
					f.HasSavedSecret = false
				}
				delete(a.remoteBotFormErrs, "app_id")
				delete(a.remoteBotFormErrs, "secret")
				delete(a.remoteBotFormErrs, "client_id")
				delete(a.remoteBotFormErrs, "robot_code")
				a.remoteBotAllowConfirm = false
				a.invalidate()
			}
		})
		errText("provider")

		// 平台专属字段
		if f.Provider == "dingtalk" {
			ui.Text(c.Key("rbot-ding-title"), "── 钉钉专属 ──").FontSize(12).FontWeight(600).TextColor(p.TextSecondary)
			formCol(c, p, "rbot-f-ding-cid", "Client ID", "", func() ui.Element {
				return ui.TextInput(c.Key("rbot-dingtalk-clientid"), &f.DingClientID).Placeholder("dingxxxx").FillWidth().Padding(7, 10).Radius(8).Font("monospace").Disabled(readonly)
			})
			errText("client_id")
			secretPH := "Client Secret"
			if editing && f.OriginalProvider == f.Provider && f.HasSavedSecret {
				secretPH = "已配置（留空保持不变）"
			}
			formCol(c, p, "rbot-f-ding-secret", "Client Secret", "", func() ui.Element {
				return a.remoteBotSecretInput(c, p, "rbot-dingtalk-secret", &f.DingSecret, &f.ShowSecret, secretPH, readonly)
			})
			errText("secret")
			formCol(c, p, "rbot-f-ding-robot", "RobotCode", "", func() ui.Element {
				return ui.TextInput(c.Key("rbot-dingtalk-robotcode"), &f.DingRobotCode).Placeholder("dingxxxx").FillWidth().Padding(7, 10).Radius(8).Font("monospace").Disabled(readonly)
			})
			errText("robot_code")
			ui.Text(c.Key("rbot-ding-hint"), "在钉钉开发者后台创建企业内部应用 → 添加机器人 → 消息接收模式选「Stream 模式」→ 发布应用版本；机器人需在企业内部群或单聊中 @ 使用；无需公网地址。需要 Client ID、Client Secret 与 RobotCode。").
				FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5)
		} else {
			ui.Text(c.Key("rbot-feishu-title"), "── 飞书专属 ──").FontSize(12).FontWeight(600).TextColor(p.TextSecondary)
			formCol(c, p, "rbot-f-fs-appid", "App ID", "", func() ui.Element {
				return ui.TextInput(c.Key("rbot-feishu-appid"), &f.FeishuAppID).Placeholder("cli_a1b2c3d4e5f6").FillWidth().Padding(7, 10).Radius(8).Font("monospace").Disabled(readonly)
			})
			errText("app_id")
			secretPH := "App Secret"
			if editing && f.OriginalProvider == f.Provider && f.HasSavedSecret {
				secretPH = "已配置（留空保持不变）"
			}
			formCol(c, p, "rbot-f-fs-secret", "App Secret", "", func() ui.Element {
				return a.remoteBotSecretInput(c, p, "rbot-feishu-secret", &f.FeishuSecret, &f.ShowSecret, secretPH, readonly)
			})
			errText("secret")
			ui.Text(c.Key("rbot-feishu-hint"), "在飞书开放平台创建企业自建应用 → 应用能力添加「机器人」→ 权限管理申请应用身份权限 im:message.p2p_msg:readonly、im:message.group_at_msg:readonly、im:message:send_as_bot → 事件与回调订阅方式选「使用长连接接收事件」并添加 im.message.receive_v1 → 创建版本并发布。无需公网地址。").
				FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5)
		}

		// 授权范围
		ui.Text(c.Key("rbot-f-allow-title"), "── 授权范围 ──").FontSize(12).FontWeight(600).TextColor(p.TextSecondary)
		formCol(c, p, "rbot-f-allow", "允许的用户 / 群（每行一个标识）", "", func() ui.Element {
			return ui.TextArea(c.Key("rbot-allow"), &f.AllowText).Placeholder("ou_xxx / zhangsan / chat_id…").FillWidth().Height(78).Font("monospace").FontSize(12.5).Disabled(readonly)
		})
		ui.Text(c.Key("rbot-allow-hint"), "飞书填 open_id 或 chat_id；钉钉填 staffId 或 conversationId。留空表示拒绝所有；需显式添加后才可触发。").FontSize(11.5).TextColor(p.TextMuted)
		errText("allow")
		ui.Checkbox(c.Key("rbot-allow-all"), &f.AllowAll, "允许所有人 / 群（不推荐，企业内任何人可触发打包）").Disabled(readonly)
		if f.AllowAll {
			warn := "开启后企业内任意成员/群均可触发打包"
			if a.remoteBotAllowConfirm {
				warn += "；再次点击「保存」确认"
			}
			ui.Text(c.Key("rbot-allow-all-warn"), warn).FontSize(11.5).TextColor(p.WarningText)
		} else if a.remoteBotAllowConfirm {
			a.remoteBotAllowConfirm = false
		}

		// 可触发配置
		ui.Text(c.Key("rbot-f-cfg-title"), "可触发配置").FontSize(12).FontWeight(600).TextColor(p.TextSecondary)
		if len(f.ConfigRows) == 0 {
			ui.Text(c.Key("rbot-cfg-none"), "暂无可选择的部署配置，请先创建部署配置。").FontSize(12).TextColor(p.TextMuted)
		} else {
			q := strings.ToLower(strings.TrimSpace(a.remoteBotCfgFilter))
			visible := 0
			for i := range f.ConfigRows {
				row := f.ConfigRows[i]
				if q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.ConfigID+" "+row.Alias), q) {
					continue
				}
				visible++
			}
			ui.Row(c.Key("rbot-cfg-filter-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(c.Key("rbot-cfg-filter"), &a.remoteBotCfgFilter).Placeholder("筛选配置名称 / 配置 ID / 别名…").Grow(1).Padding(5, 8).Radius(7).FontSize(12).Disabled(readonly)
				ui.Text(c.Key("rbot-cfg-count"), fmt.Sprintf("显示 %d / %d", visible, len(f.ConfigRows))).FontSize(11.5).TextColor(p.TextMuted).Shrink(0)
			})
			cfgBox := p.inset(ui.Column(c.Key("rbot-configs"))).FillWidth().Padding(6, 8).Gap(4)
			cfgBox.Children(func() {
				shown := 0
				for i := range f.ConfigRows {
					row := &f.ConfigRows[i]
					if q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.ConfigID+" "+row.Alias), q) {
						continue
					}
					if shown > 0 {
						ui.Box(c.Key("rbot-cfg-div-" + row.ConfigID)).FillWidth().Height(1).Background(p.Divider)
					}
					shown++
					ui.Column(c.Key("rbot-cfg-row-"+row.ConfigID)).FillWidth().Gap(4).Padding(4, 0).Children(func() {
						ui.Row(c.Key("rbot-cfg-main-" + row.ConfigID)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
							label := row.Name
							if row.Deleted {
								label = "已删除的配置"
							}
							ui.Checkbox(c.Key("rbot-cfg-"+row.ConfigID), &row.Selected, label).Disabled(readonly)
							if row.Deleted {
								ui.Text(c.Key("rbot-cfg-name-"+row.ConfigID), "配置 ID："+row.ConfigID).FontSize(11.5).TextColor(p.TextMuted).Grow(1).SingleLine().Tooltip("原配置已删除，勾选保留仅作为记录，不会触发打包；取消勾选并保存可清理该授权行。")
								chip(c, "rbot-cfg-deleted-"+row.ConfigID, "配置已删除", p.DangerText, p.DangerSoft, false)
							} else {
								ui.Text(c.Key("rbot-cfg-name-"+row.ConfigID), "配置名："+row.Name).FontSize(11.5).TextColor(p.TextMuted).Grow(1).SingleLine()
							}
							ui.Text(c.Key("rbot-cfg-alias-l-"+row.ConfigID), "别名").FontSize(11.5).TextColor(p.TextMuted).Shrink(0)
							ui.TextInput(c.Key("rbot-alias-"+row.ConfigID), &row.Alias).Placeholder("留空直接使用配置名").Width(170).Padding(5, 8).Radius(7).FontSize(12).Disabled(readonly)
							if row.Deleted {
								// 已删除配置不展示分支能力标签
							} else if row.GitEnabled && row.GitAllowBranch {
								chip(c, "rbot-cfg-chip-"+row.ConfigID, "可指定分支", p.AccentTextSoft, p.AccentSoft, false)
							} else {
								chip(c, "rbot-cfg-chip-"+row.ConfigID, "仅默认分支", p.TextSecondary, p.NeutralSoft, false)
							}
						})
						if msg := a.remoteBotFormErrs["alias:"+row.ConfigID]; msg != "" {
							ui.Text(c.Key("rbot-alias-err-"+row.ConfigID), msg).FontSize(11.5).TextColor(p.DangerText)
						}
					})
				}
				if shown == 0 {
					ui.Text(c.Key("rbot-cfg-no-match"), "没有匹配的配置").FontSize(12).TextColor(p.TextMuted).Padding(8, 4)
				}
			})
		}
		errText("configs")
		ui.Text(c.Key("rbot-cfg-hint"), "别名可留空（直接使用配置名）；同机器人内别名唯一、不区分大小写、不能是内置指令词。「可指定分支 / 仅默认分支」来自各配置「Git 拉取与分支」设置。指令示例：「打包 cmdb」「打包 cmdb feature/login」。").
			FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5)

		// 启用 + 底部按钮
		ui.Checkbox(c.Key("rbot-enabled"), &f.Enabled, "启用机器人（保存并连接）").Disabled(readonly)
		ui.Row(c.Key("rbot-form-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c.Key("rbot-form-actions-sp")).Grow(1)
			if appBtn(c, p, "rbot-cancel", "取消", btnOpts{kind: btnGhost, small: true, disabled: readonly}).Clicked() {
				a.closeRemoteBotForm()
				a.invalidate()
			}
			if appBtn(c, p, "rbot-save", "保存", btnOpts{kind: btnSecondary, small: true, disabled: readonly}).Clicked() {
				a.saveRemoteBotForm(false)
			}
			if appBtn(c, p, "rbot-save-test", "保存并测试连接", btnOpts{kind: btnPrimary, small: true, disabled: readonly || (editing && a.remoteBotTesting[f.EditID])}).Clicked() {
				a.saveRemoteBotForm(true)
			}
		})
	})
}

// remoteBotSecretInput 密钥输入框：默认密文显示，右侧眼睛按钮切换明文/密文。
func (a *App) remoteBotSecretInput(c *ui.Context, p appPalette, key string, val *string, show *bool, placeholder string, readonly bool) ui.Element {
	row := ui.Row(c.Key(key + "-row")).FillWidth().AlignItems(ui.Center).Gap(6)
	row.Children(func() {
		in := ui.TextInput(c.Key(key), val).Placeholder(placeholder).Grow(1).Padding(7, 10).Radius(8).Font("monospace").Disabled(readonly)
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

// splitAllowEntries 将多行白名单按换行/逗号/分号/空白拆分去重，并按平台前缀归类为用户/群。
func splitAllowEntries(provider, text string) (users, chats []string) {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '\n', '\r', '\t', ',', '，', ';', '；', ' ':
			return true
		}
		return false
	})
	seen := map[string]bool{}
	for _, raw := range fields {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		isChat := false
		if provider == "dingtalk" {
			isChat = strings.HasPrefix(strings.ToLower(v), "cid")
		} else {
			isChat = strings.HasPrefix(strings.ToLower(v), "oc_")
		}
		if isChat {
			chats = append(chats, v)
		} else {
			users = append(users, v)
		}
	}
	return users, chats
}

// saveRemoteBotForm 校验并保存机器人配置、凭据与授权配置；test=true 时随后测试连接。
func (a *App) saveRemoteBotForm(test bool) {
	if a.writeBlocked() {
		a.invalidate()
		return
	}
	if a.store == nil {
		a.toast("本地存储不可用，无法保存机器人", false)
		a.invalidate()
		return
	}
	f := &a.remoteBotForm
	errs := map[string]string{}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		errs["name"] = "请填写机器人名称"
	} else if len([]rune(name)) > 30 {
		errs["name"] = "名称不能超过 30 字"
	} else {
		for i := range a.remoteBots {
			b := a.remoteBots[i]
			if b.ID != f.EditID && b.Provider == f.Provider && strings.EqualFold(strings.TrimSpace(b.Name), name) {
				errs["name"] = "已存在同名机器人"
				break
			}
		}
	}
	editing := f.EditID != ""
	sameProvider := editing && f.OriginalProvider == f.Provider && f.HasSavedSecret
	var secrets map[string]string
	appID := strings.TrimSpace(f.FeishuAppID)
	clientID := strings.TrimSpace(f.DingClientID)
	robotCode := strings.TrimSpace(f.DingRobotCode)
	if f.Provider == "dingtalk" {
		if clientID == "" {
			errs["client_id"] = "请填写 Client ID"
		}
		if strings.TrimSpace(f.DingSecret) == "" && !sameProvider {
			errs["secret"] = "请填写 Client Secret"
		}
		if robotCode == "" {
			errs["robot_code"] = "请填写 RobotCode"
		}
		sec := strings.TrimSpace(f.DingSecret)
		if sec == "" && sameProvider {
			sec = " "
		}
		secrets = map[string]string{"client_id": clientID, "client_secret": sec, "robot_code": robotCode}
	} else {
		if appID == "" {
			errs["app_id"] = "请填写 App ID"
		} else if !strings.HasPrefix(appID, "cli_") {
			errs["app_id"] = "App ID 需以 cli_ 开头"
		}
		if strings.TrimSpace(f.FeishuSecret) == "" && !sameProvider {
			errs["secret"] = "请填写 App Secret"
		}
		sec := strings.TrimSpace(f.FeishuSecret)
		if sec == "" && sameProvider {
			sec = " "
		}
		secrets = map[string]string{"app_id": appID, "app_secret": sec}
	}
	users, chats := splitAllowEntries(f.Provider, f.AllowText)
	if !f.AllowAll && len(users) == 0 && len(chats) == 0 {
		errs["allow"] = "请填写允许的用户或群，或开启允许所有人"
	}
	selected := 0
	aliasSeen := map[string]string{}
	for i := range f.ConfigRows {
		row := &f.ConfigRows[i]
		if !row.Selected {
			continue
		}
		selected++
		alias := strings.TrimSpace(row.Alias)
		row.Alias = alias
		if alias == "" {
			continue
		}
		key := "alias:" + row.ConfigID
		low := strings.ToLower(alias)
		switch {
		case len([]rune(alias)) > 20:
			errs[key] = "别名不能超过 20 字"
		case remoteAliasReserved[low]:
			errs[key] = "别名不能使用内置指令词"
		case !remoteAliasRe.MatchString(alias):
			errs[key] = "别名仅可包含字母、数字、_、-"
		default:
			if other, dup := aliasSeen[low]; dup {
				errs[key] = "别名重复（与配置「" + other + "」冲突）"
			} else {
				aliasSeen[low] = row.Name
			}
		}
	}
	if selected == 0 {
		errs["configs"] = "请至少勾选一个可触发配置"
	}
	if len(errs) > 0 {
		a.remoteBotFormErrs = errs
		a.remoteBotAllowConfirm = false
		a.invalidate()
		return
	}
	if f.AllowAll && !a.remoteBotAllowConfirm {
		a.remoteBotAllowConfirm = true
		a.toast("再次点击「保存」确认允许所有人/群触发打包", true)
		a.invalidate()
		return
	}
	// 保留原密钥：编辑同平台且 Secret 留空时不覆盖旧密钥
	if sameProvider {
		if old, err := a.store.GetIMBotSecrets(f.EditID); err == nil && old != nil {
			if f.Provider == "feishu" {
				if strings.TrimSpace(f.FeishuSecret) == "" && old["app_secret"] != "" {
					secrets["app_secret"] = old["app_secret"]
				}
			} else {
				if strings.TrimSpace(f.DingSecret) == "" && old["client_secret"] != "" {
					secrets["client_secret"] = old["client_secret"]
				}
			}
		}
	}
	var existing *model.IMBot
	for i := range a.remoteBots {
		if a.remoteBots[i].ID == f.EditID {
			b := a.remoteBots[i]
			existing = &b
			break
		}
	}
	bot := model.IMBot{}
	if existing != nil {
		bot = *existing
	}
	if bot.ConfigMeta == nil {
		bot.ConfigMeta = map[string]string{}
	}
	meta := map[string]string{}
	for k, v := range bot.ConfigMeta {
		if k == "_hasSecret" {
			continue
		}
		meta[k] = v
	}
	if f.Provider == "feishu" {
		meta["feishu_app_id"] = appID
		delete(meta, "dingtalk_client_id")
		delete(meta, "dingtalk_robot_code")
	} else {
		meta["dingtalk_client_id"] = clientID
		meta["dingtalk_robot_code"] = robotCode
		delete(meta, "feishu_app_id")
	}
	bot.Provider = f.Provider
	bot.Name = name
	bot.Enabled = f.Enabled
	bot.AllowAll = f.AllowAll
	bot.AllowedUsers = users
	bot.AllowedChats = chats
	bot.ConfigMeta = meta
	bot.LastError = ""
	if bot.Enabled {
		bot.Status = "connecting"
	} else {
		bot.Status = "disabled"
	}
	if err := a.store.SaveIMBot(&bot, secrets); err != nil {
		a.toast("保存远程机器人失败："+err.Error(), false)
		a.invalidate()
		return
	}
	cfgRows := make([]model.IMBotConfig, 0, selected)
	for i := range f.ConfigRows {
		row := f.ConfigRows[i]
		if !row.Selected {
			continue
		}
		alias := strings.TrimSpace(row.Alias)
		if strings.EqualFold(alias, row.Name) {
			alias = ""
		}
		cfgRows = append(cfgRows, model.IMBotConfig{BotID: bot.ID, ConfigID: row.ConfigID, Alias: alias, Enabled: true})
	}
	if err := a.store.SaveIMBotConfigs(bot.ID, cfgRows); err != nil {
		a.toast("保存机器人授权配置失败："+err.Error(), false)
		a.invalidate()
		return
	}
	a.loadRemoteBots()
	a.closeRemoteBotForm()
	if a.remoteBotTesting == nil {
		a.remoteBotTesting = map[string]bool{}
	}
	if test {
		botID := bot.ID
		a.remoteBotTesting[botID] = true
		a.send(&events.ReloadRemoteBotsCmd{BotID: botID, Test: true, Reconnect: true})
		a.toast("远程打包机器人已保存，正在测试连接…", true)
	} else {
		a.send(&events.ReloadRemoteBotsCmd{})
		a.toast("远程打包机器人已保存", true)
	}
	a.invalidate()
}

// remoteLogStatusView 指令状态 → 文案与配色。
func remoteLogStatusView(p appPalette, status string) (string, ui.Color, ui.Color, bool) {
	switch status {
	case "accepted", "running":
		return "运行中", p.AccentTextSoft, p.AccentSoft, true
	case "completed_ok":
		return "成功", p.SuccessText, p.SuccessSoft, true
	case "rejected":
		return "已拒绝", p.WarningText, p.WarningSoft, false
	case "completed_fail", "interrupted":
		return "失败", p.DangerText, p.DangerSoft, true
	case "cancelled":
		return "已取消", p.TextSecondary, p.NeutralSoft, false
	case "duplicate":
		return "重复丢弃", p.TextMuted, p.NeutralSoft, false
	default:
		return status, p.TextMuted, p.NeutralSoft, false
	}
}

// remoteLogsCard 设置页「远程指令记录」卡片。
func (a *App) remoteLogsCard(c *ui.Context, p appPalette) {
	if !a.remoteLogsLoaded {
		a.loadRemoteLogs()
	}
	card := p.card(ui.Column(c.Key("rlog-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("rlog-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "rlog-sec", "远程指令记录", "最近 500 条来自飞书 / 钉钉的打包指令与触发结果", iconFile).Grow(1)
			if appBtn(c, p, "rlog-refresh", "刷新", btnOpts{kind: btnSecondary, small: true, icon: iconRefresh, tip: "重新读取远程指令记录"}).Clicked() {
				a.loadRemoteLogs()
				a.invalidate()
			}
		})
		// 筛选分段
		ui.Row(c.Key("rlog-filters")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			filters := []struct{ key, label, val string }{
				{"rlog-filter-all", "全部", ""},
				{"rlog-filter-ok", "成功", "ok"},
				{"rlog-filter-rejected", "已拒绝", "rejected"},
				{"rlog-filter-fail", "失败", "fail"},
			}
			for _, ft := range filters {
				tab := pillTab(c, p, ft.key, a.remoteLogsFilter == ft.val)
				tab.Children(func() {
					ui.Text(c, ft.label).FontSize(12.5).SingleLine()
				})
				if tab.Clicked() {
					if a.remoteLogsFilter != ft.val {
						a.remoteLogsFilter = ft.val
						a.loadRemoteLogs()
						a.invalidate()
					}
				}
			}
		})
		if a.remoteLogsErr != "" {
			ui.Text(c.Key("rlog-err"), a.remoteLogsErr).FontSize(12).TextColor(p.DangerText)
		}
		if len(a.remoteLogs) == 0 {
			if a.remoteLogsErr != "" {
				return
			}
			if a.remoteLogsFilter != "" {
				ui.Text(c.Key("rlog-filter-empty"), "没有符合条件的指令记录").FontSize(12.5).TextColor(p.TextMuted).Padding(8, 4)
			} else {
				emptyState(c, p, "rlog-empty", iconFile, "暂无远程指令", "在飞书或钉钉中向机器人发送「打包 配置名」后，记录会出现在这里")
			}
			return
		}
		list := p.inset(ui.Column(c.Key("rlog-list"))).FillWidth().Padding(2, 2).Gap(0)
		list.Children(func() {
			for i := range a.remoteLogs {
				lg := &a.remoteLogs[i]
				if i > 0 {
					ui.Box(c.Key("rlog-div-" + lg.ID)).FillWidth().Height(1).Background(p.Divider)
				}
				stText, stFg, stBg, stDot := remoteLogStatusView(p, lg.Status)
				row := ui.Column(c.Key("rlog-row-"+lg.ID)).FillWidth().Gap(4).Padding(9, 12)
				row.Children(func() {
					ui.Row(c.Key("rlog-row1-" + lg.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ts := lg.CreatedAt
						if len(ts) >= 19 {
							ts = ts[5:19]
						}
						ui.Text(c.Key("rlog-time-"+lg.ID), ts).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).Shrink(0)
						chip(c, "rlog-prov-"+lg.ID, providerLabel(lg.Provider), p.AccentTextSoft, p.AccentSoft, false)
						ui.Text(c.Key("rlog-bot-"+lg.ID), lg.BotName).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
						sender := lg.SenderName
						if sender == "" {
							sender = lg.SenderID
						}
						chatLabel := "单聊"
						if lg.ChatType != "p2p" {
							chatLabel = lg.ChatID
							if chatLabel == "" {
								chatLabel = "群聊"
							}
						}
						ui.Text(c.Key("rlog-who-"+lg.ID), sender+"/"+chatLabel).FontSize(12).TextColor(p.TextSecondary).SingleLine().Grow(1).Tooltip(sender + " / " + chatLabel)
						chip(c, "rlog-status-"+lg.ID, stText, stFg, stBg, stDot)
					})
					ui.Row(c.Key("rlog-row2-" + lg.ID)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						raw := strings.TrimSpace(lg.RawText)
						if raw == "" {
							raw = "（无指令内容）"
						}
						ui.Text(c.Key("rlog-raw-"+lg.ID), raw).FontSize(12).Font("monospace").TextColor(p.Text).SingleLine().Grow(1).Tooltip(raw)
						summary := ""
						sColor := p.TextSecondary
						switch lg.Status {
						case "accepted", "completed_ok", "cancelled":
							if lg.RunID != "" {
								br := lg.Branch
								if br == "" {
									br = "-"
								}
								summary = fmt.Sprintf("run %s · 分支 %s", lg.RunID, br)
							}
						case "rejected":
							summary = lg.Error
							if summary == "" {
								summary = lg.Reply
							}
							sColor = p.DangerText
						case "completed_fail", "interrupted":
							summary = lg.Error
							if summary == "" {
								summary = lg.Reply
							}
							sColor = p.DangerText
						}
						if summary != "" {
							ui.Text(c.Key("rlog-sum-"+lg.ID), summary).FontSize(12).TextColor(sColor).SingleLine().MaxWidth(420).Shrink(0).Tooltip(summary)
						}
					})
				})
			}
		})
	})
}

// gitRemoteValidate 与 gitsync 保持一致的远端名校验（供配置详情表单使用）。
func gitRemoteValid(remote string) bool {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return false
	}
	return gitsync.ValidateRemote(remote) == nil
}
