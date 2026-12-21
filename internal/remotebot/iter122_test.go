package remotebot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"

	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestFeishuCardActionsAndNormalize(t *testing.T) {
	card := feishuCard(ReplyMessage{
		Title: "打包成功", Text: "body", Tone: "success",
		Actions: []ReplyAction{
			{Key: "logs", Label: "查看日志", ConfigID: "c1", RunID: "r1"},
			{Key: "rebuild", Label: "打包", ConfigID: "c1", RunID: "r1"},
		},
	})
	raw, _ := json.Marshal(card)
	s := string(raw)
	for _, want := range []string{`"tag":"action"`, `"tag":"button"`, `"查看日志"`, `"打包"`, `"dtk_action":"logs"`, `"dtk_action":"rebuild"`, `"config_id":"c1"`, `"run_id":"r1"`, `"update_multi":true`} {
		if !strings.Contains(s, want) {
			t.Errorf("card json missing %s: %s", want, s)
		}
	}
	ev := &larkcallback.CardActionTriggerEvent{Event: &larkcallback.CardActionTriggerRequest{
		Operator: &larkcallback.Operator{OpenID: "ou_1"},
		Action:   &larkcallback.CallBackAction{Value: map[string]interface{}{"dtk_action": "logs", "config_id": "c1", "run_id": "r1"}},
		Context:  &larkcallback.Context{OpenMessageID: "om_9", OpenChatID: "oc_1"},
	}}
	req, ok := NormalizeFeishuCardAction(ev)
	if !ok || req.Action != "logs" || req.ConfigID != "c1" || req.RunID != "r1" || req.OpenID != "ou_1" || req.MessageID != "om_9" || req.ChatID != "oc_1" {
		t.Fatalf("normalized = %+v ok=%v", req, ok)
	}
	// 未知动作/缺少配置 -> 丢弃
	ev.Event.Action.Value = map[string]interface{}{"dtk_action": "rm -rf", "config_id": "c1"}
	if _, ok := NormalizeFeishuCardAction(ev); ok {
		t.Error("unknown action should be rejected")
	}
	ev.Event.Action.Value = map[string]interface{}{"dtk_action": "logs"}
	if _, ok := NormalizeFeishuCardAction(ev); ok {
		t.Error("missing config_id should be rejected")
	}
}

