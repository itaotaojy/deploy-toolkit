package pipeline

import (
	"os"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/events"
)

const (
	// logBatchMaxLines：积压到这么多行立即刷出（不等定时器）。
	logBatchMaxLines = 64
	// logBatchDelay：低频日志最多延迟这么久就刷出，保证界面/日志文件及时更新。
	logBatchDelay = 100 * time.Millisecond
)

// logBatcher 把单个 run 的高频逐行日志合并成批次：
//   - 多行合并为一次文件写入（单次 WriteString）与一次 DeployLogBatch 事件；
//   - 降低事件通道唤醒、UI 锁竞争与写文件 syscall 次数；
//   - 满 logBatchMaxLines 行或距首行超过 logBatchDelay 即刷出。
//
// 所有方法内部用 mu 串行化，flush 在持锁期间调用回调，保证日志顺序与文件顺序一致。
type logBatcher struct {
	mu      sync.Mutex
	deps    *Deps
	runID   string
	f       *os.File
	pending []LogItem
	timer   *time.Timer
	closed  bool
}

// LogItem 一条待落盘/推送到 UI 的日志。
type LogItem struct {
	Line  string
	Level events.LogLevel
}

// add 追加一行日志；若批处理器已关闭（run 收尾中/已收尾）返回 false，由调用方走直写兜底。
func (b *logBatcher) add(line string, level events.LogLevel) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.pending = append(b.pending, LogItem{Line: line, Level: level})
	if len(b.pending) >= logBatchMaxLines {
		b.flushLocked()
		return true
	}
	if b.timer == nil {
		b.timer = time.AfterFunc(logBatchDelay, b.flushTimer)
	}
	return true
}

func (b *logBatcher) flushTimer() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.timer = nil
	if b.closed {
		return
	}
	b.flushLocked()
}

// flush 立即刷出积压日志（不关闭批处理器，后续日志继续批量处理）。
func (b *logBatcher) flush() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if b.closed {
		return
	}
	b.flushLocked()
}

// close 刷出剩余日志并停止定时器；之后的 add 返回 false。
func (b *logBatcher) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if b.closed {
		return
	}
	b.flushLocked()
	b.closed = true
	b.pending = nil
}

// flushLocked 把当前积压一次性落文件 + 发一条批量事件（调用方须持有 b.mu）。
func (b *logBatcher) flushLocked() {
	if len(b.pending) == 0 {
		return
	}
	items := b.pending
	b.pending = nil
	if b.f != nil {
		ts := time.Now().Format("15:04:05")
		var sb strings.Builder
		sb.Grow(len(items) * 64)
		for _, it := range items {
			sb.WriteByte('[')
			sb.WriteString(ts)
			sb.WriteString("] ")
			sb.WriteString(it.Line)
			sb.WriteByte('\n')
		}
		_, _ = b.f.WriteString(sb.String())
	}
	evItems := make([]events.DeployLogItem, len(items))
	for i, it := range items {
		evItems[i] = events.DeployLogItem{Line: it.Line, Level: it.Level}
	}
	b.deps.Evt <- events.DeployLogBatch{RunID: b.runID, Items: evItems}
}

// RegisterLogBatch 为一次运行开启日志批处理（写入 f 并推送到 UI）。
// 同一个 runID 重复注册会先关闭旧批处理器。
func (d *Deps) RegisterLogBatch(runID string, f *os.File) {
	d.logBatchMu.Lock()
	if d.logBatches == nil {
		d.logBatches = map[string]*logBatcher{}
	}
	old := d.logBatches[runID]
	b := &logBatcher{deps: d, runID: runID, f: f}
	d.logBatches[runID] = b
	d.logBatchMu.Unlock()
	if old != nil {
		old.close()
	}
}

// AddLogLine 把一行日志交给对应 run 的批处理器；不存在或已关闭时返回 false。
func (d *Deps) AddLogLine(runID, line string, level events.LogLevel) bool {
	d.logBatchMu.Lock()
	b := d.logBatches[runID]
	d.logBatchMu.Unlock()
	if b == nil {
		return false
	}
	return b.add(line, level)
}

// FlushLogBatch 立即刷出该 run 的积压日志（收尾写库/通知/发结束事件前调用）。
func (d *Deps) FlushLogBatch(runID string) {
	d.logBatchMu.Lock()
	b := d.logBatches[runID]
	d.logBatchMu.Unlock()
	if b != nil {
		b.flush()
	}
}

// CloseLogBatch 关闭该 run 的批处理器并刷出剩余日志（关闭日志文件前调用）。
func (d *Deps) CloseLogBatch(runID string) {
	d.logBatchMu.Lock()
	b := d.logBatches[runID]
	delete(d.logBatches, runID)
	d.logBatchMu.Unlock()
	if b != nil {
		b.close()
	}
}