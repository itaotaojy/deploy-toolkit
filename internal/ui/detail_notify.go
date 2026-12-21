// detail_notify.go 配置详情「通知」页签：按事件配置是否通知、通知渠道与消息模板，
// 并实时预览渲染结果（对应 docs/ui-design.md 第 3.6 节，任务 T-N-05）。
package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
)

// notifyRuleEdit 「通知」页签中一条事件规则的可编辑状态。
type notifyRuleEdit struct {
	Enabled        bool
	Scope          string          // notifyScopeLabels 中的一项
	ChannelIDs     map[string]bool // 指定渠道时选中的渠道 ID
	TemplatePick   string          // 模板下拉当前展示文案
	CustomTemplate string          // 自定义模板正文（选择「自定义模板…」时生效）
}

var notifyScopeLabels = []string{"全部已启用渠道", "选择指定渠道…"}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func templateBuiltinLabel(event string) string { return notify.TemplateChoices(event)[0].Label }
func templateCustomLabel(event string) string  { return notify.TemplateChoices(event)[1].Label }
func isCustomTemplate(event string, pick string) bool {
	return pick == templateCustomLabel(event)
}

// templateValue 把编辑态转换为 notify_rules.template 存储值。
func templateValue(event string, ed notifyRuleEdit) string {
	if isCustomTemplate(event, ed.TemplatePick) {
		return notify.CustomTemplatePrefix + ed.CustomTemplate
	}
	return notify.DefaultTemplateID(event)
}

// loadDetailNotifyRules 读取指定配置的通知规则并补齐内置默认值（仅主线程调用）。
func (a *App) loadDetailNotifyRules(configID string) {
	a.detail.notifyRulesFor = configID
	a.detail.notifyRulesErr = ""
	rules, err := a.store.ListNotifyRules(configID)
	if err != nil {
		a.detail.notifyRulesErr = err.Error()
		return
	}
	byEvent := map[string]model.NotifyRule{}
	for _, r := range rules {
		byEvent[r.Event] = r
	}
	out := make(map[string]notifyRuleEdit, len(notify.AllEvents))
	for _, ev := range notify.AllEvents {
		ed := notifyRuleEdit{
			Enabled:      notify.DefaultRuleEnabled(ev),
			Scope:        notifyScopeLabels[0],
			ChannelIDs:   map[string]bool{},
			TemplatePick: templateBuiltinLabel(ev),
		}
		if r, ok := byEvent[ev]; ok {
			ed.Enabled = r.Enabled
			if len(r.ChannelIDs) > 0 {
				ed.Scope = notifyScopeLabels[1]
				for _, id := range r.ChannelIDs {
					ed.ChannelIDs[id] = true
				}
			}
			if strings.HasPrefix(r.Template, notify.CustomTemplatePrefix) {
				ed.TemplatePick = templateCustomLabel(ev)
				ed.CustomTemplate = strings.TrimPrefix(r.Template, notify.CustomTemplatePrefix)
			}
		}
		out[ev] = ed
	}
	a.detail.notifyRules = out
}

// saveDetailNotifyRules 保存「通知」页签的全部规则。
func (a *App) saveDetailNotifyRules() bool {
	if a.writeBlocked() {
		return false
	}
	cfgID := a.detail.cfg.ID
	channels, err := a.store.ListNotifyChannels()
	if err != nil {
		a.toast("读取通知渠道失败："+err.Error(), false)
		return false
	}
	for _, ev := range notify.AllEvents {
		ed := a.detail.notifyRules[ev]
		var ids []string
		if ed.Scope == notifyScopeLabels[1] {
			for _, ch := range channels {
				if ed.ChannelIDs[ch.ID] {
					ids = append(ids, ch.ID)
				}
			}
			if ed.Enabled && len(ids) == 0 {
				a.toast(fmt.Sprintf("请为「%s」选择至少一个渠道", notify.RuleRowLabel(ev)), false)
				return false
			}
		}
		if isCustomTemplate(ev, ed.TemplatePick) && strings.TrimSpace(ed.CustomTemplate) == "" {
			a.toast(fmt.Sprintf("「%s」选择了自定义模板，请输入模板内容", notify.RuleRowLabel(ev)), false)
			return false
		}
		r := &model.NotifyRule{
			ConfigID:   cfgID,
			Event:      ev,
			Enabled:    ed.Enabled,
			ChannelIDs: ids,
			Template:   templateValue(ev, ed),
		}
		if err := a.store.SaveNotifyRule(r); err != nil {
			a.toast("保存通知规则失败："+err.Error(), false)
			return false
		}
	}
	a.loadDetailNotifyRules(cfgID)
	a.toast("通知规则已保存", true)
	return true
}

