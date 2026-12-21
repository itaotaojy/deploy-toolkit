package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOfficialOnlyPolicy 验证生产模式：索引固定官方地址、禁用本地包、仅允许官方签名插件。
func TestOfficialOnlyPolicy(t *testing.T) {
	// 自定义 registry 与环境变量均被忽略
	t.Setenv("DTK_PLUGIN_REGISTRY", "https://evil.example/index.json")
	mDefault := NewManager(Options{DataDir: t.TempDir(), Registry: "https://evil.example/index.json"})
	if mDefault.Registry() != DefaultIndexURL {
		t.Fatalf("Registry() = %q, want %q", mDefault.Registry(), DefaultIndexURL)
	}

	// 本地包安装被拒绝
	m := NewManager(Options{DataDir: t.TempDir(), ToolkitVersion: "2.0.0"})
	if _, err := m.PlanInstall(InstallRequest{LocalPath: "/tmp/foo.tar.gz"}); err == nil || !strings.Contains(err.Error(), "官方插件市场") {
		t.Fatalf("expected local install rejection, got %v", err)
	}

	// 非官方 tier 被拒绝（即便索引中存在）
	pkgDir := t.TempDir()
	arc, sum := packTestPlugin(t, pkgDir, "demo-plugin", "1.0.0", "v1")
	idx := &Index{Version: 1, Plugins: []IndexPlugin{{
		Name: "demo-plugin", Tier: TierCommunity, Latest: "1.0.0",
		Manifest: testManifest("demo-plugin", "1.0.0"),
		Versions: []IndexVersion{{Version: "1.0.0", Source: arc, SHA256: sum}},
	}}}
	raw, _ := json.Marshal(idx)
	idxPath := filepath.Join(pkgDir, "index.json")
	if err := os.WriteFile(idxPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mIdx, _ := newTestManager(t, t.TempDir(), idxPath, "2.0.0")
	mIdx.allowTestSource = false // 模拟生产策略
	if _, err := mIdx.PlanInstall(InstallRequest{Name: "demo-plugin"}); err == nil || !strings.Contains(err.Error(), "仅支持安装官方签名插件") {
		t.Fatalf("expected non-official tier rejection, got %v", err)
	}

	// 官方 tier 但缺少签名被拒绝
	idxOfficial := &Index{Version: 1, Plugins: []IndexPlugin{{
		Name: "demo-plugin", Tier: TierOfficial, Latest: "1.0.0",
		Manifest: testManifest("demo-plugin", "1.0.0"),
		Versions: []IndexVersion{{Version: "1.0.0", Source: arc, SHA256: sum}},
	}}}
	raw, _ = json.Marshal(idxOfficial)
	idxPath2 := filepath.Join(pkgDir, "index-official.json")
	if err := os.WriteFile(idxPath2, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mOff, _ := newTestManager(t, t.TempDir(), idxPath2, "2.0.0")
	mOff.allowTestSource = false
	if _, err := mOff.PlanInstall(InstallRequest{Name: "demo-plugin"}); err == nil || !strings.Contains(err.Error(), "缺少签名") {
		t.Fatalf("expected missing signature rejection, got %v", err)
	}
}
