package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// runAt 构造一条带起止时间的运行记录（本地时间）。
func runAt(id, status, trigger, start, finish string) model.DeployRun {
	return model.DeployRun{ID: id, Status: status, Trigger: trigger, StartedAt: start, FinishedAt: finish}
}

func TestSummarizeRuns(t *testing.T) {
	runs := []model.DeployRun{
		runAt("r1", "success", "manual", "2026-12-22 10:00:00", "2026-12-22 10:01:30"),  // 90s
		runAt("r2", "success", "restart", "2026-12-22 10:05:00", "2026-12-22 10:05:05"), // 5s
		runAt("r3", "fail", "build", "2026-12-22 10:10:00", "2026-12-22 10:10:10"),      // 10s
		runAt("r4", "running", "manual", "2026-12-22 10:20:00", ""),
	}
	s := summarizeRuns(runs)

	if s.total != 4 {
		t.Errorf("total=%d, want 4", s.total)
	}
	if s.success != 2 || s.fail != 1 || s.running != 1 {
		t.Errorf("success=%d fail=%d running=%d, want 2/1/1", s.success, s.fail, s.running)
	}
	if s.finishable != 3 {
		t.Errorf("finishable=%d, want 3", s.finishable)
	}
	// 平均 (90+5+10)/3 = 35s
	if want := 35 * time.Second; s.avg != want {
		t.Errorf("avg=%v, want %v", s.avg, want)
	}
	if want := 90 * time.Second; s.longest != want {
		t.Errorf("longest=%v, want %v", s.longest, want)
	}
	if want := 5 * time.Second; s.shortest != want {
		t.Errorf("shortest=%v, want %v", s.shortest, want)
	}
	rate, ok := s.successRate()
	if !ok || rate != "66.7%" {
		t.Errorf("successRate=%q ok=%v, want 66.7 percent", rate, ok)
	}
}

func TestSummarizeRunsEmpty(t *testing.T) {
	s := summarizeRuns(nil)
	if s.total != 0 || s.finishable != 0 {
		t.Errorf("total=%d finishable=%d, want 0/0", s.total, s.finishable)
	}
	if _, ok := s.successRate(); ok {
		t.Errorf("successRate 应无有效数据, got ok=%v", ok)
	}
	if s.hasLongest || s.hasShort {
		t.Errorf("空记录不应有最长/最短耗时")
	}
}

func TestFreqByDay(t *testing.T) {
	n := time.Now()
	day := func(offset int) string {
		return n.AddDate(0, 0, -offset).Format("2006-01-02 15:04:05")
	}
	runs := []model.DeployRun{
		runAt("r1", "success", "manual", day(0), day(0)),
		runAt("r2", "fail", "build", day(0), day(0)),
		runAt("r3", "success", "manual", day(2), day(2)),
		runAt("r4", "running", "manual", day(14), ""), // 超出窗口，不计入
	}
	days := freqByDay(runs, 14)
	if len(days) != 14 {
		t.Fatalf("len(days)=%d, want 14", len(days))
	}
	today := days[13]
	if today.success != 1 || today.fail != 1 || today.running != 0 {
		t.Errorf("today=%+v, want 1 success / 1 fail", today)
	}
	two := days[11]
	if two.success != 1 {
		t.Errorf("day-2=%+v, want 1 success", two)
	}
}

func TestParseRunStages(t *testing.T) {
	date := time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local)
	lines := []string{
		"[10:00:00] === 部署开始",
		"[10:00:00] [BUILD] 构建开始（Maven）",
		"[10:00:51] [BUILD] 构建完成",
		"[10:00:51] [UPLOAD] 备份远端旧文件",
		"[10:01:19] [UPLOAD] 上传完成",
		"[10:01:19] [EXEC] host=web $ bash -lc 'restart'",
		"[10:01:22] [EXEC] 执行完成",
	}
	spans := parseRunStages(lines, date)
	byKey := map[string]stageSpan{}
	for _, sp := range spans {
		byKey[sp.def.key] = sp
	}
	build := byKey["BUILD"]
	if build.status != "success" {
		t.Errorf("BUILD status=%q, want success", build.status)
	}
	if d := build.end.Sub(build.start); d != 51*time.Second {
		t.Errorf("BUILD dur=%v, want 51s", d)
	}
	up := byKey["UPLOAD"]
	if up.status != "success" {
		t.Errorf("UPLOAD status=%q, want success", up.status)
	}
	if d := up.end.Sub(up.start); d != 28*time.Second {
		t.Errorf("UPLOAD dur=%v, want 28s", d)
	}
	exec := byKey["EXEC"]
	if d := exec.end.Sub(exec.start); d != 3*time.Second {
		t.Errorf("EXEC dur=%v, want 3s", d)
	}
	health := byKey["HEALTH"]
	if health.status != "skipped" || !health.start.IsZero() {
		t.Errorf("HEALTH 应为 skipped，实际 %+v", health)
	}
}

