// plugins_page.go 插件页（navTab=2）：已安装插件列表 + 插件市场卡片 + 工具条。
package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/updater"
)

// pluginManager 构造插件管理器（与后端使用相同数据目录、存储与索引源设置）。
func (a *App) pluginManager() *plugin.Manager {
	dataDir := "."
	if a.be != nil && a.be.Deps != nil && a.be.Deps.DataDir != "" {
		dataDir = a.be.Deps.DataDir
	}
	reg := ""
	if a.store != nil {
		if v, err := a.store.GetSetting("plugin_registry"); err == nil {
			reg = strings.TrimSpace(v)
		}
	}
	m := plugin.NewManager(plugin.Options{DataDir: dataDir, ToolkitVersion: updater.Version, Registry: reg, OfficialKeys: plugin.DefaultOfficialKeys()})
	if a.store != nil {
		m.SetStore(a.store)
	}
	return m
}

// ensurePluginData 首次进入插件页/详情页时加载已安装列表与本地索引缓存（不联网）。
func (a *App) ensurePluginData() {
	mgr := a.pluginManager()
	if !a.pluginInstalledLoaded {
		list, err := mgr.Installed()
		a.pluginInstalled = list
		if err != nil {
			a.pluginInstalledErr = err.Error()
		} else {
			a.pluginInstalledErr = ""
		}
		a.pluginInstalledLoaded = true
	}
	if !a.pluginIndexLoaded {
		idx, fa := mgr.CachedIndex()
		a.pluginIndex = idx
		a.pluginIndexFetchedAt = fa
		a.pluginIndexLoaded = true
	}
}

// installedPlugin 查找已安装聚合记录（不存在返回 nil）。
func (a *App) installedPlugin(name string) *plugin.InstalledPlugin {
	for i := range a.pluginInstalled {
		if a.pluginInstalled[i].Record.Name == name {
			return &a.pluginInstalled[i]
		}
	}
	return nil
}

// pluginTierColors tier → 前景 / 底色。
func pluginTierColors(p appPalette, tier string) (fg, bg ui.Color) {
	switch tier {
	case plugin.TierOfficial:
		return p.AccentTextSoft, p.AccentSoft
	case plugin.TierVerified:
		return p.SuccessText, p.SuccessSoft
	default:
		return p.TextSecondary, p.NeutralSoft
	}
}

// pluginsPage 插件页主视图。
func (a *App) pluginsPage(c *ui.Context, t *ui.Theme) {
	a.ensurePluginData()
	p := paletteFor(t.Dark)

	ui.Scroll(c.Key("plugins-scroll")).Grow(1).FillWidth().Children(func() {
		ui.Column(c.Key("plugins-col")).FillWidth().Gap(14).Padding(0, 2, 12, 0).Children(func() {
			pageTitle(c, p, "plugins-title", "插件", "为部署流水线安装额外能力：构建、通知、测试等插件")
			a.pluginsToolbar(c, p)
			if a.pluginInstalledErr != "" {
				ui.Text(c.Key("plg-inst-err"), "读取已安装插件失败："+a.pluginInstalledErr).FontSize(12).TextColor(p.DangerText)
			}
			a.pluginsInstalledSection(c, p)
			a.pluginsMarketSection(c, p)
		})
	})
}

