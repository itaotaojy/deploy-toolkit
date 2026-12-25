// 诊断开关：仅在设置环境变量 DTK_PPROF=1 时开启本地 pprof HTTP 服务，
// 用于排查 UI 空转 / 高 CPU 场景。默认不监听任何端口。
package main

import (
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
)

// startPprofIfEnabled 按需启动仅监听回环地址的 pprof 服务（含 /debug/pprof/profile、/goroutine、/heap）。
// 地址默认 127.0.0.1:6061，可用 DTK_PPROF_ADDR 覆盖。
func startPprofIfEnabled() {
	if os.Getenv("DTK_PPROF") != "1" {
		return
	}
	addr := os.Getenv("DTK_PPROF_ADDR")
	if addr == "" {
		addr = "127.0.0.1:6061"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	go func() {
		slog.Info("pprof 已开启", "addr", addr, "gomaxprocs", runtime.GOMAXPROCS(0))
		if err := http.ListenAndServe(addr, mux); err != nil {
			slog.Error("pprof 服务退出", "err", err)
		}
	}()
}
