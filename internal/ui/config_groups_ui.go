// config_groups_ui.go 部署配置分组的统一管理：
//   - 部署页「分组管理」弹窗：新增 / 重命名 / 删除分组（配置详情页的「管理分组」也打开此弹窗）；
//   - 分组库持久化在 settings.config_groups，配置详情页只从分组库中选择。
package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const (
	configGroupsSettingKey = "config_groups"
	ungroupedLabel         = "未分组"
	maxConfigGroupNameLen  = 24
)

// configGroupsState 部署页「分组管理」弹窗状态（仅主线程读写）。
type configGroupsState struct {
	open       bool           // 管理弹窗是否打开
	loaded     bool           // 是否已从 settings 加载
	names      []string       // 有序分组名
	input      string         // 新增输入框内容
	err        string         // 最近一次校验/持久化错误
	editing    string         // 正在重命名的原分组名（空=无）
	editValue  string         // 重命名输入框内容
	confirmDel string         // 正在二次确认删除的分组名（空=无）
	scroll     ui.ScrollState // 弹窗内分组列表滚动状态
}

// openConfigGroups 打开「分组管理」弹窗（部署页与配置详情页共用）。
func (a *App) openConfigGroups() {
	a.ensureConfigGroups()
	a.cfgGroups.open = true
	a.cfgGroups.input = ""
	a.cfgGroups.err = ""
	a.cfgGroups.editing = ""
	a.cfgGroups.editValue = ""
	a.cfgGroups.confirmDel = ""
}

// closeConfigGroups 关闭「分组管理」弹窗并清理临时编辑态。
func (a *App) closeConfigGroups() {
	a.cfgGroups.open = false
	a.cfgGroups.input = ""
	a.cfgGroups.err = ""
	a.cfgGroups.editing = ""
	a.cfgGroups.editValue = ""
	a.cfgGroups.confirmDel = ""
}

// ensureConfigGroups 首次使用时从设置读取分组库，并合并配置里已有的历史分组。
func (a *App) ensureConfigGroups() {
	if a.cfgGroups.loaded {
		return
	}
	a.cfgGroups.loaded = true
	a.cfgGroups.names = nil
	if a.store == nil {
		return
	}
	seen := map[string]bool{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == ungroupedLabel || seen[name] {
			return
		}
		seen[name] = true
		a.cfgGroups.names = append(a.cfgGroups.names, name)
	}
	if raw, err := a.store.GetSetting(configGroupsSettingKey); err == nil && strings.TrimSpace(raw) != "" {
		var saved []string
		if json.Unmarshal([]byte(raw), &saved) == nil {
			for _, name := range saved {
				add(name)
			}
		}
	}
	// 兼容此前直接在配置里填写的分组名（分组库为空时也能看到）
	if cfgs, err := a.store.ListConfigs(); err == nil {
		var extra []string
		for _, cfg := range cfgs {
			g := strings.TrimSpace(cfg.Group)
			if g == "" || g == ungroupedLabel || seen[g] {
				continue
			}
			seen[g] = true
			extra = append(extra, g)
		}
		sort.Strings(extra)
		a.cfgGroups.names = append(a.cfgGroups.names, extra...)
	}
}

// saveConfigGroups 持久化分组库到 settings.config_groups。
func (a *App) saveConfigGroups() error {
	if a.store == nil {
		return nil
	}
	raw, err := json.Marshal(a.cfgGroups.names)
	if err != nil {
		return err
	}
	return a.store.SetSetting(configGroupsSettingKey, string(raw))
}

// validateConfigGroupName 校验分组名：非空、长度、保留名与重名（ignore 为当前重命名的原名称）。
func validateConfigGroupName(name string, existing []string, ignore string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "请输入分组名称"
	}
	if utf8.RuneCountInString(name) > maxConfigGroupNameLen {
		return fmt.Sprintf("分组名称不能超过 %d 个字", maxConfigGroupNameLen)
	}
	if name == ungroupedLabel {
		return "「未分组」是保留名称，请换一个名称"
	}
	for _, g := range existing {
		if g == ignore {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(g), name) {
			return fmt.Sprintf("分组「%s」已存在", name)
		}
	}
	return ""
}

