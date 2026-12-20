package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"deploy-toolkit-go/internal/model"
)

// TestRateLimiterReserve 预约式令牌桶：burst 内可立即发送，超出返回补足等待时长。
func TestRateLimiterReserve(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newRateLimiter(20, 20) // 20 条/分钟 = 每 3 秒 1 条
	r.now = func() time.Time { return now }
	for i := 0; i < 20; i++ {
		if wait := r.reserve("ch-1"); wait != 0 {
			t.Fatalf("burst 内第 %d 个令牌不应等待，got %v", i+1, wait)
		}
	}
	// 第 21 个：需要等 1/rate = 3s
	if wait := r.reserve("ch-1"); wait < 2900*time.Millisecond || wait > 3100*time.Millisecond {
		t.Fatalf("超出 burst 后等待时长 = %v，期望约 3s", wait)
	}
	// 第 22 个：预约到下一格 → 约 6s
	if wait := r.reserve("ch-1"); wait < 5900*time.Millisecond || wait > 6100*time.Millisecond {
		t.Fatalf("连续超限等待时长 = %v，期望约 6s", wait)
	}
	// 不同渠道互不影响
	if wait := r.reserve("ch-2"); wait != 0 {
		t.Fatalf("其他渠道不应受 ch-1 限流影响，got %v", wait)
	}
	// 时间前进 1.5 秒：仅补回半个令牌，仍不足以发放下一条（预约在 T0+6s）
	now = now.Add(1500 * time.Millisecond)
	if wait := r.reserve("ch-1"); wait <= 0 {
		t.Fatalf("只前进半个令牌周期不应可立即发送，got %v", wait)
	}
	// 再前进到 T0+12s（累计补回 4 个令牌，抵扣预约欠账后余 1 个）→ 可立即发送
	now = now.Add(10500 * time.Millisecond)
	if wait := r.reserve("ch-1"); wait != 0 {
		t.Fatalf("时间前进后应补回令牌，got %v", wait)
	}
	// 再过 3 秒：补回 1 个令牌 → 又可立即发送
	now = now.Add(3 * time.Second)
	if wait := r.reserve("ch-1"); wait != 0 {
		t.Fatalf("第二次前进后应补回令牌，got %v", wait)
	}
}

// TestDispatcherRateLimitQueue 同渠道并发发送超过突发配额时自动排队（不丢弃、不失败）。
func TestDispatcherRateLimitQueue(t *testing.T) {
	var hits []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, time.Now())
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	addChannel(t, s, "网关", model.NotifyKindWebhook, srv.URL+"/hook", true)
	// 2 条突发、120 条/分钟（每 0.5s 补 1 个）：3 条消息中第 3 条需排队 ≥0.4s
	d.rate = newRateLimiter(120, 2)
	start := time.Now()
	d.Start()
	for i, run := range []string{"r1", "r2", "r3"} {
		if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "c", ConfigName: "cmdb", RunID: run}); n != 1 {
			t.Fatalf("第 %d 个失败事件应入队 1, got %d", i+1, n)
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ := s.ListNotifyLogs(10, "")
		ok := 0
		for _, l := range rows {
			if l.Status == "success" {
				ok++
			}
		}
		if ok == 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	rows, _ := s.ListNotifyLogs(10, "")
	for _, l := range rows {
		if l.Status != "success" || l.Attempts != 1 {
			t.Fatalf("限流排队后应全部成功且不消耗额外尝试次数: %+v", l)
		}
	}
	if len(hits) != 3 {
		t.Fatalf("应发送 3 次，实际 %d", len(hits))
	}
	if elapsed := hits[2].Sub(start); elapsed < 350*time.Millisecond {
		t.Fatalf("第 3 条消息应排队等待约 0.5s，实际仅 %v", elapsed)
	}
}

