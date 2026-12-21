// notify_channels.go 设置页「通知渠道」卡片：渠道列表、新增 / 编辑内联表单、启用开关、
// 二次确认删除与测试发送（对应 docs/ui-design.md 第 3.1–3.3 节）。
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/plugin"
)

// notifyChannelForm 新增 / 编辑通知渠道的表单字段（仅主线程读写）。
type notifyChannelForm struct {
	Name        string
	Kind        string // 展示名（与 notifyKindLabels 对应）
	Format      string // Text | Markdown
	URL         string
	Secret      string
	ClearSecret bool
	Enabled     bool
	AtAll       bool
}

var (
	notifyKindLabels = []string{"钉钉机器人", "企业微信机器人", "飞书机器人", "自定义 Webhook"}
	notifyKindValues = []string{model.NotifyKindDingTalk, model.NotifyKindWeCom, model.NotifyKindFeishu, model.NotifyKindWebhook}
	notifyFmtLabels  = []string{"Text", "Markdown"}
	notifyFmtValues  = []string{"text", "markdown"}
)

func notifyKindLabel(kind string) string {
	for i, k := range notifyKindValues {
		if k == kind {
			return notifyKindLabels[i]
		}
	}
	if name := model.NotifyKindPluginName(kind); name != "" {
		return model.NotifyKindLabel(kind)
	}
	return notifyKindLabels[len(notifyKindLabels)-1]
}

func notifyKindValue(label string) string {
	for i, l := range notifyKindLabels {
		if l == label {
			return notifyKindValues[i]
		}
	}
	if j := strings.Index(label, "插件："); j >= 0 {
		if name := strings.TrimSpace(label[j+len("插件："):]); name != "" {
			return model.NotifyKindPluginPrefix + name
		}
	}
	if strings.HasPrefix(label, model.NotifyKindPluginPrefix) {
		return label
	}
	return model.NotifyKindWebhook
}

// notifyKindSelectOptions 类型下拉选项：内置 4 种 + 已安装且启用的 notifier 插件（插件：<name>）。
func (a *App) notifyKindSelectOptions() []string {
	opts := append([]string{}, notifyKindLabels...)
	seen := map[string]bool{}
	a.ensurePluginData()
	for _, ip := range a.pluginInstalled {
		name := ip.Record.Name
		if name == "" || !ip.Enabled {
			continue
		}
		kind := ip.Record.Kind
		if kind == "" && ip.Manifest != nil {
			kind = ip.Manifest.Kind
		}
		if kind != "notifier" || seen[name] {
			continue
		}
		seen[name] = true
		opts = append(opts, model.NotifyKindLabel(model.NotifyKindPluginPrefix+name))
	}
	return opts
}

func notifyFmtLabel(format string) string {
	if strings.EqualFold(format, "markdown") {
		return "Markdown"
	}
	return "Text"
}

func notifyFmtValue(label string) string {
	if strings.EqualFold(label, "markdown") {
		return "markdown"
	}
	return "text"
}

func notifyKindGlyph(kind string) string {
	switch kind {
	case model.NotifyKindDingTalk:
		return "钉"
	case model.NotifyKindWeCom:
		return "企"
	case model.NotifyKindFeishu:
		return "飞"
	default:
		if notify.IsPluginKind(kind) {
			return "插"
		}
		return "W"
	}
}

// notifyURLFieldLabel 地址/参数输入框标题：插件渠道为「插件参数」，其余为「消息地址」。
func notifyURLFieldLabel(kind string) string {
	if notify.IsPluginKind(kind) {
		return "插件参数"
	}
	return "消息地址"
}

