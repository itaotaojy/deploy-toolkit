package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

func TestBotCLI(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	st, err := openNotifyStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", GitEnabled: true, GitBranch: "main"}
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	bot := &model.IMBot{ID: "b1", Provider: "feishu", Name: "打包机器人", Enabled: true, AllowedUsers: []string{"ou_1"}}
	if err := st.SaveIMBot(bot, map[string]string{"app_id": "cli_a", "app_secret": "sec"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIMBotConfigs("b1", []model.IMBotConfig{
		{BotID: "b1", ConfigID: "c1", Alias: "demo别名", Enabled: true},
		{BotID: "b1", ConfigID: "gone", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	log := &model.IMCommandLog{BotID: "b1", BotName: "打包机器人", Provider: "feishu", ChatType: "p2p", ChatID: "oc_1", SenderID: "ou_1",
		MessageID: "om_1", EventID: "ev_1", RawText: "打包 demo别名", Command: "build", ConfigID: "c1", RunID: "r1", Status: "completed_ok"}
	if err := st.InsertIMCommandLog(log); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return Main(args, &out, &errb)
	}
	if code := run("bot", "help"); code != 0 || !strings.Contains(out.String(), "dtk bot") {
		t.Fatalf("bot help code=%d out=%q", code, out.String())
	}
	if code := run("bot", "bogus"); code != 2 {
		t.Fatalf("unknown bot subcommand exit=%d", code)
	}
	// list --json：应带出授权配置，其中 gone 的 ConfigName 为空（已删除）
	if code := run("bot", "list", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("bot list code=%d stderr=%q", code, errb.String())
	}
	var rows []botListRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ID != "b1" || len(rows[0].Configs) != 2 {
		t.Fatalf("bot list json = %s err=%v", out.String(), err)
	}
	// 文本列表应提示含已删除配置
	if code := run("bot", "list", "--data-dir", dataDir); code != 0 || !strings.Contains(out.String(), "含 1 个已删除配置") {
		t.Fatalf("bot list text code=%d out=%q", code, out.String())
	}
	// disable / enable（按名称和 ID）
	if code := run("bot", "disable", "打包机器人", "--data-dir", dataDir); code != 0 || !strings.Contains(out.String(), "已停用") {
		t.Fatalf("bot disable code=%d stderr=%q out=%q", code, errb.String(), out.String())
	}
	if code := run("bot", "enable", "b1", "--data-dir", dataDir); code != 0 || !strings.Contains(out.String(), "已启用") {
		t.Fatalf("bot enable code=%d stderr=%q out=%q", code, errb.String(), out.String())
	}
	if code := run("bot", "disable", "不存在", "--data-dir", dataDir); code != 1 {
		t.Fatalf("missing bot should exit 1, got %d", code)
	}
	// logs：按机器人筛选 + 状态过滤
	if code := run("bot", "logs", "--bot", "打包机器人", "--status", "ok", "--json", "--data-dir", dataDir); code != 0 {
		t.Fatalf("bot logs code=%d stderr=%q", code, errb.String())
	}
	var logs []model.IMCommandLog
	if err := json.Unmarshal(out.Bytes(), &logs); err != nil || len(logs) != 1 || logs[0].RunID != "r1" {
		t.Fatalf("bot logs json = %s err=%v", out.String(), err)
	}
	if code := run("bot", "logs", "--bot", "other-none", "--data-dir", dataDir); code != 1 {
		t.Fatalf("unknown --bot should exit 1, got %d", code)
	}
	if code := run("bot", "logs", "--status", "bogus", "--data-dir", dataDir); code != 2 {
		t.Fatalf("invalid --status should exit 2, got %d", code)
	}
	if code := run("bot", "logs", "--status", "fail", "--data-dir", dataDir); code != 0 || !strings.Contains(out.String(), "暂无远程指令记录") {
		t.Fatalf("empty logs code=%d out=%q", code, out.String())
	}
	// test：未配置凭据/不存在的机器人直接失败，不发起网络请求
	if code := run("bot", "test", "不存在", "--data-dir", dataDir); code != 1 {
		t.Fatalf("bot test missing should exit 1, got %d", code)
	}
}

func TestBuildDetectIncludesGitInfo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	runGit("init", "-b", "release/test-branch")
	runGit("-c", "user.name=tester", "-c", "user.email=tester@example.com", "commit", "--allow-empty", "-m", "init")

	var out, errb bytes.Buffer
	if code := Main([]string{"build", "detect", "--dir", dir}, &out, &errb); code != 0 {
		t.Fatalf("build detect code=%d stderr=%q", code, errb.String())
	}
	var res struct {
		Dir        string `json:"dir"`
		Count      int    `json:"count"`
		Candidates []any  `json:"candidates"`
		Git        struct {
			IsRepo bool   `json:"isRepo"`
			Root   string `json:"root"`
			Branch string `json:"branch"`
			Commit string `json:"commit"`
		} `json:"git"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("detect json: %v %s", err, out.String())
	}
	if !res.Git.IsRepo || res.Git.Branch != "release/test-branch" || len(res.Git.Commit) < 4 || res.Git.Root == "" {
		t.Fatalf("detect git = %+v out=%s", res.Git, out.String())
	}
	// 非 Git 仓库：isRepo=false，命令仍成功
	plain := t.TempDir()
	out.Reset()
	if code := Main([]string{"build", "detect", "--dir", plain}, &out, &errb); code != 0 {
		t.Fatalf("detect plain code=%d stderr=%q", code, errb.String())
	}
	var plainRes struct {
		Git struct {
			IsRepo bool `json:"isRepo"`
		} `json:"git"`
	}
	if err := json.Unmarshal(out.Bytes(), &plainRes); err != nil || plainRes.Git.IsRepo {
		t.Fatalf("plain dir should not be repo: %s err=%v", out.String(), err)
	}
	// 确保测试目录被清理前有内容（避免 os 未使用）
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
}
