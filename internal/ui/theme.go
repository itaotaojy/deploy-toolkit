package ui

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
)

// appPalette 是应用级设计令牌（颜色、圆角、描边、阴影）。
// MyGo 默认明暗主题只定义了基础语义色，这里在其上扩展一套更克制、层次更清晰的
// 开发者工具配色：深色为「午夜蓝黑」，浅色为「雾白」；状态色使用低饱和底色 + 高亮文字
// 的柔和胶囊，而不是大面积高饱和填充。
type appPalette struct {
	Dark bool

	Canvas         ui.Color // 页面画布（最底层）
	Surface        ui.Color // 卡片 / 顶栏
	SurfaceHover   ui.Color // 卡片悬停
	Inset          ui.Color // 卡片内嵌区域（路径条、日志预览、分段轨道）
	Input          ui.Color // 输入控件底色（写入 MyGo Theme.Surface）
	Control        ui.Color // 控件底色（次级按钮、胶囊、图标块）
	ControlHover   ui.Color
	ControlPressed ui.Color

	Border       ui.Color // 常规描边
	Divider      ui.Color // 更轻的分隔线
	BorderStrong ui.Color // 悬停描边

	Text          ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color

	Accent         ui.Color
	AccentHover    ui.Color
	AccentPressed  ui.Color
	AccentText     ui.Color
	AccentSoft     ui.Color // 强调色柔和底（选中胶囊、运行中徽章）
	AccentTextSoft ui.Color // 柔和底上的文字
	AccentBorder   ui.Color

	Success     ui.Color
	SuccessSoft ui.Color
	SuccessText ui.Color
	Warning     ui.Color
	WarningSoft ui.Color
	WarningText ui.Color
	Danger      ui.Color
	DangerSoft  ui.Color
	DangerText  ui.Color

	NeutralSoft ui.Color // 中性胶囊底色
	Shadow      ui.Color
	Scrollbar   ui.Color
	Inverse     ui.Color
	InverseText ui.Color

	// 品牌渐变（Logo 方块）
	BrandFrom ui.Color
	BrandTo   ui.Color
}

