// Package gitsync 提供构建前的 Git 拉取与切分支步骤。
// 所有命令以参数数组执行（不经过 shell），不执行强制覆盖/重置/清理。
package gitsync

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Options Git 同步参数（来自部署配置与运行参数）。
type Options struct {
	ProjectDir string
	Remote     string // 默认 origin
	Branch     string // 已校验的目标分支
	Timeout    time.Duration
}

// Result 同步结果。
type Result struct {
	Branch string
	Commit string // 完整 SHA
	Short  string // 前 7 位
	Root   string // 仓库根目录
}

// LogFunc 输出日志回调；errLine 表示 stderr/错误级别。
type LogFunc func(line string, errLine bool)

var (
	branchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	remoteRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

// ValidateBranch 校验分支名（等价于 git check-ref-format --branch 的保守子集）。
func ValidateBranch(name string) error {
	b := strings.TrimSpace(name)
	if b == "" || len(b) > 200 {
		return errors.New("分支名不合法，请使用如 main、release/1.2 的分支名")
	}
	if !branchRe.MatchString(b) || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") ||
		strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".") || strings.HasSuffix(b, ".lock") ||
		strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "@{") {
		return errors.New("分支名不合法，请使用如 main、release/1.2 的分支名")
	}
	return nil
}

// ValidateRemote 校验远端名称。
func ValidateRemote(name string) error {
	r := strings.TrimSpace(name)
	if r == "" || len(r) > 100 || !remoteRe.MatchString(r) || strings.HasPrefix(r, "-") || strings.Contains(r, "..") {
		return errors.New("远端名称需以字母或数字开头，仅可包含字母、数字、._/-")
	}
	return nil
}

var urlCredRe = regexp.MustCompile(`(https?://)([^/\s@]+)@`)

// SanitizeOutput 脱敏 Git 输出中的 URL 凭据。
func SanitizeOutput(s string) string {
	return urlCredRe.ReplaceAllString(s, "${1}***@")
}

// repoSyncMu 按项目目录互斥（同一目录的 Git 同步/构建不能并发）。
var (
	repoMu   sync.Mutex
	repoBusy = map[string]struct{}{}
)

// AcquireRepo 非阻塞占用项目目录锁；已占用时返回 ok=false 与占用说明。
func AcquireRepo(dir string) (release func(), ok bool) {
	key := repoKey(dir)
	repoMu.Lock()
	defer repoMu.Unlock()
	if _, busy := repoBusy[key]; busy {
		return nil, false
	}
	repoBusy[key] = struct{}{}
	return func() {
		repoMu.Lock()
		delete(repoBusy, key)
		repoMu.Unlock()
	}, true
}

// AcquireRepoWait 与 AcquireRepo 相同，但会短暂轮询等待锁释放（最多 timeout）。
// 用于「用户刚点停止就立刻重新打包」的场景：上一次流水线的构建进程被杀、释放锁通常只需数百毫秒，
// 短暂等待可以避免用户立刻再点「打包」时直接报“项目目录正在被另一任务使用”。
func AcquireRepoWait(dir string, timeout time.Duration) (release func(), ok bool) {
	if release, ok := AcquireRepo(dir); ok {
		return release, true
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		if release, ok := AcquireRepo(dir); ok {
			return release, true
		}
	}
	return nil, false
}

func repoKey(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	abs = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs
}

