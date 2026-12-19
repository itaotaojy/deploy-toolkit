package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
)

// TestTofuKnownHostsCompat 验证 TOFU 校验对旧版 known_hosts 格式（host type base64）的兼容性：
//   - 已有记录且密钥一致 → 通过（旧实现会在这里 tokens[3] 越界 panic）；
//   - 新主机 → 追加记录并通过（旧实现会因为 known_hosts 非空而误报不一致）；
//   - 同一主机密钥变化 → 拒绝。
func TestTofuKnownHostsCompat(t *testing.T) {
	dir := t.TempDir()
	khPath := filepath.Join(dir, "known_hosts")

	mkKey := func() gossh.PublicKey {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		k, err := gossh.NewPublicKey(pub)
		if err != nil {
			t.Fatalf("new public key: %v", err)
		}
		return k
	}

	key1 := mkKey()
	key2 := mkKey()
	key3 := mkKey()
	b64 := base64.StdEncoding.EncodeToString(key1.Marshal())
	// 模拟 Rust 旧版写出的 3 段格式：host type base64
	if err := os.WriteFile(khPath, []byte("10.0.0.1 ssh-ed25519 "+b64+"\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	tf := &tofu{path: khPath}
	// 1) 同主机同密钥：应通过且不 panic
	if err := tf.check("10.0.0.1", 22, key1); err != nil {
		t.Fatalf("已有记录校验应通过: %v", err)
	}
	// 2) 新主机：应自动追加记录
	if err := tf.check("10.0.0.2", 22, key2); err != nil {
		t.Fatalf("新主机应通过并记录: %v", err)
	}
	data, _ := os.ReadFile(khPath)
	if !strings.Contains(string(data), "[10.0.0.2]:22") {
		t.Fatalf("known_hosts 应追加新主机记录: %q", string(data))
	}
	// 3) 同主机密钥变化：应拒绝（同类型 ssh-ed25519 但密钥不同）
	if err := tf.check("10.0.0.1", 22, key3); err == nil {
		t.Fatalf("同一主机密钥变化应被拒绝")
	}
	// 4) 同主机不同密钥类型（ssh-rsa）：服务器同时提供多种 host key 时应通过并追加记录，
	//    以兼容旧 Rust 版只记录了 ed25519、而 Go 客户端协商出 ssh-rsa 的场景。
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	rsaPub, err := gossh.NewPublicKey(&rsaPriv.PublicKey)
	if err != nil {
		t.Fatalf("new rsa public key: %v", err)
	}
	if err := tf.check("10.0.0.1", 22, rsaPub); err != nil {
		t.Fatalf("同主机新增密钥类型应通过并记录: %v", err)
	}
	data, _ = os.ReadFile(khPath)
	if !strings.Contains(string(data), "[10.0.0.1]:22 ssh-rsa ") {
		t.Fatalf("known_hosts 应追加 ssh-rsa 记录: %q", string(data))
	}
}
