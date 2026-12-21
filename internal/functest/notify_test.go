package functest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/store"
)

type capturedReq struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

type mockResponder func(call int, req *capturedReq) (status int, body string)

type mockServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reqs  []capturedReq
	calls atomic.Int32
	resp  mockResponder
}

func newMockServer(t *testing.T, resp mockResponder) *mockServer {
	t.Helper()
	m := &mockServer{resp: resp}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c := int(m.calls.Add(1))
		cap := capturedReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body}
		m.mu.Lock()
		m.reqs = append(m.reqs, cap)
		m.mu.Unlock()
		status, respBody := 200, ""
		if m.resp != nil {
			status, respBody = m.resp(c, &cap)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockServer) Requests() []capturedReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedReq(nil), m.reqs...)
}

// saveTestChannel 保存一个已加密通知渠道并返回 ID。
func saveTestChannel(t *testing.T, st *store.Store, name, kind, rawURL, secret, format string, atAll, enabled bool) string {
	t.Helper()
	ch := &model.NotifyChannel{Name: name, Kind: kind, MsgFormat: format, AtAll: atAll, Enabled: enabled}
	if err := st.SaveNotifyChannel(ch, rawURL, secret, false); err != nil {
		t.Fatalf("SaveNotifyChannel(%s): %v", name, err)
	}
	if ch.ID == "" {
		t.Fatalf("SaveNotifyChannel(%s) 未返回 ID", name)
	}
	return ch.ID
}

// sendStored 从存储中取出渠道明文并发送（模拟 Dispatcher 的发送路径）。
func sendStored(st *store.Store, channelID, title, text string) (notify.SendResult, error) {
	ch, err := st.GetNotifyChannel(channelID)
	if err != nil || ch == nil {
		return notify.SendResult{}, fmt.Errorf("GetNotifyChannel: %w", err)
	}
	rawURL, secret, err := st.GetNotifyChannelSecret(channelID)
	if err != nil {
		return notify.SendResult{}, err
	}
	return notify.SendChannel(context.Background(), notify.Channel{
		ID: ch.ID, Name: ch.Name, Kind: ch.Kind, URL: rawURL, Secret: secret,
		MsgFormat: ch.MsgFormat, AtAll: ch.AtAll,
	}, title, text)
}

func logsByRun(st *store.Store, runID string) []model.NotifyLog {
	list, _ := st.ListNotifyLogs(200, "")
	var out []model.NotifyLog
	for _, l := range list {
		if l.RunID == runID {
			out = append(out, l)
		}
	}
	return out
}

func asSendError(err error) (*notify.SendError, bool) {
	var se *notify.SendError
	if errors.As(err, &se) {
		return se, true
	}
	return nil, false
}

