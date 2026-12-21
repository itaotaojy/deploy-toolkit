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

// ReplyMessage 是机器人回复内容（平台适配器渲染为卡片/文本）。
type ReplyMessage struct {
	Title string
	Text  string
	Tone  string // info | success | error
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
