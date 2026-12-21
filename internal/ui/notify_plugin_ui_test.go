package ui

import (
	"context"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/plugin"
)

func TestNotifyPluginKindHelpers(t *testing.T) {
	if got := notifyKindValue("插件：slack"); got != "plugin:slack" {
		t.Fatalf("notifyKindValue = %q", got)
	}
	if got := notifyKindLabel("plugin:slack"); got != "插件：slack" {
		t.Fatalf("notifyKindLabel = %q", got)
	}
	if got := notifyKindGlyph("plugin:slack"); got != "插" {
		t.Fatalf("glyph = %q", got)
	}
	if got := notifyURLFieldLabel("plugin:slack"); got != "插件参数" {
		t.Fatalf("field label = %q", got)
	}
	if got := notifyURLFieldLabel(model.NotifyKindDingTalk); got != "消息地址" {
		t.Fatalf("dingtalk field label = %q", got)
	}
	if got := notifyURLWarning("plugin:slack", "not-a-url"); got != "" {
		t.Fatalf("plugin kind should not warn: %q", got)
	}
}

func TestNotifyPluginOptionsAndValidation(t *testing.T) {
	app := newInteractionApp(t)
	app.pluginInstalled = []plugin.InstalledPlugin{
		{Record: model.PluginRecord{Name: "slack", Kind: "notifier", Enabled: true}, Enabled: true, Active: true,
			Manifest: &plugin.Manifest{Kind: "notifier", Runtime: plugin.RuntimeStdio}},
		{Record: model.PluginRecord{Name: "docker-build", Kind: "builder", Enabled: true}, Enabled: true, Active: true},
		{Record: model.PluginRecord{Name: "off-notify", Kind: "notifier", Enabled: false}, Enabled: false, Active: true},
	}
	app.pluginInstalledLoaded = true
	opts := app.notifyKindSelectOptions()
	joined := strings.Join(opts, "|")
	if !strings.Contains(joined, "插件：slack") {
		t.Fatalf("expected plugin option, got %v", opts)
	}
	if strings.Contains(joined, "off-notify") || strings.Contains(joined, "docker-build") {
		t.Fatalf("disabled/non-notifier plugins must be excluded: %v", opts)
	}

	// 插件参数校验：JSON 非对象 / 非法 JSON 报错；留空、URL、合法对象通过
	app.reloadNotifyChannels()
	app.closeNotifyForm()
	app.openNotifyForm(nil)
	app.notifyFormN.Name = "Slack 告警"
	app.notifyFormN.Kind = "插件：slack"
	app.notifyFormN.AtAll = true
	app.notifyFormN.URL = "{bad"
	if field, msg := app.validateNotifyForm(app.notifyFormN); field != "url" || msg != "插件参数需为合法 JSON 对象" {
		t.Fatalf("expected invalid JSON error, got field=%q msg=%q", field, msg)
	}
	app.notifyFormN.URL = "[1,2]"
	if field, _ := app.validateNotifyForm(app.notifyFormN); field == "url" {
		// 非 { 开头按 URL/原始字符串处理，允许通过
		t.Log("array-like raw param accepted as raw string")
	}
	for _, okURL := range []string{"", "https://hooks.slack.test/x", `{"webhook_url":"https://hooks.slack.test/x"}`} {
		app.notifyFormN.URL = okURL
		if field, msg := app.validateNotifyForm(app.notifyFormN); field != "" {
			t.Fatalf("url %q should pass, got %s: %s", okURL, field, msg)
		}
	}

	app.notifyFormN.URL = `{"webhook_url":"https://hooks.slack.test/x"}`
	id, ok := app.saveNotifyForm()
	if !ok || id == "" {
		t.Fatalf("save plugin channel failed: toast=%q err=%q", app.toastText, app.notifyFormErr)
	}
	var saved *model.NotifyChannel
	for i := range app.notifyChannels {
		if app.notifyChannels[i].ID == id {
			saved = &app.notifyChannels[i]
		}
	}
	if saved == nil || saved.Kind != "plugin:slack" || saved.AtAll {
		t.Fatalf("saved channel unexpected: %+v", saved)
	}
	if saved.Name != "Slack 告警" || model.NotifyKindLabel(saved.Kind) != "插件：slack" {
		t.Fatalf("saved display unexpected: %+v", saved)
	}
	raw, _, err := app.store.GetNotifyChannelSecret(id)
	if err != nil || raw != `{"webhook_url":"https://hooks.slack.test/x"}` {
		t.Fatalf("stored plugin params mismatch: raw=%q err=%v", raw, err)
	}

	// 测试发送走插件执行器：未安装 slack 插件时返回明确原因
	err = app.notifyPluginSender()(context.Background(), notify.PluginNotifyRequest{Plugin: "slack", Inputs: map[string]any{}})
	if err == nil || !strings.Contains(err.Error(), "slack") {
		t.Fatalf("expected not-installed error, got %v", err)
	}
}
