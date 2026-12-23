// inbound_ui.go 设置页「入站回调」卡片（T-N-10）：
// 启停本机监听、端口、一次性展示的入站密钥、curl 示例与 IM 回调说明（见 docs/ui-design.md 3.8）。
package ui

import (
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/inbound"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
)

const (
	inboundErrPort   = "端口应为 1–65535 的整数"
	inboundErrURL    = "对外地址需以 http:// 或 https:// 开头（可留空）"
	inboundUIShowKey = "inbound_ui_show" // 是否展开外网回调（高级）配置，默认收起
)

// loadInboundForm 从设置懒加载入站回调表单（仅主线程调用）。
func (a *App) loadInboundForm() {
	a.inboundLoaded = true
	enabled := false
	port := inbound.DefaultPort
	hasSecret := false
	visible := false
	visibleSet := false
	if a.store != nil {
		if v, err := a.store.GetSetting(inbound.SettingEnabled); err == nil && v == "1" {
			enabled = true
		}
		if v, err := a.store.GetSetting(inbound.SettingPort); err == nil && strings.TrimSpace(v) != "" {
			port = v
		}
		if v, err := a.store.GetSetting(inbound.SettingSecret); err == nil && strings.TrimSpace(v) != "" {
			hasSecret = true
		}
		if v, err := a.store.GetSetting(inbound.SettingPublicURL); err == nil {
			a.inboundPublicURL = strings.TrimSpace(v)
		}
		if v, err := a.store.GetSetting(inboundUIShowKey); err == nil && strings.TrimSpace(v) != "" {
			visible = strings.TrimSpace(v) == "1"
			visibleSet = true
		}
	}
	// 未显式设置过展示开关时：已启用监听或已配置密钥的既有用户默认展开，新用户默认收起。
	if !visibleSet && (enabled || hasSecret) {
		visible = true
	}
	a.inboundVisible = visible
	a.inboundPublicURL = strings.TrimSpace(a.inboundPublicURL)
	a.inboundEnabled = enabled
	a.inboundPort = port
	a.inboundHasSecret = hasSecret
	a.inboundSecretReveal = ""
	a.inboundErr = ""
	a.inboundBad = ""
	if hasSecret {
		a.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
	} else {
		a.inboundSecretMask = "未配置（请先生成密钥）"
	}
}

// inboundStatus 计算状态文案与颜色：后台事件优先，未收到事件时按表单给出引导文案。
func (a *App) inboundStatus(p appPalette) (string, ui.Color) {
	if a.inboundStatusErr != "" {
		return "监听失败：" + a.inboundStatusErr, p.DangerText
	}
	if a.inboundStatusGot {
		if a.inboundStatusAddr != "" {
			return "已监听 http://" + a.inboundStatusAddr, p.SuccessText
		}
		return "未启用", p.TextMuted
	}
	if a.inboundEnabled {
		return "保存并应用后开始监听", p.TextMuted
	}
	return "未启用", p.TextMuted
}

// showInboundNotify 主线程处理入站消息提醒：按系统通知设置（notify_mode）弹窗/Toast/应用内提示。
func (a *App) showInboundNotify(ev events.InboundNotify) {
	if a.serviceRunning() {
		return
	}
	a.dispatchInboundNotify(ev)
}

// showInboundNotifyBackground 后台 goroutine 直接处理入站提醒（窗口不可见时调用），不排队到主线程帧循环。
func (a *App) showInboundNotifyBackground(ev events.InboundNotify) {
	if a.serviceRunning() {
		return
	}
	a.dispatchInboundNotify(ev)
}

