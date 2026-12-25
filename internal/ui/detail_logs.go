// detail_logs.go 实现详情页日志区：部署过程日志、远程 tail 多标签、日志过滤/暂停/下载和远程文件浏览。
package ui

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
)

// detailTailKey 远程日志流的唯一键（与 internal/tail.Key 的规则保持一致：hostID + 分隔符 + path）。
func detailTailKey(hostID, path string) string {
	return hostID + "\u0001" + path
}

// resolveTailPath 把日志源路径归一化为 tail 管理器实际使用的路径。
// 规则与 internal/tail.Manager.Start 一致：空路径回退主机默认日志路径，再空回退 /var/log/syslog。
// 只有使用同一路径，事件里的 (HostID, Path) 才能和界面打开的标签对应上。
func resolveTailPath(h model.Host, path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		p = strings.TrimSpace(h.LogPath)
	}
	if p == "" {
		p = "/var/log/syslog"
	}
	return p
}

// hostSnapshot 按 ID 复制一份主机快照（加锁，可能在事件回调中调用）。
func (a *App) hostSnapshot(id string) *model.Host {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.hosts {
		if a.hosts[i].ID == id {
			h := a.hosts[i]
			return &h
		}
	}
	return nil
}

// maxRunLogTailBytes 载入历史日志时最多读取的文件尾部字节数。
// 构建日志可能很大（甚至被旧版本写坏到几十 MB），界面只需要尾部 2000 行，没必要整文件读入内存。
const maxRunLogTailBytes = 2 << 20

// isBlankLogLine 判断一行日志是否为“空内容行”：纯空白，或只有 “[HH:MM:SS]” 时间前缀而没有任何正文。
// 旧版本构建工具刷出的空行形如 "[16:04:49] "，在界面上看就是满屏时间戳，载入历史日志时直接忽略。
func isBlankLogLine(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i > 0 && i <= 10 {
			return strings.TrimSpace(s[i+1:]) == ""
		}
	}
	return false
}

// loadRunLog 从 logs/runs/<runID>.log 载入某次运行的历史日志（每个 run 只载入一次）。
// 规则：
//   - 文件每行格式为 "[HH:MM:SS] 原文"（pipeline 写入时加的），整行作为展示文本；
//   - 大文件只读尾部最近 2MB，并丢弃截断的半行；空内容行（只有时间戳）跳过；
//   - 用 events.FromLine 粗略判断级别用于着色；
//   - 文件不存在（例如运行刚启动）时不报错，仅标记已加载，后续靠实时 DeployLog 事件补齐。
func (a *App) loadRunLog(runID string) {
	if runID == "" {
		return
	}
	a.logMu.Lock()
	if a.logLoaded[runID] {
		a.logMu.Unlock()
		return
	}
	// 优先使用详情页运行记录里的 LogPath，其次全局快照，最后按约定拼路径
	logPath := ""
	for _, r := range a.detail.runs {
		if r.ID == runID && r.LogPath != "" {
			logPath = r.LogPath
			break
		}
	}
	if logPath == "" {
		a.mu.Lock()
		for _, r := range a.runs {
			if r.ID == runID && r.LogPath != "" {
				logPath = r.LogPath
				break
			}
		}
		a.mu.Unlock()
	}
	a.logMu.Unlock()

	if logPath == "" {
		logPath = filepath.Join(a.be.Deps.RunsDir, runID+".log")
	}
	data, truncated, err := readFileTail(logPath, maxRunLogTailBytes)
	if err != nil {
		// 文件还不存在（如刚启动的运行）：标记已加载，避免每帧重复读盘
		slog.Debug("运行日志文件暂不可读", "run", runID, "path", logPath, "err", err)
		a.logMu.Lock()
		a.logLoaded[runID] = true
		a.logMu.Unlock()
		return
	}
	if truncated {
		// 从文件中间开始读时，第一段通常是被截断的半行，直接丢掉
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			data = nil
		}
	}

	var lines []logLine
	for _, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		raw = strings.TrimRight(raw, "\r")
		if isBlankLogLine(raw) {
			continue
		}
		lines = append(lines, logLine{Text: raw, Level: events.FromLine(raw)})
	}
	if len(lines) > 2000 {
		lines = lines[len(lines)-2000:]
	}

	a.logMu.Lock()
	if a.logs == nil {
		a.logs = map[string][]logLine{}
	}
	a.logs[runID] = lines
	a.logLoaded[runID] = true
	a.logMu.Unlock()
}

// readFileTail 读取文件末尾最多 maxBytes 字节（文件更小时读取全部），返回内容与是否发生截断。
func readFileTail(path string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	truncated := false
	if size := st.Size(); maxBytes > 0 && size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, false, err
		}
		truncated = true
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	return data, truncated, nil
}

// rawLogLines 返回当前日志子标签对应的完整日志行（未过滤、未暂停截断）。
func (a *App) rawLogLines() []logLine {
	if a.detail.logView == 0 {
		// 部署过程日志：仅展示属于当前配置的 run，杜绝不同配置之间串日志
		if !a.runOwnedByCurrentConfig(a.detail.runID) {
			return nil
		}
		a.logMu.Lock()
		lines := a.logs[a.detail.runID]
		a.logMu.Unlock()
		return lines
	}
	idx := a.detail.logView - 1
	if idx < 0 || idx >= len(a.detail.openTails) {
		return nil
	}
	tt := a.detail.openTails[idx]
	a.logMu.Lock()
	lines := a.tailLines[detailTailKey(tt.HostID, tt.Path)]
	a.logMu.Unlock()
	return lines
}

