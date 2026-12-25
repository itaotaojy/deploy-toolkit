package build

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// isMvndFallbackLine 判断输出行是否是 mvnd.cmd 因 JDK 低于 11 回退到内置 Maven 的提示。
func isMvndFallbackLine(line string) bool {
	return strings.Contains(strings.ToLower(line), "fallback to the embedded maven")
}

// mavenDaemonIdleStop：构建成功后不立即执行 mvnd --stop，而是等守护进程空闲这么久再回收。
// 连续打包时直接复用同一个守护进程（省掉重启 JVM / 预热的时间），同时避免每次构建后都
// 调用一次 --stop（在 JDK8 回退内置 Maven 等场景下，--stop 只会打印用法并退出，或超时）。
const mavenDaemonIdleStop = 3 * time.Minute

var mavenDaemonStop struct {
	mu      sync.Mutex
	timer   *time.Timer
	program string
	envs    []EnvVar
	dir     string
}

// scheduleMavenDaemonStop 延迟回收 mvnd 守护进程：每次新的成功构建都会重置空闲计时。
func scheduleMavenDaemonStop(program string, envs []EnvVar, dir string) {
	mavenDaemonStop.mu.Lock()
	defer mavenDaemonStop.mu.Unlock()
	if mavenDaemonStop.timer != nil {
		mavenDaemonStop.timer.Stop()
	}
	mavenDaemonStop.program = program
	mavenDaemonStop.envs = append([]EnvVar(nil), envs...)
	mavenDaemonStop.dir = dir
	mavenDaemonStop.timer = time.AfterFunc(mavenDaemonIdleStop, func() {
		mavenDaemonStop.mu.Lock()
		p, e, d := mavenDaemonStop.program, mavenDaemonStop.envs, mavenDaemonStop.dir
		mavenDaemonStop.program, mavenDaemonStop.envs, mavenDaemonStop.dir = "", nil, ""
		mavenDaemonStop.timer = nil
		mavenDaemonStop.mu.Unlock()
		if p != "" {
			stopMavenDaemon(p, e, d, stopDaemonTimeout)
		}
	})
}

// cancelMavenDaemonStop 取消尚未触发的空闲回收（用户关闭“构建后停守护进程”时使用）。
func cancelMavenDaemonStop() {
	mavenDaemonStop.mu.Lock()
	defer mavenDaemonStop.mu.Unlock()
	if mavenDaemonStop.timer != nil {
		mavenDaemonStop.timer.Stop()
		mavenDaemonStop.timer = nil
	}
	mavenDaemonStop.program, mavenDaemonStop.envs, mavenDaemonStop.dir = "", nil, ""
}

// StopMavenDaemonOnExit 应用退出时立即清理尚未回收的 mvnd 守护进程，避免残留常驻内存。
func StopMavenDaemonOnExit(timeout time.Duration) {
	mavenDaemonStop.mu.Lock()
	if mavenDaemonStop.timer != nil {
		mavenDaemonStop.timer.Stop()
		mavenDaemonStop.timer = nil
	}
	p, e, d := mavenDaemonStop.program, mavenDaemonStop.envs, mavenDaemonStop.dir
	mavenDaemonStop.program, mavenDaemonStop.envs, mavenDaemonStop.dir = "", nil, ""
	mavenDaemonStop.mu.Unlock()
	if p != "" {
		if timeout <= 0 {
			timeout = stopDaemonTimeout
		}
		stopMavenDaemon(p, e, d, timeout)
	}
}

// stopMavenDaemon 结束后调用 mvnd --stop 关闭已注册的守护进程；失败仅记日志，不影响构建结果。
// 必须带超时：这是收尾动作，不能因为守护进程无响应把整条流水线卡住，超时后 RunTool 会强杀。
// 日志回调置空，避免收尾阶段再往已经关闭的 run 日志写内容。
func stopMavenDaemon(program string, envs []EnvVar, dir string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := RunTool(&ToolRun{
		Label:      "mvnd --stop",
		Program:    program,
		Args:       []string{"--stop"},
		CurrentDir: dir,
		Envs:       envs,
		Stop:       ctx,
	})
	if err != nil {
		slog.Warn("停止 mvnd 守护进程失败（可忽略）", "err", err)
	}
}