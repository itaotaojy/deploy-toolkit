package notify

// ChannelAction 通知消息卡片上的交互按钮（目前用于飞书 / 钉钉运行结果卡片）。
// URL 为一次性动作链接：包含 action / run_id / expires / token，点击后由本机入站回调服务执行白名单动作。
type ChannelAction struct {
	Label string
	URL   string
}

// ActionRequest 构造按钮链接所需的上下文。
type ActionRequest struct {
	ChannelID     string
	ChannelKind   string
	ChannelSecret string
	ConfigID      string
	RunID         string
	Event         string
}

// ActionBuilder 由后端注入：当入站回调已启用且配置了公网地址/密钥时，返回该运行可用的卡片按钮。
type ActionBuilder func(req ActionRequest) []ChannelAction

// NotifyReceipt 一次发送尝试的回执信息（写入通知记录）。
type NotifyReceipt struct {
	HTTPStatus      int
	ResponseSummary string
	DurationMS      int64
}
