// Package build 内的通用外部工具执行器：所有构建插件共用的子进程骨架。
// （Windows 下 .cmd 需 cmd /c 包装、隐藏控制台窗口、stdout/stderr 流式泵、stop 信号杀进程。）
// 对应 Rust 版 src/build/exec.rs。
package build

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ToolRun 一次外部工具运行。
type ToolRun struct {
	// Label 日志文案里的工具名（如 "Maven"），用于错误/中止消息。
	Label      string
	Program    string
	Args       []string
	CurrentDir string
	// Envs 环境变量覆盖（如 JAVA_HOME）；同时继承调用进程已有变量。
	Envs   []EnvVar
	OnLine func(string)
	Stop   context.Context
}

// EnvVar 环境变量覆盖项。
type EnvVar struct{ Key, Value string }

// MaxLogLineBytes 单行日志最大字节数，超过即截断（功能设计 2.5 规则 3）。
const MaxLogLineBytes = 64 * 1024

// failTailLines 构建失败时附带的最近输出行数。
const failTailLines = 50

// RunTool 执行外部工具并流式回传输出；stop 触发（用户取消或超时）时杀掉整个进程树。
func RunTool(t *ToolRun) error {
	info, err := osStat(t.CurrentDir)
	if err != nil || !info.IsDir() {
		slog.Error("构建目录不存在", "dir", t.CurrentDir)
		return fmt.Errorf("项目目录不存在: %s", t.CurrentDir)
	}
	if t.Stop == nil {
		t.Stop = context.Background()
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// .cmd/.bat 无法被 CreateProcess 直接执行，必须经 cmd /c 包装。
		cmd = exec.Command("cmd", "/c", t.Program)
	} else {
		cmd = exec.Command(t.Program)
	}
	cmd.Args = append(cmd.Args, t.Args...)
	cmd.Dir = t.CurrentDir
	cmd.Stdout = nil
	cmd.Stderr = nil
	// WaitDelay：子进程退出后若仍有孙进程占着 stdout/stderr 管道，最多等 3s 就关闭管道并返回，
	// 避免 cmd.Wait() 永远卡住导致流水线无法收尾。
	cmd.WaitDelay = 3 * time.Second
	applySysProcAttr(cmd)
	// 继承父进程完整环境变量，再覆盖指定项（如 JAVA_HOME）。
	// 注意：若 cmd.Env 只写覆盖项，子进程会丢失 TEMP/PATH/USERPROFILE 等变量，
	// 导致 mvnd 原生客户端把临时文件解压到 C:\Windows 并初始化失败。
	cmd.Env = mergeEnv(os.Environ(), t.Envs)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("启动 %s 失败: %w", t.Label, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("启动 %s 失败: %w", t.Label, err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 %s 失败 (%s): %w", t.Label, t.Program, err)
	}
	// Windows：把子进程放进独立 Job Object，停止时整组强杀（含 cmd → *.cmd → java/node 等孙进程）。
	// Unix 下为空实现（靠 Setpgid 杀进程组）。
	attachProcessJob(cmd)

	// 保留最近 failTailLines 行，构建失败时随错误一起返回（失败摘要：退出码 + 最后 50 行）。
	var tailMu sync.Mutex
	var recent []string
	record := func(line string) {
		if strings.TrimSpace(line) == "" {
			return
		}
		if len(line) > 400 {
			runes := []rune(line)
			if len(runes) > 200 {
				line = string(runes[:200]) + " …"
			}
		}
		tailMu.Lock()
		recent = append(recent, line)
		if len(recent) > failTailLines {
			recent = recent[len(recent)-failTailLines:]
		}
		tailMu.Unlock()
	}
	var wg sync.WaitGroup
	pump := func(r io.Reader, onLine func(string)) {
		defer wg.Done()
		// 用 bufio.Reader 逐行读取：超长行（无换行或 >64KB）截断到 MaxLogLineBytes 后继续，
		// 不会像 Scanner 那样因 token too long 提前中止。
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			line, _, rerr := readLogLine(br)
			// 过滤纯空白行：部分构建工具（如 mvnd 回退到内置 Maven / 进度刷新器）会以极高频率输出空行，
			// 若原样转发会瞬间刷满界面与日志文件（曾出现 20MB+ 全是 "[HH:MM:SS] " 的日志）。
			// 注意：EOF 时 readLogLine 可能返回空串，也必须忽略，不能把空串当成一条日志。
			if strings.TrimSpace(line) != "" && onLine != nil {
				record(line)
				onLine(line)
			}
			if rerr != nil {
				return
			}
		}
	}
	wg.Add(2)
	go pump(stdout, t.OnLine)
	go pump(stderr, t.OnLine)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case <-t.Stop.Done():
		// 1) 强杀整棵进程树（Job Object / 进程组），避免构建进程成为孤儿继续跑；
		_ = killProcess(cmd)
		// 2) 主动关闭 stdout/stderr 读端，打断可能仍持有管道写端的残留孙进程，
		//    让 pump goroutine 立刻退出，不再继续往界面/日志文件刷行。
		_ = stdout.Close()
		_ = stderr.Close()
		// 3) 最多等 2s 回收 pump，确保 RunTool 尽快返回（停止后用户要马上重新打包）。
		waitDone := make(chan struct{})
		go func() { wg.Wait(); close(waitDone) }()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
		if t.Stop.Err() == context.DeadlineExceeded {
			slog.Warn("构建超时被终止", "tool", t.Label)
			return fmt.Errorf("%s 构建超时，已终止", t.Label)
		}
		slog.Info("构建被用户中止", "tool", t.Label)
		return fmt.Errorf("构建已被用户中止")
	case err := <-done:
		// 子进程正常退出后释放 Job 句柄（KILL_ON_JOB_CLOSE 顺带清理残留孙进程）。
		releaseProcessJob(cmd)
		wg.Wait()
		if err != nil {
			code := -1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			slog.Error("构建失败", "tool", t.Label, "exit", code, "dir", t.CurrentDir)
			tailMu.Lock()
			lines := append([]string(nil), recent...)
			tailMu.Unlock()
			if len(lines) > 0 {
				return fmt.Errorf("%s 构建失败 exit=%d，最后 %d 行输出：\n%s", t.Label, code, len(lines), strings.Join(lines, "\n"))
			}
			return fmt.Errorf("%s 构建失败 exit=%d", t.Label, code)
		}
		slog.Info("构建成功", "tool", t.Label)
		return nil
	}
}

