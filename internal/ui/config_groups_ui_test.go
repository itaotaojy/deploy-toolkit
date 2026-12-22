package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestValidateConfigGroupName(t *testing.T) {
	existing := []string{"生产", "测试"}
	cases := []struct {
		name   string
		ignore string
		want   string
	}{
		{"", "", "请输入分组名称"},
		{"   ", "", "请输入分组名称"},
		{"未分组", "", "保留名称"},
		{strings.Repeat("长", 25), "", "不能超过 24 个字"},
		{"生产", "", "已存在"},
		{"测试", "测试", ""},
		{"线上", "", ""},
		{"Prod", "", ""},
		{"prod", "", ""},
	}
	for _, c := range cases {
		got := validateConfigGroupName(c.name, existing, c.ignore)
		if c.want == "" {
			if got != "" {
				t.Errorf("validate(%q, ignore=%q) = %q，期望通过", c.name, c.ignore, got)
			}
		} else if !strings.Contains(got, c.want) {
			t.Errorf("validate(%q, ignore=%q) = %q，期望包含 %q", c.name, c.ignore, got, c.want)
		}
	}
}

// TestConfigGroupsManage 分组统一管理：新增、重命名同步配置、删除后配置回到未分组，且持久化到设置。
func TestConfigGroupsManage(t *testing.T) {
	app := newInteractionApp(t)
	app.ensureConfigGroups()
	if len(app.cfgGroups.names) != 0 {
		t.Fatalf("初始分组 = %v，期望为空", app.cfgGroups.names)
	}

	// 新增
	app.cfgGroups.input = " 生产 "
	if !app.addConfigGroup() {
		t.Fatalf("addConfigGroup 失败: %s", app.cfgGroups.err)
	}
	if len(app.cfgGroups.names) != 1 || app.cfgGroups.names[0] != "生产" {
		t.Fatalf("新增后分组 = %v", app.cfgGroups.names)
	}
	raw, _ := app.store.GetSetting(configGroupsSettingKey)
	if !strings.Contains(raw, "生产") {
		t.Fatalf("setting %s = %q，期望包含 生产", configGroupsSettingKey, raw)
	}
	app.cfgGroups.input = "测试"
	if !app.addConfigGroup() {
		t.Fatalf("addConfigGroup 测试 失败: %s", app.cfgGroups.err)
	}

	// 校验：重名、保留名
	app.cfgGroups.input = "生产"
	if app.addConfigGroup() || !strings.Contains(app.cfgGroups.err, "已存在") {
		t.Fatalf("重名应被拒绝，err=%q", app.cfgGroups.err)
	}
	app.cfgGroups.input = "未分组"
	if app.addConfigGroup() || !strings.Contains(app.cfgGroups.err, "保留名称") {
		t.Fatalf("未分组应被拒绝，err=%q", app.cfgGroups.err)
	}

	// 给配置归组后统计数量
	cfgs, _ := app.store.ListConfigs()
	alpha := cfgs[0]
	alpha.Group = "生产"
	if err := app.store.UpsertConfig(&alpha); err != nil {
		t.Fatal(err)
	}
	app.reloadSnapshots()
	if got := app.configGroupCount("生产"); got != 1 {
		t.Fatalf("生产分组配置数 = %d，期望 1", got)
	}

	// 重命名：配置 group 自动同步
	app.startRenameConfigGroup("生产")
	app.cfgGroups.editValue = "线上"
	if !app.renameConfigGroup() {
		t.Fatalf("renameConfigGroup 失败: %s", app.cfgGroups.err)
	}
	if strings.Join(app.cfgGroups.names, ",") != "线上,测试" {
		t.Fatalf("重命名后分组 = %v", app.cfgGroups.names)
	}
	cfgs, _ = app.store.ListConfigs()
	for _, cfg := range cfgs {
		if cfg.ID == alpha.ID && cfg.Group != "线上" {
			t.Fatalf("配置 %s 分组 = %q，期望 线上", cfg.ID, cfg.Group)
		}
	}
	if got := app.configGroupCount("线上"); got != 1 {
		t.Fatalf("线上分组配置数 = %d，期望 1", got)
	}

	// 重命名冲突不应改动配置
	app.startRenameConfigGroup("线上")
	app.cfgGroups.editValue = "测试"
	if app.renameConfigGroup() {
		t.Fatal("重命名成已有分组应失败")
	}
	app.cfgGroups.editing = ""
	app.cfgGroups.editValue = ""

	// 删除：配置回到未分组，分组库移除该分组
	if !app.deleteConfigGroup("线上") {
		t.Fatalf("deleteConfigGroup 失败: %s", app.cfgGroups.err)
	}
	if strings.Join(app.cfgGroups.names, ",") != "测试" {
		t.Fatalf("删除后分组 = %v", app.cfgGroups.names)
	}
	cfgs, _ = app.store.ListConfigs()
	for _, cfg := range cfgs {
		if cfg.ID == alpha.ID && cfg.Group != "" {
			t.Fatalf("删除分组后配置 %s 分组 = %q，期望空（未分组）", cfg.ID, cfg.Group)
		}
	}
	raw, _ = app.store.GetSetting(configGroupsSettingKey)
	if strings.Contains(raw, "线上") || !strings.Contains(raw, "测试") {
		t.Fatalf("删除后 setting %s = %q", configGroupsSettingKey, raw)
	}
}

