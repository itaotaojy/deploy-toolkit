// home.go 实现部署配置总览页：配置卡片/列表、筛选、快捷操作和进入详情页入口。
package ui

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// viewMode 部署配置页的展示方式。
type viewMode string

const (
	viewModeCard viewMode = "card" // 卡片（GridView，默认）
	viewModeList viewMode = "list" // 列表（List 单行）
)

// homeItem 一条配置 + 其最近一次运行状态（渲染用快照）。
type homeItem struct {
	cfg    model.DeployConfig
	runID  string
	status string // queued | running | success | fail | ""
}

// homePage 部署配置总览页：标题区 + 状态筛选条 + 卡片/列表展示。
func (a *App) homePage(c *ui.Context, t *ui.Theme) {
	p := paletteFor(t.Dark)

	a.mu.Lock()
	configs := append([]model.DeployConfig(nil), a.configs...)
	runs := append([]model.DeployRun(nil), a.runs...)
	filter := a.cfgFilter
	search := strings.ToLower(strings.TrimSpace(a.cfgSearch))
	a.mu.Unlock()

	// 统计各状态数量，并过滤出当前筛选条件下的配置
	counts := map[string]int{}
	all := make([]homeItem, 0, len(configs))
	for _, cfg := range configs {
		runID, st := a.configRunState(cfg.ID, runs, false)
		key := st
		if key == "" {
			key = "idle"
		}
		counts[key]++
		all = append(all, homeItem{cfg: cfg, runID: runID, status: st})
	}
	filtered := make([]homeItem, 0, len(all))
	for _, it := range all {
		key := it.status
		if key == "" {
			key = "idle"
		}
		if filter == "" || filter == key {
			if search != "" &&
				!strings.Contains(strings.ToLower(it.cfg.Name), search) &&
				!strings.Contains(strings.ToLower(it.cfg.ProjectDir), search) {
				continue
			}
			filtered = append(filtered, it)
		}
	}

	ui.Column(c.Key("home")).Grow(1).FillWidth().Gap(14).Children(func() {
		// ---------- 头部工具栏（单行）：标题 + 状态筛选胶囊 + 卡片/列表切换 ----------
		// 标题区与筛选条合并为同一行，减少顶部层级、给卡片区留出更多空间。
		ui.Row(c.Key("home-head")).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			pageTitle(c, p, "home-title", "部署", "")
			if len(configs) > 0 {
				ui.Box(c.Key("home-head-sep")).Width(1).Height(30).Background(p.Border)
				a.filterBar(c, p, counts, len(configs))
			}
			ui.Box(c.Key("home-head-spacer")).Grow(1)
			if len(configs) >= 8 {
				ui.TextInput(c.Key("cfg-search"), &a.cfgSearch).Placeholder("搜索配置…").Width(170).Padding(6, 10).Radius(8)
			}
			if appBtn(c, p, "home-manage-groups", "分组管理", btnOpts{kind: btnSecondary, icon: iconLayers, tip: "统一管理部署配置分组"}).Clicked() {
				a.openConfigGroups()
			}
			if appBtn(c, p, "home-new-config", "新建配置", btnOpts{kind: btnPrimary, icon: iconPlus, tip: "新建一条部署配置"}).Clicked() {
				a.openNewConfig()
			}
			popoverMenu(c, p, "configs", &a.homeMoreOpen, []menuDef{
				{label: "导入配置", icon: iconArrowUp, fn: func() { a.importData(transferConfigs) }},
				{label: "导出配置", icon: iconDownload, fn: func() { a.exportData(transferConfigs) }},
			}, "更多操作")
			a.viewSwitch(c, p)
		})

		// ---------- 空状态 ----------
		if len(configs) == 0 {
			ui.Column(c.Key("home-empty-wrap")).Grow(1).FillWidth().Gap(12).Children(func() {
				emptyState(c, p, "home-empty", iconPackage, "还没有部署配置", "新建配置开始第一次部署，或导入已有配置。")
				ui.Row(c.Key("home-empty-actions")).FillWidth().Justify(ui.Center).Gap(8).Children(func() {
					if appBtn(c, p, "home-empty-new", "新建配置", btnOpts{kind: btnPrimary, icon: iconPlus}).Clicked() {
						a.openNewConfig()
					}
					if appBtn(c, p, "home-empty-import", "导入配置", btnOpts{kind: btnSecondary, icon: iconArrowUp}).Clicked() {
						a.importData(transferConfigs)
					}
				})
			})
			return
		}

		if len(filtered) == 0 {
			emptyState(c, p, "home-filter-empty", iconPackage, "没有符合条件的配置", "点击上方「全部」查看所有部署配置。")
			return
		}

		groups := groupHomeItems(filtered)
		grouped := homeHasNamedGroups(groups)

		// ---------- 卡片模式（默认） ----------
		if a.scene == viewModeCard {
			if !grouped {
				// GridView：虚拟化网格，按可用宽度自动排列列数；minWidth=390 保证部署/重启/上传/打包/详情一行放得下。
				ui.GridView(c.Key("cfg-grid"), &a.cardGrid, len(filtered), 390, 172, func(i int) {
					it := filtered[i]
					a.configGridCard(c, p, it)
				}).Grow(1).FillWidth().Gap(14)
				return
			}
			winW, _ := c.Size()
			a.groupedConfigCards(c, p, groups, winW-48)
			return
		}

		// ---------- 列表模式 ----------
		a.cfgList.FollowEnd = false
		a.homeListToolbar(c, p, filtered)
		if grouped {
			a.groupedConfigList(c, p, groups)
			return
		}
		a.configListHeader(c, p)
		ui.List(c.Key("cfg-list"), &a.cfgList, len(filtered), func(i int) {
			it := filtered[i]
			// 外层包裹容器用于在虚拟列表项之间留出间距
			ui.Column(c.Key("cfg-wrap-"+it.cfg.ID)).FillWidth().Padding(0, 0, 6, 0).Children(func() {
				a.configListRow(c, p, it)
			})
		}).Grow(1).FillWidth()
	})
}

