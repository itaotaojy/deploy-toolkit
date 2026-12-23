// detail_stats.go 「历史」页签的统计信息：概览卡片、状态分布条、近 14 天部署频次柱图，
// 以及从运行日志解析阶段起止的阶段时序条。统计范围仅限当前配置的运行记录。
package ui

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// runTimeLayout 运行记录起止时间的持久化格式（与 model.Now() / store.now() 一致）。
const runTimeLayout = "2006-01-02 15:04:05"

// histWindowDays 频次柱图默认展示的最近天数。
const histWindowDays = 14

// histStats 一组运行记录的汇总统计（已按当前配置过滤）。
type histStats struct {
	total      int           // 全部运行条数（含进行中）
	success    int           // 成功条数
	fail       int           // 失败条数
	running    int           // 进行中条数
	finishable int           // 已结束（成功+失败），成功率分母
	avg        time.Duration // 已结束运行平均耗时
	longest    time.Duration // 已结束运行最长耗时
	shortest   time.Duration // 已结束运行最短耗时
	hasLongest bool          // 是否存在可计算的最长耗时（无已结束记录时为 false）
	hasShort   bool
}

// parseRunTime 解析运行记录的起止时间；空串或格式不符返回零值与 false。
func parseRunTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(runTimeLayout, s, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// runDuration 计算单次运行耗时；未结束、无法解析或负时长返回 (0, false)。
func runDuration(r model.DeployRun) (time.Duration, bool) {
	st, ok1 := parseRunTime(r.StartedAt)
	ft, ok2 := parseRunTime(r.FinishedAt)
	if !ok1 || !ok2 {
		return 0, false
	}
	d := ft.Sub(st)
	if d < 0 {
		return 0, false
	}
	return d, true
}

// summarizeRuns 汇总一组运行记录的统计指标。
func summarizeRuns(runs []model.DeployRun) histStats {
	var s histStats
	var total time.Duration
	for _, r := range runs {
		s.total++
		switch r.Status {
		case "success", "done":
			s.success++
		case "fail", "failed":
			s.fail++
		case "running":
			s.running++
		default:
			// 未知状态不计入成功/失败
		}
		if d, ok := runDuration(r); ok {
			s.finishable++
			total += d
			if !s.hasLongest || d > s.longest {
				s.longest = d
				s.hasLongest = true
			}
			if !s.hasShort || d < s.shortest {
				s.shortest = d
				s.hasShort = true
			}
		}
	}
	if s.finishable > 0 {
		s.avg = total / time.Duration(s.finishable)
	}
	return s
}

// successRate 成功率百分比；无已结束记录时返回 ("—", false)。
func (s histStats) successRate() (string, bool) {
	if s.finishable == 0 {
		return "—", false
	}
	pct := float64(s.success) / float64(s.finishable) * 100
	return strconv.FormatFloat(pct, 'f', 1, 64) + "%", true
}

// durationText 把耗时格式化为简洁中文；零值/无有效耗时返回 fallback。
func durationText(d time.Duration, fallback string) string {
	if d <= 0 {
		return fallback
	}
	if d < time.Second {
		return "<1 秒"
	}
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + " 秒"
	}
	if d < time.Hour {
		return strconv.Itoa(int(d.Minutes())) + " 分 " + strconv.Itoa(int(d.Seconds())%60) + " 秒"
	}
	return strconv.Itoa(int(d.Hours())) + " 小时 " + strconv.Itoa(int(d.Minutes())%60) + " 分"
}

// ---------- 概览卡片 ----------

// histStatCard 一张概览指标卡：顶部浅色标签，下方加粗数值。
func histStatCard(c *ui.Context, p appPalette, key, label, value string, valueColor ui.Color) {
	card := p.card(ui.Column(c.Key(key))).Grow(1).FillWidth().Gap(5).Padding(12, 14)
	card.Children(func() {
		ui.Text(c.Key(key+"-label"), label).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
		ui.Text(c.Key(key+"-value"), value).FontSize(17).Bold().TextColor(valueColor).SingleLine()
	})
}

