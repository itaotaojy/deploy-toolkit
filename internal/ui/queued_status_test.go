package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
)

// TestDeployQueuedStatus 验证排队中的任务在首页/任务抽屉/详情页显示为「待执行」，
// 获得构建槽位后恢复「运行中」，结束后恢复为成功状态。
func TestDeployQueuedStatus(t *testing.T) {
	app := newInteractionApp(t)
	const rid = "run-running-1"

	// 1) 乱序保护：DeployQueued 先于 DeployStarted 到达时，DeployStarted 不能覆盖待执行状态
	app.apply(events.DeployQueued{RunID: rid, ConfigID: "cfg-beta", Queued: true})
	app.apply(events.DeployStarted{RunID: rid, ConfigID: "cfg-beta"})
	app.drain()

	if got := app.runStatus[rid]; got != "queued" {
		t.Fatalf("排队后 runStatus = %q, want queued", got)
	}
	if _, st := app.configRunState("cfg-beta", nil, false); st != "queued" {
		t.Fatalf("configRunState status = %q, want queued", st)
	}

	// 首页卡片/筛选条渲染「待执行」
	tt := ui.NewTester(app.view, 1360, 860)
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("待执行 1") {
		t.Fatalf("首页缺少待执行筛选计数: %v", tt.Texts())
	}
	if !tt.HasText("待执行") {
		t.Fatalf("首页卡片未显示待执行状态: %v", tt.Texts())
	}

	// 任务抽屉将排队任务列在「待执行」分组
	app.taskDrawerOpen = true
	tt.Frame()
	if !tt.HasText("待执行 · 1") || !tt.HasText("运行中 · 0") {
		t.Fatalf("任务抽屉待执行分组异常: %v", tt.Texts())
	}
	app.taskDrawerOpen = false

	// 详情页状态与阶段栏显示待执行
	for _, c := range app.configs {
		if c.ID == "cfg-beta" {
			app.openDetail(c)
			break
		}
	}
	tt.Frame()
	if got := app.detailRunStatus("cfg-beta", rid); got != "queued" {
		t.Fatalf("detailRunStatus = %q, want queued", got)
	}
	if !tt.HasText("待执行") {
		t.Fatalf("详情页未显示待执行: %v", tt.Texts())
	}

	// 2) 获得构建槽位：恢复运行中
	app.apply(events.DeployQueued{RunID: rid, ConfigID: "cfg-beta", Queued: false})
	if got := app.runStatus[rid]; got != "running" {
		t.Fatalf("出队后 runStatus = %q, want running", got)
	}
	if _, st := app.configRunState("cfg-beta", nil, false); st != "running" {
		t.Fatalf("出队后 configRunState status = %q, want running", st)
	}
	tt.Frame()
	if tt.HasText("待执行") {
		t.Fatalf("出队后不应再显示待执行: %v", tt.Texts())
	}

	// 3) 结束清理
	app.apply(events.DeployFinished{RunID: rid, OK: true})
	app.drain()
	if got := app.runStatus[rid]; got != "done" {
		t.Fatalf("结束后 runStatus = %q, want done", got)
	}
	if _, ok := app.activeRun["cfg-beta"]; ok {
		t.Fatal("结束后应清理 activeRun")
	}
}
