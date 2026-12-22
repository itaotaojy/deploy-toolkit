package store

import (
	"fmt"
	"log/slog"
	"strings"

	"deploy-toolkit-go/internal/model"
)

// CloneConfig 在单个事务内克隆一条部署配置及其关联设置：
//   - deploy_configs 主表全部构建/部署/Git/插件字段
//   - 产物品目与每个条目的目标主机、远程目录记忆（artifact_entries / artifact_targets / artifact_host_dirs）
//   - 远程日志源（log_sources）
//   - 配置级通知规则（notify_rules，config_id=sourceID）
//
// 不复制运行历史（deploy_runs）和定时任务（schedules），避免克隆体立即重复触发自动部署。
func (s *Store) CloneConfig(sourceID, targetID, newName string) (*model.DeployConfig, error) {
	sourceID = strings.TrimSpace(sourceID)
	targetID = strings.TrimSpace(targetID)
	newName = strings.TrimSpace(newName)
	if sourceID == "" {
		return nil, fmt.Errorf("源配置 ID 为空")
	}
	if targetID == "" {
		return nil, fmt.Errorf("新配置 ID 为空")
	}
	if targetID == sourceID {
		return nil, fmt.Errorf("新配置 ID 不能与源配置相同")
	}
	if newName == "" {
		newName = "未命名配置 - 副本"
	}

	tx, err := s.db.Begin()
	if err != nil {
		slog.Error("clone_config 开启事务失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()

	ts := now()
	res, err := tx.Exec(`INSERT INTO deploy_configs (
		id,name,color,group_name,project_dir,build_goal,pom_path,artifact_glob,artifact_path,
		remote_path,backup,max_parallel,before,after,health_cmd,log_path,hook_url,skip_tests,
		build_threads,build_modules,build_type,build_cache,build_offline,build_options,plugin_steps,
		git_enabled,git_remote,git_branch,git_allow_branch_override,git_timeout_sec,created_at,updated_at)
		SELECT ?,?,color,group_name,project_dir,build_goal,pom_path,artifact_glob,artifact_path,
		remote_path,backup,max_parallel,before,after,health_cmd,log_path,hook_url,skip_tests,
		build_threads,build_modules,build_type,build_cache,build_offline,build_options,plugin_steps,
		git_enabled,git_remote,git_branch,git_allow_branch_override,git_timeout_sec,?,?
		FROM deploy_configs WHERE id=?`,
		targetID, newName, ts, ts, sourceID)
	if err != nil {
		slog.Error("clone_config 复制配置失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("复制配置失败: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("源配置不存在: %s", sourceID)
	}

	// 旧版兼容表 config_hosts（当前配置模型已改用产物品目目标，存在数据时一并复制）。
	if _, err := tx.Exec(
		`INSERT INTO config_hosts (config_id,host_id,remote_dir)
		 SELECT ?,host_id,remote_dir FROM config_hosts WHERE config_id=?`,
		targetID, sourceID,
	); err != nil {
		slog.Error("clone_config 复制 config_hosts 失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("复制配置目标失败: %w", err)
	}

	// 产物品目：每个条目生成新 ID，再复制其目标主机与远程目录记忆。
	type entryRow struct {
		id        string
		artifact  string
		afterCmd  string
		sortOrder int64
		enabled   int64
	}
	erows, err := tx.Query(
		`SELECT id,artifact,after_cmd,sort,enabled FROM artifact_entries WHERE config_id=? ORDER BY sort,rowid`,
		sourceID)
	if err != nil {
		slog.Error("clone_config 查询产物品目失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("读取产物品目失败: %w", err)
	}
	var entries []entryRow
	for erows.Next() {
		var e entryRow
		if err := erows.Scan(&e.id, &e.artifact, &e.afterCmd, &e.sortOrder, &e.enabled); err != nil {
			erows.Close()
			return nil, fmt.Errorf("读取产物品目失败: %w", err)
		}
		entries = append(entries, e)
	}
	if err := erows.Err(); err != nil {
		erows.Close()
		return nil, fmt.Errorf("读取产物品目失败: %w", err)
	}
	erows.Close()
	for _, e := range entries {
		entryID := newID()
		if _, err := tx.Exec(
			`INSERT INTO artifact_entries (id,config_id,artifact,after_cmd,sort,enabled) VALUES (?,?,?,?,?,?)`,
			entryID, targetID, e.artifact, e.afterCmd, e.sortOrder, e.enabled,
		); err != nil {
			slog.Error("clone_config 写入产物品目失败", "source", sourceID, "err", err)
			return nil, fmt.Errorf("复制产物品目失败: %w", err)
		}
		if _, err := tx.Exec(
			`INSERT INTO artifact_targets (entry_id,host_id,remote_dir)
			 SELECT ?,host_id,remote_dir FROM artifact_targets WHERE entry_id=?`,
			entryID, e.id,
		); err != nil {
			slog.Error("clone_config 复制目标主机失败", "source", sourceID, "err", err)
			return nil, fmt.Errorf("复制目标主机失败: %w", err)
		}
		if _, err := tx.Exec(
			`INSERT INTO artifact_host_dirs (entry_id,host_id,remote_dir)
			 SELECT ?,host_id,remote_dir FROM artifact_host_dirs WHERE entry_id=?`,
			entryID, e.id,
		); err != nil {
			slog.Error("clone_config 复制远程目录记忆失败", "source", sourceID, "err", err)
			return nil, fmt.Errorf("复制远程目录记忆失败: %w", err)
		}
	}

	// 远程日志源
	if _, err := tx.Exec(
		`INSERT INTO log_sources (config_id,host_id,path,sort)
		 SELECT ?,host_id,path,sort FROM log_sources WHERE config_id=?`,
		targetID, sourceID,
	); err != nil {
		slog.Error("clone_config 复制日志源失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("复制日志源失败: %w", err)
	}

	// 配置级通知规则
	type ruleRow struct {
		event      string
		enabled    int64
		channelIDs string
		template   string
	}
	rrows, err := tx.Query(
		`SELECT event,enabled,channel_ids,template FROM notify_rules WHERE config_id=? ORDER BY rowid`,
		sourceID)
	if err != nil {
		slog.Error("clone_config 查询通知规则失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("读取通知规则失败: %w", err)
	}
	var rules []ruleRow
	for rrows.Next() {
		var r ruleRow
		if err := rrows.Scan(&r.event, &r.enabled, &r.channelIDs, &r.template); err != nil {
			rrows.Close()
			return nil, fmt.Errorf("读取通知规则失败: %w", err)
		}
		rules = append(rules, r)
	}
	if err := rrows.Err(); err != nil {
		rrows.Close()
		return nil, fmt.Errorf("读取通知规则失败: %w", err)
	}
	rrows.Close()
	for _, r := range rules {
		if _, err := tx.Exec(
			`INSERT INTO notify_rules (id,config_id,event,enabled,channel_ids,template,created_at,updated_at)
			 VALUES (?,?,?,?,?,?,?,?)`,
			newID(), targetID, r.event, r.enabled, r.channelIDs, r.template, ts, ts,
		); err != nil {
			slog.Error("clone_config 复制通知规则失败", "source", sourceID, "err", err)
			return nil, fmt.Errorf("复制通知规则失败: %w", err)
		}
	}

	cloned, err := scanConfig(tx.QueryRow(
		`SELECT id,name,color,group_name,project_dir,build_goal,pom_path,artifact_glob,artifact_path,
		 remote_path,backup,max_parallel,before,after,health_cmd,log_path,hook_url,skip_tests,
		 build_threads,build_modules,build_type,build_cache,build_offline,build_options,plugin_steps,
		 git_enabled,git_remote,git_branch,git_allow_branch_override,git_timeout_sec,created_at,updated_at
		 FROM deploy_configs WHERE id=?`, targetID))
	if err != nil {
		return nil, fmt.Errorf("读取克隆后的配置失败: %w", err)
	}

	if err := tx.Commit(); err != nil {
		slog.Error("clone_config 提交失败", "source", sourceID, "err", err)
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	slog.Info("已克隆部署配置", "source", sourceID, "new", targetID, "name", newName)
	return &cloned, nil
}
