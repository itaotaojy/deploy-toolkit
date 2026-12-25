// detail_extra.go 配置页辅助：信息卡「更多」菜单（删除配置）、阶段进度条、新建配置 3 步向导。
package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// detailMoreMenu 信息卡右侧「更多」菜单：只放删除配置（危险项）。
func (a *App) detailMoreMenu(c *ui.Context, p appPalette, cfg model.DeployConfig) {
	popoverMenu(c, p, "detail", &a.detailMoreOpen, []menuDef{
		{label: "删除配置", icon: iconTrash, danger: true, fn: func() {
			a.delCfgConfirm = true
		}},
	}, "更多操作")
}

// delConfigModal 删除配置确认弹窗。
func (a *App) delConfigModal(c *ui.Context, p appPalette) {
	if !a.delCfgConfirm {
		return
	}
	cfg := a.detail.cfg
	m := ui.Modal(c, &a.delCfgConfirm, func() {
		panel := p.card(ui.Column(c.Key("delcfg-modal"))).Width(440).Padding(22, 24).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Text(c.Key("delcfg-title"), "删除配置").FontSize(16).Bold().TextColor(p.Text)
			ui.Text(c.Key("delcfg-body"), fmt.Sprintf("确定删除配置「%s」吗？该配置的产物目标、日志源与通知规则将一并删除，且不可恢复。", cfg.Name)).
				FontSize(12.5).TextColor(p.TextSecondary).MaxLines(3)
			ui.Row(c.Key("delcfg-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c.Key("delcfg-sp")).Grow(1)
				if appBtn(c, p, "delcfg-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
					a.delCfgConfirm = false
				}
				if appBtn(c, p, "delcfg-confirm", "删除", btnOpts{kind: btnDanger, icon: iconTrash}).Clicked() {
					a.deleteDetailConfig()
				}
			})
		})
	})
	if m.Dismissed() {
		a.delCfgConfirm = false
	}
}

// deleteDetailConfig 删除当前详情页配置（运行中的配置不允许删除）。
func (a *App) deleteDetailConfig() {
	if a.writeBlocked() {
		return
	}
	cfgID := a.detail.cfg.ID
	a.logMu.Lock()
	running := a.activeRun[cfgID] != ""
	a.logMu.Unlock()
	if running {
		a.delCfgConfirm = false
		a.toast("该配置正在运行，请先停止任务再删除", false)
		return
	}
	if err := a.store.DeleteConfig(cfgID); err != nil {
		a.delCfgConfirm = false
		a.toast("删除配置失败: "+err.Error(), false)
		return
	}
	a.delCfgConfirm = false
	a.closeDetail()
	a.reloadSnapshots()
	a.toast("配置已删除", true)
}

// ---------- 运行页签：阶段进度条 ----------

// detailStageBar 「运行」页签顶部的阶段进度条：构建 → 上传 → 执行。
// 没有运行记录时不渲染（由页面空状态提示）。
func (a *App) detailStageBar(c *ui.Context, p appPalette) {
	runID := a.detail.runID
	if runID == "" || !a.runOwnedByCurrentConfig(runID) {
		return
	}
	stages := []struct{ key, label string }{{"BUILD", "构建"}, {"UPLOAD", "上传"}, {"EXEC", "执行"}}
	a.logMu.Lock()
	rec := a.runStages[runID]
	recCopy := make(map[string]int, len(rec))
	for k, v := range rec {
		recCopy[k] = v
	}
	a.logMu.Unlock()
	status := a.detailRunStatus(a.detail.cfg.ID, runID)

	row := p.card(ui.Row(c.Key("run-stage-bar"))).FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c.Key("run-stage-title"), "阶段").FontSize(12).TextColor(p.TextMuted).Shrink(0)
		for i, st := range stages {
			st := st
			if i > 0 {
				ui.Text(c.Key("run-stage-arrow-"+st.key), "→").FontSize(12).TextColor(p.TextMuted).Shrink(0)
			}
			state := 3 // 未开始
			if v, ok := recCopy[st.key]; ok {
				state = v
			} else if recCopy["HEALTH"] >= 0 && hasStage(recCopy, "HEALTH") && i == 2 {
				state = recCopy["HEALTH"]
			}
			dotColor := p.BorderStrong
			label := st.label
			textColor := p.TextMuted
			switch state {
			case 0:
				dotColor, label, textColor = p.Accent, st.label+" 进行中", p.AccentTextSoft
			case 1:
				dotColor, label, textColor = p.SuccessText, st.label+" ✓", p.TextSecondary
			case 2:
				dotColor, label, textColor = p.DangerText, st.label+" ✗", p.DangerText
			}
			if len(recCopy) == 0 && status == "success" {
				dotColor, label, textColor = p.SuccessText, st.label+" ✓", p.TextSecondary
			}
			cell := ui.Row(c.Key("run-stage-" + st.key)).AlignItems(ui.Center).Gap(5).Shrink(0)
			cell.Children(func() {
				ui.Box(c.Key("run-stage-dot-"+st.key)).Size(6, 6).Radius(3).Background(dotColor)
				ui.Text(c.Key("run-stage-txt-"+st.key), label).FontSize(12).TextColor(textColor).SingleLine()
			})
		}
		ui.Box(c.Key("run-stage-sp")).Grow(1)
		if status == "running" {
			ui.Text(c.Key("run-stage-live"), "运行中").FontSize(12).TextColor(p.AccentTextSoft)
		} else if status == "queued" {
			ui.Text(c.Key("run-stage-live"), "待执行").FontSize(12).TextColor(p.WarningText)
		}
	})
}

