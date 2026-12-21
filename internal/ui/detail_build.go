// detail_build.go 配置详情「基础信息」中的构建方式区（多技术栈动态表单）：
// 项目识别 / 构建类型切换 / 按插件 ConfigSchema 渲染字段 / 默认产物提示（T-B-05、T-B-08）。
package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/build"
)

// buildTypeLabels 构建类型下拉展示文案（顺序与 build.All 一致）。
var buildTypeLabels = []string{"Maven", "Gradle", "Go", "NPM", "Python"}

func buildTypeIndex(id string) int {
	for i, p := range build.All() {
		if p.ID() == id && i < len(buildTypeLabels) {
			return i
		}
	}
	return 0
}

// resetBuildOptsForType 手动切换构建类型：按新插件 schema 重新生成默认选项。
func (a *App) resetBuildOptsForType(id string) {
	f := &a.detail.form
	f.BuildType = id
	plugin := build.ByID(id)
	a.detail.buildOpts = build.FormFromOptions(plugin.ConfigSchema(), nil)
	a.detail.buildOptsType = plugin.ID()
	a.detail.artifactHint = plugin.ArtifactHint()
	a.detail.detectNote = ""
	// 切到非 Java 系时清空 JDK/language 选择；Maven ↔ Gradle 互切时保留。
	if id != "maven" && id != "gradle" {
		a.detail.javaJDK = ""
		a.detail.javaLang = ""
	}
}

// detectProject 执行项目识别：单候选直接应用建议；多候选展示下拉由用户选择后应用。
func (a *App) detectProject() {
	dir := strings.TrimSpace(a.detail.form.ProjectDir)
	if dir == "" {
		a.toast("请先填写项目目录", false)
		return
	}
	results := build.Detect(dir)
	a.detail.detectResults = results
	a.detail.detectPick = ""
	a.detail.detectNote = ""
	if len(results) == 0 {
		a.detail.detectNote = "未识别到常见构建工具，可手动选择构建类型"
		return
	}
	if len(results) == 1 {
		a.applyDetection(results[0])
		if a.detail.detectNote != "" {
			a.detail.detectNote = "已应用建议：" + a.detail.detectNote
		} else {
			a.detail.detectNote = "已应用建议"
		}
		return
	}
	// 多候选：默认选中第一个展示，等用户点「应用建议」
	a.detail.detectPick = detectionLabel(results[0])
}

// detectionLabel 候选下拉的展示文案。
func detectionLabel(d build.Detection) string {
	dir := d.Dir
	if dir == "" || dir == "." {
		dir = "根目录"
	}
	return fmt.Sprintf("%s · %s（%s）", d.Label, d.Marker, dir)
}

// applyDetection 应用一条识别结果：切换构建类型、填充建议选项与产物提示。
func (a *App) applyDetection(det build.Detection) {
	plugin := build.ByID(det.Type)
	schema := plugin.ConfigSchema()
	form, note := build.ApplyDetection(schema, det)
	// 子目录项目：新插件通过 working-directory 指向该子目录
	if det.Dir != "" && det.Dir != "." && len(schema) > 0 {
		for _, fld := range schema {
			if fld.Key == "working-directory" {
				form[fld.Key] = "./" + det.Dir
			}
		}
	}
	a.detail.form.BuildType = plugin.ID()
	a.detail.buildOpts = form
	a.detail.buildOptsType = plugin.ID()
	a.detail.artifactHint = det.Artifact
	if det.Goal != "" {
		a.detail.form.BuildGoal = det.Goal
	}
	a.detail.detectNote = note
}

