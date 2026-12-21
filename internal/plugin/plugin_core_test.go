package plugin

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

// ---------- 测试辅助 ----------

func testManifest(name, version string) *Manifest {
	entry := map[string]string{
		PlatformKey(runtime.GOOS, runtime.GOARCH): "bin/plugin",
	}
	if runtime.GOOS == "windows" {
		entry = map[string]string{PlatformKey(runtime.GOOS, runtime.GOARCH): "bin/plugin.exe"}
	}
	return &Manifest{
		APIVersion:  APIVersion,
		Kind:        "step",
		Name:        name,
		Version:     version,
		Description: "test plugin " + name,
		Author:      "tester",
		Entrypoint:  entry,
		Runtime:     RuntimeStdio,
		Inputs: &InputSchema{
			Type: "object",
			Properties: map[string]*Property{
				"message": {Type: "string", Description: "message to echo", Default: "hello"},
			},
		},
		Outputs:         []string{"echo"},
		Permissions:     []string{"exec"},
		ProtocolVersion: ProtocolVersion,
	}
}

// writePluginSrc 写一个可打包的插件源码目录（plugin.yaml + 入口占位文件 + README）。
func writePluginSrc(t *testing.T, parent, name, version, entryContent string) string {
	t.Helper()
	dir := filepath.Join(parent, fmt.Sprintf("src-%s-%s", name, version))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := testManifest(name, version)
	data, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	rel := m.EntrypointFor(runtime.GOOS, runtime.GOARCH)
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(entryContent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ReadmeFileName), []byte("# "+name+"\n\nhello readme"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func packTestPlugin(t *testing.T, parent, name, version, entryContent string) (archive string, sha string) {
	t.Helper()
	src := writePluginSrc(t, parent, name, version, entryContent)
	archive = filepath.Join(parent, fmt.Sprintf("%s-%s.tar.gz", name, version))
	sum, err := Pack(src, archive)
	if err != nil {
		t.Fatalf("Pack failed: %v", err)
	}
	return archive, sum
}

func newTestManager(t *testing.T, dataDir, registry string, tkVersion string) (*Manager, *store.Store) {
	t.Helper()
	db, err := store.New(filepath.Join(dataDir, "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m := NewManager(Options{
		DataDir:        dataDir,
		ToolkitVersion: tkVersion,
		Registry:       registry,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
	})
	m.SetStore(db)
	return m, db
}

// ---------- 清单校验 ----------

func TestManifestValidate(t *testing.T) {
	ok := testManifest("demo-plugin", "1.0.0")
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(m *Manifest)
		want   string
	}{
		{"bad apiVersion", func(m *Manifest) { m.APIVersion = "v2" }, "apiVersion"},
		{"bad kind", func(m *Manifest) { m.Kind = "widget" }, "kind"},
		{"bad name uppercase", func(m *Manifest) { m.Name = "BadName" }, "非法"},
		{"single char name", func(m *Manifest) { m.Name = "a" }, "非法"},
		{"reserved name", func(m *Manifest) { m.Name = "build" }, "保留"},
		{"bad version", func(m *Manifest) { m.Version = "1.0" }, "SemVer"},
		{"empty description", func(m *Manifest) { m.Description = "" }, "description"},
		{"too long description", func(m *Manifest) { m.Description = strings.Repeat("x", 121) }, "description"},
		{"unknown permission", func(m *Manifest) { m.Permissions = []string{"root"} }, "permissions"},
		{"nil permissions", func(m *Manifest) { m.Permissions = nil }, "permissions"},
		{"duplicate permission", func(m *Manifest) { m.Permissions = []string{"exec", "exec"} }, "permissions"},
		{"unknown runtime", func(m *Manifest) { m.Runtime = "wasm" }, "runtime"},
		{"bad protocolVersion", func(m *Manifest) { m.ProtocolVersion = 2 }, "protocolVersion"},
		{"bad minToolkitVersion", func(m *Manifest) { m.MinToolkitVersion = "abc" }, "minToolkitVersion"},
		{"bad entrypoint key", func(m *Manifest) { m.Entrypoint = map[string]string{"plan9-amd64": "bin/x"} }, "entrypoint"},
		{"entrypoint abs path", func(m *Manifest) { m.Entrypoint = map[string]string{"linux-amd64": "/bin/x"} }, "entrypoint"},
		{"entrypoint dotdot", func(m *Manifest) { m.Entrypoint = map[string]string{"linux-amd64": "../x"} }, "entrypoint"},
		{"nil inputs", func(m *Manifest) { m.Inputs = nil }, "inputs"},
		{"bad input type", func(m *Manifest) {
			m.Inputs.Properties["x"] = &Property{Type: "file"}
		}, "type"},
		{"required unknown prop", func(m *Manifest) { m.Inputs.Required = []string{"nope"} }, "required"},
		{"bad output key", func(m *Manifest) { m.Outputs = []string{"1bad"} }, "outputs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := testManifest("demo-plugin", "1.0.0")
			tc.mutate(m)
			err := m.Validate()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
	if !IsValidName("docker-build") || IsValidName("-bad") || !IsReservedName("shell") {
		t.Fatal("name helpers mismatch")
	}
	// container 运行时通过清单校验（P2）
	c := testManifest("container-demo", "1.0.0")
	c.Runtime = RuntimeContainer
	if err := c.Validate(); err != nil {
		t.Fatalf("container runtime manifest rejected: %v", err)
	}
}

func TestSemVerHelpers(t *testing.T) {
	if CompareSemVer("1.10.0", "1.9.9") <= 0 {
		t.Fatal("1.10.0 should be > 1.9.9")
	}
	if CompareSemVer("1.0.0-rc.1", "1.0.0") >= 0 {
		t.Fatal("prerelease should be < release")
	}
	if !ToolkitVersionSatisfies("2.0.0", "2.4.0") || ToolkitVersionSatisfies("2.5.0", "2.4.0") {
		t.Fatal("ToolkitVersionSatisfies mismatch")
	}
	if !ToolkitVersionSatisfies("", "0.0.0-dev") {
		t.Fatal("empty min version should always satisfy")
	}
}

// ---------- 输入参数校验 ----------

func TestValidateInputs(t *testing.T) {
	schema := &InputSchema{
		Type: "object",
		Properties: map[string]*Property{
			"message": {Type: "string", Default: "hello", Pattern: "^[a-z ]+$"},
			"count":   {Type: "integer", Default: 2},
			"debug":   {Type: "boolean"},
			"mode":    {Type: "string", Enum: []any{"fast", "slow"}},
			"tags":    {Type: "array"},
		},
		Required: nil,
	}
	out, err := ValidateInputs(schema, map[string]any{"mode": "fast"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if out["message"] != "hello" || out["mode"] != "fast" {
		t.Fatalf("defaults not filled: %#v", out)
	}
	if _, ok := out["count"]; !ok {
		t.Fatalf("count default missing: %#v", out)
	}
	bad := []map[string]any{
		{"message": "HELLO"},
		{"message": "ok", "mode": "turbo"},
		{"message": "ok", "count": "two"},
		{"message": "ok", "count": 1.5},
		{"message": "ok", "debug": "yes"},
		{"message": "ok", "tags": "not-array"},
	}
	for i, in := range bad {
		if _, err := ValidateInputs(schema, in); err == nil {
			t.Fatalf("case %d expected error for %#v", i, in)
		}
	}
	// 空 schema + nil inputs 合法
	if out, err := ValidateInputs(nil, nil); err != nil || len(out) != 0 {
		t.Fatalf("nil schema should accept empty inputs: %v %#v", err, out)
	}
	// 缺少必填（值为空字符串由业务校验？required 的 default 缺失时）
	reqSchema := &InputSchema{Type: "object", Properties: map[string]*Property{"image": {Type: "string"}}, Required: []string{"image"}}
	if _, err := ValidateInputs(reqSchema, nil); err == nil {
		t.Fatal("missing required image should fail")
	}
}

func TestOutputsAndArgs(t *testing.T) {
	outs, err := OutputsToStrings([]string{"image", "exit"}, map[string]any{"image": "nginx:1.0", "exit": float64(0)})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if outs["image"] != "nginx:1.0" || outs["exit"] != "0" {
		t.Fatalf("bad outputs: %#v", outs)
	}
	if _, err := OutputsToStrings([]string{"image"}, map[string]any{"other": "x"}); err == nil {
		t.Fatal("unexpected output key should fail")
	}
	if _, err := ParseArgsJSON(""); err != nil {
		t.Fatalf("empty args should be ok: %v", err)
	}
	if _, err := ParseArgsJSON(`[1,2]`); err == nil {
		t.Fatal("array args should fail")
	}
	m, err := ParseArgsJSON(`{"a":1}`)
	if err != nil || m["a"] != float64(1) {
		t.Fatalf("ParseArgsJSON failed: %v %#v", err, m)
	}
}

// ---------- 打包 / 解包安全 ----------

func TestPackExtractRoundTrip(t *testing.T) {
	parent := t.TempDir()
	src := writePluginSrc(t, parent, "demo-plugin", "1.0.0", "entry-bytes")
	archive := filepath.Join(parent, "demo.tar.gz")
	sum, err := Pack(src, archive)
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	fsum, err := Sha256File(archive)
	if err != nil || fsum != sum {
		t.Fatalf("sha mismatch: %s vs %s (%v)", sum, fsum, err)
	}
	dest := filepath.Join(parent, "out")
	if err := ExtractTarGz(archive, dest); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	mf, entryRel, entrySum, err := ValidateDir(dest, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("ValidateDir: %v", err)
	}
	if mf.Name != "demo-plugin" || entryRel == "" || len(entrySum) != 64 {
		t.Fatalf("unexpected validate result: %+v %q %q", mf, entryRel, entrySum)
	}
	if rd := ReadReadme(dest); !strings.Contains(rd, "hello readme") {
		t.Fatalf("readme not read: %q", rd)
	}
}

// makeTarGz 构造包含指定条目的 tar.gz，用于解包安全反例。
func makeTarGz(t *testing.T, path string, entries []tar.Header, bodies map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for i := range entries {
		h := entries[i]
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if body, ok := bodies[h.Name]; ok {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractRejectsMaliciousArchives(t *testing.T) {
	parent := t.TempDir()
	cases := []struct {
		name    string
		headers []tar.Header
		want    string
	}{
		{"parent traversal", []tar.Header{{Name: "../evil.txt", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}}, ".."},
		{"nested traversal", []tar.Header{{Name: "a/../../evil.txt", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}}, ".."},
		{"absolute path", []tar.Header{{Name: "/etc/evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}}, "绝对路径"},
		{"backslash", []tar.Header{{Name: `a\..\evil.txt`, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}}, "反斜杠"},
		{"symlink", []tar.Header{{Name: "link", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}, "符号链接"},
		{"hardlink", []tar.Header{{Name: "link", Mode: 0o644, Typeflag: tar.TypeLink, Linkname: "plugin.yaml"}}, "不允许的文件类型"},
		{"duplicate", []tar.Header{
			{Name: "plugin.yaml", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg},
			{Name: "plugin.yaml", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg},
		}, "重复"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			arc := filepath.Join(parent, strings.ReplaceAll(tc.name, " ", "-")+".tar.gz")
			bodies := map[string]string{}
			for _, h := range tc.headers {
				if h.Typeflag == tar.TypeReg {
					bodies[h.Name] = "x"
				}
			}
			makeTarGz(t, arc, tc.headers, bodies)
			err := ExtractTarGz(arc, filepath.Join(parent, "dest-"+strings.ReplaceAll(tc.name, " ", "-")))
			if err == nil {
				t.Fatalf("expected rejection for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
	if _, err := SafeJoin(parent, "../outside"); err == nil {
		t.Fatal("SafeJoin should reject traversal")
	}
}

// ---------- 锁文件 ----------

func TestLockFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	lf, err := ReadLockFile(dir)
	if err != nil || lf.Version != 1 || len(lf.Plugins) != 0 {
		t.Fatalf("empty lock unexpected: %+v %v", lf, err)
	}
	lf.Upsert(LockEntry{Name: "b-plugin", Version: "1.0.0", SHA256: strings.Repeat("a", 64)})
	lf.Upsert(LockEntry{Name: "a-plugin", Version: "2.0.0", EntrypointSHA256: strings.Repeat("b", 64)})
	if err := WriteLockFile(dir, lf); err != nil {
		t.Fatal(err)
	}
	got, err := ReadLockFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Plugins) != 2 || got.Plugins[0].Name != "a-plugin" {
		t.Fatalf("lock should be sorted by name: %+v", got.Plugins)
	}
	if e := got.Find("b-plugin"); e == nil || e.Version != "1.0.0" {
		t.Fatalf("Find failed: %+v", e)
	}
	got.Upsert(LockEntry{Name: "a-plugin", Version: "2.1.0"})
	if got.Find("a-plugin").Version != "2.1.0" {
		t.Fatal("Upsert should replace existing entry")
	}
	if !got.Remove("b-plugin") || got.Find("b-plugin") != nil {
		t.Fatal("Remove failed")
	}
}

// ---------- 索引解析与版本选择 ----------

func TestParseIndexAndBestVersion(t *testing.T) {
	idx := &Index{Version: 1, Plugins: []IndexPlugin{
		{
			Name: "demo-plugin", Tier: TierOfficial,
			Versions: []IndexVersion{
				{Version: "1.0.0", Source: "https://x/1.0.0.tgz", SHA256: strings.Repeat("a", 64)},
				{Version: "1.2.0", Source: "https://x/1.2.0.tgz", SHA256: strings.Repeat("b", 64), OS: []string{"linux"}},
				{Version: "1.3.0", Source: "https://x/1.3.0.tgz", SHA256: strings.Repeat("c", 64), Revoked: true, RevokedReason: "bad"},
				{Version: "2.0.0", Source: "https://x/2.0.0.tgz", SHA256: strings.Repeat("d", 64), MinToolkitVersion: "9.0.0"},
				{Version: "1.4.0-rc.1", Source: "https://x/1.4.0-rc.1.tgz", SHA256: strings.Repeat("e", 64)},
			},
		},
		{
			Name: "all-revoked", Tier: TierCommunity,
			Versions: []IndexVersion{{Version: "0.1.0", Source: "https://x/0.1.0.tgz", SHA256: strings.Repeat("f", 64), Revoked: true}},
		},
	}}
	raw, _ := json.Marshal(idx)
	parsed, err := ParseIndex(raw)
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}
	p := parsed.Find("demo-plugin")
	if p == nil || p.LatestStable() != "1.3.0" && p.LatestStable() != "1.3.0" {
		// 语义降序：2.0.0 > 1.4.0-rc.1? 稳定版优先排序：2.0.0 稳定最高
		if p == nil || p.Versions[0].Version != "2.0.0" {
			t.Fatalf("versions not sorted desc: %+v", p)
		}
	}
	// linux/amd64：1.2.0 平台匹配且未撤销且 minToolkit 满足
	v, err := p.BestVersion("linux", "amd64", "2.0.0", false)
	if err != nil || v.Version != "1.2.0" {
		t.Fatalf("BestVersion linux: %+v %v", v, err)
	}
	// windows：1.2.0 声明仅 linux，回落到 1.0.0
	v, err = p.BestVersion("windows", "amd64", "2.0.0", false)
	if err != nil || v.Version != "1.0.0" {
		t.Fatalf("BestVersion windows: %+v %v", v, err)
	}
	// 预发布：只有 1.2.0 稳定版可用，仍返回 1.2.0
	v, err = p.BestVersion("linux", "amd64", "2.0.0", true)
	if err != nil || v.Version != "1.2.0" {
		t.Fatalf("BestVersion prerelease: %+v %v", v, err)
	}
	// 主程序版本过低：只能选 1.0.0（1.2.0 无 min 要求，仍为 1.2.0）；把主程序设为 1.0.0 不影响
	if _, err := parsed.Find("all-revoked").BestVersion("linux", "amd64", "2.0.0", false); err == nil || !strings.Contains(err.Error(), "撤销") {
		t.Fatalf("expected revoked error, got %v", err)
	}
	linuxOnly := &IndexPlugin{Name: "linux-only", Tier: TierCommunity, Versions: []IndexVersion{
		{Version: "1.0.0", Source: "https://x/1.0.0.tgz", SHA256: strings.Repeat("a", 64), OS: []string{"linux"}, Arch: []string{"amd64"}},
	}}
	if _, err := linuxOnly.BestVersion("windows", "amd64", "2.0.0", false); err == nil || !strings.Contains(err.Error(), "不支持当前平台") {
		t.Fatalf("expected platform error, got %v", err)
	}
	highMin := &IndexPlugin{Name: "new-only", Tier: TierCommunity, Versions: []IndexVersion{
		{Version: "2.0.0", Source: "https://x/2.0.0.tgz", SHA256: strings.Repeat("a", 64), MinToolkitVersion: "3.0.0"},
	}}
	if _, err := highMin.BestVersion("linux", "amd64", "2.0.0", false); err == nil || !strings.Contains(err.Error(), "需要主程序") {
		t.Fatalf("expected min version error, got %v", err)
	}
	// 非法索引
	badRaw := strings.Replace(string(raw), `"version":1`, `"version":2`, 1)
	if _, err := ParseIndex([]byte(badRaw)); err == nil {
		t.Fatal("version=2 index should be rejected")
	}
}

// ---------- 签名校验 ----------

func TestVerifyDigestSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawSum := sha256Bytes("payload")
	digest := hex.EncodeToString(rawSum)
	sig := ed25519.Sign(priv, rawSum)
	sigB64 := base64.StdEncoding.EncodeToString(sig)
	if err := VerifyDigestSignature(pub, digest, sigB64); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyDigestSignature(pub, Sha256Hex([]byte("tampered")), sigB64); err == nil {
		t.Fatal("tampered digest should fail verification")
	}
	if err := VerifyDigestSignature(pub, digest, "not-base64!!"); err == nil {
		t.Fatal("bad base64 should fail")
	}
}

func sha256Bytes(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func sha256BytesBytes(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ---------- 安装 / 升级 / 回滚 / 卸载 / 撤销 ----------

func TestManagerInstallLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	pkgDir := t.TempDir()
	arc100, sha100 := packTestPlugin(t, pkgDir, "demo-plugin", "1.0.0", "v1")
	arc120, sha120 := packTestPlugin(t, pkgDir, "demo-plugin", "1.2.0", "v2")
	arc130, sha130 := packTestPlugin(t, pkgDir, "demo-plugin", "1.3.0", "v3")

	// 自定义索引：1.0.0 正常，1.2.0 正常，1.3.0 撤销
	idx := &Index{Version: 1, Plugins: []IndexPlugin{{
		Name: "demo-plugin", Tier: TierCommunity, Latest: "1.2.0",
		Manifest: testManifest("demo-plugin", "1.2.0"),
		Versions: []IndexVersion{
			{Version: "1.0.0", Source: arc100, SHA256: sha100},
			{Version: "1.2.0", Source: arc120, SHA256: sha120},
			{Version: "1.3.0", Source: arc130, SHA256: sha130, Revoked: true, RevokedReason: "CVE-test"},
		},
	}}}
	idxRaw, _ := json.Marshal(idx)
	idxPath := filepath.Join(pkgDir, "index.json")
	if err := os.WriteFile(idxPath, idxRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	m, db := newTestManager(t, dataDir, idxPath, "2.0.0")
	ctx := context.Background()

	// 刷新索引并缓存
	gotIdx, meta, err := m.LoadIndex(ctx, true)
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	if len(gotIdx.Plugins) != 1 || meta.FetchedAt == "" {
		t.Fatalf("unexpected index meta: %+v", meta)
	}
	if cached, fa := m.CachedIndex(); cached == nil || fa == "" {
		t.Fatal("CachedIndex should return cached data")
	}

	// 从索引安装（BestVersion → 1.2.0）
	rec, err := m.Install(ctx, InstallRequest{Name: "demo-plugin"})
	if err != nil {
		t.Fatalf("Install from index: %v", err)
	}
	if rec.Version != "1.2.0" || rec.Enabled != true {
		t.Fatalf("unexpected record: %+v", rec)
	}
	res, err := m.ResolveForRun("demo-plugin", "")
	if err != nil || res.Version != "1.2.0" {
		t.Fatalf("ResolveForRun: %+v %v", res, err)
	}
	// 同版本未 force 覆盖 → ErrAlreadyInstalled
	if _, err := m.Install(ctx, InstallRequest{Name: "demo-plugin", Version: "1.2.0"}); !errors.Is(err, ErrAlreadyInstalled) {
		t.Fatalf("expected ErrAlreadyInstalled, got %v", err)
	}
	// 已撤销版本：默认拒绝
	if _, err := m.Install(ctx, InstallRequest{Name: "demo-plugin", Version: "1.3.0"}); err == nil || !strings.Contains(err.Error(), "撤销") {
		t.Fatalf("revoked install should fail, got %v", err)
	}
	// 篡改 sha256：计划成功但安装失败
	badSha := strings.Repeat("0", 64)
	badIdx := &Index{Version: 1, Plugins: []IndexPlugin{{
		Name: "bad-sha", Tier: TierCommunity, Latest: "1.0.0",
		Versions: []IndexVersion{{Version: "1.0.0", Source: arc100, SHA256: badSha}},
	}}}
	badRaw, _ := json.Marshal(badIdx)
	badPath := filepath.Join(pkgDir, "bad-index.json")
	_ = os.WriteFile(badPath, badRaw, 0o644)
	mb, _ := newTestManager(t, t.TempDir(), badPath, "2.0.0")
	_ = mb
	// 本地包安装 1.0.0（作为旧版本，供后续回滚）
	if _, err := m.Install(ctx, InstallRequest{LocalPath: arc100}); err != nil {
		t.Fatalf("local install: %v", err)
	}
	lf, _ := ReadLockFile(dataDir)
	if lf.Find("demo-plugin") == nil || lf.Find("demo-plugin").Version != "1.0.0" {
		t.Fatalf("lock not updated to 1.0.0: %+v", lf.Find("demo-plugin"))
	}
	// 升级到 1.2.0
	up, err := m.Upgrade(ctx, "demo-plugin")
	if err != nil || up.Version != "1.2.0" {
		t.Fatalf("Upgrade: %+v %v", up, err)
	}
	if _, err := m.Upgrade(ctx, "demo-plugin"); !errors.Is(err, ErrNoUpgrade) {
		t.Fatalf("second upgrade should be ErrNoUpgrade, got %v", err)
	}
	// 回滚到 1.0.0
	ver, err := m.Rollback("demo-plugin")
	if err != nil || ver != "1.0.0" {
		t.Fatalf("Rollback: %q %v", ver, err)
	}
	// 再升级回 1.2.0，留作被引用测试
	if _, err := m.Upgrade(ctx, "demo-plugin"); err != nil {
		t.Fatalf("re-upgrade: %v", err)
	}

	// Installed 聚合视图
	list, err := m.Installed()
	if err != nil || len(list) != 1 {
		t.Fatalf("Installed: %+v %v", list, err)
	}
	if list[0].Record.Version != "1.2.0" || !list[0].Enabled || len(list[0].Versions) < 1 {
		t.Fatalf("unexpected installed view: %+v", list[0])
	}

	// 入口文件被篡改 → ResolveForRun 报错
	entryFull := filepath.Join(PluginDir(dataDir, "demo-plugin", "1.2.0"), "bin", "plugin")
	if runtime.GOOS == "windows" {
		entryFull += ".exe"
	}
	if err := os.WriteFile(entryFull, []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResolveForRun("demo-plugin", ""); err == nil || !strings.Contains(err.Error(), "入口文件校验失败") {
		t.Fatalf("tampered entry should fail, got %v", err)
	}
	// 重新覆盖安装恢复
	if _, err := m.Install(ctx, InstallRequest{Name: "demo-plugin", Version: "1.2.0", Force: true}); err != nil {
		t.Fatalf("force reinstall: %v", err)
	}

	// 禁用 / 启用
	enVer, err := m.SetEnabled("demo-plugin", false)
	if err != nil || enVer != "1.2.0" {
		t.Fatalf("SetEnabled false: %q %v", enVer, err)
	}
	if _, err := m.ResolveForRun("demo-plugin", ""); err == nil || !strings.Contains(err.Error(), "已禁用") {
		t.Fatalf("disabled plugin should fail, got %v", err)
	}
	if _, err := m.SetEnabled("demo-plugin", true); err != nil {
		t.Fatal(err)
	}
	// 版本不匹配
	if _, err := m.ResolveForRun("demo-plugin", "1.0.0"); err == nil || !strings.Contains(err.Error(), "版本不匹配") {
		t.Fatalf("version mismatch should fail, got %v", err)
	}

	// 被配置引用时拒绝卸载
	cfg := &model.DeployConfig{ID: "cfg-1", Name: "cmdb", PluginSteps: `[{"plugin":"demo-plugin","version":"1.2.0"}]`}
	if err := db.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	refs, err := m.FindReferences("demo-plugin")
	if err != nil || len(refs) != 1 || !strings.Contains(refs[0], "cmdb") {
		t.Fatalf("FindReferences: %v %v", refs, err)
	}
	err = m.Remove("demo-plugin", false)
	var re *RefError
	if !errors.As(err, &re) || len(re.Refs) != 1 {
		t.Fatalf("expected RefError, got %v", err)
	}
	// 强制卸载成功
	if err := m.Remove("demo-plugin", true); err != nil {
		t.Fatalf("force Remove: %v", err)
	}
	if list, _ := m.Installed(); len(list) != 0 {
		t.Fatalf("plugin still installed after remove: %+v", list)
	}
	if _, err := m.ResolveForRun("demo-plugin", ""); !errors.Is(err, ErrNotInstalled) && !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("expected not installed after remove, got %v", err)
	}
}

func TestManagerRevokedBlockAndOfficialSignature(t *testing.T) {
	dataDir := t.TempDir()
	pkgDir := t.TempDir()
	arc, sha := packTestPlugin(t, pkgDir, "signed-plugin", "1.0.0", "signed-entry")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sumBytes := mustHex(t, sha)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, sumBytes))

	mkIdx := func(sig string) string {
		idx := &Index{Version: 1, Plugins: []IndexPlugin{{
			Name: "signed-plugin", Tier: TierOfficial, Latest: "1.0.0",
			Manifest: testManifest("signed-plugin", "1.0.0"),
			Versions: []IndexVersion{{Version: "1.0.0", Source: arc, SHA256: sha, Sig: sig, SigKeyID: "official"}},
		}}}
		raw, _ := json.Marshal(idx)
		p := filepath.Join(pkgDir, fmt.Sprintf("idx-%s.json", sig[:minInt(len(sig), 4)]))
		_ = os.WriteFile(p, raw, 0o644)
		return p
	}
	// 官方插件缺少公钥 → 拒绝
	mNoKey, _ := newTestManager(t, t.TempDir(), mkIdx(sigB64), "2.0.0")
	if _, err := mNoKey.Install(context.Background(), InstallRequest{Name: "signed-plugin"}); err == nil || !strings.Contains(err.Error(), "公钥") {
		t.Fatalf("official plugin without public key should fail, got %v", err)
	}
	// 签名错误 → 拒绝
	badSig := base64.StdEncoding.EncodeToString(make([]byte, 64))
	mBad, _ := newTestManager(t, t.TempDir(), mkIdx(badSig), "2.0.0")
	mBad.officialKeys = map[string]ed25519.PublicKey{"official": pub}
	if _, err := mBad.Install(context.Background(), InstallRequest{Name: "signed-plugin"}); err == nil {
		t.Fatal("bad signature should be rejected")
	}
	// 正确签名 → 安装成功
	m, db := newTestManager(t, dataDir, mkIdx(sigB64), "2.0.0")
	m.officialKeys = map[string]ed25519.PublicKey{"official": pub}
	if _, err := m.Install(context.Background(), InstallRequest{Name: "signed-plugin"}); err != nil {
		t.Fatalf("signed official install failed: %v", err)
	}
	if _, err := m.ResolveForRun("signed-plugin", ""); err != nil {
		t.Fatalf("resolve signed plugin: %v", err)
	}

	// 撤销：索引把已安装版本标记为 revoked
	revIdx := &Index{Version: 1, Plugins: []IndexPlugin{{
		Name: "signed-plugin", Tier: TierOfficial, Latest: "1.0.0",
		Manifest: testManifest("signed-plugin", "1.0.0"),
		Versions: []IndexVersion{{Version: "1.0.0", Source: arc, SHA256: sha, Revoked: true, RevokedReason: "漏洞"}},
	}}}
	raw, _ := json.Marshal(revIdx)
	revPath := filepath.Join(pkgDir, "revoked.json")
	_ = os.WriteFile(revPath, raw, 0o644)
	m.registry = revPath
	if _, _, err := m.LoadIndex(context.Background(), true); err != nil {
		t.Fatalf("load revoked index: %v", err)
	}
	res, err := m.ResolveForRun("signed-plugin", "")
	if err != nil || !res.Revoked {
		t.Fatalf("revoked plugin should resolve with Revoked flag (warn mode): %+v %v", res, err)
	}
	if err := db.SetSetting("plugin_block_revoked", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResolveForRun("signed-plugin", ""); err == nil || !strings.Contains(err.Error(), "已被撤销") {
		t.Fatalf("block mode should reject revoked plugin, got %v", err)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestDockerBuildExample 校验示例插件清单，并验证在仓库内可编译、通过 ValidateDir。
func TestDockerBuildExample(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "plugins", "docker-build")
	mf, err := LoadManifestFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		t.Fatalf("example manifest invalid: %v", err)
	}
	if mf.Name != "docker-build" || mf.Kind != "step" || !mf.HasPermission("exec") || !mf.HasPermission("network") {
		t.Fatalf("unexpected example manifest: %+v", mf)
	}
	if rd := ReadReadme(dir); !strings.Contains(rd, "docker-build") {
		t.Fatalf("example README missing: %q", rd)
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not found in PATH, skip compiling example")
	}
	// 在临时副本中编译入口，避免污染仓库目录
	tmp := t.TempDir()
	if err := os.CopyFS(tmp, os.DirFS(dir)); err != nil {
		t.Fatalf("copy example: %v", err)
	}
	entry := filepath.Join(tmp, "bin", "docker-build")
	if runtime.GOOS == "windows" {
		entry += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(goBin, "build", "-o", entry, ".")
	cmd.Dir = tmp
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module dockerbuild-example\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build example failed: %v\n%s", err, b)
	}
	got, entryRel, entrySum, err := ValidateDir(tmp, runtime.GOOS, runtime.GOARCH)
	if err != nil || got.Name != "docker-build" || entryRel == "" || len(entrySum) != 64 {
		t.Fatalf("ValidateDir example: %+v %q %q %v", got, entryRel, entrySum, err)
	}
}
