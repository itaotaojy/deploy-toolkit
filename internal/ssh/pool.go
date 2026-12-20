// Package ssh SSH 连接池与远程命令执行（golang.org/x/crypto/ssh）。
//
// 设计：
// - 按 host id 缓存 *ssh.Client（复用连接）；exec/SFTP 各自开独立 channel。
// - 连接超时 10s（可配）；keepalive 30s（可配）。
// - 密码 / 私钥(+passphrase) 原生认证；凭据绝不写入日志。
// 对应 Rust 版 src/ssh/mod.rs。
//
// Java 视角对照：Pool 用 mutex + map 缓存连接，类似带锁的连接池；
// Exec 内部用 channel 等待命令结束，再用 time.After 做超时取消。
package ssh

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"

	"golang.org/x/crypto/ssh"
)

// ExecResult 远程命令执行结果。
type ExecResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// Pool SSH 客户端连接池。
type Pool struct {
	mu         sync.Mutex
	clients    map[string]*ssh.Client
	knownHosts string
	keepAlive  int64
	stopKeep   map[string]context.CancelFunc
}

// NewPool 按 known_hosts 文件路径创建连接池。
func NewPool(knownHosts string) *Pool {
	return &Pool{
		clients:    map[string]*ssh.Client{},
		knownHosts: knownHosts,
		stopKeep:   map[string]context.CancelFunc{},
	}
}

// Get 取已缓存连接；没有则新建。缓存连接先做保活探测，失败则重建。
func (p *Pool) Get(s *store.Store, host *model.Host, insecure bool) (*ssh.Client, error) {
	p.mu.Lock()
	if c, ok := p.clients[host.ID]; ok {
		p.mu.Unlock()
		if alive(c) {
			return c, nil
		}
		slog.Debug("缓存连接失效，将重建", "host", host.Name)
		p.mu.Lock()
		delete(p.clients, host.ID)
		if stop, ok := p.stopKeep[host.ID]; ok {
			stop()
			delete(p.stopKeep, host.ID)
		}
	}
	p.mu.Unlock()

	c, err := p.connect(s, host, insecure)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.clients[host.ID] = c
	p.mu.Unlock()
	return c, nil
}

func alive(c *ssh.Client) bool {
	if c == nil {
		return false
	}
	_, _, err := c.SendRequest("keepalive@global", false, nil)
	return err == nil
}

// buildAuth 根据主机认证方式与明文凭据构造 SSH 认证方法。
// 正式连接（凭据来自数据库）和表单直连测试（凭据来自输入框）共用这一份逻辑。
func buildAuth(host *model.Host, password, passphrase string) ([]ssh.AuthMethod, error) {
	switch host.AuthType {
	case "private_key":
		path := trimSpace(host.PrivateKeyPath)
		if path == "" {
			return nil, fmt.Errorf("主机 %s 配置为私钥认证但未填写私钥路径", host.Name)
		}
		keyBytes, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("加载私钥失败 path=%s: %w", path, err)
		}
		var signer ssh.Signer
		if passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(keyBytes)
		}
		if err != nil {
			return nil, fmt.Errorf("解析私钥失败 path=%s: %w", path, err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		if password == "" {
			return nil, fmt.Errorf("主机 %s 未填写密码，请填写后再试", host.Name)
		}
		return []ssh.AuthMethod{ssh.Password(password)}, nil
	}
}

