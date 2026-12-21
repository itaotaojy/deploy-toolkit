// dispatcher.go 通知分发器：按规则选渠道、渲染模板、写入发送记录，并由后台 worker 异步发送与重试。
//
// 设计要点：
//   - Notify() 同步完成「匹配规则 + 写 notify_logs(pending/deferred)」，立即返回入队数量，不阻塞流水线；
//   - 静默时段（notify_quiet_hours）：期间仅失败类事件立即发送，其余以 deferred 入队并记录 not_before，
//     到期后同一渠道的暂缓记录合并为一条消息发送（T-N-09）；
//   - 限流队列：同一渠道令牌桶 20 条/分钟，所有发送先取得令牌，超出排队等待（T-N-09）；
//   - worker 在独立 goroutine 中发送，失败可重试的错误（网络 / HTTP 429 / 5xx）按 1s、3s、10s 退避重试，最多 3 次（总计 4 次尝试）；
//   - 进程重启时 Start() 会恢复 pending / retrying / deferred 的记录继续发送；
//   - 同一 (run, channel, event) 只入队一次，避免重复通知。
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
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

	/*
		可在测试中调整
	*/
	maxAttempts    int
	retryDelays    []time.Duration
	sendTimeout    time.Duration
	rate           *rateLimiter
	now            func() time.Time
	pluginNotifier PluginNotifier // plugin:<name> 渠道发送器（由 backend 注入）
	actionBuilder  ActionBuilder  // 卡片按钮链接构造器（由 backend 注入；nil 表示不发按钮）
}

// SetActionLinkBuilder 注入卡片按钮链接构造器（飞书/钉钉运行结果卡片使用）。
func (d *Dispatcher) SetActionLinkBuilder(fn ActionBuilder) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.actionBuilder = fn
	d.mu.Unlock()
}

// SetPluginNotifier 注入插件通知发送器（plugin:<name> 渠道使用）。
func (d *Dispatcher) SetPluginNotifier(fn PluginNotifier) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.pluginNotifier = fn
	d.mu.Unlock()
}

func (d *Dispatcher) pluginSender() PluginNotifier {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	fn := d.pluginNotifier
	d.mu.Unlock()
	return fn
}

