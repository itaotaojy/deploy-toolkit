// Package updater 版本更新与问题反馈：GitHub Releases 检查 / 下载 / 解压 / 原位替换。
// 对应 Rust 版 src/updater.rs。
package updater

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"
)

// REPO GitHub 仓库（owner/repo）。
const REPO = "itaotaojy/deploy-toolkit"

// Version 由构建 ldflags 注入（-X main.Version=...）。
var Version = "0.0.0-dev"

var userAgent = "deploy-toolkit-go/" + Version

func repoHomeURL() string { return "https://github.com/" + REPO }

// ReleasesPageURL releases 页面地址。
func ReleasesPageURL() string { return repoHomeURL() + "/releases" }

func apiLatestURL() string { return "https://api.github.com/repos/" + REPO + "/releases/latest" }

// PlatformArtifact 当前构建对应的 CI 产物品名。
func PlatformArtifact() string {
	switch runtime.GOOS {
	case "windows":
		return "windows-x64"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "macos-arm64"
		}
		return "macos-x64"
	default:
		return "linux-x64"
	}
}

// PlatformAssetSuffix 当前平台安装包文件名后缀。
func PlatformAssetSuffix() string {
	ext := "zip"
	if runtime.GOOS == "linux" {
		ext = "tar.gz"
	}
	return "-" + PlatformArtifact() + "." + ext
}

