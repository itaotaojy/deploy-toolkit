package plugin

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Field 输入字段的展示视图（GUI 详情弹窗/表单使用）。
type Field struct {
	Name        string
	Type        string
	Required    bool
	Description string
	Default     any
	Enum        []any
	Pattern     string
}

// Fields 返回按字段名排序的输入字段列表。
func (s *InputSchema) Fields() []Field {
	if s == nil {
		return nil
	}
	req := map[string]bool{}
	for _, r := range s.Required {
		req[r] = true
	}
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Field, 0, len(names))
	for _, n := range names {
		p := s.Properties[n]
		if p == nil {
			continue
		}
		out = append(out, Field{
			Name: n, Type: p.Type, Required: req[n], Description: p.Description,
			Default: p.Default, Enum: p.Enum, Pattern: p.Pattern,
		})
	}
	return out
}

// ValidateInputs 校验输入并填充默认值，返回最终输入副本。
// 支持的类型：string / number / integer / boolean / array / object；enum / pattern 约束。
func ValidateInputs(schema *InputSchema, inputs map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(inputs))
	for k, v := range inputs {
		out[k] = v
	}
	if schema == nil {
		return out, nil
	}
	for _, req := range schema.Required {
		v, ok := out[req]
		if !ok || v == nil {
			return nil, fmt.Errorf("缺少必填参数 %s", req)
		}
	}
	// 排序遍历保证错误顺序稳定
	names := make([]string, 0, len(schema.Properties))
	for n := range schema.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		prop := schema.Properties[name]
		if prop == nil {
			continue
		}
		v, ok := out[name]
		if !ok || v == nil {
			if prop.Default != nil {
				out[name] = normalizeDefault(prop)
			}
			continue
		}
		nv, err := checkValue(name, prop, v)
		if err != nil {
			return nil, err
		}
		out[name] = nv
	}
	return out, nil
}

func normalizeDefault(prop *Property) any {
	// 统一经 JSON 往返成标准类型（yaml 可能解出 int/map[interface{}] 等）
	b, err := json.Marshal(prop.Default)
	if err != nil {
		return prop.Default
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return prop.Default
	}
	if prop.Type == "integer" {
		if f, ok := v.(float64); ok && f == math.Trunc(f) {
			return int(f)
		}
	}
	return v
}

func checkValue(name string, prop *Property, v any) (any, error) {
	switch prop.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("参数 %s 应为 string（当前 %T）", name, v)
		}
		if prop.Pattern != "" {
			re, err := regexp.Compile(prop.Pattern)
			if err != nil {
				return nil, fmt.Errorf("参数 %s 的 pattern 非法：%v", name, err)
			}
			if !re.MatchString(s) {
				return nil, fmt.Errorf("参数 %s 不匹配格式 %s", name, prop.Pattern)
			}
		}
		if err := checkEnum(name, prop, s); err != nil {
			return nil, err
		}
		return s, nil
	case "number":
		switch n := v.(type) {
		case float64, float32, int, int64, int32, uint, uint64, uint32, json.Number:
			f, ok := toFloat(n)
			if !ok {
				return nil, fmt.Errorf("参数 %s 应为 number", name)
			}
			if err := checkEnumFloat(name, prop, f); err != nil {
				return nil, err
			}
			return f, nil
		default:
			return nil, fmt.Errorf("参数 %s 应为 number（当前 %T）", name, v)
		}
	case "integer":
		switch n := v.(type) {
		case int:
			if err := checkEnumFloat(name, prop, float64(n)); err != nil {
				return nil, err
			}
			return n, nil
		case float64:
			if n != math.Trunc(n) {
				return nil, fmt.Errorf("参数 %s 应为整数", name)
			}
			if err := checkEnumFloat(name, prop, n); err != nil {
				return nil, err
			}
			return int(n), nil
		case int64:
			if err := checkEnumFloat(name, prop, float64(n)); err != nil {
				return nil, err
			}
			return int(n), nil
		default:
			if f, ok := toFloat(n); ok && f == math.Trunc(f) {
				if err := checkEnumFloat(name, prop, f); err != nil {
					return nil, err
				}
				return int(f), nil
			}
			return nil, fmt.Errorf("参数 %s 应为整数（当前 %T）", name, v)
		}
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("参数 %s 应为 boolean（当前 %T）", name, v)
		}
		if err := checkEnum(name, prop, b); err != nil {
			return nil, err
		}
		return b, nil
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("参数 %s 应为 array（当前 %T）", name, v)
		}
		if err := checkEnum(name, prop, arr); err != nil {
			return nil, err
		}
		return arr, nil
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("参数 %s 应为 object（当前 %T）", name, v)
		}
		return obj, nil
	default:
		return v, nil
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	case uint32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func checkEnum(name string, prop *Property, v any) error {
	if len(prop.Enum) == 0 {
		return nil
	}
	for _, e := range prop.Enum {
		if fmt.Sprint(e) == fmt.Sprint(v) {
			return nil
		}
	}
	return fmt.Errorf("参数 %s 的值 %v 不在可选范围 %v 内", name, v, prop.Enum)
}

func checkEnumFloat(name string, prop *Property, f float64) error {
	if len(prop.Enum) == 0 {
		return nil
	}
	for _, e := range prop.Enum {
		if ef, ok := toFloat(e); ok && ef == f {
			return nil
		}
		if fmt.Sprint(e) == strconv.FormatFloat(f, 'f', -1, 64) {
			return nil
		}
	}
	return fmt.Errorf("参数 %s 的值 %v 不在可选范围 %v 内", name, f, prop.Enum)
}

// OutputsToStrings 把插件返回的 outputs（map[string]any）转为字符串映射，并校验键在 outputs 白名单内。
func OutputsToStrings(allowed []string, raw map[string]any) (map[string]string, error) {
	allow := map[string]bool{}
	for _, k := range allowed {
		allow[k] = true
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if len(allow) > 0 && !allow[k] {
			return nil, fmt.Errorf("插件返回了未声明的输出键 %q", k)
		}
		switch t := v.(type) {
		case nil:
			out[k] = ""
		case string:
			out[k] = t
		case float64:
			if t == math.Trunc(t) && math.Abs(t) < 1e15 {
				out[k] = strconv.FormatInt(int64(t), 10)
			} else {
				out[k] = strconv.FormatFloat(t, 'f', -1, 64)
			}
		case bool:
			out[k] = strconv.FormatBool(t)
		default:
			b, err := json.Marshal(t)
			if err != nil {
				return nil, fmt.Errorf("输出 %s 无法序列化: %v", k, err)
			}
			out[k] = string(b)
		}
	}
	return out, nil
}

// ParseArgsJSON 解析插件步骤参数 JSON（空串视为空对象）；要求顶层为对象。
func ParseArgsJSON(s string) (map[string]any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, fmt.Errorf("参数不是合法 JSON: %v", err)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("参数需为 JSON 对象，如 {\"image\":\"app:latest\"}")
	}
	return obj, nil
}
