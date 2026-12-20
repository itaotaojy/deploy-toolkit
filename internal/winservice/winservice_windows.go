//go:build windows

package winservice

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
)

// IsAdmin 当前进程是否以管理员（已提权）身份运行。
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func stateFromSvc(s svc.State) string {
	switch s {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start_pending"
	case svc.StopPending:
		return "stop_pending"
	case svc.Running:
		return "running"
	case svc.Paused, svc.PausePending, svc.ContinuePending:
		return "paused"
	default:
		return "unknown"
	}
}

func startTypeFromConfig(c mgr.Config) string {
	switch c.StartType {
	case windows.SERVICE_AUTO_START:
		if c.DelayedAutoStart {
			return "delayed_auto"
		}
		return "auto"
	case windows.SERVICE_DEMAND_START:
		return "manual"
	case windows.SERVICE_DISABLED:
		return "disabled"
	default:
		return "unknown"
	}
}

func accountText(name string) string {
	switch {
	case name == "", equalFold(name, "LocalSystem"):
		return "LocalSystem"
	case equalFold(name, `NT AUTHORITY\LocalService`), equalFold(name, "LocalService"):
		return "LocalService"
	default:
		return name
	}
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// Query 查询服务状态（只读权限即可，不要求管理员）。
func Query() (Status, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return Status{State: "unknown", Error: err.Error()}, err
	}
	defer windows.CloseServiceHandle(scm)

	name, _ := windows.UTF16PtrFromString(ServiceName)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return Status{Installed: false, State: "not_installed", StartType: "unknown", Account: "unknown"}, nil
		}
		return Status{State: "unknown", Error: err.Error()}, err
	}
	defer windows.CloseServiceHandle(h)

	st := Status{Installed: true, State: "unknown", StartType: "unknown", Account: "unknown"}
	var ssp windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err := windows.QueryServiceStatusEx(h, windows.SC_STATUS_PROCESS_INFO,
		(*byte)(unsafe.Pointer(&ssp)), uint32(unsafe.Sizeof(ssp)), &needed); err != nil {
		st.Error = err.Error()
		// 退回到基础状态查询
		var raw windows.SERVICE_STATUS
		if qerr := windows.QueryServiceStatus(h, &raw); qerr == nil {
			st.State = stateFromSvc(svc.State(raw.CurrentState))
		}
		return st, nil
	}
	st.State = stateFromSvc(svc.State(ssp.CurrentState))
	st.PID = ssp.ProcessId

	svcObj := &mgr.Service{Name: ServiceName, Handle: h}
	if cfg, cerr := svcObj.Config(); cerr == nil {
		st.StartType = startTypeFromConfig(cfg)
		st.Account = accountText(cfg.ServiceStartName)
		st.DataDir = parseDataDirArg(cfg.BinaryPathName)
	}
	return st, nil
}

