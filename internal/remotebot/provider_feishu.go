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

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdispatcher "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"deploy-toolkit-go/internal/model"
)

const defaultFeishuBaseURL = "https://open.feishu.cn"

// FeishuProvider 飞书企业自建应用长连接适配器（im.message.receive_v1）。
type FeishuProvider struct {
	bot      model.IMBot
	secrets  map[string]string
	opts     ProviderOptions
	baseURL  string
	mu       sync.Mutex
	cli      *larkws.Client
	token    string
	tokenExp time.Time
	actionMu sync.Mutex
	onAction func(CardActionRequest) CardActionResponse
}

// NewFeishuProvider 创建飞书适配器。
func NewFeishuProvider(bot model.IMBot, secrets map[string]string, opts ProviderOptions) Provider {
	base := strings.TrimRight(strings.TrimSpace(opts.FeishuBaseURL), "/")
	if base == "" {
		base = defaultFeishuBaseURL
	}
	return &FeishuProvider{bot: bot, secrets: secrets, opts: opts, baseURL: base}
}

func (p *FeishuProvider) httpClient() *http.Client {
	if p.opts.HTTPClient != nil {
		return p.opts.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (p *FeishuProvider) appID() string     { return strings.TrimSpace(p.secrets["app_id"]) }
func (p *FeishuProvider) appSecret() string { return strings.TrimSpace(p.secrets["app_secret"]) }

// SetCardActionHandler 注册卡片按钮回调处理器（card.action.trigger 长连接回调）。
// 需要在飞书开发者后台「事件与回调 → 回调配置」选择「使用长连接接收回调」并订阅 card.action.trigger；
// 否则点击按钮不会被推送到本机（也不需要公网回调地址）。
func (p *FeishuProvider) SetCardActionHandler(handler func(CardActionRequest) CardActionResponse) {
	p.actionMu.Lock()
	p.onAction = handler
	p.actionMu.Unlock()
}

func (p *FeishuProvider) cardActionHandler() func(CardActionRequest) CardActionResponse {
	p.actionMu.Lock()
	defer p.actionMu.Unlock()
	return p.onAction
}

// Start 建立飞书长连接；连接状态通过 onStatus 回调。
func (p *FeishuProvider) Start(ctx context.Context, onMessage func(IncomingMessage), onStatus func(status, errMsg string)) error {
	appID, appSecret := p.appID(), p.appSecret()
	if appID == "" || appSecret == "" {
		return fmt.Errorf("请填写 App ID 和 App Secret")
	}
	dispatcher := larkdispatcher.NewEventDispatcher("", "").OnP2MessageReceiveV1(func(ctx context.Context, ev *larkim.P2MessageReceiveV1) error {
		if msg, ok := NormalizeFeishuEvent(ev); ok && onMessage != nil {
			onMessage(msg)
		}
		return nil
	})
	// 卡片快捷按钮回调：与消息事件共用同一条长连接（无需公网地址）。
	// 钉钉不实现该能力（互动卡片模板 + Stream 回调，本期不做）。
	dispatcher.OnP2CardActionTrigger(func(ctx context.Context, ev *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
		req, ok := NormalizeFeishuCardAction(ev)
		if !ok {
			return &larkcallback.CardActionTriggerResponse{Toast: &larkcallback.Toast{Type: "error", Content: "暂不支持该操作"}}, nil
		}
		req.BotID, req.Provider = p.bot.ID, "feishu"
		var resp CardActionResponse
		if h := p.cardActionHandler(); h != nil {
			resp = h(req)
		}
		ttype := strings.TrimSpace(resp.ToastType)
		if ttype == "" {
			ttype = "info"
		}
		if resp.Toast == "" {
			resp.Toast = "已处理"
		}
		return &larkcallback.CardActionTriggerResponse{Toast: &larkcallback.Toast{Type: ttype, Content: resp.Toast}}, nil
	})
	cli := larkws.NewClient(appID, appSecret,
		larkws.WithEventHandler(dispatcher),
		larkws.WithLogLevel(larkcore.LogLevelError),
		larkws.WithOnReady(func() {
			if onStatus != nil {
				onStatus("connected", "")
			}
		}),
		larkws.WithOnReconnecting(func() {
			if onStatus != nil {
				onStatus("connecting", "")
			}
		}),
		larkws.WithOnReconnected(func() {
			if onStatus != nil {
				onStatus("connected", "")
			}
		}),
		larkws.WithOnError(func(err error) {
			if err != nil && onStatus != nil && ctx.Err() == nil {
				onStatus("error", "飞书长连接异常："+sanitizeErr(err.Error()))
			}
		}),
		larkws.WithOnDisconnected(func() {
			if ctx.Err() == nil && onStatus != nil {
				onStatus("connecting", "")
			}
		}),
	)
	p.mu.Lock()
	p.cli = cli
	p.mu.Unlock()
	go func() {
		if err := cli.Start(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("飞书长连接退出", "bot", p.bot.ID, "err", err)
			if onStatus != nil {
				onStatus("error", "飞书长连接失败："+sanitizeErr(err.Error()))
			}
		}
	}()
	return nil
}

// Stop 关闭飞书长连接。
func (p *FeishuProvider) Stop() {
	p.mu.Lock()
	cli := p.cli
	p.cli = nil
	p.mu.Unlock()
	if cli != nil {
		cli.Close()
	}
}

// NormalizeFeishuEvent 将飞书 im.message.receive_v1 事件归一化为 IncomingMessage。
func NormalizeFeishuEvent(ev *larkim.P2MessageReceiveV1) (IncomingMessage, bool) {
	if ev == nil || ev.Event == nil || ev.Event.Message == nil {
		return IncomingMessage{}, false
	}
	if ev.Event.Sender != nil && ev.Event.Sender.SenderType != nil {
		st := strings.ToLower(*ev.Event.Sender.SenderType)
		if st != "" && st != "user" {
			return IncomingMessage{}, false
		}
	}
	m := ev.Event.Message
	if m.MessageType == nil || strings.ToLower(*m.MessageType) != "text" {
		return IncomingMessage{}, false
	}
	content := ""
	if m.Content != nil {
		var body struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(*m.Content), &body); err == nil {
			content = body.Text
		} else {
			content = *m.Content
		}
	}
	chatType := "p2p"
	if m.ChatType != nil && strings.ToLower(*m.ChatType) == "group" {
		chatType = "group"
	}
	addressed := chatType == "p2p"
	for _, mention := range m.Mentions {
		if mention == nil {
			continue
		}
		if mention.Key != nil && *mention.Key != "" {
			content = strings.ReplaceAll(content, *mention.Key, "")
		}
		if mention.MentionedType != nil && strings.ToLower(*mention.MentionedType) == "bot" {
			addressed = true
		}
	}
	senderID := ""
	if ev.Event.Sender != nil && ev.Event.Sender.SenderId != nil {
		if ev.Event.Sender.SenderId.OpenId != nil {
			senderID = *ev.Event.Sender.SenderId.OpenId
		} else if ev.Event.Sender.SenderId.UserId != nil {
			senderID = *ev.Event.Sender.SenderId.UserId
		} else if ev.Event.Sender.SenderId.UnionId != nil {
			senderID = *ev.Event.Sender.SenderId.UnionId
		}
	}
	msgID := ""
	if m.MessageId != nil {
		msgID = *m.MessageId
	}
	chatID := ""
	if m.ChatId != nil {
		chatID = *m.ChatId
	}
	eventID := ""
	if ev.EventV2Base != nil && ev.EventV2Base.Header != nil {
		eventID = ev.EventV2Base.Header.EventID
	}
	if eventID == "" {
		eventID = msgID
	}
	return IncomingMessage{
		Provider:   "feishu",
		ChatID:     chatID,
		ChatType:   chatType,
		SenderID:   senderID,
		SenderName: senderID,
		MessageID:  msgID,
		EventID:    eventID,
		Text:       strings.TrimSpace(content),
		Addressed:  addressed,
	}, true
}

// NormalizeFeishuCardAction 解析飞书 card.action.trigger 回调为统一的按钮动作请求。
// 按钮 value 约定：{"dtk_action":"logs|rebuild","config_id":"...","run_id":"..."}。
func NormalizeFeishuCardAction(ev *larkcallback.CardActionTriggerEvent) (CardActionRequest, bool) {
	if ev == nil || ev.Event == nil || ev.Event.Action == nil || ev.Event.Operator == nil {
		return CardActionRequest{}, false
	}
	val := ev.Event.Action.Value
	str := func(k string) string {
		if val == nil {
			return ""
		}
		switch v := val[k].(type) {
		case string:
			return strings.TrimSpace(v)
		case fmt.Stringer:
			return strings.TrimSpace(v.String())
		default:
			return ""
		}
	}
	action := strings.ToLower(str("dtk_action"))
	if action != "logs" && action != "rebuild" {
		return CardActionRequest{}, false
	}
	req := CardActionRequest{
		OpenID:   strings.TrimSpace(ev.Event.Operator.OpenID),
		Action:   action,
		ConfigID: str("config_id"),
		RunID:    str("run_id"),
	}
	if ev.Event.Context != nil {
		req.MessageID = strings.TrimSpace(ev.Event.Context.OpenMessageID)
		req.ChatID = strings.TrimSpace(ev.Event.Context.OpenChatID)
	}
	if req.OpenID == "" || req.ConfigID == "" {
		return CardActionRequest{}, false
	}
	return req, true
}

func (p *FeishuProvider) tenantToken(ctx context.Context, force bool) (string, error) {
	p.mu.Lock()
	if !force && p.token != "" && time.Now().Before(p.tokenExp) {
		tok := p.token
		p.mu.Unlock()
		return tok, nil
	}
	p.mu.Unlock()
	payload, _ := json.Marshal(map[string]string{"app_id": p.appID(), "app_secret": p.appSecret()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("请求飞书开放平台失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("飞书返回无法解析（HTTP %d）", resp.StatusCode)
	}
	if resp.StatusCode != 200 || out.Code != 0 || out.TenantAccessToken == "" {
		msg := out.Msg
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return "", fmt.Errorf("飞书凭据校验失败（code=%d）：%s", out.Code, truncate(msg, 200))
	}
	exp := out.Expire
	if exp <= 0 {
		exp = 7200
	}
	p.mu.Lock()
	p.token = out.TenantAccessToken
	p.tokenExp = time.Now().Add(time.Duration(exp-60) * time.Second)
	p.mu.Unlock()
	return out.TenantAccessToken, nil
}

// TestConnection 调用 tenant_access_token 接口校验 App ID / App Secret 是否有效。
func (p *FeishuProvider) TestConnection(ctx context.Context) error {
	_, err := p.tenantToken(ctx, true)
	return err
}

// SendReply 以交互卡片回复来源消息（或会话）。
func (p *FeishuProvider) SendReply(ctx context.Context, to IncomingMessage, msg ReplyMessage) error {
	token, err := p.tenantToken(ctx, false)
	if err != nil {
		return err
	}
	content, err := json.Marshal(feishuCard(msg))
	if err != nil {
		return err
	}
	var endpoint string
	var body map[string]any
	if to.MessageID != "" {
		endpoint = p.baseURL + "/open-apis/im/v1/messages/" + to.MessageID + "/reply"
		body = map[string]any{"msg_type": "interactive", "content": string(content)}
	} else if to.ChatID != "" {
		endpoint = p.baseURL + "/open-apis/im/v1/messages?receive_id_type=chat_id"
		body = map[string]any{"receive_id": to.ChatID, "msg_type": "interactive", "content": string(content)}
	} else {
		return fmt.Errorf("缺少回复目标（chat_id / message_id）")
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("发送飞书消息失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != 200 || out.Code != 0 {
		m := out.Msg
		if m == "" {
			m = strings.TrimSpace(string(raw))
		}
		return fmt.Errorf("发送飞书消息失败（HTTP %d, code=%d）：%s", resp.StatusCode, out.Code, truncate(m, 200))
	}
	return nil
}

func feishuCard(msg ReplyMessage) map[string]any {
	template := "blue"
	switch msg.Tone {
	case "success":
		template = "green"
	case "error":
		template = "red"
	}
	title := strings.TrimSpace(msg.Title)
	if title == "" {
		title = "远程打包机器人"
	}
	elements := []map[string]any{
		{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": msg.Text}},
	}
	// 快捷操作按钮：仅通过飞书开放平台应用发送的卡片支持请求回调交互；
	// 点击后飞书通过长连接推送 card.action.trigger（需在开发者后台选择长连接接收回调并订阅该回调）。
	if len(msg.Actions) > 0 {
		buttons := make([]map[string]any, 0, len(msg.Actions))
		for _, act := range msg.Actions {
			if act.Key == "" || act.Label == "" || act.ConfigID == "" {
				continue
			}
			bt := "default"
			if act.Key == "rebuild" {
				bt = "primary"
			}
			buttons = append(buttons, map[string]any{
				"tag":   "button",
				"type":  bt,
				"text":  map[string]any{"tag": "plain_text", "content": act.Label},
				"value": map[string]any{"dtk_action": act.Key, "config_id": act.ConfigID, "run_id": act.RunID},
			})
		}
		if len(buttons) > 0 {
			elements = append(elements, map[string]any{"tag": "action", "actions": buttons})
		}
	}
	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true, "update_multi": true},
		"header": map[string]any{
			"template": template,
			"title":    map[string]any{"tag": "plain_text", "content": title},
		},
		"elements": elements,
	}
}
