package plugin

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
)

// builtinOfficialPublicKeyHex 内置官方签名公钥（ed25519，hex）。
// 与发布签名私钥（DTK_PLUGIN_OFFICIAL_PRIVKEY / dtk plugin publish --sign-key）配对；
// 轮换时可用环境变量 DTK_PLUGIN_OFFICIAL_PUBKEY 覆盖或追加（逗号分隔，keyId 依次为 official、official-2…）。
const builtinOfficialPublicKeyHex = "a9ac097f8ead7884eb78e6536733a4c3fd3da08a4234a0d0aa181b3779db13e2"

// BuiltinOfficialPublicKeyHex 返回内置官方公钥 hex（用于展示/自检）。
func BuiltinOfficialPublicKeyHex() string { return builtinOfficialPublicKeyHex }

// DefaultOfficialKeys 返回内置官方公钥 + 环境变量 DTK_PLUGIN_OFFICIAL_PUBKEY 追加/覆盖的公钥。
// 环境变量第一项 keyId 为 official（覆盖内置公钥），后续依次为 official-2、official-3…。
func DefaultOfficialKeys() map[string]ed25519.PublicKey {
	keys := map[string]ed25519.PublicKey{}
	if b, err := hex.DecodeString(builtinOfficialPublicKeyHex); err == nil && len(b) == ed25519.PublicKeySize {
		keys["official"] = ed25519.PublicKey(b)
	}
	raw := strings.TrimSpace(os.Getenv("DTK_PLUGIN_OFFICIAL_PUBKEY"))
	if raw == "" {
		return keys
	}
	idx := 0
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		b, err := hex.DecodeString(part)
		if err != nil || len(b) != ed25519.PublicKeySize {
			continue
		}
		id := "official"
		if idx > 0 {
			id = "official-" + strconv.Itoa(idx+1)
		}
		keys[id] = ed25519.PublicKey(b)
		idx++
	}
	return keys
}
