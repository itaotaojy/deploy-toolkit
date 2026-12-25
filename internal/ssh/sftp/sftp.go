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
	"sync"
	"time"

	"deploy-toolkit-go/internal/model"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const chunkSize = 64 * 1024
const progressEvery = 1024 * 1024 // 每 1MB 报一次进度

// 大文件并发写 SFTP 请求数：pkg/sftp 默认单文件最多 64 路并发，这里取 16 路，
// 在保持吞吐的同时避免把单条 SSH 连接打满影响其他任务。
const uploadConcurrency = 16
const concurrentWriteMinSize = 2 * 1024 * 1024 // ≥2MB 用并发写，小文件保持简单
const uploadDirWorkers = 4                     // 目录上传并发文件数（大量小文件场景收益最大）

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

// dirCache 缓存本次上传已经确认存在的远端父目录，避免每个文件都逐级 Stat。
type dirCache struct {
	mu   sync.Mutex
	seen map[string]bool
}

func newDirCache() *dirCache { return &dirCache{seen: map[string]bool{}} }

// progressReader 统计实际读取字节数并节流回调进度（并发写会预读，进度略超前属正常）。
type progressReader struct {
	r     io.Reader
	total uint64
	read  uint64
	last  uint64
	on    func(written, total uint64)
	every uint64
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += uint64(n)
	if p.on != nil && p.read-p.last >= p.every {
		p.last = p.read
		p.on(p.read, p.total)
	}
	return n, err
}

// UploadFile 上传单个本地文件到远端路径。返回上传字节数。
// 大文件使用 SFTP 并发写（ReadFromWithConcurrency），避免同步逐包写受 RTT 限制。
func UploadFile(client *ssh.Client, hostName, local, remote string, progress func(written, total uint64)) (uint64, error) {
	s, err := sftp.NewClient(client, sftp.UseConcurrentWrites(true))
	if err != nil {
		return 0, fmt.Errorf("SFTP 连接失败 host=%s: %w", hostName, err)
	}
	defer s.Close()
	return uploadFileWithClient(s, hostName, local, remote, progress, nil)
}

// uploadFileWithClient 复用已建立的 SFTP client 上传单个文件；dirs 为可选的父目录缓存。
func uploadFileWithClient(s *sftp.Client, hostName, local, remote string, progress func(written, total uint64), dirs *dirCache) (uint64, error) {
	started := time.Now()
	if err := ensureParentDirCached(s, remote, dirs); err != nil {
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

	pr := &progressReader{r: localFile, total: total, on: progress, every: progressEvery}
	var written uint64
	if total >= concurrentWriteMinSize {
		// 并发流水线写：多路写请求重叠 RTT，吞吐远高于 64KB 同步串行写。
		n, werr := remoteFile.ReadFromWithConcurrency(pr, uploadConcurrency)
		if werr != nil {
			return uint64(n), fmt.Errorf("写远端文件失败 remote=%s written=%d: %w", remote, n, werr)
		}
		written = uint64(n)
		if progress != nil {
			progress(written, total)
		}
	} else {
		buf := make([]byte, chunkSize)
		for {
			n, rerr := pr.Read(buf)
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return written, fmt.Errorf("读本地文件失败: %s: %w", local, rerr)
			}
			if n == 0 {
				continue
			}
			if _, werr := remoteFile.Write(buf[:n]); werr != nil {
				return written, fmt.Errorf("写远端文件失败 remote=%s offset=%d: %w", remote, written, werr)
			}
			written += uint64(n)
		}
		if progress != nil {
			progress(written, total)
		}
	}
	// 不再逐文件 Sync：部署产物写完即可被远端进程读取（OS 页缓存立即可见），
	// 省掉一次额外的 SFTP 往返；文件句柄 Close 时会刷出剩余请求。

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
// 整个目录复用同一个 SFTP client，并并发上传多个文件（大量小文件时避免逐文件建连/握手）。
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

	s, err := sftp.NewClient(client, sftp.UseConcurrentWrites(true))
	if err != nil {
		return 0, 0, fmt.Errorf("SFTP 连接失败 host=%s: %w", hostName, err)
	}
	defer s.Close()
	dirs := newDirCache()

	type job struct {
		local, remote, rel string
	}
	jobs := make(chan job)
	var (
		mu       sync.Mutex
		firstErr error
		done     = 0
		bytes    uint64
		wg       sync.WaitGroup
	)
	workers := uploadDirWorkers
	if len(files) < workers {
		workers = len(files)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				mu.Lock()
				failed := firstErr != nil
				mu.Unlock()
				if failed {
					continue
				}
				n, uerr := uploadFileWithClient(s, hostName, j.local, j.remote, nil, dirs)
				if uerr != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = uerr
					}
					mu.Unlock()
					continue
				}
				mu.Lock()
				done++
				bytes += n
				c := done
				mu.Unlock()
				if onFile != nil {
					onFile(j.rel, n, uint64(c))
				}
			}
		}()
	}
	for _, f := range files {
		rel, rerr := filepath.Rel(localDir, f)
		if rerr != nil {
			rel = f
		}
		rel = strings.ReplaceAll(rel, "\\", "/")
		jobs <- job{local: f, remote: remoteJoin(remoteDir, rel), rel: rel}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return done, bytes, firstErr
	}
	count = done
	total = bytes
	return count, total, nil
}

// ensureParentDirCached 确保远端父目录存在；dirs 非空时缓存已确认存在的目录，避免重复 Stat。
func ensureParentDirCached(s *sftp.Client, remote string, dirs *dirCache) error {
	parent := path.Dir(remote)
	if parent == "." || parent == "/" {
		return nil
	}
	if dirs == nil {
		return ensureParentDir(s, remote)
	}
	// 锁住整个目录检查过程：同目录多个并发文件只做一次 Stat/MkdirAll。
	dirs.mu.Lock()
	defer dirs.mu.Unlock()
	if dirs.seen[parent] {
		return nil
	}
	if err := ensureParentDirLocked(s, parent); err != nil {
		return err
	}
	dirs.seen[parent] = true
	return nil
}

// ensureParentDir 确保远端父目录存在（逐级 mkdir -p 语义）。
func ensureParentDir(s *sftp.Client, remote string) error {
	parent := path.Dir(remote)
	if parent == "." || parent == "/" {
		return nil
	}
	return ensureParentDirLocked(s, parent)
}

func ensureParentDirLocked(s *sftp.Client, parent string) error {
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
