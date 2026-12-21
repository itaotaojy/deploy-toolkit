package ui

import (
	"strings"
	"testing"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/inbound"
)

// TestInboundFormLazyLoadAndSave 入站回调表单：懒加载设置、端口校验、保存写设置并通知后台重载。
func TestInboundFormLazyLoadAndSave(t *testing.T) {
	app := newInteractionApp(t)
	_ = app.store.SetSetting(inbound.SettingEnabled, "1")
	_ = app.store.SetSetting(inbound.SettingPort, "9001")
	_ = app.store.SetSetting(inbound.SettingSecret, "existing-secret")
	app.inboundLoaded = false

	app.loadInboundForm()
	if !app.inboundLoaded || !app.inboundEnabled || app.inboundPort != "9001" || !app.inboundHasSecret {
		t.Fatalf("懒加载字段异常: loaded=%v enabled=%v port=%q hasSecret=%v", app.inboundLoaded, app.inboundEnabled, app.inboundPort, app.inboundHasSecret)
	}
	if app.inboundSecretReveal != "" || !strings.Contains(app.inboundSecretMask, "已配置") {
		t.Errorf("重新打开时不应明文展示历史密钥: reveal=%q mask=%q", app.inboundSecretReveal, app.inboundSecretMask)
	}

	// 非法端口：报错且不覆盖设置
	app.inboundPort = "99999"
	app.saveInbound()
	if app.inboundErr != inboundErrPort || app.inboundBad != "99999" {
		t.Fatalf("非法端口应记录错误: err=%q bad=%q", app.inboundErr, app.inboundBad)
	}
	if v, _ := app.store.GetSetting(inbound.SettingPort); v != "9001" {
		t.Fatalf("非法端口不应覆盖设置，当前 %q", v)
	}
	if app.inboundPort != "99999" {
		t.Errorf("非法输入应保留在输入框以便修改: %q", app.inboundPort)
	}

	// 合法保存：关闭监听 + 新端口，规范化端口并发送 ReloadInboundCmd
	app.inboundEnabled = false
	app.inboundPort = " 8788 "
	app.saveInbound()
	if app.inboundErr != "" || app.inboundPort != "8788" {
		t.Fatalf("合法保存异常: err=%q port=%q", app.inboundErr, app.inboundPort)
	}
	if v, _ := app.store.GetSetting(inbound.SettingEnabled); v != "0" {
		t.Errorf("inbound_enabled = %q，期望 0", v)
	}
	if v, _ := app.store.GetSetting(inbound.SettingPort); v != "8788" {
		t.Errorf("inbound_port = %q，期望 8788", v)
	}
	if app.toastText != "入站回调设置已保存" || !app.toastOK {
		t.Errorf("toast 异常: %q ok=%v", app.toastText, app.toastOK)
	}
	found := false
	for {
		select {
		case cmd := <-app.be.Cmd:
			if _, ok := cmd.(*events.ReloadInboundCmd); ok {
				found = true
			}
			continue
		default:
		}
		break
	}
	if !found {
		t.Error("保存后应向后端发送 ReloadInboundCmd")
	}
}

// TestInboundPublicURL 对外地址校验：非法 scheme/缺 host 拒绝；合法地址规范化去尾斜杠并保存。
func TestInboundPublicURL(t *testing.T) {
	app := newInteractionApp(t)
	app.inboundLoaded = true
	app.inboundPort = "8787"
	app.inboundPublicURL = "dtk.example.com"
	app.saveInbound()
	if app.inboundErr != inboundErrURL {
		t.Fatalf("缺少 scheme 应报错，实际 %q", app.inboundErr)
	}
	app.inboundPublicURL = "ftp://dtk.example.com"
	app.saveInbound()
	if app.inboundErr != inboundErrURL {
		t.Fatalf("非 http(s) 应报错，实际 %q", app.inboundErr)
	}
	app.inboundPublicURL = "https://dtk.example.com/callbacks/"
	app.saveInbound()
	if app.inboundErr != "" || app.inboundPublicURL != "https://dtk.example.com/callbacks" {
		t.Fatalf("合法地址保存异常: err=%q url=%q", app.inboundErr, app.inboundPublicURL)
	}
	if v, _ := app.store.GetSetting(inbound.SettingPublicURL); v != "https://dtk.example.com/callbacks" {
		t.Fatalf("设置未保存: %q", v)
	}
	app.inboundPublicURL = ""
	app.saveInbound()
	if v, _ := app.store.GetSetting(inbound.SettingPublicURL); v != "" {
		t.Fatalf("清空对外地址未保存: %q", v)
	}
}

