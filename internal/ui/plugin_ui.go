// plugin_ui.go 插件市场弹窗：详情 / 安装确认 / 卸载（引用拦截）/ 错误。
package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/plugin"
)

// openPluginDetail 打开插件详情弹窗（version 为空时默认激活版本或索引最新版）。
func (a *App) openPluginDetail(name, version string) {
	a.mu.Lock()
	a.pluginDetailName = name
	a.pluginDetailVersion = version
	a.pluginModal = "detail"
	a.pluginInstallErr = ""
	a.mu.Unlock()
}

// closePluginModal 关闭插件弹窗并清理安装计划临时目录。
func (a *App) closePluginModal() {
	if a.pluginPlan != nil {
		a.pluginPlan.Cleanup()
		a.pluginPlan = nil
	}
	a.pluginModal = ""
	a.pluginModalTitle = ""
	a.pluginInstallErr = ""
	a.pluginInstalling = false
	a.pluginModalForce = false
	a.pluginConfirmRemove = ""
	a.pluginRemoveRefs = nil
}

// pluginRequestPlan 请求后台生成安装计划（成功后由 PluginPlanResult 打开确认弹窗）。
func (a *App) pluginRequestPlan(name, version, localPath string, force bool) {
	if a.writeBlocked() {
		return
	}
	a.mu.Lock()
	a.pluginBusy = "plan:" + name
	a.pluginInstallErr = ""
	a.mu.Unlock()
	a.send(&events.PluginPlanCmd{Name: name, Version: version, LocalPath: localPath, Force: force})
}

// pluginDetailInfo 汇总详情弹窗需要的数据。
type pluginDetailInfo struct {
	Name            string
	Version         string
	Kind            string
	Description     string
	Author          string
	Tier            string
	Permissions     []string
	Manifest        *plugin.Manifest
	Readme          string
	Versions        []string
	SHA256          string
	HasSig          bool
	Signed          bool
	Revoked         bool
	RevokedReason   string
	Installed       bool // 该插件已安装（任意版本）
	InstalledActive string
	SelectedArmed   bool // 选中版本 == 已安装激活版本
	Enabled         bool
	UpgradeTo       string
}

func (a *App) pluginDetailInfo(name string, selVer string) pluginDetailInfo {
	info := pluginDetailInfo{Name: name, Tier: plugin.TierCommunity, Kind: "step"}
	inst := a.installedPlugin(name)
	idx := a.pluginIndex
	var ip *plugin.IndexPlugin
	if idx != nil {
		ip = idx.Find(name)
	}
	if selVer == "" {
		switch {
		case inst != nil:
			selVer = inst.Record.Version
		case ip != nil:
			selVer = ip.LatestStable()
		}
	}
	// 可选版本列表
	if ip != nil {
		for _, v := range ip.Versions {
			info.Versions = append(info.Versions, v.Version)
		}
	} else if inst != nil {
		info.Versions = append(info.Versions, inst.Versions...)
	}
	if len(info.Versions) > 0 {
		found := false
		for _, v := range info.Versions {
			if v == selVer {
				found = true
				break
			}
		}
		if !found {
			selVer = info.Versions[0]
		}
	}
	info.Version = selVer
	if inst != nil {
		info.Installed = true
		info.InstalledActive = inst.Record.Version
		info.Enabled = inst.Enabled
		info.UpgradeTo = inst.UpgradeTo
		info.SelectedArmed = inst.Record.Version == selVer
		info.Tier = inst.Record.Tier
		info.Kind = inst.Record.Kind
		info.Description = inst.Record.Description
		if info.SelectedArmed {
			info.Manifest = inst.Manifest
			info.Readme = plugin.ReadReadme(inst.Dir)
		}
	}
	if info.Manifest == nil && ip != nil {
		info.Manifest = ip.Manifest
	}
	if info.Readme == "" && ip != nil {
		info.Readme = ip.Readme
	}
	if ip != nil {
		if info.Tier == plugin.TierCommunity {
			info.Tier = ip.Tier
		}
		if info.Description == "" {
			info.Description = ip.DisplayDescription()
		}
		info.Author = ip.DisplayAuthor()
		if v := ip.Version(selVer); v != nil {
			info.SHA256 = v.SHA256
			info.Revoked = v.Revoked
			info.RevokedReason = v.RevokedReason
			if v.Sig != "" {
				info.HasSig = true
				info.Signed = true
			}
			if len(info.Permissions) == 0 {
				info.Permissions = append(info.Permissions, v.Permissions...)
			}
		}
	}
	if info.Manifest != nil {
		if info.Manifest.Kind != "" {
			info.Kind = info.Manifest.Kind
		}
		if info.Description == "" {
			info.Description = info.Manifest.Description
		}
		if info.Author == "" {
			info.Author = info.Manifest.Author
		}
		info.Permissions = append([]string{}, info.Manifest.Permissions...)
	}
	if info.Author == "" {
		info.Author = name
	}
	return info
}

