// lxcode 入口：--serve 后端（控制台或 Windows 服务）/ --probe 验收 /
// 默认 CLI 客户端。桌面壳（Electron）经 WS 协议接入，与本 CLI 同权。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/moyunteng/lxcode/internal/cli"
	"github.com/moyunteng/lxcode/internal/wsclient"
)

// version 是应用版本号。唯一版本源是 shell/package.json（electron-builder
// 原生读它出安装包名），scripts/build.mjs 构建时经 -ldflags 烙进来；
// 开发形态（dev.mjs 无烙印）显示 "dev"。更新 manifest 用同一版本号。
var version = "dev"

func main() {
	configPath := flag.String("config", "", "配置路径（--serve：后端读；默认 ./config/models.json，不存在则 %ProgramData%\\lxcode\\config\\models.json；或环境变量 LXCODE_CONFIG）")
	serve := flag.Bool("serve", false, "后端模式：独立运行 WS JSON-RPC 服务（注册表 + 会话运行时 + 工具循环）；服务上下文里自动切 Windows 服务形态")
	probe := flag.Bool("probe", false, "验收模式：对运行中的后端做协议级检查（装机/升级脚本的健康验收面）")
	addr := flag.String("addr", "127.0.0.1:7789", "后端监听地址（--serve/--probe）/ 连接地址（客户端，或 --backend）")
	backendAddr := flag.String("backend", "", "客户端连接的后端地址（默认取 --addr）")
	token := flag.String("token", "", "远程访问凭证（后端 remote.json 启用 token 门时必带；缺省读环境变量 LXCODE_TOKEN）")
	sessionsDir := flag.String("sessions", "", "会话存储目录（默认 <config 上级>/sessions，或环境变量 LXCODE_SESSIONS）")
	stdinWatch := flag.Bool("stdin-watch", false, "监视 stdin：EOF 即优雅退出（桌面壳拉起子进程时用——壳被强杀时管道断开，后端不留孤儿；服务形态忽略此标志）")
	showVersion := flag.Bool("version", false, "打印版本号并退出（构建时烙入，dev 构建显示 dev）")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	if err := ensureRunnable(*serve, *probe); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}

	// token flag 为空时读环境变量兜底（macOS 侧 shell 里 export 更方便）
	if *token == "" {
		if v, ok := os.LookupEnv("LXCODE_TOKEN"); ok {
			*token = v
		}
	}

	if *probe {
		probeMain(*addr, *token)
		return
	}

	if *serve {
		path := resolveConfigPath(*configPath)
		sdir := resolveSessionsDir(*sessionsDir, path)

		// 服务形态（SCM 启动）：Stop → ctx 取消 → 优雅退出
		if isWindowsService() {
			if err := runAsService(path, *addr, sdir); err != nil {
				fmt.Fprintf(os.Stderr, "服务运行失败: %v\n", err)
				os.Exit(1)
			}
			return
		}

		// 控制台/桌面壳 sidecar 形态：启用轮转文件日志（MultiWriter stderr+文件，让 logs.tail 可用）
		_ = setupFileLogging(filepath.Dir(sdir))

		// 控制台形态：Ctrl+C → ctx 取消 → 优雅退出
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if *stdinWatch {
			// 宿主退出监视：stdin 管道 EOF（壳被强杀时 OS 关闭句柄）→ 派生 ctx
			// 取消 → 优雅退出。等价于 Job Object KILL_ON_JOB_CLOSE 的孤儿兜底，
			// 但零原生模块（Electron 主进程没有 Win32 API 面）。
			//
			// 注意：后端不参与应用内更新（2026-12 重构拍板）——更新替换由壳
			// 排程的独立 bat 完成（shell/src/apply-update.ts），bat 按 PID 等
			// 壳与后端退出后动手；本进程在 EOF 后只做优雅收尾，不做任何替换。
			stdinEOF := make(chan struct{})
			ctx, stop = context.WithCancel(ctx)
			defer stop()
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				fmt.Fprintln(os.Stderr, "stdin 已关闭（宿主退出）——优雅收尾")
				close(stdinEOF)
				stop()
			}()
			if err := runServe(ctx, path, *addr, sdir); err != nil {
				// 区分两条退出路：runServe 装配/监听失败 → 非零退出码（监督方
				// 判断失败依据）；EOF 走 ctx cancel、srv.Run 返回 nil → 正常 0。
				fmt.Fprintf(os.Stderr, "后端退出: %v\n", err)
				os.Exit(1)
			}
			return
		}
		if err := runServe(ctx, path, *addr, sdir); err != nil {
			fmt.Fprintf(os.Stderr, "后端退出: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// CLI 客户端
	if *backendAddr == "" {
		*backendAddr = *addr
	}
	be, err := wsclient.DialWithToken(*backendAddr, *token)
	if err != nil {
		fmt.Fprintf(os.Stderr, `连接后端失败: %v

后端进程未运行？先启动它：
  lxcode --serve            # 控制台前台跑
  sc start lxcode           # 已安装的 Windows 服务
若后端监听在其它地址，用 --backend <host:port> 指定；
后端启用远程 token 门时，用 --token <凭证> 或环境变量 LXCODE_TOKEN 提供。
`, err)
		os.Exit(1)
	}
	defer be.Close()

	fmt.Printf("lxcode · /help 查看命令\n")
	if err := cli.New(be).Run(); err != nil {
		fmt.Fprintf(os.Stderr, "CLI 退出: %v\n", err)
		os.Exit(1)
	}
}