func hasStage(m map[string]int, key string) bool {
	_, ok := m[key]
	return ok
}

// ---------- 新建配置 3 步向导 ----------

type newConfigWizardState struct {
	open        bool
	step        int // 0 选择项目 / 1 添加主机 / 2 确认
	dir         string
	name        string
	remoteDir   string
	startCmd    string
	hostSel     map[string]bool
	detType     string
	detLabel    string
	detGoal     string
	detArtifact string
	detDir      string
	detNote     string
	err         string
}

// openNewConfig 打开新建配置 3 步向导（选择项目 → 添加主机 → 确认创建）。
func (a *App) openNewConfig() {
	a.wizard = newConfigWizardState{open: true, hostSel: map[string]bool{}}
}

// wizardPickDir 打开文件夹选择器并自动识别技术栈。
func (a *App) wizardPickDir() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "选择项目文件夹",
		DefaultPath: strings.TrimSpace(a.wizard.dir),
		ButtonLabel: "选择项目",
		Directory:   true,
	})
	if err != nil {
		a.wizard.err = "选择目录失败: " + err.Error()
		return
	}
	if len(paths) == 0 {
		return
	}
	a.wizardDirChanged(paths[0])
}

// wizardDirChanged 更新向导目录并执行技术栈识别。
func (a *App) wizardDirChanged(dir string) {
	w := &a.wizard
	w.dir = strings.TrimSpace(dir)
	w.err = ""
	w.detType, w.detLabel, w.detGoal, w.detArtifact, w.detDir, w.detNote = "", "", "", "", "", ""
	if w.dir == "" {
		return
	}
	if strings.TrimSpace(w.name) == "" {
		w.name = filepath.Base(w.dir)
	}
	results := build.Detect(w.dir)
	if len(results) == 0 {
		w.detType = "maven"
		w.detLabel = "未识别到常见构建工具，将按 Maven 处理"
		return
	}
	d := results[0]
	w.detType = d.Type
	w.detLabel = fmt.Sprintf("已识别为 %s 项目（%s）", d.Label, d.Marker)
	w.detGoal = d.Goal
	w.detArtifact = d.Artifact
	w.detDir = d.Dir
	w.detNote = d.Hint
}

