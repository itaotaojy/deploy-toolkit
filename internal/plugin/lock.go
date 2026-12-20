package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// LockEntry 单个已激活插件的锁定信息。
type LockEntry struct {
	Name             string `yaml:"name"`
	Version          string `yaml:"version"`
	SHA256           string `yaml:"sha256"`
	EntrypointSHA256 string `yaml:"entrypoint_sha256"`
	Source           string `yaml:"source"`
	InstalledAt      string `yaml:"installed_at"`
}

// LockFile plugins.lock.yaml 结构。
type LockFile struct {
	Version int         `yaml:"version"`
	Plugins []LockEntry `yaml:"plugins"`
}

// LockFilePath 锁文件路径：<dataDir>/plugins.lock.yaml。
func LockFilePath(dataDir string) string { return filepath.Join(dataDir, "plugins.lock.yaml") }

// PluginsRoot 插件安装根目录：<dataDir>/plugins。
func PluginsRoot(dataDir string) string { return filepath.Join(dataDir, "plugins") }

// PluginDir 某插件版本的安装目录：<dataDir>/plugins/<name>/<version>。
func PluginDir(dataDir, name, version string) string {
	return filepath.Join(PluginsRoot(dataDir), name, version)
}

// TempRoot 临时目录：<dataDir>/plugins/.tmp。
func TempRoot(dataDir string) string { return filepath.Join(PluginsRoot(dataDir), ".tmp") }

// ReadLockFile 读取 plugins.lock.yaml；文件不存在返回空锁（Version=1）。
func ReadLockFile(dataDir string) (*LockFile, error) {
	lf := &LockFile{Version: 1}
	data, err := os.ReadFile(LockFilePath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return lf, nil
		}
		return nil, fmt.Errorf("读取 plugins.lock.yaml 失败: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return lf, nil
	}
	if err := yaml.Unmarshal(data, lf); err != nil {
		return nil, fmt.Errorf("解析 plugins.lock.yaml 失败: %w", err)
	}
	if lf.Version == 0 {
		lf.Version = 1
	}
	return lf, nil
}

// WriteLockFile 原子写入 plugins.lock.yaml（先写临时文件再改名）。
func WriteLockFile(dataDir string, lf *LockFile) error {
	if lf == nil {
		lf = &LockFile{Version: 1}
	}
	if lf.Version == 0 {
		lf.Version = 1
	}
	sort.SliceStable(lf.Plugins, func(i, j int) bool { return lf.Plugins[i].Name < lf.Plugins[j].Name })
	data, err := yaml.Marshal(lf)
	if err != nil {
		return fmt.Errorf("序列化 plugins.lock.yaml 失败: %w", err)
	}
	path := LockFilePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("写入 plugins.lock.yaml 失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("提交 plugins.lock.yaml 失败: %w", err)
	}
	return nil
}

// Find 按名称查找锁定条目（返回副本指针；不存在返回 nil）。
func (l *LockFile) Find(name string) *LockEntry {
	if l == nil {
		return nil
	}
	for i := range l.Plugins {
		if l.Plugins[i].Name == name {
			e := l.Plugins[i]
			return &e
		}
	}
	return nil
}

// Upsert 新增或替换锁定条目。
func (l *LockFile) Upsert(e LockEntry) {
	for i := range l.Plugins {
		if l.Plugins[i].Name == e.Name {
			l.Plugins[i] = e
			return
		}
	}
	l.Plugins = append(l.Plugins, e)
}

// Remove 删除锁定条目，返回是否存在。
func (l *LockFile) Remove(name string) bool {
	for i := range l.Plugins {
		if l.Plugins[i].Name == name {
			l.Plugins = append(l.Plugins[:i], l.Plugins[i+1:]...)
			return true
		}
	}
	return false
}