// pluginModals 全局插件弹窗入口（由 view 调用）。
func (a *App) pluginModals(c *ui.Context, p appPalette) {
	switch a.pluginModal {
	case "detail":
		a.pluginDetailModal(c, p)
	case "confirm":
		a.pluginConfirmModal(c, p)
	case "error":
		a.pluginErrorModal(c, p)
	case "uninstall":
		a.pluginUninstallModal(c, p)
	}
}

// ---------- 详情弹窗 ----------

func (a *App) pluginDetailModal(c *ui.Context, p appPalette) {
	open := a.pluginModal == "detail"
	m := ui.Modal(c, &open, func() {
		info := a.pluginDetailInfo(a.pluginDetailName, a.pluginDetailVersion)
		if len(info.Versions) > 0 && a.pluginDetailVersion == "" {
			a.pluginDetailVersion = info.Version
			info = a.pluginDetailInfo(a.pluginDetailName, a.pluginDetailVersion)
		}
		if a.pluginDetailVersion != "" && a.pluginDetailVersion != info.Version {
			// 选中版本失效（如切换插件）：回落到有效版本
			a.pluginDetailVersion = info.Version
			info = a.pluginDetailInfo(a.pluginDetailName, info.Version)
		}
		panel := p.card(ui.Column(c.Key("plg-detail-modal"))).Width(680).Padding(24, 26).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			// 头部
			tfg, tbg := pluginTierColors(p, info.Tier)
			ui.Row(c.Key("plg-detail-head")).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
				tile(c, p, "plg-detail-ico", firstLetter(info.Name), iconPackage, tfg, tbg)
				col := ui.Column(c.Key("plg-detail-titles")).Grow(1).Gap(3)
				col.Children(func() {
					ui.Row(c.Key("plg-detail-name-row")).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("plg-detail-name"), info.Name).FontSize(17).Bold().TextColor(p.Text).SingleLine()
						chip(c, "plg-detail-tier", plugin.TierText(info.Tier), tfg, tbg, false)
						chip(c, "plg-detail-kind", plugin.KindText(info.Kind), p.TextSecondary, p.NeutralSoft, false)
						if info.Manifest != nil && info.Manifest.RuntimeValue() == plugin.RuntimeContainer {
							chip(c, "plg-detail-runtime", "容器运行时", p.AccentTextSoft, p.AccentSoft, false)
						}
					})
					ui.Text(c.Key("plg-detail-meta"), "作者 "+info.Author).FontSize(12).TextColor(p.TextMuted).SingleLine()
					if info.Description != "" {
						ui.Text(c.Key("plg-detail-desc"), info.Description).FontSize(13).TextColor(p.TextSecondary).LineHeight(1.5)
					}
				})
				if appBtn(c, p, "plg-detail-close", "关闭", btnOpts{kind: btnGhost, small: true}).Clicked() {
					a.closePluginModal()
				}
			})

			// 权限
			ui.Text(c.Key("plg-detail-perm-t"), "权限（告知级，非沙箱）").FontSize(12.5).FontWeight(600).TextColor(p.TextSecondary)
			ui.Row(c.Key("plg-detail-perms")).FillWidth().Wrap().Gap(6).Children(func() {
				if len(info.Permissions) == 0 {
					ui.Text(c.Key("plg-detail-perms-none"), "不需要特殊权限").FontSize(12).TextColor(p.TextMuted)
					return
				}
				for _, perm := range info.Permissions {
					chip(c, "plg-detail-perm-"+perm, perm+" "+plugin.PermissionText(perm), p.WarningText, p.WarningSoft, true)
				}
			})
			if info.Manifest != nil && info.Manifest.RuntimeValue() == plugin.RuntimeContainer {
				img := plugin.PluginImageName(info.Name, info.Version)
				ui.Text(c.Key("plg-detail-runtime-note"),
					"容器运行时：首次执行时用本机 Docker 构建镜像 "+img+"；未声明 network 权限时以 --network none 运行，声明 fs-read / fs-write 时以只读 / 读写方式挂载插件目录。").
					FontSize(12).TextColor(p.TextMuted).LineHeight(1.5)
			}

			// 输入参数
			ui.Text(c.Key("plg-detail-inputs-t"), "输入参数（inputs）").FontSize(12.5).FontWeight(600).TextColor(p.TextSecondary)
			var fields []plugin.Field
			if info.Manifest != nil {
				fields = info.Manifest.Inputs.Fields()
			}
			if len(fields) == 0 {
				ui.Text(c.Key("plg-detail-inputs-none"), "无输入参数").FontSize(12).TextColor(p.TextMuted)
			} else {
				box := p.inset(ui.Column(c.Key("plg-detail-inputs"))).FillWidth().Padding(10, 12).Gap(6)
				box.Children(func() {
					for _, f := range fields {
						line := f.Name
						meta := f.Type
						if f.Required {
							meta += " · 必填"
						}
						if f.Default != nil {
							meta += fmt.Sprintf(" · 默认 %v", f.Default)
						}
						if len(f.Enum) > 0 {
							meta += fmt.Sprintf(" · 可选 %v", f.Enum)
						}
						ui.Row(c.Key("plg-detail-in-" + f.Name)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
							ui.Text(c.Key("plg-detail-in-n-"+f.Name), line).FontSize(12.5).Font("monospace").TextColor(p.Text).Width(150).Shrink(0).SingleLine()
							ui.Text(c.Key("plg-detail-in-m-"+f.Name), meta).FontSize(11.5).TextColor(p.TextMuted).Shrink(0)
							if f.Description != "" {
								ui.Text(c.Key("plg-detail-in-d-"+f.Name), f.Description).FontSize(12).TextColor(p.TextSecondary).Grow(1).SingleLine().Tooltip(f.Description)
							}
						})
					}
				})
			}

			// README（纯文本保留换行，最多 12 行）
			ui.Text(c.Key("plg-detail-readme-t"), "README").FontSize(12.5).FontWeight(600).TextColor(p.TextSecondary)
			readme := strings.TrimSpace(info.Readme)
			if readme == "" {
				ui.Text(c.Key("plg-detail-readme-none"), "无 README").FontSize(12).TextColor(p.TextMuted)
			} else {
				lines := strings.Split(strings.ReplaceAll(readme, "\r\n", "\n"), "\n")
				if len(lines) > 12 {
					lines = append(lines[:12], "…")
				}
				box := p.inset(ui.Column(c.Key("plg-detail-readme"))).FillWidth().Padding(10, 12)
				box.Children(func() {
					ui.Text(c.Key("plg-detail-readme-text"), strings.Join(lines, "\n")).FontSize(12).Font("monospace").TextColor(p.TextSecondary).LineHeight(1.55)
				})
			}

			// 版本选择 + 撤销提示 + 校验信息
			ui.Row(c.Key("plg-detail-ver-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("plg-detail-ver-l"), "版本").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
				if len(info.Versions) > 0 {
					verOpts := make([]string, len(info.Versions))
					for i, v := range info.Versions {
						label := v
						if idx := a.pluginIndex; idx != nil {
							if ip := idx.Find(info.Name); ip != nil {
								if iv := ip.Version(v); iv != nil && iv.Revoked {
									label = v + "（已撤销）"
								}
							}
						}
						verOpts[i] = label
					}
					// Select 需要选项文本 == 当前值：用临时值承接，再映射回版本号
					curLabel := info.Version
					for i, v := range info.Versions {
						if v == info.Version {
							curLabel = verOpts[i]
						}
					}
					sel := curLabel
					ui.Select(c.Key("plg-detail-ver"), &sel, verOpts).Width(220)
					if sel != curLabel {
						for i, label := range verOpts {
							if label == sel {
								a.pluginDetailVersion = info.Versions[i]
								info.Version = a.pluginDetailVersion
							}
						}
					}
				} else {
					ui.Text(c.Key("plg-detail-ver-only"), info.Version).FontSize(12.5).Font("monospace").TextColor(p.Text)
				}
				if info.Installed {
					chip(c, "plg-detail-active", "已安装 "+info.InstalledActive, p.SuccessText, p.SuccessSoft, true)
				}
				if info.Revoked {
					chip(c, "plg-detail-revoked", "已撤销", p.DangerText, p.DangerSoft, true)
				}
			})
			if info.Revoked {
				reason := info.RevokedReason
				if reason == "" {
					reason = "未说明原因"
				}
				ui.Text(c.Key("plg-detail-revoked-reason"), "该版本已撤销："+reason).FontSize(12).TextColor(p.DangerText)
			}
			checkLine := ""
			if info.SHA256 != "" {
				short := info.SHA256
				if len(short) > 12 {
					short = short[:12]
				}
				sig := "未签名"
				if info.Signed {
					sig = "已签名"
				}
				checkLine = fmt.Sprintf("校验：sha256 %s… · 签名 %s", short, sig)
			}
			if checkLine != "" {
				ui.Text(c.Key("plg-detail-check"), checkLine).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
			}
			a.pluginDetailVersion = info.Version

			// 底部按钮
			ui.Row(c.Key("plg-detail-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("plg-detail-sp")).Grow(1)
				busy := a.pluginBusy != ""
				if info.UpgradeTo != "" {
					if appBtn(c, p, "plg-detail-upgrade", "升级到 "+info.UpgradeTo, btnOpts{kind: btnPrimary, icon: iconArrowUp, disabled: busy}).Clicked() {
						if !a.writeBlocked() {
							a.mu.Lock()
							a.pluginBusy = "upgrade:" + info.Name
							a.pluginModal = ""
							a.mu.Unlock()
							a.send(&events.PluginUpgradeCmd{Name: info.Name})
						}
					}
				}
				if info.Installed {
					label := "卸载"
					if a.pluginBusy == "remove:"+info.Name {
						label = "卸载中…"
					}
					if appBtn(c, p, "plg-detail-remove", label, btnOpts{kind: btnDanger, icon: iconTrash, disabled: busy}).Clicked() {
						if !a.writeBlocked() {
							a.mu.Lock()
							a.pluginBusy = "remove:" + info.Name
							a.mu.Unlock()
							a.send(&events.PluginRemoveCmd{Name: info.Name, Force: false})
						}
					}
				}
				if info.SelectedArmed {
					appBtn(c, p, "plg-detail-installed", "已安装 ✓", btnOpts{kind: btnGhost, disabled: true}).Clicked()
				} else {
					label := "安装所选版本"
					if info.Installed {
						label = "切换到此版本"
					}
					disabled := busy || info.Revoked || info.Version == ""
					if appBtn(c, p, "plg-detail-install", label, btnOpts{kind: btnPrimary, icon: iconDownload, disabled: disabled, tip: map[bool]string{true: "该版本已撤销，无法安装", false: ""}[info.Revoked]}).Clicked() {
						force := info.Revoked // 已撤销版本在详情中允许走 --force 计划（确认弹窗会提示）
						a.pluginRequestPlan(info.Name, info.Version, "", force)
					}
				}
			})
		})
	})
	if m.Dismissed() && a.pluginModal == "detail" {
		a.closePluginModal()
	}
}