// wizardCreate 按向导内容创建配置；deploy=true 时创建后立即触发一次部署。
func (a *App) wizardCreate(deploy bool) {
	if a.writeBlocked() {
		return
	}
	w := &a.wizard
	dir := strings.TrimSpace(w.dir)
	if dir == "" {
		w.err = "请先选择项目文件夹"
		w.step = 0
		return
	}
	name := strings.TrimSpace(w.name)
	if name == "" {
		name = filepath.Base(dir)
	}
	cfg := model.DeployConfig{
		ID:          uuid.NewString(),
		Name:        name,
		ProjectDir:  dir,
		BuildType:   normalizeBuildType(w.detType),
		BuildGoal:   strings.TrimSpace(w.detGoal),
		MaxParallel: 1,
		CreatedAt:   model.Now(),
		UpdatedAt:   model.Now(),
	}
	if err := a.store.UpsertConfig(&cfg); err != nil {
		w.err = "保存配置失败: " + err.Error()
		return
	}
	var targets []model.HostTarget
	hosts := a.snapshotHosts()
	for _, h := range hosts {
		if w.hostSel[h.ID] {
			targets = append(targets, model.HostTarget{Host: model.Host{ID: h.ID}, RemoteDir: strings.TrimSpace(w.remoteDir)})
		}
	}
	entry := model.ArtifactEntry{
		ID:       uuid.NewString(),
		Artifact: strings.TrimSpace(w.detArtifact),
		AfterCmd: strings.TrimSpace(w.startCmd),
		Enabled:  true,
		Targets:  targets,
	}
	if err := a.store.SaveArtifactEntries(cfg.ID, []model.ArtifactEntry{entry}); err != nil {
		w.err = "保存部署目标失败: " + err.Error()
		return
	}
	a.wizard = newConfigWizardState{}
	a.reloadSnapshots()
	a.openDetail(cfg)
	if deploy {
		a.detail.tab = 0
		a.send(&events.StartDeployCmd{ConfigID: cfg.ID})
		a.toast("已创建并开始部署", true)
	} else {
		a.detail.tab = 1
		a.toast("配置已创建", true)
	}
}

