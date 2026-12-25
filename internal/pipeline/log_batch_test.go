package pipeline

import (
	"os"
	"strings"
	"testing"
	"time"

	"deploy-toolkit-go/internal/events"
)

func newBatchTestDeps(t *testing.T) (*Deps, chan events.UiEvent) {
	t.Helper()
	evt := make(chan events.UiEvent, 128)
	return &Deps{Evt: evt}, evt
}

// TestLogBatchCoalesces 验证批处理器把多行日志按条数/时间合并为少量批量事件，且顺序与文件内容完整。
func TestLogBatchCoalesces(t *testing.T) {
	d, evt := newBatchTestDeps(t)
	f, err := os.CreateTemp(t.TempDir(), "run-*.log")
	if err != nil {
		t.Fatal(err)
	}
	d.RegisterLogBatch("run-1", f)

	const total = 150
	for i := 0; i < total; i++ {
		line := "line-" + itoa(i)
		if !d.AddLogLine("run-1", line, events.LevelInfo) {
			t.Fatalf("第 %d 行未被批处理器接收", i)
		}
	}
	// 满 64 行已同步刷出两批（64 + 64），剩余 22 行等 100ms 定时器。
	deadline := time.Now().Add(2 * time.Second)
	gotLines := 0
	batches := 0
	for gotLines < total && time.Now().Before(deadline) {
		select {
		case e := <-evt:
			b, ok := e.(events.DeployLogBatch)
			if !ok {
				t.Fatalf("期望 DeployLogBatch，实际 %T", e)
			}
			batches++
			if b.RunID != "run-1" {
				t.Fatalf("RunID = %q", b.RunID)
			}
			gotLines += len(b.Items)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if gotLines != total {
		t.Fatalf("收到日志行数 = %d, want %d", gotLines, total)
	}
	if batches > 5 {
		t.Fatalf("150 行被拆成 %d 批，未达到批量合并效果", batches)
	}

	d.CloseLogBatch("run-1")
	_ = f.Close()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	fileLines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(fileLines) != total {
		t.Fatalf("日志文件行数 = %d, want %d", len(fileLines), total)
	}
	if !strings.HasPrefix(fileLines[0], "[") || !strings.Contains(fileLines[0], "line-0") ||
		!strings.Contains(fileLines[total-1], "line-149") {
		t.Fatalf("日志文件内容/顺序异常: first=%q last=%q", fileLines[0], fileLines[total-1])
	}
}

// TestLogBatchOrderAndClose 验证 Flush/Close 语义以及关闭后回退直写（返回 false）。
func TestLogBatchOrderAndClose(t *testing.T) {
	d, evt := newBatchTestDeps(t)
	f, err := os.CreateTemp(t.TempDir(), "run-*.log")
	if err != nil {
		t.Fatal(err)
	}
	d.RegisterLogBatch("run-2", f)

	if !d.AddLogLine("run-2", "a", events.LevelInfo) || !d.AddLogLine("run-2", "b", events.LevelError) {
		t.Fatal("AddLogLine 应成功")
	}
	d.FlushLogBatch("run-2")
	select {
	case e := <-evt:
		b, ok := e.(events.DeployLogBatch)
		if !ok || len(b.Items) != 2 || b.Items[0].Line != "a" || b.Items[1].Line != "b" || b.Items[1].Level != events.LevelError {
			t.Fatalf("Flush 批量事件异常: %#v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("FlushLogBatch 未刷出事件")
	}

	if !d.AddLogLine("run-2", "c", events.LevelInfo) {
		t.Fatal("Flush 后批处理器仍应可用")
	}
	d.CloseLogBatch("run-2")
	select {
	case e := <-evt:
		b, ok := e.(events.DeployLogBatch)
		if !ok || len(b.Items) != 1 || b.Items[0].Line != "c" {
			t.Fatalf("Close 刷出事件异常: %#v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("CloseLogBatch 未刷出剩余事件")
	}
	if d.AddLogLine("run-2", "late", events.LevelInfo) {
		t.Fatal("关闭后 AddLogLine 应返回 false 以便调用方直写")
	}
	_ = f.Close()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}