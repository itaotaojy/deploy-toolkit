// Package cli dtk 控制台工具的命令实现：service 管理（安装/卸载/启停/状态/日志/服务宿主）
// 与 run（前台无头模式）。cmd/dtk 与 cmd/toolkit（GUI 提权入口）共用。
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"deploy-toolkit-go/internal/appinit"
	"deploy-toolkit-go/internal/instance"
	"deploy-toolkit-go/internal/servicehost"
	"deploy-toolkit-go/internal/updater"
	"deploy-toolkit-go/internal/winservice"
)

// Main 执行控制台命令并返回进程退出码。
// 退出码约定：0 成功；1 一般失败；2 用法错误；3 服务已存在/未安装；5 需要管理员权限。
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "service":
		return cmdService(args[1:], stdout, stderr)
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "plugin":
		return cmdPlugin(args[1:], stdout, stderr)
	case "notify":
		return cmdNotify(args[1:], stdout, stderr)
	case "build":
		return cmdBuild(args[1:], stdout, stderr)
	case "bot":
		return cmdBot(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "未知命令：%s\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `用法：dtk <命令> [选项]

命令：
  service install [--data-dir D] [--account LocalSystem|LocalService|DOMAIN\user]
                  [--start delayed|auto|manual] [--migrate] [--no-start]
                  安装并启动 Windows 服务（需管理员）
  service uninstall [--purge --yes] [--data-dir D]
                  停止并删除服务（默认保留数据目录）
  service start | stop | restart
                  启动 / 停止 / 重启服务
  service status [--json]
                  查看服务状态与就绪信息
  service logs [--tail N] [--event]
                  查看服务日志末尾 / Windows 事件日志
  service set-start <delayed|auto|manual>
                  修改启动类型
  service run [--data-dir D]
                  作为 Windows 服务进程运行（由 SCM 调用）
  service apply-pending [--data-dir D] --wait-pid N
                  等待进程退出后替换程序并重启服务（升级 helper）
  run [--data-dir D]
                  在当前控制台以无头方式运行（调试用）
  plugin <子命令>
                  插件开发与市场：init/dev/pack/publish/update-index/search/info/install/list/upgrade/remove/enable/disable/rollback
                  （dtk plugin help 查看详细用法）
  notify <子命令>
                  通知管理：channels/rules/logs/test（dtk notify help 查看详细用法）
  build <子命令>
                  构建辅助：detect/toolchains（dtk build help 查看详细用法）
  bot <子命令>
                  远程打包机器人：list/enable/disable/test/logs（dtk bot help 查看详细用法）`)
}

func cmdService(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "install":
		return cmdInstall(args[1:], stdout, stderr)
	case "uninstall":
		return cmdUninstall(args[1:], stdout, stderr)
	case "start":
		return cmdControl("start", args[1:], stdout, stderr)
	case "stop":
		return cmdControl("stop", args[1:], stdout, stderr)
	case "restart":
		return cmdControl("restart", args[1:], stdout, stderr)
	case "status":
		return cmdStatus(args[1:], stdout, stderr)
	case "logs":
		return cmdLogs(args[1:], stdout, stderr)
	case "set-start":
		return cmdSetStart(args[1:], stdout, stderr)
	case "run":
		return cmdServiceRun(args[1:], stdout, stderr)
	case "apply-pending":
		return cmdApplyPending(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "未知 service 子命令：%s\n", args[0])
		return 2
	}
}

func errCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, winservice.ErrAlreadyInstalled), errors.Is(err, winservice.ErrNotInstalled):
		return 3
	case errors.Is(err, winservice.ErrNotAdmin):
		return 5
	default:
		return 1
	}
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dtk service "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("install", stderr)
	dataDir := fs.String("data-dir", "", "服务数据目录（默认 C:\\ProgramData\\DeployToolkit）")
	account := fs.String("account", "LocalSystem", "运行账户：LocalSystem | LocalService | DOMAIN\\user")
	password := fs.String("password", "", "自定义账户密码（仅用于创建服务，不落盘）")
	startKind := fs.String("start", "delayed", "启动类型：delayed | auto | manual")
	migrate := fs.Bool("migrate", false, "安装时迁移当前桌面数据")
	allowBusy := fs.Bool("allow-busy", false, "迁移时忽略源目录被占用（GUI 自身触发安装时使用）")
	noStart := fs.Bool("no-start", false, "安装后不启动服务")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	if !winservice.IsAdmin() {
		fmt.Fprintln(stderr, winservice.ErrNotAdmin)
		return 5
	}
	dest := appinit.ResolveServiceDataDir(*dataDir)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		fmt.Fprintf(stderr, "创建数据目录失败 %s: %v\n", dest, err)
		return 1
	}
	applyDirACL(dest, false)

	if *migrate {
		res, err := appinit.MigrateFrom(appinit.DesktopDataDir(), dest, *allowBusy)
		if err != nil {
			fmt.Fprintln(stderr, "迁移数据失败:", err)
			return 1
		}
		if res.AlreadyMigrated {
			fmt.Fprintln(stdout, "目标数据目录已有数据库，跳过迁移（保留现有数据）")
		} else {
			fmt.Fprintf(stdout, "已迁移 %d 个文件到 %s（原数据未删除）\n", len(res.Copied), dest)
			if len(res.Skipped) > 0 {
				fmt.Fprintf(stdout, "跳过 %d 个文件：%s\n", len(res.Skipped), strings.Join(res.Skipped, ", "))
			}
		}
	}
	if _, err := appinit.WriteDefaultConfig(dest); err != nil {
		fmt.Fprintf(stderr, "写入 config.yaml 失败: %v\n", err)
		return 1
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "定位当前可执行文件失败: %v\n", err)
		return 1
	}
	err = winservice.Install(winservice.InstallOptions{
		Exe:       exe,
		DataDir:   dest,
		StartType: *startKind,
		Account:   *account,
		Password:  *password,
		NoStart:   *noStart,
	})
	if err != nil {
		code := errCode(err)
		if errors.Is(err, winservice.ErrAlreadyInstalled) {
			st, _ := winservice.Query()
			fmt.Fprintf(stderr, "已安装 %s 服务（状态：%s）。如需重装请先卸载或使用重启/升级\n", winservice.ServiceName, winservice.StateText(st.State))
		} else {
			fmt.Fprintln(stderr, "安装服务失败:", err)
		}
		return code
	}

	if !*noStart {
		if !waitReady(dest, 30*time.Second) {
			fmt.Fprintln(stderr, "服务已安装并启动，但 30 秒内未就绪。最近日志：")
			for _, l := range appinit.LastLogLines(dest, 20) {
				fmt.Fprintln(stderr, "  "+l)
			}
			fmt.Fprintln(stderr, "排查建议：检查数据目录权限 / config.yaml / 是否被其他进程占用；也可查看 Windows 事件日志（来源 DeployToolkit）。")
			return 1
		}
	}

	st, _ := winservice.Query()
	fmt.Fprintln(stdout, "Deploy Toolkit 服务安装成功")
	fmt.Fprintf(stdout, "  服务名：%s（%s）\n", winservice.ServiceName, winservice.StateText(st.State))
	fmt.Fprintf(stdout, "  启动类型：%s\n", winservice.StartTypeText(st.StartType))
	fmt.Fprintf(stdout, "  运行账户：%s\n", st.Account)
	fmt.Fprintf(stdout, "  数据目录：%s\n", dest)
	fmt.Fprintf(stdout, "  配置文件：%s\n", dest+string(os.PathSeparator)+appinit.ConfigFileName)
	fmt.Fprintf(stdout, "  日志路径：%s\n", dest+string(os.PathSeparator)+"logs"+string(os.PathSeparator)+"dtk.log")
	return 0
}

// waitReady 轮询等待服务进入 running 且 service.ready 的 PID 与服务进程一致。
func waitReady(dataDir string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if st, err := winservice.Query(); err == nil && st.State == "running" {
			if r := instance.ReadReady(dataDir); r != nil && (st.PID == 0 || uint32(r.PID) == st.PID) {
				return true
			}
		}
		if time.Now().After(deadline) {
			// 服务可能很快又被 SCM 重启：再确认一次 ready 文件
			return instance.ReadReady(dataDir) != nil
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func cmdUninstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("uninstall", stderr)
	purge := fs.Bool("purge", false, "同时删除数据目录")
	yes := fs.Bool("yes", false, "确认删除数据目录（与 --purge 搭配）")
	dataDir := fs.String("data-dir", "", "服务数据目录（--purge 时删除该目录）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	if !winservice.IsAdmin() {
		fmt.Fprintln(stderr, winservice.ErrNotAdmin)
		return 5
	}
	if *purge && !*yes {
		fmt.Fprintln(stderr, "删除数据目录需要同时传入 --yes 确认")
		return 2
	}
	dest := appinit.ResolveServiceDataDir(*dataDir)
	if err := winservice.Uninstall(); err != nil {
		fmt.Fprintln(stderr, "卸载服务失败:", err)
		return errCode(err)
	}
	fmt.Fprintln(stdout, "Deploy Toolkit 服务已卸载")
	if *purge {
		if err := os.RemoveAll(dest); err != nil {
			fmt.Fprintf(stderr, "删除数据目录失败 %s: %v\n", dest, err)
			return 1
		}
		fmt.Fprintf(stdout, "已删除数据目录：%s\n", dest)
	} else {
		fmt.Fprintf(stdout, "数据目录已保留：%s\n", dest)
	}
	return 0
}

func cmdControl(action string, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet(action, stderr)
	timeout := fs.Duration("timeout", 30*time.Second, "等待状态变更的超时时间")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	if !winservice.IsAdmin() {
		fmt.Fprintln(stderr, winservice.ErrNotAdmin)
		return 5
	}
	var err error
	switch action {
	case "start":
		err = winservice.Start(*timeout)
	case "stop":
		err = winservice.Stop(*timeout)
	case "restart":
		err = winservice.Restart(*timeout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s服务失败: %v\n", actionText(action), err)
		return errCode(err)
	}
	st, _ := winservice.Query()
	fmt.Fprintf(stdout, "服务%s成功，当前状态：%s\n", actionText(action), winservice.StateText(st.State))
	return 0
}

func actionText(action string) string {
	switch action {
	case "start":
		return "启动"
	case "stop":
		return "停止"
	case "restart":
		return "重启"
	}
	return action
}

// ServiceStatus 汇总服务状态与 ready 信息（委托 winservice.QueryFullStatus）。
func ServiceStatus(dataDirFlag string) winservice.FullStatus {
	return winservice.QueryFullStatus(dataDirFlag)
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("status", stderr)
	asJSON := fs.Bool("json", false, "输出 JSON")
	dataDir := fs.String("data-dir", "", "服务数据目录（默认从服务配置解析）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	st := ServiceStatus(*dataDir)
	if *asJSON {
		out, _ := json.Marshal(st)
		fmt.Fprintln(stdout, string(out))
		return 0
	}
	fmt.Fprintf(stdout, "服务：%s（%s）\n", st.Service, winservice.StateText(st.State))
	fmt.Fprintf(stdout, "启动类型：%s\n", winservice.StartTypeText(st.StartType))
	fmt.Fprintf(stdout, "运行账户：%s\n", st.Account)
	fmt.Fprintf(stdout, "数据目录：%s\n", st.DataDir)
	if st.PID != 0 {
		fmt.Fprintf(stdout, "进程 PID：%d\n", st.PID)
	}
	if st.Ready {
		fmt.Fprintf(stdout, "就绪信息：是（版本 %s，启动于 %s）\n", st.Version, st.StartedAt)
	} else if st.State == "running" {
		fmt.Fprintln(stdout, "就绪信息：否（service.ready 缺失或尚未写入）")
	}
	if st.Error != "" {
		fmt.Fprintf(stdout, "查询错误：%s\n", st.Error)
	}
	return 0
}

func cmdLogs(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("logs", stderr)
	tail := fs.Int("tail", 100, "输出末尾行数")
	event := fs.Bool("event", false, "输出 Windows 事件日志")
	dataDir := fs.String("data-dir", "", "服务数据目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *event {
		text, err := queryEventLog(*tail)
		if err != nil {
			fmt.Fprintln(stderr, "读取事件日志失败:", err)
			return 1
		}
		fmt.Fprint(stdout, text)
		return 0
	}
	dir := appinit.ResolveServiceDataDir(*dataDir)
	if st, err := winservice.Query(); err == nil && st.DataDir != "" {
		dir = st.DataDir
	}
	path := dir + string(os.PathSeparator) + "logs" + string(os.PathSeparator) + "dtk.log"
	lines, err := tailFile(path, *tail)
	if err != nil {
		fmt.Fprintf(stderr, "读取日志失败 %s: %v\n", path, err)
		return 1
	}
	for _, l := range lines {
		fmt.Fprintln(stdout, l)
	}
	return 0
}

func cmdSetStart(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "用法：dtk service set-start <delayed|auto|manual>")
		return 2
	}
	kind := winservice.NormalizeStartType(args[0])
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	if !winservice.IsAdmin() {
		fmt.Fprintln(stderr, winservice.ErrNotAdmin)
		return 5
	}
	if err := winservice.SetStartType(kind); err != nil {
		fmt.Fprintln(stderr, "修改启动类型失败:", err)
		return errCode(err)
	}
	fmt.Fprintf(stdout, "启动类型已设置为：%s\n", winservice.StartTypeText(kind))
	return 0
}

func cmdServiceRun(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("run", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !winservice.Supported() {
		fmt.Fprintln(stderr, winservice.ErrUnsupported)
		return 1
	}
	if err := servicehost.Run(*dataDir); err != nil {
		fmt.Fprintln(stderr, "服务运行失败:", err)
		return 1
	}
	return 0
}

// cmdRun 在当前控制台以无头方式运行核心（不注册服务，Ctrl+C 优雅退出），用于调试服务模式。
func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dtk run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "数据目录（默认服务数据目录）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	core, err := appinit.Init(appinit.Options{DataDir: *dataDir, ServiceMode: true, Owner: instance.OwnerService})
	if err != nil {
		fmt.Fprintln(stderr, "启动失败:", err)
		return 1
	}
	fmt.Fprintf(stdout, "无头模式运行中（数据目录 %s），按 Ctrl+C 优雅退出…\n", core.DataDir)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	fmt.Fprintln(stdout, "收到退出信号，正在优雅停机…")
	core.Shutdown(servicehost.ShutdownTimeout)
	fmt.Fprintln(stdout, "已停止")
	return 0
}

// cmdApplyPending 升级 helper：等待目标进程退出 → 替换 exe → 重启服务。
func cmdApplyPending(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("apply-pending", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	waitPID := fs.Int("wait-pid", 0, "等待该 PID 的进程退出")
	target := fs.String("target", "", "被替换的目标 exe（默认取 pending-update.json 中记录的路径）")
	noStart := fs.Bool("no-start", false, "替换后不自动启动服务")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dataDir == "" {
		fmt.Fprintln(stderr, "缺少 --data-dir")
		return 2
	}
	if *waitPID > 0 {
		deadline := time.Now().Add(120 * time.Second)
		for instance.ProcessAlive(*waitPID) {
			if time.Now().After(deadline) {
				fmt.Fprintf(stderr, "等待进程 %d 退出超时\n", *waitPID)
				return 1
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	p := updater.ReadPendingUpdate(*dataDir)
	if p == nil {
		fmt.Fprintln(stdout, "没有待应用的更新（pending-update.json 不存在）")
		return 0
	}
	targetExe := *target
	if targetExe == "" {
		targetExe = p.TargetExe
	}
	if targetExe == "" {
		targetExe = os.Args[0]
	}
	if err := updater.ReplaceExe(targetExe, p.NewExe); err != nil {
		fmt.Fprintln(stderr, "替换程序失败:", err)
		return 1
	}
	updater.ClearPendingUpdate(*dataDir)
	fmt.Fprintf(stdout, "已替换程序：%s → %s\n", p.NewExe, targetExe)
	if !*noStart && winservice.Supported() {
		if err := winservice.Start(30 * time.Second); err != nil {
			fmt.Fprintln(stderr, "服务重启失败，请手动执行 dtk service start:", err)
			return 1
		}
		fmt.Fprintln(stdout, "服务已重新启动")
	}
	return 0
}

// tailFile 读取文件末尾 maxLines 行（从末尾按块倒读，避免大文件整体加载；这里日志文件较小，直接整体读取更简单）。
func tailFile(path string, maxLines int) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, nil
}
