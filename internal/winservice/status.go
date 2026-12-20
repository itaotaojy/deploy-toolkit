package winservice

import (
	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/svcdir"
)

// FullStatus 服务状态 + service.ready 就绪信息的聚合结果（CLI status --json 与 GUI 共用）。
type FullStatus struct {
	Service   string `json:"service"`
	State     string `json:"state"`
	StartType string `json:"start_type"`
	Account   string `json:"account"`
	PID       uint32 `json:"pid"`
	Version   string `json:"version"`
	DataDir   string `json:"data_dir"`
	Ready     bool   `json:"ready"`
	StartedAt string `json:"started_at"`
	Error     string `json:"error,omitempty"`
}

// QueryFullStatus 查询服务状态并读取数据目录下的 service.ready（仅当 PID 与服务进程一致时视为就绪）。
// dataDirFlag 为空时依次回退：服务命令行中的 --data-dir → 默认目录 config.yaml → 默认服务目录。
func QueryFullStatus(dataDirFlag string) FullStatus {
	out := FullStatus{Service: ServiceName, State: "unknown", StartType: "unknown", Account: "unknown"}
	st, err := Query()
	if err != nil {
		out.Error = err.Error()
	}
	out.State = st.State
	out.StartType = st.StartType
	out.Account = st.Account
	out.PID = st.PID

	dir := st.DataDir
	if dir == "" {
		dir = svcdir.ResolveService(dataDirFlag)
	}
	out.DataDir = dir
	if st.State == "running" {
		if r := instance.ReadReady(dir); r != nil && (st.PID == 0 || uint32(r.PID) == st.PID) {
			out.Ready = true
			out.Version = r.Version
			out.StartedAt = r.StartedAt
		}
	}
	return out
}
