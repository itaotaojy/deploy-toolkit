// Package model 定义部署工具的领域类型与 UI/后台之间的命令、事件通道类型。
// 对应 Rust 版 src/store.rs 的结构体与 src/events.rs。
//
// Java 视角对照：
//   - Go struct 接近 Java POJO/Bean；字段首字母大写表示对外可导出（public），
//     小写则为包内私有（private）。
//   - 反引号中的 json:"..." 是结构体标签，类似 Jackson 的 @JsonProperty；
//     用于 JSON 序列化/反序列化时映射字段名。
//   - []string 是字符串切片（接近 List<String>）；*int64 / *string 是可空指针，
//     nil 表示“未设置”，与普通值类型区分。
//   - 本包不持有业务逻辑，只放跨层传递的数据结构。
package model

import "time"

// Host 主机配置（不含凭据；凭据在 store 凭据表加密存放）。
type Host struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Host           string `json:"host"`
	Port           int64  `json:"port"`
	Username       string `json:"username"`
	AuthType       string `json:"auth_type"` // password | private_key
	PrivateKeyPath string `json:"private_key_path"`
	Tag            string `json:"tag"`
	Group          string `json:"group"`
	LogPath        string `json:"log_path"`
	Description    string `json:"description"`
	CreatedAt      string `json:"created_at"`
}

// DeployConfig 部署配置。
type DeployConfig struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Color        string   `json:"color"` // 配置配色（#RRGGBB，空表示默认）
	Group        string   `json:"group"` // 配置分组（空表示未分组）
	ProjectDir   string   `json:"project_dir"`
	BuildGoal    string   `json:"build_goal"`
	PomPath      string   `json:"pom_path"`
	ArtifactGlob string   `json:"artifact_glob"`
	ArtifactPath string   `json:"artifact_path"`
	RemotePath   string   `json:"remote_path"`
	Backup       bool     `json:"backup"`
	MaxParallel  int64    `json:"max_parallel"`
	Before       []string `json:"before"`
	After        []string `json:"after"`
	HealthCmd    string   `json:"health_cmd"`
	LogPath      string   `json:"log_path"`
	HookURL      string   `json:"hook_url"`
	SkipTests    bool     `json:"skip_tests"`
	BuildThreads *int64   `json:"build_threads"`
	BuildModules string   `json:"build_modules"`
	BuildType    string   `json:"build_type"`
	BuildCache   bool     `json:"build_cache"`
	BuildOffline bool     `json:"build_offline"`
	// BuildOptions 新构建插件（gradle/go/npm/python）的选项 JSON，结构由各插件 ConfigSchema 决定。
	BuildOptions string `json:"build_options"`
	// PluginSteps 插件步骤 JSON 数组（[]PluginStep），在 BUILD 成功后依次执行。
	PluginSteps string `json:"plugin_steps"`
	// Git 拉取与切分支（构建前可选步骤）。
	GitEnabled             bool   `json:"git_enabled"`
	GitRemote              string `json:"git_remote"`
	GitBranch              string `json:"git_branch"`
	GitAllowBranchOverride bool   `json:"git_allow_branch_override"`
	GitTimeoutSec          int64  `json:"git_timeout_sec"`
	CreatedAt              string `json:"created_at"`
	UpdatedAt              string `json:"updated_at"`
}

// DeployRun 一次部署运行记录。
type DeployRun struct {
	ID         string
	ConfigID   string
	Status     string // running | success | fail
	Trigger    string // manual | schedule | build | restart | feishu_bot | dingtalk_bot | ...
	StartedAt  string
	FinishedAt string
	Summary    string
	LogPath    string
	Branch     string // Git 同步使用的分支（未启用为空）
	CommitSHA  string // Git 同步后的 HEAD 完整 SHA（未启用为空）
}

// Schedule 定时任务。
type Schedule struct {
	ID         string
	ConfigID   string
	ConfigName string
	Cron       string
	Enabled    bool
	AutoStop   bool
	LastRunAt  string
}

// HostTarget 配置绑定的主机目标：主机 + 该主机独立的远程目录（空 = 用配置默认 remote_path）。
type HostTarget struct {
	Host      Host
	RemoteDir string
}

// ArtifactEntry 产物品目：一个项目构建一次可产出多个 jar，各自上传到不同主机/目录。
type ArtifactEntry struct {
	ID       string
	Artifact string
	AfterCmd string
	Targets  []HostTarget
	Enabled  bool
}

// LogSource 配置绑定的远程日志源（主机 + 完整路径）。
type LogSource struct {
	HostID string
	Path   string
}

// HostCredential 解密后的凭据（不持久化明文）。
type HostCredential struct {
	Password   *string
	Passphrase *string
}

// RemoteEntry 远程目录条目（日志文件选择器用）。
type RemoteEntry struct {
	Name     string
	Path     string
	IsDir    bool
	Size     uint64
	Modified int64
}

// UpdateRelease 检查到的新版本信息（已按当前平台挑好安装包资产）。
type UpdateRelease struct {
	Tag       string
	Name      string
	Notes     string
	AssetName string
	AssetURL  string
	AssetSize uint64
}

// Now 当前时间，格式与 Rust 版一致：YYYY-MM-DD HH:MM:SS（本地时区）。
func Now() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
