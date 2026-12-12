// serve.go 实现后端运行：服务/控制台两形态共用的装配流程（配置解析 →
// 存储 → 服务）与注册表周期热加载。服务形态的差异只在"谁来给 ctx 发
// 取消信号"（SCM Stop vs Ctrl+C），装配本身完全一致。
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/jobs"
	"github.com/moyunteng/lxcode/internal/modelcatalog"
	"github.com/moyunteng/lxcode/internal/server"
	"github.com/moyunteng/lxcode/internal/store"
	"github.com/moyunteng/lxcode/internal/tools"
	"github.com/moyunteng/lxcode/internal/websearch"
)

// reloadInterval 是注册表热加载周期。抽成变量纯粹是为了测试能缩短它
// （30s 的真实周期没法在单测里等）。
var reloadInterval = 30 * time.Second

// resolveConfigPath 决定配置文件路径。优先级：
//  1. --config 显式指定
//  2. LXCODE_CONFIG 环境变量
//  3. .\config\models.json（存在时——开发仓库形态）
//  4. %ProgramData%\lxcode\config\models.json（安装形态的标准位置）
//
// 3→4 的内置回退就是参考项目 /usr/local/bin/myt-agent 包装器的 Windows 等价物
// （local-myt-agent 踩过配置分叉坑后用包装器强制路径；我们把规则做进解析顺序，
// 服务装好后从任何目录跑 CLI/后端都能找到同一份配置）。
func resolveConfigPath(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if env := os.Getenv("LXCODE_CONFIG"); env != "" {
		return env
	}
	if _, err := os.Stat(filepath.Join("config", "models.json")); err == nil {
		return filepath.Join("config", "models.json")
	}
	return filepath.Join(programDataRoot(), "config", "models.json")
}

// programDataRoot 返回安装形态的根目录（%ProgramData%\lxcode）。
func programDataRoot() string {
	root := os.Getenv("ProgramData")
	if root == "" {
		root = `C:\ProgramData` // 服务会话里环境变量缺失的兜底（理论上不会）
	}
	return filepath.Join(root, "lxcode")
}

