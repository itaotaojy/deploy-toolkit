package remotebot

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/gitsync"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

const (
	defaultUserInterval = 10 * time.Second
	defaultBotPerMinute = 60
)

type botRuntime struct {
	bot      model.IMBot
	provider Provider
	cancel   context.CancelFunc
}

type pendingRun struct {
	botID  string
	logID  string
	msg    IncomingMessage
	action string // 客户端操作名（deploy / restart / upload / build），用于结果卡片标题
}

// Manager 管理所有远程机器人：连接生命周期、指令解析校验、触发流水线与结果回复。
// 远程指令名称与客户端「执行」区操作一致：部署 / 重启 / 上传 / 打包 / 停止。
type Manager struct {
	Store *store.Store
	// Trigger 触发一次客户端操作：action 为 deploy / restart / upload / build，
	// branch 仅 deploy / build 有效，trigger 为运行记录的触发来源（如 feishu_bot）。
	Trigger func(action, configID, branch, trigger string) (runID string, err error)
	// StopRun 立即停止指定运行并返回是否成功（同客户端「停止」按钮）；未注入时「停止」指令不可用。
	StopRun func(runID string) bool
	Emit    func(events.UiEvent)

	HTTPClient         *http.Client
	FeishuBaseURL      string
	DingTalkAPIBaseURL string
	Factories          map[string]Factory
	Now                func() time.Time
	UserInterval       time.Duration
	BotPerMinute       int

	reloadMu sync.Mutex
	mu       sync.Mutex
	running  map[string]*botRuntime
	pending  map[string]pendingRun
	rateUser map[string]time.Time
	rateBot  map[string][]time.Time
}

