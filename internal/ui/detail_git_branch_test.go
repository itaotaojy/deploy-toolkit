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

// waitDetailGitLoaded 等待后台分支读取完成（期间持续处理 UI post 队列）。
func waitDetailGitLoaded(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		app.drain()
		if !app.detail.gitBranchLoading {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("读取分支超时")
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
	// 分支读取必须异步：openDetail 返回时尚未阻塞等待 git 子进程，只标记读取中
	if !app.detail.gitBranchLoading {
		t.Fatal("openDetail 应在后台读取分支，不应同步等待")
	}
	waitDetailGitLoaded(t, app)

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
	waitDetailGitLoaded(t, app)
	if app.detail.gitRepo {
		t.Fatal("普通目录不应识别为 Git 仓库")
	}
	if app.detail.gitBranchErr == "" {
		t.Fatal("应记录非 Git 仓库原因")
	}
}

// TestDetailGitDefaultBranchOptions 验证高级设置中的默认分支下拉：当前值置顶、合并本地/远端分支、去重并规范化远端分支名。
func TestDetailGitDefaultBranchOptions(t *testing.T) {
	app := &App{}
	app.detail.gitBranches = []string{"main", "dev", "origin/feature/login", "origin/HEAD", "HEAD@abc123"}
	if got, want := strings.Join(app.detailGitDefaultBranchOptions("origin", "release/1.2"), ","), "release/1.2,main,dev,feature/login"; got != want {
		t.Fatalf("分支选项 = %q，期望 %q", got, want)
	}
	if got, want := strings.Join(app.detailGitDefaultBranchOptions("origin", "main"), ","), "main,dev,feature/login"; got != want {
		t.Fatalf("当前分支已在列表时选项 = %q，期望 %q", got, want)
	}
	// 自定义远端名同样去掉远端前缀
	if got, want := strings.Join(app.detailGitDefaultBranchOptions("upstream", "main"), ","), "main,dev,origin/feature/login"; got != want {
		t.Fatalf("自定义远端选项 = %q，期望 %q", got, want)
	}
	// 未读取到分支列表时至少保留当前值；当前值为空时回退 main
	empty := &App{}
	if got := strings.Join(empty.detailGitDefaultBranchOptions("", ""), ","); got != "main" {
		t.Fatalf("空分支列表选项 = %q，期望 main", got)
	}
}
