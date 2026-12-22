// toolchain_ui.go 设置页「工具链」卡片：Maven / Java / Gradle / Go / Node.js / Python 路径配置与一键检测，
// 以及 Maven 守护进程相关选项（Iter 13.2：原位于「基础设置」的 Maven / JAVA_HOME / 堆上限 / 停守护进程整体并入本卡片）。
package ui

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
)

// toolProbeSettingKey 工具链最近一次检测结果的持久化设置键（JSON: kind -> 文本）。
const toolProbeSettingKey = "tool_probe_results"

// applyToolchainAutoFill 检测成功后自动填充对应工具链路径输入框：
// 仅当输入框为空时写入，已有内容（用户填写或之前的结果）一律不覆盖。
func (a *App) applyToolchainAutoFill(kind, resolved string) {
	path := strings.TrimSpace(resolved)
	if path == "" {
		return
	}
	// JAVA_HOME 填 JDK 根目录（若解析到 <home>/bin/java[.exe] 则回退到 <home>）。
	if kind == "java" {
		base := strings.ToLower(filepath.Base(path))
		if base == "java" || base == "java.exe" {
			binDir := filepath.Dir(path)
			if strings.EqualFold(filepath.Base(binDir), "bin") {
				path = filepath.Dir(binDir)
			}
		}
	}
	var target *string
	switch kind {
	case "maven":
		target = &a.setMavenPath
	case "java":
		target = &a.setJavaHome
	case "gradle":
		target = &a.setGradlePath
	case "go":
		target = &a.setGoPath
	case "node":
		target = &a.setNodePath
	case "python":
		target = &a.setPythonPath
	}
	if target == nil || strings.TrimSpace(*target) != "" {
		return
	}
	*target = path
}

// toolchainRow 工具链卡片的一行定义。
type toolchainRow struct {
	Kind        string
	Label       string
	Key         string // 输入框 key；留空时使用 tc-input-<Kind>
	Placeholder string
	Path        *string
	ProbeTip    string
}

