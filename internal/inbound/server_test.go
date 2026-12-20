package inbound

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/store"
)

type testEnv struct {
	srv       *Server
	st        *store.Store
	pipe      *pipeline.Deps
	evt       chan events.UiEvent
	now       time.Time
	changed   int32
	deployCfg string
	deployErr error
	newRunID  string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	evt := make(chan events.UiEvent, 32)
	pipe := pipeline.NewDeps(db, nil, evt, dir, filepath.Join(dir, "logs", "runs"))
	env := &testEnv{st: db, pipe: pipe, evt: evt, now: time.Unix(1_800_000_000, 0), newRunID: "newrun-12345678"}
	env.srv = New(Deps{
		Store: db,
		Pipe:  pipe,
		TriggerDeploy: func(configID string) (string, error) {
			env.deployCfg = configID
			if env.deployErr != nil {
				return "", env.deployErr
			}
			return env.newRunID, nil
		},
		OnChange: func() { atomic.AddInt32(&env.changed, 1) },
	})
	env.srv.now = func() time.Time { return env.now }
	return env
}

func (e *testEnv) post(t *testing.T, path string, body []byte, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func (e *testEnv) signedNotifyBody(t *testing.T, secret string, payload map[string]any, ts int64, badSig bool) ([]byte, map[string]string) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	sig := SignBody(secret, body)
	if badSig {
		sig = "sha256=" + strings.Repeat("0", 64)
	}
	return body, map[string]string{
		HeaderTimestamp: strconv.FormatInt(ts, 10),
		HeaderSignature: sig,
	}
}

