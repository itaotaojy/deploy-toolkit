package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deploy-toolkit-go/internal/appinit"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/updater"
)

// cmdPlugin 实现 dtk plugin 子命令族。
func cmdPlugin(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：dtk plugin <init|dev|pack|publish|update-index|search|info|install|list|upgrade|remove|enable|disable|rollback> [选项]")
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "init":
		return cmdPluginInit(rest, stdout, stderr)
	case "dev":
		return cmdPluginDev(rest, stdout, stderr)
	case "pack":
		return cmdPluginPack(rest, stdout, stderr)
	case "publish":
		return cmdPluginPublish(rest, stdout, stderr)
	case "update-index":
		return cmdPluginUpdateIndex(rest, stdout, stderr)
	case "search":
		return cmdPluginSearch(rest, stdout, stderr)
	case "info":
		return cmdPluginInfo(rest, stdout, stderr)
	case "install":
		return cmdPluginInstall(rest, stdout, stderr)
	case "list":
		return cmdPluginList(rest, stdout, stderr)
	case "upgrade":
		return cmdPluginUpgrade(rest, stdout, stderr)
	case "remove":
		return cmdPluginRemove(rest, stdout, stderr)
	case "enable":
		return cmdPluginSetEnabled(rest, true, stdout, stderr)
	case "disable":
		return cmdPluginSetEnabled(rest, false, stdout, stderr)
	case "rollback":
		return cmdPluginRollback(rest, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, `用法：dtk plugin <子命令> [选项]

  init <name> [--dir D]          生成插件骨架（plugin.yaml / main.go / README.md / .gitignore）
  dev [--dir D]                  读取清单并以当前平台入口直连调试（stdio）
  pack [--dir D] [--out F]       打包 tar.gz 并输出 sha256
  publish [--dir D] [--index F]  更新本地索引仓库的 index.json
  update-index            强制刷新官方插件索引缓存
  search [query] [--json]
  info <name> [--json]
  install <name[@version]> [--force]
  list [--json]
  upgrade [name]
  remove <name> [--force]
  enable <name> | disable <name>
  rollback <name>

说明：插件仅支持从官方索引下载，且仅允许官方签名插件；不提供本地包安装或自定义索引源。
通用选项：--data-dir D 指定数据目录（默认桌面数据目录 ~/.deploy-toolkit-rs）`)
		return 0
	default:
		fmt.Fprintf(stderr, "未知 plugin 子命令：%s\n", sub)
		return 2
	}
}

func pluginFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dtk plugin "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// normalizePluginArgs 重排参数，使 --flag 可出现在位置参数之后（Go flag 默认在首个位置参数处停止解析）。
// boolFlags 列出不带值的布尔选项（force/json/refresh），其余 -x/--x 选项按“后跟一个值”处理。
func normalizePluginArgs(args []string, boolFlags ...string) []string {
	isBool := map[string]bool{}
	for _, b := range boolFlags {
		isBool["-"+b] = true
		isBool["--"+b] = true
	}
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" && a != "--" {
			if strings.Contains(a, "=") || isBool[a] {
				flags = append(flags, a)
				continue
			}
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, a, args[i+1])
				i++
				continue
			}
			flags = append(flags, a)
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}
func defaultPluginDataDir() string { return appinit.DesktopDataDir() }

// openPluginManager 打开数据目录对应的存储与插件管理器（固定官方索引，不读取自定义索引设置）。
func openPluginManager(dataDir string) (*plugin.Manager, *store.Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = defaultPluginDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("创建数据目录失败: %v", err)
	}
	st, err := store.New(filepath.Join(dataDir, "deploy-toolkit-rs.db"))
	if err != nil {
		return nil, nil, err
	}
	m := plugin.NewManager(plugin.Options{DataDir: dataDir, ToolkitVersion: updater.Version, OfficialKeys: plugin.DefaultOfficialKeys()})
	m.SetStore(st)
	return m, st, nil
}

// ---------- 开发命令 ----------