// dispatchInboundNotify 按系统通知设置弹出提醒；窗口不可见时 app 模式自动降级为系统 Toast，避免漏通知。
func (a *App) dispatchInboundNotify(ev events.InboundNotify) {
	icon := "🔔"
	ok := true
	switch ev.Level {
	case "warn":
		icon = "⚠"
	case "error":
		icon = "❌"
		ok = false
	}
	title := icon + " 入站通知：" + ev.Title
	switch a.setNotifyMode {
	case "popup":
		notify.Show(ok, title, ev.Text, notify.WindowsPopup)
	case "toast":
		notify.Show(ok, title, ev.Text, notify.Toast)
	case "off":
		// 仅在通知记录中保留，不额外提醒
	default: // app
		// 窗口不可见：应用内 toast 不会渲染，降级为系统 Toast 提醒，避免通知被攒到重新打开界面。
		if !a.windowVisible() {
			notify.Show(ok, title, ev.Text, notify.Toast)
			return
		}
		a.toast("入站通知："+ev.Title, ok)
	}
}

// openRunLogMain 主线程处理 view_log 回调：打开对应配置详情、切到「日志」页签并选中该运行。
func (a *App) openRunLogMain(configID, runID string) {
	find := func() *model.DeployConfig {
		a.mu.Lock()
		defer a.mu.Unlock()
		for i := range a.configs {
			if a.configs[i].ID == configID {
				c := a.configs[i]
				return &c
			}
		}
		return nil
	}
	cfg := find()
	if cfg == nil {
		a.reloadSnapshots()
		cfg = find()
	}
	if cfg == nil {
		slog.Warn("OpenRunLog：未找到配置", "config", configID, "run", runID)
		return
	}
	a.navTab = 0
	a.openDetail(*cfg)
	a.detail.tab = 0
	a.detail.runID = runID
	a.detail.logView = 0
	a.detail.paused = false
	a.detail.pausedAt = 0
	a.detail.autoScroll = true
	a.detail.filter = ""
	a.loadRunLog(runID)
	a.invalidate()
}

