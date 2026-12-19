// Package sftp SFTP 上传文件/目录、自动建父目录、进度回调。
// 对应 Rust 版 src/ssh/sftp.rs。
package sftp

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const chunkSize = 64 * 1024
const progressEvery = 1024 * 1024 // 每 1MB 报一次进度

// ListDirMax 单目录条目上限：避免误扫超大目录卡死 UI。
const ListDirMax = 500

// ListDir 列出远程目录（SFTP read_dir，不执行 shell 命令）。
// 目录排前、文件排后，各按名称排序；超过上限截断并打日志。
func ListDir(client *ssh.Client, hostName, remotePath string) ([]model.RemoteEntry, error) {
	s, err := sftp.NewClient(client)
	if err != nil {
		return nil, fmt.Errorf("SFTP 连接失败 host=%s: %w", hostName, err)
	}
	defer s.Close()

	infos, err := s.ReadDir(remotePath)
	if err != nil {
		return nil, fmt.Errorf("读取远程目录失败 %s:%s: %w", hostName, remotePath, err)
	}
	var out []model.RemoteEntry
	for _, fi := range infos {
		entry := model.RemoteEntry{
			Name:     fi.Name(),
			Path:     remoteJoin(remotePath, fi.Name()),
			IsDir:    fi.IsDir(),
			Size:     uint64(fi.Size()),
			Modified: fi.ModTime().Unix(),
		}
		out = append(out, entry)
		if len(out) >= ListDirMax {
			slog.Info("远程目录条目超过上限截断", "host", hostName, "path", remotePath)
			break
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// UploadFile 上传单个本地文件到远端路径。返回上传字节数。
func UploadFile(client *ssh.Client, hostName, local, remote string, progress func(written, total uint64)) (uint64, error) {
	started := time.Now()
	s, err := sftp.NewClient(client)
	if err != nil {
		return 0, fmt.Errorf("SFTP 连接失败 host=%s: %w", hostName, err)
	}
	defer s.Close()

	if err := ensureParentDir(s, remote); err != nil {
		return 0, err
	}

	localFile, err := os.Open(local)
	if err != nil {
		return 0, fmt.Errorf("打开本地文件失败: %s: %w", local, err)
	}
	defer localFile.Close()
	info, _ := localFile.Stat()
	var total uint64
	if info != nil {
		total = uint64(info.Size())
	}

	remoteFile, err := s.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return 0, fmt.Errorf("打开远端文件失败 remote=%s: %w", remote, err)
	}
	defer remoteFile.Close()

	buf := make([]byte, chunkSize)
	var written uint64
	nextReport := uint64(progressEvery)
	for {
		n, err := localFile.Read(buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			return written, fmt.Errorf("读本地文件失败: %s: %w", local, err)
		}
		if _, err := remoteFile.Write(buf[:n]); err != nil {
			return written, fmt.Errorf("写远端文件失败 remote=%s offset=%d: %w", remote, written, err)
		}
		written += uint64(n)
		if written >= nextReport {
			if progress != nil {
				progress(written, total)
			}
			slog.Debug("上传进度", "host", hostName, "remote", remote, "written", written, "total", total)
			nextReport += progressEvery
		}
	}
	_ = remoteFile.Sync()

	ms := time.Since(started).Milliseconds()
	var rate uint64
	if ms > 0 {
		rate = written * 1000 / uint64(ms) / 1024
	}
	slog.Info("上传完成", "host", hostName, "local", local, "remote", remote,
		"bytes", written, "ms", ms, "kbps", rate)
	return written, nil
}

// UploadDir 递归上传本地目录（保留相对路径）。返回文件数与总字节。
func UploadDir(client *ssh.Client, hostName, localDir, remoteDir string, onFile func(rel string, size, count uint64)) (int, uint64, error) {
	files, err := collectFiles(localDir)
	if err != nil {
		return 0, 0, err
	}
	count := 0
	var total uint64
	if len(files) == 0 {
		// 空目录也要建出来，与原版行为一致。
		s, err := sftp.NewClient(client)
		if err != nil {
			return 0, 0, fmt.Errorf("SFTP 连接失败 host=%s: %w", hostName, err)
		}
		defer s.Close()
		if err := s.MkdirAll(remoteDir); err != nil {
			return 0, 0, fmt.Errorf("创建远端目录失败 remote=%s: %w", remoteDir, err)
		}
		slog.Info("空目录已创建", "host", hostName, "remote", remoteDir)
		return 0, 0, nil
	}
	for _, f := range files {
		rel, err := filepath.Rel(localDir, f)
		if err != nil {
			rel = f
		}
		rel = strings.ReplaceAll(rel, "\\", "/")
		remotePath := remoteJoin(remoteDir, rel)
		n, err := UploadFile(client, hostName, f, remotePath, nil)
		if err != nil {
			return count, total, err
		}
		if onFile != nil {
			onFile(rel, n, uint64(len(files)))
		}
		count++
		total += n
	}
	return count, total, nil
}

// ensureParentDir 确保远端父目录存在（逐级 mkdir -p 语义）。
func ensureParentDir(s *sftp.Client, remote string) error {
	parent := path.Dir(remote)
	if parent == "." || parent == "/" {
		return nil
	}
	cur := ""
	for _, comp := range strings.Split(parent, "/") {
		if comp == "" {
			cur = "/"
			continue
		}
		if cur == "" || cur == "/" {
			cur = "/" + comp
		} else {
			cur = cur + "/" + comp
		}
		_, err := s.Stat(cur)
		if os.IsNotExist(err) {
			if err := s.MkdirAll(cur); err != nil {
				return fmt.Errorf("创建远端目录失败 dir=%s: %w", cur, err)
			}
			slog.Debug("已创建远端目录", "dir", cur)
		} else if err != nil {
			return fmt.Errorf("检查远端目录失败 dir=%s: %w", cur, err)
		}
	}
	return nil
}

// collectFiles 递归收集目录下所有文件。
func collectFiles(dir string) ([]string, error) {
	var out []string
	stack := []string{dir}
	for len(stack) > 0 {
		d := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(d)
		if err != nil {
			return nil, fmt.Errorf("读取目录失败: %s: %w", d, err)
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			if e.IsDir() {
				stack = append(stack, p)
			} else if !e.IsDir() {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

func remoteJoin(base, name string) string {
	base = strings.TrimSuffix(base, "/")
	return base + "/" + name
}
