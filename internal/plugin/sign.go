package plugin

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// ParseOfficialPrivateKey 解析 ed25519 签名私钥：支持 hex/base64 编码的 32 字节种子或 64 字节完整私钥。
func ParseOfficialPrivateKey(raw string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("签名私钥为空")
	}
	candidates := [][]byte{}
	if b, err := hex.DecodeString(s); err == nil {
		candidates = append(candidates, b)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			candidates = append(candidates, b)
		}
	}
	for _, b := range candidates {
		switch len(b) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(b), nil
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(b), nil
		}
	}
	return nil, fmt.Errorf("签名私钥格式非法：需为 ed25519 32 字节种子或 64 字节私钥（hex 或 base64）")
}

// SignDigest 用 ed25519 私钥对 sha256 原始 32 字节摘要签名，返回标准 base64 字符串。
func SignDigest(priv ed25519.PrivateKey, sha256Hex string) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("签名私钥非法")
	}
	digest, err := hex.DecodeString(strings.TrimSpace(sha256Hex))
	if err != nil || len(digest) != 32 {
		return "", fmt.Errorf("校验和格式非法")
	}
	sig := ed25519.Sign(priv, digest)
	return base64.StdEncoding.EncodeToString(sig), nil
}

// PublicKeyHex 返回私钥对应公钥的 hex（便于发布前与内置公钥核对）。
func PublicKeyHex(priv ed25519.PrivateKey) string {
	if len(priv) != ed25519.PrivateKeySize {
		return ""
	}
	pub := priv.Public().(ed25519.PublicKey)
	return hex.EncodeToString(pub)
}
