//go:build windows

package jobs

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const winStillActive = 259 // STILL_ACTIVE

// processAlive 探测 pid 是否存活（Windows：直调 Win32 OpenProcess + GetExitCodeProcess，
// 零子进程开销，替代耗时的 tasklist.exe）。探测失败按「不存活」处理——宁可漏杀不错杀。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}

// processStartedWithin 校验 pid 的进程创建时间落在 [t−容差, t+容差] 窗口内
//（pid 复用加固）：我们的残留进程诞生于 RecordPid 记录 pid 的那一刻（容差
// 覆盖调度延迟与时间戳抖动）；被复用撞上的无关进程诞生于记录之后。
//
// 实现：OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION) + GetProcessTimes 取
// 创建时刻。打不开进程（权限/已死）按 false 处理——宁可漏杀不错杀，与
// processAlive 同一保守口径。
func processStartedWithin(pid int, t time.Time) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return false
	}
	// Filetime.Nanoseconds() 已归一为「自 1970-01-01 的纳秒」（x/sys 的口径，
	// epoch 差与 100ns→ns 换算它内部都做了）——直接与 t.UnixNano() 比。
	created := creation.Nanoseconds()
	return created >= t.Add(-pidTimeTolerance).UnixNano() &&
		created <= t.Add(pidTimeTolerance).UnixNano()
}

// killPidTree 树杀一个 pid（Windows：taskkill /T——孤儿进程已是「父进程死了」
// 的，taskkill 按当前父子关系杀它和它的子树）。
func killPidTree(pid int) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := kill.Run(); err != nil {
		// 退回单杀（进程可能已无子树）
		fallback := exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid))
		fallback.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return fallback.Run()
	}
	return nil
}
