package ui

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/gitsync"
)

// detailGitBranchSelectWidth 动作栏分支下拉宽度：足够显示常见分支名，又不挤压执行按钮。
const detailGitBranchSelectWidth = 168

// loadDetailGitBranch 异步读取项目目录的 Git 分支（只读、短超时）。
// 读取需要启动多个 git 子进程，在 Windows 上可能阻塞数百毫秒到 1 秒以上；
// 因此不能在 UI 主线程同步等待：先标记“读取中”立即返回，后台完成后通过 a.post 回填。
// 若期间又发起了新的读取、关闭了详情页或切换了配置/目录，则丢弃过期结果。
func (a *App) loadDetailGitBranch(projectDir string) {
	dir := strings.TrimSpace(projectDir)
	a.detailGitSeq++
	seq := a.detailGitSeq
	a.detail.gitDir = dir
	a.detail.gitRepo = false
	a.detail.gitBranch = ""
	a.detail.gitBranches = nil
	a.detail.gitBranchErr = ""
	a.detail.gitBranchBusy = false
	a.detail.gitBranchTarget = ""
	a.detail.gitBranchLoading = false
	if dir == "" {
		return
	}
	a.detail.gitBranchLoading = true
	cfgID := a.detail.cfg.ID
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		bl, err := gitsync.ListBranches(ctx, dir)
		cancel()
		a.post(func() {
			if a.detailGitSeq != seq || !a.detail.gitBranchLoading || !a.detailOpen || a.detail.cfg.ID != cfgID || a.detail.gitDir != dir {
				return
			}
			a.detail.gitBranchLoading = false
			if err != nil {
				a.detail.gitBranchErr = err.Error()
			} else {
				a.detail.gitRepo = true
				a.detail.gitBranch = bl.Current
				a.detail.gitBranches = bl.Branches
			}
			a.invalidate()
		})
	}()
}

// detailBranchTargetDir 返回刷新分支时要读取的目录：配置详情页优先使用当前输入框，
// 其它页签回退到已保存配置的项目目录。
func (a *App) detailBranchTargetDir() string {
	if a.detail.tab == 1 {
		if d := strings.TrimSpace(a.detail.form.ProjectDir); d != "" {
			return d
		}
	}
	return strings.TrimSpace(a.detail.cfg.ProjectDir)
}

// detailBranchOptions 分支下拉选项：确保当前分支总在首位且不重复。
func (a *App) detailBranchOptions() []string {
	cur := strings.TrimSpace(a.detail.gitBranch)
	out := make([]string, 0, len(a.detail.gitBranches)+1)
	if cur != "" {
		out = append(out, cur)
	}
	for _, b := range a.detail.gitBranches {
		if b != "" && b != cur {
			out = append(out, b)
		}
	}
	return out
}

