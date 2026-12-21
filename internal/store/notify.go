// notify.go 通知渠道 / 规则 / 发送记录的存储层（表结构、加密保存、脱敏列表）。
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"deploy-toolkit-go/internal/crypto"
	"deploy-toolkit-go/internal/model"
)

// migrateNotify 建通知相关表（幂等，由 migrate() 调用）。
func (s *Store) migrateNotify() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS notify_channels (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'webhook',
    url_enc BLOB,
    secret_enc BLOB,
    msg_format TEXT NOT NULL DEFAULT 'text',
    at_all INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS notify_rules (
    id TEXT PRIMARY KEY,
    config_id TEXT NOT NULL DEFAULT '',
    event TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    channel_ids TEXT NOT NULL DEFAULT '[]',
    template TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_notify_rules_config ON notify_rules(config_id, event);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notify_rules_uniq ON notify_rules(config_id, event);
CREATE TABLE IF NOT EXISTS notify_logs (
    id TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL DEFAULT '',
    channel_name TEXT NOT NULL DEFAULT '',
    config_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    event TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    not_before TEXT NOT NULL DEFAULT '',
    http_status INTEGER NOT NULL DEFAULT 0,
    response_summary TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_notify_logs_created ON notify_logs(created_at DESC);
`
	if _, err := s.db.Exec(ddl); err != nil {
		slog.Error("SQLite 建通知表失败", "err", err)
		return fmt.Errorf("建通知表失败: %w", err)
	}
	if err := s.migrateLegacyHookURLs(); err != nil {
		return err
	}
	return nil
}

// migrateLegacyHookURLs 把旧版 deploy_configs.hook_url 迁移为「Webhook 渠道 + 成功/失败规则」。
// 幂等：迁移后清空 hook_url，因此重复启动不会重复建渠道。
func (s *Store) migrateLegacyHookURLs() error {
	rows, err := s.db.Query(`SELECT id, name, hook_url FROM deploy_configs WHERE TRIM(hook_url) <> ''`)
	if err != nil {
		return fmt.Errorf("查询旧版 hook_url 失败: %w", err)
	}
	type legacyHook struct{ id, name, url string }
	var list []legacyHook
	for rows.Next() {
		var l legacyHook
		if err := rows.Scan(&l.id, &l.name, &l.url); err != nil {
			rows.Close()
			return fmt.Errorf("读取旧版 hook_url 失败: %w", err)
		}
		list = append(list, l)
	}
	rows.Close()
	for _, l := range list {
		rawURL := strings.TrimSpace(l.url)
		if rawURL == "" {
			continue
		}
		nowTS := now()
		name := strings.TrimSpace(l.name)
		if name == "" {
			name = "未命名配置"
		}
		chID := newID()
		chName := name + " · 旧版 Webhook"
		urlEnc, err := crypto.Encrypt(s.masterKey, rawURL)
		if err != nil {
			return fmt.Errorf("迁移旧版 hook_url 加密失败: %w", err)
		}
		if _, err := s.db.Exec(
			`INSERT INTO notify_channels (id,name,kind,url_enc,secret_enc,msg_format,at_all,enabled,created_at,updated_at)
			 VALUES (?,?,?,?,NULL,'text',0,1,?,?)`,
			chID, chName, model.NotifyKindWebhook, urlEnc, nowTS, nowTS,
		); err != nil {
			return fmt.Errorf("迁移旧版 hook_url 创建渠道失败: %w", err)
		}
		chIDs := `["` + chID + `"]`
		for _, ev := range []string{"run_failed", "run_success"} {
			if _, err := s.db.Exec(
				`INSERT OR IGNORE INTO notify_rules (id,config_id,event,enabled,channel_ids,template,created_at,updated_at)
				 VALUES (?,?,?,1,?,'',?,?)`,
				newID(), l.id, ev, chIDs, nowTS, nowTS,
			); err != nil {
				return fmt.Errorf("迁移旧版 hook_url 创建规则失败: %w", err)
			}
		}
		if _, err := s.db.Exec(`UPDATE deploy_configs SET hook_url='' WHERE id=?`, l.id); err != nil {
			return fmt.Errorf("迁移旧版 hook_url 清空原字段失败: %w", err)
		}
		slog.Info("旧版 hook_url 已迁移为通知渠道与规则", "config", l.id, "channel", chName)
	}
	return nil
}

// notifyChannelSecret 读取并解密渠道的 URL 与加签密钥（仅发送消息 / 编辑时调用）。
func (s *Store) notifyChannelSecret(id string) (rawURL, secret string, err error) {
	var urlEnc, secEnc []byte
	row := s.db.QueryRow("SELECT url_enc, secret_enc FROM notify_channels WHERE id=?", id)
	switch e := row.Scan(&urlEnc, &secEnc); e {
	case nil:
	case sql.ErrNoRows:
		return "", "", fmt.Errorf("通知渠道不存在: %s", id)
	default:
		return "", "", fmt.Errorf("查询通知渠道失败: %w", e)
	}
	if len(urlEnc) > 0 {
		v, e := crypto.Decrypt(s.masterKey, urlEnc)
		if e != nil {
			return "", "", fmt.Errorf("解密通知渠道地址失败: %w", e)
		}
		rawURL = v
	}
	if len(secEnc) > 0 {
		v, e := crypto.Decrypt(s.masterKey, secEnc)
		if e != nil {
			return "", "", fmt.Errorf("解密通知渠道密钥失败: %w", e)
		}
		secret = v
	}
	return rawURL, secret, nil
}

// ListNotifyChannels 全部通知渠道（按创建时间正序）；URL 只返回脱敏后的形式。
func (s *Store) ListNotifyChannels() ([]model.NotifyChannel, error) {
	rows, err := s.db.Query(
		`SELECT id,name,kind,url_enc,secret_enc,msg_format,at_all,enabled,created_at,updated_at
		 FROM notify_channels ORDER BY created_at, id`)
	if err != nil {
		slog.Error("list_notify_channels 失败", "err", err)
		return nil, fmt.Errorf("查询通知渠道失败: %w", err)
	}
	defer rows.Close()
	var out []model.NotifyChannel
	for rows.Next() {
		var ch model.NotifyChannel
		var urlEnc, secEnc []byte
		var atAll, enabled int
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Kind, &urlEnc, &secEnc, &ch.MsgFormat,
			&atAll, &enabled, &ch.CreatedAt, &ch.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取通知渠道失败: %w", err)
		}
		ch.AtAll = atAll != 0
		ch.Enabled = enabled != 0
		ch.HasSecret = len(secEnc) > 0
		if len(urlEnc) > 0 {
			if plain, e := crypto.Decrypt(s.masterKey, urlEnc); e == nil {
				ch.URLMask = MaskNotifyURL(plain)
			} else {
				ch.URLMask = "（地址解密失败）"
			}
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// GetNotifyChannelSecret 取渠道明文地址与密钥，供发送消息使用。
func (s *Store) GetNotifyChannelSecret(id string) (rawURL, secret string, err error) {
	return s.notifyChannelSecret(id)
}

// SaveNotifyChannel 新增或更新通知渠道。
//   - ID 为空时生成新 ID（写回 ch.ID）；
//   - rawURL 为空且为更新时保留原地址；secret 为空且 clearSecret=false 时保留原密钥。
//
// URL / 密钥使用 master key 加密后写入 BLOB 列。
func (s *Store) SaveNotifyChannel(ch *model.NotifyChannel, rawURL, secret string, clearSecret bool) error {
	nowTS := now()
	if strings.TrimSpace(ch.ID) == "" {
		ch.ID = newID()
		ch.CreatedAt = nowTS
	} else if ch.CreatedAt == "" {
		// 更新已有渠道：保留原 created_at
		_ = s.db.QueryRow("SELECT created_at FROM notify_channels WHERE id=?", ch.ID).Scan(&ch.CreatedAt)
	}
	ch.UpdatedAt = nowTS
	rawURL = strings.TrimSpace(rawURL)
	secret = strings.TrimSpace(secret)

	// 更新且未填新地址：沿用旧密文
	var urlEnc []byte
	if rawURL != "" {
		b, err := crypto.Encrypt(s.masterKey, rawURL)
		if err != nil {
			return fmt.Errorf("加密通知渠道地址失败: %w", err)
		}
		urlEnc = b
	} else {
		if err := s.db.QueryRow("SELECT url_enc FROM notify_channels WHERE id=?", ch.ID).Scan(&urlEnc); err != nil {
			return fmt.Errorf("通知渠道缺少消息地址: %w", err)
		}
	}
	var secEnc []byte
	if secret != "" {
		b, err := crypto.Encrypt(s.masterKey, secret)
		if err != nil {
			return fmt.Errorf("加密通知渠道密钥失败: %w", err)
		}
		secEnc = b
	} else if !clearSecret {
		var old []byte
		if e := s.db.QueryRow("SELECT secret_enc FROM notify_channels WHERE id=?", ch.ID).Scan(&old); e == nil {
			secEnc = old
		}
	}

	_, err := s.db.Exec(
		`INSERT INTO notify_channels (id,name,kind,url_enc,secret_enc,msg_format,at_all,enabled,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind, url_enc=excluded.url_enc,
		   secret_enc=excluded.secret_enc, msg_format=excluded.msg_format, at_all=excluded.at_all,
		   enabled=excluded.enabled, updated_at=excluded.updated_at`,
		ch.ID, ch.Name, ch.Kind, urlEnc, secEnc, ch.MsgFormat, boolToInt(ch.AtAll), boolToInt(ch.Enabled),
		ch.CreatedAt, ch.UpdatedAt,
	)
	if err != nil {
		slog.Error("save_notify_channel 失败", "id", ch.ID, "err", err)
		return fmt.Errorf("保存通知渠道失败: %w", err)
	}
	return nil
}

// SetNotifyChannelEnabled 切换渠道启用状态。
func (s *Store) SetNotifyChannelEnabled(id string, enabled bool) error {
	_, err := s.db.Exec("UPDATE notify_channels SET enabled=?, updated_at=? WHERE id=?", boolToInt(enabled), now(), id)
	if err != nil {
		return fmt.Errorf("更新通知渠道状态失败: %w", err)
	}
	return nil
}

// DeleteNotifyChannel 删除通知渠道。
func (s *Store) DeleteNotifyChannel(id string) error {
	if _, err := s.db.Exec("DELETE FROM notify_channels WHERE id=?", id); err != nil {
		slog.Error("delete_notify_channel 失败", "id", id, "err", err)
		return fmt.Errorf("删除通知渠道失败: %w", err)
	}
	return nil
}

// MaskNotifyURL 把 Webhook 地址脱敏：保留 scheme://host 与路径前缀，隐藏查询参数值与最后一段路径。
func MaskNotifyURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		if len(raw) <= 12 {
			return "****"
		}
		return raw[:12] + "****"
	}
	q := u.Query()
	out := u.Scheme + "://" + u.Host
	if u.Path != "" && u.Path != "/" {
		segs := strings.Split(strings.TrimRight(u.Path, "/"), "/")
		last := segs[len(segs)-1]
		// 有查询参数时（钉钉 access_token / 企业微信 key）秘密在查询串里，路径原样保留；
		// 否则（飞书 /hook/<token>、自建 Webhook 路径令牌）隐藏最后一段路径。
		if len(q) == 0 && (len(last) >= 6 || strings.Contains(strings.ToLower(u.Path), "hook")) {
			segs[len(segs)-1] = "****"
		}
		out += strings.Join(segs, "/")
	}
	if len(q) > 0 {
		parts := make([]string, 0, len(q))
		for k := range q {
			parts = append(parts, k+"=****")
		}
		out += "?" + strings.Join(parts, "&")
	}
	return out
}

// GetNotifyChannel 按 ID 取通知渠道（脱敏视图）。
func (s *Store) GetNotifyChannel(id string) (*model.NotifyChannel, error) {
	list, err := s.ListNotifyChannels()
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

// ---------- 通知规则 ----------

// ListNotifyRules 返回某个配置（configID 为空表示全局规则）的全部通知规则。
func (s *Store) ListNotifyRules(configID string) ([]model.NotifyRule, error) {
	rows, err := s.db.Query(
		`SELECT id, config_id, event, enabled, channel_ids, template FROM notify_rules
		 WHERE config_id=? ORDER BY event`, configID)
	if err != nil {
		return nil, fmt.Errorf("查询通知规则失败: %w", err)
	}
	defer rows.Close()
	var out []model.NotifyRule
	for rows.Next() {
		var r model.NotifyRule
		var enabled int
		var chJSON string
		if err := rows.Scan(&r.ID, &r.ConfigID, &r.Event, &enabled, &chJSON, &r.Template); err != nil {
			return nil, fmt.Errorf("读取通知规则失败: %w", err)
		}
		r.Enabled = enabled != 0
		if strings.TrimSpace(chJSON) != "" {
			_ = json.Unmarshal([]byte(chJSON), &r.ChannelIDs)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResolveNotifyRule 取某个配置某个事件生效的规则：配置级规则优先，其次全局规则（config_id=""），
// 都没有时返回 nil（由调用方使用内置默认：失败必发、其余不发）。
func (s *Store) ResolveNotifyRule(configID, event string) (*model.NotifyRule, error) {
	for _, cid := range []string{configID, ""} {
		if cid == "" && configID == "" {
			continue
		}
		rows, err := s.ListNotifyRules(cid)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].Event == event {
				return &rows[i], nil
			}
		}
	}
	return nil, nil
}

// SaveNotifyRule 新增或更新一条通知规则（按 config_id + event 唯一）。
func (s *Store) SaveNotifyRule(r *model.NotifyRule) error {
	if r.Event == "" {
		return fmt.Errorf("通知规则缺少 event")
	}
	chIDs := r.ChannelIDs
	if chIDs == nil {
		chIDs = []string{}
	}
	chJSON, err := json.Marshal(chIDs)
	if err != nil {
		return fmt.Errorf("序列化规则渠道失败: %w", err)
	}
	nowTS := now()
	if r.ID == "" {
		r.ID = newID()
	}
	_, err = s.db.Exec(
		`INSERT INTO notify_rules (id,config_id,event,enabled,channel_ids,template,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(config_id,event) DO UPDATE SET id=excluded.id, enabled=excluded.enabled,
		   channel_ids=excluded.channel_ids, template=excluded.template, updated_at=excluded.updated_at`,
		r.ID, r.ConfigID, r.Event, boolToInt(r.Enabled), string(chJSON), r.Template, nowTS, nowTS,
	)
	if err != nil {
		slog.Error("save_notify_rule 失败", "config", r.ConfigID, "event", r.Event, "err", err)
		return fmt.Errorf("保存通知规则失败: %w", err)
	}
	return nil
}

// ---------- 通知发送记录 ----------

// CreateNotifyLog 写入一条待发送记录（status=pending，attempts=0）；同时裁剪超过 200 条的旧记录。
func (s *Store) CreateNotifyLog(l *model.NotifyLog) error {
	if l.ID == "" {
		l.ID = newID()
	}
	nowTS := now()
	if l.Status == "" {
		l.Status = "pending"
	}
	l.CreatedAt = nowTS
	l.UpdatedAt = nowTS
	_, err := s.db.Exec(
		`INSERT INTO notify_logs (id,channel_id,channel_name,config_id,run_id,event,title,body,status,attempts,last_error,not_before,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.ChannelID, l.ChannelName, l.ConfigID, l.RunID, l.Event, l.Title, l.Body,
		l.Status, l.Attempts, l.LastError, l.NotBefore, l.CreatedAt, l.UpdatedAt,
	)
	if err != nil {
		slog.Error("create_notify_log 失败", "channel", l.ChannelID, "err", err)
		return fmt.Errorf("写入通知记录失败: %w", err)
	}
	_, _ = s.db.Exec(`DELETE FROM notify_logs WHERE id NOT IN (
		SELECT id FROM notify_logs ORDER BY created_at DESC, rowid DESC LIMIT 200)`)
	return nil
}

// GetNotifyLog 按 ID 取一条通知记录。
func (s *Store) GetNotifyLog(id string) (*model.NotifyLog, error) {
	row := s.db.QueryRow(`SELECT id,channel_id,channel_name,config_id,run_id,event,title,body,status,attempts,last_error,not_before,http_status,response_summary,duration_ms,created_at,updated_at
		FROM notify_logs WHERE id=?`, id)
	var l model.NotifyLog
	if err := row.Scan(&l.ID, &l.ChannelID, &l.ChannelName, &l.ConfigID, &l.RunID, &l.Event, &l.Title, &l.Body,
		&l.Status, &l.Attempts, &l.LastError, &l.NotBefore, &l.HTTPStatus, &l.ResponseSummary, &l.DurationMS, &l.CreatedAt, &l.UpdatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("读取通知记录失败: %w", err)
	}
	return &l, nil
}

// UpdateNotifyLogResult 更新发送结果：status（retrying / success / failed）、已尝试次数与最近错误。
func (s *Store) UpdateNotifyLogResult(id, status string, attempts int, lastErr string) error {
	return s.UpdateNotifyLogReceipt(id, status, attempts, lastErr, 0, "", 0)
}

// UpdateNotifyLogReceipt 更新发送结果及最近一次尝试的回执（HTTP 状态码、响应摘要、耗时毫秒）。
func (s *Store) UpdateNotifyLogReceipt(id, status string, attempts int, lastErr string, httpStatus int, responseSummary string, durationMS int64) error {
	_, err := s.db.Exec(
		"UPDATE notify_logs SET status=?, attempts=?, last_error=?, http_status=?, response_summary=?, duration_ms=?, updated_at=? WHERE id=?",
		status, attempts, lastErr, httpStatus, responseSummary, durationMS, now(), id)
	if err != nil {
		slog.Error("update_notify_log 失败", "id", id, "err", err)
		return fmt.Errorf("更新通知记录失败: %w", err)
	}
	return nil
}

// ListNotifyLogs 最近的发送记录（按创建时间倒序）；status 为空返回全部，否则按状态过滤
// （"pending" 同时包含 pending、retrying 与 deferred，供扫描恢复使用）。
func (s *Store) ListNotifyLogs(limit int, status string) ([]model.NotifyLog, error) {
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT id,channel_id,channel_name,config_id,run_id,event,title,body,status,attempts,last_error,not_before,http_status,response_summary,duration_ms,created_at,updated_at
		FROM notify_logs`
	var args []any
	switch status {
	case "pending":
		query += ` WHERE status IN ('pending','retrying','deferred')`
	case "success", "failed":
		query += ` WHERE status=?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC, rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询通知记录失败: %w", err)
	}
	defer rows.Close()
	var out []model.NotifyLog
	for rows.Next() {
		var l model.NotifyLog
		if err := rows.Scan(&l.ID, &l.ChannelID, &l.ChannelName, &l.ConfigID, &l.RunID, &l.Event, &l.Title, &l.Body,
			&l.Status, &l.Attempts, &l.LastError, &l.NotBefore, &l.HTTPStatus, &l.ResponseSummary, &l.DurationMS, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取通知记录失败: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PendingNotifyLogs 待发送 / 重试中 / 静默暂缓的记录（调度器启动恢复与兜底扫描使用）。
func (s *Store) PendingNotifyLogs() ([]model.NotifyLog, error) {
	return s.ListNotifyLogs(200, "pending")
}

// ResetNotifyLogForRetry 把一条失败记录重置为待发送（attempts 归零、清除 not_before），用于手动重发。
func (s *Store) ResetNotifyLogForRetry(id string) error {
	_, err := s.db.Exec(
		"UPDATE notify_logs SET status='pending', attempts=0, last_error='', not_before='', http_status=0, response_summary='', duration_ms=0, updated_at=? WHERE id=?", now(), id)
	if err != nil {
		return fmt.Errorf("重置通知记录失败: %w", err)
	}
	return nil
}

// NotifyLogExists 判断同一 (run, channel, event) 是否已入队过（去重）。
func (s *Store) NotifyLogExists(runID, channelID, event string) (bool, error) {
	if runID == "" {
		return false, nil
	}
	var n int
	if err := s.db.QueryRow(
		"SELECT COUNT(1) FROM notify_logs WHERE run_id=? AND channel_id=? AND event=?", runID, channelID, event).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}