// runServe 运行后端：装配（config → store → server）+ 热加载 + 监听。
// ctx 取消即优雅退出（控制台形态接 Ctrl+C，服务形态接 SCM Stop）。
func runServe(ctx context.Context, path, addr, sessionsDir string) error {
	reg, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}

	// 助手专属工作目录（<sessions>/../assistant 兄弟目录——三形态零新 flag
	// 推导）：助手会话没有项目归属，此前工具的相对路径与 bash 默认目录落
	// 后端进程 cwd（dev=仓库根、SCM=System32——都不该）。目录创建失败拒绝
	// 启动（与 store.Open 同一条 fail-fast 理由：保证不了不变量的环境问题
	// 该当场暴露，而不是让助手悄悄落回进程目录）。
	assistantDir := resolveAssistantDir(sessionsDir)
	if err := os.MkdirAll(assistantDir, 0o755); err != nil {
		return fmt.Errorf("助手工作目录创建失败: %w", err)
	}
	// 日志路径注入（logs.tail——桌面错误日志查看器，2026-12）：setupFileLogging
	// 在 main/service 两处装配期已把路径记进包级变量，这里带给服务端。控制台
	// /壳内直跑形态同样落盘（io.MultiWriter），所以三种形态都有路径可报；
	// 日志初始化失败（目录不可写）时路径为空——logs.tail 回「日志不可用」。
	// 空注册表不拒绝启动（服务形态崩溃重启循环比明确报错更糟）：
	// 记警告，chat.send 会按请求返回 CodeNoDefaultModel。
	if len(reg.List()) == 0 {
		log.Printf("警告: 配置 %s 没有任何模型——chat.send 将报「未绑定」，请编辑配置（%d 秒内热加载生效）",
			path, int(reloadInterval.Seconds()))
	}

	srv := server.NewServer(reg)
	srv.SetAssistantWorkDir(assistantDir)
	srv.SetLogPath(currentLogPath)
	srv.SetAsyncStartup(true)
	if adminSecret := os.Getenv("LXCODE_ADMIN_SECRET"); adminSecret != "" {
		srv.SetAdminSecret(adminSecret)
	}
	st, err := store.Open(sessionsDir)
	if err != nil {
		return fmt.Errorf("会话存储初始化失败: %w", err)
	}
	defer st.Close() // 库连接随进程退出收尾（WAL 落盘）
	if err := srv.AttachSessionStore(st); err != nil {
		return fmt.Errorf("恢复会话失败: %w", err)
	}

	// 后台任务（jobs——docs/jobs.md）：日志落 <sessions>/jobs/，注册表是进程级
	// 单例（工具面与协议面共用）。defer Shutdown = 后端退出即全杀，不留孤儿进程。
	jobsMgr := jobs.NewManager(sessionsDir)
	jobsMgr.SetIdleTTL(config.LoadJobs(resolveJobsConfigPath(path)).IdleTTL())
	srv.AttachJobs(jobsMgr)
	defer jobsMgr.Shutdown()

	// 异步执行启动维护（孤儿清扫 / 溢出临时文件清理 / WAL 被动 checkpoint），绝不阻塞端口监听
	go func() {
		for _, rep := range jobsMgr.ReapOrphans() {
			if rep.Killed {
				log.Printf("孤儿清扫：残留进程已终止 任务=%s pid=%d", rep.ID, rep.Pid)
			} else {
				log.Printf("孤儿清扫：任务 %s（pid=%d）进程已不在，仅补终态标记", rep.ID, rep.Pid)
			}
		}
		agent.CleanOldSpills(24 * time.Hour)
		if err := st.CheckpointWAL(); err != nil {
			log.Printf("启动 WAL checkpoint 跳过: %v", err)
		}
	}()

	// 定时/提醒任务（B2）：schedule 工具的落库与重启重建（timers 表）。
	srv.AttachSchedules()

	// 网页搜索渠道（config/search.json，与 models.json 同目录）。
	// 加载失败不拒绝启动（与空注册表同一条理由：服务形态崩溃重启循环
	// 比明确报错更糟）——搜索不可用不影响对话，日志里说清原因即可。
	searchSvc, err := websearch.LoadService(resolveSearchPath(path))
	if err != nil {
		log.Printf("警告: 搜索渠道配置加载失败（web_search 将不可用）: %v", err)
	} else {
		srv.AttachSearch(searchSvc)
		log.Printf("搜索渠道配置: %s（就绪=%v）", searchSvc.Path(), searchSvc.Ready())
	}

	// 可选模型目录（缓存落 config/model-catalog.json）。它是**只读查询**服务：
	// 加载不碰磁盘配置、失败不拒绝启动——拉不到就退化成「手工填模型 ID」，
	// 而那正是没有它之前的行为。
	catalogSvc := modelcatalog.LoadService(resolveCatalogPath(path))
	srv.AttachModelCatalog(catalogSvc)
	log.Printf("模型目录: %s（源 %s）", resolveCatalogPath(path), modelcatalog.SourceURL)

	// 远程访问门（config/remote.json，与 models.json 同目录）：Enabled 时所有
	// WS 升级必须携带 token（含回环——公网隧道从回环进来）。管理端点
	// /remote-access 仅限本机，壳经它读取/轮换 token 与开关。
	remotePath := resolveRemotePath(path)
	srv.AttachRemoteAccess(remotePath)
	if ra := config.LoadRemoteAccess(remotePath); ra.Enabled {
		// 监听地址按开关热切换（internal/server/listener.go）：Enabled = 绑
		// 0.0.0.0:<port>，关闭 = 回 --addr（默认回环）。翻转由后端巡检自动做，
		// 不需要重启。
		log.Printf("远程访问: 已启用（所有 /rpc 与 /attachments 连接需凭证；后端监听 0.0.0.0，关闭后回到 %s）", addr)
	}
	// 行为开关（config/behavior.json，与 models.json 同目录）：todo-first
	// 提示词档位。chat.send 现读（下一轮生效），reloadLoop 只负责手改后的变更广播。
	behaviorPath := resolveBehaviorPath(path)
	srv.AttachBehavior(behaviorPath)
	log.Printf("行为配置: %s（todoPrompt=%s）", behaviorPath, srv.BehaviorTodoPrompt())

	// 助手性格与拓展配置（config/assistant.json，与 models.json 同目录）：
	// resolver merge 现读（下一轮生效），reloadLoop 只负责手改后的变更广播。
	assistantPath := resolveAssistantConfigPath(path)
	srv.AttachAssistantConfig(assistantPath)
	log.Printf("助手配置: %s", assistantPath)

	// QQ 官方机器人接入（config/qqbot.json，与 models.json 同目录）：
	// 若 Enabled=true 且凭证齐全，重启自动恢复连接（WebSocket 长连接或 Webhook 回调）。
	qqBotPath := resolveQQBotPath(path)
	srv.AttachQQBot(qqBotPath)
	if qb := config.LoadQQBot(qqBotPath); qb.Enabled {
		log.Printf("QQ 机器人: 已启用（mode=%s, app_id=%s）", qb.EffectiveMode(), qb.AppID)
	}

	// SSH 主机（config/hosts.json，与 models.json 同目录）：ssh_hosts 工具的
	// 别名与凭据清单。加载失败不拒绝启动（工具回自解释错误）。
	sshLookup, sshAliases := sshHostAccessOf(path)
	srv.AttachSSHHostLookup(sshLookup)
	srv.AttachSSHHostAliases(sshAliases)

	// 后台预热：首次拉取要几秒（实测 5 MB / ~5s），预热过设置面板一开就是热的。
	// 失败只记日志——真正的错误会在用户打开设置时如实回报。
	go func() {
		if _, err := catalogSvc.Providers(ctx, false); err != nil {
			log.Printf("模型目录预热失败（打开设置时会重试）: %v", err)
		}
	}()

	// 后台定期回收过期文件快照与孤儿 blob，防止 fileblobs/ 目录长期运行无限膨胀。
	go func() {
		runGC := func() {
			rowsDel, blobsDel, err := st.PruneSnapshots(store.DefaultSnapshotRetention())
			if err != nil {
				log.Printf("清理过期文件快照失败: %v", err)
			} else if rowsDel > 0 || blobsDel > 0 {
				log.Printf("已清理 %d 条过期文件快照，回收 %d 个孤儿 blob", rowsDel, blobsDel)
			}
		}
		initTimer := time.NewTimer(60 * time.Second)
		defer initTimer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
			runGC()
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runGC()
			}
		}
	}()

	go reloadLoop(ctx, reg, searchSvc, srv, st)
	err = srv.Run(ctx, addr)
	// 进程残留治理 B2：优雅退出的第一收——取消全部两域活跃会话并等本轮
	// 真正收尾（前台 bash 被树杀，不再残留）。必须在 jobsMgr.Shutdown 之前
	//（后者只管后台任务；前台命令的生命周期跟轮次 ctx，要在这里收）。
	srv.CancelActiveSessions()
	srv.CloseSessions()
	return err
}

