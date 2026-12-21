package backend

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"deploy-toolkit-go/internal/inbound"
	"deploy-toolkit-go/internal/notify"
)

// actionLinkTTL 卡片按钮动作链接有效期（一次性 token）。
const actionLinkTTL = 24 * time.Hour

// notifyActionLinks 为运行结果通知构造飞书/钉钉卡片按钮（一次性动作链接）。
// 仅当入站回调已启用且能确定签名密钥时返回按钮；地址优先使用设置 inbound_public_url，
// 留空回退 http://127.0.0.1:<inbound_port>（仅本机浏览器可直接访问，手机端需配置反代公网地址）。
func (b *Backend) notifyActionLinks(req notify.ActionRequest) []notify.ChannelAction {
	if b == nil || b.Deps == nil || b.Deps.Store == nil || strings.TrimSpace(req.RunID) == "" {
		return nil
	}
	enabled, _ := b.Deps.Store.GetSetting(inbound.SettingEnabled)
	if strings.TrimSpace(enabled) != "1" {
		return nil
	}
	pubURL, _ := b.Deps.Store.GetSetting(inbound.SettingPublicURL)
	base := strings.TrimSpace(pubURL)
	if base == "" {
		port, _ := b.Deps.Store.GetSetting(inbound.SettingPort)
		port = strings.TrimSpace(port)
		if port == "" {
			port = inbound.DefaultPort
		}
		base = "http://" + inbound.ListenHost + ":" + port
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil
	}
	secret := strings.TrimSpace(req.ChannelSecret)
	if secret == "" {
		global, _ := b.Deps.Store.GetSetting(inbound.SettingSecret)
		secret = strings.TrimSpace(global)
	}
	if secret == "" {
		return nil
	}
	run, err := b.Deps.Store.GetRun(req.RunID)
	if err != nil || run == nil {
		return nil
	}
	expires := time.Now().Add(actionLinkTTL).Unix()
	link := func(action string) string {
		token := inbound.ActionToken(secret, req.ChannelID, req.RunID, action, expires)
		q := url.Values{}
		q.Set("action", action)
		q.Set("run_id", req.RunID)
		q.Set("expires", strconv.FormatInt(expires, 10))
		q.Set("token", token)
		return strings.TrimRight(base, "/") + "/callbacks/im/" + url.PathEscape(req.ChannelID) + "?" + q.Encode()
	}
	var out []notify.ChannelAction
	if strings.EqualFold(strings.TrimSpace(run.Status), "running") {
		out = append(out, notify.ChannelAction{Label: "取消运行", URL: link(inbound.ActionCancelRun)})
	}
	if strings.TrimSpace(run.ConfigID) != "" {
		out = append(out, notify.ChannelAction{Label: "重新部署", URL: link(inbound.ActionRedeploy)})
	}
	out = append(out, notify.ChannelAction{Label: "查看日志", URL: link(inbound.ActionViewLog)})
	return out
}
