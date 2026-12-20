package store

import (
	"path/filepath"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

func TestNotifyChannelCRUDAndSecrets(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// 新增：明文 URL 不落库，只存密文
	ch := &model.NotifyChannel{Name: "运维告警群", Kind: model.NotifyKindDingTalk, MsgFormat: "markdown", AtAll: true, Enabled: true}
	rawURL := "https://oapi.dingtalk.com/robot/send?access_token=abcdef123456"
	if err := s.SaveNotifyChannel(ch, rawURL, "SECxyz", false); err != nil {
		t.Fatal(err)
	}
	if ch.ID == "" {
		t.Fatal("保存后应回填 ID")
	}
	var urlEnc []byte
	if err := s.db.QueryRow("SELECT url_enc FROM notify_channels WHERE id=?", ch.ID).Scan(&urlEnc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(urlEnc), "access_token") {
		t.Fatal("url 不应以明文形式写入数据库")
	}

	list, err := s.ListNotifyChannels()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListNotifyChannels = %v, %v", list, err)
	}
	got := list[0]
	if got.URLMask != "https://oapi.dingtalk.com/robot/send?access_token=****" {
		t.Errorf("URLMask = %q", got.URLMask)
	}
	if !got.HasSecret || !got.AtAll || !got.Enabled || got.MsgFormat != "markdown" {
		t.Errorf("渠道字段异常: %+v", got)
	}
	if u, sec, err := s.GetNotifyChannelSecret(ch.ID); err != nil || u != rawURL || sec != "SECxyz" {
		t.Errorf("GetNotifyChannelSecret = %q, %q, %v", u, sec, err)
	}

	// 更新：URL 留空保持原值，secret 留空保持原值
	ch.Name = "运维告警群-改"
	if err := s.SaveNotifyChannel(ch, "", "", false); err != nil {
		t.Fatal(err)
	}
	if u, sec, _ := s.GetNotifyChannelSecret(ch.ID); u != rawURL || sec != "SECxyz" {
		t.Errorf("留空更新不应改动地址/密钥: %q %q", u, sec)
	}
	// 清除密钥
	if err := s.SaveNotifyChannel(ch, "", "", true); err != nil {
		t.Fatal(err)
	}
	if _, sec, _ := s.GetNotifyChannelSecret(ch.ID); sec != "" {
		t.Errorf("清除密钥后 secret 应为空, got %q", sec)
	}
	// 替换地址
	if err := s.SaveNotifyChannel(ch, "https://example.com/hook/12345678", "", false); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListNotifyChannels()
	if len(list) != 1 || list[0].URLMask != "https://example.com/hook/****" || list[0].Name != "运维告警群-改" {
		t.Errorf("更新后列表异常: %+v", list)
	}

	// 启用切换 + 删除
	if err := s.SetNotifyChannelEnabled(ch.ID, false); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListNotifyChannels()
	if list[0].Enabled {
		t.Error("停用后 Enabled 应为 false")
	}
	if err := s.DeleteNotifyChannel(ch.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListNotifyChannels()
	if len(list) != 0 {
		t.Errorf("删除后应无渠道, got %d", len(list))
	}
}

func TestNotifyRuleCRUDAndResolve(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// 没有任何规则时返回 nil（使用内置默认）
	if r, err := s.ResolveNotifyRule("cfg-1", "run_failed"); err != nil || r != nil {
		t.Fatalf("ResolveNotifyRule 空库 = %v, %v", r, err)
	}
	// 全局规则
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "", Event: "run_failed", Enabled: true, ChannelIDs: []string{"c1"}, Template: "default_fail"}); err != nil {
		t.Fatal(err)
	}
	// 配置级规则覆盖全局
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-1", Event: "run_failed", Enabled: false, ChannelIDs: []string{"c2", "c3"}, Template: "custom:hello {{config}}"}); err != nil {
		t.Fatal(err)
	}
	// 同 (config, event) 再次保存 = 更新而不是新增
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-1", Event: "run_failed", Enabled: true, ChannelIDs: []string{"c2"}, Template: "default_fail"}); err != nil {
		t.Fatal(err)
	}
	r, err := s.ResolveNotifyRule("cfg-1", "run_failed")
	if err != nil || r == nil {
		t.Fatalf("ResolveNotifyRule = %v, %v", r, err)
	}
	if !r.Enabled || len(r.ChannelIDs) != 1 || r.ChannelIDs[0] != "c2" || r.Template != "default_fail" {
		t.Errorf("配置级规则未生效: %+v", r)
	}
	// 配置 cfg-2 没有配置级规则 → 命中全局
	r2, err := s.ResolveNotifyRule("cfg-2", "run_failed")
	if err != nil || r2 == nil || len(r2.ChannelIDs) != 1 || r2.ChannelIDs[0] != "c1" {
		t.Errorf("应回退到全局规则: %+v, %v", r2, err)
	}
	// 配置 cfg-2 的成功事件没有全局规则 → nil
	if r3, _ := s.ResolveNotifyRule("cfg-2", "run_success"); r3 != nil {
		t.Errorf("未配置事件应返回 nil: %+v", r3)
	}
	list, _ := s.ListNotifyRules("cfg-1")
	if len(list) != 1 {
		t.Errorf("ListNotifyRules 应只有 1 条, got %d", len(list))
	}
}

