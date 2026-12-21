// send.go 通知渠道出站发送器：钉钉 / 企业微信 / 飞书机器人（文本与 Markdown，支持加签）
// 以及通用 Webhook（JSON POST，可选 HMAC-SHA256 签名请求头）。
//
// 与 hook.go 的区别：hook.go 是旧版按 URL 域名自动适配的单次发送；本文件按显式渠道类型
// 构造 payload、校验各平台返回的业务码，并返回可读的发送结果。
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 渠道类型（与 model.NotifyKind* 保持一致）。
const (
	KindDingTalk = "dingtalk"
	KindWeCom    = "wecom"
	KindFeishu   = "feishu"
	KindWebhook  = "webhook"
)

// Channel 一条待发送的通知渠道（明文地址与密钥只在内存中使用）。
type Channel struct {
	ID        string
	Name      string
	Kind      string
	URL       string
	Secret    string
	MsgFormat string // text | markdown
	AtAll     bool
	Actions   []ChannelAction // 非空时飞书生成带按钮的交互卡片、钉钉生成 ActionCard
}

// SendResult 发送结果：HTTP 状态码、平台展示名、平台业务码（成功为空）与回执摘要。
type SendResult struct {
	Status          int
	Provider        string // 钉钉 / 企业微信 / 飞书 / Webhook
	BizCode         string
	ResponseSummary string // 脱敏、截断后的平台响应摘要（≤512 字节）
	DurationMS      int64  // HTTP 请求耗时（毫秒）
}

// SendError 发送失败的分类错误：Retryable 表示值得重试（网络错误、HTTP 429 / 5xx）。
type SendError struct {
	Status    int
	BizCode   string
	Retryable bool
	Msg       string
}

func (e *SendError) Error() string { return e.Msg }

// IsRetryable 判断错误是否可重试：仅网络错误与 HTTP 429 / 5xx 可重试；
// 业务码错误（如签名错误、机器人被移除）与配置错误不重试。
func IsRetryable(err error) bool {
	var se *SendError
	if errors.As(err, &se) {
		return se.Retryable
	}
	return false
}

// Provider 渠道类型的展示名。
func (ch Channel) Provider() string {
	switch ch.Kind {
	case KindDingTalk:
		return "钉钉"
	case KindWeCom:
		return "企业微信"
	case KindFeishu:
		return "飞书"
	default:
		return "Webhook"
	}
}

// SendChannel 按渠道配置发送一条消息。ctx 控制超时（调用方一般传 10s 超时）。
func SendChannel(ctx context.Context, ch Channel, title, text string) (SendResult, error) {
	res := SendResult{Provider: ch.Provider()}
	if strings.TrimSpace(ch.URL) == "" {
		return res, &SendError{Msg: "渠道未配置消息地址"}
	}
	endpoint, payload, headers, err := buildRequest(ch, title, text, time.Now())
	if err != nil {
		return res, &SendError{Msg: err.Error()}
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return res, &SendError{Msg: "构造请求失败: " + err.Error()}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 15 * time.Second}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.DurationMS = time.Since(start).Milliseconds()
		return res, &SendError{Retryable: true, Msg: "网络请求失败: " + err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	res.Status = resp.StatusCode
	res.DurationMS = time.Since(start).Milliseconds()
	res.ResponseSummary = SummarizeResponse(raw, ch.Secret)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 120 {
			snippet = snippet[:120] + "…"
		}
		return res, &SendError{
			Status:    resp.StatusCode,
			Retryable: resp.StatusCode == 429 || resp.StatusCode >= 500,
			Msg:       fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet),
		}
	}

	// 解析平台业务码：钉钉/企微 errcode，飞书 code 或 StatusCode；通用 Webhook 仅看 HTTP 状态。
	if ch.Kind == KindDingTalk || ch.Kind == KindWeCom || ch.Kind == KindFeishu {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err == nil {
			if code, msg, ok := extractBizError(ch.Kind, m); ok {
				res.BizCode = code
				text := fmt.Sprintf("业务码 %s: %s", code, msg)
				if msg == "" {
					text = fmt.Sprintf("业务码 %s", code)
				}
				return res, &SendError{Status: resp.StatusCode, BizCode: code, Msg: text}
			}
		}
	}
	return res, nil
}