func notifyURLHint(kind string) string {
	if notify.IsPluginKind(kind) {
		return "可留空，或填写 JSON 对象 / URL"
	}
	switch kind {
	case model.NotifyKindDingTalk:
		return "钉钉群 → 群设置 → 机器人 → 自定义机器人，复制 Webhook 地址"
	case model.NotifyKindWeCom:
		return "企业微信群 → 群机器人 → 添加机器人 → 复制 Webhook 地址"
	case model.NotifyKindFeishu:
		return "飞书群 → 设置 → 群机器人 → 添加机器人 → 自定义机器人，复制 Webhook 地址"
	default:
		return "任意接收 JSON POST 的地址，消息体包含 event、title、text 字段"
	}
}

// notifyURLWarning 地址与所选类型域名明显不符时给出不阻断的提示（允许反向代理）。
func notifyURLWarning(kind, rawURL string) string {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	if u == "" {
		return ""
	}
	switch kind {
	case model.NotifyKindDingTalk:
		if !strings.Contains(u, "dingtalk.com") && !strings.Contains(u, "dingtalk") {
			return "该地址不像钉钉机器人地址（通常以 oapi.dingtalk.com 开头），确认继续？"
		}
	case model.NotifyKindWeCom:
		if !strings.Contains(u, "qyapi.weixin.qq.com") && !strings.Contains(u, "weixin") {
			return "该地址不像企业微信机器人地址（通常以 qyapi.weixin.qq.com 开头），确认继续？"
		}
	case model.NotifyKindFeishu:
		if !strings.Contains(u, "feishu") && !strings.Contains(u, "larksuite") {
			return "该地址不像飞书机器人地址（通常以 open.feishu.cn 开头），确认继续？"
		}
	}
	return ""
}

// reloadNotifyChannels 从存储重新读取通知渠道列表（仅主线程调用）。
func (a *App) reloadNotifyChannels() {
	a.notifyChLoaded = true
	list, err := a.store.ListNotifyChannels()
	if err != nil {
		a.notifyChErr = err.Error()
		return
	}
	a.notifyChErr = ""
	a.notifyChannels = list
}

func (a *App) openNotifyForm(ch *model.NotifyChannel) {
	a.notifyFormOpen = true
	a.notifyFormErr = ""
	a.notifyFormErrField = ""
	a.notifyFormErrSig = ""
	if ch == nil {
		a.notifyFormEditID = ""
		a.notifyFormN = notifyChannelForm{
			Kind:    notifyKindLabel(model.NotifyKindDingTalk),
			Format:  "Text",
			Enabled: true,
		}
		return
	}
	a.notifyFormEditID = ch.ID
	a.notifyFormN = notifyChannelForm{
		Name:    ch.Name,
		Kind:    notifyKindLabel(ch.Kind),
		Format:  notifyFmtLabel(ch.MsgFormat),
		Enabled: ch.Enabled,
		AtAll:   ch.AtAll,
	}
}

func (a *App) closeNotifyForm() {
	a.notifyFormOpen = false
	a.notifyFormErr = ""
	a.notifyFormErrField = ""
	a.notifyFormErrSig = ""
	a.notifyFormN = notifyChannelForm{}
}

// notifyFormSig 表单内容签名：字段改动后旧的校验错误自动失效。
func notifyFormSig(f notifyChannelForm) string {
	return strings.Join([]string{f.Name, f.Kind, f.Format, f.URL, f.Secret,
		fmt.Sprint(f.ClearSecret, f.Enabled, f.AtAll)}, "\x00")
}