// resolveCatalogPath 决定模型目录缓存的路径：与 models.json 同目录（同
// resolveSearchPath 的理由——同一份部署配置的一部分，不另开 flag）。
func resolveCatalogPath(modelsPath string) string {
	if env := os.Getenv("LXCODE_MODEL_CATALOG"); env != "" {
		return env
	}
	return filepath.Join(filepath.Dir(modelsPath), "model-catalog.json")
}

// resolveSearchPath 决定搜索渠道配置路径：与 models.json 同目录。
//
// 不放 CLI flag 的理由：它是同一份部署配置的一部分，拆成两个 flag 只会
// 让安装脚本多传一个参数、多一个可以写错的地方。
func resolveSearchPath(modelsPath string) string {
	if env := os.Getenv("LXCODE_SEARCH_CONFIG"); env != "" {
		return env
	}
	return filepath.Join(filepath.Dir(modelsPath), "search.json")
}

// resolveRemotePath 决定远程访问配置路径：与 models.json 同目录（同一份
// 部署配置的一部分——安装形态在 %ProgramData%\lxcode\config\，开发形态在
// --config 指定目录）。
func resolveRemotePath(modelsPath string) string {
	return filepath.Join(filepath.Dir(modelsPath), "remote.json")
}

// resolveBehaviorPath 决定行为开关配置路径：与 models.json 同目录（同
// resolveRemotePath 的理由——同一份部署配置的一部分，不另开 flag）。
func resolveBehaviorPath(modelsPath string) string {
	return filepath.Join(filepath.Dir(modelsPath), "behavior.json")
}

// resolveAssistantConfigPath 决定助手配置路径：与 models.json 同目录（同
// resolveBehaviorPath 的理由——同一份部署配置的一部分，不另开 flag）。
func resolveAssistantConfigPath(modelsPath string) string {
	return filepath.Join(filepath.Dir(modelsPath), "assistant.json")
}

func resolveQQBotPath(modelsPath string) string {
	return filepath.Join(filepath.Dir(modelsPath), "qqbot.json")
}

// resolveJobsConfigPath 决定后台任务配置路径（寿命护栏阈值）：与 models.json
// 同目录（同一份部署配置的一部分）。
func resolveJobsConfigPath(modelsPath string) string {
	return filepath.Join(filepath.Dir(modelsPath), "jobs.json")
}

// resolveSSHHostsPath 决定 SSH 主机配置路径：与 models.json 同目录（同一份
// 部署配置的一部分——ssh_hosts 工具的别名与凭据清单）。LXCODE_SSH_HOSTS
// 覆盖（测试用）。
func resolveSSHHostsPath(modelsPath string) string {
	if env := os.Getenv("LXCODE_SSH_HOSTS"); env != "" {
		return env
	}
	return filepath.Join(filepath.Dir(modelsPath), "hosts.json")
}