// Sync 执行 fetch → 工作区检查 → 切分支/快进 → 记录 HEAD。
func Sync(ctx context.Context, opt Options, logf LogFunc) (Result, error) {
	var res Result
	log := func(line string, errLine bool) {
		if logf != nil {
			logf(SanitizeOutput(line), errLine)
		}
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return res, errors.New("未找到 git 命令，请先安装 Git 并加入 PATH")
	}
	dir := strings.TrimSpace(opt.ProjectDir)
	if dir == "" {
		return res, errors.New("项目目录为空，无法执行 Git 同步")
	}
	if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
		return res, fmt.Errorf("项目目录不存在或不是目录：%s", dir)
	}
	remote := strings.TrimSpace(opt.Remote)
	if remote == "" {
		remote = "origin"
	}
	branch := strings.TrimSpace(opt.Branch)
	if err := ValidateRemote(remote); err != nil {
		return res, err
	}
	if err := ValidateBranch(branch); err != nil {
		return res, err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	run := func(display string, args ...string) (string, error) {
		log(display, false)
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(cctx, gitBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		applyNoWindow(cmd)
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		if err := cmd.Start(); err != nil {
			return "", fmt.Errorf("启动 git 失败: %w", err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		werr := <-done
		out := strings.TrimSpace(buf.String())
		var tail []string
		if out != "" {
			sc := bufio.NewScanner(strings.NewReader(out))
			for sc.Scan() {
				log("  "+sc.Text(), werr != nil)
				if werr != nil {
					tail = append(tail, sc.Text())
					if len(tail) > 20 {
						tail = tail[len(tail)-20:]
					}
				}
			}
		}
		if werr != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return out, errors.New("Git 操作已被用户中止")
			}
			if errors.Is(cctx.Err(), context.DeadlineExceeded) {
				return out, fmt.Errorf("Git 操作超时（%d 秒），请检查网络或凭据", int(timeout.Seconds()))
			}
			if len(tail) > 0 {
				detail := SanitizeOutput(strings.Join(tail, " | "))
				rs := []rune(detail)
				if len(rs) > 400 {
					detail = string(rs[:400]) + "…"
				}
				return out, fmt.Errorf("%w：%s", werr, detail)
			}
			return out, werr
		}
		return out, nil
	}

	// 1. 校验仓库
	root, err := run("[GIT] git rev-parse --show-toplevel", "rev-parse", "--show-toplevel")
	if err != nil {
		return res, errors.New("项目目录不是 Git 仓库或目录不存在")
	}
	res.Root = strings.TrimSpace(strings.Split(strings.ReplaceAll(root, "\r\n", "\n"), "\n")[0])
	// 其他 Git 进程可能正在操作仓库：发现 index.lock 时直接给出可读提示，不自动删除。
	lockPath := filepath.Join(res.Root, ".git", "index.lock")
	if _, stErr := os.Stat(lockPath); stErr == nil {
		return res, fmt.Errorf("检测到 %s（可能有其他 Git 进程正在操作该仓库），请稍后重试或确认无进程后手动删除", lockPath)
	}

	// 2. fetch
	if _, err := run("[GIT] git fetch --prune "+remote, "fetch", "--prune", remote); err != nil {
		if strings.Contains(err.Error(), "超时") || strings.Contains(err.Error(), "中止") {
			return res, err
		}
		return res, fmt.Errorf("Git 拉取失败（%s）：%s", remote, errSummary(err))
	}

	// 3. 工作区干净检查
	stOut, err := run("[GIT] git status --porcelain", "status", "--porcelain")
	if err != nil {
		return res, fmt.Errorf("检查 Git 工作区失败：%s", errSummary(err))
	}
	if strings.TrimSpace(stOut) != "" {
		var files []string
		for _, line := range strings.Split(strings.ReplaceAll(stOut, "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if len(files) < 10 {
				files = append(files, line)
			}
		}
		return res, fmt.Errorf("工作区有未提交修改，请先提交或清理后重试（%s）", strings.Join(files, "；"))
	}

	// 4. 远端分支存在性
	remoteRef := "refs/remotes/" + remote + "/" + branch
	if _, err := run("[GIT] git rev-parse --verify "+remoteRef, "rev-parse", "--verify", remoteRef); err != nil {
		return res, fmt.Errorf("远端 %s 不存在分支 %s", remote, branch)
	}

	// 5. 切分支/快进
	localRef := "refs/heads/" + branch
	if _, err := run("[GIT] git show-ref --verify "+localRef, "show-ref", "--verify", "--quiet", localRef); err == nil {
		if _, err := run("[GIT] git checkout "+branch, "checkout", branch); err != nil {
			return res, fmt.Errorf("切换分支 %s 失败：%s", branch, errSummary(err))
		}
		if _, err := run("[GIT] git merge --ff-only "+remote+"/"+branch, "merge", "--ff-only", remote+"/"+branch); err != nil {
			return res, fmt.Errorf("本地分支 %s 与远端分叉，无法快进，请人工处理", branch)
		}
	} else {
		if _, err := run("[GIT] git checkout -b "+branch+" --track "+remote+"/"+branch, "checkout", "-b", branch, "--track", remote+"/"+branch); err != nil {
			return res, fmt.Errorf("创建并切换分支 %s 失败：%s", branch, errSummary(err))
		}
	}

	// 6. HEAD
	sha, err := run("[GIT] git rev-parse HEAD", "rev-parse", "HEAD")
	if err != nil {
		return res, fmt.Errorf("读取 Git 提交失败：%s", errSummary(err))
	}
	res.Branch = branch
	res.Commit = strings.TrimSpace(strings.Split(strings.ReplaceAll(sha, "\r\n", "\n"), "\n")[0])
	if len(res.Commit) > 7 {
		res.Short = res.Commit[:7]
	} else {
		res.Short = res.Commit
	}
	return res, nil
}

// errSummary 取错误最后一行并脱敏。
func errSummary(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if i := strings.LastIndex(s, "exit status"); i >= 0 {
		return "exit status " + strings.TrimSpace(s[i+len("exit status"):])
	}
	return SanitizeOutput(s)
}