// ---------- 安装确认弹窗 ----------

func (a *App) pluginConfirmModal(c *ui.Context, p appPalette) {
	open := a.pluginModal == "confirm"
	m := ui.Modal(c, &open, func() {
		plan := a.pluginPlan
		if plan == nil {
			a.closePluginModal()
			return
		}
		panel := p.card(ui.Column(c.Key("plg-confirm-modal"))).Width(540).Padding(24, 26).Gap(14).Radius(16).Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			title := fmt.Sprintf("安装插件 %s@%s", plan.Name, plan.Version)
			if plan.UpgradeFrom != "" {
				title = fmt.Sprintf("升级插件 %s：%s → %s", plan.Name, plan.UpgradeFrom, plan.Version)
			}
			ui.Row(c.Key("plg-confirm-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				badge := ui.Box(c.Key("plg-confirm-badge")).Size(40, 40).Radius(11).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconDownload).FontSize(19).TextColor(p.AccentTextSoft) })
				col := ui.Column(c.Key("plg-confirm-titles")).Grow(1).Gap(2)
				col.Children(func() {
					ui.Text(c.Key("plg-confirm-title"), title).FontSize(16.5).Bold().TextColor(p.Text).SingleLine()
					sub := "来源：" + plan.Source
					if plan.IsLocal {
						sub = "来源：本地包（" + plan.LocalPath + "）"
					}
					ui.Text(c.Key("plg-confirm-sub"), sub).FontSize(12).TextColor(p.TextMuted).SingleLine().Tooltip(sub)
				})
			})
			ui.Text(c.Key("plg-confirm-intro"), "该插件将请求以下权限：").FontSize(12.5).TextColor(p.TextSecondary)
			ui.Row(c.Key("plg-confirm-perms")).FillWidth().Wrap().Gap(6).Children(func() {
				if len(plan.Permissions) == 0 {
					ui.Text(c.Key("plg-confirm-perms-none"), "不需要特殊权限").FontSize(12.5).TextColor(p.TextMuted)
					return
				}
				for _, perm := range plan.Permissions {
					chip(c, "plg-confirm-perm-"+perm, perm+" "+plugin.PermissionText(perm), p.WarningText, p.WarningSoft, true)
				}
			})
			box := p.inset(ui.Column(c.Key("plg-confirm-note"))).FillWidth().Padding(10, 12).Gap(6)
			containerRuntime := plan.Manifest != nil && plan.Manifest.RuntimeValue() == plugin.RuntimeContainer
			box.Children(func() {
				if containerRuntime {
					ui.Text(c.Key("plg-confirm-sandbox"), "插件容器由本机 Docker 运行；未声明 network 权限时使用 --network none 隔离网络，请确认来源可信。").FontSize(12).TextColor(p.TextMuted)
					ui.Text(c.Key("plg-confirm-runtime"), "运行时：容器（Docker）。首次执行时在本机构建镜像，需已安装并启动 Docker；未声明 network 权限时容器无网络。").FontSize(12).TextColor(p.TextMuted)
				} else {
					ui.Text(c.Key("plg-confirm-sandbox"), "插件代码将在你的用户权限下运行（非沙箱），请确认来源可信。").FontSize(12).TextColor(p.TextMuted)
					ui.Text(c.Key("plg-confirm-runtime"), "运行时：stdio 子进程（直接在本机执行入口程序）。").FontSize(12).TextColor(p.TextMuted)
				}
				short := plan.SHA256
				if len(short) > 12 {
					short = short[:12]
				}
				ui.Text(c.Key("plg-confirm-check"), fmt.Sprintf("校验：sha256 %s… · 签名 %s", short, plan.SigStatus)).FontSize(12).TextColor(p.TextSecondary)
			})
			if plan.Revoked {
				ui.Text(c.Key("plg-confirm-revoked"), "警告：该版本已被撤销："+plan.RevokedReason+"（--force 强制安装）").FontSize(12).TextColor(p.DangerText)
			}
			if plan.UpgradeFrom != "" {
				ui.Text(c.Key("plg-confirm-from"), fmt.Sprintf("将升级：%s → %s（旧版本保留用于回滚）", plan.UpgradeFrom, plan.Version)).FontSize(12).TextColor(p.TextSecondary)
			}
			if plan.AlreadyInstalled {
				ui.Checkbox(c.Key("plg-confirm-force"), &a.pluginModalForce, "已安装该版本，确认将覆盖重装（--force）")
			}
			if a.pluginInstallErr != "" {
				ui.Text(c.Key("plg-confirm-err"), a.pluginInstallErr).FontSize(12.5).TextColor(p.DangerText)
			}
			ui.Row(c.Key("plg-confirm-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("plg-confirm-sp")).Grow(1)
				if appBtn(c, p, "plg-confirm-cancel", "取消", btnOpts{kind: btnGhost, disabled: a.pluginInstalling}).Clicked() {
					a.closePluginModal()
				}
				label := "确认安装"
				if plan.AlreadyInstalled {
					label = "覆盖重装"
				}
				disabled := a.pluginInstalling || (plan.AlreadyInstalled && !a.pluginModalForce)
				if a.pluginInstalling {
					label = "正在安装…"
				}
				if appBtn(c, p, "plg-confirm-ok", label, btnOpts{kind: btnPrimary, icon: iconDownload, disabled: disabled}).Clicked() {
					a.mu.Lock()
					a.pluginInstalling = true
					a.pluginInstallErr = ""
					a.pluginBusy = "install:" + plan.Name
					a.mu.Unlock()
					a.send(&events.PluginInstallCmd{
						Name: plan.Name, Version: plan.Version, LocalPath: plan.LocalPath,
						Force: plan.Force || a.pluginModalForce,
					})
				}
			})
		})
	})
	if m.Dismissed() && a.pluginModal == "confirm" && !a.pluginInstalling {
		a.closePluginModal()
	}
}

