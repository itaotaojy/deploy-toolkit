// settings.go 实现设置页：全局开关、构建环境、日志保留、通知方式和版本更新。
package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/updater"
	"deploy-toolkit-go/internal/winservice"
)

// updateState 设置页“版本更新”区块的状态（由后台更新事件驱动，受 a.mu 保护）。
type updateState struct {
	checking    bool                 // 是否正在检查更新
	latest      *model.UpdateRelease // 检查到的新版本（nil 表示已是最新或尚未检查）
	err         string               // 检查更新失败信息
	downloading bool                 // 是否正在下载更新包
	received    uint64               // 已下载字节数
	total       uint64               // 更新包总字节数（0 表示未知）
	doneOK      bool                 // 最近一次下载是否成功
	doneMsg     string               // 下载失败信息
	donePath    string               // 下载成功后的文件路径（已解压）
}

// settingsTabLabels 设置页 5 个子页签：每页只放一类事。
var settingsTabLabels = []string{"通用", "扩展", "通知", "集成", "维护"}

// settingsPage 设置页：顶部子页签 + 按域渲染卡片（通用 / 扩展 / 通知 / 集成 / 维护）。
// 版式：标题与页签固定并铺满可用宽度；内容区独立滚动，始终为单列布局
// （与还原窗口时保持一致，最大化不再切换双列）。
func (a *App) settingsPage(c *ui.Context) {
	t := c.Theme()
	p := paletteFor(t.Dark)

	if a.settingsTab < 0 || a.settingsTab >= len(settingsTabLabels) {
		a.settingsTab = 0
	}

	ui.Column(c.Key("settings-page")).Grow(1).FillWidth().Children(func() {
		// 固定头部：页面标题 + 子页签栏（与内容区同宽）
		head := ui.Column(c.Key("settings-head")).FillWidth().Gap(12)
		head.Children(func() {
			pageTitle(c, p, "set-title", "设置", "")
			a.settingsTabs(c, p)
		})

		ui.Scroll(c.Key("settings-scroll")).Grow(1).FillWidth().Children(func() {
			// 右侧预留 18px 滚动条槽位，避免底部「保存设置」按钮和卡片右边缘与滚动条重叠。
			wrap := ui.Column(c.Key("settings-content-wrap")).Gap(16).FillWidth().Padding(16, 18, 16, 0)
			wrap.Children(func() {
				switch a.settingsTab {
				case 1:
					// ========== 扩展：插件（原「插件」一级页并入这里） ==========
					a.pluginsContent(c, p)
				case 2:
					// ========== 通知 ==========
					a.notifyCard(c, p)
					a.notifyChannelsCard(c, p)
					a.notifyPolicyCard(c, p)
					a.notifyLogsCard(c, p)
				case 3:
					// ========== 集成 ==========
					a.inboundCard(c, p)
					a.remoteBotCard(c, p)
					a.remoteLogsCard(c, p)
				case 4:
					// ========== 维护 ==========
					a.serviceCard(c, p)
					a.schedulerPauseCard(c, p)
					a.closeBehaviorCard(c, p)
					a.updateCard(c, p)
					a.appLogCard(c, p)
				default:
					// ========== 通用：外观 + 配置分组 + 工具链 + 高级设置（折叠） ==========
					a.appearanceCard(c, p)
					a.configGroupCard(c, p)
					a.toolchainCard(c, p)
					a.advancedSettingsCard(c, p)
					ui.Row(c.Key("set-save-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c.Key("set-save-sp")).Grow(1)
						if appBtn(c, p, "set-save", "保存设置", btnOpts{kind: btnPrimary, icon: iconSave}).Clicked() {
							a.saveSettings()
						}
					})
				}
			})
		})
	})
}

// settingsTabs 设置页顶部分页签：下划线式（选中加粗 + 强调色指示条），与详情页页签一致。
func (a *App) settingsTabs(c *ui.Context, p appPalette) {
	tabs := ui.TabsBase(c.Key("settings-tabs"), &a.settingsTab, len(settingsTabLabels))
	tabs.List.Gap(4).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		for i, label := range settingsTabLabels {
			i, label := i, label
			tab := tabs.Tab(i).Padding(8, 16).Radius(8).FocusRing(false)
			on := a.settingsTab == i
			if on {
				tab.TextColor(p.Text).FontWeight(600)
			} else {
				tab.TextColor(p.TextMuted)
				if tab.Hovered() {
					tab.TextColor(p.TextSecondary)
				}
			}
			tab.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				if on {
					h := float32(2.5)
					pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + r.H - h, W: r.W - 24, H: h}, p.Accent, h/2)
				}
			})
			tab.Children(func() {
				ui.Text(c, label).FontSize(13.5).SingleLine()
			})
		}
	})
}