// sourceVersion 给日志切片算一个轻量版本指纹：行数 + 最后一行文本前若干字符。
// 用于判断过滤缓存是否可复用，避免每帧对全部行重复 ToLower 子串匹配。
func sourceVersion(lines []logLine) string {
	n := len(lines)
	if n == 0 {
		return "0"
	}
	last := lines[n-1].Text
	if len(last) > 24 {
		last = last[:24]
	}
	return strconv.Itoa(n) + ":" + last
}

// filterLogLines 按关键字过滤日志行（不区分大小写的子串匹配；空关键字返回原切片）。
// 结果按关键字 + 源版本指纹缓存：日志未变化、关键字未变时直接复用上一帧结果，
// 避免每帧对全部行做 ToLower 复制与子串扫描。
func (a *App) filterLogLines(lines []logLine, q string) []logLine {
	q = strings.ToLower(strings.TrimSpace(q))
	version := sourceVersion(lines)
	key := q + "|" + version
	if a.detail.filterCacheKey == key && a.detail.filterCacheLines != nil {
		return a.detail.filterCacheLines
	}
	if q == "" {
		// 空关键字：返回源切片的浅拷贝，避免后续（暂停截断）越界改到共享切片
		out := make([]logLine, len(lines))
		copy(out, lines)
		a.detail.filterCacheKey = key
		a.detail.filterCacheLines = out
		return out
	}
	out := make([]logLine, 0, len(lines))
	for _, l := range lines {
		if strings.Contains(strings.ToLower(l.Text), q) {
			out = append(out, l)
		}
	}
	a.detail.filterCacheKey = key
	a.detail.filterCacheLines = out
	return out
}

// currentLogLabel 当前日志子标签的展示名（用于导出文件名/提示）。
func (a *App) currentLogLabel() string {
	if a.detail.logView == 0 {
		return "deploy-" + shortID(a.detail.runID)
	}
	idx := a.detail.logView - 1
	if idx < 0 || idx >= len(a.detail.openTails) {
		return "remote"
	}
	tt := a.detail.openTails[idx]
	name := hostNameOf(a.snapshotHosts(), tt.HostID)
	return "remote-" + name + "-" + filepath.Base(tt.Path)
}

// snapshotHosts 加锁拷贝主机列表快照。
func (a *App) snapshotHosts() []model.Host {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]model.Host, len(a.hosts))
	copy(out, a.hosts)
	return out
}

// detailLogsTab “日志”页签：子标签栏 + 配置/选择面板 + 过滤控制行 + 日志显示区。
// 「日志配置」是独立的管理模式：占据剩余高度并可纵向滚动，避免日志源很多或
// 展开远程文件浏览器时把页面顶出窗口；收起后回到日志查看布局。
func (a *App) detailLogsTab(c *ui.Context, t *ui.Theme) {
	p := paletteFor(t.Dark)
	ui.Column(c.Key("detail-logs")).Grow(1).FillWidth().Gap(10).Children(func() {
		a.logSubTabs(c, p)
		if !a.detail.logCfgOpen && a.detail.logView == 0 {
			a.detailStageBar(c, p)
		}
		if a.detail.logCfgOpen {
			ui.Scroll(c.Key("log-cfg-scroll")).Grow(1).FillWidth().Children(func() {
				ui.Column(c.Key("log-cfg-wrap")).FillWidth().Padding(0, 0, 10, 0).Children(func() {
					a.logConfigPanel(c, p)
				})
			})
			return
		}
		if a.detail.pickerOpen {
			a.logPicker(c, p)
		}
		a.logToolbar(c, p)
		// 部署过程子标签：展示当前运行的分支与短提交（启用 Git 同步时）
		if a.detail.logView == 0 {
			if gitLine := a.currentDetailRunGitSummary(); gitLine != "" {
				ui.Row(c.Key("log-git-summary")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					chip(c, "log-git-chip", "Git", p.AccentTextSoft, p.AccentSoft, false)
					ui.Text(c.Key("log-git-text"), gitLine).FontSize(11.5).Font("monospace").TextColor(p.TextSecondary).SingleLine().Tooltip(gitLine)
				})
			}
		}
		a.logViewport(c, t, p)
	})
}

