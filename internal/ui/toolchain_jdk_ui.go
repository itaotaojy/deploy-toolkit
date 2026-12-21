// toolchain_jdk_ui.go 设置页「工具链」卡片中的命名 JDK 列表编辑器。
// 维护 settings.jdk_list（名称 + JDK 目录），供各 Maven/Gradle 配置在详情页下拉选择；
// 全局 JAVA_HOME 仍是未单独选择 JDK 时的默认来源。
package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
)

// jdkForm JDK 列表的一行编辑态（ID 仅用于渲染期稳定控件 key）。
type jdkForm struct {
	ID   int
	Name string
	Home string
}

// loadJDKList 把 settings.jdk_list JSON 载入表单态。
func (a *App) loadJDKList(raw string) {
	entries := build.ParseJDKList(raw)
	a.setJDKs = make([]jdkForm, 0, len(entries))
	for _, e := range entries {
		a.jdkSeq++
		a.setJDKs = append(a.setJDKs, jdkForm{ID: a.jdkSeq, Name: e.Name, Home: e.Home})
	}
}

// jdkListJSON 收集非空行并序列化；名称留空时用目录名兜底。
func (a *App) jdkListJSON() string {
	list := make([]build.JDKEntry, 0, len(a.setJDKs))
	for _, j := range a.setJDKs {
		home := strings.TrimSpace(j.Home)
		if home == "" {
			continue
		}
		name := strings.TrimSpace(j.Name)
		if name == "" {
			name = filepath.Base(strings.TrimRight(home, `\/`))
		}
		list = append(list, build.JDKEntry{Name: name, Home: home})
	}
	return build.FormatJDKList(list)
}

// pickJDKHome 弹出目录选择框并写回该行（与项目目录选择同一原生对话框）。
func (a *App) pickJDKHome(j *jdkForm) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "选择 JDK 目录",
		DefaultPath: strings.TrimSpace(j.Home),
		ButtonLabel: "选择目录",
		Directory:   true,
	})
	if err != nil {
		a.toast("选择目录失败: "+err.Error(), false)
		return
	}
	if len(paths) > 0 {
		j.Home = paths[0]
		a.invalidate()
	}
}

// jdkListEditor 渲染 JDK 列表编辑区（标题 + 增删行 + 逐行探测）。
func (a *App) jdkListEditor(c *ui.Context, p appPalette) {
	a.mu.Lock()
	probe := map[string]string{}
	for k, v := range a.toolProbe {
		if strings.HasPrefix(k, "jdk:") {
			probe[k] = v
		}
	}
	a.mu.Unlock()

	// 删除动作先记录 ID，整帧渲染结束后再过滤切片，避免遍历中缩容导致下标错位。
	var dropIDs []int

	ui.Column(c.Key("tc-jdk-wrap")).FillWidth().Gap(8).Children(func() {
		ui.Row(c.Key("tc-jdk-head")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c.Key("tc-jdk-title"), "JDK 列表").Width(120).FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			ui.Text(c.Key("tc-jdk-sub"), "为不同部署配置单独选择 JDK；上方 JAVA_HOME 为全局默认").
				FontSize(11.5).TextColor(p.TextMuted).Grow(1).SingleLine()
			if appBtn(c, p, "tc-jdk-add", "添加 JDK", btnOpts{kind: btnSecondary, small: true, icon: iconPlus,
				tip: "添加一个命名 JDK（如 JDK 8 / 17 / 21），保存后可在 Maven/Gradle 配置中选择"}).Clicked() {
				a.jdkSeq++
				a.setJDKs = append(a.setJDKs, jdkForm{ID: a.jdkSeq})
				a.invalidate()
			}
		})

		if len(a.setJDKs) == 0 {
			ui.Text(c.Key("tc-jdk-empty"), "尚未添加命名 JDK；添加后可在各 Maven/Gradle 配置详情的「JDK」下拉中按项目切换。").
				FontSize(11.5).TextColor(p.TextMuted)
		}

		for i := range a.setJDKs {
			j := &a.setJDKs[i]
			id := j.ID
			tag := fmt.Sprintf("jdk:%d", id)
			msg := probe[tag]

			ui.Row(c.Key(fmt.Sprintf("tc-jdk-row-%d", id))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				// 与上方工具行的 120px 标签列对齐。
				ui.Box(c.Key(fmt.Sprintf("tc-jdk-indent-%d", id))).Width(120).Shrink(0)
				ui.TextInput(c.Key(fmt.Sprintf("tc-jdk-name-%d", id)), &j.Name).
					Placeholder("名称，如 JDK 8").Width(150).Padding(7, 10).Radius(8).Shrink(0)
				ui.TextInput(c.Key(fmt.Sprintf("tc-jdk-home-%d", id)), &j.Home).
					Placeholder("JDK 目录（含 bin），也可填 bin 或 java.exe 路径").
					Grow(1).Padding(7, 10).Radius(8)

				status := ui.Text(c.Key(fmt.Sprintf("tc-jdk-msg-%d", id)), msg).
					FontSize(11.5).Width(150).SingleLine().Shrink(0)
				switch {
				case strings.HasPrefix(msg, "✓"):
					status.TextColor(p.SuccessText)
				case strings.HasPrefix(msg, "✗"):
					status.TextColor(p.DangerText)
				default:
					status.TextColor(p.TextMuted)
				}
				if msg != "" {
					status.Tooltip(msg)
				}

				if appBtn(c, p, fmt.Sprintf("tc-jdk-browse-%d", id), "浏览",
					btnOpts{kind: btnSecondary, small: true, icon: iconFolder, tip: "选择 JDK 目录"}).Clicked() {
					a.pickJDKHome(j)
				}
				if appBtn(c, p, fmt.Sprintf("tc-jdk-probe-%d", id), "检测",
					btnOpts{kind: btnSecondary, small: true, tip: "按该路径执行 java -version 检测"}).Clicked() {
					home := strings.TrimSpace(j.Home)
					a.mu.Lock()
					if a.toolProbe == nil {
						a.toolProbe = map[string]string{}
					}
					a.toolProbe[tag] = "检测中…"
					a.mu.Unlock()
					a.send(&events.ProbeToolchainCmd{Kind: "java", Path: home, Tag: tag})
				}
				if appBtn(c, p, fmt.Sprintf("tc-jdk-del-%d", id), "删除",
					btnOpts{kind: btnDanger, small: true, icon: iconTrash, tip: "从列表移除（已保存配置中的路径不受影响）"}).Clicked() {
					dropIDs = append(dropIDs, id)
				}
			})
		}
	})

	if len(dropIDs) > 0 {
		drop := make(map[int]bool, len(dropIDs))
		for _, id := range dropIDs {
			drop[id] = true
		}
		kept := a.setJDKs[:0]
		for _, j := range a.setJDKs {
			if !drop[j.ID] {
				kept = append(kept, j)
			}
		}
		a.setJDKs = kept
		a.invalidate()
	}
}