func TestParseRunStagesFail(t *testing.T) {
	date := time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local)
	lines := []string{
		"[10:00:00] [BUILD] 构建开始",
		"[10:00:04] [BUILD] [ERROR] 构建失败",
	}
	spans := parseRunStages(lines, date)
	var build stageSpan
	for _, sp := range spans {
		if sp.def.key == "BUILD" {
			build = sp
		}
	}
	if build.status != "fail" {
		t.Errorf("BUILD status=%q, want fail", build.status)
	}
}

// TestHistoryStatsRender 渲染历史页签：只展示近 14 天部署情况，不再展示 6 块概览卡片和状态分布条。
func TestHistoryStatsRender(t *testing.T) {
	app := newInteractionApp(t)
	rid1, _ := app.store.CreateRun("cfg-alpha", "manual")
	_ = app.store.FinishRun(rid1, true, "[]")
	rid2, _ := app.store.CreateRun("cfg-alpha", "build")
	_ = app.store.FinishRun(rid2, false, "[]")
	app.reloadSnapshots()

	var cfg model.DeployConfig
	for _, c := range app.configs {
		if c.ID == "cfg-alpha" {
			cfg = c
		}
	}
	app.openDetail(cfg)
	app.detail.tab = 3

	tt := ui.NewTester(app.view, 1360, 1280)
	tt.Frame()
	texts := tt.Texts()

	if !containsTextAny(texts, "近 14 天部署情况") {
		t.Errorf("历史页缺少「近 14 天部署情况」；文本: %v", texts)
	}
	for _, removed := range []string{"总次数", "成功率", "平均耗时", "最长耗时"} {
		if containsTextAny(texts, removed) {
			t.Errorf("历史页不应再展示概览指标 %q；文本: %v", removed, texts)
		}
	}

	// 点击「查看日志」只展示日志面板，不再附带构建/上传/执行等阶段色块与耗时条
	app.detail.histRunID = rid1
	app.logMu.Lock()
	app.logs[rid1] = []logLine{{Text: "[10:00:00] [BUILD] 构建完成", Level: events.LevelInfo}}
	app.logMu.Unlock()
	tt.Frame()
	texts = tt.Texts()
	if !containsTextAny(texts, "[10:00:00] [BUILD] 构建完成") {
		t.Errorf("展开后应展示日志内容；文本: %v", texts)
	}
	for _, removed := range []string{"健康检查", "构建 ✓", "上传 ✓"} {
		if containsTextAny(texts, removed) {
			t.Errorf("展开日志时不应再展示阶段色块/耗时明细 %q；文本: %v", removed, texts)
		}
	}
}

// containsTextAny 子串包含判断（与精确等值的 containsText 区分）。
func containsTextAny(list []string, want string) bool {
	for _, s := range list {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

// TestUnreadResultMarkAndClear 验证任务结束后标记未读、打开主窗口后清除标亮的状态流转。
func TestUnreadResultMarkAndClear(t *testing.T) {
	app := newInteractionApp(t)

	// 初始无未读
	if app.hasUnreadResult() {
		t.Fatal("初始不应有未读结果")
	}

	// 任务结束（成功）后标记未读
	app.markUnreadResult()
	if !app.hasUnreadResult() {
		t.Fatal("标记后应存在未读结果")
	}

	// 重复标记幂等
	app.markUnreadResult()
	if !app.hasUnreadResult() {
		t.Fatal("重复标记后仍应存在未读结果")
	}

	// 用户打开/聚焦主窗口后清除
	app.clearUnreadResult()
	if app.hasUnreadResult() {
		t.Fatal("清除后不应再有未读结果")
	}

	// 清除无未读时是幂等操作，不报错
	app.clearUnreadResult()
	if app.hasUnreadResult() {
		t.Fatal("再次清除后仍不应有未读结果")
	}
}

// TestDeployFinishedMarksUnread 验证 DeployFinished 事件会置位未读标记（成功/失败均置位）。
func TestDeployFinishedMarksUnread(t *testing.T) {
	app := newInteractionApp(t)
	rid, err := app.store.CreateRun("cfg-alpha", "manual")
	if err != nil {
		t.Fatal(err)
	}
	_ = app.store.FinishRun(rid, true, "ok")
	app.apply(events.DeployFinished{RunID: rid, OK: true})
	if !app.hasUnreadResult() {
		t.Fatal("任务成功结束后应标记未读")
	}
	app.clearUnreadResult()

	app.setNotifyMode = "off"
	rid2, _ := app.store.CreateRun("cfg-alpha", "manual")
	_ = app.store.FinishRun(rid2, false, "fail")
	app.apply(events.DeployFinished{RunID: rid2, OK: false})
	if !app.hasUnreadResult() {
		t.Fatal("任务失败结束后也应标记未读")
	}
}

func TestDurationText(t *testing.T) {
	cases := []struct {
		d      time.Duration
		fb     string
		expect string
	}{
		{0, "—", "—"},
		{400 * time.Millisecond, "—", "<1 秒"},
		{5 * time.Second, "—", "5 秒"},
		{90 * time.Second, "—", "1 分 30 秒"},
		{3661 * time.Second, "—", "1 小时 1 分"},
	}
	for _, tc := range cases {
		if got := durationText(tc.d, tc.fb); got != tc.expect {
			t.Errorf("durationText(%v)=%q, want %q", tc.d, got, tc.expect)
		}
	}
}