// configGroupCount 返回归属到该分组的配置数量。
func (a *App) configGroupCount(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	count := 0
	for _, cfg := range a.configs {
		if strings.TrimSpace(cfg.Group) == name {
			count++
		}
	}
	return count
}

// addConfigGroup 新增分组并持久化；返回是否成功。
func (a *App) addConfigGroup() bool {
	a.ensureConfigGroups()
	name := strings.TrimSpace(a.cfgGroups.input)
	if msg := validateConfigGroupName(name, a.cfgGroups.names, ""); msg != "" {
		a.cfgGroups.err = msg
		return false
	}
	a.cfgGroups.names = append(a.cfgGroups.names, name)
	if err := a.saveConfigGroups(); err != nil {
		a.cfgGroups.names = a.cfgGroups.names[:len(a.cfgGroups.names)-1]
		a.cfgGroups.err = "保存分组失败: " + err.Error()
		return false
	}
	a.cfgGroups.input = ""
	a.cfgGroups.err = ""
	return true
}

// startRenameConfigGroup 进入分组行内重命名状态。
func (a *App) startRenameConfigGroup(name string) {
	a.cfgGroups.editing = name
	a.cfgGroups.editValue = name
	a.cfgGroups.confirmDel = ""
	a.cfgGroups.err = ""
}

