// Package inbound 实现本机入站回调 HTTP 服务（T-N-10）：
//   - POST /callbacks/notify            通用入站通知（外部系统告警 → 通知中心 + 桌面通知）
//   - POST /callbacks/im/{channel_id}   IM 卡片按钮回调（取消运行 / 重新部署 / 打开日志页）
//
// 仅监听回环地址 127.0.0.1，默认关闭；由设置 inbound_enabled / inbound_port 控制，
// 启动时及设置保存后由 backend 调用 Reload 启停监听。
package inbound

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/store"
)

const (
	SettingEnabled   = "inbound_enabled"
	SettingPort      = "inbound_port"
	SettingSecret    = "inbound_secret"
	SettingPublicURL = "inbound_public_url" // 卡片按钮使用的对外可达地址（反向代理/公网 HTTPS），留空回退 http://127.0.0.1:<port>

	ListenHost  = "127.0.0.1"
	DefaultPort = "8787"

	HeaderTimestamp = "X-DTK-Timestamp"
	HeaderSignature = "X-DTK-Signature"

	// TimestampSkew 允许的请求时间戳偏差（秒）。
	TimestampSkew = 300
	// MaxActionTTL IM 回调 action token 的最长有效期（秒）。
	MaxActionTTL = 7 * 24 * 3600

	// ChannelID / ChannelName 入站消息在通知记录中的渠道标识与展示名。
	ChannelID   = "inbound"
	ChannelName = "入站通知"

	ActionCancelRun = "cancel_run"
	ActionRedeploy  = "redeploy"
	ActionViewLog   = "view_log"

	maxNotifyBody = 64 << 10
	maxIMBody     = 16 << 10
	maxTitleRunes = 120
	maxTextRunes  = 4000
)

// Deps 入站服务依赖。
type Deps struct {
	Store *store.Store
	Pipe  *pipeline.Deps // 可为 nil（仅测试通知端点时）；提供运行取消与事件通道
	// TriggerDeploy 由 backend 注入：按配置 ID 重新发起部署并返回新 runID。
	TriggerDeploy func(configID string) (runID string, err error)
	// OnChange 通知记录写入后回调（用于刷新通知记录 UI）；可为 nil。
	OnChange func()
}

// Server 入站回调 HTTP 服务（可反复 Reload 启停/切换端口）。
type Server struct {
	deps Deps

	mu   sync.Mutex
	srv  *http.Server
	ln   net.Listener
	addr string
	used map[string]int64 // 已使用的一次性 action token（hex）→ 过期 Unix 秒
	now  func() time.Time
}

// New 创建入站服务（不立即监听，需调用 Reload）。
func New(deps Deps) *Server {
	return &Server{deps: deps, used: map[string]int64{}, now: time.Now}
}

// ParsePort 校验监听端口字符串：1–65535 的整数。
func ParsePort(s string) (int, error) {
	s = strings.TrimSpace(s)
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("端口应为 1–65535 的整数")
	}
	return n, nil
}

// GenerateSecret 生成 32 字节随机密钥（64 位 hex）。
func GenerateSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成入站密钥失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// SignBody 计算请求体签名：sha256=<hex(HMAC-SHA256(secret, body))>。
func SignBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyBodySignature 校验时间戳窗口与签名；返回错误码（invalid_signature / timestamp_out_of_range）或 nil。
func VerifyBodySignature(secret, tsHeader, sigHeader string, body []byte, now time.Time) error {
	ts, err := strconv.ParseInt(strings.TrimSpace(tsHeader), 10, 64)
	if err != nil {
		return errors.New("timestamp_out_of_range")
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if diff > TimestampSkew {
		return errors.New("timestamp_out_of_range")
	}
	want := SignBody(secret, body)
	if !hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(sigHeader))), []byte(want)) {
		return errors.New("invalid_signature")
	}
	return nil
}

// ActionToken 计算 IM 回调的一次性 action token。
// token = hex(HMAC-SHA256(secret, channelID + "\n" + runID + "\n" + action + "\n" + expires))。
func ActionToken(secret, channelID, runID, action string, expires int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%s\n%s\n%s\n%d", channelID, runID, action, expires)))
	return hex.EncodeToString(mac.Sum(nil))
}

