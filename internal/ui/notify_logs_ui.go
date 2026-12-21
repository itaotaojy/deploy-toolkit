// notify_logs_ui.go 设置页「通知记录」卡片：最近渠道发送结果、按状态筛选与失败重发
// （对应 docs/ui-design.md 第 3.4 节，任务 T-N-07）。
package ui

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
)

// reloadNotifyLogs 重新读取发送记录（仅主线程调用）。
func (a *App) reloadNotifyLogs() {
	a.notifyLogsLoaded = true
	a.notifyLogsSeen = a.notifyLogsStamp
	a.notifyLogsErr = ""
	logs, err := a.store.ListNotifyLogs(100, a.notifyLogsFilter)
	if err != nil {
		a.notifyLogsErr = err.Error()
		return
	}
	a.notifyLogs = logs
}

func notifyLogStatusStyle(p appPalette, status string) (label string, fg, bg ui.Color) {
	switch status {
	case "success":
		return "成功", p.SuccessText, p.SuccessSoft
	case "failed":
		return "失败", p.DangerText, p.DangerSoft
	case "retrying":
		return "重试中", p.WarningText, p.WarningSoft
	case "deferred":
		return "已暂缓", p.WarningText, p.WarningSoft
	default:
		return "排队中", p.AccentTextSoft, p.AccentSoft
	}
}

// deferredSendHint 静默暂缓记录的预计合并发送时间提示（如 "预计 07:00 后合并发送 · "）。
func deferredSendHint(notBefore string) string {
	if len(notBefore) >= 16 && notBefore[10] == ' ' && notBefore[13] == ':' {
		return "预计 " + notBefore[11:16] + " 后合并发送 · "
	}
	return "静默时段结束后合并发送 · "
}

// shortLogTime 把 "2006-01-02 15:04:05" 缩短为 "01-02 15:04:05"。
func shortLogTime(ts string) string {
	if len(ts) >= 19 {
		return ts[5:19]
	}
	return ts
}

// notifyLogsCard 设置页「通知记录」卡片。
func (a *App) notifyLogsCard(c *ui.Context, p appPalette) {
	if !a.notifyLogsLoaded || a.notifyLogsSeen != a.notifyLogsStamp {
		a.reloadNotifyLogs()
	}
	logs := a.notifyLogs

	card := p.card(ui.Column(c.Key("nlog-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("nlog-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "nlog-sec", "通知记录", "最近的渠道发送结果，保留最近 200 条；网络或服务端错误会自动重试 3 次", iconList).Grow(1)
			if appBtn(c, p, "nlog-refresh", "刷新", btnOpts{kind: btnSecondary, icon: iconRefresh, small: true, tip: "重新读取通知记录"}).Clicked() {
				a.notifyLogsStamp++
				a.invalidate()
			}
		})

		// 状态筛选
		ui.Row(c.Key("nlog-filter")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			type filterOpt struct{ value, label string }
			opts := []filterOpt{{"", "全部"}, {"success", "成功"}, {"failed", "失败"}}
			for _, o := range opts {
				active := a.notifyLogsFilter == o.value
				b := pillTab(c, p, "nlog-f-"+o.value, active)
				b.Children(func() {
					ui.Text(c, o.label).FontSize(12.5).SingleLine()
				})
				if b.Clicked() {
					if a.notifyLogsFilter != o.value {
						a.notifyLogsFilter = o.value
						a.notifyLogsLoaded = false
						a.invalidate()
					}
				}
			}
		})

		if a.notifyLogsErr != "" {
			errRow := p.inset(ui.Row(c.Key("nlog-err-row"))).FillWidth().Padding(8, 12).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Gap(8)
			errRow.Children(func() {
				ui.Text(c.Key("nlog-err"), "读取通知记录失败："+a.notifyLogsErr).FontSize(12.5).TextColor(p.DangerText).Grow(1)
				if appBtn(c, p, "nlog-err-retry", "重试", btnOpts{kind: btnSecondary, small: true}).Clicked() {
					a.notifyLogsLoaded = false
					a.invalidate()
				}
			})
		}

		// 记录列表 / 空状态
		if len(logs) == 0 && a.notifyLogsErr == "" {
			empty := p.inset(ui.Column(c.Key("nlog-empty"))).FillWidth().Padding(22, 20).Gap(6).AlignItems(ui.Center)
			empty.Children(func() {
				ui.Text(c.Key("nlog-empty-t"), "还没有通知记录").FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				ui.Text(c.Key("nlog-empty-d"), "任务结束且命中通知规则后，各渠道的发送结果会出现在这里").FontSize(12).TextColor(p.TextMuted).SingleLine()
			})
		} else if len(logs) > 0 {
			list := p.inset(ui.Column(c.Key("nlog-list"))).FillWidth().Gap(0)
			list.Children(func() {
				for i := range logs {
					lg := logs[i]
					if i > 0 {
						ui.Box(c.Key("nlog-div-" + lg.ID)).FillWidth().Height(1).Background(p.Divider)
					}
					a.notifyLogRow(c, p, lg)
				}
			})
		}
	})
}