// advancedSettingsCard 通用页签的「高级设置」卡片：默认折叠，展开后是执行超时、日志保留等低频项。
func (a *App) advancedSettingsCard(c *ui.Context, p appPalette) {
	card := p.card(ui.Column(c.Key("set-form"))).FillWidth().Padding(16, 18).Gap(10)
	card.Children(func() {
		ui.Collapsible(c.Key("set-adv-collapsible"), "高级设置", &a.setAdvOpen, func() {
			ui.Column(c.Key("set-adv-body")).FillWidth().Gap(14).Padding(6, 0, 0, 0).Children(func() {
				a.settingsBaseForm(c, p)
			})
		})
	})
}

// settingsBaseForm 「高级设置」内容：执行超时、日志保留、远程环境前缀与远程 Shell 选项。
func (a *App) settingsBaseForm(c *ui.Context, p appPalette) {
	ui.Column(c.Key("set-base-col")).FillWidth().Gap(14).Children(func() {
		// 第一行：执行超时 / 运行日志保留天数
		ui.Row(c.Key("set-row1")).FillWidth().Gap(16).Children(func() {
			formCol(c, p, "set-f-timeout", "执行超时（秒）", "单次部署命令的最长等待时间，范围 1–3600", func() ui.Element {
				return ui.NumberInput(c.Key("num-timeout"), &a.setExecTimeout, 1, 3600, 10).Width(180).Padding(7, 10).Radius(8)
			})
			formCol(c, p, "set-f-retention", "运行日志保留天数", "仅作用于部署运行日志，0 表示不清理", func() ui.Element {
				return ui.NumberInput(c.Key("num-retention"), &a.setLogRetention, 0, 365, 1).Width(180).Padding(7, 10).Radius(8)
			})
		})

		// 第二行：远程环境前缀
		ui.Row(c.Key("set-row3")).FillWidth().Children(func() {
			formCol(c, p, "set-f-prefix", "远程环境前缀", "远程命令执行前会自动拼接在命令前，用于导出环境变量", func() ui.Element {
				return ui.TextInput(c.Key("in-prefix"), &a.setEnvPrefix).Placeholder("例如 export PATH=/usr/local/bin:$PATH").FillWidth().Padding(7, 10).Radius(8)
			})
		})

		ui.Box(c.Key("set-div1")).FillWidth().Height(1).Background(p.Border)

		// 远程执行选项（开关行）
		ui.Column(c.Key("set-toggles")).FillWidth().Gap(14).Children(func() {
			settingToggleRow(c, p, "set-shell", "使用登录 Shell 执行远程命令（bash -lc）",
				"启用后可加载 /etc/profile 等登录环境，适合依赖登录环境变量的服务", "", &a.setLoginShell)
			settingToggleRow(c, p, "set-insecure", "跳过主机密钥校验",
				"关闭时校验远程主机指纹，可防止中间人攻击；仅在可信任的内网调试时临时开启", "不推荐", &a.setInsecure)
		})
	})
}