// pluginsToolbar 工具条：搜索、tier 筛选、刷新索引、安装本地包。
func (a *App) pluginsToolbar(c *ui.Context, p appPalette) {
	bar := p.card(ui.Row(c.Key("plg-toolbar"))).FillWidth().Padding(12, 14).Gap(10).AlignItems(ui.Center)
	bar.Children(func() {
		ui.TextInput(c.Key("plg-search"), &a.pluginQuery).Placeholder("搜索插件名称、ID 或关键词").Grow(1).Padding(7, 10).Radius(8)

		vals := []string{"", plugin.TierOfficial, plugin.TierVerified, plugin.TierCommunity}
		labels := []string{"全部", "官方", "已验证", "社区"}
		tIdx := 0
		for i, v := range vals {
			if v == a.pluginTier {
				tIdx = i
			}
		}
		seg := ui.SegmentedBase(c.Key("plg-tier"), &tIdx, len(vals))
		seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("插件来源筛选").Shrink(0)
		seg.Track.Children(func() {
			for i, label := range labels {
				s := seg.Segment(i).Padding(5, 11).Radius(8).FocusRing(false)
				if i == tIdx {
					s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border)
				} else {
					s.TextColor(p.TextMuted)
				}
				s.Children(func() { ui.Text(c, label).FontSize(12.5).SingleLine() })
			}
		})
		if tIdx >= 0 && tIdx < len(vals) && vals[tIdx] != a.pluginTier {
			a.pluginTier = vals[tIdx]
		}

		refreshLabel := "刷新索引"
		if a.pluginIndexLoading {
			refreshLabel = "刷新中…"
		}
		if appBtn(c, p, "plg-refresh", refreshLabel, btnOpts{kind: btnSecondary, icon: iconRefresh, small: true, disabled: a.pluginIndexLoading, tip: "联网拉取插件索引并更新本地缓存"}).Clicked() {
			a.mu.Lock()
			a.pluginIndexLoading = true
			a.mu.Unlock()
			a.send(&events.PluginRefreshIndexCmd{Force: true})
		}
		if appBtn(c, p, "plg-install-local", "安装本地包", btnOpts{kind: btnSecondary, icon: iconFolder, small: true, tip: "选择本地 .tar.gz 插件包进行安装"}).Clicked() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      a.win,
				Title:       "选择本地插件包",
				ButtonLabel: "选择插件包",
				Filters:     []mygo.FileFilter{{Name: "插件包 (*.tar.gz, *.tgz)", Extensions: []string{"tar.gz", "tgz"}}},
			})
			if err != nil {
				a.toast("选择插件包失败："+err.Error(), false)
			} else if len(paths) > 0 {
				a.pluginRequestPlan("", "", paths[0], false)
			}
		}
	})
}

// pluginsInstalledSection 已安装插件区（无已安装时整块隐藏）。
func (a *App) pluginsInstalledSection(c *ui.Context, p appPalette) {
	list := a.pluginInstalled
	if len(list) == 0 {
		return
	}
	card := p.card(ui.Column(c.Key("plg-installed"))).FillWidth().Padding(16, 18).Gap(10)
	card.Children(func() {
		ui.Row(c.Key("plg-installed-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("plg-installed-t"), "已安装").FontSize(13.5).Bold().TextColor(p.Text)
			chip(c, "plg-installed-n", fmt.Sprintf("%d", len(list)), p.TextMuted, p.NeutralSoft, false)
		})
		box := p.inset(ui.Column(c.Key("plg-installed-list"))).FillWidth().Gap(0).Padding(4, 6)
		box.Children(func() {
			for i, it := range list {
				if i > 0 {
					ui.Box(c.Key(fmt.Sprintf("plg-inst-sep-%d", i))).FillWidth().Height(1).Background(p.Divider)
				}
				a.pluginInstalledRow(c, p, it)
			}
		})
	})
}

func (a *App) pluginInstalledRow(c *ui.Context, p appPalette, it plugin.InstalledPlugin) {
	rec := it.Record
	name := rec.Name
	busy := a.pluginBusy != ""

	tfg, tbg := pluginTierColors(p, rec.Tier)
	row := ui.Row(c.Key("plg-inst-"+name)).FillWidth().Padding(10, 12).AlignItems(ui.Center).Gap(12)
	row.Children(func() {
		tile(c, p, "plg-inst-ico-"+name, firstLetter(name), nil, p.AccentTextSoft, p.AccentSoft)

		info := ui.Column(c.Key("plg-inst-info-" + name)).Grow(1).Gap(3)
		info.Children(func() {
			ui.Row(c.Key("plg-inst-line1-" + name)).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c.Key("plg-inst-name-"+name), name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				chip(c, "plg-inst-ver-"+name, fmt.Sprintf("%s@%s", name, rec.Version), p.TextMuted, p.NeutralSoft, false)
				chip(c, "plg-inst-tier-"+name, plugin.TierText(rec.Tier), tfg, tbg, false)
				chip(c, "plg-inst-kind-"+name, plugin.KindText(rec.Kind), p.TextSecondary, p.NeutralSoft, false)
				if !it.Enabled {
					chip(c, "plg-inst-off-"+name, "已禁用", p.DangerText, p.DangerSoft, false)
				}
				if it.Revoked {
					chip(c, "plg-inst-revoked-"+name, "已撤销", p.DangerText, p.DangerSoft, false)
				}
				if it.UpgradeTo != "" {
					chip(c, "plg-inst-upg-"+name, "可升级 "+it.UpgradeTo, p.WarningText, p.WarningSoft, true)
				}
			})
			lastUsed := rec.LastUsedAt
			if lastUsed == "" {
				lastUsed = "未使用"
			}
			sub := fmt.Sprintf("%s · 来源 %s · 最近使用 %s", rec.Description, rec.Source, lastUsed)
			ui.Text(c.Key("plg-inst-desc-"+name), sub).FontSize(11.5).TextColor(p.TextMuted).SingleLine().Tooltip(sub)
		})

		// 启用/禁用开关
		en := it.Enabled
		ui.Switch(c.Key("plg-en-"+name), &en)
		if en != it.Enabled && !busy {
			if !a.writeBlocked() {
				a.mu.Lock()
				a.pluginBusy = "enable:" + name
				a.mu.Unlock()
				a.send(&events.PluginSetEnabledCmd{Name: name, Enabled: en})
			}
		}

		if appBtn(c, p, "plg-detail-"+name, "详情", btnOpts{kind: btnGhost, small: true}).Clicked() {
			a.mu.Lock()
			a.pluginDetailName = name
			a.pluginDetailVersion = rec.Version
			a.pluginModal = "detail"
			a.mu.Unlock()
		}
		if it.UpgradeTo != "" {
			label := "升级"
			if a.pluginBusy == "upgrade:"+name {
				label = "升级中…"
			}
			if appBtn(c, p, "plg-upgrade-"+name, label, btnOpts{kind: btnPrimary, small: true, icon: iconArrowUp, disabled: busy}).Clicked() {
				if !a.writeBlocked() {
					a.mu.Lock()
					a.pluginBusy = "upgrade:" + name
					a.mu.Unlock()
					a.send(&events.PluginUpgradeCmd{Name: name})
				}
			}
		}
		rmLabel := "卸载"
		if a.pluginBusy == "remove:"+name {
			rmLabel = "卸载中…"
		}
		if appBtn(c, p, "plg-remove-"+name, rmLabel, btnOpts{kind: btnDanger, small: true, icon: iconTrash, disabled: busy}).Clicked() {
			if !a.writeBlocked() {
				a.mu.Lock()
				a.pluginBusy = "remove:" + name
				a.mu.Unlock()
				a.send(&events.PluginRemoveCmd{Name: name, Force: false})
			}
		}
	})
}

