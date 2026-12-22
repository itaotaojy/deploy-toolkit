// Package store 是 SQLite 存储层（纯 Go 驱动 modernc.org/sqlite）。
// 所有错误都带 SQL 上下文并落盘日志；对应 Rust 版 src/store.rs。
//
// Java 视角对照：
//   - sql.DB 接近 JDBC DataSource/连接池；Rows 是结果集，必须 defer Close()。
//   - Begin/Tx/Commit/Rollback 对应 JDBC 事务；defer tx.Rollback() 是安全兜底，
//     Commit 后 Rollback 会被忽略。
//   - 凭据不入库明文：密码/私钥口令先经 crypto 加密成 BLOB，读取时再解密。
//   - 表结构与迁移在 migrate() 中幂等执行：重复启动不会破坏已有数据。
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"deploy-toolkit-go/internal/crypto"
	"deploy-toolkit-go/internal/model"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// Store 数据库句柄集合（master key 仅在内存保留）。
type Store struct {
	db            *sql.DB
	masterKey     []byte
	masterKeyPath string
}

// New 连接并建表（幂等，启动时执行）；master key 在数据目录加载/创建。
func New(dbPath string) (*Store, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	dsn := "file:" + dbPath + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("连接 SQLite 失败: %s: %w", dbPath, err)
	}
	db.SetMaxOpenConns(5)

	keyPath := filepath.Join(dir, ".master.key")
	key, err := crypto.LoadOrCreateMasterKey(keyPath)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("加载 master key 失败: %s: %w", keyPath, err)
	}

	s := &Store{db: db, masterKey: key, masterKeyPath: keyPath}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	slog.Info("SQLite 就绪", "path", dbPath)
	return s, nil
}

// Close 关闭数据库连接。
func (s *Store) Close() error { return s.db.Close() }

const schema = `
CREATE TABLE IF NOT EXISTS hosts (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL DEFAULT 'root',
    auth_type TEXT NOT NULL DEFAULT 'password',
    private_key_path TEXT NOT NULL DEFAULT '',
    tag TEXT NOT NULL DEFAULT '',
    "group" TEXT NOT NULL DEFAULT 'Default',
    log_path TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS credentials (
    host_id TEXT PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    password_enc BLOB,
    passphrase_enc BLOB
);
CREATE TABLE IF NOT EXISTS deploy_configs (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    color TEXT NOT NULL DEFAULT '',
    group_name TEXT NOT NULL DEFAULT '',
    project_dir TEXT NOT NULL DEFAULT '',
    build_goal TEXT NOT NULL DEFAULT 'clean install',
    pom_path TEXT NOT NULL DEFAULT '',
    artifact_glob TEXT NOT NULL DEFAULT 'target/*.jar',
    artifact_path TEXT NOT NULL DEFAULT '',
    remote_path TEXT NOT NULL DEFAULT '/opt/app/',
    backup INTEGER NOT NULL DEFAULT 1,
    max_parallel INTEGER NOT NULL DEFAULT 4,
    before TEXT NOT NULL DEFAULT '[]',
    after TEXT NOT NULL DEFAULT '[]',
    health_cmd TEXT NOT NULL DEFAULT '',
    log_path TEXT NOT NULL DEFAULT '',
    hook_url TEXT NOT NULL DEFAULT '',
    skip_tests INTEGER NOT NULL DEFAULT 1,
    build_threads INTEGER,
    build_modules TEXT NOT NULL DEFAULT '',
    build_type TEXT NOT NULL DEFAULT 'maven',
    build_cache INTEGER NOT NULL DEFAULT 1,
    build_offline INTEGER NOT NULL DEFAULT 0,
    build_options TEXT NOT NULL DEFAULT '',
    plugin_steps TEXT NOT NULL DEFAULT '',
    git_enabled INTEGER NOT NULL DEFAULT 0,
    git_remote TEXT NOT NULL DEFAULT 'origin',
    git_branch TEXT NOT NULL DEFAULT 'main',
    git_allow_branch_override INTEGER NOT NULL DEFAULT 0,
    git_timeout_sec INTEGER NOT NULL DEFAULT 120,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS config_hosts (
    config_id TEXT NOT NULL REFERENCES deploy_configs(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    remote_dir TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (config_id, host_id)
);
CREATE TABLE IF NOT EXISTS artifact_entries (
    id TEXT PRIMARY KEY,
    config_id TEXT NOT NULL REFERENCES deploy_configs(id) ON DELETE CASCADE,
    artifact TEXT NOT NULL DEFAULT '',
    after_cmd TEXT NOT NULL DEFAULT '',
    sort INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS artifact_targets (
    entry_id TEXT NOT NULL REFERENCES artifact_entries(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    remote_dir TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (entry_id, host_id)
);
CREATE TABLE IF NOT EXISTS artifact_host_dirs (
    entry_id TEXT NOT NULL REFERENCES artifact_entries(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    remote_dir TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (entry_id, host_id)
);
CREATE TABLE IF NOT EXISTS log_sources (
    config_id TEXT NOT NULL REFERENCES deploy_configs(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    sort INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (config_id, host_id, path)
);
CREATE TABLE IF NOT EXISTS deploy_runs (
    id TEXT PRIMARY KEY,
    config_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'running',
    trigger TEXT NOT NULL DEFAULT 'manual',
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    log_path TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    commit_sha TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS schedules (
    id TEXT PRIMARY KEY,
    config_id TEXT NOT NULL REFERENCES deploy_configs(id) ON DELETE CASCADE,
    cron TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    last_run_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS saved_commands (
    id TEXT PRIMARY KEY,
    content TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT ''
);
`

