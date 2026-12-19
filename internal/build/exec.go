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

// RunTool 执行外部工具并流式回传输出；stop 触发时杀掉子进程并返回「已中止」。
func RunTool(t *ToolRun) error {
	info, err := osStat(t.CurrentDir)
	if err != nil || !info.IsDir() {
		slog.Error("构建目录不存在", "dir", t.CurrentDir)
		return fmt.Errorf("项目目录不存在: %s", t.CurrentDir)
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

	var wg sync.WaitGroup
	pump := func(r io.Reader, onLine func(string)) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if onLine != nil {
				onLine(sc.Text())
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
		_ = killProcess(cmd)
		wg.Wait()
		slog.Info("构建被用户中止", "tool", t.Label)
		return fmt.Errorf("构建已被用户中止")
	case err := <-done:
		wg.Wait()
		if err != nil {
			code := -1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			slog.Error("构建失败", "tool", t.Label, "exit", code, "dir", t.CurrentDir)
			return fmt.Errorf("%s 构建失败 exit=%d（详见上方输出）", t.Label, code)
		}
		slog.Info("构建成功", "tool", t.Label)
		return nil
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