// detailBuildSection 渲染构建方式区（在基础信息卡片内、项目目录行之后调用）。
func (a *App) detailBuildSection(c *ui.Context, t *ui.Theme, p appPalette) {
	f := &a.detail.form
	plugin := build.ByID(f.BuildType)
	schema := plugin.ConfigSchema()

	ui.Box(c.Key("dc-build-div")).FillWidth().Height(1).Background(p.Divider)

	// ---- 识别结果条 ----
	if len(a.detail.detectResults) > 1 {
		labels := make([]string, 0, len(a.detail.detectResults))
		for _, d := range a.detail.detectResults {
			labels = append(labels, detectionLabel(d))
		}
		pick := a.detail.detectPick
		if pick == "" {
			pick = labels[0]
		}
		row := p.inset(ui.Row(c.Key("dc-detect-multi"))).FillWidth().Padding(8, 12).Gap(10).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c.Key("dc-detect-multi-t"), fmt.Sprintf("识别到 %d 个构建工具：", len(labels))).FontSize(12).TextColor(p.TextSecondary).Shrink(0)
			ui.Select(c.Key("dc-detect-pick"), &pick, labels).Grow(1).MaxWidth(420)
			if appBtn(c, p, "dc-detect-apply", "应用建议", btnOpts{kind: btnPrimary, small: true}).Clicked() {
				for i, l := range labels {
					if l == pick {
						a.applyDetection(a.detail.detectResults[i])
						break
					}
				}
			}
		})
		if pick != a.detail.detectPick {
			a.detail.detectPick = pick
		}
	} else if a.detail.detectNote != "" {
		noteRow := p.inset(ui.Row(c.Key("dc-detect-note-row"))).FillWidth().Padding(7, 12).AlignItems(ui.Center)
		noteRow.Children(func() {
			ui.Text(c.Key("dc-detect-note"), a.detail.detectNote).FontSize(12).TextColor(p.TextSecondary).MaxLines(2)
		})
	}

	// ---- 构建类型 + 默认产物 ----
	ui.Row(c.Key("dc-buildtype-row")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c.Key("dc-buildtype-l"), "构建类型").Width(110).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
		cur := buildTypeIndex(plugin.ID())
		curLabel := buildTypeLabels[cur]
		nextLabel := curLabel
		ui.Select(c.Key("dc-buildtype"), &nextLabel, buildTypeLabels).Width(200)
		ui.Text(c.Key("dc-artifact-hint"), "默认产物："+a.detail.artifactHint).FontSize(11.5).TextColor(p.TextMuted).Grow(1).SingleLine().Tooltip("默认产物：" + a.detail.artifactHint)
		if nextLabel != curLabel {
			for i, l := range buildTypeLabels {
				if l == nextLabel && i < len(build.All()) {
					a.resetBuildOptsForType(build.All()[i].ID())
					a.invalidate()
					break
				}
			}
		}
	})

	// ---- Maven：保留旧表单 ----
	if len(schema) == 0 {
		a.detailField(c, t, "构建 goal", func() ui.Element {
			return ui.TextInput(c.Key("dc-goal"), &f.BuildGoal).Placeholder("例如 clean install").FillWidth()
		})
		a.detailField(c, t, "构建选项", func() ui.Element {
			return ui.Column(c.Key("dc-buildopts-col")).Gap(6).Children(func() {
				ui.Row(c.Key("dc-buildopts")).Gap(16).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Checkbox(c.Key("dc-skiptests"), &f.SkipTests, "跳过单元测试")
					ui.Checkbox(c.Key("dc-backup"), &f.Backup, "上传前备份旧产物")
					ui.Checkbox(c.Key("dc-cache"), &f.BuildCache, "构建缓存")
					ui.Checkbox(c.Key("dc-offline"), &f.BuildOffline, "离线构建（-o）")
				})
				ui.Text(c.Key("dc-buildopts-hint"), "构建缓存复用未改动模块产物，需在项目 .mvn/extensions.xml 声明 Maven Build Cache 扩展；离线模式只使用本地仓库依赖。").
					FontSize(11.5).TextColor(p.TextMuted)
			})
		})
		a.detailField(c, t, "构建线程", func() ui.Element {
			ui.Text(c.Key("dc-threads-hint"), "0 表示跟随构建工具默认").FontSize(11.5).TextColor(p.TextMuted)
			return ui.NumberInput(c.Key("dc-threads"), &f.BuildThreads, 0, 64, 1).Width(140)
		})
		a.javaBuildSection(c, t, p)
		return
	}

	// ---- Gradle / Go / NPM / Python：schema 驱动动态表单（两列栅格） ----
	if a.detail.buildOptsType != plugin.ID() || a.detail.buildOpts == nil {
		a.detail.buildOpts = build.FormFromOptions(schema, nil)
		a.detail.buildOptsType = plugin.ID()
	}
	for i := 0; i < len(schema); i += 2 {
		rowKey := fmt.Sprintf("dc-schema-row-%d", i/2)
		ui.Row(c.Key(rowKey)).FillWidth().Gap(16).Children(func() {
			for j := i; j < i+2 && j < len(schema); j++ {
				a.buildSchemaField(c, p, schema[j])
			}
			// 单数列时补一个弹性占位，保持左列半宽
			if i+1 >= len(schema) {
				ui.Box(c.Key(rowKey + "-sp")).Grow(1)
			}
		})
	}
	// Gradle 与 Maven 一样提供按配置的 JDK / Language level；其他技术栈内部直接跳过。
	a.javaBuildSection(c, t, p)
}