// validateNotifyForm 校验表单，返回出错字段与文案（字段为空表示通过）。
func (a *App) validateNotifyForm(f notifyChannelForm) (field, msg string) {
	name := strings.TrimSpace(f.Name)
	if name == "" {
		return "name", "请输入渠道名称"
	}
	if len([]rune(name)) > 40 {
		return "name", "渠道名称不能超过 40 个字"
	}
	for _, ch := range a.notifyChannels {
		if ch.ID != a.notifyFormEditID && strings.EqualFold(strings.TrimSpace(ch.Name), name) {
			return "name", "已存在同名渠道"
		}
	}
	rawURL := strings.TrimSpace(f.URL)
	kind := notifyKindValue(f.Kind)
	if a.notifyFormEditID != "" {
		for _, ch := range a.notifyChannels {
			if ch.ID == a.notifyFormEditID {
				kind = ch.Kind
				break
			}
		}
	}
	if notify.IsPluginKind(kind) {
		if rawURL != "" && strings.HasPrefix(rawURL, "{") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(rawURL), &obj); err != nil || obj == nil {
				return "url", "插件参数需为合法 JSON 对象"
			}
		}
		return "", ""
	}
	if rawURL == "" && a.notifyFormEditID == "" {
		return "url", "请输入消息地址"
	}
	if rawURL != "" {
		if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
			return "url", "消息地址必须以 http:// 或 https:// 开头"
		}
	}
	return "", ""
}

// saveNotifyForm 校验并保存表单；返回是否成功以及保存后的渠道 ID。
func (a *App) saveNotifyForm() (string, bool) {
	if a.writeBlocked() {
		return "", false
	}
	f := a.notifyFormN
	if field, msg := a.validateNotifyForm(f); field != "" {
		a.notifyFormErrField = field
		a.notifyFormErr = msg
		a.notifyFormErrSig = notifyFormSig(f)
		a.toast(msg, false)
		return "", false
	}
	kind := notifyKindValue(f.Kind)
	if a.notifyFormEditID != "" {
		// 编辑时类型不可改，沿用列表中的原类型
		for _, ch := range a.notifyChannels {
			if ch.ID == a.notifyFormEditID {
				kind = ch.Kind
				break
			}
		}
	}
	ch := &model.NotifyChannel{
		ID:        a.notifyFormEditID,
		Name:      strings.TrimSpace(f.Name),
		Kind:      kind,
		MsgFormat: notifyFmtValue(f.Format),
		AtAll:     f.AtAll && kind != model.NotifyKindWebhook && !notify.IsPluginKind(kind),
		Enabled:   f.Enabled,
	}
	if ch.ID != "" {
		for _, old := range a.notifyChannels {
			if old.ID == ch.ID {
				ch.CreatedAt = old.CreatedAt
				break
			}
		}
	}
	if err := a.store.SaveNotifyChannel(ch, f.URL, f.Secret, f.ClearSecret); err != nil {
		a.notifyFormErrField = "url"
		a.notifyFormErr = err.Error()
		a.notifyFormErrSig = notifyFormSig(f)
		a.toast("保存失败："+err.Error(), false)
		return "", false
	}
	savedID := ch.ID
	a.closeNotifyForm()
	a.reloadNotifyChannels()
	a.toast("通知渠道已保存", true)
	return savedID, true
}

// notifyPluginSender 构造 UI 测试发送用的插件通知执行器（逻辑与 backend.pluginNotify 一致）。
func (a *App) notifyPluginSender() notify.PluginNotifier {
	return func(ctx context.Context, req notify.PluginNotifyRequest) error {
		mgr := a.pluginManager()
		res, err := mgr.ResolveForRun(req.Plugin, "")
		if err != nil {
			return err
		}
		if res.Kind != "notifier" {
			return fmt.Errorf("插件 %s 不是通知类插件（kind=%s）", req.Plugin, res.Kind)
		}
		if _, err := mgr.RunStep(ctx, plugin.RunRequest{
			PluginName: req.Plugin,
			Inputs:     req.Inputs,
			Secrets:    map[string]string{"secret": req.Secret},
			Timeout:    15 * time.Second,
		}); err != nil {
			return fmt.Errorf("插件 %s 通知失败：%v", req.Plugin, err)
		}
		return nil
	}
}

