package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
)

// TestScreens 在无窗口模式下渲染各页面截图，用于 UI 走查与回归对比。
// 仅在设置环境变量 DTK_SCREENSHOT_DIR 时执行，例如：
//
//	$env:DTK_SCREENSHOT_DIR="C:\temp\shots"; go test ./internal/ui -run TestScreens -v
func TestScreens(t *testing.T) {
	outDir := os.Getenv("DTK_SCREENSHOT_DIR")
	if outDir == "" {
		t.Skip("未设置 DTK_SCREENSHOT_DIR，跳过截图渲染")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// ---------- 临时数据目录 + 数据库 ----------
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// ---------- 示例配置（与真实截图一致的 12 条） ----------
	type seedCfg struct {
		name, dir, goal, status string
	}
	cfgs := []seedCfg{
		{"cmdb", `D:\code\bd\cmdb`, "clean package", "success"},
		{"cmdb-tianmen", `D:\code\bd\cmdb-git`, "clean package", "running"},
		{"data", `D:\code\bd\xfyy-monitor-project`, "clean package", "none"},
		{"data-tianmen", `D:\code\bd\xfyy-monitor-project-git`, "clean package", "none"},
		{"inspect", `D:\code\bd\xfyy-monitor-project`, "clean package", "fail"},
		{"monitor", `D:\code\bd\xfyy-monitor-project`, "clean package", "success"},
		{"monitor-dev", `D:\code\bd\xfyy-monitor-project`, "clean package", "success"},
		{"monitor-manager", `D:\code\bd\xfyy-monitor-project`, "clean package", "none"},
		{"vir-tianmen", `D:\code\bd\xfyy-virtualization-project`, "clean package", "none"},
		{"xfmf", `D:\code\bd\xfmf\xfbd`, "clean package", "none"},
		{"xfyy-datacenter-project", `D:\code\bd\xfyy-datacenter-project`, "clean package", "none"},
		{"xfyy-monitor-project-git", `D:\code\bd\xfyy-monitor-project-git`, "", "success"},
	}
	runningIDs := map[string]string{}
	for i, sc := range cfgs {
		id := "cfg-" + sc.name
		goal := sc.goal
		if goal == "" {
			goal = "clean package"
		}
		c := &model.DeployConfig{
			ID: id, Name: sc.name, ProjectDir: sc.dir, BuildGoal: goal, BuildType: "maven",
			ArtifactGlob: "target/*.jar", RemotePath: "/opt/app", MaxParallel: 1,
		}
		if err := db.UpsertConfig(c); err != nil {
			t.Fatal(err)
		}
		switch sc.status {
		case "success":
			rid, _ := db.CreateRun(id, "manual")
			_ = db.FinishRun(rid, true, "部署成功")
		case "fail":
			rid, _ := db.CreateRun(id, "manual")
			_ = db.FinishRun(rid, false, "mvn 构建失败")
		case "running":
			runningIDs[id] = "run-running-0000" + string(rune('0'+i))
		}
	}

	// 历史页样例：主机结果 JSON、打包 / 重启 / 运行中等多种记录
	seedRuns := []struct {
		trigger string
		ok      bool
		summary string
	}{
		{"manual", true, `[{"host_name":"145.170.38.218","ok":true,"message":"上传并重启成功"},{"host_name":"145.170.39.63","ok":true,"message":"上传并重启成功"}]`},
		{"manual", false, `[{"host_name":"145.170.38.218","ok":true,"message":"重启成功"},{"host_name":"145.170.39.63","ok":false,"message":"connection reset by peer"}]`},
		{"restart", true, `[{"host_name":"145.170.38.219","ok":true,"message":"systemctl restart 完成"}]`},
		{"build", true, "[]"},
	}
	for _, sr := range seedRuns {
		rid, _ := db.CreateRun("cfg-cmdb", sr.trigger)
		_ = db.FinishRun(rid, sr.ok, sr.summary)
	}
	_, _ = db.CreateRun("cfg-cmdb", "schedule")

	// ---------- 示例主机（与真实截图一致的 9 台） ----------
	hosts := []struct{ addr, tag string }{
		{"145.170.38.218", ""},
		{"145.170.38.219", ""},
		{"145.170.39.243", ""},
		{"145.170.39.252", ""},
		{"145.170.39.63", ""},
		{"145.170.42.205", "v3.2.1"},
		{"145.170.42.207", ""},
		{"145.170.42.61", ""},
		{"145.170.45.205", "root"},
	}
	for _, h := range hosts {
		if err := db.UpsertHost(&model.Host{
			ID: "host-" + h.addr, Name: h.addr, Host: h.addr, Port: 22,
			Username: "root", AuthType: "password", Tag: h.tag, Group: "Default",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// ---------- 示例设置 ----------
	_ = db.SetSetting("exec_timeout_secs", "120")
	_ = db.SetSetting("maven_path", `D:\code_de\maven-mvnd-1.0.3-windows-amd64\bin\mvnd.exe`)
	_ = db.SetSetting("java_home", `D:\code_de\java\java8`)
	_ = db.SetSetting("log_retention_days", "14")
	_ = db.SetSetting("remote_login_shell", "1")

	// 通知渠道样例（钉钉 / 企业微信 / 飞书 / 自定义 Webhook 各一）
	seedChannels := []struct {
		ch  model.NotifyChannel
		url string
		sec string
	}{
		{model.NotifyChannel{ID: "nch-ding", Name: "运维告警群", Kind: model.NotifyKindDingTalk, MsgFormat: "markdown", AtAll: true, Enabled: true},
			"https://oapi.dingtalk.com/robot/send?access_token=8f3a9c21d4e7b605f1a2c3d4e5f6a7b8", "SECa1b2c3d4e5f6"},
		{model.NotifyChannel{ID: "nch-wecom", Name: "发布通知群", Kind: model.NotifyKindWeCom, MsgFormat: "text", Enabled: true},
			"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=9b2f4c6e-8a10-4d3c-bb7e-1f2a3b4c5d6e", ""},
		{model.NotifyChannel{ID: "nch-feishu", Name: "飞书值班群", Kind: model.NotifyKindFeishu, MsgFormat: "markdown", Enabled: true},
			"https://open.feishu.cn/open-apis/bot/v2/hook/0f3a9c21-7b6d-4e5f-8a9b-0c1d2e3f4a5b", "q9w8e7r6t5y4"},
		{model.NotifyChannel{ID: "nch-webhook", Name: "自建告警网关", Kind: model.NotifyKindWebhook, MsgFormat: "text", Enabled: false},
			"https://hooks.example.com/notify/token-3f9a2b7c1d", ""},
	}
	for i := range seedChannels {
		sc := seedChannels[i]
		sc.ch.CreatedAt = "2026-12-18 10:0" + string(rune('0'+i)) + ":00"
		if err := db.SaveNotifyChannel(&sc.ch, sc.url, sc.sec, false); err != nil {
			t.Fatal(err)
		}
	}

	// 通知记录样例：成功 / 失败（不可重试）/ 重试中（可重试后仍失败）
	logSamples := []struct {
		channelID, channelName, cfgID, runID, event, title, status string
		attempts                                                   int
		lastErr                                                    string
	}{
		{"nch-ding", "运维告警群", "cfg-cmdb", "run-demo-0001", notify.EventRunFailed, "【Deploy Toolkit】cmdb 部署失败", "success", 1, ""},
		{"nch-wecom", "发布通知群", "cfg-cmdb", "run-demo-0002", notify.EventRunSuccess, "【Deploy Toolkit】cmdb 部署成功", "success", 1, ""},
		{"nch-feishu", "飞书值班群", "cfg-inspect", "run-demo-0003", notify.EventRunFailed, "【Deploy Toolkit】inspect 部署失败", "failed", 3, "业务码 310000: sign not match"},
		{"nch-webhook", "自建告警网关", "cfg-monitor", "run-demo-0004", notify.EventRunFailed, "【Deploy Toolkit】monitor 部署失败", "retrying", 2, "HTTP 502: bad gateway"},
	}
	for _, ls := range logSamples {
		lg := &model.NotifyLog{ChannelID: ls.channelID, ChannelName: ls.channelName, ConfigID: ls.cfgID, RunID: ls.runID, Event: ls.event, Title: ls.title, Body: ls.title}
		if err := db.CreateNotifyLog(lg); err != nil {
			t.Fatal(err)
		}
		if ls.attempts > 0 {
			_ = db.UpdateNotifyLogResult(lg.ID, ls.status, ls.attempts, ls.lastErr)
		}
	}

	// ---------- 组装 App ----------
	runsDir := filepath.Join(dir, "logs", "runs")
	_ = os.MkdirAll(runsDir, 0o700)
	evt := make(chan events.UiEvent, 16)
	pool := ssh.NewPool(filepath.Join(dir, "known_hosts"))
	deps := pipeline.NewDeps(db, pool, evt, dir, runsDir)
	be := backend.New(deps)
	app := NewApp(be, db)
	app.activeRun = runningIDs
	app.testResult["host-145.170.38.218"] = "连接成功 (12ms)"
	app.testResultOK["host-145.170.38.218"] = true
	app.testResult["host-145.170.38.219"] = "dial tcp: i/o timeout"
	app.testResultOK["host-145.170.38.219"] = false
	sampleCommands := []string{
		"systemctl restart cmdb",
		"/opt/app/restart.sh --force",
		"tail -n 100 /opt/app/logs/app.log",
		"systemctl restart collector",
		"/opt/app/stop.sh && /opt/app/start.sh",
		"journalctl -u app -n 200 --no-pager",
		"chmod +x /opt/app/deploy.sh && /opt/app/deploy.sh",
		"systemctl status cmdb --no-pager",
		"rsync -avz /tmp/app.jar /opt/app/",
		"/opt/app/health-check.sh",
		"systemctl daemon-reload && systemctl restart app",
		"tail -f /opt/app/logs/error.log",
	}
	for _, cmd := range sampleCommands {
		_ = db.AddSavedCommand(cmd)
	}
	app.reloadSnapshots()

	// 给详情页准备一些运行历史与定时任务样例
	_ = db.UpsertSchedule(&model.Schedule{ID: "sched-demo-1", ConfigID: "cfg-cmdb", ConfigName: "cmdb", Cron: "0 0 3 * * *", Enabled: true, LastRunAt: "2026-12-17 03:00:00"})
	_ = db.UpsertSchedule(&model.Schedule{ID: "sched-demo-2", ConfigID: "cfg-cmdb", ConfigName: "cmdb", Cron: "0 30 4 * * 1", Enabled: false})

	// 日志源样例（5 个，用于日志选择/配置/多标签截图）
	logSources := []model.LogSource{
		{HostID: "host-145.170.39.63", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor.log"},
		{HostID: "host-145.170.39.63", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor-error.log"},
		{HostID: "host-145.170.38.218", Path: "/opt/app/cmdb/logs/app.log"},
		{HostID: "host-145.170.38.218", Path: "/opt/app/cmdb/logs/cmdb-access.log"},
		{HostID: "host-145.170.42.205", Path: "/var/log/messages"},
	}
	if err := db.SaveLogSources("cfg-cmdb", logSources); err != nil {
		t.Fatal(err)
	}
	// 产物与多个目标主机样例（配置详情页 / 动作目标多选截图）
	_ = db.SaveArtifactEntries("cfg-cmdb", []model.ArtifactEntry{
		{
			Artifact: "target/cmdb-1.4.2.jar", AfterCmd: "systemctl restart cmdb", Enabled: true,
			Targets: []model.HostTarget{
				{Host: model.Host{ID: "host-145.170.38.218"}, RemoteDir: "/opt/app/cmdb"},
				{Host: model.Host{ID: "host-145.170.38.219"}, RemoteDir: "/opt/app/cmdb"},
				{Host: model.Host{ID: "host-145.170.39.63"}, RemoteDir: "/opt/app/cmdb"},
			},
		},
		{
			Artifact: "target/cmdb-collector-1.4.2.jar", Enabled: true,
			Targets: []model.HostTarget{
				{Host: model.Host{ID: "host-145.170.42.205"}, RemoteDir: "/opt/xfyy-data"},
			},
		},
	})
	// 多标签样例：长主机名 + 同名文件（不同目录）+ 多个主机
	manyTails := []detailLogTab{
		{HostID: "host-145.170.39.63", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor.log"},
		{HostID: "host-145.170.39.63", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor-error.log"},
		{HostID: "host-145.170.38.218", Path: "/opt/app/cmdb/logs/app.log"},
		{HostID: "host-145.170.38.218", Path: "/opt/app/cmdb/logs/archive/app.log"},
		{HostID: "host-145.170.38.218", Path: "/opt/app/cmdb/logs/cmdb-access.log"},
		{HostID: "host-145.170.42.205", Path: "/var/log/messages"},
		{HostID: "host-145.170.42.205", Path: "/var/log/secure"},
		{HostID: "host-145.170.42.207", Path: "/opt/3.3.1/xfyy-virtualization-project/logs/virtualization-console.log"},
	}
	browseEntries := []model.RemoteEntry{
		{Name: "archive", Path: "/opt/3.3.1/xfyy-monitor/logs/archive", IsDir: true},
		{Name: "backup", Path: "/opt/3.3.1/xfyy-monitor/logs/backup", IsDir: true},
		{Name: "monitor.log", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor.log", Size: 12 * 1024 * 1024},
		{Name: "monitor-error.log", Path: "/opt/3.3.1/xfyy-monitor/logs/monitor-error.log", Size: 2*1024*1024 + 312*1024},
		{Name: "gc.log", Path: "/opt/3.3.1/xfyy-monitor/logs/gc.log", Size: 896 * 1024},
		{Name: "nohup.out", Path: "/opt/3.3.1/xfyy-monitor/logs/nohup.out", Size: 64 * 1024},
		{Name: "application.yml", Path: "/opt/3.3.1/xfyy-monitor/logs/application.yml", Size: 3 * 1024},
		{Name: "startup.sh", Path: "/opt/3.3.1/xfyy-monitor/logs/startup.sh", Size: 1024},
	}

	shotSize := func(name string, dark bool, w, h int, setup func()) {
		tt := ui.NewTester(app.view, w, h)
		tt.SetDark(dark)
		if setup != nil {
			setup()
		}
		tt.Frame()
		img := tt.Image()
		f, err := os.Create(filepath.Join(outDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	shot := func(name string, dark bool, setup func()) {
		shotSize(name, dark, 1360, 860, setup)
	}

	// shotView 用自定义视图渲染局部组件（服务卡片/横幅/弹窗等），便于走查单个组件状态
	shotView := func(name string, dark bool, w, h int, build func(c *ui.Context)) {
		view := func(c *ui.Context) {
			_, p := app.theme(c)
			ui.Column(c.Key("root")).Fill().Background(p.Canvas).Padding(24, 24).Children(func() {
				build(c)
			})
		}
		tt := ui.NewTester(view, w, h)
		tt.SetDark(dark)
		tt.Frame()
		img := tt.Image()
		f, err := os.Create(filepath.Join(outDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	setSvc := func(state, startType string, pid uint32, ready bool, errText string) {
		app.svcLoaded = true
		app.svcState = state
		app.svcStartType = startType
		app.svcAccount = "LocalSystem"
		app.svcPID = pid
		app.svcReady = ready
		app.svcVersion = ""
		app.svcStartedAt = ""
		app.svcDataDir = `C:\ProgramData\DeployToolkit`
		app.svcErr = errText
		app.svcBusy = ""
		app.svcActionErr = ""
		app.svcModal = ""
		app.svcPurge = false
		if state == "running" {
			app.svcVersion = "2.4.0"
			app.svcStartedAt = time.Now().Add(-3*time.Hour - 12*time.Minute).Format("2006-01-02 15:04:05")
		}
	}
	_ = setSvc

	// ---------- Iter 5：插件市场示例数据 ----------
	shaA := "3f9a2b7c1d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcd"
	shaB := "7c21e9d0a4b3c2d1e0f9a8b7c6d5e4f302132435465768798aabbccddeeff001"
	shaC := "9d4c8e7f6a5b4c3d2e1f0a9b8c7d6e5f40312233445566778899aabbccddeeff"
	shaD := "1a2b3c4d5e6f708192a3b4c5d6e7f809a1b2c3d4e5f60718293a4b5c6d7e8f90"
	mkDockerManifest := func(version string) *plugin.Manifest {
		return &plugin.Manifest{
			APIVersion:  plugin.APIVersion,
			Kind:        "step",
			Name:        "docker-build",
			Version:     version,
			Description: "使用 BuildKit 构建 Docker 镜像并可选推送到镜像仓库",
			Author:      "Deploy Toolkit",
			Entrypoint:  map[string]string{"linux-amd64": "bin/docker-build", "windows-amd64": "bin/docker-build.exe"},
			Runtime:     plugin.RuntimeStdio,
			Inputs: &plugin.InputSchema{
				Type: "object",
				Properties: map[string]*plugin.Property{
					"image":      {Type: "string", Description: "镜像名称（不含 tag），如 registry.example.com/cmdb"},
					"dockerfile": {Type: "string", Description: "Dockerfile 路径（相对项目目录）", Default: "Dockerfile"},
					"tag":        {Type: "string", Description: "镜像标签", Default: "latest"},
				},
				Required: []string{"image"},
			},
			Outputs:           []string{"image"},
			Permissions:       []string{"exec", "network"},
			MinToolkitVersion: "2.0.0",
			ProtocolVersion:   plugin.ProtocolVersion,
		}
	}
	mkSimpleManifest := func(name, version, kind, desc string, perms []string) *plugin.Manifest {
		return &plugin.Manifest{
			APIVersion:      plugin.APIVersion,
			Kind:            kind,
			Name:            name,
			Version:         version,
			Description:     desc,
			Author:          "社区贡献者",
			Entrypoint:      map[string]string{"linux-amd64": "bin/plugin", "windows-amd64": "bin/plugin.exe"},
			Runtime:         plugin.RuntimeStdio,
			Inputs:          &plugin.InputSchema{Type: "object", Properties: map[string]*plugin.Property{}},
			Permissions:     perms,
			ProtocolVersion: plugin.ProtocolVersion,
		}
	}
	dockerReadme := strings.Join([]string{
		"# docker-build",
		"",
		"在构建阶段之后调用本机 Docker（BuildKit）构建镜像，可选推送。",
		"",
		"## 参数",
		"- image：镜像名称（必填）",
		"- dockerfile：Dockerfile 路径，默认 Dockerfile",
		"- tag：镜像标签，默认 latest",
		"",
		"## 输出",
		"- image：完整镜像引用 image:tag",
	}, "\n")
	seedIndex := &plugin.Index{
		Version:     1,
		GeneratedAt: "2026-12-19 08:00:00",
		Plugins: []plugin.IndexPlugin{
			{
				Name: "docker-build", Description: "使用 BuildKit 构建 Docker 镜像并可选推送到镜像仓库", Author: "Deploy Toolkit",
				Tier: plugin.TierOfficial, Repo: "github.com/deploy-toolkit/docker-build", Latest: "1.2.0", Readme: dockerReadme,
				Manifest: mkDockerManifest("1.2.0"),
				Versions: []plugin.IndexVersion{
					{Version: "1.2.0", MinToolkitVersion: "2.0.0", Source: "https://plugins.deploy-toolkit.dev/docker-build/1.2.0.tar.gz", SHA256: shaA, Sig: "c2lnbmF0dXJl", SigKeyID: "official", Permissions: []string{"exec", "network"}},
					{Version: "1.1.0", MinToolkitVersion: "2.0.0", Source: "https://plugins.deploy-toolkit.dev/docker-build/1.1.0.tar.gz", SHA256: shaB, Sig: "c2lnbmF0dXJl", SigKeyID: "official", Permissions: []string{"exec", "network"}},
					{Version: "1.0.0", MinToolkitVersion: "2.0.0", Source: "https://plugins.deploy-toolkit.dev/docker-build/1.0.0.tar.gz", SHA256: shaA, Sig: "c2lnbmF0dXJl", SigKeyID: "official", Permissions: []string{"exec"}, Revoked: true, RevokedReason: "Dockerfile 路径处理缺陷，可能导致构建上下文泄露"},
				},
			},
			{
				Name: "feishu-notify", Description: "通过飞书群机器人发送卡片消息，支持 @ 负责人", Author: "Deploy Toolkit",
				Tier: plugin.TierVerified, Repo: "github.com/deploy-toolkit/feishu-notify", Latest: "2.0.0",
				Readme:   "# feishu-notify\n\n向飞书群机器人发送构建结果卡片。\n\n## 参数\n- webhook：机器人地址\n- at_all：是否 @所有人\n",
				Manifest: mkSimpleManifest("feishu-notify", "2.0.0", "notifier", "通过飞书群机器人发送卡片消息，支持 @ 负责人", []string{"network"}),
				Versions: []plugin.IndexVersion{
					{Version: "2.0.0", Source: "https://plugins.deploy-toolkit.dev/feishu-notify/2.0.0.tar.gz", SHA256: shaB, Sig: "c2lnbmF0dXJl", SigKeyID: "verified", Permissions: []string{"network"}},
					{Version: "1.4.0", Source: "https://plugins.deploy-toolkit.dev/feishu-notify/1.4.0.tar.gz", SHA256: shaA, Sig: "c2lnbmF0dXJl", SigKeyID: "verified", Permissions: []string{"network"}},
				},
			},
			{
				Name: "dingtalk-notify", Description: "钉钉群机器人通知，支持加签与 Markdown 格式", Author: "Deploy Toolkit",
				Tier: plugin.TierVerified, Repo: "github.com/deploy-toolkit/dingtalk-notify", Latest: "1.3.0",
				Readme:   "# dingtalk-notify\n\n向钉钉群机器人发送 Markdown 消息。\n",
				Manifest: mkSimpleManifest("dingtalk-notify", "1.3.0", "notifier", "钉钉群机器人通知，支持加签与 Markdown 格式", []string{"network"}),
				Versions: []plugin.IndexVersion{
					{Version: "1.3.0", Source: "https://plugins.deploy-toolkit.dev/dingtalk-notify/1.3.0.tar.gz", SHA256: shaA, Permissions: []string{"network"}},
				},
			},
			{
				Name: "git-size-check", Description: "检查构建产物与仓库体积，超阈值时阻断部署", Author: "community-dev",
				Tier: plugin.TierCommunity, Repo: "github.com/community-dev/git-size-check", Latest: "0.3.0",
				Readme:   "# git-size-check\n\n检查仓库与产物体积。\n",
				Manifest: mkSimpleManifest("git-size-check", "0.3.0", "step", "检查构建产物与仓库体积，超阈值时阻断部署", []string{"fs-read"}),
				Versions: []plugin.IndexVersion{
					{Version: "0.3.0", Source: "https://plugins.example.dev/git-size-check/0.3.0.tar.gz", SHA256: shaD, Permissions: []string{"fs-read"}},
					{Version: "0.2.0", Source: "https://plugins.example.dev/git-size-check/0.2.0.tar.gz", SHA256: shaA, Permissions: []string{"fs-read"}},
				},
			},
			{
				Name: "k8s-rollout", Description: "执行 kubectl rollout 并等待 Deployment 就绪", Author: "community-dev",
				Tier: plugin.TierCommunity, Repo: "github.com/community-dev/k8s-rollout", Latest: "0.9.1",
				Readme:   "# k8s-rollout\n\n执行 kubectl set image 并等待 rollout 完成。\n",
				Manifest: mkSimpleManifest("k8s-rollout", "0.9.1", "step", "执行 kubectl rollout 并等待 Deployment 就绪", []string{"exec", "network", "fs-read"}),
				Versions: []plugin.IndexVersion{
					{Version: "0.9.1", Source: "https://plugins.example.dev/k8s-rollout/0.9.1.tar.gz", SHA256: shaB, Permissions: []string{"exec", "network", "fs-read"}},
				},
			},
		},
	}
	seedInstalled := []plugin.InstalledPlugin{
		{
			Record:   model.PluginRecord{Name: "docker-build", Version: "1.1.0", Kind: "step", Description: "使用 BuildKit 构建 Docker 镜像并可选推送到镜像仓库", Source: "official", SHA256: shaB, Tier: plugin.TierOfficial, Enabled: true, InstalledAt: "2026-12-15 10:21:08", LastUsedAt: "2026-12-19 09:42:10"},
			Manifest: mkDockerManifest("1.1.0"), Active: true, Enabled: true, Versions: []string{"1.1.0"}, UpgradeTo: "1.2.0", Dir: `C:\ProgramData\DeployToolkit\plugins\docker-build\1.1.0`,
		},
		{
			Record:   model.PluginRecord{Name: "feishu-notify", Version: "2.0.0", Kind: "notifier", Description: "通过飞书群机器人发送卡片消息，支持 @ 负责人", Source: "verified", SHA256: shaB, Tier: plugin.TierVerified, Enabled: true, InstalledAt: "2026-12-16 14:05:33", LastUsedAt: "2026-12-18 18:10:02"},
			Manifest: mkSimpleManifest("feishu-notify", "2.0.0", "notifier", "通过飞书群机器人发送卡片消息，支持 @ 负责人", []string{"network"}), Active: true, Enabled: true, Versions: []string{"2.0.0", "1.4.0"}, Dir: `C:\ProgramData\DeployToolkit\plugins\feishu-notify\2.0.0`,
		},
		{
			Record:   model.PluginRecord{Name: "git-size-check", Version: "0.3.0", Kind: "step", Description: "检查构建产物与仓库体积，超阈值时阻断部署", Source: "community", SHA256: shaD, Tier: plugin.TierCommunity, Enabled: false, InstalledAt: "2026-12-10 09:12:40"},
			Manifest: mkSimpleManifest("git-size-check", "0.3.0", "step", "检查构建产物与仓库体积，超阈值时阻断部署", []string{"fs-read"}), Active: true, Enabled: false, Versions: []string{"0.3.0"}, Dir: `C:\ProgramData\DeployToolkit\plugins\git-size-check\0.3.0`,
		},
	}
	setPlugins := func(online bool, installed []plugin.InstalledPlugin) {
		app.pluginInstalled = installed
		app.pluginInstalledLoaded = true
		app.pluginInstalledErr = ""
		app.pluginIndexLoaded = true
		app.pluginIndexFetchedAt = "2026-12-19 08:00:00"
		app.pluginIndexErr = ""
		app.pluginIndexStale = false
		app.pluginIndexLoading = false
		app.pluginQuery = ""
		app.pluginModal = ""
		app.pluginModalTitle = ""
		app.pluginInstallErr = ""
		app.pluginInstalling = false
		app.pluginBusy = ""
		app.pluginModalForce = false
		app.pluginConfirmRemove = ""
		app.pluginRemoveRefs = nil
		if installed == nil {
			app.pluginInstalledLoaded = true
		}
		if online {
			app.pluginIndex = seedIndex
		} else {
			app.pluginIndex = nil
		}
	}

	// 宽屏（接近真实最大化窗口）下的布局检查：主导航应保持居中、卡片按 3 列以上排布
	shotSize("home-wide-dark", true, 1920, 1100, func() { app.navTab = 0; app.detailOpen = false; app.scene = viewModeCard; app.cfgFilter = "" })
	for _, mode := range []struct {
		suffix string
		dark   bool
	}{{"dark", true}, {"light", false}} {
		shot("home-card-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.detailOpen = false
			app.scene = viewModeCard
			app.cfgFilter = ""
			app.modalOpen = false
		})
		shot("home-list-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.detailOpen = false
			app.scene = viewModeList
			app.selectedCfgIDs = map[string]bool{"cfg-cmdb": true, "cfg-data": true}
		})
		shot("home-filter-"+mode.suffix, mode.dark, func() { app.navTab = 0; app.detailOpen = false; app.scene = viewModeCard; app.cfgFilter = "success" })
		shot("hosts-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.editingHost = false
			app.cfgFilter = ""
			app.hostsTab = "hosts"
			app.selectedHostIDs = map[string]bool{"host-145.170.38.218": true, "host-145.170.38.219": true}
		})
		shot("hosts-probe-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.editingHost = false
			app.hostsTab = "hosts"
			app.probeRunning = true
			app.probeTotal = 9
			app.probeDone = 4
			app.probeOK = 3
			app.probeFail = 1
		})
		shot("hosts-commands-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.hostsTab = "commands"
			app.selectedCmdIDs = map[string]bool{
				"systemctl restart cmdb":      true,
				"/opt/app/restart.sh --force": true,
			}
		})
		shot("hosts-edit-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.hostsTab = "hosts"
			app.probeRunning, app.probeTotal, app.probeDone, app.probeOK, app.probeFail = false, 0, 0, 0, 0
			app.hf = hostForm{Name: "web-prod-01", Addr: "145.170.38.218", Port: "22", Username: "root", AuthType: "password", Tag: "prod", Password: "demo-pass"}
			app.resetHostFormState()
			app.editingHost = true
		})
		shot("hosts-edit-tag-add-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.hostsTab = "hosts"
			app.probeRunning, app.probeTotal, app.probeDone, app.probeOK, app.probeFail = false, 0, 0, 0, 0
			app.hf = hostForm{Name: "web-prod-01", Addr: "145.170.38.218", Port: "22", Username: "root", AuthType: "password", Password: "demo-pass"}
			app.resetHostFormState()
			app.hfTagAddOpen = true
			app.hfNewTag = "staging"
			app.editingHost = true
		})
		shot("hosts-edit-key-"+mode.suffix, mode.dark, func() {
			app.navTab = 1
			app.hostsTab = "hosts"
			app.probeRunning, app.probeTotal, app.probeDone, app.probeOK, app.probeFail = false, 0, 0, 0, 0
			app.hf = hostForm{ID: "host-145.170.38.218", Name: "web-prod-01", Addr: "145.170.38.218", Port: "22", Username: "root", AuthType: "private_key", KeyPath: "~/.ssh/id_rsa", Tag: "prod", Passphrase: "demo-pass"}
			app.resetHostFormState()
			app.hfShowPh = true
			app.editingHost = true
			app.hfTestDone = true
			app.hfTestOK = true
			app.hfTestMsg = "连接正常 145.170.38.218:22"
			app.hfTestSig = hostFormTestSig(app.hf)
		})
		shot("settings-"+mode.suffix, mode.dark, func() {
			app.navTab = 3
			app.settingsTab = 0
			app.editingHost = false
			app.notifyFormOpen = false
			app.notifyFormErr = ""
			app.notifyChErr = ""
			app.notifyConfirmDel = ""
			app.notifyChLoaded = false // 触发重新加载真实渠道列表
		})
		shotSize("settings-full-"+mode.suffix, mode.dark, 1360, 1500, func() {
			app.navTab = 3
			app.settingsTab = 0
			app.editingHost = false
			app.notifyChLoaded = false
			app.notifyLogsLoaded = false
		})
		shotSize("settings-toolchains-"+mode.suffix, mode.dark, 1360, 1500, func() {
			app.navTab = 3
			app.settingsTab = 0
			app.notifyChLoaded = false
			app.notifyFormOpen = false
			app.notifyLogsLoaded = false
			app.toolProbe = map[string]string{
				"gradle": "✓ Gradle 8.7",
				"go":     "✓ go version go1.27.3 windows/amd64",
				"node":   "✓ v20.11.0",
				"python": "✗ 未找到 Python（已尝试：设置页路径；PATH 中未找到 python3 / python）",
			}
		})
		shotSize("settings-notify-records-"+mode.suffix, mode.dark, 1360, 1700, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.notifyChLoaded = false
			app.notifyFormOpen = false
			app.notifyLogsFilter = ""
			app.notifyLogsLoaded = false
		})
		shotSize("settings-notify-empty-"+mode.suffix, mode.dark, 1360, 1400, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.notifyChLoaded = true
			app.notifyChannels = nil
			app.notifyChErr = ""
			app.notifyFormOpen = false
			app.notifyConfirmDel = ""
		})
		shotSize("settings-notify-form-"+mode.suffix, mode.dark, 1360, 1600, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.notifyChLoaded = false
			app.notifyConfirmDel = ""
			app.openNotifyForm(nil)
			app.notifyFormN.Name = "生产发布通知"
			app.notifyFormN.Format = "Markdown"
			app.notifyFormN.URL = "oapi.dingtalk.com/robot/send?access_token=abc"
			app.notifyFormN.Secret = "SECa1b2c3d4e5f6"
			app.notifyFormN.AtAll = true
			app.notifyFormErrField = "url"
			app.notifyFormErr = "消息地址必须以 http:// 或 https:// 开头"
			app.notifyFormErrSig = notifyFormSig(app.notifyFormN)
		})
		// ---------- Iter 4：后台服务卡片各状态 / 弹窗 / 运行中横幅 ----------
		shotView("settings-service-not-installed-"+mode.suffix, mode.dark, 1120, 320, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			_, p := app.theme(c)
			app.serviceCard(c, p)
		})
		shotView("settings-service-stopped-"+mode.suffix, mode.dark, 1120, 320, func(c *ui.Context) {
			setSvc("stopped", "delayed_auto", 0, false, "")
			_, p := app.theme(c)
			app.serviceCard(c, p)
		})
		shotView("settings-service-running-"+mode.suffix, mode.dark, 1120, 320, func(c *ui.Context) {
			setSvc("running", "delayed_auto", 8124, true, "")
			_, p := app.theme(c)
			app.serviceCard(c, p)
		})
		shotView("settings-service-error-"+mode.suffix, mode.dark, 1120, 320, func(c *ui.Context) {
			setSvc("paused", "manual", 0, false, "")
			_, p := app.theme(c)
			app.serviceCard(c, p)
		})
		shotView("service-install-modal-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.svcInstall = serviceInstallForm{Migrate: true, StartType: "delayed", Account: "LocalSystem"}
			app.svcModal = "install"
			_, p := app.theme(c)
			app.serviceModals(c, p)
		})
		shotView("service-uninstall-modal-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setSvc("running", "delayed_auto", 8124, true, "")
			app.svcPurge = false
			app.svcModal = "uninstall"
			_, p := app.theme(c)
			app.serviceModals(c, p)
		})
		shot("home-service-banner-"+mode.suffix, mode.dark, func() {
			setSvc("running", "delayed_auto", 8124, true, "")
			app.navTab = 0
			app.detailOpen = false
			app.scene = viewModeCard
			app.cfgFilter = ""
		})
		// ---------- Iter 5：插件市场页面 / 弹窗 / 配置详情插件步骤 ----------
		shot("plugins-page-"+mode.suffix, mode.dark, func() {
			app.navTab = 2
			app.detailOpen = false
			app.editingHost = false
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
		})
		shot("plugins-empty-offline-"+mode.suffix, mode.dark, func() {
			app.navTab = 2
			setPlugins(false, nil)
			app.pluginIndexErr = "Get \"https://raw.githubusercontent.com/deploy-toolkit/plugins-index/main/index.json\": dial tcp: lookup raw.githubusercontent.com: no such host"
		})
		shot("plugins-search-empty-"+mode.suffix, mode.dark, func() {
			app.navTab = 2
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.pluginQuery = "terraform"
		})
		shotView("plugins-detail-"+mode.suffix, mode.dark, 1360, 900, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.pluginDetailName = "docker-build"
			app.pluginDetailVersion = "1.2.0"
			app.pluginModal = "detail"
			_, p := app.theme(c)
			app.pluginModals(c, p)
		})
		shotView("plugins-install-confirm-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.pluginPlan = &plugin.InstallPlan{
				Name: "docker-build", Version: "1.2.0", Kind: "step",
				Description: "使用 BuildKit 构建 Docker 镜像并可选推送到镜像仓库", Author: "Deploy Toolkit",
				Tier: plugin.TierOfficial, Source: "official", SHA256: shaA, SigStatus: "已验证（官方）",
				Permissions: []string{"exec", "network"}, Manifest: mkDockerManifest("1.2.0"), Readme: dockerReadme, UpgradeFrom: "1.1.0",
			}
			app.pluginModal = "confirm"
			app.pluginModalForce = false
			_, p := app.theme(c)
			app.pluginModals(c, p)
		})
		shotView("plugins-install-error-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.pluginModal = "error"
			app.pluginModalTitle = "安装失败"
			app.pluginInstallErr = "sha256 校验失败：期望 " + shaA[:12] + "…，实际 7c21e9d0a4b3…（下载文件可能被篡改，已中止安装）"
			_, p := app.theme(c)
			app.pluginModals(c, p)
		})
		shotView("plugins-uninstall-blocked-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.pluginConfirmRemove = "docker-build"
			app.pluginRemoveRefs = []string{"配置「cmdb」· 插件步骤 #1", "配置「monitor」· 插件步骤 #2"}
			app.pluginModal = "uninstall"
			_, p := app.theme(c)
			app.pluginModals(c, p)
		})
		shotView("detail-plugin-steps-"+mode.suffix, mode.dark, 1120, 420, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.detail.form.PluginSteps = []pluginStepForm{
				{Plugin: "docker-build", Version: "1.1.0", ArgsJSON: `{"image":"registry.example.com/cmdb","tag":"1.4.2"}`},
				{Plugin: "feishu-notify", Version: "", ArgsJSON: ``},
			}
			_, p := app.theme(c)
			app.detailPluginStepsCard(c, p)
		})
		shotView("detail-plugin-steps-missing-"+mode.suffix, mode.dark, 1120, 420, func(c *ui.Context) {
			setPlugins(true, append([]plugin.InstalledPlugin(nil), seedInstalled...))
			app.detail.form.PluginSteps = []pluginStepForm{
				{Plugin: "k8s-rollout", Version: "0.9.1", ArgsJSON: `{"deployment":"cmdb","namespace":"prod"}`},
				{Plugin: "git-size-check", Version: "", ArgsJSON: ``},
				{Plugin: "docker-build", Version: "1.2.0", ArgsJSON: `{"image":"registry.example.com/cmdb"}`},
			}
			_, p := app.theme(c)
			app.detailPluginStepsCard(c, p)
		})
		// ---------- Iter 6：托盘与退出（T-S-08） ----------
		shotView("settings-scheduler-pause-"+mode.suffix, mode.dark, 1120, 220, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.schedPaused = false
			_, p := app.theme(c)
			app.schedulerPauseCard(c, p)
		})
		shotView("settings-close-behavior-"+mode.suffix, mode.dark, 1120, 240, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.setCloseAction = "tray"
			_, p := app.theme(c)
			app.closeBehaviorCard(c, p)
		})
		shotView("tray-exit-modal-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.trayAvailable = true
			app.exitRunning = []string{"cmdb-tianmen", "monitor-dev"}
			app.exitTotal = 2
			app.trayModal = "exit"
			_, p := app.theme(c)
			app.trayModals(c, p)
		})
		shotView("tray-about-modal-"+mode.suffix, mode.dark, 1360, 860, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.trayAvailable = true
			app.trayModal = "about"
			_, p := app.theme(c)
			app.trayModals(c, p)
		})
		// 重置托盘弹窗状态，避免影响后续截图
		app.trayModal = ""
		app.trayAvailable = false
		app.exitRunning = nil
		app.exitTotal = 0
		app.setCloseAction = "tray"

		// ---------- Iter 7：通知发送策略（T-N-09） ----------
		shotView("settings-notify-policy-"+mode.suffix, mode.dark, 1120, 300, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.notifyPolicyLoaded = true
			app.notifyPolicyInput = "23:00-07:00"
			app.notifyPolicySaved = "23:00-07:00"
			app.notifyPolicyErr = ""
			app.notifyPolicyBad = ""
			_, p := app.theme(c)
			app.notifyPolicyCard(c, p)
		})
		shotView("settings-notify-policy-error-"+mode.suffix, mode.dark, 1120, 360, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.notifyPolicyLoaded = true
			app.notifyPolicyInput = "25:99-07:00"
			app.notifyPolicySaved = "23:00-07:00"
			app.notifyPolicyBad = "25:99-07:00"
			app.notifyPolicyErr = notifyPolicyErrText
			_, p := app.theme(c)
			app.notifyPolicyCard(c, p)
		})
		shotView("notify-logs-deferred-"+mode.suffix, mode.dark, 1120, 360, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.notifyLogsLoaded = true
			app.notifyLogsSeen = app.notifyLogsStamp
			app.notifyLogsErr = ""
			app.notifyLogsFilter = ""
			app.notifyLogs = []model.NotifyLog{
				{ID: "nl-def-1", ChannelID: "ch-1", ChannelName: "运维告警群", ConfigID: "cfg-1", RunID: "r-1",
					Event: "run_success", Title: "【Deploy Toolkit】cmdb 部署成功", Body: "配置：cmdb",
					Status: "deferred", NotBefore: "2026-12-21 07:00:00", CreatedAt: "2026-12-20 23:15:42", UpdatedAt: "2026-12-20 23:15:42"},
				{ID: "nl-pend-1", ChannelID: "ch-2", ChannelName: "发布通知群", ConfigID: "cfg-2", RunID: "r-2",
					Event: "run_failed", Title: "【Deploy Toolkit】monitor 部署失败", Body: "原因：连接超时",
					Status: "pending", CreatedAt: "2026-12-20 22:40:11", UpdatedAt: "2026-12-20 22:40:11"},
				{ID: "nl-ok-1", ChannelID: "ch-1", ChannelName: "运维告警群", ConfigID: "cfg-1", RunID: "r-0",
					Event: "run_failed", Title: "【Deploy Toolkit】cmdb 部署失败", Body: "原因：测试失败",
					Status: "success", Attempts: 1, CreatedAt: "2026-12-20 21:05:09", UpdatedAt: "2026-12-20 21:05:10"},
				{ID: "nl-fail-1", ChannelID: "ch-4", ChannelName: "自建告警网关", ConfigID: "cfg-3", RunID: "r-3",
					Event: "schedule_timeout", Title: "【Deploy Toolkit】data 定时任务超时", Body: "超过 30 分钟未完成",
					Status: "failed", Attempts: 4, LastError: "HTTP 502: bad gateway", CreatedAt: "2026-12-20 20:11:30", UpdatedAt: "2026-12-20 20:11:45"},
			}
			_, p := app.theme(c)
			app.notifyLogsCard(c, p)
		})
		// 重置通知策略与记录列表状态，避免影响后续截图
		app.notifyPolicyLoaded = false
		app.notifyPolicyInput = ""
		app.notifyPolicySaved = ""
		app.notifyPolicyBad = ""
		app.notifyPolicyErr = ""
		app.notifyLogs = nil
		app.notifyLogsLoaded = false

		// ---------- Iter 8：入站回调（T-N-10） ----------
		const demoInboundSecret = "9f2c4e7a1b6d8c0f3a5e7b9d1c3f5a7e9b1d3f5a7c9e1b3d5f7a9c1e3b5d7f9a"
		shotView("settings-inbound-card-"+mode.suffix, mode.dark, 1120, 500, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = true
			app.inboundVisible = true
			app.inboundEnabled = true
			app.inboundPort = "8787"
			app.inboundPublicURL = "https://dtk.example.com"
			app.inboundHasSecret = true
			app.inboundSecretReveal = demoInboundSecret
			app.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
			app.inboundErr = ""
			app.inboundBad = ""
			app.inboundStatusGot = true
			app.inboundStatusAddr = "127.0.0.1:8787"
			app.inboundStatusErr = ""
			_, p := app.theme(c)
			app.inboundCard(c, p)
		})
		shotView("settings-inbound-error-"+mode.suffix, mode.dark, 1120, 520, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = true
			app.inboundVisible = true
			app.inboundEnabled = true
			app.inboundPort = "99999"
			app.inboundPublicURL = ""
			app.inboundHasSecret = true
			app.inboundSecretReveal = ""
			app.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
			app.inboundErr = inboundErrPort
			app.inboundBad = "99999"
			app.inboundStatusGot = true
			app.inboundStatusAddr = ""
			app.inboundStatusErr = ""
			_, p := app.theme(c)
			app.inboundCard(c, p)
		})
		shotView("settings-inbound-disabled-"+mode.suffix, mode.dark, 1120, 460, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = true
			app.inboundVisible = true
			app.inboundEnabled = false
			app.inboundPort = "8787"
			app.inboundPublicURL = ""
			app.inboundHasSecret = true
			app.inboundSecretReveal = ""
			app.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
			app.inboundErr = ""
			app.inboundBad = ""
			app.inboundStatusGot = true
			app.inboundStatusAddr = ""
			app.inboundStatusErr = ""
			_, p := app.theme(c)
			app.inboundCard(c, p)
		})
		shotView("notify-logs-inbound-"+mode.suffix, mode.dark, 1120, 380, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.notifyLogsLoaded = true
			app.notifyLogsSeen = app.notifyLogsStamp
			app.notifyLogsErr = ""
			app.notifyLogsFilter = ""
			app.notifyLogs = []model.NotifyLog{
				{ID: "nl-inb-1", ChannelID: "inbound", ChannelName: "入站通知", Event: "inbound.message",
					Title: "磁盘告警", Body: "/data 使用率 92%，请尽快清理", Status: "success", Attempts: 1,
					CreatedAt: "2026-12-21 09:12:40", UpdatedAt: "2026-12-21 09:12:40"},
				{ID: "nl-inb-2", ChannelID: "inbound", ChannelName: "入站通知", Event: "inbound.message",
					Title: "构建机器离线", Body: "node-3 心跳丢失超过 3 分钟", Status: "success", Attempts: 1,
					CreatedAt: "2026-12-21 08:47:05", UpdatedAt: "2026-12-21 08:47:05"},
				{ID: "nl-ok-1", ChannelID: "ch-1", ChannelName: "运维告警群", ConfigID: "cfg-1", RunID: "r-0",
					Event: "run_failed", Title: "【Deploy Toolkit】cmdb 部署失败", Body: "原因：测试失败",
					Status: "success", Attempts: 1, HTTPStatus: 200, DurationMS: 138,
					ResponseSummary: `{"errcode":0,"errmsg":"ok"}`, CreatedAt: "2026-12-21 08:05:09", UpdatedAt: "2026-12-21 08:05:10"},
			}
			_, p := app.theme(c)
			app.notifyLogsCard(c, p)
		})
		// 重置入站回调与通知记录状态，避免影响后续截图
		app.inboundLoaded = false
		app.inboundVisible = false
		app.inboundEnabled = false
		app.inboundPort = ""
		app.inboundPublicURL = ""
		app.inboundHasSecret = false
		app.inboundSecretReveal = ""
		app.inboundSecretMask = ""
		app.inboundErr = ""
		app.inboundBad = ""
		app.inboundStatusGot = false
		app.inboundStatusAddr = ""
		app.inboundStatusErr = ""
		app.notifyLogs = nil
		app.notifyLogsLoaded = false

		// ---------- Iter 9：notifier 插件通知渠道（T-P-08） ----------
		notifierSlack := plugin.InstalledPlugin{
			Record:   model.PluginRecord{Name: "slack", Version: "1.0.0", Kind: "notifier", Description: "通过 Slack Incoming Webhook 发送告警消息", Source: "community", SHA256: shaC, Tier: plugin.TierCommunity, Enabled: true, InstalledAt: "2026-12-20 11:30:00"},
			Manifest: mkSimpleManifest("slack", "1.0.0", "notifier", "通过 Slack Incoming Webhook 发送告警消息", []string{"network"}), Active: true, Enabled: true, Versions: []string{"1.0.0"}, Dir: `C:\ProgramData\DeployToolkit\plugins\slack\1.0.0`,
		}
		pluginChannels := []model.NotifyChannel{
			{ID: "nch-slack", Name: "Slack 告警", Kind: "plugin:slack", URLMask: `{"webhook_url":"https://hooks.slack.com/services/…","channel":"#ops"}`, MsgFormat: "markdown", HasSecret: true, Enabled: true},
			{ID: "nch-tg", Name: "Telegram 值班群", Kind: "plugin:telegram", URLMask: `https://api.telegram.org/bot****/sendMessage`, MsgFormat: "text", Enabled: true},
		}
		shotView("settings-notify-plugin-list-"+mode.suffix, mode.dark, 1120, 320, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.notifyChLoaded = true
			app.notifyChannels = pluginChannels
			app.notifyChErr = ""
			app.notifyFormOpen = false
			_, p := app.theme(c)
			app.notifyChannelsCard(c, p)
		})
		shotView("settings-notify-plugin-form-"+mode.suffix, mode.dark, 1120, 680, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			setPlugins(true, append(append([]plugin.InstalledPlugin(nil), seedInstalled...), notifierSlack))
			app.notifyChLoaded = true
			app.notifyChannels = pluginChannels
			app.notifyChErr = ""
			app.openNotifyForm(nil)
			app.notifyFormN.Name = "Slack 发布通知"
			app.notifyFormN.Kind = "插件：slack"
			app.notifyFormN.Format = "Markdown"
			app.notifyFormN.URL = `{"webhook_url":"https://hooks.slack.com/services/T000/B000/XXX","channel":"#release"}`
			app.notifyFormN.Secret = "xoxb-demo-token"
			app.notifyFormN.Enabled = true
			_, p := app.theme(c)
			app.notifyChannelsCard(c, p)
		})
		// 重置插件/通知渠道状态，避免影响后续截图
		app.closeNotifyForm()
		app.notifyChLoaded = false
		app.notifyChannels = nil
		app.notifyChErr = ""

		// 恢复默认（未安装）服务状态与插件状态，避免影响后续详情页截图
		setSvc("not_installed", "unknown", 0, false, "")
		setPlugins(true, nil)
		app.pluginInstalled = nil
		app.pluginInstalledLoaded = true
		app.pluginModal = ""
		shot("detail-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
		})
		shot("detail-logs-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			rid := app.detail.runID
			app.logs[rid] = []logLine{
				{Text: "[16:01:02] ▶ 开始部署 cmdb（触发方式：手动）", Level: events.LevelInfo},
				{Text: "[16:01:02] [1/5] 本地构建：mvn clean package -DskipTests", Level: events.LevelInfo},
				{Text: "[16:01:18] [WARN] 未找到 target/classes 下的静态资源，跳过压缩", Level: events.LevelWarn},
				{Text: "[16:01:42] 构建完成，产物 target/cmdb-1.4.2.jar（48.6 MB）", Level: events.LevelSuccess},
				{Text: "[16:01:43] [2/5] 上传产物 → 145.170.38.218:/opt/app/cmdb", Level: events.LevelInfo},
				{Text: "[16:01:44] [ERROR] 主机 145.170.39.63 上传失败：connection reset by peer", Level: events.LevelError},
				{Text: "[16:01:45] [3/5] 执行远程命令：systemctl restart cmdb", Level: events.LevelInfo},
				{Text: "[16:01:52] ✔ 部署成功，用时 50.2s", Level: events.LevelSuccess},
			}
		})
		shotSize("detail-config-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
		})
		// 多技术栈动态构建表单（识别 → 应用建议 → schema 渲染）：每种栈一个临时项目目录
		mkMarker := func(marker, content string) string {
			dir, err := os.MkdirTemp("", "dtk-ui-build-*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if err := os.WriteFile(filepath.Join(dir, marker), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			return dir
		}
		shotSize("detail-build-gradle-"+mode.suffix, mode.dark, 1360, 1860, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
			app.detail.form.ProjectDir = mkMarker("build.gradle.kts", `plugins { java }`)
			app.detectProject()
		})
		shotSize("detail-build-go-"+mode.suffix, mode.dark, 1360, 1860, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
			app.detail.form.ProjectDir = mkMarker("go.mod", "module example.com/order-svc\n\ngo 1.22\n")
			app.detectProject()
		})
		shotSize("detail-build-npm-"+mode.suffix, mode.dark, 1360, 1860, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
			dir := mkMarker("package.json", `{"name":"web","scripts":{"build":"vite build"}}`)
			if err := os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			app.detail.form.ProjectDir = dir
			app.detectProject()
		})
		shotSize("detail-build-python-"+mode.suffix, mode.dark, 1360, 1860, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
			app.detail.form.ProjectDir = mkMarker("pyproject.toml", "[build-system]\nrequires = [\"setuptools\"]\n")
			app.detectProject()
		})
		shotSize("detail-new-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 0
			app.openNewConfig()
			app.wizard.dir = app.configs[0].ProjectDir
			app.wizard.name = "cmdb"
			app.wizard.detType = "maven"
			app.wizard.detLabel = "已识别为 Maven 项目（pom.xml）"
			app.wizard.detGoal = "clean package"
		})
		app.wizard = newConfigWizardState{} // 向导弹窗用例结束，后续截图不应被遮罩覆盖
		shotSize("detail-new-wizard-hosts-"+mode.suffix, mode.dark, 1360, 900, func() {
			app.navTab = 0
			app.openNewConfig()
			app.wizard.dir = app.configs[0].ProjectDir
			app.wizard.name = "cmdb"
			app.wizard.step = 1
			app.wizard.detType = "maven"
		})
		app.wizard = newConfigWizardState{}
		shotSize("detail-picker-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 1
			if len(app.detail.editEntries) > 0 {
				app.detail.editEntries[0].pickerOpen = true
				app.detail.editEntries[0].pickerSel = map[string]bool{
					"host-145.170.39.243": true,
					"host-145.170.42.205": true,
				}
			}
		})
		shot("detail-targets-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.openTargetPicker("deploy")
		})
		shot("detail-history-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 3
		})
		shot("detail-history-log-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 3
			rid := ""
			for _, r := range app.detail.runs {
				if r.ConfigID == app.detail.cfg.ID {
					rid = r.ID
					break
				}
			}
			if rid == "" {
				rid = app.detail.runID
			}
			app.mu.Lock()
			if rid != "" && len(app.logs[rid]) == 0 {
				app.logs[rid] = []logLine{
					{Text: "[16:01:02] ▶ 开始部署 cmdb（触发方式：手动）", Level: events.LevelInfo},
					{Text: "[16:01:02] [1/5] 本地构建：mvn clean package -DskipTests", Level: events.LevelInfo},
					{Text: "[16:01:18] [WARN] 未找到 target/classes 下的静态资源，跳过压缩", Level: events.LevelWarn},
					{Text: "[16:01:42] 构建完成，产物 target/cmdb-1.4.2.jar（48.6 MB）", Level: events.LevelSuccess},
					{Text: "[16:01:43] [2/5] 上传产物 → 145.170.38.218:/opt/app/cmdb", Level: events.LevelInfo},
					{Text: "[16:01:44] [ERROR] 主机 145.170.39.63 上传失败：connection reset by peer", Level: events.LevelError},
					{Text: "[16:01:45] [3/5] 执行远程命令：systemctl restart cmdb", Level: events.LevelInfo},
					{Text: "[16:01:52] ✔ 部署成功，用时 50.2s", Level: events.LevelSuccess},
				}
				app.logLoaded[rid] = true
			}
			app.mu.Unlock()
			app.detail.histRunID = rid
			app.detail.histLogList.ScrollToEnd()
		})
		shot("detail-sched-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 2
		})
		shotSize("detail-notify-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 2
		})
		shot("detail-logs-picker-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.pickerOpen = true
		})
		shot("detail-logs-config-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.logCfgOpen = true
			h := app.hostSnapshot("host-145.170.39.63")
			app.detail.newLogHost = hostLabel(*h)
			app.detail.newLogPath = "/opt/3.3.1/xfyy-monitor/logs/monitor.log"
			app.detail.browseOpen = true
			app.detail.browseHostID = "host-145.170.39.63"
			app.detail.browsePath = "/opt/3.3.1/xfyy-monitor/logs"
			app.detail.browseInput = "/opt/3.3.1/xfyy-monitor/logs"
			app.detail.browseEntries = browseEntries
		})
		shot("detail-logs-many-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.openTails = append([]detailLogTab(nil), manyTails...)
			app.detail.logView = 4
			app.detail.autoScroll = true
			app.detail.revealLogTab = true
			app.mu.Lock()
			app.tailLines[detailTailKey("host-145.170.38.218", "/opt/app/cmdb/logs/archive/app.log")] = []logLine{
				{Text: "[16:02:11] 2026-12-18 16:02:11 INFO  c.j.c.Application - Starting Application v1.4.2", Level: events.LevelInfo},
				{Text: "[16:02:14] 2026-12-18 16:02:14 WARN  c.z.s.HealthCheck - Redis latency 820ms exceeds threshold", Level: events.LevelWarn},
				{Text: "[16:02:19] 2026-12-18 16:02:19 ERROR c.j.c.ExceptionHandler - Request failed: 504 Gateway Timeout", Level: events.LevelError},
				{Text: "[16:02:20] 2026-12-18 16:02:20 INFO  c.j.c.Application - Retry succeeded, service healthy", Level: events.LevelSuccess},
			}
			app.mu.Unlock()
		})
		// 任务结束/失败结果弹窗（结果通知）
		shot("result-ok-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.modalOpen = true
			app.modalOK = true
			app.modalTitle = "任务完成"
			app.modalBody = "配置「cmdb」已成功执行完成。\n结果：部署成功\n运行：b81073a6"
			app.modalCfgID = "cfg-cmdb"
			app.modalRunID = app.detail.runID
		})
		shot("result-fail-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.modalOpen = true
			app.modalOK = false
			app.modalTitle = "任务失败"
			app.modalBody = "配置「cmdb」执行失败，请查看部署过程日志排查原因。\n结果：mvn 构建失败\n运行：b81073a6"
			app.modalCfgID = "cfg-cmdb"
			app.modalRunID = app.detail.runID
		})
		app.modalOpen = false // 结果弹窗用例结束，后续截图不应被遮罩覆盖
		// ---------- Iter 12：远程打包机器人 + 远程指令记录 + Git 拉取与分支 ----------
		remoteCfgIDs := []string{}
		for _, cfg := range app.configs {
			remoteCfgIDs = append(remoteCfgIDs, cfg.ID)
		}
		seedRemoteBot := func(id, provider, name string, enabled bool) {
			b := &model.IMBot{ID: id, Provider: provider, Name: name, Enabled: enabled}
			_ = app.store.SaveIMBot(b, map[string]string{"app_id": "cli_seed", "app_secret": "sec_seed", "client_id": "ding_seed", "client_secret": "sec_seed", "robot_code": "rob_seed"})
		}
		seedRemoteBotAuths := func(id string, n int) {
			rows := []model.IMBotConfig{}
			for i := 0; i < n && i < len(remoteCfgIDs); i++ {
				rows = append(rows, model.IMBotConfig{BotID: id, ConfigID: remoteCfgIDs[i], Enabled: true})
			}
			_ = app.store.SaveIMBotConfigs(id, rows)
		}
		seedRemoteBot("bot-screen-feishu", "feishu", "发布助手", true)
		seedRemoteBot("bot-screen-dingtalk", "dingtalk", "值班构建", false)
		seedRemoteBotAuths("bot-screen-feishu", 3)
		seedRemoteBotAuths("bot-screen-dingtalk", 1)

		shotView("settings-remote-bot-empty-"+mode.suffix, mode.dark, 1120, 360, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.remoteBots = nil
			app.remoteBotFormOpen = false
			_, p := app.theme(c)
			app.remoteBotCard(c, p)
		})
		shotView("settings-remote-bot-list-"+mode.suffix, mode.dark, 1120, 460, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.remoteBotFormOpen = false
			app.remoteBots = []model.IMBot{
				{ID: "bot-screen-feishu", Provider: "feishu", Name: "发布助手", Enabled: true, Status: "connected",
					AllowedUsers: []string{"ou_zhangsan", "ou_lisi"}, AllowedChats: []string{"oc_ops"}, LastConnectedAt: "2026-12-21 10:20:05", ConfigMeta: map[string]string{}},
				{ID: "bot-screen-dingtalk", Provider: "dingtalk", Name: "值班构建", Enabled: false, Status: "error",
					AllowedUsers: []string{"staff_li"}, LastError: "Client Secret 无效，请检查钉钉应用凭据", ConfigMeta: map[string]string{}},
			}
			_, p := app.theme(c)
			app.remoteBotCard(c, p)
		})
		shot("settings-remote-bot-form-feishu-"+mode.suffix, mode.dark, func() {
			app.navTab = 3
			app.settingsTab = 3
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.newRemoteBotForm("feishu")
			if len(app.remoteBotForm.ConfigRows) > 3 {
				app.remoteBotForm.ConfigRows = app.remoteBotForm.ConfigRows[:3]
			}
			app.remoteBotForm.Name = "发布助手"
			app.remoteBotForm.FeishuAppID = "cli_a1b2c3d4e5f6"
			app.remoteBotForm.FeishuSecret = "demo-app-secret"
			app.remoteBotForm.AllowText = "ou_zhangsan\nou_lisi\noc_ops_group"
			for i := range app.remoteBotForm.ConfigRows {
				row := &app.remoteBotForm.ConfigRows[i]
				switch i {
				case 0:
					row.Selected = true
					row.Alias = "cmdb"
					row.GitEnabled = true
					row.GitAllowBranch = true
				case 1:
					row.Selected = true
					row.Alias = "order"
					row.GitEnabled = true
				case 2:
					row.Selected = true
					row.Alias = "web"
					row.GitEnabled = true
				}
			}
		})
		shot("settings-remote-bot-form-dingtalk-"+mode.suffix, mode.dark, func() {
			app.navTab = 3
			app.settingsTab = 3
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.newRemoteBotForm("dingtalk")
			if len(app.remoteBotForm.ConfigRows) > 3 {
				app.remoteBotForm.ConfigRows = app.remoteBotForm.ConfigRows[:3]
			}
			app.remoteBotForm.Name = "值班构建"
			app.remoteBotForm.DingClientID = "dingxxxxxxxx"
			app.remoteBotForm.DingSecret = "demo-client-secret"
			app.remoteBotForm.DingRobotCode = "dingxxxxxxxx"
			app.remoteBotForm.AllowText = "staff_li\ncid_group_ops"
			for i := range app.remoteBotForm.ConfigRows {
				if i == 0 {
					app.remoteBotForm.ConfigRows[i].Selected = true
					app.remoteBotForm.ConfigRows[i].Alias = "cmdb"
					app.remoteBotForm.ConfigRows[i].GitEnabled = true
					app.remoteBotForm.ConfigRows[i].GitAllowBranch = true
				}
			}
		})
		shot("settings-remote-bot-error-"+mode.suffix, mode.dark, func() {
			app.navTab = 3
			app.settingsTab = 3
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.newRemoteBotForm("feishu")
			if len(app.remoteBotForm.ConfigRows) > 3 {
				app.remoteBotForm.ConfigRows = app.remoteBotForm.ConfigRows[:3]
			}
			app.remoteBotForm.Name = "发布助手"
			app.remoteBotForm.FeishuAppID = "cli_a1b2c3d4e5f6"
			app.remoteBotForm.FeishuSecret = "demo-app-secret"
			app.remoteBotForm.AllowText = ""
			for i := range app.remoteBotForm.ConfigRows {
				if i == 0 {
					app.remoteBotForm.ConfigRows[i].Alias = "非法 别名!"
				}
			}
			app.remoteBotFormErrs = map[string]string{
				"allow":   "请填写允许的用户或群，或开启允许所有人",
				"configs": "请至少勾选一个可触发配置",
				"alias:" + app.remoteBotForm.ConfigRows[0].ConfigID: "别名仅可包含字母、数字、_、-",
			}
		})
		shotView("remote-logs-list-"+mode.suffix, mode.dark, 1120, 430, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteLogsLoaded = true
			app.remoteLogsErr = ""
			app.remoteLogsFilter = ""
			app.remoteLogs = []model.IMCommandLog{
				{ID: "rlog-1", BotName: "发布助手", Provider: "feishu", ChatID: "生产值班群", ChatType: "group", SenderID: "ou_zs", SenderName: "张三",
					RawText: "打包 cmdb feature/login", Command: "build", RunID: "r-8f3a2c", Branch: "feature/login", Status: "accepted", CreatedAt: "2026-12-21 10:20:31"},
				{ID: "rlog-2", BotName: "发布助手", Provider: "feishu", ChatID: "生产值班群", ChatType: "group", SenderID: "ou_ls", SenderName: "李四",
					RawText: "打包 order-api release/1.2", Command: "build", RunID: "r-7c1b9d", Branch: "release/1.2", Status: "completed_ok", CreatedAt: "2026-12-21 10:18:02"},
				{ID: "rlog-3", BotName: "值班构建", Provider: "dingtalk", ChatID: "", ChatType: "p2p", SenderID: "staff_li", SenderName: "李四",
					RawText: "打包 secret-api", Command: "build", Status: "rejected", Error: "配置「secret-api」未授权给本机器人，可发送「列表」查看可触发的配置。", CreatedAt: "2026-12-21 10:15:44"},
				{ID: "rlog-4", BotName: "发布助手", Provider: "feishu", ChatID: "生产值班群", ChatType: "group", SenderID: "ou_zs", SenderName: "张三",
					RawText: "打包 web-admin main", Command: "build", RunID: "r-5a2e10", Branch: "main", Status: "completed_fail",
					Error: "[GIT] 工作区有未提交修改，请先提交或清理后重试（2 个文件）", CreatedAt: "2026-12-21 10:12:09"},
			}
			_, p := app.theme(c)
			app.remoteLogsCard(c, p)
		})
		shotView("remote-logs-empty-"+mode.suffix, mode.dark, 1120, 300, func(c *ui.Context) {
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteLogsLoaded = true
			app.remoteLogsErr = ""
			app.remoteLogsFilter = ""
			app.remoteLogs = nil
			_, p := app.theme(c)
			app.remoteLogsCard(c, p)
		})
		shotView("detail-git-sync-"+mode.suffix, mode.dark, 1120, 330, func(c *ui.Context) {
			t, p := app.theme(c)
			app.detail.gitBranches = []string{"main", "dev", "release/1.2", "origin/feature/login"}
			app.detail.form = configForm{GitEnabled: true, GitRemote: "origin", GitBranch: "main", GitAllowBranchOverride: true, GitTimeout: "120"}
			app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout = "", "", ""
			p.card(ui.Column(c.Key("shot-git-card"))).FillWidth().Padding(18, 20).Children(func() {
				app.detailGitSection(c, t, p)
			})
		})
		shotView("detail-git-sync-off-"+mode.suffix, mode.dark, 1120, 170, func(c *ui.Context) {
			t, p := app.theme(c)
			app.detail.form = configForm{GitEnabled: false, GitRemote: "origin", GitBranch: "main", GitTimeout: "120"}
			app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout = "", "", ""
			p.card(ui.Column(c.Key("shot-git-card"))).FillWidth().Padding(18, 20).Children(func() {
				app.detailGitSection(c, t, p)
			})
		})
		shotView("detail-git-sync-error-"+mode.suffix, mode.dark, 1120, 360, func(c *ui.Context) {
			t, p := app.theme(c)
			app.detail.form = configForm{GitEnabled: true, GitRemote: "origin", GitBranch: "bad branch", GitAllowBranchOverride: false, GitTimeout: "0"}
			app.detail.gitErrRemote = ""
			app.detail.gitErrBranch = "分支名不合法，请使用如 main、release/1.2 的分支名"
			app.detail.gitErrTimeout = "超时需为 1–3600 的整数"
			p.card(ui.Column(c.Key("shot-git-card"))).FillWidth().Padding(18, 20).Children(func() {
				app.detailGitSection(c, t, p)
			})
		})
		shotView("detail-history-git-"+mode.suffix, mode.dark, 1120, 400, func(c *ui.Context) {
			t, p := app.theme(c)
			app.detail.cfg = model.DeployConfig{ID: "cfg-git-demo", Name: "cmdb"}
			app.detail.runs = []model.DeployRun{
				{ID: "r-8f3a2c", ConfigID: "cfg-git-demo", Status: "success", Trigger: "feishu_bot", StartedAt: "2026-12-21 10:20:31", FinishedAt: "2026-12-21 10:22:13",
					Branch: "feature/login", CommitSHA: "a1b2c3d4e5f6a7b8"},
				{ID: "r-7c1b9d", ConfigID: "cfg-git-demo", Status: "fail", Trigger: "manual", StartedAt: "2026-12-21 10:18:02", FinishedAt: "2026-12-21 10:18:40",
					Branch: "main", CommitSHA: "9e8d7c6b5a4f3e2d"},
			}
			app.runList = ui.ListState{}
			p.card(ui.Column(c.Key("shot-hist-card"))).Width(1072).Height(340).Padding(16, 18).Children(func() {
				app.detailHistoryTab(c, t, p)
			})
		})
		app.runList = ui.ListState{}
		app.detail.runs = nil
		app.detail.cfg = model.DeployConfig{}

		// ---------- Iter 13：设置页分页签 + 机器人表单弹窗 ----------
		app.modalOpen = false // 关闭前一用例 result-fail 遗留的结果弹窗
		shotSize("settings-tab-general-"+mode.suffix, mode.dark, 1360, 1500, func() {
			app.navTab = 3
			app.settingsTab = 0
			app.closeRemoteBotForm()
			app.notifyChLoaded = false
			app.notifyFormOpen = false
			app.toolProbe = map[string]string{
				"gradle": "✓ Gradle 8.7",
				"go":     "✓ go version go1.27.3 windows/amd64",
				"node":   "✓ v20.11.0",
			}
		})
		shotSize("settings-tab-notify-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.closeRemoteBotForm()
			app.notifyChLoaded = false
			app.notifyLogsLoaded = false
			app.notifyFormOpen = false
		})
		shotSize("settings-tab-integrations-"+mode.suffix, mode.dark, 1360, 1600, func() {
			app.navTab = 3
			app.settingsTab = 3
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = false // 默认收起「外网回调（高级）」
			app.inboundVisible = false
			app.remoteBotsLoaded = false
			app.remoteLogsLoaded = false
		})
		shotSize("settings-tab-integrations-inbound-open-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 3
			app.settingsTab = 3
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = true
			app.inboundVisible = true
			app.inboundEnabled = true
			app.inboundPort = "8787"
			app.inboundPublicURL = "https://dtk.example.com"
			app.inboundHasSecret = true
			app.inboundSecretReveal = ""
			app.inboundSecretMask = "已配置（仅生成时显示一次，可重新生成）"
			app.inboundErr = ""
			app.inboundBad = ""
			app.inboundStatusGot = true
			app.inboundStatusAddr = "127.0.0.1:8787"
			app.inboundStatusErr = ""
			app.remoteBotsLoaded = false
			app.remoteLogsLoaded = false
		})
		shotSize("settings-tab-service-"+mode.suffix, mode.dark, 1360, 1500, func() {
			app.navTab = 3
			app.settingsTab = 4
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
		})
		shotSize("config-groups-modal-"+mode.suffix, mode.dark, 1360, 900, func() {
			app.navTab = 0
			app.detailOpen = false
			app.scene = viewModeCard
			app.cfgFilter = ""
			app.closeRemoteBotForm()
			app.modalOpen = false
			app.cfgGroups.loaded = true
			app.cfgGroups.names = []string{"生产", "测试", "预发"}
			app.cfgGroups.input = ""
			app.cfgGroups.err = ""
			app.cfgGroups.editing = ""
			app.cfgGroups.confirmDel = ""
			app.cfgGroups.open = true
		})
		app.cfgGroups.open = false
		// 宽屏设置页：四组页签均应按双列铺满可用宽度
		shotSize("settings-wide-general-"+mode.suffix, mode.dark, 1740, 980, func() {
			app.navTab = 3
			app.settingsTab = 0
			app.closeRemoteBotForm()
			app.notifyChLoaded = false
			app.notifyFormOpen = false
			app.toolProbe = map[string]string{
				"gradle": "✓ Gradle 8.7",
				"go":     "✓ go version go1.27.3 windows/amd64",
				"node":   "✓ v20.11.0",
			}
		})
		shotSize("settings-wide-notify-"+mode.suffix, mode.dark, 1740, 980, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.closeRemoteBotForm()
			app.notifyChLoaded = false
			app.notifyLogsLoaded = false
			app.notifyFormOpen = false
		})
		shotSize("settings-wide-integrations-"+mode.suffix, mode.dark, 1740, 980, func() {
			app.navTab = 3
			app.settingsTab = 3
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
			app.inboundLoaded = false
			app.inboundVisible = false
			app.remoteBotsLoaded = false
			app.remoteLogsLoaded = false
		})
		shotSize("settings-wide-service-"+mode.suffix, mode.dark, 1740, 980, func() {
			app.navTab = 3
			app.settingsTab = 4
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
		})
		shot("settings-rbot-modal-config-filter-"+mode.suffix, mode.dark, func() {
			app.navTab = 3
			app.settingsTab = 3
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBotsErr = ""
			app.newRemoteBotForm("feishu")
			app.remoteBotForm.Name = "发布助手"
			app.remoteBotForm.FeishuAppID = "cli_a1b2c3d4e5f6"
			app.remoteBotForm.FeishuSecret = "demo-app-secret"
			app.remoteBotForm.AllowText = "ou_zhangsan"
			app.remoteBotForm.Enabled = true
			app.remoteBotCfgFilter = "monitor"
			app.remoteBotModalScroll.Y = 760 // 滚动到「可触发配置」筛选区展示
		})
		shotSize("settings-tab-notify-empty-"+mode.suffix, mode.dark, 1360, 1100, func() {
			app.navTab = 3
			app.settingsTab = 2
			app.closeRemoteBotForm()
			app.notifyChLoaded = true
			app.notifyChannels = nil
			app.notifyChErr = ""
			app.notifyFormOpen = false
			app.notifyConfirmDel = ""
		})
		shotSize("settings-tab-integrations-empty-"+mode.suffix, mode.dark, 1360, 1100, func() {
			app.navTab = 3
			app.settingsTab = 3
			app.closeRemoteBotForm()
			setSvc("not_installed", "unknown", 0, false, "")
			app.remoteBotsLoaded = true
			app.remoteBots = nil
			app.remoteBotsErr = ""
			app.inboundLoaded = true
			app.inboundVisible = false
			app.inboundEnabled = false
		})

		// 重置 Iter 12/13 状态，避免影响后续截图
		app.closeRemoteBotForm()
		app.remoteBots = nil
		app.remoteBotsLoaded = false
		app.remoteLogs = nil
		app.remoteLogsLoaded = false
		app.remoteLogsFilter = ""
		app.detail.gitErrRemote, app.detail.gitErrBranch, app.detail.gitErrTimeout = "", "", ""

		app.modalOpen = false
	}
}
