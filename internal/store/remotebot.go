package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"deploy-toolkit-go/internal/crypto"
	"deploy-toolkit-go/internal/model"
)

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func normalizeGitTimeout(v int64) int64 {
	if v <= 0 {
		return 120
	}
	if v > 3600 {
		return 3600
	}
	return v
}

// migrateRemotebot 建远程打包机器人相关表（幂等）。
func (s *Store) migrateRemotebot() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS im_bots (
    id TEXT PRIMARY KEY,
    provider TEXT NOT NULL DEFAULT 'feishu',
    name TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 0,
    config_enc BLOB,
    config_meta TEXT NOT NULL DEFAULT '{}',
    allow_all INTEGER NOT NULL DEFAULT 0,
    allowed_users TEXT NOT NULL DEFAULT '[]',
    allowed_chats TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'disabled',
    last_error TEXT NOT NULL DEFAULT '',
    last_connected_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS im_bot_configs (
    bot_id TEXT NOT NULL,
    config_id TEXT NOT NULL,
    alias TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (bot_id, config_id)
);
CREATE TABLE IF NOT EXISTS im_command_logs (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL DEFAULT '',
    bot_name TEXT NOT NULL DEFAULT '',
    provider TEXT NOT NULL DEFAULT '',
    chat_id TEXT NOT NULL DEFAULT '',
    chat_type TEXT NOT NULL DEFAULT '',
    sender_id TEXT NOT NULL DEFAULT '',
    sender_name TEXT NOT NULL DEFAULT '',
    message_id TEXT NOT NULL DEFAULT '',
    event_id TEXT NOT NULL DEFAULT '',
    raw_text TEXT NOT NULL DEFAULT '',
    command TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    config_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'accepted',
    error TEXT NOT NULL DEFAULT '',
    reply TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_im_command_logs_created ON im_command_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_im_command_logs_run ON im_command_logs(run_id);
CREATE TABLE IF NOT EXISTS im_event_dedup (
    provider TEXT NOT NULL,
    event_key TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (provider, event_key)
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		slog.Error("SQLite 建远程机器人表失败", "err", err)
		return fmt.Errorf("建远程机器人表失败: %w", err)
	}
	return nil
}

// SaveIMBot 新增或更新机器人。secrets 为 nil 时保留原有密文（编辑留空 Secret）。
func (s *Store) SaveIMBot(b *model.IMBot, secrets map[string]string) error {
	if b.ID == "" {
		b.ID = newID()[:12]
	}
	nowStr := now()
	if b.CreatedAt == "" {
		b.CreatedAt = nowStr
	}
	b.UpdatedAt = nowStr
	meta := map[string]string{}
	for k, v := range b.ConfigMeta {
		if k == "_hasSecret" {
			continue
		}
		meta[k] = v
	}
	var enc interface{} // nil => NULL
	if secrets != nil {
		raw, err := json.Marshal(secrets)
		if err != nil {
			return fmt.Errorf("序列化机器人凭据失败: %w", err)
		}
		blob, err := crypto.Encrypt(s.masterKey, string(raw))
		if err != nil {
			return fmt.Errorf("加密机器人凭据失败: %w", err)
		}
		enc = blob
	}
	metaJSON, _ := json.Marshal(meta)
	usersJSON, _ := json.Marshal(b.AllowedUsers)
	chatsJSON, _ := json.Marshal(b.AllowedChats)
	status := b.Status
	if status == "" {
		status = "disabled"
	}
	if b.Enabled && (status == "disabled") {
		status = "connecting"
	}
	if !b.Enabled {
		status = "disabled"
	}
	b.Status = status
	_, err := s.db.Exec(
		`INSERT INTO im_bots (id,provider,name,enabled,config_enc,config_meta,allow_all,allowed_users,allowed_chats,status,last_error,last_connected_at,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET provider=excluded.provider, name=excluded.name, enabled=excluded.enabled,
		   config_enc=COALESCE(excluded.config_enc, im_bots.config_enc), config_meta=excluded.config_meta,
		   allow_all=excluded.allow_all, allowed_users=excluded.allowed_users, allowed_chats=excluded.allowed_chats,
		   status=excluded.status, last_error=excluded.last_error, last_connected_at=excluded.last_connected_at,
		   updated_at=excluded.updated_at`,
		b.ID, b.Provider, b.Name, boolToInt(b.Enabled), enc, string(metaJSON), boolToInt(b.AllowAll),
		string(usersJSON), string(chatsJSON), status, b.LastError, b.LastConnectedAt, b.CreatedAt, b.UpdatedAt,
	)
	if err != nil {
		slog.Error("save_im_bot 失败", "id", b.ID, "err", err)
		return fmt.Errorf("保存远程机器人失败: %w", err)
	}
	return nil
}

// GetIMBot 按 ID 读取机器人元数据（不含明文凭据）。
func (s *Store) GetIMBot(id string) (*model.IMBot, error) {
	row := s.db.QueryRow(`SELECT id,provider,name,enabled,config_enc IS NOT NULL,config_meta,allow_all,allowed_users,allowed_chats,status,last_error,last_connected_at,created_at,updated_at FROM im_bots WHERE id=?`, id)
	b, err := scanIMBot(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取远程机器人失败: %w", err)
	}
	return &b, nil
}

// ListIMBots 全部机器人元数据（按创建时间正序）。
func (s *Store) ListIMBots() ([]model.IMBot, error) {
	rows, err := s.db.Query(`SELECT id,provider,name,enabled,config_enc IS NOT NULL,config_meta,allow_all,allowed_users,allowed_chats,status,last_error,last_connected_at,created_at,updated_at FROM im_bots ORDER BY created_at, rowid`)
	if err != nil {
		slog.Error("list_im_bots 失败", "err", err)
		return nil, fmt.Errorf("查询远程机器人失败: %w", err)
	}
	defer rows.Close()
	var out []model.IMBot
	for rows.Next() {
		b, err := scanIMBot(rows)
		if err != nil {
			return nil, fmt.Errorf("读取远程机器人失败: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func scanIMBot(r rowScanner) (model.IMBot, error) {
	var b model.IMBot
	var enabled, hasSecret, allowAll int64
	var meta, users, chats string
	if err := r.Scan(&b.ID, &b.Provider, &b.Name, &enabled, &hasSecret, &meta, &allowAll, &users, &chats,
		&b.Status, &b.LastError, &b.LastConnectedAt, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return b, err
	}
	b.Enabled = enabled != 0
	b.AllowAll = allowAll != 0
	b.ConfigMeta = map[string]string{}
	_ = json.Unmarshal([]byte(meta), &b.ConfigMeta)
	if b.ConfigMeta == nil {
		b.ConfigMeta = map[string]string{}
	}
	if hasSecret != 0 {
		b.ConfigMeta["_hasSecret"] = "1"
	}
	var u, c []string
	_ = json.Unmarshal([]byte(users), &u)
	_ = json.Unmarshal([]byte(chats), &c)
	if u == nil {
		u = []string{}
	}
	if c == nil {
		c = []string{}
	}
	b.AllowedUsers, b.AllowedChats = u, c
	return b, nil
}

// GetIMBotSecrets 解密返回机器人凭据（仅 Manager/校验逻辑调用，不返回给列表 UI）。
func (s *Store) GetIMBotSecrets(id string) (map[string]string, error) {
	var blob []byte
	err := s.db.QueryRow(`SELECT config_enc FROM im_bots WHERE id=?`, id).Scan(&blob)
	if err == sql.ErrNoRows {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取机器人凭据失败: %w", err)
	}
	if len(blob) == 0 {
		return map[string]string{}, nil
	}
	plain, err := crypto.Decrypt(s.masterKey, blob)
	if err != nil {
		return nil, fmt.Errorf("解密机器人凭据失败: %w", err)
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return nil, fmt.Errorf("解析机器人凭据失败: %w", err)
	}
	return out, nil
}

// UpdateIMBotStatus 更新机器人连接状态（不触碰凭据与配置）。
func (s *Store) UpdateIMBotStatus(id, status, lastErr, connectedAt string) error {
	_, err := s.db.Exec(`UPDATE im_bots SET status=?, last_error=?, last_connected_at=CASE WHEN ?<>'' THEN ? ELSE last_connected_at END, updated_at=? WHERE id=?`,
		status, lastErr, connectedAt, connectedAt, now(), id)
	if err != nil {
		slog.Error("update_im_bot_status 失败", "id", id, "err", err)
	}
	return err
}

// SetIMBotEnabled 启停机器人并同步状态。
func (s *Store) SetIMBotEnabled(id string, enabled bool) error {
	status := "disabled"
	if enabled {
		status = "connecting"
	}
	_, err := s.db.Exec(`UPDATE im_bots SET enabled=?, status=?, last_error='', updated_at=? WHERE id=?`, boolToInt(enabled), status, now(), id)
	if err != nil {
		slog.Error("set_im_bot_enabled 失败", "id", id, "err", err)
	}
	return err
}

// DeleteIMBot 删除机器人及其授权配置（历史指令记录保留）。
func (s *Store) DeleteIMBot(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM im_bot_configs WHERE bot_id=?`, id); err != nil {
		return fmt.Errorf("删除机器人授权配置失败: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM im_bots WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除机器人失败: %w", err)
	}
	return tx.Commit()
}

// SaveIMBotConfigs 全量替换机器人可触发配置。
func (s *Store) SaveIMBotConfigs(botID string, list []model.IMBotConfig) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM im_bot_configs WHERE bot_id=?`, botID); err != nil {
		return err
	}
	for _, it := range list {
		if it.ConfigID == "" || !it.Enabled {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO im_bot_configs (bot_id,config_id,alias,enabled) VALUES (?,?,?,1)`,
			botID, it.ConfigID, strings.TrimSpace(it.Alias)); err != nil {
			return fmt.Errorf("保存机器人授权配置失败: %w", err)
		}
	}
	return tx.Commit()
}

// ListIMBotConfigs 机器人授权配置（附带配置名称与 Git 能力）。
func (s *Store) ListIMBotConfigs(botID string) ([]model.IMBotConfig, error) {
	rows, err := s.db.Query(`SELECT b.bot_id,b.config_id,COALESCE(c.name,''),b.alias,b.enabled,
		COALESCE(c.git_enabled,0),COALESCE(c.git_allow_branch_override,0),COALESCE(c.git_branch,'')
		FROM im_bot_configs b LEFT JOIN deploy_configs c ON c.id=b.config_id
		WHERE b.bot_id=? ORDER BY c.name`, botID)
	if err != nil {
		return nil, fmt.Errorf("查询机器人授权配置失败: %w", err)
	}
	defer rows.Close()
	var out []model.IMBotConfig
	for rows.Next() {
		var it model.IMBotConfig
		var enabled, gitEnabled, gitAllow int64
		if err := rows.Scan(&it.BotID, &it.ConfigID, &it.ConfigName, &it.Alias, &enabled, &gitEnabled, &gitAllow, &it.GitBranch); err != nil {
			return nil, err
		}
		it.Enabled = enabled != 0
		it.GitEnabled = gitEnabled != 0
		it.GitAllowBranch = gitAllow != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

// InsertIMCommandLog 写入一条指令记录（ID 为空自动生成）。
func (s *Store) InsertIMCommandLog(l *model.IMCommandLog) error {
	if l.ID == "" {
		l.ID = newID()
	}
	if l.CreatedAt == "" {
		l.CreatedAt = now()
	}
	if l.Status == "" {
		l.Status = "accepted"
	}
	_, err := s.db.Exec(`INSERT INTO im_command_logs
		(id,bot_id,bot_name,provider,chat_id,chat_type,sender_id,sender_name,message_id,event_id,raw_text,command,args,config_id,run_id,branch,status,error,reply,created_at,finished_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.BotID, l.BotName, l.Provider, l.ChatID, l.ChatType, l.SenderID, l.SenderName, l.MessageID, l.EventID,
		l.RawText, l.Command, l.Args, l.ConfigID, l.RunID, l.Branch, l.Status, l.Error, l.Reply, l.CreatedAt, l.FinishedAt)
	if err != nil {
		slog.Error("insert_im_command_log 失败", "err", err)
		return fmt.Errorf("写入远程指令记录失败: %w", err)
	}
	return nil
}

// UpdateIMCommandLog 更新指令记录状态/关联运行/错误/回复。
func (s *Store) UpdateIMCommandLog(id, status, runID, errMsg, reply, finishedAt string) error {
	_, err := s.db.Exec(`UPDATE im_command_logs SET status=?, run_id=CASE WHEN ?<>'' THEN ? ELSE run_id END,
		error=?, reply=?, finished_at=CASE WHEN ?<>'' THEN ? ELSE finished_at END WHERE id=?`,
		status, runID, runID, errMsg, reply, finishedAt, finishedAt, id)
	if err != nil {
		slog.Error("update_im_command_log 失败", "id", id, "err", err)
		return fmt.Errorf("更新远程指令记录失败: %w", err)
	}
	return nil
}

// UpdateIMCommandLogBranch 单独更新分支字段（受理时）。
func (s *Store) UpdateIMCommandLogBranch(id, branch string) error {
	_, err := s.db.Exec(`UPDATE im_command_logs SET branch=? WHERE id=?`, branch, id)
	return err
}

// ListIMCommandLogs 按状态过滤查询指令记录；filter 为空/all 返回全部。
func (s *Store) ListIMCommandLogs(filter string, limit int) ([]model.IMCommandLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	where := ""
	switch filter {
	case "ok", "success":
		where = " WHERE status IN ('completed_ok','cancelled')"
	case "rejected":
		where = " WHERE status='rejected'"
	case "fail", "failed":
		where = " WHERE status IN ('completed_fail','interrupted')"
	}
	rows, err := s.db.Query(`SELECT id,bot_id,bot_name,provider,chat_id,chat_type,sender_id,sender_name,message_id,event_id,raw_text,command,args,config_id,run_id,branch,status,error,reply,created_at,finished_at FROM im_command_logs`+where+` ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		slog.Error("list_im_command_logs 失败", "err", err)
		return nil, fmt.Errorf("查询远程指令记录失败: %w", err)
	}
	defer rows.Close()
	out := []model.IMCommandLog{}
	for rows.Next() {
		var l model.IMCommandLog
		if err := rows.Scan(&l.ID, &l.BotID, &l.BotName, &l.Provider, &l.ChatID, &l.ChatType, &l.SenderID, &l.SenderName,
			&l.MessageID, &l.EventID, &l.RawText, &l.Command, &l.Args, &l.ConfigID, &l.RunID, &l.Branch, &l.Status,
			&l.Error, &l.Reply, &l.CreatedAt, &l.FinishedAt); err != nil {
			return nil, fmt.Errorf("读取远程指令记录失败: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// FindIMCommandLogByRun 按 run_id 查最近一条指令记录。
func (s *Store) FindIMCommandLogByRun(runID string) (*model.IMCommandLog, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, nil
	}
	var l model.IMCommandLog
	err := s.db.QueryRow(`SELECT id,bot_id,bot_name,provider,chat_id,chat_type,sender_id,sender_name,message_id,event_id,raw_text,command,args,config_id,run_id,branch,status,error,reply,created_at,finished_at FROM im_command_logs WHERE run_id=? ORDER BY created_at DESC, rowid DESC LIMIT 1`, runID).
		Scan(&l.ID, &l.BotID, &l.BotName, &l.Provider, &l.ChatID, &l.ChatType, &l.SenderID, &l.SenderName, &l.MessageID, &l.EventID,
			&l.RawText, &l.Command, &l.Args, &l.ConfigID, &l.RunID, &l.Branch, &l.Status, &l.Error, &l.Reply, &l.CreatedAt, &l.FinishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// ListPendingIMCommandLogs 返回仍处于 accepted 状态的指令记录（用于应用重启后恢复/标记中断）。
func (s *Store) ListPendingIMCommandLogs() ([]model.IMCommandLog, error) {
	rows, err := s.db.Query(`SELECT id,bot_id,bot_name,provider,chat_id,chat_type,sender_id,sender_name,message_id,event_id,raw_text,command,args,config_id,run_id,branch,status,error,reply,created_at,finished_at
		FROM im_command_logs WHERE status='accepted' ORDER BY created_at, rowid LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.IMCommandLog
	for rows.Next() {
		var l model.IMCommandLog
		if err := rows.Scan(&l.ID, &l.BotID, &l.BotName, &l.Provider, &l.ChatID, &l.ChatType, &l.SenderID, &l.SenderName, &l.MessageID, &l.EventID,
			&l.RawText, &l.Command, &l.Args, &l.ConfigID, &l.RunID, &l.Branch, &l.Status, &l.Error, &l.Reply, &l.CreatedAt, &l.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ClaimIMEvent 原子去重：首次见到返回 true；7 天前的旧记录先清理。
func (s *Store) ClaimIMEvent(provider, key string) (bool, error) {
	if key == "" {
		return true, nil
	}
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, _ = s.db.Exec(`DELETE FROM im_event_dedup WHERE created_at < ?`, cutoff)
	res, err := s.db.Exec(`INSERT OR IGNORE INTO im_event_dedup (provider,event_key,created_at) VALUES (?,?,?)`, provider, key, now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CleanupIMData 清理超过 500 条的指令记录与 7 天前去重记录。
func (s *Store) CleanupIMData() {
	_, _ = s.db.Exec(`DELETE FROM im_command_logs WHERE id NOT IN (SELECT id FROM im_command_logs ORDER BY created_at DESC, rowid DESC LIMIT 500)`)
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, _ = s.db.Exec(`DELETE FROM im_event_dedup WHERE created_at < ?`, cutoff)
}