func TestFT4_01_ChannelCrudEncryptionMask(t *testing.T) {
	dir := t.TempDir()
	st, dbPath := newStoreFile(t, dir)
	const token = "TOKEN-123456-abcdef"
	const secret = "SEC-xyz-987654"
	rawURL := "https://oapi.dingtalk.com/robot/send?access_token=" + token

	id := saveTestChannel(t, st, "运维群", model.NotifyKindDingTalk, rawURL, secret, "markdown", true, true)
	list, err := st.ListNotifyChannels()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListNotifyChannels=%v err=%v", list, err)
	}
	ch := list[0]
	if ch.ID != id || ch.Name != "运维群" || ch.Kind != model.NotifyKindDingTalk || ch.MsgFormat != "markdown" || !ch.AtAll || !ch.Enabled || !ch.HasSecret {
		t.Fatalf("渠道读回不一致: %+v", ch)
	}
	if strings.Contains(ch.URLMask, token) || !strings.Contains(ch.URLMask, "access_token=****") {
		t.Fatalf("URLMask 脱敏不正确: %q", ch.URLMask)
	}
	gotURL, gotSecret, err := st.GetNotifyChannelSecret(id)
	if err != nil || gotURL != rawURL || gotSecret != secret {
		t.Fatalf("GetNotifyChannelSecret=%q,%q err=%v", gotURL, gotSecret, err)
	}
	// 数据库文件与 WAL 中不得出现明文 token / secret
	for _, p := range []string{dbPath, dbPath + "-wal"} {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			continue
		}
		if strings.Contains(string(raw), token) || strings.Contains(string(raw), secret) {
			t.Fatalf("数据库文件 %s 中出现通知渠道明文", p)
		}
	}

	// 编辑：URL 与 secret 留空 → 保留原值；其余字段更新
	upd := &model.NotifyChannel{ID: id, Name: "运维群-改", Kind: model.NotifyKindDingTalk, MsgFormat: "text", AtAll: false, Enabled: false}
	if err := st.SaveNotifyChannel(upd, "", "", false); err != nil {
		t.Fatalf("更新渠道: %v", err)
	}
	list, _ = st.ListNotifyChannels()
	if len(list) != 1 || list[0].Name != "运维群-改" || list[0].MsgFormat != "text" || list[0].AtAll || list[0].Enabled || !list[0].HasSecret {
		t.Fatalf("更新后渠道不一致: %+v", list)
	}
	if u, s, _ := st.GetNotifyChannelSecret(id); u != rawURL || s != secret {
		t.Fatalf("留空编辑不应覆盖原 URL/secret，实际 %q,%q", u, s)
	}

	// 只更新 secret
	upd2 := &model.NotifyChannel{ID: id, Name: "运维群-改", Kind: model.NotifyKindDingTalk, MsgFormat: "text", Enabled: true}
	if err := st.SaveNotifyChannel(upd2, "", "new-secret", false); err != nil {
		t.Fatalf("更新 secret: %v", err)
	}
	if u, s, _ := st.GetNotifyChannelSecret(id); u != rawURL || s != "new-secret" {
		t.Fatalf("secret 更新失败: %q,%q", u, s)
	}

	// clearSecret 清除密钥
	upd3 := &model.NotifyChannel{ID: id, Name: "运维群-改", Kind: model.NotifyKindDingTalk, MsgFormat: "text", Enabled: true}
	if err := st.SaveNotifyChannel(upd3, "", "", true); err != nil {
		t.Fatalf("清除 secret: %v", err)
	}
	if got, _ := st.GetNotifyChannel(id); got == nil || got.HasSecret {
		t.Fatalf("clearSecret 后 HasSecret 应为 false: %+v", got)
	}
	if _, s, _ := st.GetNotifyChannelSecret(id); s != "" {
		t.Fatalf("clearSecret 后 secret 应为空: %q", s)
	}

	// 启用/停用切换与删除
	if err := st.SetNotifyChannelEnabled(id, false); err != nil {
		t.Fatalf("SetNotifyChannelEnabled: %v", err)
	}
	if got, _ := st.GetNotifyChannel(id); got == nil || got.Enabled {
		t.Fatalf("停用失败: %+v", got)
	}
	if err := st.DeleteNotifyChannel(id); err != nil {
		t.Fatalf("DeleteNotifyChannel: %v", err)
	}
	if list, _ := st.ListNotifyChannels(); len(list) != 0 {
		t.Fatalf("删除后仍存在: %+v", list)
	}
	if _, _, err := st.GetNotifyChannelSecret(id); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("已删除渠道读取密钥应报不存在: %v", err)
	}
	// 删除幂等：重复删除不报错，查询返回不存在
	if err := st.DeleteNotifyChannel(id); err != nil {
		t.Fatalf("重复删除渠道应幂等无错误: %v", err)
	}
	if got, err := st.GetNotifyChannel(id); err != nil || got != nil {
		t.Fatalf("删除后 GetNotifyChannel 应为 nil,nil: got=%+v err=%v", got, err)
	}
}