func TestManagerCardActions(t *testing.T) {
	s := newTestStore(t)
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", GitEnabled: true, GitBranch: "main"}
	if err := s.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	bot := &model.IMBot{ID: "b1", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"ou_1"}}
	if err := s.SaveIMBot(bot, map[string]string{"app_id": "a", "app_secret": "s"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIMBotConfigs("b1", []model.IMBotConfig{
		{BotID: "b1", ConfigID: "c1", Alias: "demo别名", Enabled: true},
		{BotID: "b1", ConfigID: "gone", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvider{replies: make(chan ReplyMessage, 20)}
	triggers := 0
	m := NewManager(s, func(action, configID, branch, trigger string) (string, error) {
		triggers++
		return s.CreateRunWithBranch(configID, trigger, branch)
	})
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()
	if fake.actionHandler == nil {
		t.Fatal("card action handler not registered")
	}

	// 未授权用户
	resp := fake.actionHandler(CardActionRequest{Action: "logs", ConfigID: "c1", OpenID: "ou_x", ChatID: "oc_1", MessageID: "om_1"})
	if resp.ToastType != "error" || !strings.Contains(resp.Toast, "权限") {
		t.Errorf("unauthorized resp = %+v", resp)
	}
	// 已删除配置
	resp = fake.actionHandler(CardActionRequest{Action: "logs", ConfigID: "gone", OpenID: "ou_1", ChatID: "oc_1", MessageID: "om_1"})
	if resp.ToastType != "error" || !strings.Contains(resp.Toast, "已删除") {
		t.Errorf("deleted cfg resp = %+v", resp)
	}
	// 查看日志：立即返回 toast，异步发送日志卡片
	resp = fake.actionHandler(CardActionRequest{Action: "logs", ConfigID: "c1", OpenID: "ou_1", ChatID: "oc_1", MessageID: "om_1"})
	if resp.ToastType != "success" {
		t.Errorf("logs resp = %+v", resp)
	}
	logReply := waitReply(t, fake.replies)
	if !strings.HasPrefix(logReply.Title, "运行日志 · demo别名") || !strings.Contains(logReply.Text, "暂无运行记录") {
		t.Errorf("logReply = %+v", logReply)
	}
	// 卡片快捷按钮「打包」：按卡片上下文触发构建并回复受理卡片
	resp = fake.actionHandler(CardActionRequest{Action: "rebuild", ConfigID: "c1", OpenID: "ou_1", ChatID: "oc_1", MessageID: "om_2"})
	if resp.ToastType != "success" || !strings.Contains(resp.Toast, "打包") {
		t.Errorf("rebuild resp = %+v", resp)
	}
	ack := waitReply(t, fake.replies)
	if !strings.Contains(ack.Text, "已受理打包") || !strings.Contains(ack.Text, "运行 ID：") {
		t.Errorf("ack = %+v", ack)
	}
	if triggers != 1 {
		t.Errorf("triggers = %d", triggers)
	}
	// 现在再查看日志：应返回最近一次运行记录
	resp = fake.actionHandler(CardActionRequest{Action: "logs", ConfigID: "c1", OpenID: "ou_1", ChatID: "oc_1", MessageID: "om_3"})
	if resp.ToastType != "success" {
		t.Errorf("logs2 resp = %+v", resp)
	}
	logReply = waitReply(t, fake.replies)
	if !strings.Contains(logReply.Text, "配置：demo") || !strings.Contains(logReply.Text, "状态：") {
		t.Errorf("logReply2 = %+v", logReply)
	}
	logs, _ := s.ListIMCommandLogs("", 20)
	found := false
	for _, l := range logs {
		if l.Command == "logs" && l.BotID == "b1" {
			found = true
		}
	}
	if !found {
		t.Errorf("card logs action not audited: %+v", logs)
	}
}

func TestRecoverPendingLogsAfterRestart(t *testing.T) {
	s := newTestStore(t)
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", GitEnabled: true, GitBranch: "main"}
	if err := s.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	bot := &model.IMBot{ID: "b1", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"ou_1"}}
	if err := s.SaveIMBot(bot, map[string]string{"app_id": "a", "app_secret": "s"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIMBotConfigs("b1", []model.IMBotConfig{{BotID: "b1", ConfigID: "c1", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	// 1) 重启前仍标记 running 的运行
	runningID, _ := s.CreateRunWithBranch("c1", "feishu_bot", "release/1.0")
	_ = s.SetRunGit(runningID, "release/1.0", "1234567890")
	// 2) 运行早已结束但指令记录仍 accepted
	doneID, _ := s.CreateRunWithBranch("c1", "feishu_bot", "main")
	_ = s.FinishRun(doneID, true, "构建成功，产物 app.jar")
	newLog := func(runID, msgID string) *model.IMCommandLog {
		return &model.IMCommandLog{BotID: "b1", BotName: "bot", Provider: "feishu", ChatID: "oc_1", ChatType: "p2p",
			SenderID: "ou_1", SenderName: "张三", MessageID: msgID, EventID: msgID, RawText: "打包 demo", Command: "build", ConfigID: "c1", RunID: runID, Branch: "main", Status: "accepted"}
	}
	l1, l2, l3 := newLog(runningID, "om_1"), newLog(doneID, "om_2"), newLog("", "om_3")
	for _, l := range []*model.IMCommandLog{l1, l2, l3} {
		if err := s.InsertIMCommandLog(l); err != nil {
			t.Fatal(err)
		}
	}
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	m := NewManager(s, func(action, configID, branch, trigger string) (string, error) { return "", nil })
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()

	// 应补发 3 条结果通知
	for i := 0; i < 3; i++ {
		select {
		case r := <-fake.replies:
			if strings.TrimSpace(r.Text) == "" {
				t.Errorf("empty recovery reply: %+v", r)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting recovery reply %d/3", i+1)
		}
	}
	run, err := s.GetRun(runningID)
	if err != nil || run == nil || run.Status == "running" {
		t.Fatalf("running run should be finished: %+v err=%v", run, err)
	}
	if run.Status != "fail" {
		t.Errorf("run status = %q", run.Status)
	}
	logs, _ := s.ListIMCommandLogs("", 20)
	byID := map[string]model.IMCommandLog{}
	for _, l := range logs {
		byID[l.ID] = l
	}
	if byID[l1.ID].Status != "interrupted" || byID[l2.ID].Status != "completed_ok" || byID[l3.ID].Status != "interrupted" {
		t.Errorf("recovered statuses: l1=%q l2=%q l3=%q", byID[l1.ID].Status, byID[l2.ID].Status, byID[l3.ID].Status)
	}
	if byID[l2.ID].Error != "" || !strings.Contains(byID[l2.ID].Reply, "打包成功") {
		t.Errorf("done log = %+v", byID[l2.ID])
	}
	// 恢复完成后不应再有 accepted 记录
	if pending, _ := s.ListPendingIMCommandLogs(); len(pending) != 0 {
		t.Errorf("pending remain: %+v", pending)
	}
}
