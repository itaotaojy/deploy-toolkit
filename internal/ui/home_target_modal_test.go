package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// TestHomeActionTargetPicker 验证首页卡片/列表的部署、重启、上传按钮会先弹出目标勾选弹窗，
// 确认后只对勾选的「产物 × 主机」发送对应命令。
func TestHomeActionTargetPicker(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.UpsertHost(&model.Host{ID: "h2", Name: "web-02", Host: "10.0.0.2", Port: 22, Username: "root", AuthType: "password", Tag: "prod"}); err != nil {
		t.Fatal(err)
	}
	entry := model.ArtifactEntry{
		ID: "e1", Artifact: "target/app.jar", Enabled: true,
		Targets: []model.HostTarget{
			{Host: model.Host{ID: "h1"}, RemoteDir: "/opt/app"},
			{Host: model.Host{ID: "h2"}, RemoteDir: "/opt/app2"},
		},
	}
	if err := app.store.SaveArtifactEntries("cfg-alpha", []model.ArtifactEntry{entry}); err != nil {
		t.Fatal(err)
	}
	app.reloadSnapshots()
	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-alpha" {
			cfg = c
		}
	}

	// 首页卡片/列表已出现「上传」按钮
	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("上传") {
		t.Fatalf("首页缺少上传按钮: %v", tt.Texts())
	}

	// 点击部署：打开目标勾选弹窗，列出两台目标主机
	app.openHomeTargetPicker(cfg, "deploy")
	if !app.homeTargetOpen || len(app.homeTargetOpts) != 2 {
		t.Fatalf("打开目标弹窗失败: open=%v opts=%d", app.homeTargetOpen, len(app.homeTargetOpts))
	}
	tt.Frame()
	for _, want := range []string{"部署 · 选择部署目标", "web-01 (10.0.0.1)", "web-02 (10.0.0.2)", "确认部署"} {
		if !tt.HasText(want) {
			t.Fatalf("目标弹窗缺少 %q: %v", want, tt.Texts())
		}
	}

	// 取消勾选 web-02 后确认：StartDeployCmd 只带 h1
	if err := tt.Click("web-02 (10.0.0.2)"); err != nil {
		t.Fatalf("点击取消勾选 web-02: %v", err)
	}
	tt.Frame()
	if app.homeTargetSel[targetKey("e1", "h2")] {
		t.Fatal("点击后 web-02 应取消勾选")
	}
	if err := tt.Click("确认部署"); err != nil {
		t.Fatalf("点击确认部署: %v", err)
	}
	select {
	case cmd := <-app.be.Cmd:
		c, ok := cmd.(*events.StartDeployCmd)
		if !ok {
			t.Fatalf("部署应发送 StartDeployCmd，实际 %T", cmd)
		}
		if c.ConfigID != "cfg-alpha" || c.SkipBuild || len(c.Targets) != 1 || c.Targets[0] != (events.TargetPick{EntryID: "e1", HostID: "h1"}) {
			t.Fatalf("StartDeployCmd 异常: %#v", c)
		}
	default:
		t.Fatal("确认部署后未发送命令")
	}
	if app.homeTargetOpen {
		t.Fatal("确认后弹窗应关闭")
	}

	// 重启 / 上传：同样走目标勾选，默认全选
	cases := []struct {
		action string
		check  func(any) bool
	}{
		{"restart", func(cmd any) bool {
			c, ok := cmd.(*events.RestartOnlyCmd)
			return ok && c.ConfigID == "cfg-alpha" && len(c.Targets) == 2
		}},
		{"upload", func(cmd any) bool {
			c, ok := cmd.(*events.UploadOnlyCmd)
			return ok && c.ConfigID == "cfg-alpha" && len(c.Targets) == 2
		}},
	}
	for _, tc := range cases {
		app.openHomeTargetPicker(cfg, tc.action)
		tt.Frame()
		if !tt.HasText("确认" + actionTitle(tc.action)) {
			t.Fatalf("%s 弹窗缺少确认按钮: %v", tc.action, tt.Texts())
		}
		app.confirmHomeTargetAction()
		select {
		case cmd := <-app.be.Cmd:
			if !tc.check(cmd) {
				t.Fatalf("%s 发送命令异常: %#v", tc.action, cmd)
			}
		default:
			t.Fatalf("%s 确认后未发送命令", tc.action)
		}
	}

	// 没有部署目标时给出提示，不打开空弹窗
	app.openHomeTargetPicker(app.configs[1], "deploy")
	if app.homeTargetOpen {
		t.Fatal("无部署目标不应打开弹窗")
	}
}
