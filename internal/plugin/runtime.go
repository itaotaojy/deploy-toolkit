package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// 运行时日志级别（与 events.LogLevel 的 info/warn/error 数值约定一致）。
const (
	LogInfo  = 0
	LogWarn  = 1
	LogError = 2
)

// RunRequest 单次插件步骤执行请求。
type RunRequest struct {
	PluginName string
	Version    string
	Inputs     map[string]any
	Workspace  string
	Secrets    map[string]string
	Env        map[string]string
	Context    map[string]string
	Timeout    time.Duration
	RunID      string
	ConfigName string
	Log        func(line string, level int)
}

// RunResult 插件执行结果。
type RunResult struct {
	Name     string
	Version  string
	ExitCode int
	Outputs  map[string]string
	Duration time.Duration
}

// rpcMessage JSON-RPC 风格消息（stdout NDJSON）。
type rpcMessage struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("插件协议错误（%d）：%s", e.Code, e.Message)
}

// Redact 将敏感值替换为 ***（用于日志/错误信息脱敏）。
func Redact(text string, secrets map[string]string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	for _, v := range secrets {
		if len(v) >= 2 {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return text
}

// minimalEnv 构造最小环境变量集：仅保留系统必需项 + 请求附加项。
func minimalEnv(extra map[string]string) []string {
	keep := map[string]string{}
	keys := []string{"PATH", "HOME", "USERPROFILE", "TEMP", "TMP", "SYSTEMROOT", "COMSPEC", "LANG", "LC_ALL", "TMPDIR"}
	// Windows 环境变量名大小写不敏感：这里直接读取常见写法
	for _, k := range keys {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			keep[k] = v
		}
	}
	for k, v := range extra {
		keep[k] = v
	}
	out := make([]string, 0, len(keep))
	for k, v := range keep {
		out = append(out, k+"="+v)
	}
	return out
}

// ContainerWorkspace 容器运行时中挂载工作区的固定路径。
const ContainerWorkspace = "/workspace"

// ContainerPluginDir 容器运行时中挂载插件目录（fs-read / fs-write 权限时）的固定路径。
const ContainerPluginDir = "/plugin"

// PluginImageName 容器插件镜像名：dtk-plugin-<name>:<version>（版本号中不符合 tag 规则的字符替换为 '-'）。
func PluginImageName(name, version string) string {
	var b strings.Builder
	for _, r := range version {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	tag := b.String()
	if tag == "" {
		tag = "latest"
	}
	return "dtk-plugin-" + name + ":" + tag
}

// containerRunArgs 构造 `docker run` 参数：默认 --network none，声明 network 才放开 bridge；
// 声明 fs-read / fs-write 时把插件目录以只读 / 读写方式挂载到 /plugin。
func containerRunArgs(res *Resolved, workspace string) []string {
	net := "none"
	if res.Manifest != nil && res.Manifest.HasPermission("network") {
		net = "bridge"
	}
	args := []string{
		"run", "--rm", "-i",
		"--network", net,
		"-v", workspace + ":" + ContainerWorkspace,
		"-w", ContainerWorkspace,
	}
	if res.Manifest != nil {
		switch {
		case res.Manifest.HasPermission("fs-write"):
			args = append(args, "-v", res.Dir+":"+ContainerPluginDir+":rw")
		case res.Manifest.HasPermission("fs-read"):
			args = append(args, "-v", res.Dir+":"+ContainerPluginDir+":ro")
		}
	}
	args = append(args, PluginImageName(res.Name, res.Version))
	return args
}

// DockerAvailable 检测本机 docker CLI 是否可用。
func (m *Manager) DockerAvailable() bool {
	_, err := exec.LookPath(m.docker())
	return err == nil
}

// ensureContainerImage 镜像不存在时用插件目录下的 Dockerfile 构建。
func (m *Manager) ensureContainerImage(ctx context.Context, res *Resolved, env map[string]string) error {
	bin := m.docker()
	if _, err := exec.LookPath(bin); err != nil {
		return fmt.Errorf("容器运行时不可用：未找到 docker CLI（请安装 Docker Desktop 或 Docker 引擎）")
	}
	image := PluginImageName(res.Name, res.Version)
	inspect := exec.CommandContext(ctx, bin, "image", "inspect", image)
	inspect.Env = minimalEnv(env)
	inspect.Stdout, inspect.Stderr = nil, nil
	if err := inspect.Run(); err == nil {
		return nil
	}
	buildCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(buildCtx, bin, "build", "-t", image, res.Dir)
	build.Env = minimalEnv(env)
	out, err := build.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		} else if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("构建插件容器镜像 %s 失败：%s", image, msg)
	}
	return nil
}