// connect 新建连接并认证。耗时与失败原因全部落盘。
func (p *Pool) connect(s *store.Store, host *model.Host, insecure bool) (*ssh.Client, error) {
	started := time.Now()

	keepaliveSecs, _ := s.GetSettingInt64("keepalive_secs", 30)
	keepaliveSecs = clamp(keepaliveSecs, 1, 600)
	timeoutSecs, _ := s.GetSettingInt64("connect_timeout_secs", 10)
	timeoutSecs = clamp(timeoutSecs, 1, 120)
	timeout := time.Duration(timeoutSecs) * time.Second

	tofu := &tofu{path: p.knownHosts, insecure: insecure}

	cred, err := s.GetCredential(host.ID)
	if err != nil {
		return nil, fmt.Errorf("读取凭据失败 host=%s: %w", host.Name, err)
	}

	// 凭据表中的字段是可空指针：nil 统一按空字符串处理，再交给 buildAuth 组装认证方法。
	var password, passphrase string
	if cred.Password != nil {
		password = *cred.Password
	}
	if cred.Passphrase != nil {
		passphrase = *cred.Passphrase
	}
	auth, err := buildAuth(host, password, passphrase)
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(host.Host, strconv.FormatInt(host.Port, 10))
	cfg := &ssh.ClientConfig{
		User:            host.Username,
		Auth:            auth,
		HostKeyCallback: tofu.callback(host.Host, uint32(host.Port)),
		Timeout:         timeout,
		ClientVersion:   "SSH-2.0-deploy-toolkit",
	}

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.Dial("tcp", addr)
	if err != nil {
		msg := fmt.Sprintf("SSH 连接失败 %s:%d: %v", host.Host, host.Port, err)
		slog.Error(msg)
		return nil, fmt.Errorf("%s", msg)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		msg := fmt.Sprintf("SSH 认证/握手失败 %s:%d: %v", host.Host, host.Port, err)
		slog.Error(msg)
		return nil, fmt.Errorf("%s", msg)
	}
	client := ssh.NewClient(c, chans, reqs)

	ctx, stop := context.WithCancel(context.Background())
	p.mu.Lock()
	p.stopKeep[host.ID] = stop
	p.mu.Unlock()
	go keepAlive(client, ctx, keepaliveSecs)

	slog.Info("SSH 连接成功", "host", host.Name, "addr", addr, "auth", host.AuthType,
		"ms", time.Since(started).Milliseconds())
	return client, nil
}

func keepAlive(c *ssh.Client, ctx context.Context, secs int64) {
	t := time.NewTicker(time.Duration(secs) * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, _, err := c.SendRequest("keepalive@global", false, nil); err != nil {
				slog.Debug("keepalive 失败，连接已断开", "err", err)
				_ = c.Close()
				return
			}
		}
	}
}

// PrepareCommand 把命令包装成与手动 SSH 登录一致的执行环境。
// - 默认用 bash -lc 走登录 shell，加载 /etc/profile 与用户 profile 中的 PATH/JAVA_HOME。
// - 可选在命令前注入环境变量前缀（如 export JAVA_HOME=...; export PATH=...）。
func PrepareCommand(s *store.Store, command string) string {
	prefix, _ := s.GetSetting("remote_env_prefix")
	loginShellRaw, _ := s.GetSetting("remote_login_shell")
	loginShell := loginShellRaw != "0"
	body := command
	if trimSpace(prefix) != "" {
		body = prefix + "; " + command
	}
	if loginShell {
		// 单引号包裹整条命令，内部单引号转义为 '\''
		return fmt.Sprintf("bash -lc '%s'", shellSingleQuote(body))
	}
	return body
}

// Exec 执行远程命令。超时默认 120s；stdout/stderr 全量返回。
func (p *Pool) Exec(s *store.Store, host *model.Host, command string, timeoutSecs uint64, insecure bool) (*ExecResult, error) {
	started := time.Now()
	client, err := p.Get(s, host, insecure)
	if err != nil {
		return nil, err
	}
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("打开 channel 失败 host=%s: %w", host.Name, err)
	}
	defer session.Close()

	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr

	type execOut struct {
		code int
		err  error
	}
	outCh := make(chan execOut, 1)
	go func() {
		err := session.Run(command)
		code := 0
		if exitErr, ok := err.(*ssh.ExitError); ok {
			code = exitErr.ExitStatus()
		} else if err != nil {
			outCh <- execOut{-1, err}
			return
		}
		outCh <- execOut{code, nil}
	}()

	timeout := time.Duration(timeoutSecs) * time.Second
	select {
	case o := <-outCh:
		if o.err != nil {
			return nil, fmt.Errorf("exec 请求失败 host=%s: %w", host.Name, o.err)
		}
		slog.Debug("exec 完成", "host", host.Name, "exit", o.code,
			"ms", time.Since(started).Milliseconds(), "cmd", command)
		return &ExecResult{ExitCode: o.code, Stdout: stdout.String(), Stderr: stderr.String()}, nil
	case <-time.After(timeout):
		_ = session.Close()
		return nil, fmt.Errorf("远程命令超时(%ds) host=%s: %s", timeoutSecs, host.Name, command)
	}
}