// paletteFor 返回深色 / 浅色两套设计令牌。
func paletteFor(dark bool) appPalette {
	if dark {
		return appPalette{
			Dark:           true,
			Canvas:         ui.Hex("#0b0e14"),
			Surface:        ui.Hex("#131822"),
			SurfaceHover:   ui.Hex("#171e2a"),
			Inset:          ui.Hex("#0e131c"),
			Input:          ui.Hex("#1c2433"),
			Control:        ui.Hex("#1c2433"),
			ControlHover:   ui.Hex("#253046"),
			ControlPressed: ui.Hex("#2d3a54"),
			Border:         ui.Hex("#232c3d"),
			Divider:        ui.Hex("#1b2331"),
			BorderStrong:   ui.Hex("#364663"),
			Text:           ui.Hex("#eef2f8"),
			TextSecondary:  ui.Hex("#b3bfd1"),
			TextMuted:      ui.Hex("#78859b"),
			Accent:         ui.Hex("#4c8dff"),
			AccentHover:    ui.Hex("#6aa0ff"),
			AccentPressed:  ui.Hex("#3a79ec"),
			AccentText:     ui.Hex("#ffffff"),
			AccentSoft:     ui.RGBA(76, 141, 255, 0.15),
			AccentTextSoft: ui.Hex("#93baff"),
			AccentBorder:   ui.RGBA(76, 141, 255, 0.38),
			Success:        ui.Hex("#34d399"),
			SuccessSoft:    ui.RGBA(52, 211, 153, 0.13),
			SuccessText:    ui.Hex("#4ade80"),
			Warning:        ui.Hex("#fbbf24"),
			WarningSoft:    ui.RGBA(251, 191, 36, 0.13),
			WarningText:    ui.Hex("#fcd34d"),
			Danger:         ui.Hex("#f87171"),
			DangerSoft:     ui.RGBA(248, 113, 113, 0.13),
			DangerText:     ui.Hex("#fb8f8f"),
			NeutralSoft:    ui.RGBA(255, 255, 255, 0.06),
			Shadow:         ui.RGBA(0, 0, 0, 0.35),
			Scrollbar:      ui.RGBA(255, 255, 255, 0.22),
			Inverse:        ui.Hex("#263147"),
			InverseText:    ui.Hex("#f1f5fb"),
			BrandFrom:      ui.Hex("#4c8dff"),
			BrandTo:        ui.Hex("#8b5cf6"),
		}
	}
	// 浅色主题「雾白」：白色卡片浮在冷灰画布上，控件底色略偏冷以示层次；
	// 输入框使用纯白底 + 清晰描边，避免在浅色下显得发灰、像禁用态。
	return appPalette{
		Dark:           false,
		Canvas:         ui.Hex("#f2f4f9"),
		Surface:        ui.Hex("#ffffff"),
		SurfaceHover:   ui.Hex("#f7f9fd"),
		Inset:          ui.Hex("#f5f7fb"),
		Input:          ui.Hex("#ffffff"),
		Control:        ui.Hex("#f3f5fa"),
		ControlHover:   ui.Hex("#e9eef6"),
		ControlPressed: ui.Hex("#dce4f0"),
		Border:         ui.Hex("#d9e0ec"),
		Divider:        ui.Hex("#e8edf4"),
		BorderStrong:   ui.Hex("#b4c1d4"),
		Text:           ui.Hex("#0f172a"),
		TextSecondary:  ui.Hex("#3d4a61"),
		TextMuted:      ui.Hex("#64748b"),
		Accent:         ui.Hex("#3b6ef6"),
		AccentHover:    ui.Hex("#2f5fe3"),
		AccentPressed:  ui.Hex("#254fc7"),
		AccentText:     ui.Hex("#ffffff"),
		AccentSoft:     ui.RGBA(59, 110, 246, 0.10),
		AccentTextSoft: ui.Hex("#1f4fd0"),
		AccentBorder:   ui.RGBA(59, 110, 246, 0.36),
		Success:        ui.Hex("#10b981"),
		SuccessSoft:    ui.RGBA(16, 185, 129, 0.12),
		SuccessText:    ui.Hex("#047857"),
		Warning:        ui.Hex("#d97706"),
		WarningSoft:    ui.RGBA(217, 119, 6, 0.12),
		WarningText:    ui.Hex("#b45309"),
		Danger:         ui.Hex("#dc2626"),
		DangerSoft:     ui.RGBA(220, 38, 38, 0.09),
		DangerText:     ui.Hex("#c81e1e"),
		NeutralSoft:    ui.RGBA(15, 23, 42, 0.06),
		Shadow:         ui.RGBA(15, 23, 42, 0.08),
		Scrollbar:      ui.RGBA(15, 23, 42, 0.30),
		Inverse:        ui.Hex("#111827"),
		InverseText:    ui.Hex("#ffffff"),
		BrandFrom:      ui.Hex("#4c8dff"),
		BrandTo:        ui.Hex("#7c5cf6"),
	}
}

// theme 在每帧开始时把应用设计令牌写入 MyGo 主题（保留系统明暗与字号偏好），
// 让默认控件（输入框、下拉框、勾选框、滚动条等）同步换肤。
// 明暗优先取用户设置（a.themePref：system / light / dark），system 时跟随系统。
func (a *App) theme(c *ui.Context) (*ui.Theme, appPalette) {
	base := c.Theme()
	dark := base.Dark
	switch a.themePref {
	case "dark":
		dark = true
	case "light":
		dark = false
	}
	p := paletteFor(dark)
	th := *base
	th.Dark = dark
	th.Background = p.Canvas
	th.Surface = p.Input
	th.SurfaceHover = p.ControlHover
	th.SurfacePressed = p.ControlPressed
	th.Border = p.Border
	th.Text = p.Text
	th.TextMuted = p.TextMuted
	th.Accent = p.Accent
	th.AccentHover = p.AccentHover
	th.AccentPressed = p.AccentPressed
	th.AccentText = p.AccentText
	th.Danger = p.Danger
	th.Warning = p.Warning
	th.Success = p.Success
	th.Selection = p.Accent.Alpha(0.30)
	th.Focus = p.Accent.Alpha(0.55)
	th.Scrollbar = p.Scrollbar
	th.Inverse = p.Inverse
	th.InverseText = p.InverseText
	th.Radius = 8
	th.Spacing = 4
	c.SetTheme(&th)
	return &th, p
}

// ---------- 通用样式辅助 ----------

// card 卡片外观：表面色 + 1px 描边 + 10px 圆角 + 极轻阴影。
func (p appPalette) card(e ui.Element) ui.Element {
	return e.Background(p.Surface).Border(1, p.Border).Radius(10).Shadow(0, 1, 2, 0, p.Shadow)
}