const initManifestTmpl = `apiVersion: dtk.plugin/v1
kind: step
name: %s
version: 0.1.0
description: 示例插件 %s（请修改描述）
author: your-name
entrypoint:
  %s: %s
runtime: stdio-jsonrpc
inputs:
  type: object
  properties:
    message:
      type: string
      description: 要输出的消息
      default: hello
  required: []
outputs:
  - message
permissions: []
protocolVersion: 1
`

const initMainTmpl = `// 示例插件入口：实现 dtk.plugin/v1 的 stdio NDJSON JSON-RPC 协议。
// 构建：go build -o bin/plugin .（Windows 下为 bin/plugin.exe 并在 plugin.yaml 中声明 windows-<arch>）
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

func write(v any) {
	b, _ := json.Marshal(v)
	os.Stdout.Write(append(b, '\n'))
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     any                    ` + "`json:\"id\"`" + `
			Method string                 ` + "`json:\"method\"`" + `
			Params map[string]any         ` + "`json:\"params\"`" + `
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			msg := "hello"
			if in, ok := req.Params["inputs"].(map[string]any); ok {
				if m, ok := in["message"].(string); ok && m != "" {
					msg = m
				}
			}
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1, "capabilities": map[string]any{}}})
			// 保存消息用于 run 阶段
			os.Setenv("PLUGIN_MSG", msg)
		case "run":
			msg := os.Getenv("PLUGIN_MSG")
			write(map[string]any{"jsonrpc": "2.0", "method": "log", "params": map[string]any{"level": "info", "text": "hello from plugin: " + msg}})
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"exitCode": 0, "outputs": map[string]any{"message": msg}}})
			return
		case "cancel":
			os.Exit(130)
		}
	}
	fmt.Fprintln(os.Stderr, "stdin closed")
}
`

const initReadmeTmpl = "# %s\n\nDeploy Toolkit 插件（dtk.plugin/v1）。\n\n## 开发\n\n```\ndtk plugin init %s\ndtk plugin dev --dir .\ndtk plugin pack --dir .\n```\n"

func cmdPluginInit(args []string, stdout, stderr io.Writer) int {
	// 手动解析：允许 `init <name> --dir D` 与 `init --dir D <name>` 两种顺序
	dir := ""
	name := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dir" || a == "-dir":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "选项 --dir 缺少参数值")
				return 2
			}
			dir = args[i+1]
			i++
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "-dir="):
			dir = strings.TrimPrefix(a, "-dir=")
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, "用法：dtk plugin init <name> [--dir D]")
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "未知选项：%s\n", a)
			return 2
		default:
			if name != "" {
				fmt.Fprintln(stderr, "用法：dtk plugin init <name> [--dir D]")
				return 2
			}
			name = a
		}
	}
	if name == "" {
		fmt.Fprintln(stderr, "用法：dtk plugin init <name> [--dir D]")
		return 2
	}
	if !plugin.IsValidName(name) {
		fmt.Fprintf(stderr, "插件名非法：%q（需小写字母开头，2–39 位小写字母/数字/连字符）\n", name)
		return 2
	}
	if plugin.IsReservedName(name) {
		fmt.Fprintf(stderr, "插件名 %q 与内置步骤冲突（保留字）\n", name)
		return 2
	}
	target := dir
	if target == "" {
		target = name
	}
	if _, err := os.Stat(filepath.Join(target, plugin.ManifestFileName)); err == nil {
		fmt.Fprintf(stderr, "目标目录已存在 %s：%s\n", plugin.ManifestFileName, target)
		return 1
	}
	if err := os.MkdirAll(filepath.Join(target, "bin"), 0o755); err != nil {
		fmt.Fprintln(stderr, "创建目录失败:", err)
		return 1
	}
	plat := plugin.PlatformKey(runtime.GOOS, runtime.GOARCH)
	entryBin := "bin/plugin"
	if runtime.GOOS == "windows" {
		entryBin = "bin/plugin.exe"
	}
	files := map[string]string{
		plugin.ManifestFileName: fmt.Sprintf(initManifestTmpl, name, name, plat, entryBin),
		"main.go":               initMainTmpl,
		"README.md":             fmt.Sprintf(initReadmeTmpl, name, name),
		".gitignore":            "bin/\ndist/\n",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(target, rel), []byte(content), 0o644); err != nil {
			fmt.Fprintln(stderr, "写入文件失败:", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "已创建插件骨架：%s\n", target)
	fmt.Fprintf(stdout, "下一步：cd %s && go build -o %s . 然后 dtk plugin pack --dir .\n", target, entryBin)
	return 0
}

