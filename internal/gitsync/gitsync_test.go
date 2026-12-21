package gitsync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setupGit 创建 bare 远端 + 本地克隆，返回 (bare, work, src) 。
func setupGit(t *testing.T) (string, string, string) {
	t.Helper()
	base := t.TempDir()
	bare := filepath.Join(base, "remote.git")
	runGit(t, base, "init", "--bare", bare)
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "init", "-b", "main")
	runGit(t, src, "config", "user.email", "test@example.com")
	runGit(t, src, "config", "user.name", "tester")
	writeFile(t, filepath.Join(src, "a.txt"), "v1")
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "c1")
	runGit(t, src, "remote", "add", "origin", bare)
	runGit(t, src, "push", "-u", "origin", "main")
	runGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	work := filepath.Join(base, "work")
	runGit(t, base, "clone", bare, work)
	return bare, work, src
}

func TestValidateBranch(t *testing.T) {
	for _, ok := range []string{"main", "feature/login", "release-1.2.0", "a_b"} {
		if err := ValidateBranch(ok); err != nil {
			t.Errorf("应合法: %q err=%v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "a..b", "a b", "x.lock", "a/", "a~1", "a^2", "a:b", "a?b", "a@{1}"} {
		if err := ValidateBranch(bad); err == nil {
			t.Errorf("应非法: %q", bad)
		}
	}
}

func TestSyncCheckoutNewBranchAndFastForward(t *testing.T) {
	_, work, src := setupGit(t)
	// 远端创建 feature/login 分支
	runGit(t, src, "checkout", "-b", "feature/login")
	writeFile(t, filepath.Join(src, "a.txt"), "feature")
	runGit(t, src, "commit", "-am", "feat")
	runGit(t, src, "push", "-u", "origin", "feature/login")
	sha := runGit(t, src, "rev-parse", "HEAD")

	var logs []string
	res, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "feature/login", Timeout: 30 * time.Second}, func(line string, errLine bool) { logs = append(logs, line) })
	if err != nil {
		t.Fatalf("Sync 失败: %v logs=%v", err, logs)
	}
	if res.Branch != "feature/login" || res.Commit != sha || res.Short != sha[:7] {
		t.Fatalf("结果异常: %+v", res)
	}
	got, _ := os.ReadFile(filepath.Join(work, "a.txt"))
	if string(got) != "feature" {
		t.Fatalf("工作区未切到新分支内容: %q", got)
	}
	if cur := runGit(t, work, "rev-parse", "--abbrev-ref", "HEAD"); cur != "feature/login" {
		t.Fatalf("当前分支不对: %s", cur)
	}
	// 远端前进后再 Sync：快进成功
	writeFile(t, filepath.Join(src, "a.txt"), "feature2")
	runGit(t, src, "commit", "-am", "feat2")
	runGit(t, src, "push")
	sha2 := runGit(t, src, "rev-parse", "HEAD")
	res2, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "feature/login"}, nil)
	if err != nil || res2.Commit != sha2 {
		t.Fatalf("快进失败: %v %+v", err, res2)
	}
}

func TestSyncDirtyWorktreeRejected(t *testing.T) {
	_, work, _ := setupGit(t)
	writeFile(t, filepath.Join(work, "dirty.txt"), "uncommitted")
	_, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "main"}, nil)
	if err == nil || !strings.Contains(err.Error(), "未提交修改") {
		t.Fatalf("脏工作区应拒绝: %v", err)
	}
}

func TestSyncMissingBranchAndNotRepo(t *testing.T) {
	_, work, _ := setupGit(t)
	if _, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "no-such"}, nil); err == nil || !strings.Contains(err.Error(), "不存在分支") {
		t.Fatalf("不存在分支应失败: %v", err)
	}
	if _, err := Sync(context.Background(), Options{ProjectDir: t.TempDir(), Branch: "main"}, nil); err == nil || !strings.Contains(err.Error(), "不是 Git 仓库") {
		t.Fatalf("非仓库应失败: %v", err)
	}
}

func TestSyncDivergedRejected(t *testing.T) {
	_, work, src := setupGit(t)
	runGit(t, work, "config", "user.email", "test@example.com")
	runGit(t, work, "config", "user.name", "tester")
	writeFile(t, filepath.Join(work, "local.txt"), "local")
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "local")
	writeFile(t, filepath.Join(src, "a.txt"), "remote2")
	runGit(t, src, "commit", "-am", "remote2")
	runGit(t, src, "push")
	_, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "main"}, nil)
	if err == nil || !strings.Contains(err.Error(), "分叉") {
		t.Fatalf("分叉应失败: %v", err)
	}
}

