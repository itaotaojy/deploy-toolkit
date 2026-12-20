// templates.go 通知事件、内置消息模板与渲染。
//
// 模板变量（支持内置模板与自定义模板）：
//
//	{{config}}   配置名          {{action}}   动作（部署/上传/重启/打包/定时任务）
//	{{status}}   结果文案        {{result}}   结果详情（失败原因或主机结果汇总）
//	{{trigger}}  触发方式        {{run_id}}   运行 ID
//	{{time}}     时间            {{log_tail}} 最近日志（失败时附最后 10 行）
//	{{cron}}     定时表达式      {{event}}    事件英文标识
package notify

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// 通知事件类型（notify_rules.event）。
const (
	EventRunFailed       = "run_failed"
	EventRunSuccess      = "run_success"
	EventScheduleSkipped = "schedule_skipped"
	EventScheduleTimeout = "schedule_timeout"
	// EventInboundMessage 外部系统经通用入站接口推送的消息（只落通知记录，不参与规则匹配）。
	EventInboundMessage = "inbound.message"
)

// AllEvents 全部事件（顺序即配置详情「通知」页签的展示顺序）。
var AllEvents = []string{EventRunFailed, EventRunSuccess, EventScheduleSkipped, EventScheduleTimeout}

// CustomTemplatePrefix 规则 Template 字段以该前缀开头时表示自定义模板正文。
const CustomTemplatePrefix = "custom:"

// Event 一次待通知的事件上下文。
type Event struct {
	Type       string    // run_failed | run_success | schedule_skipped | schedule_timeout
	ConfigID   string    // 配置 ID
	ConfigName string    // 配置名称
	Action     string    // 动作：部署 / 上传 / 重启 / 打包 / 定时任务
	RunID      string    // 运行 ID
	Trigger    string    // 触发方式：manual / schedule / restart / upload / build ...
	Status     string    // 结果文案：成功 / 失败 / 跳过 / 超时
	Result     string    // 结果详情
	LogTail    []string  // 失败时的最近日志行
	Cron       string    // 定时表达式（定时事件使用）
	Time       time.Time // 事件时间（零值取当前时间）
}

// EventLabel 事件的中文展示名。
func EventLabel(event string) string {
	switch event {
	case EventRunFailed:
		return "任务失败"
	case EventRunSuccess:
		return "任务成功"
	case EventScheduleSkipped:
		return "定时跳过"
	case EventScheduleTimeout:
		return "定时超时"
	case EventInboundMessage:
		return "入站通知"
	default:
		return event
	}
}

// RuleRowLabel 配置详情「通知」页签的规则行标题。
func RuleRowLabel(event string) string {
	switch event {
	case EventRunFailed:
		return "任务失败时通知"
	case EventRunSuccess:
		return "任务成功时通知"
	case EventScheduleSkipped:
		return "定时任务被跳过时通知"
	case EventScheduleTimeout:
		return "定时任务超时时通知"
	default:
		return event
	}
}

// DefaultRuleEnabled 未配置规则时的内置默认：仅「任务失败」发送通知。
func DefaultRuleEnabled(event string) bool { return event == EventRunFailed }

// DefaultTemplateID 事件对应的内置默认模板 ID。
func DefaultTemplateID(event string) string {
	switch event {
	case EventRunSuccess:
		return "default_success"
	case EventScheduleSkipped:
		return "default_skipped"
	case EventScheduleTimeout:
		return "default_timeout"
	default:
		return "default_fail"
	}
}

// TemplateChoice 模板下拉选项。
type TemplateChoice struct {
	ID    string
	Label string
}

// TemplateChoices 某事件可选的模板：内置默认 + 自定义。
func TemplateChoices(event string) []TemplateChoice {
	return []TemplateChoice{
		{ID: DefaultTemplateID(event), Label: "默认「" + EventLabel(event) + "」模板"},
		{ID: CustomTemplatePrefix, Label: "自定义模板…"},
	}
}

