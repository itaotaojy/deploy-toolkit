package model

import "strings"

// 通知渠道类型常量（notify_channels.kind）。
const (
	NotifyKindDingTalk = "dingtalk"
	NotifyKindWeCom    = "wecom"
	NotifyKindFeishu   = "feishu"
	NotifyKindWebhook  = "webhook"
	// NotifyKindPluginPrefix 插件渠道前缀：plugin:<name>，由已安装的 kind=notifier 插件发送。
	NotifyKindPluginPrefix = "plugin:"
)

// NotifyKindPluginName 返回 plugin:<name> 的插件名（非插件渠道返回空串）。
func NotifyKindPluginName(kind string) string {
	if !strings.HasPrefix(kind, NotifyKindPluginPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(kind, NotifyKindPluginPrefix))
}

// NotifyChannel 通知渠道（列表展示用的脱敏视图；URL / 加签密钥明文只保存在加密列中）。
type NotifyChannel struct {
	ID        string
	Name      string
	Kind      string // dingtalk | wecom | feishu | webhook
	URLMask   string // 脱敏后的地址，如 https://oapi.dingtalk.com/robot/send?access_token=****
	MsgFormat string // text | markdown
	AtAll     bool   // 消息中是否 @所有人
	HasSecret bool   // 是否配置了加签密钥
	Enabled   bool
	CreatedAt string
	UpdatedAt string
}

// NotifyRule 配置级通知规则（notify_rules）。
// Event：run_failed | run_success | schedule_skipped | schedule_timeout。
// ChannelIDs 为空表示「全部已启用渠道」。
type NotifyRule struct {
	ID         string
	ConfigID   string // 空字符串表示全局默认规则
	Event      string
	Enabled    bool
	ChannelIDs []string
	Template   string
}

// NotifyLog 渠道发送记录（notify_logs）。
// Status：pending（排队中）| retrying（重试中）| deferred（静默时段暂缓，到期后合并发送）| success | failed。
type NotifyLog struct {
	ID              string
	ChannelID       string
	ChannelName     string
	ConfigID        string
	RunID           string
	Event           string
	Title           string
	Body            string
	Status          string
	Attempts        int
	LastError       string
	NotBefore       string // deferred 记录的最早发送时间（本地时间 "2006-01-02 15:04:05"，空=立即可发）
	HTTPStatus      int    // 最近一次发送尝试的 HTTP 状态码（网络错误为 0）
	ResponseSummary string // 脱敏截断后的平台响应摘要（≤512 字节）
	DurationMS      int64  // 最近一次发送尝试的 HTTP 耗时（毫秒）
	CreatedAt       string
	UpdatedAt       string
}

// NotifyKindLabel 渠道类型的中文展示名。
func NotifyKindLabel(kind string) string {
	switch kind {
	case NotifyKindDingTalk:
		return "钉钉机器人"
	case NotifyKindWeCom:
		return "企业微信机器人"
	case NotifyKindFeishu:
		return "飞书机器人"
	default:
		if name := NotifyKindPluginName(kind); name != "" {
			return "插件：" + name
		}
		return "自定义 Webhook"
	}
}
