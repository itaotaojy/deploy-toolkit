package ssh

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// tofu 实现 TOFU（Trust-On-First-Use）host key 校验：首次连接记录 host key 到
// known_hosts；之后不一致即拒绝并 ERROR 落盘。对应 Rust 版 src/ssh/hostkey.rs。
type tofu struct {
	path     string
	insecure bool
	mu       sync.Mutex
}

type khEntry struct {
	target string // [host]:port
	typ    string // 密钥类型，如 ssh-ed25519 / ssh-rsa / ecdsa-sha2-nistp256
	b64    string // 公钥 base64
}

func (t *tofu) callback(host string, port uint32) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		return t.check(host, port, key)
	}
}

func (t *tofu) check(host string, port uint32, key ssh.PublicKey) error {
	if t.insecure {
		slog.Warn("不校验 host key（insecure 模式）", "host", host, "port", port)
		return nil
	}
	target := fmt.Sprintf("[%s]:%d", host, port)
	t.mu.Lock()
	defer t.mu.Unlock()

	existing, err := t.load()
	if err != nil {
		return err
	}
	keyB64 := base64.StdEncoding.EncodeToString(key.Marshal())
	keyTyp := key.Type()

	// 按“目标主机 + 密钥类型”校验：
	// 同一台服务器通常同时提供 ssh-ed25519 / ssh-rsa / ecdsa 等多种 host key，客户端与不同 SSH 实现
	// （如旧 Rust 版与当前 Go 版）协商出的算法可能不同，因此：
	//   - 该 host:port 存在“同类型”记录且密钥一致 → 通过；
	//   - 存在“同类型”记录但密钥不一致      → 拒绝（疑似服务器重装或中间人攻击）；
	//   - 只有其它类型的记录（如旧版只记了 ed25519，本次协商出 ssh-rsa）→ 视为该类型首次连接，追加记录；
	//   - 完全没有该主机记录                   → 首次连接，追加记录（TOFU）。
	seenSameType := false       // 是否存在“同主机同类型”的记录
	otherTypeForTarget := false // 是否存在“同主机但其它类型”的记录
	for _, e := range existing {
		if e.target != target {
			continue
		}
		if e.typ != keyTyp {
			otherTypeForTarget = true
			continue
		}
		seenSameType = true
		if e.b64 == keyB64 {
			return nil
		}
	}
	if seenSameType {
		slog.Error("host key 与 known_hosts 记录不一致！疑似服务器重装或中间人攻击。确认无误后删除 known_hosts 中该主机的对应行后重试",
			"host", host, "port", port, "key_type", keyTyp, "file", t.path)
		return fmt.Errorf("host key 与 known_hosts 记录不一致: %s:%d", host, port)
	}

	line := fmt.Sprintf("%s %s %s\n", target, keyTyp, keyB64)
	if err := appendFile(t.path, line); err != nil {
		slog.Error("记录 host key 失败", "host", host, "port", port, "err", err)
		return fmt.Errorf("记录 host key 失败: %w", err)
	}
	if otherTypeForTarget {
		slog.Info("该主机新增一种 host key 类型并已记录到 known_hosts", "host", host, "algo", keyTyp)
	} else {
		slog.Info("首次连接，host key 已记录到 known_hosts", "host", host, "algo", keyTyp)
	}
	return nil
}

func (t *tofu) load() ([]khEntry, error) {
	data, err := os.ReadFile(t.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		slog.Error("读取 known_hosts 失败", "file", t.path, "err", err)
		return nil, fmt.Errorf("读取 known_hosts 失败: %w", err)
	}
	var out []khEntry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		tokens := strings.Fields(line)
		if len(tokens) < 3 {
			continue // 行内容少于 3 段，无法解析，跳过
		}
		// 兼容三种行格式：
		//   1) "[host]:port type base64"  —— 本程序新写入的格式（3 段）
		//   2) "host port type base64"    —— 老式带端口格式（4 段）
		//   3) "host type base64"         —— Rust 旧版 / OpenSSH 常见格式（3 段，端口按默认 22 处理）
		// 旧版实现把所有非 "[" 开头的行都当成 4 段格式，遇到第 3 种就会
		// tokens[3] 越界 panic，点击“测试”连接时导致整个应用崩溃，这里已修复。
		var target, typ, b64 string
		switch {
		case strings.HasPrefix(tokens[0], "["):
			if len(tokens) < 3 {
				continue
			}
			target = tokens[0]
			typ = tokens[1]
			b64 = tokens[2]
		case len(tokens) >= 4:
			// 老式格式：host port type b64
			target = fmt.Sprintf("[%s]:%s", tokens[0], tokens[1])
			typ = tokens[2]
			b64 = tokens[3]
		default:
			// host type b64（无端口，视为默认 SSH 端口 22）
			if len(tokens) < 3 {
				continue
			}
			target = fmt.Sprintf("[%s]:22", tokens[0])
			typ = tokens[1]
			b64 = tokens[2]
		}
		_ = typ
		out = append(out, khEntry{target: target, typ: typ, b64: b64})
	}
	return out, nil
}

func appendFile(path, line string) error {
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}