// detailBranchControl 详情页动作栏右侧的 Git 分支展示与切换控件。
func (a *App) detailBranchControl(c *ui.Context, p appPalette) {
	targetDir := a.detailBranchTargetDir()
	if targetDir == "" && a.detail.gitDir == "" && !a.detail.gitRepo {
		return
	}
	// 后台读取分支期间展示占位状态，避免先闪一下“非 Git 仓库”再变成分支下拉。
	if a.detail.gitBranchLoading {
		ui.Row(c.Key("dh-branch-row")).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c.Key("dh-branch-icon"), iconBranch).FontSize(13).TextColor(p.TextMuted)
			ui.Text(c.Key("dh-branch-loading"), "读取分支中…").FontSize(12).TextColor(p.TextMuted).SingleLine()
		})
		return
	}
	// 非 Git 仓库：给出轻量提示，同时保留刷新入口（目录初始化 git 后可重新读取）。
	if !a.detail.gitRepo {
		row := ui.Row(c.Key("dh-branch-row")).AlignItems(ui.Center).Gap(6)
		tip := a.detail.gitBranchErr
		if tip == "" {
			tip = "项目目录不是 Git 仓库"
		}
		row.Tooltip(tip)
		row.Children(func() {
			ui.Icon(c.Key("dh-branch-icon"), iconBranch).FontSize(13).TextColor(p.TextMuted)
			ui.Text(c.Key("dh-branch-none"), "非 Git 仓库").FontSize(12).TextColor(p.TextMuted).Shrink(0)
			if appBtn(c, p, "dh-branch-refresh", "", btnOpts{kind: btnGhost, small: true, icon: iconRefresh, tip: "重新读取项目目录的 Git 分支"}).Clicked() {
				a.loadDetailGitBranch(a.detailBranchTargetDir())
				a.invalidate()
			}
		})
		return
	}

	ui.Row(c.Key("dh-branch-row")).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Icon(c.Key("dh-branch-icon"), iconBranch).FontSize(13).TextColor(p.TextMuted)
		ui.Text(c.Key("dh-branch-label"), "分支").FontSize(12).TextColor(p.TextMuted).Shrink(0)
		if a.detail.gitBranchBusy {
			ui.Text(c.Key("dh-branch-busy"), "切换中… "+a.detail.gitBranchTarget).FontSize(12).TextColor(p.TextSecondary).SingleLine()
			return
		}
		cur := a.detail.gitBranch
		pick := cur
		options := a.detailBranchOptions()
		if len(options) > 0 {
			sel := ui.Select(c.Key("dh-branch-select"), &pick, options).Width(detailGitBranchSelectWidth)
			sel.Tooltip("当前项目目录的 Git 分支，切换将执行 git checkout")
			if pick != cur {
				a.switchDetailBranch(pick)
			}
		} else {
			ui.Text(c.Key("dh-branch-empty"), "无分支").FontSize(12).TextColor(p.TextMuted)
		}
		if appBtn(c, p, "dh-branch-refresh", "", btnOpts{kind: btnGhost, small: true, icon: iconRefresh, tip: "刷新 Git 分支列表"}).Clicked() {
			a.loadDetailGitBranch(a.detailBranchTargetDir())
			a.invalidate()
		}
	})
}

// switchDetailBranch 异步切换项目目录的本地 Git 分支；完成后刷新分支列表并提示结果。
func (a *App) switchDetailBranch(target string) {
	target = strings.TrimSpace(target)
	if target == "" || target == a.detail.gitBranch || a.detail.gitBranchBusy {
		a.invalidate()
		return
	}
	if err := gitsync.ValidateBranch(target); err != nil {
		a.toast(err.Error(), false)
		a.invalidate()
		return
	}
	dir := strings.TrimSpace(a.detail.gitDir)
	if dir == "" {
		return
	}
	detailID := a.detail.cfg.ID
	a.detail.gitBranchBusy = true
	a.detail.gitBranchTarget = target
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		local, err := gitsync.CheckoutBranch(ctx, dir, target, 30*time.Second)
		cancel()
		var bl gitsync.BranchList
		var listErr error
		if err == nil {
			lctx, lcancel := context.WithTimeout(context.Background(), 5*time.Second)
			bl, listErr = gitsync.ListBranches(lctx, dir)
			lcancel()
		}
		a.post(func() {
			if !a.detailOpen || a.detail.cfg.ID != detailID || a.detail.gitDir != dir {
				return
			}
			a.detail.gitBranchBusy = false
			a.detail.gitBranchTarget = ""
			if err != nil {
				a.toast("切换分支失败："+err.Error(), false)
				return
			}
			if listErr == nil {
				a.detail.gitRepo = true
				a.detail.gitBranch = bl.Current
				a.detail.gitBranches = bl.Branches
			} else {
				a.detail.gitBranch = local
				if !containsString(a.detail.gitBranches, local) {
					a.detail.gitBranches = append([]string{local}, a.detail.gitBranches...)
				}
			}
			a.toast("已切换到分支「"+local+"」", true)
		})
	}()
}