func TestFT4_02_DingTalkPayloadAndSign(t *testing.T) {
	m := newMockServer(t, func(call int, req *capturedReq) (int, string) {
		return 200, `{"errcode":0,"errmsg":"ok"}`
	})
	st := newStore(t)
	const secret = "SECdingtalk"
	id := saveTestChannel(t, st, "钉钉群", model.NotifyKindDingTalk, m.srv.URL+"/robot/send?access_token=abc", secret, "text", true, true)
	res, err := sendStored(st, id, "部署失败", "第一行\n第二行")
	if err != nil {
		t.Fatalf("SendChannel text: %v", err)
	}
	if res.Provider != "钉钉" || res.Status != 200 || res.BizCode != "" || res.DurationMS < 0 {
		t.Fatalf("SendResult 不一致: %+v", res)
	}
	reqs := m.Requests()
	if len(reqs) != 1 {
		t.Fatalf("请求数=%d", len(reqs))
	}
	r := reqs[0]
	if r.Path != "/robot/send" || r.Query.Get("access_token") != "abc" {
		t.Fatalf("请求路径/access_token 不一致: %s?%s", r.Path, r.Query.Encode())
	}
	ts := r.Query.Get("timestamp")
	if ts == "" || r.Query.Get("sign") == "" {
		t.Fatalf("缺少 timestamp/sign 查询参数: %v", r.Query)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if r.Query.Get("sign") != wantSign {
		t.Fatalf("钉钉签名不一致: got=%s want=%s", r.Query.Get("sign"), wantSign)
	}
	var payload map[string]any
	if err := json.Unmarshal(r.Body, &payload); err != nil {
		t.Fatalf("payload JSON: %v", err)
	}
	if payload["msgtype"] != "text" {
		t.Fatalf("msgtype=%v", payload["msgtype"])
	}
	text := payload["text"].(map[string]any)
	if text["content"] != "部署失败\n第一行\n第二行" {
		t.Fatalf("text.content=%q", text["content"])
	}
	at := payload["at"].(map[string]any)
	if at["isAtAll"] != true {
		t.Fatalf("at.isAtAll 应为 true: %v", at)
	}

	// markdown 格式 + 不 @所有人
	id2 := saveTestChannel(t, st, "钉钉群2", model.NotifyKindDingTalk, m.srv.URL+"/robot/send", "", "markdown", false, true)
	if _, err := sendStored(st, id2, "部署成功", "全部主机成功"); err != nil {
		t.Fatalf("SendChannel markdown: %v", err)
	}
	reqs = m.Requests()
	if len(reqs) != 2 {
		t.Fatalf("请求数=%d", len(reqs))
	}
	r2 := reqs[1]
	if r2.Query.Get("sign") != "" || r2.Query.Get("timestamp") != "" {
		t.Fatalf("未配置密钥时不应附带签名参数: %v", r2.Query)
	}
	var p2 map[string]any
	_ = json.Unmarshal(r2.Body, &p2)
	if p2["msgtype"] != "markdown" {
		t.Fatalf("msgtype=%v", p2["msgtype"])
	}
	md := p2["markdown"].(map[string]any)
	if md["title"] != "部署成功" || !strings.Contains(md["text"].(string), "### 部署成功") || !strings.Contains(md["text"].(string), "全部主机成功") {
		t.Fatalf("markdown 内容不一致: %v", md)
	}
	if _, hasAt := p2["at"]; hasAt {
		t.Fatalf("AtAll=false 时不应携带 at 字段: %v", p2["at"])
	}
}

func TestFT4_03_WeComPayload(t *testing.T) {
	m := newMockServer(t, func(call int, req *capturedReq) (int, string) {
		return 200, `{"errcode":0,"errmsg":"ok"}`
	})
	st := newStore(t)
	id := saveTestChannel(t, st, "企微群", model.NotifyKindWeCom, m.srv.URL+"/cgi-bin/webhook/send?key=k1", "", "text", true, true)
	res, err := sendStored(st, id, "部署失败", "详情内容")
	if err != nil {
		t.Fatalf("SendChannel wecom text: %v", err)
	}
	if res.Provider != "企业微信" || res.Status != 200 {
		t.Fatalf("SendResult 不一致: %+v", res)
	}
	reqs := m.Requests()
	var p map[string]any
	_ = json.Unmarshal(reqs[0].Body, &p)
	if p["msgtype"] != "text" {
		t.Fatalf("msgtype=%v", p["msgtype"])
	}
	text := p["text"].(map[string]any)
	if text["content"] != "部署失败\n详情内容" {
		t.Fatalf("text.content=%q", text["content"])
	}
	ml := text["mentioned_list"].([]any)
	if len(ml) != 1 || ml[0] != "@all" {
		t.Fatalf("mentioned_list=%v", ml)
	}

	// markdown 格式
	id2 := saveTestChannel(t, st, "企微群2", model.NotifyKindWeCom, m.srv.URL+"/cgi-bin/webhook/send?key=k2", "", "markdown", true, true)
	if _, err := sendStored(st, id2, "部署成功", "详情内容"); err != nil {
		t.Fatalf("SendChannel wecom markdown: %v", err)
	}
	reqs = m.Requests()
	var p2 map[string]any
	_ = json.Unmarshal(reqs[1].Body, &p2)
	if p2["msgtype"] != "markdown" {
		t.Fatalf("msgtype=%v", p2["msgtype"])
	}
	md := p2["markdown"].(map[string]any)
	if md["content"] != "### 部署成功\n\n详情内容" {
		t.Fatalf("markdown.content=%q", md["content"])
	}
}

func TestFT4_04_FeishuPayloadAndSign(t *testing.T) {
	m := newMockServer(t, func(call int, req *capturedReq) (int, string) {
		return 200, `{"code":0,"msg":"success"}`
	})
	st := newStore(t)
	const secret = "SECfeishu"
	id := saveTestChannel(t, st, "飞书群", model.NotifyKindFeishu, m.srv.URL+"/open-apis/bot/v2/hook/xxx", secret, "text", true, true)
	res, err := sendStored(st, id, "部署失败", "详情内容")
	if err != nil {
		t.Fatalf("SendChannel feishu text: %v", err)
	}
	if res.Provider != "飞书" || res.Status != 200 {
		t.Fatalf("SendResult 不一致: %+v", res)
	}
	reqs := m.Requests()
	var p map[string]any
	_ = json.Unmarshal(reqs[0].Body, &p)
	if p["msg_type"] != "text" {
		t.Fatalf("msg_type=%v", p["msg_type"])
	}
	content := p["content"].(map[string]any)
	if content["text"] != "<at user_id=\"all\">所有人</at> 部署失败\n详情内容" {
		t.Fatalf("content.text=%q", content["text"])
	}
	ts := fmt.Sprint(p["timestamp"])
	sign := fmt.Sprint(p["sign"])
	if ts == "" || sign == "" || ts == "<nil>" || sign == "<nil>" {
		t.Fatalf("缺少 timestamp/sign: %v", p)
	}
	mac := hmac.New(sha256.New, []byte(ts+"\n"+secret))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if sign != want {
		t.Fatalf("飞书签名不一致: got=%s want=%s", sign, want)
	}

	// markdown → interactive 卡片
	id2 := saveTestChannel(t, st, "飞书群2", model.NotifyKindFeishu, m.srv.URL+"/open-apis/bot/v2/hook/yyy", "", "markdown", true, true)
	if _, err := sendStored(st, id2, "部署成功", "全部成功"); err != nil {
		t.Fatalf("SendChannel feishu markdown: %v", err)
	}
	reqs = m.Requests()
	var p2 map[string]any
	_ = json.Unmarshal(reqs[1].Body, &p2)
	if p2["msg_type"] != "interactive" {
		t.Fatalf("msg_type=%v", p2["msg_type"])
	}
	card := p2["card"].(map[string]any)
	header := card["header"].(map[string]any)
	if header["title"].(map[string]any)["content"] != "部署成功" {
		t.Fatalf("card.header.title=%v", header["title"])
	}
	elems := card["elements"].([]any)
	mdText := elems[0].(map[string]any)["text"].(map[string]any)["content"].(string)
	if mdText != "### 部署成功\n\n全部成功\n<at id=all></at>" {
		t.Fatalf("card markdown 内容=%q", mdText)
	}
}

func TestFT4_05_WebhookPayloadAndHMAC(t *testing.T) {
	m := newMockServer(t, func(call int, req *capturedReq) (int, string) {
		return 200, `{"ok":true}`
	})
	st := newStore(t)
	const secret = "webhook-secret"
	id := saveTestChannel(t, st, "自定义机器人", model.NotifyKindWebhook, m.srv.URL+"/hook", secret, "markdown", true, true)
	res, err := sendStored(st, id, "部署失败", "详情内容")
	if err != nil {
		t.Fatalf("SendChannel webhook: %v", err)
	}
	if res.Provider != "Webhook" || res.Status != 200 {
		t.Fatalf("SendResult 不一致: %+v", res)
	}
	reqs := m.Requests()
	r := reqs[0]
	if r.Method != http.MethodPost || r.Path != "/hook" {
		t.Fatalf("请求=%s %s", r.Method, r.Path)
	}
	tsHdr := r.Header.Get("X-DTK-Timestamp")
	sigHdr := r.Header.Get("X-DTK-Signature")
	if tsHdr == "" || sigHdr == "" {
		t.Fatalf("缺少签名头: %v", r.Header)
	}
	ts, err := strconv.ParseInt(tsHdr, 10, 64)
	if err != nil || time.Since(time.Unix(ts, 0)).Abs() > time.Minute {
		t.Fatalf("X-DTK-Timestamp 非法或过期: %q", tsHdr)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(r.Body)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if sigHdr != wantSig {
		t.Fatalf("Webhook 签名不一致: got=%s want=%s", sigHdr, wantSig)
	}
	var p map[string]any
	if err := json.Unmarshal(r.Body, &p); err != nil {
		t.Fatalf("payload JSON: %v", err)
	}
	if p["event"] != "notify" || p["title"] != "部署失败" || p["msg_format"] != "markdown" || p["at_all"] != true {
		t.Fatalf("payload 基础字段不一致: %v", p)
	}
	if p["text"] != "### 部署失败\n\n详情内容" || p["content"] != "### 部署失败\n\n详情内容" {
		t.Fatalf("payload text/content 不一致: %v", p)
	}
}

func TestFT4_06_NonRetryableAndRetryableErrors(t *testing.T) {
	st := newStore(t)
	// 400：不可重试
	m400 := newMockServer(t, func(int, *capturedReq) (int, string) { return 400, `{"error":"bad request"}` })
	id := saveTestChannel(t, st, "400", model.NotifyKindWebhook, m400.srv.URL, "", "text", false, true)
	_, err := sendStored(st, id, "t", "b")
	se, ok := asSendError(err)
	if !ok || se.Status != 400 || se.Retryable {
		t.Fatalf("400 应返回不可重试 SendError: %#v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("错误文案应含 HTTP 400: %v", err)
	}

	// 钉钉业务码错误：不可重试，BizCode 保留
	ding := newMockServer(t, func(int, *capturedReq) (int, string) {
		return 200, `{"errcode":310000,"errmsg":"sign not match"}`
	})
	id2 := saveTestChannel(t, st, "ding-biz", model.NotifyKindDingTalk, ding.srv.URL, "sec", "text", false, true)
	_, err = sendStored(st, id2, "t", "b")
	se, ok = asSendError(err)
	if !ok || se.BizCode != "310000" || se.Retryable {
		t.Fatalf("钉钉业务错误应 BizCode=310000 且不可重试: %#v", err)
	}
	if !strings.Contains(err.Error(), "310000") || !strings.Contains(err.Error(), "sign not match") {
		t.Fatalf("钉钉业务错误文案不完整: %v", err)
	}

	// 企微业务码错误
	wecom := newMockServer(t, func(int, *capturedReq) (int, string) {
		return 200, `{"errcode":93000,"errmsg":"invalid webhook url"}`
	})
	id3 := saveTestChannel(t, st, "wecom-biz", model.NotifyKindWeCom, wecom.srv.URL, "", "text", false, true)
	_, err = sendStored(st, id3, "t", "b")
	se, ok = asSendError(err)
	if !ok || se.BizCode != "93000" || se.Retryable {
		t.Fatalf("企微业务错误应 BizCode=93000 且不可重试: %#v", err)
	}

	// 飞书业务码错误与 StatusCode=0 成功
	feishu := newMockServer(t, func(call int, _ *capturedReq) (int, string) {
		if call == 1 {
			return 200, `{"code":19021,"msg":"sign match fail"}`
		}
		return 200, `{"StatusCode":0,"StatusMessage":"success"}`
	})
	id4 := saveTestChannel(t, st, "feishu-biz", model.NotifyKindFeishu, feishu.srv.URL, "sec", "text", false, true)
	_, err = sendStored(st, id4, "t", "b")
	se, ok = asSendError(err)
	if !ok || se.BizCode != "19021" || se.Retryable {
		t.Fatalf("飞书业务错误应 BizCode=19021 且不可重试: %#v", err)
	}
	if _, err := sendStored(st, id4, "t", "b"); err != nil {
		t.Fatalf("飞书 StatusCode=0 应视为成功: %v", err)
	}

	// 429 / 5xx：可重试
	for _, code := range []int{429, 500, 503} {
		ms := newMockServer(t, func(int, *capturedReq) (int, string) { return code, `busy` })
		cid := saveTestChannel(t, st, fmt.Sprintf("retry-%d", code), model.NotifyKindWebhook, ms.srv.URL, "", "text", false, true)
		_, err := sendStored(st, cid, "t", "b")
		se, ok := asSendError(err)
		if !ok || !se.Retryable || se.Status != code {
			t.Fatalf("HTTP %d 应可重试: %#v", code, err)
		}
	}

	// 空地址 / 非 http 地址：不可重试（直接构造内存渠道，存储层不允许空 URL 落库）
	_, err = notify.SendChannel(context.Background(), notify.Channel{Kind: model.NotifyKindWebhook}, "t", "b")
	se, ok = asSendError(err)
	if !ok || se.Retryable || !strings.Contains(err.Error(), "未配置消息地址") {
		t.Fatalf("空地址应报渠道未配置消息地址: %#v", err)
	}
	_, err = notify.SendChannel(context.Background(), notify.Channel{Kind: model.NotifyKindWebhook, URL: "ftp://example.com/x"}, "t", "b")
	se, ok = asSendError(err)
	if !ok || se.Retryable || !strings.Contains(err.Error(), "http://") {
		t.Fatalf("非 http 地址应报地址非法: %#v", err)
	}

	// 网络不可达：可重试
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	_ = ln.Close()
	_, err = notify.SendChannel(context.Background(), notify.Channel{Kind: model.NotifyKindWebhook, URL: "http://" + addr + "/hook"}, "t", "b")
	se, ok = asSendError(err)
	if !ok || !se.Retryable {
		t.Fatalf("网络错误应可重试: %#v", err)
	}
}

func TestFT4_07_DispatcherRetryAndBusinessError(t *testing.T) {
	st := newStore(t)
	// 第 1 次 500，第 2 次成功
	m := newMockServer(t, func(call int, _ *capturedReq) (int, string) {
		if call == 1 {
			return 500, `{"errcode":500,"errmsg":"temporary"}`
		}
		return 200, `{"errcode":0,"errmsg":"ok"}`
	})
	chID := saveTestChannel(t, st, "重试渠道", model.NotifyKindDingTalk, m.srv.URL, "", "text", false, true)
	d := notify.NewDispatcher(st)
	d.Start()
	defer d.Stop()

	ev := notify.Event{Type: notify.EventRunFailed, ConfigID: "cfg1", ConfigName: "demo", Action: "部署",
		RunID: "r-retry", Trigger: "manual", Status: "失败", Result: "boom", LogTail: []string{"line-1", "line-2"}}
	if n := d.Notify(ev); n != 1 {
		t.Fatalf("Notify 入队数=%d 期望 1", n)
	}
	waitFor(t, 5*time.Second, "重试后发送成功", func() bool {
		logs := logsByRun(st, "r-retry")
		return len(logs) == 1 && logs[0].Status == "success" && logs[0].Attempts == 2
	})
	logs := logsByRun(st, "r-retry")
	if logs[0].ChannelID != chID || logs[0].Event != notify.EventRunFailed || logs[0].LastError != "" {
		t.Fatalf("重试成功后的通知记录不一致: %+v", logs[0])
	}
	if hits := m.calls.Load(); hits != 2 {
		t.Fatalf("服务端应收到 2 次请求，实际 %d", hits)
	}

	// 业务码错误：只尝试 1 次，状态 failed（用配置级规则限定仅发业务码渠道，避免扇出到重试渠道）
	mBiz := newMockServer(t, func(int, *capturedReq) (int, string) {
		return 200, `{"errcode":310000,"errmsg":"sign not match"}`
	})
	bizID := saveTestChannel(t, st, "业务码渠道", model.NotifyKindDingTalk, mBiz.srv.URL, "sec", "text", false, true)
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-biz", Event: notify.EventRunFailed, Enabled: true, ChannelIDs: []string{bizID}}); err != nil {
		t.Fatalf("SaveNotifyRule biz: %v", err)
	}
	ev2 := ev
	ev2.ConfigID = "cfg-biz"
	ev2.RunID = "r-biz"
	if n := d.Notify(ev2); n != 1 {
		t.Fatalf("Notify(biz) 入队数=%d 期望 1", n)
	}
	waitFor(t, 3*time.Second, "业务码错误直接失败", func() bool {
		logs := logsByRun(st, "r-biz")
		return len(logs) == 1 && logs[0].Status == "failed"
	})
	logs = logsByRun(st, "r-biz")
	if logs[0].Attempts != 1 || !strings.Contains(logs[0].LastError, "310000") {
		t.Fatalf("业务码错误记录不一致: %+v", logs[0])
	}
	if hits := mBiz.calls.Load(); hits != 1 {
		t.Fatalf("业务码错误不应重试，实际请求 %d 次", hits)
	}
}

func TestFT4_08_RulesPriorityAndChannelFilter(t *testing.T) {
	st := newStore(t)
	m := newMockServer(t, func(int, *capturedReq) (int, string) { return 200, `{"errcode":0,"errmsg":"ok"}` })
	chA := saveTestChannel(t, st, "渠道A", model.NotifyKindDingTalk, m.srv.URL, "", "text", false, true)
	chB := saveTestChannel(t, st, "渠道B", model.NotifyKindDingTalk, m.srv.URL, "", "text", false, true)
	saveTestChannel(t, st, "渠道C-停用", model.NotifyKindDingTalk, m.srv.URL, "", "text", false, false)

	d := notify.NewDispatcher(st)
	d.Start()
	defer d.Stop()
	ev := notify.Event{ConfigID: "cfg-default", ConfigName: "demo", Action: "部署", Trigger: "manual", Status: "失败", Result: "x"}

	// 1) 默认规则：run_success 不发
	ev.Type = notify.EventRunSuccess
	ev.RunID = "r-default-success"
	if n := d.Notify(ev); n != 0 {
		t.Fatalf("默认规则 run_success 入队=%d 期望 0", n)
	}
	// 2) 默认规则：run_failed 发给全部已启用渠道（A、B，停用的 C 不发）
	ev.Type = notify.EventRunFailed
	ev.RunID = "r-default-fail"
	if n := d.Notify(ev); n != 2 {
		t.Fatalf("默认规则 run_failed 入队=%d 期望 2", n)
	}
	// 3) 相同 run+channel+event 去重
	if n := d.Notify(ev); n != 0 {
		t.Fatalf("重复 Notify 入队=%d 期望 0", n)
	}
	waitFor(t, 3*time.Second, "默认失败通知全部成功", func() bool {
		logs := logsByRun(st, "r-default-fail")
		if len(logs) != 2 {
			return false
		}
		for _, l := range logs {
			if l.Status != "success" || (l.ChannelID != chA && l.ChannelID != chB) {
				return false
			}
		}
		return true
	})

	// 4) 全局规则开启 run_success → 全部启用渠道
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "", Event: notify.EventRunSuccess, Enabled: true}); err != nil {
		t.Fatalf("SaveNotifyRule global success: %v", err)
	}
	ev.Type = notify.EventRunSuccess
	ev.ConfigID = "cfg-x"
	ev.RunID = "r-global-success"
	if n := d.Notify(ev); n != 2 {
		t.Fatalf("全局 run_success 规则入队=%d 期望 2", n)
	}
	waitFor(t, 3*time.Second, "全局成功通知完成", func() bool {
		return len(logsByRun(st, "r-global-success")) == 2
	})

	// 5) 配置级规则覆盖全局规则：仅发渠道 A
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-x", Event: notify.EventRunSuccess, Enabled: true, ChannelIDs: []string{chA}}); err != nil {
		t.Fatalf("SaveNotifyRule config success: %v", err)
	}
	ev.RunID = "r-cfg-success"
	if n := d.Notify(ev); n != 1 {
		t.Fatalf("配置级规则入队=%d 期望 1", n)
	}
	waitFor(t, 3*time.Second, "配置级成功通知完成", func() bool {
		logs := logsByRun(st, "r-cfg-success")
		return len(logs) == 1 && logs[0].Status == "success"
	})
	if l := logsByRun(st, "r-cfg-success")[0]; l.ChannelID != chA {
		t.Fatalf("配置级规则应只发渠道 A，实际 %s", l.ChannelName)
	}

	// 6) 配置级规则禁用（即使默认失败必发也不发）
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-off", Event: notify.EventRunFailed, Enabled: false}); err != nil {
		t.Fatalf("SaveNotifyRule cfg-off: %v", err)
	}
	ev.Type = notify.EventRunFailed
	ev.ConfigID = "cfg-off"
	ev.RunID = "r-cfg-off"
	if n := d.Notify(ev); n != 0 {
		t.Fatalf("配置级禁用规则入队=%d 期望 0", n)
	}

	// 7) 全局禁用 run_failed → 无配置级规则的配置不再发送
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "", Event: notify.EventRunFailed, Enabled: false}); err != nil {
		t.Fatalf("SaveNotifyRule global fail off: %v", err)
	}
	ev.ConfigID = "cfg-other"
	ev.RunID = "r-global-off"
	if n := d.Notify(ev); n != 0 {
		t.Fatalf("全局禁用后入队=%d 期望 0", n)
	}

	// 8) 规则指定不存在的渠道 → 无有效目标，不入队
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-empty", Event: notify.EventRunSuccess, Enabled: true, ChannelIDs: []string{"no-such-channel"}}); err != nil {
		t.Fatalf("SaveNotifyRule cfg-empty: %v", err)
	}
	ev.Type = notify.EventRunSuccess
	ev.ConfigID = "cfg-empty"
	ev.RunID = "r-empty"
	if n := d.Notify(ev); n != 0 {
		t.Fatalf("规则仅含无效渠道时入队=%d 期望 0", n)
	}

	// 9) 规则模板生效：配置级自定义模板写入通知记录正文
	if err := st.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-tpl", Event: notify.EventRunSuccess, Enabled: true,
		ChannelIDs: []string{chA}, Template: "custom:自定义通知：{{config}} {{action}}{{status}}"}); err != nil {
		t.Fatalf("SaveNotifyRule cfg-tpl: %v", err)
	}
	ev.ConfigID = "cfg-tpl"
	ev.RunID = "r-tpl"
	ev.Status = "成功"
	if n := d.Notify(ev); n != 1 {
		t.Fatalf("自定义模板规则入队=%d 期望 1", n)
	}
	waitFor(t, 3*time.Second, "自定义模板通知完成", func() bool {
		logs := logsByRun(st, "r-tpl")
		return len(logs) == 1 && logs[0].Status == "success"
	})
	if body := logsByRun(st, "r-tpl")[0].Body; body != "自定义通知：demo 部署成功" {
		t.Fatalf("自定义模板正文=%q", body)
	}
}

