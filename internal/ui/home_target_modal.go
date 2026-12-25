package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// hostLabelByID 按主机 ID 取展示名与地址；主机不存在时退回短 ID。
func (a *App) hostLabelByID(id string) (name, addr string) {
	for _, h := range a.snapshotHosts() {
		if h.ID == id {
			if strings.TrimSpace(h.Name) != "" {
				name = h.Name
			} else {
				name = h.Host
			}
			return name, h.Host
		}
	}
	return shortID(id), ""
}

// targetsFromEntries 把已保存的产物条目展开成「产物 × 主机」可勾选目标项。
func (a *App) targetsFromEntries(entries []model.ArtifactEntry) []actionTargetItem {
	var items []actionTargetItem
	for i, e := range entries {
		for _, tg := range e.Targets {
			name, addr := a.hostLabelByID(tg.Host.ID)
			items = append(items, actionTargetItem{
				EntryID:   e.ID,
				EntryNo:   i + 1,
				Artifact:  e.Artifact,
				HostID:    tg.Host.ID,
				HostName:  name,
				Addr:      addr,
				RemoteDir: tg.RemoteDir,
			})
		}
	}
	return items
}

// openHomeTargetPicker 在首页勾选部署目标后执行部署/重启/上传（与详情页动作栏行为一致）。
func (a *App) openHomeTargetPicker(cfg model.DeployConfig, action string) {
	entries, err := a.store.EntriesOfConfig(cfg.ID)
	if err != nil {
		a.toast("读取部署目标失败: "+err.Error(), false)
		return
	}
	opts := a.targetsFromEntries(entries)
	if len(opts) == 0 {
		a.toast("该配置还没有部署目标，请先到「配置详情」添加目标", false)
		return
	}
	sel := make(map[string]bool, len(opts))
	for _, it := range opts {
		sel[targetKey(it.EntryID, it.HostID)] = true
	}
	a.homeTargetCfg = cfg
	a.homeTargetAction = action
	a.homeTargetOpts = opts
	a.homeTargetSel = sel
	a.homeTargetFilter = ""
	a.homeTargetOpen = true
}

// closeHomeTargetPicker 关闭首页目标勾选弹窗并清空临时状态。
func (a *App) closeHomeTargetPicker() {
	a.homeTargetOpen = false
	a.homeTargetCfg = model.DeployConfig{}
	a.homeTargetAction = ""
	a.homeTargetOpts = nil
	a.homeTargetSel = nil
	a.homeTargetFilter = ""
}

// confirmHomeTargetAction 按勾选的目标发送对应动作命令（部署/重启/上传）。
func (a *App) confirmHomeTargetAction() {
	action := a.homeTargetAction
	cfgID := a.homeTargetCfg.ID
	var picks []events.TargetPick
	for _, o := range a.homeTargetOpts {
		if a.homeTargetSel[targetKey(o.EntryID, o.HostID)] {
			picks = append(picks, events.TargetPick{EntryID: o.EntryID, HostID: o.HostID})
		}
	}
	if len(picks) == 0 {
		a.toast("请至少选择一个部署目标", false)
		return
	}
	switch action {
	case "deploy":
		a.send(&events.StartDeployCmd{ConfigID: cfgID, SkipBuild: false, Targets: picks})
	case "restart":
		a.send(&events.RestartOnlyCmd{ConfigID: cfgID, Targets: picks})
	case "upload":
		a.send(&events.UploadOnlyCmd{ConfigID: cfgID, Targets: picks})
	}
	a.closeHomeTargetPicker()
}