// appearanceCard 设置页“外观主题”卡片：跟随系统 / 浅色 / 深色，点击立即生效并持久化。
func (a *App) appearanceCard(c *ui.Context, p appPalette) {
	prefs := []string{"system", "light", "dark"}
	labels := []string{"跟随系统", "浅色", "深色"}
	idx := 0
	for i, pref := range prefs {
		if a.themePref == pref {
			idx = i
			break
		}
	}

	card := p.card(ui.Column(c.Key("set-appearance"))).FillWidth().Padding(14, 20)
	card.Children(func() {
		ui.Row(c.Key("set-appearance-row")).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			sectionTitle(c, p, "set-sec-appearance", "外观主题", "点击立即生效", iconPalette).Grow(1)
			seg := ui.SegmentedBase(c.Key("theme-seg"), &idx, len(prefs))
			seg.Track.Gap(2).Padding(3).Radius(10).Background(p.Inset).Border(1, p.Border).Label("外观主题").Shrink(0).Children(func() {
				for i, label := range labels {
					s := seg.Segment(i).Padding(5, 14).Radius(8).FocusRing(false)
					on := i == idx
					if on {
						s.Background(p.Surface).TextColor(p.Text).FontWeight(600).Border(1, p.Border).Shadow(0, 1, 2, 0, p.Shadow)
					} else {
						s.TextColor(p.TextMuted)
						if s.Hovered() {
							s.TextColor(p.TextSecondary)
						}
					}
					s.Children(func() {
						ui.Text(c, label).FontSize(12.5).SingleLine()
					})
				}
			})
		})
	})

	// 分段控件状态已更新：切换后立即写入设置并刷新整套配色
	if idx >= 0 && idx < len(prefs) && prefs[idx] != a.themePref {
		a.themePref = prefs[idx]
		_ = a.store.SetSetting("app_theme", a.themePref)
		a.invalidate()
	}
}