// IsNewer 语义化版本比较：仅比较数字段，忽略 v 前缀；-rc 等后缀取数字前缀。
func IsNewer(latest, current string) bool {
	l := parseVer(latest)
	c := parseVer(current)
	n := len(l)
	if len(c) > n {
		n = len(c)
	}
	for i := 0; i < n; i++ {
		a, b := int64(0), int64(0)
		if i < len(l) {
			a = l[i]
		}
		if i < len(c) {
			b = c[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

func parseVer(v string) []int64 {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v = strings.TrimPrefix(v, "V")
	parts := strings.Split(v, ".")
	out := make([]int64, 0, len(parts))
	for _, seg := range parts {
		seg = strings.SplitN(seg, "-", 2)[0]
		seg = strings.SplitN(seg, "+", 2)[0]
		n, _ := strconv.ParseInt(seg, 10, 64)
		out = append(out, n)
	}
	return out
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
	Body    string `json:"body"`
	Assets  []ghAsset
}

type ghAsset struct {
	Name       string `json:"name"`
	Size       uint64
	BrowserURL string `json:"browser_download_url"`
}

// FetchLatest 检查 GitHub 最新 Release：有更新返回安装包信息，已是最新返回 nil。
func FetchLatest() (*model.UpdateRelease, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequest("GET", apiLatestURL(), nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("检查更新失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("仓库暂无已发布的版本（%s）", ReleasesPageURL())
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub API 返回 HTTP %d", resp.StatusCode)
	}
	var gh ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&gh); err != nil {
		return nil, fmt.Errorf("解析 GitHub Release 数据失败: %w", err)
	}
	if !IsNewer(gh.TagName, Version) {
		return nil, nil
	}
	suffix := PlatformAssetSuffix()
	var asset *ghAsset
	for i := range gh.Assets {
		if strings.HasSuffix(gh.Assets[i].Name, suffix) {
			asset = &gh.Assets[i]
			break
		}
	}
	if asset == nil {
		return nil, fmt.Errorf("最新版本 %s 未提供 %s 安装包", gh.TagName, PlatformArtifact())
	}
	name := gh.Name
	if strings.TrimSpace(name) == "" {
		name = gh.TagName
	}
	return &model.UpdateRelease{
		Tag:       gh.TagName,
		Name:      name,
		Notes:     gh.Body,
		AssetName: asset.Name,
		AssetURL:  asset.BrowserURL,
		AssetSize: asset.Size,
	}, nil
}

// Download 流式下载安装包到 updatesDir，按 256KB 节流回调进度（received/total 字节）。
func Download(assetURL, assetName, updatesDir string, progress func(received, total uint64)) (string, error) {
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		return "", fmt.Errorf("创建更新目录失败: %w", err)
	}
	dest := filepath.Join(updatesDir, assetName)
	client := &http.Client{Timeout: 600 * time.Second}
	resp, err := client.Get(assetURL)
	if err != nil {
		return "", fmt.Errorf("下载更新包失败: %w", err)
	}
	defer resp.Body.Close()
	var total uint64
	if resp.ContentLength > 0 {
		total = uint64(resp.ContentLength)
	}
	f, err := os.Create(dest)
	if err != nil {
		return "", fmt.Errorf("创建文件失败 %s: %w", dest, err)
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	var received uint64
	var lastReport uint64
	for {
		n, err := resp.Body.Read(buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("下载中断: %w", err)
		}
		if _, err := f.Write(buf[:n]); err != nil {
			return "", fmt.Errorf("写入更新包失败: %w", err)
		}
		received += uint64(n)
		if received-lastReport >= 256*1024 {
			lastReport = received
			if progress != nil {
				progress(received, total)
			}
		}
	}
	if progress != nil {
		progress(received, total)
	}
	if total > 0 && received != total {
		return "", fmt.Errorf("下载不完整：%d/%d 字节", received, total)
	}
	return dest, nil
}

// Extract 解压更新包到 destDir，返回新程序可执行文件路径（macOS 返回解压目录）。
func Extract(archive, destDir string) (string, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", fmt.Errorf("创建更新目录失败: %w", err)
	}
	exeName := exeName()
	_ = os.Remove(filepath.Join(destDir, exeName))

	ok := false
	if runtime.GOOS == "linux" {
		ok = runTar(archive, destDir, "-xzf")
	} else if runtime.GOOS == "darwin" {
		ok = runTar(archive, destDir, "-xf")
	} else if runTar(archive, destDir, "-xf") {
		ok = true
	} else {
		ok = runPowerShellUnzip(archive, destDir)
	}
	if !ok {
		return "", fmt.Errorf("解压更新包失败，详见日志")
	}
	if runtime.GOOS == "darwin" {
		return destDir, nil
	}
	out := filepath.Join(destDir, exeName)
	if _, err := os.Stat(out); err != nil {
		return "", fmt.Errorf("解压完成但未找到 %s", exeName)
	}
	return out, nil
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "deploy-toolkit-go.exe"
	}
	return "deploy-toolkit-go"
}

func runTar(archive, destDir, flag string) bool {
	cmd := exec.Command("tar", flag, archive, "-C", destDir)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

func runPowerShellUnzip(archive, destDir string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	script := fmt.Sprintf("Expand-Archive -LiteralPath '%s' -DestinationPath '%s' -Force", archive, destDir)
	return exec.Command("powershell", "-NoProfile", "-Command", script).Run() == nil
}

// ApplyUpdate 原位替换当前程序：改名当前 exe 为 *.old，再把新 exe 复制回原路径。
func ApplyUpdate(newExe string) error {
	cur, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取当前程序路径失败: %w", err)
	}
	return ReplaceExe(cur, newExe)
}

// ReplaceExe 把 target 改名为 *.old，再把 newExe 复制到 target（用于服务停机后由外部 helper 替换服务程序）。
func ReplaceExe(target, newExe string) error {
	if target == "" || newExe == "" {
		return fmt.Errorf("替换程序参数不完整")
	}
	old := strings.TrimSuffix(target, filepath.Ext(target)) + ".old"
	_ = os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		return fmt.Errorf("改名当前程序失败 %s: %w", target, err)
	}
	if err := copyFile(newExe, target); err != nil {
		// 回滚：尽量恢复原程序，避免服务无法启动
		_ = os.Rename(old, target)
		return fmt.Errorf("复制新版本失败 %s → %s: %w", newExe, target, err)
	}
	return nil
}

// PendingUpdate 服务模式升级：下载解压后的新程序已就绪，等待服务停止后由 helper 替换。
type PendingUpdate struct {
	NewExe    string `json:"new_exe"`              // 新版本可执行文件绝对路径
	TargetExe string `json:"target_exe,omitempty"` // 要替换的目标程序（空 = 服务当前程序）
	WrittenAt string `json:"written_at"`
}

// pendingUpdatePath 返回数据目录下 pending-update.json 路径。
func pendingUpdatePath(dataDir string) string {
	return filepath.Join(dataDir, "updates", "pending-update.json")
}

// WritePendingUpdate 写入待替换升级信息（dataDir/updates/pending-update.json），目标默认为当前程序。
func WritePendingUpdate(dataDir, newExe string) error {
	target := ""
	if cur, err := os.Executable(); err == nil {
		target = cur
	}
	return WritePendingUpdateFor(dataDir, newExe, target)
}

// WritePendingUpdateFor 写入待替换升级信息并显式指定要替换的目标程序（服务模式下为服务 exe）。
func WritePendingUpdateFor(dataDir, newExe, targetExe string) error {
	dir := filepath.Join(dataDir, "updates")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := PendingUpdate{NewExe: newExe, TargetExe: targetExe, WrittenAt: model.Now()}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(pendingUpdatePath(dataDir), data, 0o644)
}

// ReadPendingUpdate 读取待替换升级信息；不存在或非法返回 nil。
func ReadPendingUpdate(dataDir string) *PendingUpdate {
	data, err := os.ReadFile(pendingUpdatePath(dataDir))
	if err != nil {
		return nil
	}
	var p PendingUpdate
	if json.Unmarshal(data, &p) != nil || p.NewExe == "" {
		return nil
	}
	return &p
}

// ClearPendingUpdate 删除待替换升级信息。
func ClearPendingUpdate(dataDir string) {
	_ = os.Remove(pendingUpdatePath(dataDir))
}

// Restart 以当前可执行文件启动新进程。
func Restart() error {
	cur, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取当前程序路径失败: %w", err)
	}
	cmd := exec.Command(cur)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本进程失败: %w", err)
	}
	return nil
}