// NewManager 创建远程机器人管理器。trigger 需接收 (action, configID, branch, trigger)。
func NewManager(s *store.Store, trigger func(action, configID, branch, trigger string) (string, error)) *Manager {
	return &Manager{
		Store:      s,
		Trigger:    trigger,
		running:    map[string]*botRuntime{},
		pending:    map[string]pendingRun{},
		rateUser:   map[string]time.Time{},
		rateBot:    map[string][]time.Time{},
		Now:        time.Now,
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) options() ProviderOptions {
	hc := m.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return ProviderOptions{HTTPClient: hc, FeishuBaseURL: m.FeishuBaseURL, DingTalkAPIBaseURL: m.DingTalkAPIBaseURL}
}

func (m *Manager) emit(e events.UiEvent) {
	if m.Emit != nil && e != nil {
		m.Emit(e)
	}
}

// Start 启动所有已启用的机器人，清理过期数据，并恢复上次进程遗留的 accepted 指令记录。
// 恢复扫描在启动机器人之前同步完成，避免刚受理的新指令被误判为重启遗留；补发通知在连接建立后异步进行。
func (m *Manager) Start() {
	if m.Store == nil {
		return
	}
	go m.Store.CleanupIMData()
	notices := m.recoverPendingLogs()
	m.Reload()
	if len(notices) > 0 {
		go m.sendRecoveryNotices(notices)
	}
}

// recoveryNotice 是重启恢复后需要向原会话补发的结果通知。
type recoveryNotice struct {
	log   model.IMCommandLog
	reply ReplyMessage
}

// sendRecoveryNotices 在机器人连接建立后尽力补发恢复通知；发送失败仅记日志。
func (m *Manager) sendRecoveryNotices(notices []recoveryNotice) {
	for _, n := range notices {
		rt := m.runtimeFor(n.log.BotID)
		if rt == nil {
			continue
		}
		to := IncomingMessage{Provider: n.log.Provider, ChatID: n.log.ChatID, ChatType: n.log.ChatType, SenderID: n.log.SenderID, SenderName: n.log.SenderName, MessageID: n.log.MessageID, EventID: n.log.EventID, Addressed: true}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		m.sendReply(ctx, rt, to, n.reply)
		cancel()
	}
}

// recoverPendingLogs 应用重启后扫描仍处于 accepted 的指令记录：
//   - 关联运行已结束（成功/失败/取消）：补全指令记录状态，并尽力向原会话补发结果；
//   - 关联运行仍标记 running 或记录丢失：进程重启后不可能还有活跃构建，标记为 interrupted 并尽力通知。
func (m *Manager) recoverPendingLogs() []recoveryNotice {
	logs, err := m.Store.ListPendingIMCommandLogs()
	if err != nil {
		slog.Warn("扫描待恢复远程指令记录失败", "err", err)
		return nil
	}
	var notices []recoveryNotice
	for i := range logs {
		l := logs[i]
		verb := commandVerb(l.Command)
		status := "interrupted"
		errMsg := ""
		reply := ReplyMessage{Title: fmt.Sprintf("⚠️ %s任务已中断", verb), Text: fmt.Sprintf("应用重启导致上次%s任务状态丢失，请重新发送指令。", verb), Tone: "error"}
		if strings.TrimSpace(l.RunID) != "" {
			if run, rerr := m.Store.GetRun(l.RunID); rerr == nil && run != nil {
				cfg := m.configByID(l.ConfigID)
				display := "未知配置"
				if cfg != nil {
					display = cfg.Name
					if acs, _ := m.Store.ListIMBotConfigs(l.BotID); len(acs) > 0 {
						for _, ac := range acs {
							if ac.ConfigID == cfg.ID && ac.Alias != "" {
								display = ac.Alias
								break
							}
						}
					}
				}
				switch run.Status {
				case "running":
					// 进程刚启动，不可能还有存活的构建任务：结束该运行并标记中断。
					_ = m.Store.FinishRun(run.ID, false, "应用重启，任务已中断")
					errMsg = "应用重启，任务已中断"
					reply = ReplyMessage{Title: fmt.Sprintf("⚠️ %s已中断：%s", verb, display), Text: fmt.Sprintf("⚠️ %s已中断：%s\n应用重启，运行 ID：%s 的任务已中断，请重新发送「%s 配置名」。", verb, display, run.ID, verb), Tone: "error"}
				default:
					ok := run.Status == "success"
					status = "completed_fail"
					if ok {
						status = "completed_ok"
					}
					if isCancelledResult(run.Summary) {
						status = "cancelled"
					}
					duration := formatDuration(run.StartedAt, run.FinishedAt, m.now())
					title := fmt.Sprintf("❌ %s失败：%s", verb, display)
					tone := "error"
					if status == "completed_ok" {
						title = fmt.Sprintf("✅ %s成功：%s", verb, display)
						tone = "success"
					} else if status == "cancelled" {
						title = fmt.Sprintf("⏹ 已停止：%s", display)
					}
					body := title + "\n" + resultDetail(run.Branch, run.CommitSHA, run.ID, duration, run.Summary)
					reply = ReplyMessage{Title: title, Text: body, Tone: tone}
					if !ok && status != "cancelled" {
						errMsg = truncate(strings.TrimSpace(run.Summary), 500)
					}
				}
			} else {
				errMsg = "关联的运行记录不存在"
				reply = ReplyMessage{Title: fmt.Sprintf("⚠️ %s任务已中断", verb), Text: fmt.Sprintf("找不到运行 ID：%s 的记录（应用可能已重启），请重新发送指令。", l.RunID), Tone: "error"}
			}
		} else {
			errMsg = "未关联运行记录"
		}
		_ = m.Store.UpdateIMCommandLog(l.ID, status, l.RunID, errMsg, reply.Text, model.Now())
		notices = append(notices, recoveryNotice{log: l, reply: reply})
	}
	return notices
}

func (m *Manager) configByID(configID string) *model.DeployConfig {
	cfgs, err := m.Store.ListConfigs()
	if err != nil {
		return nil
	}
	for i := range cfgs {
		if cfgs[i].ID == configID {
			c := cfgs[i]
			return &c
		}
	}
	return nil
}

// Reload 按最新配置重启全部机器人（停掉旧的，再启动已启用的）。
func (m *Manager) Reload() {
	if m.Store == nil {
		return
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.stopAll()
	bots, err := m.Store.ListIMBots()
	if err != nil {
		slog.Error("读取远程机器人列表失败", "err", err)
		return
	}
	for _, b := range bots {
		if !b.Enabled {
			continue
		}
		m.startBot(b)
	}
}

// Stop 停止所有机器人连接（保留启用状态，下次启动自动重连）。
func (m *Manager) Stop() {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.stopAll()
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.stopBot(id)
	}
}

// stopBot 停止单个机器人连接并更新为已停用状态。
func (m *Manager) stopBot(botID string) {
	m.mu.Lock()
	rt := m.running[botID]
	delete(m.running, botID)
	m.mu.Unlock()
	if rt == nil {
		return
	}
	if rt.cancel != nil {
		rt.cancel()
	}
	rt.provider.Stop()
	if m.Store != nil {
		_ = m.Store.UpdateIMBotStatus(rt.bot.ID, "disabled", "", "")
		m.emit(events.RemoteBotStatus{BotID: rt.bot.ID, Status: "disabled"})
	}
}

// ReloadBot 只重连指定机器人（按最新配置启动或停用），不影响其他机器人。
func (m *Manager) ReloadBot(botID string) {
	if m.Store == nil || botID == "" {
		return
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.stopBot(botID)
	bot, err := m.Store.GetIMBot(botID)
	if err != nil || bot == nil {
		if err != nil {
			slog.Warn("读取远程机器人失败", "bot", botID, "err", err)
		}
		return
	}
	if bot.Enabled {
		m.startBot(*bot)
	}
}

func (m *Manager) factoryFor(provider string) Factory {
	if m.Factories != nil {
		if f, ok := m.Factories[provider]; ok && f != nil {
			return f
		}
	}
	switch provider {
	case "feishu":
		return NewFeishuProvider
	case "dingtalk":
		return NewDingTalkProvider
	default:
		return nil
	}
}

func (m *Manager) startBot(bot model.IMBot) {
	setErr := func(msg string) {
		_ = m.Store.UpdateIMBotStatus(bot.ID, "error", msg, "")
		m.emit(events.RemoteBotStatus{BotID: bot.ID, Status: "error", LastError: msg})
	}
	factory := m.factoryFor(bot.Provider)
	if factory == nil {
		setErr("不支持的机器人平台：" + bot.Provider)
		return
	}
	secrets, err := m.Store.GetIMBotSecrets(bot.ID)
	if err != nil {
		setErr("读取机器人凭据失败: " + err.Error())
		return
	}
	if verr := validateBotConfig(bot, secrets); verr != nil {
		setErr(verr.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt := &botRuntime{bot: bot, cancel: cancel}
	onStatus := func(status, errMsg string) {
		m.mu.Lock()
		cur := m.running[bot.ID]
		m.mu.Unlock()
		if cur != rt {
			return
		}
		connectedAt := ""
		if status == "connected" {
			connectedAt = model.Now()
		}
		if err := m.Store.UpdateIMBotStatus(bot.ID, status, errMsg, connectedAt); err != nil {
			slog.Warn("更新机器人在线状态失败", "bot", bot.ID, "err", err)
		}
		m.emit(events.RemoteBotStatus{BotID: bot.ID, Status: status, LastError: errMsg, LastConnectedAt: connectedAt})
	}
	rt.provider = factory(bot, secrets, m.options())
	// 支持卡片快捷按钮回调的平台（当前仅飞书长连接）注册处理器；钉钉未实现该接口。
	if recv, ok := rt.provider.(CardActionReceiver); ok {
		recv.SetCardActionHandler(func(req CardActionRequest) CardActionResponse {
			return m.handleCardAction(bot.ID, req)
		})
	}
	m.mu.Lock()
	m.running[bot.ID] = rt
	m.mu.Unlock()
	_ = m.Store.UpdateIMBotStatus(bot.ID, "connecting", "", "")
	m.emit(events.RemoteBotStatus{BotID: bot.ID, Status: "connecting"})
	onMessage := func(msg IncomingMessage) {
		if msg.Provider == "" {
			msg.Provider = bot.Provider
		}
		m.handleIncoming(ctx, rt, msg)
	}
	if err := rt.provider.Start(ctx, onMessage, onStatus); err != nil {
		cancel()
		m.mu.Lock()
		delete(m.running, bot.ID)
		m.mu.Unlock()
		setErr("连接失败: " + err.Error())
	}
}

func validateBotConfig(bot model.IMBot, secrets map[string]string) error {
	switch bot.Provider {
	case "feishu":
		if strings.TrimSpace(secrets["app_id"]) == "" || strings.TrimSpace(secrets["app_secret"]) == "" {
			return fmt.Errorf("请填写 App ID 和 App Secret")
		}
	case "dingtalk":
		if strings.TrimSpace(secrets["client_id"]) == "" || strings.TrimSpace(secrets["client_secret"]) == "" {
			return fmt.Errorf("请填写 Client ID 和 Client Secret")
		}
		if strings.TrimSpace(secrets["robot_code"]) == "" {
			return fmt.Errorf("请填写 RobotCode")
		}
	default:
		return fmt.Errorf("不支持的机器人平台：%s", bot.Provider)
	}
	return nil
}

// TestBot 校验凭据并测试平台连通性，结果通过 RemoteBotTestResult 事件回传。
func (m *Manager) TestBot(botID string) {
	bot, err := m.Store.GetIMBot(botID)
	if err != nil {
		m.emit(events.RemoteBotTestResult{BotID: botID, OK: false, Err: "读取机器人失败: " + err.Error()})
		return
	}
	fail := func(msg string) {
		m.emit(events.RemoteBotTestResult{BotID: botID, OK: false, Err: msg})
	}
	factory := m.factoryFor(bot.Provider)
	if factory == nil {
		fail("不支持的机器人平台：" + bot.Provider)
		return
	}
	secrets, err := m.Store.GetIMBotSecrets(botID)
	if err != nil {
		fail("读取机器人凭据失败: " + err.Error())
		return
	}
	if err := validateBotConfig(*bot, secrets); err != nil {
		fail(err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	p := factory(*bot, secrets, m.options())
	// 临时实例不建立长连接，仅校验凭据。
	if err := p.TestConnection(ctx); err != nil {
		fail(err.Error())
		return
	}
	m.emit(events.RemoteBotTestResult{BotID: botID, OK: true})
}

func (m *Manager) runtimeFor(botID string) *botRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running[botID]
}

// handleIncoming 异步处理单条消息，避免阻塞平台事件回调线程（3 秒响应窗口）。
func (m *Manager) handleIncoming(parent context.Context, rt *botRuntime, msg IncomingMessage) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("处理远程指令 panic", "bot", rt.bot.ID, "panic", r)
			}
		}()
		if parent.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m.handleMessage(ctx, rt, msg)
	}()
}

func logBase(bot model.IMBot, msg IncomingMessage) *model.IMCommandLog {
	raw := strings.TrimSpace(msg.Text)
	return &model.IMCommandLog{
		BotID:      bot.ID,
		BotName:    bot.Name,
		Provider:   bot.Provider,
		ChatID:     msg.ChatID,
		ChatType:   msg.ChatType,
		SenderID:   msg.SenderID,
		SenderName: msg.SenderName,
		MessageID:  msg.MessageID,
		EventID:    msg.EventID,
		RawText:    raw,
	}
}

func (m *Manager) sendReply(ctx context.Context, rt *botRuntime, to IncomingMessage, reply ReplyMessage) {
	if err := rt.provider.SendReply(ctx, to, reply); err != nil {
		slog.Warn("远程机器人回复失败", "bot", rt.bot.ID, "err", err)
	}
}

// replyRejected 记录并回复一条拒绝/错误指令。
func (m *Manager) replyRejected(ctx context.Context, rt *botRuntime, msg IncomingMessage, cmd Command, logID, configID, errMsg string) {
	reply := ReplyMessage{Title: "无法执行", Text: errMsg, Tone: "error"}
	if logID == "" {
		l := logBase(rt.bot, msg)
		l.Command = cmd.Name
		l.Args = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(msg.Text), cmd.Name))
		l.ConfigID = configID
		l.Status = "rejected"
		l.Error = errMsg
		l.Reply = errMsg
		l.FinishedAt = model.Now()
		if err := m.Store.InsertIMCommandLog(l); err != nil {
			slog.Warn("写入远程指令记录失败", "err", err)
		}
	} else {
		_ = m.Store.UpdateIMCommandLog(logID, "rejected", "", errMsg, errMsg, model.Now())
	}
	m.sendReply(ctx, rt, msg, reply)
}