// logSubTabs 日志子标签行：
// [部署过程] [可横向滚动的远程日志标签…] [+ 日志] [日志配置]
// 远程日志标签数量很多时在中间区域横向滚动，不换行、不挤压操作按钮，避免重叠与页面跳动。
func (a *App) logSubTabs(c *ui.Context, p appPalette) {
	// 防御：openTails 变短时把选中下标收敛回有效范围
	if a.detail.logView > len(a.detail.openTails) {
		a.detail.logView = len(a.detail.openTails)
	}
	if a.detail.logView < 0 {
		a.detail.logView = 0
	}
	hosts := a.snapshotHosts()

	ui.Row(c.Key("log-subtabs")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		// 第一个子标签固定为“部署过程”
		dep := pillTab(c, p, "ltab-deploy", a.detail.logView == 0)
		dep.Shrink(0)
		dep.Children(func() {
			ui.Icon(c, iconTerminal).FontSize(13)
			ui.Text(c, "部署过程").FontSize(13).SingleLine()
		})
		if dep.Clicked() {
			a.viewDeployLog()
		}

		// 远程日志标签区：占据剩余宽度，超出时横向滚动
		ui.ScrollHorizontal(c.Key("ltab-scroll")).Grow(1).Height(32).Children(func() {
			ui.Row(c.Key("ltab-list")).Height(32).AlignItems(ui.Center).Gap(6).Children(func() {
				var dropTails []detailLogTab
				for i := range a.detail.openTails {
					idx := i
					tab := a.detail.openTails[i]
					active := a.detail.logView == idx+1
					label := remoteTabLabel(hosts, a.detail.openTails, idx)
					title := hostNameOf(hosts, tab.HostID) + "\n" + tab.Path

					// 整个胶囊由“标签按钮 + 关闭按钮”并排组成，视觉上是一体
					grp := ui.Row(c.Key("ltab-remote-grp-"+strconv.Itoa(idx))).AlignItems(ui.Center).Radius(8).
						Background(p.Control).Border(1, p.Border).Height(28).Shrink(0)
					if active {
						grp.Background(p.AccentSoft).BorderColor(p.AccentBorder)
					}
					grp.Children(func() {
						btn := ui.ButtonBase(c.Key("ltab-remote-"+strconv.Itoa(idx))).Padding(4, 8).Radius(7).Gap(6).AlignItems(ui.Center).
							Border(1, ui.Transparent).Tooltip(title)
						if active {
							btn.TextColor(p.AccentTextSoft).FontWeight(600)
						} else {
							btn.TextColor(p.TextSecondary)
							if btn.Hovered() {
								btn.TextColor(p.Text)
							}
						}
						btn.Children(func() {
							ui.Icon(c, iconServer).FontSize(12)
							ui.Text(c, label).FontSize(12.5).MaxWidth(190).SingleLine()
						})
						// 新打开的标签可能位于滚动区之外：下一帧把它滚动到可见位置
						if active && a.detail.revealLogTab {
							btn.ScrollIntoView()
						}
						if btn.Clicked() {
							a.selectLogView(idx + 1)
						}
						// 关闭按钮：停止对应的远程 tail 流并移除标签
						closeBtn := ui.ButtonBase(c.Key("ltab-close-"+strconv.Itoa(idx))).Padding(3, 6).Radius(6).AlignItems(ui.Center).Tooltip("关闭该远程日志")
						closeBtn.TextColor(p.TextMuted)
						if closeBtn.Hovered() {
							closeBtn.Background(p.ControlHover).TextColor(p.DangerText)
						}
						closeBtn.Children(func() {
							ui.Text(c, "×").FontSize(14).SingleLine()
						})
						if closeBtn.Clicked() {
							dropTails = append(dropTails, tab)
						}
					})
				}
				for _, tt := range dropTails {
					a.closeTailTab(tt)
				}
				a.detail.revealLogTab = false
			})
		})

		// “+ 日志”：展开/收起日志源选择面板
		addBtn := appBtn(c, p, "ltab-add", "日志", btnOpts{kind: btnSecondary, icon: iconPlus, small: true, tip: "打开一个配置好的远程日志源"})
		addBtn.Padding(5, 10).Radius(8).FontSize(13).Shrink(0)
		if addBtn.Clicked() {
			a.detail.pickerOpen = !a.detail.pickerOpen
			a.detail.logCfgOpen = false
		}

		// “日志配置”：展开/收起日志源管理面板
		cfgBtn := pillTab(c, p, "ltab-cfg", a.detail.logCfgOpen)
		cfgBtn.Shrink(0)
		cfgBtn.Children(func() {
			ui.Icon(c, iconSliders).FontSize(13)
			ui.Text(c, "日志配置").FontSize(13).SingleLine()
		})
		if cfgBtn.Clicked() {
			a.detail.logCfgOpen = !a.detail.logCfgOpen
			a.detail.pickerOpen = false
		}
	})
}

// remoteTabLabel 生成远程日志标签的展示文案；同名文件（同主机不同目录）时附上级目录加以区分。
func remoteTabLabel(hosts []model.Host, tabs []detailLogTab, idx int) string {
	tt := tabs[idx]
	host := hostNameOf(hosts, tt.HostID)
	base := path.Base(tt.Path)
	dup := false
	for j, o := range tabs {
		if j == idx {
			continue
		}
		if o.HostID == tt.HostID && path.Base(o.Path) == base {
			dup = true
			break
		}
	}
	if dup {
		dir := path.Base(path.Dir(tt.Path))
		if dir != "." && dir != "/" && dir != "" {
			return host + " / " + dir + "/" + base
		}
	}
	return host + " / " + base
}

// selectLogView 切换日志子标签并重置过滤/暂停状态。
func (a *App) selectLogView(view int) {
	a.detail.logView = view
	a.detail.filter = ""
	a.detail.paused = false
	a.detail.pausedAt = 0
	a.detail.autoScroll = true
	a.detail.selText = ""
	a.detail.selCopied = ""
	a.detail.selAnchor = time.Time{}
	a.detail.selHint = ""
	if view == 0 {
		a.logList.ScrollToEnd()
	}
}

