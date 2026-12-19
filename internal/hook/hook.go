// Package hook Webhook 通知：部署完成后推送到钉钉 / 企业微信 / 飞书 / 自定义机器人。
// 按回调地址自动适配 payload 格式；发送为阻塞 IO（调用方放后台线程），10 秒超时。
// 对应 Rust 版 src/hook.rs。
package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// BuildBody 按回调地址构造 payload（钉钉/企微同构 text 消息；飞书字段名不同；其余为通用 JSON）。
func BuildBody(url, text string) string {
	var payload any
	switch {
	case contains(url, "oapi.dingtalk.com") || contains(url, "qyapi.weixin.qq.com"):
		payload = map[string]any{"msgtype": "text", "text": map[string]any{"content": text}}
	case contains(url, "open.feishu.cn"):
		payload = map[string]any{"msg_type": "text", "content": map[string]any{"text": text}}
	default:
		payload = map[string]any{"event": "deploy_finished", "text": text}
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// Send 发送通知，返回可读结果描述（如 "HTTP 200"）。
func Send(url, text string) (string, error) {
	body := BuildBody(url, text)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		return "", fmt.Errorf("POST webhook 失败: %s: %w", url, err)
	}
	defer resp.Body.Close()
	return fmt.Sprintf("HTTP %d", resp.StatusCode), nil
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
