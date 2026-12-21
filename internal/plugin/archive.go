package plugin

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Pack 把插件源码目录打包为 tar.gz（plugin.yaml 与入口文件位于包根），返回归档 sha256。
// 跳过顶层 .git/ 与 dist/，避免把历史或旧产物打进包。
func Pack(srcDir, outPath string) (string, error) {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return "", err
	}
	manifestPath := filepath.Join(absSrc, ManifestFileName)
	if _, err := LoadManifestFile(manifestPath); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	absOut, _ := filepath.Abs(outPath)
	f, err := os.Create(absOut)
	if err != nil {
		return "", fmt.Errorf("创建归档失败: %w", err)
	}
	defer f.Close()
	hasher := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(f, hasher))
	gz.Header.ModTime = time.Now().UTC()
	tw := tar.NewWriter(gz)

	var files, total int64
	walkErr := filepath.Walk(absSrc, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absSrc, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		// 跳过顶层 .git 与 dist
		if info.IsDir() {
			if relSlash == ".git" || relSlash == "dist" || relSlash == ".idea" {
				return filepath.SkipDir
			}
			return nil
		}
		if p == absOut {
			return nil
		}
		if !info.Mode().IsRegular() {
			// 跳过符号链接/设备等特殊文件
			return nil
		}
		if relSlash == filepath.ToSlash(ManifestFileName) || strings.HasPrefix(relSlash, "dist/") {
			// plugin.yaml 仅允许根目录一份；dist 下内容跳过
			if strings.HasPrefix(relSlash, "dist/") {
				return nil
			}
		}
		if strings.HasPrefix(relSlash, ".git/") {
			return nil
		}
		if info.Size() > MaxFileSize {
			return fmt.Errorf("文件 %s 超过单文件大小上限 %d MB", relSlash, MaxFileSize>>20)
		}
		files++
		total += info.Size()
		if files > MaxFiles {
			return fmt.Errorf("文件数超过上限 %d", MaxFiles)
		}
		if total > MaxTotalSize {
			return fmt.Errorf("包总大小超过上限 %d MB", MaxTotalSize>>20)
		}
		if relSlash == ".gitignore" {
			return nil
		}
		hdr := &tar.Header{
			Name:    relSlash,
			Mode:    int64(info.Mode().Perm()),
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
			Format:  tar.FormatPAX,
		}
		if info.Mode()&0o111 != 0 {
			hdr.Mode = 0o755
		} else {
			hdr.Mode = 0o644
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, in)
		in.Close()
		return copyErr
	})
	if walkErr != nil {
		tw.Close()
		gz.Close()
		os.Remove(absOut)
		return "", walkErr
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		os.Remove(absOut)
		return "", err
	}
	if err := gz.Close(); err != nil {
		os.Remove(absOut)
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// ExtractTarGz 安全解包 tar.gz 到 destDir：
//   - 拒绝绝对路径 / 盘符 / .. / 空段 / 符号链接 / 硬链接 / 设备文件
//   - 限制文件数 500、单文件 100MB、总解压大小 200MB
//   - 拒绝重复文件路径
func ExtractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开插件包失败: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("插件包不是有效的 tar.gz: %w", err)
	}
	defer gz.Close()
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	var files int
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取插件包失败: %w", err)
		}
		rawName := hdr.Name
		if strings.ContainsRune(rawName, '\\') {
			return fmt.Errorf("插件包含非法路径（反斜杠）：%q", rawName)
		}
		norm := path.Clean(rawName)
		if norm == "." || norm == "" {
			continue
		}
		if err := validateRelPath(norm); err != nil {
			return fmt.Errorf("插件包含不安全路径 %q：%v", rawName, err)
		}
		target := filepath.Join(absDest, filepath.FromSlash(norm))
		if !strings.HasPrefix(target+string(filepath.Separator), absDest+string(filepath.Separator)) {
			return fmt.Errorf("插件包含越界路径 %q", rawName)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if seen[norm] {
				return fmt.Errorf("插件包包含重复文件：%q", norm)
			}
			seen[norm] = true
			files++
			if files > MaxFiles {
				return fmt.Errorf("插件包文件数超过上限 %d", MaxFiles)
			}
			if hdr.Size < 0 || hdr.Size > MaxFileSize {
				return fmt.Errorf("文件 %s 大小非法（超过 %d MB）", norm, MaxFileSize>>20)
			}
			total += hdr.Size
			if total > MaxTotalSize {
				return fmt.Errorf("插件包解压后总大小超过上限 %d MB", MaxTotalSize>>20)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			perm := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				perm = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return fmt.Errorf("写入 %s 失败: %w", norm, err)
			}
			n, copyErr := io.Copy(out, io.LimitReader(tr, MaxFileSize+1))
			closeErr := out.Close()
			if copyErr != nil {
				return fmt.Errorf("解压 %s 失败: %w", norm, copyErr)
			}
			if closeErr != nil {
				return closeErr
			}
			if n > MaxFileSize {
				return fmt.Errorf("文件 %s 超过单文件大小上限", norm)
			}
		default:
			return fmt.Errorf("插件包含不允许的文件类型（符号链接/设备等）：%s", norm)
		}
	}
	return nil
}

// ValidateDir 校验解包后的插件目录：plugin.yaml 存在且合法，声明了当前平台入口且文件存在。
// 返回清单、入口相对路径（斜杠分隔）与入口文件 sha256。
func ValidateDir(dir, goos, goarch string) (*Manifest, string, string, error) {
	m, err := LoadManifestFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		return nil, "", "", err
	}
	entry := m.EntrypointFor(goos, goarch)
	if entry == "" {
		return nil, "", "", fmt.Errorf("插件不支持当前平台 %s（支持：%s）", PlatformKey(goos, goarch), strings.Join(m.SupportedPlatforms(), ", "))
	}
	entryNorm := NormalizeRel(entry)
	if m.RuntimeValue() == RuntimeContainer {
		df := filepath.Join(dir, "Dockerfile")
		info, err := os.Stat(df)
		if err != nil || info.IsDir() {
			return nil, "", "", fmt.Errorf("容器运行时插件缺少 Dockerfile")
		}
		if info.Size() > MaxFileSize {
			return nil, "", "", fmt.Errorf("Dockerfile 文件过大")
		}
		sum, err := Sha256File(df)
		if err != nil {
			return nil, "", "", fmt.Errorf("计算 Dockerfile 校验失败: %w", err)
		}
		return m, entryNorm, sum, nil
	}
	full := filepath.Join(dir, filepath.FromSlash(entryNorm))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return nil, "", "", fmt.Errorf("插件入口文件缺失：%s", entryNorm)
	}
	if info.Size() > MaxFileSize {
		return nil, "", "", fmt.Errorf("插件入口文件过大：%s", entryNorm)
	}
	sum, err := Sha256File(full)
	if err != nil {
		return nil, "", "", fmt.Errorf("计算入口文件校验失败: %w", err)
	}
	return m, entryNorm, sum, nil
}

// ReadReadme 读取插件目录中的 README.md（不存在返回空串）。
func ReadReadme(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, ReadmeFileName))
	if err != nil {
		return ""
	}
	return string(data)
}

// SafeJoin 把相对路径安全拼接到 base 下（拒绝越界）。
func SafeJoin(base, rel string) (string, error) {
	if err := validateRelPath(NormalizeRel(rel)); err != nil {
		return "", err
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absBase, filepath.FromSlash(NormalizeRel(rel)))
	if !strings.HasPrefix(target, absBase+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越界：%s", rel)
	}
	return target, nil
}
