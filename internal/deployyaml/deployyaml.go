// Package deployyaml `.deploy.yml` 导入/导出。
// v3：artifacts 数组（多产物品目，各绑主机与远程目录）；兼容旧格式：
// 原版 build.type/goal、artifact、upload.host/remote/backup、before/after、log，
// 以及 v2 的 hosts 数组、max_parallel、schedule —— 旧格式导入时合成单条目。
// 对应 Rust 版 src/deploy_yaml.rs。
package deployyaml

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"deploy-toolkit-go/internal/build"
	"deploy-toolkit-go/internal/model"
)

// File 解析后的 .deploy.yml 结构。
type File struct {
	Name      string   `yaml:"name"`
	Build     Build    `yaml:"build"`
	Artifacts []Entry  `yaml:"artifacts"`
	Artifact  string   `yaml:"artifact"`
	Upload    Upload   `yaml:"upload"`
	Before    []string `yaml:"before"`
	After     []string `yaml:"after"`
	Health    string   `yaml:"health"`
	Schedule  string   `yaml:"schedule"`
	Log       string   `yaml:"log"`
	Hook      string   `yaml:"hook"`
}

// Entry 一条产物品目：jar 位置（路径或 glob）+ 各目标主机/远程目录 + 上传后命令。
type Entry struct {
	Artifact string   `yaml:"artifact"`
	After    []string `yaml:"after"`
	Targets  []Target `yaml:"targets"`
	Enabled  *bool    `yaml:"enabled"`
}

// EnabledValue 缺省视为启用。
func (e Entry) EnabledValue() bool {
	if e.Enabled == nil {
		return true
	}
	return *e.Enabled
}

// Target 上传目标（主机逻辑名 + 远程目录）。
type Target struct {
	Host   string `yaml:"host"`
	Remote string `yaml:"remote"`
}

// Build 构建段。
type Build struct {
	Kind string `yaml:"type"`
	Goal string `yaml:"goal"`
	Pom  string `yaml:"pom"`
}

// Upload 上传段（兼容单数 host 与多主机 hosts）。
type Upload struct {
	Host        string   `yaml:"host"`
	Hosts       []string `yaml:"hosts"`
	Remote      string   `yaml:"remote"`
	Backup      *bool    `yaml:"backup"`
	MaxParallel int64    `yaml:"max_parallel"`
}

// BackupValue 缺省 true。
func (u Upload) BackupValue() bool {
	if u.Backup == nil {
		return true
	}
	return *u.Backup
}

// RemoteValue 缺省 /opt/app/。
func (u Upload) RemoteValue() string {
	if strings.TrimSpace(u.Remote) == "" {
		return "/opt/app/"
	}
	return u.Remote
}

// Parse 解析 YAML 内容并做完整性校验。
func Parse(content string) (*File, error) {
	var f File
	if err := yaml.Unmarshal([]byte(content), &f); err != nil {
		return nil, fmt.Errorf("解析 .deploy.yml 失败（YAML 格式错误）: %w", err)
	}
	if len(f.Artifacts) == 0 && len(f.Upload.Hosts) == 0 && strings.TrimSpace(f.Upload.Host) == "" {
		return nil, fmt.Errorf(".deploy.yml 缺少 artifacts 条目或 upload.host / upload.hosts（目标主机）")
	}
	for i, e := range f.Artifacts {
		if strings.TrimSpace(e.Artifact) == "" {
			return nil, fmt.Errorf("artifacts[%d] 缺少 artifact（jar 位置）", i+1)
		}
		if len(e.Targets) == 0 {
			return nil, fmt.Errorf("artifacts[%d] 缺少 targets（目标主机）", i+1)
		}
	}
	return &f, nil
}

// LogicalHosts 逻辑主机名列表（兼容单数 host；仅旧格式使用）。
func (f *File) LogicalHosts() []string {
	v := append([]string{}, f.Upload.Hosts...)
	if len(v) == 0 && strings.TrimSpace(f.Upload.Host) != "" {
		v = append(v, strings.TrimSpace(f.Upload.Host))
	}
	return v
}

