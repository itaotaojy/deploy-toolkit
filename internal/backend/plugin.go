package backend

import (
	"context"
	"errors"
	"time"

	"deploy-toolkit-go/internal/events"
	"deploy-toolkit-go/internal/plugin"
	"deploy-toolkit-go/internal/updater"
)

// pluginManager 构造插件管理器（索引源优先取设置项 plugin_registry，其次环境变量/默认地址）。
func (b *Backend) pluginManager() *plugin.Manager {
	m := plugin.NewManager(plugin.Options{
		DataDir:        b.Deps.DataDir,
		ToolkitVersion: updater.Version,
		Registry:       b.settingString("plugin_registry"),
		OfficialKeys:   plugin.DefaultOfficialKeys(),
	})
	m.SetStore(b.Deps.Store)
	return m
}

func (b *Backend) pluginRefreshIndex(force bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mgr := b.pluginManager()
	idx, meta, err := mgr.LoadIndex(ctx, force)
	ev := events.PluginIndexUpdated{FetchedAt: meta.FetchedAt, FromCache: meta.FromCache, Stale: meta.Stale}
	if idx != nil {
		ev.Count = len(idx.Plugins)
	}
	if err != nil {
		ev.ErrorText = err.Error()
		ev.Stale = true
	}
	b.Deps.Evt <- ev
}

func (b *Backend) pluginPlan(c *events.PluginPlanCmd) {
	mgr := b.pluginManager()
	plan, err := mgr.PlanInstall(plugin.InstallRequest{Name: c.Name, Version: c.Version, LocalPath: c.LocalPath, Force: c.Force})
	if err != nil {
		b.Deps.Evt <- events.PluginPlanResult{ErrorText: err.Error()}
		return
	}
	b.Deps.Evt <- events.PluginPlanResult{Plan: plan}
}

func (b *Backend) pluginInstall(c *events.PluginInstallCmd) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	mgr := b.pluginManager()
	rec, err := mgr.Install(ctx, plugin.InstallRequest{Name: c.Name, Version: c.Version, LocalPath: c.LocalPath, Force: c.Force})
	if err != nil {
		name := c.Name
		if name == "" {
			name = c.LocalPath
		}
		b.Deps.Evt <- events.PluginOpResult{Op: "install", Name: name, Version: c.Version, OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.PluginOpResult{Op: "install", Name: rec.Name, Version: rec.Version, OK: true, Message: rec.Name + "@" + rec.Version + " 已安装"}
}

func (b *Backend) pluginUpgrade(c *events.PluginUpgradeCmd) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	mgr := b.pluginManager()
	rec, err := mgr.Upgrade(ctx, c.Name)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, plugin.ErrNoUpgrade) {
			msg = "已是最新版本"
		}
		b.Deps.Evt <- events.PluginOpResult{Op: "upgrade", Name: c.Name, OK: false, Message: msg}
		return
	}
	b.Deps.Evt <- events.PluginOpResult{Op: "upgrade", Name: rec.Name, Version: rec.Version, OK: true, Message: rec.Name + " 已升级到 " + rec.Version}
}

func (b *Backend) pluginRemove(c *events.PluginRemoveCmd) {
	mgr := b.pluginManager()
	err := mgr.Remove(c.Name, c.Force)
	if err != nil {
		var refErr *plugin.RefError
		if errors.As(err, &refErr) {
			b.Deps.Evt <- events.PluginRemoveBlocked{Name: refErr.Name, Message: refErr.Error(), Refs: refErr.Refs}
			return
		}
		b.Deps.Evt <- events.PluginOpResult{Op: "remove", Name: c.Name, OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.PluginOpResult{Op: "remove", Name: c.Name, OK: true, Message: "插件 " + c.Name + " 已卸载"}
}

func (b *Backend) pluginSetEnabled(c *events.PluginSetEnabledCmd) {
	mgr := b.pluginManager()
	ver, err := mgr.SetEnabled(c.Name, c.Enabled)
	op := "disable"
	okMsg := "已禁用插件 " + c.Name
	if c.Enabled {
		op = "enable"
		okMsg = "已启用插件 " + c.Name
	}
	if err != nil {
		b.Deps.Evt <- events.PluginOpResult{Op: op, Name: c.Name, OK: false, Message: err.Error()}
		return
	}
	b.Deps.Evt <- events.PluginOpResult{Op: op, Name: c.Name, Version: ver, OK: true, Message: okMsg}
}
