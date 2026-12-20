package ui

import (
	"testing"

	"deploy-toolkit-go/internal/notify"
)

// TestSaveNotifyPolicy 保存策略：合法输入规范化落库；非法输入显示错误且不落库；清空关闭。
func TestSaveNotifyPolicy(t *testing.T) {
	app := newInteractionApp(t)
	app.notifyPolicyLoaded = true

	// 合法：跨午夜
	app.notifyPolicyInput = "23:00-07:00"
	app.saveNotifyPolicy()
	if app.notifyPolicyErr != "" {
		t.Fatalf("合法输入不应报错: %q", app.notifyPolicyErr)
	}
	if v, _ := app.store.GetSetting(notify.SettingQuietHours); v != "23:00-07:00" {
		t.Fatalf("notify_quiet_hours = %q，期望 23:00-07:00", v)
	}
	if app.notifyPolicyInput != "23:00-07:00" || app.notifyPolicySaved != "23:00-07:00" {
		t.Errorf("保存后输入/快照异常: input=%q saved=%q", app.notifyPolicyInput, app.notifyPolicySaved)
	}
	if app.toastText != "通知发送策略已保存" {
		t.Errorf("toast = %q", app.toastText)
	}

	// 非法：报错且不覆盖已保存设置
	app.notifyPolicyInput = "25:99-07:00"
	app.saveNotifyPolicy()
	if app.notifyPolicyErr != notifyPolicyErrText || app.notifyPolicyBad != "25:99-07:00" {
		t.Fatalf("非法输入应记录错误: err=%q bad=%q", app.notifyPolicyErr, app.notifyPolicyBad)
	}
	if v, _ := app.store.GetSetting(notify.SettingQuietHours); v != "23:00-07:00" {
		t.Fatalf("非法输入不应覆盖设置，当前 %q", v)
	}

	// 宽松格式：规范化保存
	app.notifyPolicyInput = " 22:30 – 06:00 "
	app.saveNotifyPolicy()
	if app.notifyPolicyErr != "" || app.notifyPolicyInput != "22:30-06:00" {
		t.Fatalf("规范化保存失败: err=%q input=%q", app.notifyPolicyErr, app.notifyPolicyInput)
	}
	if v, _ := app.store.GetSetting(notify.SettingQuietHours); v != "22:30-06:00" {
		t.Fatalf("notify_quiet_hours = %q，期望 22:30-06:00", v)
	}

	// 清空 = 关闭静默时段
	app.notifyPolicyInput = ""
	app.saveNotifyPolicy()
	if app.notifyPolicyErr != "" {
		t.Fatalf("清空不应报错: %q", app.notifyPolicyErr)
	}
	if v, _ := app.store.GetSetting(notify.SettingQuietHours); v != "" {
		t.Fatalf("清空后 notify_quiet_hours 应为空，当前 %q", v)
	}
}

func TestDeferredSendHint(t *testing.T) {
	if got := deferredSendHint("2026-12-21 07:00:00"); got != "预计 07:00 后合并发送 · " {
		t.Errorf("deferredSendHint = %q", got)
	}
	if got := deferredSendHint(""); got != "静默时段结束后合并发送 · " {
		t.Errorf("空 not_before 应返回兜底提示: %q", got)
	}
}

// TestNotifyLogStatusStyleDeferred 已暂缓状态使用警告色文案「已暂缓」。
func TestNotifyLogStatusStyleDeferred(t *testing.T) {
	p := paletteFor(true)
	label, fg, bg := notifyLogStatusStyle(p, "deferred")
	if label != "已暂缓" || fg != p.WarningText || bg != p.WarningSoft {
		t.Errorf("deferred 状态样式 = %q/%v/%v", label, fg, bg)
	}
	label, _, _ = notifyLogStatusStyle(p, "pending")
	if label != "排队中" {
		t.Errorf("pending 状态文案 = %q，期望 排队中", label)
	}
}
