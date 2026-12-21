package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/store"
)

// TestRemoteBotBuildNeedsNoEntriesOrTargets 远程机器人「打包」只做本地构建：
// 配置没有配置任何产物品目 / 目标主机时也必须能触发，且运行结束后状态落定为成功（或构建本身失败），
// 不能再报“没有可执行的产物品目或目标主机”。
func TestRemoteBotBuildNeedsNoEntriesOrTargets(t *testing.T) {
	dir := t.TempDir()
	st, err := store.New(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	runsDir := filepath.Join(dir, "logs", "runs")
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evt := make(chan events.UiEvent, 256)
	stopDrain := make(chan struct{})
	t.Cleanup(func() { close(stopDrain) })
	go func() {
		for {
			select {
			case <-evt:
			case <-stopDrain:
				return
			}
		}
	}()
	deps := pipeline.NewDeps(st, nil, evt, dir, runsDir)
	b := New(deps)

	// 最小可构建的 Go 项目
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/remotebuild\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &model.DeployConfig{
		ID: "cfg-remote-build", Name: "remote-build", ProjectDir: proj,
		BuildType: "go", RemotePath: "/tmp/unused",
		// 刻意不添加任何产物条目 / 目标主机
	}
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}

	runID, err := b.startRemoteBotAction("build", cfg.ID, "", "feishu_bot")
	if err != nil {
		t.Fatalf("远程打包不应要求产物品目或目标主机: %v", err)
	}
	if runID == "" {
		t.Fatal("远程打包应返回运行 ID")
	}

	deadline := time.Now().Add(60 * time.Second)
	var run *model.DeployRun
	for time.Now().Before(deadline) {
		r, gerr := st.GetRun(runID)
		if gerr != nil {
			t.Fatal(gerr)
		}
		if r != nil && r.Status != "running" {
			run = r
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if run == nil {
		t.Fatal("远程打包运行超时未结束")
	}
	if run.Trigger != "feishu_bot" {
		t.Fatalf("运行触发来源应为 feishu_bot，实际 %q", run.Trigger)
	}
	if run.Status != "success" {
		t.Fatalf("最小 Go 项目应构建成功，实际状态 %q summary=%q", run.Status, run.Summary)
	}

	// 对照：部署 / 上传 / 重启仍然需要可执行的产物品目与目标主机
	for _, action := range []string{"deploy", "upload", "restart"} {
		if _, err := b.startRemoteBotAction(action, cfg.ID, "", "feishu_bot"); err == nil || !strings.Contains(err.Error(), "没有可执行的产物品目或目标主机") {
			t.Fatalf("远程操作 %s 应要求存在可执行的产物品目与目标主机，实际 err=%v", action, err)
		}
	}
	if _, err := b.startRemoteBotAction("unknown", cfg.ID, "", "feishu_bot"); err == nil {
		t.Fatal("未知操作应报错")
	}
}