// TestGenerateInboundSecret 生成密钥：64 位 hex 落库、一次性明文展示、重新加载后折叠。
func TestGenerateInboundSecret(t *testing.T) {
	app := newInteractionApp(t)
	app.inboundLoaded = true
	app.inboundSecretMask = "未配置（请先生成密钥）"

	app.generateInboundSecret()
	sec := app.inboundSecretReveal
	if len(sec) != 64 {
		t.Fatalf("明文密钥应为 64 位 hex，实际 %d 位: %q", len(sec), sec)
	}
	if app.toastText != "入站密钥已生成，仅显示一次，请立即复制保存" || !app.toastOK {
		t.Errorf("toast 异常: %q ok=%v", app.toastText, app.toastOK)
	}
	if v, _ := app.store.GetSetting(inbound.SettingSecret); v != sec {
		t.Errorf("设置中的 inbound_secret 应与展示密钥一致: store=%q reveal=%q", v, sec)
	}
	if !app.inboundHasSecret || !strings.Contains(app.inboundSecretMask, "已配置") {
		t.Errorf("密钥状态未更新: hasSecret=%v mask=%q", app.inboundHasSecret, app.inboundSecretMask)
	}

	// 模拟重新进入设置页：明文不再保留
	app.loadInboundForm()
	if app.inboundSecretReveal != "" {
		t.Errorf("重新加载后不应再明文展示密钥: %q", app.inboundSecretReveal)
	}
	if v, _ := app.store.GetSetting(inbound.SettingSecret); v != sec {
		t.Errorf("重新加载不应改动已保存密钥: %q", v)
	}
}

// TestInboundStatusLabel 状态文案：监听失败 > 已监听 > 未启用 / 引导保存。
func TestInboundStatusLabel(t *testing.T) {
	p := paletteFor(true)
	app := &App{}
	if got, _ := app.inboundStatus(p); got != "未启用" {
		t.Errorf("默认未启用状态 = %q", got)
	}
	app.inboundEnabled = true
	if got, _ := app.inboundStatus(p); got != "保存并应用后开始监听" {
		t.Errorf("启用未保存状态 = %q", got)
	}
	app.inboundStatusGot = true
	app.inboundStatusAddr = "127.0.0.1:8787"
	if got, fg := app.inboundStatus(p); got != "已监听 http://127.0.0.1:8787" || fg != p.SuccessText {
		t.Errorf("已监听状态 = %q/%v", got, fg)
	}
	app.inboundStatusErr = "端口被占用"
	if got, fg := app.inboundStatus(p); got != "监听失败：端口被占用" || fg != p.DangerText {
		t.Errorf("监听失败状态 = %q/%v", got, fg)
	}
}

