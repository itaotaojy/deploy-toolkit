package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

func TestCloneConfigFromDetail(t *testing.T) {
	app := newInteractionApp(t)
	app.openDetail(app.configs[0])
	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(false)
	tt.Frame()
	if err := tt.Click("复制配置"); err != nil {
		t.Fatalf("点击复制配置失败: %v", err)
	}
	tt.Frame()
	if !app.detailOpen {
		t.Fatal("复制后应停留在详情页")
	}
	if app.detail.cfg.Name != app.configs[0].Name+" - 副本" {
		t.Fatalf("复制后配置名 = %q", app.detail.cfg.Name)
	}
	if app.detail.tab != 1 {
		t.Fatalf("复制后应停留在配置详情页签, tab=%d", app.detail.tab)
	}
	if app.detail.cfg.ProjectDir != app.configs[0].ProjectDir || app.detail.form.ProjectDir != app.configs[0].ProjectDir {
		t.Fatalf("复制后项目目录未保留: cfg=%q form=%q", app.detail.cfg.ProjectDir, app.detail.form.ProjectDir)
	}
	list, err := app.store.ListConfigs()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("配置数量 = %d, want 4", len(list))
	}
	if app.toastText == "" || !app.toastOK {
		t.Fatalf("复制成功提示缺失: text=%q ok=%v", app.toastText, app.toastOK)
	}
}

func TestNextConfigCopyName(t *testing.T) {
	app := &App{configs: []model.DeployConfig{
		{Name: "支付服务"},
		{Name: "支付服务 - 副本"},
	}}
	if got := app.nextConfigCopyName("支付服务"); got != "支付服务 - 副本 2" {
		t.Fatalf("副本命名 = %q", got)
	}
	if got := app.nextConfigCopyName("支付服务 - 副本"); got != "支付服务 - 副本 2" {
		t.Fatalf("连续克隆副本命名 = %q", got)
	}
	if got := app.nextConfigCopyName("新服务"); got != "新服务 - 副本" {
		t.Fatalf("首次副本命名 = %q", got)
	}
	if got := app.nextConfigCopyName("  "); got != "未命名配置 - 副本" {
		t.Fatalf("空名称副本命名 = %q", got)
	}
}

func TestOpenDirectoryValidation(t *testing.T) {
	if err := openDirectory(""); err == nil {
		t.Fatal("空目录应返回错误")
	}
	if err := openDirectory(t.TempDir() + "/not-exist-dir"); err == nil {
		t.Fatal("不存在的目录应返回错误")
	}
}
