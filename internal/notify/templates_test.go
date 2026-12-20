package notify

import (
	"strings"
	"testing"
	"time"
)

func TestRenderTemplateBuiltinAndCustom(t *testing.T) {
	ev := Event{
		Type: EventRunFailed, ConfigName: "cmdb", Action: "部署", RunID: "b81073a6",
		Trigger: "schedule", Result: "mvn 构建失败", LogTail: []string{"line-1", "line-2"},
		Time: time.Date(2026, 12, 20, 14, 30, 5, 0, time.Local),
	}
	title, body := RenderTemplate("", EventRunFailed, ev)
	if title != "【Deploy Toolkit】cmdb 部署失败" {
		t.Errorf("title = %q", title)
	}
	for _, want := range []string{"配置：cmdb", "动作：部署", "原因：mvn 构建失败", "触发方式：定时任务", "运行 ID：b81073a6", "2026-12-20 14:30:05", "最近日志：\nline-1\nline-2"} {
		if !strings.Contains(body, want) {
			t.Errorf("默认失败模板缺少 %q:\n%s", want, body)
		}
	}

	// 成功默认模板不包含日志段
	title, body = RenderTemplate("default_success", EventRunSuccess, Event{
		Type: EventRunSuccess, ConfigName: "cmdb", RunID: "r2", Result: "ok",
		Time: time.Date(2026, 12, 20, 14, 30, 5, 0, time.Local),
	})
	if title != "【Deploy Toolkit】cmdb 部署成功" || !strings.Contains(body, "结果：成功") || strings.Contains(body, "最近日志") {
		t.Errorf("成功模板异常: title=%q\n%s", title, body)
	}

	// 自定义模板
	_, body = RenderTemplate(CustomTemplatePrefix+"发布完成 {{config}}（{{action}}）{{status}}，日志 {{event}}", EventRunSuccess, ev)
	if body != "发布完成 cmdb（部署）成功，日志 run_success" {
		t.Errorf("自定义模板渲染 = %q", body)
	}

	// 定时跳过 / 超时模板
	_, body = RenderTemplate("", EventScheduleSkipped, Event{Type: EventScheduleSkipped, ConfigName: "cmdb", Cron: "0 0 3 * * *", Result: "上一次尚未结束"})
	if !strings.Contains(body, "0 0 3 * * *") || !strings.Contains(body, "跳过") {
		t.Errorf("跳过模板异常: %s", body)
	}
	_, body = RenderTemplate("", EventScheduleTimeout, Event{Type: EventScheduleTimeout, ConfigName: "cmdb", Cron: "0 0 3 * * *", Result: "超过 30 分钟"})
	if !strings.Contains(body, "超时") {
		t.Errorf("超时模板异常: %s", body)
	}
}

func TestFormatTailTruncates(t *testing.T) {
	var lines []string
	for i := 0; i < 15; i++ {
		lines = append(lines, "line")
	}
	lines = append(lines, strings.Repeat("长", 250))
	out := FormatTail(lines)
	parts := strings.Split(out, "\n")
	if len(parts) != 10 {
		t.Errorf("应只保留最后 10 行, got %d", len(parts))
	}
	if !strings.HasSuffix(parts[len(parts)-1], "…") {
		t.Errorf("超长行应被截断并加省略号: %q", parts[len(parts)-1])
	}
	if FormatTail([]string{"", "  ", "a"}) != "a" {
		t.Errorf("空行应被忽略")
	}
}
