// Package scheduler 定时调度：6 段 cron（含秒），配置变更后整体重建调度循环。
// 对应 Rust 版 src/scheduler.rs。
package scheduler

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/robfig/cron/v3"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
)

// Manager 定时调度器。
type Manager struct {
	mu     sync.Mutex
	cron   *cron.Cron
	deps   *pipeline.Deps
	fire   func(deps *pipeline.Deps, sched *model.Schedule)
	reload chan struct{}
	paused atomic.Bool // 全局暂停：为 true 时命中计划直接跳过（不更新 LastRunAt）
}

// NewManager 创建调度管理器。fire 为命中计划后的触发回调（一般走 pipeline.Deploy）。
func NewManager(deps *pipeline.Deps, fire func(*pipeline.Deps, *model.Schedule)) *Manager {
	return &Manager{deps: deps, fire: fire, reload: make(chan struct{}, 1)}
}

// Start 首次启动调度循环。
func (m *Manager) Start() {
	m.rebuild()
}

// Reload 触发整体重建（配置变更后调用）。
func (m *Manager) Reload() {
	select {
	case m.reload <- struct{}{}:
	default:
	}
	m.rebuild()
}

// rebuild 关闭旧 cron，重新读取启用中的计划并注册。
func (m *Manager) rebuild() {
	m.mu.Lock()
	if m.cron != nil {
		m.cron.Stop()
	}
	m.cron = cron.New(cron.WithSeconds())
	m.mu.Unlock()

	schedules, err := m.deps.Store.ListActiveSchedules()
	if err != nil {
		slog.Error("加载定时计划失败", "err", err)
		return
	}
	for i := range schedules {
		s := schedules[i]
		spec := s.Cron
		entry, err := m.cron.AddFunc(spec, func() {
			// snap 复制当前计划快照，避免闭包长期引用循环变量导致后续任务拿到旧/错值。
			snap := s
			if m.paused.Load() {
				slog.Info("定时任务已暂停，跳过本次触发", "config", snap.ConfigName, "cron", snap.Cron)
				return
			}
			slog.Info("定时计划触发", "config", snap.ConfigName, "cron", snap.Cron)
			if m.fire != nil {
				m.fire(m.deps, &snap)
			}
		})
		if err != nil {
			slog.Error("cron 表达式注册失败", "cron", spec, "config", s.ConfigName, "err", err)
			continue
		}
		slog.Info("定时计划已注册", "config", s.ConfigName, "cron", spec, "entry", entry)
	}
	m.cron.Start()
}

// SetPaused 全局暂停或恢复定时触发；恢复后不补跑暂停期间错过的计划。
func (m *Manager) SetPaused(paused bool) { m.paused.Store(paused) }

// Paused 返回当前是否处于全局暂停状态。
func (m *Manager) Paused() bool { return m.paused.Load() }

// Stop 停止全部定时任务。
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.cron != nil {
		m.cron.Stop()
	}
	m.mu.Unlock()
}
