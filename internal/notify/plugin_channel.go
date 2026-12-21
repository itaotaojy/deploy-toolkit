// plugin_channel.go plugin:<name> 通知渠道：把消息交给宿主注入的插件发送器（kind=notifier 插件）执行。
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"
)

// PluginNotifyRequest 插件通知发送请求：Inputs 为合并后的插件 inputs（渠道参数 + 消息字段 + secret）。
type PluginNotifyRequest struct {
	Plugin  string
	Inputs  map[string]any
	Title   string
	Text    string
	Secret  string
	Timeout time.Duration
}

// PluginNotifier 插件通知发送器（由 backend 注入，内部解析已安装 notifier 插件并执行 RunStep）。
type PluginNotifier func(ctx context.Context, req PluginNotifyRequest) error

// IsPluginKind 渠道类型是否为 plugin:<name>。
func IsPluginKind(kind string) bool {
	return model.NotifyKindPluginName(kind) != ""
}

// BuildPluginInputs 由渠道参数（JSON 对象或 URL）、密钥与消息构造插件 inputs。
func BuildPluginInputs(ch Channel, title, text string) (map[string]any, error) {
	inputs := map[string]any{}
	raw := strings.TrimSpace(ch.URL)
	if raw != "" {
		if strings.HasPrefix(raw, "{") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(raw), &obj); err != nil || obj == nil {
				if err == nil {
					err = fmt.Errorf("空对象")
				}
				return nil, &SendError{Msg: "插件参数不是合法 JSON 对象：" + err.Error()}
			}
			for k, v := range obj {
				inputs[k] = v
			}
		} else {
			inputs["url"] = raw
		}
	}
	message := text
	if title != "" {
		if message != "" {
			message = title + "\n" + message
		} else {
			message = title
		}
	}
	inputs["title"] = title
	inputs["text"] = text
	inputs["message"] = message
	inputs["format"] = ch.MsgFormat
	if ch.AtAll {
		inputs["at_all"] = true
	} else {
		inputs["at_all"] = false
	}
	if ch.Secret != "" {
		inputs["secret"] = ch.Secret
	}
	return inputs, nil
}

// Send 统一发送入口：普通渠道走 SendChannel；plugin:<name> 渠道走插件发送器 pn。
func Send(ctx context.Context, ch Channel, title, text string, pn PluginNotifier) (SendResult, error) {
	name := model.NotifyKindPluginName(ch.Kind)
	if name == "" {
		return SendChannel(ctx, ch, title, text)
	}
	res := SendResult{Provider: "插件：" + name}
	if pn == nil {
		return res, &SendError{Msg: "未配置插件通知执行器（无法发送插件渠道）"}
	}
	inputs, err := BuildPluginInputs(ch, title, text)
	if err != nil {
		return res, err
	}
	if err := pn(ctx, PluginNotifyRequest{
		Plugin: name,
		Inputs: inputs,
		Title:  title,
		Text:   text,
		Secret: ch.Secret,
	}); err != nil {
		return res, &SendError{Msg: err.Error()}
	}
	res.Status = 200
	return res, nil
}
