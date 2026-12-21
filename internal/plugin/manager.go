package plugin

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"
)

func newSha256() hash.Hash { return sha256.New() }

// 常见错误。
var (
	ErrNotInstalled     = errors.New("插件未安装")
	ErrAlreadyInstalled = errors.New("插件版本已安装")
	ErrNoUpgrade        = errors.New("插件已是最新版本")
)

// RefError 插件被配置引用导致无法卸载。
type RefError struct {
	Name string
	Refs []string
}

func (e *RefError) Error() string {
	return fmt.Sprintf("插件 %s 仍被以下配置引用：%s", e.Name, strings.Join(e.Refs, "；"))
}

// Options Manager 构造参数。
type Options struct {
	DataDir         string
	ToolkitVersion  string
	Registry        string // 仅 AllowTestSource 时生效（测试用本地索引）；生产固定使用 DefaultIndexURL
	OS              string // 默认 runtime.GOOS（测试可覆盖）
	Arch            string // 默认 runtime.GOARCH
	HTTPClient      *http.Client
	OfficialKeys    map[string]ed25519.PublicKey // keyId -> 公钥；官方插件强制验签
	Now             func() time.Time
	AllowTestSource bool // 仅测试：允许本地包安装、自定义索引与非官方 tier；生产入口不得设置
}

// StoreOps 是 Manager 依赖的存储子集（*store.Store 满足；测试可用内存实现）。
type StoreOps interface {
	ListPlugins() ([]model.PluginRecord, error)
	GetPlugin(name, version string) (*model.PluginRecord, error)
	UpsertPlugin(p *model.PluginRecord) error
	SetPluginEnabled(name, version string, enabled bool) error
	TouchPluginUsed(name, version string) error
	DeletePlugin(name, version string) error
	DeletePluginByName(name string) error
	GetPluginIndexCache() (fetchedAt, etag, body string, err error)
	SetPluginIndexCache(fetchedAt, etag, body string) error
	ListConfigs() ([]model.DeployConfig, error)
	GetSetting(key string) (string, error)
}

// Manager 插件管理器：索引缓存、安装/升级/卸载、锁文件与运行时解析。
type Manager struct {
	dataDir         string
	store           StoreOps
	toolkitVersion  string
	registry        string
	indexSources    []string // 生产为官方索引主地址 + 备用镜像；测试为单个本地/HTTP 源
	goos, goarch    string
	http            *http.Client
	officialKeys    map[string]ed25519.PublicKey
	now             func() time.Time
	allowTestSource bool // 仅测试：允许本地包 / 自定义索引 / 非官方 tier
}

// NewManager 创建 Manager：插件仅从官方索引下载，Registry 固定为 DefaultIndexURL
// （仅测试可设置 Options.AllowTestSource 以使用本地索引/本地包/非官方插件）。
// 注意 Options.Store 通过 SetStore 注入（保持 Options 可比较/简单）。
func NewManager(o Options) *Manager {
	m := &Manager{
		dataDir:         o.DataDir,
		toolkitVersion:  strings.TrimSpace(o.ToolkitVersion),
		goos:            strings.ToLower(strings.TrimSpace(o.OS)),
		goarch:          strings.ToLower(strings.TrimSpace(o.Arch)),
		http:            o.HTTPClient,
		officialKeys:    o.OfficialKeys,
		now:             o.Now,
		allowTestSource: o.AllowTestSource,
	}
	if m.dataDir == "" {
		m.dataDir = "."
	}
	if m.goos == "" {
		m.goos = runtime.GOOS
	}
	if m.goarch == "" {
		m.goarch = runtime.GOARCH
	}
	if m.allowTestSource && strings.TrimSpace(o.Registry) != "" {
		m.registry = strings.TrimSpace(o.Registry)
		m.indexSources = []string{m.registry}
	} else {
		m.registry = DefaultIndexURL
		m.indexSources = DefaultIndexURLs()
	}
	if m.toolkitVersion == "" {
		m.toolkitVersion = "0.0.0-dev"
	}
	if m.http == nil {
		m.http = &http.Client{Timeout: 15 * time.Second}
	}
	if m.now == nil {
		m.now = time.Now
	}
	return m
}

// SetStore 注入存储实现（可在 NewManager 之后调用）。
func (m *Manager) SetStore(s StoreOps) { m.store = s }

// Store 返回当前存储实现（可能为 nil）。
func (m *Manager) Store() StoreOps { return m.store }

// DataDir 数据目录。
func (m *Manager) DataDir() string { return m.dataDir }

// ToolkitVersion 当前主程序版本。
func (m *Manager) ToolkitVersion() string { return m.toolkitVersion }

// Registry 索引来源。
func (m *Manager) Registry() string { return m.registry }

// Platform 当前平台键 <os>-<arch>。
func (m *Manager) Platform() string { return PlatformKey(m.goos, m.goarch) }

func (m *Manager) nowText() string { return m.now().Format("2006-01-02 15:04:05") }

// ---------- 索引缓存 ----------

