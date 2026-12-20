package plugin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func manifestYAML(t *testing.T, m *Manifest) string {
	t.Helper()
	b, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const testPluginMain = `package main

import (
	"bufio"
	"encoding/json"
	"os"
)

func main() {
	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var inputs map[string]any
	for sc.Scan() {
		var msg map[string]any
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		id := msg["id"]
		method, _ := msg["method"].(string)
		switch method {
		case "initialize":
			if p, ok := msg["params"].(map[string]any); ok {
				inputs, _ = p["inputs"].(map[string]any)
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "run":
			text, _ := inputs["message"].(string)
			mode, _ := inputs["mode"].(string)
			switch mode {
			case "badjson":
				_, _ = os.Stdout.WriteString("not-json-line\n")
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"exitCode": 0}})
			case "fail":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"exitCode": 2, "outputs": map[string]any{}}})
			default:
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "log", "params": map[string]any{"level": "info", "text": "echo " + text}})
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"exitCode": 0, "outputs": map[string]any{"echo": text}}})
			}
		case "cancel":
			os.Exit(0)
		}
	}
}
`

// buildTestPluginBinary 编译一个最小 stdio-jsonrpc 插件（用于端到端运行时测试）。
func buildTestPluginBinary(t *testing.T) []byte {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not found in PATH, skipping runtime e2e test")
	}
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(srcPath, []byte(testPluginMain), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module testplugin\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "plugin")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command(goBin, "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build test plugin failed: %v\n%s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func installBuiltPlugin(t *testing.T, exe []byte, inputs *InputSchema) (*Manager, string) {
	t.Helper()
	dataDir := t.TempDir()
	pkgDir := t.TempDir()
	m := testManifest("echo-plugin", "1.0.0")
	m.Inputs = inputs
	m.Outputs = []string{"echo"}
	src := filepath.Join(pkgDir, "src")
	rel := m.EntrypointFor(runtime.GOOS, runtime.GOARCH)
	full := filepath.Join(src, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ManifestFileName), []byte(manifestYAML(t, m)), 0o644); err != nil {
		t.Fatal(err)
	}
	// 放到独立父目录再打包，避免 Pack 把输出文件本身打进包
	archive := filepath.Join(pkgDir, "echo-plugin-1.0.0.tar.gz")
	if _, err := Pack(src, archive); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	mgr, _ := newTestManager(t, dataDir, "", "2.0.0")
	if _, err := mgr.Install(context.Background(), InstallRequest{LocalPath: archive}); err != nil {
		t.Fatalf("Install local: %v", err)
	}
	ws := t.TempDir()
	return mgr, ws
}

func TestRunStepEchoAndRedaction(t *testing.T) {
	exe := buildTestPluginBinary(t)
	inputs := &InputSchema{
		Type: "object",
		Properties: map[string]*Property{
			"message": {Type: "string", Default: "hello"},
			"mode":    {Type: "string", Default: "ok"},
		},
	}
	mgr, ws := installBuiltPlugin(t, exe, inputs)

	var logs []string
	res, err := mgr.RunStep(context.Background(), RunRequest{
		PluginName: "echo-plugin",
		Inputs:     map[string]any{"message": "world"},
		Workspace:  ws,
		Secrets:    map[string]string{"token": "super-secret-token"},
		Log:        func(line string, level int) { logs = append(logs, line) },
	})
	if err != nil {
		t.Fatalf("RunStep: %v (logs=%v)", err, logs)
	}
	if res.ExitCode != 0 || res.Outputs["echo"] != "world" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "echo world") {
		t.Fatalf("expected echoed log line, got %v", logs)
	}

	// 日志脱敏：输入里含 secret 值时，日志行应替换为 ***
	logs = nil
	res, err = mgr.RunStep(context.Background(), RunRequest{
		PluginName: "echo-plugin",
		Inputs:     map[string]any{"message": "use super-secret-token now"},
		Workspace:  ws,
		Secrets:    map[string]string{"token": "super-secret-token"},
		Log:        func(line string, level int) { logs = append(logs, line) },
	})
	if err != nil {
		t.Fatalf("RunStep with secret: %v", err)
	}
	if res.Outputs["echo"] != "use super-secret-token now" {
		t.Fatalf("outputs should stay raw: %+v", res.Outputs)
	}
	joined := strings.Join(logs, "\n")
	if strings.Contains(joined, "super-secret-token") || !strings.Contains(joined, "***") {
		t.Fatalf("log not redacted: %v", logs)
	}
}

func TestRunStepErrors(t *testing.T) {
	exe := buildTestPluginBinary(t)
	inputs := &InputSchema{
		Type: "object",
		Properties: map[string]*Property{
			"message": {Type: "string", Default: "hello"},
			"mode":    {Type: "string", Default: "ok"},
		},
	}
	mgr, ws := installBuiltPlugin(t, exe, inputs)

	// 插件返回非零 exitCode
	if _, err := mgr.RunStep(context.Background(), RunRequest{PluginName: "echo-plugin", Inputs: map[string]any{"mode": "fail"}, Workspace: ws}); err == nil || !strings.Contains(err.Error(), "exitCode=2") {
		t.Fatalf("expected exitCode error, got %v", err)
	}
	// stdout 非 JSON-RPC → 协议错误
	if _, err := mgr.RunStep(context.Background(), RunRequest{PluginName: "echo-plugin", Inputs: map[string]any{"mode": "badjson"}, Workspace: ws}); err == nil || !strings.Contains(err.Error(), "插件协议错误") {
		t.Fatalf("expected protocol error, got %v", err)
	}
	// 参数校验失败：未知类型值（integer 字段传字符串）
	badSchema := &InputSchema{Type: "object", Properties: map[string]*Property{"n": {Type: "integer"}}, Required: []string{"n"}}
	if _, err := ValidateInputs(badSchema, map[string]any{"n": "x"}); err == nil {
		t.Fatal("expected schema error")
	}
	// 未安装插件
	if _, err := mgr.RunStep(context.Background(), RunRequest{PluginName: "no-such-plugin"}); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("expected not-installed error, got %v", err)
	}
}