// javaSelectOption 下拉的展示文案与实际存储值。
type javaSelectOption struct {
	label string
	value string
}

// javaLangLabel Language level 下拉文案（贴近 IDEA Project Structure 的展示）。
func javaLangLabel(v string) string {
	switch v {
	case "8":
		return "8 - Lambdas、类型注解等（Java 8）"
	case "11":
		return "11 - var、HTTP Client（Java 11 LTS）"
	case "17":
		return "17 - sealed、模式匹配（Java 17 LTS）"
	case "21":
		return "21 - 虚拟线程、模式匹配（Java 21 LTS）"
	case "25":
		return "25（Java 25 LTS）"
	default:
		return "Java " + v
	}
}

// jdkGlobalLabel 「跟随全局」选项文案，附带当前全局 JAVA_HOME 便于确认。
func jdkGlobalLabel(globalHome string) string {
	globalHome = strings.TrimSpace(globalHome)
	if globalHome == "" {
		return "跟随全局 JAVA_HOME（当前取系统环境变量）"
	}
	return "跟随全局 JAVA_HOME（" + globalHome + "）"
}

// javaBuildSection 渲染 Maven/Gradle 专有的 JDK 与 Language level 配置区。
// 选项保存在 build_options 的 jdk-home / language-level 键，由构建插件在执行时消费。
func (a *App) javaBuildSection(c *ui.Context, t *ui.Theme, p appPalette) {
	bt := strings.TrimSpace(a.detail.form.BuildType)
	if bt != "maven" && bt != "gradle" {
		return
	}

	// ---- JDK 下拉：全局默认 + 设置页 JDK 列表 + 已失效的历史值兜底 ----
	currentHome := strings.TrimSpace(a.detail.javaJDK)
	globalHome := strings.TrimSpace(a.setJavaHome)
	jdkOpts := []javaSelectOption{{label: jdkGlobalLabel(globalHome), value: ""}}
	known := map[string]bool{}
	for _, j := range a.setJDKs {
		h := strings.TrimSpace(j.Home)
		if h == "" {
			continue
		}
		name := strings.TrimSpace(j.Name)
		if name == "" {
			name = filepath.Base(strings.TrimRight(h, `\/`))
		}
		jdkOpts = append(jdkOpts, javaSelectOption{label: name + "（" + h + "）", value: h})
		known[strings.ToLower(h)] = true
	}
	if currentHome != "" &&
		!known[strings.ToLower(currentHome)] &&
		!strings.EqualFold(currentHome, globalHome) {
		jdkOpts = append(jdkOpts, javaSelectOption{label: currentHome + "（JDK 列表中已移除）", value: currentHome})
	}

	jdkLabels := make([]string, len(jdkOpts))
	curJDKLabel := ""
	for i, o := range jdkOpts {
		jdkLabels[i] = o.label
		if strings.EqualFold(o.value, currentHome) {
			curJDKLabel = o.label
		}
	}
	if curJDKLabel == "" {
		curJDKLabel = jdkLabels[0]
	}

	a.detailField(c, t, "JDK", func() ui.Element {
		col := ui.Column(c.Key("dc-jdk-col")).Gap(4).FillWidth()
		col.Children(func() {
			ui.Select(c.Key("dc-jdk-select"), &curJDKLabel, jdkLabels).FillWidth()
			ui.Text(c.Key("dc-jdk-hint"), "仅对当前部署配置生效，覆盖设置页全局 JAVA_HOME；选择「跟随全局」则使用工具链中的默认 JDK。").
				FontSize(11.5).TextColor(p.TextMuted)
		})
		return col
	})
	for _, o := range jdkOpts {
		if o.label == curJDKLabel {
			if o.value != currentHome {
				a.detail.javaJDK = o.value
				a.invalidate()
			}
			break
		}
	}

	// ---- Language level 下拉 ----
	currentLang := build.NormalizeLanguageLevel(a.detail.javaLang)
	langOpts := []javaSelectOption{{label: "跟随构建文件（不覆盖）", value: ""}}
	for _, v := range build.JavaLanguageLevels {
		langOpts = append(langOpts, javaSelectOption{label: javaLangLabel(v), value: v})
	}
	langLabels := make([]string, len(langOpts))
	curLangLabel := ""
	for i, o := range langOpts {
		langLabels[i] = o.label
		if o.value == currentLang {
			curLangLabel = o.label
		}
	}
	if curLangLabel == "" {
		curLangLabel = langLabels[0]
	}

	levelHint := "Maven 构建时追加 -Dmaven.compiler.source/target；若 pom 的 maven-compiler-plugin 已显式指定版本，则以 pom 配置为准。"
	if bt == "gradle" {
		levelHint = "Gradle 构建时通过临时 init 脚本覆盖 JavaCompile 的 source/target（不修改 build.gradle）；若脚本启用 options.release 或使用其他编译插件，可能不生效，以构建脚本为准。"
	}

	a.detailField(c, t, "Language level", func() ui.Element {
		col := ui.Column(c.Key("dc-lang-col")).Gap(4).FillWidth()
		col.Children(func() {
			ui.Select(c.Key("dc-lang-select"), &curLangLabel, langLabels).FillWidth()
			ui.Text(c.Key("dc-lang-hint"), levelHint).FontSize(11.5).TextColor(p.TextMuted).MaxLines(3)
		})
		return col
	})
	for _, o := range langOpts {
		if o.label == curLangLabel {
			if o.value != currentLang {
				a.detail.javaLang = o.value
				a.invalidate()
			}
			break
		}
	}
}

