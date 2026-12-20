package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

func newTestDispatcher(t *testing.T) (*store.Store, *Dispatcher) {
	t.Helper()
	s, err := store.New(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(s)
	d.retryDelays = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	d.sendTimeout = 2 * time.Second
	t.Cleanup(func() {
		d.Stop()
		_ = s.Close()
	})
	return s, d
}

func addChannel(t *testing.T, s *store.Store, name, kind, rawURL string, enabled bool) string {
	t.Helper()
	ch := &model.NotifyChannel{Name: name, Kind: kind, MsgFormat: "text", Enabled: enabled}
	if err := s.SaveNotifyChannel(ch, rawURL, "", false); err != nil {
		t.Fatal(err)
	}
	return ch.ID
}

func waitLog(t *testing.T, s *store.Store, id string, wantStatus string) model.NotifyLog {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if l, err := s.GetNotifyLog(id); err == nil && l != nil && l.Status == wantStatus {
			return *l
		}
		time.Sleep(15 * time.Millisecond)
	}
	l, _ := s.GetNotifyLog(id)
	t.Fatalf("等待记录 %s 变为 %s 超时，当前 %+v", id, wantStatus, l)
	return model.NotifyLog{}
}

func TestDispatcherDefaultRules(t *testing.T) {
	var mu sync.Mutex
	var hits []string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, r.URL.Path)
		_ = json.Unmarshal(b, &lastBody)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	addChannel(t, s, "钉钉群", model.NotifyKindDingTalk, srv.URL+"/ding?access_token=x", true)
	addChannel(t, s, "停用群", model.NotifyKindWebhook, srv.URL+"/disabled", false)
	d.Start()

	// 无规则时：失败必发（全部已启用渠道），成功不发
	n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "run-1", Trigger: "manual", Result: "mvn 构建失败", LogTail: []string{"[14:00:01] line one"}})
	if n != 1 {
		t.Fatalf("失败事件应入队 1 个渠道, got %d", n)
	}
	// 同一 (run, channel, event) 去重
	if n2 := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "run-1", Result: "x"}); n2 != 0 {
		t.Errorf("重复事件不应再次入队, got %d", n2)
	}
	logs, _ := s.ListNotifyLogs(10, "")
	if len(logs) != 1 {
		t.Fatalf("应有 1 条记录, got %d", len(logs))
	}
	got := waitLog(t, s, logs[0].ID, "success")
	if got.Attempts != 1 || got.RunID != "run-1" || got.Event != EventRunFailed {
		t.Errorf("记录字段异常: %+v", got)
	}
	if !strings.Contains(got.Body, "mvn 构建失败") || !strings.Contains(got.Body, "line one") {
		t.Errorf("失败正文应包含原因与日志摘要: %s", got.Body)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 1 || hits[0] != "/ding" {
		t.Errorf("只应发送到已启用渠道, hits=%v", hits)
	}
	if lastBody == nil || !strings.Contains(lastBody["text"].(map[string]any)["content"].(string), "cmdb 部署失败") {
		t.Errorf("请求正文异常: %v", lastBody)
	}

	// 成功事件默认不通知
	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "run-2"}); n != 0 {
		t.Errorf("成功事件默认不应入队, got %d", n)
	}
}

func TestDispatcherRuleChannelFilterAndDisabled(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	ch1 := addChannel(t, s, "飞书A", model.NotifyKindFeishu, srv.URL+"/a", true)
	ch2 := addChannel(t, s, "飞书B", model.NotifyKindFeishu, srv.URL+"/b", true)
	ch3 := addChannel(t, s, "停用", model.NotifyKindFeishu, srv.URL+"/c", false)
	d.Start()

	// 配置级规则：成功也通知，只发 ch2，自定义模板
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-1", Event: EventRunSuccess, Enabled: true, ChannelIDs: []string{ch2}, Template: CustomTemplatePrefix + "发布成功：{{config}} {{action}} {{result}}"}); err != nil {
		t.Fatal(err)
	}
	// 另一配置：失败通知被显式关闭
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-2", Event: EventRunFailed, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	// 指定渠道中包含已停用渠道 → 应被过滤
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-3", Event: EventRunSuccess, Enabled: true, ChannelIDs: []string{ch1, ch3}, Template: ""}); err != nil {
		t.Fatal(err)
	}

	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-1", ConfigName: "cmdb", Action: "部署", RunID: "r1", Result: "ok"}); n != 1 {
		t.Fatalf("cfg-1 成功应入队 1 个, got %d", n)
	}
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-2", ConfigName: "cmdb", RunID: "r2"}); n != 0 {
		t.Errorf("cfg-2 失败规则被关闭，不应入队, got %d", n)
	}
	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-3", ConfigName: "cmdb", RunID: "r3"}); n != 1 {
		t.Fatalf("cfg-3 应过滤停用渠道后入队 1 个, got %d", n)
	}

	logs, _ := s.ListNotifyLogs(10, "")
	if len(logs) != 2 {
		t.Fatalf("应有 2 条记录, got %d", len(logs))
	}
	for _, l := range logs {
		waitLog(t, s, l.ID, "success")
		if l.ChannelID == ch1 && l.RunID == "r1" {
			t.Errorf("cfg-1 的规则只应发 ch2，却入队了 ch1")
		}
		if l.RunID == "r1" && l.ChannelID == ch2 {
			if l.Title != "【Deploy Toolkit】cmdb 部署成功" || l.Body != "发布成功：cmdb 部署 ok" {
				t.Errorf("自定义模板渲染异常: title=%q body=%q", l.Title, l.Body)
			}
		}
		if l.RunID == "r3" && l.ChannelID != ch1 {
			t.Errorf("cfg-3 只应发已启用的 ch1, got channel %s", l.ChannelID)
		}
		_ = ch3
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		if p == "/c" {
			t.Error("停用渠道不应收到请求")
		}
	}
}

