// Package transfer 负责部署配置、主机与命令库的 JSON 导入导出。
//
// 设计说明（Java 视角）：
//   - 导出文件是一个带版本号的 JSON Bundle，类似 Jackson 序列化后的 DTO；
//   - 三类数据可以分别导出为独立文件，也可以在同一个 Bundle 中携带；
//   - 主机凭据不在导出文件中明文落地，导入时可选填写 password/passphrase；
//   - 导入采用“按 ID 优先、其次按名称/地址匹配”的合并策略，不会清空未导入的数据。
package transfer

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/store"
)

// Bundle 导入导出的统一 JSON 容器。
type Bundle struct {
	Version    int         `json:"version"`
	Kind       string      `json:"kind"`
	ExportedAt string      `json:"exported_at,omitempty"`
	Configs    []ConfigDTO `json:"configs,omitempty"`
	Hosts      []HostDTO   `json:"hosts,omitempty"`
	Commands   []string    `json:"commands,omitempty"`
}

// ArtifactTargetDTO 产物目标主机（含独立远程目录）。
type ArtifactTargetDTO struct {
	HostID    string `json:"host_id,omitempty"`
	HostName  string `json:"host_name,omitempty"`
	Address   string `json:"address,omitempty"`
	RemoteDir string `json:"remote_dir,omitempty"`
}

// ArtifactEntryDTO 产物品目，对应 UI 中一个上传产物及其目标主机。
type ArtifactEntryDTO struct {
	ID       string              `json:"id,omitempty"`
	Artifact string              `json:"artifact"`
	AfterCmd string              `json:"after_cmd,omitempty"`
	Enabled  bool                `json:"enabled"`
	Targets  []ArtifactTargetDTO `json:"targets,omitempty"`
}

// LogSourceDTO 配置绑定的远程日志源。
type LogSourceDTO struct {
	HostID   string `json:"host_id,omitempty"`
	HostName string `json:"host_name,omitempty"`
	Address  string `json:"address,omitempty"`
	Path     string `json:"path"`
}

// ConfigDTO 部署配置导出结构；内嵌 DeployConfig 以复用其 JSON 字段。
type ConfigDTO struct {
	model.DeployConfig
	Entries    []ArtifactEntryDTO `json:"entries,omitempty"`
	LogSources []LogSourceDTO     `json:"log_sources,omitempty"`
}

// HostDTO 主机导出结构；内嵌 Host，凭据字段仅用于导入时可选填写，导出不写入。
type HostDTO struct {
	model.Host
	Password   *string `json:"password,omitempty"`
	Passphrase *string `json:"passphrase,omitempty"`
}

// Summary 导入结果汇总，用于界面 toast 与日志展示。
type Summary struct {
	Imported int
	Skipped  int
	Failed   int
	Details  []string
}

func (s *Summary) addDetail(format string, args ...any) {
	s.Details = append(s.Details, fmt.Sprintf(format, args...))
}

// ExportConfigs 导出全部部署配置及其产物品目。
func ExportConfigs(st *store.Store) ([]byte, error) {
	cfgs, err := st.ListConfigs()
	if err != nil {
		return nil, err
	}
	out := make([]ConfigDTO, 0, len(cfgs))
	for _, cfg := range cfgs {
		entries, err := st.EntriesOfConfig(cfg.ID)
		if err != nil {
			slog.Error("导出配置读取产物品目失败", "config", cfg.Name, "err", err)
			return nil, err
		}
		dto := ConfigDTO{DeployConfig: cfg, Entries: make([]ArtifactEntryDTO, 0, len(entries))}
		for _, e := range entries {
			entry := ArtifactEntryDTO{
				ID:       e.ID,
				Artifact: e.Artifact,
				AfterCmd: e.AfterCmd,
				Enabled:  e.Enabled,
				Targets:  make([]ArtifactTargetDTO, 0, len(e.Targets)),
			}
			for _, t := range e.Targets {
				entry.Targets = append(entry.Targets, ArtifactTargetDTO{
					HostID:    t.Host.ID,
					HostName:  t.Host.Name,
					Address:   t.Host.Host,
					RemoteDir: t.RemoteDir,
				})
			}
			dto.Entries = append(dto.Entries, entry)
		}
		if sources, err := st.ListLogSources(cfg.ID); err == nil {
			for _, ls := range sources {
				var hostName, address string
				if h, _ := st.GetHost(ls.HostID); h != nil {
					hostName, address = h.Name, h.Host
				}
				dto.LogSources = append(dto.LogSources, LogSourceDTO{
					HostID:   ls.HostID,
					HostName: hostName,
					Address:  address,
					Path:     ls.Path,
				})
			}
		}
		out = append(out, dto)
	}
	return marshal(Bundle{Version: 1, Kind: "configs", ExportedAt: model.Now(), Configs: out})
}