func (m *Manager) handleMessage(ctx context.Context, rt *botRuntime, msg IncomingMessage) {
	bot := rt.bot
	if msg.ChatType == "group" && !msg.Addressed {
		return
	}
	raw := strings.TrimSpace(msg.Text)
	if raw == "" {
		return
	}
	dedupKey := msg.EventID
	if dedupKey == "" {
		dedupKey = msg.MessageID
	}
	if dedupKey != "" {
		ok, err := m.Store.ClaimIMEvent(bot.Provider, dedupKey)
		if err != nil {
			slog.Warn("事件去重写入失败", "err", err)
		} else if !ok {
			l := logBase(bot, msg)
			l.Status = "duplicate"
			l.Command = "duplicate"
			l.FinishedAt = model.Now()
			_ = m.Store.InsertIMCommandLog(l)
			return
		}
	}
	cmd, perr := ParseCommand(raw)
	if perr != nil {
		name := cmd.Name
		if name == "" {
			name = "unknown"
		}
		m.replyRejected(ctx, rt, msg, Command{Name: name}, "", "", perr.Error())
		return
	}
	switch cmd.Name {
	case "help":
		m.sendReply(ctx, rt, msg, helpReply())
	case "list":
		m.sendReply(ctx, rt, msg, m.listReply(bot))
	case "status":
		reply := m.statusReply(ctx, rt, msg, cmd)
		m.sendReply(ctx, rt, msg, reply)
	case "build", "deploy", "restart", "upload":
		m.handleRun(ctx, rt, msg, raw, cmd)
	case "stop":
		m.handleStop(ctx, rt, msg, raw, cmd)
	case "logs":
		m.handleLogs(ctx, rt, msg, raw, cmd)
	}
}

