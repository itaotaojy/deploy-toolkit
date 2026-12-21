package gitsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// BranchList 项目目录的 Git 分支信息（只读，不访问网络）。
type BranchList struct {
	Current  string   // 当前分支；分离 HEAD 时为 “HEAD@<short sha>”
	Local    []string // 本地分支（当前分支置顶，其余按字母排序）
	Remote   []string // 远端独有分支（remote/branch，已存在同名本地分支的会被过滤）
	Branches []string // 下拉选项：Local + Remote
}

// ListBranches 读取项目目录的本地分支与远端独有分支。
// 只执行只读 git 命令（for-each-ref / symbolic-ref），不拉取远端、不阻塞网络。
func ListBranches(ctx context.Context, projectDir string) (BranchList, error) {
	var out BranchList
	dir := strings.TrimSpace(projectDir)
	if dir == "" {
		return out, errors.New("项目目录为空")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return out, fmt.Errorf("项目目录不存在或不是目录：%s", dir)
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return out, errors.New("未找到 git 命令，请先安装 Git 并加入 PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(cctx, gitBin, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		applyNoWindow(cmd)
		b, rerr := cmd.CombinedOutput()
		text := strings.TrimSpace(string(b))
		if rerr != nil {
			if errors.Is(cctx.Err(), context.DeadlineExceeded) {
				return text, errors.New("读取 Git 分支超时")
			}
			return text, rerr
		}
		return text, nil
	}

	inside, err := run("rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return out, fmt.Errorf("项目目录不是 Git 仓库：%s", dir)
	}

	// 当前分支：正常为分支名；分离 HEAD 时用短 SHA 标识，仍可展示。
	if cur, cerr := run("symbolic-ref", "--quiet", "--short", "HEAD"); cerr == nil {
		out.Current = strings.TrimSpace(cur)
	}
	if out.Current == "" {
		if sha, serr := run("rev-parse", "--short", "HEAD"); serr == nil && strings.TrimSpace(sha) != "" {
			out.Current = "HEAD@" + strings.TrimSpace(sha)
		}
	}

	localSet := map[string]bool{}
	if outText, lerr := run("for-each-ref", "--format=%(refname:short)", "refs/heads"); lerr == nil {
		for _, line := range splitLines(outText) {
			if line == "" {
				continue
			}
			if !localSet[line] {
				localSet[line] = true
				out.Local = append(out.Local, line)
			}
		}
	}
	// 当前分支必须出现在选项里（例如空仓库尚未产生 ref 时 symbolic-ref 仍有分支名）。
	if out.Current != "" && !localSet[out.Current] {
		out.Local = append(out.Local, out.Current)
		localSet[out.Current] = true
	}
	sort.Strings(out.Local)
	if out.Current != "" {
		for i, b := range out.Local {
			if b == out.Current {
				if i > 0 {
					for j := i; j > 0; j-- {
						out.Local[j] = out.Local[j-1]
					}
					out.Local[0] = out.Current
				}
				break
			}
		}
	}

	if outText, rerr := run("for-each-ref", "--format=%(refname:short)", "refs/remotes"); rerr == nil {
		seen := map[string]bool{}
		for _, line := range splitLines(outText) {
			if line == "" || strings.HasSuffix(line, "/HEAD") || !strings.Contains(line, "/") {
				continue
			}
			// origin/foo → 本地已有 foo 时不再重复展示远端项。
			localName := line[strings.Index(line, "/")+1:]
			if localName == "" || localSet[localName] || seen[line] {
				continue
			}
			seen[line] = true
			out.Remote = append(out.Remote, line)
		}
		sort.Strings(out.Remote)
	}

	out.Branches = append(out.Branches, out.Local...)
	out.Branches = append(out.Branches, out.Remote...)
	return out, nil
}

// CheckoutBranch 切换项目目录的本地分支（不强制覆盖、不丢弃未提交修改）。
// branch 可以是本地分支名，也可以是远端独有分支 “remote/branch”：
// 后者会自动创建同名本地分支并建立跟踪关系。
// 返回切换后的本地分支名。
func CheckoutBranch(ctx context.Context, projectDir, branch string, timeout time.Duration) (string, error) {
	dir := strings.TrimSpace(projectDir)
	if dir == "" {
		return "", errors.New("项目目录为空，无法切换分支")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("项目目录不存在或不是目录：%s", dir)
	}
	option := strings.TrimSpace(branch)
	if err := ValidateBranch(option); err != nil {
		return "", err
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "", errors.New("未找到 git 命令，请先安装 Git 并加入 PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	refExists := func(ref string) bool {
		cmd := exec.CommandContext(cctx, gitBin, "-C", dir, "show-ref", "--verify", "--quiet", ref)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		applyNoWindow(cmd)
		return cmd.Run() == nil
	}

	runCheckout := func(args ...string) (string, error) {
		cmd := exec.CommandContext(cctx, gitBin, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		applyNoWindow(cmd)
		b, rerr := cmd.CombinedOutput()
		text := strings.TrimSpace(SanitizeOutput(string(b)))
		if rerr == nil {
			return text, nil
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return text, errors.New("切换分支超时，请稍后重试")
		}
		if text == "" {
			return text, rerr
		}
		rs := []rune(text)
		if len(rs) > 360 {
			text = string(rs[:360]) + "…"
		}
		return text, errors.New(text)
	}

	// 本地已有该分支：直接 checkout（不自动 reset / 不强制覆盖工作区修改）。
	if refExists("refs/heads/" + option) {
		if _, err := runCheckout("checkout", option); err != nil {
			return "", err
		}
		return option, nil
	}

	// 远端独有分支：origin/feature/x → 本地 feature/x 并跟踪 origin/feature/x。
	idx := strings.Index(option, "/")
	if idx <= 0 || idx == len(option)-1 {
		return "", fmt.Errorf("本地不存在分支：%s", option)
	}
	localName := option[idx+1:]
	if err := ValidateBranch(localName); err != nil {
		return "", err
	}
	if !refExists("refs/remotes/" + option) {
		return "", fmt.Errorf("本地不存在分支：%s", option)
	}
	if refExists("refs/heads/" + localName) {
		return "", fmt.Errorf("本地分支「%s」已存在，请直接选择本地分支", localName)
	}
	if _, err := runCheckout("checkout", "-b", localName, "--track", option); err != nil {
		return "", err
	}
	return localName, nil
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	parts := strings.Split(s, "\n")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