// renameConfigGroup 确认重命名：同步更新该分组下所有配置的 group_name。
func (a *App) renameConfigGroup() bool {
	a.ensureConfigGroups()
	oldName := a.cfgGroups.editing
	newName := strings.TrimSpace(a.cfgGroups.editValue)
	if msg := validateConfigGroupName(newName, a.cfgGroups.names, oldName); msg != "" {
		a.cfgGroups.err = msg
		return false
	}
	if newName == oldName {
		a.cfgGroups.editing = ""
		a.cfgGroups.editValue = ""
		a.cfgGroups.err = ""
		return true
	}
	idx := -1
	for i, g := range a.cfgGroups.names {
		if g == oldName {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.cfgGroups.editing = ""
		a.cfgGroups.err = "分组不存在或已被删除"
		return false
	}
	if a.store != nil {
		if err := a.store.RenameConfigGroup(oldName, newName); err != nil {
			a.cfgGroups.err = "重命名分组失败: " + err.Error()
			return false
		}
	}
	oldNames := append([]string(nil), a.cfgGroups.names...)
	a.cfgGroups.names[idx] = newName
	if err := a.saveConfigGroups(); err != nil {
		a.cfgGroups.names = oldNames
		if a.store != nil {
			_ = a.store.RenameConfigGroup(newName, oldName)
		}
		a.cfgGroups.err = "保存分组失败: " + err.Error()
		return false
	}
	a.reloadSnapshots()
	a.cfgGroups.editing = ""
	a.cfgGroups.editValue = ""
	a.cfgGroups.err = ""
	a.cfgGroups.confirmDel = ""
	return true
}

// deleteConfigGroup 删除分组：该分组下配置回到「未分组」。
func (a *App) deleteConfigGroup(name string) bool {
	a.ensureConfigGroups()
	idx := -1
	for i, g := range a.cfgGroups.names {
		if g == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.cfgGroups.confirmDel = ""
		return false
	}
	if a.store != nil {
		if err := a.store.ClearConfigGroup(name); err != nil {
			a.cfgGroups.err = "删除分组失败: " + err.Error()
			return false
		}
	}
	oldNames := append([]string(nil), a.cfgGroups.names...)
	a.cfgGroups.names = append(a.cfgGroups.names[:idx], a.cfgGroups.names[idx+1:]...)
	if err := a.saveConfigGroups(); err != nil {
		a.cfgGroups.names = oldNames
		a.cfgGroups.err = "保存分组失败: " + err.Error()
		return false
	}
	a.reloadSnapshots()
	a.cfgGroups.confirmDel = ""
	a.cfgGroups.err = ""
	if a.cfgGroups.editing == name {
		a.cfgGroups.editing = ""
		a.cfgGroups.editValue = ""
	}
	return true
}

// configGroupModal 部署页「分组管理」弹窗：统一新增、重命名、删除分组。
func (a *App) configGroupModal(c *ui.Context, p appPalette) {
	if !a.cfgGroups.open {
		return
	}
	a.ensureConfigGroups()
	open := a.cfgGroups.open
	m := ui.Modal(c, &open, func() {
		panel := p.card(ui.Column(c.Key("cfg-group-modal-panel"))).Width(580).Padding(22, 24).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("cfg-group-modal-head")).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
				badge := ui.Box(c.Key("cfg-group-modal-badge")).Size(36, 36).Radius(10).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				badge.Children(func() {
					ui.Icon(c, iconLayers).FontSize(17).TextColor(p.AccentTextSoft)
				})
				ui.Column(c.Key("cfg-group-modal-titles")).Grow(1).Gap(3).Children(func() {
					ui.Row(c.Key("cfg-group-modal-title-row")).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("cfg-group-modal-title"), "管理部署配置分组").FontSize(16).Bold().TextColor(p.Text)
						chip(c, "cfg-group-total", fmt.Sprintf("%d 个分组", len(a.cfgGroups.names)), p.TextSecondary, p.Control, false)
					})
					ui.Text(c.Key("cfg-group-modal-sub"), "重命名会自动同步该分组下的配置；删除后其中的配置回到「未分组」。").FontSize(12).TextColor(p.TextMuted)
				})
				if appIconBtn(c, p, "cfg-group-modal-close", iconWinClose, "关闭", false).Clicked() {
					a.closeConfigGroups()
				}
			})
			ui.Box(c.Key("cfg-group-modal-div")).FillWidth().Height(1).Background(p.Border)

			if len(a.cfgGroups.names) > 4 {
				ui.Scroll(c.Key("cfg-group-modal-scroll")).Height(330).FillWidth().TrackScroll(&a.cfgGroups.scroll).Children(func() {
					a.configGroupManagerBody(c, p)
				})
			} else {
				a.configGroupManagerBody(c, p)
			}

			ui.Box(c.Key("cfg-group-modal-div2")).FillWidth().Height(1).Background(p.Border)
			ui.Row(c.Key("cfg-group-modal-foot")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, iconInfo).FontSize(12.5).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c.Key("cfg-group-modal-foot-tip"), "在部署配置详情的「分组」字段中可直接选择这里维护的分组").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
				if appBtn(c, p, "cfg-group-modal-done", "完成", btnOpts{kind: btnPrimary, small: true}).Clicked() {
					a.closeConfigGroups()
				}
			})
		})
	})
	if m.Dismissed() && a.cfgGroups.open {
		a.closeConfigGroups()
	}
}

