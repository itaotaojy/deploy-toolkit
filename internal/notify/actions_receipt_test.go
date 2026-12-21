package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-toolkit-go/internal/model"
)

func TestSummarizeResponseRedactsAndTruncates(t *testing.T) {
	raw := []byte(`{"errcode":0,"errmsg":"ok","access_token":"ABC123","secret":"topsecret"}`)
	got := SummarizeResponse(raw, "topsecret")
	if strings.Contains(got, "ABC123") || strings.Contains(got, "topsecret") {
		t.Fatalf("敏感值未脱敏: %s", got)
	}
	if !strings.Contains(got, "access_token") || !strings.Contains(got, "***") {
		t.Fatalf("应保留键名并替换值: %s", got)
	}
	long := strings.Repeat("中", 400) // 1200 字节
	sum := SummarizeResponse([]byte(long), "")
	if len(sum) > ResponseSummaryLimit {
		t.Fatalf("摘要超过上限: %d", len(sum))
	}
	if !strings.HasSuffix(sum, "…") {
		t.Fatalf("截断后应以省略号结尾")
	}
}

func TestActionCardsForDingTalkAndFeishu(t *testing.T) {
	actions := []ChannelAction{
		{Label: "重新部署", URL: "https://dtk.example.com/callbacks/im/ch1?action=redeploy&run_id=r1&expires=1&token=aa"},
		{Label: "查看日志", URL: "https://dtk.example.com/callbacks/im/ch1?action=view_log&run_id=r1&expires=1&token=bb"},
	}
	// 钉钉 ActionCard
	_, dtPayload, _, err := buildRequest(Channel{Kind: KindDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=x", MsgFormat: "markdown", Actions: actions}, "部署失败", "正文", time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if dtPayload["msgtype"] != "actionCard" {
		t.Fatalf("钉钉带按钮应使用 actionCard, got %v", dtPayload["msgtype"])
	}
	card, _ := dtPayload["actionCard"].(map[string]any)
	btns, _ := card["btns"].([]any)
	if len(btns) != 2 {
		t.Fatalf("钉钉按钮数 = %d, want 2", len(btns))
	}
	first, _ := btns[0].(map[string]any)
	if first["title"] != "重新部署" || first["actionURL"] != actions[0].URL {
		t.Fatalf("钉钉按钮异常: %+v", first)
	}

	// 飞书 interactive 卡片 + action 按钮
	_, fsPayload, _, err := buildRequest(Channel{Kind: KindFeishu, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/x", MsgFormat: "markdown", Actions: actions}, "部署失败", "正文", time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if fsPayload["msg_type"] != "interactive" {
		t.Fatalf("飞书带按钮应为 interactive, got %v", fsPayload["msg_type"])
	}
	fsCard, _ := fsPayload["card"].(map[string]any)
	elems, _ := fsCard["elements"].([]any)
	if len(elems) != 2 {
		t.Fatalf("飞书卡片元素数 = %d, want 2", len(elems))
	}
	actElem, _ := elems[1].(map[string]any)
	if actElem["tag"] != "action" {
		t.Fatalf("第二段应为 action: %+v", actElem)
	}
	fb, _ := actElem["actions"].([]any)
	if len(fb) != 2 {
		t.Fatalf("飞书按钮数 = %d, want 2", len(fb))
	}
	b0, _ := fb[0].(map[string]any)
	if b0["url"] != actions[0].URL || b0["tag"] != "button" {
		t.Fatalf("飞书按钮异常: %+v", b0)
	}
}

// TestDispatcherReceiptAndActionLink 验证分发器把回执写入通知记录，并把按钮链接放进卡片。
func TestDispatcherReceiptAndActionLink(t *testing.T) {
	var mu sync.Mutex
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(b, &payload)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","access_token":"LEAK"}`))
	}))
	defer srv.Close()
	s, d := newTestDispatcher(t)
	addChannel(t, s, "钉钉群", model.NotifyKindDingTalk, srv.URL+"/ding?access_token=x", true)
	d.SetActionLinkBuilder(func(req ActionRequest) []ChannelAction {
		if req.RunID != "run-9" || req.ChannelKind != KindDingTalk {
			t.Errorf("ActionRequest 异常: %+v", req)
		}
		return []ChannelAction{{Label: "查看日志", URL: "https://dtk.example.com/cb?action=view_log&run_id=run-9&token=zz"}}
	})
	d.Start()
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-1", RunID: "run-9", Result: "boom"}); n != 1 {
		t.Fatalf("入队数 = %d, want 1", n)
	}
	logs, _ := s.ListNotifyLogs(10, "")
	if len(logs) != 1 {
		t.Fatalf("记录数 = %d", len(logs))
	}
	got := waitLog(t, s, logs[0].ID, "success")
	if got.HTTPStatus != 200 || got.DurationMS < 0 {
		t.Fatalf("回执字段异常: %+v", got)
	}
	if !strings.Contains(got.ResponseSummary, "errcode") || strings.Contains(got.ResponseSummary, "LEAK") {
		t.Fatalf("响应摘要异常: %q", got.ResponseSummary)
	}
	mu.Lock()
	defer mu.Unlock()
	if payload["msgtype"] != "actionCard" {
		t.Fatalf("应发送 actionCard: %+v", payload)
	}
	card, _ := payload["actionCard"].(map[string]any)
	btns, _ := card["btns"].([]any)
	if len(btns) != 1 {
		t.Fatalf("按钮数 = %d", len(btns))
	}
	if b, _ := btns[0].(map[string]any); !strings.Contains(b["actionURL"].(string), "token=zz") {
		t.Fatalf("按钮链接异常: %+v", b)
	}
}

func TestSendChannelReceiptOnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`upstream down token=SECRET`))
	}))
	defer srv.Close()
	res, err := SendChannel(context.Background(), Channel{Kind: KindWebhook, URL: srv.URL}, "t", "b")
	if err == nil {
		t.Fatal("502 应返回错误")
	}
	if res.Status != 502 || res.DurationMS < 0 {
		t.Fatalf("错误回执异常: %+v", res)
	}
	if strings.Contains(res.ResponseSummary, "SECRET") {
		t.Fatalf("响应摘要未脱敏: %q", res.ResponseSummary)
	}
}
