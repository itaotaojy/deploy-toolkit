package remotebot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	dtchatbot "github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

func parseFeishuEventJSON(t *testing.T, raw string) *larkim.P2MessageReceiveV1 {
	t.Helper()
	var ev larkim.P2MessageReceiveV1
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("unmarshal feishu event: %v", err)
	}
	return &ev
}

func dtCallback(kind, convType string, inAt bool, content string) *dtchatbot.BotCallbackDataModel {
	return &dtchatbot.BotCallbackDataModel{
		ConversationId:    "cid-1",
		ConversationType:  convType,
		ConversationTitle: kind,
		MsgId:             "dt-msg-1",
		SenderId:          "$:LWCP_v1:$abc",
		SenderStaffId:     "staff1",
		SenderNick:        "李四",
		ChatbotUserId:     "$:LWCP_v1:$bot",
		IsInAtList:        inAt,
		SessionWebhook:    "https://hook/x",
		Msgtype:           "text",
		Text:              dtchatbot.BotCallbackDataTextModel{Content: content},
	}
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		in      string
		name    string
		cfg     string
		branch  string
		hasB    bool
		wantErr bool
	}{
		{"打包 demo", "build", "demo", "", false, false},
		{"@_user_1 构建 demo release/1.2", "build", "demo", "release/1.2", true, false},
		{"打包@机器人 demo 分支=feature/login", "build", "demo", "feature/login", true, false},
		{"build demo branch=dev", "build", "demo", "dev", true, false},
		{"＠机器人　打包　demo", "build", "demo", "", false, false},
		// 与客户端「执行」区操作同名的指令：部署 / 重启 / 上传 / 打包 / 停止
		{"部署 demo", "deploy", "demo", "", false, false},
		{"部署 demo release/1.2", "deploy", "demo", "release/1.2", true, false},
		{"部署 demo 分支=feature/login", "deploy", "demo", "feature/login", true, false},
		{"deploy demo", "deploy", "demo", "", false, false},
		{"部署", "", "", "", false, true},
		{"重启 demo", "restart", "demo", "", false, false},
		{"restart demo", "restart", "demo", "", false, false},
		{"重启", "", "", "", false, true},
		{"重启 demo extra", "", "", "", false, true},
		{"上传 demo", "upload", "demo", "", false, false},
		{"upload demo", "upload", "demo", "", false, false},
		{"上传", "", "", "", false, true},
		{"上传 demo extra", "", "", "", false, true},
		{"停止 demo", "stop", "demo", "", false, false},
		{"stop demo", "stop", "demo", "", false, false},
		{"停止", "", "", "", false, true},
		{"停止 demo extra", "", "", "", false, true},
		{"列表", "list", "", "", false, false},
		{"配置", "list", "", "", false, false},
		{"状态", "status", "", "", false, false},
		{"状态 demo", "status", "demo", "", false, false},
		{"帮助", "help", "", "", false, false},
		{"help", "help", "", "", false, false},
		{"?", "help", "", "", false, false},
		{"打包", "", "", "", false, true},
		{"打包 demo main extra", "", "", "", false, true},
		{"打包 demo 分支=", "", "", "", false, true},
		{"打包 demo 分支=main branch=dev", "", "", "", false, true},
		{"打包 demo foo=bar", "", "", "", false, true},
		{"列表 demo", "", "", "", false, true},
		{"状态 a b", "", "", "", false, true},
		{"取消 demo", "stop", "demo", "", false, false},
		{"cancel demo", "stop", "demo", "", false, false},
		{"取消", "", "", "", false, true},
		{"取消 demo extra", "", "", "", false, true},
		{"日志 demo", "logs", "demo", "", false, false},
		{"logs demo", "logs", "demo", "", false, false},
		{"日志", "", "", "", false, true},
		{"日志 demo extra", "", "", "", false, true},
		// 旧名称「重新打包」兼容为打包
		{"重新打包 demo", "build", "demo", "", false, false},
		{"rebuild demo main", "build", "demo", "main", true, false},
		{"重新打包 demo 分支=release/1.2", "build", "demo", "release/1.2", true, false},
		{"重新打包", "", "", "", false, true},
		{"重新打包 demo a b", "", "", "", false, true},
		{"随便说说", "", "", "", false, true},
	}
	for _, tc := range cases {
		got, err := ParseCommand(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: want error, got %+v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error: %v", tc.in, err)
			continue
		}
		if got.Name != tc.name || got.ConfigArg != tc.cfg || got.Branch != tc.branch || got.BranchSpecified != tc.hasB {
			t.Errorf("%q: got %+v, want name=%s cfg=%s branch=%s hasB=%v", tc.in, got, tc.name, tc.cfg, tc.branch, tc.hasB)
		}
	}
}

