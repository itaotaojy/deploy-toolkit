// toolchain_ui.go 设置页「工具链」卡片：Gradle / Go / Node.js / Python 路径配置与一键检测。
package ui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
)

// toolchainRow 工具链卡片的一行定义。
type toolchainRow struct {
	Kind  string
	Label string
	Path  *string
}

// toolchainCard 设置页「工具链」卡片（Maven / JAVA_HOME 仍保留在「基础设置」中）。
func (a *App) toolchainCard(c *ui.Context, p appPalette) {
	rows := []toolchainRow{
		{Kind: "gradle", Label: "Gradle 路径", Path: &a.setGradlePath},
		{Kind: "go", Label: "Go 路径", Path: &a.setGoPath},
		{Kind: "node", Label: "Node.js 路径", Path: &a.setNodePath},
		{Kind: "python", Label: "Python 路径", Path: &a.setPythonPath},
	}
	a.mu.Lock()
	probe := make(map[string]string, len(a.toolProbe))
	for k, v := range a.toolProbe {
		probe[k] = v
	}
	a.mu.Unlock()

	card := p.card(ui.Column(c.Key("set-toolchain"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		sectionTitle(c, p, "set-sec-toolchain", "工具链", "指定各构建工具的位置；留空自动探测（wrapper / PATH）", iconSliders)

		ui.Column(c.Key("tc-rows")).FillWidth().Gap(10).Children(func() {
			for _, row := range rows {
				kind := row.Kind
				row := row
				ui.Row(c.Key("tc-row-" + kind)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c.Key("tc-label-"+kind), row.Label).Width(110).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
					ui.TextInput(c.Key("tc-input-"+kind), row.Path).
						Placeholder("留空自动探测（wrapper / PATH）").Grow(1).Padding(7, 10).Radius(8)
					msg := probe[kind]
					txt := ui.Text(c.Key("tc-result-"+kind), msg).FontSize(12).Width(260).SingleLine().Shrink(0)
					switch {
					case strings.HasPrefix(msg, "✓"):
						txt.TextColor(p.SuccessText)
					case strings.HasPrefix(msg, "✗"):
						txt.TextColor(p.DangerText)
					default:
						txt.TextColor(p.TextMuted)
					}
					if msg != "" {
						txt.Tooltip(msg)
					} else {
						txt.Children(func() {
							ui.Text(c.Key("tc-result-idle-"+kind), "未检测").FontSize(12).TextColor(p.TextMuted).SingleLine()
						})
					}
					if appBtn(c, p, "tc-probe-"+kind, "检测", btnOpts{kind: btnSecondary, small: true, tip: "按当前路径（或自动探测）执行 --version"}).Clicked() {
						path := *row.Path
						a.mu.Lock()
						if a.toolProbe == nil {
							a.toolProbe = map[string]string{}
						}
						a.toolProbe[kind] = "检测中…"
						a.mu.Unlock()
						a.send(&events.ProbeToolchainCmd{Kind: kind, Path: path})
					}
				})
			}
		})

		ui.Text(c.Key("tc-hint"), "检测结果仅即时展示、不持久化；修改路径后请点击上方「保存设置」生效。构建预检失败时会提示需要补充的工具链设置项。").
			FontSize(11.5).TextColor(p.TextMuted)
	})
}
