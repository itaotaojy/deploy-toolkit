package inbound

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

// TestIMGetActionLink 验证卡片按钮的 GET 动作链接：执行白名单动作、返回 HTML 页面、一次性消费。
func TestIMGetActionLink(t *testing.T) {
	env := newTestEnv(t)
	ch := &model.NotifyChannel{Name: "飞书群", Kind: model.NotifyKindFeishu, Enabled: true}
	if err := env.st.SaveNotifyChannel(ch, "https://example.com/hook", "ch-key", false); err != nil {
		t.Fatal(err)
	}
	if err := env.st.UpsertConfig(&model.DeployConfig{ID: "cfg-1", Name: "cmdb"}); err != nil {
		t.Fatal(err)
	}
	runID, err := env.st.CreateRun("cfg-1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	exp := env.now.Unix() + 3600
	tok := ActionToken("ch-key", ch.ID, runID, ActionViewLog, exp)
	q := url.Values{}
	q.Set("action", ActionViewLog)
	q.Set("run_id", runID)
	q.Set("expires", "1800003600")
	q.Set("token", tok)
	target := "/callbacks/im/" + ch.ID + "?" + q.Encode()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET 回调应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("GET 应返回 HTML，Content-Type=%q", ct)
	}
	if !strings.Contains(rec.Body.String(), "操作成功") || !strings.Contains(rec.Body.String(), runID+".log") {
		t.Fatalf("HTML 页面缺少结果信息: %s", rec.Body.String())
	}
	// 同一链接再次点击：token 已使用
	rec2 := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, target, nil))
	if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), "操作未完成") {
		t.Fatalf("重放应 409 HTML，实际 %d: %s", rec2.Code, rec2.Body.String())
	}
	// 错误签名 GET：401 HTML，而非 JSON
	q.Set("token", strings.Repeat("ab", 32))
	rec3 := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/callbacks/im/"+ch.ID+"?"+q.Encode(), nil))
	if rec3.Code != http.StatusUnauthorized || !strings.Contains(rec3.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("错误 token 应以 401 HTML 返回，实际 %d %q", rec3.Code, rec3.Header().Get("Content-Type"))
	}
	// 非 GET/POST 方法拒绝
	rec4 := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec4, httptest.NewRequest(http.MethodDelete, target, nil))
	if rec4.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE 应 405，实际 %d", rec4.Code)
	}
}