// reloadAppLogPreview 读取软件自身日志 logs/dtk.log 末尾最近 200 行，供设置页预览。
// 只在首次打开设置页或点击“刷新日志”时读盘，避免每帧都读文件。
func (a *App) reloadAppLogPreview() {
	a.appLogLoaded = true
	a.appLogLastCopied = ""
	a.appLogCopied = ""
	logDir := filepath.Join(a.be.Deps.DataDir, "logs")
	data, err := os.ReadFile(filepath.Join(logDir, "dtk.log"))
	if err != nil {
		a.appLogLines = []string{"读取 dtk.log 失败: " + err.Error()}
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	// 去掉末尾多余空行
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	// 只展示末尾 200 行，避免长日志拖慢界面
	const maxLines = 200
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	a.appLogLines = lines
}

// appLogLineColor 按日志级别给预览行着色：WARN 黄、ERROR 红、其余使用弱化文字色。
func appLogLineColor(p appPalette, line string) ui.Color {
	u := strings.ToUpper(line)
	switch {
	case strings.Contains(u, " ERROR ") || strings.Contains(u, "LEVEL=ERROR") || strings.Contains(u, "PANIC") || strings.Contains(u, "FATAL"):
		return p.DangerText
	case strings.Contains(u, " WARN ") || strings.Contains(u, "LEVEL=WARN"):
		return p.WarningText
	default:
		return p.TextMuted
	}
}

// appLogCard 设置页“软件运行日志”卡片：
//   - 显示日志目录（可直接打开资源管理器），以及保留策略说明；
//   - 预览 logs/dtk.log 末尾 200 行，并提供“刷新日志”按钮；
//   - 若 logs/crash.log 非空，提示存在本次运行尚未合并的崩溃输出。
func (a *App) appLogCard(c *ui.Context, p appPalette) {
	if !a.appLogLoaded {
		a.reloadAppLogPreview()
	}
	logDir := filepath.Join(a.be.Deps.DataDir, "logs")
	lines := a.appLogLines

	// crash.log 非空说明本次运行（或刚崩溃的进程）写入了未捕获崩溃堆栈
	crashSize := int64(0)
	if info, err := os.Stat(filepath.Join(logDir, "crash.log")); err == nil {
		crashSize = info.Size()
	}

	card := p.card(ui.Column(c.Key("applog-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		// 标题行：图标 + 标题说明 + 右侧操作按钮
		ui.Row(c.Key("applog-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "applog-sec", "软件运行日志", "记录运行与崩溃信息，最多保留 3 天", iconTerminal).Grow(1)
			if appBtn(c, p, "applog-open", "打开日志目录", btnOpts{kind: btnSecondary, icon: iconFolder, small: true, tip: "在文件管理器中打开 logs 目录"}).Clicked() {
				if err := os.MkdirAll(logDir, 0o700); err != nil {
					a.toast("创建日志目录失败: "+err.Error(), false)
				} else if err := openFolder(logDir); err != nil {
					a.toast("打开日志目录失败: "+err.Error(), false)
				}
			}
			if appBtn(c, p, "applog-refresh", "刷新日志", btnOpts{kind: btnSecondary, icon: iconRefresh, small: true, tip: "重新读取 logs/dtk.log 末尾内容"}).Clicked() {
				a.reloadAppLogPreview()
			}
		})

		// 日志目录：内嵌路径条
		dirRow := p.inset(ui.Row(c.Key("applog-dir-row"))).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center)
		dirRow.Children(func() {
			ui.Icon(c, iconFolder).FontSize(13).TextColor(p.TextMuted)
			ui.Text(c.Key("applog-dir"), logDir).FontSize(12).Font("monospace").TextColor(p.TextSecondary).Grow(1).SingleLine().Tooltip(logDir)
		})

		// crash.log 提示 / 文件说明
		if crashSize > 0 {
			warn := ui.Row(c.Key("applog-crash-row")).FillWidth().Padding(8, 12).Radius(8).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center)
			warn.Children(func() {
				ui.Text(c.Key("applog-crash"), fmt.Sprintf("logs/crash.log 当前有 %d 字节的崩溃堆栈（下次启动会自动合并到 dtk.log）。", crashSize)).
					FontSize(12).TextColor(p.WarningText).SingleLine()
			})
		} else {
			ui.Text(c.Key("applog-files"), "文件：logs/dtk.log（当天运行日志，跨天/5MB 归档为 dtk.log.<日期>）、logs/crash.log（运行时崩溃堆栈）").
				FontSize(11.5).TextColor(p.TextMuted).SingleLine()
		}

		// 日志预览区：拖动鼠标可选中文/英文日志，选中后自动复制到剪贴板
		preview := p.inset(ui.Scroll(c.Key("applog-scroll"))).FillWidth().Height(230)
		preview.Children(func() {
			linesCol := ui.Column(c.Key("applog-preview")).FillWidth().Padding(10, 12).Gap(1).Selectable().SelectionColor(p.Accent.Alpha(0.28))
			linesCol.Children(func() {
				if len(lines) == 0 {
					ui.Text(c.Key("applog-empty"), "dtk.log 暂无日志记录。").FontSize(12).TextColor(p.TextMuted).Padding(4)
					return
				}
				for i, line := range lines {
					ui.Text(c.Key("applog-line-"+strconv.Itoa(i)), line).FontSize(11.5).Font("monospace").
						TextColor(appLogLineColor(p, line)).SingleLine()
				}
			})
			a.autoCopyAppLogSelection(c, linesCol)
		})

		// 选择提示 / 自动复制状态
		ui.Row(c.Key("applog-sel-hint-row")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, iconCopy).FontSize(12.5).TextColor(p.TextMuted).Shrink(0)
			hintText := "按住鼠标拖动选择日志文本，松开后自动复制到剪贴板（也可 Ctrl+C 复制、Ctrl+A 全选）。"
			if a.appLogCopied != "" {
				hintText = fmt.Sprintf("已自动复制 %d 个字符到剪贴板，可直接粘贴。", utf8.RuneCountInString(a.appLogCopied))
			}
			ui.Text(c.Key("applog-sel-hint"), hintText).FontSize(11.5).TextColor(p.TextMuted).Grow(1)
			if a.appLogCopied != "" {
				chip(c, "applog-copied-chip", "已复制", p.SuccessText, p.SuccessSoft, true)
			}
		})
	})
}

// autoCopyAppLogSelection 读取日志选择区当前选中的文本；内容变化且非空时写入剪贴板。
// 选区清空后重置去重标记，便于再次选择同一段日志时重新复制。
func (a *App) autoCopyAppLogSelection(c *ui.Context, preview ui.Element) {
	selected := selectedAppLogText(preview.SelectedTexts())
	if selected == "" {
		a.appLogLastCopied = ""
		a.appLogCopied = ""
		return
	}
	if selected == a.appLogLastCopied {
		return
	}
	c.WriteClipboard(selected)
	a.appLogLastCopied = selected
	a.appLogCopied = selected
}

// selectedAppLogText 把 mygo 选区片段拼成纯文本（多行按行拼接）。
func selectedAppLogText(parts []ui.SelectedText) string {
	var sb strings.Builder
	for i, part := range parts {
		runes := []rune(part.Text)
		start, end := part.Start, part.End
		if start < 0 {
			start = 0
		}
		if end > len(runes) {
			end = len(runes)
		}
		if start > end {
			start = end
		}
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(string(runes[start:end]))
	}
	return sb.String()
}

