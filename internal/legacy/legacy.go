// Package legacy 从旧 IntelliJ 插件 ~/.deploy-toolkit/ 导入服务器与凭据。
// 旧格式：servers.json（camelCase 字段）+ secrets.bin（AES-128-GCM，原始 16 字节 .master.key）。
// 对应 Rust 版 src/legacy_import.rs。
package legacy

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"deploy-toolkit-go/internal/crypto"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

// Summary 导入结果汇总。
type Summary struct {
	Added           int
	Skipped         int
	WithCredentials int
	Details         []string
}

type legacyServer struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Host           string `json:"host"`
	Port           int64  `json:"port"`
	Username       string `json:"username"`
	AuthType       string `json:"authType"`
	PrivateKeyPath string `json:"privateKeyPath"`
	Description    string `json:"description"`
	Tag            string `json:"tag"`
	Group          string `json:"group"`
	LogPath        string `json:"logPath"`
}

type legacyStore struct {
	Servers []legacyServer `json:"servers"`
}

type legacySecret struct {
	Password   string `json:"password"`
	Passphrase string `json:"passphrase"`
}

// Dir 旧数据目录（供 UI 提示展示）。
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".deploy-toolkit")
}

// Import 执行导入。旧目录不存在时报错。
func Import(s *store.Store) (*Summary, error) {
	dir := Dir()
	serversPath := filepath.Join(dir, "servers.json")
	info, err := os.Stat(serversPath)
	if err != nil || info.IsDir() {
		slog.Error("未找到旧插件数据目录", "dir", dir)
		return nil, fmt.Errorf("未找到旧插件数据目录 %s（servers.json 不存在）", dir)
	}
	slog.Info("开始导入旧数据", "dir", dir)
	raw, err := os.ReadFile(serversPath)
	if err != nil {
		return nil, fmt.Errorf("读取 servers.json 失败: %w", err)
	}
	var legacy legacyStore
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return nil, fmt.Errorf("解析 servers.json 失败（非旧插件格式？）: %w", err)
	}

	// 解密旧凭据
	secrets := map[string]legacySecret{}
	key, keyErr := os.ReadFile(filepath.Join(dir, ".master.key"))
	blob, blobErr := os.ReadFile(filepath.Join(dir, "secrets.bin"))
	if keyErr == nil && blobErr == nil && len(key) == 16 {
		if plain, err := crypto.LegacyDecrypt(key, blob); err != nil {
			slog.Error("旧凭据解密失败（密码将不会被导入）", "err", err)
		} else if e := json.Unmarshal(plain, &secrets); e != nil {
			slog.Warn("旧 secrets 解析失败", "err", e)
		}
	} else {
		slog.Warn("旧凭据文件缺失或 key 长度异常，跳过凭据导入")
	}

	sum := &Summary{}
	existing := map[string]bool{}
	if hosts, err := s.ListHosts(); err == nil {
		for _, h := range hosts {
			existing[h.ID] = true
		}
	}

	for _, sv := range legacy.Servers {
		if strings.TrimSpace(sv.ID) == "" || strings.TrimSpace(sv.Host) == "" {
			sum.Skipped++
			sum.Details = append(sum.Details, "跳过无效记录（id/host 为空）: "+sv.Name)
			continue
		}
		if existing[sv.ID] {
			sum.Skipped++
			sum.Details = append(sum.Details, fmt.Sprintf("跳过已存在: %s (%s)", sv.Name, sv.Host))
			continue
		}
		port := sv.Port
		if port < 1 || port > 65535 {
			port = 22
		}
		username := sv.Username
		if strings.TrimSpace(username) == "" {
			username = "root"
		}
		authType := "password"
		if sv.AuthType == "PRIVATE_KEY" {
			authType = "private_key"
		}
		group := sv.Group
		if strings.TrimSpace(group) == "" {
			group = "Default"
		}
		host := &model.Host{
			ID:             sv.ID,
			Name:           pickName(sv.Name, sv.Host),
			Host:           sv.Host,
			Port:           port,
			Username:       username,
			AuthType:       authType,
			PrivateKeyPath: sv.PrivateKeyPath,
			Tag:            sv.Tag,
			Group:          group,
			LogPath:        sv.LogPath,
			Description:    sv.Description,
		}
		if err := s.UpsertHost(host); err != nil {
			slog.Error("导入主机失败", "host", host.Name, "err", err)
			sum.Details = append(sum.Details, fmt.Sprintf("导入失败 %s: %v", host.Name, err))
			continue
		}
		if sec, ok := secrets[sv.ID]; ok {
			if strings.TrimSpace(sec.Password) != "" {
				pw := sec.Password
				if err := s.SetPassword(host.ID, &pw); err != nil {
					slog.Error("导入密码失败", "host", host.Name, "err", err)
				} else {
					sum.WithCredentials++
				}
			}
			if strings.TrimSpace(sec.Passphrase) != "" {
				ph := sec.Passphrase
				if err := s.SetPassphrase(host.ID, &ph); err != nil {
					slog.Error("导入 passphrase 失败", "host", host.Name, "err", err)
				}
			}
		}
		sum.Added++
		sum.Details = append(sum.Details, fmt.Sprintf("已导入: %s (%s)", host.Name, host.Host))
	}
	slog.Info("旧数据导入完成", "added", sum.Added, "skipped", sum.Skipped, "creds", sum.WithCredentials)
	return sum, nil
}

func pickName(name, host string) string {
	if strings.TrimSpace(name) == "" {
		return host
	}
	return name
}
