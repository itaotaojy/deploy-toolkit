package appinit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/svcdir"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWriteDefaultConfigAndLoad(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteDefaultConfig(dir)
	if err != nil {
		t.Fatalf("WriteDefaultConfig: %v", err)
	}
	if path != filepath.Join(dir, ConfigFileName) {
		t.Fatalf("配置路径 = %q", path)
	}
	cfg := LoadConfig(dir)
	if cfg.DataDir != dir || cfg.LogLevel != "info" || cfg.BuildTimeoutMins != 30 {
		t.Fatalf("默认配置不符: %+v", cfg)
	}
	if cfg.HTTP.Enabled || cfg.HTTP.Listen != "127.0.0.1:8787" || cfg.Notify.SystemNotifications {
		t.Fatalf("默认 HTTP/Notify 配置不符: %+v %+v", cfg.HTTP, cfg.Notify)
	}

	// 已有 config.yaml 不应被 WriteDefaultConfig 覆盖
	custom := "data_dir: D:\\svc-data\nlog_level: debug\nbuild_timeout_mins: 45\ntools:\n  maven_path: D:\\mvn\\mvn.cmd\n  go_path: D:\\go\\bin\\go.exe\n  node_path: D:\\node\\node.exe\n"
	writeFile(t, path, custom)
	if _, err := WriteDefaultConfig(dir); err != nil {
		t.Fatalf("二次 WriteDefaultConfig: %v", err)
	}
	cfg = LoadConfig(dir)
	if cfg.DataDir != `D:\svc-data` || cfg.LogLevel != "debug" || cfg.BuildTimeoutMins != 45 {
		t.Fatalf("自定义配置未生效: %+v", cfg)
	}
	if cfg.Tools.MavenPath != `D:\mvn\mvn.cmd` || cfg.Tools.GoPath != `D:\go\bin\go.exe` || cfg.Tools.NodePath != `D:\node\node.exe` {
		t.Fatalf("工具链路径未生效: %+v", cfg.Tools)
	}
}

func TestLoadConfigFallbacks(t *testing.T) {
	dir := t.TempDir()
	// 文件不存在 → 默认配置
	cfg := LoadConfig(dir)
	if cfg.DataDir != dir || cfg.LogLevel != "info" {
		t.Fatalf("缺失文件默认值不符: %+v", cfg)
	}
	// 解析失败 → 默认配置
	writeFile(t, filepath.Join(dir, ConfigFileName), "data_dir: [unclosed\n")
	cfg = LoadConfig(dir)
	if cfg.DataDir != dir || cfg.BuildTimeoutMins != 30 {
		t.Fatalf("解析失败应回退默认配置: %+v", cfg)
	}
	// 缺省字段补齐
	writeFile(t, filepath.Join(dir, ConfigFileName), "build_timeout_mins: 12\n")
	cfg = LoadConfig(dir)
	if cfg.DataDir != dir || cfg.LogLevel != "info" || cfg.BuildTimeoutMins != 12 {
		t.Fatalf("缺省字段补齐不符: %+v", cfg)
	}
}

func TestApplyFileConfig(t *testing.T) {
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_ = db.SetSetting("maven_path", "old-maven")
	_ = db.SetSetting("python_path", "keep-python")

	cfg := FileConfig{
		Tools: ToolsConfig{
			MavenPath:  "  D:\\mvn\\mvn.cmd  ",
			JavaHome:   `D:\java`,
			GradlePath: `D:\gradle`,
			GoPath:     `D:\go`,
			NodePath:   `D:\node`,
			// PythonPath 留空：不应覆盖已有设置
		},
		BuildTimeoutMins: 45,
	}
	ApplyFileConfig(db, cfg)
	checks := map[string]string{
		"maven_path":         `D:\mvn\mvn.cmd`,
		"java_home":          `D:\java`,
		"gradle_path":        `D:\gradle`,
		"go_path":            `D:\go`,
		"node_path":          `D:\node`,
		"python_path":        "keep-python",
		"build_timeout_mins": "45",
	}
	for k, want := range checks {
		got, err := db.GetSetting(k)
		if err != nil || got != want {
			t.Errorf("设置 %s = %q (err=%v), want %q", k, got, err, want)
		}
	}

	// 空配置不应覆盖任何值
	ApplyFileConfig(db, FileConfig{})
	if got, _ := db.GetSetting("maven_path"); got != `D:\mvn\mvn.cmd` {
		t.Errorf("空配置覆盖了 maven_path: %q", got)
	}
	if got, _ := db.GetSetting("build_timeout_mins"); got != "45" {
		t.Errorf("空配置覆盖了 build_timeout_mins: %q", got)
	}
}

func seedSourceDir(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "deploy-toolkit-rs.db"), "db-bytes")
	writeFile(t, filepath.Join(src, "deploy-toolkit-rs.db-wal"), "wal")
	writeFile(t, filepath.Join(src, "deploy-toolkit-rs.db-shm"), "shm")
	writeFile(t, filepath.Join(src, ".master.key"), "secret-key")
	writeFile(t, filepath.Join(src, "known_hosts"), "hosts")
	writeFile(t, filepath.Join(src, "logs", "dtk.log"), "app-log")
	writeFile(t, filepath.Join(src, "logs", "crash.log"), "crash-log")
	writeFile(t, filepath.Join(src, "logs", "unrelated.txt"), "skip-me")
	writeFile(t, filepath.Join(src, "logs", "runs", "run-1.log"), "run-log")
	writeFile(t, filepath.Join(src, "logs", "runs", "run-2.txt"), "skip-me")
	return src
}