// groupedConfigCards 按分组分区渲染配置卡片：每组一个标题 + 卡片网格。
// 这里用普通 Wrap 布局而非嵌套 GridView，保证整页只有外层一个滚动容器：
// 滑动时不会出现「内层网格和外层页面一起滚动」的双层滚动错位感。
func (a *App) groupedConfigCards(c *ui.Context, p appPalette, groups []homeGroup, availW float32) {
	const minCardW, gap = float32(390), float32(14)
	// 预留滚动条占用的少量宽度，避免最后一列卡片被挤到下一行
	availW -= 10
	if availW < minCardW {
		availW = minCardW
	}
	cols := int((availW + gap) / (minCardW + gap))
	if cols < 1 {
		cols = 1
	}
	cardW := (availW - float32(cols-1)*gap) / float32(cols)
	if cardW < 260 {
		cardW = 260
	}
	ui.Scroll(c.Key("cfg-groups-scroll")).Grow(1).FillWidth().Children(func() {
		ui.Column(c.Key("cfg-groups")).FillWidth().Gap(12).Padding(0, 0, 10, 0).Children(func() {
			for gi, g := range groups {
				gi, g := gi, g
				ui.Row(c.Key("cfg-group-head-" + itoa(gi))).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c.Key("cfg-group-name-"+itoa(gi)), g.name).FontSize(13.5).FontWeight(600).TextColor(p.TextSecondary).SingleLine()
					ui.Text(c.Key("cfg-group-count-"+itoa(gi)), fmt.Sprintf("%d", len(g.items))).FontSize(11.5).TextColor(p.TextMuted)
				})
				items := g.items
				ui.Row(c.Key("cfg-grid-" + g.key)).FillWidth().Wrap().Gap(gap).AlignItems(ui.Start).Children(func() {
					for _, it := range items {
						a.configGridCardSized(c, p, it, cardW)
					}
				})
			}
		})
	})
}