// detailStatsRow 历史页签顶部的概览卡片行：总次数 / 成功率 / 成功 / 失败 / 平均耗时 / 最长耗时。
func (a *App) detailStatsRow(c *ui.Context, p appPalette, runs []model.DeployRun) {
	s := summarizeRuns(runs)
	rate, hasRate := s.successRate()
	avg := durationText(s.avg, "—")
	longest := durationText(s.longest, "—")

	rateColor := p.Text
	if hasRate && s.success < s.fail {
		rateColor = p.DangerText
	} else if hasRate {
		rateColor = p.SuccessText
	}
	cards := []struct {
		key   string
		label string
		value string
		color ui.Color
	}{
		{"stat-total", "总次数", strconv.Itoa(s.total), p.Text},
		{"stat-rate", "成功率", rate, rateColor},
		{"stat-ok", "成功", strconv.Itoa(s.success), p.SuccessText},
		{"stat-fail", "失败", strconv.Itoa(s.fail), p.DangerText},
		{"stat-avg", "平均耗时", avg, p.Text},
		{"stat-longest", "最长耗时", longest, p.TextSecondary},
	}
	// 两行三列，窄窗口下卡片不会被挤压变形。
	ui.Column(c.Key("hist-stats-col")).FillWidth().Gap(10).Children(func() {
		for row := 0; row < 2; row++ {
			ui.Row(c.Key("hist-stats-row-" + strconv.Itoa(row))).FillWidth().Gap(10).Children(func() {
				for col := 0; col < 3; col++ {
					idx := row*3 + col
					if idx >= len(cards) {
						continue
					}
					cd := cards[idx]
					histStatCard(c, p, cd.key, cd.label, cd.value, cd.color)
				}
			})
		}
	})
}

// ---------- 状态分布条 ----------

// detailStatusBar 状态分布堆叠条：按成功 / 失败 / 进行中占比分段着色，下方附图例计数。
func (a *App) detailStatusBar(c *ui.Context, p appPalette, runs []model.DeployRun) {
	s := summarizeRuns(runs)
	if s.total == 0 {
		return
	}
	segs := []statusSeg{
		{s.success, p.Success},
		{s.fail, p.Danger},
		{s.running, p.Accent},
	}

	ui.Column(c.Key("hist-status-bar")).FillWidth().Gap(6).Children(func() {
		bar := ui.Row(c.Key("hist-status-track")).FillWidth().Height(10).Radius(999).Background(p.NeutralSoft).Gap(2)
		bar.Children(func() {
			for i, sg := range segs {
				if sg.count == 0 {
					continue
				}
				ratio := float32(sg.count) / float32(s.total)
				ui.Box(c.Key("hist-status-seg-"+strconv.Itoa(i))).Grow(ratio).Background(sg.color).Radius(999).Tooltip(
					statusLabelCount(segs, i, s.total))
			}
		})
		// 图例
		ui.Row(c.Key("hist-status-legend")).Gap(14).AlignItems(ui.Center).Children(func() {
			legend := func(key string, dot ui.Color, text string) {
				ui.Row(c.Key(key)).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c.Key(key+"-dot")).Size(7, 7).Radius(3.5).Background(dot)
					ui.Text(c.Key(key+"-txt"), text).FontSize(11).TextColor(p.TextSecondary).SingleLine()
				})
			}
			legend("lg-ok", p.Success, "成功 "+strconv.Itoa(s.success))
			legend("lg-fail", p.Danger, "失败 "+strconv.Itoa(s.fail))
			legend("lg-running", p.Accent, "进行中 "+strconv.Itoa(s.running))
		})
	})
}

// statusSeg 状态分布条的一个分段。
type statusSeg struct {
	count int
	color ui.Color
}

// statusLabelCount 段图例提示文本。
func statusLabelCount(segs []statusSeg, idx, total int) string {
	names := []string{"成功", "失败", "进行中"}
	return names[idx] + " " + strconv.Itoa(segs[idx].count) + " / " + strconv.Itoa(total)
}

// ---------- 近 14 天部署频次柱图 ----------