func TestMigrateFromCopiesAll(t *testing.T) {
	src := seedSourceDir(t)
	dst := filepath.Join(t.TempDir(), "DeployToolkit")
	res, err := MigrateFrom(src, dst, false)
	if err != nil {
		t.Fatalf("MigrateFrom: %v", err)
	}
	if res.AlreadyMigrated {
		t.Fatal("首次迁移不应标记 AlreadyMigrated")
	}
	mustCopy := map[string]string{
		"deploy-toolkit-rs.db":     "db-bytes",
		"deploy-toolkit-rs.db-wal": "wal",
		"deploy-toolkit-rs.db-shm": "shm",
		".master.key":              "secret-key",
		"known_hosts":              "hosts",
		"logs/dtk.log":             "app-log",
		"logs/crash.log":           "crash-log",
		"logs/runs/run-1.log":      "run-log",
	}
	for rel, want := range mustCopy {
		data, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil || string(data) != want {
			t.Errorf("目标缺少或内容不符 %s: err=%v data=%q", rel, err, string(data))
		}
	}
	for _, skip := range []string{"logs/unrelated.txt", "logs/runs/run-2.txt"} {
		if _, err := os.Stat(filepath.Join(dst, filepath.FromSlash(skip))); err == nil {
			t.Errorf("不应复制 %s", skip)
		}
	}
	// 源目录保持完整（不删除）
	if _, err := os.Stat(filepath.Join(src, "deploy-toolkit-rs.db")); err != nil {
		t.Errorf("迁移不应删除源数据库: %v", err)
	}
	if len(res.Copied) == 0 || len(res.Skipped) != 0 {
		t.Errorf("迁移摘要不符: %+v", res)
	}

	// 目标已有数据库 → AlreadyMigrated，且不覆盖已有内容
	writeFile(t, filepath.Join(dst, "deploy-toolkit-rs.db"), "existing-db")
	res, err = MigrateFrom(src, dst, false)
	if err != nil {
		t.Fatalf("二次迁移: %v", err)
	}
	if !res.AlreadyMigrated {
		t.Error("目标已有数据库时应标记 AlreadyMigrated")
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "deploy-toolkit-rs.db")); string(data) != "existing-db" {
		t.Errorf("二次迁移覆盖了已有数据库: %q", string(data))
	}
}

func TestMigrateFromErrors(t *testing.T) {
	src := seedSourceDir(t)
	dst := filepath.Join(t.TempDir(), "dst")
	if _, err := MigrateFrom(src, src, false); err == nil {
		t.Error("源与目标相同时应报错")
	}
	if _, err := MigrateFrom(filepath.Join(t.TempDir(), "missing"), dst, false); err == nil {
		t.Error("源目录不存在时应报错")
	}

	// 源目录被存活进程占用：默认返回 *BusyError；allowBusy=true 时放行
	parent := os.Getppid()
	if parent > 0 && instance.ProcessAlive(parent) {
		payload := fmt.Sprintf(`{"pid":%d,"owner":"gui","started_at":"2026-01-01 00:00:00"}`, parent)
		writeFile(t, filepath.Join(src, instance.LockFile), payload)
		_, err := MigrateFrom(src, dst, false)
		var busy *instance.BusyError
		if !errors.As(err, &busy) {
			t.Fatalf("源目录被占用时应返回 *BusyError，实际 %v", err)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Error("占用失败时不应创建目标数据库")
		}
		if _, err := MigrateFrom(src, dst, true); err != nil {
			t.Fatalf("allowBusy=true 时应允许迁移: %v", err)
		}
	} else {
		t.Log("父进程不可用，跳过占用场景")
	}
}

func TestLastLogLines(t *testing.T) {
	dir := t.TempDir()
	if got := LastLogLines(dir, 5); len(got) != 0 {
		t.Fatalf("无日志时应返回空: %v", got)
	}
	var sb strings.Builder
	for i := 1; i <= 30; i++ {
		sb.WriteString(fmt.Sprintf("line-%02d\r\n", i))
	}
	writeFile(t, filepath.Join(dir, "logs", "dtk.log"), sb.String())
	got := LastLogLines(dir, 5)
	if len(got) != 5 || got[0] != "line-26" || got[4] != "line-30" {
		t.Fatalf("LastLogLines(5) 不符: %v", got)
	}
	if got := LastLogLines(dir, 0); len(got) != 20 {
		t.Fatalf("maxLines<=0 应默认 20 行，实际 %d 行", len(got))
	}
	all := LastLogLines(dir, 100)
	if len(all) != 30 || all[0] != "line-01" {
		t.Fatalf("LastLogLines(100) 不符: len=%d first=%q", len(all), all[0])
	}
}

func TestResolveServiceDataDir(t *testing.T) {
	if got := ResolveServiceDataDir(`D:\explicit`); got != `D:\explicit` {
		t.Fatalf("显式参数应优先: %q", got)
	}
	if got := ResolveServiceDataDir(""); got != svcdir.Service() {
		t.Fatalf("默认应回退 Service(): got=%q want=%q", got, svcdir.Service())
	}
}
