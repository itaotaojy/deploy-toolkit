package plugin

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
)

// DefaultOfficialKeys 从环境变量 DTK_PLUGIN_OFFICIAL_PUBKEY 读取官方公钥（hex，32 字节 ed25519），
// 支持多个用逗号分隔，keyId 依次为 official、official-2…；未配置时返回空 map（官方插件安装会因缺公钥被拒）。
func DefaultOfficialKeys() map[string]ed25519.PublicKey {
	keys := map[string]ed25519.PublicKey{}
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