// migrate 建表 + 旧库列迁移 + 旧数据迁移（幂等，可重复执行）。
func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema); err != nil {
		slog.Error("SQLite 建表失败", "err", err)
		return fmt.Errorf("建表失败: %w", err)
	}
	if err := s.migrateNotify(); err != nil {
		return err
	}
	if err := s.migratePlugins(); err != nil {
		return err
	}
	if err := s.migrateRemotebot(); err != nil {
		return err
	}
	// 旧库列迁移：已存在时忽略报错。
	alter := []string{
		"ALTER TABLE deploy_configs ADD COLUMN artifact_path TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE config_hosts ADD COLUMN remote_dir TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_configs ADD COLUMN hook_url TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE artifact_entries ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE deploy_configs ADD COLUMN skip_tests INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE deploy_configs ADD COLUMN build_threads INTEGER",
		"ALTER TABLE deploy_configs ADD COLUMN build_modules TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_configs ADD COLUMN build_type TEXT NOT NULL DEFAULT 'maven'",
		"ALTER TABLE deploy_configs ADD COLUMN build_cache INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE deploy_configs ADD COLUMN build_offline INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE deploy_configs ADD COLUMN build_options TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_configs ADD COLUMN plugin_steps TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE notify_logs ADD COLUMN not_before TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE notify_logs ADD COLUMN http_status INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE notify_logs ADD COLUMN response_summary TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE notify_logs ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE deploy_configs ADD COLUMN git_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE deploy_configs ADD COLUMN git_remote TEXT NOT NULL DEFAULT 'origin'",
		"ALTER TABLE deploy_configs ADD COLUMN git_branch TEXT NOT NULL DEFAULT 'main'",
		"ALTER TABLE deploy_configs ADD COLUMN git_allow_branch_override INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE deploy_configs ADD COLUMN git_timeout_sec INTEGER NOT NULL DEFAULT 120",
		"ALTER TABLE deploy_runs ADD COLUMN branch TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_runs ADD COLUMN commit_sha TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_configs ADD COLUMN color TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE deploy_configs ADD COLUMN group_name TEXT NOT NULL DEFAULT ''",
	}
	for _, q := range alter {
		if _, err := s.db.Exec(q); err != nil {
			slog.Debug("列已存在，跳过迁移", "sql", q, "err", err)
		}
	}

	// 旧数据迁移：单产物配置转换为一条产物品目（WHERE NOT EXISTS 保证只处理未迁移的）。
	rows, err := s.db.Query(`SELECT id, artifact_path, artifact_glob, after FROM deploy_configs
		WHERE NOT EXISTS (SELECT 1 FROM artifact_entries e WHERE e.config_id = deploy_configs.id)`)
	if err != nil {
		return fmt.Errorf("查询待迁移旧配置失败: %w", err)
	}
	type legacyRow struct{ id, path, glob, after string }
	var legacy []legacyRow
	for rows.Next() {
		var r legacyRow
		if err := rows.Scan(&r.id, &r.path, &r.glob, &r.after); err != nil {
			rows.Close()
			return fmt.Errorf("读取待迁移旧配置失败: %w", err)
		}
		legacy = append(legacy, r)
	}
	rows.Close()
	for _, r := range legacy {
		artifact := r.glob
		if strings.TrimSpace(r.path) != "" {
			artifact = r.path
		}
		var after []string
		_ = json.Unmarshal([]byte(r.after), &after)
		entryID := newID()
		if _, err := s.db.Exec(
			"INSERT INTO artifact_entries (id, config_id, artifact, after_cmd, sort) VALUES (?,?,?,?,0)",
			entryID, r.id, artifact, strings.Join(after, "\n"),
		); err != nil {
			slog.Error("迁移配置产物品目失败", "config", r.id, "err", err)
			continue
		}
		hr, err := s.db.Query("SELECT host_id, remote_dir FROM config_hosts WHERE config_id = ?", r.id)
		if err != nil {
			continue
		}
		n := 0
		for hr.Next() {
			var hid, rd string
			if err := hr.Scan(&hid, &rd); err != nil {
				break
			}
			if _, e := s.db.Exec(
				"INSERT OR IGNORE INTO artifact_targets (entry_id, host_id, remote_dir) VALUES (?,?,?)",
				entryID, hid, rd,
			); e != nil {
				slog.Error("迁移主机目标失败", "config", r.id, "host", hid, "err", e)
				continue
			}
			n++
		}
		hr.Close()
		slog.Info("旧配置已迁移为单产物品目", "config", r.id, "hosts", n)
	}

	// 把已有目标目录灌入目录记忆表（已存在的行不覆盖）。
	if _, err := s.db.Exec(
		`INSERT OR IGNORE INTO artifact_host_dirs (entry_id, host_id, remote_dir)
		 SELECT entry_id, host_id, remote_dir FROM artifact_targets WHERE remote_dir <> ''`,
	); err != nil {
		slog.Error("迁移历史远程目录到 artifact_host_dirs 失败", "err", err)
	}
	return nil
}