// updateCard “版本更新”卡片：显示当前版本，提供检查更新 / 下载更新。
func (a *App) updateCard(c *ui.Context, p appPalette) {
	// 加锁读取更新状态快照
	a.mu.Lock()
	u := a.upd
	a.mu.Unlock()
	svc := a.serviceSnapshot()

	card := p.card(ui.Column(c.Key("upd-card"))).FillWidth().Padding(18, 20).Gap(12)
	card.Children(func() {
		// 标题行：图标 + 标题说明 + 右侧检查更新按钮
		ui.Row(c.Key("upd-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			sectionTitle(c, p, "upd-sec", "版本更新", "当前版本 v"+updater.Version+" · 从 GitHub Releases 获取更新", iconDownload).Grow(1)
			checkBtn := appBtn(c, p, "upd-check", "检查更新", btnOpts{kind: btnSecondary, icon: iconRefresh, disabled: u.checking})
			if checkBtn.Clicked() {
				// 置为检查中并清空上次结果
				a.mu.Lock()
				a.upd.checking = true
				a.upd.err = ""
				a.upd.latest = nil
				a.upd.donePath = ""
				a.upd.doneMsg = ""
				a.mu.Unlock()
				a.send(&events.CheckUpdatesCmd{})
			}
		})

		// 检查中
		if u.checking {
			ui.Text(c.Key("upd-checking"), "正在检查更新…").FontSize(12.5).TextColor(p.TextMuted)
		}

		// 检查失败
		if u.err != "" {
			errRow := p.inset(ui.Row(c.Key("upd-err-row"))).FillWidth().Padding(8, 12).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center)
			errRow.Children(func() {
				ui.Text(c.Key("upd-err"), "检查更新失败："+u.err).FontSize(12.5).TextColor(p.DangerText)
			})
			return
		}

		// 未发现新版本 / 尚未检查
		if u.latest == nil {
			if !u.checking {
				ui.Text(c.Key("upd-idle"), "尚未检查更新。点击右上角「检查更新」获取最新版本信息。").FontSize(12.5).TextColor(p.TextMuted)
			}
			return
		}

		// 发现新版本：内嵌信息面板
		rel := u.latest
		info := p.inset(ui.Column(c.Key("upd-info"))).FillWidth().Padding(14, 16).Gap(8)
		info.Children(func() {
			ui.Row(c.Key("upd-info-head")).AlignItems(ui.Center).Gap(10).Children(func() {
				chip(c, "upd-new-badge", "发现新版本", p.AccentTextSoft, p.AccentSoft, true)
				ui.Text(c.Key("upd-latest"), fmt.Sprintf("%s · %s · %s", rel.Tag, rel.AssetName, humanBytes(rel.AssetSize))).FontSize(13.5).Bold().TextColor(p.Text).SingleLine()
			})
			if rel.Notes != "" {
				ui.Text(c.Key("upd-notes"), rel.Notes).FontSize(12.5).TextColor(p.TextSecondary).MaxLines(6)
			}
		})

		// 下载进度 / 结果 / 下载按钮
		if u.downloading {
			if u.total > 0 {
				pct := float64(u.received) / float64(u.total) * 100
				ui.Text(c.Key("upd-progress"), fmt.Sprintf("正在下载… %.1f%%（%s / %s）", pct, humanBytes(u.received), humanBytes(u.total))).FontSize(12.5).TextColor(p.TextMuted)
			} else {
				ui.Text(c.Key("upd-progress"), "正在下载…（"+humanBytes(u.received)+"）").FontSize(12.5).TextColor(p.TextMuted)
			}
			return
		}

		ui.Row(c.Key("upd-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			if u.doneOK && u.donePath != "" {
				if svc.state == "running" {
					// 服务运行中：写入 pending-update 后重启服务，由服务退出前的 helper 完成替换并拉起
					ui.Column(c.Key("upd-done-col")).Grow(1).Gap(4).Children(func() {
						ui.Text(c.Key("upd-done"), "已下载到："+u.donePath).FontSize(12.5).TextColor(p.SuccessText).SingleLine().Tooltip(u.donePath)
						ui.Text(c.Key("upd-done-svc-hint"), "检测到后台服务运行中：将写入待更新并重启服务，服务停止后自动替换程序并重新启动。").FontSize(12).TextColor(p.TextMuted)
					})
					if appBtn(c, p, "upd-apply-svc", "应用到服务并重启", btnOpts{kind: btnPrimary, icon: iconRefresh, disabled: svc.busy != ""}).Clicked() {
						target := winservice.ServiceBinaryPath()
						if target == "" {
							a.toast("无法读取后台服务程序路径，请手动替换", false)
						} else if err := updater.WritePendingUpdateFor(svc.dataDir, u.donePath, target); err != nil {
							a.toast("写入待更新失败："+err.Error(), false)
						} else {
							a.mu.Lock()
							a.svcBusy = "restart"
							a.svcActionErr = ""
							a.mu.Unlock()
							a.send(&events.ServiceActionCmd{Action: "restart"})
						}
					}
					return
				}
				// 下载成功：展示解压后的新版本路径，提示用户手动替换
				ui.Column(c.Key("upd-done-col")).Grow(1).Gap(4).Children(func() {
					ui.Text(c.Key("upd-done"), "已下载到："+u.donePath).FontSize(12.5).TextColor(p.SuccessText).SingleLine().Tooltip(u.donePath)
					ui.Text(c.Key("upd-done-hint"), "关闭本程序后，用该目录中的新版本替换当前可执行文件即可。").FontSize(12).TextColor(p.TextMuted)
				})
				return
			}
			if !u.doneOK && u.doneMsg != "" {
				ui.Text(c.Key("upd-done-err"), "下载失败："+u.doneMsg).FontSize(12.5).TextColor(p.DangerText).Grow(1)
			} else {
				ui.Box(c.Key("upd-actions-sp")).Grow(1)
			}
			if appBtn(c, p, "upd-download", "下载更新", btnOpts{kind: btnPrimary, icon: iconDownload}).Clicked() {
				a.mu.Lock()
				a.upd.downloading = true
				a.upd.received = 0
				a.upd.total = 0
				a.upd.doneOK = false
				a.upd.doneMsg = ""
				a.upd.donePath = ""
				a.mu.Unlock()
				a.send(&events.DownloadUpdateCmd{AssetURL: rel.AssetURL, AssetName: rel.AssetName})
			}
		})
	})
}