// groupedConfigList 按分组分区渲染配置列表：每组标题下直接展示行（组内配置通常较少，不启用虚拟滚动）。
func (a *App) groupedConfigList(c *ui.Context, p appPalette, groups []homeGroup) {
	a.configListHeader(c, p)
	ui.Scroll(c.Key("cfg-groups-list-scroll")).Grow(1).FillWidth().Children(func() {
		ui.Column(c.Key("cfg-groups-list")).FillWidth().Gap(6).Padding(0, 0, 10, 0).Children(func() {
			for gi, g := range groups {
				gi, g := gi, g
				ui.Row(c.Key("cfg-group-head-"+itoa(gi))).FillWidth().AlignItems(ui.Center).Gap(8).Padding(4, 4).Children(func() {
					ui.Text(c.Key("cfg-group-name-"+itoa(gi)), g.name).FontSize(13).FontWeight(600).TextColor(p.TextSecondary).SingleLine()
					ui.Text(c.Key("cfg-group-count-"+itoa(gi)), fmt.Sprintf("%d", len(g.items))).FontSize(11.5).TextColor(p.TextMuted)
				})
				for _, it := range g.items {
					item := it
					a.configListRow(c, p, item)
				}
			}
		})
	})
}

// viewSwitch 卡片 / 列表切换：带图标的分段控件。
func (a *App) viewSwitch(c *ui.Context, p appPalette) {
	idx := 0
	if a.scene == viewModeList {
		idx = 1
	}
	seg := ui.SegmentedBase(c.Key("view-switch"), &idx, 2)
	seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Divider).Label("展示方式").Children(func() {
		items := []struct {
			label string
			icon  *ui.SVG
		}{{"卡片", iconGrid}, {"列表", iconList}}
		for i, it := range items {
			s := seg.Segment(i).Padding(4, 11).Radius(8).FocusRing(false).Gap(6).AlignItems(ui.Center)
			on := i == idx
			if on {
				s.Background(p.Control).TextColor(p.Text).Border(1, p.Border).Shadow(0, 1, 2, 0, p.Shadow)
			} else {
				s.TextColor(p.TextMuted)
				if s.Hovered() {
					s.TextColor(p.TextSecondary)
				}
			}
			s.Children(func() {
				ui.Icon(c, it.icon).FontSize(14)
				ui.Text(c, it.label).FontSize(12.5).SingleLine()
			})
		}
	})
	if idx == 1 {
		a.scene = viewModeList
	} else {
		a.scene = viewModeCard
	}
}

// filterBar 状态筛选条：全部 / 运行中 / 成功 / 失败 / 未运行，带数量，可点击筛选。
func (a *App) filterBar(c *ui.Context, p appPalette, counts map[string]int, total int) ui.Element {
	runL, runFg, _, _ := statusStyle(p, "running")
	queueL, queueFg, _, _ := statusStyle(p, "queued")
	okL, okFg, _, _ := statusStyle(p, "success")
	failL, failFg, _, _ := statusStyle(p, "fail")
	idleL, idleFg, _, _ := statusStyle(p, "")

	items := []struct {
		key, label string
		fg         ui.Color
		dot        bool
	}{
		{"", fmt.Sprintf("全部 %d", total), p.TextSecondary, false},
		{"queued", fmt.Sprintf("%s %d", queueL, counts["queued"]), queueFg, true},
		{"running", fmt.Sprintf("%s %d", runL, counts["running"]), runFg, true},
		{"success", fmt.Sprintf("%s %d", okL, counts["success"]), okFg, true},
		{"fail", fmt.Sprintf("%s %d", failL, counts["fail"]), failFg, true},
		{"idle", fmt.Sprintf("%s %d", idleL, counts["idle"]), idleFg, false},
	}

	return ui.Row(c.Key("cfg-filters")).AlignItems(ui.Center).Gap(6).Children(func() {
		for _, it := range items {
			it := it
			active := a.cfgFilter == it.key
			b := ui.ButtonBase(c.Key("filter-"+it.key)).Padding(5, 12).Radius(999).Gap(6).AlignItems(ui.Center).Border(1, ui.Transparent)
			if active {
				b.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft)
			} else {
				b.Background(p.Control).BorderColor(p.Border).TextColor(p.TextSecondary)
				if b.Pressed() {
					b.Background(p.ControlPressed)
				} else if b.Hovered() {
					b.Background(p.ControlHover).BorderColor(p.BorderStrong).TextColor(p.Text)
				}
			}
			if b.Clicked() {
				a.cfgFilter = it.key
			}
			b.Children(func() {
				if it.dot {
					ui.Box(c).Size(6, 6).Radius(3).Background(it.fg)
				}
				ui.Text(c, it.label).FontSize(12).FontWeight(600).SingleLine()
			})
		}
	})
}

