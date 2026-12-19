// Package logging 负责软件自身的运行日志与崩溃日志。
//
// 文件布局（<数据目录>/logs/）：
//
//	dtk.log                当天正在写入的应用日志（slog 文本格式，含时间/级别/调用位置）
//	dtk.log.YYYY-MM-DD     跨天（或单日超过大小上限）后归档的历史日志
//	crash.log              Go 运行时在发生未捕获 panic / fatal error 时写入的完整堆栈
//	runs/<runID>.log       部署流水线产生的单次运行日志（由 pipeline 写入，不在此包管理）
//
// 保留策略：
//   - 软件自身日志（dtk.log*）与崩溃日志历史（crash.log.*）按文件修改时间最多保留
//     AppLogRetentionDays（3）天；启动时与每次滚动时都会自动清理，既避免占满磁盘，
//     也足够排查最近几天的崩溃/闪退问题。
//   - 部署运行日志 runs/*.log 的保留天数由设置页“运行日志保留天数”控制
//     （CleanupOldLogs），与本包固定的 3 天相互独立。
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// AppLogRetentionDays 软件自身日志与崩溃日志历史的保留天数（需求：最多保留 3 天）。
	AppLogRetentionDays = 3
	// AppLogName 当前正在写入的应用日志文件名（不带日期）。
	AppLogName = "dtk.log"
	// CrashLogName 运行时崩溃输出文件名（由 debug.SetCrashOutput 写入）。
	CrashLogName = "crash.log"
	// defaultMaxBytes 单个当天日志文件的软上限：当天写满后切出归档文件并重新开始，
	// 防止某一天异常刷日志导致单个文件过大。
	defaultMaxBytes = 5 << 20 // 5 MB
)

var (
	// levelVar 全局日志级别，支持运行时热更新（slog.Leveler 传入 HandlerOptions 后
	// SetLevel 立即生效，不必重启）。
	levelVar slog.LevelVar

	// mu 保护 writer 引用（供 writeRaw / syncWriter 在任意 goroutine 安全访问）。
	mu     sync.Mutex
	writer *dailyWriter
)

// dailyWriter 按天/按大小滚动的日志写入器。
// 它实现 io.Writer，可直接交给 slog.NewTextHandler 使用。
// 内部用互斥锁串行化写入，保证多 goroutine 打日志时不会交叉撕裂行。
type dailyWriter struct {
	mu       sync.Mutex
	dir      string           // 日志目录
	day      string           // 当前 dtk.log 归属的日期（本地时区 "2006-01-02"）
	file     *os.File         // 当前打开的 dtk.log 句柄
	size     int64            // 当前文件已写字节数（用于触发大小滚动）
	maxBytes int64            // 单文件大小上限（<=0 表示仅按天滚动）
	now      func() time.Time // 时钟注入点，方便单元测试模拟跨天
}