// helpReply 远程指令帮助。指令名称与客户端详情页「执行」区的操作名称完全一致。
func helpReply() ReplyMessage {
	text := strings.Join([]string{
		"指令名称与客户端「执行」区操作一致（发送时名称与配置名之间留一个空格）：",
		"- `打包 <配置或别名> [分支]`：仅本地构建，不上传不重启，无需配置产物与目标主机；分支可省略，或用 `分支=release/1.2` 指定",
		"- `部署 <配置或别名> [分支]`：完整部署（构建 → 上传 → 重启），需要配置产物与目标主机",
		"- `上传 <配置或别名>`：仅上传已有产物，不构建、不重启，需要配置产物与目标主机",
		"- `重启 <配置或别名>`：仅执行上传后命令，不构建、不上传，需要配置产物与目标主机",
		"- `停止 <配置或别名>`：立即停止该配置正在运行的任务（旧写法「取消」仍可用）",
		"",
		"辅助指令：",
		"- `日志 <配置或别名>`：查看该配置最近一次运行的日志尾部",
		"- `状态 [配置或别名]`：查看最近一次或指定配置的运行状态",
		"- `列表`：查看可触发的配置与默认分支",
		"- `帮助`：查看本说明",
		"示例：`打包 demo`、`部署 demo release/1.2`、`上传 demo`、`重启 demo`、`停止 demo`、`日志 demo`",
	}, "\n")
	return ReplyMessage{Title: "远程指令帮助", Text: text, Tone: "info"}
}

func (m *Manager) authorizedConfigs(bot model.IMBot) ([]model.IMBotConfig, map[string]model.DeployConfig) {
	all, err := m.Store.ListConfigs()
	if err != nil {
		slog.Warn("读取部署配置失败", "err", err)
		return nil, map[string]model.DeployConfig{}
	}
	byID := make(map[string]model.DeployConfig, len(all))
	for _, c := range all {
		byID[c.ID] = c
	}
	list, err := m.Store.ListIMBotConfigs(bot.ID)
	if err != nil {
		slog.Warn("读取机器人授权配置失败", "err", err)
		return nil, byID
	}
	out := make([]model.IMBotConfig, 0, len(list))
	for _, ac := range list {
		if !ac.Enabled {
			continue
		}
		if _, ok := byID[ac.ConfigID]; !ok {
			continue
		}
		out = append(out, ac)
	}
	return out, byID
}

func (m *Manager) listReply(bot model.IMBot) ReplyMessage {
	auths, _ := m.authorizedConfigs(bot)
	if len(auths) == 0 {
		return ReplyMessage{Title: "可触发的配置", Text: "当前机器人未授权任何配置，请联系管理员在设置页添加。", Tone: "info"}
	}
	lines := []string{"当前机器人可触发的配置："}
	for _, ac := range auths {
		label := ac.ConfigName
		if ac.Alias != "" {
			label = ac.Alias + "（配置：" + ac.ConfigName + "）"
		}
		line := "- " + label
		if ac.GitEnabled {
			br := ac.GitBranch
			if br == "" {
				br = "main"
			}
			line += " · 默认分支：" + br
			if ac.GitAllowBranch {
				line += " · 可指定分支"
			}
		} else {
			line += " · Git 同步未启用"
		}
		lines = append(lines, line)
	}
	lines = append(lines, "发送：打包/部署/上传/重启/停止 <配置或别名>，详细用法发送「帮助」")
	return ReplyMessage{Title: "可触发的配置", Text: strings.Join(lines, "\n"), Tone: "info"}
}

func (m *Manager) resolveConfig(bot model.IMBot, arg string) (model.IMBotConfig, model.DeployConfig, string) {
	arg = strings.TrimSpace(arg)
	auths, byID := m.authorizedConfigs(bot)
	for _, ac := range auths {
		if strings.EqualFold(strings.TrimSpace(ac.Alias), arg) && strings.TrimSpace(ac.Alias) != "" {
			return ac, byID[ac.ConfigID], ""
		}
	}
	for _, ac := range auths {
		c := byID[ac.ConfigID]
		if strings.EqualFold(strings.TrimSpace(ac.ConfigName), arg) || strings.EqualFold(strings.TrimSpace(c.Name), arg) {
			return ac, c, ""
		}
	}
	for _, c := range byID {
		if strings.EqualFold(strings.TrimSpace(c.Name), arg) {
			return model.IMBotConfig{}, model.DeployConfig{}, fmt.Sprintf("配置「%s」未授权给本机器人，可发送「列表」查看可触发的配置。", arg)
		}
	}
	return model.IMBotConfig{}, model.DeployConfig{}, fmt.Sprintf("未找到配置「%s」，发送「列表」查看可触发的配置。", arg)
}