// dayBucket 某一天的部署计数。
type dayBucket struct {
	date    string // MM-DD 展示标签
	success int
	fail    int
	running int
}

// freqByDay 统计最近 window 天（含今天）每天的成功/失败/进行中计数，按时间正序返回。
func freqByDay(runs []model.DeployRun, window int) []dayBucket {
	n := time.Now()
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.Local)
	days := make([]dayBucket, window)
	index := map[string]int{}
	for i := 0; i < window; i++ {
		day := today.AddDate(0, 0, -i)
		key := day.Format("2006-01-02")
		index[key] = window - 1 - i
		days[window-1-i] = dayBucket{date: day.Format("01-02")}
	}
	for _, r := range runs {
		t, ok := parseRunTime(r.StartedAt)
		if !ok {
			continue
		}
		key := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Format("2006-01-02")
		idx, ok := index[key]
		if !ok {
			continue
		}
		switch r.Status {
		case "success", "done":
			days[idx].success++
		case "fail", "failed":
			days[idx].fail++
		case "running":
			days[idx].running++
		}
	}
	return days
}

// detailFreqChart 近 14 天部署频次柱图：每天一根竖条，条内成功(绿)/失败(红)/进行中(蓝)分段堆叠。
func (a *App) detailFreqChart(c *ui.Context, p appPalette, runs []model.DeployRun) {
	days := freqByDay(runs, histWindowDays)
	max := 0
	for _, d := range days {
		if n := d.success + d.fail + d.running; n > max {
			max = n
		}
	}
	ui.Column(c.Key("hist-freq")).FillWidth().Gap(6).Children(func() {
		ui.Row(c.Key("hist-freq-head")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("hist-freq-title"), "近 "+strconv.Itoa(histWindowDays)+" 天部署频次").FontSize(12.5).TextColor(p.TextSecondary).SingleLine()
			ui.Box(c.Key("hist-freq-sp")).Grow(1)
			ui.Text(c.Key("hist-freq-total"), "共 "+strconv.Itoa(len(runs))+" 次").FontSize(11).TextColor(p.TextMuted).SingleLine()
		})
		chart := ui.Row(c.Key("hist-freq-track")).FillWidth().Height(72).Gap(4).AlignItems(ui.End)
		chart.Children(func() {
			for i, d := range days {
				total := d.success + d.fail + d.running
				h := float32(8)
				if max > 0 {
					h = float32(total) / float32(max) * 60
					if h < 8 && total > 0 {
						h = 8
					}
				}
				col := ui.Column(c.Key("hist-freq-col-"+strconv.Itoa(i))).Grow(1).FillWidth().Gap(3).AlignItems(ui.Center)
				col.Children(func() {
					bar := ui.Column(c.Key("hist-freq-bar-"+strconv.Itoa(i))).FillWidth().Height(h).Radius(4).Gap(1)
					bar.Tooltip(d.freqTooltip())
					if total == 0 {
						bar.Background(p.NeutralSoft)
					} else {
						bar.Children(func() {
							if d.success > 0 {
								ui.Box(c.Key("hist-freq-ok-"+strconv.Itoa(i))).Grow(float32(d.success)).FillWidth().Background(p.Success).Radius(2)
							}
							if d.fail > 0 {
								ui.Box(c.Key("hist-freq-fail-"+strconv.Itoa(i))).Grow(float32(d.fail)).FillWidth().Background(p.Danger).Radius(2)
							}
							if d.running > 0 {
								ui.Box(c.Key("hist-freq-run-"+strconv.Itoa(i))).Grow(float32(d.running)).FillWidth().Background(p.Accent).Radius(2)
							}
						})
					}
					ui.Text(c.Key("hist-freq-label-"+strconv.Itoa(i)), d.date).FontSize(9.5).TextColor(p.TextMuted).SingleLine()
				})
			}
		})
	})
}

