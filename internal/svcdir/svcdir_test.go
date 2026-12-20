package svcdir

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDesktop(t *testing.T) {
	got := Desktop()
	if filepath.Base(got) != DesktopDirName {
		t.Fatalf("Desktop() = %q, 期望以 %s 结尾", got, DesktopDirName)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("Desktop() 应为绝对路径: %q", got)
	}
}

func TestService(t *testing.T) {
	got := Service()
	if runtime.GOOS == "windows" {
		if filepath.Base(got) != ServiceDirName {
			t.Fatalf("Service() = %q, 期望以 %s 结尾", got, ServiceDirName)
		}
		if !strings.Contains(strings.ToLower(got), "programdata") {
			t.Fatalf("Windows 默认服务目录应位于 ProgramData 下: %q", got)
		}
	} else if got != Desktop() {
		t.Fatalf("非 Windows 服务目录应退化为桌面目录: %q != %q", got, Desktop())
	}
}

func TestResolveServicePriority(t *testing.T) {
	// 1) 显式参数优先
	if got := ResolveService(`D:\custom\data`); got != `D:\custom\data` {
		t.Fatalf("显式参数未生效: %q", got)
	}
	if got := ResolveService("  "); got != Service() {
		t.Fatalf("空白参数应回退默认目录: got=%q want=%q", got, Service())
	}
	// 2) config.yaml 覆盖（仅在默认目录可写且不污染真实环境时验证）
	def := Service()
	if _, err := os.Stat(filepath.Join(def, ConfigFileName)); err == nil {
		t.Skip("默认服务目录已存在 config.yaml，跳过避免污染")
	}
	if err := os.MkdirAll(def, 0o755); err != nil {
		t.Skipf("无法创建默认服务目录，跳过: %v", err)
	}
	cfgPath := filepath.Join(def, ConfigFileName)
	want := filepath.Join(t.TempDir(), "svc-data")
	if err := os.WriteFile(cfgPath, []byte("data_dir: "+want+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(cfgPath)
	if got := ResolveService(""); got != want {
		t.Fatalf("config.yaml 的 data_dir 未生效: got=%q want=%q", got, want)
	}
}