// cardInteractive 可悬停的卡片。
func (p appPalette) cardInteractive(e ui.Element) ui.Element {
	e = p.card(e)
	if e.Hovered() {
		e.Background(p.SurfaceHover).BorderColor(p.BorderStrong)
	}
	return e
}

// inset 卡片内嵌区域（路径条、日志预览等）。
func (p appPalette) inset(e ui.Element) ui.Element {
	return e.Background(p.Inset).Border(1, p.Divider).Radius(8)
}

// ---------- 按钮 ----------

type btnKind int

const (
	btnPrimary btnKind = iota
	btnSecondary
	btnGhost
	btnDanger // 危险操作：红字、无边框，悬停出现柔和红底
)

type btnOpts struct {
	kind     btnKind
	icon     *ui.SVG
	tip      string
	disabled bool
	small    bool
}

// appBtn 统一按钮：主按钮（强调色填充）、次级按钮（控件底色 + 描边）、
// 幽灵按钮（无底色，仅悬停时出现底色）、危险按钮。
func appBtn(c *ui.Context, p appPalette, key any, label string, o btnOpts) ui.Element {
	bg, hoverBg, pressedBg, fg := p.Control, p.ControlHover, p.ControlPressed, p.Text
	borderC := p.Border
	hoverBorder := p.BorderStrong
	switch o.kind {
	case btnPrimary:
		bg, hoverBg, pressedBg, fg, borderC, hoverBorder = p.Accent, p.AccentHover, p.AccentPressed, p.AccentText, ui.Transparent, ui.Transparent
	case btnGhost:
		bg, hoverBg, pressedBg, fg, borderC, hoverBorder = ui.Transparent, p.ControlHover, p.ControlPressed, p.TextSecondary, ui.Transparent, ui.Transparent
	case btnDanger:
		bg, hoverBg, pressedBg, fg, borderC, hoverBorder = ui.Transparent, p.DangerSoft, p.DangerSoft, p.DangerText, ui.Transparent, ui.Transparent
	}
	vpad, hpad, fs := float32(6), float32(12), float32(13)
	if o.small {
		vpad, hpad, fs = 4, 9, 12.5
	}
	b := ui.ButtonBase(c.Key(key)).Padding(vpad, hpad).Radius(8).Gap(6).AlignItems(ui.Center).
		Background(bg).TextColor(fg).Border(1, borderC).FontSize(fs)
	if o.tip != "" {
		b.Tooltip(o.tip)
	}
	if o.disabled {
		// 禁用态不用整体透明度（浅色下白字会几乎消失），改用低对比中性色
		b.Disabled(true)
		switch o.kind {
		case btnPrimary:
			b.Background(p.Control).TextColor(p.TextMuted).BorderColor(p.Divider)
		case btnSecondary:
			b.Background(p.Inset).TextColor(p.TextMuted).BorderColor(p.Divider)
		default:
			b.Background(ui.Transparent).TextColor(p.TextMuted)
		}
	} else if b.Pressed() {
		b.Background(pressedBg)
	} else if b.Hovered() {
		b.Background(hoverBg)
		if hoverBorder.A > 0 {
			b.BorderColor(hoverBorder)
			if o.kind == btnGhost {
				b.TextColor(p.Text)
			}
		}
	}
	b.Children(func() {
		if o.icon != nil {
			ui.Icon(c, o.icon).FontSize(fs + 1)
		}
		if label != "" {
			ui.Text(c, label).FontSize(fs).SingleLine()
		}
	})
	return b
}

// appIconBtn 仅图标的小方按钮（如密码显隐的眼睛按钮）：36×36，与输入框高度一致。
// active=true 时用强调色柔和底表示“已开启”（例如正在明文显示密码）。
func appIconBtn(c *ui.Context, p appPalette, key any, icon *ui.SVG, tip string, active bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Size(36, 36).Radius(8).AlignItems(ui.Center).Justify(ui.Center).
		Border(1, p.Border).Background(p.Control).TextColor(p.TextSecondary)
	if tip != "" {
		b.Tooltip(tip)
	}
	if active {
		b.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft)
	} else if b.Pressed() {
		b.Background(p.ControlPressed)
	} else if b.Hovered() {
		b.Background(p.ControlHover).BorderColor(p.BorderStrong).TextColor(p.Text)
	}
	b.Children(func() { ui.Icon(c, icon).FontSize(16) })
	return b
}

