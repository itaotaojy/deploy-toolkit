// detail_automation.go 配置页「自动化」页签：定时任务 + 日志源 + 通知规则合并在一页。
package ui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// detailAutomationTab 「自动化」页签：定时任务 / 日志源 / 通知规则。
func (a *App) detailAutomationTab(c *ui.Context, t *ui.Theme, p appPalette) {
	ui.Scroll(c.Key("detail-auto-scroll")).Grow(1).FillWidth().Children(func() {
		ui.Column(c.Key("detail-auto-col")).FillWidth().Gap(14).Padding(0, 2, 12, 0).Children(func() {
			// 1) 定时任务（预设 + 一行一条）
			a.detailSchedulesContent(c, t, p)

			// 2) 远程日志源（一行一个绑定；编辑仍在日志配置面板）
			hosts := a.snapshotHosts()
			logCard := p.card(ui.Column(c.Key("auto-logsrc"))).FillWidth().Gap(10).Padding(16, 18)
			logCard.Children(func() {
				ui.Row(c.Key("auto-logsrc-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c.Key("auto-logsrc-title"), "远程日志源").FontSize(14).FontWeight(600).TextColor(p.Text)
					ui.Text(c.Key("auto-logsrc-count"), itoa(len(a.detail.logSources))+" 个").FontSize(12).TextColor(p.TextMuted)
					ui.Box(c.Key("auto-logsrc-sp")).Grow(1)
					if appBtn(c, p, "auto-logsrc-manage", "管理日志源", btnOpts{kind: btnSecondary, small: true, icon: iconSliders, tip: "在「运行」页签的日志配置中新增或删除日志源"}).Clicked() {
						a.detail.tab = 0
						a.detail.logCfgOpen = true
						a.detail.pickerOpen = false
					}
				})
				if len(a.detail.logSources) == 0 {
					ui.Text(c.Key("auto-logsrc-empty"), "还没有绑定远程日志源，可在日志配置中添加（主机:文件）。").FontSize(12).TextColor(p.TextMuted)
					return
				}
				for i, src := range a.detail.logSources {
					i, src := i, src
					ui.Row(c.Key("auto-logsrc-row-"+itoa(i))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c.Key("auto-logsrc-dot-"+itoa(i))).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
						ui.Text(c.Key("auto-logsrc-host-"+itoa(i)), hostNameOf(hosts, src.HostID)).FontSize(12.5).TextColor(p.Text).Shrink(0)
						ui.Text(c.Key("auto-logsrc-path-"+itoa(i)), strings.TrimSpace(src.Path)).FontSize(12).Font("monospace").TextColor(p.TextMuted).Grow(1).SingleLine()
					})
				}
			})

			// 3) 通知规则
			a.detailNotifyContent(c, p)
		})
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}