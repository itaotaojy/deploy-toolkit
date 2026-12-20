// Package svcdir 解析桌面端 / 服务端数据目录（叶子包，不依赖业务包，供 appinit、backend、winservice 共用）。
package svcdir

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// 数据目录相关常量。
const (
	DesktopDirName = ".deploy-toolkit-rs"
	ServiceDirName = "DeployToolkit"
	ConfigFileName = "config.yaml"
	DBFileName     = "deploy-toolkit-rs.db"
)

// Desktop 桌面端默认数据目录：%USERPROFILE%\.deploy-toolkit-rs。
func Desktop() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, DesktopDirName)
}

// Service 服务端默认数据目录：Windows 为 %ProgramData%\DeployToolkit，其他平台退化为桌面目录。
func Service() string {
	if runtime.GOOS == "windows" {
		pd := strings.TrimSpace(os.Getenv("ProgramData"))
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, ServiceDirName)
	}
	return Desktop()
}

// ResolveService 解析服务数据目录：显式参数 > 默认目录下 config.yaml 的 data_dir > 默认目录。
func ResolveService(flagValue string) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	def := Service()
	if data, err := os.ReadFile(filepath.Join(def, ConfigFileName)); err == nil {
		var cfg struct {
			DataDir string `yaml:"data_dir"`
		}
		if yaml.Unmarshal(data, &cfg) == nil && strings.TrimSpace(cfg.DataDir) != "" {
			return cfg.DataDir
		}
	}
	return def
}