func TestFT4_09_RecoverAndManualRetry(t *testing.T) {
	st := newStore(t)
	m := newMockServer(t, func(int, *capturedReq) (int, string) { return 200, `{"errcode":0,"errmsg":"ok"}` })
	chID := saveTestChannel(t, st, "渠道A", model.NotifyKindDingTalk, m.srv.URL, "", "text", false, true)

	// 1) 直接写入 pending 记录，模拟上次进程遗留 → Start 后自动恢复发送
	pending := &model.NotifyLog{ChannelID: chID, ChannelName: "渠道A", ConfigID: "cfg1", RunID: "r-recover",
		Event: notify.EventRunFailed, Title: "遗留标题", Body: "遗留正文", Status: "pending"}
	if err := st.CreateNotifyLog(pending); err != nil {
		t.Fatalf("CreateNotifyLog pending: %v", err)
	}
	d := notify.NewDispatcher(st)
	d.Start()
	defer d.Stop()
	waitFor(t, 3*time.Second, "pending 记录启动后自动发送成功", func() bool {
		l, _ := st.GetNotifyLog(pending.ID)
		return l != nil && l.Status == "success" && l.Attempts == 1
	})
	if hits := m.calls.Load(); hits != 1 {
		t.Fatalf("恢复发送请求数=%d 期望 1", hits)
	}

	// 2) 手动重发失败记录
	failed := &model.NotifyLog{ChannelID: chID, ChannelName: "渠道A", ConfigID: "cfg1", RunID: "r-manual",
		Event: notify.EventRunFailed, Title: "手动重发", Body: "正文", Status: "failed", Attempts: 3, LastError: "之前的错误"}
	if err := st.CreateNotifyLog(failed); err != nil {
		t.Fatalf("CreateNotifyLog failed: %v", err)
	}
	if err := d.RetryLog(failed.ID); err != nil {
		t.Fatalf("RetryLog: %v", err)
	}
	waitFor(t, 3*time.Second, "手动重发后成功", func() bool {
		l, _ := st.GetNotifyLog(failed.ID)
		return l != nil && l.Status == "success" && l.Attempts == 1 && l.LastError == ""
	})

	// 3) 已成功记录允许手动再次发送（Reset 后重新入队）
	if err := d.RetryLog(failed.ID); err != nil {
		t.Fatalf("RetryLog(success): %v", err)
	}
	waitFor(t, 3*time.Second, "成功记录手动重发后再次成功", func() bool {
		l, _ := st.GetNotifyLog(failed.ID)
		return l != nil && l.Status == "success" && l.Attempts == 1
	})

	// 4) 不存在的记录 Reset 不报错（幂等 UPDATE）
	if err := d.RetryLog("no-such-log"); err != nil {
		t.Fatalf("RetryLog(missing) 应幂等无错误: %v", err)
	}
}

