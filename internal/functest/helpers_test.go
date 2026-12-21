// Package functest 功能测试：以真实存储文件 / 本地 mock HTTP / 进程内 SSH+SFTP 服务
// 驱动已实现功能（Iter 1–4）的端到端验证，测试编号与 docs/functional-test-tasks.md 对应。
package functest

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/store"
)

// newStoreFile 在 dir 下创建测试数据库并返回 store 与 db 路径。
func newStoreFile(t *testing.T, dir string) (*store.Store, string) {
	t.Helper()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dbPath
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, _ := newStoreFile(t, t.TempDir())
	return st
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待超时（%s）：%s", timeout, desc)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// eventSink 持续排空事件通道（生产代码向通道同步写入，无消费者时会阻塞）。
type eventSink struct {
	mu     sync.Mutex
	events []events.UiEvent
	stop   chan struct{}
	done   chan struct{}
}

func startEventSink(evt chan events.UiEvent) *eventSink {
	s := &eventSink{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			select {
			case e := <-evt:
				s.mu.Lock()
				s.events = append(s.events, e)
				s.mu.Unlock()
			case <-s.stop:
				// 排空剩余事件后退出
				for {
					select {
					case e := <-evt:
						s.mu.Lock()
						s.events = append(s.events, e)
						s.mu.Unlock()
					default:
						return
					}
				}
			}
		}
	}()
	return s
}

func (s *eventSink) Close() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	<-s.done
}

func (s *eventSink) Snapshot() []events.UiEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.UiEvent(nil), s.events...)
}

func containsAny(text string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(text, sub) {
			return true
		}
	}
	return false
}