// sampleNotifyEvent 预览用示例事件。
func sampleNotifyEvent(cfgName, event string) notify.Event {
	ev := notify.Event{
		Type:       event,
		ConfigName: cfgName,
		Action:     "部署",
		RunID:      "b81073a6",
		Trigger:    "manual",
		Time:       time.Date(2026, 12, 20, 14, 30, 5, 0, time.Local),
	}
	if strings.HasPrefix(event, "schedule_") {
		ev.Action = "定时任务"
		ev.Cron = "0 0 3 * * *"
		ev.Trigger = "schedule"
	}
	switch event {
	case notify.EventRunSuccess:
		ev.Status = "成功"
		ev.Result = "145.170.38.218 成功(1280ms)、145.170.39.63 成功(940ms)"
	case notify.EventRunFailed:
		ev.Status = "失败"
		ev.Result = "145.170.38.218 成功(1280ms)、145.170.39.63 失败(240ms)"
		ev.LogTail = []string{
			"[14:30:02] [UPLOAD] 上传完成 host=145.170.38.218 app.jar -> /opt/app",
			"[14:30:04] [UPLOAD] [ERROR] 主机 145.170.39.63 上传失败：connection reset by peer",
			"[14:30:05] === host=145.170.39.63 失败 (240ms) [UPLOAD] connection reset by peer",
		}
	case notify.EventScheduleSkipped:
		ev.Status = "跳过"
		ev.Result = "上一次运行尚未结束"
	case notify.EventScheduleTimeout:
		ev.Status = "超时"
		ev.Result = "超过 30 分钟未完成，已中止"
	}
	return ev
}

// detailNotifyTab 配置详情「通知」页签。
func (a *App) detailNotifyTab(c *ui.Context, t *ui.Theme, p appPalette) {
	cfgID := a.detail.cfg.ID
	if a.detail.notifyRules == nil || a.detail.notifyRulesFor != cfgID {
		a.loadDetailNotifyRules(cfgID)
	}
	channels, _ := a.store.ListNotifyChannels()

	ui.Scroll(c.Key("dnotify-scroll")).Grow(1).FillWidth().Children(func() {
		ui.Column(c.Key("dnotify")).Gap(14).MaxWidth(1080).FillWidth().Children(func() {
			if a.detail.notifyRulesErr != "" {
				errRow := p.inset(ui.Row(c.Key("dnotify-err-row"))).FillWidth().Padding(8, 12).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Gap(8)
				errRow.Children(func() {
					ui.Text(c.Key("dnotify-err"), "读取通知规则失败："+a.detail.notifyRulesErr).FontSize(12.5).TextColor(p.DangerText).Grow(1)
					if appBtn(c, p, "dnotify-err-retry", "重试", btnOpts{kind: btnSecondary, small: true}).Clicked() {
						a.loadDetailNotifyRules(cfgID)
						a.invalidate()
					}
				})
			}

			card := p.card(ui.Column(c.Key("dnotify-card"))).FillWidth().Padding(18, 20).Gap(14)
			card.Children(func() {
				sectionTitle(c, p, "dnotify-sec", "通知规则", "针对当前配置覆盖全局规则；未配置的事件使用内置默认（失败必发、成功不发）", iconWifi)

				// 全局静默时段提示（T-N-09）
				if a.store != nil {
					if spec, err := a.store.GetSetting(notify.SettingQuietHours); err == nil && strings.TrimSpace(spec) != "" {
						if qh, on, perr := notify.ParseQuietHours(spec); perr == nil && on {
							ui.Row(c.Key("dnotify-quiet")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0)
								ui.Text(c.Key("dnotify-quiet-t"), fmt.Sprintf("当前全局静默时段 %s：期间仅「任务失败」立即发送，其余通知暂缓到结束后合并推送", qh.String())).
									FontSize(11.5).TextColor(p.TextMuted).Grow(1)
							})
						}
					}
				}

				if len(channels) == 0 {
					empty := p.inset(ui.Column(c.Key("dnotify-noch"))).FillWidth().Padding(24, 20).Gap(8).AlignItems(ui.Center)
					empty.Children(func() {
						ui.Text(c.Key("dnotify-noch-t"), "尚未配置通知渠道").FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
						ui.Text(c.Key("dnotify-noch-d"), "先在设置页添加钉钉、企业微信、飞书机器人或自定义 Webhook，再回来配置规则").FontSize(12).TextColor(p.TextMuted).SingleLine()
						if appBtn(c, p, "dnotify-go-settings", "去设置页配置", btnOpts{kind: btnPrimary, icon: iconSliders, small: true}).Clicked() {
							a.navTab = 3
							a.settingsTab = 1 // 通知渠道位于「通知」页签
							a.invalidate()
						}
					})
					return
				}

				rulesBox := p.inset(ui.Column(c.Key("dnotify-rules"))).FillWidth().Gap(0)
				rulesBox.Children(func() {
					for i, ev := range notify.AllEvents {
						if i > 0 {
							ui.Box(c.Key("dnotify-div-" + ev)).FillWidth().Height(1).Background(p.Divider)
						}
						a.detailNotifyRuleRow(c, p, ev, channels)
					}
				})

				// 底部保存区
				ui.Row(c.Key("dnotify-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c.Key("dnotify-hint"), "规则仅作用于当前配置；修改后点击右侧按钮保存生效").FontSize(12).TextColor(p.TextMuted)
					ui.Box(c.Key("dnotify-actions-sp")).Grow(1)
					if appBtn(c, p, "dnotify-save", "保存通知规则", btnOpts{kind: btnPrimary, icon: iconSave}).Clicked() {
						if a.saveDetailNotifyRules() {
							a.invalidate()
						}
					}
				})
			})
		})
	})
}

