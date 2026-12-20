// options.go 构建选项（deploy_configs.build_options JSON）与 UI 表单态之间的转换与校验。
//
// 约定：
//   - 持久化 JSON 使用规范类型：bool / number / string / []string / map[string]string；
//   - UI 表单态 map[string]any 中：bool→bool、int→float64、string/enum/list/map→string
//     （list 用逗号或换行分隔；map 每行 KEY=VALUE）；
//   - 空字段不下发到 JSON（插件内部再套默认值），保持存储精简、向后兼容。
package build

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// DefaultOptions 按 schema 生成规范类型的默认选项。
func DefaultOptions(schema []Field) map[string]any {
	out := map[string]any{}
	for _, f := range schema {
		switch f.Type {
		case FieldBool:
			out[f.Key] = f.BoolDefault()
		case FieldInt:
			out[f.Key] = f.IntDefault()
		case FieldList:
			out[f.Key] = f.StrListDefault()
		case FieldMap:
			out[f.Key] = map[string]string{}
		default:
			out[f.Key] = f.StrDefault()
		}
	}
	return out
}

// ParseOptionsJSON 解析 build_options JSON；空串/非法 JSON 返回空 map（不报错，使用插件默认）。
func ParseOptionsJSON(raw string) map[string]any {
	out := map[string]any{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		out = map[string]any{}
	}
	return out
}

// FormFromOptions 规范选项 → UI 表单态（缺失字段用默认值补齐）。
func FormFromOptions(schema []Field, opts map[string]any) map[string]any {
	form := map[string]any{}
	for _, f := range schema {
		var v any
		var ok bool
		if opts != nil {
			v, ok = opts[f.Key]
		}
		switch f.Type {
		case FieldBool:
			b := f.BoolDefault()
			if ok {
				if bb, isBool := v.(bool); isBool {
					b = bb
				}
			}
			form[f.Key] = b
		case FieldInt:
			n := f.IntDefault()
			if ok {
				if nn, isNum := asInt(v); isNum {
					n = nn
				}
			}
			form[f.Key] = float64(n)
		case FieldList:
			items := f.StrListDefault()
			if ok {
				if ss, isList := asStrList(v); isList {
					items = ss
				}
			}
			form[f.Key] = strings.Join(items, ", ")
		case FieldMap:
			form[f.Key] = formatMap(asStrMap(v))
		default: // string / enum
			s := f.StrDefault()
			if ok {
				if ss, isStr := v.(string); isStr {
					s = ss
				}
			}
			form[f.Key] = s
		}
	}
	return form
}

// FormFromJSON 持久化 JSON → UI 表单态。
func FormFromJSON(schema []Field, raw string) map[string]any {
	return FormFromOptions(schema, ParseOptionsJSON(raw))
}

// OptionsFromForm 校验并转换 UI 表单态为规范选项；错误信息带中文字段名，可直接展示给用户。
func OptionsFromForm(schema []Field, form map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range schema {
		v := form[f.Key]
		switch f.Type {
		case FieldBool:
			b, _ := v.(bool)
			out[f.Key] = b
		case FieldInt:
			n, _ := v.(float64)
			iv := int(n)
			if f.Max > 0 && (iv < f.Min || iv > f.Max) {
				return nil, fmt.Errorf("「%s」的取值范围为 %d–%d", f.Label, f.Min, f.Max)
			}
			out[f.Key] = iv
		case FieldEnum:
			s, _ := v.(string)
			s = strings.TrimSpace(s)
			if s == "" {
				s = f.StrDefault()
			}
			if len(f.Options) > 0 && !contains(f.Options, s) {
				return nil, fmt.Errorf("「%s」的取值 %q 不在可选范围内（%s）", f.Label, s, strings.Join(f.Options, " / "))
			}
			out[f.Key] = s
		case FieldList:
			s, _ := v.(string)
			out[f.Key] = splitList(s)
		case FieldMap:
			s, _ := v.(string)
			m, err := parseMapLines(s)
			if err != nil {
				return nil, fmt.Errorf("「%s」%s", f.Label, err.Error())
			}
			out[f.Key] = m
		default:
			s, _ := v.(string)
			s = strings.TrimSpace(s)
			if err := validateStringField(f, s); err != nil {
				return nil, err
			}
			out[f.Key] = s
		}
	}
	return out, nil
}