// NormalizedEntries 归一化产物品目：v3 直读；旧格式合成单条目。
func (f *File) NormalizedEntries() []Entry {
	if len(f.Artifacts) > 0 {
		return f.Artifacts
	}
	artifact := strings.TrimSpace(f.Artifact)
	if artifact == "" {
		artifact = "target/*.jar"
	}
	targets := make([]Target, 0, len(f.LogicalHosts()))
	for _, h := range f.LogicalHosts() {
		targets = append(targets, Target{Host: h, Remote: f.Upload.RemoteValue()})
	}
	return []Entry{{Artifact: artifact, After: f.After, Targets: targets, Enabled: ptrBool(true)}}
}

// BuildType 映射为构建后端插件 id：命中已注册插件 id 原样使用；其余兜底 maven。
func (f *File) BuildType() string {
	k := strings.ToLower(strings.TrimSpace(f.Build.Kind))
	for _, p := range build.All() {
		if p.ID() == k {
			return k
		}
	}
	return "maven"
}

// SkipBuild file/upload 类型表示跳过本地构建（直接上传已有文件）。
func (f *File) SkipBuild() bool {
	switch strings.ToLower(strings.TrimSpace(f.Build.Kind)) {
	case "file", "upload":
		return true
	}
	return false
}

// Goal 缺省 clean install（install 已包含 package，并安装到本地仓库，适配多模块工程）。
func (f *File) Goal() string {
	if strings.TrimSpace(f.Build.Goal) == "" {
		return "clean install"
	}
	return f.Build.Goal
}

// ToConfig 转为 DeployConfig（不含产物品目，由调用方解析逻辑名后写入）。
func (f *File) ToConfig(id string) *model.DeployConfig {
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = "Deploy"
	}
	artifact := strings.TrimSpace(f.Artifact)
	if artifact == "" {
		artifact = "target/*.jar"
	}
	parallel := f.Upload.MaxParallel
	if parallel <= 0 {
		parallel = 4
	}
	return &model.DeployConfig{
		ID:           id,
		Name:         name,
		ProjectDir:   "", // 调用方填（.deploy.yml 所在目录）
		BuildGoal:    f.Goal(),
		PomPath:      f.Build.Pom,
		ArtifactGlob: artifact,
		RemotePath:   f.Upload.RemoteValue(),
		Backup:       f.Upload.BackupValue(),
		MaxParallel:  parallel,
		Before:       f.Before,
		After:        f.After,
		HealthCmd:    f.Health,
		LogPath:      f.Log,
		HookURL:      f.Hook,
		SkipTests:    true,
		BuildType:    f.BuildType(),
		BuildCache:   true,
	}
}

// ExportYAML 从配置 + 产物品目导出 v3 YAML 文本。
// logicalName 把主机映射为逻辑名（tag 优先，空则 name）。
func ExportYAML(cfg *model.DeployConfig, entries []model.ArtifactEntry, logicalName func(*model.Host) string) string {
	out := File{
		Name:  cfg.Name,
		Build: Build{Kind: cfg.BuildType, Goal: cfg.BuildGoal, Pom: cfg.PomPath},
		Upload: Upload{
			Remote:      cfg.RemotePath,
			Backup:      ptrBool(cfg.Backup),
			MaxParallel: cfg.MaxParallel,
		},
		Before: cfg.Before,
		Health: cfg.HealthCmd,
		Log:    cfg.LogPath,
		Hook:   cfg.HookURL,
	}
	for _, e := range entries {
		after := splitLines(e.AfterCmd)
		targets := make([]Target, 0, len(e.Targets))
		for _, t := range e.Targets {
			targets = append(targets, Target{Host: logicalName(&t.Host), Remote: t.RemoteDir})
		}
		out.Artifacts = append(out.Artifacts, Entry{
			Artifact: e.Artifact,
			After:    after,
			Targets:  targets,
			Enabled:  ptrBool(e.Enabled),
		})
	}
	b, _ := yaml.Marshal(&out)
	return string(b)
}

func splitLines(s string) []string {
	lines := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' })
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func ptrBool(b bool) *bool { return &b }
