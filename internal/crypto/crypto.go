// Package crypto 凭据加密存储。
//
// 新版格式：AES-256-GCM，密钥为 32 字节随机 .master.key 文件。
// 密文格式 [12B IV][ciphertext||16B tag]，与原 IntelliJ 插件的
// AES-128-GCM 兼容（LegacyDecrypt 保留原格式用于迁移旧 secrets.bin）。
// 对应 Rust 版 src/crypto.rs。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const ivLen = 12

// GenerateMasterKey 生成 32 字节随机 master key。
func GenerateMasterKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成 master key 失败: %w", err)
	}
	return key, nil
}

// LoadOrCreateMasterKey 加载 master key；不存在则生成并写入（Unix 下尽力 0600）。
func LoadOrCreateMasterKey(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil {
		if len(b) == 32 {
			return b, nil
		}
		return nil, fmt.Errorf("master key 长度异常（%d 字节，应为 32）: %s", len(b), path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取 master key 失败: %w", err)
	}
	key, err := GenerateMasterKey()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建 master key 目录失败: %w", err)
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, fmt.Errorf("写入 master key 失败: %w", err)
	}
	return key, nil
}

// Encrypt 明文 -> [12B IV][ct||tag]。
func Encrypt(key []byte, plain string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-256-GCM 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-256-GCM 失败: %w", err)
	}
	iv := make([]byte, ivLen)
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("生成 IV 失败: %w", err)
	}
	ct := gcm.Seal(nil, iv, []byte(plain), nil)
	out := make([]byte, 0, ivLen+len(ct))
	out = append(out, iv...)
	out = append(out, ct...)
	return out, nil
}

// Decrypt 解密 [12B IV][ct||tag]。失败返回 Err（便于发现问题）。
func Decrypt(key []byte, blob []byte) (string, error) {
	if len(blob) < ivLen+16 {
		return "", fmt.Errorf("密文长度异常: %d 字节", len(blob))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("初始化 AES-256-GCM 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("初始化 AES-256-GCM 失败: %w", err)
	}
	iv, ctTag := blob[:ivLen], blob[ivLen:]
	plain, err := gcm.Open(nil, iv, ctTag, nil)
	if err != nil {
		return "", fmt.Errorf("解密失败（master key 不匹配或密文损坏）: %w", err)
	}
	return string(plain), nil
}

// LegacyDecrypt 旧版（IntelliJ 插件）兼容：AES-128-GCM + 原始 16 字节 key，同样 [12B IV][ct||tag]。
func LegacyDecrypt(key16 []byte, blob []byte) ([]byte, error) {
	if len(key16) != 16 {
		return nil, fmt.Errorf("旧版 master key 长度应为 16 字节，实际 %d", len(key16))
	}
	if len(blob) < ivLen+16 {
		return nil, fmt.Errorf("旧版密文长度异常: %d 字节", len(blob))
	}
	block, err := aes.NewCipher(key16)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-128-GCM 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-128-GCM 失败: %w", err)
	}
	iv, ctTag := blob[:ivLen], blob[ivLen:]
	plain, err := gcm.Open(nil, iv, ctTag, nil)
	if err != nil {
		return nil, fmt.Errorf("旧版 secrets 解密失败（.master.key 不匹配）: %w", err)
	}
	return plain, nil
}
