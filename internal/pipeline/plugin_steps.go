package pipeline

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/updater"
)

// NewPluginManager 创建插件管理器（数据目录 + 存储 + 当前程序版本；索引源取默认/环境变量）。
func NewPluginManager(deps *Deps) *plugin.Manager {
	m := plugin.NewManager(plugin.Options{DataDir: deps.DataDir, ToolkitVersion: updater.Version})
	m.SetStore(deps.Store)
	return m
}

// RunPluginSteps 依次执行部署配置中的插件步骤（BUILD 成功后调用；仅打包模式同样调用）。
// 任一步骤失败立即返回错误；成功时记录最近使用时间并输出 outputs。
func RunPluginSteps(deps *Deps, config *model.DeployConfig, runID string, logf func(line string, level events.LogLevel), ctx context.Context) error {
	steps := plugin.ParseStepsJSON(config.PluginSteps)
	if len(steps) == 0 {
		return nil
	}
	mgr := NewPluginManager(deps)
	timeoutMins := deps.settingInt64("plugin_timeout_mins", 30)
	if timeoutMins < 1 {
		timeoutMins = 30
	}
	if timeoutMins > 240 {
		timeoutMins = 240
	}
	timeout := time.Duration(timeoutMins) * time.Minute
	for i, st := range steps {
		label := st.Plugin
		if strings.TrimSpace(st.Version) != "" {
			label += "@" + strings.TrimSpace(st.Version)
		}
		logf(fmt.Sprintf("[PLUGIN] 步骤 #%d %s 开始", i+1, label), events.LevelInfo)
		res, err := mgr.RunStep(ctx, plugin.RunRequest{
			PluginName: st.Plugin,
			Version:    st.Version,
			Inputs:     st.With,
			Workspace:  config.ProjectDir,
			Timeout:    timeout,
			RunID:      runID,
			ConfigName: config.Name,
			Context: map[string]string{
				"configId": config.ID,
				"config":   config.Name,
				"runId":    runID,
				"trigger":  "pipeline",
			},
			Log: func(line string, level int) {
				lv := events.LevelInfo
				switch level {
				case plugin.LogWarn:
					lv = events.LevelWarn
				case plugin.LogError:
					lv = events.LevelError
				}
				logf("[PLUGIN] "+line, lv)
			},
		})
		if err != nil {
			logf(fmt.Sprintf("[PLUGIN] [ERROR] 步骤 #%d %s 失败: %v", i+1, label, err), events.LevelError)
			return fmt.Errorf("插件步骤 #%d %s 失败: %w", i+1, label, err)
		}
		if len(res.Outputs) > 0 {
			keys := make([]string, 0, len(res.Outputs))
			for k := range res.Outputs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+res.Outputs[k])
			}
			logf("[PLUGIN] 输出: "+strings.Join(parts, " "), events.LevelInfo)
		}
		logf(fmt.Sprintf("[PLUGIN] 步骤 #%d %s 完成（%dms）", i+1, res.Name+"@"+res.Version, res.Duration.Milliseconds()), events.LevelInfo)
		_ = deps.Store.TouchPluginUsed(res.Name, res.Version)
	}
	return nil
}