// pillTab 胶囊式选中按钮（日志子标签、筛选等使用）：选中为强调色柔和底，未选中为控件底色。
func pillTab(c *ui.Context, p appPalette, key any, active bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Padding(5, 12).Radius(8).Gap(6).AlignItems(ui.Center).Border(1, ui.Transparent).FontSize(13)
	if active {
		b.Background(p.AccentSoft).BorderColor(p.AccentBorder).TextColor(p.AccentTextSoft).FontWeight(600)
	} else {
		b.Background(p.Control).BorderColor(p.Border).TextColor(p.TextSecondary)
		if b.Pressed() {
			b.Background(p.ControlPressed)
		} else if b.Hovered() {
			b.Background(p.ControlHover).BorderColor(p.BorderStrong).TextColor(p.Text)
		}
	}
	return b
}

// ---------- 徽章 / 胶囊 ----------

// chip 柔和胶囊：可带状态圆点。
func chip(c *ui.Context, key any, text string, fg, bg ui.Color, dot bool) ui.Element {
	r := ui.Row(c.Key(key)).Padding(3, 9).Radius(999).Background(bg).Gap(5).AlignItems(ui.Center).Shrink(0)
	r.Children(func() {
		if dot {
			ui.Box(c).Size(6, 6).Radius(3).Background(fg)
		}
		ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
	})
	return r
}

// statusStyle 状态 → (文案, 前景色, 底色, 是否带圆点)。
func statusStyle(p appPalette, status string) (string, ui.Color, ui.Color, bool) {
	switch status {
	case "running":
		return "运行中", p.AccentTextSoft, p.AccentSoft, true
	case "queued":
		return "待执行", p.WarningText, p.WarningSoft, true
	case "success", "done":
		return "成功", p.SuccessText, p.SuccessSoft, true
	case "fail", "failed":
		return "失败", p.DangerText, p.DangerSoft, true
	default:
		return "未运行", p.TextMuted, p.NeutralSoft, false
	}
}

// statusIndicator 统一状态表达：6px 圆点 + 文字；运行中用转圈 loading 突出；只有「失败」保留柔和红底，便于第一眼看到。
func statusIndicator(c *ui.Context, p appPalette, key any, status, override string) ui.Element {
	label, fg, bg, _ := statusStyle(p, status)
	if override != "" {
		label = override
	}
	isFail := status == "fail" || status == "failed"
	isRunning := status == "running"
	isQueued := status == "queued"
	r := ui.Row(c.Key(key)).Gap(6).AlignItems(ui.Center).Shrink(0)
	if isFail || isRunning || isQueued {
		r.Padding(2, 8).Radius(999).Background(bg)
	}
	r.Children(func() {
		if isRunning {
			// 明显的转圈 loading：与状态文字同色，尺寸略大于普通圆点。
			ui.Spinner(c).TextColor(fg)
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(fg)
		}
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
	})
	return r
}

// statusColors 卡片头像等元素使用的前景 / 底色组合。
func statusColors(p appPalette, status string) (fg, bg ui.Color) {
	switch status {
	case "running":
		return p.AccentTextSoft, p.AccentSoft
	case "queued":
		return p.WarningText, p.WarningSoft
	case "success", "done":
		return p.SuccessText, p.SuccessSoft
	case "fail", "failed":
		return p.DangerText, p.DangerSoft
	default:
		return p.TextMuted, p.NeutralSoft
	}
}

// tile 36×36 圆角图标块（配置首字母或主机图标）。
func tile(c *ui.Context, p appPalette, key any, letter string, icon *ui.SVG, fg, bg ui.Color) ui.Element {
	b := ui.Box(c.Key(key)).Size(36, 36).Radius(10).Background(bg).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).FontSize(17).TextColor(fg)
		} else {
			ui.Text(c, letter).FontSize(15).Bold().TextColor(fg).SingleLine()
		}
	})
	return b
}

// firstLetter 取名称首个字符（大写），用于配置卡片的字母头像。
func firstLetter(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return string(unicode.ToUpper(r))
	}
	return "?"
}

// ---------- 页面结构 ----------