// sshHostAccessOf 读 hosts.json 并同时返回别名解析与可用别名清单函数（ssh_hosts 工具的注入口）。
// 加载失败不拒绝启动（与搜索渠道同一条理由：坏配置不该拖垮对话主功能），
// 工具调用时会回「别名不在配置里 + 可用别名列表」的自解释错误。
func sshHostAccessOf(modelsPath string) (tools.SSHHostLookupFunc, tools.SSHHostAliasesFunc) {
	path := resolveSSHHostsPath(modelsPath)
	hosts, err := tools.LoadSSHHosts(path)
	if err != nil {
		log.Printf("警告: SSH 主机配置加载失败（ssh_hosts 将不可用）: %v", err)
		hosts = nil
	} else if len(hosts) > 0 {
		log.Printf("SSH 主机配置: %s（%d 台）", path, len(hosts))
	}
	aliases := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if h.Alias != "" {
			aliases = append(aliases, h.Alias)
		}
	}
	lookup := func(alias string) (tools.SSHHost, bool) {
		for _, h := range hosts {
			if h.Alias == alias {
				return h, true
			}
		}
		return tools.SSHHost{}, false
	}
	listAliases := func() []string {
		return append([]string(nil), aliases...)
	}
	return lookup, listAliases
}

const walCheckpointInterval = 10 * time.Minute

// reloadLoop 周期热加载注册表与搜索渠道配置，并定期执行 WAL checkpoint 防止 WAL 膨胀：
// 手改 models.json / search.json 后无需重启服务。变更才广播；失败保留旧状态（降级可用）。
func reloadLoop(ctx context.Context, reg *config.Registry, searchSvc *websearch.Service, srv *server.Server, st *store.Store) {
	ticker := time.NewTicker(reloadInterval)
	defer ticker.Stop()
	last := reg.Snapshot()
	lastWAL := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := reg.Reload(); err != nil {
				log.Printf("注册表热加载失败（保留旧状态）: %v", err)
			} else if now := reg.Snapshot(); now != last {
				last = now
				srv.NotifyModels()
				log.Printf("注册表变更已广播: %s", now)
			}
			// 搜索渠道：热加载发现变更时广播 search.changed（与上面模型
			// 注册表同一套纪律——手改 search.json 前端要能刷新）。
			if searchSvc != nil {
				if changed, err := searchSvc.Reload(); err != nil {
					log.Printf("搜索渠道配置热加载失败（保留旧状态）: %v", err)
				} else if changed {
					srv.NotifySearch()
					log.Printf("搜索渠道配置变更已广播")
				}
			}
			// 行为开关（behavior.json）：读侧（chat.send）每次现读，这里只负责
			// 「手改后给其它客户端广播一次变更」——set 路径自己已广播并同步基线，
			// 不会在这里重复。
			srv.CheckBehaviorChanged()
			// 助手配置（assistant.json）：同款纪律——读侧（resolver merge）每次
			// 现读，这里只负责手改后的变更广播。
			srv.CheckAssistantConfigChanged()
			// 周期性 WAL 截断检查点：防止长时间挂机运行后 sessions.db-wal 累积到数百 MB。
			if st != nil && time.Since(lastWAL) >= walCheckpointInterval {
				lastWAL = time.Now()
				if err := st.CheckpointWAL(); err != nil {
					log.Printf("定期 WAL checkpoint 跳过: %v", err)
				}
			}
		}
	}
}

// resolveSessionsDir 决定会话目录：flag > 环境变量 > 从 config 路径推导
// （config 在 X/config/ 下则会话在 X/sessions/——安装形态即
// %ProgramData%\lxcode\sessions\）。
func resolveSessionsDir(flagVal, configPath string) string {
	if flagVal != "" {
		return flagVal
	}
	if env := os.Getenv("LXCODE_SESSIONS"); env != "" {
		return env
	}
	return filepath.Join(filepath.Dir(filepath.Dir(configPath)), "sessions")
}

// resolveAssistantDir 决定助手专属工作目录：<sessions>/../assistant 兄弟目录；
// 环境变量 LXCODE_ASSISTANT_DIR 覆盖（对齐 LXCODE_SESSIONS 先例——测试与
// 特殊部署用，正常形态零新 flag 零新配置）。
func resolveAssistantDir(sessionsDir string) string {
	if env := os.Getenv("LXCODE_ASSISTANT_DIR"); env != "" {
		return env
	}
	return filepath.Join(filepath.Dir(sessionsDir), "assistant")
}

// ensureRunnable 校验：空配置警告已在 runServe 内记日志，这里只挡
// 明确的互斥用法错误（--probe 与 --serve 同给）。
func ensureRunnable(serve, probe bool) error {
	if serve && probe {
		return errors.New("--probe 与 --serve 不能同时使用")
	}
	return nil
}
