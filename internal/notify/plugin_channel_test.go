package notify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

func TestSendPluginChannelInputs(t *testing.T) {
	var got PluginNotifyRequest
	pn := func(ctx context.Context, req PluginNotifyRequest) error {
		got = req
		return nil
	}
	ch := Channel{
		ID: "c1", Name: "Slack 告警", Kind: "plugin:slack",
		URL:    `{"webhook_url":"https://hooks.slack.test/x","channel":"#ops"}`,
		Secret: "s3cr3t", MsgFormat: "markdown", AtAll: true,
	}
	res, err := Send(context.Background(), ch, "标题", "正文", pn)
	if err != nil {
		t.Fatalf("Send plugin: %v", err)
	}
	if res.Provider != "插件：slack" || res.Status != 200 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if got.Plugin != "slack" || got.Secret != "s3cr3t" {
		t.Fatalf("unexpected request meta: %+v", got)
	}
	want := map[string]any{
		"webhook_url": "https://hooks.slack.test/x",
		"channel":     "#ops",
		"title":       "标题",
		"text":        "正文",
		"message":     "标题\n正文",
		"format":      "markdown",
		"at_all":      true,
		"secret":      "s3cr3t",
	}
	for k, v := range want {
		if got.Inputs[k] != v {
			t.Errorf("inputs[%s] = %v, want %v", k, got.Inputs[k], v)
		}
	}

	// 原始 URL 参数 → inputs.url；留空允许（无参数）
	var got2 PluginNotifyRequest
	pn2 := func(ctx context.Context, req PluginNotifyRequest) error { got2 = req; return nil }
	_, err = Send(context.Background(), Channel{Kind: "plugin:telegram", URL: "https://api.telegram.test/send"}, "T", "B", pn2)
	if err != nil {
		t.Fatalf("Send url param: %v", err)
	}
	if got2.Inputs["url"] != "https://api.telegram.test/send" || got2.Inputs["message"] != "T\nB" {
		t.Fatalf("unexpected url inputs: %+v", got2.Inputs)
	}
	_, err = Send(context.Background(), Channel{Kind: "plugin:telegram"}, "T", "B", pn2)
	if err != nil {
		t.Fatalf("empty params should be allowed: %v", err)
	}
	if _, ok := got2.Inputs["secret"]; ok || got2.Inputs["at_all"] != false {
		t.Fatalf("unexpected defaults: %+v", got2.Inputs)
	}

	// 非法 JSON 对象 → 配置错误（不可重试）
	_, err = Send(context.Background(), Channel{Kind: "plugin:slack", URL: "{bad"}, "T", "B", pn)
	if err == nil || !strings.Contains(err.Error(), "合法 JSON 对象") || IsRetryable(err) {
		t.Fatalf("expected non-retryable JSON error, got %v", err)
	}
	// 未注入发送器 → 明确报错
	_, err = Send(context.Background(), Channel{Kind: "plugin:slack"}, "T", "B", nil)
	if err == nil || !strings.Contains(err.Error(), "未配置插件通知执行器") {
		t.Fatalf("expected missing notifier error, got %v", err)
	}
	// 插件返回错误 → 传递原因且不可重试
	boom := func(ctx context.Context, req PluginNotifyRequest) error { return errors.New("missing webhook_url") }
	_, err = Send(context.Background(), Channel{Kind: "plugin:slack"}, "T", "B", boom)
	if err == nil || !strings.Contains(err.Error(), "missing webhook_url") || IsRetryable(err) {
		t.Fatalf("expected plugin error, got %v", err)
	}
}

func TestNotifyKindPluginLabel(t *testing.T) {
	if got := model.NotifyKindPluginName("plugin:slack"); got != "slack" {
		t.Fatalf("NotifyKindPluginName = %q", got)
	}
	if got := model.NotifyKindPluginName("webhook"); got != "" {
		t.Fatalf("webhook should not be plugin kind: %q", got)
	}
	if got := model.NotifyKindLabel("plugin:slack"); got != "插件：slack" {
		t.Fatalf("NotifyKindLabel plugin = %q", got)
	}
	if got := model.NotifyKindLabel("webhook"); got != "自定义 Webhook" {
		t.Fatalf("NotifyKindLabel webhook = %q", got)
	}
}

func TestDispatcherRoutesPluginChannel(t *testing.T) {
	s, d := newTestDispatcher(t)
	id := addChannel(t, s, "Slack 告警", "plugin:slack", `{"webhook_url":"https://hooks.slack.test/x"}`, true)
	var got PluginNotifyRequest
	d.SetPluginNotifier(func(ctx context.Context, req PluginNotifyRequest) error {
		got = req
		return nil
	})
	d.Start()
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-p", ConfigName: "demo", RunID: "run-p", Result: "构建失败"}); n != 1 {
		t.Fatalf("expected 1 enqueued, got %d", n)
	}
	logs, _ := s.ListNotifyLogs(10, "")
	if len(logs) == 0 || logs[0].ChannelID != id {
		t.Fatalf("unexpected logs: %+v", logs)
	}
	rec := waitLog(t, s, logs[0].ID, "success")
	if rec.Attempts != 1 {
		t.Fatalf("unexpected attempts: %+v", rec)
	}
	if got.Plugin != "slack" || got.Inputs["webhook_url"] != "https://hooks.slack.test/x" || got.Inputs["title"] == "" {
		t.Fatalf("plugin notifier not invoked correctly: %+v", got)
	}
	if !strings.Contains(got.Inputs["message"].(string), "构建失败") {
		t.Fatalf("message missing result: %+v", got.Inputs)
	}

	// 未注入发送器时记录失败（不重试）并写入原因
	s2, d2 := newTestDispatcher(t)
	addChannel(t, s2, "Slack 告警", "plugin:slack", `{"webhook_url":"https://x"}`, true)
	d2.Start()
	if n := d2.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-q", ConfigName: "demo", RunID: "run-q", Result: "失败"}); n != 1 {
		t.Fatalf("expected 1 enqueued, got %d", n)
	}
	logs2, _ := s2.ListNotifyLogs(10, "")
	if len(logs2) == 0 {
		t.Fatal("no logs")
	}
	fail := waitLog(t, s2, logs2[0].ID, "failed")
	if fail.Attempts != 1 || !strings.Contains(fail.LastError, "未配置插件通知执行器") {
		t.Fatalf("unexpected failed log: %+v", fail)
	}
}
