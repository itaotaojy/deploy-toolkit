// quiet.go 通知静默时段（T-N-09）：设置项 notify_quiet_hours（"HH:MM-HH:MM"，空=关闭）。
// 静默期间仅失败类事件立即发送，其余事件暂缓到窗口结束并按渠道合并推送。
package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SettingQuietHours 设置键：通知静默时段，格式 "HH:MM-HH:MM"，空字符串表示关闭。
const SettingQuietHours = "notify_quiet_hours"

// QuietHours 一个每日静默窗口 [StartMin, EndMin)（自 00:00 起的分钟数）；StartMin > EndMin 表示跨午夜。
type QuietHours struct {
	StartMin int
	EndMin   int
}

// ParseQuietHours 解析 "HH:MM-HH:MM"（兼容 – / — / ~ / 全角冒号）。空字符串返回 enabled=false 表示关闭。
func ParseQuietHours(spec string) (qh QuietHours, enabled bool, err error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return QuietHours{}, false, nil
	}
	s = strings.NewReplacer("–", "-", "—", "-", "~", "-", "：", ":", " ", "", "\t", "").Replace(s)
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return QuietHours{}, false, fmt.Errorf("格式应为 HH:MM-HH:MM（如 23:00-07:00）")
	}
	parse := func(p string) (int, error) {
		hm := strings.Split(p, ":")
		if len(hm) != 2 || len(hm[0]) != 2 || len(hm[1]) != 2 {
			return 0, fmt.Errorf("时间应为两位小数的 HH:MM")
		}
		hh, e1 := strconv.Atoi(hm[0])
		mm, e2 := strconv.Atoi(hm[1])
		if e1 != nil || e2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
			return 0, fmt.Errorf("时间超出范围（00:00–23:59）")
		}
		return hh*60 + mm, nil
	}
	start, e1 := parse(parts[0])
	if e1 != nil {
		return QuietHours{}, false, e1
	}
	end, e2 := parse(parts[1])
	if e2 != nil {
		return QuietHours{}, false, e2
	}
	if start == end {
		return QuietHours{}, false, fmt.Errorf("开始与结束时间不能相同")
	}
	return QuietHours{StartMin: start, EndMin: end}, true, nil
}

func formatMinutes(m int) string {
	return fmt.Sprintf("%02d:%02d", m/60, m%60)
}

// String 返回规范化后的 "HH:MM-HH:MM"。
func (q QuietHours) String() string {
	return formatMinutes(q.StartMin) + "-" + formatMinutes(q.EndMin)
}

// ActiveAt 判断 t 是否处于静默窗口内。
// 当日窗口 [Start, End)；跨午夜窗口 [Start, 24:00) ∪ [00:00, End)。
func (q QuietHours) ActiveAt(t time.Time) bool {
	m := t.Hour()*60 + t.Minute()
	if q.StartMin < q.EndMin {
		return m >= q.StartMin && m < q.EndMin
	}
	return m >= q.StartMin || m < q.EndMin
}

// EndAfter 返回当前静默窗口的结束时刻（t 之后的最近一次 End）；仅在 ActiveAt(t) 为 true 时有意义。
func (q QuietHours) EndAfter(t time.Time) time.Time {
	end := time.Date(t.Year(), t.Month(), t.Day(), q.EndMin/60, q.EndMin%60, 0, 0, t.Location())
	if !end.After(t) {
		end = end.AddDate(0, 0, 1)
	}
	return end
}

// immediateDuringQuiet 静默期间需要立即发送的事件：仅失败类（测试消息亦不暂缓）。
func immediateDuringQuiet(event string) bool {
	return event == EventRunFailed || event == EventTestMessage
}

// EventTestMessage 测试消息事件（直接发送，不入队）。
const EventTestMessage = "test.message"

// activeQuietHours 读取并解析设置中的静默时段；未配置或配置非法时返回 enabled=false。
func activeQuietHours(get func(key string) (string, error)) (QuietHours, bool) {
	if get == nil {
		return QuietHours{}, false
	}
	spec, err := get(SettingQuietHours)
	if err != nil || strings.TrimSpace(spec) == "" {
		return QuietHours{}, false
	}
	qh, enabled, err := ParseQuietHours(spec)
	if err != nil || !enabled {
		return QuietHours{}, false
	}
	return qh, true
}

const notifyTimeLayout = "2006-01-02 15:04:05"

// formatNotifyTime 把时间格式化为 notify_logs.not_before 使用的本地时间字符串。
func formatNotifyTime(t time.Time) string { return t.Local().Format(notifyTimeLayout) }

// parseNotifyTime 解析 not_before；空或非法返回 ok=false。
func parseNotifyTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.ParseInLocation(notifyTimeLayout, s, time.Local); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}
