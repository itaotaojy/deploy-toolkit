package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSelectedAppLogText 选区片段按 rune 偏移切分并保留中文，多行用换行拼接。
func TestSelectedAppLogText(t *testing.T) {
	parts := []ui.SelectedText{
		{ID: 1, Text: "中文abc", Start: 0, End: 2},
		{ID: 2, Text: "第二行日志", Start: 1, End: 5},
	}
	if got, want := selectedAppLogText(parts), "中文\n二行日志"; got != want {
		t.Fatalf("selectedAppLogText = %q，期望 %q", got, want)
	}
	if got := selectedAppLogText(nil); got != "" {
		t.Fatalf("空选区 = %q，期望空字符串", got)
	}
	// 越界偏移应安全裁剪
	parts = []ui.SelectedText{{ID: 3, Text: "短", Start: -3, End: 99}}
	if got := selectedAppLogText(parts); got != "短" {
		t.Fatalf("越界选区 = %q，期望 短", got)
	}
}

// TestAppLogMouseSelectAutoCopy 日志预览区支持鼠标拖选，选中后自动写入剪贴板并显示已复制提示。
func TestAppLogMouseSelectAutoCopy(t *testing.T) {
	app := newInteractionApp(t)
	logDir := filepath.Join(app.be.Deps.DataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logBody := "2026/12/22 10:00:00 INFO first log line\n2026/12/22 10:00:01 INFO second log line\n"
	if err := os.WriteFile(filepath.Join(logDir, "dtk.log"), []byte(logBody), 0o600); err != nil {
		t.Fatal(err)
	}
	app.appLogLoaded = false
	app.navTab = 3
	app.settingsTab = 4

	tt := ui.NewTester(app.view, 1360, 1800)
	tt.Frame()

	r1, ok := tt.Find("2026/12/22 10:00:00 INFO first log line")
	if !ok {
		t.Fatalf("未找到第一行日志文本：%v", tt.Texts())
	}
	r2, ok := tt.Find("2026/12/22 10:00:01 INFO second log line")
	if !ok {
		t.Fatalf("未找到第二行日志文本：%v", tt.Texts())
	}

	// 从第一行行首拖到第二行行首：应选中第一行及换行
	tt.Press(r1.X+1, r1.Y+r1.H/2)
	tt.Move(r2.X+1, r2.Y+r2.H/2)
	tt.Release(r2.X+1, r2.Y+r2.H/2)
	tt.Frame()

	got := tt.Clipboard()
	if got != "2026/12/22 10:00:00 INFO first log line\n" {
		t.Fatalf("自动复制内容 = %q，期望第一行日志加换行", got)
	}
	if !tt.HasText("已自动复制 40 个字符到剪贴板") || !tt.HasText("已复制") {
		t.Fatalf("缺少自动复制提示：%v", tt.Texts())
	}

	// 在日志区内重新点击/拖选同一段应再次自动复制
	r1, _ = tt.Find("2026/12/22 10:00:00 INFO first log line")
	tt.ClickAt(r1.X+4, r1.Y+r1.H/2)
	tt.Frame()
	tt.SetClipboard("")
	r2, _ = tt.Find("2026/12/22 10:00:01 INFO second log line")
	tt.Press(r1.X+1, r1.Y+r1.H/2)
	tt.Move(r2.X+1, r2.Y+r2.H/2)
	tt.Release(r2.X+1, r2.Y+r2.H/2)
	tt.Frame()
	if !strings.HasPrefix(tt.Clipboard(), "2026/12/22 10:00:00 INFO first log line") {
		t.Fatalf("第二次拖选未重新复制：%q", tt.Clipboard())
	}

	// Ctrl+C 仍可手动复制当前选区
	tt.SetClipboard("")
	tt.Key(ui.Cmd, ui.KeyC)
	if !strings.HasPrefix(tt.Clipboard(), "2026/12/22 10:00:00 INFO first log line") {
		t.Fatalf("Ctrl+C 复制 = %q", tt.Clipboard())
	}
}