// logPicker “+ 日志”面板：列出该配置绑定的远程日志源，点击整行/文件名即可直接打开并查看。
func (a *App) logPicker(c *ui.Context, p appPalette) {
	hosts := a.snapshotHosts()
	panel := p.card(ui.Column(c.Key("log-picker"))).FillWidth().Padding(12, 14).Gap(8)
	panel.Children(func() {
		ui.Row(c.Key("lp-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("lp-title"), "选择要查看的远程日志").FontSize(12.5).Bold().TextColor(p.TextSecondary)
			ui.Text(c.Key("lp-hint"), "点击文件名直接打开").FontSize(12).TextColor(p.TextMuted)
		})
		if len(a.detail.logSources) == 0 {
			ui.Text(c.Key("lp-empty"), "该配置还没有日志源。点击右侧「日志配置」添加“主机 + 日志文件路径”。").FontSize(12.5).TextColor(p.TextMuted)
			return
		}
		render := func() {
			ui.Column(c.Key("lp-list")).FillWidth().Gap(6).Children(func() {
				for i, ls := range a.detail.logSources {
					src := ls
					hostName := hostNameOf(hosts, src.HostID)
					base := path.Base(src.Path)
					row := ui.ButtonBase(c.Key("lp-row-"+strconv.Itoa(i))).FillWidth().Padding(8, 10).Radius(8).
						Border(1, p.Border).Background(p.Inset).Gap(10).AlignItems(ui.Center).
						Tooltip(src.Path).Label(hostName + " " + src.Path)
					if row.Pressed() {
						row.Background(p.ControlPressed)
					} else if row.Hovered() {
						row.Background(p.ControlHover).BorderColor(p.AccentBorder)
					}
					row.Children(func() {
						tile := ui.Box(c.Key("lp-icon-"+strconv.Itoa(i))).Size(28, 28).Radius(7).Background(p.Control).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
						tile.Children(func() {
							ui.Icon(c, iconServer).FontSize(14).TextColor(p.AccentTextSoft)
						})
						ui.Column(c.Key("lp-main-" + strconv.Itoa(i))).Grow(1).Gap(1).Children(func() {
							ui.Row(c.Key("lp-name-row-" + strconv.Itoa(i))).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c.Key("lp-name-"+strconv.Itoa(i)), base).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
								ui.Text(c.Key("lp-host-"+strconv.Itoa(i)), hostName).FontSize(12).TextColor(p.TextSecondary).SingleLine()
							})
							ui.Text(c.Key("lp-path-"+strconv.Itoa(i)), src.Path).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine()
						})
						ui.Icon(c, iconChevron).FontSize(14).TextColor(p.TextMuted)
					})
					if row.Clicked() {
						a.detail.pickerOpen = false
						a.openTail(src)
					}
				}
			})
		}
		if len(a.detail.logSources) > 4 {
			ui.Scroll(c.Key("lp-scroll")).FillWidth().Height(210).Children(render)
		} else {
			render()
		}
	})
}

// logConfigPanel “日志配置”面板：管理该配置绑定的远程日志源（增 / 删 / 远程浏览选择）。
// 增删后通过 store.SaveLogSources 全量写回。
func (a *App) logConfigPanel(c *ui.Context, p appPalette) {
	hosts := a.snapshotHosts()
	options := make([]string, 0, len(hosts))
	for _, h := range hosts {
		options = append(options, hostLabel(h))
	}
	// 若当前选择的主机已不在列表中，回退到第一台
	if len(hosts) > 0 && a.findHostByLabel(hosts, a.detail.newLogHost) == nil {
		a.detail.newLogHost = hostLabel(hosts[0])
	}
	curHost := a.findHostByLabel(hosts, a.detail.newLogHost)
	// 主机切换后，已打开的远程浏览器针对旧主机，直接收起；
	// 主机列表为空时也必须收起，避免浏览器在无效主机上下文里继续渲染。
	if a.detail.browseOpen && (curHost == nil || a.detail.browseHostID != curHost.ID) {
		a.closeRemoteBrowser()
	}

	panel := p.card(ui.Column(c.Key("log-cfg-panel"))).FillWidth().Padding(14, 16).Gap(12)
	panel.Children(func() {
		sectionTitle(c, p, "lcp-title", "日志配置", "为该配置绑定远程日志文件，配置后可在日志页随时查看", iconSliders)

		// 已有日志源列表；删除动作先记录到 pending，整帧渲染结束后再统一过滤，
		// 避免在渲染循环里直接缩容切片导致下标越界崩溃。
		var dropLogSrc []model.LogSource
		if len(a.detail.logSources) == 0 {
			ui.Text(c.Key("lcp-empty"), "暂无日志源。在下方选择服务器并挑选日志文件添加。").FontSize(12.5).TextColor(p.TextMuted)
		} else {
			list := func() {
				ui.Column(c.Key("lcp-list")).FillWidth().Gap(6).Children(func() {
					for i, ls := range a.detail.logSources {
						src := ls
						hostName := hostNameOf(hosts, src.HostID)
						row := ui.Row(c.Key("lcp-row-"+strconv.Itoa(i))).AlignItems(ui.Center).Gap(10).FillWidth().
							Padding(8, 10).Radius(8).Background(p.Inset).Border(1, p.Border)
						row.Children(func() {
							tile := ui.Box(c.Key("lcp-row-icon-"+strconv.Itoa(i))).Size(26, 26).Radius(7).Background(p.Control).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
							tile.Children(func() {
								ui.Icon(c, iconServer).FontSize(13).TextColor(p.AccentTextSoft)
							})
							ui.Column(c.Key("lcp-row-main-" + strconv.Itoa(i))).Grow(1).Gap(1).Children(func() {
								ui.Row(c.Key("lcp-row-top-" + strconv.Itoa(i))).AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c.Key("lcp-file-"+strconv.Itoa(i)), path.Base(src.Path)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
									ui.Text(c.Key("lcp-host-"+strconv.Itoa(i)), hostName).FontSize(12).TextColor(p.TextSecondary).SingleLine()
								})
								ui.Text(c.Key("lcp-path-"+strconv.Itoa(i)), src.Path).FontSize(11.5).Font("monospace").TextColor(p.TextMuted).SingleLine().Tooltip(src.Path)
							})
							if appBtn(c, p, "lcp-del-"+strconv.Itoa(i), "移除", btnOpts{kind: btnDanger, small: true, icon: iconTrash}).Clicked() {
								dropLogSrc = append(dropLogSrc, src)
							}
						})
					}
				})
			}
			if len(a.detail.logSources) > 3 {
				ui.Scroll(c.Key("lcp-scroll")).FillWidth().Height(150).Children(list)
			} else {
				list()
			}
			for _, removed := range dropLogSrc {
				a.removeLogSource(removed)
			}
		}

		ui.Box(c.Key("lcp-divider")).FillWidth().Height(1).Background(p.Divider)

		// 新增日志源
		if len(options) == 0 {
			ui.Text(c.Key("lcp-nohost"), "请先在「主机管理」中添加主机。").FontSize(12.5).TextColor(p.TextMuted)
			return
		}
		ui.Row(c.Key("lcp-add-row")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Select(c.Key("lcp-host-select"), &a.detail.newLogHost, options).Width(210)
			ui.TextInput(c.Key("lcp-path-input"), &a.detail.newLogPath).Placeholder("远程日志完整路径，例如 /opt/app/logs/app.log").Grow(1).Padding(6, 10).Radius(8)
			browseLabel, browseKind := "浏览", btnSecondary
			if a.detail.browseOpen {
				browseLabel, browseKind = "收起", btnGhost
			}
			if appBtn(c, p, "lcp-browse", browseLabel, btnOpts{kind: browseKind, icon: iconFolder, tip: "从远程服务器目录中选择日志文件"}).Clicked() {
				if a.detail.browseOpen {
					a.closeRemoteBrowser()
				} else if curHost != nil {
					a.openRemoteBrowser(curHost.ID)
				}
			}
			if appBtn(c, p, "lcp-add-btn", "添加", btnOpts{kind: btnPrimary, icon: iconPlus}).Clicked() {
				a.addLogSource()
			}
		})
		ui.Text(c.Key("lcp-tip"), "可直接粘贴远程完整路径，也可以点击「浏览」从服务器目录里挑选日志文件。").FontSize(12).TextColor(p.TextMuted)

		if a.detail.browseOpen && curHost != nil {
			a.remoteBrowser(c, p, curHost)
		}
	})
}

