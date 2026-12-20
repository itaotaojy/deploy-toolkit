// notify.go 通知渠道 / 规则 / 发送记录的存储层（表结构、加密保存、脱敏列表）。
package store

import (
	"database/sql"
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
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_notify_logs_created ON notify_logs(created_at DESC);
`
	if _, err := s.db.Exec(ddl); err != nil {
		slog.Error("SQLite 建通知表失败", "err", err)
		return fmt.Errorf("建通知表失败: %w", err)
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