// extractBizError 从平台响应 JSON 中提取业务错误（ok=false 表示成功）。
func extractBizError(kind string, m map[string]any) (code, msg string, isErr bool) {
	pick := func(keys ...string) (string, bool) {
		for _, k := range keys {
			v, ok := m[k]
			if !ok || v == nil {
				continue
			}
			switch n := v.(type) {
			case float64:
				if n != 0 {
					return strconv.FormatInt(int64(n), 10), true
				}
				return "0", false
			case string:
				if n != "" && n != "0" {
					return n, true
				}
				return "0", false
			}
		}
		return "", false
	}
	switch kind {
	case KindDingTalk, KindWeCom:
		c, bad := pick("errcode", "code")
		message, _ := m["errmsg"].(string)
		if message == "" {
			message, _ = m["msg"].(string)
		}
		return c, message, bad
	case KindFeishu:
		c, bad := pick("code", "StatusCode")
		message, _ := m["msg"].(string)
		if message == "" {
			message, _ = m["StatusMessage"].(string)
		}
		return c, message, bad
	}
	return "", "", false
}

// buildRequest 按渠道类型构造最终 URL、JSON payload 与额外请求头。
func buildRequest(ch Channel, title, text string, now time.Time) (endpoint string, payload map[string]any, headers map[string]string, err error) {
	markdown := strings.EqualFold(ch.MsgFormat, "markdown")
	full := text
	if title != "" {
		if markdown {
			full = "### " + title + "\n\n" + text
		} else {
			full = title + "\n" + text
		}
	}
	// 超长消息按渠道上限截断（保留头部，通知记录中仍保留完整正文）
	full = TruncateMessage(ch.Kind, ch.MsgFormat, full)
	rawURL := strings.TrimSpace(ch.URL)
	if u, e := url.Parse(rawURL); e != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, nil, fmt.Errorf("消息地址必须以 http:// 或 https:// 开头")
	}
	headers = map[string]string{}

	switch ch.Kind {
	case KindDingTalk:
		if ch.Secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			mac := hmac.New(sha256.New, []byte(ch.Secret))
			mac.Write([]byte(ts + "\n" + ch.Secret))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			sep := "?"
			if strings.Contains(rawURL, "?") {
				sep = "&"
			}
			rawURL = rawURL + sep + "timestamp=" + ts + "&sign=" + sign
		}
		payload = map[string]any{}
		if len(ch.Actions) > 0 {
			btns := make([]any, 0, len(ch.Actions))
			for i, a := range ch.Actions {
				if i >= 5 {
					break
				}
				btns = append(btns, map[string]any{"title": truncateRunes(a.Label, 20), "actionURL": a.URL})
			}
			cardTitle := title
			if cardTitle == "" {
				cardTitle = "Deploy Toolkit"
			}
			payload["msgtype"] = "actionCard"
			payload["actionCard"] = map[string]any{
				"title":          truncateRunes(cardTitle, 80),
				"text":           full,
				"btnOrientation": "0",
				"btns":           btns,
			}
			break
		}
		if markdown {
			payload["msgtype"] = "markdown"
			payload["markdown"] = map[string]any{"title": title, "text": full}
		} else {
			payload["msgtype"] = "text"
			payload["text"] = map[string]any{"content": full}
		}
		if ch.AtAll {
			payload["at"] = map[string]any{"isAtAll": true}
		}

	case KindWeCom:
		payload = map[string]any{}
		if markdown {
			payload["msgtype"] = "markdown"
			payload["markdown"] = map[string]any{"content": full}
		} else {
			txt := map[string]any{"content": full}
			if ch.AtAll {
				txt["mentioned_list"] = []string{"@all"}
			}
			payload["msgtype"] = "text"
			payload["text"] = txt
		}

	case KindFeishu:
		// 飞书加签：stringToSign = timestamp + "\n" + secret 作为 HMAC-SHA256 的 key，对空串签名
		signFields := map[string]any{}
		if ch.Secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			mac := hmac.New(sha256.New, []byte(ts+"\n"+ch.Secret))
			signFields["timestamp"] = ts
			signFields["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		if markdown || len(ch.Actions) > 0 {
			content := full
			if ch.AtAll {
				content += "\n<at id=all></at>"
			}
			elements := []any{
				map[string]any{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": content}},
			}
			if len(ch.Actions) > 0 {
				btns := make([]any, 0, len(ch.Actions))
				for i, a := range ch.Actions {
					if i >= 6 {
						break
					}
					btns = append(btns, map[string]any{
						"tag":  "button",
						"text": map[string]any{"tag": "plain_text", "content": truncateRunes(a.Label, 20)},
						"type": "default",
						"url":  a.URL,
					})
				}
				elements = append(elements, map[string]any{"tag": "action", "actions": btns})
			}
			payload = map[string]any{
				"msg_type": "interactive",
				"card": map[string]any{
					"config":   map[string]any{"wide_screen_mode": true},
					"elements": elements,
					"header": map[string]any{
						"title":    map[string]any{"tag": "plain_text", "content": truncateRunes(title, 80)},
						"template": "blue",
					},
				},
			}
		} else {
			content := full
			if ch.AtAll {
				content = `<at user_id="all">所有人</at> ` + content
			}
			payload = map[string]any{
				"msg_type": "text",
				"content":  map[string]any{"text": content},
			}
		}
		for k, v := range signFields {
			payload[k] = v
		}

	default: // 通用 Webhook
		payload = map[string]any{
			"event":      "notify",
			"title":      title,
			"text":       full,
			"content":    full,
			"msg_format": map[bool]string{true: "markdown", false: "text"}[markdown],
			"at_all":     ch.AtAll,
		}
		if ch.Secret != "" {
			// 对去掉签名字段后的 body 计算 HMAC-SHA256：与接收方约定 body 原样参与签名
			// 这里直接对当前 payload 的紧凑 JSON 序列化结果签名，避免字段顺序歧义。
			b, _ := json.Marshal(payload)
			mac := hmac.New(sha256.New, []byte(ch.Secret))
			mac.Write(b)
			ts := strconv.FormatInt(now.Unix(), 10)
			headers["X-DTK-Timestamp"] = ts
			headers["X-DTK-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
	}
	return rawURL, payload, headers, nil
}

// TruncationSuffix 超长消息截断后追加到末尾的提示（保留头部，完整正文见通知记录）。
const TruncationSuffix = "\n…（已截断，完整内容见通知记录）"

// ChannelContentLimit 返回渠道消息正文的字节上限（0 表示不截断）：
// 企业微信 markdown 4096 / text 2048；钉钉 18000；飞书 20000；通用 Webhook 不截断。
func ChannelContentLimit(kind, msgFormat string) int {
	switch kind {
	case KindWeCom:
		if strings.EqualFold(msgFormat, "markdown") {
			return 4096
		}
		return 2048
	case KindDingTalk:
		return 18000
	case KindFeishu:
		return 20000
	default:
		return 0
	}
}

// TruncateMessage 按渠道上限截断完整消息（标题 + 正文），保留开头并在 UTF-8 字符边界截断，
// 末尾追加 TruncationSuffix。未超限或渠道不限长时原样返回。
func TruncateMessage(kind, msgFormat, full string) string {
	limit := ChannelContentLimit(kind, msgFormat)
	if limit <= 0 || len(full) <= limit {
		return full
	}
	cut := limit - len(TruncationSuffix)
	if cut < 0 {
		cut = 0
	}
	// 向前退到 UTF-8 字符边界，避免截断半个汉字
	for cut > 0 && !utf8.RuneStart(full[cut]) {
		cut--
	}
	return strings.TrimRight(full[:cut], "\n ") + TruncationSuffix
}

// truncateRunes 按字符数截断（用于飞书卡片标题等短字段）。
func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}
