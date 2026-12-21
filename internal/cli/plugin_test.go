package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPluginCLIInitPackInstallFlow(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	src := filepath.Join(dir, "cli-demo")
	archive := filepath.Join(dir, "cli-demo.tar.gz")

	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return Main(args, &out, &errb)
	}

	// help
	if code := run("plugin", "help"); code != 0 || !strings.Contains(out.String(), "dtk plugin") {
		t.Fatalf("plugin help code=%d out=%q", code, out.String())
	}
	// init
	if code := run("plugin", "init", "cli-demo", "--dir", src); code != 0 {
		t.Fatalf("plugin init code=%d stderr=%q", code, errb.String())
	}
	for _, f := range []string{"plugin.yaml", "main.go", "README.md", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(src, f)); err != nil {
			t.Fatalf("init missing %s: %v", f, err)
		}
	}
	// init 重名目录拒绝
	if code := run("plugin", "init", "cli-demo", "--dir", src); code != 1 {
		t.Fatalf("re-init existing should exit 1, got %d", code)
	}
	// 非法插件名
	if code := run("plugin", "init", "Bad_Name", "--dir", filepath.Join(dir, "bad")); code != 2 {
		t.Fatalf("invalid name should exit 2, got %d", code)
	}

	// 提供一个占位入口文件（仅用于打包 / 安装流程，不执行）
	entry := filepath.Join(src, "bin", "plugin")
	if runtime.GOOS == "windows" {
		entry += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("placeholder-entry"), 0o755); err != nil {
		t.Fatal(err)
	}

	// pack
	if code := run("plugin", "pack", "--dir", src, "--out", archive); code != 0 {
		t.Fatalf("plugin pack code=%d stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "sha256") {
		t.Fatalf("pack output should include sha256: %q", out.String())
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("archive not created: %v", err)
	}

	// install --local 已禁用（插件仅从官方下载）
	if code := run("plugin", "install", "--local", archive, "--data-dir", dataDir); code == 0 {
		t.Fatalf("local install must be rejected, stdout=%q", out.String())
	}
	// 使用未知的 --registry 同样被拒绝
	if code := run("plugin", "search", "--registry", "https://evil.example/index.json", "--data-dir", dataDir); code == 0 {
		t.Fatalf("custom registry flag must be rejected")
	}
	// list --json（空列表）
	if code := run("plugin", "list", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("plugin list code=%d stderr=%q", code, errb.String())
	}
	if strings.Contains(out.String(), `"cli-demo"`) {
		t.Fatalf("local package should not be installed: %q", out.String())
	}
	// 未知子命令
	if code := run("plugin", "unknown"); code != 2 {
		t.Fatalf("unknown subcommand exit=%d want 2", code)
	}
}