// startNotifyTest 后台发送一条测试消息，完成后经主线程 toast 反馈。
func (a *App) startNotifyTest(ch model.NotifyChannel) {
	if a.notifyTesting[ch.ID] {
		return
	}
	a.notifyTesting[ch.ID] = true
	id, name := ch.ID, ch.Name
	go func() {
		defer a.post(func() { delete(a.notifyTesting, id) })
		rawURL, secret, err := a.store.GetNotifyChannelSecret(id)
		if err != nil {
			a.post(func() { a.toast("测试失败："+err.Error(), false) })
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		text := "这是一条来自 Deploy Toolkit 的测试消息。\n渠道：" + name + "\n时间：" + time.Now().Format("2006-01-02 15:04:05")
		res, err := notify.Send(ctx, notify.Channel{
			ID: id, Name: name, Kind: ch.Kind, URL: rawURL, Secret: secret,
			MsgFormat: ch.MsgFormat, AtAll: ch.AtAll,
		}, "【Deploy Toolkit】测试通知", text, a.notifyPluginSender())
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = errors.New("请求超时（10 秒）")
			}
			a.post(func() { a.toast("测试失败："+err.Error(), false) })
			return
		}
		msg := fmt.Sprintf("测试消息已发送（%s HTTP %d）", res.Provider, res.Status)
		if notify.IsPluginKind(ch.Kind) {
			msg = fmt.Sprintf("测试通知已发送（%s · %d）", res.Provider, res.Status)
		}
		a.post(func() { a.toast(msg, true) })
	}()
}