// newDailyWriter 创建日志写入器：
//  1. 若目录里遗留的 dtk.log 不是今天的（上次运行留下的），先归档为 dtk.log.<旧日期>；
//  2. 以追加方式打开今天的 dtk.log，并记录当前大小。
func newDailyWriter(dir string) (*dailyWriter, error) {
	w := &dailyWriter{
		dir:      dir,
		maxBytes: defaultMaxBytes,
		now:      time.Now,
	}
	today := w.now().Format("2006-01-02")
	active := filepath.Join(dir, AppLogName)

	// 上次运行跨天遗留的 dtk.log：按修改时间判断归属日期并归档
	if info, err := os.Stat(active); err == nil && info.Size() > 0 {
		oldDay := info.ModTime().Format("2006-01-02")
		if oldDay != today {
			target := filepath.Join(dir, fmt.Sprintf("%s.%s", AppLogName, oldDay))
			// 目标已存在（极端情况：时钟回拨/重复归档）时追加时间后缀避免覆盖
			if _, err := os.Stat(target); err == nil {
				target = filepath.Join(dir, fmt.Sprintf("%s.%s-%s", AppLogName, oldDay, w.now().Format("150405")))
			}
			_ = os.Rename(active, target)
		}
	}

	f, err := os.OpenFile(active, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if info, err := f.Stat(); err == nil {
		size = info.Size()
	}
	w.file = f
	w.day = today
	w.size = size
	return w, nil
}

// todayOf 返回时间对应的本地日期字符串（日志文件名/归档名统一使用该格式）。
func todayOf(t time.Time) string {
	return t.Format("2006-01-02")
}

// Write 实现 io.Writer：写入前检查是否需要跨天/按大小滚动。
func (w *dailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := w.now()
	today := now.Format("2006-01-02")
	// 跨天，或写入这一行后会超过单文件上限 → 归档旧文件并打开新的 dtk.log
	if w.file == nil || today != w.day || (w.maxBytes > 0 && w.size > 0 && w.size+int64(len(p)) > w.maxBytes) {
		w.rotateLocked(now)
	}
	if w.file == nil {
		return 0, os.ErrClosed
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

// rotateLocked 归档当前 dtk.log 并重新打开一个空的 dtk.log（调用方须持有 w.mu）。
func (w *dailyWriter) rotateLocked(now time.Time) {
	active := filepath.Join(w.dir, AppLogName)
	if w.file != nil {
		_ = w.file.Sync()
		_ = w.file.Close()
		w.file = nil
	}

	// 归档命名：
	//   - 跨天滚动：dtk.log.<旧日期>（如 dtk.log.2026-12-18）
	//   - 同一天写满上限：dtk.log.<日期>.<时分秒>（如 dtk.log.2026-12-18.153045）
	base := fmt.Sprintf("%s.%s", AppLogName, w.day)
	if w.day == now.Format("2006-01-02") {
		base = fmt.Sprintf("%s.%s", base, now.Format("150405"))
	}
	target := filepath.Join(w.dir, base)
	for i := 1; ; i++ {
		if _, err := os.Stat(target); os.IsNotExist(err) {
			break // 找到不存在的目标名
		}
		target = filepath.Join(w.dir, fmt.Sprintf("%s-%d", base, i))
	}
	// 重命名失败（例如被安全软件占用）时只能继续使用原文件，不中断写日志
	if err := os.Rename(active, target); err != nil {
		if f, oerr := os.OpenFile(active, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); oerr == nil {
			w.file = f
			w.day = todayOf(now)
		}
		return
	}

	f, err := os.OpenFile(active, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	w.file = f
	w.day = todayOf(now)
	w.size = 0

	// 每次滚动顺带清理过期日志，保证长时间不重启程序也不会无限累积
	cleanupExpired(w.dir, AppLogRetentionDays, now)
}

// syncAndClose 刷新并关闭当前日志文件（程序退出时调用）。
func (w *dailyWriter) syncAndClose() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		_ = w.file.Sync()
		_ = w.file.Close()
		w.file = nil
	}
}

// sync 刷新文件缓冲到磁盘（崩溃处理时调用，确保崩溃前日志不丢）。
func (w *dailyWriter) sync() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		_ = w.file.Sync()
	}
}