// IndexMeta 索引加载元信息。
type IndexMeta struct {
	FetchedAt string `json:"fetched_at"`
	FromCache bool   `json:"from_cache"`
	Stale     bool   `json:"stale"` // 网络刷新失败，回退缓存
	Source    string `json:"source"`
}

type indexCacheFile struct {
	FetchedAt string          `json:"fetched_at"`
	ETag      string          `json:"etag"`
	Body      json.RawMessage `json:"body"`
}

func (m *Manager) cacheFilePath() string {
	return filepath.Join(PluginsRoot(m.dataDir), "index-cache.json")
}

func (m *Manager) readCache() (fetchedAt, etag string, body []byte) {
	if m.store != nil {
		if fa, et, bd, err := m.store.GetPluginIndexCache(); err == nil && strings.TrimSpace(bd) != "" {
			return fa, et, []byte(bd)
		}
	}
	data, err := os.ReadFile(m.cacheFilePath())
	if err != nil {
		return "", "", nil
	}
	var cf indexCacheFile
	if json.Unmarshal(data, &cf) != nil || len(cf.Body) == 0 {
		return "", "", nil
	}
	return cf.FetchedAt, cf.ETag, []byte(cf.Body)
}

func (m *Manager) writeCache(fetchedAt, etag string, body []byte) {
	if m.store != nil {
		_ = m.store.SetPluginIndexCache(fetchedAt, etag, string(body))
	}
	_ = os.MkdirAll(PluginsRoot(m.dataDir), 0o755)
	cf := indexCacheFile{FetchedAt: fetchedAt, ETag: etag, Body: json.RawMessage(body)}
	if data, err := json.MarshalIndent(cf, "", "  "); err == nil {
		_ = os.WriteFile(m.cacheFilePath(), data, 0o644)
	}
}

// CachedIndex 读取本地缓存索引（不联网）；无缓存或损坏返回 nil。
func (m *Manager) CachedIndex() (*Index, string) {
	fa, _, body := m.readCache()
	if len(body) == 0 {
		return nil, ""
	}
	idx, err := ParseIndex(body)
	if err != nil {
		return nil, ""
	}
	return idx, fa
}

func isHTTPRegistry(src string) bool {
	return strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://")
}

// LoadIndex 加载索引：
//   - force=false 且本地有缓存：直接返回缓存（不联网）
//   - 否则请求索引源；HTTP 304 复用缓存；网络/解析失败但本地有缓存时返回缓存 + err（调用方据此显示警告）
func (m *Manager) LoadIndex(ctx context.Context, force bool) (*Index, IndexMeta, error) {
	fa, etag, body := m.readCache()
	var cached *Index
	if len(body) > 0 {
		if idx, err := ParseIndex(body); err == nil {
			cached = idx
		} else {
			body = nil
		}
	}
	meta := IndexMeta{FetchedAt: fa, FromCache: true, Source: m.registry}
	if !force && cached != nil {
		return cached, meta, nil
	}
	fail := func(err error) (*Index, IndexMeta, error) {
		if cached != nil {
			meta.Stale = true
			meta.FromCache = true
			return cached, meta, err
		}
		return nil, IndexMeta{Source: m.registry}, err
	}
	src := m.registry
	if !isHTTPRegistry(src) {
		path := strings.TrimPrefix(src, "file://")
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			path = filepath.Join(path, "index.json")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fail(fmt.Errorf("读取本地索引失败: %w", err))
		}
		idx, err := ParseIndex(data)
		if err != nil {
			return fail(err)
		}
		now := m.nowText()
		m.writeCache(now, "", data)
		return idx, IndexMeta{FetchedAt: now, Source: src}, nil
	}
	sources := m.indexSources
	if len(sources) == 0 {
		sources = []string{src}
	}
	var lastErr error
	for _, trySrc := range sources {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, trySrc, nil)
		if err != nil {
			lastErr = fmt.Errorf("构造索引请求失败: %w", err)
			continue
		}
		accept := "application/json"
		if strings.HasPrefix(trySrc, "https://api.github.com/") {
			accept = "application/vnd.github.raw+json"
		}
		req.Header.Set("Accept", accept)
		if cached != nil && etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := m.http.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("索引刷新失败: %v", err)
			continue
		}
		if resp.StatusCode == http.StatusNotModified && cached != nil {
			resp.Body.Close()
			now := m.nowText()
			m.writeCache(now, etag, body)
			return cached, IndexMeta{FetchedAt: now, FromCache: true, Source: trySrc}, nil
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("索引刷新失败: HTTP %d", resp.StatusCode)
			continue
		}
		newBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 5<<20+1))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("读取索引响应失败: %v", readErr)
			continue
		}
		if len(newBody) > 5<<20 {
			lastErr = fmt.Errorf("索引文件超过 5MB 上限")
			continue
		}
		idx, parseErr := ParseIndex(newBody)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		now := m.nowText()
		m.writeCache(now, resp.Header.Get("ETag"), newBody)
		return idx, IndexMeta{FetchedAt: now, Source: trySrc}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("索引刷新失败")
	}
	return fail(lastErr)
}

