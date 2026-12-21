// FT-6 SSH/SFTP 与部署流水线端到端功能测试：
// 进程内 SSH 服务器（密码认证 + exec + SFTP 子系统），真实走连接池、TOFU known_hosts、
// SFTP 上传、备份、BEFORE/UPLOAD/EXEC/HEALTH 阶段、仅上传/仅重启/中止与失败通知联动。
// 编号对应 docs/functional-test-tasks.md FT-6-01 ~ FT-6-08。
package functest

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
	sshx "deploy-toolkit-go/internal/ssh"
	sftpx "deploy-toolkit-go/internal/ssh/sftp"
	"deploy-toolkit-go/internal/store"
)

// ---------- 进程内 SSH 测试服务器 ----------

type fakeSSH struct {
	ln       net.Listener
	signer   ssh.Signer
	password string

	mu       sync.Mutex
	commands []string
	conns    []net.Conn
}

func startFakeSSH(t *testing.T, password string) *fakeSSH {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成主机密钥: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("NewSignerFromKey: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听: %v", err)
	}
	s := &fakeSSH{ln: ln, signer: signer, password: password}
	go s.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
	})
	return s
}

func (s *fakeSSH) port() int64 {
	return int64(s.ln.Addr().(*net.TCPAddr).Port)
}

func (s *fakeSSH) snapshotCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *fakeSSH) record(cmd string) {
	s.mu.Lock()
	s.commands = append(s.commands, cmd)
	s.mu.Unlock()
}

func (s *fakeSSH) serve() {
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) != s.password {
				return nil, fmt.Errorf("password rejected")
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(s.signer)
	for {
		tcpConn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(tcpConn, cfg)
	}
}

func (s *fakeSSH) handleConn(tcp net.Conn, cfg *ssh.ServerConfig) {
	s.mu.Lock()
	s.conns = append(s.conns, tcp)
	s.mu.Unlock()
	conn, chans, reqs, err := ssh.NewServerConn(tcp, cfg)
	if err != nil {
		_ = tcp.Close()
		return
	}
	defer conn.Close()
	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
	}()
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only session")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(ch, chReqs)
	}
}

var sftpPathRe = regexp.MustCompile(`/[A-Za-z]:/[^\s'\\]+`)

// remoteToLocal 把 SFTP 风格绝对路径 /C:/dir 映射为 Windows 本地路径 C:\dir。
func remoteToLocal(p string) string {
	p = strings.TrimPrefix(p, "/")
	return filepath.FromSlash(p)
}

func (s *fakeSSH) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		switch req.Type {
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			_ = req.Reply(true, nil)
			s.runExec(ch, payload.Command)
			return
		case "subsystem":
			var payload struct{ Name string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			if payload.Name == "sftp" {
				_ = req.Reply(true, nil)
				srv, err := sftp.NewServer(ch)
				if err == nil {
					_ = srv.Serve()
				}
			} else {
				_ = req.Reply(false, nil)
			}
			return
		default:
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
	}
}

func (s *fakeSSH) runExec(ch ssh.Channel, cmd string) {
	s.record(cmd)
	code := 0
	stdout, stderr := "", ""

	switch {
	case strings.Contains(cmd, "mv -f"):
		// 备份命令（可能被 bash -lc 包裹并转义引号）：提取路径 token，
		// 依次为 [ -f ] 源文件、mv 源、mv 目标，取最后两个。
		paths := sftpPathRe.FindAllString(cmd, -1)
		if len(paths) >= 2 {
			src := remoteToLocal(paths[len(paths)-2])
			dst := remoteToLocal(paths[len(paths)-1])
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
				stderr = "mv failed: " + err.Error()
				code = 1
			}
		} else {
			stderr = "mv command paths not parsed"
			code = 1
		}
	case strings.Contains(cmd, "health-fail"):
		code = 1
		stderr = "health boom"
	case strings.Contains(cmd, "block-cmd"):
		// 模拟长耗时命令：客户端关闭通道（取消/超时）后读错误退出。
		buf := make([]byte, 1)
		_, _ = ch.Read(buf)
		code = 137
	default:
		stdout = "ok\n"
	}

	if stdout != "" {
		_, _ = io.WriteString(ch, stdout)
	}
	if stderr != "" {
		_, _ = io.WriteString(ch.Stderr(), stderr+"\n")
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{uint32(code)}))
}

// ---------- 测试夹具 ----------

