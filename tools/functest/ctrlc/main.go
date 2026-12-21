// ctrlc 测试辅助程序：为子进程分配一个新的控制台并发送 Ctrl+C，
// 用来验证 `dtk run` 在真实控制台信号下的优雅停机行为（PowerShell 工具会话
// 没有控制台，无法直接发送 CTRL_C_EVENT）。
//
// 用法：ctrlc.exe -- <exe> [args...]
// 输出：子进程退出码、是否超时、捕获的 stdout/stderr。
//
// 实现：入口进程以 CREATE_NEW_CONSOLE 重新启动自身作为 worker（新进程会获得
// 一个真实控制台），worker 启动目标进程继承该控制台，然后向控制台发送 CTRL_C_EVENT。
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const createNewConsole = 0x00000010

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleCtrlHandler    = kernel32.NewProc("SetConsoleCtrlHandler")
	procGenerateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")
	procGetConsoleWindow         = kernel32.NewProc("GetConsoleWindow")
)

// lockedBuffer 并发安全的输出缓冲（读取 Len/String 与管道写入并发）。
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--worker" {
		os.Exit(worker(args[1:]))
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法：ctrlc -- <exe> [args...]")
		os.Exit(2)
	}
	// 以 CREATE_NEW_CONSOLE 启动 worker，使其获得真实控制台。
	wcmd := exec.Command(os.Args[0], append([]string{"--worker"}, args...)...)
	wcmd.Env = append(os.Environ(), "CTRLC_WORKER=1")
	wcmd.Stdout, wcmd.Stderr, wcmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	wcmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsole}
	if err := wcmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "启动 worker 失败:", err)
		os.Exit(1)
	}
}

func worker(args []string) int {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		fmt.Fprintln(os.Stderr, "worker 未获得控制台")
		return 1
	}

	// 1) 启动子进程（继承当前控制台），stdout/stderr 走管道便于验证。
	cmd := exec.Command(args[0], args[1:]...)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "启动子进程失败:", err)
		return 1
	}
	var outBuf, errBuf lockedBuffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&outBuf, stdout) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, stderr) }()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// 2) 让本 worker 忽略 Ctrl+C（子进程已启动，不会继承该属性）。
	procSetConsoleCtrlHandler.Call(0, 1)

	// 3) 等子进程打印启动信息（或提前退出）后再发送 CTRL_C_EVENT。
	deadline := time.Now().Add(10 * time.Second)
	earlyExit := false
	for time.Now().Before(deadline) {
		select {
		case <-done:
			earlyExit = true
		default:
		}
		if earlyExit || outBuf.Len() > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)

	var waitErr error
	timedOut := false
	sent := false
	if earlyExit {
		waitErr = <-done
	} else {
		// 4) 向控制台中的所有进程发送 CTRL_C_EVENT。
		r, _, err := procGenerateConsoleCtrlEvent.Call(0, 0) // CTRL_C_EVENT=0, group=0
		sent = r != 0
		if !sent {
			fmt.Fprintln(os.Stderr, "GenerateConsoleCtrlEvent 失败:", err)
		}
		select {
		case waitErr = <-done:
		case <-time.After(15 * time.Second):
			timedOut = true
			_ = cmd.Process.Kill()
			waitErr = <-done
		}
	}
	wg.Wait()

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	fmt.Printf("CTRL_C_SENT=%v\nTIMED_OUT=%v\nEXIT_CODE=%d\n---STDOUT---\n%s\n---STDERR---\n%s\n",
		sent, timedOut, exitCode, outBuf.String(), errBuf.String())
	return 0
}