// ---------- 签名校验 ----------

// VerifyDigestSignature 验证 ed25519(sha256 原始 32 字节摘要) 签名；sigB64 为标准 base64。
func VerifyDigestSignature(pub ed25519.PublicKey, sha256Hex, sigB64 string) error {
	digest, err := hex.DecodeString(strings.TrimSpace(sha256Hex))
	if err != nil || len(digest) != 32 {
		return fmt.Errorf("校验和格式非法")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil {
		return fmt.Errorf("签名不是合法 base64")
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("公钥非法")
	}
	if !ed25519.Verify(pub, digest, sig) {
		return fmt.Errorf("签名验证失败")
	}
	return nil
}

// verifyIndexSignature 依据 tier 策略校验签名，返回展示状态文案。
func (m *Manager) verifyIndexSignature(tier string, v *IndexVersion) (string, error) {
	keyID := strings.TrimSpace(v.SigKeyID)
	if keyID == "" && tier == TierOfficial {
		keyID = "official"
	}
	sig := strings.TrimSpace(v.Sig)
	if tier == TierOfficial {
		if sig == "" {
			return "", fmt.Errorf("官方插件缺少签名，已拒绝安装")
		}
		pub, ok := m.officialKeys[keyID]
		if !ok || len(pub) == 0 {
			return "", fmt.Errorf("未配置官方公钥（keyId=%s），无法验证官方插件签名", keyID)
		}
		if err := VerifyDigestSignature(pub, v.SHA256, sig); err != nil {
			return "", fmt.Errorf("签名验证失败，已拒绝安装：%v", err)
		}
		return "已验证（官方）", nil
	}
	if sig == "" {
		return "未签名", nil
	}
	pub, ok := m.officialKeys[keyID]
	if !ok && keyID == "" && len(m.officialKeys) == 1 {
		for _, k := range m.officialKeys {
			pub, ok = k, len(k) > 0
		}
	}
	if !ok || len(pub) == 0 {
		return "", fmt.Errorf("缺少签名公钥（keyId=%q），无法验证签名", keyID)
	}
	if err := VerifyDigestSignature(pub, v.SHA256, sig); err != nil {
		return "", fmt.Errorf("签名验证失败，已拒绝安装：%v", err)
	}
	return "已验证", nil
}

// ---------- 安装 ----------

// InstallRequest 安装请求（Name+Version 走索引；LocalPath 走本地包）。
type InstallRequest struct {
	Name      string
	Version   string
	LocalPath string
	Force     bool
}

// InstallPlan 安装计划（确认弹窗展示 + ExecuteInstall 执行）。
type InstallPlan struct {
	Name             string    `json:"name"`
	Version          string    `json:"version"`
	Kind             string    `json:"kind"`
	Description      string    `json:"description"`
	Author           string    `json:"author,omitempty"`
	Tier             string    `json:"tier"`
	Source           string    `json:"source"`
	SHA256           string    `json:"sha256"`
	SigStatus        string    `json:"sig_status"`
	Permissions      []string  `json:"permissions"`
	Manifest         *Manifest `json:"manifest,omitempty"`
	Readme           string    `json:"readme,omitempty"`
	Revoked          bool      `json:"revoked,omitempty"`
	RevokedReason    string    `json:"revoked_reason,omitempty"`
	AlreadyInstalled bool      `json:"already_installed"`
	UpgradeFrom      string    `json:"upgrade_from,omitempty"`
	IsLocal          bool      `json:"is_local,omitempty"`
	LocalPath        string    `json:"local_path,omitempty"`
	Force            bool      `json:"force,omitempty"`

	extractedDir string
	tempRoot     string
}

// Cleanup 清理计划阶段产生的临时文件（幂等）。
func (p *InstallPlan) Cleanup() {
	if p == nil {
		return
	}
	if p.tempRoot != "" {
		_ = os.RemoveAll(p.tempRoot)
		p.tempRoot = ""
	}
	p.extractedDir = ""
}

func (m *Manager) newTempDir() (string, error) {
	root := TempRoot(m.dataDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, "op-*")
	if err != nil {
		return "", err
	}
	return dir, nil
}

// PlanInstall 解析并校验安装目标（不下载远程归档、不写任何持久状态）。
// 生产模式：仅支持官方索引中 tier=official 且官方签名校验通过的插件，禁止本地包安装。
func (m *Manager) PlanInstall(req InstallRequest) (*InstallPlan, error) {
	if strings.TrimSpace(req.LocalPath) != "" {
		if !m.allowTestSource {
			return nil, fmt.Errorf("插件仅支持从官方插件市场下载安装，不支持本地包")
		}
		return m.planLocalInstall(req)
	}
	if !IsValidName(req.Name) {
		return nil, fmt.Errorf("插件名非法：%q", req.Name)
	}
	idx, _, err := m.LoadIndex(context.Background(), false)
	if err != nil && idx == nil {
		return nil, fmt.Errorf("插件索引不可用，请先刷新索引：%v", err)
	}
	ip := idx.Find(req.Name)
	if ip == nil {
		return nil, fmt.Errorf("插件市场中没有名为 %q 的插件", req.Name)
	}
	if !m.allowTestSource && ip.Tier != TierOfficial {
		return nil, fmt.Errorf("仅支持安装官方签名插件：%s 的来源等级为 %s，已拒绝安装", req.Name, TierText(ip.Tier))
	}
	var v *IndexVersion
	if req.Version != "" {
		v = ip.Version(strings.TrimSpace(req.Version))
		if v == nil {
			return nil, fmt.Errorf("插件 %s 不存在版本 %s", req.Name, req.Version)
		}
	} else {
		v, err = ip.BestVersion(m.goos, m.goarch, m.toolkitVersion, false)
		if err != nil {
			return nil, fmt.Errorf("无法安装 %s：%v", req.Name, err)
		}
	}
	if v.Revoked {
		if !req.Force {
			reason := v.RevokedReason
			if reason == "" {
				reason = "未说明原因"
			}
			return nil, fmt.Errorf("%s@%s 已被撤销：%s（如确认安装请加 --force）", req.Name, v.Version, reason)
		}
	}
	minV := v.MinToolkitVersion
	if minV == "" && ip.Manifest != nil {
		minV = ip.Manifest.MinToolkitVersion
	}
	if !ToolkitVersionSatisfies(minV, m.toolkitVersion) {
		return nil, fmt.Errorf("插件 %s@%s 需要主程序 ≥ %s，当前版本 %s", req.Name, v.Version, minV, m.toolkitVersion)
	}
	if !v.SupportsPlatform(m.goos, m.goarch) {
		return nil, fmt.Errorf("插件 %s@%s 不支持当前平台 %s", req.Name, v.Version, m.Platform())
	}
	sigStatus, err := m.verifyIndexSignature(ip.Tier, v)
	if err != nil {
		return nil, err
	}
	perms := append([]string{}, v.Permissions...)
	if len(perms) == 0 && ip.Manifest != nil {
		perms = append(perms, ip.Manifest.Permissions...)
	}
	plan := &InstallPlan{
		Name: req.Name, Version: v.Version, Tier: ip.Tier, Source: v.Source, SHA256: v.SHA256,
		SigStatus: sigStatus, Permissions: perms, Manifest: ip.Manifest, Readme: ip.Readme,
		Revoked: v.Revoked, RevokedReason: v.RevokedReason, Force: req.Force,
		Kind: "step", Description: ip.DisplayDescription(), Author: ip.DisplayAuthor(),
	}
	if ip.Manifest != nil {
		plan.Kind = ip.Manifest.Kind
	}
	if v.Description != "" {
		plan.Description = v.Description
	}
	m.fillInstalledState(plan)
	return plan, nil
}

func (m *Manager) fillInstalledState(plan *InstallPlan) {
	if m.store == nil {
		return
	}
	if rec, _ := m.store.GetPlugin(plan.Name, plan.Version); rec != nil {
		plan.AlreadyInstalled = true
	}
	if lf, err := ReadLockFile(m.dataDir); err == nil {
		if e := lf.Find(plan.Name); e != nil && e.Version != plan.Version {
			plan.UpgradeFrom = e.Version
		}
	}
}

func (m *Manager) planLocalInstall(req InstallRequest) (*InstallPlan, error) {
	path := strings.TrimSpace(req.LocalPath)
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return nil, fmt.Errorf("本地插件包不存在或不是文件：%s", path)
	}
	sum, err := Sha256File(path)
	if err != nil {
		return nil, fmt.Errorf("计算插件包校验和失败: %v", err)
	}
	tmpRoot, err := m.newTempDir()
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %v", err)
	}
	extractDir := filepath.Join(tmpRoot, "extracted")
	if err := ExtractTarGz(path, extractDir); err != nil {
		_ = os.RemoveAll(tmpRoot)
		return nil, err
	}
	manifest, _, entrySum, err := ValidateDir(extractDir, m.goos, m.goarch)
	if err != nil {
		_ = os.RemoveAll(tmpRoot)
		return nil, err
	}
	if !ToolkitVersionSatisfies(manifest.MinToolkitVersion, m.toolkitVersion) {
		_ = os.RemoveAll(tmpRoot)
		return nil, fmt.Errorf("插件 %s@%s 需要主程序 ≥ %s，当前版本 %s", manifest.Name, manifest.Version, manifest.MinToolkitVersion, m.toolkitVersion)
	}
	plan := &InstallPlan{
		Name: manifest.Name, Version: manifest.Version, Kind: manifest.Kind, Description: manifest.Description,
		Author: manifest.Author, Tier: TierCommunity, Source: "本地包", SHA256: strings.ToLower(sum),
		SigStatus: "未签名（本地包）", Permissions: append([]string{}, manifest.Permissions...), Manifest: manifest,
		Readme: ReadReadme(extractDir), IsLocal: true, LocalPath: path, Force: req.Force,
		extractedDir: extractDir, tempRoot: tmpRoot,
	}
	_ = entrySum
	m.fillInstalledState(plan)
	return plan, nil
}

