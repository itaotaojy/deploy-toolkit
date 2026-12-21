package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/plugin"
)

func TestPluginPublishSigning(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "demo-plugin")
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return Main(args, &out, &errb)
	}
	if code := run("plugin", "init", "demo-plugin", "--dir", src); code != 0 {
		t.Fatalf("init code=%d stderr=%q", code, errb.String())
	}
	entry := filepath.Join(src, "bin", "plugin")
	if runtime.GOOS == "windows" {
		entry += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("placeholder-entry"), 0o755); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(dir, "index.json")

	// official 未提供私钥：拒绝
	if code := run("plugin", "publish", "--dir", src, "--index", idxPath, "--tier", "official"); code != 1 || !strings.Contains(errb.String(), "必须签名") {
		t.Fatalf("official 未签名应失败: code=%d stderr=%q", code, errb.String())
	}
	// 随机私钥与内置官方公钥不匹配：拒绝
	_, randomPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	badKeyFile := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(badKeyFile, []byte(hex.EncodeToString(randomPriv.Seed())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run("plugin", "publish", "--dir", src, "--index", idxPath, "--tier", "official", "--sign-key", badKeyFile); code != 1 || !strings.Contains(errb.String(), "不匹配") {
		t.Fatalf("私钥不匹配应失败: code=%d stderr=%q", code, errb.String())
	}
	// verified + 私钥：成功并写入可验证签名
	if code := run("plugin", "publish", "--dir", src, "--index", idxPath, "--tier", "verified", "--sign-key", badKeyFile, "--sig-key-id", "official-2"); code != 0 {
		t.Fatalf("verified 签名发布失败: code=%d stderr=%q", code, errb.String())
	}
	data, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	var idx plugin.Index
	if err := json.Unmarshal(data, &idx); err != nil {
		t.Fatal(err)
	}
	ip := idx.Find("demo-plugin")
	if ip == nil || len(ip.Versions) != 1 {
		t.Fatalf("索引内容异常: %s", data)
	}
	v := ip.Versions[0]
	if v.Sig == "" || v.SigKeyID != "official-2" {
		t.Fatalf("未写入签名/keyId: %+v", v)
	}
	pub := randomPriv.Public().(ed25519.PublicKey)
	if err := plugin.VerifyDigestSignature(pub, v.SHA256, v.Sig); err != nil {
		t.Fatalf("发布写入的签名验签失败: %v", err)
	}
}