// buildSummary 配置的构建摘要文案：「clean install · maven」。
func buildSummary(cfg model.DeployConfig) string {
	bt := cfg.BuildType
	if bt == "" {
		bt = "maven"
	}
	goal := cfg.BuildGoal
	if goal == "" {
		goal = "默认 goal"
	}
	return goal + " · " + bt
}

// detailLink 可点击的配置名称链接：点击后进入对应配置详情页。
func (a *App) detailLink(c *ui.Context, p appPalette, key, label string, fontSize float32, cfg model.DeployConfig) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Padding(0, 2).Border(0, ui.Transparent).Background(ui.Transparent).
		AlignItems(ui.Start).Justify(ui.Start).Grow(1).TextColor(p.Text).Tooltip("查看「" + label + "」详情")
	if b.Hovered() {
		b.TextColor(p.AccentTextSoft)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).Bold().SingleLine().TextAlign(ui.Start).Grow(1)
	})
	if b.Clicked() {
		a.openDetail(cfg)
	}
	return b
}

// configGridCard 卡片模式下的一张部署配置卡片。
// 层次：字母头像 + 名称/构建摘要 + 状态胶囊 → 项目目录（内嵌路径条）→ 操作区（主操作 / 次操作 / 详情）。
func (a *App) configGridCard(c *ui.Context, p appPalette, it homeItem) {
	a.configGridCardSized(c, p, it, 0)
}

// configGridCardSized 渲染单张配置卡片；width > 0 时使用固定宽度（分组 Wrap 布局），
// width == 0 时自适应铺满（未分组时的虚拟化 GridView）。
func (a *App) configGridCardSized(c *ui.Context, p appPalette, it homeItem, width float32) {
	cfg, status := it.cfg, it.status
	running := status == "running" || status == "queued"
	fg, bg := statusColors(p, status)

	card := p.cardInteractive(ui.Column(c.Key("gcard-" + cfg.ID))).Padding(16).Gap(0)
	if width > 0 {
		card.Width(width)
	} else {
		card.Grow(1).FillWidth()
	}
	card.Children(func() {
		// 顶部：头像 + 名称/摘要 + 状态胶囊
		ui.Row(c.Key("gcard-top-" + cfg.ID)).AlignItems(ui.Center).Gap(12).Children(func() {
			tileFg, tileBg := configTileColors(cfg, fg, bg)
			tile(c, p, "gcard-tile-"+cfg.ID, firstLetter(cfg.Name), nil, tileFg, tileBg)
			ui.Column(c.Key("gcard-titlecol-" + cfg.ID)).Grow(1).Gap(3).Children(func() {
				a.detailLink(c, p, "gcard-name-"+cfg.ID, cfg.Name, 15, cfg)
				sub := buildSummary(cfg)
				if g := strings.TrimSpace(cfg.Group); g != "" {
					sub = g + " · " + sub
				}
				ui.Text(c.Key("gcard-sub-"+cfg.ID), sub).FontSize(12).TextColor(p.TextMuted).SingleLine()
			})
			// 状态：圆点 + 文字（统一状态表达）
			statusIndicator(c, p, "gcard-badge-"+cfg.ID, status, "")
		})

		ui.Box(c.Key("gcard-gap1-" + cfg.ID)).Height(12)

		// 项目目录：内嵌路径条
		pathRow := p.inset(ui.Row(c.Key("gcard-path-"+cfg.ID))).FillWidth().Padding(6, 10).Gap(7).AlignItems(ui.Center)
		pathRow.Children(func() {
			ui.Icon(c, iconFolder).FontSize(13).TextColor(p.TextMuted)
			ui.Text(c.Key("gcard-dir-"+cfg.ID), cfg.ProjectDir).FontSize(12).Font("monospace").TextColor(p.TextSecondary).
				SingleLine().Grow(1).Tooltip(cfg.ProjectDir)
		})

		// 把操作区推到底部
		ui.Box(c.Key("gcard-spacer-" + cfg.ID)).Grow(1)

		// 操作区：部署（主） / 重启 / 上传 / 打包 …… 详情（次）
		ui.Row(c.Key("gcard-actions-" + cfg.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			dep := appBtn(c, p, "deploy-"+cfg.ID, "部署", btnOpts{kind: btnPrimary, icon: iconPlay, disabled: running, tip: "勾选目标主机后构建并发布"})
			if dep.Clicked() {
				a.openHomeTargetPicker(cfg, "deploy")
			}
			restart := appBtn(c, p, "restart-"+cfg.ID, "重启", btnOpts{kind: btnSecondary, icon: iconRestart, small: true, disabled: running, tip: "勾选目标主机，跳过构建与上传，直接执行远程重启"})
			if restart.Clicked() {
				a.openHomeTargetPicker(cfg, "restart")
			}
			upload := appBtn(c, p, "upload-"+cfg.ID, "上传", btnOpts{kind: btnSecondary, icon: iconArrowUp, small: true, disabled: running, tip: "勾选目标主机，只把已有产物上传到这些目标"})
			if upload.Clicked() {
				a.openHomeTargetPicker(cfg, "upload")
			}
			build := appBtn(c, p, "build-"+cfg.ID, "打包", btnOpts{kind: btnSecondary, icon: iconPackage, small: true, disabled: running, tip: "只执行构建阶段，不上传、不执行远程命令"})
			if build.Clicked() {
				a.send(&events.BuildOnlyCmd{ConfigID: cfg.ID})
			}
			ui.Box(c.Key("gcard-actions-sp-" + cfg.ID)).Grow(1)
			detail := appBtn(c, p, "detail-"+cfg.ID, "详情 →", btnOpts{kind: btnGhost, small: true})
			if detail.Clicked() {
				a.openDetail(cfg)
			}
		})
	})
}