func copyFileWithHash(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	sum, err := writeAndHash(out, in)
	if err != nil {
		return "", err
	}
	return sum, out.Sync()
}

func writeAndHash(dst io.Writer, src io.Reader) (string, error) {
	return sha256Stream(dst, src)
}

func sha256Stream(dst io.Writer, src io.Reader) (string, error) {
	buf := make([]byte, 64*1024)
	var total int64
	h := newSha256()
	for {
		n, err := src.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > MaxTotalSize {
				return "", fmt.Errorf("下载内容超过 %d MB 上限", MaxTotalSize>>20)
			}
			_, _ = h.Write(buf[:n])
			if dst != nil {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return "", werr
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// downloadSource 下载（或复制本地文件）到 dest，返回 sha256。
func (m *Manager) downloadSource(ctx context.Context, source, dest string) (string, error) {
	src := strings.TrimSpace(source)
	if !isHTTPRegistry(src) {
		path := strings.TrimPrefix(src, "file://")
		return copyFileWithHash(path, dest)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	defer out.Close()
	sum, err := sha256Stream(out, resp.Body)
	if err != nil {
		return "", err
	}
	return sum, out.Sync()
}

// ExecuteInstall 执行安装计划：下载→sha256 校验→安全解压→清单校验→落盘→写 plugins 表与 plugins.lock.yaml。
func (m *Manager) ExecuteInstall(ctx context.Context, plan *InstallPlan) (*model.PluginRecord, error) {
	if plan == nil {
		return nil, fmt.Errorf("安装计划为空")
	}
	defer plan.Cleanup()
	if plan.AlreadyInstalled && !plan.Force {
		return nil, fmt.Errorf("%w：%s@%s（使用 --force 覆盖重装）", ErrAlreadyInstalled, plan.Name, plan.Version)
	}
	if m.store == nil {
		return nil, fmt.Errorf("插件存储不可用")
	}
	srcDir := plan.extractedDir
	archivePath := ""
	if !plan.IsLocal {
		tmpRoot, err := m.newTempDir()
		if err != nil {
			return nil, fmt.Errorf("创建临时目录失败: %v", err)
		}
		plan.tempRoot = tmpRoot
		archivePath = filepath.Join(tmpRoot, "pkg.tar.gz")
		got, err := m.downloadSource(ctx, plan.Source, archivePath)
		if err != nil {
			return nil, fmt.Errorf("下载插件包失败: %v", err)
		}
		if !strings.EqualFold(got, plan.SHA256) {
			return nil, fmt.Errorf("sha256 校验失败：期望 %s，实际 %s", plan.SHA256, got)
		}
		extractDir := filepath.Join(tmpRoot, "extracted")
		if err := ExtractTarGz(archivePath, extractDir); err != nil {
			return nil, err
		}
		srcDir = extractDir
	}
	manifest, entryRel, entrySum, err := ValidateDir(srcDir, m.goos, m.goarch)
	if err != nil {
		return nil, err
	}
	if manifest.Name != plan.Name || manifest.Version != plan.Version {
		return nil, fmt.Errorf("清单与安装目标不一致：期望 %s@%s，实际 %s@%s", plan.Name, plan.Version, manifest.Name, manifest.Version)
	}
	finalDir := PluginDir(m.dataDir, plan.Name, plan.Version)
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o755); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(srcDir, finalDir); err != nil {
		return nil, fmt.Errorf("安装插件文件失败: %v", err)
	}
	// 目标目录里的入口校验和（以落盘后的文件为准）
	if sum, err := Sha256File(filepath.Join(finalDir, filepath.FromSlash(entryRel))); err == nil {
		entrySum = sum
	}
	manifestJSON, _ := json.Marshal(manifest)
	lastUsed := ""
	if old, _ := m.store.GetPlugin(plan.Name, plan.Version); old != nil {
		lastUsed = old.LastUsedAt
	}
	rec := &model.PluginRecord{
		Name: plan.Name, Version: plan.Version, Kind: manifest.Kind, Description: manifest.Description,
		Source: plan.Source, SHA256: plan.SHA256, Tier: plan.Tier, ManifestJSON: string(manifestJSON),
		Enabled: true, InstalledAt: m.nowText(), LastUsedAt: lastUsed,
	}
	if plan.IsLocal {
		rec.Source = "local"
	}
	if err := m.store.UpsertPlugin(rec); err != nil {
		_ = os.RemoveAll(finalDir)
		return nil, err
	}
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return nil, err
	}
	lf.Upsert(LockEntry{
		Name: plan.Name, Version: plan.Version, SHA256: plan.SHA256, EntrypointSHA256: entrySum,
		Source: rec.Source, InstalledAt: rec.InstalledAt,
	})
	if err := WriteLockFile(m.dataDir, lf); err != nil {
		return nil, err
	}
	m.pruneOldVersions(plan.Name, plan.Version)
	_ = archivePath
	return rec, nil
}

// pruneOldVersions 仅保留当前激活版本与最近一个旧版本（回滚用），更老的版本目录与记录一并删除。
func (m *Manager) pruneOldVersions(name, activeVersion string) {
	recs, err := m.store.ListPlugins()
	if err != nil {
		return
	}
	var others []model.PluginRecord
	for _, r := range recs {
		if r.Name == name && r.Version != activeVersion {
			others = append(others, r)
		}
	}
	sort.SliceStable(others, func(i, j int) bool { return others[i].InstalledAt > others[j].InstalledAt })
	for i := 1; i < len(others); i++ {
		_ = os.RemoveAll(PluginDir(m.dataDir, name, others[i].Version))
		_ = m.store.DeletePlugin(name, others[i].Version)
	}
}

// Install 计划+执行一步完成（CLI/后端使用）。
func (m *Manager) Install(ctx context.Context, req InstallRequest) (*model.PluginRecord, error) {
	plan, err := m.PlanInstall(req)
	if err != nil {
		return nil, err
	}
	if plan.AlreadyInstalled && !req.Force {
		plan.Cleanup()
		return nil, fmt.Errorf("%w：%s@%s（使用 --force 覆盖重装）", ErrAlreadyInstalled, plan.Name, plan.Version)
	}
	return m.ExecuteInstall(ctx, plan)
}

// Upgrade 将插件升级到当前平台/主程序兼容的最新版本；已是最新返回 ErrNoUpgrade。
func (m *Manager) Upgrade(ctx context.Context, name string) (*model.PluginRecord, error) {
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return nil, err
	}
	cur := lf.Find(name)
	if cur == nil {
		return nil, fmt.Errorf("%w：%s", ErrNotInstalled, name)
	}
	idx, _, err := m.LoadIndex(ctx, true)
	if err != nil {
		if idx == nil {
			return nil, err
		}
		_ = err // 有缓存时继续用缓存
	}
	ip := idx.Find(name)
	if ip == nil {
		return nil, fmt.Errorf("插件市场中没有名为 %q 的插件", name)
	}
	best, err := ip.BestVersion(m.goos, m.goarch, m.toolkitVersion, false)
	if err != nil {
		return nil, err
	}
	if CompareSemVer(best.Version, cur.Version) <= 0 {
		return nil, ErrNoUpgrade
	}
	plan, err := m.PlanInstall(InstallRequest{Name: name, Version: best.Version, Force: true})
	if err != nil {
		return nil, err
	}
	return m.ExecuteInstall(ctx, plan)
}

// Rollback 回滚到最近安装的另一个版本，返回回滚后的版本。
func (m *Manager) Rollback(name string) (string, error) {
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return "", err
	}
	cur := lf.Find(name)
	if cur == nil {
		return "", fmt.Errorf("%w：%s", ErrNotInstalled, name)
	}
	recs, err := m.store.ListPlugins()
	if err != nil {
		return "", err
	}
	var target *model.PluginRecord
	for i := range recs {
		r := &recs[i]
		if r.Name == name && r.Version != cur.Version {
			if target == nil || r.InstalledAt > target.InstalledAt {
				target = r
			}
		}
	}
	if target == nil {
		return "", fmt.Errorf("插件 %s 没有可回滚的旧版本", name)
	}
	dir := PluginDir(m.dataDir, name, target.Version)
	mf, entryRel, entrySum, err := ValidateDir(dir, m.goos, m.goarch)
	if err != nil {
		return "", fmt.Errorf("旧版本 %s 文件不完整，无法回滚：%v", target.Version, err)
	}
	_ = mf
	_ = entryRel
	cur.Version = target.Version
	cur.SHA256 = target.SHA256
	cur.EntrypointSHA256 = entrySum
	cur.Source = target.Source
	cur.InstalledAt = target.InstalledAt
	lf.Upsert(*cur)
	if err := WriteLockFile(m.dataDir, lf); err != nil {
		return "", err
	}
	_ = m.store.SetPluginEnabled(name, target.Version, true)
	return target.Version, nil
}

