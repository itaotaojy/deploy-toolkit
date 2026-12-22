package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// TestTargetHostSelectOptions 目标主机下拉：当前主机保留、同产物其它主机不重复出现、缺失主机仍可展示。
func TestTargetHostSelectOptions(t *testing.T) {
	hosts := []model.Host{
		{ID: "h1", Name: "web-01", Host: "10.0.0.1"},
		{ID: "h2", Name: "web-02", Host: "10.0.0.2"},
		{ID: "h3", Name: "web-03", Host: "10.0.0.3"},
	}
	targets := []entryTargetForm{
		{HostID: "h1", RemoteDir: "/opt/a"},
		{HostID: "h2", RemoteDir: "/opt/b"},
	}

	opts, labelToID, cur := targetHostSelectOptions(hosts, targets, 0)
	if cur != "web-01 (10.0.0.1)" {
		t.Fatalf("当前标签 = %q", cur)
	}
	if got, want := strings.Join(opts, ","), "web-01 (10.0.0.1),web-03 (10.0.0.3)"; got != want {
		t.Fatalf("下标 0 选项 = %q，期望 %q", got, want)
	}
	if labelToID["web-03 (10.0.0.3)"] != "h3" || labelToID["web-02 (10.0.0.2)"] != "" {
		t.Fatalf("标签映射异常: %v", labelToID)
	}

	opts, _, cur = targetHostSelectOptions(hosts, targets, 1)
	if cur != "web-02 (10.0.0.2)" {
		t.Fatalf("下标 1 当前标签 = %q", cur)
	}
	if got, want := strings.Join(opts, ","), "web-02 (10.0.0.2),web-03 (10.0.0.3)"; got != want {
		t.Fatalf("下标 1 选项 = %q，期望 %q", got, want)
	}

	// 历史配置引用了已删除主机：仍保留当前项，避免下拉变成空白
	orphan := []entryTargetForm{{HostID: "h-gone"}}
	opts, labelToID, cur = targetHostSelectOptions(hosts, orphan, 0)
	if cur == "" || labelToID[cur] != "h-gone" || len(opts) != 4 {
		t.Fatalf("缺失主机选项异常: cur=%q opts=%v map=%v", cur, opts, labelToID)
	}

	// 同展示名的两台主机也要能区分
	dup := []model.Host{
		{ID: "d1", Name: "same", Host: "10.0.0.9"},
		{ID: "d2", Name: "same", Host: "10.0.0.9"},
	}
	opts, labelToID, _ = targetHostSelectOptions(dup, []entryTargetForm{{HostID: "d1"}}, 0)
	if len(opts) != 2 || opts[0] == opts[1] {
		t.Fatalf("同名主机选项应去重区分: %v", opts)
	}
	if labelToID[opts[1]] != "d2" {
		t.Fatalf("第二个选项映射 = %q，期望 d2", labelToID[opts[1]])
	}
}

// TestDetailTargetHostSwitchKeepsDir 切换已有目标的主机时保留已填写的远程目录，不产生重复主机。
func TestDetailTargetHostSwitchKeepsDir(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.UpsertHost(&model.Host{ID: "h2", Name: "web-02", Host: "10.0.0.2", Port: 22, Username: "root", AuthType: "password"}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.UpsertHost(&model.Host{ID: "h3", Name: "web-03", Host: "10.0.0.3", Port: 22, Username: "root", AuthType: "password"}); err != nil {
		t.Fatal(err)
	}
	app.reloadSnapshots()
	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 1
	app.detail.editEntries = []entryForm{{
		ID: "e1", Artifact: "target/a.jar", Enabled: true,
		Targets: []entryTargetForm{{HostID: "h1", RemoteDir: "/opt/a"}, {HostID: "h2", RemoteDir: "/opt/b"}},
	}}

	tt := ui.NewTester(app.view, 1360, 1280)
	tt.Frame()
	if !tt.HasText("web-01 (10.0.0.1)") {
		t.Fatalf("目标主机下拉未渲染当前主机: %v", tt.Texts())
	}
	if err := tt.Click("web-01 (10.0.0.1)"); err != nil {
		t.Fatalf("打开主机下拉: %v", err)
	}
	tt.Frame()
	if err := tt.Click("web-03 (10.0.0.3)"); err != nil {
		t.Fatalf("选择新主机: %v", err)
	}
	tt.Frame()
	targets := app.detail.editEntries[0].Targets
	if len(targets) != 2 {
		t.Fatalf("切换主机不应增删目标: %+v", targets)
	}
	if targets[0].HostID != "h3" || targets[0].RemoteDir != "/opt/a" {
		t.Fatalf("切换后目标 0 = %+v，期望 h3 + 保留 /opt/a", targets[0])
	}
	if targets[1].HostID != "h2" || targets[1].RemoteDir != "/opt/b" {
		t.Fatalf("目标 1 不应变化: %+v", targets[1])
	}
}
