// dispatcher.go 通知分发器：按规则选渠道、渲染模板、写入发送记录，并由后台 worker 异步发送与重试。
//
// 设计要点：
//   - Notify() 同步完成「匹配规则 + 写 notify_logs(pending)」，立即返回入队数量，不阻塞流水线；
//   - worker 在独立 goroutine 中发送，失败可重试的错误（网络 / HTTP 429 / 5xx）按 1s、3s、10s 退避重试，最多 3 次（总计 4 次尝试）；
//   - 进程重启时 Start() 会恢复 pending / retrying 的记录继续发送；
//   - 同一 (run, channel, event) 只入队一次，避免重复通知。
package notify

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

// Dispatcher 通知分发器（可被多个流水线 goroutine 并发调用 Notify）。
type Dispatcher struct {
	store *store.Store

	mu       sync.Mutex
	started  bool
	stopCh   chan struct{}
	wakeCh   chan struct{}
	inflight map[string]bool
	onChange func()

	// 可在测试中调整
	maxAttempts int
	retryDelays []time.Duration
	sendTimeout time.Duration
}

// NewDispatcher 创建分发器（需调用 Start 才会开始发送）。
func NewDispatcher(s *store.Store) *Dispatcher {
	return &Dispatcher{
		store:       s,
		inflight:    map[string]bool{},
		maxAttempts: 4, // 首次 + 最多 3 次重试
		retryDelays: []time.Duration{1 * time.Second, 3 * time.Second, 10 * time.Second},
		sendTimeout: 10 * time.Second,
	}
}

// SetOnChange 设置状态变化回调（入队、发送结果更新后触发；用于通知 UI 刷新记录列表）。
func (d *Dispatcher) SetOnChange(fn func()) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.onChange = fn
	d.mu.Unlock()
}

func (d *Dispatcher) changed() {
	if d == nil {
		return
	}
	d.mu.Lock()
	fn := d.onChange
	d.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Start 启动后台 worker，并恢复上次未完成的发送记录。重复调用无副作用。
func (d *Dispatcher) Start() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return
	}
	d.started = true
	d.stopCh = make(chan struct{})
	d.wakeCh = make(chan struct{}, 1)
	d.mu.Unlock()
	go d.loop(d.stopCh, d.wakeCh)
	d.scan()
}

// Stop 停止 worker（进行中的 HTTP 请求最多等待 sendTimeout；重试等待中的记录保持 retrying，下次启动恢复）。
func (d *Dispatcher) Stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return
	}
	d.started = false
	close(d.stopCh)
	d.mu.Unlock()
}

func (d *Dispatcher) wake() {
	d.mu.Lock()
	started, ch := d.started, d.wakeCh
	d.mu.Unlock()
	if !started || ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) loop(stopCh, wakeCh chan struct{}) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-wakeCh:
			d.scan()
		case <-ticker.C:
			d.scan()
		}
	}
}

// scan 捞取所有 pending / retrying 的记录并交给 worker（inflight 去重）。
func (d *Dispatcher) scan() {
	if d == nil || d.store == nil {
		return
	}
	logs, err := d.store.PendingNotifyLogs()
	if err != nil {
		slog.Error("读取待发送通知失败", "err", err)
		return
	}
	for _, l := range logs {
		d.enqueue(l.ID)
	}
}

func (d *Dispatcher) enqueue(id string) {
	d.mu.Lock()
	if d.inflight[id] {
		d.mu.Unlock()
		return
	}
	d.inflight[id] = true
	d.mu.Unlock()
	go func() {
		defer func() {
			d.mu.Lock()
			delete(d.inflight, id)
			d.mu.Unlock()
		}()
		d.process(id)
	}()
}