// TestConfigGroupModalAndPicker 部署页分组管理弹窗与详情页分组选择器渲染/交互，且设置页不再出现分组管理。
func TestConfigGroupModalAndPicker(t *testing.T) {
	app := newInteractionApp(t)
	app.ensureConfigGroups()
	app.cfgGroups.input = "生产"
	app.addConfigGroup()
	app.cfgGroups.input = "测试"
	app.addConfigGroup()
	cfgs, _ := app.store.ListConfigs()
	cfgs[0].Group = "生产"
	_ = app.store.UpsertConfig(&cfgs[0])
	app.reloadSnapshots()

	// 部署页头部提供「分组管理」入口，点击打开弹窗
	app.navTab = 0
	app.detailOpen = false
	tt := ui.NewTester(app.view, 1360, 1000)
	tt.Frame()
	if !tt.HasText("分组管理") {
		t.Fatalf("部署页缺少「分组管理」入口")
	}
	if err := tt.Click("分组管理"); err != nil {
		t.Fatalf("click 分组管理: %v", err)
	}
	tt.Frame()
	if !app.cfgGroups.open {
		t.Fatalf("点击后分组管理弹窗未打开")
	}
	for _, want := range []string{"管理部署配置分组", "2 个分组", "生产", "1 个配置", "测试", "0 个配置"} {
		if !tt.HasText(want) {
			t.Fatalf("分组管理弹窗缺少文本 %q", want)
		}
	}
	// 输入新分组名后点击「添加分组」
	app.cfgGroups.input = "预发"
	tt.Frame()
	if err := tt.Click("添加分组"); err != nil {
		t.Fatalf("click 添加分组: %v", err)
	}
	tt.Frame()
	if strings.Join(app.cfgGroups.names, ",") != "生产,测试,预发" {
		t.Fatalf("点击添加后分组 = %v", app.cfgGroups.names)
	}

	// 重命名态与删除确认态渲染
	app.startRenameConfigGroup("生产")
	tt.Frame()
	if !tt.HasText("保存") || !tt.HasText("取消") {
		t.Fatalf("重命名态缺少保存/取消")
	}
	app.cfgGroups.editing = ""
	app.cfgGroups.confirmDel = "生产"
	tt.Frame()
	if !tt.HasText("删除分组「生产」？其中 1 个配置将移到「未分组」") || !tt.HasText("确认删除") {
		t.Fatalf("删除确认态文案缺失：%v", tt.Texts())
	}
	app.cfgGroups.confirmDel = ""
	tt.Frame()
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	tt.Frame()
	if app.cfgGroups.open {
		t.Fatalf("点击完成后弹窗应关闭")
	}

	// 详情页分组选择器：点击分组 chip 更新表单，点击「管理分组」打开弹窗且停留在详情页
	app.navTab = 0
	app.openDetail(app.configs[0])
	app.detail.tab = 1
	tt.Frame()
	if !tt.HasText("测试") || !tt.HasText("管理分组") {
		t.Fatalf("详情页分组选择器缺少受控分组")
	}
	if err := tt.Click("测试"); err != nil {
		t.Fatalf("click 分组 测试: %v", err)
	}
	tt.Frame()
	if app.detail.form.Group != "测试" {
		t.Fatalf("点击后 form.Group=%q，期望 测试", app.detail.form.Group)
	}
	if err := tt.Click("管理分组"); err != nil {
		t.Fatalf("click 管理分组: %v", err)
	}
	tt.Frame()
	if !app.cfgGroups.open || app.navTab != 0 || !app.detailOpen {
		t.Fatalf("点击管理分组后 open=%v navTab=%d detailOpen=%v，期望在详情页打开弹窗", app.cfgGroups.open, app.navTab, app.detailOpen)
	}
	if !tt.HasText("管理部署配置分组") {
		t.Fatalf("详情页打开的分组管理弹窗未渲染")
	}
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	tt.Frame()
	if app.cfgGroups.open {
		t.Fatalf("点击完成后弹窗应关闭")
	}

	// 设置 → 通用不再包含分组管理卡片
	app.navTab = 3
	app.settingsTab = 0
	tt.Frame()
	if tt.HasText("部署配置分组") {
		t.Fatalf("设置页不应再出现「部署配置分组」")
	}
}