// configGroupManagerBody 「分组管理」弹窗内容：新增、重命名、删除分组。
func (a *App) configGroupManagerBody(c *ui.Context, p appPalette) {
	a.ensureConfigGroups()
	blocked := a.serviceRunning()

	ui.Column(c.Key("cfg-group-manage")).FillWidth().Gap(12).Children(func() {
		// 新增分组
		ui.Row(c.Key("cfg-group-add-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			inp := ui.TextInput(c.Key("cfg-group-add-input"), &a.cfgGroups.input).
				Placeholder("输入新分组名称，例如：生产 / 测试 / 预发").Grow(1).Disabled(blocked)
			if blocked {
				inp.Tooltip("后台服务运行中，请先停止服务后再修改")
			}
			addBtn := appBtn(c, p, "cfg-group-add", "添加分组", btnOpts{
				kind: btnPrimary, icon: iconPlus, small: true,
				disabled: blocked || strings.TrimSpace(a.cfgGroups.input) == "",
				tip:      "新增一个可供部署配置选择的分组",
			})
			if addBtn.Clicked() && !blocked && !a.writeBlocked() {
				if a.addConfigGroup() {
					a.toast("已添加分组「"+strings.TrimSpace(a.cfgGroups.input)+"」", true)
				}
			}
		})

		if a.cfgGroups.err != "" {
			errRow := p.inset(ui.Row(c.Key("cfg-group-err-row"))).FillWidth().Padding(6, 10).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center)
			errRow.Children(func() {
				ui.Icon(c, iconAlert).FontSize(13).TextColor(p.DangerText).Shrink(0)
				ui.Text(c.Key("cfg-group-err"), a.cfgGroups.err).FontSize(12).TextColor(p.DangerText).Grow(1)
			})
		}

		if len(a.cfgGroups.names) == 0 {
			empty := p.inset(ui.Column(c.Key("cfg-group-empty"))).FillWidth().Padding(16, 18).Gap(4).AlignItems(ui.Center)
			empty.Children(func() {
				ui.Icon(c, iconLayers).FontSize(22).TextColor(p.TextMuted)
				ui.Text(c.Key("cfg-group-empty-title"), "尚未创建分组").FontSize(13).TextColor(p.TextSecondary)
				ui.Text(c.Key("cfg-group-empty-sub"), "添加分组后可在配置详情的「分组」字段中选择；未归类的配置统一显示在「未分组」。").FontSize(11.5).TextColor(p.TextMuted)
			})
			return
		}

		list := p.inset(ui.Column(c.Key("cfg-group-list"))).FillWidth().Padding(6).Gap(2)
		list.Children(func() {
			for i, name := range a.cfgGroups.names {
				name := name
				idx := i
				if a.cfgGroups.editing == name {
					row := ui.Row(c.Key("cfg-group-edit-row-"+itoa(idx))).FillWidth().AlignItems(ui.Center).Gap(8).Padding(6, 8)
					row.Children(func() {
						ui.Icon(c, iconPencil).FontSize(14).TextColor(p.AccentTextSoft).Shrink(0)
						inp := ui.TextInput(c.Key("cfg-group-edit-"+itoa(idx)), &a.cfgGroups.editValue).
							Placeholder("分组名称").Grow(1).Disabled(blocked)
						if blocked {
							inp.Tooltip("后台服务运行中，请先停止服务后再修改")
						}
						if appBtn(c, p, "cfg-group-edit-save-"+itoa(idx), "保存", btnOpts{kind: btnPrimary, small: true, disabled: blocked}).Clicked() && !blocked {
							if a.renameConfigGroup() {
								a.toast("分组已重命名为「"+strings.TrimSpace(a.cfgGroups.editValue)+"」", true)
							}
						}
						if appBtn(c, p, "cfg-group-edit-cancel-"+itoa(idx), "取消", btnOpts{kind: btnGhost, small: true}).Clicked() {
							a.cfgGroups.editing = ""
							a.cfgGroups.editValue = ""
							a.cfgGroups.err = ""
						}
					})
				} else {
					count := a.configGroupCount(name)
					row := ui.Row(c.Key("cfg-group-row-"+itoa(idx))).FillWidth().AlignItems(ui.Center).Gap(10).Padding(7, 8)
					row.Children(func() {
						ib := ui.Box(c.Key("cfg-group-ic-"+itoa(idx))).Size(26, 26).Radius(7).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
						ib.Children(func() {
							ui.Icon(c, iconFolder).FontSize(13).TextColor(p.AccentTextSoft)
						})
						ui.Text(c.Key("cfg-group-name-"+itoa(idx)), name).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
						chip(c, "cfg-group-cnt-"+itoa(idx), fmt.Sprintf("%d 个配置", count), p.TextSecondary, p.Control, false)
						ui.Box(c.Key("cfg-group-sp-" + itoa(idx))).Grow(1)
						if a.cfgGroups.confirmDel != name {
							if appBtn(c, p, "cfg-group-rename-"+itoa(idx), "重命名", btnOpts{kind: btnGhost, small: true, icon: iconPencil, disabled: blocked, tip: "修改分组名称，已归类的配置会自动同步"}).Clicked() && !blocked {
								a.startRenameConfigGroup(name)
							}
							if appBtn(c, p, "cfg-group-del-"+itoa(idx), "删除", btnOpts{kind: btnGhost, small: true, icon: iconTrash, disabled: blocked, tip: "删除分组，其中的配置将移到未分组"}).Clicked() && !blocked {
								a.cfgGroups.confirmDel = name
								a.cfgGroups.editing = ""
								a.cfgGroups.err = ""
							}
						}
					})
					if a.cfgGroups.confirmDel == name {
						confirm := ui.Row(c.Key("cfg-group-del-confirm-"+itoa(idx))).FillWidth().AlignItems(ui.Center).Gap(8).Padding(8, 10).Radius(8).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35))
						confirm.Children(func() {
							ui.Icon(c, iconAlert).FontSize(13).TextColor(p.WarningText).Shrink(0)
							msg := fmt.Sprintf("删除分组「%s」？", name)
							if count > 0 {
								msg = fmt.Sprintf("删除分组「%s」？其中 %d 个配置将移到「未分组」", name, count)
							}
							ui.Text(c.Key("cfg-group-del-msg-"+itoa(idx)), msg).FontSize(12).TextColor(p.WarningText).Grow(1)
							if appBtn(c, p, "cfg-group-del-cancel-"+itoa(idx), "取消", btnOpts{kind: btnGhost, small: true}).Clicked() {
								a.cfgGroups.confirmDel = ""
							}
							if appBtn(c, p, "cfg-group-del-ok-"+itoa(idx), "确认删除", btnOpts{kind: btnDanger, small: true}).Clicked() && !blocked {
								if a.deleteConfigGroup(name) {
									a.toast("已删除分组「"+name+"」", true)
								}
							}
						})
					}
				}
			}
		})

		if blocked {
			ui.Row(c.Key("cfg-group-blocked-row")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(12.5).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c.Key("cfg-group-blocked"), "后台服务运行中，桌面端为只读管理前端；请先停止服务后再增删改分组。").FontSize(11.5).TextColor(p.TextMuted)
			})
		}
	})
}