// ExportHosts 导出全部主机（不含已加密存储的密码/口令）。
func ExportHosts(st *store.Store) ([]byte, error) {
	hosts, err := st.ListHosts()
	if err != nil {
		return nil, err
	}
	out := make([]HostDTO, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, HostDTO{Host: h})
	}
	return marshal(Bundle{Version: 1, Kind: "hosts", ExportedAt: model.Now(), Hosts: out})
}

// ExportCommands 导出命令库全部历史命令。
func ExportCommands(st *store.Store) ([]byte, error) {
	cmds, err := st.ListSavedCommands()
	if err != nil {
		return nil, err
	}
	return marshal(Bundle{Version: 1, Kind: "commands", ExportedAt: model.Now(), Commands: cmds})
}

// ImportConfigs 合并导入部署配置；目标主机按当前主机列表匹配，匹配不到则跳过该目标。
func ImportConfigs(st *store.Store, raw []byte) (Summary, error) {
	var sum Summary
	bundle, err := parseBundle(raw)
	if err != nil {
		return sum, err
	}
	if len(bundle.Configs) == 0 {
		return sum, fmt.Errorf("文件中没有部署配置")
	}

	existing, err := st.ListConfigs()
	if err != nil {
		return sum, err
	}
	nameToID := make(map[string]string, len(existing))
	for _, c := range existing {
		nameToID[strings.ToLower(strings.TrimSpace(c.Name))] = c.ID
	}

	hosts, err := st.ListHosts()
	if err != nil {
		return sum, err
	}
	hostByID, hostByAddr, hostByName := indexHosts(hosts)

	for _, dto := range bundle.Configs {
		cfg := dto.DeployConfig
		if strings.TrimSpace(cfg.Name) == "" {
			sum.Failed++
			sum.addDetail("跳过无名配置")
			continue
		}
		if cfg.ID == "" {
			if id, ok := nameToID[strings.ToLower(strings.TrimSpace(cfg.Name))]; ok {
				cfg.ID = id
			} else {
				cfg.ID = uuid.NewString()
			}
		}
		if cfg.BuildType == "" {
			cfg.BuildType = "maven"
		}
		if cfg.MaxParallel == 0 {
			cfg.MaxParallel = 1
		}

		if err := st.UpsertConfig(&cfg); err != nil {
			sum.Failed++
			sum.addDetail("配置 %s 导入失败: %v", cfg.Name, err)
			continue
		}

		entries := make([]model.ArtifactEntry, 0, len(dto.Entries))
		for _, e := range dto.Entries {
			if strings.TrimSpace(e.Artifact) == "" {
				continue
			}
			entry := model.ArtifactEntry{
				ID:       e.ID,
				Artifact: e.Artifact,
				AfterCmd: e.AfterCmd,
				Enabled:  e.Enabled,
			}
			if entry.ID == "" {
				entry.ID = uuid.NewString()
			}
			for _, t := range e.Targets {
				h := matchHost(hostByID, hostByAddr, hostByName, t.HostID, t.HostName, t.Address)
				if h == nil {
					sum.Skipped++
					sum.addDetail("配置 %s 的目标主机未匹配: %s", cfg.Name, targetLabel(t))
					continue
				}
				entry.Targets = append(entry.Targets, model.HostTarget{Host: *h, RemoteDir: t.RemoteDir})
			}
			entries = append(entries, entry)
		}
		if err := st.SaveArtifactEntries(cfg.ID, entries); err != nil {
			sum.Failed++
			sum.addDetail("配置 %s 产物保存失败: %v", cfg.Name, err)
			continue
		}
		logSources := make([]model.LogSource, 0, len(dto.LogSources))
		for _, ls := range dto.LogSources {
			h := matchHost(hostByID, hostByAddr, hostByName, ls.HostID, ls.HostName, ls.Address)
			if h == nil {
				sum.Skipped++
				sum.addDetail("配置 %s 的日志主机未匹配: %s", cfg.Name, ls.HostName)
				continue
			}
			logSources = append(logSources, model.LogSource{HostID: h.ID, Path: ls.Path})
		}
		if err := st.SaveLogSources(cfg.ID, logSources); err != nil {
			sum.Failed++
			sum.addDetail("配置 %s 日志源保存失败: %v", cfg.Name, err)
			continue
		}
		sum.Imported++
	}
	return sum, nil
}

