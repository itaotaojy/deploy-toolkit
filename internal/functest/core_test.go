package functest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deploy-toolkit-go/internal/artifact"
	"deploy-toolkit-go/internal/crypto"
	"deploy-toolkit-go/internal/deployyaml"
	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/pipeline"
	"deploy-toolkit-go/internal/scheduler"
	"deploy-toolkit-go/internal/ssh"
	"deploy-toolkit-go/internal/store"
	"deploy-toolkit-go/internal/transfer"
)

// TestFT5_01_StoreCRUDAndCascade 覆盖 FT-5-01：主机/配置/条目/目标/日志源/定时任务 CRUD、重启持久化与级联删除。
func TestFT5_01_StoreCRUDAndCascade(t *testing.T) {
	dir := t.TempDir()
	st, dbPath := newStoreFile(t, dir)

	host := &model.Host{ID: "h1", Name: "web-01", Host: "10.0.0.1", Port: 22, Username: "root",
		AuthType: "password", Tag: "prod", Group: "web", LogPath: "/var/log/app.log", Description: "生产主机"}
	if err := st.UpsertHost(host); err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	pw := "pw-123456"
	if err := st.SetPassword("h1", &pw); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	threads := int64(4)
	cfg := &model.DeployConfig{ID: "c1", Name: "demo", ProjectDir: `C:\proj\demo`, BuildGoal: "clean package",
		ArtifactGlob: "target/*.jar", RemotePath: "/opt/app/", Backup: true, MaxParallel: 2,
		Before: []string{"echo before-ok"}, After: []string{"echo after-ok"},
		HealthCmd: "curl -fsS http://127.0.0.1:8080/health", LogPath: "/var/log/app.log",
		SkipTests: true, BuildType: "maven", BuildThreads: &threads, BuildCache: true,
		BuildOptions: `{"packages":["./..."]}`, PluginSteps: `[{"plugin":"docker-build"}]`}
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	entries := []model.ArtifactEntry{
		{ID: "e1", Artifact: "target/*.jar", AfterCmd: "systemctl restart demo\nsleep 1", Enabled: true,
			Targets: []model.HostTarget{{Host: *host, RemoteDir: "/opt/app/api"}}},
		{ID: "e2", Artifact: "dist/*.zip", Enabled: false},
	}
	if err := st.SaveArtifactEntries("c1", entries); err != nil {
		t.Fatalf("SaveArtifactEntries: %v", err)
	}
	if err := st.SaveLogSources("c1", []model.LogSource{{HostID: "h1", Path: "/var/log/app.log"}}); err != nil {
		t.Fatalf("SaveLogSources: %v", err)
	}
	if err := st.UpsertSchedule(&model.Schedule{ID: "s1", ConfigID: "c1", Cron: "0 0 2 * * *", Enabled: true, AutoStop: true}); err != nil {
		t.Fatalf("UpsertSchedule: %v", err)
	}
	if err := st.SetSetting("keepalive_secs", "15"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if err := st.AddSavedCommand("systemctl restart demo"); err != nil {
		t.Fatalf("AddSavedCommand: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 重新打开验证持久化
	st2, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()

	hosts, err := st2.ListHosts()
	if err != nil || len(hosts) != 1 {
		t.Fatalf("ListHosts=%v err=%v", hosts, err)
	}
	h := hosts[0]
	if h.ID != "h1" || h.Name != "web-01" || h.Tag != "prod" || h.Group != "web" || h.Description != "生产主机" {
		t.Fatalf("host 字段读回不一致: %+v", h)
	}
	cred, err := st2.GetCredential("h1")
	if err != nil || cred.Password == nil || *cred.Password != pw {
		t.Fatalf("凭据读回失败: %+v err=%v", cred, err)
	}

	cfgs, err := st2.ListConfigs()
	if err != nil || len(cfgs) != 1 {
		t.Fatalf("ListConfigs=%v err=%v", cfgs, err)
	}
	c := cfgs[0]
	if c.Name != "demo" || c.BuildGoal != "clean package" || c.RemotePath != "/opt/app/" || !c.Backup || !c.SkipTests || !c.BuildCache {
		t.Fatalf("config 基础字段不一致: %+v", c)
	}
	if c.MaxParallel != 2 || c.BuildType != "maven" || c.BuildThreads == nil || *c.BuildThreads != 4 {
		t.Fatalf("config 构建字段不一致: %+v", c)
	}
	if len(c.Before) != 1 || c.Before[0] != "echo before-ok" || len(c.After) != 1 || c.After[0] != "echo after-ok" {
		t.Fatalf("config before/after 不一致: %+v", c)
	}
	if c.BuildOptions != `{"packages":["./..."]}` || c.PluginSteps != `[{"plugin":"docker-build"}]` {
		t.Fatalf("config build_options/plugin_steps 不一致: %q / %q", c.BuildOptions, c.PluginSteps)
	}

	gotEntries, err := st2.EntriesOfConfig("c1")
	if err != nil || len(gotEntries) != 2 {
		t.Fatalf("EntriesOfConfig=%v err=%v", gotEntries, err)
	}
	e1 := gotEntries[0]
	if e1.ID != "e1" || e1.Artifact != "target/*.jar" || !e1.Enabled || e1.AfterCmd != "systemctl restart demo\nsleep 1" {
		t.Fatalf("条目 1 不一致: %+v", e1)
	}
	if len(e1.Targets) != 1 || e1.Targets[0].Host.ID != "h1" || e1.Targets[0].RemoteDir != "/opt/app/api" {
		t.Fatalf("条目 1 目标不一致: %+v", e1.Targets)
	}
	if gotEntries[1].ID != "e2" || gotEntries[1].Enabled {
		t.Fatalf("条目 2 不一致: %+v", gotEntries[1])
	}

	sources, err := st2.ListLogSources("c1")
	if err != nil || len(sources) != 1 || sources[0].HostID != "h1" || sources[0].Path != "/var/log/app.log" {
		t.Fatalf("ListLogSources=%v err=%v", sources, err)
	}
	scheds, err := st2.ListSchedules()
	if err != nil || len(scheds) != 1 || scheds[0].ConfigName != "demo" || scheds[0].Cron != "0 0 2 * * *" {
		t.Fatalf("ListSchedules=%v err=%v", scheds, err)
	}
	if v, _ := st2.GetSetting("keepalive_secs"); v != "15" {
		t.Fatalf("GetSetting=%q", v)
	}
	if cmds, _ := st2.ListSavedCommands(); len(cmds) != 1 || cmds[0] != "systemctl restart demo" {
		t.Fatalf("ListSavedCommands=%v", cmds)
	}

	// 级联删除：删主机 → 凭据 / 目标 / 日志源 一并清理
	if err := st2.DeleteHost("h1"); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	if hosts, _ := st2.ListHosts(); len(hosts) != 0 {
		t.Fatalf("主机未删除: %v", hosts)
	}
	if cred, _ := st2.GetCredential("h1"); cred.Password != nil || cred.Passphrase != nil {
		t.Fatalf("主机删除后凭据未级联删除: %+v", cred)
	}
	if entries, _ := st2.EntriesOfConfig("c1"); len(entries) != 2 || len(entries[0].Targets) != 0 {
		t.Fatalf("主机删除后目标未级联删除: %+v", entries)
	}
	if sources, _ := st2.ListLogSources("c1"); len(sources) != 0 {
		t.Fatalf("主机删除后日志源未级联删除: %+v", sources)
	}

	// 级联删除：删配置 → 条目 / 日志源 / 定时任务 一并清理
	if err := st2.DeleteConfig("c1"); err != nil {
		t.Fatalf("DeleteConfig: %v", err)
	}
	if entries, _ := st2.EntriesOfConfig("c1"); len(entries) != 0 {
		t.Fatalf("配置删除后条目未级联删除: %+v", entries)
	}
	if sources, _ := st2.ListLogSources("c1"); len(sources) != 0 {
		t.Fatalf("配置删除后日志源未级联删除: %+v", sources)
	}
	if scheds, _ := st2.ListSchedules(); len(scheds) != 0 {
		t.Fatalf("配置删除后定时任务未级联删除: %+v", scheds)
	}
}

// TestFT5_02_CredentialEncryption 覆盖 FT-5-02：凭据加密落库、随机密文、错误密钥、DB 不残留明文。
func TestFT5_02_CredentialEncryption(t *testing.T) {
	dir := t.TempDir()
	st, dbPath := newStoreFile(t, dir)
	h := &model.Host{ID: "h1", Name: "web-01", Host: "10.0.0.1", Port: 22, Username: "root", AuthType: "private_key"}
	if err := st.UpsertHost(h); err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	secret := "Sup3r-Secret-密码!@#"
	pass := "key-pass-短语-99"
	if err := st.SetPassword("h1", &secret); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	if err := st.SetPassphrase("h1", &pass); err != nil {
		t.Fatalf("SetPassphrase: %v", err)
	}
	cred, err := st.GetCredential("h1")
	if err != nil {
		t.Fatalf("GetCredential: %v", err)
	}
	if cred.Password == nil || *cred.Password != secret || cred.Passphrase == nil || *cred.Passphrase != pass {
		t.Fatalf("解密结果不一致: %+v", cred)
	}

	// 主密钥文件 32 字节
	key, err := os.ReadFile(filepath.Join(dir, ".master.key"))
	if err != nil {
		t.Fatalf("读取 .master.key: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf(".master.key 长度=%d 期望 32", len(key))
	}
	// DB 及其 WAL 文件不得出现明文
	for _, p := range []string{dbPath, dbPath + "-wal"} {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			continue
		}
		if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte(pass)) {
			t.Fatalf("数据库文件 %s 中发现明文凭据", filepath.Base(p))
		}
		if bytes.Contains(raw, []byte("Sup3r-Secret")) {
			t.Fatalf("数据库文件 %s 中发现密码明文片段", filepath.Base(p))
		}
	}
	// 相同明文两次加密结果不同，错误密钥解密失败
	blob1, err := crypto.Encrypt(key, secret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	blob2, err := crypto.Encrypt(key, secret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Equal(blob1, blob2) {
		t.Fatal("相同明文两次加密得到相同密文（随机 IV 未生效？）")
	}
	if got, err := crypto.Decrypt(key, blob1); err != nil || got != secret {
		t.Fatalf("Decrypt 失败: %q err=%v", got, err)
	}
	wrong := make([]byte, 32)
	if _, err := crypto.Decrypt(wrong, blob1); err == nil {
		t.Fatal("错误密钥解密应失败")
	}
	// 空字符串清除凭据
	empty := ""
	if err := st.SetPassword("h1", &empty); err != nil {
		t.Fatalf("清除密码: %v", err)
	}
	if cred, _ := st.GetCredential("h1"); cred.Password != nil {
		t.Fatalf("密码清除后仍可读出: %v", *cred.Password)
	}
}

// TestFT5_03_RunLifecycle 覆盖 FT-5-03：运行记录创建/日志路径/结束/查询/删除。
func TestFT5_03_RunLifecycle(t *testing.T) {
	st := newStore(t)
	id1, err := st.CreateRun("cfg-1", "manual")
	if err != nil || id1 == "" {
		t.Fatalf("CreateRun: id=%q err=%v", id1, err)
	}
	runs, err := st.ListRuns(10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns=%v err=%v", runs, err)
	}
	if runs[0].ID != id1 || runs[0].Status != "running" || runs[0].Trigger != "manual" || runs[0].StartedAt == "" {
		t.Fatalf("初始运行记录不一致: %+v", runs[0])
	}
	if err := st.SetRunLogPath(id1, `C:\logs\runs\`+id1+`.log`); err != nil {
		t.Fatalf("SetRunLogPath: %v", err)
	}
	if err := st.FinishRun(id1, true, `[{"host_name":"web-01","ok":true}]`); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	runs, _ = st.ListRunsByConfig("cfg-1", 10)
	if len(runs) != 1 || runs[0].Status != "success" || runs[0].FinishedAt == "" ||
		runs[0].LogPath == "" || !strings.Contains(runs[0].Summary, `"ok":true`) {
		t.Fatalf("成功记录不一致: %+v", runs)
	}
	id2, _ := st.CreateRun("cfg-2", "schedule")
	if err := st.FinishRun(id2, false, "overall_error"); err != nil {
		t.Fatalf("FinishRun fail: %v", err)
	}
	byCfg2, _ := st.ListRunsByConfig("cfg-2", 10)
	if len(byCfg2) != 1 || byCfg2[0].Status != "fail" || byCfg2[0].Trigger != "schedule" || byCfg2[0].Summary != "overall_error" {
		t.Fatalf("失败记录不一致: %+v", byCfg2)
	}
	all, _ := st.ListRuns(10)
	if len(all) != 2 {
		t.Fatalf("ListRuns 数量=%d", len(all))
	}
	if err := st.DeleteRun(id1); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if runs, _ := st.ListRunsByConfig("cfg-1", 10); len(runs) != 0 {
		t.Fatalf("删除后仍能查到: %+v", runs)
	}
}

// TestFT5_04_SettingsAndCommands 覆盖 FT-5-04：设置项默认值/数值解析/命令库去重排序删除。
func TestFT5_04_SettingsAndCommands(t *testing.T) {
	st := newStore(t)
	if v, err := st.GetSetting("missing_key"); err != nil || v != "" {
		t.Fatalf("缺省设置应返回空串: %q err=%v", v, err)
	}
	if v, err := st.GetSettingInt64("missing_int", 42); err != nil || v != 42 {
		t.Fatalf("缺省整数设置应返回默认值 42: %d err=%v", v, err)
	}
	if err := st.SetSetting("keepalive_secs", "15"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if v, err := st.GetSettingInt64("keepalive_secs", 30); err != nil || v != 15 {
		t.Fatalf("GetSettingInt64=%d err=%v", v, err)
	}
	if err := st.SetSetting("bad_int", "abc"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if v, err := st.GetSettingInt64("bad_int", 7); err != nil || v != 7 {
		t.Fatalf("非法整数应回退默认值 7: %d err=%v", v, err)
	}
	if err := st.SetSetting("keepalive_secs", "60"); err != nil {
		t.Fatalf("SetSetting update: %v", err)
	}
	if v, _ := st.GetSetting("keepalive_secs"); v != "60" {
		t.Fatalf("设置更新失败: %q", v)
	}

	for _, c := range []string{"cmd-a", "cmd-b", "  cmd-c  ", "cmd-a"} {
		if err := st.AddSavedCommand(c); err != nil {
			t.Fatalf("AddSavedCommand(%q): %v", c, err)
		}
	}
	cmds, err := st.ListSavedCommands()
	if err != nil {
		t.Fatalf("ListSavedCommands: %v", err)
	}
	if len(cmds) != 3 {
		t.Fatalf("命令去重后应为 3 条，实际 %d: %v", len(cmds), cmds)
	}
	// 重复添加的 cmd-a 应被置顶刷新
	if cmds[0] != "cmd-a" {
		t.Fatalf("重复命令应刷新到最前，实际顺序: %v", cmds)
	}
	if err := st.DeleteSavedCommand("cmd-b"); err != nil {
		t.Fatalf("DeleteSavedCommand: %v", err)
	}
	cmds, _ = st.ListSavedCommands()
	if len(cmds) != 2 {
		t.Fatalf("删除后应为 2 条: %v", cmds)
	}
	for _, c := range cmds {
		if c == "cmd-b" {
			t.Fatalf("cmd-b 未删除: %v", cmds)
		}
	}
}

// TestFT5_05_ArtifactMatching 覆盖 FT-5-05：精确 glob / 递归兜底 / 文件名兜底 / 错误诊断 / FindLatestJarIn。
func TestFT5_05_ArtifactMatching(t *testing.T) {
	proj := t.TempDir()
	oldJar := filepath.Join(proj, "target", "demo-1.0.jar")
	newJar := filepath.Join(proj, "target", "demo-1.1.jar")
	writeFile(t, oldJar, "old-jar")
	writeFile(t, newJar, "new-jar")
	now := time.Now()
	_ = os.Chtimes(oldJar, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(newJar, now.Add(-time.Minute), now.Add(-time.Minute))

	// 1) 精确 glob 取最新
	got, err := artifact.FindArtifact(proj, "target/*.jar")
	if err != nil || filepath.Base(got) != "demo-1.1.jar" {
		t.Fatalf("精确 glob 应取最新 demo-1.1.jar，实际 %q err=%v", got, err)
	}

	// 2) 项目根无匹配 → 递归 `**/` 兜底（多模块）
	multi := t.TempDir()
	subJar := filepath.Join(multi, "module-b", "target", "b-2.0.jar")
	writeFile(t, subJar, "b-jar")
	got, err = artifact.FindArtifact(multi, "target/*.jar")
	if err != nil || filepath.Base(got) != "b-2.0.jar" {
		t.Fatalf("递归兜底应找到 module-b/target/b-2.0.jar，实际 %q err=%v", got, err)
	}

	// 3) 文件名兜底：glob 目录不对，但文件名段命中
	fb := t.TempDir()
	fbJar := filepath.Join(fb, "other", "dir", "release-9.jar")
	writeFile(t, fbJar, "release-jar")
	got, err = artifact.FindArtifact(fb, "wrong/place/release-*.jar")
	if err != nil || filepath.Base(got) != "release-9.jar" {
		t.Fatalf("文件名兜底应找到 release-9.jar，实际 %q err=%v", got, err)
	}

	// 4) 无匹配：错误信息包含 glob、项目目录与最近同类型文件诊断
	empty := t.TempDir()
	writeFile(t, filepath.Join(empty, "build", "old-1.zip"), "zip")
	_, err = artifact.FindArtifact(empty, "target/*.jar")
	if err == nil {
		t.Fatal("无匹配应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, "未找到匹配产物") || !strings.Contains(msg, "target/*.jar") || !strings.Contains(msg, empty) {
		t.Fatalf("错误诊断信息不完整: %s", msg)
	}
	if strings.Contains(msg, "old-1.zip") {
		t.Fatalf("不同扩展名文件不应出现在 .jar 诊断中: %s", msg)
	}
	writeFile(t, filepath.Join(empty, "x", "recent.jar"), "jar")
	// 文件名兜底也不匹配 app-*.jar 时，错误诊断应列出最近的 .jar 文件
	_, err = artifact.FindArtifact(empty, "target/app-*.jar")
	if err == nil || !strings.Contains(err.Error(), "recent.jar") {
		t.Fatalf("诊断应列出最近同类型文件 recent.jar: %v", err)
	}

	// 5) FindLatestJarIn：递归取最新 jar/war；无 jar 报错；目录不存在报错
	newest := filepath.Join(proj, "sub", "war-3.war")
	writeFile(t, newest, "war")
	_ = os.Chtimes(newest, now, now)
	got, err = artifact.FindLatestJarIn(filepath.Join(proj, "sub"))
	if err != nil || filepath.Base(got) != "war-3.war" {
		t.Fatalf("FindLatestJarIn=%q err=%v", got, err)
	}
	noJar := t.TempDir()
	writeFile(t, filepath.Join(noJar, "build", "old-1.zip"), "zip")
	if _, err := artifact.FindLatestJarIn(noJar); err == nil || !strings.Contains(err.Error(), ".jar/.war") {
		t.Fatalf("无 jar 目录应报错: %v", err)
	}
	if _, err := artifact.FindLatestJarIn(filepath.Join(proj, "nope")); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("不存在目录应报错: %v", err)
	}
}

// TestFT5_06_DeployYAML 覆盖 FT-5-06：.deploy.yml v3 / 旧格式解析、校验、默认值、导出回环。
func TestFT5_06_DeployYAML(t *testing.T) {
	v3 := `
name: shop-api
build:
  type: go
  goal: build
  pom: backend/pom.xml
upload:
  remote: /srv/app/
  backup: false
  max_parallel: 6
before:
  - echo pre
health: curl -fsS localhost:8080/health
log: /var/log/shop.log
hook: https://example.com/hook
artifacts:
  - artifact: bin/api
    after:
      - systemctl restart shop
    targets:
      - host: web-01
        remote: /srv/api
      - host: web-02
        remote: /srv/api
  - artifact: web/dist
    enabled: false
    targets:
      - host: web-01
        remote: /srv/web
`
	f, err := deployyaml.Parse(v3)
	if err != nil {
		t.Fatalf("Parse v3: %v", err)
	}
	if f.BuildType() != "go" || f.SkipBuild() || f.Goal() != "build" {
		t.Fatalf("构建段解析不一致: buildType=%s skip=%v goal=%s", f.BuildType(), f.SkipBuild(), f.Goal())
	}
	entries := f.NormalizedEntries()
	if len(entries) != 2 || entries[0].Artifact != "bin/api" || entries[0].Targets[0].Remote != "/srv/api" ||
		entries[1].EnabledValue() || len(entries[1].After) != 0 {
		t.Fatalf("v3 条目解析不一致: %+v", entries)
	}
	cfg := f.ToConfig("id-1")
	if cfg.Name != "shop-api" || cfg.ProjectDir != "" || cfg.PomPath != "backend/pom.xml" ||
		cfg.Backup || cfg.MaxParallel != 6 || cfg.RemotePath != "/srv/app/" ||
		cfg.HealthCmd != "curl -fsS localhost:8080/health" || cfg.LogPath != "/var/log/shop.log" ||
		cfg.HookURL != "https://example.com/hook" || cfg.BuildType != "go" || !cfg.BuildCache || !cfg.SkipTests {
		t.Fatalf("ToConfig 不一致: %+v", cfg)
	}
	if len(cfg.Before) != 1 || cfg.Before[0] != "echo pre" {
		t.Fatalf("Before 不一致: %+v", cfg.Before)
	}

	// 旧格式（单 host + 默认值）
	legacy := `
name: old-app
build:
  type: file
upload:
  host: web-01
  after: []
artifact: target/legacy.jar
after:
  - systemctl restart old
`
	lf, err := deployyaml.Parse(legacy)
	if err != nil {
		t.Fatalf("Parse legacy: %v", err)
	}
	if lf.BuildType() != "maven" || !lf.SkipBuild() || lf.Goal() != "clean install" {
		t.Fatalf("legacy 构建段: type=%s skip=%v goal=%s", lf.BuildType(), lf.SkipBuild(), lf.Goal())
	}
	if lf.Upload.RemoteValue() != "/opt/app/" || !lf.Upload.BackupValue() {
		t.Fatalf("upload 默认值不一致: remote=%s backup=%v", lf.Upload.RemoteValue(), lf.Upload.BackupValue())
	}
	lcfg := lf.ToConfig("id-2")
	if lcfg.Name != "old-app" || lcfg.ArtifactGlob != "target/legacy.jar" || lcfg.MaxParallel != 4 || lcfg.BuildType != "maven" {
		t.Fatalf("legacy ToConfig 不一致: %+v", lcfg)
	}
	le := lf.NormalizedEntries()
	if len(le) != 1 || le[0].Artifact != "target/legacy.jar" || !le[0].EnabledValue() ||
		len(le[0].Targets) != 1 || le[0].Targets[0].Host != "web-01" || le[0].Targets[0].Remote != "/opt/app/" ||
		len(le[0].After) != 1 || le[0].After[0] != "systemctl restart old" {
		t.Fatalf("legacy 条目归一化不一致: %+v", le)
	}
	// 多主机旧格式
	multiHost, err := deployyaml.Parse("name: m\nupload:\n  hosts: [h1, h2]\n  remote: /data\nartifact: a.jar\n")
	if err != nil {
		t.Fatalf("Parse multi hosts: %v", err)
	}
	if me := multiHost.NormalizedEntries(); len(me) != 1 || len(me[0].Targets) != 2 || me[0].Targets[1].Host != "h2" || me[0].Targets[0].Remote != "/data" {
		t.Fatalf("多主机归一化不一致: %+v", me)
	}

	// 校验错误
	badCases := []struct{ yaml, want string }{
		{"name: x\n", "缺少 artifacts 条目或 upload.host"},
		{"artifacts:\n  - artifact: ''\n    targets: [{host: h1}]\n", "缺少 artifact"},
		{"artifacts:\n  - artifact: a.jar\n", "缺少 targets"},
		{"name: [unclosed\n", "YAML 格式错误"},
	}
	for _, bc := range badCases {
		_, err := deployyaml.Parse(bc.yaml)
		if err == nil || !strings.Contains(err.Error(), bc.want) {
			t.Fatalf("Parse(%q) 错误=%v，期望包含 %q", bc.yaml, err, bc.want)
		}
	}

	// 导出 → 解析回环
	cfg2 := &model.DeployConfig{ID: "c9", Name: "roundtrip", BuildType: "npm", BuildGoal: "run build",
		PomPath: "pom.xml", RemotePath: "/srv/rt/", Backup: true, MaxParallel: 3,
		Before: []string{"echo 1", "echo 2"}, HealthCmd: "health", LogPath: "/tmp/rt.log"}
	h1 := model.Host{ID: "h1", Name: "web-01", Tag: "prod"}
	entries2 := []model.ArtifactEntry{{ID: "e9", Artifact: "dist/**", AfterCmd: "systemctl restart rt\nsleep 2", Enabled: true,
		Targets: []model.HostTarget{{Host: h1, RemoteDir: "/srv/rt/web"}}}}
	exported := deployyaml.ExportYAML(cfg2, entries2, func(h *model.Host) string {
		if h.Tag != "" {
			return h.Tag
		}
		return h.Name
	})
	rf, err := deployyaml.Parse(exported)
	if err != nil {
		t.Fatalf("Parse exported: %v\n%s", err, exported)
	}
	rc := rf.ToConfig("c10")
	re := rf.NormalizedEntries()
	if rc.Name != "roundtrip" || rc.BuildType != "npm" || rc.BuildGoal != "run build" || rc.RemotePath != "/srv/rt/" ||
		rc.MaxParallel != 3 || !rc.Backup || len(rc.Before) != 2 || rc.HealthCmd != "health" || rc.LogPath != "/tmp/rt.log" {
		t.Fatalf("回环配置不一致: %+v\n%s", rc, exported)
	}
	if len(re) != 1 || re[0].Artifact != "dist/**" || len(re[0].After) != 2 || re[0].After[1] != "sleep 2" ||
		len(re[0].Targets) != 1 || re[0].Targets[0].Host != "prod" || re[0].Targets[0].Remote != "/srv/rt/web" || !re[0].EnabledValue() {
		t.Fatalf("回环条目不一致: %+v\n%s", re, exported)
	}
}

// TestFT5_07_TransferRoundTrip 覆盖 FT-5-07：主机/命令/配置导出→导入新库（逻辑匹配）与错误输入。
func TestFT5_07_TransferRoundTrip(t *testing.T) {
	src := newStore(t)
	dst := newStore(t)

	host := &model.Host{ID: "h-src", Name: "web-01", Host: "10.0.0.5", Port: 2222, Username: "deploy", AuthType: "password", Tag: "prod", Group: "web"}
	pw := "src-password"
	if err := src.UpsertHost(host); err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	_ = src.SetPassword("h-src", &pw)
	cfg := &model.DeployConfig{ID: "c-src", Name: "shop", ProjectDir: "/proj/shop", BuildType: "maven", BuildGoal: "clean package",
		ArtifactGlob: "target/*.jar", RemotePath: "/opt/shop/", Backup: true, MaxParallel: 2, Before: []string{"echo pre"},
		HealthCmd: "curl -f localhost:8080/health"}
	if err := src.UpsertConfig(cfg); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	if err := src.SaveArtifactEntries("c-src", []model.ArtifactEntry{
		{ID: "e-src", Artifact: "target/shop.jar", AfterCmd: "systemctl restart shop", Enabled: true,
			Targets: []model.HostTarget{{Host: *host, RemoteDir: "/opt/shop/api"}}},
	}); err != nil {
		t.Fatalf("SaveArtifactEntries: %v", err)
	}
	_ = src.SaveLogSources("c-src", []model.LogSource{{HostID: "h-src", Path: "/var/log/shop.log"}})
	for _, c := range []string{"cmd-1", "cmd-2"} {
		_ = src.AddSavedCommand(c)
	}

	hostsJSON, err := transfer.ExportHosts(src)
	if err != nil {
		t.Fatalf("ExportHosts: %v", err)
	}
	if strings.Contains(string(hostsJSON), pw) {
		t.Fatal("主机导出文件不应包含密码明文")
	}
	sumH, err := transfer.ImportHosts(dst, hostsJSON)
	if err != nil || sumH.Imported != 1 || sumH.Failed != 0 {
		t.Fatalf("ImportHosts: sum=%+v err=%v", sumH, err)
	}
	// 目标库主机 ID 与源不同（按名称@地址@用户生成新 ID），目标应按新 ID/名称/地址匹配
	dstHosts, _ := dst.ListHosts()
	if len(dstHosts) != 1 || dstHosts[0].Name != "web-01" || dstHosts[0].Port != 2222 || dstHosts[0].Tag != "prod" {
		t.Fatalf("导入主机不一致: %+v", dstHosts)
	}

	cmdsJSON, _ := transfer.ExportCommands(src)
	sumC, err := transfer.ImportCommands(dst, cmdsJSON)
	if err != nil || sumC.Imported != 2 {
		t.Fatalf("ImportCommands: sum=%+v err=%v", sumC, err)
	}
	if cmds, _ := dst.ListSavedCommands(); len(cmds) != 2 {
		t.Fatalf("目标命令库数量=%d", len(cmds))
	}

	cfgJSON, err := transfer.ExportConfigs(src)
	if err != nil {
		t.Fatalf("ExportConfigs: %v", err)
	}
	sumCfg, err := transfer.ImportConfigs(dst, cfgJSON)
	if err != nil || sumCfg.Imported != 1 || sumCfg.Failed != 0 || sumCfg.Skipped != 0 {
		t.Fatalf("ImportConfigs: sum=%+v err=%v", sumCfg, err)
	}
	dstCfgs, _ := dst.ListConfigs()
	if len(dstCfgs) != 1 || dstCfgs[0].Name != "shop" || dstCfgs[0].ProjectDir != "/proj/shop" || dstCfgs[0].HealthCmd == "" {
		t.Fatalf("导入配置不一致: %+v", dstCfgs)
	}
	dstEntries, _ := dst.EntriesOfConfig(dstCfgs[0].ID)
	if len(dstEntries) != 1 || dstEntries[0].Artifact != "target/shop.jar" || dstEntries[0].AfterCmd != "systemctl restart shop" {
		t.Fatalf("导入条目不一致: %+v", dstEntries)
	}
	if len(dstEntries[0].Targets) != 1 || dstEntries[0].Targets[0].Host.ID != dstHosts[0].ID || dstEntries[0].Targets[0].RemoteDir != "/opt/shop/api" {
		t.Fatalf("导入条目目标未按名称/地址匹配到目标库主机: %+v (dst host=%s)", dstEntries[0].Targets, dstHosts[0].ID)
	}
	if ls, _ := dst.ListLogSources(dstCfgs[0].ID); len(ls) != 1 || ls[0].HostID != dstHosts[0].ID || ls[0].Path != "/var/log/shop.log" {
		t.Fatalf("导入日志源不一致: %+v", ls)
	}

	// 重复导入配置应按名称合并而非新建
	sumCfg2, err := transfer.ImportConfigs(dst, cfgJSON)
	if err != nil || sumCfg2.Imported != 1 {
		t.Fatalf("二次 ImportConfigs: sum=%+v err=%v", sumCfg2, err)
	}
	if cfgs, _ := dst.ListConfigs(); len(cfgs) != 1 {
		t.Fatalf("二次导入后配置数量=%d（应按名称合并）", len(cfgs))
	}

	// 错误输入
	if _, err := transfer.ImportConfigs(dst, []byte("{bad json")); err == nil || !strings.Contains(err.Error(), "JSON 解析失败") {
		t.Fatalf("非法 JSON 应报错: %v", err)
	}
	if _, err := transfer.ImportConfigs(dst, []byte(`{"version":9,"configs":[{"name":"x"}]}`)); err == nil || !strings.Contains(err.Error(), "不支持的文件版本") {
		t.Fatalf("不支持版本应报错: %v", err)
	}
	if _, err := transfer.ImportConfigs(dst, []byte(`{"version":1,"kind":"configs"}`)); err == nil || !strings.Contains(err.Error(), "没有部署配置") {
		t.Fatalf("空配置包应报错: %v", err)
	}
	if _, err := transfer.ImportHosts(dst, []byte(`{"version":1,"hosts":[]}`)); err == nil || !strings.Contains(err.Error(), "没有主机") {
		t.Fatalf("空主机包应报错: %v", err)
	}
	if _, err := transfer.ImportCommands(dst, []byte(`{"version":1,"commands":[]}`)); err == nil || !strings.Contains(err.Error(), "没有命令") {
		t.Fatalf("空命令包应报错: %v", err)
	}
}

// TestFT5_08_Scheduler 覆盖 FT-5-08：6 段 cron 每秒触发、禁用不触发、TouchSchedule、Reload/Stop。
func TestFT5_08_Scheduler(t *testing.T) {
	st := newStore(t)
	if err := st.UpsertConfig(&model.DeployConfig{ID: "c1", Name: "demo"}); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	if err := st.UpsertSchedule(&model.Schedule{ID: "s-on", ConfigID: "c1", Cron: "*/1 * * * * *", Enabled: true}); err != nil {
		t.Fatalf("UpsertSchedule on: %v", err)
	}
	if err := st.UpsertSchedule(&model.Schedule{ID: "s-off", ConfigID: "c1", Cron: "*/1 * * * * *", Enabled: false}); err != nil {
		t.Fatalf("UpsertSchedule off: %v", err)
	}
	evt := make(chan events.UiEvent, 16)
	deps := pipeline.NewDeps(st, ssh.NewPool(filepath.Join(t.TempDir(), "known_hosts")), evt, t.TempDir(), t.TempDir())

	var firedOn, firedOff atomic.Int32
	fire := func(_ *pipeline.Deps, sch *model.Schedule) {
		if sch.ID == "s-on" {
			firedOn.Add(1)
		} else {
			firedOff.Add(1)
		}
		_ = st.TouchSchedule(sch.ID)
	}
	m := scheduler.NewManager(deps, fire)
	m.Start()
	waitFor(t, 4*time.Second, "cron 每秒触发至少一次", func() bool { return firedOn.Load() >= 1 })
	waitFor(t, 3*time.Second, "定时任务 last_run_at 更新", func() bool {
		list, _ := st.ListSchedules()
		for _, s := range list {
			if s.ID == "s-on" && s.LastRunAt != "" {
				return true
			}
		}
		return false
	})
	if firedOff.Load() != 0 {
		t.Fatalf("禁用计划不应触发，实际触发 %d 次", firedOff.Load())
	}
	// 再等 1.2s 验证会持续触发（不是一次性）
	before := firedOn.Load()
	waitFor(t, 3*time.Second, "cron 持续触发", func() bool { return firedOn.Load() > before })

	// 禁用后 Reload 不再触发
	_ = st.UpsertSchedule(&model.Schedule{ID: "s-on", ConfigID: "c1", Cron: "*/1 * * * * *", Enabled: false})
	m.Reload()
	time.Sleep(300 * time.Millisecond) // 等正在执行的触发落定
	afterReload := firedOn.Load()
	time.Sleep(1500 * time.Millisecond)
	if firedOn.Load() != afterReload {
		t.Fatalf("Reload 禁用后仍触发：%d -> %d", afterReload, firedOn.Load())
	}
	m.Stop()
}