func TestFT4_10_TemplatesAndTail(t *testing.T) {
	tailLines := make([]string, 0, 14)
	tailLines = append(tailLines, "", "   ") // 空行应被剔除
	for i := 1; i <= 12; i++ {
		line := fmt.Sprintf("log-line-%02d", i)
		if i == 12 {
			line = strings.Repeat("长", 250) // 超长行截断到 200 字 + …
		}
		tailLines = append(tailLines, line)
	}
	tail := notify.FormatTail(tailLines)
	lines := strings.Split(tail, "\n")
	if len(lines) != 10 {
		t.Fatalf("FormatTail 应保留最后 10 行，实际 %d 行:\n%s", len(lines), tail)
	}
	if lines[0] != "log-line-03" || lines[8] != "log-line-11" {
		t.Fatalf("FormatTail 行序/截取不正确: 首行=%q 第9行=%q", lines[0], lines[8])
	}
	last := []rune(lines[9])
	if len(last) != 201 || last[200] != '…' {
		t.Fatalf("超长行应截断为 200 字 + …，实际 rune 数=%d", len(last))
	}

	ev := notify.Event{Type: notify.EventRunFailed, ConfigName: "shop-api", Action: "部署", RunID: "run-123",
		Trigger: "schedule", Status: "失败", Result: "健康检查失败", LogTail: []string{"L1", "L2"},
		Time: time.Date(2026, 12, 20, 10, 30, 0, 0, time.Local)}

	// 内置失败模板
	title, body := notify.RenderTemplate("", notify.EventRunFailed, ev)
	if title != "【Deploy Toolkit】shop-api 部署失败" {
		t.Fatalf("标题=%q", title)
	}
	for _, want := range []string{"配置：shop-api", "动作：部署", "结果：失败", "原因：健康检查失败", "触发方式：定时任务", "运行 ID：run-123", "时间：2026-12-20 10:30:00", "最近日志：\nL1\nL2"} {
		if !strings.Contains(body, want) {
			t.Fatalf("失败模板缺少 %q:\n%s", want, body)
		}
	}
	// 内置成功模板
	evOK := ev
	evOK.Type = notify.EventRunSuccess
	evOK.Status = "成功"
	evOK.Trigger = ""
	title, body = notify.RenderTemplate("default_success", notify.EventRunSuccess, evOK)
	if title != "【Deploy Toolkit】shop-api 部署成功" {
		t.Fatalf("成功标题=%q", title)
	}
	for _, want := range []string{"结果：成功", "触发方式：手动触发", "详情：健康检查失败"} {
		if !strings.Contains(body, want) {
			t.Fatalf("成功模板缺少 %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "最近日志") || strings.Contains(body, "{{") {
		t.Fatalf("成功模板不应包含日志占位或未替换变量:\n%s", body)
	}
	// 跳过 / 超时模板
	evSkip := ev
	evSkip.Type = notify.EventScheduleSkipped
	evSkip.Action = ""
	evSkip.Status = "跳过"
	evSkip.Cron = "0 0 2 * * *"
	evSkip.Result = "上次任务仍在运行"
	title, body = notify.RenderTemplate("", notify.EventScheduleSkipped, evSkip)
	if title != "【Deploy Toolkit】shop-api 定时任务跳过" {
		t.Fatalf("跳过标题=%q", title)
	}
	if !strings.Contains(body, "定时任务「0 0 2 * * *」本次被跳过：上次任务仍在运行") {
		t.Fatalf("跳过模板不正确:\n%s", body)
	}
	evTO := evSkip
	evTO.Type = notify.EventScheduleTimeout
	evTO.Status = "超时"
	evTO.Result = "运行超过 30 分钟"
	_, body = notify.RenderTemplate("", notify.EventScheduleTimeout, evTO)
	if !strings.Contains(body, "定时任务「0 0 2 * * *」执行超时：运行超过 30 分钟") {
		t.Fatalf("超时模板不正确:\n%s", body)
	}
	// 自定义模板
	title, body = notify.RenderTemplate("custom:定时任务 {{config}}（{{event}}）{{status}}，cron={{cron}}，结果={{result}}",
		notify.EventScheduleSkipped, evSkip)
	if title != "【Deploy Toolkit】shop-api 定时任务跳过" {
		t.Fatalf("自定义模板标题=%q", title)
	}
	if body != "定时任务 shop-api（schedule_skipped）跳过，cron=0 0 2 * * *，结果=上次任务仍在运行" {
		t.Fatalf("自定义模板正文=%q", body)
	}
	// 空正文自定义模板回退为标题
	_, body = notify.RenderTemplate("custom:   ", notify.EventRunSuccess, evOK)
	if body == "" || !strings.Contains(body, "shop-api") {
		t.Fatalf("空自定义模板应回退到标题: %q", body)
	}
	// 空日志时的占位
	evNoLog := ev
	evNoLog.LogTail = nil
	_, body = notify.RenderTemplate("", notify.EventRunFailed, evNoLog)
	if !strings.Contains(body, "（无日志）") {
		t.Fatalf("无日志应显示（无日志）:\n%s", body)
	}
}