// Reload 按当前设置启停/重启监听；返回监听失败原因（同时记录日志）。
func (s *Server) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var enabled bool
	var portStr, secret string
	if s.deps.Store != nil {
		if v, err := s.deps.Store.GetSetting(SettingEnabled); err == nil && v == "1" {
			enabled = true
		}
		portStr, _ = s.deps.Store.GetSetting(SettingPort)
		secret, _ = s.deps.Store.GetSetting(SettingSecret)
	}
	if !enabled {
		s.stopLocked()
		s.emitStatus(false, "", "")
		return nil
	}
	if strings.TrimSpace(portStr) == "" {
		portStr = DefaultPort
	}
	port, err := ParsePort(portStr)
	if err != nil {
		s.stopLocked()
		s.emitStatus(true, "", err.Error())
		return err
	}
	addr := net.JoinHostPort(ListenHost, strconv.Itoa(port))
	if s.srv != nil && s.addr == addr {
		s.emitStatus(true, s.addr, "")
		return nil
	}
	s.stopLocked()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		msg := fmt.Sprintf("监听 %s 失败: %v", addr, err)
		slog.Error("入站回调监听失败", "addr", addr, "err", err)
		s.emitStatus(true, "", msg)
		return errors.New(msg)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	s.srv = srv
	s.ln = ln
	s.addr = addr
	go func(srv *http.Server) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("入站回调服务退出", "addr", addr, "err", err)
		}
	}(srv)
	if strings.TrimSpace(secret) == "" {
		slog.Warn("入站回调已监听但尚未生成入站密钥，/callbacks/notify 将拒绝请求", "addr", addr)
	}
	slog.Info("入站回调已监听", "addr", addr)
	s.emitStatus(true, addr, "")
	return nil
}

// Stop 停止监听（后台停机时调用）。
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Server) stopLocked() {
	if s.srv == nil {
		s.addr = ""
		return
	}
	srv := s.srv
	s.srv = nil
	s.ln = nil
	s.addr = ""
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		_ = srv.Shutdown(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		_ = srv.Close()
	}
}

// Addr 返回当前监听地址（未监听为空）。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Server) emitStatus(enabled bool, addr, errMsg string) {
	if s.deps.Pipe == nil || s.deps.Pipe.Evt == nil {
		return
	}
	select {
	case s.deps.Pipe.Evt <- events.InboundStatus{Enabled: enabled, Addr: addr, Err: errMsg}:
	default:
	}
}

func (s *Server) timeNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Handler 返回 HTTP 处理器（测试可直接用 httptest 挂载）。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

// ---------- HTTP 入口 ----------

type apiResp map[string]any

func writeJSON(w http.ResponseWriter, code int, v apiResp) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errCode string) {
	writeJSON(w, code, apiResp{"ok": false, "error": errCode})
}

// imResponder 根据请求方式返回 JSON（POST API）或 HTML（GET 卡片按钮直达浏览器）。
type imResponder struct {
	w    http.ResponseWriter
	html bool
}

func (r imResponder) ok(v apiResp) {
	if !r.html {
		writeJSON(r.w, http.StatusOK, v)
		return
	}
	r.page(http.StatusOK, v)
}

func (r imResponder) fail(code int, errCode string) {
	r.failWith(code, errCode, "")
}

func (r imResponder) failWith(code int, errCode, msg string) {
	if msg == "" {
		msg = imErrorText(errCode)
	}
	v := apiResp{"ok": false, "error": errCode, "message": msg}
	if !r.html {
		writeJSON(r.w, code, v)
		return
	}
	r.page(code, v)
}