// parseDataDirArg 从服务命令行（如 `"C:\x\dtk.exe" service run --data-dir "C:\ProgramData\DeployToolkit"`）
// 中解析 --data-dir 的值；解析不到返回空串。
func parseDataDirArg(cmdline string) string {
	const flag = "--data-dir"
	idx := strings.Index(cmdline, flag)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(cmdline[idx+len(flag):])
	if rest == "" {
		return ""
	}
	if strings.HasPrefix(rest, `"`) {
		rest = rest[1:]
		if end := strings.Index(rest, `"`); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	if end := strings.IndexAny(rest, " \t"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// Install 安装服务并配置延迟启动 / 故障恢复 / 事件日志源；默认随后启动并等待就绪。
func Install(opts InstallOptions) error {
	if !IsAdmin() {
		return ErrNotAdmin
	}
	if opts.Exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("定位当前可执行文件失败: %w", err)
		}
		opts.Exe = exe
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			opts.Exe = resolved
		}
	}
	if opts.DataDir == "" {
		return errors.New("未指定数据目录")
	}
	if opts.WaitTimeout <= 0 {
		opts.WaitTimeout = 30 * time.Second
	}
	startKind := NormalizeStartType(opts.StartType)

	m, err := mgr.Connect()
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return fmt.Errorf("连接服务控制管理器失败: %w", err)
	}
	defer m.Disconnect()

	if existing, oerr := m.OpenService(ServiceName); oerr == nil {
		_ = existing.Close()
		return ErrAlreadyInstalled
	}

	cfg := mgr.Config{
		DisplayName:      DisplayName,
		Description:      Description,
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		ErrorControl:     mgr.ErrorNormal,
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
	}
	switch startKind {
	case "auto":
		cfg.DelayedAutoStart = false
	case "manual":
		cfg.StartType = mgr.StartManual
		cfg.DelayedAutoStart = false
	}
	switch {
	case opts.Account == "", equalFold(opts.Account, "LocalSystem"):
		// 留空 = LocalSystem
	case equalFold(opts.Account, "LocalService"):
		cfg.ServiceStartName = `NT AUTHORITY\LocalService`
	default:
		cfg.ServiceStartName = opts.Account
		cfg.Password = opts.Password
	}

	exe, _ := filepath.Abs(opts.Exe)
	s, err := m.CreateService(ServiceName, exe, cfg, "service", "run", "--data-dir", opts.DataDir)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_EXISTS) {
			return ErrAlreadyInstalled
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return fmt.Errorf("创建服务失败: %w", err)
	}
	defer s.Close()

	// 故障恢复：5s / 30s / 60s 重启，1 天（86400s）重置失败计数；非崩溃失败同样触发。
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 60 * time.Second},
	}
	if rerr := s.SetRecoveryActions(actions, 86400); rerr != nil {
		_ = s.Delete()
		return fmt.Errorf("设置故障恢复策略失败: %w", rerr)
	}
	_ = s.SetRecoveryActionsOnNonCrashFailures(true)

	// 事件日志源注册失败不影响服务本体（降级为仅写文件日志）。
	_ = eventlog.InstallAsEventCreate(EventSource, eventlog.Error|eventlog.Warning|eventlog.Info)

	if opts.NoStart {
		return nil
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("服务已安装但启动失败: %w", err)
	}
	if _, err := WaitState("running", opts.WaitTimeout); err != nil {
		return fmt.Errorf("等待服务进入运行状态超时: %w", err)
	}
	return nil
}

// Uninstall 停止并删除服务（不删除数据目录与事件源注册）。
func Uninstall() error {
	if !IsAdmin() {
		return ErrNotAdmin
	}
	m, err := mgr.Connect()
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return fmt.Errorf("连接服务控制管理器失败: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return ErrNotInstalled
		}
		return fmt.Errorf("打开服务失败: %w", err)
	}
	defer s.Close()

	if st, qerr := s.Query(); qerr == nil && st.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		_, _ = waitServiceState(func() (svc.State, error) {
			cur, e := s.Query()
			return cur.State, e
		}, svc.Stopped, 30*time.Second)
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("删除服务失败: %w", err)
	}
	return nil
}

// Start 启动服务并等待进入运行状态。
func Start(timeout time.Duration) error {
	return controlService(func(s *mgr.Service) error {
		if st, err := s.Query(); err == nil && st.State == svc.Running {
			return nil
		}
		if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return nil
	}, "running", timeout)
}

// Stop 停止服务并等待进入停止状态。
func Stop(timeout time.Duration) error {
	return controlService(func(s *mgr.Service) error {
		if st, err := s.Query(); err == nil && st.State == svc.Stopped {
			return nil
		}
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
		return nil
	}, "stopped", timeout)
}

// Restart 重启服务。
func Restart(timeout time.Duration) error {
	if err := Stop(timeout); err != nil {
		return err
	}
	return Start(timeout)
}