// Init 初始化软件自身日志系统，返回退出清理函数（调用方应 defer 调用）：
//   - 创建按天滚动的 dtk.log 并安装为全局 slog 默认输出（含调用位置 AddSource）；
//   - 把上次运行遗留的 crash.log 摘要转存进 dtk.log，然后清空 crash.log；
//   - 通过 debug.SetCrashOutput 把 Go 运行时的未捕获 panic / fatal error 堆栈写入 crash.log；
//   - 启动时立即清理超过 3 天的软件自身日志。
//
// 日志级别初始取环境变量 DTK_LOG（兼容 RUST_LOG），缺省 info。
func Init(logDir string) (func(), error) {
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}

	w, err := newDailyWriter(logDir)
	if err != nil {
		return nil, err
	}
	mu.Lock()
	writer = w
	mu.Unlock()

	// 初始日志级别
	initial := os.Getenv("DTK_LOG")
	if initial == "" {
		initial = os.Getenv("RUST_LOG")
	}
	if initial == "" {
		initial = "info"
	}
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(initial)); err != nil {
		lv = slog.LevelInfo
	}
	levelVar.Set(lv)

	// TextHandler：key=value 文本行，便于 grep 与肉眼排查；
	// AddSource 记录调用日志的文件:行号，崩溃排查时能直接定位代码位置。
	handler := slog.NewTextHandler(w, &slog.HandlerOptions{
		Level:     &levelVar,
		AddSource: true,
	})
	slog.SetDefault(slog.New(handler))

	// 把上次运行留下的崩溃输出转存进 dtk.log（此时 slog 已就绪），再清空 crash.log
	reportPreviousCrash(logDir)
	// 注册 Go 运行时崩溃输出目标
	installCrashOutput(logDir)
	// 启动时清理超过 3 天的归档应用日志 / 历史崩溃日志
	cleanupExpired(logDir, AppLogRetentionDays, time.Now())

	cleanup := func() {
		// 退出时解除崩溃输出并关闭日志文件（SetCrashOutput 内部复制的 fd 由 runtime 管理）
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		w.syncAndClose()
		mu.Lock()
		if writer == w {
			writer = nil
		}
		mu.Unlock()
	}
	return cleanup, nil
}

// installCrashOutput 注册运行时崩溃输出文件 logs/crash.log。
// 未捕获 panic（包括后台 goroutine 的 panic）、fatal error（如并发写 map）等
// 运行时致命错误会把完整堆栈追加到这里，下次启动时由 reportPreviousCrash 转存到 dtk.log。
func installCrashOutput(logDir string) {
	path := filepath.Join(logDir, CrashLogName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("创建崩溃日志文件失败，运行时崩溃堆栈将只输出到 stderr", "path", path, "err", err)
		return
	}
	// SetCrashOutput 会复制 fd，调用返回后即可关闭本地句柄
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		slog.Warn("注册运行时崩溃输出失败", "path", path, "err", err)
	}
	_ = f.Close()
}

// reportPreviousCrash 在启动时检查 logs/crash.log：
// 若上次运行留下非空内容（即发生过未捕获崩溃），摘录末尾内容写入 dtk.log 并清空文件，
// 使 crash.log 始终只保存“本次运行”的崩溃输出，而历史崩溃仍能在 dtk.log 中追溯。
func reportPreviousCrash(logDir string) {
	path := filepath.Join(logDir, CrashLogName)
	data, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return
	}
	// 只转存末尾 16KB，避免极端情况下超长堆栈撑爆当天日志
	const maxBytes = 16 << 10
	truncated := false
	if len(data) > maxBytes {
		data = data[len(data)-maxBytes:]
		truncated = true
	}
	head := "\n===== 上次运行崩溃输出（来自 crash.log）=====\n"
	if truncated {
		head += "（内容过长，仅保留末尾 16KB）\n"
	}
	writeRaw(head + strings.TrimRight(string(data), "\n") + "\n===== 崩溃输出结束 =====\n")
	slog.Error("检测到上次运行发生崩溃，完整堆栈见上方 crash.log 转存内容", "crash_log", path)
	// 清空 crash.log，等待本次运行可能产生的新崩溃输出
	_ = os.WriteFile(path, nil, 0o600)
}