func TestDispatcherRetrySuccessAndBizError(t *testing.T) {
	// 前两次 500，第三次成功
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if calls.Add(1) <= 2 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte("boom"))
			return
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	retryCh := addChannel(t, s, "重试渠道", model.NotifyKindDingTalk, srv.URL, true)
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-retry", Event: EventRunFailed, Enabled: true, ChannelIDs: []string{retryCh}}); err != nil {
		t.Fatal(err)
	}
	d.Start()
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-retry", ConfigName: "cmdb", RunID: "r-retry"}); n != 1 {
		t.Fatalf("应入队 1, got %d", n)
	}
	logs, _ := s.ListNotifyLogs(1, "")
	got := waitLog(t, s, logs[0].ID, "success")
	if got.Attempts != 3 {
		t.Errorf("应重试到第 3 次成功, attempts=%d", got.Attempts)
	}
	if calls.Load() != 3 {
		t.Errorf("服务端应收到 3 次请求, got %d", calls.Load())
	}

	// 业务码错误不可重试：一次即失败
	var bizCalls atomic.Int32
	bizSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bizCalls.Add(1)
		_, _ = w.Write([]byte(`{"errcode":310000,"errmsg":"sign not match"}`))
	}))
	defer bizSrv.Close()
	bizCh := addChannel(t, s, "业务错误渠道", model.NotifyKindDingTalk, bizSrv.URL, true)
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-biz", Event: EventRunFailed, Enabled: true, ChannelIDs: []string{bizCh}}); err != nil {
		t.Fatal(err)
	}
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-biz", ConfigName: "cmdb", RunID: "r-biz"}); n != 1 {
		t.Fatalf("应入队 1, got %d", n)
	}
	logs, _ = s.ListNotifyLogs(10, "")
	var bizLog *model.NotifyLog
	for i := range logs {
		if logs[i].RunID == "r-biz" {
			bizLog = &logs[i]
			break
		}
	}
	if bizLog == nil {
		t.Fatal("未找到业务错误记录")
	}
	got = waitLog(t, s, bizLog.ID, "failed")
	if got.Attempts != 1 || !strings.Contains(got.LastError, "310000") {
		t.Errorf("业务错误不应重试: %+v", got)
	}
	if bizCalls.Load() != 1 {
		t.Errorf("业务错误只应请求 1 次, got %d", bizCalls.Load())
	}

	// 手动重发：服务端恢复后成功
	var recovered atomic.Bool
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !recovered.Load() {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv2.Close()
	manualCh := addChannel(t, s, "手动重发渠道", model.NotifyKindDingTalk, srv2.URL, true)
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-manual", Event: EventRunFailed, Enabled: true, ChannelIDs: []string{manualCh}}); err != nil {
		t.Fatal(err)
	}
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-manual", ConfigName: "cmdb", RunID: "r-manual"}); n != 1 {
		t.Fatalf("应入队 1, got %d", n)
	}
	logs, _ = s.ListNotifyLogs(10, "")
	var manual *model.NotifyLog
	for i := range logs {
		if logs[i].RunID == "r-manual" {
			manual = &logs[i]
			break
		}
	}
	waitLog(t, s, manual.ID, "failed")
	recovered.Store(true)
	if err := d.RetryLog(manual.ID); err != nil {
		t.Fatal(err)
	}
	got = waitLog(t, s, manual.ID, "success")
	if got.Attempts != 1 || got.LastError != "" {
		t.Errorf("重发后记录异常: %+v", got)
	}
}

func TestDispatcherRecoversPendingOnStart(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	addChannel(t, s, "恢复渠道", model.NotifyKindDingTalk, srv.URL, true)
	// 未启动时入队：记录保持 pending
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg", ConfigName: "cmdb", RunID: "r-recover"}); n != 1 {
		t.Fatalf("应入队 1, got %d", n)
	}
	logs, _ := s.ListNotifyLogs(10, "")
	if logs[0].Status != "pending" || hits.Load() != 0 {
		t.Fatalf("未启动时不应发送: %+v hits=%d", logs[0], hits.Load())
	}
	// 启动后自动恢复发送
	d.Start()
	waitLog(t, s, logs[0].ID, "success")
	if hits.Load() != 1 {
		t.Errorf("恢复后应发送 1 次, got %d", hits.Load())
	}
}