// TestInboundVisibilityDefaultAndPersist 外网回调默认收起；既有启用/密钥配置自动展开；显式设置优先。
func TestInboundVisibilityDefaultAndPersist(t *testing.T) {
	app := newInteractionApp(t)
	app.inboundLoaded = false
	app.loadInboundForm()
	if app.inboundVisible {
		t.Fatal("新用户默认应收起外网回调配置")
	}

	// 已启用监听但未设置展示开关：兼容既有用户，自动展开
	_ = app.store.SetSetting(inbound.SettingEnabled, "1")
	app.inboundLoaded = false
	app.loadInboundForm()
	if !app.inboundVisible {
		t.Fatal("已启用监听时默认应展开")
	}

	// 显式收起优先于已启用
	_ = app.store.SetSetting(inboundUIShowKey, "0")
	app.inboundLoaded = false
	app.loadInboundForm()
	if app.inboundVisible {
		t.Fatal("显式 inbound_ui_show=0 时应保持收起")
	}

	// 显式展开且未启用监听时仍展开
	_ = app.store.SetSetting(inbound.SettingEnabled, "0")
	_ = app.store.SetSetting(inboundUIShowKey, "1")
	app.inboundLoaded = false
	app.loadInboundForm()
	if !app.inboundVisible {
		t.Fatal("显式 inbound_ui_show=1 时应展开")
	}
}

// TestInboundEventsApply 事件接线：InboundStatus 回填状态；InboundNotify 弹应用内提示；OpenRunLog 打开详情日志页签。
func TestInboundEventsApply(t *testing.T) {
	app := newInteractionApp(t)
	app.setNotifyMode = "app"

	// InboundStatus
	app.apply(events.InboundStatus{Enabled: true, Addr: "127.0.0.1:8787"})
	if !app.inboundStatusGot || app.inboundStatusAddr != "127.0.0.1:8787" || app.inboundStatusErr != "" {
		t.Fatalf("InboundStatus 未回填: got=%v addr=%q err=%q", app.inboundStatusGot, app.inboundStatusAddr, app.inboundStatusErr)
	}
	app.apply(events.InboundStatus{Enabled: true, Addr: "", Err: "端口被占用"})
	if app.inboundStatusErr != "端口被占用" {
		t.Fatalf("InboundStatus 错误未回填: %q", app.inboundStatusErr)
	}

	// InboundNotify（app 模式 → 界面内 toast，同时递增通知记录刷新计数）
	stamp := app.notifyLogsStamp
	app.apply(events.InboundNotify{Title: "磁盘告警", Text: "/data 92%", Level: "warn", LogID: "log-1"})
	app.drain()
	if app.notifyLogsStamp != stamp+1 {
		t.Errorf("InboundNotify 应触发通知记录刷新: stamp=%d", app.notifyLogsStamp)
	}
	if app.toastText != "入站通知：磁盘告警" || !app.toastOK {
		t.Errorf("warn 级入站通知 toast 异常: %q ok=%v", app.toastText, app.toastOK)
	}
	app.apply(events.InboundNotify{Title: "构建机器离线", Text: "连接超时", Level: "error"})
	app.drain()
	if app.toastText != "入站通知：构建机器离线" || app.toastOK {
		t.Errorf("error 级入站通知应按失败样式提示: %q ok=%v", app.toastText, app.toastOK)
	}
	// off 模式：不产生额外提示
	app.setNotifyMode = "off"
	app.toastText = ""
	app.apply(events.InboundNotify{Title: "静默消息", Text: "x", Level: "info"})
	app.drain()
	if app.toastText != "" {
		t.Errorf("off 模式不应提示，实际 %q", app.toastText)
	}

	// OpenRunLog：打开对应配置详情并选中该运行
	runs, err := app.store.ListRunsByConfig("cfg-alpha", 1)
	if err != nil || len(runs) == 0 {
		t.Fatalf("读取运行记录失败: %v", err)
	}
	rid := runs[0].ID
	app.apply(events.OpenRunLog{ConfigID: "cfg-alpha", RunID: rid})
	app.drain()
	if !app.detailOpen || app.detail.cfg.ID != "cfg-alpha" || app.detail.runID != rid || app.detail.tab != 0 {
		t.Fatalf("OpenRunLog 未打开对应日志页: open=%v cfg=%q run=%q tab=%d", app.detailOpen, app.detail.cfg.ID, app.detail.runID, app.detail.tab)
	}
}
