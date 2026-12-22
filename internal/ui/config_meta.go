// config_meta.go 部署配置的配色与分组：色板定义、颜色解析、分组展示与筛选辅助。
package ui

import (
	"regexp"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/model"
)

// configColorPalette 配置可选配色（名称 + #RRGGBB）。
var configColorPalette = []struct {
	Name string
	Hex  string
}{
	{"蓝色", "#3B82F6"},
	{"绿色", "#10B981"},
	{"琥珀", "#F59E0B"},
	{"红色", "#EF4444"},
	{"紫色", "#8B5CF6"},
	{"粉色", "#EC4899"},
	{"青色", "#06B6D4"},
	{"灰色", "#64748B"},
}

var configColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// normalizeConfigColor 规范化配置颜色：合法 #RRGGBB 统一转为大写，非法/空返回空字符串。
func normalizeConfigColor(s string) string {
	s = strings.TrimSpace(s)
	if !configColorRe.MatchString(s) {
		return ""
	}
	return strings.ToUpper(s)
}

// parseConfigColor 解析配置颜色为 ui.Color；空或非法返回 false（走默认配色）。
func parseConfigColor(s string) (ui.Color, bool) {
	hex := normalizeConfigColor(s)
	if hex == "" {
		return ui.Color{}, false
	}
	return ui.Hex(hex), true
}

// configTileColors 配置头像配色：设置了自己的颜色时用该颜色 + 白色字，否则沿用状态配色。
func configTileColors(cfg model.DeployConfig, fg, bg ui.Color) (ui.Color, ui.Color) {
	if col, ok := parseConfigColor(cfg.Color); ok {
		return ui.Hex("#ffffff"), col
	}
	return fg, bg
}

// existingConfigGroups 已有配置的分组名（去重、排序、排除当前值），用于详情页快速选择。
func (a *App) existingConfigGroups(current string) []string {
	a.mu.Lock()
	configs := append([]model.DeployConfig(nil), a.configs...)
	a.mu.Unlock()
	cur := strings.TrimSpace(current)
	seen := map[string]bool{}
	var out []string
	for _, cfg := range configs {
		g := strings.TrimSpace(cfg.Group)
		if g == "" || g == cur || seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	sort.Strings(out)
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

// configColorPicker 详情页「颜色」字段：默认 + 预设色板圆点，点击即时选中（保存配置后生效）。
func (a *App) configColorPicker(c *ui.Context, p appPalette, val *string) ui.Element {
	cur := normalizeConfigColor(*val)
	row := ui.Row(c.Key("dc-color-picker")).AlignItems(ui.Center).Gap(8)
	row.Children(func() {
		def := ui.ButtonBase(c.Key("dc-color-default")).Padding(3, 10).Radius(8).Border(1, p.Border).
			Background(p.Control).TextColor(p.TextSecondary).Shrink(0)
		if cur == "" {
			def.BorderColor(p.Accent).Background(p.AccentSoft).TextColor(p.AccentTextSoft)
		} else if def.Hovered() {
			def.Background(p.ControlHover)
		}
		def.Tooltip("使用默认头像配色").Children(func() {
			ui.Text(c, "默认").FontSize(12).SingleLine()
		})
		if def.Clicked() {
			*val = ""
		}
		for _, defc := range configColorPalette {
			defc := defc
			selected := strings.EqualFold(cur, defc.Hex)
			d := ui.ButtonBase(c.Key("dc-color-" + strings.TrimPrefix(defc.Hex, "#"))).Size(24, 24).Radius(12).
				Padding(0).Background(ui.Hex(defc.Hex)).Border(2, p.Surface).FocusRing(false)
			if selected {
				d.Border(2, p.Text)
			} else if d.Hovered() {
				d.Border(2, p.BorderStrong)
			}
			d.Tooltip(defc.Name).Label(defc.Name)
			if d.Clicked() {
				*val = defc.Hex
			}
		}
	})
	return row
}

// ---------- 首页分组 ----------

// homeGroup 首页的一组配置（name 为空表示未开启分组时的整体）。
type homeGroup struct {
	key   string
	name  string
	items []homeItem
}

// groupHomeItems 按配置分组归类，保留原顺序；命名分组按名称排序，「未分组」始终在最后。
func groupHomeItems(items []homeItem) []homeGroup {
	byGroup := map[string][]homeItem{}
	var named []string
	hasEmpty := false
	for _, it := range items {
		g := strings.TrimSpace(it.cfg.Group)
		if g == "" {
			hasEmpty = true
		} else if _, ok := byGroup[g]; !ok {
			named = append(named, g)
		}
		byGroup[g] = append(byGroup[g], it)
	}
	if len(named) == 0 {
		return []homeGroup{{key: "all", name: "", items: items}}
	}
	sort.Strings(named)
	groups := make([]homeGroup, 0, len(named)+1)
	for _, g := range named {
		groups = append(groups, homeGroup{key: "g" + itoa(len(groups)), name: g, items: byGroup[g]})
	}
	if hasEmpty {
		groups = append(groups, homeGroup{key: "ungrouped", name: "未分组", items: byGroup[""]})
	}
	return groups
}

// homeHasNamedGroups 是否有任意配置设置了分组（决定首页是否按分组分区展示）。
func homeHasNamedGroups(groups []homeGroup) bool {
	return len(groups) > 0 && groups[0].name != ""
}