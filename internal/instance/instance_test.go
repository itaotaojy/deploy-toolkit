package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireReleaseAndRelock(t *testing.T) {
	dir := t.TempDir()
	lk, err := Acquire(dir, OwnerService)
	if err != nil {
		t.Fatalf("首次加锁失败: %v", err)
	}
	info := ReadLock(dir)
	if info == nil || info.PID != os.Getpid() || info.Owner != OwnerService || info.StartedAt == "" {
		t.Fatalf("锁信息不符合预期: %+v", info)
	}
	lk.Release()
	if ReadLock(dir) != nil {
		t.Fatalf("Release 后锁文件仍存在")
	}
	// 释放后其他角色可再次获取
	lk2, err := Acquire(dir, OwnerGUI)
	if err != nil {
		t.Fatalf("释放后重新加锁失败: %v", err)
	}
	lk2.Release()

	var nilLock *Lock
	nilLock.Release() // 不应 panic
}

func TestAcquireStaleLockSamePID(t *testing.T) {
	dir := t.TempDir()
	payload := fmt.Sprintf(`{"pid":%d,"owner":"gui","started_at":"2026-01-01 00:00:00"}`, os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, LockFile), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	lk, err := Acquire(dir, OwnerService)
	if err != nil {
		t.Fatalf("同 PID 残留锁应可清理并重新获取: %v", err)
	}
	lk.Release()
}

func TestAcquireInvalidLockFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, LockFile), []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lk, err := Acquire(dir, OwnerGUI)
	if err != nil {
		t.Fatalf("非法锁文件应被清理: %v", err)
	}
	lk.Release()
}

func TestAcquireBusyError(t *testing.T) {
	parent := os.Getppid()
	if parent <= 0 || !ProcessAlive(parent) {
		t.Skip("父进程不可用，跳过占用场景")
	}
	dir := t.TempDir()
	payload := fmt.Sprintf(`{"pid":%d,"owner":"service","started_at":"2026-01-01 00:00:00"}`, parent)
	if err := os.WriteFile(filepath.Join(dir, LockFile), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Acquire(dir, OwnerGUI)
	var busy *BusyError
	if !errors.As(err, &busy) {
		t.Fatalf("期望 *BusyError，实际 %v", err)
	}
	if busy.Holder.PID != parent || busy.Holder.Owner != OwnerService {
		t.Fatalf("BusyError 持有者不符: %+v", busy.Holder)
	}
}

func TestReadyFileLifecycle(t *testing.T) {
	dir := t.TempDir()
	if got := ReadReady(dir); got != nil {
		t.Fatalf("空目录不应读到 ready: %+v", got)
	}
	want := ReadyInfo{PID: 4321, Version: "1.2.3", StartedAt: "2026-12-20 10:00:00", DataDir: dir}
	if err := WriteReady(dir, want); err != nil {
		t.Fatalf("WriteReady: %v", err)
	}
	got := ReadReady(dir)
	if got == nil || *got != want {
		t.Fatalf("ReadReady 不一致: got=%+v want=%+v", got, want)
	}
	RemoveReady(dir)
	if got := ReadReady(dir); got != nil {
		t.Fatalf("RemoveReady 后仍可读到: %+v", got)
	}
	// 非法内容返回 nil
	if err := os.WriteFile(filepath.Join(dir, ReadyFile), []byte(`{"pid":0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadReady(dir); got != nil {
		t.Fatalf("pid=0 应视为无效: %+v", got)
	}
}

func TestRunningDurationText(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	at := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02 15:04:05") }
	cases := []struct {
		started string
		want    string
	}{
		{at(3*time.Hour + 12*time.Minute), "3h12m"},
		{at(12 * time.Minute), "12m"},
		{at(45 * time.Second), "45s"},
		{now.Add(5 * time.Minute).Format("2006-01-02 15:04:05"), "0s"},
		{"bad-format", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := RunningDurationText(c.started, now); got != c.want {
			t.Errorf("RunningDurationText(%q) = %q, want %q", c.started, got, c.want)
		}
	}
}
