package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// 配置颜色与分组：详情页设置后保存生效；首页按分组分区展示并显示颜色。
func TestConfigColorAndGroup(t *testing.T) {
	app := newInteractionApp(t)
	tt := ui.NewTester(app.view, 1360, 900)
	tt.SetDark(false)
	tt.Frame()

	cfg := app.configs[0]
	app.openDetail(cfg)
	app.detail.tab = 1
	tt.Frame()

	// 点击色板中的「蓝色」，表单颜色被设置
	if err := tt.Click("蓝色"); err != nil {
		t.Fatalf("click 蓝色: %v", err)
	}
	tt.Frame()
	if app.detail.form.Color != "#3B82F6" {
		t.Fatalf("form.Color=%q, want #3B82F6", app.detail.form.Color)
	}
	app.detail.form.Group = "生产"
	tt.Frame()
	if err := tt.Click("保存配置"); err != nil {
		t.Fatalf("click 保存配置: %v", err)
	}
	tt.Frame()

	all, err := app.store.ListConfigs()
	if err != nil {
		t.Fatal(err)
	}
	var saved *model.DeployConfig
	for i := range all {
		if all[i].ID == cfg.ID {
			saved = &all[i]
		}
	}
	if saved == nil || saved.Color != "#3B82F6" || saved.Group != "生产" {
		t.Fatalf("saved config color/group = %+v", saved)
	}

	// 给第二条配置设置另一分组，首页应按分组展示
	second := app.configs[1]
	app.openDetail(second)
	app.detail.tab = 1
	app.detail.form.Group = "测试"
	tt.Frame()
	if err := tt.Click("保存配置"); err != nil {
		t.Fatalf("click 保存配置(2): %v", err)
	}
	tt.Frame()

	// 点击顶栏「部署」返回部署首页（即使当前在配置详情页）
	app.detail.tab = 0
	tt.Frame()
	tt.Click("部署")
	tt.Frame()
	if app.detailOpen {
		t.Fatalf("clicking top nav 部署 should return home, detailOpen still true")
	}

	// 分组分区渲染：应出现分组标题与分组网格
	if !tt.HasText("生产") || !tt.HasText("测试") || !tt.HasText("未分组") {
		t.Fatalf("home grouped view missing group headers; texts=%v", tt.Texts())
	}

	// 列表模式也按分组展示
	app.scene = viewModeList
	tt.Frame()
	if !tt.HasText("生产") || !tt.HasText("测试") {
		t.Fatalf("list grouped view missing group headers")
	}
}

func TestConfigColorNormalize(t *testing.T) {
	if got := normalizeConfigColor(" #3b82f6 "); got != "#3B82F6" {
		t.Fatalf("normalize=%q", got)
	}
	for _, bad := range []string{"", "red", "#fff", "#12345g", "3B82F6"} {
		if got := normalizeConfigColor(bad); got != "" {
			t.Fatalf("normalize(%q)=%q, want empty", bad, got)
		}
	}
	// 分组归类：命名分组排序，「未分组」最后
	items := []homeItem{
		{cfg: model.DeployConfig{ID: "1", Group: "测试"}},
		{cfg: model.DeployConfig{ID: "2", Group: ""}},
		{cfg: model.DeployConfig{ID: "3", Group: "生产"}},
		{cfg: model.DeployConfig{ID: "4", Group: "测试"}},
	}
	groups := groupHomeItems(items)
	if len(groups) != 3 || groups[0].name != "测试" || groups[1].name != "生产" || groups[2].name != "未分组" {
		t.Fatalf("groups=%+v", groups)
	}
	if len(groups[0].items) != 2 || len(groups[2].items) != 1 {
		t.Fatalf("group item counts wrong: %+v", groups)
	}
	if !strings.Contains(groups[0].key, "g") {
		t.Fatalf("unexpected group key %q", groups[0].key)
	}
}