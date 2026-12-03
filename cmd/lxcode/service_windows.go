//go:build windows

// service_windows.go 实现 Windows 服务（SCM）形态：--serve 在服务上下文里
// 运行时，日志落文件（服务无 stdout），Stop/Shutdown 控制命令转成 ctx 取消
// （优雅停机：断 WS 连接 → Shutdown 等收尾）。
// 这是参考项目 OpenRC 服务（/etc/init.d/myt-agent）的 Windows 等价物。
package main

import (
	"context"
	"log"
	"net"
	"time"

	"golang.org/x/sys/windows/svc"
)

// serviceName 与 install.ps1 里 sc create 的名字一致（改要两处同步）。
const serviceName = "lxcode"

// isWindowsService 报告当前进程是否由 SCM 启动（服务形态 vs 控制台形态）。
func isWindowsService() bool {
	ok, err := svc.IsWindowsService()
	return err == nil && ok
}

// harnessService 实现 svc.Handler：Start 时装配并运行后端，Stop 时取消 ctx。
type harnessService struct {
	path, addr, sessionsDir string
}

func (m *harnessService) Execute(args []string, reqs <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	// 日志先行：服务进程 stdout 是无效句柄，任何 Printf 都要落文件
	if err := setupFileLogging(programDataRoot()); err != nil {
		// 目录都建不了——把错误塞进事件日志（SCM 管理器能看到）再退
		log.Printf("日志初始化失败（继续运行，日志不可用）: %v", err)
	}
	log.Printf("服务启动: 配置=%s 地址=%s", m.path, m.addr)

	const accepts = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- runServe(ctx, m.path, m.addr, m.sessionsDir)
	}()

	// 装配窗口探活（StartPending 期间）：runServe 端口绑定成功即真实就绪。
	// 探到监听后才上报 Running——否则装配失败（端口被占/SQLite BUSY/坏配置）
	// 时 SCM 会显示 RUNNING 而 7789 无监听（「假 Running」事故，2026-12）。
	deadline := time.Now().Add(30 * time.Second)
	for {
		if conn, err := net.DialTimeout("tcp", m.addr, time.Second); err == nil {
			conn.Close()
			break
		} else if time.Now().After(deadline) {
			log.Printf("后端装配超时（%s 未监听）——判启动失败", m.addr)
			return false, 1
		}
		select {
		case err := <-errCh:
			// runServe 先退（装配失败：端口被占/存储初始化失败等）：
			// 立即落日志 + 以失败退出码返回 → 进程退出，SCM 的崩溃自动重启
			// （failure actions restart/5000）接管，而不是假 Running 空转。
			// x/sys 的 Execute 返回值即退出码（svcSpecific=true 时写成
			// ServiceSpecificExitCode，SCM 事件日志可见；无需手动 SetExitStatus）。
			log.Printf("后端启动失败: %v", err)
			return false, 1
		case <-time.After(200 * time.Millisecond):
		}
	}

	status <- svc.Status{State: svc.Running, Accepts: accepts}
	for req := range reqs {
		switch req.Cmd {
		case svc.Interrogate:
			status <- req.CurrentStatus
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending, WaitHint: 15000}
			cancel()
			if err := <-errCh; err != nil {
				log.Printf("后端退出: %v", err)
			}
			return false, 0
		}
	}
	return false, 0
}

// runAsService 是服务形态入口（main 检测到 SCM 上下文后调用）。
func runAsService(path, addr, sessionsDir string) error {
	return svc.Run(serviceName, &harnessService{path: path, addr: addr, sessionsDir: sessionsDir})
}