func cmdPluginDev(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("dev", stderr)
	dir := fs.String("dir", ".", "插件目录")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	abs, _ := filepath.Abs(*dir)
	m, err := plugin.LoadManifestFile(filepath.Join(abs, plugin.ManifestFileName))
	if err != nil {
		fmt.Fprintln(stderr, "插件清单校验失败:", err)
		return 1
	}
	entry := m.EntrypointFor(runtime.GOOS, runtime.GOARCH)
	entry = plugin.NormalizeRel(entry)
	full := filepath.Join(abs, filepath.FromSlash(entry))
	if _, err := os.Stat(full); err != nil {
		fmt.Fprintf(stderr, "当前平台入口文件不存在：%s\n", full)
		return 1
	}
	fmt.Fprintf(stderr, "[dev] %s@%s 直连调试入口 %s（stdio NDJSON）；Ctrl+C 退出\n", m.Name, m.Version, entry)
	cmd := exec.Command(full)
	cmd.Dir = abs
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(stderr, "运行入口失败:", err)
		return 1
	}
	return 0
}

func cmdPluginPack(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("pack", stderr)
	dir := fs.String("dir", ".", "插件目录")
	out := fs.String("out", "", "输出归档路径（默认 dist/<name>-<version>.tar.gz）")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	abs, _ := filepath.Abs(*dir)
	m, err := plugin.LoadManifestFile(filepath.Join(abs, plugin.ManifestFileName))
	if err != nil {
		fmt.Fprintln(stderr, "插件清单校验失败:", err)
		return 1
	}
	outPath := *out
	if outPath == "" {
		outPath = filepath.Join(abs, "dist", fmt.Sprintf("%s-%s.tar.gz", m.Name, m.Version))
	} else if !filepath.IsAbs(outPath) {
		outPath = filepath.Join(abs, outPath)
	}
	sum, err := plugin.Pack(abs, outPath)
	if err != nil {
		fmt.Fprintln(stderr, "打包失败:", err)
		return 1
	}
	st, _ := os.Stat(outPath)
	var size int64
	if st != nil {
		size = st.Size()
	}
	fmt.Fprintf(stdout, "已打包：%s（%d 字节）\nsha256：%s\n", outPath, size, sum)
	return 0
}

type publishIndex struct {
	Version     int              `json:"version"`
	GeneratedAt string           `json:"generatedAt,omitempty"`
	Plugins     []map[string]any `json:"plugins"`
}