// humanBytes 把字节数格式化为易读的 KB/MB/GB 文本。
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// saveSettings 写回设置并同步内存态。注意：日志保留天数只作用于部署运行日志 runs/*.log；
// 软件自身日志（dtk.log* / crash.log*）固定最多保留 3 天。
func (a *App) saveSettings() {
	if a.writeBlocked() {
		return
	}
	a.mu.Lock()
	insecure := a.setInsecure
	timeout := int64(a.setExecTimeout)
	maven := a.setMavenPath
	javaHome := a.setJavaHome
	heap := a.setMavenHeap
	stopDaemon := a.setMavenStopDaemon
	retention := int64(a.setLogRetention)
	prefix := a.setEnvPrefix
	loginShell := a.setLoginShell
	notifyMode := a.setNotifyMode
	gradlePath := a.setGradlePath
	goPath := a.setGoPath
	nodePath := a.setNodePath
	pythonPath := a.setPythonPath
	a.mu.Unlock()

	set := func(key, val string) { _ = a.store.SetSetting(key, val) }
	set("insecure_hostkey", boolStr(insecure))
	set("exec_timeout_secs", strconv.FormatInt(timeout, 10))
	set("maven_path", maven)
	set("java_home", javaHome)
	set("maven_heap", heap)
	set("maven_stop_daemon", boolStr(stopDaemon))
	set("log_retention_days", strconv.FormatInt(retention, 10))
	set("remote_env_prefix", prefix)
	set("remote_login_shell", boolStr(loginShell))
	set("notify_mode", notifyMode)
	set("gradle_path", gradlePath)
	set("go_path", goPath)
	set("node_path", nodePath)
	set("python_path", pythonPath)
	set("jdk_list", a.jdkListJSON())

	a.be.Deps.Insecure.Store(insecure)
	a.post(func() { a.toast("设置已保存", true) })
}

// boolStr 布尔值转数据库存储字符串。
func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
