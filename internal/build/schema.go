// schema.go 构建插件的配置模式（ConfigSchema）：每个插件声明自己的一组可配置字段，
// UI 按字段类型统一渲染动态表单，插件内部按字段 key 读取选项。
package build

// 字段类型：决定 UI 控件与选项 JSON 的取值形态。
const (
	FieldBool   = "bool"   // Checkbox；JSON bool
	FieldEnum   = "enum"   // Select；JSON string，取值必须在 Options 内
	FieldInt    = "int"    // NumberInput；JSON number，范围 [Min, Max]
	FieldString = "string" // TextInput；JSON string
	FieldList   = "list"   // 逗号/换行分隔文本；JSON []string
	FieldMap    = "map"    // 每行 KEY=VALUE 的多行文本；JSON map[string]string
)

// Field 一个构建选项字段的描述。
type Field struct {
	Key         string
	Label       string
	Type        string
	Default     any // bool / int / float64 / string / []string / map[string]string
	Options     []string
	Placeholder string
	Hint        string
	Min, Max    int
	// Advanced 为 true 的字段在 UI 中排在「高级选项」区域。
	Advanced bool
}

// Toolchain 插件依赖的工具链元信息（设置页探测、错误提示与预检用）。
type Toolchain struct {
	Kind        string // maven | gradle | go | node | python
	Name        string // 展示名
	SettingKey  string // 设置页保存路径的 settings key
	MinVersion  string // 最低版本（空=不校验）
	CacheDirs   []string
	VersionArgs []string
}

// IntDefault 从 Field.Default 取整数默认值（模板里常用）。
func (f Field) IntDefault() int {
	switch v := f.Default.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// StrDefault 从 Field.Default 取字符串默认值。
func (f Field) StrDefault() string {
	if s, ok := f.Default.(string); ok {
		return s
	}
	return ""
}

// BoolDefault 从 Field.Default 取布尔默认值。
func (f Field) BoolDefault() bool {
	if b, ok := f.Default.(bool); ok {
		return b
	}
	return false
}

// StrListDefault 从 Field.Default 取字符串列表默认值。
func (f Field) StrListDefault() []string {
	switch v := f.Default.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, it := range v {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