// FindReferences 扫描全部部署配置的插件步骤，返回引用描述列表。
func (m *Manager) FindReferences(name string) ([]string, error) {
	if m.store == nil {
		return nil, nil
	}
	cfgs, err := m.store.ListConfigs()
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, cfg := range cfgs {
		steps := ParseStepsJSON(cfg.PluginSteps)
		for i, st := range steps {
			if st.Plugin == name {
				refs = append(refs, fmt.Sprintf("配置「%s」· 插件步骤 #%d", cfg.Name, i+1))
			}
		}
	}
	return refs, nil
}

// Remove 卸载插件（删除全部版本目录、数据库记录与锁条目）。存在配置引用且 !force 时返回 *RefError。
func (m *Manager) Remove(name string, force bool) error {
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return err
	}
	if m.store == nil {
		return fmt.Errorf("插件存储不可用")
	}
	recs, err := m.store.ListPlugins()
	if err != nil {
		return err
	}
	installed := lf.Find(name) != nil
	for _, r := range recs {
		if r.Name == name {
			installed = true
		}
	}
	if !installed {
		return fmt.Errorf("%w：%s", ErrNotInstalled, name)
	}
	if !force {
		refs, err := m.FindReferences(name)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return &RefError{Name: name, Refs: refs}
		}
	}
	if err := os.RemoveAll(filepath.Join(PluginsRoot(m.dataDir), name)); err != nil {
		return fmt.Errorf("删除插件目录失败: %v", err)
	}
	if err := m.store.DeletePluginByName(name); err != nil {
		return err
	}
	if lf.Remove(name) {
		if err := WriteLockFile(m.dataDir, lf); err != nil {
			return err
		}
	}
	return nil
}

