package store

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"deploy-toolkit-go/internal/model"
)

const pluginSchema = `
CREATE TABLE IF NOT EXISTS plugins (
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'step',
    description TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL DEFAULT '',
    tier TEXT NOT NULL DEFAULT 'community',
    manifest_json TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1,
    installed_at TEXT NOT NULL DEFAULT '',
    last_used_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (name, version)
);
CREATE TABLE IF NOT EXISTS plugin_index_cache (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    fetched_at TEXT NOT NULL DEFAULT '',
    etag TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT ''
);
`

// migratePlugins 建插件相关表（幂等）。
func (s *Store) migratePlugins() error {
	if _, err := s.db.Exec(pluginSchema); err != nil {
		slog.Error("SQLite 建插件表失败", "err", err)
		return fmt.Errorf("建插件表失败: %w", err)
	}
	return nil
}

// ListPlugins 全部已安装插件记录（按名称、版本排序）。
func (s *Store) ListPlugins() ([]model.PluginRecord, error) {
	rows, err := s.db.Query(`SELECT name,version,kind,description,source,sha256,tier,manifest_json,enabled,installed_at,last_used_at
		FROM plugins ORDER BY name, installed_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询插件列表失败: %w", err)
	}
	defer rows.Close()
	var out []model.PluginRecord
	for rows.Next() {
		var p model.PluginRecord
		var enabled int
		if err := rows.Scan(&p.Name, &p.Version, &p.Kind, &p.Description, &p.Source, &p.SHA256, &p.Tier, &p.ManifestJSON, &enabled, &p.InstalledAt, &p.LastUsedAt); err != nil {
			return nil, fmt.Errorf("读取插件记录失败: %w", err)
		}
		p.Enabled = enabled != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPlugin 读取指定 name@version 记录（不存在返回 nil, nil）。
func (s *Store) GetPlugin(name, version string) (*model.PluginRecord, error) {
	var p model.PluginRecord
	var enabled int
	err := s.db.QueryRow(`SELECT name,version,kind,description,source,sha256,tier,manifest_json,enabled,installed_at,last_used_at
		FROM plugins WHERE name=? AND version=?`, name, version).
		Scan(&p.Name, &p.Version, &p.Kind, &p.Description, &p.Source, &p.SHA256, &p.Tier, &p.ManifestJSON, &enabled, &p.InstalledAt, &p.LastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取插件记录失败: %w", err)
	}
	p.Enabled = enabled != 0
	return &p, nil
}

// UpsertPlugin 新增或覆盖插件记录。
func (s *Store) UpsertPlugin(p *model.PluginRecord) error {
	if p == nil {
		return fmt.Errorf("插件记录为空")
	}
	if p.InstalledAt == "" {
		p.InstalledAt = now()
	}
	if p.ManifestJSON == "" {
		p.ManifestJSON = "{}"
	}
	if p.Tier == "" {
		p.Tier = "community"
	}
	if p.Kind == "" {
		p.Kind = "step"
	}
	_, err := s.db.Exec(`INSERT INTO plugins (name,version,kind,description,source,sha256,tier,manifest_json,enabled,installed_at,last_used_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(name,version) DO UPDATE SET kind=excluded.kind, description=excluded.description,
		  source=excluded.source, sha256=excluded.sha256, tier=excluded.tier, manifest_json=excluded.manifest_json,
		  enabled=excluded.enabled, installed_at=excluded.installed_at, last_used_at=excluded.last_used_at`,
		p.Name, p.Version, p.Kind, p.Description, p.Source, p.SHA256, p.Tier, p.ManifestJSON, boolToInt(p.Enabled), p.InstalledAt, p.LastUsedAt)
	if err != nil {
		slog.Error("upsert_plugin 失败", "name", p.Name, "version", p.Version, "err", err)
		return fmt.Errorf("保存插件记录失败: %w", err)
	}
	return nil
}

// SetPluginEnabled 启用/禁用指定插件版本。
func (s *Store) SetPluginEnabled(name, version string, enabled bool) error {
	_, err := s.db.Exec(`UPDATE plugins SET enabled=? WHERE name=? AND version=?`, boolToInt(enabled), name, version)
	if err != nil {
		return fmt.Errorf("更新插件启用状态失败: %w", err)
	}
	return nil
}

// TouchPluginUsed 记录插件最近使用时间。
func (s *Store) TouchPluginUsed(name, version string) error {
	_, err := s.db.Exec(`UPDATE plugins SET last_used_at=? WHERE name=? AND version=?`, now(), name, version)
	return err
}

// DeletePlugin 删除指定插件版本记录。
func (s *Store) DeletePlugin(name, version string) error {
	if _, err := s.db.Exec(`DELETE FROM plugins WHERE name=? AND version=?`, name, version); err != nil {
		return fmt.Errorf("删除插件记录失败: %w", err)
	}
	return nil
}

// DeletePluginByName 删除某插件的全部版本记录。
func (s *Store) DeletePluginByName(name string) error {
	if _, err := s.db.Exec(`DELETE FROM plugins WHERE name=?`, name); err != nil {
		return fmt.Errorf("删除插件记录失败: %w", err)
	}
	return nil
}

// GetPluginIndexCache 读取索引缓存（fetchedAt/etag/body）；无缓存时返回空串。
func (s *Store) GetPluginIndexCache() (fetchedAt, etag, body string, err error) {
	err = s.db.QueryRow(`SELECT fetched_at, etag, body FROM plugin_index_cache WHERE id=1`).Scan(&fetchedAt, &etag, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", fmt.Errorf("读取插件索引缓存失败: %w", err)
	}
	return fetchedAt, etag, body, nil
}

// SetPluginIndexCache 写入索引缓存（单行覆盖）。
func (s *Store) SetPluginIndexCache(fetchedAt, etag, body string) error {
	_, err := s.db.Exec(`INSERT INTO plugin_index_cache (id,fetched_at,etag,body) VALUES (1,?,?,?)
		ON CONFLICT(id) DO UPDATE SET fetched_at=excluded.fetched_at, etag=excluded.etag, body=excluded.body`, fetchedAt, etag, body)
	if err != nil {
		return fmt.Errorf("保存插件索引缓存失败: %w", err)
	}
	return nil
}