func (m *Manager) statusReply(ctx context.Context, rt *botRuntime, msg IncomingMessage, cmd Command) ReplyMessage {
	_ = ctx
	bot := rt.bot
	if cmd.ConfigArg != "" {
		_, cfg, errMsg := m.resolveConfig(bot, cmd.ConfigArg)
		if errMsg != "" {
			return ReplyMessage{Title: "配置状态", Text: errMsg, Tone: "error"}
		}
		runs, _ := m.Store.ListRunsByConfig(cfg.ID, 1)
		if len(runs) == 0 {
			return ReplyMessage{Title: "配置状态", Text: fmt.Sprintf("配置「%s」暂无运行记录。", cfg.Name), Tone: "info"}
		}
		return ReplyMessage{Title: "配置状态", Text: formatRunStatus(cfg.Name, runs[0]), Tone: runTone(runs[0].Status)}
	}
	auths, _ := m.authorizedConfigs(bot)
	if len(auths) == 0 {
		return ReplyMessage{Title: "运行状态", Text: "当前机器人未授权任何配置。", Tone: "info"}
	}
	lines := []string{}
	for _, ac := range auths {
		runs, _ := m.Store.ListRunsByConfig(ac.ConfigID, 1)
		name := ac.ConfigName
		if ac.Alias != "" {
			name = ac.Alias
		}
		if len(runs) == 0 {
			lines = append(lines, fmt.Sprintf("- %s：暂无运行记录", name))
			continue
		}
		r := runs[0]
		lines = append(lines, fmt.Sprintf("- %s：%s · 运行 ID：%s · %s", name, statusLabel(r.Status), r.ID, r.StartedAt))
	}
	return ReplyMessage{Title: "运行状态", Text: strings.Join(lines, "\n"), Tone: "info"}
}

func statusLabel(status string) string {
	switch status {
	case "running":
		return "运行中"
	case "success":
		return "成功"
	case "fail":
		return "失败"
	case "cancelled":
		return "已取消"
	default:
		return status
	}
}

func runTone(status string) string {
	switch status {
	case "running":
		return "info"
	case "success":
		return "success"
	default:
		return "error"
	}
}

func formatRunStatus(name string, r model.DeployRun) string {
	lines := []string{
		fmt.Sprintf("配置：%s", name),
		"状态：" + statusLabel(r.Status),
	}
	if r.Branch != "" {
		lines = append(lines, "分支："+r.Branch)
	}
	if r.CommitSHA != "" {
		lines = append(lines, "提交："+shortSHA(r.CommitSHA))
	}
	lines = append(lines, "运行 ID："+r.ID, "开始："+r.StartedAt)
	if r.FinishedAt != "" {
		lines = append(lines, "结束："+r.FinishedAt)
	}
	if r.Summary != "" {
		lines = append(lines, "摘要："+truncate(strings.TrimSpace(r.Summary), 500))
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) allowRate(botID, senderID string) bool {
	now := m.now()
	userInterval := m.UserInterval
	if userInterval <= 0 {
		userInterval = defaultUserInterval
	}
	limit := m.BotPerMinute
	if limit <= 0 {
		limit = defaultBotPerMinute
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := botID + "|" + senderID
	if last, ok := m.rateUser[key]; ok && now.Sub(last) < userInterval {
		return false
	}
	windowStart := now.Add(-time.Minute)
	arr := m.rateBot[botID]
	kept := arr[:0]
	for _, t := range arr {
		if t.After(windowStart) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		m.rateBot[botID] = kept
		return false
	}
	m.rateUser[key] = now
	m.rateBot[botID] = append(kept, now)
	return true
}

func containsFold(list []string, v string) bool {
	v = strings.TrimSpace(v)
	for _, s := range list {
		if strings.TrimSpace(s) == v && v != "" {
			return true
		}
	}
	return false
}

// checkAccess 校验用户/群白名单；未授权时直接回复拒绝并返回 false。
func (m *Manager) checkAccess(ctx context.Context, rt *botRuntime, msg IncomingMessage, cmd Command) bool {
	bot := rt.bot
	if msg.ChatType == "group" {
		if !bot.AllowAll && !containsFold(bot.AllowedChats, msg.ChatID) {
			m.replyRejected(ctx, rt, msg, cmd, "", "", "当前群未授权触发打包，请联系管理员添加。")
			return false
		}
		return true
	}
	if !bot.AllowAll && !containsFold(bot.AllowedUsers, msg.SenderID) {
		m.replyRejected(ctx, rt, msg, cmd, "", "", "你还没有权限触发打包，请联系管理员把你的账号加入该机器人的允许名单。")
		return false
	}
	return true
}

// commandArgs 取原始指令去掉首词后的参数文本（用于审计记录）。
func commandArgs(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) <= 1 {
		return ""
	}
	rest := strings.TrimSpace(raw)
	if idx := strings.Index(rest, fields[0]); idx >= 0 {
		rest = rest[idx+len(fields[0]):]
	}
	// 去掉可能残留的 @机器人 占位
	rest = strings.TrimSpace(mentionTokenRe.ReplaceAllString(rest, " "))
	return strings.TrimSpace(rest)
}

// handleRun 处理「部署 / 重启 / 上传 / 打包」指令；返回是否已成功受理并触发对应操作。
// 指令名与客户端操作名一致；打包/部署支持指定分支，重启/上传不支持分支。
func (m *Manager) handleRun(ctx context.Context, rt *botRuntime, msg IncomingMessage, raw string, cmd Command) bool {
	bot := rt.bot
	verb := commandVerb(cmd.Name)
	if !m.checkAccess(ctx, rt, msg, cmd) {
		return false
	}
	if !m.allowRate(bot.ID, msg.SenderID) {
		m.replyRejected(ctx, rt, msg, cmd, "", "", "指令过于频繁，请 10 秒后再试。")
		return false
	}
	ac, cfg, errMsg := m.resolveConfig(bot, cmd.ConfigArg)
	if errMsg != "" {
		m.replyRejected(ctx, rt, msg, cmd, "", "", errMsg)
		return false
	}
	branch := ""
	if cmd.BranchSpecified {
		if err := gitsync.ValidateBranch(cmd.Branch); err != nil {
			m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, "分支名不合法，请使用如 main、release/1.2 的分支名。")
			return false
		}
		if !cfg.GitEnabled {
			m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, fmt.Sprintf("配置「%s」未启用 Git 同步，不支持指定分支。", cmd.ConfigArg))
			return false
		}
		if !cfg.GitAllowBranchOverride {
			m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, fmt.Sprintf("配置「%s」不允许通过指令指定分支，请直接发送「%s 配置名」使用默认分支。", cmd.ConfigArg, verb))
			return false
		}
		branch = cmd.Branch
	}
	// 同一配置仅允许一个运行中的任务。
	if runs, err := m.Store.ListRunsByConfig(cfg.ID, 30); err == nil {
		for _, r := range runs {
			if r.Status == "running" {
				m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, fmt.Sprintf("配置「%s」正在运行（运行 ID：%s），请等待完成后再试。", cmd.ConfigArg, r.ID))
				return false
			}
		}
	}
	// 先写入 accepted 记录；触发流水线后补齐 run_id。
	l := logBase(bot, msg)
	l.Command = cmd.Name
	l.Args = commandArgs(raw)
	l.ConfigID = cfg.ID
	l.Branch = branch
	if l.Branch == "" {
		l.Branch = cfg.GitBranch
	}
	l.Status = "accepted"
	if err := m.Store.InsertIMCommandLog(l); err != nil {
		slog.Warn("写入远程指令记录失败", "err", err)
	}
	if m.Trigger == nil {
		m.replyRejected(ctx, rt, msg, cmd, l.ID, cfg.ID, "机器人暂时不可用，请稍后重试或查看应用日志。")
		return false
	}
	runID, err := m.Trigger(cmd.Name, cfg.ID, branch, bot.Provider+"_bot")
	if err != nil {
		msgErr := fmt.Sprintf("触发%s失败：%s", verb, err.Error())
		m.replyRejected(ctx, rt, msg, cmd, l.ID, cfg.ID, msgErr)
		return false
	}
	if runID == "" {
		m.replyRejected(ctx, rt, msg, cmd, l.ID, cfg.ID, "机器人暂时不可用，请稍后重试或查看应用日志。")
		return false
	}
	// 先登记 pending，防止极快完成的运行在记录补齐 run_id 前触发 OnRunFinished。
	m.mu.Lock()
	m.pending[runID] = pendingRun{botID: bot.ID, logID: l.ID, msg: msg, action: cmd.Name}
	m.mu.Unlock()
	display := cmd.ConfigArg
	if ac.Alias != "" {
		display = ac.Alias
	}
	// 分支信息只对会做 Git 同步的打包 / 部署有意义。
	branchLine := ""
	if cmd.Name == "build" || cmd.Name == "deploy" {
		if cmd.BranchSpecified {
			branchLine = fmt.Sprintf("分支：%s（指令指定）\n", branch)
		} else if cfg.GitEnabled {
			def := cfg.GitBranch
			if def == "" {
				def = "main"
			}
			branchLine = fmt.Sprintf("分支：%s（配置默认）\n", def)
		} else {
			branchLine = "Git 同步：未启用（使用本地工作区）\n"
		}
	}
	ack := fmt.Sprintf("⏳ 已受理%s：%s（配置：%s）\n%s运行 ID：%s\n任务已开始，完成后会在本会话回复结果。", verb, display, cfg.Name, branchLine, runID)
	_ = m.Store.UpdateIMCommandLog(l.ID, "accepted", runID, "", ack, "")
	m.sendReply(ctx, rt, msg, ReplyMessage{Title: "已受理" + verb, Text: ack, Tone: "info"})
	m.emit(events.DeployStarted{RunID: runID, ConfigID: cfg.ID})
	return true
}

