package ui

import (
	"testing"

	"deploy-toolkit-go/internal/events"
)

// 工具链检测结果：成功后保留并持久化；解析到路径时只自动填充空输入框，不覆盖已填写的路径。
func TestToolchainProbePersistAndAutoFill(t *testing.T) {
	app := newInteractionApp(t)
	app.setGoPath = ""
	app.setMavenPath = "D:/custom/mvn.cmd"

	// Go 为空：检测成功后自动填入解析到的 go.exe；结果被持久化。
	app.apply(events.ToolchainProbeResult{Kind: "go", OK: true, Message: "go version go1.27", Resolved: "D:\\code_de\\go\\bin\\go.exe"})
	// Maven 已有自定义路径：不应被覆盖。
	app.apply(events.ToolchainProbeResult{Kind: "maven", OK: true, Message: "mvnd 1.0.3", Resolved: "D:\\tools\\mvn.cmd"})
	app.drain()

	if app.setGoPath != "D:\\code_de\\go\\bin\\go.exe" {
		t.Fatalf("setGoPath=%q, want auto-filled go.exe", app.setGoPath)
	}
	if app.setMavenPath != "D:/custom/mvn.cmd" {
		t.Fatalf("setMavenPath=%q, existing value should not be overwritten", app.setMavenPath)
	}
	if got := app.toolProbe["go"]; got != "✓ go version go1.27" {
		t.Fatalf("toolProbe[go]=%q", got)
	}
	raw, err := app.store.GetSetting(toolProbeSettingKey)
	if err != nil || raw == "" {
		t.Fatalf("toolProbeSettingKey not persisted: raw=%q err=%v", raw, err)
	}

	// 模拟重启：新 App 加载设置后应恢复上次检测结果。
	app.toolProbe = nil
	app.loadSettingsForm()
	if got := app.toolProbe["go"]; got != "✓ go version go1.27" {
		t.Fatalf("restored toolProbe[go]=%q", got)
	}
	if got := app.toolProbe["maven"]; got != "✓ mvnd 1.0.3" {
		t.Fatalf("restored toolProbe[maven]=%q", got)
	}

	// 失败结果也保留并持久化，但不会自动填充。
	app.setGradlePath = ""
	app.apply(events.ToolchainProbeResult{Kind: "gradle", OK: false, Message: "未找到 Gradle"})
	app.drain()
	if app.setGradlePath != "" {
		t.Fatalf("failed probe should not auto-fill, got %q", app.setGradlePath)
	}
	if got := app.toolProbe["gradle"]; got != "✗ 未找到 Gradle" {
		t.Fatalf("toolProbe[gradle]=%q", got)
	}
}