// toolchain_ui.go 设置页「工具链」卡片：Maven / Java / Gradle / Go / Node.js / Python 路径配置与一键检测，
// 以及 Maven 守护进程相关选项（Iter 13.2：原位于「基础设置」的 Maven / JAVA_HOME / 堆上限 / 停守护进程整体并入本卡片）。
package ui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
)

// toolchainRow 工具链卡片的一行定义。
type toolchainRow struct {
	Kind        string
	Label       string
	Key         string // 输入框 key；留空时使用 tc-input-<Kind>
	Placeholder string
	Path        *string
	ProbeTip    string
}

// toolchainCard 设置页「工具链」卡片。
func (a *App) toolchainCard(c *ui.Context, p appPalette) {
	rows := []toolchainRow{
		{Kind: "maven", Label: "Maven 路径", Key: "in-maven", Placeholder: "留空自动探测（mvnd / MAVEN_HOME / PATH）", Path: &a.setMavenPath},
		{Kind: "java", Label: "JAVA_HOME", Key: "in-java", Placeholder: "留空使用环境变量 JAVA_HOME", Path: &a.setJavaHome,
			ProbeTip: "按 JAVA_HOME 目录（或其 bin/java）执行 -version 检测"},
		{Kind: "gradle", Label: "Gradle 路径", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setGradlePath},
		{Kind: "go", Label: "Go 路径", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setGoPath},
		{Kind: "node", Label: "Node.js 路径", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setNodePath},
		{Kind: "python", Label: "Python 路径", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setPythonPath},
	}
	a.mu.Lock()
	probe := make(map[string]string, len(a.toolProbe))
	for k, v := range a.toolProbe {
		probe[k] = v
	}
	a.mu.Unlock()

	card := p.card(ui.Column(c.Key("set-toolchain"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		sectionTitle(c, p, "set-sec-toolchain", "工具链", "指定各构建工具与 Maven / Java 的位置；留空自动探测（wrapper / PATH）", iconSliders)

		ui.Column(c.Key("tc-rows")).FillWidth().Gap(10).Children(func() {
			for _, row := range rows {
				kind := row.Kind
				row := row
				inputKey := row.Key
				if inputKey == "" {
					inputKey = "tc-input-" + kind
				}
				tip := row.ProbeTip
				if tip == "" {
					tip = "按当前路径（或自动探测）执行 --version"
				}
				ui.Row(c.Key("tc-row-" + kind)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c.Key("tc-label-"+kind), row.Label).Width(120).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
					ui.TextInput(c.Key(inputKey), row.Path).
						Placeholder(row.Placeholder).Grow(1).Padding(7, 10).Radius(8)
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
					if appBtn(c, p, "tc-probe-"+kind, "检测", btnOpts{kind: btnSecondary, small: true, tip: tip}).Clicked() {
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

		a.jdkListEditor(c, p)

		ui.Box(c.Key("tc-maven-div")).FillWidth().Height(1).Background(p.Border)

		// Maven 守护进程选项（原「基础设置」迁入）
		ui.Column(c.Key("tc-maven-opts")).FillWidth().Gap(8).Children(func() {
			ui.Row(c.Key("tc-heap-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("tc-label-heap"), "守护进程堆上限").Width(120).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
				ui.TextInput(c.Key("in-heap"), &a.setMavenHeap).Placeholder("留空默认 2G").Width(220).Padding(7, 10).Radius(8)
				ui.Text(c.Key("tc-heap-hint"), "如 768m；留空跟随工具默认 2G").FontSize(11.5).TextColor(p.TextMuted).Grow(1).SingleLine()
			})
			ui.Column(c.Key("tc-daemon-col")).FillWidth().Gap(4).Children(func() {
				ui.Checkbox(c.Key("cb-stop-daemon"), &a.setMavenStopDaemon, "构建后停守护进程")
				ui.Text(c.Key("set-build-hint"), "构建结束后停止 mvnd 守护进程，回收常驻内存；构建缓存与离线构建在各部署配置中单独设置。").
					FontSize(11.5).TextColor(p.TextMuted)
			})
		})

		ui.Text(c.Key("tc-hint"), "检测结果仅即时展示、不持久化；修改路径或选项后请点击上方「保存设置」生效。构建预检失败时会提示需要补充的工具链设置项。").
			FontSize(11.5).TextColor(p.TextMuted)
	})
}