// configGroupPicker 详情页「分组」字段：只能从统一分组库中选择（含「未分组」），并可直接打开分组管理弹窗。
func (a *App) configGroupPicker(c *ui.Context, p appPalette, val *configForm) ui.Element {
	a.ensureConfigGroups()
	cur := strings.TrimSpace(val.Group)
	choices := append([]string{""}, a.cfgGroups.names...)
	found := cur == ""
	for _, g := range a.cfgGroups.names {
		if g == cur {
			found = true
			break
		}
	}
	if !found {
		// 兼容旧数据：配置上的分组未登记进分组库时仍可展示
		choices = append(choices, cur)
	}

	col := ui.Column(c.Key("dc-group-picker-col")).FillWidth().Gap(6)
	col.Children(func() {
		row := ui.Row(c.Key("dc-group-row")).FillWidth().AlignItems(ui.Center).Wrap().Gap(8)
		row.Children(func() {
			for i, g := range choices {
				g, i := g, i
				selected := cur == g
				label := g
				if g == "" {
					label = ungroupedLabel
				}
				b := ui.ButtonBase(c.Key("dc-group-opt-"+itoa(i))).Padding(4, 12).Radius(999).
					Border(1, p.Border).Background(p.Control).TextColor(p.TextSecondary).Shrink(0).FocusRing(false)
				if selected {
					b.Border(1, p.Accent).Background(p.AccentSoft).TextColor(p.AccentTextSoft)
				} else if b.Hovered() {
					b.Background(p.ControlHover)
				}
				b.Tooltip("使用分组「" + label + "」")
				b.Children(func() {
					ui.Text(c, label).FontSize(12).SingleLine()
				})
				if b.Clicked() {
					val.Group = g
				}
			}
			if appBtn(c, p, "dc-group-manage", "管理分组", btnOpts{kind: btnGhost, small: true, icon: iconSliders, tip: "打开分组管理，统一增删改分组"}).Clicked() {
				a.openConfigGroups()
			}
		})
		ui.Text(c.Key("dc-group-tip"), "分组在「分组管理」中统一维护，修改后这里会同步更新").FontSize(11.5).TextColor(p.TextMuted)
	})
	return col
}