// logLineBufPool 复用逐行读取缓冲区，减少高频构建日志下的临时分配与 GC 压力。
var logLineBufPool = sync.Pool{New: func() any { return make([]byte, 0, 1024) }}

// readLogLine 读取一行（不含换行符）；超过 MaxLogLineBytes 的部分丢弃并标记 tooLong。
// 返回的 rerr 仅在 EOF 或读错误时非 nil（EOF 前若有内容仍会先返回该行）。
func readLogLine(br *bufio.Reader) (line string, tooLong bool, rerr error) {
	buf := logLineBufPool.Get().([]byte)[:0]
	defer func() {
		if cap(buf) <= 2*MaxLogLineBytes {
			logLineBufPool.Put(buf[:0])
		}
	}()
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf) < MaxLogLineBytes {
			remain := MaxLogLineBytes - len(buf)
			if len(chunk) > remain {
				buf = append(buf, chunk[:remain]...)
				tooLong = true
			} else {
				buf = append(buf, chunk...)
			}
		} else if len(chunk) > 0 {
			tooLong = true
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		line = strings.TrimRight(decodeToolOutput(buf), "\r\n")
		if tooLong {
			line += " …（行过长已截断）"
		}
		if err == io.EOF {
			if len(line) == 0 && !tooLong {
				return "", false, io.EOF
			}
			// 返回最后一行内容，同时提示调用方结束
			return line, tooLong, io.EOF
		}
		if err != nil {
			// 非 EOF 读错误（典型：管道被 cmd.Wait/Close 打断后返回 ErrClosed）必须透传给调用方；
			// 若这里返回 nil，pump 会把它当正常行无限重试，bufio 缓存错误后每次立即返回空行，
			// 形成空转死循环并持续占满多核 CPU。
			return line, tooLong, err
		}
		return line, tooLong, nil
	}
}

// mergeEnv 把覆盖项合并进基础环境变量列表：同名（Windows 忽略大小写）的覆盖，
// 其余保持原样。
func mergeEnv(base []string, overrides []EnvVar) []string {
	out := append([]string(nil), base...)
	for _, ov := range overrides {
		prefix := ov.Key + "="
		replaced := false
		for i, kv := range out {
			if runtime.GOOS == "windows" {
				if len(kv) >= len(prefix) && strings.EqualFold(kv[:len(prefix)], prefix) {
					out[i] = prefix + ov.Value
					replaced = true
					break
				}
			} else if strings.HasPrefix(kv, prefix) {
				out[i] = prefix + ov.Value
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, prefix+ov.Value)
		}
	}
	return out
}