// ---------- 错误弹窗 ----------

func (a *App) pluginErrorModal(c *ui.Context, p appPalette) {
	open := a.pluginModal == "error"
	m := ui.Modal(c, &open, func() {
		panel := p.card(ui.Column(c.Key("plg-error-modal"))).Width(520).Padding(24, 26).Gap(14).Radius(16).Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("plg-error-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				badge := ui.Box(c.Key("plg-error-badge")).Size(40, 40).Radius(11).Background(p.DangerSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconInfo).FontSize(19).TextColor(p.DangerText) })
				col := ui.Column(c.Key("plg-error-titles")).Grow(1).Gap(2)
				col.Children(func() {
					title := a.pluginModalTitle
					if title == "" {
						title = "操作失败"
					}
					ui.Text(c.Key("plg-error-title"), title).FontSize(16.5).Bold().TextColor(p.Text).SingleLine()
					ui.Text(c.Key("plg-error-sub"), "已阻止本次操作，现有插件与配置未受影响").FontSize(12).TextColor(p.TextMuted).SingleLine()
				})
			})
			box := p.inset(ui.Column(c.Key("plg-error-body"))).FillWidth().Padding(12, 14)
			box.Children(func() {
				ui.Text(c.Key("plg-error-text"), a.pluginInstallErr).FontSize(12.5).TextColor(p.DangerText).LineHeight(1.6)
			})
			ui.Row(c.Key("plg-error-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("plg-error-sp")).Grow(1)
				if appBtn(c, p, "plg-error-close", "关闭", btnOpts{kind: btnPrimary}).Clicked() {
					a.closePluginModal()
				}
			})
		})
	})
	if m.Dismissed() && a.pluginModal == "error" {
		a.closePluginModal()
	}
}

