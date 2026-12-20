package appinit

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/logging"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/svcdir"
)

// FileConfig 服务配置文件（<data_dir>/config.yaml）。
type FileConfig struct {
	DataDir          string       `yaml:"data_dir"`
	LogLevel         string       `yaml:"log_level"`
	Tools            ToolsConfig  `yaml:"tools"`
	BuildTimeoutMins int          `yaml:"build_timeout_mins"`
	HTTP             HTTPConfig   `yaml:"http"`
	Notify           NotifyConfig `yaml:"notify"`
}

// ToolsConfig 工具链路径（空 = 系统级 PATH 自动探测）。
type ToolsConfig struct {
	MavenPath  string `yaml:"maven_path"`
	JavaHome   string `yaml:"java_home"`
	GradlePath string `yaml:"gradle_path"`
	GoPath     string `yaml:"go_path"`
	NodePath   string `yaml:"node_path"`
	PythonPath string `yaml:"python_path"`
	GitPath    string `yaml:"git_path"`
}

// HTTPConfig 预留的本机 HTTP 监听配置（默认关闭）。
type HTTPConfig struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
}

// NotifyConfig 通知相关配置（服务模式系统通知恒为 false）。
type NotifyConfig struct {
	SystemNotifications bool `yaml:"system_notifications"`
}

// ConfigFileName 服务配置文件名。
const ConfigFileName = "config.yaml"

