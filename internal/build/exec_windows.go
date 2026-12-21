//go:build windows

package build

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNoWindow        = 0x08000000
	createNewProcessGroup = 0x00000200
)

func osStat(dir string) (os.FileInfo, error) { return os.Stat(dir) }

func applySysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}
}

// Job Object 管理：每个外部工具进程启动后加入一个独立 Job（KILL_ON_JOB_CLOSE）。
// 为什么不用 taskkill /T 作为唯一手段：构建进程链通常是 cmd.exe → mvnd.cmd/mvn.cmd → java.exe，
// 父进程一旦先退出，孙进程会被系统重新挂靠，taskkill /T 可能杀不干净，残留的 java 会继续占着
// stdout 管道输出（曾导致停止后日志仍不断刷新、流水线永远不结束）。
// 加入 Job 后，TerminateJobObject / 关闭 Job 句柄即可把整棵进程树一起终结。
var (
	jobMu sync.Mutex
	jobs  = map[int]windows.Handle{} // key: 直接子进程 PID
)

// createKillOnCloseJob 创建带 KILL_ON_JOB_CLOSE 限制的匿名 Job Object。
func createKillOnCloseJob() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

// attachProcessJob 把刚启动的子进程放进 Job；之后它派生的所有子孙进程会自动继承 Job 归属。
// 失败（例如系统不允许嵌套 Job）时静默降级，killProcess 会回退到 taskkill /T /F。
func attachProcessJob(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	job, err := createKillOnCloseJob()
	if err != nil {
		return
	}
	proc, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	jobMu.Lock()
	jobs[cmd.Process.Pid] = job
	jobMu.Unlock()
}

// releaseProcessJob 正常结束后释放 Job 句柄：KILL_ON_JOB_CLOSE 会顺带清理仍留在 Job 里的残留孙进程。
func releaseProcessJob(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	jobMu.Lock()
	job := jobs[pid]
	delete(jobs, pid)
	jobMu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

// killProcess 终止子进程及其整棵进程树：
// 优先 TerminateJobObject 整组强杀；没有成功加入 Job 时回退 taskkill /T /F + 单进程 Kill。
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	jobMu.Lock()
	job := jobs[pid]
	delete(jobs, pid)
	jobMu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		return nil
	}
	tk := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	tk.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = tk.Run()
	return cmd.Process.Kill()
}