type e2eEnv struct {
	t        *testing.T
	st       *store.Store
	dataDir  string
	projDir  string
	remote   string // SFTP 风格远端根（/C:/...）
	remoteFS string // 远端根对应的本地目录
	srv      *fakeSSH
	pool     *sshx.Pool
	deps     *pipeline.Deps
	evt      chan events.UiEvent
	sink     *eventSink
	host     *model.Host
}

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()
	dataDir := t.TempDir()
	st, _ := newStoreFile(t, dataDir)
	projDir := t.TempDir()
	remoteFS := t.TempDir()
	remote := "/" + strings.ReplaceAll(remoteFS, "\\", "/")

	srv := startFakeSSH(t, "secret")
	host := &model.Host{
		ID: "h-e2e", Name: "fake-host", Host: "127.0.0.1", Port: srv.port(),
		Username: "deploy", AuthType: "password",
	}
	if err := st.UpsertHost(host); err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	pw := "secret"
	if err := st.SetPassword(host.ID, &pw); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}

	pool := sshx.NewPool(filepath.Join(dataDir, "known_hosts"))
	runsDir := filepath.Join(dataDir, "logs", "runs")
	evt := make(chan events.UiEvent, 512)
	sink := startEventSink(evt)
	t.Cleanup(sink.Close)
	deps := pipeline.NewDeps(st, pool, evt, dataDir, runsDir)

	return &e2eEnv{
		t: t, st: st, dataDir: dataDir, projDir: projDir,
		remote: remote, remoteFS: remoteFS, srv: srv, pool: pool,
		deps: deps, evt: evt, sink: sink, host: host,
	}
}

func (e *e2eEnv) remoteDir(sub string) string {
	return e.remote + "/" + sub
}

func (e *e2eEnv) localRemote(sub string) string {
	return filepath.Join(e.remoteFS, filepath.FromSlash(sub))
}

func (e *e2eEnv) makeArtifact(rel, content string) {
	writeFile(e.t, filepath.Join(e.projDir, filepath.FromSlash(rel)), content)
}

func (e *e2eEnv) config(id, remoteDir string, mutate func(*model.DeployConfig)) *model.DeployConfig {
	cfg := &model.DeployConfig{
		ID: id, Name: "e2e-" + id, ProjectDir: e.projDir, BuildType: "go",
		RemotePath: remoteDir, MaxParallel: 1,
	}
	if mutate != nil {
		mutate(cfg)
	}
	if err := e.st.UpsertConfig(cfg); err != nil {
		e.t.Fatalf("UpsertConfig: %v", err)
	}
	return cfg
}

func (e *e2eEnv) entry(artifact, remoteDir, afterCmd string) []model.ArtifactEntry {
	return []model.ArtifactEntry{{
		ID: "e-" + artifact, Artifact: artifact, AfterCmd: afterCmd, Enabled: true,
		Targets: []model.HostTarget{{Host: *e.host, RemoteDir: remoteDir}},
	}}
}

func waitRun(t *testing.T, st interface {
	GetRun(string) (*model.DeployRun, error)
}, runID string) *model.DeployRun {
	t.Helper()
	var run *model.DeployRun
	waitFor(t, 40*time.Second, "运行进入终态 "+runID, func() bool {
		r, err := st.GetRun(runID)
		if err != nil || r == nil {
			return false
		}
		run = r
		return r.Status == "success" || r.Status == "fail" || r.Status == "failed" || r.Status == "canceled"
	})
	return run
}

func readRunLog(t *testing.T, run *model.DeployRun) string {
	t.Helper()
	if run.LogPath == "" {
		t.Fatal("run 未记录日志路径")
	}
	data, err := os.ReadFile(run.LogPath)
	if err != nil {
		t.Fatalf("读取运行日志 %s: %v", run.LogPath, err)
	}
	return string(data)
}

// FT-6-01 SSH 密码认证成功 / 错误密码失败 / TOFU known_hosts 落盘。
func TestFT6_01_SSHConnectAuth(t *testing.T) {
	e := newE2EEnv(t)

	msg, err := e.pool.TestHost(e.st, e.host, false)
	if err != nil {
		t.Fatalf("正确密码连接应成功: %v", err)
	}
	if !strings.Contains(msg, "正常") {
		t.Fatalf("TestHost 返回异常: %q", msg)
	}
	if data, err := os.ReadFile(filepath.Join(e.dataDir, "known_hosts")); err != nil || len(data) == 0 {
		t.Fatalf("TOFU known_hosts 应落盘: err=%v len=%d", err, len(data))
	}

	bad := &model.Host{ID: "h-bad", Name: "bad", Host: "127.0.0.1", Port: e.srv.port(), Username: "deploy", AuthType: "password"}
	if err := e.st.UpsertHost(bad); err != nil {
		t.Fatal(err)
	}
	badPW := "wrong"
	if err := e.st.SetPassword(bad.ID, &badPW); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.TestHost(e.st, bad, false); err == nil {
		t.Fatal("错误密码应认证失败")
	}
}

