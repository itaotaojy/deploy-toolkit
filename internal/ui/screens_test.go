package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"deploy-toolkit-go/internal/backend"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/pipeline"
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
	app.testResult["host-145.170.38.219"] = "dial tcp: i/o timeout"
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
			app.navTab = 2
			app.editingHost = false
			app.notifyFormOpen = false
			app.notifyFormErr = ""
			app.notifyChErr = ""
			app.notifyConfirmDel = ""
			app.notifyChLoaded = false // 触发重新加载真实渠道列表
		})
		shotSize("settings-full-"+mode.suffix, mode.dark, 1360, 2520, func() {
			app.navTab = 2
			app.editingHost = false
			app.notifyChLoaded = false
			app.notifyLogsLoaded = false
		})
		shotSize("settings-toolchains-"+mode.suffix, mode.dark, 1360, 2960, func() {
			app.navTab = 2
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
		shotSize("settings-notify-records-"+mode.suffix, mode.dark, 1360, 2960, func() {
			app.navTab = 2
			app.notifyChLoaded = false
			app.notifyFormOpen = false
			app.notifyLogsFilter = ""
			app.notifyLogsLoaded = false
		})
		shotSize("settings-notify-empty-"+mode.suffix, mode.dark, 1360, 1500, func() {
			app.navTab = 2
			app.notifyChLoaded = true
			app.notifyChannels = nil
			app.notifyChErr = ""
			app.notifyFormOpen = false
			app.notifyConfirmDel = ""
		})
		shotSize("settings-notify-form-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 2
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
		// 恢复默认（未安装）服务状态，避免影响后续详情页截图
		setSvc("not_installed", "unknown", 0, false, "")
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
		})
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
			app.detail.tab = 2
		})
		shot("detail-sched-"+mode.suffix, mode.dark, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 3
		})
		shotSize("detail-notify-"+mode.suffix, mode.dark, 1360, 1900, func() {
			app.navTab = 0
			app.openDetail(app.configs[0])
			app.detail.tab = 4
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
		app.modalOpen = false
	}
}