// LoadConfig 读取 <dataDir>/config.yaml；文件不存在或解析失败时返回默认配置（解析失败会打日志）。
func LoadConfig(dataDir string) FileConfig {
	cfg := FileConfig{
		DataDir:          dataDir,
		LogLevel:         "info",
		BuildTimeoutMins: 30,
		HTTP:             HTTPConfig{Enabled: false, Listen: "127.0.0.1:8787"},
		Notify:           NotifyConfig{SystemNotifications: false},
	}
	data, err := os.ReadFile(filepath.Join(dataDir, ConfigFileName))
	if err != nil {
		return cfg
	}
	if uerr := yaml.Unmarshal(data, &cfg); uerr != nil {
		slog.Warn("解析服务配置文件失败，使用默认配置", "file", ConfigFileName, "err", uerr)
		return cfg
	}
	if cfg.DataDir == "" {
		cfg.DataDir = dataDir
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	return cfg
}

// WriteDefaultConfig 在数据目录写入默认 config.yaml（已存在时不覆盖），返回配置文件路径。
func WriteDefaultConfig(dataDir string) (string, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dataDir, ConfigFileName)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	cfg := FileConfig{
		DataDir:          dataDir,
		LogLevel:         "info",
		BuildTimeoutMins: 30,
		HTTP:             HTTPConfig{Enabled: false, Listen: "127.0.0.1:8787"},
		Notify:           NotifyConfig{SystemNotifications: false},
	}
	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// ApplyFileConfig 把 config.yaml 中的非空项写入全局设置（服务模式下配置文件优先）。
func ApplyFileConfig(db *store.Store, cfg FileConfig) {
	pairs := [][2]string{
		{"maven_path", cfg.Tools.MavenPath},
		{"java_home", cfg.Tools.JavaHome},
		{"gradle_path", cfg.Tools.GradlePath},
		{"go_path", cfg.Tools.GoPath},
		{"node_path", cfg.Tools.NodePath},
		{"python_path", cfg.Tools.PythonPath},
	}
	for _, p := range pairs {
		if v := strings.TrimSpace(p[1]); v != "" {
			_ = db.SetSetting(p[0], v)
		}
	}
	if cfg.BuildTimeoutMins > 0 {
		_ = db.SetSetting("build_timeout_mins", fmt.Sprintf("%d", cfg.BuildTimeoutMins))
	}
}

// ResolveServiceDataDir 解析服务数据目录：显式参数 > config.yaml > 默认 C:\ProgramData\DeployToolkit。
func ResolveServiceDataDir(flagValue string) string { return svcdir.ResolveService(flagValue) }

// ---------- 数据迁移 ----------

// MigrateResult 迁移结果摘要。
type MigrateResult struct {
	Source          string
	Dest            string
	Copied          []string
	Skipped         []string
	AlreadyMigrated bool
}

// MigrateFrom 把桌面版数据目录复制到服务数据目录：数据库、master key、known_hosts、日志。
// 不删除源目录；目标目录已有数据库时跳过并标记 AlreadyMigrated。
// allowBusy 为 true 时忽略源目录被占用（GUI 自己触发安装时需要）。
func MigrateFrom(src, dst string, allowBusy bool) (MigrateResult, error) {
	res := MigrateResult{Source: src, Dest: dst}
	absSrc, err1 := filepath.Abs(src)
	absDst, err2 := filepath.Abs(dst)
	if err1 != nil || err2 != nil {
		return res, errors.New("解析数据目录路径失败")
	}
	if strings.EqualFold(absSrc, absDst) {
		return res, errors.New("源数据目录与目标数据目录相同，无需迁移")
	}
	if _, err := os.Stat(src); err != nil {
		return res, fmt.Errorf("源数据目录不存在: %s", src)
	}
	if !allowBusy {
		if lk := instance.ReadLock(src); lk != nil && lk.PID != os.Getpid() && instance.ProcessAlive(lk.PID) {
			return res, &instance.BusyError{Holder: *lk}
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "deploy-toolkit-rs.db")); err == nil {
		res.AlreadyMigrated = true
		return res, nil
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return res, fmt.Errorf("创建目标数据目录失败: %w", err)
	}

	topFiles := []string{"deploy-toolkit-rs.db", "deploy-toolkit-rs.db-wal", "deploy-toolkit-rs.db-shm", ".master.key", "known_hosts"}
	for _, name := range topFiles {
		s := filepath.Join(src, name)
		if _, err := os.Stat(s); err != nil {
			continue
		}
		d := filepath.Join(dst, name)
		if err := copyFileMode(s, d, 0o600); err != nil {
			return res, fmt.Errorf("复制 %s 失败: %w", name, err)
		}
		res.Copied = append(res.Copied, name)
	}

	// 软件日志与部署运行日志（尽力复制，单文件失败不阻断）
	logsDir := filepath.Join(src, "logs")
	if entries, err := os.ReadDir(logsDir); err == nil {
		_ = os.MkdirAll(filepath.Join(dst, "logs"), 0o755)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasPrefix(name, "dtk.log") && !strings.HasPrefix(name, "crash.log") {
				continue
			}
			s := filepath.Join(logsDir, name)
			d := filepath.Join(dst, "logs", name)
			if err := copyFileMode(s, d, 0o644); err != nil {
				res.Skipped = append(res.Skipped, "logs/"+name)
				continue
			}
			res.Copied = append(res.Copied, "logs/"+name)
		}
	}
	runsDir := filepath.Join(logsDir, "runs")
	if entries, err := os.ReadDir(runsDir); err == nil {
		_ = os.MkdirAll(filepath.Join(dst, "logs", "runs"), 0o700)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			s := filepath.Join(runsDir, e.Name())
			d := filepath.Join(dst, "logs", "runs", e.Name())
			if err := copyFileMode(s, d, 0o600); err != nil {
				res.Skipped = append(res.Skipped, "logs/runs/"+e.Name())
				continue
			}
			res.Copied = append(res.Copied, "logs/runs/"+e.Name())
		}
	}
	return res, nil
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, mode)
}

// LastLogLines 读取数据目录 logs/dtk.log（含按天滚动归档）末尾最多 maxLines 行，用于启动失败排查。
func LastLogLines(dataDir string, maxLines int) []string {
	if maxLines <= 0 {
		maxLines = 20
	}
	logsDir := filepath.Join(dataDir, "logs")
	var lines []string
	if data, err := os.ReadFile(filepath.Join(logsDir, logging.AppLogName)); err == nil {
		for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, l)
			}
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines
}

// NowText 当前本地时间文本（ready 文件/日志展示统一格式）。
func NowText() string { return model.Now() }

// StartedAt 服务启动时间（保留以便测试注入）。
var StartedAt = func() time.Time { return time.Now() }