// process 尝试发送一条记录，失败时按需退避重试并写回状态。
func (d *Dispatcher) process(id string) {
	log, err := d.store.GetNotifyLog(id)
	if err != nil || log == nil || log.Status == "success" {
		return
	}
	ch, err := d.store.GetNotifyChannel(log.ChannelID)
	rawURL, secret, secErr := d.store.GetNotifyChannelSecret(log.ChannelID)
	if err != nil || ch == nil || secErr != nil || strings.TrimSpace(rawURL) == "" {
		msg := "渠道已删除或地址不可用"
		if secErr != nil {
			msg = "读取渠道失败：" + secErr.Error()
		}
		_ = d.store.UpdateNotifyLogResult(id, "failed", log.Attempts, msg)
		slog.Error("通知渠道不可用", "log", id, "channel", log.ChannelID, "msg", msg)
		d.changed()
		return
	}
	target := Channel{
		ID: ch.ID, Name: ch.Name, Kind: ch.Kind, URL: rawURL, Secret: secret,
		MsgFormat: ch.MsgFormat, AtAll: ch.AtAll,
	}

	attempts := log.Attempts
	for {
		attempts++
		ctx, cancel := context.WithTimeout(context.Background(), d.sendTimeout)
		res, sendErr := SendChannel(ctx, target, log.Title, log.Body)
		cancel()
		if sendErr == nil {
			if uerr := d.store.UpdateNotifyLogResult(id, "success", attempts, ""); uerr != nil {
				slog.Error("更新通知记录失败", "log", id, "err", uerr)
			}
			slog.Info("通知发送成功", "log", id, "channel", ch.Name, "provider", res.Provider, "status", res.Status, "attempts", attempts)
			d.changed()
			return
		}
		msg := sendErr.Error()
		if len([]rune(msg)) > 300 {
			msg = string([]rune(msg)[:300]) + "…"
		}
		if !IsRetryable(sendErr) || attempts >= d.maxAttempts {
			if uerr := d.store.UpdateNotifyLogResult(id, "failed", attempts, msg); uerr != nil {
				slog.Error("更新通知记录失败", "log", id, "err", uerr)
			}
			slog.Error("通知发送失败", "log", id, "channel", ch.Name, "attempts", attempts, "err", msg)
			d.changed()
			return
		}
		// 可重试错误：记录 retrying 状态并退避等待
		if uerr := d.store.UpdateNotifyLogResult(id, "retrying", attempts, msg); uerr != nil {
			slog.Error("更新通知记录失败", "log", id, "err", uerr)
		}
		slog.Warn("通知发送失败，准备重试", "log", id, "channel", ch.Name, "attempt", attempts, "err", msg)
		d.changed()
		delay := d.retryDelays[len(d.retryDelays)-1]
		if attempts-1 < len(d.retryDelays) {
			delay = d.retryDelays[attempts-1]
		}
		d.mu.Lock()
		stopCh := d.stopCh
		d.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-stopCh:
			timer.Stop()
			return // 保持 retrying 状态，下次启动恢复
		}
	}
}

// Notify 根据通知规则把事件分发到匹配的渠道，写入待发送记录；返回本次入队的渠道数量。
// 规则解析顺序：配置级规则（config_id=ev.ConfigID）→ 全局规则（config_id=""）→ 内置默认（仅失败必发）。
// 规则启用但未指定渠道（ChannelIDs 为空）时，发送到全部已启用渠道。
func (d *Dispatcher) Notify(ev Event) int {
	if d == nil || d.store == nil {
		return 0
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	rule, err := d.store.ResolveNotifyRule(ev.ConfigID, ev.Type)
	if err != nil {
		slog.Error("解析通知规则失败", "config", ev.ConfigID, "event", ev.Type, "err", err)
		return 0
	}
	enabled := DefaultRuleEnabled(ev.Type)
	template := ""
	var wantIDs map[string]bool
	if rule != nil {
		enabled = rule.Enabled
		template = rule.Template
		if len(rule.ChannelIDs) > 0 {
			wantIDs = map[string]bool{}
			for _, id := range rule.ChannelIDs {
				wantIDs[id] = true
			}
		}
	}
	if !enabled {
		return 0
	}
	all, err := d.store.ListNotifyChannels()
	if err != nil {
		slog.Error("读取通知渠道失败", "err", err)
		return 0
	}
	var targets []model.NotifyChannel
	for _, ch := range all {
		if !ch.Enabled {
			continue
		}
		if wantIDs != nil && !wantIDs[ch.ID] {
			continue
		}
		targets = append(targets, ch)
	}
	if len(targets) == 0 {
		slog.Warn("通知规则已启用但没有可用渠道，跳过发送", "config", ev.ConfigID, "event", ev.Type)
		return 0
	}
	title, body := RenderTemplate(template, ev.Type, ev)
	queued := 0
	for _, ch := range targets {
		if ev.RunID != "" {
			if exists, e := d.store.NotifyLogExists(ev.RunID, ch.ID, ev.Type); e == nil && exists {
				continue
			}
		}
		l := &model.NotifyLog{
			ChannelID: ch.ID, ChannelName: ch.Name, ConfigID: ev.ConfigID, RunID: ev.RunID,
			Event: ev.Type, Title: title, Body: body, Status: "pending",
		}
		if e := d.store.CreateNotifyLog(l); e != nil {
			slog.Error("写入通知记录失败", "channel", ch.ID, "err", e)
			continue
		}
		queued++
	}
	if queued > 0 {
		d.wake()
		d.changed()
	}
	return queued
}

// RetryLog 手动重发一条记录：重置为 pending 并立即唤醒 worker。
func (d *Dispatcher) RetryLog(id string) error {
	if err := d.store.ResetNotifyLogForRetry(id); err != nil {
		return err
	}
	d.wake()
	d.changed()
	return nil
}

// Wake 外部（例如后台命令）触发一次扫描。
func (d *Dispatcher) Wake() { d.wake() }
