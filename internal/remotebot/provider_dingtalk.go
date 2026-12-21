package remotebot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	dtchatbot "github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	dtclient "github.com/open-dingtalk/dingtalk-stream-sdk-go/client"

	"deploy-toolkit-go/internal/model"
)

const defaultDingTalkAPIBaseURL = "https://api.dingtalk.com"

// DingTalkProvider 钉钉企业内部机器人 Stream 模式适配器。
// 仅实现消息收发；卡片回调快捷按钮本期不支持（原因见 SendReply 注释），未实现 CardActionReceiver。
type DingTalkProvider struct {
	bot     model.IMBot
	secrets map[string]string
	opts    ProviderOptions
	apiBase string
	mu      sync.Mutex
	cli     *dtclient.StreamClient
	token   string
	tokExp  time.Time
}

// NewDingTalkProvider 创建钉钉适配器。
func NewDingTalkProvider(bot model.IMBot, secrets map[string]string, opts ProviderOptions) Provider {
	base := strings.TrimRight(strings.TrimSpace(opts.DingTalkAPIBaseURL), "/")
	if base == "" {
		base = defaultDingTalkAPIBaseURL
	}
	return &DingTalkProvider{bot: bot, secrets: secrets, opts: opts, apiBase: base}
}

func (p *DingTalkProvider) httpClient() *http.Client {
	if p.opts.HTTPClient != nil {
		return p.opts.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (p *DingTalkProvider) clientID() string { return strings.TrimSpace(p.secrets["client_id"]) }
func (p *DingTalkProvider) clientSecret() string {
	return strings.TrimSpace(p.secrets["client_secret"])
}
func (p *DingTalkProvider) robotCode() string {
	if v := strings.TrimSpace(p.secrets["robot_code"]); v != "" {
		return v
	}
	return p.clientID()
}

// Start 建立钉钉 Stream 长连接：先校验凭据，再注册机器人回调。
func (p *DingTalkProvider) Start(ctx context.Context, onMessage func(IncomingMessage), onStatus func(status, errMsg string)) error {
	clientID, clientSecret := p.clientID(), p.clientSecret()
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("请填写 Client ID 和 Client Secret")
	}
	cli := dtclient.NewStreamClient(
		dtclient.WithAppCredential(dtclient.NewAppCredentialConfig(clientID, clientSecret)),
		dtclient.WithAutoReconnect(true),
	)
	cli.RegisterChatBotCallbackRouter(func(cbCtx context.Context, data *dtchatbot.BotCallbackDataModel) ([]byte, error) {
		if msg, ok := NormalizeDingTalkCallback(data); ok && onMessage != nil {
			onMessage(msg)
		}
		return []byte(""), nil
	})
	p.mu.Lock()
	p.cli = cli
	p.mu.Unlock()
	go func() {
		if onStatus != nil {
			onStatus("connecting", "")
		}
		if err := p.TestConnection(ctx); err != nil {
			if ctx.Err() == nil {
				slog.Warn("钉钉凭据校验失败", "bot", p.bot.ID, "err", err)
				if onStatus != nil {
					onStatus("error", "钉钉凭据校验失败："+sanitizeErr(err.Error()))
				}
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		if onStatus != nil {
			onStatus("connected", "")
		}
		if err := cli.Start(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("钉钉 Stream 连接退出", "bot", p.bot.ID, "err", err)
			if onStatus != nil {
				onStatus("error", "钉钉 Stream 连接失败："+sanitizeErr(err.Error()))
			}
		}
	}()
	return nil
}

// Stop 关闭钉钉 Stream 连接。
func (p *DingTalkProvider) Stop() {
	p.mu.Lock()
	cli := p.cli
	p.cli = nil
	p.mu.Unlock()
	if cli != nil {
		cli.Close()
	}
}

// NormalizeDingTalkCallback 将钉钉机器人回调归一化为 IncomingMessage。
func NormalizeDingTalkCallback(data *dtchatbot.BotCallbackDataModel) (IncomingMessage, bool) {
	if data == nil {
		return IncomingMessage{}, false
	}
	if data.Msgtype != "" && strings.ToLower(data.Msgtype) != "text" {
		return IncomingMessage{}, false
	}
	if data.SenderId != "" && data.ChatbotUserId != "" && data.SenderId == data.ChatbotUserId {
		return IncomingMessage{}, false
	}
	chatType := "group"
	if strings.TrimSpace(data.ConversationType) == "1" {
		chatType = "p2p"
	}
	addressed := chatType == "p2p" || data.IsInAtList
	senderID := strings.TrimSpace(data.SenderStaffId)
	if senderID == "" {
		senderID = strings.TrimSpace(data.SenderId)
	}
	senderName := strings.TrimSpace(data.SenderNick)
	if senderName == "" {
		senderName = senderID
	}
	chatID := strings.TrimSpace(data.ConversationId)
	if chatID == "" {
		chatID = senderID
	}
	msgID := strings.TrimSpace(data.MsgId)
	return IncomingMessage{
		Provider:   "dingtalk",
		ChatID:     chatID,
		ChatType:   chatType,
		SenderID:   senderID,
		SenderName: senderName,
		MessageID:  msgID,
		EventID:    msgID,
		Text:       strings.TrimSpace(data.Text.Content),
		Addressed:  addressed,
		ReplyCtx:   strings.TrimSpace(data.SessionWebhook),
	}, true
}

func (p *DingTalkProvider) accessToken(ctx context.Context, force bool) (string, error) {
	p.mu.Lock()
	if !force && p.token != "" && time.Now().Before(p.tokExp) {
		tok := p.token
		p.mu.Unlock()
		return tok, nil
	}
	p.mu.Unlock()
	payload, _ := json.Marshal(map[string]string{"appKey": p.clientID(), "appSecret": p.clientSecret()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.apiBase+"/v1.0/oauth2/accessToken", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("请求钉钉开放平台失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int    `json:"expireIn"`
		Code        string `json:"code"`
		Message     string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != 200 || out.AccessToken == "" {
		m := out.Message
		if m == "" {
			m = strings.TrimSpace(string(raw))
		}
		return "", fmt.Errorf("钉钉凭据校验失败（HTTP %d）：%s", resp.StatusCode, truncate(m, 200))
	}
	exp := out.ExpireIn
	if exp <= 0 {
		exp = 7200
	}
	p.mu.Lock()
	p.token = out.AccessToken
	p.tokExp = time.Now().Add(time.Duration(exp-60) * time.Second)
	p.mu.Unlock()
	return out.AccessToken, nil
}

// TestConnection 通过获取企业内部应用 accessToken 校验 Client ID / Client Secret。
func (p *DingTalkProvider) TestConnection(ctx context.Context) error {
	_, err := p.accessToken(ctx, true)
	return err
}

// SendReply 优先使用 sessionWebhook 回复；失效时降级为开放平台机器人消息接口。
//
// 注意：钉钉暂不支持结果卡片上的回调快捷按钮（ReplyMessage.Actions 会被忽略）：
// 钉钉普通 markdown / ActionCard(URL 跳转) 消息无法携带回传交互按钮，要实现需要改用
// 「互动卡片」：在钉钉卡片平台创建并发布卡片模板、按钮事件设为「回传请求」、
// 回调方式选 Stream（callbackType=STREAM），并在本适配器的 StreamClient 上注册
// /v1.0/card/instances/callback 回调后响应点击。本期先只做飞书长连接卡片回调，钉钉保持
// 文字指令（日志 <配置> / 重新打包 <配置>）作为替代，后续迭代再补齐。
func (p *DingTalkProvider) SendReply(ctx context.Context, to IncomingMessage, msg ReplyMessage) error {
	if strings.TrimSpace(to.ReplyCtx) != "" {
		if err := p.sendViaWebhook(ctx, to.ReplyCtx, msg); err == nil {
			return nil
		} else {
			slog.Warn("钉钉 sessionWebhook 回复失败，尝试开放平台接口", "err", err)
		}
	}
	return p.sendViaOpenAPI(ctx, to, msg)
}

func (p *DingTalkProvider) sendViaWebhook(ctx context.Context, webhook string, msg ReplyMessage) error {
	title := strings.TrimSpace(msg.Title)
	if title == "" {
		title = "远程打包机器人"
	}
	payload, _ := json.Marshal(map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"title": title,
			"text":  "### " + title + "\n\n" + msg.Text,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &out) == nil && out.ErrCode != 0 {
		return fmt.Errorf("errcode=%d %s", out.ErrCode, out.ErrMsg)
	}
	return nil
}

func (p *DingTalkProvider) sendViaOpenAPI(ctx context.Context, to IncomingMessage, msg ReplyMessage) error {
	token, err := p.accessToken(ctx, false)
	if err != nil {
		return err
	}
	title := strings.TrimSpace(msg.Title)
	if title == "" {
		title = "远程打包机器人"
	}
	msgParam, _ := json.Marshal(map[string]string{"title": title, "text": "### " + title + "\n\n" + msg.Text})
	var endpoint string
	var body map[string]any
	if to.ChatType == "group" && to.ChatID != "" {
		endpoint = p.apiBase + "/v1.0/robot/groupMessages/send"
		body = map[string]any{
			"robotCode":          p.robotCode(),
			"openConversationId": to.ChatID,
			"msgKey":             "sampleMarkdown",
			"msgParam":           string(msgParam),
		}
	} else if to.SenderID != "" {
		endpoint = p.apiBase + "/v1.0/robot/oToMessages/batchSend"
		body = map[string]any{
			"robotCode": p.robotCode(),
			"userIds":   []string{to.SenderID},
			"msgKey":    "sampleMarkdown",
			"msgParam":  string(msgParam),
		}
	} else {
		return fmt.Errorf("缺少回复目标（会话回复地址与用户 ID 均为空）")
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("发送钉钉消息失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return fmt.Errorf("发送钉钉消息失败（HTTP %d）：%s", resp.StatusCode, truncate(strings.TrimSpace(string(raw)), 200))
	}
	return nil
}