// homeTargetModal 首页配置卡片/列表的动作目标勾选弹窗：按「产物 × 主机」逐项勾选后确认执行。
func (a *App) homeTargetModal(c *ui.Context, p appPalette) {
	if !a.homeTargetOpen {
		return
	}
	opts := a.homeTargetOpts
	q := strings.ToLower(strings.TrimSpace(a.homeTargetFilter))
	filtered := opts
	if q != "" {
		filtered = make([]actionTargetItem, 0, len(opts))
		for _, o := range opts {
			if strings.Contains(strings.ToLower(o.HostName), q) || strings.Contains(strings.ToLower(o.Addr), q) ||
				strings.Contains(strings.ToLower(o.Artifact), q) {
				filtered = append(filtered, o)
			}
		}
	}
	selected := 0
	for _, o := range opts {
		if a.homeTargetSel[targetKey(o.EntryID, o.HostID)] {
			selected++
		}
	}

	m := ui.Modal(c, &a.homeTargetOpen, func() {
		panel := p.card(ui.Column(c.Key("home-target-modal"))).Width(580).Padding(22, 24).Gap(12).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("ht-head")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				badge := ui.Box(c.Key("ht-badge")).Size(34, 34).Radius(10).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() { ui.Icon(c, iconServer).FontSize(16).TextColor(p.AccentTextSoft) })
				ui.Column(c.Key("ht-titles")).Grow(1).Gap(2).Children(func() {
					ui.Text(c.Key("ht-title"), actionTitle(a.homeTargetAction)+" · 选择部署目标").FontSize(15.5).Bold().TextColor(p.Text)
					ui.Text(c.Key("ht-sub"), fmt.Sprintf("%s · 已选 %d / %d", a.homeTargetCfg.Name, selected, len(opts))).
						FontSize(12).TextColor(p.TextMuted).SingleLine()
				})
				if appIconBtn(c, p, "ht-close", iconWinClose, "关闭", false).Clicked() {
					a.closeHomeTargetPicker()
				}
			})

			ui.Row(c.Key("ht-toolbar")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(c.Key("ht-filter"), &a.homeTargetFilter).Placeholder("搜索主机名 / 地址 / 产物").Grow(1).Padding(7, 10).Radius(8)
				if appBtn(c, p, "ht-all", "全选", btnOpts{kind: btnGhost, small: true}).Clicked() {
					for _, o := range opts {
						a.homeTargetSel[targetKey(o.EntryID, o.HostID)] = true
					}
				}
				if appBtn(c, p, "ht-none", "清空", btnOpts{kind: btnGhost, small: true}).Clicked() {
					a.homeTargetSel = map[string]bool{}
				}
			})
			ui.Box(c.Key("ht-div")).FillWidth().Height(1).Background(p.Border)

			if len(filtered) == 0 {
				ui.Row(c.Key("ht-no-match")).FillWidth().Height(180).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c.Key("ht-no-match-text"), "没有匹配的目标，可调整搜索关键字。").FontSize(12).TextColor(p.TextMuted)
				})
			} else {
				ui.Scroll(c.Key("ht-scroll")).Height(300).FillWidth().Children(func() {
					ui.Column(c.Key("ht-options")).FillWidth().Gap(8).Children(func() {
						for _, o := range filtered {
							o := o
							key := targetKey(o.EntryID, o.HostID)
							sel := a.homeTargetSel[key]
							label := o.HostName
							if o.Addr != "" {
								label += " (" + o.Addr + ")"
							}
							btn := ui.ButtonBase(c.Key("ht-opt-"+key)).FillWidth().Padding(9, 11).Radius(9).Gap(10).AlignItems(ui.Center).
								Border(1, p.Border).Background(p.Inset)
							if sel {
								btn.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft).FontWeight(600)
							} else {
								btn.TextColor(p.TextSecondary)
								if btn.Hovered() {
									btn.Background(p.ControlHover)
								}
							}
							btn.Children(func() {
								if sel {
									ui.Icon(c, iconCheck).FontSize(12).TextColor(p.AccentTextSoft).Shrink(0)
								} else {
									ui.Box(c.Key("ht-opt-dot-"+key)).Size(12, 12).Radius(6).Border(1.5, p.BorderStrong).Shrink(0)
								}
								ui.Column(c.Key("ht-opt-main-" + key)).Grow(1).Gap(2).Children(func() {
									ui.Row(c.Key("ht-opt-host-row-" + key)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c.Key("ht-opt-host-"+key), label).FontSize(12.5).SingleLine()
										ui.Text(c.Key("ht-opt-art-"+key), fmt.Sprintf("#%d %s", o.EntryNo, truncateMiddle(o.Artifact, 34))).
											FontSize(11).Font("monospace").TextColor(p.TextMuted).SingleLine()
									})
									if rd := strings.TrimSpace(o.RemoteDir); rd != "" {
										ui.Text(c.Key("ht-opt-dir-"+key), rd).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
									}
								})
							})
							if btn.Clicked() {
								if a.homeTargetSel == nil {
									a.homeTargetSel = map[string]bool{}
								}
								a.homeTargetSel[key] = !a.homeTargetSel[key]
							}
						}
					})
				})
			}

			ui.Box(c.Key("ht-div2")).FillWidth().Height(1).Background(p.Border)
			ui.Row(c.Key("ht-foot")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c.Key("ht-hint"), "仅对勾选的部署目标执行；未勾选的产物-主机不会被上传或重启。").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
				if appBtn(c, p, "ht-cancel", "取消", btnOpts{kind: btnGhost, small: true}).Clicked() {
					a.closeHomeTargetPicker()
				}
				label := "确认" + actionTitle(a.homeTargetAction)
				if appBtn(c, p, "ht-confirm", label, btnOpts{kind: btnPrimary, small: true, icon: iconPlay, disabled: selected == 0}).Clicked() {
					a.confirmHomeTargetAction()
				}
			})
		})
	})
	if m.Dismissed() && a.homeTargetOpen {
		a.closeHomeTargetPicker()
	}
}
