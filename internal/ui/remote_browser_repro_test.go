package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

func TestRemoteBrowserEntriesRenderAfterNavigation(t *testing.T) {
	app := newInteractionApp(t)
	var cfg model.DeployConfig
	for i := range app.configs {
		if app.configs[i].ID == "cfg-alpha" {
			cfg = app.configs[i]
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 0
	app.detail.logCfgOpen = true
	app.detail.browseOpen = true
	app.detail.browseHostID = "h1"
	app.detail.browsePath = "/"
	app.detail.browseInput = "/"
	tt := ui.NewTester(app.view, 1360, 860)
	app.detail.browseLoading = false
	app.detail.browseEntries = []model.RemoteEntry{
		{Name: "logs", Path: "/logs", IsDir: true},
		{Name: "app.log", Path: "/logs/app.log", Size: 1024},
	}
	tt.Frame()
	if !tt.HasText("logs") || !tt.HasText("app.log") {
		t.Fatalf("初始目录条目未渲染: %v", tt.Texts())
	}

	app.browseRemoteDir("h1", "/logs")
	tt.Frame()

	app.detail.browseLoading = false
	app.detail.browseEntries = []model.RemoteEntry{
		{Name: "app.log", Path: "/logs/app.log", Size: 1024},
	}
	tt.Frame()
	if !tt.HasText("app.log") {
		t.Fatalf("进入子目录后条目未渲染: %v", tt.Texts())
	}
}
