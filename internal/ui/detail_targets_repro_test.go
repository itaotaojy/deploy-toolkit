package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// TestConfiguredTargetsTwoHosts 复现：两个产物各绑一台主机，
// 部署面板应列出两条「产物-主机」目标项，计数为 2 / 2。
func TestConfiguredTargetsTwoHosts(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.UpsertHost(&model.Host{ID: "h2", Name: "arm-ty-监控", Host: "145.170.47.68", Port: 22, Username: "root", AuthType: "password"}); err != nil {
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
	// 两个产物，分别绑不同主机（模拟截图中的两个产物、两个目标）
	app.detail.editEntries = []entryForm{
		{ID: "e1", Artifact: "monitor-manager/target/manager.jar", Enabled: true,
			Targets: []entryTargetForm{{HostID: "h1", RemoteDir: "/opt/ty/xfyy-monitor"}}},
		{ID: "e2", Artifact: "monitor-data-collector/target/collector.jar", Enabled: true,
			Targets: []entryTargetForm{{HostID: "h2", RemoteDir: "/opt/ty/xfyy-data"}}},
	}
	app.openTargetPicker("deploy")
	// 只读快照里只有 h1（未保存），但编辑态有两条目标；面板应按编辑态列出两条
	app.detail.entries = []model.ArtifactEntry{
		{ID: "e1", Artifact: "manager.jar", Enabled: true,
			Targets: []model.HostTarget{{Host: model.Host{ID: "h1"}, RemoteDir: "/opt/ty/xfyy-monitor"}}},
	}
	opts := app.actionTargets()
	if len(opts) != 2 {
		t.Fatalf("actionTargets=%d, want 2; opts=%+v", len(opts), opts)
	}
	sel := 0
	for _, o := range opts {
		if app.detail.targetSel[targetKey(o.EntryID, o.HostID)] {
			sel++
		}
		t.Logf("target=#%d entry=%s host=%s name=%s addr=%s dir=%s", o.EntryNo, o.EntryID, o.HostID, o.HostName, o.Addr, o.RemoteDir)
	}
	if sel != 2 {
		t.Fatalf("已选=%d, want 2", sel)
	}

	// 渲染真实面板，检查文本中两台主机标签都出现
	tt := ui.NewTester(app.view, 1360, 1280)
	tt.Frame()
	texts := tt.Texts()
	for _, want := range []string{"web-01 (10.0.0.1)", "arm-ty-监控 (145.170.47.68)"} {
		if !containsText(texts, want) {
			t.Fatalf("面板未渲染主机 %s；文本: %v", want, texts)
		}
	}
	if !containsText(texts, "已选 2 / 2") {
		t.Fatalf("未显示已选 2/2；文本: %v", texts)
	}
	if !containsText(texts, "部署目标") {
		t.Fatalf("面板标题应为部署目标；文本: %v", texts)
	}
}

func containsText(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestRefreshDetailDataPreservesEditing 后台事件触发的 refreshDetailData 不能覆盖用户正在编辑的产物/目标。
func TestRefreshDetailDataPreservesEditing(t *testing.T) {
	app := newInteractionApp(t)
	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	// 用户在配置页编辑了两个产物、各绑一台主机（尚未保存到存储）
	app.detail.editEntries = []entryForm{
		{ID: "e1", Artifact: "manager.jar", Enabled: true,
			Targets: []entryTargetForm{{HostID: "h1", RemoteDir: "/opt/ty/xfyy-monitor"}}},
		{ID: "e2", Artifact: "collector.jar", Enabled: true,
			Targets: []entryTargetForm{{HostID: "h2", RemoteDir: "/opt/ty/xfyy-data"}}},
	}
	app.detail.targetSel = map[string]bool{targetKey("e1", "h1"): true, targetKey("e2", "h2"): true}

	// 模拟后台部署完成事件触发的详情数据刷新：存储里仍是旧的单条目
	app.refreshDetailData()

	if len(app.detail.editEntries) != 2 {
		t.Fatalf("刷新后 editEntries=%d, want 2（编辑态被存储覆盖）", len(app.detail.editEntries))
	}
	if len(app.detail.targetSel) != 2 {
		t.Fatalf("刷新后 targetSel=%d, want 2", len(app.detail.targetSel))
	}
}