// freqTooltip 单日提示文本。
func (d dayBucket) freqTooltip() string {
	parts := []string{}
	if d.success > 0 {
		parts = append(parts, "成功 "+strconv.Itoa(d.success))
	}
	if d.fail > 0 {
		parts = append(parts, "失败 "+strconv.Itoa(d.fail))
	}
	if d.running > 0 {
		parts = append(parts, "进行中 "+strconv.Itoa(d.running))
	}
	if len(parts) == 0 {
		return d.date + " 无部署"
	}
	return d.date + " · " + strings.Join(parts, "，")
}

// ---------- 阶段时序条（日志解析） ----------

// stageDef 一个部署阶段的展示定义。
type stageDef struct {
	key   string
	label string
}

// histStages 历史阶段条展示顺序（与流水线 BUILD → UPLOAD → EXEC → HEALTH 一致）。
var histStages = []stageDef{
	{"BUILD", "构建"},
	{"UPLOAD", "上传"},
	{"EXEC", "执行"},
	{"HEALTH", "健康检查"},
}

// stageSpan 解析出的单个阶段起止与结果。
type stageSpan struct {
	def    stageDef
	start  time.Time
	end    time.Time
	status string // success | fail | running | skipped
}

// stageMarkRe 匹配日志行里的阶段标记，形如 "[15:13:41] [BUILD] 构建开始（Maven）"。
var stageMarkRe = regexp.MustCompile(`^\[(\d{2}:\d{2}:\d{2})\]\s*\[(BUILD|UPLOAD|EXEC|HEALTH)\]`)

// stageLineTime 解析日志行前缀时间戳；同一次运行内用本地日期补全。
func stageLineTime(line string, date time.Time) (time.Time, bool) {
	m := stageMarkRe.FindStringSubmatch(line)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("15:04:05", m[1], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local), true
}

// parseRunStages 从日志文本解析各阶段起止与结果；date 用于补全时间戳的日期。
// 阶段开始 = 该阶段第一条出现的日志；结束 = 下一阶段开始或本行标记为完成/失败；
// 缺标记的阶段标记为 skipped。
func parseRunStages(lines []string, date time.Time) []stageSpan {
	spans := make([]stageSpan, len(histStages))
	for i, def := range histStages {
		spans[i] = stageSpan{def: def, status: "skipped"}
	}
	index := map[string]int{}
	for i, def := range histStages {
		index[def.key] = i
	}
	var lastSeen time.Time
	for _, line := range lines {
		m := stageMarkRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		t, ok := stageLineTime(line, date)
		if !ok {
			continue
		}
		lastSeen = t
		i := index[m[2]]
		sp := &spans[i]
		if sp.start.IsZero() {
			sp.start = t
		}
		switch {
		case strings.Contains(line, "失败") || strings.Contains(line, "[ERROR]"):
			sp.status = "fail"
		case strings.Contains(line, "完成"):
			sp.status = "success"
		case sp.status == "skipped":
			sp.status = "running"
		}
		// 完成/失败标记作为该阶段结束时间
		if strings.Contains(line, "完成") || strings.Contains(line, "失败") || strings.Contains(line, "[ERROR]") {
			sp.end = t
		}
	}
	// 未显式结束的阶段：用下一阶段开始或最后一条日志收尾。
	for i := range spans {
		sp := &spans[i]
		if sp.start.IsZero() {
			continue
		}
		if sp.end.IsZero() {
			if i+1 < len(spans) && !spans[i+1].start.IsZero() {
				sp.end = spans[i+1].start
			} else {
				sp.end = lastSeen
			}
		}
		if sp.end.IsZero() {
			sp.end = sp.start
		}
		if sp.status == "running" {
			sp.status = "success"
		}
	}
	return spans
}

// readRunLogLines 读取运行日志文件的全部行（阶段解析需要完整时间戳，读取上限放宽到 8MB）。
func (a *App) readRunLogLines(runID string) []string {
	logPath := ""
	for _, r := range a.detail.runs {
		if r.ID == runID && r.LogPath != "" {
			logPath = r.LogPath
			break
		}
	}
	if logPath == "" {
		a.mu.Lock()
		for _, r := range a.runs {
			if r.ID == runID && r.LogPath != "" {
				logPath = r.LogPath
				break
			}
		}
		a.mu.Unlock()
	}
	if logPath == "" {
		logPath = filepath.Join(a.be.Deps.RunsDir, runID+".log")
	}
	data, _, err := readFileTail(logPath, 8<<20)
	if err != nil {
		return nil
	}
	raw := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		if t := strings.TrimRight(l, "\r"); !isBlankLogLine(t) {
			out = append(out, t)
		}
	}
	return out
}

