package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSendChannelDingTalkMarkdownAtAllAndSign(t *testing.T) {
	var got map[string]any
	var gotTS, gotSign string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTS, gotSign = r.URL.Query().Get("timestamp"), r.URL.Query().Get("sign")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	now := time.UnixMilli(1700000000000)
	ch := Channel{Kind: KindDingTalk, URL: srv.URL + "/robot/send?access_token=t", Secret: "SECtest", MsgFormat: "markdown", AtAll: true}
	ep, payload, _, err := buildRequest(ch, "部署失败", "**cmdb** 构建失败", now)
	if err != nil {
		t.Fatal(err)
	}
	// 校验加签参数
	mac := hmac.New(sha256.New, []byte("SECtest"))
	mac.Write([]byte("1700000000000\nSECtest"))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !strings.Contains(ep, "timestamp=1700000000000") || !strings.Contains(ep, "sign=") {
		t.Fatalf("签名参数缺失: %s", ep)
	}
	_ = gotSign
	if payload["msgtype"] != "markdown" {
		t.Errorf("msgtype = %v", payload["msgtype"])
	}
	md := payload["markdown"].(map[string]any)
	if md["title"] != "部署失败" || !strings.Contains(md["text"].(string), "### 部署失败") {
		t.Errorf("markdown 内容异常: %v", md)
	}
	if at := payload["at"].(map[string]any); at["isAtAll"] != true {
		t.Errorf("at.isAtAll 应为 true: %v", at)
	}
	// 把构造好的地址指向测试服务器实际发送一次（签名会按当前时间重算）
	ch.URL = srv.URL + "/robot/send?access_token=t"
	res, err := SendChannel(context.Background(), ch, "部署失败", "cmdb 构建失败")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 200 || res.Provider != "钉钉" {
		t.Errorf("res = %+v", res)
	}
	if gotTS == "" || gotSign == "" || got["msgtype"] != "markdown" {
		t.Errorf("请求内容异常: ts=%q sign=%q body=%v", gotTS, gotSign, got)
	}
	// 重新按实际 timestamp 验证签名
	m := hmac.New(sha256.New, []byte("SECtest"))
	m.Write([]byte(gotTS + "\nSECtest"))
	if want := base64.StdEncoding.EncodeToString(m.Sum(nil)); want != gotSign {
		t.Errorf("sign = %q, want %q", gotSign, want)
	}
	_ = wantSign
}

func TestSendChannelProviderPayloads(t *testing.T) {
	var got map[string]any
	var headers http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		got = nil
		_ = json.Unmarshal(b, &got)
		if strings.Contains(r.URL.Path, "feishu") {
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
			return
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	// 企业微信：text + @所有人
	_, err := SendChannel(context.Background(), Channel{Kind: KindWeCom, URL: srv.URL + "/wecom", MsgFormat: "text", AtAll: true}, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	if got["msgtype"] != "text" {
		t.Errorf("wecom msgtype = %v", got["msgtype"])
	}
	txt := got["text"].(map[string]any)
	if txt["content"] != "标题\n正文" || txt["mentioned_list"].([]any)[0] != "@all" {
		t.Errorf("wecom text = %v", txt)
	}

	// 飞书：interactive 卡片 + 加签字段
	_, err = SendChannel(context.Background(), Channel{Kind: KindFeishu, URL: srv.URL + "/feishu", MsgFormat: "markdown", Secret: "s"}, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	if got["msg_type"] != "interactive" || got["timestamp"] == nil || got["sign"] == nil {
		t.Errorf("feishu payload = %v", got)
	}

	// 通用 Webhook：JSON 字段 + HMAC 请求头
	_, err = SendChannel(context.Background(), Channel{Kind: KindWebhook, URL: srv.URL + "/hook/generic", Secret: "k", MsgFormat: "text", AtAll: true}, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	if got["event"] != "notify" || got["title"] != "标题" || got["text"] != "标题\n正文" {
		t.Errorf("webhook payload = %v", got)
	}
	sig := headers.Get("X-DTK-Signature")
	if !strings.HasPrefix(sig, "sha256=") || headers.Get("X-DTK-Timestamp") == "" {
		t.Errorf("缺少签名请求头: %v", headers)
	}
	_ = hex.EncodeToString
}

func TestSendChannelBizError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":310000,"errmsg":"sign not match"}`))
	}))
	defer srv.Close()
	res, err := SendChannel(context.Background(), Channel{Kind: KindDingTalk, URL: srv.URL}, "", "x")
	if err == nil || !strings.Contains(err.Error(), "310000") {
		t.Fatalf("应返回业务码错误, got %v", err)
	}
	if res.BizCode != "310000" {
		t.Errorf("BizCode = %q", res.BizCode)
	}

	// HTTP 非 2xx
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte("bad gateway"))
	}))
	defer srv2.Close()
	if _, err := SendChannel(context.Background(), Channel{Kind: KindWebhook, URL: srv2.URL}, "", "x"); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("应返回 HTTP 502 错误, got %v", err)
	}

	// 非法地址
	if _, err := SendChannel(context.Background(), Channel{Kind: KindWebhook, URL: "ftp://x"}, "", "x"); err == nil {
		t.Error("非 http(s) 地址应报错")
	}
}
