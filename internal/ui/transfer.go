package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/transfer"
)

// dataTransferKind 区分导入导出的数据类别。
type dataTransferKind string

const (
	transferConfigs  dataTransferKind = "configs"
	transferHosts    dataTransferKind = "hosts"
	transferCommands dataTransferKind = "commands"
)

// popoverMenu 渲染「⋯ / 更多」按钮并挂一个下拉菜单；items 中每项为（文案, 图标, 回调）。
// 菜单面板由 ui.PopoverBase 绘制在浮层里，点击外部 / Esc 自动关闭。
func popoverMenu(c *ui.Context, p appPalette, key string, open *bool, items []menuDef, tip string) ui.Element {
	anchor := appBtn(c, p, "more-btn-"+key, "更多", btnOpts{kind: btnGhost, small: true, tip: tip})
	ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		panel.Background(p.Surface).Border(1, p.Border).Radius(10).Shadow(0, 6, 18, 0, p.Shadow).Padding(6).Gap(2).MinWidth(150)
		panel.Children(func() {
			for _, it := range items {
				it := it
				b := ui.ButtonBase(c.Key("menu-item-" + key + "-" + it.label)).Padding(6, 10).Radius(6).Gap(8).
					AlignItems(ui.Center).FillWidth().Background(ui.Transparent).TextColor(p.Text)
				if b.Pressed() {
					b.Background(p.ControlPressed)
				} else if b.Hovered() {
					b.Background(p.ControlHover)
				}
				if it.danger {
					b.TextColor(p.DangerText)
					if b.Hovered() {
						b.Background(p.DangerSoft)
					}
				}
				b.Children(func() {
					if it.icon != nil {
						ui.Icon(c, it.icon).FontSize(13)
					}
					ui.Text(c, it.label).FontSize(12.5).SingleLine().Grow(1)
				})
				if b.Clicked() {
					*open = false
					it.fn()
				}
			}
		})
	})
	return anchor
}

// menuDef 下拉菜单一项。
type menuDef struct {
	label  string
	icon   *ui.SVG
	danger bool
	fn     func()
}

// transferButtons 在对应页面渲染“导入 / 导出”两个小按钮。
func (a *App) transferButtons(c *ui.Context, p appPalette, kind dataTransferKind) {
	labels := map[dataTransferKind]struct{ importLabel, exportLabel string }{
		transferConfigs:  {"导入配置", "导出配置"},
		transferHosts:    {"导入主机", "导出主机"},
		transferCommands: {"导入命令", "导出命令"},
	}
	label := labels[kind]

	ui.Row(c.Key("transfer-" + kind)).Gap(6).AlignItems(ui.Center).Children(func() {
		if appBtn(c, p, "transfer-import-"+kind, label.importLabel, btnOpts{
			kind:  btnSecondary,
			icon:  iconArrowUp,
			small: true,
			tip:   "从 JSON 文件合并导入",
		}).Clicked() {
			a.importData(kind)
		}
		if appBtn(c, p, "transfer-export-"+kind, label.exportLabel, btnOpts{
			kind:  btnSecondary,
			icon:  iconDownload,
			small: true,
			tip:   "导出为 JSON 文件",
		}).Clicked() {
			a.exportData(kind)
		}
	})
}

// exportData 按类别调用 transfer 层生成 JSON，并通过保存对话框落盘。
func (a *App) exportData(kind dataTransferKind) {
	var data []byte
	var err error
	defaultName := "deploy-toolkit.json"
	switch kind {
	case transferConfigs:
		data, err = transfer.ExportConfigs(a.store)
		defaultName = fmt.Sprintf("deploy-configs-%s.json", time.Now().Format("20060102-150405"))
	case transferHosts:
		data, err = transfer.ExportHosts(a.store)
		defaultName = fmt.Sprintf("deploy-hosts-%s.json", time.Now().Format("20060102-150405"))
	case transferCommands:
		data, err = transfer.ExportCommands(a.store)
		defaultName = fmt.Sprintf("deploy-commands-%s.json", time.Now().Format("20060102-150405"))
	}
	if err != nil {
		a.toast("导出失败: "+err.Error(), false)
		return
	}

	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      a.win,
		Title:       "导出 JSON",
		DefaultPath: defaultName,
		Filters:     []mygo.FileFilter{{Name: "JSON 文件", Extensions: []string{"json"}}},
	})
	if err != nil {
		a.toast("选择保存位置失败: "+err.Error(), false)
		return
	}
	if path == "" {
		return
	}
	if !strings.HasSuffix(strings.ToLower(path), ".json") {
		path += ".json"
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		a.toast("写入文件失败: "+err.Error(), false)
		return
	}
	a.toast("已导出: "+filepath.Base(path), true)
}

// importData 打开 JSON 文件，按类别合并导入，随后刷新界面快照。
func (a *App) importData(kind dataTransferKind) {
	if a.writeBlocked() {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.win,
		Title:       "选择 JSON 文件",
		ButtonLabel: "导入",
		Filters:     []mygo.FileFilter{{Name: "JSON 文件", Extensions: []string{"json"}}},
	})
	if err != nil {
		a.toast("选择文件失败: "+err.Error(), false)
		return
	}
	if len(paths) == 0 {
		return
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		a.toast("读取文件失败: "+err.Error(), false)
		return
	}

	var sum transfer.Summary
	switch kind {
	case transferConfigs:
		sum, err = transfer.ImportConfigs(a.store, raw)
	case transferHosts:
		sum, err = transfer.ImportHosts(a.store, raw)
	case transferCommands:
		sum, err = transfer.ImportCommands(a.store, raw)
	}
	if err != nil {
		a.toast("导入失败: "+err.Error(), false)
		return
	}
	a.post(a.reloadSnapshots)
	a.toast(importSummaryText(sum, string(kind)), sum.Failed == 0)
}

// importSummaryText 把导入汇总拼成 toast 文案。
func importSummaryText(sum transfer.Summary, kind string) string {
	switch {
	case sum.Failed == 0 && sum.Skipped == 0:
		return fmt.Sprintf("导入完成，共 %d 项", sum.Imported)
	case sum.Failed == 0:
		return fmt.Sprintf("导入 %d 项，跳过 %d 项", sum.Imported, sum.Skipped)
	default:
		return fmt.Sprintf("导入 %d 项，跳过 %d 项，失败 %d 项", sum.Imported, sum.Skipped, sum.Failed)
	}
}