// pluginsMarketSection 插件市场区：索引提示、空状态、卡片网格。
func (a *App) pluginsMarketSection(c *ui.Context, p appPalette) {
	idx := a.pluginIndex

	// 刷新失败但有缓存：提示条
	if a.pluginIndexErr != "" && idx != nil {
		row := ui.Row(c.Key("plg-stale-bar")).FillWidth().Padding(8, 12).Radius(8).Gap(8).AlignItems(ui.Center).Background(p.WarningSoft).Border(1, p.WarningText)
		row.Children(func() {
			ui.Icon(c, iconInfo).FontSize(14).TextColor(p.WarningText).Shrink(0)
			msg := fmt.Sprintf("索引刷新失败：%s（当前显示 %s 的缓存）", a.pluginIndexErr, a.pluginIndexFetchedAt)
			ui.Text(c.Key("plg-stale-text"), msg).FontSize(12.5).TextColor(p.WarningText).SingleLine().Tooltip(msg)
		})
	}

	if idx == nil {
		if a.pluginIndexLoading {
			ui.Text(c.Key("plg-index-loading"), "正在刷新插件索引…").FontSize(12.5).TextColor(p.TextMuted)
			return
		}
		emptyState(c, p, "plg-empty", iconWifi, "插件市场暂不可用", "无法获取插件索引，请检查网络后重试；已安装的插件不受影响")
		row := ui.Row(c.Key("plg-empty-actions")).FillWidth().Justify(ui.Center)
		row.Children(func() {
			if appBtn(c, p, "plg-empty-retry", "重试刷新索引", btnOpts{kind: btnPrimary, small: true, icon: iconRefresh, disabled: a.pluginIndexLoading}).Clicked() {
				a.mu.Lock()
				a.pluginIndexLoading = true
				a.mu.Unlock()
				a.send(&events.PluginRefreshIndexCmd{Force: true})
			}
		})
		return
	}

	q := strings.ToLower(strings.TrimSpace(a.pluginQuery))
	tier := a.pluginTier
	var list []*plugin.IndexPlugin
	for i := range idx.Plugins {
		ip := &idx.Plugins[i]
		if tier != "" && ip.Tier != tier {
			continue
		}
		if q != "" {
			hay := strings.ToLower(ip.Name + " " + ip.DisplayDescription() + " " + ip.DisplayAuthor())
			if !strings.Contains(hay, q) {
				continue
			}
		}
		list = append(list, ip)
	}

	// 标题行 + 最近刷新
	head := ui.Row(c.Key("plg-market-head")).FillWidth().AlignItems(ui.Center).Gap(8)
	head.Children(func() {
		ui.Text(c.Key("plg-market-t"), "插件市场").FontSize(13.5).Bold().TextColor(p.Text)
		chip(c, "plg-market-n", fmt.Sprintf("%d", len(list)), p.TextMuted, p.NeutralSoft, false)
		ui.Box(c.Key("plg-market-sp")).Grow(1)
		if a.pluginIndexFetchedAt != "" {
			ui.Text(c.Key("plg-market-fa"), "最近刷新 "+a.pluginIndexFetchedAt).FontSize(11.5).TextColor(p.TextMuted)
		}
	})

	if len(list) == 0 {
		title, desc := "暂无可用插件", "索引中还没有插件。"
		if q != "" || tier != "" {
			title, desc = "没有匹配的插件", "换个关键词或清空筛选条件"
		}
		emptyState(c, p, "plg-search-empty", iconGrid, title, desc)
		if q != "" || tier != "" {
			row := ui.Row(c.Key("plg-search-empty-actions")).FillWidth().Justify(ui.Center)
			row.Children(func() {
				if appBtn(c, p, "plg-clear-filter", "清空筛选", btnOpts{kind: btnSecondary, small: true}).Clicked() {
					a.pluginQuery = ""
					a.pluginTier = ""
				}
			})
		}
		return
	}

	grid := ui.Row(c.Key("plg-grid")).FillWidth().Wrap().Gap(12).AlignItems(ui.Start)
	grid.Children(func() {
		for _, ip := range list {
			a.pluginMarketCard(c, p, ip)
		}
	})
}