// JSONFromForm 校验表单并序列化为 build_options JSON 文本（字段均按 schema 顺序）。
func JSONFromForm(schema []Field, form map[string]any) (string, error) {
	if len(schema) == 0 {
		return "", nil
	}
	opts, err := OptionsFromForm(schema, form)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(opts)
	if err != nil {
		return "", fmt.Errorf("序列化构建选项失败: %w", err)
	}
	return string(data), nil
}

// validateStringField 针对个别字段的额外格式校验（与功能设计 2.4 一致）。
func validateStringField(f Field, s string) error {
	if s == "" {
		return nil
	}
	switch f.Key {
	case "heap":
		if !isHeapSize(s) {
			return fmt.Errorf("「%s」格式应为数字加单位，如 1g / 512m", f.Label)
		}
	case "node-version-min":
		if _, _, _, ok := parseVersion(s); !ok {
			return fmt.Errorf("「%s」格式应为 x.y 或 x.y.z", f.Label)
		}
	case "python":
		// 路径/命令名任意字符串均可
	}
	return nil
}

// isHeapSize 校验 ^\d+[kKmMgG]$。
func isHeapSize(s string) bool {
	if len(s) < 2 {
		return false
	}
	unit := s[len(s)-1]
	if unit != 'k' && unit != 'K' && unit != 'm' && unit != 'M' && unit != 'g' && unit != 'G' {
		return false
	}
	for i := 0; i < len(s)-1; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// splitList 把逗号 / 换行分隔的文本拆成去空白后的非空列表。
func splitList(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", ",")
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// splitArgs 按空白拆分命令行文本（支持单/双引号包裹含空格参数）。
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inToken := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out
}

func parseMapLines(s string) (map[string]string, error) {
	out := map[string]string{}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			return nil, fmt.Errorf("第 %d 行格式应为 KEY=VALUE", i+1)
		}
		key := strings.TrimSpace(line[:eq])
		if key == "" {
			return nil, fmt.Errorf("第 %d 行格式应为 KEY=VALUE", i+1)
		}
		out[key] = strings.TrimSpace(line[eq+1:])
	}
	return out, nil
}

func formatMap(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+m[k])
	}
	return strings.Join(lines, "\n")
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func asStrList(v any) ([]string, bool) {
	switch t := v.(type) {
	case []string:
		return append([]string(nil), t...), true
	case []any:
		out := make([]string, 0, len(t))
		for _, it := range t {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	case string:
		return splitList(t), true
	}
	return nil, false
}

func asStrMap(v any) map[string]string {
	out := map[string]string{}
	switch t := v.(type) {
	case map[string]string:
		for k, val := range t {
			out[k] = val
		}
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok {
				out[k] = s
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
	case string:
		if m, err := parseMapLines(t); err == nil {
			return m
		}
	}
	return out
}

// ---------- 选项读取助手（插件 Run 内使用） ----------

// OptString 读取字符串选项，缺失/类型不符返回 def。
func OptString(opts map[string]any, key, def string) string {
	if opts == nil {
		return def
	}
	v, ok := opts[key]
	if !ok || v == nil {
		return def
	}
	if s, isStr := v.(string); isStr {
		// 显式写入的空串表示「用户清空/跳过」（例如 NPM 构建脚本留空跳过），不回退默认值。
		return strings.TrimSpace(s)
	}
	return def
}

// OptBool 读取布尔选项。
func OptBool(opts map[string]any, key string, def bool) bool {
	if opts == nil {
		return def
	}
	v, ok := opts[key]
	if !ok {
		return def
	}
	if b, isBool := v.(bool); isBool {
		return b
	}
	return def
}

// OptInt 读取整数选项。
func OptInt(opts map[string]any, key string, def int) int {
	if opts == nil {
		return def
	}
	v, ok := opts[key]
	if !ok {
		return def
	}
	if n, isNum := asInt(v); isNum {
		return n
	}
	return def
}

// OptList 读取字符串列表选项。
func OptList(opts map[string]any, key string, def []string) []string {
	if opts == nil {
		return def
	}
	v, ok := opts[key]
	if !ok {
		return def
	}
	if l, isList := asStrList(v); isList {
		return l
	}
	return def
}

// OptMap 读取 KEY=VALUE 映射选项。
func OptMap(opts map[string]any, key string) map[string]string {
	if opts == nil {
		return nil
	}
	v, ok := opts[key]
	if !ok {
		return nil
	}
	return asStrMap(v)
}