// notifyLogRow 单条发送记录。
func (a *App) notifyLogRow(c *ui.Context, p appPalette, lg model.NotifyLog) {
	row := ui.Column(c.Key("nlog-row-"+lg.ID)).FillWidth().Padding(9, 14).Gap(4)
	row.Children(func() {
		// 第一行：时间｜事件｜渠道｜尝试次数｜状态｜重发
		ui.Row(c.Key("nlog-line1-" + lg.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("nlog-time-"+lg.ID), shortLogTime(lg.CreatedAt)).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).Shrink(0).SingleLine()
			evFg, evBg := p.TextSecondary, p.NeutralSoft
			if lg.Event == notify.EventRunFailed || lg.Event == notify.EventScheduleTimeout {
				evFg, evBg = p.DangerText, p.DangerSoft
			} else if lg.Event == notify.EventInboundMessage {
				evFg, evBg = p.AccentTextSoft, p.AccentSoft
			}
			chip(c, "nlog-ev-"+lg.ID, notify.EventLabel(lg.Event), evFg, evBg, false)
			name := lg.ChannelName
			if strings.TrimSpace(name) == "" {
				name = "已删除的渠道"
			}
			ui.Text(c.Key("nlog-ch-"+lg.ID), name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
			if lg.Attempts > 1 {
				chip(c, "nlog-att-"+lg.ID, "尝试 "+strconv.Itoa(lg.Attempts)+" 次", p.TextMuted, p.NeutralSoft, false)
			}
			if lg.HTTPStatus > 0 {
				rc := "HTTP " + strconv.Itoa(lg.HTTPStatus)
				if lg.DurationMS > 0 {
					rc += " · " + strconv.FormatInt(lg.DurationMS, 10) + "ms"
				}
				chip(c, "nlog-rc-"+lg.ID, rc, p.TextMuted, p.NeutralSoft, false)
			}
			ui.Box(c.Key("nlog-sp-" + lg.ID)).Grow(1)
			stLabel, stFg, stBg := notifyLogStatusStyle(p, lg.Status)
			chip(c, "nlog-st-"+lg.ID, stLabel, stFg, stBg, true)
			if lg.Status == "failed" {
				if appBtn(c, p, "nlog-retry-"+lg.ID, "重发", btnOpts{kind: btnSecondary, icon: iconRefresh, small: true, tip: "重新排队发送这条通知"}).Clicked() {
					disp := a.be.Deps.Notify
					if disp == nil {
						a.toast("通知队列未启动，无法重发", false)
					} else if err := disp.RetryLog(lg.ID); err != nil {
						a.toast("重发失败："+err.Error(), false)
					} else {
						a.toast("已重新排队发送", true)
					}
					a.notifyLogsStamp++
					a.invalidate()
				}
			}
		})
		// 第二行：错误原因 / 消息标题
		sub := strings.TrimSpace(lg.Title)
		subColor := p.TextMuted
		if lg.LastError != "" {
			sub = lg.LastError
			subColor = p.DangerText
		} else if lg.Status == "deferred" {
			sub = deferredSendHint(lg.NotBefore) + sub
		}
		if sub != "" {
			ui.Text(c.Key("nlog-sub-"+lg.ID), sub).FontSize(11.5).TextColor(subColor).SingleLine().Tooltip(sub)
		}
		if rs := strings.TrimSpace(lg.ResponseSummary); rs != "" {
			ui.Text(c.Key("nlog-resp-"+lg.ID), "响应："+rs).FontSize(11).Font("monospace").TextColor(p.TextMuted).SingleLine().Tooltip(rs)
		}
	})
}
