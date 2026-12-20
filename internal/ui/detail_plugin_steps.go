// detail_plugin_steps.go 配置详情「插件步骤」卡片：构建后执行的插件步骤（选择插件/版本/参数）。
package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/plugin"
)

// pluginStepForm 插件步骤的可编辑表单行。
type pluginStepForm struct {
	Plugin   string
	Version  string
	ArgsJSON string
}

// pluginStepsToForm 把配置里的 plugin_steps JSON 解析为表单行（非法/空返回 nil）。
func pluginStepsToForm(raw string) []pluginStepForm {
	steps := plugin.ParseStepsJSON(raw)
	if len(steps) == 0 {
		return nil
	}
	out := make([]pluginStepForm, 0, len(steps))
	for _, s := range steps {
		f := pluginStepForm{Plugin: s.Plugin, Version: s.Version}
		if len(s.With) > 0 {
			if b, err := json.Marshal(s.With); err == nil {
				f.ArgsJSON = string(b)
			}
		}
		out = append(out, f)
	}
	return out
}

// formPluginStepsJSON 把表单行序列化为 plugin_steps JSON（保存后回填规范化结果用）。
func formPluginStepsJSON(forms []pluginStepForm) string {
	if len(forms) == 0 {
		return ""
	}
	steps := make([]model.PluginStep, 0, len(forms))
	for _, f := range forms {
		st := model.PluginStep{Plugin: strings.TrimSpace(f.Plugin), Version: strings.TrimSpace(f.Version)}
		if raw := strings.TrimSpace(f.ArgsJSON); raw != "" {
			var with map[string]any
			if json.Unmarshal([]byte(raw), &with) == nil && len(with) > 0 {
				st.With = with
			}
		}
		steps = append(steps, st)
	}
	b, err := json.Marshal(steps)
	if err != nil {
		return ""
	}
	return string(b)
}

// buildPluginSteps 保存配置前校验插件步骤（已安装/已启用/版本匹配/参数 Schema），返回规范化 JSON。
func (a *App) buildPluginSteps() (string, error) {
	forms := a.detail.form.PluginSteps
	if len(forms) == 0 {
		return "", nil
	}
	mgr := a.pluginManager()
	out := make([]pluginStepForm, 0, len(forms))
	for i, f := range forms {
		name := strings.TrimSpace(f.Plugin)
		ver := strings.TrimSpace(f.Version)
		if name == "" {
			return "", fmt.Errorf("插件步骤 #%d 未选择插件", i+1)
		}
		var with map[string]any
		if raw := strings.TrimSpace(f.ArgsJSON); raw != "" {
			if err := json.Unmarshal([]byte(raw), &with); err != nil {
				return "", fmt.Errorf("插件步骤 #%d 参数不是合法的 JSON 对象：%v", i+1, err)
			}
		}
		inputs, err := mgr.ValidateStep(model.PluginStep{Plugin: name, Version: ver, With: with})
		if err != nil {
			if errors.Is(err, plugin.ErrNotInstalled) {
				return "", fmt.Errorf("插件步骤 #%d：插件 %s 未安装，请先到插件页安装", i+1, name)
			}
			return "", fmt.Errorf("插件步骤 #%d：%v", i+1, err)
		}
		// 未指定版本时固定为解析到的当前激活版本
		if ver == "" {
			if res, rerr := mgr.ResolveForRun(name, ""); rerr == nil && res != nil {
				ver = res.Version
			}
		}
		nf := pluginStepForm{Plugin: name, Version: ver}
		if len(inputs) > 0 {
			if b, jerr := json.Marshal(inputs); jerr == nil {
				nf.ArgsJSON = string(b)
			}
		}
		out = append(out, nf)
	}
	a.detail.form.PluginSteps = out
	// 规范化后同步写入 a.detail.cfg，保证 configToForm 回填到扁平表单
	return formPluginStepsJSON(out), nil
}