// newConfigWizardModal 新建配置 3 步向导弹窗。
func (a *App) newConfigWizardModal(c *ui.Context, p appPalette) {
	w := &a.wizard
	if !w.open {
		return
	}
	m := ui.Modal(c, &w.open, func() {
		panel := p.card(ui.Column(c.Key("wiz-modal"))).Width(580).Padding(22, 24).Gap(14).Radius(16).
			Background(p.Surface).Border(1, p.Border).Shadow(0, 18, 48, 0, p.Shadow)
		panel.Children(func() {
			ui.Row(c.Key("wiz-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c.Key("wiz-title"), "新建配置").FontSize(16.5).Bold().TextColor(p.Text)
				ui.Box(c.Key("wiz-head-sp")).Grow(1)
				steps := []string{"选择项目", "添加主机", "确认"}
				for i, label := range steps {
					on := w.step == i
					col := p.TextMuted
					if on {
						col = p.AccentTextSoft
					}
					ui.Text(c.Key("wiz-step-"+fmt.Sprint(i)), fmt.Sprintf("%d. %s", i+1, label)).FontSize(12).TextColor(col)
				}
			})

			switch w.step {
			case 0:
				ui.Column(c.Key("wiz-step0")).FillWidth().Gap(10).Children(func() {
					ui.Row(c.Key("wiz-dir-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.TextInput(c.Key("wiz-dir"), &w.dir).Placeholder("选择或填写项目目录，例如 D:\\code\\my-app").Grow(1)
						if appBtn(c, p, "wiz-dir-pick", "选择文件夹…", btnOpts{kind: btnSecondary, small: true, icon: iconFolder}).Clicked() {
							a.wizardPickDir()
						}
						if appBtn(c, p, "wiz-dir-detect", "识别", btnOpts{kind: btnGhost, small: true, tip: "按当前目录重新识别技术栈"}).Clicked() {
							a.wizardDirChanged(w.dir)
						}
					})
					if w.detType != "" {
						ui.Text(c.Key("wiz-detect"), w.detLabel).FontSize(12.5).TextColor(p.SuccessText)
					}
					if w.detGoal != "" {
						ui.Text(c.Key("wiz-detect-goal"), "构建目标："+w.detGoal).FontSize(12).TextColor(p.TextMuted)
					}
				})
			case 1:
				ui.Column(c.Key("wiz-step1")).FillWidth().Gap(10).Children(func() {
					hosts := a.snapshotHosts()
					if w.hostSel == nil {
						w.hostSel = map[string]bool{}
					}
					ui.Scroll(c.Key("wiz-hosts-scroll")).FillWidth().Height(170).Children(func() {
						ui.Column(c.Key("wiz-hosts")).FillWidth().Gap(6).Children(func() {
							if len(hosts) == 0 {
								ui.Text(c.Key("wiz-no-host"), "还没有主机，可先跳过，创建后到主机页添加。").FontSize(12).TextColor(p.TextMuted)
							}
							for _, h := range hosts {
								h := h
								sel := a.wizard.hostSel[h.ID]
								row := p.inset(ui.Row(c.Key("wiz-host-"+h.ID))).FillWidth().Padding(6, 10).AlignItems(ui.Center).Gap(8)
								row.Children(func() {
									cb := ui.Checkbox(c.Key("wiz-host-cb-"+h.ID), &sel, "").Tooltip("加入该配置的目标主机")
									if cb.Changed() {
										if a.wizard.hostSel == nil {
											a.wizard.hostSel = map[string]bool{}
										}
										a.wizard.hostSel[h.ID] = sel
									}
									ui.Text(c.Key("wiz-host-name-"+h.ID), hostDisplayName(h)).FontSize(13).TextColor(p.Text).SingleLine()
									ui.Text(c.Key("wiz-host-addr-"+h.ID), h.Host).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
								})
							}
						})
					})
					ui.Row(c.Key("wiz-remote-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("wiz-remote-l"), "远程目录").Width(70).FontSize(12.5).TextColor(p.TextSecondary)
						ui.TextInput(c.Key("wiz-remote-dir"), &w.remoteDir).Placeholder("例如 /opt/app（所有已选主机共用，可稍后逐台修改）").Grow(1)
					})
					ui.Row(c.Key("wiz-cmd-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("wiz-cmd-l"), "启动命令").Width(70).FontSize(12.5).TextColor(p.TextSecondary)
						ui.TextInput(c.Key("wiz-cmd"), &w.startCmd).Placeholder("可选，上传后在目标主机执行，例如 systemctl restart app").Grow(1)
					})
				})
			case 2:
				ui.Column(c.Key("wiz-step2")).FillWidth().Gap(8).Children(func() {
					ui.Row(c.Key("wiz-name-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c.Key("wiz-name-l"), "配置名称").Width(70).FontSize(12.5).TextColor(p.TextSecondary)
						ui.TextInput(c.Key("wiz-name"), &w.name).Grow(1)
					})
					selected := 0
					for _, v := range a.wizard.hostSel {
						if v {
							selected++
						}
					}
					goal := w.detGoal
					if goal == "" {
						goal = "默认"
					}
					summary := fmt.Sprintf("%s · %s · %d 台主机", buildTypeLabels[buildTypeIndex(normalizeBuildType(w.detType))], goal, selected)
					ui.Text(c.Key("wiz-summary"), summary).FontSize(12.5).TextColor(p.TextSecondary)
					ui.Text(c.Key("wiz-summary-dir"), w.dir).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine().Tooltip(w.dir)
				})
			}

			if w.err != "" {
				ui.Text(c.Key("wiz-err"), w.err).FontSize(12).TextColor(p.DangerText)
			}

			ui.Row(c.Key("wiz-actions")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				if appBtn(c, p, "wiz-cancel", "取消", btnOpts{kind: btnGhost}).Clicked() {
					a.wizard = newConfigWizardState{}
				}
				ui.Box(c.Key("wiz-sp")).Grow(1)
				if w.step > 0 {
					if appBtn(c, p, "wiz-prev", "上一步", btnOpts{kind: btnSecondary}).Clicked() {
						w.step--
						w.err = ""
					}
				}
				switch w.step {
				case 0:
					if appBtn(c, p, "wiz-next", "下一步", btnOpts{kind: btnPrimary}).Clicked() {
						if strings.TrimSpace(w.dir) == "" {
							w.err = "请先选择项目文件夹"
						} else {
							if w.detType == "" {
								a.wizardDirChanged(w.dir)
							}
							w.step = 1
							w.err = ""
						}
					}
				case 1:
					if appBtn(c, p, "wiz-next", "下一步", btnOpts{kind: btnPrimary}).Clicked() {
						w.step = 2
						w.err = ""
					}
				default:
					if appBtn(c, p, "wiz-only-create", "仅创建", btnOpts{kind: btnSecondary}).Clicked() {
						a.wizardCreate(false)
					}
					if appBtn(c, p, "wiz-create-deploy", "创建并部署", btnOpts{kind: btnPrimary, icon: iconPlay}).Clicked() {
						a.wizardCreate(true)
					}
				}
			})
		})
	})
	if m.Dismissed() {
		a.wizard = newConfigWizardState{}
	}
}
