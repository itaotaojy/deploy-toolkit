package model

// PluginRecord 已安装插件记录（对应 plugins 表；同一 name 可存在多个 version 行用于回滚）。
type PluginRecord struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Kind         string `json:"kind"`
	Description  string `json:"description"`
	Source       string `json:"source"` // 索引名/official/verified/community/local
	SHA256       string `json:"sha256"`
	Tier         string `json:"tier"`
	ManifestJSON string `json:"manifest_json"`
	Enabled      bool   `json:"enabled"`
	InstalledAt  string `json:"installed_at"`
	LastUsedAt   string `json:"last_used_at"`
}

// PluginStep 部署配置中的插件步骤（config.PluginSteps 为它的 JSON 数组）。
type PluginStep struct {
	Plugin  string         `json:"plugin"`
	Version string         `json:"version,omitempty"`
	With    map[string]any `json:"with,omitempty"`
}