// pluginStepStatus 步骤行状态：ok / missing / disabled / mismatch。
func pluginStepStatus(a *App, f pluginStepForm) (state, label string) {
	if strings.TrimSpace(f.Plugin) == "" {
		return "empty", "未选择插件"
	}
	inst := a.installedPlugin(strings.TrimSpace(f.Plugin))
	if inst == nil {
		return "missing", "未安装"
	}
	if !inst.Enabled {
		return "disabled", "已禁用"
	}
	if v := strings.TrimSpace(f.Version); v != "" && v != inst.Record.Version {
		return "mismatch", "版本不匹配"
	}
	return "ok", "可运行"
}

// detailPluginStepsCard 配置详情页的「插件步骤」卡片。
func (a *App) detailPluginStepsCard(c *ui.Context, p appPalette) {
	a.ensurePluginData()
	forms := a.detail.form.PluginSteps
	enabledOpts := []string{}
	for _, it := range a.pluginInstalled {
		if it.Enabled {
			enabledOpts = append(enabledOpts, it.Record.Name)
		}
	}

	card := p.card(ui.Column(c.Key("dc-plugin-steps"))).FillWidth().Padding(16, 18).Gap(10)
	card.Children(func() {
		ui.Row(c.Key("dc-plugin-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("dc-plugin-title"), "插件步骤").FontSize(13.5).Bold().TextColor(p.Text)
			if len(forms) > 0 {
				chip(c, "dc-plugin-count", fmt.Sprintf("%d", len(forms)), p.TextMuted, p.NeutralSoft, false)
			}
			ui.Text(c.Key("dc-plugin-hint"), "构建完成后按顺序执行；占用超时见设置项 plugin_timeout_mins").FontSize(11.5).TextColor(p.TextMuted).SingleLine()
		})

		if len(a.pluginInstalled) == 0 {
			ui.Row(c.Key("dc-plugin-none")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c.Key("dc-plugin-none-t"), "尚未安装任何插件。").FontSize(12.5).TextColor(p.TextSecondary)
				if appBtn(c, p, "dc-plugin-go", "前往插件页", btnOpts{kind: btnSecondary, small: true, icon: iconPackage}).Clicked() {
					a.navTab = 2
				}
			})
			return
		}

		drop := map[int]bool{}
		for i := range forms {
			f := &a.detail.form.PluginSteps[i]
			row := p.inset(ui.Column(c.Key(fmt.Sprintf("dc-plugin-row-%d", i)))).FillWidth().Padding(10, 12).Gap(8)
			row.Children(func() {
				// 第一行：序号 + 插件 + 版本 + 状态 + 安装/删除
				ui.Row(c.Key(fmt.Sprintf("dc-plugin-r1-%d", i))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c.Key(fmt.Sprintf("dc-plugin-idx-%d", i)), fmt.Sprintf("#%d", i+1)).FontSize(12).Font("monospace").TextColor(p.TextMuted).Width(26).Shrink(0)

					// 插件下拉
					plugOpts := make([]string, 0, len(a.pluginInstalled)+1)
					hasCur := false
					for _, it := range a.pluginInstalled {
						if it.Record.Name == f.Plugin {
							hasCur = true
						}
						plugOpts = append(plugOpts, it.Record.Name)
					}
					if f.Plugin != "" && !hasCur {
						plugOpts = append([]string{f.Plugin}, plugOpts...)
					}
					if f.Plugin == "" {
						plugOpts = append([]string{"请选择插件"}, plugOpts...)
					}
					sel := f.Plugin
					if sel == "" {
						sel = "请选择插件"
					}
					ui.Select(c.Key(fmt.Sprintf("dc-plugin-name-%d", i)), &sel, plugOpts).Width(190)
					if sel == "请选择插件" {
						sel = ""
					}
					if sel != f.Plugin {
						f.Plugin = sel
						f.Version = ""
						f.ArgsJSON = ""
					}

					// 版本下拉：跟随当前启用版本 + 该插件已安装版本
					follow := "跟随当前启用版本"
					verLabels := []string{follow}
					verVals := []string{""}
					if inst := a.installedPlugin(f.Plugin); inst != nil {
						seen := map[string]bool{}
						for _, v := range inst.Versions {
							if !seen[v] {
								seen[v] = true
								verLabels = append(verLabels, v)
								verVals = append(verVals, v)
							}
						}
					}
					if f.Version != "" {
						found := false
						for _, v := range verVals {
							if v == f.Version {
								found = true
							}
						}
						if !found {
							verLabels = append(verLabels, f.Version)
							verVals = append(verVals, f.Version)
						}
					}
					vsel := follow
					for j, v := range verVals {
						if v == f.Version {
							vsel = verLabels[j]
						}
					}
					ui.Select(c.Key(fmt.Sprintf("dc-plugin-ver-%d", i)), &vsel, verLabels).Width(180)
					for j, label := range verLabels {
						if label == vsel {
							f.Version = verVals[j]
						}
					}

					// 状态 chip
					state, label := pluginStepStatus(a, *f)
					switch state {
					case "ok":
						chip(c, fmt.Sprintf("dc-plugin-st-%d", i), label, p.SuccessText, p.SuccessSoft, true)
					case "missing":
						chip(c, fmt.Sprintf("dc-plugin-st-%d", i), label, p.DangerText, p.DangerSoft, true)
					case "disabled", "mismatch":
						chip(c, fmt.Sprintf("dc-plugin-st-%d", i), label, p.WarningText, p.WarningSoft, true)
					default:
						chip(c, fmt.Sprintf("dc-plugin-st-%d", i), label, p.TextMuted, p.NeutralSoft, false)
					}

					ui.Box(c.Key(fmt.Sprintf("dc-plugin-sp-%d", i))).Grow(1)

					if (state == "missing" || state == "mismatch") && f.Plugin != "" {
						if appBtn(c, p, fmt.Sprintf("dc-plugin-goto-%d", i), "安装", btnOpts{kind: btnPrimary, small: true, icon: iconDownload}).Clicked() {
							a.mu.Lock()
							a.pluginDetailName = f.Plugin
							a.pluginDetailVersion = f.Version
							a.pluginModal = "detail"
							a.mu.Unlock()
							a.navTab = 2
						}
					}
					if appBtn(c, p, fmt.Sprintf("dc-plugin-del-%d", i), "删除", btnOpts{kind: btnGhost, small: true, icon: iconTrash}).Clicked() {
						drop[i] = true
					}
				})

				// 第二行：参数 JSON
				ui.Row(c.Key(fmt.Sprintf("dc-plugin-r2-%d", i))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c.Key(fmt.Sprintf("dc-plugin-args-l-%d", i)), "参数").FontSize(12).TextColor(p.TextSecondary).Width(26).Shrink(0)
					ui.TextInput(c.Key(fmt.Sprintf("dc-plugin-args-%d", i)), &f.ArgsJSON).
						Placeholder(`{"key":"value"}（留空使用默认值）`).Grow(1).Padding(6, 10).Radius(8).FontSize(12.5).Font("monospace")
				})
			})
		}
		if len(drop) > 0 {
			kept := make([]pluginStepForm, 0, len(forms)-len(drop))
			for i, f := range forms {
				if !drop[i] {
					kept = append(kept, f)
				}
			}
			a.detail.form.PluginSteps = kept
		}

		// 添加按钮
		ui.Row(c.Key("dc-plugin-add-row")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			tip := ""
			if len(enabledOpts) == 0 {
				tip = "请先安装并启用插件"
			}
			if appBtn(c, p, "dc-plugin-add", "添加插件步骤", btnOpts{kind: btnSecondary, small: true, icon: iconPlus, disabled: len(enabledOpts) == 0, tip: tip}).Clicked() {
				// 默认第一个已启用插件；排序稳定按名称
				sort.Strings(enabledOpts)
				a.detail.form.PluginSteps = append(a.detail.form.PluginSteps, pluginStepForm{Plugin: enabledOpts[0]})
			}
			ui.Text(c.Key("dc-plugin-add-hint"), "参数按插件 inputs 定义填写；留空项使用默认值。").FontSize(11.5).TextColor(p.TextMuted).SingleLine()
		})
	})
}