// NewDispatcher 创建分发器（需调用 Start 才会开始发送）。
func NewDispatcher(s *store.Store) *Dispatcher {
	return &Dispatcher{
		store:       s,
		inflight:    map[string]bool{},
		maxAttempts: 4, // 首次 + 最多 3 次重试
		retryDelays: []time.Duration{1 * time.Second, 3 * time.Second, 10 * time.Second},
		sendTimeout: 10 * time.Second,
		rate:        newRateLimiter(DefaultRatePerMinute, DefaultRateBurst),
		now:         time.Now,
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

// NotifyChanged 外部（入站通知）直接写入通知记录后触发变更回调，让 UI 刷新记录列表。
func (d *Dispatcher) NotifyChanged() { d.changed() }

func (d *Dispatcher) timeNow() time.Time {
	if d != nil && d.now != nil {
		return d.now()
	}
	return time.Now()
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

// Stop 停止 worker（进行中的 HTTP 请求最多等待 sendTimeout；重试/排队等待中的记录保持当前状态，下次启动恢复）。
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

// scan 捞取所有待发送记录并交给 worker：
//   - pending / retrying：逐条入队（inflight 去重）；
//   - deferred：未到 not_before 的跳过；到期后按渠道合并为一个发送组（同一渠道同时只跑一个组）。
func (d *Dispatcher) scan() {
	if d == nil || d.store == nil {
		return
	}
	logs, err := d.store.PendingNotifyLogs()
	if err != nil {
		slog.Error("读取待发送通知失败", "err", err)
		return
	}
	now := d.timeNow()
	var chOrder []string
	deferredByCh := map[string][]model.NotifyLog{}
	for _, l := range logs {
		if l.Status == "deferred" {
			if t, ok := parseNotifyTime(l.NotBefore); ok && now.Before(t) {
				continue // 静默未结束
			}
			if _, seen := deferredByCh[l.ChannelID]; !seen {
				chOrder = append(chOrder, l.ChannelID)
			}
			deferredByCh[l.ChannelID] = append(deferredByCh[l.ChannelID], l)
			continue
		}
		d.enqueue(l.ID)
	}
	for _, chID := range chOrder {
		d.enqueueDeferredGroup(chID, deferredByCh[chID])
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
		d.processLogs([]string{id}, false)
	}()
}

// enqueueDeferredGroup 把一个渠道到期（或已到期）的 deferred 记录作为发送组入队。
func (d *Dispatcher) enqueueDeferredGroup(channelID string, group []model.NotifyLog) {
	key := "defer:" + channelID
	d.mu.Lock()
	if d.inflight[key] {
		d.mu.Unlock()
		return
	}
	d.inflight[key] = true
	d.mu.Unlock()
	ids := make([]string, len(group))
	for i := range group {
		ids[i] = group[i].ID
	}
	go func() {
		defer func() {
			d.mu.Lock()
			delete(d.inflight, key)
			d.mu.Unlock()
		}()
		d.processLogs(ids, true)
	}()
}

// waitRateToken 等待渠道令牌桶配额；等待期间收到 Stop 返回 false（记录保持当前状态，下次启动续发）。
func (d *Dispatcher) waitRateToken(channelID string) bool {
	if d.rate == nil {
		return true
	}
	wait := d.rate.reserve(channelID)
	if wait <= 0 {
		return true
	}
	d.mu.Lock()
	stopCh := d.stopCh
	d.mu.Unlock()
	if stopCh == nil {
		return true
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-stopCh:
		return false
	}
}

// mergeDeferredMessages 把同一渠道静默期间暂缓的多条通知合并为一条：按创建时间正序，
// 标题「【Deploy Toolkit】静默时段通知汇总（N 条）」，正文用分隔线拼接每条的原标题与正文。
func mergeDeferredMessages(logs []model.NotifyLog) (title, body string) {
	ordered := append([]model.NotifyLog(nil), logs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].CreatedAt < ordered[j].CreatedAt })
	title = fmt.Sprintf("【Deploy Toolkit】静默时段通知汇总（%d 条）", len(ordered))
	var b strings.Builder
	fmt.Fprintf(&b, "静默时段内共有 %d 条通知暂缓发送，汇总如下：", len(ordered))
	for _, l := range ordered {
		b.WriteString("\n──────────\n")
		if t := strings.TrimSpace(l.Title); t != "" {
			b.WriteString("【" + t + "】\n")
		}
		b.WriteString(l.Body)
	}
	return title, b.String()
}

// processLogs 发送一条普通记录（merge=false，ids 只有 1 个）或一个静默汇总发送组（merge=true）。
// 失败时按需退避重试并回写组内全部记录的状态。
func (d *Dispatcher) processLogs(ids []string, merge bool) {
	var logs []model.NotifyLog
	for _, id := range ids {
		log, err := d.store.GetNotifyLog(id)
		if err != nil || log == nil {
			continue
		}
		if log.Status == "success" || log.Status == "failed" {
			continue
		}
		if merge && log.Status != "deferred" {
			continue // 组内已被其他路径处理（如手动重发）
		}
		logs = append(logs, *log)
	}
	if len(logs) == 0 {
		return
	}
	chID := logs[0].ChannelID
	ch, err := d.store.GetNotifyChannel(chID)
	rawURL, secret, secErr := d.store.GetNotifyChannelSecret(chID)
	updateAll := func(status string, attempts int, msg string, rec NotifyReceipt) error {
		var firstErr error
		for _, l := range logs {
			if e := d.store.UpdateNotifyLogReceipt(l.ID, status, attempts, msg, rec.HTTPStatus, rec.ResponseSummary, rec.DurationMS); e != nil && firstErr == nil {
				firstErr = e
			}
		}
		return firstErr
	}
	if err != nil || ch == nil || secErr != nil || (strings.TrimSpace(rawURL) == "" && !IsPluginKind(ch.Kind)) {
		msg := "渠道已删除或地址不可用"
		if secErr != nil {
			msg = "读取渠道失败：" + secErr.Error()
		}
		attempts := maxAttemptsOf(logs)
		_ = updateAll("failed", attempts, msg, NotifyReceipt{})
		slog.Error("通知渠道不可用", "channel", chID, "msg", msg)
		d.changed()
		return
	}
	target := Channel{
		ID: ch.ID, Name: ch.Name, Kind: ch.Kind, URL: rawURL, Secret: secret,
		MsgFormat: ch.MsgFormat, AtAll: ch.AtAll,
	}
	if !merge && len(logs) == 1 && logs[0].RunID != "" && d.actionBuilder != nil {
		target.Actions = d.actionBuilder(ActionRequest{
			ChannelID: ch.ID, ChannelKind: ch.Kind, ChannelSecret: secret,
			ConfigID: logs[0].ConfigID, RunID: logs[0].RunID, Event: logs[0].Event,
		})
	}

	title, body := logs[0].Title, logs[0].Body
	if len(logs) > 1 {
		title, body = mergeDeferredMessages(logs)
	}
	attempts := maxAttemptsOf(logs)
	for {
		// 同渠道限流：取得令牌后才发起 HTTP 请求；等待期间不消耗尝试次数
		if !d.waitRateToken(chID) {
			return // 已停止：保持当前状态（pending/retrying/deferred），下次启动续发
		}
		attempts++
		ctx, cancel := context.WithTimeout(context.Background(), d.sendTimeout)
		res, sendErr := Send(ctx, target, title, body, d.pluginSender())
		cancel()
		rec := NotifyReceipt{HTTPStatus: res.Status, ResponseSummary: res.ResponseSummary, DurationMS: res.DurationMS}
		if sendErr == nil {
			if uerr := updateAll("success", attempts, "", rec); uerr != nil {
				slog.Error("更新通知记录失败", "channel", ch.Name, "err", uerr)
			}
			slog.Info("通知发送成功", "channel", ch.Name, "provider", res.Provider, "status", res.Status, "duration_ms", res.DurationMS, "attempts", attempts, "merged", len(logs))
			d.changed()
			return
		}
		msg := sendErr.Error()
		if len([]rune(msg)) > 300 {
			msg = string([]rune(msg)[:300]) + "…"
		}
		if !IsRetryable(sendErr) || attempts >= d.maxAttempts {
			if uerr := updateAll("failed", attempts, msg, rec); uerr != nil {
				slog.Error("更新通知记录失败", "channel", ch.Name, "err", uerr)
			}
			slog.Error("通知发送失败", "channel", ch.Name, "attempts", attempts, "err", msg, "merged", len(logs))
			d.changed()
			return
		}
		// 可重试错误：记录 retrying 状态并退避等待
		if uerr := updateAll("retrying", attempts, msg, rec); uerr != nil {
			slog.Error("更新通知记录失败", "channel", ch.Name, "err", uerr)
		}
		slog.Warn("通知发送失败，准备重试", "channel", ch.Name, "attempt", attempts, "err", msg, "merged", len(logs))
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

func maxAttemptsOf(logs []model.NotifyLog) int {
	m := 0
	for _, l := range logs {
		if l.Attempts > m {
			m = l.Attempts
		}
	}
	return m
}

// Notify 根据通知规则把事件分发到匹配的渠道，写入待发送记录；返回本次入队的渠道数量。
// 规则解析顺序：配置级规则（config_id=ev.ConfigID）→ 全局规则（config_id=""）→ 内置默认（仅失败必发）。
// 规则启用但未指定渠道（ChannelIDs 为空）时，发送到全部已启用渠道。
// 静默时段（notify_quiet_hours）内：仅 run_failed 立即发送，其余事件以 deferred 入队并记录 not_before。
func (d *Dispatcher) Notify(ev Event) int {
	if d == nil || d.store == nil {
		return 0
	}
	nowTS := d.timeNow()
	if ev.Time.IsZero() {
		ev.Time = nowTS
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
	// 静默时段判定：非失败类事件暂缓到窗口结束
	status, notBefore := "pending", ""
	if qh, ok := activeQuietHours(d.store.GetSetting); ok && qh.ActiveAt(nowTS) && !immediateDuringQuiet(ev.Type) {
		status = "deferred"
		notBefore = formatNotifyTime(qh.EndAfter(nowTS))
		slog.Info("静默时段内通知暂缓发送", "config", ev.ConfigID, "event", ev.Type, "notBefore", notBefore)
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
			Event: ev.Type, Title: title, Body: body, Status: status, NotBefore: notBefore,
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

// RetryLog 手动重发一条记录：重置为 pending 并立即唤醒 worker（不受静默时段限制）。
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