// TestHost 测试连通性：连接 + 认证 + echo ok。
func (p *Pool) TestHost(s *store.Store, host *model.Host, insecure bool) (string, error) {
	res, err := p.Exec(s, host, "echo ok", 15, insecure)
	if err != nil {
		return "", err
	}
	if res.ExitCode == 0 && trimSpace(res.Stdout) == "ok" {
		return fmt.Sprintf("连接正常 %s:%d", host.Host, host.Port), nil
	}
	return "", fmt.Errorf("echo 校验异常 exit=%d stdout=%q stderr=%q",
		res.ExitCode, trimSpace(res.Stdout), trimSpace(res.Stderr))
}

// TestHostForm 用“主机编辑表单”里当前填写的主机信息与凭据做一次临时连接测试：
// 不读取数据库凭据、不写入连接池（host.ID 可能为空或尚未保存），测试完立即关闭连接。
func (p *Pool) TestHostForm(s *store.Store, host *model.Host, password, passphrase string, insecure bool) (string, error) {
	started := time.Now()
	timeoutSecs, _ := s.GetSettingInt64("connect_timeout_secs", 10)
	timeoutSecs = clamp(timeoutSecs, 1, 120)
	timeout := time.Duration(timeoutSecs) * time.Second

	auth, err := buildAuth(host, password, passphrase)
	if err != nil {
		return "", err
	}
	tofu := &tofu{path: p.knownHosts, insecure: insecure}
	addr := net.JoinHostPort(host.Host, strconv.FormatInt(host.Port, 10))
	cfg := &ssh.ClientConfig{
		User:            host.Username,
		Auth:            auth,
		HostKeyCallback: tofu.callback(host.Host, uint32(host.Port)),
		Timeout:         timeout,
		ClientVersion:   "SSH-2.0-deploy-toolkit",
	}

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.Dial("tcp", addr)
	if err != nil {
		msg := fmt.Sprintf("SSH 连接失败 %s:%d: %v", host.Host, host.Port, err)
		slog.Error(msg)
		return "", fmt.Errorf("%s", msg)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		msg := fmt.Sprintf("SSH 认证/握手失败 %s:%d: %v", host.Host, host.Port, err)
		slog.Error(msg)
		return "", fmt.Errorf("%s", msg)
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("打开 channel 失败 host=%s: %w", host.Name, err)
	}
	defer session.Close()

	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr
	outCh := make(chan error, 1)
	go func() { outCh <- session.Run("echo ok") }()
	select {
	case err := <-outCh:
		if err != nil {
			return "", fmt.Errorf("echo 校验失败 host=%s: %w", host.Name, err)
		}
		if trimSpace(stdout.String()) != "ok" {
			return "", fmt.Errorf("echo 校验异常 stdout=%q stderr=%q", trimSpace(stdout.String()), trimSpace(stderr.String()))
		}
		slog.Info("表单连接测试成功", "host", host.Name, "addr", addr, "ms", time.Since(started).Milliseconds())
		return fmt.Sprintf("连接正常 %s:%d", host.Host, host.Port), nil
	case <-time.After(15 * time.Second):
		_ = session.Close()
		return "", fmt.Errorf("远程命令超时(15s) host=%s", host.Host)
	}
}

// WithRemoteCwd 在远端执行命令并 cd 到指定目录（与原版语义一致：cd 'dir' && ( cmds )）。
func WithRemoteCwd(command, remotePath string) string {
	dir := trimSpace(remotePath)
	dir = strings.TrimSuffix(dir, "/")
	body := strings.TrimSuffix(strings.TrimSpace(command), ";")
	body = strings.TrimSpace(body)
	if dir == "" {
		return body
	}
	if body == "" {
		return command
	}
	quoted := "'" + strings.ReplaceAll(dir, "'", "'\\''") + "'"
	return fmt.Sprintf("cd %s && ( %s )", quoted, body)
}

// DisconnectAll 断开并移除全部连接。
func (p *Pool) DisconnectAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, c := range p.clients {
		if stop, ok := p.stopKeep[id]; ok {
			stop()
		}
		_ = c.Close()
	}
	p.clients = map[string]*ssh.Client{}
	p.stopKeep = map[string]context.CancelFunc{}
}

func clamp(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func trimSpace(s string) string { return strings.TrimSpace(s) }

func shellSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", "'\\''")
}
