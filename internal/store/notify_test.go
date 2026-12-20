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