// FT-6-02/03 完整部署：BEFORE→(跳过构建)→产物→SFTP 上传→AFTER→HEALTH 成功。
func TestFT6_02_DeploySuccess(t *testing.T) {
	e := newE2EEnv(t)
	remoteDir := e.remoteDir("app1")
	e.makeArtifact("build/app.jar", "jar-bytes-v1")

	cfg := e.config("cfg-ok", remoteDir, func(c *model.DeployConfig) {
		c.Before = []string{"echo before-ok"}
		c.HealthCmd = "echo healthy"
	})
	entries := e.entry("build/app.jar", remoteDir, "echo after-ok")

	runID, err := pipeline.StartDeploy(e.deps, cfg, entries, true, "manual")
	if err != nil {
		t.Fatalf("StartDeploy: %v", err)
	}
	run := waitRun(t, e.st, runID)
	logText := readRunLog(t, run)
	if run.Status != "success" {
		t.Fatalf("部署应成功 status=%s summary=%s\n日志:\n%s", run.Status, run.Summary, logText)
	}

	// SFTP 上传内容一致
	got, err := os.ReadFile(e.localRemote("app1/app.jar"))
	if err != nil {
		t.Fatalf("远端产物不存在: %v\n日志:\n%s", err, logText)
	}
	if string(got) != "jar-bytes-v1" {
		t.Fatalf("上传内容不一致: %q", string(got))
	}

	cmds := strings.Join(e.srv.snapshotCommands(), "\n")
	for _, want := range []string{"after-ok", "healthy"} {
		if !strings.Contains(cmds, want) {
			t.Fatalf("远端命令应包含 %s，实际:\n%s", want, cmds)
		}
	}
	for _, want := range []string{"[BEFORE]", "before-ok", "[UPLOAD] 上传完成", "[HEALTH]"} {
		if !strings.Contains(logText, want) {
			t.Fatalf("运行日志缺少 %s:\n%s", want, logText)
		}
	}

	// SFTP 列目录
	client, err := e.pool.Get(e.st, e.host, false)
	if err != nil {
		t.Fatalf("pool.Get: %v", err)
	}
	list, err := sftpx.ListDir(client, e.host.Name, remoteDir)
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	found := false
	for _, f := range list {
		if f.Name == "app.jar" && !f.IsDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("SFTP 目录列表应包含 app.jar: %+v", list)
	}

	// 目录上传：保留相对路径（含子目录）
	webDir := filepath.Join(e.projDir, "build", "web")
	writeFile(t, filepath.Join(webDir, "a.txt"), "a-content")
	writeFile(t, filepath.Join(webDir, "sub", "b.txt"), "b-content")
	count, _, err := sftpx.UploadDir(client, e.host.Name, webDir, remoteDir+"/web", nil)
	if err != nil || count != 2 {
		t.Fatalf("UploadDir 应上传 2 个文件: count=%d err=%v", count, err)
	}
	if got, _ := os.ReadFile(e.localRemote("app1/web/a.txt")); string(got) != "a-content" {
		t.Fatalf("目录文件 a.txt 内容不符: %q", string(got))
	}
	if got, _ := os.ReadFile(e.localRemote("app1/web/sub/b.txt")); string(got) != "b-content" {
		t.Fatalf("子目录文件 sub/b.txt 相对路径未保留: %q", string(got))
	}
}