// notifyChannelsCard 设置页「通知渠道」卡片。
func (a *App) notifyChannelsCard(c *ui.Context, p appPalette) {
	if !a.notifyChLoaded {
		a.reloadNotifyChannels()
	}
	channels := a.notifyChannels

	card := p.card(ui.Column(c.Key("nch-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		// ---------- 卡片头 ----------
		ui.Row(c.Key("nch-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "nch-sec", "通知渠道", "部署/构建结束后推送到钉钉、企业微信、飞书或自定义 Webhook", iconWifi).Grow(1)
			if !a.notifyFormOpen && len(channels) > 0 {
				if appBtn(c, p, "nch-add-top", "新增渠道", btnOpts{kind: btnPrimary, icon: iconPlus, small: true, tip: "新增钉钉 / 企业微信 / 飞书机器人或自定义 Webhook"}).Clicked() {
					a.openNotifyForm(nil)
					a.invalidate()
				}
			}
		})

		if a.notifyChErr != "" {
			errRow := p.inset(ui.Row(c.Key("nch-err-row"))).FillWidth().Padding(8, 12).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Gap(8)
			errRow.Children(func() {
				ui.Text(c.Key("nch-err"), "读取通知渠道失败："+a.notifyChErr).FontSize(12.5).TextColor(p.DangerText).Grow(1)
				if appBtn(c, p, "nch-err-retry", "重试", btnOpts{kind: btnSecondary, small: true}).Clicked() {
					a.reloadNotifyChannels()
					a.invalidate()
				}
			})
		}

		// ---------- 渠道列表 / 空状态 ----------
		if len(channels) == 0 && a.notifyChErr == "" {
			empty := p.inset(ui.Column(c.Key("nch-empty"))).FillWidth().Padding(26, 20).Gap(8).AlignItems(ui.Center)
			empty.Children(func() {
				ui.Text(c.Key("nch-empty-t"), "尚未配置通知渠道").FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				ui.Text(c.Key("nch-empty-d"), "添加钉钉、企业微信、飞书机器人或自定义 Webhook，部署结束后自动推送结果").FontSize(12).TextColor(p.TextMuted).SingleLine()
				if !a.notifyFormOpen {
					if appBtn(c, p, "nch-add-empty", "新增渠道", btnOpts{kind: btnPrimary, icon: iconPlus, small: true}).Clicked() {
						a.openNotifyForm(nil)
						a.invalidate()
					}
				}
			})
		} else if len(channels) > 0 {
			list := p.inset(ui.Column(c.Key("nch-list"))).FillWidth().Gap(0)
			list.Children(func() {
				for i := range channels {
					ch := channels[i]
					if i > 0 {
						ui.Box(c.Key("nch-div-" + ch.ID)).FillWidth().Height(1).Background(p.Divider)
					}
					a.notifyChannelRow(c, p, ch)
				}
			})
		}

		// ---------- 新增 / 编辑内联表单 ----------
		if a.notifyFormOpen {
			a.notifyChannelFormView(c, p)
		}

		ui.Text(c.Key("nch-foot"), "测试消息将直接发送到对应渠道；消息地址 / 插件参数与密钥使用本机主密钥加密保存。").
			FontSize(11.5).TextColor(p.TextMuted).SingleLine()
	})
}

// notifyChannelRow 单条渠道行：图标块、名称与标签、掩码地址、启用开关与操作按钮。
func (a *App) notifyChannelRow(c *ui.Context, p appPalette, ch model.NotifyChannel) {
	row := ui.Row(c.Key("nch-row-"+ch.ID)).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
		// 左侧类型图标块
		ib := ui.Box(c.Key("nch-ico-"+ch.ID)).Size(34, 34).Radius(8).Background(p.AccentSoft).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
		ib.Children(func() {
			ui.Text(c.Key("nch-ico-t-"+ch.ID), notifyKindGlyph(ch.Kind)).FontSize(14).Bold().TextColor(p.AccentTextSoft).SingleLine()
		})

		// 中间两行文本
		col := ui.Column(c.Key("nch-info-" + ch.ID)).Grow(1).Gap(4)
		col.Children(func() {
			ui.Row(c.Key("nch-tags-" + ch.ID)).AlignItems(ui.Center).Gap(6).FillWidth().Children(func() {
				ui.Text(c.Key("nch-name-"+ch.ID), ch.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				chip(c, "nch-kind-"+ch.ID, model.NotifyKindLabel(ch.Kind), p.AccentTextSoft, p.AccentSoft, false)
				chip(c, "nch-fmt-"+ch.ID, notifyFmtLabel(ch.MsgFormat), p.TextSecondary, p.NeutralSoft, false)
				if ch.AtAll {
					chip(c, "nch-atall-"+ch.ID, "@所有人", p.WarningText, p.WarningSoft, false)
				}
			})
			sub := ch.URLMask
			if ch.HasSecret {
				if notify.IsPluginKind(ch.Kind) {
					sub += " · 已配置密钥"
				} else {
					sub += " · 已加签"
				}
			}
			ui.Text(c.Key("nch-url-"+ch.ID), sub).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine().Tooltip(ch.URLMask)
		})

		// 启用状态 + 开关
		enabled := ch.Enabled
		stTxt, stFg, stBg := "已停用", p.TextMuted, p.NeutralSoft
		if ch.Enabled {
			stTxt, stFg, stBg = "已启用", p.SuccessText, p.SuccessSoft
		}
		ui.Row(c.Key("nch-state-" + ch.ID)).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
			chip(c, "nch-state-chip-"+ch.ID, stTxt, stFg, stBg, true)
			sw := ui.Switch(c.Key("nch-sw-"+ch.ID), &enabled)
			if enabled != ch.Enabled {
				if err := a.store.SetNotifyChannelEnabled(ch.ID, enabled); err != nil {
					a.toast("更新渠道状态失败："+err.Error(), false)
				} else {
					a.reloadNotifyChannels()
				}
				a.invalidate()
			}
			_ = sw
		})

		// 操作按钮
		ui.Row(c.Key("nch-ops-" + ch.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
			testing := a.notifyTesting[ch.ID]
			label := "测试"
			if testing {
				label = "发送中…"
			}
			if appBtn(c, p, "nch-test-"+ch.ID, label, btnOpts{kind: btnSecondary, icon: iconPlay, small: true, disabled: testing, tip: "发送一条测试消息到该渠道"}).Clicked() {
				a.startNotifyTest(ch)
				a.invalidate()
			}
			if appBtn(c, p, "nch-edit-"+ch.ID, "", btnOpts{kind: btnGhost, icon: iconPencil, small: true, tip: "编辑渠道"}).Clicked() {
				this := ch
				a.openNotifyForm(&this)
				a.invalidate()
			}
			if a.notifyConfirmDel == ch.ID {
				if appBtn(c, p, "nch-del-confirm-"+ch.ID, "确认删除", btnOpts{kind: btnDanger, icon: iconTrash, small: true}).Clicked() {
					a.notifyConfirmDel = ""
					if a.writeBlocked() {
						a.invalidate()
						return
					}
					if err := a.store.DeleteNotifyChannel(ch.ID); err != nil {
						a.toast("删除失败："+err.Error(), false)
					} else {
						if a.notifyFormEditID == ch.ID {
							a.closeNotifyForm()
						}
						a.reloadNotifyChannels()
						a.toast("已删除通知渠道", true)
					}
					a.invalidate()
				}
			} else if appBtn(c, p, "nch-del-"+ch.ID, "", btnOpts{kind: btnDanger, icon: iconTrash, small: true, tip: "删除渠道"}).Clicked() {
				a.notifyConfirmDel = ch.ID
				a.toast("再次点击「确认删除」将移除该渠道", true)
				a.invalidate()
			}
		})
	})
}