// handleStop 处理「停止 <配置或别名>」（旧写法「取消」兼容）：立即停止该配置当前运行中的任务。
// 不受用户频率限制（刚发起任务后可立即停止）。
func (m *Manager) handleStop(ctx context.Context, rt *botRuntime, msg IncomingMessage, raw string, cmd Command) {
	bot := rt.bot
	if !m.checkAccess(ctx, rt, msg, cmd) {
		return
	}
	ac, cfg, errMsg := m.resolveConfig(bot, cmd.ConfigArg)
	if errMsg != "" {
		m.replyRejected(ctx, rt, msg, cmd, "", "", errMsg)
		return
	}
	var runningRun *model.DeployRun
	if runs, err := m.Store.ListRunsByConfig(cfg.ID, 30); err == nil {
		for i := range runs {
			if runs[i].Status == "running" {
				runningRun = &runs[i]
				break
			}
		}
	}
	if runningRun == nil {
		m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, fmt.Sprintf("配置「%s」当前没有运行中的任务。", cmd.ConfigArg))
		return
	}
	if m.StopRun == nil || !m.StopRun(runningRun.ID) {
		m.replyRejected(ctx, rt, msg, cmd, "", cfg.ID, fmt.Sprintf("运行已结束或暂时无法停止（运行 ID：%s）。", runningRun.ID))
		return
	}
	display := cmd.ConfigArg
	if ac.Alias != "" {
		display = ac.Alias
	}
	text := fmt.Sprintf("⏹ 已停止：%s（配置：%s）\n运行 ID：%s\n任务已中止，结果会在原任务会话回复。", display, cfg.Name, runningRun.ID)
	l := logBase(bot, msg)
	l.Command = "stop"
	l.Args = commandArgs(raw)
	l.ConfigID = cfg.ID
	l.RunID = runningRun.ID
	l.Branch = runningRun.Branch
	l.Status = "completed_ok"
	l.Reply = text
	l.FinishedAt = model.Now()
	if err := m.Store.InsertIMCommandLog(l); err != nil {
		slog.Warn("写入远程指令记录失败", "err", err)
	}
	m.sendReply(ctx, rt, msg, ReplyMessage{Title: "已停止", Text: text, Tone: "info"})
}

// handleLogs 处理「日志 <配置或别名>」：返回该配置最近一次运行的日志尾部。
func (m *Manager) handleLogs(ctx context.Context, rt *botRuntime, msg IncomingMessage, raw string, cmd Command) {
	_ = raw
	bot := rt.bot
	if !m.checkAccess(ctx, rt, msg, cmd) {
		return
	}
	ac, cfg, errMsg := m.resolveConfig(bot, cmd.ConfigArg)
	if errMsg != "" {
		m.replyRejected(ctx, rt, msg, cmd, "", "", errMsg)
		return
	}
	display := cmd.ConfigArg
	if ac.Alias != "" {
		display = ac.Alias
	}
	m.sendReply(ctx, rt, msg, m.buildLogsReply(&cfg, display))
}