// SetEnabled 启用/禁用插件的当前激活版本，返回该版本号。
func (m *Manager) SetEnabled(name string, enabled bool) (string, error) {
	ver, err := m.ActiveVersion(name)
	if err != nil {
		return "", err
	}
	if m.store == nil {
		return "", fmt.Errorf("插件存储不可用")
	}
	if err := m.store.SetPluginEnabled(name, ver, enabled); err != nil {
		return "", err
	}
	return ver, nil
}

// ActiveVersion 插件当前激活版本（读 plugins.lock.yaml）。
func (m *Manager) ActiveVersion(name string) (string, error) {
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return "", err
	}
	e := lf.Find(name)
	if e == nil {
		return "", fmt.Errorf("%w：%s", ErrNotInstalled, name)
	}
	return e.Version, nil
}

// InstalledPlugin 已安装插件的聚合视图（GUI/CLI list 使用）。
type InstalledPlugin struct {
	Record        model.PluginRecord
	Manifest      *Manifest
	Active        bool
	Enabled       bool
	Versions      []string
	UpgradeTo     string
	Revoked       bool
	RevokedReason string
	Dir           string
}

// Installed 聚合返回全部已安装插件（每个插件一行，Record 为激活版本或最新版本）。
func (m *Manager) Installed() ([]InstalledPlugin, error) {
	if m.store == nil {
		return nil, nil
	}
	recs, err := m.store.ListPlugins()
	if err != nil {
		return nil, err
	}
	lf, _ := ReadLockFile(m.dataDir)
	idx, _ := m.CachedIndex()
	byName := map[string][]model.PluginRecord{}
	var order []string
	for _, r := range recs {
		if _, ok := byName[r.Name]; !ok {
			order = append(order, r.Name)
		}
		byName[r.Name] = append(byName[r.Name], r)
	}
	sort.Strings(order)
	out := make([]InstalledPlugin, 0, len(order))
	for _, name := range order {
		list := byName[name]
		activeVer := ""
		if e := lf.Find(name); e != nil {
			activeVer = e.Version
		}
		var rec *model.PluginRecord
		versions := make([]string, 0, len(list))
		for i := range list {
			versions = append(versions, list[i].Version)
			if list[i].Version == activeVer {
				rec = &list[i]
			}
		}
		if rec == nil {
			// 无锁条目：取最新安装的版本
			for i := range list {
				if rec == nil || list[i].InstalledAt > rec.InstalledAt {
					rec = &list[i]
				}
			}
		}
		ip := InstalledPlugin{Record: *rec, Active: activeVer == rec.Version, Enabled: rec.Enabled,
			Versions: SortVersionsDesc(versions), Dir: PluginDir(m.dataDir, name, rec.Version)}
		if mf, err := ParseManifest([]byte(rec.ManifestJSON)); err == nil {
			ip.Manifest = mf
		}
		if idx != nil {
			if ipx := idx.Find(name); ipx != nil {
				if v := ipx.Version(rec.Version); v != nil && v.Revoked {
					ip.Revoked = true
					ip.RevokedReason = v.RevokedReason
				}
				if best, err := ipx.BestVersion(m.goos, m.goarch, m.toolkitVersion, false); err == nil && CompareSemVer(best.Version, rec.Version) > 0 {
					ip.UpgradeTo = best.Version
				}
			}
		}
		out = append(out, ip)
	}
	return out, nil
}