// configListHeader 列表模式的表头：配置 / 状态 / 操作三列对齐，弱化层级。
func (a *App) configListHeader(c *ui.Context, p appPalette) {
	ui.Row(c.Key("cfg-list-head")).FillWidth().Padding(6, 16).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Box(c.Key("cfg-head-check")).Size(20, 20)
		ui.Box(c.Key("cfg-head-tile")).Size(36, 36)
		ui.Text(c.Key("cfg-head-name"), "配置").FontSize(11.5).FontWeight(600).TextColor(p.TextMuted).Grow(1)
		ui.Row(c.Key("cfg-head-status")).Width(88).Justify(ui.Center).Children(func() {
			ui.Text(c.Key("cfg-head-status-text"), "状态").FontSize(11.5).FontWeight(600).TextColor(p.TextMuted)
		})
		ui.Row(c.Key("cfg-head-actions")).Width(380).Justify(ui.End).Children(func() {
			ui.Text(c.Key("cfg-head-actions-text"), "操作").FontSize(11.5).FontWeight(600).TextColor(p.TextMuted)
		})
	})
}

// configListRow 列表模式下的一行部署配置。
func (a *App) configListRow(c *ui.Context, p appPalette, it homeItem) {
	cfg, status := it.cfg, it.status
	running := status == "running" || status == "queued"
	fg, bg := statusColors(p, status)

	row := p.cardInteractive(ui.Row(c.Key("cfg-"+cfg.ID))).Padding(12, 16).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
		if running {
			ui.Box(c.Key("cfg-check-sp-"+cfg.ID)).Size(20, 20)
		} else {
			checked := a.selectedCfgIDs[cfg.ID]
			ui.Checkbox(c.Key("cfg-check-"+cfg.ID), &checked, "")
			if checked {
				a.selectedCfgIDs[cfg.ID] = true
			} else {
				delete(a.selectedCfgIDs, cfg.ID)
			}
		}

		tileFg, tileBg := configTileColors(cfg, fg, bg)
		tile(c, p, "cfg-tile-"+cfg.ID, firstLetter(cfg.Name), nil, tileFg, tileBg)

		// 左侧信息区：名称 + 项目目录/构建摘要，主信息占满中间空间。
		ui.Column(c.Key("cfg-info-" + cfg.ID)).Grow(1).Gap(4).Children(func() {
			a.detailLink(c, p, "cfg-name-"+cfg.ID, cfg.Name, 14.5, cfg)
			ui.Row(c.Key("cfg-meta-" + cfg.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
				if g := strings.TrimSpace(cfg.Group); g != "" {
					ui.Row(c.Key("cfg-group-chip-"+cfg.ID)).Padding(2, 7).Radius(999).Background(p.Control).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c.Key("cfg-group-txt-"+cfg.ID), g).FontSize(11).TextColor(p.TextSecondary).SingleLine()
					})
				}
				ui.Icon(c, iconFolder).FontSize(12).TextColor(p.TextMuted)
				ui.Text(c.Key("cfg-dir-"+cfg.ID), cfg.ProjectDir).FontSize(12).Font("monospace").TextColor(p.TextMuted).SingleLine().Tooltip(cfg.ProjectDir)
				ui.Text(c.Key("cfg-dot-"+cfg.ID), "·").FontSize(12).TextColor(p.TextMuted)
				ui.Text(c.Key("cfg-goal-"+cfg.ID), buildSummary(cfg)).FontSize(12).TextColor(p.TextMuted).SingleLine()
			})
		})

		// 固定状态列，保证多行列表状态对齐。
		ui.Row(c.Key("cfg-status-" + cfg.ID)).Width(88).Justify(ui.Center).Children(func() {
			statusIndicator(c, p, "cfg-badge-"+cfg.ID, status, "")
		})

		// 固定操作区：主操作突出，次要操作弱化，详情作为右侧链接。
		ui.Row(c.Key("cfg-actions-" + cfg.ID)).Width(380).Justify(ui.End).Gap(6).AlignItems(ui.Center).Children(func() {
			dep := appBtn(c, p, "deploy-"+cfg.ID, "部署", btnOpts{kind: btnPrimary, icon: iconPlay, disabled: running, tip: "勾选目标主机后构建并发布"})
			if dep.Clicked() {
				a.openHomeTargetPicker(cfg, "deploy")
			}
			restart := appBtn(c, p, "restart-"+cfg.ID, "重启", btnOpts{kind: btnSecondary, icon: iconRestart, small: true, disabled: running, tip: "勾选目标主机，跳过构建与上传，直接执行远程重启"})
			if restart.Clicked() {
				a.openHomeTargetPicker(cfg, "restart")
			}
			upload := appBtn(c, p, "upload-"+cfg.ID, "上传", btnOpts{kind: btnSecondary, icon: iconArrowUp, small: true, disabled: running, tip: "勾选目标主机，只把已有产物上传到这些目标"})
			if upload.Clicked() {
				a.openHomeTargetPicker(cfg, "upload")
			}
			build := appBtn(c, p, "build-"+cfg.ID, "打包", btnOpts{kind: btnSecondary, icon: iconPackage, small: true, disabled: running, tip: "只执行构建阶段，不上传、不执行远程命令"})
			if build.Clicked() {
				a.send(&events.BuildOnlyCmd{ConfigID: cfg.ID})
			}
			ui.Box(c.Key("cfg-actions-sep-" + cfg.ID)).Width(1).Height(20).Background(p.Border)
			detail := appBtn(c, p, "detail-"+cfg.ID, "详情 →", btnOpts{kind: btnGhost})
			if detail.Clicked() {
				a.openDetail(cfg)
			}
		})
	})
}