// FT-6-04 健康检查失败：运行 fail、日志含错误，并联动失败通知。
func TestFT6_04_HealthFailAndNotify(t *testing.T) {
	e := newE2EEnv(t)
	remoteDir := e.remoteDir("app2")
	e.makeArtifact("build/fail.jar", "fail-jar")

	mock := newMockServer(t, func(int, *capturedReq) (int, string) {
		return 200, `{"errcode":0,"errmsg":"ok"}`
	})
	disp := notify.NewDispatcher(e.st)
	disp.Start()
	defer disp.Stop()
	e.deps.Notify = disp

	chID := saveTestChannel(t, e.st, "钉钉", model.NotifyKindDingTalk, mock.srv.URL, "sec", "text", false, true)
	if err := e.st.SaveNotifyRule(&model.NotifyRule{
		ConfigID: "cfg-health-fail", Event: notify.EventRunFailed, Enabled: true, ChannelIDs: []string{chID},
	}); err != nil {
		t.Fatal(err)
	}

	cfg := e.config("cfg-health-fail", remoteDir, func(c *model.DeployConfig) {
		c.HealthCmd = "check-health health-fail"
	})
	entries := e.entry("build/fail.jar", remoteDir, "")

	runID, err := pipeline.StartDeploy(e.deps, cfg, entries, true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, e.st, runID)
	if run.Status == "success" {
		t.Fatalf("健康检查失败时运行不应成功: %+v", run)
	}
	logText := readRunLog(t, run)
	if !strings.Contains(logText, "健康检查失败") {
		t.Fatalf("日志应记录健康检查失败:\n%s", logText)
	}

	waitFor(t, 15*time.Second, "失败通知发送成功", func() bool {
		logs, err := e.st.ListNotifyLogs(20, "success")
		if err != nil {
			return false
		}
		for _, l := range logs {
			if l.RunID == runID && l.Status == "success" {
				return true
			}
		}
		return false
	})
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.reqs) == 0 || !strings.Contains(string(mock.reqs[0].Body), "health-fail") {
		t.Fatalf("通知请求体应包含失败命令/原因，请求数=%d", len(mock.reqs))
	}
}

// FT-6-05 备份：旧产物被 mv 为 .bak，新产物上传到正式路径。
func TestFT6_05_BackupOldArtifact(t *testing.T) {
	e := newE2EEnv(t)
	remoteDir := e.remoteDir("app3")
	// 预置远端旧文件
	writeFile(t, e.localRemote("app3/app.jar"), "old-jar")
	e.makeArtifact("build/app.jar", "new-jar")

	cfg := e.config("cfg-backup", remoteDir, func(c *model.DeployConfig) { c.Backup = true })
	entries := e.entry("build/app.jar", remoteDir, "")

	runID, err := pipeline.StartDeploy(e.deps, cfg, entries, true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, e.st, runID)
	logText := readRunLog(t, run)
	if run.Status != "success" {
		t.Fatalf("备份部署应成功: %s\n%s", run.Status, logText)
	}
	if got, _ := os.ReadFile(e.localRemote("app3/app.jar")); string(got) != "new-jar" {
		t.Fatalf("正式文件应为新内容: %q", string(got))
	}
	if got, err := os.ReadFile(e.localRemote("app3/app.jar.bak")); err != nil || string(got) != "old-jar" {
		t.Fatalf(".bak 文件应为旧内容: %q err=%v\n命令:\n%s\n日志:\n%s", got, err,
			strings.Join(e.srv.snapshotCommands(), "\n"), logText)
	}
}

// FT-6-06 仅上传不执行 AFTER/HEALTH；仅重启入口执行上传后命令；参数校验。
func TestFT6_06_UploadOnlyAndRestart(t *testing.T) {
	e := newE2EEnv(t)
	remoteDir := e.remoteDir("app4")
	e.makeArtifact("build/up.jar", "up-only")

	// 仅上传：即使配置了 after/health，也不应执行远端命令
	cfg := e.config("cfg-upload", remoteDir, func(c *model.DeployConfig) {
		c.HealthCmd = "health-should-not-run"
	})
	entries := e.entry("build/up.jar", remoteDir, "after-should-not-run")
	runID, err := pipeline.StartUpload(e.deps, cfg, entries, "manual")
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, e.st, runID)
	if run.Status != "success" {
		t.Fatalf("仅上传应成功: %s\n%s", run.Status, readRunLog(t, run))
	}
	if got, _ := os.ReadFile(e.localRemote("app4/up.jar")); string(got) != "up-only" {
		t.Fatalf("上传内容不符: %q", string(got))
	}
	for _, c := range e.srv.snapshotCommands() {
		if strings.Contains(c, "should-not-run") {
			t.Fatalf("仅上传不应执行 after/health 命令: %s", c)
		}
	}

	// 仅重启：有条目级 after 命令时真实执行
	restartDir := e.remoteDir("app5")
	e.makeArtifact("build/rs.jar", "rs")
	cfg2 := e.config("cfg-restart", restartDir, nil)
	entries2 := e.entry("build/rs.jar", restartDir, "restart-marker-cmd")
	runID2, err := pipeline.StartRestart(e.deps, cfg2, entries2, "manual")
	if err != nil {
		t.Fatalf("StartRestart: %v", err)
	}
	run2 := waitRun(t, e.st, runID2)
	if run2.Status != "success" {
		t.Fatalf("仅重启应成功: %s\n%s", run2.Status, readRunLog(t, run2))
	}
	found := false
	for _, c := range e.srv.snapshotCommands() {
		if strings.Contains(c, "restart-marker-cmd") {
			found = true
		}
	}
	if !found {
		t.Fatal("仅重启应执行条目上传后命令")
	}

	// 无可执行命令时返回明确错误
	if _, err := pipeline.StartRestart(e.deps, cfg2, e.entry("build/rs.jar", restartDir, ""), "manual"); err == nil {
		t.Fatal("没有上传后命令时 StartRestart 应报错")
	}
}