func TestSyncIndexLockDetected(t *testing.T) {
	_, work, _ := setupGit(t)
	lock := filepath.Join(work, ".git", "index.lock")
	writeFile(t, lock, "locked")
	_, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "main"}, nil)
	if err == nil || !strings.Contains(err.Error(), "index.lock") {
		t.Fatalf("存在 index.lock 时应给出可读错误: %v", err)
	}
	if _, statErr := os.Stat(lock); statErr != nil {
		t.Fatalf("不应自动删除 index.lock: %v", statErr)
	}
	_ = os.Remove(lock)
	if _, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "origin", Branch: "main"}, nil); err != nil {
		t.Fatalf("移除 index.lock 后应成功: %v", err)
	}
}

func TestSyncFetchErrorIncludesStderrTail(t *testing.T) {
	_, work, _ := setupGit(t)
	_, err := Sync(context.Background(), Options{ProjectDir: work, Remote: "nosuch", Branch: "main"}, nil)
	if err == nil {
		t.Fatal("不存在的远端应失败")
	}
	if !strings.Contains(err.Error(), "Git 拉取失败") || !strings.Contains(strings.ToLower(err.Error()), "does not appear") {
		t.Fatalf("错误文案应包含远端 stderr 摘要: %v", err)
	}
}

func TestSanitizeOutput(t *testing.T) {
	in := "fatal: unable to access 'https://user:secret@github.com/org/repo.git/': 403"
	out := SanitizeOutput(in)
	if strings.Contains(out, "secret") || strings.Contains(out, "user:") {
		t.Fatalf("未脱敏: %s", out)
	}
	if !strings.Contains(out, "https://***@github.com") {
		t.Fatalf("脱敏格式异常: %s", out)
	}
}

func TestListAndCheckoutBranches(t *testing.T) {
	_, work, src := setupGit(t)
	runGit(t, work, "config", "user.email", "test@example.com")
	runGit(t, work, "config", "user.name", "tester")
	// 本地分支 dev
	runGit(t, work, "branch", "dev")
	// 远端独有分支 feature/x（本地尚未建立）
	runGit(t, src, "checkout", "-b", "feature/x")
	writeFile(t, filepath.Join(src, "a.txt"), "feature-x")
	runGit(t, src, "commit", "-am", "feature x")
	runGit(t, src, "push", "-u", "origin", "feature/x")
	runGit(t, work, "fetch", "origin")

	bl, err := ListBranches(context.Background(), work)
	if err != nil {
		t.Fatalf("ListBranches 失败: %v", err)
	}
	if bl.Current != "main" {
		t.Fatalf("当前分支 = %q, want main", bl.Current)
	}
	if len(bl.Local) < 2 || bl.Local[0] != "main" || !strings.Contains(strings.Join(bl.Local, ","), "dev") {
		t.Fatalf("本地分支异常: %+v", bl.Local)
	}
	joined := strings.Join(bl.Branches, ",")
	if !strings.Contains(joined, "origin/feature/x") {
		t.Fatalf("应展示远端独有分支: %v", bl.Branches)
	}
	if strings.Contains(joined, "origin/main") {
		t.Fatalf("已有同名本地分支时不应重复远端项: %v", bl.Branches)
	}

	got, err := CheckoutBranch(context.Background(), work, "dev", 10*time.Second)
	if err != nil || got != "dev" {
		t.Fatalf("切到本地分支 dev 失败: got=%q err=%v", got, err)
	}
	if cur := runGit(t, work, "rev-parse", "--abbrev-ref", "HEAD"); cur != "dev" {
		t.Fatalf("切换后当前分支 = %s, want dev", cur)
	}

	got, err = CheckoutBranch(context.Background(), work, "origin/feature/x", 10*time.Second)
	if err != nil || got != "feature/x" {
		t.Fatalf("切到远端分支失败: got=%q err=%v", got, err)
	}
	if cur := runGit(t, work, "rev-parse", "--abbrev-ref", "HEAD"); cur != "feature/x" {
		t.Fatalf("切换后当前分支 = %s, want feature/x", cur)
	}
	data, _ := os.ReadFile(filepath.Join(work, "a.txt"))
	if string(data) != "feature-x" {
		t.Fatalf("切换后工作区内容 = %q, want feature-x", data)
	}

	if _, err := CheckoutBranch(context.Background(), work, "no-such-branch", 5*time.Second); err == nil || !strings.Contains(err.Error(), "不存在分支") {
		t.Fatalf("不存在的分支应失败: %v", err)
	}
	if _, err := ListBranches(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "不是 Git 仓库") {
		t.Fatalf("非 Git 仓库应失败: %v", err)
	}
}

func TestRepoLock(t *testing.T) {
	dir := t.TempDir()
	rel, ok := AcquireRepo(dir)
	if !ok {
		t.Fatal("首次应获得锁")
	}
	if _, ok2 := AcquireRepo(dir); ok2 {
		t.Fatal("重复获取应失败")
	}
	rel()
	if r2, ok3 := AcquireRepo(dir); !ok3 {
		t.Fatal("释放后应可获取")
	} else {
		r2()
	}
}