// toolchainCard 设置页「工具链」卡片：默认只显示一行汇总（各工具检测状态），
// 点「重新检测」一键检测全部，点「自定义路径」展开路径输入框与 Maven/JDK 选项。
func (a *App) toolchainCard(c *ui.Context, p appPalette) {
	rows := []toolchainRow{
		{Kind: "maven", Label: "Maven", Key: "in-maven", Placeholder: "留空自动探测（mvnd / MAVEN_HOME / PATH）", Path: &a.setMavenPath},
		{Kind: "java", Label: "JAVA_HOME", Key: "in-java", Placeholder: "留空使用环境变量 JAVA_HOME", Path: &a.setJavaHome,
			ProbeTip: "按 JAVA_HOME 目录（或其 bin/java）执行 -version 检测"},
		{Kind: "gradle", Label: "Gradle", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setGradlePath},
		{Kind: "go", Label: "Go", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setGoPath},
		{Kind: "node", Label: "Node", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setNodePath},
		{Kind: "python", Label: "Python", Placeholder: "留空自动探测（wrapper / PATH）", Path: &a.setPythonPath},
	}
	a.mu.Lock()
	probe := make(map[string]string, len(a.toolProbe))
	for k, v := range a.toolProbe {
		probe[k] = v
	}
	a.mu.Unlock()
	expanded := a.setToolsOpen

	card := p.card(ui.Column(c.Key("set-toolchain"))).FillWidth().Padding(16, 18).Gap(12)
	card.Children(func() {
		ui.Row(c.Key("tc-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "set-sec-toolchain", "工具链", "", iconSliders).Grow(1)
			if appBtn(c, p, "tc-probe-all", "重新检测", btnOpts{kind: btnSecondary, small: true, icon: iconRefresh, tip: "按当前路径（或自动探测）检测全部工具"}).Clicked() {
				a.mu.Lock()
				if a.toolProbe == nil {
					a.toolProbe = map[string]string{}
				}
				for _, row := range rows {
					a.toolProbe[row.Kind] = "检测中…"
				}
				a.mu.Unlock()
				for _, row := range rows {
					a.send(&events.ProbeToolchainCmd{Kind: row.Kind, Path: *row.Path})
				}
			}
			toggleLabel := "自定义路径"
			if expanded {
				toggleLabel = "收起路径"
			}
			if appBtn(c, p, "tc-toggle-paths", toggleLabel, btnOpts{kind: btnGhost, small: true, icon: iconSliders, tip: "展开后可填写各工具的自定义路径、JDK 与守护进程选项"}).Clicked() {
				a.setToolsOpen = !expanded
			}
		})

		// 汇总行：每个工具名称 + 状态圆点 + 简短状态文本
		ui.Row(c.Key("tc-summary")).FillWidth().AlignItems(ui.Center).Wrap().Gap(14).Children(func() {
			for _, row := range rows {
				kind := row.Kind
				msg := strings.TrimSpace(probe[kind])
				dotColor, statusText := p.TextMuted, "未检测"
				switch {
				case strings.HasPrefix(msg, "✓"):
					dotColor, statusText = p.SuccessText, "就绪"
				case strings.HasPrefix(msg, "✗"):
					dotColor, statusText = p.DangerText, "未找到"
				case msg != "":
					dotColor, statusText = p.Accent, "检测中"
				}
				cell := ui.Row(c.Key("tc-sum-"+kind)).AlignItems(ui.Center).Gap(5).Shrink(0)
				if msg != "" {
					cell.Tooltip(msg)
				}
				cell.Children(func() {
					ui.Text(c.Key("tc-sum-label-"+kind), row.Label).FontSize(12.5).FontWeight(600).TextColor(p.TextSecondary).SingleLine()
					ui.Box(c.Key("tc-sum-dot-"+kind)).Size(6, 6).Radius(3).Background(dotColor)
					ui.Text(c.Key("tc-sum-text-"+kind), statusText).FontSize(12).TextColor(dotColor).SingleLine()
				})
			}
		})

		if !expanded {
			return
		}

		// 「自定义路径」展开区：每个工具的路径输入框 + 当前检测结果
		ui.Column(c.Key("tc-rows")).FillWidth().Gap(10).Children(func() {
			for _, row := range rows {
				kind := row.Kind
				row := row
				inputKey := row.Key
				if inputKey == "" {
					inputKey = "tc-input-" + kind
				}
				ui.Row(c.Key("tc-row-"+kind)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c.Key("tc-label-"+kind), row.Label+" 路径").Width(120).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
					ui.TextInput(c.Key(inputKey), row.Path).
						Placeholder(row.Placeholder).Grow(1).Padding(7, 10).Radius(8)
					msg := probe[kind]
					txt := ui.Text(c.Key("tc-result-"+kind), msg).FontSize(12).Width(180).SingleLine().Shrink(0)
					switch {
					case strings.HasPrefix(msg, "✓"):
						txt.TextColor(p.SuccessText)
					case strings.HasPrefix(msg, "✗"):
						txt.TextColor(p.DangerText)
					default:
						txt.TextColor(p.TextMuted)
					}
					if msg == "" {
						txt.TextColor(p.TextMuted)
					}
				})
			}
		})

		a.jdkListEditor(c, p)

		ui.Box(c.Key("tc-maven-div")).FillWidth().Height(1).Background(p.Border)

		// Maven 守护进程选项
		ui.Column(c.Key("tc-maven-opts")).FillWidth().Gap(8).Children(func() {
			ui.Row(c.Key("tc-heap-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("tc-label-heap"), "守护进程堆上限").Width(120).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
				ui.TextInput(c.Key("in-heap"), &a.setMavenHeap).Placeholder("留空默认 2G").Width(220).Padding(7, 10).Radius(8).Tooltip("如 768m；留空跟随工具默认 2G")
			})
			ui.Checkbox(c.Key("cb-stop-daemon"), &a.setMavenStopDaemon, "构建后停守护进程").Tooltip("构建结束后停止 mvnd 守护进程，回收常驻内存")
		})
	})
}