// homeListToolbar 列表模式批量选择工具栏：仅在勾选了配置后出现（未勾选时不占位）。
func (a *App) homeListToolbar(c *ui.Context, p appPalette, filtered []homeItem) {
	if len(a.selectedCfgIDs) == 0 {
		return
	}
	selectable := make([]homeItem, 0, len(filtered))
	for _, it := range filtered {
		if it.status != "running" && it.status != "queued" {
			selectable = append(selectable, it)
		}
	}
	selectedCount := len(a.selectedCfgIDs)
	allSelected := len(selectable) > 0 && selectedCount == len(selectable)

	ui.Row(c.Key("cfg-bulk-bar")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		allBox := ui.Checkbox(c.Key("cfg-select-all"), &allSelected, "全选")
		if allBox.Changed() {
			if allSelected {
				for _, it := range selectable {
					a.selectedCfgIDs[it.cfg.ID] = true
				}
			} else {
				a.selectedCfgIDs = map[string]bool{}
			}
		}
		ui.Text(c.Key("cfg-selected-count"), fmt.Sprintf("已选 %d 项", len(a.selectedCfgIDs))).FontSize(12.5).TextColor(p.TextSecondary)
		ui.Box(c.Key("cfg-bulk-spacer")).Grow(1)
		if appBtn(c, p, "cfg-bulk-clear", "清空", btnOpts{kind: btnGhost, small: true, disabled: len(a.selectedCfgIDs) == 0}).Clicked() {
			a.selectedCfgIDs = map[string]bool{}
		}
		label := fmt.Sprintf("删除 %d 项", len(a.selectedCfgIDs))
		if appBtn(c, p, "cfg-bulk-delete", label, btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: len(a.selectedCfgIDs) == 0, tip: "删除勾选的部署配置"}).Clicked() {
			a.deleteSelectedConfigs()
		}
	})
}