func newID() string { return uuid.NewString() }

func now() string { return model.Now() }

// ---------- hosts ----------

// ListHosts 全部主机（按名称排序）。
func (s *Store) ListHosts() ([]model.Host, error) {
	rows, err := s.db.Query(
		`SELECT id,name,host,port,username,auth_type,private_key_path,tag,"group",log_path,description,created_at
		 FROM hosts ORDER BY name`)
	if err != nil {
		slog.Error("list_hosts 失败", "err", err)
		return nil, fmt.Errorf("查询 hosts 失败: %w", err)
	}
	defer rows.Close()
	var out []model.Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetHost 按 id 取主机。
func (s *Store) GetHost(id string) (*model.Host, error) {
	list, err := s.ListHosts()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

// FindHostByLogicalName 按 name 或 tag 匹配（大小写不敏感，与原版 findByLogicalName 一致）。
func (s *Store) FindHostByLogicalName(name string) (*model.Host, error) {
	list, err := s.ListHosts()
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(name)
	for i := range list {
		h := &list[i]
		if strings.ToLower(h.Name) == lower || strings.ToLower(h.Tag) == lower {
			return h, nil
		}
	}
	return nil, nil
}

// UpsertHost 新增或更新主机。
func (s *Store) UpsertHost(h *model.Host) error {
	created := h.CreatedAt
	if created == "" {
		created = now()
	}
	_, err := s.db.Exec(
		`INSERT INTO hosts (id,name,host,port,username,auth_type,private_key_path,tag,"group",log_path,description,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, host=excluded.host, port=excluded.port,
		   username=excluded.username, auth_type=excluded.auth_type, private_key_path=excluded.private_key_path,
		   tag=excluded.tag, "group"=excluded."group", log_path=excluded.log_path, description=excluded.description`,
		h.ID, h.Name, h.Host, h.Port, h.Username, h.AuthType, h.PrivateKeyPath, h.Tag, h.Group, h.LogPath, h.Description, created,
	)
	if err != nil {
		slog.Error("upsert_host 失败", "host", h.Name, "addr", h.Host, "err", err)
		return fmt.Errorf("保存主机失败: %s (%s): %w", h.Name, h.Host, err)
	}
	return nil
}

// DeleteHost 删除主机。
func (s *Store) DeleteHost(id string) error {
	if _, err := s.db.Exec("DELETE FROM hosts WHERE id=?", id); err != nil {
		slog.Error("delete_host 失败", "id", id, "err", err)
		return fmt.Errorf("删除主机失败: %w", err)
	}
	return nil
}

// ---------- host tags（主机标签库） ----------

const settingHostTags = "host_tags"

// ListHostTags 读取标签库（settings.host_tags，JSON 字符串数组）：去空、去重（大小写不敏感）并保持顺序。
func (s *Store) ListHostTags() ([]string, error) {
	raw, err := s.GetSetting(settingHostTags)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		slog.Warn("解析 host_tags 失败，按空标签库处理", "err", err)
		return nil, nil
	}
	return normalizeHostTags(tags), nil
}

// SaveHostTags 保存标签库（去空、去重、大小写不敏感，保留首次出现的写法）。
func (s *Store) SaveHostTags(tags []string) error {
	b, err := json.Marshal(normalizeHostTags(tags))
	if err != nil {
		return fmt.Errorf("序列化标签库失败: %w", err)
	}
	return s.SetSetting(settingHostTags, string(b))
}

// DeleteHostTag 清空所有使用该标签（大小写不敏感）的主机标签，返回受影响的主机数。
func (s *Store) DeleteHostTag(tag string) (int64, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return 0, nil
	}
	res, err := s.db.Exec(`UPDATE hosts SET tag='' WHERE lower(trim(tag))=lower(?)`, tag)
	if err != nil {
		slog.Error("delete_host_tag 失败", "tag", tag, "err", err)
		return 0, fmt.Errorf("删除标签失败: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// normalizeHostTags 去空白、去重（大小写不敏感，保留首次出现的写法）并保持原顺序。
func normalizeHostTags(tags []string) []string {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanHost(r rowScanner) (model.Host, error) {
	var h model.Host
	if err := r.Scan(&h.ID, &h.Name, &h.Host, &h.Port, &h.Username, &h.AuthType, &h.PrivateKeyPath,
		&h.Tag, &h.Group, &h.LogPath, &h.Description, &h.CreatedAt); err != nil {
		return h, fmt.Errorf("读取主机失败: %w", err)
	}
	return h, nil
}

// ---------- credentials ----------

// GetCredential 读取解密后的凭据；解密失败按空值处理（与 Rust 版 .ok() 一致）。
func (s *Store) GetCredential(hostID string) (model.HostCredential, error) {
	row := s.db.QueryRow(
		"SELECT password_enc, passphrase_enc FROM credentials WHERE host_id=?", hostID)
	var pwEnc, phEnc []byte
	switch err := row.Scan(&pwEnc, &phEnc); err {
	case nil:
	case sql.ErrNoRows:
		return model.HostCredential{}, nil
	default:
		slog.Error("get_credential 失败", "host", hostID, "err", err)
		return model.HostCredential{}, fmt.Errorf("查询凭据失败: %w", err)
	}
	dec := func(blob []byte) *string {
		if len(blob) == 0 {
			return nil
		}
		v, err := crypto.Decrypt(s.masterKey, blob)
		if err != nil {
			slog.Error("解密凭据失败", "host", hostID, "err", err)
			return nil
		}
		return &v
	}
	return model.HostCredential{Password: dec(pwEnc), Passphrase: dec(phEnc)}, nil
}

// SetPassword 写入密码；空字符串视为清除。
func (s *Store) SetPassword(hostID string, password *string) error {
	var enc []byte
	if password != nil && *password != "" {
		b, err := crypto.Encrypt(s.masterKey, *password)
		if err != nil {
			return err
		}
		enc = b
	}
	_, err := s.db.Exec(
		`INSERT INTO credentials (host_id, password_enc, passphrase_enc) VALUES (?,?,NULL)
		 ON CONFLICT(host_id) DO UPDATE SET password_enc=excluded.password_enc`,
		hostID, enc,
	)
	if err != nil {
		slog.Error("set_password 失败", "host", hostID, "err", err)
		return fmt.Errorf("保存密码失败 host=%s: %w", hostID, err)
	}
	return nil
}

// SetPassphrase 写入私钥口令；空字符串视为清除。
func (s *Store) SetPassphrase(hostID string, passphrase *string) error {
	var enc []byte
	if passphrase != nil && *passphrase != "" {
		b, err := crypto.Encrypt(s.masterKey, *passphrase)
		if err != nil {
			return err
		}
		enc = b
	}
	_, err := s.db.Exec(
		`INSERT INTO credentials (host_id, password_enc, passphrase_enc) VALUES (?,NULL,?)
		 ON CONFLICT(host_id) DO UPDATE SET passphrase_enc=excluded.passphrase_enc`,
		hostID, enc,
	)
	if err != nil {
		slog.Error("set_passphrase 失败", "host", hostID, "err", err)
		return fmt.Errorf("保存 passphrase 失败 host=%s: %w", hostID, err)
	}
	return nil
}
