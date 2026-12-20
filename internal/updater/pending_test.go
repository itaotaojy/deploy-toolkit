package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPendingUpdateLifecycle(t *testing.T) {
	dir := t.TempDir()
	if got := ReadPendingUpdate(dir); got != nil {
		t.Fatalf("初始不应存在 pending 更新: %+v", got)
	}
	newExe := filepath.Join(dir, "new", "dtk.exe")
	target := `C:\ProgramData\DeployToolkit\dtk.exe`
	if err := WritePendingUpdateFor(dir, newExe, target); err != nil {
		t.Fatalf("WritePendingUpdateFor: %v", err)
	}
	got := ReadPendingUpdate(dir)
	if got == nil {
		t.Fatal("ReadPendingUpdate 返回 nil")
	}
	if got.NewExe != newExe || got.TargetExe != target || got.WrittenAt == "" {
		t.Fatalf("pending 内容不符: %+v", got)
	}
	// 文件应位于 <dataDir>/updates/pending-update.json
	if _, err := os.Stat(filepath.Join(dir, "updates", "pending-update.json")); err != nil {
		t.Fatalf("pending 文件路径不符: %v", err)
	}
	ClearPendingUpdate(dir)
	if got := ReadPendingUpdate(dir); got != nil {
		t.Fatalf("ClearPendingUpdate 后仍可读: %+v", got)
	}
	// 非法 JSON 返回 nil
	_ = os.MkdirAll(filepath.Join(dir, "updates"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "updates", "pending-update.json"), []byte("{bad"), 0o644)
	if got := ReadPendingUpdate(dir); got != nil {
		t.Fatalf("非法 JSON 应返回 nil: %+v", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "updates", "pending-update.json"), []byte(`{"new_exe":""}`), 0o644)
	if got := ReadPendingUpdate(dir); got != nil {
		t.Fatalf("new_exe 为空应返回 nil: %+v", got)
	}
}

func TestWritePendingUpdateDefaultsTarget(t *testing.T) {
	dir := t.TempDir()
	if err := WritePendingUpdate(dir, "/tmp/new"); err != nil {
		t.Fatalf("WritePendingUpdate: %v", err)
	}
	got := ReadPendingUpdate(dir)
	if got == nil || got.NewExe != "/tmp/new" {
		t.Fatalf("pending 内容不符: %+v", got)
	}
	if cur, err := os.Executable(); err == nil && got.TargetExe != cur {
		t.Fatalf("默认目标应为当前可执行文件: got=%q want=%q", got.TargetExe, cur)
	}
}

func TestReplaceExeSuccess(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "toolkit.exe")
	newExe := filepath.Join(dir, "new", "toolkit.exe")
	if err := os.MkdirAll(filepath.Dir(newExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newExe, []byte("new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceExe(target, newExe); err != nil {
		t.Fatalf("ReplaceExe: %v", err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "new-binary" {
		t.Fatalf("目标未被替换: %q", string(data))
	}
	old := filepath.Join(dir, "toolkit.old")
	if oldData, err := os.ReadFile(old); err != nil || string(oldData) != "old-binary" {
		t.Fatalf("旧程序备份不符: err=%v data=%q", err, string(oldData))
	}
	// 再次替换应覆盖上一次的 .old
	if err := os.WriteFile(newExe, []byte("newer-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceExe(target, newExe); err != nil {
		t.Fatalf("二次 ReplaceExe: %v", err)
	}
	if data, _ := os.ReadFile(target); string(data) != "newer-binary" {
		t.Fatalf("二次替换失败: %q", string(data))
	}
	if oldData, _ := os.ReadFile(old); string(oldData) != "new-binary" {
		t.Fatalf("旧程序备份未更新: %q", string(oldData))
	}
}

func TestReplaceExeErrors(t *testing.T) {
	dir := t.TempDir()
	if err := ReplaceExe("", "x"); err == nil {
		t.Error("空 target 应报错")
	}
	if err := ReplaceExe("x", ""); err == nil {
		t.Error("空 newExe 应报错")
	}
	target := filepath.Join(dir, "toolkit.exe")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 新版本文件不存在：应回滚原程序
	err := ReplaceExe(target, filepath.Join(dir, "missing.exe"))
	if err == nil {
		t.Fatal("新版本缺失应报错")
	}
	if data, rerr := os.ReadFile(target); rerr != nil || string(data) != "old" {
		t.Fatalf("替换失败后应回滚原程序: err=%v data=%q", rerr, string(data))
	}
	// 目标不存在：改名失败
	if err := ReplaceExe(filepath.Join(dir, "nope.exe"), target); err == nil {
		t.Error("目标不存在应报错")
	}
}
