package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDailyWriterRotationAndRetention 验证：
//  1. 跨天后旧 dtk.log 被归档为 dtk.log.<旧日期>，新 dtk.log 只包含新一天的内容；
//  2. 超过 3 天的归档应用日志与历史崩溃日志在滚动时被清理，3 天内的保留。
func TestDailyWriterRotationAndRetention(t *testing.T) {
	dir := t.TempDir()
	w, err := newDailyWriter(dir)
	if err != nil {
		t.Fatalf("newDailyWriter: %v", err)
	}
	defer w.syncAndClose()

	// 固定时钟在“今天”，写入一行
	start := time.Now()
	cur := start
	w.now = func() time.Time { return cur }
	if _, err := w.Write([]byte("day1-line\n")); err != nil {
		t.Fatalf("write day1: %v", err)
	}

	// 预置两个过期归档（5 天前修改）和一个未过期归档（1 天前修改）
	oldTime := start.Add(-5 * 24 * time.Hour)
	oldApp := filepath.Join(dir, "dtk.log.2020-01-01")
	oldCrash := filepath.Join(dir, "crash.log.2020-01-01")
	recentApp := filepath.Join(dir, "dtk.log.2020-01-02")
	for _, p := range []string{oldApp, oldCrash, recentApp} {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	_ = os.Chtimes(oldApp, oldTime, oldTime)
	_ = os.Chtimes(oldCrash, oldTime, oldTime)
	recentTime := start.Add(-24 * time.Hour)
	_ = os.Chtimes(recentApp, recentTime, recentTime)

	// 时钟前进一天后写入：触发跨天滚动 + 清理
	cur = start.Add(24 * time.Hour)
	if _, err := w.Write([]byte("day2-line\n")); err != nil {
		t.Fatalf("write day2: %v", err)
	}

	// 旧内容应被归档
	archived := filepath.Join(dir, AppLogName+"."+start.Format("2006-01-02"))
	data, err := os.ReadFile(archived)
	if err != nil || !strings.Contains(string(data), "day1-line") {
		t.Fatalf("归档文件缺失或内容不对: %v %q", err, string(data))
	}
	// 当前 dtk.log 只含新一天内容
	curData, _ := os.ReadFile(filepath.Join(dir, AppLogName))
	if !strings.Contains(string(curData), "day2-line") || strings.Contains(string(curData), "day1-line") {
		t.Fatalf("当前日志内容不符合预期: %q", string(curData))
	}
	// 超过 3 天的被删，1 天前的保留
	if _, err := os.Stat(oldApp); !os.IsNotExist(err) {
		t.Fatalf("过期的归档应用日志应被清理")
	}
	if _, err := os.Stat(oldCrash); !os.IsNotExist(err) {
		t.Fatalf("过期的历史崩溃日志应被清理")
	}
	if _, err := os.Stat(recentApp); err != nil {
		t.Fatalf("3 天内的归档日志应保留: %v", err)
	}
}