// ---------- 卸载确认（被配置引用拦截） ----------

func (a *App) pluginUninstallModal(c *ui.Context, p appPalette) {
	open := a.pluginModal == "uninstall"
	m := ui.Modal(c, &open, func() {
		name := a.pluginConfirmRemove
		panel := p.card(ui.Column(c.Key("plg-uninstall-modal"))).Width(500).Padding(24, 26).Gap(14).Radius(16).Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("plg-uninstall-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				badge := ui.Box(c.Key("plg-uninstall-badge")).Size(40, 40).Radius(11).Background(p.DangerSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconTrash).FontSize(18).TextColor(p.DangerText) })
				col := ui.Column(c.Key("plg-uninstall-titles")).Grow(1).Gap(2)
				col.Children(func() {
					ui.Text(c.Key("plg-uninstall-title"), "卸载插件 "+name).FontSize(16.5).Bold().TextColor(p.Text).SingleLine()
					ui.Text(c.Key("plg-uninstall-sub"), "以下配置仍引用该插件：").FontSize(12).TextColor(p.TextMuted).SingleLine()
				})
			})
			box := p.inset(ui.Column(c.Key("plg-uninstall-refs"))).FillWidth().Padding(12, 14).Gap(6)
			box.Children(func() {
				for i, ref := range a.pluginRemoveRefs {
					ui.Row(c.Key(fmt.Sprintf("plg-uninstall-ref-%d", i))).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c.Key(fmt.Sprintf("plg-uninstall-dot-%d", i))).Size(5, 5).Radius(3).Background(p.DangerText).Shrink(0)
						ui.Text(c.Key(fmt.Sprintf("plg-uninstall-ref-t-%d", i)), ref).FontSize(12.5).TextColor(p.Text).SingleLine()
					})
				}
				ui.Text(c.Key("plg-uninstall-warn"), "强制卸载后，这些配置的插件步骤将无法执行，直到重新安装该插件。").FontSize(12).TextColor(p.WarningText).LineHeight(1.5)
			})
			if a.pluginInstallErr != "" {
				ui.Text(c.Key("plg-uninstall-err"), a.pluginInstallErr).FontSize(12.5).TextColor(p.DangerText)
			}
			ui.Row(c.Key("plg-uninstall-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("plg-uninstall-sp")).Grow(1)
				if appBtn(c, p, "plg-uninstall-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
					a.closePluginModal()
				}
				label := "仍然卸载"
				if a.pluginBusy == "remove:"+name {
					label = "正在卸载…"
				}
				if appBtn(c, p, "plg-uninstall-force", label, btnOpts{kind: btnDanger, icon: iconTrash, disabled: a.pluginBusy != ""}).Clicked() {
					a.mu.Lock()
					a.pluginBusy = "remove:" + name
					a.pluginInstallErr = ""
					a.mu.Unlock()
					a.send(&events.PluginRemoveCmd{Name: name, Force: true})
				}
			})
		})
	})
	if m.Dismissed() && a.pluginModal == "uninstall" && a.pluginBusy == "" {
		a.closePluginModal()
	}
}
