package remotebot

import (
	"context"
	"net/http"

	"deploy-toolkit-go/internal/model"
)

// IncomingMessage 是平台事件归一化后的入站消息。
type IncomingMessage struct {
	Provider   string // feishu | dingtalk
	ChatID     string
	ChatType   string // p2p | group
	SenderID   string
	SenderName string
	MessageID  string
	EventID    string
	Text       string
	Addressed  bool   // 群聊中是否 @ 了机器人；单聊恒为 true
	ReplyCtx   string // 临时回复凭据（钉钉 sessionWebhook），可为空
}

// ReplyAction 是结果卡片上的快捷操作按钮（当前仅飞书渲染为交互卡片回调按钮）。
// 钉钉暂不支持回调按钮：钉钉普通 markdown 消息无法携带回调按钮，需改用互动卡片模板 +
// Stream 模式卡片回传（/v1.0/card/instances/callback）；本期先不做，适配器会忽略该字段。
type ReplyAction struct {
	Key      string // logs（查看日志）| rebuild（重新打包）
	Label    string
	ConfigID string
	RunID    string
}

// ReplyMessage 是机器人回复内容（平台适配器渲染为卡片/文本）。
type ReplyMessage struct {
	Title   string
	Text    string
	Tone    string // info | success | error
	Actions []ReplyAction
}

// CardActionRequest 是卡片快捷按钮点击后归一化的动作请求（当前仅飞书 long connection 回调产生）。
type CardActionRequest struct {
	BotID     string
	Provider  string
	OpenID    string // 点击按钮的用户 open_id / staffId
	ChatID    string
	MessageID string // 原结果卡片消息 ID，用于回复到同一会话/消息
	Action    string // logs | rebuild
	ConfigID  string
	RunID     string
}

// CardActionResponse 是同步返回给平台卡片回调的轻提示（toast）。
type CardActionResponse struct {
	Toast     string
	ToastType string // success | error | info
}

// CardActionReceiver 由支持卡片按钮回调的平台适配器实现。
// 飞书：在开发者后台「事件与回调」选择「使用长连接接收回调」并订阅 card.action.trigger 后，
// 按钮点击会通过现有 WebSocket 长连接推送过来，无需公网回调地址。
// 钉钉：本期不实现（见 ReplyAction 注释），DingTalkProvider 不实现本接口。
type CardActionReceiver interface {
	SetCardActionHandler(handler func(CardActionRequest) CardActionResponse)
}

// Provider 封装单个 IM 平台的长连接收发能力。
type Provider interface {
	// Start 建立长连接并在后台运行；连接状态通过 onStatus 回调（connecting/connected/error）。
	Start(ctx context.Context, onMessage func(IncomingMessage), onStatus func(status, errMsg string)) error
	// Stop 断开长连接并释放资源。
	Stop()
	// SendReply 向来源会话发送回复；to.ReplyCtx 可用于平台临时回复地址。
	SendReply(ctx context.Context, to IncomingMessage, msg ReplyMessage) error
	// TestConnection 校验凭据与网络可用性（不发起流水线）。
	TestConnection(ctx context.Context) error
}

// ProviderOptions 由 Manager 注入给适配器，便于测试替换 HTTP 客户端与基地址。
type ProviderOptions struct {
	HTTPClient         *http.Client
	FeishuBaseURL      string
	DingTalkAPIBaseURL string
}

// Factory 根据机器人配置与解密后的凭据构造平台适配器。
type Factory func(bot model.IMBot, secrets map[string]string, opts ProviderOptions) Provider