// pluginMarketCard 市场卡片：图标/名称/描述/tier/版本/操作按钮。
func (a *App) pluginMarketCard(c *ui.Context, p appPalette, ip *plugin.IndexPlugin) {
	name := ip.Name
	latest := ip.LatestStable()
	inst := a.installedPlugin(name)
	busy := a.pluginBusy != ""
	tfg, tbg := pluginTierColors(p, ip.Tier)

	card := p.card(ui.Column(c.Key("plg-card-"+name))).MinWidth(300).Grow(1).Basis(300).Padding(14, 16).Gap(10)
	card.Children(func() {
		ui.Row(c.Key("plg-card-top-" + name)).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			tile(c, p, "plg-card-ico-"+name, firstLetter(name), nil, tfg, tbg)
			col := ui.Column(c.Key("plg-card-title-" + name)).Grow(1).Gap(2)
			col.Children(func() {
				ui.Text(c.Key("plg-card-name-"+name), name).FontSize(13.5).Bold().TextColor(p.Text).SingleLine()
				sub := ip.DisplayAuthor()
				if sub == "" {
					sub = name
				}
				ui.Text(c.Key("plg-card-author-"+name), sub).FontSize(11).Font("monospace").TextColor(p.TextMuted).SingleLine()
			})
		})
		desc := ip.DisplayDescription()
		ui.Text(c.Key("plg-card-desc-"+name), desc).FontSize(11.5).TextColor(p.TextSecondary).MaxLines(2).Tooltip(desc)

		ui.Row(c.Key("plg-card-foot-" + name)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			chip(c, "plg-card-tier-"+name, plugin.TierText(ip.Tier), tfg, tbg, false)
			ui.Text(c.Key("plg-card-ver-"+name), "v"+latest).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
			ui.Box(c.Key("plg-card-sp-" + name)).Grow(1)
			if appBtn(c, p, "plg-card-detail-"+name, "详情", btnOpts{kind: btnGhost, small: true}).Clicked() {
				a.openPluginDetail(name, "")
			}
			switch {
			case inst != nil && inst.UpgradeTo != "":
				label := "升级"
				if a.pluginBusy == "upgrade:"+name {
					label = "升级中…"
				}
				if appBtn(c, p, "plg-card-install-"+name, label, btnOpts{kind: btnPrimary, small: true, icon: iconArrowUp, disabled: busy}).Clicked() {
					if !a.writeBlocked() {
						a.mu.Lock()
						a.pluginBusy = "upgrade:" + name
						a.mu.Unlock()
						a.send(&events.PluginUpgradeCmd{Name: name})
					}
				}
			case inst != nil:
				if appBtn(c, p, "plg-card-installed-"+name, "已安装 ✓", btnOpts{kind: btnGhost, small: true, disabled: true}).Clicked() {
				}
			default:
				label := "安装"
				if a.pluginBusy == "plan:"+name || a.pluginBusy == "install:"+name {
					label = "安装中…"
				}
				if appBtn(c, p, "plg-card-install-"+name, label, btnOpts{kind: btnPrimary, small: true, icon: iconDownload, disabled: busy}).Clicked() {
					a.pluginRequestPlan(name, "", "", false)
				}
			}
		})
	})
}