// remoteBrowser 远程服务器文件浏览器：浏览目录、点击文件即填入日志路径。
func (a *App) remoteBrowser(c *ui.Context, p appPalette, host *model.Host) {
	hostTitle := strings.TrimSpace(host.Name)
	if hostTitle == "" {
		hostTitle = host.Host
	}
	box := p.inset(ui.Column(c.Key("remote-browser"))).FillWidth().Radius(10).Border(1, p.Border).Background(p.Inset).Padding(10, 12).Gap(8)
	box.Children(func() {
		// 标题行
		ui.Row(c.Key("rb-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, iconFolder).FontSize(14).TextColor(p.AccentTextSoft)
			ui.Text(c.Key("rb-title"), "远程服务器文件").FontSize(12.5).Bold().TextColor(p.TextSecondary)
			chip(c, "rb-host", hostTitle, p.TextSecondary, p.Control, false)
			ui.Box(c.Key("rb-spacer")).Grow(1)
			if a.detail.browseLoading {
				ui.Text(c.Key("rb-loading-head"), "读取中…").FontSize(12).TextColor(p.TextMuted)
			}
			if appBtn(c, p, "rb-refresh", "刷新", btnOpts{kind: btnGhost, icon: iconRefresh, small: true, tip: "重新读取当前目录"}).Clicked() {
				a.browseRemoteDir(host.ID, a.detail.browsePath)
			}
			if appBtn(c, p, "rb-close", "收起", btnOpts{kind: btnGhost, small: true, tip: "收起文件浏览器"}).Clicked() {
				a.closeRemoteBrowser()
			}
		})
		// 路径栏：可手动输入目录后点击「前往」
		ui.Row(c.Key("rb-path-row")).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.TextInput(c.Key("rb-dir-input"), &a.detail.browseInput).Grow(1).Padding(5, 9).Radius(8).Placeholder("远程目录，例如 /opt/app/logs")
			if appBtn(c, p, "rb-go", "前往", btnOpts{kind: btnSecondary, small: true, tip: "读取输入的远程目录"}).Clicked() {
				a.browseRemoteDir(host.ID, a.detail.browseInput)
			}
			if appBtn(c, p, "rb-up", "上一级", btnOpts{kind: btnSecondary, small: true, icon: iconArrowUp, tip: "返回上一级目录"}).Clicked() {
				parent := path.Dir(strings.TrimSuffix(a.detail.browsePath, "/"))
				if parent == "." || parent == "" {
					parent = "/"
				}
				a.browseRemoteDir(host.ID, parent)
			}
		})
		// 文件列表（固定高度，避免目录内容过多把页面撑坏）
		ui.Column(c.Key("rb-list-box")).FillWidth().Height(196).Background(p.Surface).Border(1, p.Border).Radius(8).Children(func() {
			switch {
			case a.detail.browseLoading:
				ui.Column(c.Key("rb-state-loading")).Fill().Center().Children(func() {
					ui.Text(c.Key("rb-loading"), "正在读取远程目录…").FontSize(12.5).TextColor(p.TextMuted)
				})
			case a.detail.browseErr != "":
				ui.Column(c.Key("rb-state-err")).Fill().Center().Gap(8).Padding(12).Children(func() {
					ui.Text(c.Key("rb-err"), a.detail.browseErr).FontSize(12.5).TextColor(p.DangerText)
					if appBtn(c, p, "rb-retry", "重试", btnOpts{kind: btnSecondary, small: true, icon: iconRefresh}).Clicked() {
						a.browseRemoteDir(host.ID, a.detail.browsePath)
					}
				})
			case len(a.detail.browseEntries) == 0:
				ui.Column(c.Key("rb-state-empty")).Fill().Center().Children(func() {
					ui.Text(c.Key("rb-empty"), "该目录为空").FontSize(12.5).TextColor(p.TextMuted)
				})
			default:
				entries := a.detail.browseEntries
				ui.List(c.Key("rb-list"), nil, len(entries), func(i int) {
					e := entries[i]
					row := ui.ButtonBase(c.Key("rb-item-"+strconv.Itoa(i))).FillWidth().Padding(5, 8).Radius(6).Gap(8).AlignItems(ui.Center).
						Background(ui.Transparent).Border(1, ui.Transparent).Label(e.Name).Tooltip(e.Path)
					if row.Pressed() {
						row.Background(p.ControlPressed)
					} else if row.Hovered() {
						row.Background(p.ControlHover)
					}
					row.Children(func() {
						if e.IsDir {
							ui.Icon(c, iconFolder).FontSize(13).TextColor(p.AccentTextSoft)
							ui.Text(c.Key("rb-name-"+strconv.Itoa(i)), e.Name).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
							ui.Icon(c, iconChevron).FontSize(12).TextColor(p.TextMuted)
						} else {
							isLog := strings.HasSuffix(strings.ToLower(e.Name), ".log")
							icCol := p.TextMuted
							if isLog {
								icCol = p.AccentTextSoft
							}
							ui.Icon(c, iconFile).FontSize(13).TextColor(icCol)
							ui.Text(c.Key("rb-name-"+strconv.Itoa(i)), e.Name).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine()
							ui.Text(c.Key("rb-size-"+strconv.Itoa(i)), humanBytes(e.Size)).FontSize(11).TextColor(p.TextMuted).Shrink(0)
							if isLog {
								chip(c, "rb-log-"+strconv.Itoa(i), "LOG", p.AccentTextSoft, p.AccentSoft, false)
							}
						}
					})
					if row.Clicked() {
						if e.IsDir {
							a.browseRemoteDir(host.ID, e.Path)
						} else {
							a.detail.newLogPath = e.Path
							a.closeRemoteBrowser()
							a.toast("已选择日志文件: "+e.Path, true)
						}
					}
				})
			}
		})
		ui.Text(c.Key("rb-tip"), "点击文件夹进入下一级，点击文件即填入日志路径。").FontSize(11.5).TextColor(p.TextMuted)
	})
}