// buildLogsReply 构造最近一次运行的日志尾部回复（命令行与卡片按钮共用）。
func (m *Manager) buildLogsReply(cfg *model.DeployConfig, display string) ReplyMessage {
	if cfg == nil {
		return ReplyMessage{Title: "运行日志", Text: "配置不存在。", Tone: "error"}
	}
	runs, _ := m.Store.ListRunsByConfig(cfg.ID, 1)
	if len(runs) == 0 {
		return ReplyMessage{Title: "运行日志 · " + display, Text: fmt.Sprintf("配置「%s」暂无运行记录。", cfg.Name), Tone: "info"}
	}
	r := runs[0]
	head := []string{
		fmt.Sprintf("配置：%s（%s）", cfg.Name, display),
		"状态：" + statusLabel(r.Status),
	}
	if r.Branch != "" {
		head = append(head, "分支："+r.Branch)
	}
	if r.CommitSHA != "" {
		head = append(head, "提交："+shortSHA(r.CommitSHA))
	}
	head = append(head, "运行 ID："+r.ID, "开始："+r.StartedAt)
	if strings.TrimSpace(r.LogPath) == "" {
		head = append(head, "", "日志：日志文件不存在或已被清理。")
		return ReplyMessage{Title: "运行日志 · " + display, Text: strings.Join(head, "\n"), Tone: "info"}
	}
	tail, err := readLogTail(r.LogPath, 20)
	if err != nil || strings.TrimSpace(tail) == "" {
		reason := "日志文件不存在或已被清理。"
		if err != nil && !os.IsNotExist(err) {
			reason = "读取日志失败：" + sanitizeErr(err.Error())
		}
		head = append(head, "", "日志："+reason)
		return ReplyMessage{Title: "运行日志 · " + display, Text: strings.Join(head, "\n"), Tone: "info"}
	}
	head = append(head, "", "日志尾部（最近 20 行）：", "```\n"+tail+"\n```")
	return ReplyMessage{Title: "运行日志 · " + display, Text: strings.Join(head, "\n"), Tone: "info"}
}

// handleCardAction 处理飞书结果卡片上的快捷按钮点击（card.action.trigger 长连接回调）。
// 飞书要求 3 秒内响应，因此这里只做权限校验并立即返回 toast，实际发消息/触发流水线放到 goroutine。
func (m *Manager) handleCardAction(botID string, req CardActionRequest) CardActionResponse {
	fail := func(msg string) CardActionResponse { return CardActionResponse{Toast: msg, ToastType: "error"} }
	rt := m.runtimeFor(botID)
	if rt == nil {
		return fail("机器人未连接，请稍后重试")
	}
	bot := rt.bot
	if !bot.AllowAll && !containsFold(bot.AllowedUsers, req.OpenID) && !containsFold(bot.AllowedChats, req.ChatID) {
		return fail("你还没有权限操作该机器人")
	}
	cfg, alias, ok := m.authorizedConfigByID(bot, req.ConfigID)
	if !ok {
		return fail("该配置已删除或未授权给本机器人")
	}
	display := cfg.Name
	if alias != "" {
		display = alias
	}
	chatType := "p2p"
	if containsFold(bot.AllowedChats, req.ChatID) {
		chatType = "group"
	}
	switch req.Action {
	case "logs":
		msg := IncomingMessage{Provider: bot.Provider, ChatID: req.ChatID, ChatType: chatType, SenderID: req.OpenID, SenderName: req.OpenID, MessageID: req.MessageID, EventID: req.MessageID, Text: "[卡片] 查看日志 " + display, Addressed: true}
		reply := m.buildLogsReply(cfg, display)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			l := logBase(bot, msg)
			l.Command, l.ConfigID, l.Status, l.Reply, l.FinishedAt = "logs", cfg.ID, "completed_ok", reply.Text, model.Now()
			if req.RunID != "" {
				l.RunID = req.RunID
			}
			if err := m.Store.InsertIMCommandLog(l); err != nil {
				slog.Warn("写入远程指令记录失败", "err", err)
			}
			m.sendReply(ctx, rt, msg, reply)
		}()
		return CardActionResponse{Toast: "已发送最新运行日志", ToastType: "success"}
	case "rebuild":
		// 卡片快捷按钮「打包」：与文字指令「打包 <配置>」等价（操作名称与客户端一致）。
		raw := "打包 " + cfg.Name
		msg := IncomingMessage{Provider: bot.Provider, ChatID: req.ChatID, ChatType: chatType, SenderID: req.OpenID, SenderName: req.OpenID, MessageID: req.MessageID, EventID: req.MessageID, Text: raw, Addressed: true}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			m.handleRun(ctx, rt, msg, raw, Command{Name: "build", ConfigArg: cfg.Name})
		}()
		return CardActionResponse{Toast: "已提交打包，请查看会话回复", ToastType: "success"}
	default:
		return fail("暂不支持该操作")
	}
}

// authorizedConfigByID 按配置 ID 校验机器人授权并返回配置与别名。
func (m *Manager) authorizedConfigByID(bot model.IMBot, configID string) (*model.DeployConfig, string, bool) {
	acList, err := m.Store.ListIMBotConfigs(bot.ID)
	if err != nil {
		return nil, "", false
	}
	alias, allowed := "", false
	for _, ac := range acList {
		if ac.ConfigID == configID && ac.Enabled {
			alias, allowed = ac.Alias, true
			break
		}
	}
	if !allowed {
		return nil, "", false
	}
	cfgs, err := m.Store.ListConfigs()
	if err != nil {
		return nil, "", false
	}
	for i := range cfgs {
		if cfgs[i].ID == configID {
			c := cfgs[i]
			return &c, alias, true
		}
	}
	return nil, "", false
}