// writeRaw 不经过 slog 格式转换，直接把原始文本写入当天日志文件。
// 用于写入原始堆栈等需要保留换行结构的排查信息；日志系统未初始化时静默忽略。
func writeRaw(text string) {
	mu.Lock()
	w := writer
	mu.Unlock()
	if w == nil {
		return
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, _ = w.Write([]byte(text))
}

// syncWriter 刷新当天日志文件，确保刚写入的崩溃信息落盘。
func syncWriter() {
	mu.Lock()
	w := writer
	mu.Unlock()
	if w != nil {
		w.sync()
	}
}

// RecoverAndExit 捕获主 goroutine（含 MyGo 界面事件循环回调）的未捕获 panic：
// 把 panic 值与完整堆栈写入 dtk.log 后刷新文件，并以退出码 2 结束进程。
//
// 使用方式：在 main() 中、logging.Init 与 defer cleanup 之后注册：
//
//	cleanup, _ := logging.Init(logDir)
//	defer cleanup()
//	defer logging.RecoverAndExit() // 后注册 → 先执行，此时日志文件仍打开
//
// 说明：后台 goroutine 的 panic 无法被这里 recover，会由 Go 运行时写入 crash.log，
// 下次启动时自动转存到 dtk.log，同样可用于排查闪退。
func RecoverAndExit() {
	r := recover()
	if r == nil {
		return
	}
	stack := debug.Stack()
	// 1) 结构化一行摘要（带时间/级别/调用位置）
	slog.Error("主线程发生未捕获 panic，程序即将退出", "panic", fmt.Sprint(r))
	// 2) 原始堆栈块，保留换行便于直接阅读
	writeRaw(fmt.Sprintf("\n===== PANIC %s =====\npanic: %v\n%s\n===== PANIC END =====\n",
		time.Now().Format("2006-01-02 15:04:05"), r, stack))
	// 3) 刷盘后退出；因为 os.Exit 不会执行剩余 defer，这里必须主动 Sync
	syncWriter()
	os.Exit(2)
}

// SetLevel 运行时调整日志级别（debug/info/warn/error），立即生效。
func SetLevel(level string) bool {
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(level)); err != nil {
		return false
	}
	levelVar.Set(lv)
	slog.Info("日志级别已调整", "level", level)
	return true
}

// CleanupOldLogs 清理过期日志：
//   - 软件自身日志（dtk.log.* 归档、crash.log.* 历史）固定按 AppLogRetentionDays（3）天清理；
//   - 部署运行日志 runs/*.log 按设置页“运行日志保留天数”days 清理（days <= 0 表示永久保留）。
func CleanupOldLogs(logsDir, runsDir string, days int64) {
	// 1) 部署运行日志：沿用设置页配置
	if days > 0 {
		cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		removed := cleanDir(runsDir, func(n string) bool { return strings.HasSuffix(n, ".log") }, cutoff)
		slog.Info("运行日志清理完成", "removed", removed, "days", days)
	}
	// 2) 软件自身日志：固定最多保留 3 天（需求硬约束，不受设置页影响）
	removed := cleanupExpired(logsDir, AppLogRetentionDays, time.Now())
	if removed > 0 {
		slog.Info("应用日志清理完成（最多保留 3 天）", "removed", removed, "days", AppLogRetentionDays)
	}
}

// cleanupExpired 清理日志目录中超过保留天数的软件自身日志，返回删除数量。
//
// 只处理：
//   - 归档的应用日志：dtk.log.<后缀>（当天正在写的 dtk.log 不按时间清理，
//     它会在跨天时被归档为带日期的文件，再参与后续清理）；
//   - 历史崩溃日志：crash.log.<后缀>（当前 crash.log 由运行时持有 fd，
//     不在此按时间删除；每次启动时会先转存并清空）。
func cleanupExpired(dir string, days int, now time.Time) int {
	if days <= 0 {
		return 0
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		isArchivedApp := strings.HasPrefix(name, AppLogName+".")
		isArchivedCrash := strings.HasPrefix(name, CrashLogName+".")
		if !isArchivedApp && !isArchivedCrash {
			continue
		}
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) && os.Remove(p) == nil {
			removed++
		}
	}
	return removed
}

// cleanDir 清理指定目录中满足 match 且修改时间早于 cutoff 的文件（用于部署运行日志）。
func cleanDir(dir string, match func(string) bool, cutoff time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !match(e.Name()) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) && os.Remove(p) == nil {
			removed++
		}
	}
	return removed
}

// Int64 辅助：解析字符串数值（供其他包复用）。
func Int64(s string, def int64) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return def
	}
	return n
}