// deleteSelectedConfigs 批量删除勾选的部署配置；正在运行的配置跳过不删。
func (a *App) deleteSelectedConfigs() {
	if a.writeBlocked() {
		return
	}
	if len(a.selectedCfgIDs) == 0 {
		return
	}
	deleted, failed := 0, 0
	for id := range a.selectedCfgIDs {
		a.logMu.Lock()
		running := a.activeRun[id] != ""
		a.logMu.Unlock()
		if running {
			failed++
			continue
		}
		if err := a.store.DeleteConfig(id); err != nil {
			slog.Error("批量删除配置失败", "id", id, "err", err)
			failed++
			continue
		}
		deleted++
	}
	a.selectedCfgIDs = map[string]bool{}
	a.post(a.reloadSnapshots)
	switch {
	case deleted == 0:
		a.toast("没有可删除的配置，运行中的任务已跳过", false)
	case failed > 0:
		a.toast(fmt.Sprintf("已删除 %d 项，%d 项未删除", deleted, failed), false)
	default:
		a.toast(fmt.Sprintf("已删除 %d 项配置", deleted), true)
	}
}

// configRunState 计算某配置最近的运行 ID 与状态。
// 返回值 status: "queued"（排队待执行）| "running" | "success" | "fail" | ""（从未运行）。
// 优先使用 activeRun（本进程正在运行/排队的任务，最准确），否则取 runs 中该配置的第一条。
func (a *App) configRunState(cfgID string, runs []model.DeployRun, _ bool) (runID, status string) {
	a.logMu.Lock()
	activeID := a.activeRun[cfgID]
	activeStatus := a.runStatus[activeID]
	a.logMu.Unlock()
	if activeID != "" {
		if activeStatus == "queued" {
			return activeID, "queued"
		}
		return activeID, "running"
	}
	for _, r := range runs {
		if r.ConfigID == cfgID {
			st := r.Status
			if st == "" {
				st = "fail"
			}
			return r.ID, st
		}
	}
	return "", ""
}

// statusBadge 在界面上渲染一个柔和状态胶囊（低饱和底色 + 高亮文字 + 状态圆点）。
// status: "running" | "success" | "fail" | ""；override 非空时直接作为显示文本。
func (a *App) statusBadge(c *ui.Context, key, status, override string) {
	p := paletteFor(c.Theme().Dark)
	statusIndicator(c, p, key, status, override)
}

// shortID 取 ID 前 8 位用于界面展示（完整 ID 太长）。
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// levelColor 按日志级别取颜色（Info 使用柔和正文色，避免大段白字刺眼）。
func levelColor(t *ui.Theme, level events.LogLevel) ui.Color {
	p := paletteFor(t.Dark)
	switch level {
	case events.LevelError:
		return p.DangerText
	case events.LevelWarn:
		return p.WarningText
	case events.LevelSuccess:
		return p.SuccessText
	default:
		return p.TextSecondary
	}
}

// 说明：主机连通性结果配色见 hosts.go 中的 hostResultColor。