// pageTitle 页面标题区：主标题 + 副标题说明。
func pageTitle(c *ui.Context, p appPalette, key, title, subtitle string) ui.Element {
	col := ui.Column(c.Key(key)).Gap(4)
	col.Children(func() {
		ui.Text(c.Key(key+"-t"), title).FontSize(20).Bold().TextColor(p.Text).SingleLine()
		if subtitle != "" {
			ui.Text(c.Key(key+"-s"), subtitle).FontSize(12.5).TextColor(p.TextMuted).SingleLine()
		}
	})
	return col
}

// sectionTitle 卡片内分节标题：可选图标 + 标题 + 副说明。
func sectionTitle(c *ui.Context, p appPalette, key, title, subtitle string, icon *ui.SVG) ui.Element {
	row := ui.Row(c.Key(key)).AlignItems(ui.Center).Gap(10).FillWidth()
	row.Children(func() {
		if icon != nil {
			ib := ui.Box(c.Key(key+"-icon")).Size(28, 28).Radius(8).Background(p.Control).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
			ib.Children(func() { ui.Icon(c, icon).FontSize(15).TextColor(p.AccentTextSoft) })
		}
		col := ui.Column(c.Key(key + "-text")).Gap(2).Grow(1)
		col.Children(func() {
			ui.Text(c.Key(key+"-t"), title).FontSize(14.5).Bold().TextColor(p.Text).SingleLine()
			if subtitle != "" {
				ui.Text(c.Key(key+"-s"), subtitle).FontSize(12).TextColor(p.TextMuted).SingleLine()
			}
		})
	})
	return row
}

// emptyState 空状态面板：虚线描边 + 图标 + 标题 + 说明。
func emptyState(c *ui.Context, p appPalette, key string, icon *ui.SVG, title, desc string) ui.Element {
	box := ui.Column(c.Key(key)).Grow(1).FillWidth().Center().Gap(10).Padding(40).
		Background(p.Surface).Border(1, p.Border).Radius(12).BorderStyle(ui.BorderDashed)
	box.Children(func() {
		ib := ui.Box(c.Key(key+"-icon")).Size(48, 48).Radius(14).Background(p.Control).AlignItems(ui.Center).Justify(ui.Center)
		ib.Children(func() { ui.Icon(c, icon).FontSize(24).TextColor(p.TextMuted) })
		ui.Text(c.Key(key+"-t"), title).FontSize(15).FontWeight(600).TextColor(p.Text)
		if desc != "" {
			ui.Text(c.Key(key+"-d"), desc).FontSize(12.5).TextColor(p.TextMuted)
		}
	})
	return box
}

// fieldLabel 表单字段的标签（位于控件上方）。
func fieldLabel(c *ui.Context, p appPalette, key any, label string) ui.Element {
	return ui.Text(c.Key(key), label).FontSize(12).FontWeight(600).TextColor(p.TextSecondary).SingleLine()
}

// fieldHint 表单字段的辅助说明。
func fieldHint(c *ui.Context, p appPalette, key any, text string) ui.Element {
	return ui.Text(c.Key(key), text).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
}

// formCol 垂直排布的「标签 + 控件 + 说明」表单项。
func formCol(c *ui.Context, p appPalette, key string, label string, hint string, control func() ui.Element) ui.Element {
	col := ui.Column(c.Key(key)).Gap(6).Grow(1)
	col.Children(func() {
		fieldLabel(c, p, key+"-l", label)
		control()
		if hint != "" {
			fieldHint(c, p, key+"-h", hint)
		}
	})
	return col
}

// settingToggleRow 开关型设置行：左侧标题与说明，右侧 Switch。
func settingToggleRow(c *ui.Context, p appPalette, key string, title, desc, badge string, on *bool) ui.Element {
	row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(16).Padding(4, 0)
	row.Children(func() {
		col := ui.Column(c.Key(key + "-text")).Grow(1).Gap(3)
		col.Children(func() {
			tr := ui.Row(c.Key(key + "-title-row")).AlignItems(ui.Center).Gap(8)
			tr.Children(func() {
				ui.Text(c.Key(key+"-t"), title).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				if badge != "" {
					_, fg, bg, _ := statusStyle(p, "fail")
					chip(c, key+"-badge", badge, fg, bg, false)
				}
			})
			if desc != "" {
				ui.Text(c.Key(key+"-d"), desc).FontSize(12).TextColor(p.TextMuted)
			}
		})
		ui.Switch(c.Key(key+"-sw"), on)
	})
	return row
}
