package pipeline

import (
	"context"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
)

// TestWaitBuildSlotQueuedEmitsEvents 验证排队等待构建槽位时先发 Queued=true，
// 获得槽位后再发 Queued=false，UI 可据此在排队期间显示「待执行」。
func TestWaitBuildSlotQueuedEmitsEvents(t *testing.T) {
	evt := make(chan events.UiEvent, 8)
	d := &Deps{Evt: evt, buildSem: make(chan struct{}, 1)}

	release, ok := d.TryAcquireBuildSlot()
	if !ok {
		t.Fatal("初始槽位应可立即获取")
	}

	type result struct {
		release func()
		ok      bool
	}
	done := make(chan result, 1)
	go func() {
		rel, acquired := d.WaitBuildSlotQueued(context.Background(), "run-1", "cfg-1")
		done <- result{rel, acquired}
	}()

	select {
	case e := <-evt:
		q, isQueued := e.(events.DeployQueued)
		if !isQueued || !q.Queued || q.RunID != "run-1" || q.ConfigID != "cfg-1" {
			t.Fatalf("首个事件应为 Queued=true 的 DeployQueued，实际 %#v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待进入排队事件超时")
	}

	// 尚未释放槽位时不应提前发出出队事件
	select {
	case e := <-evt:
		t.Fatalf("槽位未释放不应出队: %#v", e)
	case <-time.After(50 * time.Millisecond):
	}

	release()
	select {
	case e := <-evt:
		q, isQueued := e.(events.DeployQueued)
		if !isQueued || q.Queued || q.RunID != "run-1" || q.ConfigID != "cfg-1" {
			t.Fatalf("释放槽位后应收到 Queued=false 的 DeployQueued，实际 %#v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待出队事件超时")
	}

	select {
	case r := <-done:
		if !r.ok || r.release == nil {
			t.Fatalf("应成功获得槽位: ok=%v release=%v", r.ok, r.release != nil)
		}
		r.release()
	case <-time.After(2 * time.Second):
		t.Fatal("等待 WaitBuildSlotQueued 返回超时")
	}
}