// OnRunFinished 流水线完成回调：回复来源会话并更新指令记录。
func (m *Manager) OnRunFinished(runID string, ok bool, config *model.DeployConfig, result string) {
	if m.Store == nil || m.Trigger == nil {
		return
	}
	if run, err := m.Store.GetRun(runID); err != nil || run == nil || !strings.HasSuffix(run.Trigger, "_bot") {
		return
	}
	var pend pendingRun
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		p, found := m.pending[runID]
		m.mu.Unlock()
		if found {
			pend = p
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pend.botID == "" {
		// 桌面/服务重启后内存映射丢失：仅更新记录状态，不再回复。
		if l, err := m.Store.FindIMCommandLogByRun(runID); err == nil && l != nil {
			status := "completed_fail"
			if ok {
				status = "completed_ok"
			}
			_ = m.Store.UpdateIMCommandLog(l.ID, status, runID, summarizeErr(ok, result), "", model.Now())
		}
		return
	}
	m.mu.Lock()
	delete(m.pending, runID)
	rt := m.running[pend.botID]
	m.mu.Unlock()

	status := "completed_fail"
	if ok {
		status = "completed_ok"
	}
	if isCancelledResult(result) {
		status = "cancelled"
	}
	run, _ := m.Store.GetRun(runID)
	branch := ""
	commit := ""
	duration := ""
	if run != nil {
		branch = run.Branch
		commit = run.CommitSHA
		duration = formatDuration(run.StartedAt, run.FinishedAt, m.now())
	}
	if branch != "" {
		_ = m.Store.UpdateIMCommandLogBranch(pend.logID, branch)
	}
	configName := ""
	if config != nil {
		configName = config.Name
	}
	alias := m.aliasOf(pend.botID, configName)
	display := configName
	if alias != "" {
		display = alias
	}
	var reply ReplyMessage
	action := pend.action
	if action == "" {
		action = "build" // 兼容旧版本登记的 pending
	}
	verb := commandVerb(action)
	switch status {
	case "completed_ok":
		title := fmt.Sprintf("✅ %s成功：%s（配置：%s）", verb, display, configName)
		reply = ReplyMessage{Title: title, Text: title + "\n" + resultDetail(branch, commit, runID, duration, result), Tone: "success"}
	case "cancelled":
		title := fmt.Sprintf("⏹ 已停止：%s（配置：%s）", display, configName)
		reply = ReplyMessage{Title: title, Text: title + "\n" + resultDetail(branch, commit, runID, duration, result), Tone: "error"}
	default:
		title := fmt.Sprintf("❌ %s失败：%s（配置：%s）", verb, display, configName)
		reply = ReplyMessage{Title: title, Text: title + "\n" + resultDetail(branch, commit, runID, duration, result), Tone: "error"}
	}
	// 结果卡片快捷按钮：飞书渲染为长连接回调按钮；钉钉忽略（不支持，见 ReplyAction 注释）。
	// 按钮名称同样使用客户端操作名：「查看日志」对应详情页「查看日志」，「打包」对应详情页「打包」。
	if config != nil && config.ID != "" {
		reply.Actions = []ReplyAction{
			{Key: "logs", Label: "查看日志", ConfigID: config.ID, RunID: runID},
			{Key: "rebuild", Label: "打包", ConfigID: config.ID, RunID: runID},
		}
	}
	errMsg := ""
	if status != "completed_ok" {
		errMsg = truncate(strings.TrimSpace(result), 500)
	}
	_ = m.Store.UpdateIMCommandLog(pend.logID, status, runID, errMsg, reply.Text, model.Now())
	if rt != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		m.sendReply(ctx, rt, pend.msg, reply)
	}
}

func (m *Manager) aliasOf(botID, configName string) string {
	list, err := m.Store.ListIMBotConfigs(botID)
	if err != nil {
		return ""
	}
	for _, ac := range list {
		if strings.EqualFold(ac.ConfigName, configName) || (ac.Alias != "" && strings.EqualFold(ac.Alias, configName)) {
			if ac.Alias != "" && strings.EqualFold(ac.ConfigName, configName) {
				return ac.Alias
			}
		}
	}
	return ""
}

func summarizeErr(ok bool, result string) string {
	if ok {
		return ""
	}
	return truncate(strings.TrimSpace(result), 500)
}

func isCancelledResult(result string) bool {
	r := strings.TrimSpace(result)
	return strings.Contains(r, "已取消") || strings.Contains(r, "已中止") || strings.Contains(r, "被用户中止") || strings.Contains(r, "已停止")
}

func resultDetail(branch, commit, runID, duration, result string) string {
	lines := []string{}
	if branch != "" {
		lines = append(lines, "分支："+branch)
	}
	if commit != "" {
		if len(lines) > 0 {
			lines[len(lines)-1] += " · 提交：" + shortSHA(commit)
		} else {
			lines = append(lines, "提交："+shortSHA(commit))
		}
	}
	lines = append(lines, "运行 ID："+runID)
	if duration != "" {
		lines = append(lines, "耗时："+duration)
	}
	summary := strings.TrimSpace(result)
	if summary != "" {
		lines = append(lines, "摘要："+truncate(summary, 1000))
	}
	return strings.Join(lines, "\n")
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func formatDuration(startedAt, finishedAt string, now time.Time) string {
	const layout = "2006-01-02 15:04:05"
	start, err := time.ParseInLocation(layout, startedAt, time.Local)
	if err != nil {
		return ""
	}
	end := now
	if finishedAt != "" {
		if t, err := time.ParseInLocation(layout, finishedAt, time.Local); err == nil {
			end = t
		}
	}
	d := end.Sub(start)
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%d 秒", sec)
	}
	return fmt.Sprintf("%d 分 %d 秒", sec/60, sec%60)
}

// OnConnectivityLost 供适配器在连接异常时由 onStatus 更新；保留占位保证接口清晰。
func (m *Manager) OnConnectivityLost(botID, errMsg string) {
	if m.Store != nil {
		_ = m.Store.UpdateIMBotStatus(botID, "error", errMsg, "")
	}
	m.emit(events.RemoteBotStatus{BotID: botID, Status: "error", LastError: errMsg})
}
