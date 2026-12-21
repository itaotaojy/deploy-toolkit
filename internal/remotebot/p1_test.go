package remotebot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

func newP1TestManager(t *testing.T, trigger func(action, configID, branch, trigger string) (string, error)) (*Manager, *fakeProvider, *model.DeployConfig) {
	t.Helper()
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
	m := NewManager(s, trigger)
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	t.Cleanup(m.Stop)
	if fake.onMsg == nil {
		t.Fatal("provider not started")
	}
	return m, fake, cfg
}

func TestManagerCancelCommand(t *testing.T) {
	s := newTestStore(t)
	_ = s.UpsertConfig(&model.DeployConfig{ID: "c1", Name: "demo"})
	_ = s.SaveIMBot(&model.IMBot{ID: "b1", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"ou_1"}}, map[string]string{"app_id": "a", "app_secret": "s"})
	_ = s.SaveIMBotConfigs("b1", []model.IMBotConfig{{BotID: "b1", ConfigID: "c1", Alias: "demo打包", Enabled: true}})
	runID, err := s.CreateRunWithBranch("c1", "feishu_bot", "main")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	m := NewManager(s, func(string, string, string, string) (string, error) { return "", nil })
	var stoppedID string
	m.StopRun = func(id string) bool {
		stoppedID = id
		_ = s.FinishRun(id, false, "用户已停止")
		return true
	}
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()

	// 远程停止指令与客户端「停止」按钮同名
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: "m1", EventID: "e1", Text: "停止 demo打包", Addressed: true})
	r := waitReply(t, fake.replies)
	if r.Title != "已停止" || !strings.Contains(r.Text, "已停止") || !strings.Contains(r.Text, runID) {
		t.Errorf("stop reply = %+v", r)
	}
	if stoppedID != runID {
		t.Errorf("StopRun called with %q, want %q", stoppedID, runID)
	}
	logs, _ := s.ListIMCommandLogs("", 10)
	if len(logs) != 1 || logs[0].Command != "stop" || logs[0].Status != "completed_ok" || logs[0].RunID != runID {
		t.Errorf("stop logs = %+v", logs)
	}

	// 无运行中任务 -> 拒绝
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: "m2", EventID: "e2", Text: "停止 demo打包", Addressed: true})
	r = waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "没有运行中的任务") {
		t.Errorf("no running reply = %+v", r)
	}
	// 未授权用户 -> 拒绝
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_x", MessageID: "m3", EventID: "e3", Text: "停止 demo打包", Addressed: true})
	r = waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "还没有权限") {
		t.Errorf("unauthorized stop = %+v", r)
	}
	// 旧写法「取消」兼容为停止
	runID2, _ := s.CreateRunWithBranch("c1", "feishu_bot", "main")
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: "m4", EventID: "e4", Text: "取消 demo打包", Addressed: true})
	r = waitReply(t, fake.replies)
	if r.Title != "已停止" || !strings.Contains(r.Text, runID2) {
		t.Errorf("legacy cancel reply = %+v", r)
	}
}

func TestManagerLogsCommand(t *testing.T) {
	s := newTestStore(t)
	_ = s.UpsertConfig(&model.DeployConfig{ID: "c1", Name: "demo"})
	_ = s.SaveIMBot(&model.IMBot{ID: "b1", Provider: "feishu", Name: "bot", Enabled: true, AllowedUsers: []string{"ou_1"}}, map[string]string{"app_id": "a", "app_secret": "s"})
	_ = s.SaveIMBotConfigs("b1", []model.IMBotConfig{{BotID: "b1", ConfigID: "c1", Enabled: true}})
	runID, _ := s.CreateRunWithBranch("c1", "feishu_bot", "release/1.2")
	_ = s.SetRunGit(runID, "release/1.2", "a1b2c3d4e5f6")
	logPath := filepath.Join(t.TempDir(), runID+".log")
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d", i))
	}
	lines = append(lines, "fetch https://user:pass@example.com/repo.git access_token=abc123")
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = s.SetRunLogPath(runID, logPath)
	fake := &fakeProvider{replies: make(chan ReplyMessage, 10)}
	m := NewManager(s, func(string, string, string, string) (string, error) { return "", nil })
	m.Emit = func(events.UiEvent) {}
	m.Factories = map[string]Factory{"feishu": func(model.IMBot, map[string]string, ProviderOptions) Provider { return fake }}
	m.Start()
	defer m.Stop()

	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: "m1", EventID: "e1", Text: "日志 demo", Addressed: true})
	r := waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "运行 ID："+runID) || !strings.Contains(r.Text, "分支：release/1.2") || !strings.Contains(r.Text, "提交：a1b2c3d") {
		t.Errorf("logs header = %+v", r)
	}
	if strings.Contains(r.Text, "line-10") {
		t.Errorf("应只返回最近 20 行，不应包含 line-10: %s", r.Text)
	}
	if !strings.Contains(r.Text, "line-30") || strings.Contains(r.Text, "pass@") || strings.Contains(r.Text, "abc123") {
		t.Errorf("日志尾部未正确截取或脱敏: %s", r.Text)
	}
	if !strings.Contains(r.Text, "***") {
		t.Errorf("凭据应被脱敏: %s", r.Text)
	}

	// 未授权用户查看日志 -> 拒绝
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_x", MessageID: "m2", EventID: "e2", Text: "日志 demo", Addressed: true})
	r = waitReply(t, fake.replies)
	if !strings.Contains(r.Text, "还没有权限") {
		t.Errorf("unauthorized logs = %+v", r)
	}
}

func TestManagerRebuildCommand(t *testing.T) {
	var gotAction, gotBranch, gotTrigger string
	var m *Manager
	m, fake, _ := newP1TestManager(t, func(action, configID, branch, trigger string) (string, error) {
		gotAction, gotBranch, gotTrigger = action, branch, trigger
		return m.Store.CreateRunWithBranch(configID, trigger, branch)
	})
	fake.onMsg(IncomingMessage{Provider: "feishu", ChatType: "p2p", ChatID: "oc", SenderID: "ou_1", MessageID: "m1", EventID: "e1", Text: "重新打包 demo打包 feature/x", Addressed: true})
	ack := waitReply(t, fake.replies)
	if !strings.Contains(ack.Text, "已受理打包") || !strings.Contains(ack.Text, "feature/x（指令指定）") {
		t.Errorf("rebuild ack = %+v", ack)
	}
	if gotAction != "build" || gotBranch != "feature/x" || gotTrigger != "feishu_bot" {
		t.Errorf("trigger args action=%q branch=%q trigger=%q", gotAction, gotBranch, gotTrigger)
	}
	logs, _ := m.Store.ListIMCommandLogs("", 10)
	if len(logs) != 1 || logs[0].Command != "build" || logs[0].Status != "accepted" || logs[0].Branch != "feature/x" {
		t.Errorf("rebuild logs = %+v", logs)
	}
}

func TestSanitizeLogLine(t *testing.T) {
	got := sanitizeLogLine("remote: https://u:p@host/x?token=abc&x=1 app_secret=zzz")
	if strings.Contains(got, "u:p@") || strings.Contains(got, "abc") || strings.Contains(got, "zzz") {
		t.Errorf("not sanitized: %q", got)
	}
	if !strings.Contains(got, "https://***@host") {
		t.Errorf("url creds missing: %q", got)
	}
}
