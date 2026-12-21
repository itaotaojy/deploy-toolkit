// FT-3 多技术栈构建插件真实构建 / 取消超时 / 工具链探测功能测试。
// 编号对应 docs/functional-test-tasks.md FT-3-03 ~ FT-3-10（参数拼装等纯单测由 internal/build 既有测试覆盖）。
package functest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/model"
)

type lineBuf struct {
	mu    sync.Mutex
	lines []string
}

func (b *lineBuf) add(s string) {
	b.mu.Lock()
	b.lines = append(b.lines, s)
	b.mu.Unlock()
}

func (b *lineBuf) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

func newBuildReq(dir string, opts map[string]any) (*build.BuildRequest, *lineBuf) {
	buf := &lineBuf{}
	return &build.BuildRequest{
		ProjectDir: dir,
		Options:    opts,
		Timeout:    2 * time.Minute,
		OnLine:     buf.add,
		Stop:       context.Background(),
	}, buf
}

// FT-3-03 Go 插件真实构建：产出可执行文件，日志含命令行。
func TestFT3_03_GoRealBuild(t *testing.T) {
	if v, err := build.ProbeToolchain("go", ""); err != nil {
		t.Skipf("本机无可用 Go 工具链，跳过真实构建: %v (%s)", err, v)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/ftbuild\n\ngo 1.21\n")
	writeFile(t, filepath.Join(dir, "main.go"), `package main

import "fmt"

func main() { fmt.Println("ft-build-ok") }
`)
	out := filepath.Join("bin", "ftapp.exe")
	req, logs := newBuildReq(dir, map[string]any{
		"packages": []any{"."},
		"output":   out,
	})
	start := time.Now()
	if err := build.ByID("go").Run(req); err != nil {
		t.Fatalf("GoPlugin.Run 失败: %v\n日志:\n%s", err, logs.text())
	}
	info, err := os.Stat(filepath.Join(dir, out))
	if err != nil || info.Size() == 0 {
		t.Fatalf("构建产物不存在或为空: %v", err)
	}
	text := logs.text()
	if !strings.Contains(text, "build") || !strings.Contains(text, "[BUILD]") {
		t.Fatalf("日志应包含 [BUILD] 命令行记录:\n%s", text)
	}
	if time.Since(start) > 90*time.Second {
		t.Fatalf("简单 Go 构建耗时异常: %s", time.Since(start))
	}
}

// FT-3-04 NPM 插件真实构建：无外部依赖，build 脚本用 node 写产物。
func TestFT3_04_NPMRealBuild(t *testing.T) {
	if v, err := build.ProbeToolchain("node", ""); err != nil {
		t.Skipf("本机无可用 Node 工具链，跳过: %v (%s)", err, v)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.json"), `{
  "name": "ft-npm-demo",
  "version": "1.0.0",
  "scripts": { "build": "node build.js" }
}`)
	writeFile(t, filepath.Join(dir, "build.js"), `require('fs').mkdirSync('dist', { recursive: true });
require('fs').writeFileSync('dist/index.js', 'module.exports = "ft-npm-ok";\n');
`)
	// 零依赖项目：用 --version 占位安装步骤，避免任何网络访问；真正的 build 脚本仍由插件执行。
	req, logs := newBuildReq(dir, map[string]any{
		"pm":          "npm",
		"install-cmd": "--version",
		"run":         "build",
	})
	if err := build.ByID("npm").Run(req); err != nil {
		t.Fatalf("NPMPlugin.Run 失败: %v\n日志:\n%s", err, logs.text())
	}
	got, err := os.ReadFile(filepath.Join(dir, "dist", "index.js"))
	if err != nil {
		t.Fatalf("构建产物 dist/index.js 不存在: %v\n日志:\n%s", err, logs.text())
	}
	if !strings.Contains(string(got), "ft-npm-ok") {
		t.Fatalf("产物内容不符: %q", string(got))
	}
	if !strings.Contains(logs.text(), "run build") {
		t.Fatalf("日志应包含 npm run build 命令:\n%s", logs.text())
	}
}

// FT-3-05 Python 插件真实构建：关闭自动 venv，build-cmd 执行本地脚本写产物。
func TestFT3_05_PythonRealBuild(t *testing.T) {
	if v, err := build.ProbeToolchain("python", ""); err != nil {
		t.Skipf("本机无可用 Python 工具链，跳过: %v (%s)", err, v)
	}
	pyPath, _, _, err := build.ResolveBasePython("")
	if err != nil {
		t.Skipf("解析 Python 路径失败: %v", err)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "build.py"), `import os
os.makedirs("dist", exist_ok=True)
with open(os.path.join("dist", "app.txt"), "w", encoding="utf-8") as f:
    f.write("ft-python-ok")
`)
	req, logs := newBuildReq(dir, map[string]any{
		"auto-venv": false,
		"python":    pyPath,
		"build-cmd": "python build.py",
	})
	if err := build.ByID("python").Run(req); err != nil {
		t.Fatalf("PythonPlugin.Run 失败: %v\n日志:\n%s", err, logs.text())
	}
	got, err := os.ReadFile(filepath.Join(dir, "dist", "app.txt"))
	if err != nil {
		t.Fatalf("构建产物 dist/app.txt 不存在: %v\n日志:\n%s", err, logs.text())
	}
	if string(got) != "ft-python-ok" {
		t.Fatalf("产物内容不符: %q", string(got))
	}
	if !strings.Contains(logs.text(), "Python 版本") {
		t.Fatalf("日志应输出 Python 版本探测结果:\n%s", logs.text())
	}
}

// FT-3-06 Gradle 未安装时错误文案引导到工具链设置。
func TestFT3_06_GradleMissingGuidance(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-gradle")
	_, _, _, err := build.ResolveGradle(missing, t.TempDir())
	if err == nil {
		t.Skip("本机恰好存在 Gradle，跳过缺失提示分支")
	}
	if !strings.Contains(err.Error(), "设置") || !strings.Contains(err.Error(), "工具链") {
		t.Fatalf("Gradle 缺失错误应引导「设置 → 工具链」: %v", err)
	}
}

// FT-3-07 取消与超时：长耗时子进程被快速终止，文案区分中止/超时。
func TestFT3_07_CancelAndTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过进程终止测试")
	}
	dir := t.TempDir()

	// 用户取消
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(800 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := build.RunTool(&build.ToolRun{
		Label:      "ping",
		Program:    "ping",
		Args:       []string{"-n", "30", "127.0.0.1"},
		CurrentDir: dir,
		Stop:       cancelCtx,
	})
	if err == nil || !strings.Contains(err.Error(), "中止") {
		t.Fatalf("取消应返回含「中止」的错误，实际: %v", err)
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("取消后进程未快速退出，耗时 %s", d)
	}

	// 超时
	timeoutCtx, c2 := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer c2()
	start = time.Now()
	err = build.RunTool(&build.ToolRun{
		Label:      "ping",
		Program:    "ping",
		Args:       []string{"-n", "30", "127.0.0.1"},
		CurrentDir: dir,
		Stop:       timeoutCtx,
	})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("超时应返回含「超时」的错误，实际: %v", err)
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("超时后进程未快速退出，耗时 %s", d)
	}
}

// FT-3-08 工具链探测与版本比较。
func TestFT3_08_ToolchainProbe(t *testing.T) {
	for _, kind := range []string{"go", "node", "python"} {
		line, err := build.ProbeToolchain(kind, "")
		if err != nil {
			t.Logf("本机未探测到 %s（允许）: %v", kind, err)
			continue
		}
		if strings.TrimSpace(line) == "" {
			t.Fatalf("%s 探测返回空版本行", kind)
		}
	}
	if _, err := build.ProbeToolchain("not-a-tool", ""); err == nil {
		t.Fatal("未知工具类型应返回错误")
	}
	if err := build.CheckMinVersion("Node", "v16.20.0", "18.17"); err == nil ||
		!strings.Contains(err.Error(), "18.17") || !strings.Contains(err.Error(), "16.20.0") {
		t.Fatalf("低版本错误应同时包含当前与最低版本: %v", err)
	}
	if err := build.CheckMinVersion("Node", "v20.10.0", "18.17"); err != nil {
		t.Fatalf("满足最低版本不应报错: %v", err)
	}
}

// FT-3-10 公共环境变量注入、同名覆盖与超时配置解析。
func TestFT3_10_EnvAndTimeout(t *testing.T) {
	req := &build.BuildRequest{RunID: "run-1", ConfigName: "cfg-a", Commit: "abc123"}
	envs := build.CommonEnv(req, "go")
	got := map[string]string{}
	for _, e := range envs {
		got[e.Key] = e.Value
	}
	for k, want := range map[string]string{
		"CI":              "true",
		"DTK_RUN_ID":      "run-1",
		"DTK_CONFIG_NAME": "cfg-a",
		"DTK_COMMIT":      "abc123",
		"DTK_BUILD_TYPE":  "go",
		"DTK_STAGE":       "build",
	} {
		if got[k] != want {
			t.Fatalf("环境变量 %s=%q 期望 %q（全部: %v）", k, got[k], want, got)
		}
	}

	cfg := &model.DeployConfig{Name: "cfg-a", BuildType: "go", ProjectDir: t.TempDir()}
	r := build.RequestFromConfig(cfg, func(k string) string {
		if k == "build_timeout_mins" {
			return "5"
		}
		if k == "go_path" {
			return `C:\tools\go\bin\go.exe`
		}
		return ""
	}, "run-2", nil, context.Background())
	if r.Timeout != 5*time.Minute {
		t.Fatalf("超时解析=%s 期望 5m", r.Timeout)
	}
	if r.ConfiguredTool != `C:\tools\go\bin\go.exe` {
		t.Fatalf("工具路径未从设置注入: %q", r.ConfiguredTool)
	}
	if r.Stop == nil {
		t.Fatal("Stop 为空时应回填 context.Background")
	}
}