// notifyChannelFormView 新增 / 编辑渠道的内联表单。
func (a *App) notifyChannelFormView(c *ui.Context, p appPalette) {
	f := &a.notifyFormN
	editing := a.notifyFormEditID != ""
	var editCh *model.NotifyChannel
	if editing {
		for i := range a.notifyChannels {
			if a.notifyChannels[i].ID == a.notifyFormEditID {
				editCh = &a.notifyChannels[i]
				break
			}
		}
	}
	kind := notifyKindValue(f.Kind)
	if editing && editCh != nil {
		kind = editCh.Kind
	}
	sig := notifyFormSig(*f)
	showErr := func(field string) bool {
		return a.notifyFormErrField == field && a.notifyFormErr != "" && a.notifyFormErrSig == sig
	}
	errText := func(key, field string) {
		if showErr(field) {
			ui.Text(c.Key(key), a.notifyFormErr).FontSize(11.5).TextColor(p.DangerText).SingleLine()
		}
	}

	form := p.inset(ui.Column(c.Key("nch-form"))).FillWidth().Padding(14, 16).Gap(12)
	form.Children(func() {
		// 表单标题行
		title := "新增通知渠道"
		if editing {
			title = "编辑通知渠道"
		}
		ui.Row(c.Key("nch-form-head")).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c.Key("nch-form-title"), title).FontSize(13.5).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
		})

		// 第一行：名称 / 类型 / 消息格式
		ui.Row(c.Key("nch-form-row1")).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
			formCol(c, p, "nch-f-name", "名称", "", func() ui.Element {
				in := ui.TextInput(c.Key("nch-in-name"), &f.Name).Placeholder("例如：运维告警群").FillWidth().Padding(7, 10).Radius(8)
				return in
			}).Grow(2)
			formCol(c, p, "nch-f-kind", "类型", "", func() ui.Element {
				opts := notifyKindLabels
				if editing {
					opts = []string{f.Kind}
				} else {
					opts = a.notifyKindSelectOptions()
				}
				if editing {
					sel := ui.Select(c.Key("nch-in-kind"), &f.Kind, opts).Width(200)
					sel.Disabled(true)
					return sel
				}
				return ui.Select(c.Key("nch-in-kind"), &f.Kind, opts).Width(220)
			})
			formCol(c, p, "nch-f-fmt", "消息格式", "", func() ui.Element {
				return ui.Select(c.Key("nch-in-fmt"), &f.Format, notifyFmtLabels).Width(140)
			})
		})
		errText("nch-err-name", "name")

		// 第二行：消息地址 / 插件参数
		pluginKind := notify.IsPluginKind(kind)
		formCol(c, p, "nch-f-url", notifyURLFieldLabel(kind), notifyURLHint(kind), func() ui.Element {
			placeholder := "https://..."
			if pluginKind {
				placeholder = `{"webhook_url":"https://…"}（可留空）`
			}
			if editing && editCh != nil {
				placeholder = "留空保持不变（当前：" + editCh.URLMask + "）"
			}
			return ui.TextInput(c.Key("nch-in-url"), &f.URL).Placeholder(placeholder).FillWidth().Padding(7, 10).Radius(8)
		})
		errText("nch-err-url", "url")
		if pluginKind {
			ui.Text(c.Key("nch-in-plugin-hint"), "插件参数会作为 inputs 传给插件；另会自动附带 title、text、message、format 与密钥（secret）。").
				FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.4)
		}
		if !showErr("url") {
			if warn := notifyURLWarning(kind, f.URL); warn != "" {
				ui.Text(c.Key("nch-warn-url"), "提示："+warn).FontSize(11.5).TextColor(p.WarningText).SingleLine()
			}
		}

		// 第三行：加签密钥（企业微信不展示）
		if kind != model.NotifyKindWeCom {
			secretLabel := "加签密钥（可选）"
			secretHint := "钉钉 / 飞书机器人开启「加签」后填写；留空表示不加签"
			secretPlaceholder := "SEC..."
			if pluginKind {
				secretLabel = "密钥 / 令牌（可选）"
				secretHint = "可选；作为 secret 传入插件 inputs，加密保存"
				secretPlaceholder = "sk-..."
			}
			ui.Row(c.Key("nch-form-row3")).FillWidth().Gap(12).AlignItems(ui.End).Children(func() {
				col := formCol(c, p, "nch-f-secret", secretLabel, secretHint, func() ui.Element {
					placeholder := secretPlaceholder
					if editing && editCh != nil && editCh.HasSecret {
						placeholder = "留空保持不变（已配置加签密钥）"
						if pluginKind {
							placeholder = "留空保持不变（已配置密钥）"
						}
					}
					return ui.TextInput(c.Key("nch-in-secret"), &f.Secret).Placeholder(placeholder).FillWidth().Padding(7, 10).Radius(8)
				})
				col.Grow(1)
				if editing && editCh != nil && editCh.HasSecret {
					ui.Checkbox(c.Key("nch-clear-secret"), &f.ClearSecret, "清除密钥")
				}
			})
		}

		// 第四行：开关
		ui.Row(c.Key("nch-form-row4")).FillWidth().AlignItems(ui.Center).Gap(20).Children(func() {
			ui.Checkbox(c.Key("nch-cb-enabled"), &f.Enabled, "启用渠道")
			if kind != model.NotifyKindWebhook && !pluginKind {
				ui.Checkbox(c.Key("nch-cb-atall"), &f.AtAll, "消息中 @所有人")
			}
		})

		// 操作按钮
		ui.Row(c.Key("nch-form-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c.Key("nch-form-sp")).Grow(1)
			if appBtn(c, p, "nch-form-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
				a.closeNotifyForm()
				a.invalidate()
			}
			if appBtn(c, p, "nch-form-save", "保存", btnOpts{kind: btnSecondary, icon: iconSave}).Clicked() {
				if _, ok := a.saveNotifyForm(); ok {
					a.invalidate()
				}
			}
			if appBtn(c, p, "nch-form-save-test", "保存并测试", btnOpts{kind: btnPrimary, icon: iconPlay}).Clicked() {
				if id, ok := a.saveNotifyForm(); ok {
					for _, ch := range a.notifyChannels {
						if ch.ID == id {
							a.startNotifyTest(ch)
							break
						}
					}
					a.invalidate()
				}
			}
		})
	})
}
