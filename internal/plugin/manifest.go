// Package plugin 实现插件市场：plugin.yaml 清单与校验、安全打包/解包、
// 索引缓存与安装管理（sha256/签名/撤销/兼容性）、plugins.lock.yaml 与运行时协议（stdio NDJSON JSON-RPC）。
package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// 清单常量。
const (
	APIVersion        = "dtk.plugin/v1"
	ProtocolVersion   = 1
	RuntimeStdio      = "stdio-jsonrpc"
	RuntimeContainer  = "container"
	ManifestFileName  = "plugin.yaml"
	ReadmeFileName    = "README.md"
	MaxFiles          = 500
	MaxTotalSize      = 200 << 20 // 200 MB
	MaxFileSize       = 100 << 20 // 100 MB
	MaxDescriptionLen = 120
)

var (
	// nameRE 插件名规则：小写字母开头，2–39 位小写字母/数字/连字符。
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}$`)
	// reservedNames 内置步骤名（不能与插件同名）。
	reservedNames = map[string]bool{
		"shell": true, "build": true, "git-checkout": true, "sftp-upload": true, "ssh-exec": true,
		"health-check": true, "notify": true, "approval": true, "artifact-upload": true,
		"artifact-download": true, "wait": true,
	}
	kindValues  = map[string]bool{"step": true, "builder": true, "notifier": true}
	permValues  = map[string]bool{"exec": true, "network": true, "fs-read": true, "fs-write": true}
	osValues    = map[string]bool{"linux": true, "windows": true, "darwin": true}
	archValues  = map[string]bool{"amd64": true, "arm64": true, "386": true, "arm": true}
	outputKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	semverRE    = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
)

// Manifest 插件清单（plugin.yaml）。
type Manifest struct {
	APIVersion        string            `yaml:"apiVersion" json:"apiVersion"`
	Kind              string            `yaml:"kind" json:"kind"`
	Name              string            `yaml:"name" json:"name"`
	Version           string            `yaml:"version" json:"version"`
	Description       string            `yaml:"description" json:"description"`
	Author            string            `yaml:"author,omitempty" json:"author,omitempty"`
	License           string            `yaml:"license,omitempty" json:"license,omitempty"`
	Homepage          string            `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Entrypoint        map[string]string `yaml:"entrypoint" json:"entrypoint"`
	Runtime           string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	Inputs            *InputSchema      `yaml:"inputs" json:"inputs"`
	Outputs           []string          `yaml:"outputs,omitempty" json:"outputs,omitempty"`
	Permissions       []string          `yaml:"permissions" json:"permissions"`
	MinToolkitVersion string            `yaml:"minToolkitVersion,omitempty" json:"minToolkitVersion,omitempty"`
	ProtocolVersion   int               `yaml:"protocolVersion" json:"protocolVersion"`
}

// InputSchema 插件输入参数的 JSON Schema 子集。
type InputSchema struct {
	Type       string               `yaml:"type" json:"type"`
	Properties map[string]*Property `yaml:"properties" json:"properties"`
	Required   []string             `yaml:"required,omitempty" json:"required,omitempty"`
}

