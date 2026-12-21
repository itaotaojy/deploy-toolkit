package store

import (
	"path/filepath"
	"testing"

	"deploy-toolkit-go/internal/model"
)

func TestCloneConfigCopiesAssociations(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "clone.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h1 := &model.Host{ID: "h-1", Name: "主机1", Host: "10.0.0.1", Port: 22, Username: "root", AuthType: "password"}
	h2 := &model.Host{ID: "h-2", Name: "主机2", Host: "10.0.0.2", Port: 22, Username: "root", AuthType: "password"}
	for _, h := range []*model.Host{h1, h2} {
		if err := s.UpsertHost(h); err != nil {
			t.Fatal(err)
		}
	}

	threads := int64(4)
	src := &model.DeployConfig{
		ID: "cfg-src", Name: "支付服务", ProjectDir: `D:\code\pay`,
		BuildGoal: "clean package", PomPath: "pom.xml", ArtifactGlob: "target/*.jar",
		ArtifactPath: "target/app.jar", RemotePath: "/opt/pay", Backup: true, MaxParallel: 4,
		Before: []string{"echo before"}, After: []string{"echo after"},
		HealthCmd: "curl http://127.0.0.1:8080/health", LogPath: "/var/log/pay.log",
		SkipTests: true, BuildThreads: &threads, BuildModules: "api,web", BuildType: "maven",
		BuildCache: true, BuildOffline: true, BuildOptions: `{"k":"v"}`, PluginSteps: `[{"id":"step1"}]`,
		GitEnabled: true, GitRemote: "origin", GitBranch: "release", GitAllowBranchOverride: true, GitTimeoutSec: 300,
	}
	if err := s.UpsertConfig(src); err != nil {
		t.Fatal(err)
	}
	entries := []model.ArtifactEntry{
		{
			ID: "entry-a", Artifact: "target/a.jar", AfterCmd: "systemctl restart pay-a", Enabled: true,
			Targets: []model.HostTarget{
				{Host: model.Host{ID: h1.ID}, RemoteDir: "/opt/a"},
				{Host: model.Host{ID: h2.ID}, RemoteDir: "/opt/b"},
			},
		},
		{ID: "entry-b", Artifact: "target/b.jar", Enabled: false},
	}
	if err := s.SaveArtifactEntries(src.ID, entries); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveHostDirs([]HostDirEntry{{EntryID: "entry-a", Dirs: map[string]string{h1.ID: "/opt/a"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveLogSources(src.ID, []model.LogSource{
		{HostID: h1.ID, Path: "/var/log/a.log"},
		{HostID: h2.ID, Path: "/var/log/b.log"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNotifyRule(&model.NotifyRule{
		ConfigID: src.ID, Event: "run_failed", Enabled: true,
		ChannelIDs: []string{"ch-1"}, Template: "custom:失败 {{config}}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSchedule(&model.Schedule{ID: "sch-1", ConfigID: src.ID, Cron: "0 2 * * *", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	cloned, err := s.CloneConfig(src.ID, "cfg-clone", "支付服务 - 副本")
	if err != nil {
		t.Fatalf("CloneConfig: %v", err)
	}
	if cloned.ID != "cfg-clone" || cloned.Name != "支付服务 - 副本" {
		t.Fatalf("克隆配置标识异常: %+v", cloned)
	}
	if cloned.ProjectDir != src.ProjectDir || cloned.BuildGoal != src.BuildGoal || cloned.BuildModules != src.BuildModules ||
		cloned.BuildOptions != src.BuildOptions || cloned.PluginSteps != src.PluginSteps || cloned.GitBranch != src.GitBranch ||
		cloned.GitAllowBranchOverride != src.GitAllowBranchOverride || cloned.GitTimeoutSec != src.GitTimeoutSec ||
		len(cloned.Before) != 1 || cloned.Before[0] != "echo before" || len(cloned.After) != 1 || cloned.After[0] != "echo after" ||
		cloned.BuildThreads == nil || *cloned.BuildThreads != 4 {
		t.Fatalf("克隆配置字段未完整复制: %+v", cloned)
	}
	if cloned.CreatedAt == "" || cloned.UpdatedAt == "" {
		t.Fatalf("克隆配置缺少时间戳: %+v", cloned)
	}

	gotEntries, err := s.EntriesOfConfig("cfg-clone")
	if err != nil || len(gotEntries) != 2 {
		t.Fatalf("克隆产物 = %d, err=%v", len(gotEntries), err)
	}
	if gotEntries[0].ID == "entry-a" || gotEntries[1].ID == "entry-b" {
		t.Fatalf("克隆条目应生成新 ID: %+v", gotEntries)
	}
	if gotEntries[0].Artifact != "target/a.jar" || gotEntries[0].AfterCmd != "systemctl restart pay-a" || !gotEntries[0].Enabled {
		t.Fatalf("克隆条目字段异常: %+v", gotEntries[0])
	}
	if len(gotEntries[0].Targets) != 2 {
		t.Fatalf("克隆目标主机数量 = %d", len(gotEntries[0].Targets))
	}
	dirs := map[string]string{}
	for _, tg := range gotEntries[0].Targets {
		dirs[tg.Host.ID] = tg.RemoteDir
	}
	if dirs[h1.ID] != "/opt/a" || dirs[h2.ID] != "/opt/b" {
		t.Fatalf("克隆目标目录异常: %v", dirs)
	}
	if gotEntries[1].Artifact != "target/b.jar" || gotEntries[1].Enabled || len(gotEntries[1].Targets) != 0 {
		t.Fatalf("第二个克隆条目异常: %+v", gotEntries[1])
	}

	hostDirs, err := s.HostDirsForConfig("cfg-clone")
	if err != nil {
		t.Fatal(err)
	}
	if got := hostDirs[gotEntries[0].ID][h1.ID]; got != "/opt/a" {
		t.Fatalf("克隆远程目录记忆 = %q", got)
	}

	logs, err := s.ListLogSources("cfg-clone")
	if err != nil || len(logs) != 2 {
		t.Fatalf("克隆日志源 = %d, err=%v", len(logs), err)
	}

	rules, err := s.ListNotifyRules("cfg-clone")
	if err != nil || len(rules) != 1 {
		t.Fatalf("克隆通知规则 = %d, err=%v", len(rules), err)
	}
	if rules[0].Event != "run_failed" || !rules[0].Enabled || len(rules[0].ChannelIDs) != 1 ||
		rules[0].ChannelIDs[0] != "ch-1" || rules[0].Template != "custom:失败 {{config}}" {
		t.Fatalf("克隆通知规则字段异常: %+v", rules[0])
	}

	// 运行历史与定时任务不随克隆复制。
	if runs, _ := s.ListRunsByConfig("cfg-clone", 10); len(runs) != 0 {
		t.Fatalf("克隆体不应带运行历史: %+v", runs)
	}
	schs, _ := s.ListSchedules()
	if len(schs) != 1 || schs[0].ConfigID != src.ID {
		t.Fatalf("定时任务不应复制: %+v", schs)
	}

	if _, err := s.CloneConfig("not-exist", "cfg-none", "x"); err == nil {
		t.Fatal("克隆不存在的配置应报错")
	}
}
