package plugin

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 官方插件索引地址：插件仅从官方索引下载（Options.Registry 仅测试可覆盖）。
// DefaultIndexURL 官方插件索引主地址（托管在本项目仓库 main 分支的 plugins/index.json）。
const DefaultIndexURL = "https://raw.githubusercontent.com/itaotaojy/deploy-toolkit/main/plugins/index.json"

// DefaultIndexFallbacks 官方索引备用地址：主地址不可达时依次尝试（GitHub CDN / GitHub API raw）。
var DefaultIndexFallbacks = []string{
	"https://cdn.jsdelivr.net/gh/itaotaojy/deploy-toolkit@main/plugins/index.json",
	"https://api.github.com/repos/itaotaojy/deploy-toolkit/contents/plugins/index.json?ref=main",
}

// DefaultIndexURLs 返回生产环境官方索引地址列表（主地址在前）。
func DefaultIndexURLs() []string {
	return append([]string{DefaultIndexURL}, DefaultIndexFallbacks...)
}

// tier 取值。
const (
	TierOfficial  = "official"
	TierVerified  = "verified"
	TierCommunity = "community"
)

// Index 插件市场索引（index.json）。
type Index struct {
	Version     int           `yaml:"version" json:"version"`
	GeneratedAt string        `yaml:"generatedAt,omitempty" json:"generatedAt,omitempty"`
	Plugins     []IndexPlugin `yaml:"plugins" json:"plugins"`
}

// IndexPlugin 市场中的一个插件。
type IndexPlugin struct {
	Name        string         `yaml:"name" json:"name"`
	Description string         `yaml:"description,omitempty" json:"description,omitempty"`
	Author      string         `yaml:"author,omitempty" json:"author,omitempty"`
	Tier        string         `yaml:"tier" json:"tier"`
	Repo        string         `yaml:"repo,omitempty" json:"repo,omitempty"`
	Latest      string         `yaml:"latest,omitempty" json:"latest,omitempty"`
	Readme      string         `yaml:"readme,omitempty" json:"readme,omitempty"`
	Manifest    *Manifest      `yaml:"manifest,omitempty" json:"manifest,omitempty"`
	Versions    []IndexVersion `yaml:"versions" json:"versions"`
}

// IndexVersion 插件的一个发布版本。
type IndexVersion struct {
	Version           string   `yaml:"version" json:"version"`
	MinToolkitVersion string   `yaml:"minToolkitVersion,omitempty" json:"minToolkitVersion,omitempty"`
	OS                []string `yaml:"os,omitempty" json:"os,omitempty"`
	Arch              []string `yaml:"arch,omitempty" json:"arch,omitempty"`
	Source            string   `yaml:"source" json:"source"` // 插件 tar.gz 下载地址
	SHA256            string   `yaml:"sha256" json:"sha256"`
	Sig               string   `yaml:"sig,omitempty" json:"sig,omitempty"` // base64(ed25519(sha256 原始字节))
	SigKeyID          string   `yaml:"sigKeyId,omitempty" json:"sigKeyId,omitempty"`
	Revoked           bool     `yaml:"revoked,omitempty" json:"revoked,omitempty"`
	RevokedReason     string   `yaml:"revokedReason,omitempty" json:"revokedReason,omitempty"`
	Permissions       []string `yaml:"permissions,omitempty" json:"permissions,omitempty"`
	Description       string   `yaml:"description,omitempty" json:"description,omitempty"`
}

// IsValidTier tier 是否合法。
func IsValidTier(t string) bool {
	return t == TierOfficial || t == TierVerified || t == TierCommunity
}

// TierText tier 中文展示名。
func TierText(t string) string {
	switch t {
	case TierOfficial:
		return "官方"
	case TierVerified:
		return "已验证"
	case TierCommunity:
		return "社区"
	default:
		return "社区"
	}
}