// Property 单个输入字段约束。
type Property struct {
	Type        string `yaml:"type" json:"type"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Default     any    `yaml:"default,omitempty" json:"default,omitempty"`
	Enum        []any  `yaml:"enum,omitempty" json:"enum,omitempty"`
	Pattern     string `yaml:"pattern,omitempty" json:"pattern,omitempty"`
}

// ParseManifest 解析并校验 plugin.yaml 内容。
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("解析 plugin.yaml 失败: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// LoadManifestFile 读取并校验指定路径的 plugin.yaml。
func LoadManifestFile(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取插件清单失败: %w", err)
	}
	return ParseManifest(data)
}

// RuntimeValue 运行时（默认 stdio-jsonrpc）。
func (m *Manifest) RuntimeValue() string {
	if strings.TrimSpace(m.Runtime) == "" {
		return RuntimeStdio
	}
	return strings.TrimSpace(m.Runtime)
}

// PlatformKey 当前平台对应的 entrypoint 键：<os>-<arch>。
func PlatformKey(goos, goarch string) string {
	return strings.ToLower(goos) + "-" + strings.ToLower(goarch)
}

// EntrypointFor 返回指定平台的可执行文件相对路径（无则空）。
func (m *Manifest) EntrypointFor(goos, goarch string) string {
	if m == nil || m.Entrypoint == nil {
		return ""
	}
	return strings.TrimSpace(m.Entrypoint[PlatformKey(goos, goarch)])
}

// SupportedPlatforms 已提供 entrypoint 的平台键（排序）。
func (m *Manifest) SupportedPlatforms() []string {
	if m == nil {
		return nil
	}
	out := make([]string, 0, len(m.Entrypoint))
	for k := range m.Entrypoint {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HasPermission 是否声明了指定权限。
func (m *Manifest) HasPermission(p string) bool {
	for _, v := range m.Permissions {
		if v == p {
			return true
		}
	}
	return false
}

// Validate 全量校验清单字段规则（4.4）。
func (m *Manifest) Validate() error {
	if m.APIVersion != APIVersion {
		return fmt.Errorf("apiVersion 必须为 %s（当前 %q）", APIVersion, m.APIVersion)
	}
	if !kindValues[m.Kind] {
		return fmt.Errorf("kind 非法：%q（仅支持 step / builder / notifier）", m.Kind)
	}
	if !IsValidName(m.Name) {
		return fmt.Errorf("插件名非法：%q（需匹配 ^[a-z][a-z0-9-]{1,38}$）", m.Name)
	}
	if IsReservedName(m.Name) {
		return fmt.Errorf("插件名 %q 与内置步骤冲突，属于保留字", m.Name)
	}
	if _, err := ParseSemVer(m.Version); err != nil {
		return fmt.Errorf("version 不是合法 SemVer：%q（需 X.Y.Z，可带 -prerelease）", m.Version)
	}
	descLen := len([]rune(strings.TrimSpace(m.Description)))
	if descLen < 1 || descLen > MaxDescriptionLen {
		return fmt.Errorf("description 长度需为 1–%d 字符（当前 %d）", MaxDescriptionLen, descLen)
	}
	if len(m.Entrypoint) == 0 {
		return fmt.Errorf("entrypoint 至少需要声明一个平台（<os>-<arch>）")
	}
	for k, v := range m.Entrypoint {
		osName, arch, ok := strings.Cut(k, "-")
		if !ok || !osValues[osName] || !archValues[arch] {
			return fmt.Errorf("entrypoint 平台键非法：%q（需为 linux/windows/darwin 与 amd64/arm64/386/arm 的组合）", k)
		}
		if err := validateRelPath(v); err != nil {
			return fmt.Errorf("entrypoint[%s] 路径非法：%v", k, err)
		}
	}
	switch m.RuntimeValue() {
	case RuntimeStdio:
	case RuntimeContainer:
		return fmt.Errorf("仅支持 stdio-jsonrpc 运行时，不支持 container（插件仅从官方下载，统一使用 stdio-jsonrpc）")
	default:
		return fmt.Errorf("runtime 非法：%q（仅支持 stdio-jsonrpc）", m.Runtime)
	}
	if m.Inputs == nil {
		return fmt.Errorf("inputs 必填（可写 inputs: {type: object, properties: {}}）")
	}
	if err := m.Inputs.Validate(); err != nil {
		return fmt.Errorf("inputs 非法：%w", err)
	}
	for _, key := range m.Outputs {
		if !outputKeyRE.MatchString(key) {
			return fmt.Errorf("outputs 键名非法：%q", key)
		}
	}
	if m.Permissions == nil {
		return fmt.Errorf("permissions 必填（无权限请写 []）")
	}
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		if !permValues[p] {
			return fmt.Errorf("permissions 含未知权限：%q（仅支持 exec / network / fs-read / fs-write）", p)
		}
		if seen[p] {
			return fmt.Errorf("permissions 含重复项：%q", p)
		}
		seen[p] = true
	}
	if strings.TrimSpace(m.MinToolkitVersion) != "" {
		if _, err := ParseSemVer(m.MinToolkitVersion); err != nil {
			return fmt.Errorf("minToolkitVersion 不是合法 SemVer：%q", m.MinToolkitVersion)
		}
	}
	if m.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("protocolVersion 必须为 %d（当前 %d）", ProtocolVersion, m.ProtocolVersion)
	}
	return nil
}

// ValidateSchema 仅校验 inputs（UI/运行时对索引内清单子集复用）。
func (s *InputSchema) Validate() error {
	if s == nil {
		return nil
	}
	if s.Type != "" && s.Type != "object" {
		return fmt.Errorf("顶层 type 必须为 object")
	}
	for name, prop := range s.Properties {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("properties 含空字段名")
		}
		if prop == nil {
			return fmt.Errorf("字段 %q 定义为空", name)
		}
		switch prop.Type {
		case "string", "number", "integer", "boolean", "array", "object":
		case "":
			return fmt.Errorf("字段 %q 缺少 type", name)
		default:
			return fmt.Errorf("字段 %q 的 type 不受支持：%q", name, prop.Type)
		}
		if prop.Pattern != "" {
			if prop.Type != "string" {
				return fmt.Errorf("字段 %q 仅 string 支持 pattern", name)
			}
			if _, err := regexp.Compile(prop.Pattern); err != nil {
				return fmt.Errorf("字段 %q 的 pattern 非法：%v", name, err)
			}
		}
	}
	for _, req := range s.Required {
		if _, ok := s.Properties[req]; !ok {
			return fmt.Errorf("required 字段 %q 未在 properties 中定义", req)
		}
	}
	return nil
}

// IsValidName 插件名格式校验。
func IsValidName(name string) bool { return nameRE.MatchString(name) }

// IsReservedName 是否为内置步骤保留字。
func IsReservedName(name string) bool { return reservedNames[name] }

// validateRelPath 校验包内相对路径：非空、非绝对路径、无盘符、无 .. 段。
func validateRelPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return fmt.Errorf("路径为空")
	}
	norm := strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(norm, "/") {
		return fmt.Errorf("不得为绝对路径")
	}
	if len(norm) >= 2 && norm[1] == ':' {
		return fmt.Errorf("不得包含盘符")
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("不得包含 ..")
		}
		if seg == "" {
			return fmt.Errorf("路径包含空段")
		}
	}
	return nil
}

// ---------- SemVer ----------

// SemVer 语义化版本。
type SemVer struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseSemVer 解析严格 SemVer（可带前导 v，忽略构建元数据）。
func ParseSemVer(s string) (SemVer, error) {
	m := semverRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return SemVer{}, fmt.Errorf("非法 SemVer: %q", s)
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	return SemVer{Major: maj, Minor: min, Patch: pat, Pre: m[4]}, nil
}

// String 规范化版本字符串。
func (v SemVer) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// IsPrerelease 是否预发布版本。
func (v SemVer) IsPrerelease() bool { return v.Pre != "" }

// CompareSemVer 比较两个 SemVer 字符串：a<b 返回 -1，相等 0，a>b 返回 1；解析失败按字符串比较。
func CompareSemVer(a, b string) int {
	va, ea := ParseSemVer(a)
	vb, eb := ParseSemVer(b)
	if ea != nil || eb != nil {
		return strings.Compare(a, b)
	}
	return va.Compare(vb)
}

// Compare 比较两个已解析版本（预发布 < 正式版）。
func (v SemVer) Compare(o SemVer) int {
	if v.Major != o.Major {
		return cmpInt(v.Major, o.Major)
	}
	if v.Minor != o.Minor {
		return cmpInt(v.Minor, o.Minor)
	}
	if v.Patch != o.Patch {
		return cmpInt(v.Patch, o.Patch)
	}
	if v.Pre == o.Pre {
		return 0
	}
	if v.Pre == "" {
		return 1
	}
	if o.Pre == "" {
		return -1
	}
	aParts := strings.Split(v.Pre, ".")
	bParts := strings.Split(o.Pre, ".")
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		if aParts[i] == bParts[i] {
			continue
		}
		ai, aerr := strconv.Atoi(aParts[i])
		bi, berr := strconv.Atoi(bParts[i])
		switch {
		case aerr == nil && berr == nil:
			return cmpInt(ai, bi)
		case aerr == nil:
			return -1 // 数字标识符 < 字母标识符
		case berr == nil:
			return 1
		default:
			return strings.Compare(aParts[i], bParts[i])
		}
	}
	return cmpInt(len(aParts), len(bParts))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// ToolkitVersionSatisfies 当前主程序版本是否满足 minVersion（空 min 视为满足；比较时去掉前导 v）。
func ToolkitVersionSatisfies(minVersion, toolkitVersion string) bool {
	minVersion = strings.TrimSpace(minVersion)
	if minVersion == "" {
		return true
	}
	cur := strings.TrimPrefix(strings.TrimSpace(toolkitVersion), "v")
	min := strings.TrimPrefix(minVersion, "v")
	if cur == "0.0.0-dev" {
		return true // 未注入版本的开发构建视为满足最低版本要求
	}
	return CompareSemVer(cur, min) >= 0
}

// FormatSemverList 版本列表按降序排序（稳定版在前，预发布版在后）。
func SortVersionsDesc(versions []string) []string {
	out := append([]string{}, versions...)
	sort.SliceStable(out, func(i, j int) bool {
		vi, ei := ParseSemVer(out[i])
		vj, ej := ParseSemVer(out[j])
		if ei == nil && ej == nil && vi.IsPrerelease() != vj.IsPrerelease() {
			return !vi.IsPrerelease()
		}
		return CompareSemVer(out[i], out[j]) > 0
	})
	return out
}

// Sha256Hex 计算字节内容的 sha256 十六进制串。
func Sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Sha256File 计算文件 sha256 十六进制串。
func Sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return Sha256Hex(data), nil
}

// NormalizeRel 把包内相对路径规范为斜杠分隔的干净路径。
func NormalizeRel(p string) string {
	return filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")))
}