// builtinTemplate 内置模板正文。
func builtinTemplate(id string) string {
	switch id {
	case "default_success":
		return "配置：{{config}}\n动作：{{action}}\n结果：{{status}}\n详情：{{result}}\n触发方式：{{trigger}}\n运行 ID：{{run_id}}\n时间：{{time}}"
	case "default_skipped":
		return "配置：{{config}}\n定时任务「{{cron}}」本次被跳过：{{result}}\n时间：{{time}}"
	case "default_timeout":
		return "配置：{{config}}\n定时任务「{{cron}}」执行超时：{{result}}\n运行 ID：{{run_id}}\n时间：{{time}}"
	default: // default_fail
		return "配置：{{config}}\n动作：{{action}}\n结果：{{status}}\n原因：{{result}}\n触发方式：{{trigger}}\n运行 ID：{{run_id}}\n时间：{{time}}\n\n最近日志：\n{{log_tail}}"
	}
}

func statusWordForEvent(event string) string {
	switch event {
	case EventRunSuccess:
		return "成功"
	case EventRunFailed:
		return "失败"
	case EventScheduleSkipped:
		return "跳过"
	case EventScheduleTimeout:
		return "超时"
	default:
		return ""
	}
}

func triggerLabel(trigger string) string {
	switch trigger {
	case "":
		return "手动触发"
	case "manual":
		return "手动触发"
	case "schedule":
		return "定时任务"
	case "restart":
		return "仅重启"
	case "upload":
		return "仅上传"
	case "build":
		return "仅打包"
	case "webhook":
		return "Webhook 触发"
	case "api":
		return "API 触发"
	case "im_callback":
		return "IM 回调触发"
	default:
		return trigger
	}
}

// FormatTail 把日志行整理为最多 10 行、每行最多 200 字的文本。
func FormatTail(lines []string) string {
	cleaned := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimRight(l, " \t\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if utf8.RuneCountInString(l) > 200 {
			l = string([]rune(l)[:200]) + "…"
		}
		cleaned = append(cleaned, l)
	}
	if len(cleaned) > 10 {
		cleaned = cleaned[len(cleaned)-10:]
	}
	return strings.Join(cleaned, "\n")
}

// RenderTemplate 按规则模板（空 / 内置 ID / custom:正文）渲染通知标题与正文。
func RenderTemplate(ruleTemplate, event string, ev Event) (title, body string) {
	tpl := strings.TrimSpace(ruleTemplate)
	customText := ""
	if strings.HasPrefix(tpl, CustomTemplatePrefix) {
		customText = strings.TrimPrefix(tpl, CustomTemplatePrefix)
	} else if tpl == "" {
		tpl = DefaultTemplateID(event)
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	action := strings.TrimSpace(ev.Action)
	if action == "" {
		if strings.HasPrefix(event, "schedule_") {
			action = "定时任务"
		} else {
			action = "部署"
		}
	}
	status := ev.Status
	if strings.TrimSpace(status) == "" {
		status = statusWordForEvent(event)
	}
	result := strings.TrimSpace(ev.Result)
	if result == "" {
		result = "-"
	}
	tail := FormatTail(ev.LogTail)
	if tail == "" {
		tail = "（无日志）"
	}
	replacer := strings.NewReplacer(
		"{{config}}", ev.ConfigName,
		"{{action}}", action,
		"{{status}}", status,
		"{{result}}", result,
		"{{trigger}}", triggerLabel(ev.Trigger),
		"{{run_id}}", ev.RunID,
		"{{time}}", ev.Time.Format("2006-01-02 15:04:05"),
		"{{log_tail}}", tail,
		"{{cron}}", ev.Cron,
		"{{event}}", event,
	)
	title = fmt.Sprintf("【Deploy Toolkit】%s %s%s", ev.ConfigName, action, status)
	if customText != "" {
		body = strings.TrimSpace(replacer.Replace(customText))
	} else {
		body = replacer.Replace(builtinTemplate(tpl))
	}
	if body == "" {
		body = title
	}
	return title, body
}