// stageBarColor 阶段结果 → 色块颜色。
func stageBarColor(p appPalette, status string) ui.Color {
	switch status {
	case "fail":
		return p.Danger
	case "success":
		return p.Success
	case "running":
		return p.Accent
	default:
		return p.NeutralSoft
	}
}

// detailStageTimeline 展开历史运行时的阶段时序条：横向分段，段宽按阶段耗时占比。
func (a *App) detailStageTimeline(c *ui.Context, p appPalette, runID string) {
	var rec model.DeployRun
	find := false
	for _, r := range a.detail.runs {
		if r.ID == runID {
			rec = r
			find = true
			break
		}
	}
	if !find {
		return
	}
	date, _ := parseRunTime(rec.StartedAt)
	if date.IsZero() {
		date = time.Now()
	}
	lines := a.readRunLogLines(runID)
	spans := parseRunStages(lines, date)

	type timed struct {
		sp   stageSpan
		dur  time.Duration
		used bool
	}
	ts := make([]timed, len(spans))
	var total time.Duration
	used := 0
	for i, sp := range spans {
		if sp.start.IsZero() {
			ts[i] = timed{sp: sp, used: false}
			continue
		}
		d := sp.end.Sub(sp.start)
		if d < 0 {
			d = 0
		}
		ts[i] = timed{sp: sp, dur: d, used: true}
		total += d
		used++
	}
	if used == 0 {
		return
	}

	ui.Column(c.Key("hist-stage-timeline")).FillWidth().Gap(6).Children(func() {
		ui.Row(c.Key("hist-stage-track")).FillWidth().Height(26).Gap(3).AlignItems(ui.Center).Children(func() {
			for i, t := range ts {
				if !t.used {
					continue
				}
				ratio := float32(0.15)
				if total > 0 {
					ratio = float32(t.dur) / float32(total)
					if ratio < 0.12 {
						ratio = 0.12
					}
				}
				seg := ui.Row(c.Key("hist-stage-seg-"+strconv.Itoa(i))).Grow(ratio).Height(20).Radius(6).
					Background(stageBarColor(p, t.sp.status)).Padding(0, 8).AlignItems(ui.Center).Justify(ui.Center)
				seg.Tooltip(t.sp.def.label + " · " + durationText(t.dur, "—"))
				seg.Children(func() {
					ui.Text(c.Key("hist-stage-txt-"+strconv.Itoa(i)), t.sp.def.label).FontSize(10.5).Bold().
						TextColor(stageSegText(p, t.sp.status)).SingleLine()
				})
			}
		})
		// 阶段耗时明细行
		ui.Row(c.Key("hist-stage-detail")).Wrap().Gap(12).AlignItems(ui.Center).Children(func() {
			for _, t := range ts {
				if !t.used {
					continue
				}
				ui.Row(c.Key("hist-stage-det-"+t.sp.def.key)).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c.Key("hist-stage-dot-"+t.sp.def.key)).Size(6, 6).Radius(3).Background(stageBarColor(p, t.sp.status))
					ui.Text(c.Key("hist-stage-det-label-"+t.sp.def.key), t.sp.def.label).FontSize(11).TextColor(p.TextSecondary).SingleLine()
					ui.Text(c.Key("hist-stage-det-dur-"+t.sp.def.key), durationText(t.dur, "—")).FontSize(11).TextColor(p.TextMuted).SingleLine()
				})
			}
		})
	})
}

// stageSegText 色块上的文字颜色；中性灰底用次级文字色，其余用白色。
func stageSegText(p appPalette, status string) ui.Color {
	if status == "skipped" {
		return p.TextSecondary
	}
	return p.InverseText
}