// openRemoteBrowser 打开远程文件浏览器：若路径框已有内容，从它所在目录开始。
func (a *App) openRemoteBrowser(hostID string) {
	start := "/"
	if p := strings.TrimSpace(a.detail.newLogPath); p != "" {
		p = strings.ReplaceAll(p, "\\", "/")
		if strings.HasSuffix(p, "/") {
			start = normalizeRemoteDir(p)
		} else {
			start = normalizeRemoteDir(path.Dir(p))
		}
	}
	a.browseRemoteDir(hostID, start)
}

// browseRemoteDir 读取指定远程目录；结果通过 RemoteDirListed 事件回到详情页状态。
func (a *App) browseRemoteDir(hostID, dir string) {
	dir = normalizeRemoteDir(dir)
	a.detail.browseOpen = true
	a.detail.browseHostID = hostID
	a.detail.browsePath = dir
	a.detail.browseInput = dir
	a.detail.browseEntries = nil
	// 保留 ListState 内部绑定与滚动状态；目录切换只替换条目，不重建框架状态。
	a.detail.browseLoading = true
	a.detail.browseErr = ""
	a.send(&events.ListRemoteDirCmd{HostID: hostID, Path: dir})
}

// closeRemoteBrowser 收起远程文件浏览器并清理临时列表状态。
func (a *App) closeRemoteBrowser() {
	a.detail.browseOpen = false
	a.detail.browseHostID = ""
	a.detail.browsePath = ""
	a.detail.browseInput = ""
	a.detail.browseEntries = nil
	a.detail.browseLoading = false
	a.detail.browseErr = ""
}

// normalizeRemoteDir 规范化远程目录路径（POSIX 风格，始终以 / 开头）。
func normalizeRemoteDir(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if p == "." || p == "" {
		return "/"
	}
	return p
}

// openTail 打开一个远程日志源：若已打开则直接切换过去，否则新增标签并发送 StartTailCmd。
func (a *App) openTail(ls model.LogSource) {
	h := a.hostSnapshot(ls.HostID)
	if h == nil {
		a.toast("日志源对应的主机不存在（可能已被删除）", false)
		return
	}
	resolved := resolveTailPath(*h, ls.Path)
	// 已打开过同一 (host, path)：直接切过去，避免重复建立 tail 连接
	for i, tt := range a.detail.openTails {
		if tt.HostID == h.ID && tt.Path == resolved {
			a.selectLogView(i + 1)
			return
		}
	}
	a.detail.openTails = append(a.detail.openTails, detailLogTab{HostID: h.ID, Path: resolved})
	a.detail.revealLogTab = true
	a.selectLogView(len(a.detail.openTails))
	path := resolved
	a.send(&events.StartTailCmd{HostID: h.ID, Path: &path})
}

