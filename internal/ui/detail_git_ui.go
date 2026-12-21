// detail_git_ui.go 配置详情「Git 拉取与分支」分组（Iter 12，见 docs/ui-design.md 10.6）。
package ui

import (
	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// detailGitSection 渲染配置详情页签中的 Git 同步设置（位于项目目录之后、构建之前）。
func (a *App) detailGitSection(c *ui.Context, t *ui.Theme, p appPalette) {
	f := &a.detail.form
	box := p.inset(ui.Column(c.Key("dc-git"))).FillWidth().Padding(12, 14).Gap(10)
	box.Children(func() {
		// 标题行：分组标题 + 「可选」chip
		ui.Row(c.Key("dc-git-head")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("dc-git-title"), "Git 拉取与分支").FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
			chip(c, "dc-git-optional", "可选", p.TextSecondary, p.NeutralSoft, false)
		})
		ui.Checkbox(c.Key("cfg-git-enabled"), &f.GitEnabled, "构建前同步 Git（拉取远端并切换到指定分支后再构建）")

		if !f.GitEnabled {
			ui.Text(c.Key("dc-git-off-hint"), "未启用：直接使用项目目录当前工作区构建").FontSize(11.5).TextColor(p.TextMuted)
			return
		}

		// 远端名称 + 默认分支
		ui.Row(c.Key("dc-git-row1")).FillWidth().AlignItems(ui.Start).Gap(16).Children(func() {
			formCol(c, p, "dc-git-f-remote", "远端名称", "", func() ui.Element {
				return ui.TextInput(c.Key("cfg-git-remote"), &f.GitRemote).Placeholder("origin").Width(220).Font("monospace").Padding(7, 10).Radius(8)
			}).Grow(0)
			formCol(c, p, "dc-git-f-branch", "默认分支", "", func() ui.Element {
				return ui.TextInput(c.Key("cfg-git-branch"), &f.GitBranch).Placeholder("main").Width(220).Font("monospace").Padding(7, 10).Radius(8)
			}).Grow(0)
			ui.Box(c.Key("dc-git-row1-sp")).Grow(1)
		})
		if a.detail.gitErrRemote != "" {
			ui.Text(c.Key("cfg-git-err-remote"), a.detail.gitErrRemote).FontSize(11.5).TextColor(p.DangerText)
		}
		if a.detail.gitErrBranch != "" {
			ui.Text(c.Key("cfg-git-err-branch"), a.detail.gitErrBranch).FontSize(11.5).TextColor(p.DangerText)
		}

		// 允许远程指令指定分支
		ui.Checkbox(c.Key("cfg-git-allow-override"), &f.GitAllowBranchOverride,
			"允许远程指令指定分支（开启后可在飞书/钉钉指令中写：打包 cmdb feature/x）")

		// 拉取超时
		ui.Row(c.Key("dc-git-row2")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c.Key("cfg-git-timeout-l"), "拉取超时").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
			ui.TextInput(c.Key("cfg-git-timeout"), &f.GitTimeout).Width(100).Font("monospace").Padding(7, 10).Radius(8)
			ui.Text(c.Key("cfg-git-timeout-u"), "秒").FontSize(12.5).TextColor(p.TextSecondary).Shrink(0)
		})
		if a.detail.gitErrTimeout != "" {
			ui.Text(c.Key("cfg-git-err-timeout"), a.detail.gitErrTimeout).FontSize(11.5).TextColor(p.DangerText)
		}

		// 说明文案
		hint := func(key, text string) {
			ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
				ui.Icon(c, iconInfo).FontSize(13).TextColor(p.TextMuted).Shrink(0).Padding(1, 0, 0, 0)
				ui.Text(c, text).FontSize(11.5).TextColor(p.TextMuted).LineHeight(1.5).Grow(1)
			})
		}
		hint("dc-git-hint1", "需要本机已安装 Git 并配置好凭据（SSH 密钥 / credential helper）。工作区有未提交修改或本地分支与远端分叉时，本次运行会失败并提示人工处理；不会自动 reset、stash 或强制推送。")
		def := f.GitBranch
		if def == "" {
			def = "main"
		}
		hint("dc-git-hint2", "远程指令示例：打包 cmdb main　　当前配置默认分支："+def)
	})
}

// currentDetailRunGitSummary 当前正在查看的运行的 Git 摘要（未启用或未找到时返回空串）。
func (a *App) currentDetailRunGitSummary() string {
	id := a.detail.runID
	if id == "" {
		return ""
	}
	for _, r := range a.detail.runs {
		if r.ID == id {
			return gitSummaryLine(r)
		}
	}
	if a.store != nil {
		if r, err := a.store.GetRun(id); err == nil && r != nil {
			return gitSummaryLine(*r)
		}
	}
	return ""
}

// gitSummaryLine 运行记录/日志开头的 Git 摘要（未启用 Git 时返回空串）。
func gitSummaryLine(run model.DeployRun) string {
	if run.Branch == "" && run.CommitSHA == "" {
		return ""
	}
	sha := run.CommitSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	line := "分支：" + run.Branch
	if sha != "" {
		line += " · 提交：" + sha
	}
	return line
}
