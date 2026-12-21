package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initBranchTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "user.name", "tester")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-m", "init")
	runGitTest(t, dir, "branch", "dev")
	return dir
}

// TestDetailGitBranchLoadAndSwitch 验证详情页加载项目 Git 分支并切换本地分支。
func TestDetailGitBranchLoadAndSwitch(t *testing.T) {
	repo := initBranchTestRepo(t)
	app := newInteractionApp(t)
	cfg := app.configs[0]
	cfg.ProjectDir = repo
	app.configs[0] = cfg
	app.store.UpsertConfig(&cfg) // 刷新详情快照时使用同一目录
	app.openDetail(cfg)

	if !app.detail.gitRepo || app.detail.gitBranch != "main" {
		t.Fatalf("分支加载异常: repo=%v branch=%q err=%q", app.detail.gitRepo, app.detail.gitBranch, app.detail.gitBranchErr)
	}
	if !containsString(app.detail.gitBranches, "main") || !containsString(app.detail.gitBranches, "dev") {
		t.Fatalf("分支列表缺失 main/dev: %v", app.detail.gitBranches)
	}

	app.switchDetailBranch("dev")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.drain()
		if !app.detail.gitBranchBusy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if app.detail.gitBranchBusy {
		t.Fatal("切换分支超时")
	}
	if app.detail.gitBranch != "dev" {
		t.Fatalf("切换后分支 = %q, want dev (err=%q)", app.detail.gitBranch, app.detail.gitBranchErr)
	}
	if cur := runGitTest(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); cur != "dev" {
		t.Fatalf("仓库当前分支 = %q, want dev", cur)
	}
	if app.toastText == "" || !app.toastOK {
		t.Fatalf("成功提示缺失: text=%q ok=%v", app.toastText, app.toastOK)
	}
}

// TestDetailGitBranchNonRepo 验证非 Git 项目目录不会阻止详情页打开，也不展示分支下拉。
func TestDetailGitBranchNonRepo(t *testing.T) {
	app := newInteractionApp(t)
	cfg := app.configs[0]
	cfg.ProjectDir = t.TempDir()
	app.configs[0] = cfg
	app.store.UpsertConfig(&cfg)
	app.openDetail(cfg)
	if app.detail.gitRepo {
		t.Fatal("普通目录不应识别为 Git 仓库")
	}
	if app.detail.gitBranchErr == "" {
		t.Fatal("应记录非 Git 仓库原因")
	}
}