// detailNotifyRuleRow 单个事件的规则行（编辑态直接写回 detail.notifyRules）。
func (a *App) detailNotifyRuleRow(c *ui.Context, p appPalette, event string, channels []model.NotifyChannel) {
	orig := a.detail.notifyRules[event]
	origIDs := cloneBoolMap(orig.ChannelIDs)
	ed := orig
	ed.ChannelIDs = cloneBoolMap(orig.ChannelIDs)

	row := ui.Column(c.Key("dnr-"+event)).FillWidth().Padding(12, 14).Gap(8)
	row.Children(func() {
		// 第一行：启用勾选 + 渠道范围下拉 + 模板下拉
		ui.Row(c.Key("dnr-head-" + event)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Checkbox(c.Key("dnr-cb-"+event), &ed.Enabled, notify.RuleRowLabel(event))
			ui.Box(c.Key("dnr-sp-" + event)).Grow(1)
			ui.Text(c.Key("dnr-scope-l-"+event), "渠道").FontSize(12).TextColor(p.TextSecondary).Shrink(0)
			ui.Select(c.Key("dnr-scope-"+event), &ed.Scope, notifyScopeLabels).Width(168)
			ui.Text(c.Key("dnr-tpl-l-"+event), "模板").FontSize(12).TextColor(p.TextSecondary).Shrink(0)
			ui.Select(c.Key("dnr-tpl-"+event), &ed.TemplatePick, []string{templateBuiltinLabel(event), templateCustomLabel(event)}).Width(220)
		})

		// 指定渠道：渠道多选胶囊
		if ed.Scope == notifyScopeLabels[1] {
			ui.Row(c.Key("dnr-chs-" + event)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				for _, ch := range channels {
					on := ed.ChannelIDs[ch.ID]
					label := ch.Name
					if !ch.Enabled {
						label += "（已停用）"
					}
					b := pillTab(c, p, "dnr-ch-"+event+"-"+ch.ID, on)
					b.Children(func() {
						ui.Text(c, label).FontSize(12).SingleLine()
					})
					if b.Clicked() {
						if on {
							delete(ed.ChannelIDs, ch.ID)
						} else {
							ed.ChannelIDs[ch.ID] = true
						}
					}
				}
			})
		}

		// 自定义模板输入
		if isCustomTemplate(event, ed.TemplatePick) {
			ui.TextInput(c.Key("dnr-custom-"+event), &ed.CustomTemplate).
				Placeholder("支持变量：{{config}} {{action}} {{status}} {{result}} {{trigger}} {{run_id}} {{time}} {{log_tail}} {{cron}}").
				FillWidth().Padding(7, 10).Radius(8)
		}

		// 模板渲染预览
		cfgName := a.detail.cfg.Name
		if strings.TrimSpace(cfgName) == "" {
			cfgName = "示例配置"
		}
		title, body := notify.RenderTemplate(templateValue(event, ed), event, sampleNotifyEvent(cfgName, event))
		preview := p.inset(ui.Column(c.Key("dnr-prev-"+event))).FillWidth().Padding(8, 10).Gap(3)
		preview.Children(func() {
			ui.Text(c.Key("dnr-prev-t-"+event), "预览 · "+title).FontSize(11.5).FontWeight(600).TextColor(p.TextSecondary).SingleLine()
			ui.Text(c.Key("dnr-prev-b-"+event), body).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).MaxLines(8)
		})
	})

	// 写回编辑态：控件绑定修改了局部 ed，比较后同步回 detail.notifyRules
	if ed.Enabled != orig.Enabled || ed.Scope != orig.Scope || ed.TemplatePick != orig.TemplatePick ||
		ed.CustomTemplate != orig.CustomTemplate || !sameBoolMap(ed.ChannelIDs, origIDs) {
		a.detail.notifyRules[event] = ed
		a.invalidate()
	}
}

func sameBoolMap(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