func TestChannelContentLimit(t *testing.T) {
	cases := []struct {
		kind, format string
		want         int
	}{
		{KindWeCom, "markdown", 4096},
		{KindWeCom, "text", 2048},
		{KindWeCom, "", 2048},
		{KindDingTalk, "markdown", 18000},
		{KindDingTalk, "text", 18000},
		{KindFeishu, "markdown", 20000},
		{KindFeishu, "text", 20000},
		{KindWebhook, "text", 0},
	}
	for _, c := range cases {
		if got := ChannelContentLimit(c.kind, c.format); got != c.want {
			t.Errorf("limit(%s,%s) = %d，期望 %d", c.kind, c.format, got, c.want)
		}
	}
}

func TestTruncateMessage(t *testing.T) {
	// 未超限原样返回
	short := "配置：cmdb\n结果：成功"
	if got := TruncateMessage(KindWeCom, "text", short); got != short {
		t.Errorf("未超限不应截断: %q", got)
	}
	// Webhook 不限长
	long := strings.Repeat("a", 5000)
	if got := TruncateMessage(KindWebhook, "text", long); got != long {
		t.Errorf("Webhook 不应截断，len=%d", len(got))
	}
	// 企业微信 text 2048 字节：中文 3 字节/字 + 多字节边界
	body := "标题头\n" + strings.Repeat("部署失败原因：连接超时", 300)
	got := TruncateMessage(KindWeCom, "text", body)
	if len(got) > 2048 {
		t.Fatalf("截断后长度 %d 超过 2048 字节", len(got))
	}
	if !strings.HasSuffix(got, TruncationSuffix) {
		t.Fatalf("截断后应以提示结尾: %q", got[maxIntTest(0, len(got)-60):])
	}
	if !strings.HasPrefix(got, "标题头\n部署失败原因") {
		t.Fatalf("截断应保留头部: %q", got[:40])
	}
	if !utf8.ValidString(got) {
		t.Fatal("截断结果必须是合法 UTF-8")
	}
	// 企业微信 markdown 4096 字节
	md := "### 标题\n\n" + strings.Repeat("日志行内容", 2000)
	gotMD := TruncateMessage(KindWeCom, "markdown", md)
	if len(gotMD) > 4096 || !strings.HasSuffix(gotMD, TruncationSuffix) || !utf8.ValidString(gotMD) {
		t.Fatalf("markdown 截断异常: len=%d valid=%v", len(gotMD), utf8.ValidString(gotMD))
	}
}

func maxIntTest(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// TestSendChannelTruncatesPayload 发送器对渠道 payload 应用截断，且通知记录正文不受影响（由调用方保存完整正文）。
func TestSendChannelTruncatesPayload(t *testing.T) {
	type payload struct {
		MsgType string `json:"msgtype"`
		Text    struct {
			Content string `json:"content"`
		} `json:"text"`
		Markdown struct {
			Content string `json:"content"`
		} `json:"markdown"`
	}
	capture := func(t *testing.T, ch Channel) payload {
		t.Helper()
		var got payload
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(b, &got); err != nil {
				t.Errorf("解析 payload 失败: %v", err)
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		}))
		defer srv.Close()
		ch.URL = srv.URL + "/send?key=x"
		long := strings.Repeat("很长的部署失败日志数据", 400) // > 2048 字节
		if _, err := SendChannel(t.Context(), ch, "标题", long); err != nil {
			t.Fatalf("SendChannel 失败: %v", err)
		}
		return got
	}

	// 企业微信 text：≤2048 字节且带截断提示
	gotText := capture(t, Channel{Kind: KindWeCom, MsgFormat: "text"})
	if gotText.MsgType != "text" || len(gotText.Text.Content) > 2048 || !strings.HasSuffix(gotText.Text.Content, TruncationSuffix) {
		t.Errorf("企业微信 text 截断异常: type=%s len=%d", gotText.MsgType, len(gotText.Text.Content))
	}
	// 企业微信 markdown：≤4096 字节
	gotMD := capture(t, Channel{Kind: KindWeCom, MsgFormat: "markdown"})
	if gotMD.MsgType != "markdown" || len(gotMD.Markdown.Content) > 4096 || !strings.HasSuffix(gotMD.Markdown.Content, TruncationSuffix) {
		t.Errorf("企业微信 markdown 截断异常: type=%s len=%d", gotMD.MsgType, len(gotMD.Markdown.Content))
	}
}
