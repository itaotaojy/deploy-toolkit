package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotifyCLIFlow(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()
	dataDir := filepath.Join(t.TempDir(), "data")
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return Main(args, &out, &errb)
	}
	// help / 未知子命令
	if code := run("notify", "help"); code != 0 || !strings.Contains(out.String(), "dtk notify") {
		t.Fatalf("notify help code=%d out=%q", code, out.String())
	}
	if code := run("notify", "unknown"); code != 2 {
		t.Fatalf("unknown notify subcommand exit=%d", code)
	}
	// channels add
	if code := run("notify", "channels", "add", "webhook", "--name", "ops", "--url", srv.URL+"/hook", "--secret", "sec", "--data-dir", dataDir); code != 0 {
		t.Fatalf("channels add code=%d stderr=%q", code, errb.String())
	}
	if code := run("notify", "channels", "add", "webhook", "--name", "ops", "--url", srv.URL+"/hook2", "--data-dir", dataDir); code == 0 {
		t.Fatal("重名渠道应被拒绝")
	}
	if code := run("notify", "channels", "add", "bogus", "--name", "x", "--url", srv.URL, "--data-dir", dataDir); code != 2 {
		t.Fatalf("非法类型应 exit 2, got %d", code)
	}
	// channels list --json
	if code := run("notify", "channels", "list", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("channels list code=%d stderr=%q", code, errb.String())
	}
	var channels []map[string]any
	if err := json.Unmarshal(out.Bytes(), &channels); err != nil || len(channels) != 1 || channels[0]["name"] != "ops" || channels[0]["enabled"] != true {
		t.Fatalf("channels list 输出异常: %v %s", err, out.String())
	}
	if strings.Contains(out.String(), `"sec"`) || strings.Contains(out.String(), srv.URL+"/hook") {
		t.Fatalf("channels list 不应泄漏明文地址/密钥: %s", out.String())
	}
	// channels test
	if code := run("notify", "channels", "test", "ops", "--text", "ping", "--data-dir", dataDir); code != 0 {
		t.Fatalf("channels test code=%d stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "发送成功") || !strings.Contains(out.String(), "HTTP 200") || !strings.Contains(out.String(), "errcode") {
		t.Fatalf("channels test 输出缺少回执: %q", out.String())
	}
	if !strings.Contains(gotBody, "ping") {
		t.Fatalf("测试消息未送达: %q", gotBody)
	}
	// rules set / list
	if code := run("notify", "rules", "set", "--event", "run_failed,run_success", "--channels", "ops", "--data-dir", dataDir); code != 0 {
		t.Fatalf("rules set code=%d stderr=%q", code, errb.String())
	}
	if code := run("notify", "rules", "set", "--event", "bogus", "--data-dir", dataDir); code != 2 {
		t.Fatalf("非法事件应 exit 2, got %d", code)
	}
	if code := run("notify", "rules", "list", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("rules list code=%d stderr=%q", code, errb.String())
	}
	var rules []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rules); err != nil || len(rules) != 2 || rules[0]["channelIds"] == nil {
		t.Fatalf("rules list 输出异常: %v %s", err, out.String())
	}
	// 顶层 test（全部已启用渠道）
	if code := run("notify", "test", "--text", "hello", "--data-dir", dataDir); code != 0 {
		t.Fatalf("notify test code=%d stderr=%q", code, errb.String())
	}
	if !strings.Contains(gotBody, "hello") {
		t.Fatalf("notify test 消息未送达")
	}
	// logs（未入队记录）
	if code := run("notify", "logs", "--status", "failed", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("logs code=%d stderr=%q", code, errb.String())
	}
	if code := run("notify", "logs", "--status", "bogus", "--data-dir", dataDir); code != 2 {
		t.Fatalf("非法状态应 exit 2, got %d", code)
	}
	// disable / enable / remove
	if code := run("notify", "channels", "disable", "ops", "--data-dir", dataDir); code != 0 {
		t.Fatalf("disable code=%d stderr=%q", code, errb.String())
	}
	if code := run("notify", "test", "--text", "again", "--data-dir", dataDir); code == 0 {
		t.Fatal("全部渠道停用后 test 应失败")
	}
	if code := run("notify", "channels", "remove", "ops", "--data-dir", dataDir); code != 0 {
		t.Fatalf("remove code=%d stderr=%q", code, errb.String())
	}
}

func TestBuildDetectCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"web","scripts":{"build":"vite build"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "server")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "go.mod"), []byte("module demo\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Main([]string{"build", "detect", "--dir", dir}, &out, &errb); code != 0 {
		t.Fatalf("build detect code=%d stderr=%q", code, errb.String())
	}
	var res struct {
		Dir        string `json:"dir"`
		Count      int    `json:"count"`
		Candidates []struct {
			Type   string `json:"type"`
			Marker string `json:"marker"`
			Dir    string `json:"dir"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("detect 输出不是合法 JSON: %v\n%s", err, out.String())
	}
	if res.Count != 2 || len(res.Candidates) != 2 {
		t.Fatalf("应识别 npm + go 两个候选: %s", out.String())
	}
	types := map[string]string{}
	for _, c := range res.Candidates {
		types[c.Type] = c.Dir
	}
	if types["npm"] != "." || types["go"] != "server" {
		t.Fatalf("识别结果异常: %+v", types)
	}
	if code := Main([]string{"build", "detect", "--dir", filepath.Join(dir, "missing")}, &out, &errb); code != 2 {
		t.Fatalf("不存在目录应 exit 2, got %d", code)
	}
	if code := Main([]string{"build", "unknown"}, &out, &errb); code != 2 {
		t.Fatalf("未知 build 子命令应 exit 2, got %d", code)
	}
}

func TestBuildToolchainsCLIJSON(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	var out, errb bytes.Buffer
	if code := Main([]string{"build", "toolchains", "--json", "--data-dir", dataDir}, &out, &errb); code != 0 {
		t.Fatalf("build toolchains code=%d stderr=%q", code, errb.String())
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 5 {
		t.Fatalf("toolchains 输出异常: err=%v len=%d out=%s", err, len(rows), out.String())
	}
	for _, r := range rows {
		if r["kind"] == "" || r["settingKey"] == "" {
			t.Fatalf("工具链行缺少字段: %+v", r)
		}
	}
}
