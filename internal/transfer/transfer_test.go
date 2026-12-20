package transfer

import (
	"path/filepath"
	"testing"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

func seedSourceStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(dir, "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	host := &model.Host{
		ID:       "h1",
		Name:     "web-01",
		Host:     "10.0.0.1",
		Port:     22,
		Username: "root",
		AuthType: "password",
	}
	if err := st.UpsertHost(host); err != nil {
		t.Fatal(err)
	}
	cfg := &model.DeployConfig{
		ID:         "c1",
		Name:       "cmdb",
		ProjectDir: `D:\code\cmdb`,
		BuildGoal:  "clean package",
		BuildType:  "maven",
		RemotePath: "/opt/app",
	}
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatal(err)
	}
	entries := []model.ArtifactEntry{{
		Artifact: "target/cmdb.jar",
		AfterCmd: "systemctl restart cmdb",
		Enabled:  true,
		Targets: []model.HostTarget{{
			Host:      *host,
			RemoteDir: "/opt/app/cmdb",
		}},
	}}
	if err := st.SaveArtifactEntries(cfg.ID, entries); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLogSources(cfg.ID, []model.LogSource{{HostID: "h1", Path: "/opt/app/logs/app.log"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddSavedCommand("systemctl restart cmdb"); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestRoundTripConfigsHostsCommands(t *testing.T) {
	dir := t.TempDir()
	source := seedSourceStore(t, dir)

	cfgData, err := ExportConfigs(source)
	if err != nil {
		t.Fatal(err)
	}
	hostData, err := ExportHosts(source)
	if err != nil {
		t.Fatal(err)
	}
	cmdData, err := ExportCommands(source)
	if err != nil {
		t.Fatal(err)
	}

	target, err := store.New(filepath.Join(dir, "target.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = target.Close() })

	hostSum, err := ImportHosts(target, hostData)
	if err != nil || hostSum.Imported != 1 {
		t.Fatalf("ImportHosts = %+v, err=%v", hostSum, err)
	}
	cfgSum, err := ImportConfigs(target, cfgData)
	if err != nil || cfgSum.Imported != 1 || cfgSum.Skipped != 0 {
		t.Fatalf("ImportConfigs = %+v, err=%v", cfgSum, err)
	}
	cmdSum, err := ImportCommands(target, cmdData)
	if err != nil || cmdSum.Imported != 1 {
		t.Fatalf("ImportCommands = %+v, err=%v", cmdSum, err)
	}

	hosts, err := target.ListHosts()
	if err != nil || len(hosts) != 1 {
		t.Fatalf("ListHosts len=%d, err=%v", len(hosts), err)
	}
	entries, err := target.EntriesOfConfig("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || len(entries[0].Targets) != 1 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Targets[0].Host.ID != "h1" || entries[0].Targets[0].RemoteDir != "/opt/app/cmdb" {
		t.Fatalf("target=%+v", entries[0].Targets[0])
	}
	sources, err := target.ListLogSources("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].HostID != "h1" || sources[0].Path != "/opt/app/logs/app.log" {
		t.Fatalf("log sources=%+v", sources)
	}
	cmds, err := target.ListSavedCommands()
	if err != nil || len(cmds) != 1 {
		t.Fatalf("commands=%v, err=%v", cmds, err)
	}
}
