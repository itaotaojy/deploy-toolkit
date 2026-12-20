package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-toolkit-go/internal/model"
)

func localTime(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseQuietHours(t *testing.T) {
	// 空 = 关闭
	if _, enabled, err := ParseQuietHours(""); err != nil || enabled {
		t.Fatalf("空字符串应表示关闭: enabled=%v err=%v", enabled, err)
	}
	// 合法：跨午夜与当日窗口 + 宽松分隔符
	cases := []struct {
		in       string
		startMin int
		endMin   int
		want     string
	}{
		{"23:00-07:00", 23 * 60, 7 * 60, "23:00-07:00"},
		{" 22:30 – 06:15 ", 22*60 + 30, 6*60 + 15, "22:30-06:15"},
		{"09:00~18:00", 9 * 60, 18 * 60, "09:00-18:00"},
		{"00:00-00:01", 0, 1, "00:00-00:01"},
		{"23：59-00：00", 23*60 + 59, 0, "23:59-00:00"},
	}
	for _, c := range cases {
		qh, enabled, err := ParseQuietHours(c.in)
		if err != nil || !enabled {
			t.Errorf("ParseQuietHours(%q) 应合法: enabled=%v err=%v", c.in, enabled, err)
			continue
		}
		if qh.StartMin != c.startMin || qh.EndMin != c.endMin || qh.String() != c.want {
			t.Errorf("ParseQuietHours(%q) = %+v(%q)，期望 %d-%d(%q)", c.in, qh, qh.String(), c.startMin, c.endMin, c.want)
		}
	}
	// 非法
	for _, bad := range []string{"23:00", "23:00-", "abc-def", "24:00-07:00", "23:60-07:00", "7:00-09:00", "23:00-23:00", "23:00-07:00-08:00", "2300-0700"} {
		if _, _, err := ParseQuietHours(bad); err == nil {
			t.Errorf("ParseQuietHours(%q) 应报错", bad)
		}
	}
}

func TestQuietHoursWindows(t *testing.T) {
	qh, _, err := ParseQuietHours("23:00-07:00")
	if err != nil {
		t.Fatal(err)
	}
	// 跨午夜窗口
	checks := []struct {
		at   string
		want bool
	}{
		{"2026-12-21 22:59:59", false},
		{"2026-12-21 23:00:00", true},
		{"2026-12-21 23:30:00", true},
		{"2026-12-22 00:00:00", true},
		{"2026-12-22 06:59:59", true},
		{"2026-12-22 07:00:00", false},
		{"2026-12-22 12:00:00", false},
	}
	for _, c := range checks {
		if got := qh.ActiveAt(localTime(c.at)); got != c.want {
			t.Errorf("ActiveAt(%s) = %v，期望 %v", c.at, got, c.want)
		}
	}
	if end := qh.EndAfter(localTime("2026-12-21 23:30:00")); end.Format("2006-01-02 15:04:05") != "2026-12-22 07:00:00" {
		t.Errorf("EndAfter(23:30) = %s，期望 次日 07:00", end.Format("2006-01-02 15:04:05"))
	}
	if end := qh.EndAfter(localTime("2026-12-22 02:00:00")); end.Format("2006-01-02 15:04:05") != "2026-12-22 07:00:00" {
		t.Errorf("EndAfter(02:00) = %s，期望当日 07:00", end.Format("2006-01-02 15:04:05"))
	}

	// 当日窗口 09:00-17:00
	day, _, err := ParseQuietHours("09:00-17:00")
	if err != nil {
		t.Fatal(err)
	}
	if day.ActiveAt(localTime("2026-12-21 08:59:00")) || !day.ActiveAt(localTime("2026-12-21 09:00:00")) ||
		!day.ActiveAt(localTime("2026-12-21 16:59:00")) || day.ActiveAt(localTime("2026-12-21 17:00:00")) {
		t.Error("当日窗口 09:00-17:00 的 ActiveAt 结果不符合预期")
	}
	if end := day.EndAfter(localTime("2026-12-21 10:00:00")); end.Format("2006-01-02 15:04:05") != "2026-12-21 17:00:00" {
		t.Errorf("EndAfter(10:00) = %s，期望当日 17:00", end.Format("2006-01-02 15:04:05"))
	}
}

// TestNotifyQuietHoursDeferAndMerge 静默期间：失败立即发送，其余暂缓；到期后同渠道合并为一条发送。
func TestNotifyQuietHoursDeferAndMerge(t *testing.T) {
	var mu sync.Mutex
	type hitReq struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	var hits []hitReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var h hitReq
		_ = json.Unmarshal(b, &h)
		mu.Lock()
		hits = append(hits, h)
		mu.Unlock()
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	s, d := newTestDispatcher(t)
	chID := addChannel(t, s, "自建网关", model.NotifyKindWebhook, srv.URL+"/hook", true)
	if err := s.SetSetting(SettingQuietHours, "23:00-07:00"); err != nil {
		t.Fatal(err)
	}
	// 配置 cfg-1：成功与定时跳过都通知
	for _, ev := range []string{EventRunSuccess, EventScheduleSkipped} {
		if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-1", Event: ev, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	cur := localTime("2026-12-21 23:30:00")
	d.now = func() time.Time { return cur }
	d.Start()

	// 非失败事件：暂缓入队，not_before = 次日 07:00
	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "r1"}); n != 1 {
		t.Fatalf("成功事件应入队 1 条暂缓记录, got %d", n)
	}
	// 同一 (run, channel, event) 去重：不重复入队
	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "r1"}); n != 0 {
		t.Fatalf("重复事件不应再次入队, got %d", n)
	}
	if n := d.Notify(Event{Type: EventScheduleSkipped, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "r2", Cron: "0 0 3 * * *"}); n != 1 {
		t.Fatalf("定时跳过事件应入队 1 条暂缓记录, got %d", n)
	}
	logs, _ := s.ListNotifyLogs(10, "")
	if len(logs) != 2 {
		t.Fatalf("应有 2 条暂缓记录, got %d", len(logs))
	}
	for _, l := range logs {
		if l.Status != "deferred" || l.NotBefore != "2026-12-22 07:00:00" {
			t.Errorf("记录应为 deferred 且 not_before=次日 07:00，实际 %+v", l)
		}
	}

	// 失败事件：静默期间仍立即发送
	if n := d.Notify(Event{Type: EventRunFailed, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "r3", Result: "mvn 失败"}); n != 1 {
		t.Fatalf("失败事件应入队 1 条, got %d", n)
	}
	// 等失败记录发送成功
	deadline := time.Now().Add(3 * time.Second)
	sentFail := false
	for time.Now().Before(deadline) && !sentFail {
		rows, _ := s.ListNotifyLogs(10, "")
		for _, l := range rows {
			if l.RunID == "r3" && l.Status == "success" {
				sentFail = true
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sentFail {
		t.Fatal("静默期间失败通知应立即发送成功")
	}
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	hitCount := len(hits)
	mu.Unlock()
	if hitCount != 1 {
		t.Fatalf("静默未结束时只应发出失败通知 1 条，实际 hits=%d", hitCount)
	}
	// 暂缓记录仍为 deferred
	rows, _ := s.ListNotifyLogs(10, "")
	for _, l := range rows {
		if l.RunID != "r3" && l.Status != "deferred" {
			t.Fatalf("静默未结束时暂缓记录应保持 deferred: %+v", l)
		}
	}

	// 推进到 07:00:01：到期后同渠道的 2 条暂缓通知合并为一条发送
	cur = localTime("2026-12-22 07:00:01")
	d.Wake()
	deadline = time.Now().Add(3 * time.Second)
	allOK := false
	for time.Now().Before(deadline) && !allOK {
		rows, _ := s.ListNotifyLogs(10, "")
		allOK = true
		for _, l := range rows {
			if l.Status != "success" {
				allOK = false
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !allOK {
		rows, _ := s.ListNotifyLogs(10, "")
		t.Fatalf("到期后暂缓记录应全部变为 success: %+v", rows)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 2 {
		t.Fatalf("失败通知 1 条 + 合并汇总 1 条 = 2 次请求，实际 %d", len(hits))
	}
	merged := hits[1]
	if !strings.Contains(merged.Title, "静默时段通知汇总（2 条）") {
		t.Errorf("汇总标题异常: %q", merged.Title)
	}
	for _, want := range []string{"cmdb 部署成功", "定时任务", "静默时段内共有 2 条通知"} {
		if !strings.Contains(merged.Text, want) {
			t.Errorf("汇总正文应包含 %q: %s", want, merged.Text)
		}
	}
	// 合并发送成功后每条记录只尝试 1 次
	rows, _ = s.ListNotifyLogs(10, "")
	for _, l := range rows {
		if l.RunID != "r3" {
			if l.Attempts != 1 || l.ChannelID != chID {
				t.Errorf("暂缓记录字段异常: %+v", l)
			}
			if !strings.HasPrefix(l.Body, "配置：cmdb") {
				t.Errorf("通知记录应保留原始完整正文: %q", l.Body)
			}
		}
	}
}

// TestNotifyQuietHoursDisabled 未配置静默时段时非失败事件也立即发送。
func TestNotifyQuietHoursDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	s, d := newTestDispatcher(t)
	addChannel(t, s, "网关", model.NotifyKindWebhook, srv.URL+"/hook", true)
	if err := s.SaveNotifyRule(&model.NotifyRule{ConfigID: "cfg-1", Event: EventRunSuccess, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// 时间落在 23:30，但未配置 notify_quiet_hours → 立即发送
	d.now = func() time.Time { return localTime("2026-12-21 23:30:00") }
	d.Start()
	if n := d.Notify(Event{Type: EventRunSuccess, ConfigID: "cfg-1", ConfigName: "cmdb", RunID: "r1"}); n != 1 {
		t.Fatalf("应入队 1, got %d", n)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if l := findLogByRun(s, "r1"); l != nil && l.Status == "success" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("未配置静默时段时成功通知应立即发送")
}

// findLogByRun 从最近通知记录中按 RunID 查找一条记录（测试辅助）。
func findLogByRun(s interface {
	ListNotifyLogs(limit int, status string) ([]model.NotifyLog, error)
}, runID string) *model.NotifyLog {
	rows, _ := s.ListNotifyLogs(20, "")
	for i := range rows {
		if rows[i].RunID == runID {
			return &rows[i]
		}
	}
	return nil
}
