// Package instance 管理数据目录的单实例锁（instance.lock）与服务就绪文件（service.ready）。
// 桌面端与服务端共用：同一数据目录只允许一个引擎进程持有锁。
package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// LockFile 数据目录单实例锁文件名。
	LockFile = "instance.lock"
	// ReadyFile 服务就绪信息文件名（仅服务模式写入）。
	ReadyFile = "service.ready"

	OwnerGUI     = "gui"
	OwnerService = "service"
)

// LockInfo 锁文件内容。
type LockInfo struct {
	PID       int    `json:"pid"`
	Owner     string `json:"owner"`
	StartedAt string `json:"started_at"`
}

// BusyError 数据目录已被其他进程占用。
type BusyError struct {
	Holder LockInfo
}

func (e *BusyError) Error() string {
	role := "桌面程序"
	if e.Holder.Owner == OwnerService {
		role = "后台服务"
	}
	return fmt.Sprintf("数据目录正被%s使用（PID %d），请先退出或迁移", role, e.Holder.PID)
}

// ReadLock 读取数据目录的锁信息；文件不存在或内容非法返回 nil。
func ReadLock(dataDir string) *LockInfo {
	data, err := os.ReadFile(filepath.Join(dataDir, LockFile))
	if err != nil {
		return nil
	}
	var info LockInfo
	if json.Unmarshal(data, &info) != nil || info.PID <= 0 {
		return nil
	}
	return &info
}

// Lock 持有中的数据目录锁。
type Lock struct {
	path string
}

// Acquire 获取数据目录锁：已有存活进程持有时返回 *BusyError；残留的失效锁会被清理。
func Acquire(dataDir, owner string) (*Lock, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	path := filepath.Join(dataDir, LockFile)
	info := LockInfo{PID: os.Getpid(), Owner: owner, StartedAt: time.Now().Format("2006-01-02 15:04:05")}
	payload, _ := json.Marshal(info)

	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := f.Write(payload)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(path)
				return nil, fmt.Errorf("写入锁文件失败: %v", errors.Join(werr, cerr))
			}
			return &Lock{path: path}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建锁文件失败: %w", err)
		}
		existing := ReadLock(dataDir)
		if existing != nil && existing.PID != os.Getpid() && ProcessAlive(existing.PID) {
			return nil, &BusyError{Holder: *existing}
		}
		// 残留锁（进程已退出或内容非法）：删除后重试一次
		_ = os.Remove(path)
	}
	return nil, fmt.Errorf("数据目录锁获取失败（%s 持续被占用）", path)
}

// Release 释放锁文件（仅删除仍属于本进程的锁）。
func (l *Lock) Release() {
	if l == nil || l.path == "" {
		return
	}
	data, err := os.ReadFile(l.path)
	if err == nil {
		var info LockInfo
		if json.Unmarshal(data, &info) == nil && info.PID != os.Getpid() {
			return
		}
	}
	_ = os.Remove(l.path)
}

// ReadyInfo 服务就绪文件内容。
type ReadyInfo struct {
	PID       int    `json:"pid"`
	Version   string `json:"version"`
	StartedAt string `json:"started_at"`
	DataDir   string `json:"data_dir"`
}

// WriteReady 原子写入 service.ready（先写临时文件再改名）。
func WriteReady(dataDir string, info ReadyInfo) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	payload, err := json.Marshal(info)
	if err != nil {
		return err
	}
	target := filepath.Join(dataDir, ReadyFile)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// ReadReady 读取 service.ready；不存在或非法返回 nil。
func ReadReady(dataDir string) *ReadyInfo {
	data, err := os.ReadFile(filepath.Join(dataDir, ReadyFile))
	if err != nil {
		return nil
	}
	var info ReadyInfo
	if json.Unmarshal(data, &info) != nil || info.PID <= 0 {
		return nil
	}
	return &info
}

// RemoveReady 删除 service.ready。
func RemoveReady(dataDir string) {
	_ = os.Remove(filepath.Join(dataDir, ReadyFile))
}

// RunningDurationText 把 started_at 至今的时长格式化为「3h12m」/「12m」/「45s」。
func RunningDurationText(startedAt string, now time.Time) string {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(startedAt), time.Local)
	if err != nil {
		return ""
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}