// SetStartType 修改启动类型（auto | delayed | manual）。
func SetStartType(kind string) error {
	kind = NormalizeStartType(kind)
	return withService(true, func(s *mgr.Service) error {
		cfg, err := s.Config()
		if err != nil {
			return err
		}
		switch kind {
		case "auto":
			cfg.StartType = mgr.StartAutomatic
			cfg.DelayedAutoStart = false
		case "manual":
			cfg.StartType = mgr.StartManual
			cfg.DelayedAutoStart = false
		default:
			cfg.StartType = mgr.StartAutomatic
			cfg.DelayedAutoStart = true
		}
		return s.UpdateConfig(cfg)
	})
}

// SetAccount 修改运行账户（LocalSystem | LocalService | DOMAIN\user + 密码）。
func SetAccount(account, password string) error {
	return withService(true, func(s *mgr.Service) error {
		cfg, err := s.Config()
		if err != nil {
			return err
		}
		switch {
		case account == "", equalFold(account, "LocalSystem"):
			cfg.ServiceStartName = "LocalSystem"
			cfg.Password = ""
		case equalFold(account, "LocalService"):
			cfg.ServiceStartName = `NT AUTHORITY\LocalService`
			cfg.Password = ""
		default:
			cfg.ServiceStartName = account
			cfg.Password = password
		}
		return s.UpdateConfig(cfg)
	})
}

// WaitState 轮询等待服务进入指定状态。
func WaitState(want string, timeout time.Duration) (Status, error) {
	deadline := time.Now().Add(timeout)
	var last Status
	for {
		st, err := Query()
		if err == nil {
			last = st
			if st.State == want {
				return st, nil
			}
		}
		if time.Now().After(deadline) {
			if last.State == "" {
				return last, fmt.Errorf("当前状态 unknown")
			}
			return last, fmt.Errorf("当前状态 %s", StateText(last.State))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func controlService(action func(*mgr.Service) error, want string, timeout time.Duration) error {
	if !IsAdmin() {
		return ErrNotAdmin
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	err := withService(false, action)
	if err != nil {
		return err
	}
	_, werr := WaitState(want, timeout)
	return werr
}

func withService(write bool, fn func(*mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return fmt.Errorf("连接服务控制管理器失败: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return ErrNotInstalled
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return fmt.Errorf("打开服务失败: %w", err)
	}
	defer s.Close()
	if err := fn(s); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return ErrNotAdmin
		}
		return err
	}
	return nil
}

func waitServiceState(get func() (svc.State, error), want svc.State, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		st, err := get()
		if err == nil && st == want {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("等待超时")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ServiceBinaryPath 读取服务二进制路径（从服务配置的 BinaryPathName 中解析出 exe 路径）。
// 服务未安装或无权读取时返回空串。
func ServiceBinaryPath() string {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ""
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return ""
	}
	defer windows.CloseServiceHandle(h)
	cfg, err := (&mgr.Service{Name: ServiceName, Handle: h}).Config()
	if err != nil {
		return ""
	}
	return parseExeFromCmdline(cfg.BinaryPathName)
}

// parseExeFromCmdline 从服务命令行解析可执行文件路径（支持带引号与不带引号两种形式）。
func parseExeFromCmdline(cmdline string) string {
	s := strings.TrimSpace(cmdline)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		rest := s[1:]
		if end := strings.Index(rest, `"`); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	if end := strings.IndexAny(s, " \t"); end >= 0 {
		return s[:end]
	}
	return s
}

// LogEvent 向 Windows Application 事件日志写入一条记录（失败时静默忽略，避免影响主流程）。
func LogEvent(level, msg string) {
	elog, err := eventlog.Open(EventSource)
	if err != nil {
		return
	}
	defer elog.Close()
	switch level {
	case "error":
		_ = elog.Error(1, msg)
	case "warn":
		_ = elog.Warning(2, msg)
	default:
		_ = elog.Info(3, msg)
	}
}