func cmdPluginPublish(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("publish", stderr)
	dir := fs.String("dir", ".", "插件目录")
	indexPath := fs.String("index", "index.json", "索引仓库 index.json 路径")
	baseURL := fs.String("base-url", "", "归档下载地址前缀（默认使用本地文件路径）")
	tier := fs.String("tier", plugin.TierCommunity, "tier：official / verified / community")
	signKeyPath := fs.String("sign-key", "", "ed25519 签名私钥文件（hex/base64 种子；也可用环境变量 DTK_PLUGIN_OFFICIAL_PRIVKEY）")
	sigKeyID := fs.String("sig-key-id", "official", "签名 keyId（需与客户端官方公钥 keyId 对应）")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	abs, _ := filepath.Abs(*dir)
	m, err := plugin.LoadManifestFile(filepath.Join(abs, plugin.ManifestFileName))
	if err != nil {
		fmt.Fprintln(stderr, "插件清单校验失败:", err)
		return 1
	}
	if !plugin.IsValidTier(*tier) {
		fmt.Fprintf(stderr, "tier 非法：%q\n", *tier)
		return 2
	}
	// 官方/已验证插件必须签名：私钥来自 --sign-key 文件或 DTK_PLUGIN_OFFICIAL_PRIVKEY（内容或文件路径）。
	keyRaw := strings.TrimSpace(os.Getenv("DTK_PLUGIN_OFFICIAL_PRIVKEY"))
	if p := strings.TrimSpace(*signKeyPath); p != "" {
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			fmt.Fprintln(stderr, "读取签名私钥失败:", rerr)
			return 1
		}
		keyRaw = string(b)
	} else if keyRaw != "" {
		if st, serr := os.Stat(keyRaw); serr == nil && !st.IsDir() {
			if b, rerr := os.ReadFile(keyRaw); rerr == nil {
				keyRaw = string(b)
			}
		}
	}
	var signer ed25519.PrivateKey
	if keyRaw != "" {
		signer, err = plugin.ParseOfficialPrivateKey(keyRaw)
		if err != nil {
			fmt.Fprintln(stderr, "解析签名私钥失败:", err)
			return 1
		}
	} else if *tier == plugin.TierOfficial || *tier == plugin.TierVerified {
		fmt.Fprintf(stderr, "发布 %s 级插件必须签名：请使用 --sign-key <私钥文件> 或设置 DTK_PLUGIN_OFFICIAL_PRIVKEY\n", *tier)
		return 1
	}
	if signer != nil {
		// 发布时自检：签名可用默认官方公钥验证，防止把不匹配的私钥写进索引。
		if *tier == plugin.TierOfficial {
			wantID := strings.TrimSpace(*sigKeyID)
			if wantID == "" {
				wantID = "official"
			}
			pub, ok := plugin.DefaultOfficialKeys()[wantID]
			if !ok || plugin.PublicKeyHex(signer) != plugin.BuiltinOfficialPublicKeyHex() && !bytesEqual(pub, signer.Public().(ed25519.PublicKey)) {
				fmt.Fprintf(stderr, "签名私钥与客户端官方公钥（keyId=%s，%s…）不匹配，请核对 --sign-key 与 --sig-key-id\n", wantID, plugin.BuiltinOfficialPublicKeyHex()[:16])
				return 1
			}
		}
	}
	outPath := filepath.Join(abs, "dist", fmt.Sprintf("%s-%s.tar.gz", m.Name, m.Version))
	sum, err := plugin.Pack(abs, outPath)
	if err != nil {
		fmt.Fprintln(stderr, "打包失败:", err)
		return 1
	}
	source := outPath
	if u := strings.TrimRight(strings.TrimSpace(*baseURL), "/"); u != "" {
		source = u + "/" + m.Name + "-" + m.Version + ".tar.gz"
	}
	idxPath := *indexPath
	if !filepath.IsAbs(idxPath) {
		idxPath = filepath.Join(abs, idxPath)
	}
	var idx publishIndex
	if data, err := os.ReadFile(idxPath); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &idx); err != nil {
			fmt.Fprintln(stderr, "读取现有索引失败:", err)
			return 1
		}
	}
	idx.Version = 1
	idx.GeneratedAt = time.Now().Format("2006-01-02 15:04:05")
	plats := m.SupportedPlatforms()
	var oss, archs []string
	for _, k := range plats {
		o, a, _ := strings.Cut(k, "-")
		if !containsStr(oss, o) {
			oss = append(oss, o)
		}
		if !containsStr(archs, a) {
			archs = append(archs, a)
		}
	}
	ver := map[string]any{
		"version": m.Version, "source": source, "sha256": sum,
		"minToolkitVersion": m.MinToolkitVersion, "os": oss, "arch": archs, "permissions": m.Permissions,
		"description": m.Description,
	}
	if signer != nil {
		sig, serr := plugin.SignDigest(signer, sum)
		if serr != nil {
			fmt.Fprintln(stderr, "签名失败:", serr)
			return 1
		}
		ver["sig"] = sig
		if id := strings.TrimSpace(*sigKeyID); id != "" {
			ver["sigKeyId"] = id
		}
	}
	readme := plugin.ReadReadme(abs)
	found := false
	for i := range idx.Plugins {
		if name, _ := idx.Plugins[i]["name"].(string); name == m.Name {
			found = true
			idx.Plugins[i]["description"] = m.Description
			idx.Plugins[i]["author"] = m.Author
			idx.Plugins[i]["tier"] = *tier
			idx.Plugins[i]["latest"] = m.Version
			idx.Plugins[i]["readme"] = readme
			idx.Plugins[i]["manifest"] = m
			versions, _ := idx.Plugins[i]["versions"].([]any)
			replaced := false
			for j, item := range versions {
				if vm, ok := item.(map[string]any); ok && vm["version"] == m.Version {
					versions[j] = ver
					replaced = true
				}
			}
			if !replaced {
				versions = append(versions, ver)
			}
			idx.Plugins[i]["versions"] = versions
		}
	}
	if !found {
		idx.Plugins = append(idx.Plugins, map[string]any{
			"name": m.Name, "description": m.Description, "author": m.Author, "tier": *tier,
			"latest": m.Version, "readme": readme, "manifest": m, "versions": []any{ver},
		})
	}
	data, _ := json.MarshalIndent(idx, "", "  ")
	if err := os.MkdirAll(filepath.Dir(idxPath), 0o755); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := os.WriteFile(idxPath, data, 0o644); err != nil {
		fmt.Fprintln(stderr, "写入索引失败:", err)
		return 1
	}
	signedNote := ""
	if signer != nil {
		signedNote = fmt.Sprintf("，已签名 keyId=%s", strings.TrimSpace(*sigKeyID))
	}
	fmt.Fprintf(stdout, "已发布 %s@%s 到 %s（sha256 %s%s）\n", m.Name, m.Version, idxPath, sum, signedNote)
	return 0
}

