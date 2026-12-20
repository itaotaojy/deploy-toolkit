// notify_policy_ui.go 设置页「通知发送策略」卡片（T-N-09）：
// 静默时段输入与校验；限流队列与超长截断的说明（后端固定策略，见 docs/ui-design.md 3.7）。
package ui

import (
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/notify"
)

const notifyPolicyErrText = "格式应为 HH:MM-HH:MM（如 23:00-07:00），开始与结束时间不能相同"

// notifyPolicyCard 设置页「通知发送策略」卡片。
func (a *App) notifyPolicyCard(c *ui.Context, p appPalette) {
	if !a.notifyPolicyLoaded {
		a.notifyPolicyLoaded = true
		v := ""
		if a.store != nil {
			if got, err := a.store.GetSetting(notify.SettingQuietHours); err == nil {
				v = got
			}
		}
		a.notifyPolicyInput = v
		a.notifyPolicySaved = v
		a.notifyPolicyErr = ""
		a.notifyPolicyBad = ""
	}
	// 用户修改输入后清除旧错误
	if a.notifyPolicyErr != "" && a.notifyPolicyInput != a.notifyPolicyBad {
		a.notifyPolicyErr = ""
	}

	card := p.card(ui.Column(c.Key("npolicy-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		sectionTitle(c, p, "npolicy-sec", "发送策略", "静默时段、同渠道限流排队与超长消息截断，避免群机器人被平台限流或夜间刷屏", iconClock)

		// 静默时段输入 + 保存按钮
		ui.Row(c.Key("npolicy-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("npolicy-l-quiet"), "静默时段").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			ui.TextInput(c.Key("npolicy-quiet"), &a.notifyPolicyInput).
				Placeholder("如 23:00-07:00，留空不启用").
				Width(240).Font("monospace").Padding(7, 10).Radius(8)
			if appBtn(c, p, "npolicy-save", "保存策略", btnOpts{kind: btnPrimary, icon: iconSave, small: true, tip: "保存静默时段设置"}).Clicked() {
				a.saveNotifyPolicy()
			}
		})

		// 错误行（非法输入时显示）
		if a.notifyPolicyErr != "" {
			errRow := p.inset(ui.Row(c.Key("npolicy-err-row"))).FillWidth().Padding(8, 12).
				Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Gap(6)
			errRow.Children(func() {
				ui.Icon(c, iconAlert).FontSize(13).TextColor(p.DangerText).Shrink(0)
				ui.Text(c.Key("npolicy-err"), a.notifyPolicyErr).FontSize(12).TextColor(p.DangerText).Grow(1)
			})
		}

		// 说明行
		hint := func(key any, text string) {
			ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0).Padding(1, 0, 0, 0)
				ui.Text(c, text).FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5).Grow(1)
			})
		}
		hint("npolicy-hint-quiet", "静默时段：期间仅「任务失败」实时发送，其余通知暂缓到结束后按渠道合并为一条推送；留空关闭，支持跨午夜（如 23:00-07:00）。")
		hint("npolicy-hint-rate", "限流队列：同一渠道最多 20 条/分钟，超出自动排队等待；网络错误 / 429 / 5xx 自动重试 3 次。")
		hint("npolicy-hint-trunc", "超长截断：按渠道上限截断尾部并保留开头，以「…（已截断，完整内容见通知记录）」结尾；通知记录中保留完整正文。测试消息直接发送，不受静默与队列限制。")
	})
}

// saveNotifyPolicy 校验并保存静默时段设置；非法输入显示卡片内错误行。
func (a *App) saveNotifyPolicy() {
	if a.writeBlocked() {
		a.invalidate()
		return
	}
	qh, enabled, err := notify.ParseQuietHours(a.notifyPolicyInput)
	if err != nil {
		a.notifyPolicyErr = notifyPolicyErrText
		a.notifyPolicyBad = a.notifyPolicyInput
		a.invalidate()
		return
	}
	val := ""
	if enabled {
		val = qh.String()
	}
	if a.store != nil {
		if err := a.store.SetSetting(notify.SettingQuietHours, val); err != nil {
			a.notifyPolicyErr = "保存失败：" + err.Error()
			a.notifyPolicyBad = a.notifyPolicyInput
			a.invalidate()
			return
		}
	}
	a.notifyPolicyInput = val
	a.notifyPolicySaved = val
	a.notifyPolicyErr = ""
	a.notifyPolicyBad = ""
	a.toast("通知发送策略已保存", true)
	a.invalidate()
}