func TestFeishuProviderMock(t *testing.T) {
	var mu sync.Mutex
	var replyPath, replyAuth string
	var replyBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/open-apis/auth/v3/tenant_access_token/internal"):
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok-1", "expire": 7200})
		case strings.Contains(r.URL.Path, "/open-apis/im/v1/messages/"):
			mu.Lock()
			replyPath = r.URL.Path
			replyAuth = r.Header.Get("Authorization")
			_ = json.NewDecoder(r.Body).Decode(&replyBody)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := NewFeishuProvider(model.IMBot{ID: "b1", Provider: "feishu"}, map[string]string{"app_id": "cli_a", "app_secret": "sec"}, ProviderOptions{
		HTTPClient:    srv.Client(),
		FeishuBaseURL: srv.URL,
	})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	err := p.SendReply(context.Background(), IncomingMessage{MessageID: "om_1", ChatID: "oc_1"}, ReplyMessage{Title: "打包成功", Text: "分支：main", Tone: "success"})
	if err != nil {
		t.Fatalf("SendReply: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if replyPath != "/open-apis/im/v1/messages/om_1/reply" {
		t.Errorf("reply path = %q", replyPath)
	}
	if replyAuth != "Bearer tok-1" {
		t.Errorf("auth = %q", replyAuth)
	}
	if replyBody["msg_type"] != "interactive" {
		t.Errorf("msg_type = %v", replyBody["msg_type"])
	}
	content, _ := replyBody["content"].(string)
	if !strings.Contains(content, "打包成功") || !strings.Contains(content, "green") {
		t.Errorf("card content = %s", content)
	}
}

func TestDingTalkProviderMock(t *testing.T) {
	var mu sync.Mutex
	var webhookGot string
	var apiAuth, apiPath string
	var apiBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "dt-tok", "expireIn": 7200})
		case "/v1.0/robot/oToMessages/batchSend":
			mu.Lock()
			apiAuth = r.Header.Get("x-acs-dingtalk-access-token")
			apiPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&apiBody)
			mu.Unlock()
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/hook/") {
				mu.Lock()
				webhookGot = r.URL.Path
				mu.Unlock()
				_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := NewDingTalkProvider(model.IMBot{ID: "b2", Provider: "dingtalk"}, map[string]string{"client_id": "cid", "client_secret": "csec", "robot_code": "rob"}, ProviderOptions{
		HTTPClient:         srv.Client(),
		DingTalkAPIBaseURL: srv.URL,
	})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	// 1) 优先 sessionWebhook
	if err := p.SendReply(context.Background(), IncomingMessage{ChatType: "p2p", ReplyCtx: srv.URL + "/hook/ok"}, ReplyMessage{Title: "T", Text: "body"}); err != nil {
		t.Fatalf("SendReply webhook: %v", err)
	}
	mu.Lock()
	if webhookGot != "/hook/ok" {
		t.Errorf("webhook not used: %q", webhookGot)
	}
	mu.Unlock()
	// 2) webhook 失效 -> 开放平台批量单聊接口
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"errcode":310000,"errmsg":"expired"}`))
	}))
	defer expired.Close()
	if err := p.SendReply(context.Background(), IncomingMessage{ChatType: "p2p", SenderID: "u1", ReplyCtx: expired.URL}, ReplyMessage{Title: "T", Text: "body"}); err != nil {
		t.Fatalf("SendReply fallback: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if apiAuth != "dt-tok" || apiPath != "/v1.0/robot/oToMessages/batchSend" {
		t.Errorf("openapi auth=%q path=%q", apiAuth, apiPath)
	}
	if apiBody["robotCode"] != "rob" {
		t.Errorf("robotCode = %v", apiBody["robotCode"])
	}
}

func TestFeishuNormalizeEvent(t *testing.T) {
	// 通过 JSON 反序列化构造 SDK 事件，模拟真实推送负载。
	raw := `{
	  "schema":"2.0",
	  "header":{"event_id":"ev1","event_type":"im.message.receive_v1"},
	  "event":{
	    "sender":{"sender_id":{"open_id":"ou_1"},"sender_type":"user"},
	    "message":{"message_id":"om_1","chat_id":"oc_1","chat_type":"group","message_type":"text",
	      "content":"{\"text\":\"@_user_1 打包 demo\"}",
	      "mentions":[{"key":"@_user_1","mentioned_type":"bot","name":"机器人"}]}
	  }
	}`
	ev := parseFeishuEventJSON(t, raw)
	msg, ok := NormalizeFeishuEvent(ev)
	if !ok {
		t.Fatal("event not normalized")
	}
	if msg.ChatType != "group" || !msg.Addressed || msg.SenderID != "ou_1" || msg.EventID != "ev1" || !strings.Contains(msg.Text, "打包 demo") {
		t.Errorf("msg = %+v", msg)
	}
	if strings.Contains(msg.Text, "@_user_1") {
		t.Errorf("mention placeholder not stripped: %q", msg.Text)
	}
}

func TestDingTalkNormalize(t *testing.T) {
	data := dtCallback("group", "2", true, "@机器人 打包 demo release/1.2")
	msg, ok := NormalizeDingTalkCallback(data)
	if !ok {
		t.Fatal("not normalized")
	}
	if msg.Provider != "dingtalk" || msg.ChatType != "group" || !msg.Addressed || msg.SenderID != "staff1" || msg.ReplyCtx != "https://hook/x" {
		t.Errorf("msg = %+v", msg)
	}
	notAt := dtCallback("group", "2", false, "打包 demo")
	if _, ok := NormalizeDingTalkCallback(notAt); !ok {
		t.Fatal("expected message to pass normalization, addressed gate handled by manager")
	}
	if m, _ := NormalizeDingTalkCallback(notAt); m.Addressed {
		t.Errorf("group message without @ should not be addressed")
	}
	p2p := dtCallback("单聊", "1", false, "打包 demo")
	if m, _ := NormalizeDingTalkCallback(p2p); m.ChatType != "p2p" || !m.Addressed {
		t.Errorf("p2p = %+v", m)
	}
}

// ---------- Manager ----------

type fakeProvider struct {
	mu            sync.Mutex
	onMsg         func(IncomingMessage)
	onStat        func(status, errMsg string)
	replies       chan ReplyMessage
	stopped       bool
	actionHandler func(CardActionRequest) CardActionResponse
}

func (f *fakeProvider) SetCardActionHandler(h func(CardActionRequest) CardActionResponse) {
	f.actionHandler = h
}

func (f *fakeProvider) Start(_ context.Context, onMessage func(IncomingMessage), onStatus func(status, errMsg string)) error {
	f.onMsg = onMessage
	f.onStat = onStatus
	if onStatus != nil {
		onStatus("connected", "")
	}
	return nil
}
func (f *fakeProvider) Stop() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
}
func (f *fakeProvider) SendReply(_ context.Context, _ IncomingMessage, msg ReplyMessage) error {
	f.replies <- msg
	return nil
}
func (f *fakeProvider) TestConnection(context.Context) error { return nil }

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestManagerBuildFlow(t *testing.T) {
	s := newTestStore(t)
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", GitEnabled: true, GitBranch: "main", GitAllowBranchOverride: true}
	if err := s.UpsertConfig(cfg); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	bot := &model.IMBot{ID: "b1", Provider: "feishu", Name: "打包机器人", Enabled: true, AllowedUsers: []string{"ou_1"}}
	if err := s.SaveIMBot(bot, map[string]string{"app_id": "a", "app_secret": "s"}); err != nil {
		t.Fatalf("SaveIMBot: %v", err)
	}
	if err := s.SaveIMBotConfigs("b1", []model.IMBotConfig{{BotID: "b1", ConfigID: "c1", Alias: "demo打包", Enabled: true}}); err != nil {
		t.Fatalf("SaveIMBotConfigs: %v", err)
	}
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	now := time.Now()
	var m *Manager
	gotAction := ""
	m = NewManager(s, func(action, configID, branch, trigger string) (string, error) {
		gotAction = action
		runID, err := s.CreateRunWithBranch(configID, trigger, branch)
		if err != nil {
			return "", err
		}
		_ = s.SetRunGit(runID, branch, "a1b2c3d4e5f6")
		return runID, nil
	})
	m.Now = func() time.Time { return now }
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(bot model.IMBot, secrets map[string]string, opts ProviderOptions) Provider {
		return fake
	}}
	m.Start()
	defer m.Stop()
	if fake.onMsg == nil {
		t.Fatal("provider not started")
	}
	msg := IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc_1", SenderID: "ou_1", SenderName: "张三", MessageID: "om_1", EventID: "ev_1", Text: "打包 demo打包 release/1.2", Addressed: true}
	fake.onMsg(msg)
	ack := waitReply(t, fake.replies)
	if !strings.Contains(ack.Text, "已受理打包") || !strings.Contains(ack.Text, "release/1.2（指令指定）") {
		t.Errorf("ack = %+v", ack)
	}
	if gotAction != "build" {
		t.Errorf("action = %q, want build", gotAction)
	}
	logs, err := s.ListIMCommandLogs("", 10)
	if err != nil || len(logs) != 1 || logs[0].Status != "accepted" || logs[0].RunID == "" || logs[0].Branch != "release/1.2" {
		t.Fatalf("logs = %+v err=%v", logs, err)
	}
	runID := logs[0].RunID
	_ = s.FinishRun(runID, true, "构建成功，产物 app.jar 已上传 2 台主机")
	m.OnRunFinished(runID, true, cfg, "构建成功，产物 app.jar 已上传 2 台主机")
	done := waitReply(t, fake.replies)
	if !strings.Contains(done.Text, "打包成功") || !strings.Contains(done.Text, "release/1.2") || !strings.Contains(done.Text, "a1b2c3d") {
		t.Errorf("done = %+v", done)
	}
	if len(done.Actions) != 2 || done.Actions[0].Key != "logs" || done.Actions[1].Key != "rebuild" || done.Actions[0].ConfigID != "c1" || done.Actions[0].RunID != runID {
		t.Errorf("done actions = %+v", done.Actions)
	}
	logs, _ = s.ListIMCommandLogs("ok", 10)
	if len(logs) != 1 || logs[0].Status != "completed_ok" || logs[0].RunID != runID {
		t.Errorf("ok logs = %+v", logs)
	}

	// 重复事件 -> duplicate，不回复
	fake.onMsg(msg)
	time.Sleep(80 * time.Millisecond)
	select {
	case extra := <-fake.replies:
		t.Errorf("duplicate event should not reply: %+v", extra)
	default:
	}

	// 未授权用户
	now = now.Add(time.Minute)
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc_2", SenderID: "ou_9", MessageID: "om_2", EventID: "ev_2", Text: "打包 demo打包", Addressed: true})
	deny := waitReply(t, fake.replies)
	if !strings.Contains(deny.Text, "还没有权限") {
		t.Errorf("deny = %+v", deny)
	}

	// 授权用户：分支不合法
	now = now.Add(time.Minute)
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc_1", SenderID: "ou_1", MessageID: "om_3", EventID: "ev_3", Text: "打包 demo打包 bad..branch", Addressed: true})
	bad := waitReply(t, fake.replies)
	if !strings.Contains(bad.Text, "分支名不合法") {
		t.Errorf("bad branch = %+v", bad)
	}
}

func TestManagerRejectsRunningAndRate(t *testing.T) {
	s := newTestStore(t)
	cfg := &model.DeployConfig{ID: "c2", Name: "svc", GitEnabled: false, GitBranch: "main"}
	_ = s.UpsertConfig(cfg)
	bot := &model.IMBot{ID: "b2", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"u1"}}
	_ = s.SaveIMBot(bot, map[string]string{"app_id": "a", "app_secret": "s"})
	_ = s.SaveIMBotConfigs("b2", []model.IMBotConfig{{BotID: "b2", ConfigID: "c2", Enabled: true}})
	runID, _ := s.CreateRunWithBranch("c2", "manual", "")
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	now := time.Now()
	m := NewManager(s, func(action, configID, branch, trigger string) (string, error) { return "", nil })
	m.Now = func() time.Time { return now }
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()

	// 未启用 Git 指定分支 -> 拒绝
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "u1", MessageID: "m1", EventID: "e1", Text: "打包 svc dev", Addressed: true})
	r := waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "未启用 Git 同步") {
		t.Errorf("git disabled = %+v", r)
	}
	// 同配置运行中 -> 拒绝（先跨过用户限流窗口）
	now = now.Add(11 * time.Second)
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "u1", MessageID: "m2", EventID: "e2", Text: "打包 svc", Addressed: true})
	r = waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "正在运行") || !strings.Contains(r.Text, runID) {
		t.Errorf("running = %+v", r)
	}
	// 10 秒内再次发送 -> 限流
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "u1", MessageID: "m3", EventID: "e3", Text: "打包 svc", Addressed: true})
	r = waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "过于频繁") {
		t.Errorf("rate = %+v", r)
	}
}

// TestManagerActionCommands 验证与客户端同名的远程操作指令：部署 / 上传 / 重启 / 打包 / 停止。
func TestManagerActionCommands(t *testing.T) {
	s := newTestStore(t)
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", GitEnabled: false, GitBranch: "main"}
	if err := s.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	_ = s.SaveIMBot(&model.IMBot{ID: "b1", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"ou_1"}}, map[string]string{"app_id": "a", "app_secret": "s"})
	_ = s.SaveIMBotConfigs("b1", []model.IMBotConfig{{BotID: "b1", ConfigID: "c1", Enabled: true}})
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	now := time.Now()
	var actions, runIDs []string
	m := NewManager(s, func(action, configID, branch, trigger string) (string, error) {
		actions = append(actions, action)
		runID, err := s.CreateRunWithBranch(configID, trigger, branch)
		if err == nil {
			runIDs = append(runIDs, runID)
		}
		return runID, err
	})
	m.Now = func() time.Time { return now }
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()

	cases := []struct {
		text   string
		action string
		verb   string
	}{
		{"部署 demo", "deploy", "部署"},
		{"上传 demo", "upload", "上传"},
		{"重启 demo", "restart", "重启"},
		{"打包 demo", "build", "打包"},
	}
	for i, tc := range cases {
		now = now.Add(11 * time.Second)
		fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: fmt.Sprintf("m%d", i), EventID: fmt.Sprintf("e%d", i), Text: tc.text, Addressed: true})
		ack := waitReply(t, fake.replies)
		if !strings.Contains(ack.Text, "已受理"+tc.verb) || !strings.Contains(ack.Text, "运行 ID：") {
			t.Errorf("%s ack = %+v", tc.text, ack)
		}
		if len(actions) != i+1 || actions[i] != tc.action {
			t.Errorf("%s 触发 action=%v, want %s", tc.text, actions, tc.action)
		}
		// 结束本次运行，避免下一指令被“同配置正在运行”拦截
		if len(runIDs) != i+1 {
			t.Fatalf("%s 未创建运行记录", tc.text)
		}
		_ = s.FinishRun(runIDs[i], true, "[]")
	}
}

func waitReply(t *testing.T, ch chan ReplyMessage) ReplyMessage {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for reply")
		return ReplyMessage{}
	}
}