// FT-6-06b 停止运行：长命令运行中 Stop 后进入终态（取消或执行超时失败）。
func TestFT6_06b_StopRun(t *testing.T) {
	e := newE2EEnv(t)
	remoteDir := e.remoteDir("app6")
	e.makeArtifact("build/stop.jar", "stop")
	_ = e.st.SetSetting("exec_timeout_secs", "2")

	cfg := e.config("cfg-stop", remoteDir, nil)
	entries := e.entry("build/stop.jar", remoteDir, "block-cmd")
	runID, err := pipeline.StartDeploy(e.deps, cfg, entries, true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(800 * time.Millisecond)
	if active := e.deps.StopRun(runID); !active {
		t.Log("StopRun 返回 false：运行可能已结束（环境较快），继续等待终态")
	}
	run := waitRun(t, e.st, runID)
	if run.Status == "success" {
		t.Fatalf("被中止/超时的运行不应成功: %+v", run)
	}
}

// FT-6-07 无目标 / 空条目的入口校验。
func TestFT6_07_EntryValidation(t *testing.T) {
	e := newE2EEnv(t)
	cfg := e.config("cfg-empty", e.remoteDir("x"), nil)
	if _, err := pipeline.StartDeploy(e.deps, cfg, nil, true, "manual"); err == nil {
		t.Fatal("空条目应报错")
	}
	if _, err := pipeline.StartUpload(e.deps, cfg, nil, "manual"); err == nil {
		t.Fatal("仅上传空条目应报错")
	}
}

// FT-6-08 后端命令分发：命令通道接单不阻塞，停止/启动失败均以事件回传 UI。
func TestFT6_08_BackendCommandDispatch(t *testing.T) {
	e := newE2EEnv(t)
	b := backend.New(e.deps)
	b.Start()
	defer b.Stop()

	b.Cmd <- &events.StopDeployCmd{RunID: "missing-run"}
	b.Cmd <- &events.StartDeployCmd{ConfigID: "missing-config"}

	var stopToast, startErrToast bool
	waitFor(t, 10*time.Second, "后端分发两个 Toast 事件", func() bool {
		stopToast, startErrToast = false, false
		for _, ev := range e.sink.Snapshot() {
			toast, ok := ev.(events.Toast)
			if !ok {
				continue
			}
			if strings.Contains(toast.Message, "任务不存在或已结束") {
				stopToast = true
			}
			if !toast.OK && strings.Contains(toast.Message, "启动部署失败") {
				startErrToast = true
			}
		}
		return stopToast && startErrToast
	})
}

// FT-6-08b 点击停止立即收尾：不等流水线协程退出，后台立刻把 run 置为失败并推送 DeployFinished(OK=false)，
// 同时往 run 日志写入停止说明，保证界面状态和按钮瞬间恢复可用、可以立刻重新打包。
func TestFT6_08b_StopDeployImmediateFinish(t *testing.T) {
	e := newE2EEnv(t)
	b := backend.New(e.deps)
	b.Start()
	defer b.Stop()

	cfg := e.config("cfg-stop-fast", e.remoteDir("stop-fast"), nil)
	runID, err := e.st.CreateRun(cfg.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(e.dataDir, "logs", "runs", runID+".log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRunLogPath(runID, logPath); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	b.Cmd <- &events.StopDeployCmd{RunID: runID}

	waitFor(t, 3*time.Second, "停止后立即收到 DeployFinished", func() bool {
		for _, ev := range e.sink.Snapshot() {
			if f, ok := ev.(events.DeployFinished); ok && f.RunID == runID {
				if f.OK {
					t.Fatal("停止后 DeployFinished.OK 应为 false")
				}
				return true
			}
		}
		return false
	})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("停止收尾耗时过长: %v", elapsed)
	}

	run, err := e.st.GetRun(runID)
	if err != nil || run == nil {
		t.Fatalf("GetRun: run=%v err=%v", run, err)
	}
	if run.Status != "fail" {
		t.Fatalf("停止后状态应为 fail，实际 %q", run.Status)
	}
	data, _ := os.ReadFile(logPath)
	if !strings.Contains(string(data), "[STOP]") {
		t.Fatalf("停止后日志文件应包含 [STOP] 说明，实际内容: %q", string(data))
	}
}