// PermissionText 权限中文释义（告知级，非沙箱）。
func PermissionText(p string) string {
	switch p {
	case "exec":
		return "执行外部程序"
	case "network":
		return "访问网络"
	case "fs-read":
		return "读取工作区外文件"
	case "fs-write":
		return "写入工作区外文件"
	default:
		return p
	}
}

// KindText 插件类型中文名。
func KindText(k string) string {
	switch k {
	case "step":
		return "步骤"
	case "builder":
		return "构建器"
	case "notifier":
		return "通知"
	default:
		return k
	}
}

// ParseIndex 解析并校验索引。
func ParseIndex(data []byte) (*Index, error) {
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("解析插件索引失败: %w", err)
	}
	if idx.Version != 1 {
		return nil, fmt.Errorf("插件索引版本不受支持：%d（仅支持 version=1）", idx.Version)
	}
	seen := map[string]bool{}
	for i := range idx.Plugins {
		p := &idx.Plugins[i]
		if !IsValidName(p.Name) {
			return nil, fmt.Errorf("索引含非法插件名：%q", p.Name)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("索引插件重复：%q", p.Name)
		}
		seen[p.Name] = true
		if p.Tier == "" {
			p.Tier = TierCommunity
		}
		if !IsValidTier(p.Tier) {
			return nil, fmt.Errorf("插件 %s 的 tier 非法：%q", p.Name, p.Tier)
		}
		if p.Manifest != nil {
			if err := p.Manifest.Validate(); err != nil {
				return nil, fmt.Errorf("插件 %s 的清单非法：%v", p.Name, err)
			}
		}
		if len(p.Versions) == 0 {
			return nil, fmt.Errorf("插件 %s 没有任何版本", p.Name)
		}
		vseen := map[string]bool{}
		for j := range p.Versions {
			v := &p.Versions[j]
			nv, err := ParseSemVer(v.Version)
			if err != nil {
				return nil, fmt.Errorf("插件 %s 版本号非法：%q", p.Name, v.Version)
			}
			v.Version = nv.String()
			if vseen[v.Version] {
				return nil, fmt.Errorf("插件 %s 版本重复：%s", p.Name, v.Version)
			}
			vseen[v.Version] = true
			if !isHex64(v.SHA256) {
				return nil, fmt.Errorf("插件 %s@%s 的 sha256 非法（需 64 位十六进制）", p.Name, v.Version)
			}
			v.SHA256 = strings.ToLower(v.SHA256)
			if strings.TrimSpace(v.Source) == "" {
				return nil, fmt.Errorf("插件 %s@%s 缺少下载地址 source", p.Name, v.Version)
			}
			if v.MinToolkitVersion != "" {
				if _, err := ParseSemVer(v.MinToolkitVersion); err != nil {
					return nil, fmt.Errorf("插件 %s@%s 的 minToolkitVersion 非法：%q", p.Name, v.Version, v.MinToolkitVersion)
				}
			}
		}
		// 版本按降序排列（稳定版优先，其次语义化版本）
		sort.SliceStable(p.Versions, func(a, b int) bool {
			va, ea := ParseSemVer(p.Versions[a].Version)
			vb, eb := ParseSemVer(p.Versions[b].Version)
			if ea == nil && eb == nil && va.IsPrerelease() != vb.IsPrerelease() {
				return !va.IsPrerelease()
			}
			return CompareSemVer(p.Versions[a].Version, p.Versions[b].Version) > 0
		})
		if p.Latest == "" {
			p.Latest = p.Versions[0].Version
		}
		if p.Description == "" && p.Manifest != nil {
			p.Description = p.Manifest.Description
		}
		if p.Author == "" && p.Manifest != nil {
			p.Author = p.Manifest.Author
		}
	}
	return &idx, nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Find 按名称查找插件（不存在返回 nil）。
func (idx *Index) Find(name string) *IndexPlugin {
	if idx == nil {
		return nil
	}
	for i := range idx.Plugins {
		if idx.Plugins[i].Name == name {
			return &idx.Plugins[i]
		}
	}
	return nil
}

