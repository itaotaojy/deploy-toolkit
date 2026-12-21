package backend

import (
	"net/url"
	"path/filepath"
	"testing"

	"deploy-toolkit-go/internal/inbound"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/store"
)

func TestNotifyActionLinks(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "dtk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b := &Backend{Deps: &pipeline.Deps{Store: st}}
	if err := st.UpsertConfig(&model.DeployConfig{ID: "cfg-1", Name: "cmdb"}); err != nil {
		t.Fatal(err)
	}
	runID, err := st.CreateRun("cfg-1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRun(runID, false, "boom"); err != nil {
		t.Fatal(err)
	}
	ch := &model.NotifyChannel{Name: "飞书群", Kind: model.NotifyKindFeishu, Enabled: true}
	if err := st.SaveNotifyChannel(ch, "https://example.com/hook", "", false); err != nil {
		t.Fatal(err)
	}
	req := notify.ActionRequest{ChannelID: ch.ID, ChannelKind: model.NotifyKindFeishu, RunID: runID, Event: notify.EventRunFailed}

	// 入站未启用：不发按钮
	if got := b.notifyActionLinks(req); len(got) != 0 {
		t.Fatalf("入站未启用不应生成按钮: %+v", got)
	}
	_ = st.SetSetting(inbound.SettingEnabled, "1")
	_ = st.SetSetting(inbound.SettingPublicURL, "https://dtk.example.com/")
	_ = st.SetSetting(inbound.SettingSecret, "global-secret")

	actions := b.notifyActionLinks(req)
	if len(actions) != 2 {
		t.Fatalf("已结束运行应生成 2 个按钮（重新部署/查看日志），实际 %+v", actions)
	}
	if actions[0].Label != "重新部署" || actions[1].Label != "查看日志" {
		t.Fatalf("按钮顺序/文案异常: %+v", actions)
	}
	u, err := url.Parse(actions[1].URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "dtk.example.com" || u.Path != "/callbacks/im/"+ch.ID {
		t.Fatalf("按钮 URL 异常: %s", actions[1].URL)
	}
	q := u.Query()
	if q.Get("action") != inbound.ActionViewLog || q.Get("run_id") != runID {
		t.Fatalf("按钮参数异常: %v", q)
	}
	if q.Get("token") != inbound.ActionToken("global-secret", ch.ID, runID, inbound.ActionViewLog, mustInt64(t, q.Get("expires"))) {
		t.Fatalf("按钮 token 与入站校验算法不一致")
	}

	// 运行中：额外提供取消运行按钮
	run2, err := st.CreateRun("cfg-1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	req.RunID = run2
	actions = b.notifyActionLinks(req)
	if len(actions) != 3 || actions[0].Label != "取消运行" {
		t.Fatalf("运行中应含取消按钮: %+v", actions)
	}
}

func mustInt64(t *testing.T, s string) int64 {
	t.Helper()
	var n int64
	for i := 0; i < len(s); i++ {
		n = n*10 + int64(s[i]-'0')
	}
	return n
}