// IndexUpgradeFor 返回已安装版本在索引中可升级到的版本（无则空）。
func (m *Manager) IndexUpgradeFor(idx *Index, name, installedVersion string) string {
	if idx == nil || installedVersion == "" {
		return ""
	}
	ip := idx.Find(name)
	if ip == nil {
		return ""
	}
	best, err := ip.BestVersion(m.goos, m.goarch, m.toolkitVersion, false)
	if err != nil {
		return ""
	}
	if CompareSemVer(best.Version, installedVersion) > 0 {
		return best.Version
	}
	return ""
}

// ---------- 运行时解析 ----------

// Resolved 用于执行的已解析插件。
type Resolved struct {
	Name          string
	Version       string
	Kind          string
	Dir           string
	Entrypoint    string // 相对插件目录的入口路径
	Manifest      *Manifest
	Revoked       bool
	RevokedReason string
}

// ResolveForRun 校验锁文件、启用状态、入口文件完整性（entrypoint sha256 复核）与撤销状态。
func (m *Manager) ResolveForRun(name, version string) (*Resolved, error) {
	name = strings.TrimSpace(name)
	if !IsValidName(name) {
		return nil, fmt.Errorf("插件名非法：%q", name)
	}
	lf, err := ReadLockFile(m.dataDir)
	if err != nil {
		return nil, err
	}
	entry := lf.Find(name)
	if entry == nil {
		return nil, fmt.Errorf("%w：%s，请先在插件页或执行 dtk plugin install 安装", ErrNotInstalled, name)
	}
	if strings.TrimSpace(version) != "" && strings.TrimSpace(version) != entry.Version {
		return nil, fmt.Errorf("插件 %s 版本不匹配：配置为 %s，已安装 %s", name, strings.TrimSpace(version), entry.Version)
	}
	if m.store == nil {
		return nil, fmt.Errorf("插件存储不可用")
	}
	rec, err := m.store.GetPlugin(name, entry.Version)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("插件 %s@%s 记录缺失，请重新安装", name, entry.Version)
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("插件 %s@%s 已禁用，请先在插件页启用", name, entry.Version)
	}
	dir := PluginDir(m.dataDir, name, entry.Version)
	mf, err := LoadManifestFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		return nil, fmt.Errorf("插件 %s@%s 文件不完整：%v", name, entry.Version, err)
	}
	if mf.Name != name || mf.Version != entry.Version {
		return nil, fmt.Errorf("插件 %s@%s 清单与锁文件不一致，请重新安装", name, entry.Version)
	}
	if rt := mf.RuntimeValue(); rt != RuntimeStdio {
		return nil, fmt.Errorf("插件 %s@%s 的运行时 %s 不受支持（仅支持 stdio-jsonrpc）", name, entry.Version, rt)
	}
	if !ToolkitVersionSatisfies(mf.MinToolkitVersion, m.toolkitVersion) {
		return nil, fmt.Errorf("插件 %s@%s 需要主程序 ≥ %s，当前版本 %s", name, entry.Version, mf.MinToolkitVersion, m.toolkitVersion)
	}
	entryRel := mf.EntrypointFor(m.goos, m.goarch)
	if entryRel == "" {
		return nil, fmt.Errorf("插件 %s@%s 不支持当前平台 %s", name, entry.Version, m.Platform())
	}
	full, err := SafeJoin(dir, entryRel)
	if err != nil {
		return nil, fmt.Errorf("插件入口路径非法：%v", err)
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("插件 %s@%s 入口文件缺失：%s", name, entry.Version, entryRel)
	}
	if entry.EntrypointSHA256 != "" {
		sum, err := Sha256File(full)
		if err != nil {
			return nil, fmt.Errorf("校验插件入口文件失败：%v", err)
		}
		if !strings.EqualFold(sum, entry.EntrypointSHA256) {
			return nil, fmt.Errorf("插件 %s@%s 入口文件校验失败（文件被修改），请重新安装", name, entry.Version)
		}
	}
	res := &Resolved{Name: name, Version: entry.Version, Kind: mf.Kind, Dir: dir, Entrypoint: entryRel, Manifest: mf}
	// 撤销检查：本地索引缓存命中则按配置警告或阻断
	if idx, _ := m.CachedIndex(); idx != nil {
		if ip := idx.Find(name); ip != nil {
			if v := ip.Version(entry.Version); v != nil && v.Revoked {
				res.Revoked = true
				res.RevokedReason = v.RevokedReason
				block := false
				if m.store != nil {
					if sv, err := m.store.GetSetting("plugin_block_revoked"); err == nil {
						sv = strings.ToLower(strings.TrimSpace(sv))
						block = sv == "1" || sv == "true" || sv == "yes"
					}
				}
				if block {
					reason := res.RevokedReason
					if reason == "" {
						reason = "未说明原因"
					}
					return nil, fmt.Errorf("插件 %s@%s 已被撤销：%s（已按设置阻止执行）", name, entry.Version, reason)
				}
			}
		}
	}
	return res, nil
}

// ParseStepsJSON 解析部署配置的插件步骤 JSON（空/非法返回 nil）。
func ParseStepsJSON(s string) []model.PluginStep {
	s = strings.TrimSpace(s)
	if s == "" || s == "[]" {
		return nil
	}
	var steps []model.PluginStep
	if json.Unmarshal([]byte(s), &steps) != nil {
		return nil
	}
	return steps
}

// ValidateStep 校验插件步骤可用性与参数（保存配置前调用），返回填充默认值后的参数。
func (m *Manager) ValidateStep(step model.PluginStep) (map[string]any, error) {
	res, err := m.ResolveForRun(step.Plugin, step.Version)
	if err != nil {
		return nil, err
	}
	inputs, err := ValidateInputs(res.Manifest.Inputs, step.With)
	if err != nil {
		return nil, fmt.Errorf("插件 %s@%s 参数错误：%v", res.Name, res.Version, err)
	}
	return inputs, nil
}
