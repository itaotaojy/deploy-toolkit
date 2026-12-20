package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/winservice"
)

func TestMainUsageAndExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Main(nil, &out, &errb); code != 2 {
		t.Errorf("无参数退出码 = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "用法") {
		t.Errorf("无参数应打印用法，实际: %q", errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := Main([]string{"help"}, &out, &errb); code != 0 {
		t.Errorf("help 退出码 = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "service install") {
		t.Errorf("help 输出缺少命令说明: %q", out.String())
	}

	out.Reset()
	errb.Reset()
	if code := Main([]string{"nope"}, &out, &errb); code != 2 {
		t.Errorf("未知命令退出码 = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "未知命令") {
		t.Errorf("未知命令应提示，实际: %q", errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := Main([]string{"service"}, &out, &errb); code != 2 {
		t.Errorf("service 无子命令退出码 = %d, want 2", code)
	}

	out.Reset()
	errb.Reset()
	if code := Main([]string{"service", "unknown-sub"}, &out, &errb); code != 2 {
		t.Errorf("service 未知子命令退出码 = %d, want 2", code)
	}
}

func TestServiceStatusJSON(t *testing.T) {
	if !winservice.Supported() {
		t.Skip("仅 Windows 支持服务状态查询")
	}
	var out, errb bytes.Buffer
	code := Main([]string{"service", "status", "--json"}, &out, &errb)
	if code != 0 {
		t.Fatalf("service status --json 退出码 = %d, stderr=%q", code, errb.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("输出不是合法 JSON: %v\n%s", err, out.String())
	}
	if payload["service"] != winservice.ServiceName {
		t.Errorf("service 字段 = %v, want %s", payload["service"], winservice.ServiceName)
	}
	if s, _ := payload["state"].(string); s == "" {
		t.Errorf("state 字段缺失或为空: %v", payload["state"])
	}
	for _, key := range []string{"start_type", "account", "pid", "version", "data_dir", "ready", "started_at"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("JSON 缺少字段 %q: %s", key, out.String())
		}
	}
}

func TestServiceStatusText(t *testing.T) {
	if !winservice.Supported() {
		t.Skip("仅 Windows 支持服务状态查询")
	}
	var out, errb bytes.Buffer
	code := Main([]string{"service", "status"}, &out, &errb)
	if code != 0 {
		t.Fatalf("service status 退出码 = %d, stderr=%q", code, errb.String())
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Error("service status 应输出可读文本")
	}
}

func TestServiceLogsOnEmptyDataDir(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	code := Main([]string{"service", "logs", "--tail", "5", "--data-dir", dir}, &out, &errb)
	// 空目录没有日志文件：允许返回 0（提示暂无日志）或 1（文件不存在），但必须给出可读输出且不 panic
	if code != 0 && code != 1 {
		t.Fatalf("service logs 退出码异常: %d, stderr=%q", code, errb.String())
	}
	if out.Len() == 0 && errb.Len() == 0 {
		t.Error("service logs 在空目录下应输出提示信息")
	}
}