// CleanupStaleOldBinary 启动时清理上次升级留下的 *.old 备份。
func CleanupStaleOldBinary() {
	cur, err := os.Executable()
	if err != nil {
		return
	}
	old := strings.TrimSuffix(cur, filepath.Ext(cur)) + ".old"
	if err := os.Remove(old); err != nil {
		// 旧实例仍在运行时删除失败则忽略。
	}
}

// NewIssueURL 预填标题/正文的新建 Issue 链接。
func NewIssueURL(title, body string) string {
	return fmt.Sprintf("https://github.com/%s/issues/new?title=%s&body=%s",
		REPO, encodeComponent(title), encodeComponent(body))
}

func encodeComponent(s string) string {
	var out strings.Builder
	for _, b := range []byte(s) {
		switch {
		case b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
			b == '-' || b == '_' || b == '.' || b == '~':
			out.WriteByte(b)
		default:
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}

// EnvInfo Issue 附带的环境信息（仅版本/系统，不含主机与凭据数据）。
func EnvInfo() string {
	return fmt.Sprintf("- 版本：v%s\n- 系统：%s %s\n- 安装包：%s",
		Version, runtime.GOOS, runtime.GOARCH, PlatformArtifact())
}

// RecentLogLines 读取日志文件末尾若干行（最多 maxBytes 字节），用于问题反馈。
func RecentLogLines(logsDir string, maxLines int, maxBytes uint64) (string, error) {
	path := filepath.Join(logsDir, "dtk.log")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	take := size
	if uint64(size) > maxBytes {
		take = int64(maxBytes)
	}
	if _, err := f.Seek(size-take, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n"), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