func bytesEqual(a []byte, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsStr(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// ---------- 索引查询 ----------

func cmdPluginUpdateIndex(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("update-index", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	idx, meta, err := mgr.LoadIndex(ctx, true)
	if err != nil {
		fmt.Fprintln(stderr, "刷新索引失败:", err)
		if idx != nil {
			fmt.Fprintf(stderr, "当前显示缓存（%s），共 %d 个插件\n", meta.FetchedAt, len(idx.Plugins))
		}
		return 1
	}
	fmt.Fprintf(stdout, "索引已更新：%d 个插件（来源 %s，时间 %s）\n", len(idx.Plugins), meta.Source, meta.FetchedAt)
	return 0
}

func cmdPluginSearch(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("search", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	asJSON := fs.Bool("json", false, "JSON 输出")
	refresh := fs.Bool("refresh", false, "强制刷新索引")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	q := strings.ToLower(strings.TrimSpace(strings.Join(fs.Args(), " ")))
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	idx, _, err := mgr.LoadIndex(context.Background(), *refresh)
	if err != nil && idx == nil {
		fmt.Fprintln(stderr, "插件索引不可用:", err)
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "[warn] 索引刷新失败，显示缓存:", err)
	}
	type row struct {
		Name        string `json:"name"`
		Latest      string `json:"latest"`
		Tier        string `json:"tier"`
		Description string `json:"description"`
	}
	var rows []row
	for i := range idx.Plugins {
		p := &idx.Plugins[i]
		if p.Tier != plugin.TierOfficial {
			continue // 仅官方签名插件
		}
		if q != "" {
			hay := strings.ToLower(p.Name + " " + p.DisplayDescription() + " " + p.DisplayAuthor())
			if !strings.Contains(hay, q) {
				continue
			}
		}
		rows = append(rows, row{Name: p.Name, Latest: p.LatestStable(), Tier: p.Tier, Description: p.DisplayDescription()})
	}
	if *asJSON {
		if rows == nil {
			rows = []row{}
		}
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "没有匹配的插件")
		return 0
	}
	for _, r := range rows {
		fmt.Fprintf(stdout, "%-22s %-10s %-10s %s\n", r.Name, r.Latest, plugin.TierText(r.Tier), r.Description)
	}
	return 0
}

func cmdPluginInfo(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("info", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk plugin info <name> [--json]")
		return 2
	}
	name := fs.Arg(0)
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	idx, _, err := mgr.LoadIndex(context.Background(), false)
	if err != nil && idx == nil {
		fmt.Fprintln(stderr, "插件索引不可用:", err)
		return 1
	}
	ip := idx.Find(name)
	if ip == nil {
		fmt.Fprintf(stderr, "插件市场中没有名为 %q 的官方插件\n", name)
		return 1
	}
	if ip.Tier != plugin.TierOfficial {
		fmt.Fprintf(stderr, "仅支持官方签名插件：%s 的来源等级为 %s\n", name, plugin.TierText(ip.Tier))
		return 1
	}
	installed := ""
	if v, err := mgr.ActiveVersion(name); err == nil {
		installed = v
	}
	if *asJSON {
		data, _ := json.MarshalIndent(map[string]any{"plugin": ip, "installed": installed}, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	fmt.Fprintf(stdout, "%s（%s）\n", ip.Name, plugin.TierText(ip.Tier))
	fmt.Fprintf(stdout, "描述：%s\n", ip.DisplayDescription())
	fmt.Fprintf(stdout, "作者：%s\n", ip.DisplayAuthor())
	if installed != "" {
		fmt.Fprintf(stdout, "已安装：%s\n", installed)
	}
	fmt.Fprintln(stdout, "版本：")
	for _, v := range ip.Versions {
		mark := ""
		if v.Revoked {
			mark = " [已撤销: " + v.RevokedReason + "]"
		}
		fmt.Fprintf(stdout, "  %s  sha256=%s  source=%s%s\n", v.Version, v.SHA256, v.Source, mark)
	}
	return 0
}

// ---------- 安装/管理 ----------

func splitNameVersion(s string) (string, string) {
	if i := strings.Index(s, "@"); i > 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

func cmdPluginInstall(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("install", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	force := fs.Bool("force", false, "覆盖重装 / 安装已撤销版本")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk plugin install <name[@version]> [--force]（仅支持从官方插件市场下载）")
		return 2
	}
	req := plugin.InstallRequest{Force: *force}
	req.Name, req.Version = splitNameVersion(fs.Arg(0))
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	plan, err := mgr.PlanInstall(req)
	if err != nil {
		fmt.Fprintln(stderr, "无法安装:", err)
		return 1
	}
	if plan.AlreadyInstalled && !req.Force {
		plan.Cleanup()
		fmt.Fprintf(stderr, "%s@%s 已安装（使用 --force 覆盖重装）\n", plan.Name, plan.Version)
		return 3
	}
	if len(plan.Permissions) > 0 {
		var ps []string
		for _, p := range plan.Permissions {
			ps = append(ps, fmt.Sprintf("%s（%s）", p, plugin.PermissionText(p)))
		}
		fmt.Fprintf(stdout, "插件 %s@%s 声明权限：%s\n", plan.Name, plan.Version, strings.Join(ps, "、"))
	}
	fmt.Fprintf(stdout, "校验：sha256 %s · 签名 %s\n", plan.SHA256, plan.SigStatus)
	if plan.Revoked {
		fmt.Fprintf(stdout, "[警告] 该版本已被撤销：%s（--force 强制安装）\n", plan.RevokedReason)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rec, err := mgr.ExecuteInstall(ctx, plan)
	if err != nil {
		fmt.Fprintln(stderr, "安装失败:", err)
		return 1
	}
	fmt.Fprintf(stdout, "已安装 %s@%s（来源 %s，tier %s）\n", rec.Name, rec.Version, rec.Source, rec.Tier)
	return 0
}

func cmdPluginList(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("list", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	list, err := mgr.Installed()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		if list == nil {
			list = []plugin.InstalledPlugin{}
		}
		// 转成精简结构避免输出巨型 Manifest 指针
		type item struct {
			Name      string   `json:"name"`
			Version   string   `json:"version"`
			Kind      string   `json:"kind"`
			Tier      string   `json:"tier"`
			Enabled   bool     `json:"enabled"`
			UpgradeTo string   `json:"upgrade_to,omitempty"`
			Revoked   bool     `json:"revoked,omitempty"`
			Installed string   `json:"installed_at"`
			LastUsed  string   `json:"last_used_at"`
			Versions  []string `json:"versions"`
			Source    string   `json:"source"`
		}
		items := make([]item, 0, len(list))
		for _, p := range list {
			items = append(items, item{Name: p.Record.Name, Version: p.Record.Version, Kind: p.Record.Kind, Tier: p.Record.Tier,
				Enabled: p.Enabled, UpgradeTo: p.UpgradeTo, Revoked: p.Revoked, Installed: p.Record.InstalledAt, LastUsed: p.Record.LastUsedAt, Versions: p.Versions, Source: p.Record.Source})
		}
		data, _ := json.MarshalIndent(items, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "尚未安装任何插件")
		return 0
	}
	for _, p := range list {
		status := "已启用"
		if !p.Enabled {
			status = "已禁用"
		}
		extra := ""
		if p.UpgradeTo != "" {
			extra += "  可升级→" + p.UpgradeTo
		}
		if p.Revoked {
			extra += "  [已撤销]"
		}
		fmt.Fprintf(stdout, "%-22s %-10s %-8s %-10s %s%s\n", p.Record.Name, p.Record.Version, p.Record.Tier, status, p.Record.Source, extra)
	}
	return 0
}

func cmdPluginUpgrade(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("upgrade", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if fs.NArg() >= 1 {
		name := fs.Arg(0)
		rec, err := mgr.Upgrade(ctx, name)
		if err != nil {
			if errors.Is(err, plugin.ErrNoUpgrade) {
				fmt.Fprintf(stdout, "%s 已是最新版本\n", name)
				return 0
			}
			fmt.Fprintln(stderr, "升级失败:", err)
			return 1
		}
		fmt.Fprintf(stdout, "%s 已升级到 %s\n", rec.Name, rec.Version)
		return 0
	}
	list, err := mgr.Installed()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	upgraded := 0
	for _, p := range list {
		if p.UpgradeTo == "" {
			continue
		}
		rec, err := mgr.Upgrade(ctx, p.Record.Name)
		if err != nil {
			fmt.Fprintf(stderr, "升级 %s 失败: %v\n", p.Record.Name, err)
			continue
		}
		fmt.Fprintf(stdout, "%s 已升级：%s → %s\n", rec.Name, p.Record.Version, rec.Version)
		upgraded++
	}
	if upgraded == 0 {
		fmt.Fprintln(stdout, "所有插件已是最新版本")
	}
	return 0
}

func cmdPluginRemove(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("remove", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	force := fs.Bool("force", false, "忽略配置引用强制卸载")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk plugin remove <name> [--force]")
		return 2
	}
	name := fs.Arg(0)
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	if err := mgr.Remove(name, *force); err != nil {
		var refErr *plugin.RefError
		if errors.As(err, &refErr) {
			fmt.Fprintln(stderr, "插件仍被以下配置引用：")
			for _, r := range refErr.Refs {
				fmt.Fprintln(stderr, "  - "+r)
			}
			fmt.Fprintln(stderr, "如确认卸载请加 --force")
			return 1
		}
		fmt.Fprintln(stderr, "卸载失败:", err)
		return 1
	}
	fmt.Fprintf(stdout, "已卸载插件 %s\n", name)
	return 0
}

func cmdPluginSetEnabled(args []string, enabled bool, stdout, stderr io.Writer) int {
	name := "enable"
	if !enabled {
		name = "disable"
	}
	fs := pluginFlagSet(name, stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintf(stderr, "用法：dtk plugin %s <name>\n", name)
		return 2
	}
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ver, err := mgr.SetEnabled(fs.Arg(0), enabled)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	state := "已启用"
	if !enabled {
		state = "已禁用"
	}
	fmt.Fprintf(stdout, "插件 %s@%s %s\n", fs.Arg(0), ver, state)
	return 0
}

func cmdPluginRollback(args []string, stdout, stderr io.Writer) int {
	fs := pluginFlagSet("rollback", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "force", "json", "refresh")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk plugin rollback <name>")
		return 2
	}
	mgr, st, err := openPluginManager(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ver, err := mgr.Rollback(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, "回滚失败:", err)
		return 1
	}
	fmt.Fprintf(stdout, "插件 %s 已回滚到 %s\n", fs.Arg(0), ver)
	return 0
}