func (r imResponder) page(code int, v apiResp) {
	msg, _ := v["message"].(string)
	ok, _ := v["ok"].(bool)
	title := "操作成功"
	if !ok {
		title = "操作未完成"
		if msg == "" {
			msg, _ = v["error"].(string)
		}
	}
	if msg == "" {
		msg = "请求已处理"
	}
	r.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	r.w.Header().Set("Cache-Control", "no-store")
	r.w.WriteHeader(code)
	fmt.Fprintf(r.w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Deploy Toolkit · %s</title><style>body{font-family:system-ui,-apple-system,"Microsoft YaHei",sans-serif;background:#f5f6f8;color:#1f2329;margin:0;padding:32px}main{max-width:560px;margin:0 auto;background:#fff;border-radius:12px;padding:24px;box-shadow:0 2px 12px rgba(0,0,0,.08)}h1{font-size:18px;margin:0 0 12px}p{font-size:14px;line-height:1.6;word-break:break-all;margin:0}</style></head><body><main><h1>%s</h1><p>%s</p></main></body></html>`,
		title, html.EscapeString(title), html.EscapeString(msg))
}

func imErrorText(code string) string {
	switch code {
	case "channel_not_found":
		return "通知渠道不存在"
	case "secret_not_configured":
		return "未配置入站密钥或渠道加签密钥"
	case "invalid_token":
		return "动作链接无效或签名不匹配"
	case "token_expired":
		return "动作链接已过期，请重新触发通知"
	case "token_used":
		return "该动作已执行过，链接已失效"
	case "action_not_allowed":
		return "不支持的动作"
	case "missing_fields":
		return "缺少必要参数"
	case "run_not_active":
		return "该运行已结束，无需取消"
	case "run_not_found":
		return "运行记录不存在"
	case "deploy_failed":
		return "重新部署失败，请查看桌面端日志"
	case "trigger_unavailable", "pipeline_unavailable":
		return "当前未启用后台调度，无法执行该动作"
	default:
		return code
	}
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/callbacks/im/") {
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET, POST")
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		s.handleIM(w, r, strings.TrimPrefix(path, "/callbacks/im/"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	switch {
	case path == "/callbacks/notify" || strings.HasPrefix(path, "/callbacks/notify/"):
		s.handleNotify(w, r)
	default:
		writeErr(w, http.StatusNotFound, "not_found")
	}
}

// ---------- 通用入站通知 ----------

type notifyReq struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	Level string `json:"level"`
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxNotifyBody+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body")
		return
	}
	if len(body) > maxNotifyBody {
		writeErr(w, http.StatusRequestEntityTooLarge, "body_too_large")
		return
	}
	var secret string
	if s.deps.Store != nil {
		secret, _ = s.deps.Store.GetSetting(SettingSecret)
	}
	if strings.TrimSpace(secret) == "" {
		slog.Warn("入站通知被拒绝：未配置入站密钥")
		writeErr(w, http.StatusServiceUnavailable, "secret_not_configured")
		return
	}
	if err := VerifyBodySignature(secret, r.Header.Get(HeaderTimestamp), r.Header.Get(HeaderSignature), body, s.timeNow()); err != nil {
		slog.Warn("入站通知验签失败", "err", err)
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	var req notifyReq
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	title := strings.TrimSpace(req.Title)
	text := strings.TrimSpace(req.Text)
	if title == "" && text == "" {
		writeErr(w, http.StatusBadRequest, "title_or_text_required")
		return
	}
	if title == "" {
		title = "外部通知"
	}
	if len([]rune(title)) > maxTitleRunes {
		title = string([]rune(title)[:maxTitleRunes])
	}
	if len([]rune(text)) > maxTextRunes {
		text = string([]rune(text)[:maxTextRunes])
	}
	level := strings.ToLower(strings.TrimSpace(req.Level))
	switch level {
	case "", "info":
		level = "info"
	case "warn", "warning":
		level = "warn"
	case "error":
		level = "error"
	default:
		writeErr(w, http.StatusBadRequest, "invalid_level")
		return
	}
	logEntry := &model.NotifyLog{
		ChannelID:   ChannelID,
		ChannelName: ChannelName,
		Event:       notify.EventInboundMessage,
		Title:       title,
		Body:        text,
		Status:      "success",
		Attempts:    1,
	}
	if s.deps.Store != nil {
		if err := s.deps.Store.CreateNotifyLog(logEntry); err != nil {
			slog.Error("写入入站通知记录失败", "err", err)
			writeErr(w, http.StatusInternalServerError, "store_failed")
			return
		}
	}
	if s.deps.OnChange != nil {
		s.deps.OnChange()
	}
	if s.deps.Pipe != nil && s.deps.Pipe.Evt != nil {
		select {
		case s.deps.Pipe.Evt <- events.InboundNotify{Title: title, Text: text, Level: level, LogID: logEntry.ID}:
		default:
		}
	}
	slog.Info("接收通用入站通知", "title", title, "level", level, "id", logEntry.ID)
	writeJSON(w, http.StatusOK, apiResp{"ok": true, "id": logEntry.ID})
}

// ---------- IM 卡片回调 ----------

type imReq struct {
	Action  string `json:"action"`
	RunID   string `json:"run_id"`
	Expires int64  `json:"expires"`
	Token   string `json:"token"`
}

func validAction(a string) bool {
	return a == ActionCancelRun || a == ActionRedeploy || a == ActionViewLog
}

func (s *Server) handleIM(w http.ResponseWriter, r *http.Request, channelID string) {
	channelID = strings.TrimSpace(channelID)
	resp := imResponder{w: w, html: r.Method == http.MethodGet}
	if channelID == "" || strings.Contains(channelID, "/") {
		resp.fail(http.StatusNotFound, "not_found")
		return
	}
	var req imReq
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		req.Action = q.Get("action")
		req.RunID = q.Get("run_id")
		req.Token = q.Get("token")
		req.Expires, _ = strconv.ParseInt(strings.TrimSpace(q.Get("expires")), 10, 64)
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxIMBody+1))
		if err != nil {
			resp.fail(http.StatusBadRequest, "bad_body")
			return
		}
		if len(body) > maxIMBody {
			resp.fail(http.StatusRequestEntityTooLarge, "body_too_large")
			return
		}
		if err := json.Unmarshal(body, &req); err != nil {
			resp.fail(http.StatusBadRequest, "invalid_json")
			return
		}
	}
	req.Action = strings.TrimSpace(req.Action)
	req.RunID = strings.TrimSpace(req.RunID)
	req.Token = strings.ToLower(strings.TrimSpace(req.Token))
	if !validAction(req.Action) {
		slog.Warn("IM 回调被拒绝：动作不在白名单", "channel", channelID, "action", req.Action)
		resp.fail(http.StatusBadRequest, "action_not_allowed")
		return
	}
	if req.RunID == "" || req.Expires <= 0 || req.Token == "" {
		resp.fail(http.StatusBadRequest, "missing_fields")
		return
	}
	nowUnix := s.timeNow().Unix()
	if nowUnix > req.Expires {
		slog.Warn("IM 回调被拒绝：token 已过期", "channel", channelID, "action", req.Action, "run", req.RunID)
		resp.fail(http.StatusGone, "token_expired")
		return
	}
	if req.Expires > nowUnix+MaxActionTTL {
		resp.fail(http.StatusBadRequest, "expires_too_far")
		return
	}
	secret, errCode := s.signingKey(channelID)
	if errCode != "" {
		slog.Warn("IM 回调被拒绝", "channel", channelID, "reason", errCode)
		switch errCode {
		case "channel_not_found":
			resp.fail(http.StatusNotFound, errCode)
		default:
			resp.fail(http.StatusServiceUnavailable, errCode)
		}
		return
	}
	wantHex := ActionToken(secret, channelID, req.RunID, req.Action, req.Expires)
	got, derr := hex.DecodeString(req.Token)
	want, _ := hex.DecodeString(wantHex)
	if derr != nil || !hmac.Equal(got, want) {
		slog.Warn("IM 回调验签失败", "channel", channelID, "action", req.Action, "run", req.RunID)
		resp.fail(http.StatusUnauthorized, "invalid_token")
		return
	}
	// 一次性：同一 token 只能成功消费一次（重复提交拒绝）。
	s.mu.Lock()
	for k, exp := range s.used {
		if exp < nowUnix {
			delete(s.used, k)
		}
	}
	if _, seen := s.used[req.Token]; seen {
		s.mu.Unlock()
		slog.Warn("IM 回调被拒绝：token 已使用", "channel", channelID, "action", req.Action, "run", req.RunID)
		resp.fail(http.StatusConflict, "token_used")
		return
	}
	s.used[req.Token] = req.Expires
	s.mu.Unlock()

	switch req.Action {
	case ActionCancelRun:
		if s.deps.Pipe == nil {
			resp.fail(http.StatusServiceUnavailable, "pipeline_unavailable")
			return
		}
		stopped := s.deps.Pipe.StopRun(req.RunID)
		slog.Info("IM 回调动作", "channel", channelID, "action", req.Action, "run", req.RunID, "stopped", stopped)
		if !stopped {
			resp.fail(http.StatusConflict, "run_not_active")
			return
		}
		resp.ok(apiResp{"ok": true, "action": req.Action, "message": "已请求取消运行 " + shortID(req.RunID)})

	case ActionRedeploy:
		run, errCode, err := s.lookupRun(req.RunID)
		if errCode != "" {
			if err != nil {
				slog.Error("IM 回调读取运行记录失败", "run", req.RunID, "err", err)
				resp.fail(http.StatusInternalServerError, "store_failed")
			} else {
				resp.fail(http.StatusNotFound, errCode)
			}
			return
		}
		if s.deps.TriggerDeploy == nil {
			resp.fail(http.StatusServiceUnavailable, "trigger_unavailable")
			return
		}
		newRunID, terr := s.deps.TriggerDeploy(run.ConfigID)
		slog.Info("IM 回调动作", "channel", channelID, "action", req.Action, "run", req.RunID, "config", run.ConfigID, "new_run", newRunID, "err", terr)
		if terr != nil {
			resp.failWith(http.StatusInternalServerError, "deploy_failed", terr.Error())
			return
		}
		resp.ok(apiResp{"ok": true, "action": req.Action, "run_id": newRunID, "message": "已重新部署 " + shortID(newRunID)})

	case ActionViewLog:
		run, errCode, err := s.lookupRun(req.RunID)
		if errCode != "" {
			if err != nil {
				slog.Error("IM 回调读取运行记录失败", "run", req.RunID, "err", err)
				resp.fail(http.StatusInternalServerError, "store_failed")
				return
			}
			resp.fail(http.StatusNotFound, errCode)
			return
		}
		logPath := run.LogPath
		if logPath == "" && s.deps.Pipe != nil && s.deps.Pipe.RunsDir != "" {
			logPath = filepath.Join(s.deps.Pipe.RunsDir, run.ID+".log")
		}
		opened := false
		if s.deps.Pipe != nil && s.deps.Pipe.Evt != nil {
			select {
			case s.deps.Pipe.Evt <- events.OpenRunLog{ConfigID: run.ConfigID, RunID: run.ID}:
				opened = true
			default:
			}
		}
		msg := "日志文件：" + logPath
		if opened {
			msg = "已在界面打开运行日志；日志文件：" + logPath
		}
		slog.Info("IM 回调动作", "channel", channelID, "action", req.Action, "run", req.RunID, "log_path", logPath)
		resp.ok(apiResp{"ok": true, "action": req.Action, "log_path": logPath, "message": msg})
	}
}

// signingKey 取 token 校验密钥：优先渠道加签密钥，否则回退全局入站密钥。
func (s *Server) signingKey(channelID string) (string, string) {
	if s.deps.Store == nil {
		return "", "secret_not_configured"
	}
	ch, err := s.deps.Store.GetNotifyChannel(channelID)
	if err != nil || ch == nil {
		return "", "channel_not_found"
	}
	if _, sec, e := s.deps.Store.GetNotifyChannelSecret(channelID); e == nil && strings.TrimSpace(sec) != "" {
		return sec, ""
	}
	if v, e := s.deps.Store.GetSetting(SettingSecret); e == nil && strings.TrimSpace(v) != "" {
		return v, ""
	}
	return "", "secret_not_configured"
}

func (s *Server) lookupRun(runID string) (*model.DeployRun, string, error) {
	if s.deps.Store == nil {
		return nil, "run_not_found", nil
	}
	run, err := s.deps.Store.GetRun(runID)
	if err != nil {
		return nil, "", err
	}
	if run == nil {
		return nil, "run_not_found", nil
	}
	return run, "", nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