// TestNotifySignatureAndStore 通用入站通知：验签/时间戳/参数校验、落通知记录、触发事件与刷新回调。
func TestNotifySignatureAndStore(t *testing.T) {
	env := newTestEnv(t)
	secret := "unit-test-secret"
	// 未配置密钥：拒绝
	body, hdr := env.signedNotifyBody(t, secret, map[string]any{"title": "x", "text": "y"}, env.now.Unix(), false)
	if rec, _ := env.post(t, "/callbacks/notify", body, hdr); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置密钥应返回 503，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if err := env.st.SetSetting(SettingSecret, secret); err != nil {
		t.Fatal(err)
	}

	// 合法请求（warn）：200 + 落库 + 事件 + OnChange
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "磁盘告警", "text": "/data 使用率 92%", "level": "warn"}, env.now.Unix()-10, false)
	rec, out := env.post(t, "/callbacks/notify", body, hdr)
	if rec.Code != http.StatusOK || out["ok"] != true {
		t.Fatalf("合法请求应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("响应缺少通知记录 id: %v", out)
	}
	lg, err := env.st.GetNotifyLog(id)
	if err != nil || lg == nil {
		t.Fatalf("读取入站通知记录失败: %v", err)
	}
	if lg.ChannelName != ChannelName || lg.Event != "inbound.message" || lg.Status != "success" || lg.Attempts != 1 {
		t.Errorf("入站记录字段异常: %+v", lg)
	}
	if lg.Title != "磁盘告警" || lg.Body != "/data 使用率 92%" {
		t.Errorf("入站记录标题/正文异常: %+v", lg)
	}
	if atomic.LoadInt32(&env.changed) != 1 {
		t.Errorf("OnChange 应被调用 1 次，实际 %d", atomic.LoadInt32(&env.changed))
	}
	select {
	case ev := <-env.evt:
		in, ok := ev.(events.InboundNotify)
		if !ok {
			t.Fatalf("事件类型应为 InboundNotify，实际 %T", ev)
		}
		if in.Title != "磁盘告警" || in.Level != "warn" || in.LogID != id {
			t.Errorf("InboundNotify 事件字段异常: %+v", in)
		}
	default:
		t.Fatal("未收到 InboundNotify 事件")
	}

	// 规则后缀路径也接受（兼容设计文档 /callbacks/notify/{rule_id}），缺省 level=info、仅 text 时标题默认「外部通知」
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"text": "仅正文"}, env.now.Unix(), false)
	rec, out = env.post(t, "/callbacks/notify/rule-1", body, hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("带 rule 后缀应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	lg2, _ := env.st.GetNotifyLog(out["id"].(string))
	if lg2 == nil || lg2.Title != "外部通知" {
		t.Errorf("缺省标题应为「外部通知」: %+v", lg2)
	}
	select {
	case ev := <-env.evt:
		if in, ok := ev.(events.InboundNotify); !ok || in.Level != "info" {
			t.Errorf("缺省 level 应为 info: %+v", ev)
		}
	default:
		t.Error("未收到第二条 InboundNotify 事件")
	}

	// 验签失败：401 invalid_signature，不落库
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "t", "text": "x"}, env.now.Unix(), true)
	rec, out = env.post(t, "/callbacks/notify", body, hdr)
	if rec.Code != http.StatusUnauthorized || out["error"] != "invalid_signature" {
		t.Fatalf("错误签名应 401 invalid_signature，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 时间戳过期：401 timestamp_out_of_range
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "t", "text": "x"}, env.now.Unix()-TimestampSkew-1, false)
	rec, out = env.post(t, "/callbacks/notify", body, hdr)
	if rec.Code != http.StatusUnauthorized || out["error"] != "timestamp_out_of_range" {
		t.Fatalf("过期时间戳应 401 timestamp_out_of_range，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 标题与正文均空：400
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "  ", "text": " "}, env.now.Unix(), false)
	if rec, out = env.post(t, "/callbacks/notify", body, hdr); rec.Code != http.StatusBadRequest || out["error"] != "title_or_text_required" {
		t.Fatalf("空内容应 400 title_or_text_required，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 非法 level：400
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "t", "text": "x", "level": "fatal"}, env.now.Unix(), false)
	if rec, out = env.post(t, "/callbacks/notify", body, hdr); rec.Code != http.StatusBadRequest || out["error"] != "invalid_level" {
		t.Fatalf("非法 level 应 400 invalid_level，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 非法 JSON：400
	body, hdr = env.signedNotifyBody(t, secret, map[string]any{"title": "t"}, env.now.Unix(), false)
	badBody := []byte("{not-json")
	hdr[HeaderSignature] = SignBody(secret, badBody)
	if rec, out = env.post(t, "/callbacks/notify", badBody, hdr); rec.Code != http.StatusBadRequest || out["error"] != "invalid_json" {
		t.Fatalf("非法 JSON 应 400 invalid_json，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 验证失败/非法请求不应新增通知记录
	logs, _ := env.st.ListNotifyLogs(50, "")
	if len(logs) != 2 {
		t.Errorf("通知记录应只有 2 条成功入站记录，实际 %d", len(logs))
	}
	// 非 POST：405；未知路径：404
	req := httptest.NewRequest(http.MethodGet, "/callbacks/notify", nil)
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET 应 405，实际 %d", rec.Code)
	}
	if rec, _ = env.post(t, "/unknown", []byte("{}"), nil); rec.Code != http.StatusNotFound {
		t.Errorf("未知路径应 404，实际 %d", rec.Code)
	}
}

func (e *testEnv) imBody(t *testing.T, action, runID, token string, expires int64) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"action": action, "run_id": runID, "expires": expires, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestIMCancelRunTokenOnce IM 卡片回调 cancel_run：token 校验、一次性消费、过期与白名单。
func TestIMCancelRunTokenOnce(t *testing.T) {
	env := newTestEnv(t)
	ch := &model.NotifyChannel{Name: "发布群", Kind: model.NotifyKindFeishu, Enabled: true}
	if err := env.st.SaveNotifyChannel(ch, "https://example.com/hook", "channel-secret", false); err != nil {
		t.Fatal(err)
	}
	runID := "run-12345678"
	var cancelled atomic.Bool
	env.pipe.RegisterStop(runID, func() { cancelled.Store(true) })
	exp := env.now.Unix() + 600
	token := ActionToken("channel-secret", ch.ID, runID, ActionCancelRun, exp)
	path := "/callbacks/im/" + ch.ID

	// 动作不在白名单
	body := env.imBody(t, "delete_all", runID, token, exp)
	if rec, out := env.post(t, path, body, nil); rec.Code != http.StatusBadRequest || out["error"] != "action_not_allowed" {
		t.Fatalf("非法动作应 400 action_not_allowed，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 过期 token
	expOld := env.now.Unix() - 1
	body = env.imBody(t, ActionCancelRun, runID, ActionToken("channel-secret", ch.ID, runID, ActionCancelRun, expOld), expOld)
	if rec, out := env.post(t, path, body, nil); rec.Code != http.StatusGone || out["error"] != "token_expired" {
		t.Fatalf("过期 token 应 410 token_expired，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 有效期过长
	expFar := env.now.Unix() + MaxActionTTL + 10
	body = env.imBody(t, ActionCancelRun, runID, ActionToken("channel-secret", ch.ID, runID, ActionCancelRun, expFar), expFar)
	if rec, out := env.post(t, path, body, nil); rec.Code != http.StatusBadRequest || out["error"] != "expires_too_far" {
		t.Fatalf("有效期过长应 400 expires_too_far，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 错误 token
	body = env.imBody(t, ActionCancelRun, runID, strings.Repeat("ab", 32), exp)
	if rec, out := env.post(t, path, body, nil); rec.Code != http.StatusUnauthorized || out["error"] != "invalid_token" {
		t.Fatalf("错误 token 应 401 invalid_token，实际 %d %s", rec.Code, rec.Body.String())
	}
	if cancelled.Load() {
		t.Fatal("校验失败不应取消运行")
	}
	// 合法：取消运行
	body = env.imBody(t, ActionCancelRun, runID, token, exp)
	rec, out := env.post(t, path, body, nil)
	if rec.Code != http.StatusOK || out["ok"] != true {
		t.Fatalf("合法 cancel_run 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !cancelled.Load() {
		t.Fatal("cancel_run 应触发运行取消")
	}
	// 重放同一 token：409 token_used
	if rec, out = env.post(t, path, body, nil); rec.Code != http.StatusConflict || out["error"] != "token_used" {
		t.Fatalf("重放 token 应 409 token_used，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 已结束的运行（未登记 stop）：409 run_not_active
	run2 := "run-finished"
	body = env.imBody(t, ActionCancelRun, run2, ActionToken("channel-secret", ch.ID, run2, ActionCancelRun, exp), exp)
	if rec, out = env.post(t, path, body, nil); rec.Code != http.StatusConflict || out["error"] != "run_not_active" {
		t.Fatalf("运行未活跃应 409 run_not_active，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 未知渠道：404
	if rec, out = env.post(t, "/callbacks/im/no-such-channel", env.imBody(t, ActionCancelRun, runID, token, exp), nil); rec.Code != http.StatusNotFound || out["error"] != "channel_not_found" {
		t.Fatalf("未知渠道应 404 channel_not_found，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestIMRedeployAndViewLog redeploy 触发重新部署；view_log 返回日志路径并通知 GUI 打开。
func TestIMRedeployAndViewLog(t *testing.T) {
	env := newTestEnv(t)
	ch := &model.NotifyChannel{Name: "运维群", Kind: model.NotifyKindDingTalk, Enabled: true}
	if err := env.st.SaveNotifyChannel(ch, "https://example.com/ding", "ch-key", false); err != nil {
		t.Fatal(err)
	}
	if err := env.st.UpsertConfig(&model.DeployConfig{ID: "cfg-1", Name: "cmdb", BuildType: "maven"}); err != nil {
		t.Fatal(err)
	}
	runID, err := env.st.CreateRun("cfg-1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	_ = env.st.SetRunLogPath(runID, filepath.Join("logs", "runs", runID+".log"))
	exp := env.now.Unix() + 300
	path := "/callbacks/im/" + ch.ID

	// redeploy
	tok := ActionToken("ch-key", ch.ID, runID, ActionRedeploy, exp)
	rec, out := env.post(t, path, env.imBody(t, ActionRedeploy, runID, tok, exp), nil)
	if rec.Code != http.StatusOK || out["ok"] != true || out["run_id"] != env.newRunID {
		t.Fatalf("redeploy 应 200 并返回新 run_id，实际 %d %s", rec.Code, rec.Body.String())
	}
	if env.deployCfg != "cfg-1" {
		t.Errorf("redeploy 应按原运行配置 cfg-1 触发，实际 %q", env.deployCfg)
	}
	// redeploy 触发失败：500
	run2, _ := env.st.CreateRun("cfg-1", "manual")
	env.deployErr = errBoom{}
	tok2 := ActionToken("ch-key", ch.ID, run2, ActionRedeploy, exp)
	if rec, out = env.post(t, path, env.imBody(t, ActionRedeploy, run2, tok2, exp), nil); rec.Code != http.StatusInternalServerError || out["error"] != "deploy_failed" {
		t.Fatalf("redeploy 失败应 500 deploy_failed，实际 %d %s", rec.Code, rec.Body.String())
	}
	env.deployErr = nil

	// view_log：返回 log_path，并发送 OpenRunLog 事件
	// 清掉可能残留的事件
	for len(env.evt) > 0 {
		<-env.evt
	}
	tok3 := ActionToken("ch-key", ch.ID, runID, ActionViewLog, exp)
	rec, out = env.post(t, path, env.imBody(t, ActionViewLog, runID, tok3, exp), nil)
	if rec.Code != http.StatusOK || out["ok"] != true {
		t.Fatalf("view_log 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if lp, _ := out["log_path"].(string); !strings.HasSuffix(lp, runID+".log") {
		t.Errorf("view_log log_path 异常: %v", out["log_path"])
	}
	select {
	case ev := <-env.evt:
		op, ok := ev.(events.OpenRunLog)
		if !ok || op.ConfigID != "cfg-1" || op.RunID != runID {
			t.Errorf("应收到 OpenRunLog{cfg-1,%s}，实际 %#v", runID, ev)
		}
	default:
		t.Fatal("view_log 未发送 OpenRunLog 事件")
	}

	// 运行不存在：404 run_not_found
	tok4 := ActionToken("ch-key", ch.ID, "no-such-run", ActionViewLog, exp)
	if rec, out = env.post(t, path, env.imBody(t, ActionViewLog, "no-such-run", tok4, exp), nil); rec.Code != http.StatusNotFound || out["error"] != "run_not_found" {
		t.Fatalf("运行不存在应 404 run_not_found，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 渠道无加签密钥时回退全局入站密钥
	ch2 := &model.NotifyChannel{Name: "无密钥群", Kind: model.NotifyKindFeishu, Enabled: true}
	if err := env.st.SaveNotifyChannel(ch2, "https://example.com/hook2", "", false); err != nil {
		t.Fatal(err)
	}
	if err := env.st.SetSetting(SettingSecret, "global-inbound-secret"); err != nil {
		t.Fatal(err)
	}
	tok5 := ActionToken("global-inbound-secret", ch2.ID, runID, ActionViewLog, exp)
	if rec, out = env.post(t, "/callbacks/im/"+ch2.ID, env.imBody(t, ActionViewLog, runID, tok5, exp), nil); rec.Code != http.StatusOK {
		t.Fatalf("回退全局入站密钥应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
}

type errBoom struct{}

func (errBoom) Error() string { return "boom" }

// TestReloadLifecycle 按设置启停监听：默认关闭；非法端口报错并回传状态；启用后真实监听并可切端口。
func TestReloadLifecycle(t *testing.T) {
	env := newTestEnv(t)
	// 默认关闭
	if err := env.srv.Reload(); err != nil {
		t.Fatalf("默认关闭 Reload 不应报错: %v", err)
	}
	if env.srv.Addr() != "" {
		t.Fatalf("默认关闭不应监听，Addr=%q", env.srv.Addr())
	}
	ev := (<-env.evt).(events.InboundStatus)
	if ev.Enabled || ev.Addr != "" || ev.Err != "" {
		t.Errorf("关闭状态事件异常: %+v", ev)
	}

	// 非法端口
	_ = env.st.SetSetting(SettingEnabled, "1")
	_ = env.st.SetSetting(SettingPort, "99999")
	if err := env.srv.Reload(); err == nil {
		t.Fatal("非法端口应报错")
	}
	ev = (<-env.evt).(events.InboundStatus)
	if !ev.Enabled || ev.Err == "" {
		t.Errorf("非法端口状态事件异常: %+v", ev)
	}
	if env.srv.Addr() != "" {
		t.Errorf("非法端口不应处于监听状态: %q", env.srv.Addr())
	}

	// 选两个空闲端口（可能存在极小竞态，仅测试用）
	freePort := func() (int, int) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port, port
	}
	p1, _ := freePort()
	_ = env.st.SetSetting(SettingSecret, "s3cret")
	_ = env.st.SetSetting(SettingPort, strconv.Itoa(p1))
	if err := env.srv.Reload(); err != nil {
		t.Fatalf("启用监听失败: %v", err)
	}
	addr1 := env.srv.Addr()
	if addr1 != "127.0.0.1:"+strconv.Itoa(p1) {
		t.Fatalf("监听地址异常: %q", addr1)
	}
	ev = (<-env.evt).(events.InboundStatus)
	if !ev.Enabled || ev.Addr != addr1 || ev.Err != "" {
		t.Errorf("启用状态事件异常: %+v", ev)
	}
	t.Cleanup(func() { env.srv.Stop() })

	// 真实请求：错误签名返回 401
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr1+"/callbacks/notify", strings.NewReader(`{"title":"t","text":"x"}`))
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set(HeaderSignature, "sha256=bad")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求本地监听失败: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误签名应 401，实际 %d", resp.StatusCode)
	}

	// 同地址重复 Reload：幂等，不重启监听
	if err := env.srv.Reload(); err != nil || env.srv.Addr() != addr1 {
		t.Fatalf("同地址 Reload 应幂等: err=%v addr=%q", err, env.srv.Addr())
	}
	// 切换端口
	p2, _ := freePort()
	_ = env.st.SetSetting(SettingPort, strconv.Itoa(p2))
	if err := env.srv.Reload(); err != nil {
		t.Fatalf("切换端口失败: %v", err)
	}
	if env.srv.Addr() != "127.0.0.1:"+strconv.Itoa(p2) {
		t.Fatalf("切换端口后地址异常: %q", env.srv.Addr())
	}
	// 关闭
	_ = env.st.SetSetting(SettingEnabled, "0")
	if err := env.srv.Reload(); err != nil {
		t.Fatalf("关闭监听失败: %v", err)
	}
	if env.srv.Addr() != "" {
		t.Fatalf("关闭后不应监听: %q", env.srv.Addr())
	}
	// 连旧端口应失败
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(p2), 300*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("关闭后端口仍可连接")
	}
}

func TestGenerateSecretAndParsePort(t *testing.T) {
	s, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 64 {
		t.Fatalf("密钥应为 64 位 hex，实际 %d 位: %q", len(s), s)
	}
	s2, _ := GenerateSecret()
	if s == s2 {
		t.Fatal("两次生成的密钥不应相同")
	}
	if _, err := ParsePort("8787"); err != nil {
		t.Errorf("8787 应合法: %v", err)
	}
	for _, bad := range []string{"", "0", "65536", "-1", "abc", "80 80"} {
		if _, err := ParsePort(bad); err == nil {
			t.Errorf("端口 %q 应判为非法", bad)
		}
	}
}