// RunStep 执行一个插件步骤：
//
//	启动入口 → initialize(id=1) 握手 → run(id=2) → 流式 log 通知 → result 或进程退出。
//	超时/取消：发送 cancel 通知，5 秒后强制杀掉整个进程树。
func (m *Manager) RunStep(ctx context.Context, req RunRequest) (*RunResult, error) {
	startedAt := time.Now()
	res, err := m.ResolveForRun(req.PluginName, req.Version)
	if err != nil {
		return nil, err
	}
	inputs, err := ValidateInputs(res.Manifest.Inputs, req.Inputs)
	if err != nil {
		return nil, fmt.Errorf("参数错误：%v", err)
	}
	logf := func(line string, level int) {
		if req.Log != nil {
			req.Log(Redact(line, req.Secrets), level)
		}
	}
	if res.Revoked {
		logf(fmt.Sprintf("[WARN] 插件 %s@%s 已被撤销：%s（按当前设置仅警告，未阻止执行）", res.Name, res.Version, res.RevokedReason), LogWarn)
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	workspace := strings.TrimSpace(req.Workspace)
	if workspace == "" {
		workspace = res.Dir
	}
	if _, err := os.Stat(workspace); err != nil {
		return nil, fmt.Errorf("工作目录不存在：%s", workspace)
	}

	containerMode := res.Manifest.RuntimeValue() == RuntimeContainer
	initWorkspace := workspace
	var cmd *exec.Cmd
	if containerMode {
		if err := m.ensureContainerImage(ctx, res, req.Env); err != nil {
			return nil, err
		}
		cmd = exec.Command(m.docker(), containerRunArgs(res, workspace)...)
		cmd.Env = minimalEnv(req.Env)
		initWorkspace = ContainerWorkspace
	} else {
		exePath, err := SafeJoin(res.Dir, res.Entrypoint)
		if err != nil {
			return nil, fmt.Errorf("插件入口路径非法：%v", err)
		}
		cmd = exec.Command(exePath)
		cmd.Dir = workspace
		cmd.Env = minimalEnv(req.Env)
	}
	prepareProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建插件 stdin 失败：%v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("创建插件 stdout 失败：%v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("创建插件 stderr 失败：%v", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动插件失败：%v", err)
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	// stderr：逐行转发为日志
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			logf(sc.Text(), LogError)
		}
	}()

	type lineEvent struct {
		msg *rpcMessage
		raw string
		err error
	}
	events := make(chan lineEvent, 64)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var msg rpcMessage
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				events <- lineEvent{raw: line, err: fmt.Errorf("插件协议错误：stdout 输出不是合法 JSON-RPC（%s）", truncate(line, 200))}
				continue
			}
			events <- lineEvent{msg: &msg}
		}
		if err := sc.Err(); err != nil {
			events <- lineEvent{err: fmt.Errorf("读取插件输出失败：%v", err)}
		}
	}()

	writeJSON := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(data, '\n'))
		return err
	}

	// initialize 握手（10s 超时）
	initParams := map[string]any{
		"protocolVersion": ProtocolVersion,
		"plugin":          map[string]any{"name": res.Name, "version": res.Version, "kind": res.Kind},
		"stepId":          req.PluginName,
		"workspace":       initWorkspace,
		"inputs":          inputs,
		"env":             req.Env,
		"secrets":         req.Secrets,
		"context":         req.Context,
	}
	initReq := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": initParams}
	if err := writeJSON(initReq); err != nil {
		killProcessTree(cmd)
		<-waitCh
		return nil, fmt.Errorf("发送 initialize 失败：%v", err)
	}

	idIs := func(raw *json.RawMessage, want string) bool {
		if raw == nil {
			return false
		}
		s := strings.TrimSpace(string(*raw))
		return s == want
	}
	handleLog := func(msg *rpcMessage) {
		var p struct {
			Level string `json:"level"`
			Text  string `json:"text"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		lvl := LogInfo
		switch strings.ToLower(p.Level) {
		case "warn", "warning":
			lvl = LogWarn
		case "error":
			lvl = LogError
		}
		logf(p.Text, lvl)
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	handshakeDone := false
	resultCh := make(chan *rpcMessage, 1)
	var protoErr error
	var protoMu sync.Mutex
	setProtoErr := func(e error) {
		protoMu.Lock()
		if protoErr == nil {
			protoErr = e
		}
		protoMu.Unlock()
	}
	getProtoErr := func() error {
		protoMu.Lock()
		defer protoMu.Unlock()
		return protoErr
	}

	// 事件泵：转发日志、握手、收集结果
	hsCh := make(chan *rpcMessage, 1)
	go func() {
		for ev := range events {
			if ev.err != nil {
				setProtoErr(ev.err)
				continue
			}
			msg := ev.msg
			if msg.Method == "log" {
				handleLog(msg)
				continue
			}
			if msg.ID != nil && (msg.Method == "" || msg.Method == "result") {
				switch {
				case idIs(msg.ID, "1"):
					select {
					case hsCh <- msg:
					default:
					}
				case idIs(msg.ID, "2"):
					select {
					case resultCh <- msg:
					default:
					}
				}
			}
		}
	}()

	cancelAndKill := func() {
		_ = writeJSON(map[string]any{"jsonrpc": "2.0", "method": "cancel", "params": map[string]any{}})
		_ = stdin.Close()
		grace := time.NewTimer(5 * time.Second)
		defer grace.Stop()
		select {
		case <-waitCh:
		case <-grace.C:
			killProcessTree(cmd)
			<-waitCh
		}
	}

	finishErr := func(format string, args ...any) error {
		cancelAndKill()
		msg := fmt.Sprintf(format, args...)
		return errors.New(Redact(msg, req.Secrets))
	}

	// 等待握手
	hsTick := time.NewTicker(100 * time.Millisecond)
	defer hsTick.Stop()
	for handshakeDone == false {
		select {
		case <-runCtx.Done():
			if ctx.Err() != nil {
				return nil, finishErr("插件执行已取消")
			}
			return nil, finishErr("插件握手超时（10 秒内未返回 initialize 响应）")
		case werr := <-waitCh:
			// 进程提前退出：仍尝试取握手响应（可能已写入通道）
			select {
			case msg := <-hsCh:
				if msg.Error != nil {
					return nil, errors.New(Redact(msg.Error.Error(), req.Secrets))
				}
				handshakeDone = true
			default:
				if pe := getProtoErr(); pe != nil {
					return nil, errors.New(Redact(pe.Error(), req.Secrets))
				}
				return nil, fmt.Errorf("插件启动后立即退出（退出码 %d），未完成握手", exitCodeOf(werr))
			}
		case msg := <-hsCh:
			if msg.Error != nil {
				return nil, finishErr("%v", msg.Error.Error())
			}
			if len(msg.Result) > 0 {
				var hs struct {
					ProtocolVersion *int `json:"protocolVersion"`
				}
				if json.Unmarshal(msg.Result, &hs) == nil && hs.ProtocolVersion != nil && *hs.ProtocolVersion != ProtocolVersion {
					return nil, finishErr("插件协议版本不兼容：插件为 v%d，宿主为 v%d", *hs.ProtocolVersion, ProtocolVersion)
				}
			}
			handshakeDone = true
		case <-hsTick.C:
			if pe := getProtoErr(); pe != nil {
				return nil, finishErr("%v", pe.Error())
			}
		}
	}
	if pe := getProtoErr(); pe != nil {
		return nil, finishErr("%v", pe.Error())
	}

	// 发送 run
	runReq := map[string]any{"jsonrpc": "2.0", "id": 2, "method": "run", "params": map[string]any{}}
	if err := writeJSON(runReq); err != nil {
		return nil, finishErr("发送 run 请求失败：%v", err)
	}

	// 等待 result / 进程退出 / 超时 / 取消
	var resultMsg *rpcMessage
	exited := false
	var exitCode int
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for resultMsg == nil {
		select {
		case <-runCtx.Done():
			if ctx.Err() != nil {
				return nil, finishErr("插件执行已取消")
			}
			return nil, finishErr("插件执行超时（%s）", timeoutText(timeout))
		case <-tick.C:
			if e := getProtoErr(); e != nil {
				return nil, finishErr("%v", e.Error())
			}
		case msg := <-resultCh:
			resultMsg = msg
		case werr := <-waitCh:
			exitCode = exitCodeOf(werr)
			exited = true
			// 进程退出后可能结果消息还在管道里，短暂等待
			select {
			case msg := <-resultCh:
				resultMsg = msg
			case <-time.After(300 * time.Millisecond):
				if e := getProtoErr(); e != nil {
					return nil, errors.New(Redact(e.Error(), req.Secrets))
				}
				if exitCode != 0 {
					return nil, fmt.Errorf("插件异常退出（退出码 %d）", exitCode)
				}
				return nil, fmt.Errorf("插件未返回结果即退出")
			}
		}
	}
	_ = exitCode
	_ = stdin.Close()
	if !exited {
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
			killProcessTree(cmd)
			<-waitCh
		}
	}
	if resultMsg.Error != nil {
		return nil, errors.New(Redact(fmt.Sprintf("插件执行失败：%s", resultMsg.Error.Message), req.Secrets))
	}
	if pe := getProtoErr(); pe != nil {
		return nil, errors.New(Redact(pe.Error(), req.Secrets))
	}
	var rr struct {
		ExitCode int            `json:"exitCode"`
		Outputs  map[string]any `json:"outputs"`
	}
	if len(resultMsg.Result) > 0 {
		if err := json.Unmarshal(resultMsg.Result, &rr); err != nil {
			return nil, fmt.Errorf("插件结果格式错误：%v", err)
		}
	}
	if rr.ExitCode != 0 {
		return nil, fmt.Errorf("插件返回失败（exitCode=%d）", rr.ExitCode)
	}
	outputs, err := OutputsToStrings(res.Manifest.Outputs, rr.Outputs)
	if err != nil {
		return nil, err
	}
	return &RunResult{Name: res.Name, Version: res.Version, ExitCode: rr.ExitCode, Outputs: outputs, Duration: time.Since(startedAt)}, nil
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 1
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func timeoutText(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	return d.String()
}