// Version 查找指定版本。
func (p *IndexPlugin) Version(version string) *IndexVersion {
	if p == nil {
		return nil
	}
	for i := range p.Versions {
		if p.Versions[i].Version == version {
			return &p.Versions[i]
		}
	}
	return nil
}

// SupportsPlatform 版本是否支持指定平台（OS/Arch 列表为空表示不限）。
func (v *IndexVersion) SupportsPlatform(goos, goarch string) bool {
	if v == nil {
		return false
	}
	if len(v.OS) > 0 && !containsFold(v.OS, goos) {
		return false
	}
	if len(v.Arch) > 0 && !containsFold(v.Arch, goarch) {
		return false
	}
	return true
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

// BestVersion 选择当前平台/主程序版本下可安装的最新稳定版本（无稳定版时才回退预发布）。
// 跳过已撤销版本。错误信息给出具体原因。
func (p *IndexPlugin) BestVersion(goos, goarch, toolkitVersion string, allowPrerelease bool) (*IndexVersion, error) {
	if p == nil {
		return nil, fmt.Errorf("插件不存在")
	}
	var platformMiss, versionMiss, revoked bool
	var needMin string
	// 先稳定版，再预发布（除非 allowPrerelease 时才整体按版本号降序）
	var candidates []*IndexVersion
	for i := range p.Versions {
		v := &p.Versions[i]
		if !allowPrerelease {
			if sv, err := ParseSemVer(v.Version); err == nil && sv.IsPrerelease() {
				continue
			}
		}
		candidates = append(candidates, v)
	}
	for _, v := range candidates {
		if v.Revoked {
			revoked = true
			continue
		}
		if !v.SupportsPlatform(goos, goarch) {
			platformMiss = true
			continue
		}
		minV := v.MinToolkitVersion
		if minV == "" && p.Manifest != nil {
			minV = p.Manifest.MinToolkitVersion
		}
		if !ToolkitVersionSatisfies(minV, toolkitVersion) {
			versionMiss = true
			needMin = minV
			continue
		}
		return v, nil
	}
	switch {
	case versionMiss:
		return nil, fmt.Errorf("该插件需要主程序 ≥ %s，当前版本 %s", needMin, toolkitVersion)
	case platformMiss:
		return nil, fmt.Errorf("插件不支持当前平台 %s", PlatformKey(goos, goarch))
	case revoked:
		return nil, fmt.Errorf("该插件的可用版本均已撤销")
	default:
		return nil, fmt.Errorf("没有可安装的版本")
	}
}

// LatestStable 索引中最高版本（含预发布回退，仅用于展示）。
func (p *IndexPlugin) LatestStable() string {
	if p == nil {
		return ""
	}
	for i := range p.Versions {
		if sv, err := ParseSemVer(p.Versions[i].Version); err == nil && !sv.IsPrerelease() && !p.Versions[i].Revoked {
			return p.Versions[i].Version
		}
	}
	for i := range p.Versions {
		if !p.Versions[i].Revoked {
			return p.Versions[i].Version
		}
	}
	if len(p.Versions) > 0 {
		return p.Versions[0].Version
	}
	return ""
}

// DisplayDescription 插件描述（优先索引条目，其次 manifest）。
func (p *IndexPlugin) DisplayDescription() string {
	if p == nil {
		return ""
	}
	if p.Description != "" {
		return p.Description
	}
	if p.Manifest != nil {
		return p.Manifest.Description
	}
	return ""
}

// DisplayAuthor 作者名。
func (p *IndexPlugin) DisplayAuthor() string {
	if p == nil {
		return ""
	}
	if p.Author != "" {
		return p.Author
	}
	if p.Manifest != nil {
		return p.Manifest.Author
	}
	return ""
}

// ManifestOrNil 索引条目携带的清单（可能为 nil）。
func (p *IndexPlugin) ManifestOrNil() *Manifest {
	if p == nil {
		return nil
	}
	return p.Manifest
}