// closeTailTab 关闭指定远程日志标签：发送 StopTailCmd 并清理本地缓存。
func (a *App) closeTailTab(target detailLogTab) {
	idx := -1
	for i, ot := range a.detail.openTails {
		if ot.HostID == target.HostID && ot.Path == target.Path {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	tt := a.detail.openTails[idx]
	path := tt.Path
	a.send(&events.StopTailCmd{HostID: tt.HostID, Path: &path})

	// 从打开列表中移除
	a.detail.openTails = append(a.detail.openTails[:idx], a.detail.openTails[idx+1:]...)
	// 修正当前选中下标
	if a.detail.logView == idx+1 {
		a.selectLogView(0)
	} else if a.detail.logView > idx+1 {
		a.detail.logView--
	}
	// 释放该流对应的本地缓存
	key := detailTailKey(tt.HostID, tt.Path)
	a.logMu.Lock()
	delete(a.tailLines, key)
	delete(a.tailActive, key)
	a.logMu.Unlock()
}

// addLogSource 把“主机 + 路径”添加为该配置的日志源并持久化。
func (a *App) addLogSource() {
	if a.writeBlocked() {
		return
	}
	hosts := a.snapshotHosts()
	h := a.findHostByLabel(hosts, a.detail.newLogHost)
	path := strings.TrimSpace(a.detail.newLogPath)
	if h == nil {
		a.toast("请选择主机", false)
		return
	}
	if path == "" {
		a.toast("请填写日志文件路径", false)
		return
	}
	// 去重
	for _, ls := range a.detail.logSources {
		if ls.HostID == h.ID && strings.TrimSpace(ls.Path) == path {
			a.toast("该日志源已存在", false)
			return
		}
	}
	next := make([]model.LogSource, 0, len(a.detail.logSources)+1)
	next = append(next, a.detail.logSources...)
	next = append(next, model.LogSource{HostID: h.ID, Path: path})
	if err := a.store.SaveLogSources(a.detail.cfg.ID, next); err != nil {
		a.toast("保存日志源失败: "+err.Error(), false)
		return
	}
	a.detail.logSources = next
	a.detail.newLogPath = ""
	a.toast("日志源已添加", true)
}

// removeLogSource 移除匹配的日志源并持久化；若对应 tail 已打开则一并关闭。
func (a *App) removeLogSource(removed model.LogSource) {
	if a.writeBlocked() {
		return
	}
	idx := -1
	for i, ls := range a.detail.logSources {
		if ls.HostID == removed.HostID && ls.Path == removed.Path {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	next := make([]model.LogSource, 0, len(a.detail.logSources)-1)
	next = append(next, a.detail.logSources[:idx]...)
	next = append(next, a.detail.logSources[idx+1:]...)
	if err := a.store.SaveLogSources(a.detail.cfg.ID, next); err != nil {
		a.toast("移除日志源失败: "+err.Error(), false)
		return
	}
	a.detail.logSources = next

	// 关闭指向该日志源的已打开标签（从后往前关，避免下标错位）
	if h := a.hostSnapshot(removed.HostID); h != nil {
		resolved := resolveTailPath(*h, removed.Path)
		for i := len(a.detail.openTails) - 1; i >= 0; i-- {
			tt := a.detail.openTails[i]
			if tt.HostID == removed.HostID && tt.Path == resolved {
				a.closeTailTab(a.detail.openTails[i])
			}
		}
	}
	a.toast("日志源已移除", true)
}

// logToolbar 日志控制行：过滤输入框 + 自动滚动 + [最新] [暂停/继续] [下载] [清屏]。
func (a *App) logToolbar(c *ui.Context, p appPalette) {
	ui.Row(c.Key("log-toolbar")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		// 过滤框
		ui.TextInput(c.Key("log-filter"), &a.detail.filter).Placeholder("过滤日志行…").Width(280).Padding(6, 10).Radius(8)

		// 自动滚动开关
		ui.Checkbox(c.Key("log-follow"), &a.detail.autoScroll, "自动滚动")

		// 最新：恢复自动滚动、取消暂停并滚到底部
		if appBtn(c, p, "log-latest", "最新", btnOpts{kind: btnSecondary, small: true, tip: "跳到最新日志"}).Clicked() {
			a.detail.autoScroll = true
			a.detail.paused = false
			a.detail.pausedAt = 0
			a.logList.ScrollToEnd()
		}

		// 暂停 / 继续
		pauseLabel := "暂停"
		if a.detail.paused {
			pauseLabel = "继续"
		}
		if appBtn(c, p, "log-pause", pauseLabel, btnOpts{kind: btnSecondary, small: true, tip: "暂停时冻结当前显示的日志行数，不丢失后续日志"}).Clicked() {
			if a.detail.paused {
				a.detail.paused = false
				a.detail.pausedAt = 0
				a.detail.autoScroll = true
				a.logList.ScrollToEnd()
			} else {
				a.detail.paused = true
				a.detail.autoScroll = false
				// 记录当前（过滤后）可见行数，暂停期间最多只显示这么多行
				a.detail.pausedAt = len(a.filterLogLines(a.rawLogLines(), a.detail.filter))
			}
		}

		// 下载：把当前（过滤后）日志导出到数据目录 exports/ 下
		if appBtn(c, p, "log-download", "下载", btnOpts{kind: btnSecondary, icon: iconDownload, small: true, tip: "导出当前显示的日志到文件"}).Clicked() {
			a.exportLogs()
		}

		// 清屏：清空当前子标签的本地日志缓存（远程 tail 流保持连接）
		if appBtn(c, p, "log-clear", "清屏", btnOpts{kind: btnGhost, icon: iconTrash, small: true, tip: "清空当前日志显示"}).Clicked() {
			a.clearLogs()
		}

		ui.Box(c.Key("log-toolbar-spacer")).Grow(1)

		// 选区自动复制提示
		if a.detail.selHint != "" {
			chip(c, "log-sel-hint", a.detail.selHint, p.SuccessText, p.SuccessSoft, false)
		}

		// 暂停时给出明显提示
		if a.detail.paused {
			chip(c, "log-paused-hint", "已暂停", p.WarningText, p.WarningSoft, true)
		}
	})
}

// exportLogs 导出当前子标签的（过滤后）日志到 DataDir/exports/ 下。
func (a *App) exportLogs() {
	lines := a.filterLogLines(a.rawLogLines(), a.detail.filter)
	if len(lines) == 0 {
		a.toast("当前没有可导出的日志", false)
		return
	}
	dir := filepath.Join(a.be.Deps.DataDir, "exports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		a.toast("创建导出目录失败: "+err.Error(), false)
		return
	}
	name := fmt.Sprintf("%s-%s.log", sanitizeFileName(a.currentLogLabel()), time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l.Text)
		sb.WriteString("\r\n")
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		a.toast("写日志文件失败: "+err.Error(), false)
		return
	}
	a.toast("日志已导出: "+path, true)
}

// sanitizeFileName 把标签里的非法文件名字符替换成下划线。
func sanitizeFileName(s string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_", " ", "_")
	return replacer.Replace(s)
}

// clearLogs 清空当前子标签的本地日志缓存。
func (a *App) clearLogs() {
	if a.detail.logView == 0 {
		if a.detail.runID == "" {
			a.toast("当前没有日志", false)
			return
		}
		a.logMu.Lock()
		delete(a.logs, a.detail.runID)
		// 标记为已加载，防止下一帧又从文件里读回来
		a.logLoaded[a.detail.runID] = true
		a.logMu.Unlock()
	} else {
		idx := a.detail.logView - 1
		if idx < 0 || idx >= len(a.detail.openTails) {
			return
		}
		tt := a.detail.openTails[idx]
		a.logMu.Lock()
		delete(a.tailLines, detailTailKey(tt.HostID, tt.Path))
		a.logMu.Unlock()
	}
	a.detail.paused = false
	a.detail.pausedAt = 0
	a.toast("日志已清屏", true)
}

// logViewport 日志显示区：虚拟化 List，等宽字体按级别着色；自动跟随底部；空状态给出引导文案。
func (a *App) logViewport(c *ui.Context, t *ui.Theme, p appPalette) {
	// 登记当前正在查看的日志目标：只有目标匹配的日志事件才会触发重绘。
	if a.detail.logView == 0 {
		if a.detail.runID != "" && a.runOwnedByCurrentConfig(a.detail.runID) {
			a.setLogViewTarget(logViewRun, a.detail.runID)
		}
	} else if idx := a.detail.logView - 1; idx >= 0 && idx < len(a.detail.openTails) {
		tt := a.detail.openTails[idx]
		a.setLogViewTarget(logViewTail, detailTailKey(tt.HostID, tt.Path))
	}

	lines := a.filterLogLines(a.rawLogLines(), a.detail.filter)
	// 暂停时冻结在暂停那一刻的行数（只截断不丢失：恢复后能继续看到全部）
	if a.detail.paused && a.detail.pausedAt >= 0 && a.detail.pausedAt < len(lines) {
		lines = lines[:a.detail.pausedAt]
	}

	// 自动滚动：仅在“自动滚动开启且未暂停”时跟随底部
	a.logList.FollowEnd = a.detail.autoScroll && !a.detail.paused

	// 空状态提示文案
	emptyHint := "等待日志输出…"
	if a.detail.logView == 0 && a.detail.runID == "" {
		emptyHint = "暂无日志：该配置还没有运行记录，点击上方「部署」开始第一次部署。"
	} else if a.detail.filter != "" {
		emptyHint = "没有匹配“" + a.detail.filter + "”的日志行。"
	}

	view := p.inset(ui.List(c.Key("detail-log-list"), &a.logList, len(lines), func(i int) {
		l := lines[i]
		col := levelColor(t, l.Level)
		// 长日志行允许换行完整展示（不 SingleLine、不截断），避免信息被省略号吞掉。
		ui.Row(c.Key("dl-"+strconv.Itoa(i))).Padding(2, 10).FillWidth().Children(func() {
			ui.Text(c.Key("dl-text-"+strconv.Itoa(i)), l.Text).
				FontSize(12.5).Font("monospace").TextColor(col).FillWidth()
		})
	})).Grow(1).FillWidth().Background(p.Inset).Border(1, p.Border).Radius(10).Padding(10, 8).Children(func() {
		if len(lines) == 0 {
			ui.Row(c.Key("dl-empty-row")).FillWidth().Center().Padding(24, 8).Children(func() {
				ui.Text(c.Key("dl-empty"), emptyHint).FontSize(12.5).TextColor(p.TextMuted)
			})
		}
	})
	// 日志文本支持鼠标拖选；选区变化后自动复制到剪贴板
	view.Selectable()
	a.syncLogSelection(c, view)
}

// selectedLogString 把 MyGo 选区片段拼成可复制的纯文本（跨行以换行连接）。
func selectedLogString(parts []ui.SelectedText) string {
	if len(parts) == 0 {
		return ""
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		rs := []rune(part.Text)
		st, en := part.Start, part.End
		if st < 0 {
			st = 0
		}
		if en > len(rs) {
			en = len(rs)
		}
		if st > en {
			st, en = en, st
		}
		if en > st {
			out = append(out, string(rs[st:en]))
		}
	}
	return strings.Join(out, "\n")
}

// syncLogSelection 监听日志选区：选区稳定约 180ms 后自动写入剪贴板（默认复制），
// 并在工具栏显示“已复制 N 字符”；用户开始选择时自动停止跟随滚动，避免日志跳动打断选择。
func (a *App) syncLogSelection(c *ui.Context, sel ui.Element) {
	text := selectedLogString(sel.SelectedTexts())
	if text == "" {
		if a.detail.selText != "" || a.detail.selCopied != "" || a.detail.selHint != "" {
			a.detail.selText = ""
			a.detail.selCopied = ""
			a.detail.selHint = ""
			a.detail.selAnchor = time.Time{}
			c.Invalidate()
		}
		return
	}
	if text != a.detail.selText {
		a.detail.selText = text
		a.detail.selCopied = ""
		a.detail.selHint = ""
		a.detail.selAnchor = time.Now()
		if a.detail.autoScroll {
			a.detail.autoScroll = false
			c.Invalidate()
		}
		// 等用户停止拖选后再生效，避免拖动过程中反复写剪贴板
		c.After(180 * time.Millisecond)
		return
	}
	if text != a.detail.selCopied && !a.detail.selAnchor.IsZero() {
		// 计时到达（或定时器略早触发时补排一次）后写入剪贴板，默认复制
		if wait := 180*time.Millisecond - time.Since(a.detail.selAnchor); wait > 0 {
			c.After(wait)
			return
		}
		c.WriteClipboard(text)
		a.detail.selCopied = text
		a.detail.selHint = fmt.Sprintf("已复制 %d 字符", utf8.RuneCountInString(text))
		c.Invalidate()
	}
}