// ImportHosts 合并导入主机；已存在的主机按 ID 或 名称@地址 更新，不覆盖加密凭据。
func ImportHosts(st *store.Store, raw []byte) (Summary, error) {
	var sum Summary
	bundle, err := parseBundle(raw)
	if err != nil {
		return sum, err
	}
	if len(bundle.Hosts) == 0 {
		return sum, fmt.Errorf("文件中没有主机")
	}

	existing, err := st.ListHosts()
	if err != nil {
		return sum, err
	}
	keyToID := make(map[string]string, len(existing))
	for _, h := range existing {
		keyToID[hostKey(h.Name, h.Host, h.Username)] = h.ID
	}

	for _, dto := range bundle.Hosts {
		h := dto.Host
		if strings.TrimSpace(h.Host) == "" {
			sum.Failed++
			sum.addDetail("跳过缺少地址的主机")
			continue
		}
		if h.ID == "" {
			if id, ok := keyToID[hostKey(h.Name, h.Host, h.Username)]; ok {
				h.ID = id
			} else {
				h.ID = uuid.NewString()
			}
		}
		if h.Port == 0 {
			h.Port = 22
		}
		if h.AuthType == "" {
			h.AuthType = "password"
		}
		if strings.TrimSpace(h.Username) == "" {
			h.Username = "root"
		}
		if err := st.UpsertHost(&h); err != nil {
			sum.Failed++
			sum.addDetail("主机 %s 导入失败: %v", h.Name, err)
			continue
		}
		if dto.Password != nil {
			_ = st.SetPassword(h.ID, dto.Password)
		}
		if dto.Passphrase != nil {
			_ = st.SetPassphrase(h.ID, dto.Passphrase)
		}
		sum.Imported++
	}
	return sum, nil
}

// ImportCommands 合并导入命令库；存储层按命令内容去重并置顶刷新。
func ImportCommands(st *store.Store, raw []byte) (Summary, error) {
	var sum Summary
	bundle, err := parseBundle(raw)
	if err != nil {
		return sum, err
	}
	if len(bundle.Commands) == 0 {
		return sum, fmt.Errorf("文件中没有命令")
	}
	for _, cmd := range bundle.Commands {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			sum.Skipped++
			continue
		}
		if err := st.AddSavedCommand(cmd); err != nil {
			sum.Failed++
			sum.addDetail("命令导入失败: %v", err)
			continue
		}
		sum.Imported++
	}
	return sum, nil
}

func parseBundle(raw []byte) (Bundle, error) {
	var bundle Bundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return bundle, fmt.Errorf("JSON 解析失败: %w", err)
	}
	if bundle.Version != 0 && bundle.Version != 1 {
		return bundle, fmt.Errorf("不支持的文件版本: %d", bundle.Version)
	}
	return bundle, nil
}

func marshal(bundle Bundle) ([]byte, error) {
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	return data, nil
}

func indexHosts(hosts []model.Host) (map[string]model.Host, map[string]model.Host, map[string]model.Host) {
	byID := make(map[string]model.Host, len(hosts))
	byAddr := make(map[string]model.Host, len(hosts))
	byName := make(map[string]model.Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
		byAddr[strings.ToLower(strings.TrimSpace(h.Host))] = h
		byName[strings.ToLower(strings.TrimSpace(h.Name))] = h
	}
	return byID, byAddr, byName
}

func matchHost(byID, byAddr, byName map[string]model.Host, hostID, hostName, address string) *model.Host {
	if hostID != "" {
		if h, ok := byID[hostID]; ok {
			return &h
		}
	}
	if address != "" {
		if h, ok := byAddr[strings.ToLower(strings.TrimSpace(address))]; ok {
			return &h
		}
	}
	if hostName != "" {
		if h, ok := byName[strings.ToLower(strings.TrimSpace(hostName))]; ok {
			return &h
		}
	}
	return nil
}

func hostKey(name, addr, username string) string {
	return strings.ToLower(strings.TrimSpace(name) + "@" + strings.TrimSpace(addr) + "@" + strings.TrimSpace(username))
}

func targetLabel(t ArtifactTargetDTO) string {
	if t.HostName != "" {
		return t.HostName
	}
	if t.Address != "" {
		return t.Address
	}
	return t.HostID
}
