package scheduler

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
)

// TestPauseSkipsFire 全局暂停期间命中计划直接跳过（不回调 fire）；恢复后正常触发；
// Reload 重建调度后暂停状态保持。
func TestPauseSkipsFire(t *testing.T) {
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.UpsertConfig(&model.DeployConfig{ID: "c1", Name: "demo", ProjectDir: dir, BuildGoal: "clean package", BuildType: "maven"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSchedule(&model.Schedule{ID: "s1", ConfigID: "c1", Cron: "*/1 * * * * *", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	evt := make(chan events.UiEvent, 4)
	pool := ssh.NewPool(filepath.Join(dir, "known_hosts"))
	deps := pipeline.NewDeps(db, pool, evt, dir, filepath.Join(dir, "runs"))

	var fires int32
	m := NewManager(deps, func(*pipeline.Deps, *model.Schedule) { atomic.AddInt32(&fires, 1) })
	m.SetPaused(true)
	if !m.Paused() {
		t.Fatal("SetPaused(true) 后 Paused() 应为 true")
	}
	m.Start()
	defer m.Stop()

	// 暂停期间：每秒触发一次的计划应全部跳过
	time.Sleep(1500 * time.Millisecond)
	if n := atomic.LoadInt32(&fires); n != 0 {
		t.Fatalf("暂停期间不应触发，实际触发 %d 次", n)
	}

	// 恢复后：2.5s 内应至少触发一次
	m.SetPaused(false)
	deadline := time.Now().Add(2500 * time.Millisecond)
	for atomic.LoadInt32(&fires) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if atomic.LoadInt32(&fires) == 0 {
		t.Fatal("恢复后 2.5s 内未触发定时计划")
	}

	// Reload 重建后暂停状态保持
	m.Reload()
	m.SetPaused(true)
	time.Sleep(250 * time.Millisecond) // 等重建的 cron 完成上一轮边界
	before := atomic.LoadInt32(&fires)
	time.Sleep(1500 * time.Millisecond)
	if after := atomic.LoadInt32(&fires); after != before {
		t.Fatalf("Reload 后暂停状态未保持：又触发 %d 次", after-before)
	}
}
