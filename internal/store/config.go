package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"deploy-toolkit-go/internal/model"
)

// ---------- configs ----------

// ListConfigs 全部部署配置（按名称排序）。
func (s *Store) ListConfigs() ([]model.DeployConfig, error) {
	rows, err := s.db.Query(`SELECT id,name,color,group_name,project_dir,build_goal,pom_path,artifact_glob,artifact_path,
		remote_path,backup,max_parallel,before,after,health_cmd,log_path,hook_url,skip_tests,
		build_threads,build_modules,build_type,build_cache,build_offline,build_options,plugin_steps,
		git_enabled,git_remote,git_branch,git_allow_branch_override,git_timeout_sec,created_at,updated_at
		FROM deploy_configs ORDER BY name`)
	if err != nil {
		slog.Error("list_configs 失败", "err", err)
		return nil, fmt.Errorf("查询 deploy_configs 失败: %w", err)
	}
	defer rows.Close()
	var out []model.DeployConfig
	for rows.Next() {
		c, err := scanConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanConfig(r rowScanner) (model.DeployConfig, error) {
	var c model.DeployConfig
	var beforeJSON, afterJSON, artifactPath, hookURL, buildModules, buildType, buildOptions, pluginSteps string
	var backup, skipTests, buildCache, buildOffline, gitEnabled, gitAllow, gitTimeout int64
	var buildThreads sql.NullInt64
	if err := r.Scan(&c.ID, &c.Name, &c.Color, &c.Group, &c.ProjectDir, &c.BuildGoal, &c.PomPath, &c.ArtifactGlob, &artifactPath,
		&c.RemotePath, &backup, &c.MaxParallel, &beforeJSON, &afterJSON, &c.HealthCmd, &c.LogPath,
		&hookURL, &skipTests, &buildThreads, &buildModules, &buildType, &buildCache, &buildOffline, &buildOptions, &pluginSteps,
		&gitEnabled, &c.GitRemote, &c.GitBranch, &gitAllow, &gitTimeout, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return c, fmt.Errorf("读取部署配置失败: %w", err)
	}
	c.GitEnabled = gitEnabled != 0
	c.GitAllowBranchOverride = gitAllow != 0
	if c.GitRemote == "" {
		c.GitRemote = "origin"
	}
	if c.GitBranch == "" {
		c.GitBranch = "main"
	}
	if gitTimeout <= 0 {
		gitTimeout = 120
	}
	c.GitTimeoutSec = gitTimeout
	c.BuildOptions = buildOptions
	c.PluginSteps = pluginSteps
	c.ArtifactPath = artifactPath
	c.HookURL = hookURL
	c.BuildModules = buildModules
	c.Backup = backup != 0
	c.SkipTests = skipTests != 0
	c.BuildType = buildType
	c.BuildCache = buildCache != 0
	c.BuildOffline = buildOffline != 0
	if c.BuildType == "" {
		c.BuildType = "maven"
	}
	if buildThreads.Valid {
		t := buildThreads.Int64
		c.BuildThreads = &t
	}
	c.Before = parseStrList(beforeJSON)
	c.After = parseStrList(afterJSON)
	return c, nil
}

// parseStrList 把 JSON 字符串数组解析成切片；空/非法 JSON 返回空切片，避免 SQL 写 null。
func parseStrList(s string) []string {
	var v []string
	if s == "" {
		return []string{}
	}
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

// UpsertConfig 新增或更新部署配置（条目/目标在 SaveArtifactEntries 单独保存）。
func (s *Store) UpsertConfig(c *model.DeployConfig) error {
	before, _ := json.Marshal(c.Before)
	after, _ := json.Marshal(c.After)
	created := c.CreatedAt
	if created == "" {
		created = now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		slog.Error("upsert_config 开启事务失败", "name", c.Name, "err", err)
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO deploy_configs (id,name,color,group_name,project_dir,build_goal,pom_path,artifact_glob,artifact_path,
		 remote_path,backup,max_parallel,before,after,health_cmd,log_path,hook_url,skip_tests,
		 build_threads,build_modules,build_type,build_cache,build_offline,build_options,plugin_steps,
		 git_enabled,git_remote,git_branch,git_allow_branch_override,git_timeout_sec,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, color=excluded.color, group_name=excluded.group_name, project_dir=excluded.project_dir,
		   build_goal=excluded.build_goal, pom_path=excluded.pom_path, artifact_glob=excluded.artifact_glob,
		   artifact_path=excluded.artifact_path, remote_path=excluded.remote_path, backup=excluded.backup,
		   max_parallel=excluded.max_parallel, before=excluded.before, after=excluded.after,
		   health_cmd=excluded.health_cmd, log_path=excluded.log_path, hook_url=excluded.hook_url,
		   skip_tests=excluded.skip_tests, build_threads=excluded.build_threads, build_modules=excluded.build_modules,
		   build_type=excluded.build_type, build_cache=excluded.build_cache, build_offline=excluded.build_offline,
		   build_options=excluded.build_options, plugin_steps=excluded.plugin_steps,
		   git_enabled=excluded.git_enabled, git_remote=excluded.git_remote, git_branch=excluded.git_branch,
		   git_allow_branch_override=excluded.git_allow_branch_override, git_timeout_sec=excluded.git_timeout_sec,
		   updated_at=excluded.updated_at`,
		c.ID, c.Name, c.Color, c.Group, c.ProjectDir, c.BuildGoal, c.PomPath, c.ArtifactGlob, c.ArtifactPath,
		c.RemotePath, boolToInt(c.Backup), c.MaxParallel, string(before), string(after),
		c.HealthCmd, c.LogPath, c.HookURL, boolToInt(c.SkipTests), c.BuildThreads, c.BuildModules,
		c.BuildType, boolToInt(c.BuildCache), boolToInt(c.BuildOffline), c.BuildOptions, c.PluginSteps,
		boolToInt(c.GitEnabled), defaultStr(c.GitRemote, "origin"), defaultStr(c.GitBranch, "main"),
		boolToInt(c.GitAllowBranchOverride), normalizeGitTimeout(c.GitTimeoutSec), created, now(),
	)
	if err != nil {
		slog.Error("upsert_config 失败", "name", c.Name, "err", err)
		return fmt.Errorf("保存部署配置失败: %s: %w", c.Name, err)
	}
	if err := tx.Commit(); err != nil {
		slog.Error("upsert_config 提交失败", "name", c.Name, "err", err)
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// DeleteConfig 删除部署配置。
func (s *Store) DeleteConfig(id string) error {
	if _, err := s.db.Exec("DELETE FROM deploy_configs WHERE id=?", id); err != nil {
		slog.Error("delete_config 失败", "id", id, "err", err)
		return fmt.Errorf("删除部署配置失败: %w", err)
	}
	return nil
}

// EntriesOfConfig 配置的产物品目（按 sort 稳定排序，每条含主机目标）。
func (s *Store) EntriesOfConfig(configID string) ([]model.ArtifactEntry, error) {
	erows, err := s.db.Query(
		`SELECT id, artifact, after_cmd, enabled FROM artifact_entries WHERE config_id=? ORDER BY sort, rowid`, configID)
	if err != nil {
		slog.Error("entries_of_config 失败", "config", configID, "err", err)
		return nil, fmt.Errorf("查询产物品目失败: %w", err)
	}
	var entries []model.ArtifactEntry
	for erows.Next() {
		var e model.ArtifactEntry
		var enabled int64
		if err := erows.Scan(&e.ID, &e.Artifact, &e.AfterCmd, &enabled); err != nil {
			erows.Close()
			return nil, fmt.Errorf("读取产物品目失败: %w", err)
		}
		e.Enabled = enabled != 0
		trows, err := s.db.Query(
			`SELECT h.id,h.name,h.host,h.port,h.username,h.auth_type,h.private_key_path,h.tag,h."group",
				h.log_path,h.description,h.created_at, t.remote_dir
			 FROM artifact_targets t JOIN hosts h ON h.id=t.host_id WHERE t.entry_id=? ORDER BY h.name`, e.ID)
		if err != nil {
			erows.Close()
			slog.Error("查询产物目标失败", "entry", e.ID, "err", err)
			return nil, fmt.Errorf("查询产物目标失败: %w", err)
		}
		for trows.Next() {
			var h model.Host
			var rd string
			if err := trows.Scan(&h.ID, &h.Name, &h.Host, &h.Port, &h.Username, &h.AuthType, &h.PrivateKeyPath,
				&h.Tag, &h.Group, &h.LogPath, &h.Description, &h.CreatedAt, &rd); err != nil {
				trows.Close()
				erows.Close()
				return nil, fmt.Errorf("读取产物目标失败: %w", err)
			}
			e.Targets = append(e.Targets, model.HostTarget{Host: h, RemoteDir: rd})
		}
		trows.Close()
		entries = append(entries, e)
	}
	erows.Close()
	return entries, nil
}

// ListLogSources 配置的远程日志源：(host_id, path)，按 sort 稳定排序。
func (s *Store) ListLogSources(configID string) ([]model.LogSource, error) {
	rows, err := s.db.Query(
		"SELECT host_id, path FROM log_sources WHERE config_id=? ORDER BY sort, rowid", configID)
	if err != nil {
		slog.Error("list_log_sources 失败", "config", configID, "err", err)
		return nil, fmt.Errorf("查询日志源失败: %w", err)
	}
	defer rows.Close()
	var out []model.LogSource
	for rows.Next() {
		var ls model.LogSource
		if err := rows.Scan(&ls.HostID, &ls.Path); err != nil {
			return nil, fmt.Errorf("读取日志源失败: %w", err)
		}
		out = append(out, ls)
	}
	return out, rows.Err()
}

// SaveLogSources 全量替换配置的日志源（空切片 = 清空）。
func (s *Store) SaveLogSources(configID string, rows []model.LogSource) error {
	tx, err := s.db.Begin()
	if err != nil {
		slog.Error("save_log_sources 开启事务失败", "config", configID, "err", err)
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM log_sources WHERE config_id=?", configID); err != nil {
		slog.Error("save_log_sources 清理旧数据失败", "config", configID, "err", err)
		return fmt.Errorf("清理旧日志源失败: %w", err)
	}
	for i, ls := range rows {
		_, err := tx.Exec(
			"INSERT OR IGNORE INTO log_sources (config_id, host_id, path, sort) VALUES (?,?,?,?)",
			configID, ls.HostID, ls.Path, i)
		if err != nil {
			slog.Error("save_log_sources 写入失败", "config", configID, "host", ls.HostID, "err", err)
			return fmt.Errorf("写入日志源失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Error("save_log_sources 提交失败", "config", configID, "err", err)
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// SaveArtifactEntries 全量替换配置的产物品目（含每条目主机目标；空切片 = 清空）。
func (s *Store) SaveArtifactEntries(configID string, entries []model.ArtifactEntry) error {
	tx, err := s.db.Begin()
	if err != nil {
		slog.Error("save_artifact_entries 开启事务失败", "config", configID, "err", err)
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM artifact_entries WHERE config_id=?", configID); err != nil {
		slog.Error("save_artifact_entries 清理旧条目失败", "config", configID, "err", err)
		return fmt.Errorf("清理旧产物品目失败: %w", err)
	}
	for sort, e := range entries {
		if e.ID == "" {
			e.ID = newID()
		}
		if _, err := tx.Exec(
			"INSERT INTO artifact_entries (id, config_id, artifact, after_cmd, sort, enabled) VALUES (?,?,?,?,?,?)",
			e.ID, configID, e.Artifact, e.AfterCmd, sort, boolToInt(e.Enabled),
		); err != nil {
			slog.Error("save_artifact_entries 写入条目失败", "config", configID, "err", err)
			return fmt.Errorf("写入产物品目失败: %w", err)
		}
		for _, t := range e.Targets {
			if _, err := tx.Exec(
				"INSERT OR IGNORE INTO artifact_targets (entry_id, host_id, remote_dir) VALUES (?,?,?)",
				e.ID, t.Host.ID, strings.TrimSpace(t.RemoteDir),
			); err != nil {
				slog.Error("save_artifact_entries 写入目标失败", "config", configID, "err", err)
				return fmt.Errorf("写入产物目标失败: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Error("save_artifact_entries 提交失败", "config", configID, "err", err)
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// HostDirEntry 一条目下各主机的远程目录记忆。
type HostDirEntry struct {
	EntryID string
	Dirs    map[string]string
}

// SaveHostDirs 保存每个产物条目下所有主机的远程目录（含未勾选主机），与部署目标表分开存储。
func (s *Store) SaveHostDirs(entries []HostDirEntry) error {
	tx, err := s.db.Begin()
	if err != nil {
		slog.Error("save_host_dirs 开启事务失败", "err", err)
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()
	for _, e := range entries {
		for hostID, dir := range e.Dirs {
			if _, err := tx.Exec(
				`INSERT INTO artifact_host_dirs (entry_id, host_id, remote_dir) VALUES (?,?,?)
				 ON CONFLICT(entry_id, host_id) DO UPDATE SET remote_dir=excluded.remote_dir`,
				e.EntryID, hostID, strings.TrimSpace(dir),
			); err != nil {
				slog.Error("save_host_dirs 写入失败", "entry", e.EntryID, "host", hostID, "err", err)
				return fmt.Errorf("保存远程目录失败: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		slog.Error("save_host_dirs 提交失败", "err", err)
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// HostDirsForConfig 读取某配置全部条目的远程目录记忆：entry_id -> (host_id -> remote_dir)。
func (s *Store) HostDirsForConfig(configID string) (map[string]map[string]string, error) {
	rows, err := s.db.Query(
		`SELECT d.entry_id, d.host_id, d.remote_dir FROM artifact_host_dirs d
		 JOIN artifact_entries e ON e.id=d.entry_id WHERE e.config_id=?`, configID)
	if err != nil {
		slog.Error("host_dirs_for_config 失败", "config", configID, "err", err)
		return nil, fmt.Errorf("查询远程目录记忆失败: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var entryID, hostID, remoteDir string
		if err := rows.Scan(&entryID, &hostID, &remoteDir); err != nil {
			return nil, fmt.Errorf("读取远程目录记忆失败: %w", err)
		}
		if out[entryID] == nil {
			out[entryID] = map[string]string{}
		}
		out[entryID][hostID] = remoteDir
	}
	return out, rows.Err()
}

// DeleteRun 删除一条部署运行记录（日志文件保留，由保留天数策略统一清理）。
func (s *Store) DeleteRun(id string) error {
	if _, err := s.db.Exec("DELETE FROM deploy_runs WHERE id=?", id); err != nil {
		slog.Error("delete_run 失败", "id", id, "err", err)
		return fmt.Errorf("删除运行记录失败: %w", err)
	}
	return nil
}

// ---------- runs ----------

// CreateRun 创建一条 running 记录，返回 run_id。
func (s *Store) CreateRun(configID, trigger string) (string, error) {
	return s.CreateRunWithBranch(configID, trigger, "")
}

// CreateRunWithBranch 创建带分支名的 running 记录（远程指令/手动指定分支）。
func (s *Store) CreateRunWithBranch(configID, trigger, branch string) (string, error) {
	id := newID()
	_, err := s.db.Exec(
		`INSERT INTO deploy_runs (id, config_id, status, trigger, started_at, log_path, branch) VALUES (?,?,?,?,?,'',?)`,
		id, configID, "running", trigger, now(), strings.TrimSpace(branch),
	)
	if err != nil {
		slog.Error("create_run 失败", "config", configID, "err", err)
		return "", fmt.Errorf("创建 deploy_run 失败 config=%s: %w", configID, err)
	}
	return id, nil
}

// SetRunGit 回填 Git 同步结果（分支与提交 SHA）。
func (s *Store) SetRunGit(runID, branch, commitSHA string) error {
	if _, err := s.db.Exec("UPDATE deploy_runs SET branch=?, commit_sha=? WHERE id=?", branch, commitSHA, runID); err != nil {
		slog.Error("set_run_git 失败", "run", runID, "err", err)
		return fmt.Errorf("回填 Git 结果失败 run=%s: %w", runID, err)
	}
	return nil
}

// SetRunLogPath 回填 run 日志路径。
func (s *Store) SetRunLogPath(runID, path string) error {
	if _, err := s.db.Exec("UPDATE deploy_runs SET log_path=? WHERE id=?", path, runID); err != nil {
		slog.Error("set_run_log_path 失败", "run", runID, "err", err)
		return fmt.Errorf("回填 run 日志路径失败 run=%s: %w", runID, err)
	}
	return nil
}

// FinishRun 结束运行记录。
func (s *Store) FinishRun(id string, ok bool, summary string) error {
	status := "fail"
	if ok {
		status = "success"
	}
	if _, err := s.db.Exec(
		"UPDATE deploy_runs SET status=?, finished_at=?, summary=? WHERE id=?",
		status, now(), summary, id,
	); err != nil {
		slog.Error("finish_run 失败", "id", id, "err", err)
		return fmt.Errorf("更新 deploy_run 失败 run=%s: %w", id, err)
	}
	return nil
}

// RecoverInterruptedRuns 把数据库中遗留的 running 记录统一标记为失败（应用启动时调用）。
// 进程退出/崩溃/被强杀后不可能还有存活的内存流水线，这些 running 记录只会让界面显示“运行中”
// 并让按钮长期不可用，因此在启动时收口为失败并写明原因。
func (s *Store) RecoverInterruptedRuns(summary string) (int64, error) {
	res, err := s.db.Exec(
		"UPDATE deploy_runs SET status='fail', finished_at=?, summary=? WHERE status='running'",
		now(), summary,
	)
	if err != nil {
		slog.Error("recover_interrupted_runs 失败", "err", err)
		return 0, fmt.Errorf("收口遗留 running 记录失败: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// GetRun 按 ID 取一条运行记录；不存在时返回 (nil, nil)。
func (s *Store) GetRun(id string) (*model.DeployRun, error) {
	var r model.DeployRun
	err := s.db.QueryRow(
		`SELECT id,config_id,status,trigger,started_at,finished_at,summary,log_path,branch,commit_sha
		 FROM deploy_runs WHERE id=?`, id).
		Scan(&r.ID, &r.ConfigID, &r.Status, &r.Trigger, &r.StartedAt, &r.FinishedAt, &r.Summary, &r.LogPath, &r.Branch, &r.CommitSHA)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		slog.Error("get_run 失败", "id", id, "err", err)
		return nil, fmt.Errorf("查询 deploy_run 失败 run=%s: %w", id, err)
	}
	return &r, nil
}

// ListRuns 最近运行记录（按开始时间倒序，limit 条）。
func (s *Store) ListRuns(limit int64) ([]model.DeployRun, error) {
	rows, err := s.db.Query(
		`SELECT id,config_id,status,trigger,started_at,finished_at,summary,log_path,branch,commit_sha
		 FROM deploy_runs ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		slog.Error("list_runs 失败", "err", err)
		return nil, fmt.Errorf("查询 deploy_runs 失败: %w", err)
	}
	defer rows.Close()
	var out []model.DeployRun
	for rows.Next() {
		var r model.DeployRun
		if err := rows.Scan(&r.ID, &r.ConfigID, &r.Status, &r.Trigger, &r.StartedAt, &r.FinishedAt, &r.Summary, &r.LogPath, &r.Branch, &r.CommitSHA); err != nil {
			return nil, fmt.Errorf("读取运行记录失败: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRunsByConfig 指定部署配置的最近运行记录（按开始时间倒序，limit 条）。
// 详情页按配置加载历史与最近日志，避免全局运行记录被其他配置挤占。
func (s *Store) ListRunsByConfig(configID string, limit int64) ([]model.DeployRun, error) {
	rows, err := s.db.Query(
		`SELECT id,config_id,status,trigger,started_at,finished_at,summary,log_path,branch,commit_sha
		 FROM deploy_runs WHERE config_id = ? ORDER BY started_at DESC LIMIT ?`, configID, limit)
	if err != nil {
		slog.Error("list_runs_by_config 失败", "config", configID, "err", err)
		return nil, fmt.Errorf("查询 deploy_runs 失败: %w", err)
	}
	defer rows.Close()
	var out []model.DeployRun
	for rows.Next() {
		var r model.DeployRun
		if err := rows.Scan(&r.ID, &r.ConfigID, &r.Status, &r.Trigger, &r.StartedAt, &r.FinishedAt, &r.Summary, &r.LogPath, &r.Branch, &r.CommitSHA); err != nil {
			return nil, fmt.Errorf("读取运行记录失败: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- schedules ----------

// ListSchedules 全部定时任务（关联配置名）。
func (s *Store) ListSchedules() ([]model.Schedule, error) {
	rows, err := s.db.Query(
		`SELECT sc.id,sc.config_id,COALESCE(c.name,''),sc.cron,sc.enabled,sc.last_run_at
		 FROM schedules sc LEFT JOIN deploy_configs c ON c.id=sc.config_id ORDER BY sc.rowid DESC`)
	if err != nil {
		slog.Error("list_schedules 失败", "err", err)
		return nil, fmt.Errorf("查询 schedules 失败: %w", err)
	}
	defer rows.Close()
	var out []model.Schedule
	for rows.Next() {
		var sch model.Schedule
		var enabled int64
		if err := rows.Scan(&sch.ID, &sch.ConfigID, &sch.ConfigName, &sch.Cron, &enabled, &sch.LastRunAt); err != nil {
			return nil, fmt.Errorf("读取定时任务失败: %w", err)
		}
		sch.Enabled = enabled != 0
		out = append(out, sch)
	}
	return out, rows.Err()
}

// ListActiveSchedules 仅启用中的定时任务（调度器重建用）。
func (s *Store) ListActiveSchedules() ([]model.Schedule, error) {
	rows, err := s.db.Query(
		`SELECT sc.id,sc.config_id,COALESCE(c.name,''),sc.cron,sc.enabled,sc.last_run_at
		 FROM schedules sc LEFT JOIN deploy_configs c ON c.id=sc.config_id
		 WHERE sc.enabled=1 ORDER BY sc.rowid`)
	if err != nil {
		slog.Error("list_active_schedules 失败", "err", err)
		return nil, fmt.Errorf("查询启用定时任务失败: %w", err)
	}
	defer rows.Close()
	var out []model.Schedule
	for rows.Next() {
		var sch model.Schedule
		var enabled int64
		if err := rows.Scan(&sch.ID, &sch.ConfigID, &sch.ConfigName, &sch.Cron, &enabled, &sch.LastRunAt); err != nil {
			return nil, fmt.Errorf("读取定时任务失败: %w", err)
		}
		sch.Enabled = enabled != 0
		out = append(out, sch)
	}
	return out, rows.Err()
}

// UpsertSchedule 新增或更新定时任务。
func (s *Store) UpsertSchedule(sch *model.Schedule) error {
	_, err := s.db.Exec(
		`INSERT INTO schedules (id,config_id,cron,enabled,last_run_at) VALUES (?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET config_id=excluded.config_id, cron=excluded.cron, enabled=excluded.enabled`,
		sch.ID, sch.ConfigID, sch.Cron, boolToInt(sch.Enabled), sch.LastRunAt,
	)
	if err != nil {
		slog.Error("upsert_schedule 失败", "err", err)
		return fmt.Errorf("保存定时任务失败: %w", err)
	}
	return nil
}

// DeleteSchedule 删除定时任务。
func (s *Store) DeleteSchedule(id string) error {
	if _, err := s.db.Exec("DELETE FROM schedules WHERE id=?", id); err != nil {
		slog.Error("delete_schedule 失败", "id", id, "err", err)
		return fmt.Errorf("删除定时任务失败: %w", err)
	}
	return nil
}

// TouchSchedule 更新定时任务执行时间。
func (s *Store) TouchSchedule(id string) error {
	if _, err := s.db.Exec("UPDATE schedules SET last_run_at=? WHERE id=?", now(), id); err != nil {
		slog.Error("touch_schedule 失败", "id", id, "err", err)
		return fmt.Errorf("更新定时任务执行时间失败: %w", err)
	}
	return nil
}

// ---------- settings ----------

// GetSetting 读取设置。
func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		slog.Error("get_setting 失败", "key", key, "err", err)
		return "", fmt.Errorf("读取设置 %s 失败: %w", key, err)
	}
	return v, nil
}

// SetSetting 写入设置。
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(
		"INSERT INTO settings (key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, value,
	)
	if err != nil {
		slog.Error("set_setting 失败", "key", key, "err", err)
		return fmt.Errorf("写入设置 %s 失败: %w", key, err)
	}
	return nil
}

// GetSettingInt64 读取数值型设置（缺省/非法回退 default）。
func (s *Store) GetSettingInt64(key string, defaultVal int64) (int64, error) {
	v, err := s.GetSetting(key)
	if err != nil {
		return defaultVal, err
	}
	var n int64
	if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err != nil {
		return defaultVal, nil
	}
	return n, nil
}

// ---------- 命令库 ----------

// ListSavedCommands 历史命令（按新到旧，最多 200 条）。
func (s *Store) ListSavedCommands() ([]string, error) {
	rows, err := s.db.Query("SELECT content FROM saved_commands ORDER BY created_at DESC, rowid DESC LIMIT 200")
	if err != nil {
		slog.Error("list_saved_commands 失败", "err", err)
		return nil, fmt.Errorf("查询命令库失败: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("读取命令失败: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddSavedCommand 存入命令（按内容去重；重复时刷新时间置顶）。
func (s *Store) AddSavedCommand(content string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()
	trimmed := strings.TrimSpace(content)
	if _, err := tx.Exec("DELETE FROM saved_commands WHERE content = ?", trimmed); err != nil {
		return fmt.Errorf("清理重复命令失败: %w", err)
	}
	if _, err := tx.Exec(
		"INSERT INTO saved_commands (id, content, created_at) VALUES (?,?,?)",
		newID(), trimmed, now(),
	); err != nil {
		return fmt.Errorf("存入命令失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// DeleteSavedCommand 删除命令（按内容匹配）。
func (s *Store) DeleteSavedCommand(content string) error {
	if _, err := s.db.Exec("DELETE FROM saved_commands WHERE content = ?", strings.TrimSpace(content)); err != nil {
		slog.Error("delete_saved_command 失败", "err", err)
		return fmt.Errorf("删除命令失败: %w", err)
	}
	return nil
}

// boolToInt 把 Go 布尔值转成 SQLite 布尔列使用的 1/0。
func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