// buildSchemaField 渲染一个构建选项字段（按 Field.Type 选择控件，并写回 detail.buildOpts）。
func (a *App) buildSchemaField(c *ui.Context, p appPalette, fld build.Field) {
	form := a.detail.buildOpts
	raw := form[fld.Key]
	key := "dcb-" + fld.Key

	col := ui.Column(c.Key(key + "-col")).Grow(1).Gap(5)
	col.Children(func() {
		changed := false
		switch fld.Type {
		case build.FieldBool:
			v, _ := raw.(bool)
			el := ui.Checkbox(c.Key(key), &v, fld.Label)
			_ = el
			if v != raw {
				form[fld.Key] = v
				changed = true
			}
		case build.FieldInt:
			v, _ := raw.(float64)
			orig := v
			fieldLabel(c, p, key+"-l", fld.Label)
			lo, hi := float64(fld.Min), float64(fld.Max)
			if hi <= 0 {
				hi = 100000
			}
			ui.NumberInput(c.Key(key), &v, lo, hi, 1).Width(180)
			if v != orig {
				form[fld.Key] = v
				changed = true
			}
		case build.FieldEnum:
			v, _ := raw.(string)
			orig := v
			fieldLabel(c, p, key+"-l", fld.Label)
			opts := fld.Options
			if len(opts) == 0 {
				opts = []string{v}
			}
			ui.Select(c.Key(key), &v, opts).FillWidth()
			if v != orig {
				form[fld.Key] = v
				changed = true
			}
		case build.FieldList, build.FieldMap:
			v, _ := raw.(string)
			orig := v
			fieldLabel(c, p, key+"-l", fld.Label)
			if fld.Type == build.FieldMap {
				ui.TextArea(c.Key(key), &v).Placeholder(fld.Placeholder).FillWidth().Height(72)
			} else {
				ui.TextInput(c.Key(key), &v).Placeholder(fld.Placeholder).FillWidth()
			}
			if v != orig {
				form[fld.Key] = v
				changed = true
			}
		default:
			v, _ := raw.(string)
			orig := v
			fieldLabel(c, p, key+"-l", fld.Label)
			ui.TextInput(c.Key(key), &v).Placeholder(fld.Placeholder).FillWidth()
			if v != orig {
				form[fld.Key] = v
				changed = true
			}
		}
		if fld.Hint != "" {
			ui.Text(c.Key(key+"-h"), fld.Hint).FontSize(11.5).TextColor(p.TextMuted).MaxLines(2)
		}
		if changed {
			a.invalidate()
		}
	})
}
