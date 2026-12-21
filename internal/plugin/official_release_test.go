package plugin

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBuiltinOfficialKeyAndPublishedIndex 验证官方索引与包已在仓库内就绪，且内置公钥能验证官方签名。
func TestBuiltinOfficialKeyAndPublishedIndex(t *testing.T) {
	keys := DefaultOfficialKeys()
	pub := keys["official"]
	if len(pub) != ed25519.PublicKeySize {
		t.Fatalf("内置官方公钥缺失或非法: %d 字节", len(pub))
	}
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, "plugins", "index.json"))
	if err != nil {
		t.Fatalf("读取官方索引失败: %v", err)
	}
	idx, err := ParseIndex(data)
	if err != nil {
		t.Fatalf("官方索引解析失败: %v", err)
	}
	ip := idx.Find("docker-build")
	if ip == nil || ip.Tier != TierOfficial || len(ip.Versions) == 0 {
		t.Fatalf("官方索引缺少 docker-build: %+v", ip)
	}
	v := ip.Versions[0]
	if v.Sig == "" || v.SigKeyID != "official" {
		t.Fatalf("官方版本缺少签名: %+v", v)
	}
	if err := VerifyDigestSignature(pub, v.SHA256, v.Sig); err != nil {
		t.Fatalf("内置公钥验签失败: %v", err)
	}
	pkg := filepath.Join(root, "plugins", "packages", "docker-build-"+v.Version+".tar.gz")
	sum, err := Sha256File(pkg)
	if err != nil {
		t.Fatalf("读取官方插件包失败: %v", err)
	}
	if !strings.EqualFold(sum, v.SHA256) {
		t.Fatalf("官方插件包 sha256 不匹配: file=%s index=%s", sum, v.SHA256)
	}
}

// TestSignDigestAndParseKey 验证签名/验签与私钥解析（hex 种子、base64 完整私钥）。
func TestSignDigestAndParseKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := Sha256Hex([]byte("hello"))
	for _, raw := range []string{
		hex.EncodeToString(priv.Seed()),
		hex.EncodeToString(priv),
		base64.StdEncoding.EncodeToString(priv.Seed()),
		base64.StdEncoding.EncodeToString(priv),
	} {
		got, err := ParseOfficialPrivateKey(raw)
		if err != nil {
			t.Fatalf("解析私钥失败: %v", err)
		}
		if PublicKeyHex(got) != hex.EncodeToString(pub) {
			t.Fatalf("解析出的公钥不匹配")
		}
		sig, err := SignDigest(got, sum)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyDigestSignature(pub, sum, sig); err != nil {
			t.Fatalf("验签失败: %v", err)
		}
	}
	if _, err := ParseOfficialPrivateKey("not-a-key"); err == nil {
		t.Fatal("非法私钥应报错")
	}
}

func TestDevBuildSatisfiesMinVersion(t *testing.T) {
	if !ToolkitVersionSatisfies("2.0.0", "0.0.0-dev") {
		t.Fatal("开发构建应满足最低版本要求")
	}
	if ToolkitVersionSatisfies("2.0.0", "0.1.0") {
		t.Fatal("正式版本 0.1.0 不应满足 min 2.0.0")
	}
}
