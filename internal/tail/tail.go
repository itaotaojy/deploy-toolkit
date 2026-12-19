// Package tail 远程日志 tail：`tail -n 200 -f <path>`，ERROR/WARN 着色事件推送。
// 支持多流并发：每个 (host_id, path) 组合一个独立流，key 用 \u0001 分隔。
// 对应 Rust 版 src/tail.rs。
package tail

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
)

// Separator tail 流键分隔符。
const Separator = "\u0001"

// Key tail 流唯一键：host_id + path。
func Key(hostID, path string) string { return hostID + Separator + path }

// Manager tail 任务句柄表。
type Manager struct {
	mu      sync.Mutex
	streams map[string]context.CancelFunc
}

// NewManager 创建 tail 管理器。
func NewManager() *Manager { return &Manager{streams: map[string]context.CancelFunc{}} }

// Start 启动（替换同 key 的旧 tail 任务；同主机不同路径互不影响）。
func (m *Manager) Start(deps *pipeline.Deps, host *model.Host, path *string) {
	logPath := strings.TrimSpace(host.LogPath)
	if path != nil && strings.TrimSpace(*path) != "" {
		logPath = strings.TrimSpace(*path)
	}
	if logPath == "" {
		logPath = "/var/log/syslog"
	}
	key := Key(host.ID, logPath)
	m.StopStream(key)

	cmd := fmt.Sprintf("tail -n 200 -f '%s'", strings.ReplaceAll(logPath, "'", "'\\''"))
	ctx, cancel := context.WithCancel(context.Background())

	m.mu.Lock()
	m.streams[key] = cancel
	m.mu.Unlock()

	go func() {
		slog.Info("tail 启动", "host", host.Name, "path", logPath)
		err := runStream(ctx, deps, host, logPath, cmd)
		if err != nil {
			slog.Error("tail 异常", "host", host.Name, "path", logPath, "err", err)
			deps.Evt <- events.Toast{OK: false, Message: fmt.Sprintf("tail 异常 (%s): %v", logPath, err)}
		}
		m.mu.Lock()
		delete(m.streams, key)
		m.mu.Unlock()
		deps.Evt <- events.TailStopped{HostID: host.ID, Path: logPath}
		slog.Info("tail 结束", "host", host.Name, "path", logPath)
	}()
}

// runStream 在独立 goroutine 中执行远程 tail；context 取消或扫描出错时退出。
func runStream(ctx context.Context, deps *pipeline.Deps, host *model.Host, logPath, cmd string) error {
	client, err := deps.SSH.Get(deps.Store, host, deps.Insecure.Load())
	if err != nil {
		return fmt.Errorf("[TAIL] 连接失败: %w", err)
	}
	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("[TAIL] 打开 channel 失败: %w", err)
	}
	defer session.Close()
	stdout, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	if err := session.Start(cmd); err != nil {
		return fmt.Errorf("[TAIL] exec tail 失败: %w", err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	done := make(chan error, 1)
	go func() {
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			if line == "" {
				continue
			}
			deps.Evt <- events.TailLine{
				HostID: host.ID,
				Path:   logPath,
				Line:   line,
				Level:  events.FromLine(line),
			}
		}
		done <- sc.Err()
	}()
	select {
	case <-ctx.Done():
		_ = session.Close()
		return nil
	case err := <-done:
		return err
	}
}

// StopStream 停止单个 (host_id, path) 流。
func (m *Manager) StopStream(key string) {
	m.mu.Lock()
	if cancel, ok := m.streams[key]; ok {
		cancel()
		delete(m.streams, key)
	}
	m.mu.Unlock()
}

// StopTail 停止 tail：path 非空停单个流；空停该主机全部流。
func (m *Manager) StopTail(hostID string, path *string) {
	if path != nil && strings.TrimSpace(*path) != "" {
		m.StopStream(Key(hostID, strings.TrimSpace(*path)))
		return
	}
	prefix := hostID + Separator
	m.mu.Lock()
	var keys []string
	for k := range m.streams {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	m.mu.Unlock()
	for _, k := range keys {
		m.StopStream(k)
	}
}

// StopAll 停止全部 tail 流。
func (m *Manager) StopAll() {
	m.mu.Lock()
	var keys []string
	for k := range m.streams {
		keys = append(keys, k)
	}
	m.mu.Unlock()
	for _, k := range keys {
		m.StopStream(k)
	}
}