func TestNotifyLogsLifecycle(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	l1 := &model.NotifyLog{ChannelID: "c1", ChannelName: "钉钉群", RunID: "run-1", Event: "run_failed", Title: "t", Body: "b"}
	if err := s.CreateNotifyLog(l1); err != nil {
		t.Fatal(err)
	}
	if l1.ID == "" || l1.Status != "pending" {
		t.Fatalf("CreateNotifyLog 未回填 ID/状态: %+v", l1)
	}
	if ok, _ := s.NotifyLogExists("run-1", "c1", "run_failed"); !ok {
		t.Error("NotifyLogExists 应为 true")
	}
	if ok, _ := s.NotifyLogExists("run-1", "c2", "run_failed"); ok {
		t.Error("不同渠道不应命中")
	}
	l2 := &model.NotifyLog{ChannelID: "c2", ChannelName: "飞书群", RunID: "run-2", Event: "run_failed", Title: "t2", Body: "b2"}
	if err := s.CreateNotifyLog(l2); err != nil {
		t.Fatal(err)
	}

	// 状态更新与筛选
	_ = s.UpdateNotifyLogResult(l1.ID, "success", 1, "")
	_ = s.UpdateNotifyLogResult(l2.ID, "failed", 3, "HTTP 500")
	if list, _ := s.ListNotifyLogs(10, "success"); len(list) != 1 || list[0].ID != l1.ID || list[0].Attempts != 1 {
		t.Errorf("success 筛选异常: %+v", list)
	}
	if list, _ := s.ListNotifyLogs(10, "failed"); len(list) != 1 || list[0].ID != l2.ID || list[0].LastError != "HTTP 500" {
		t.Errorf("failed 筛选异常: %+v", list)
	}
	// pending 包含 pending 与 retrying
	_ = s.UpdateNotifyLogResult(l1.ID, "retrying", 2, "timeout")
	if list, _ := s.ListNotifyLogs(10, "pending"); len(list) != 1 || list[0].ID != l1.ID {
		t.Errorf("pending 筛选应包含 retrying: %+v", list)
	}
	// 手动重发：重置为 pending 且 attempts 归零
	if err := s.ResetNotifyLogForRetry(l2.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetNotifyLog(l2.ID)
	if got.Status != "pending" || got.Attempts != 0 || got.LastError != "" {
		t.Errorf("ResetNotifyLogForRetry 未生效: %+v", got)
	}
	if list, _ := s.PendingNotifyLogs(); len(list) != 2 {
		t.Errorf("PendingNotifyLogs = %d, want 2", len(list))
	}
	// 列表按创建时间倒序（后创建的在前）
	all, _ := s.ListNotifyLogs(10, "")
	if len(all) != 2 || all[0].ID != l2.ID {
		t.Errorf("ListNotifyLogs 顺序异常: %+v", all)
	}
}

func TestMigrateLegacyHookURLs(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	cfg := &model.DeployConfig{ID: "cfg-old", Name: "cmdb", HookURL: "https://oapi.dingtalk.com/robot/send?access_token=legacy", MaxParallel: 1}
	if err := s.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateLegacyHookURLs(); err != nil {
		t.Fatal(err)
	}
	channels, _ := s.ListNotifyChannels()
	if len(channels) != 1 || channels[0].Kind != model.NotifyKindWebhook || channels[0].Name != "cmdb · 旧版 Webhook" {
		t.Fatalf("迁移渠道异常: %+v", channels)
	}
	if u, _, _ := s.GetNotifyChannelSecret(channels[0].ID); u != cfg.HookURL {
		t.Errorf("渠道 URL = %q", u)
	}
	rules, _ := s.ListNotifyRules("cfg-old")
	if len(rules) != 2 {
		t.Fatalf("应为成功/失败各一条规则, got %+v", rules)
	}
	for _, r := range rules {
		if !r.Enabled || len(r.ChannelIDs) != 1 || r.ChannelIDs[0] != channels[0].ID {
			t.Errorf("迁移规则异常: %+v", r)
		}
	}
	// 原 hook_url 已清空；再次迁移不重复创建
	got, _ := s.ListConfigs()
	if len(got) != 1 || got[0].HookURL != "" {
		t.Errorf("hook_url 应已清空: %+v", got)
	}
	if err := s.migrateLegacyHookURLs(); err != nil {
		t.Fatal(err)
	}
	channels, _ = s.ListNotifyChannels()
	if len(channels) != 1 {
		t.Errorf("重复迁移不应新增渠道, got %d", len(channels))
	}
}

func TestMaskNotifyURL(t *testing.T) {
	cases := map[string]string{
		"https://oapi.dingtalk.com/robot/send?access_token=abc":        "https://oapi.dingtalk.com/robot/send?access_token=****",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=123-456": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=****",
		"https://open.feishu.cn/open-apis/bot/v2/hook/0f3a9c21-1234":   "https://open.feishu.cn/open-apis/bot/v2/hook/****",
		"https://hooks.example.com/notify/token123456":                 "https://hooks.example.com/notify/****",
		"": "",
	}
	for in, want := range cases {
		if got := MaskNotifyURL(in); got != want {
			t.Errorf("MaskNotifyURL(%q) = %q, want %q", in, got, want)
		}
	}
}