// inboundCard 设置页「入站回调」卡片。
func (a *App) inboundCard(c *ui.Context, p appPalette) {
	if !a.inboundLoaded {
		a.loadInboundForm()
	}
	if a.inboundErr != "" && a.inboundPort != a.inboundBad {
		a.inboundErr = ""
	}
	readonly := a.serviceRunning()

	card := p.card(ui.Column(c.Key("inbound-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("inbound-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "inbound-sec", "外网回调（高级）", "入站回调：接收 IM 卡片按钮动作与外部系统告警推送，仅监听本机回环地址 127.0.0.1；默认隐藏", iconPlug).Grow(1)
			if !a.inboundVisible && a.inboundEnabled {
				chip(c, "inbound-hidden-live", "监听中", p.SuccessText, p.SuccessSoft, true)
			}
			vis := a.inboundVisible
			ui.Row(c.Key("inbound-visible-ctl")).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				ui.Text(c.Key("inbound-visible-label"), "显示配置").FontSize(12.5).TextColor(p.TextSecondary)
				sw := ui.Switch(c.Key("inbound-visible-sw"), &vis)
				_ = sw
			})
			if vis != a.inboundVisible {
				a.inboundVisible = vis
				if a.store != nil {
					_ = a.store.SetSetting(inboundUIShowKey, boolStr(vis))
				}
				a.invalidate()
			}
		})

		if !a.inboundVisible {
			ui.Text(c.Key("inbound-collapsed-hint"), "已收起；开启后展示本机监听、对外地址、入站密钥与接口说明，已有配置不会丢失。").
				FontSize(11.5).TextColor(p.TextMuted)
			return
		}

		// 启用开关（复选框）
		ui.Checkbox(c.Key("inbound-enabled"), &a.inboundEnabled, "启用本机入站回调监听（默认关闭）").Disabled(readonly)

		// 端口 + 状态 + 保存并应用
		ui.Row(c.Key("inbound-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("inbound-l-port"), "监听端口").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			ui.TextInput(c.Key("inbound-port"), &a.inboundPort).Width(100).Font("monospace").Padding(7, 10).Radius(8).Disabled(readonly)
			statusText, statusColor := a.inboundStatus(p)
			ui.Text(c.Key("inbound-status"), statusText).FontSize(12).TextColor(statusColor).Grow(1).SingleLine()
			if appBtn(c, p, "inbound-save", "保存并应用", btnOpts{kind: btnPrimary, icon: iconSave, small: true, disabled: readonly, tip: "保存入站回调设置并让后台重载监听"}).Clicked() {
				a.saveInbound()
			}
		})

		// 卡片按钮对外地址（反向代理/公网 HTTPS；手机/IM 客户端点击按钮需能访问）
		ui.Row(c.Key("inbound-public-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("inbound-l-public"), "对外地址").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			ui.TextInput(c.Key("inbound-public-url"), &a.inboundPublicURL).Grow(1).Font("monospace").Padding(7, 10).Radius(8).Disabled(readonly).Placeholder("https://dtk.example.com")
		})

		// 错误行（端口非法 / 保存失败）
		if a.inboundErr != "" {
			errRow := p.inset(ui.Row(c.Key("inbound-err-row"))).FillWidth().Padding(8, 12).
				Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Gap(6)
			errRow.Children(func() {
				ui.Icon(c, iconAlert).FontSize(13).TextColor(p.DangerText).Shrink(0)
				ui.Text(c.Key("inbound-err"), a.inboundErr).FontSize(12).TextColor(p.DangerText).Grow(1)
			})
		}

		// 入站密钥（生成后仅本次会话明文展示）
		ui.Row(c.Key("inbound-secret-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("inbound-l-secret"), "入站密钥").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			if a.inboundSecretReveal != "" {
				ui.TextInput(c.Key("inbound-secret"), &a.inboundSecretReveal).Grow(1).Font("monospace").Padding(7, 10).Radius(8)
			} else {
				ui.TextInput(c.Key("inbound-secret"), &a.inboundSecretMask).Grow(1).Font("monospace").Padding(7, 10).Radius(8).Disabled(true).TextColor(p.TextMuted)
			}
			if appBtn(c, p, "inbound-gen", "生成密钥", btnOpts{kind: btnSecondary, icon: iconKey, small: true, disabled: readonly, tip: "生成新的入站密钥（仅显示一次，请立即复制保存）"}).Clicked() {
				a.generateInboundSecret()
			}
			if appBtn(c, p, "inbound-copy", "复制", btnOpts{kind: btnSecondary, icon: iconCopy, small: true, disabled: readonly || a.inboundSecretReveal == "", tip: "复制当前显示的入站密钥"}).Clicked() {
				if a.inboundSecretReveal != "" {
					c.WriteClipboard(a.inboundSecretReveal)
					a.toast("已复制入站密钥", true)
				}
			}
		})
		if a.inboundSecretReveal != "" {
			ui.Text(c.Key("inbound-secret-once"), "密钥仅本次显示，关闭设置页或重启后将不再明文展示，请立即复制保存。").FontSize(11.5).TextColor(p.WarningText).SingleLine()
		}

		// 说明行
		hint := func(key any, text string) {
			ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0).Padding(1, 0, 0, 0)
				ui.Text(c, text).FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5).Grow(1)
			})
		}
		port := strings.TrimSpace(a.inboundPort)
		if port == "" {
			port = inbound.DefaultPort
		}
		hint("inbound-hint-notify", "通用入站通知：POST http://127.0.0.1:"+port+"/callbacks/notify —— 请求头 X-DTK-Timestamp（Unix 秒）+ X-DTK-Signature: sha256=<hex>，签名 = HMAC-SHA256(入站密钥, 原始请求体)，时间戳偏差超过 5 分钟拒绝；请求体 {\"title\":\"磁盘告警\",\"text\":\"/data 使用率 92%\",\"level\":\"warn\"}（level: info/warn/error）。入站消息只写入「通知记录」并按系统通知设置提醒，不会触发部署。")
		hint("inbound-hint-public", "对外地址：飞书 / 钉钉运行结果卡片的按钮链接会使用该地址（如反向代理后的 https://dtk.example.com），手机端点击按钮必须可达；留空则使用本机 http://127.0.0.1:"+port+"（仅本机浏览器可用）。")
		hint("inbound-hint-im", "IM 卡片回调：POST/GET http://127.0.0.1:"+port+"/callbacks/im/{渠道ID} —— 动作 cancel_run|redeploy|view_log，参数 action、run_id、expires、token；token = hex(HMAC-SHA256(渠道密钥或入站密钥, \"渠道ID\\n运行ID\\n动作\\n过期时间\"))，每个 token 仅可使用一次、过期拒绝，有效期最长 7 天。")

		// curl 示例块（随端口动态变化）
		codeBox := p.inset(ui.Column(c.Key("inbound-curl"))).FillWidth().Padding(10, 12).Gap(2)
		codeBox.Children(func() {
			lines := []string{
				fmt.Sprintf("curl -X POST http://127.0.0.1:%s/callbacks/notify \\", port),
				`  -H "X-DTK-Timestamp: <unix秒>" -H "X-DTK-Signature: sha256=<签名>" \`,
				`  -d '{"title":"磁盘告警","text":"/data 使用率 92%","level":"warn"}'`,
			}
			for i, ln := range lines {
				ui.Text(c.Key("inbound-curl-"+strconv.Itoa(i)), ln).FontSize(11.5).Font("monospace").TextColor(p.TextSecondary).SingleLine()
			}
		})
	})
}

// saveInbound 校验端口并保存入站回调设置，随后通知后台重载监听。
func (a *App) saveInbound() {
	if a.writeBlocked() {
		a.invalidate()
		return
	}
	port, err := inbound.ParsePort(a.inboundPort)
	if err != nil {
		a.inboundErr = inboundErrPort
		a.inboundBad = a.inboundPort
		a.invalidate()
		return
	}
	a.inboundPort = strconv.Itoa(port)
	pub := strings.TrimRight(strings.TrimSpace(a.inboundPublicURL), "/")
	if pub != "" {
		u, perr := url.Parse(pub)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			a.inboundErr = inboundErrURL
			a.inboundBad = a.inboundPort
			a.invalidate()
			return
		}
	}
	a.inboundPublicURL = pub
	if a.store != nil {
		if err := a.store.SetSetting(inbound.SettingEnabled, boolStr(a.inboundEnabled)); err != nil {
			a.inboundErr = "保存失败：" + err.Error()
			a.inboundBad = a.inboundPort
			a.invalidate()
			return
		}
		if err := a.store.SetSetting(inbound.SettingPort, a.inboundPort); err != nil {
			a.inboundErr = "保存失败：" + err.Error()
			a.inboundBad = a.inboundPort
			a.invalidate()
			return
		}
		if err := a.store.SetSetting(inbound.SettingPublicURL, a.inboundPublicURL); err != nil {
			a.inboundErr = "保存失败：" + err.Error()
			a.inboundBad = a.inboundPort
			a.invalidate()
			return
		}
	}
	a.inboundErr = ""
	a.inboundBad = ""
	a.inboundStatusGot = false
	a.inboundStatusAddr = ""
	a.inboundStatusErr = ""
	a.send(&events.ReloadInboundCmd{})
	a.toast("入站回调设置已保存", true)
	a.invalidate()
}

// generateInboundSecret 生成新的入站密钥并立即保存，在本次会话中一次性明文展示。
func (a *App) generateInboundSecret() {
	if a.writeBlocked() {
		a.invalidate()
		return
	}
	sec, err := inbound.GenerateSecret()
	if err != nil {
		a.toast("生成密钥失败："+err.Error(), false)
		a.invalidate()
		return
	}
	if a.store != nil {
		if err := a.store.SetSetting(inbound.SettingSecret, sec); err != nil {
			a.toast("保存密钥失败："+err.Error(), false)
			a.invalidate()
			return
		}
	}
	a.inboundSecretReveal = sec
	a.inboundHasSecret = true
	a.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
	a.toast("入站密钥已生成，仅显示一次，请立即复制保存", true)
	a.invalidate()
}
