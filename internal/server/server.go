// Server 装配与协议分发：把内核（agent）与存储（store）接起来，对外只说
// JSON-RPC。这是**唯一**把三层拼在一起的地方（内核不 import 传输，存储不 import
// 内核——见 internal/architecture 的静态守卫）。
//
// 本文件是装配外壳与生命周期。各域的协议处理器分在：dispatch.go（方法分派）、
// session_ops.go（会话的建/查/发）、worktree.go（项目会话的 git 工作树）、
// emit.go（typed 事件 → 协议事件）、agent_resolver.go（Agent 名单解析）。
// 另有 agent_catalog.go / mcp.go / search.go / tools_sync.go 四个目录域。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"github.com/gorilla/websocket"
	"log"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/codeintel"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/hooks"
	"github.com/moyunteng/lxcode/internal/jobs"
	"github.com/moyunteng/lxcode/internal/mcp"
	"github.com/moyunteng/lxcode/internal/modelcatalog"
	"github.com/moyunteng/lxcode/internal/project"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/qqbot"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/store"
	"github.com/moyunteng/lxcode/internal/tools"
	"github.com/moyunteng/lxcode/internal/websearch"
)

type Server struct {
	reg  *config.Registry
	treg *tools.Registry // 保存引用：AttachSessionStore 时接动态工具与会话搜索
	st   *store.Store    // 保存引用：会话管理方法（rename/archive）直通存储
	// search 是网页搜索渠道服务（AttachSearch 装配；nil = 未装配）。
	search *websearch.Service
	// catalog 是可选模型目录服务（AttachModelCatalog 装配；nil = 未装配，
	// 目录与探测方法返回「未装配」）。与 search 不同，它是**无状态查询**：
	// 不写配置、不广播事件，所以没有热加载与变更通知。
	catalog *modelcatalog.Service
	// jobs 是后台任务管理器（AttachJobs 装配；nil = 未装配）。任务注册表是
	// 进程级单例——工具面与协议面共用同一个实例。
	jobsMu sync.Mutex
	jobs   *jobs.Manager
	// mergeJobProject 记录在跑合并任务归属的项目 id（任务 id → projectID）：
	// jobs.Spec 没有项目字段，合并进程的「按项目互斥」靠它（startMergeJob 在
	// mergeMu 内检查+登记，runMergeJob 收尾注销）。mergeMu 保护两个字段。
	mergeMu         sync.Mutex
	mergeJobProject map[string]string
	// wakes 是连续唤醒预算表（契约 §5）：settle 投递在任务 goroutine 上，
	// 用户消息与 job.kill 在 WS 读循环上——两处并发读写同一张表。
	wakeMu        sync.Mutex
	wakes         map[string]int
	sessionEpochs map[string]int // 会话上下文段代次（/clear 递增，用于任务完成唤醒判断）
	jobEpochs     map[string]int // 任务启动时的会话段代次
	// mcpMgr 是 MCP 客户端管理器（NewServer 时建；生命周期内不换）。
	// mcpMu 保护这一个字段（对账可能在协议请求路径上并发触发）。
	mcpMu       sync.Mutex
	mcpMgr      *mcp.Manager
	lspMgr      *codeintel.LSPManager
	hooksRunner *hooks.Runner
	eventLog    *sessionEventLog

	// baseCtx 是服务运行期的基上下文（Run 时设置）。
	// 请求分发出在 WS 读循环里，没有请求级 ctx 可传——而搜索要打网络。
	// 没有它，停机时在途的搜索请求只能干等自己的超时（最长 20s）才收尾。
	ctxMu   sync.RWMutex
	baseCtx context.Context

	sessionsMu sync.RWMutex
	sessions   map[string]*agent.Session
	// assistantSessions 是助手域（assistant space）的并列运行时缓存（助手模式
	// P0）：与主空间同锁（sessionsMu），id 空间两域不重叠（各自建行各自建
	// 运行时）——主空间的跨域动作函数（cancelChildAnywhere/session(id)）不扫
	// 这里；**busySessions 例外**（2026-12 安卓重连恢复链拍板并入并扫）：它
	// 只是握手快照/列表 running 位的 busy id 清单，主域消费方对助手 id 无动作
	// （安全性论证见 emit.go busySessions 注释）。
	assistantSessions map[string]*agent.Session
	lastSessionID     string // 仅供测试诊断；协议请求绝不读取全局焦点
	memoryID          uint64
	stream            agent.StreamFn

	worktreeMu    sync.Mutex
	worktreeLocks map[string]*sync.Mutex
	// worktreeReady 记录「本进程内已校验过工作树」的会话（release 时删除）。
	// 校验要跑 4 个 git 子进程，实测 ~130ms，而 chat.history / session.resume
	// 每次都走 prepareWorkspace——不记就每次读历史都重付一遍（见 prepareWorkspaceLocked）。
	worktreeReady map[string]bool

	// 轮末自动检查点提交已移除（2026-10 用户拍板，回滚方案后期重新设计）：原先
	// commitMu/commitLocks/commitWG 只为它服务，一并删除。提交现在只发生在用户
	// 显式要求的 workspace_sync 里（请求 goroutine 内同步执行，无需额外锁）。
	// mergeHookWG 已随轮末自动合并钩子（maybeAutoMerge）退役。

	upgrader websocket.Upgrader

	mu      sync.Mutex
	clients map[*wsClient]struct{}

	// 远程访问（internal/server/remote.go）：remote.json 路径 + 本地管理密钥（防 frpc 回环越权）。
	// remoteCache 按文件 (path, modTime, size) 缓存解析结果，消除 60Hz+ screenInput 每帧读盘。
	remoteMu       sync.Mutex
	remotePath     string
	remoteCached   config.RemoteAccess
	remoteCacheKey string
	remoteCacheMod time.Time
	remoteCacheSz  int64
	adminSecret    string
	asyncStartup   bool

	// 行为开关（internal/server/behavior.go）：behavior.json 路径 + 互斥 +
	// 热加载比对基线。未装配（路径空）= 恒默认档。
	behaviorMu   sync.Mutex
	behaviorPath string
	behaviorLast config.Behavior

	// 助手配置（internal/server/assistant_config.go）：assistant.json 路径 +
	// 互斥 + 热加载比对基线。未装配（路径空）= 各字段空（merge 全走内置值）。
	assistantCfgMu   sync.Mutex
	assistantCfgPath string
	assistantCfgLast config.Assistant

	// assistantWorkDir 是助手域会话的专属工作目录（runServe 装配；空 = 未
	// 装配——内存测试模式回落旧行为，工具路径按进程目录解析）。与主域
	// workDir 同一语义：工具相对路径、bash 默认目录与提示词的工作目录说明
	// 都以它为准（newAssistantRuntime 在 AttachTo 之后注入）。
	assistantWorkDir string

	// 投屏（internal/protocol/screen.go + screen_shell.go）：壳侧捕屏服务的
	// 后端端（命令轮询 + 推流）。NewServer 时装配，恒非 nil。
	shell *screenShell

	// 后端日志路径（logs.tail——桌面错误日志查看器，2026-12）：runServe 装配期
	// 经 SetLogPath 注入；空 = 文件日志未启用（logs.tail 回明确错误，不猜路径）。
	logMu   sync.RWMutex
	logPath string

	// QQ 官方机器人接入（internal/server/qqbot.go）：config/qqbot.json + 共享助手会话事件监听。
	qqMu           sync.Mutex
	qqRunMu        sync.Mutex
	qqPath         string
	qqSvc          *qqbot.Service
	assistantTapMu sync.RWMutex
	assistantTaps  map[string][]assistantTapEntry
}

// runtimeBuildSpan 仅供测试观测「运行时构建」的真实并发度（性能审计钉子：
// TestConcurrentResumeOfBigSessionsDoesNotSerialize——恢复路径若再被全局串行点
// 排队，构建并发度会恒为 1）。进入 newRuntime 时调用并 defer 其返回的收尾函数；
// 生产恒 nil。
var runtimeBuildSpan func() func()

func (s *Server) Ctx() context.Context {
	s.ctxMu.RLock()
	defer s.ctxMu.RUnlock()
	if s.baseCtx == nil {
		return context.Background()
	}
	return s.baseCtx
}

func (s *Server) setBaseCtx(ctx context.Context) {
	s.ctxMu.Lock()
	s.baseCtx = ctx
	s.ctxMu.Unlock()
}

type wsClient struct {
	conn         *websocket.Conn
	isLocalAdmin bool // 持有本地 Admin Secret 的信任客户端（禁用远程访问时不踢出）
	mu           sync.Mutex
	sessionID string // 连接本地焦点，仅兼容没有显式 session_id 的客户端
	// clientID hello 握手时客户端自报的身份（connection.hello 的 client 参数，
	// 如 android / lxcode-web / probe）。投屏接收者白名单（screen.start 调用者门）
	// 与接收者断开日志都靠它定位来源——此前只有 %p 指针无法对应到具体客户端。
	// 由 c.mu 保护，避免与读路径（screenReceiverAllowed / clientTag）并发读写竞态。
	clientID string

	// 每客户端**有界发送队列 + 独立 writer goroutine**（性能审查 P1-2，2026-10）：
	// 原先 broadcast 在流式转发 goroutine 里同步逐客户端 WriteJSON，慢客户端
	//（页面挂起不读、TCP 窗口满）一次写满缓冲就要等满 5s deadline 才报错——
	// 这一个事件让生成流整整停 5s，两个慢客户端串行即 10s。现在广播只做入队
	//（O(1)），每客户端单 writer 按序写（事件保序不变）；队列满 = 该客户端
	// 跟不上 → 关闭这条连接交给重连（fast-fail，与 wsclient 的「缓冲满丢最旧/
	// 断连」同一哲学），绝不让慢客户端阻塞生成流与其他客户端。
	out chan []byte
	// bin 是二进制帧队列（投屏视频，screen.go enqueueBinary）。与 out 分开：
	// writeLoop select 两者，文本帧之间的保序不受影响，视频帧自身的顺序也
	// 单独保序；跨类型不承诺先后（视频流对顺序抖动不敏感）。
	bin chan []byte
	// lastVideoAnchorTs 帧流新鲜度锚点：本连接最近见过的关键帧时间戳（壳侧
	// 单调毫秒计数，writeLoop 出队时维护）。非关键帧落后它超过 staleVideoMs
	// 即为排队积压的旧帧，writeLoop 直接丢弃——详见 dropStaleVideoFrame。
	lastVideoAnchorTs uint64
	// dropUntilKeyframe GOP 原子丢弃门：弱网拥塞或新鲜度检查一旦丢弃过任意非关键帧，
	// 或新接收者刚吃下缓存的最近 IDR 快照时置 true；后续同一残缺 GOP 的 P 帧全部跳过，
	// 直到下一个完整 IDR 到达清零——杜绝花屏/绿屏涂抹并避免浪费 10Mbps 隧道带宽。
	dropUntilKeyframe bool
	done              chan struct{}
	closeOnce         sync.Once

	// delta 合帧缓冲（2026-12 远程第二客户端看不到实时流的修复，组件 A）：
	// 广播路径上同键（session|kind|dispatch）的连续 delta 攒批（100ms / 8KB
	// 先到先发），合成一条同形状事件再入队——帧数缩两个量级，慢隧道上的
	// 发送队列不再被 delta 洪水灌满（队满 fast-fail → 重连 → 只见快照的死循环）。
	// 设计与兼容纪律见 delta_coalesce.go 文件头。
	bc *deltaCoalescer
	// bcTimer 是时间冲刷的 AfterFunc 句柄（缓冲非空时恒有且仅有一个）。
	bcTimer *time.Timer
	bcGen   uint64 // 定时器代次，防旧回调迟到误清新定时器
	// bcMu 串行化合帧缓冲的访问：三条路径（broadcast 广播 / serve 的请求应答
	// 屏障 / AfterFunc 定时回调）并发进入。临界区内可能调 enqueueBytes（对
	// c.out 的 select 不持 c.mu——enqueueBytes 自身无锁，锁序无环）。
	bcMu sync.Mutex
}

// binaryQueueSize 二进制视频帧队列容量的基准帧数（30fps 档 = 8 帧 ≈ 267ms）。
// 高帧率下同深度的时间变浅（144fps@8 帧 = 55ms——抖动即频繁丢帧），所以队列
// 深度按 fps 自适应：binaryQueueDepth = fps/6 → 30→5?（见函数内表）。
const binaryQueueSize = 8

// binaryQueueDepth 按 fps 换算二进制队列深度：目标 ≈ 1/3 秒的帧数（丢帧背压
// 的目的是吸收发送抖动而不是堆积延迟——太深会把画面延迟拖大）。fps/6 取整
// 下限 8：30fps→8（原值不变）、60→10、120→20、144→24（167ms）。fps 未知按
// 30 档。非 fps 感知的调用方（测试/老路径）用 binaryQueueDepth(0)。
func binaryQueueDepth(fps int) int {
	if fps <= 0 {
		return binaryQueueSize
	}
	d := fps / 6
	if d < binaryQueueSize {
		return binaryQueueSize
	}
	return d
}

// clientQueueSize 是每客户端发送队列的容量（条数）。256 条 delta 级事件足够吸收
// 正常抖动；真满了说明客户端已经掉队（不是抖动），留着也只是白占内存。
const clientQueueSize = 256

// resetVideoStream 每次新投屏（或切换参数重启流）时清掉旧流残留帧并重置时间戳锚点。
// 绝不在 writeLoop 运行期替换 c.bin channel（原 rebindBinQueue 存在跨 goroutine 竞态，
// 且会导致 writeLoop 永久阻塞在被废弃的旧 channel 上，表现为手机端黑屏无帧）。
func (c *wsClient) resetVideoStream() {
	c.mu.Lock()
	c.lastVideoAnchorTs = 0
	c.dropUntilKeyframe = false
	c.mu.Unlock()
	for {
		select {
		case <-c.bin:
		default:
			return
		}
	}
}

// close 关闭连接并通知 writer goroutine 收尾（幂等——多处失败路径都会调它）。
func (c *wsClient) close() {
	c.closeOnce.Do(func() {
		c.bcMu.Lock()
		if c.bcTimer != nil {
			c.bcTimer.Stop()
			c.bcTimer = nil
		}
		c.bcGen++
		c.bcMu.Unlock()
		close(c.done)
		_ = c.conn.Close()
	})
}

// writeLoop 是该客户端唯一的写者：按序把队列里的帧写到连接上（保序不变）。
// 写失败（含 5s deadline 到了——超时后 gorilla 连接内部状态可能已脏，一帧只写了
// 一半，唯一正确的处理就是 Close，绝不能复用这条连接继续写）→ 关闭并退出。
// 文本帧（JSON-RPC）与二进制帧（投屏视频，screen.go）分队列：select 轮询两者，
// 各自内部保序；视频帧写超时不按 5s 全额计时（视频帧大、隧道慢是常态），
// 用单独的 deadline。视频帧写失败同样关连接——帧写了一半连接已经废了。
//
// **视频帧的新鲜度丢弃**（2026-12 真机断联问题）：视频帧排进 bin 队列后如果
// TCP/隧道写不动（隧道顶满是最常见形态），帧会积在队列里——等隧道缓过来，
// 写出去的是几十秒前的旧帧，手机端解码器照样要消化它们（延迟陡增），并且
// 排队期间的文本帧（心跳应答）排在旧视频后面迟迟写不出去 → 心跳 3s 超时
// → 手机端主动断连重连（真机「成功一小会又断联」）。所以视频帧出队时按
// 帧头时间戳做新鲜度检查：落后墙上时钟超过 staleVideoMs 的非关键帧直接丢
// （关键帧保留——它是解码器配置/恢复点，丢一个 GOP 都黑屏）；连续丢弃时
// 尽快把后面的控制帧写出去，心跳不再被旧视频堵死。
func (c *wsClient) writeLoop() {
	for {
		// 控制通道严格优先：每次写视频帧前先非阻塞排干文本帧（心跳/状态/键鼠回执），
		// 避免 Go select 50/50 随机挑选让 30KB+ 视频帧把心跳拖超时导致断连。
		select {
		case b := <-c.out:
			c.conn.EnableWriteCompression(true)
			_ = c.conn.SetWriteDeadline(time.Now().Add(broadcastWriteTimeout))
			if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				c.close()
				return
			}
			continue
		case <-c.done:
			return
		default:
		}
		select {
		case b := <-c.out:
			c.conn.EnableWriteCompression(true)
			_ = c.conn.SetWriteDeadline(time.Now().Add(broadcastWriteTimeout))
			if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				c.close()
				return
			}
		case b := <-c.bin:
			if c.dropStaleVideoFrame(b) {
				continue // 旧非关键帧：丢弃，不写（新帧在路上，心跳不被堵）
			}
			// 二进制 H.264 视频帧已高压缩，关闭 permessage-deflate 避免白烧 CPU。
			c.conn.EnableWriteCompression(false)
			_ = c.conn.SetWriteDeadline(time.Now().Add(videoWriteTimeout))
			if err := c.conn.WriteMessage(websocket.BinaryMessage, b); err != nil {
				c.close()
				return
			}
		case <-c.done:
			return
		}
	}
}

// staleVideoMs 视频帧的新鲜度阈值：超过它还没写出去的帧就是「追不上现在」，
// 丢掉比写出去强（写出去也是延迟陡增 + 堵住后面的心跳应答）。30fps 下
// 500ms ≈ 15 帧，正常隧道抖动远低于它。
const staleVideoMs = 500

// dropStaleVideoFrame 判断一帧二进制视频是否该丢（非关键帧且时间戳落后
// 帧流锚点超过阈值）。帧头解析失败（理论不可能）不丢——按普通帧写。
// 时间戳语义：壳侧 emitFrame 写的是**壳进程内单调计数**（auTs 从 0 起每帧
// +33ms），不是墙上时钟——所以「落后」判定不能拿 ts 和 now 比，锚点是
// 本连接最近见过的关键帧 ts：关键帧永不丢（解码器配置/恢复点），非关键帧
// 落后它超过 staleVideoMs = 排队太久追不上锚点帧，丢弃（新帧在路上）。
// 关键帧本身负责推进锚点。
func (c *wsClient) dropStaleVideoFrame(b []byte) bool {
	h, ok := protocol.UnmarshalFrameHeader(b)
	if !ok {
		return false
	}
	if h.Flags&protocol.FrameFlagKeyframe != 0 || h.Flags&protocol.FrameFlagStop != 0 {
		// 关键帧/流结束标记：保留，并把它记为帧流新锚点
		c.mu.Lock()
		c.lastVideoAnchorTs = h.TimestampMs
		c.mu.Unlock()
		return false
	}
	c.mu.Lock()
	anchor := c.lastVideoAnchorTs
	c.mu.Unlock()
	// 还没见过关键帧（无锚点）：不丢（首 GOP 之前无所谓新鲜度）
	if anchor == 0 {
		return false
	}
	// ts 单调（壳侧每帧 +33）；落后超过阈值 = 积压旧帧，置 GOP 原子丢弃门防止花屏
	stale := h.TimestampMs+staleVideoMs < anchor
	if stale {
		c.mu.Lock()
		c.dropUntilKeyframe = true
		c.mu.Unlock()
	}
	return stale
}

// videoWriteTimeout 单个视频帧的写上限：隧道慢时一帧（~10-40KB）传输可能超
// 5s；放宽到 15s，超了仍按「客户端跟不上」关连接（重连自愈）。
const videoWriteTimeout = 15 * time.Second

// enqueue 把一条消息排进该客户端的发送队列（非阻塞）。返回 false = 该客户端已被
// 放弃（队列满被 fast-fail，或连接已关）——调用方无需再对它做什么，读循环的
// defer 会把它清理出注册表。
func (c *wsClient) enqueue(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		// 序列化失败是服务端 bug（协议载荷必须可序列化）：丢这条消息并记日志，
		// 不关连接——断连解决不了序列化问题。
		log.Printf("消息序列化失败（丢弃）: %v", err)
		return true
	}
	return c.enqueueBytes(b)
}

func (c *wsClient) enqueueBytes(b []byte) bool {
	select {
	case c.out <- b:
		return true
	case <-c.done:
		return false
	default:
		// 队列满 = 该客户端跟不上：fast-fail 关闭（客户端会自动重连）。
		log.Printf("客户端发送队列已满（%d 条），关闭慢客户端", clientQueueSize)
		c.close()
		return false
	}
}

// 连接焦点（sessionID）的受锁访问器：请求并发化后（serve 每请求一个 goroutine），
// 多个请求可能同时读写焦点——mu 同时保护写帧与焦点。
func (c *wsClient) focus() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID
}

func (c *wsClient) setFocus(id string) {
	c.mu.Lock()
	c.sessionID = id
	c.mu.Unlock()
}

// broadcastWriteTimeout 是单帧写的上限：超过即视为该客户端消费不动，
// 关闭连接（客户端会自动重连）。超时错误的清理走 writeLoop 的关闭路径。
const broadcastWriteTimeout = 5 * time.Second

// checkOriginLoopback 是 WS 升级的 Origin 校验门（安全缺口修复：WebSocket 不受
// CORS 约束，不校验的话用户浏览器里任意网页都能 new WebSocket 连上本机后端，
// 经 hello → chat.send → 自批确认门驱动 agent 执行任意 bash）。
//
// 规则：
//   - Origin 头为空 → 放行（CLI / 桌面壳 sidecar / 安卓 / probe 等非浏览器
//     客户端不发 Origin，不能把它们挡在外面）；
//   - Origin 为 "app://lxcode" → 放行（壳产线 renderer 的 Electron 特权 scheme，
//     Chromium 实测发出的 Origin 就是 "app://lxcode"；其余 app://* 或畸形
//     "http://app://lxcode" 仍拒绝）；
//   - Origin 非空 → host 是回环（127.0.0.1 / localhost / [::1]，任意端口）
//     才放行：本机浏览器页面是合法场景（壳 dev 模式 http://127.0.0.1:5190
//     —— scripts/dev.mjs 注入的 LXCODE_DEV_URL，以及本机浏览器打开的页面）；
//   - 其余（外部网站的页面）拒绝升级，gorilla/websocket 回 HTTP 403。
//
// 远程访问（remote.json Enabled）的 token 门叠加在其上（Handler 里先查
// token 再升级）：远程侧实际消费者是安卓 / CLI 等非浏览器端（不发 Origin），
// 隧道地址给扫码端（shared/pairing.ts），无经网页面连 WS 的路径需要放行。
func checkOriginLoopback(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || strings.EqualFold(origin, "app://lxcode") {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		// 解析不出 host = 无法判定来源，fail-closed。
		log.Printf("ws 升级拒绝（Origin 无法解析）: %q", origin)
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	log.Printf("ws 升级拒绝（Origin 非本机，浏览器网页无权连接后端）: %q", origin)
	return false
}

func NewServer(reg *config.Registry) *Server {
	treg := tools.New()
	lspMgr := codeintel.NewLSPManager()
	treg.SetLSPManager(lspMgr)
	hr := hooks.NewRunner("")
	hr.RegisterPostEdit(lspMgr.WarmDiagnostics)
	return &Server{
		reg:               reg,
		treg:              treg,
		mcpMgr:            mcp.NewManager(),
		lspMgr:            lspMgr,
		hooksRunner:       hr,
		eventLog:          newSessionEventLog(),
		sessions:          map[string]*agent.Session{},
		assistantSessions: map[string]*agent.Session{},
		worktreeLocks:     map[string]*sync.Mutex{},
		worktreeReady:     map[string]bool{},
		upgrader: websocket.Upgrader{
			CheckOrigin:       checkOriginLoopback,
			EnableCompression: true,
		},
		clients: map[*wsClient]struct{}{},
		shell:   newScreenShell(),
	}
}

type cachedProjectDocs struct {
	exists    bool
	mtimeNano int64
	size      int64
	isDir     bool
	docs      agent.ProjectDocs
}

var (
	projectDocsCacheMu sync.RWMutex
	projectDocsCache   = map[string]cachedProjectDocs{}
)

func projectDocsReader(workDir string) agent.ProjectDocs {
	if workDir == "" {
		return agent.ProjectDocs{}
	}
	path := filepath.Join(workDir, project.InstructionFileName)
	info, err := os.Stat(path)
	exists := err == nil
	var mtimeNano, size int64
	var isDir bool
	if exists {
		mtimeNano = info.ModTime().UnixNano()
		size = info.Size()
		isDir = info.IsDir()
	}

	projectDocsCacheMu.RLock()
	if ent, ok := projectDocsCache[workDir]; ok &&
		ent.exists == exists && ent.mtimeNano == mtimeNano && ent.size == size && ent.isDir == isDir {
		projectDocsCacheMu.RUnlock()
		return ent.docs
	}
	projectDocsCacheMu.RUnlock()

	f := project.LoadInstructions(workDir)
	docs := agent.ProjectDocs{Path: f.Path, Content: f.Content, Note: f.Note}
	projectDocsCacheMu.Lock()
	if len(projectDocsCache) >= 64 {
		projectDocsCache = make(map[string]cachedProjectDocs, 16)
	}
	projectDocsCache[workDir] = cachedProjectDocs{
		exists: exists, mtimeNano: mtimeNano, size: size, isDir: isDir, docs: docs,
	}
	projectDocsCacheMu.Unlock()
	return docs
}

func (s *Server) Session() *agent.Session {
	s.sessionsMu.RLock()
	defer s.sessionsMu.RUnlock()
	return s.sessions[s.lastSessionID]
}

func (s *Server) SetStream(stream agent.StreamFn) { s.stream = stream }

// SetAssistantWorkDir 装配助手域会话的专属工作目录（runServe 装配期一次；
// 空 = 未装配，助手会话保持旧行为——工具路径按后端进程目录解析）。
func (s *Server) SetAssistantWorkDir(dir string) { s.assistantWorkDir = dir }

// SetAdminSecret 设置本地管理密钥（由桌面壳/服务注入），保护 /remote-access 与 /screen/* 不被 frpc 回环转发越权访问。
func (s *Server) SetAdminSecret(secret string) {
	s.remoteMu.Lock()
	s.adminSecret = strings.TrimSpace(secret)
	s.remoteMu.Unlock()
}

// SetAsyncStartup 启用异步启动模式：AttachSessionStore 中的 MCP 对账异步执行，确保端口 <1s 就绪。
func (s *Server) SetAsyncStartup(enabled bool) {
	s.remoteMu.Lock()
	s.asyncStartup = enabled
	s.remoteMu.Unlock()
}

// sessionCancelTimeout 是优雅退出时等单个会话收尾的上限（B2）：取消已发出，
// 前台 bash 的树杀由 cmd.Cancel 在 runTurn 收尾时执行——超时的会话树杀交给
// cmd.WaitDelay + Job Object 兜底，退出流程不能被单个会话卡死。
const sessionCancelTimeout = 5 * time.Second

// CancelActiveSessions 取消全部两域活跃会话并等它们真正收尾（进程残留治理 B2）。
//
// 为什么要在退出路径做：后台 jobsMgr.Shutdown 会杀后台任务，但**前台 bash**
//（会话工具循环里跑着的命令）的生命周期跟着轮次 ctx——没人取消该轮的话，
// 后端进程退出时那些 sh/cmd 子进程就成了孤儿（Windows 上 cmd /c ping 这类
// 常驻命令实测残留）。逐个 CancelAndWait：命令被树杀（cmd.Cancel →
// killProcessTree），本轮收尾后才继续退出。
//
// 两域并扫（s.sessions + assistantSessions——与 busySessions 同一份遍历纪律，
// 助手会话里跑着的命令同样会残留）。单会话超时只记日志，退出流程继续。
func (s *Server) CancelActiveSessions() {
	s.sessionsMu.RLock()
	runtimes := make([]*agent.Session, 0, len(s.sessions)+len(s.assistantSessions))
	for _, sess := range s.sessions {
		runtimes = append(runtimes, sess)
	}
	for _, sess := range s.assistantSessions {
		runtimes = append(runtimes, sess)
	}
	s.sessionsMu.RUnlock()
	for _, sess := range runtimes {
		if !sess.Busy() {
			continue
		}
		if err := sess.CancelAndWait(sessionCancelTimeout); err != nil {
			log.Printf("退出时等待会话收尾超时（取消已发出，子进程由树杀兜底）: %v", err)
		}
	}
}

func (s *Server) CloseSessions() {
	s.sessionsMu.RLock()
	runtimes := make([]*agent.Session, 0, len(s.sessions)+len(s.assistantSessions))
	for _, sess := range s.sessions {
		runtimes = append(runtimes, sess)
	}
	for _, sess := range s.assistantSessions {
		runtimes = append(runtimes, sess)
	}
	s.sessionsMu.RUnlock()
	for _, sess := range runtimes {
		sess.Close()
	}
}

func (s *Server) AttachSessionStore(st *store.Store) error {
	if st == nil {
		return errors.New("会话存储为空")
	}
	s.st = st
	// 崩溃自愈（docs/session-tree.md §C.5）：上次「文件已还原但 leaf 未移」的
	// 回滚在这里补做（只移指针，不碰文件）。失败只记日志——自愈是缓解，不是启动前提。
	s.ResumePendingRestores()
	// 图片附件：注入 llm 层的图片读取函数（请求构造瞬间按引用读文件 → base64，
	// 分层纪律见 internal/llm/images.go）。
	s.bindAttachmentLoader(st)
	s.treg.SetSessionSearch(func(ctx context.Context, q sessiondata.SearchQuery) (string, error) {
		hits, total, timedOut, err := st.Search(q)
		if err != nil {
			return "", err
		}
		// 范围说明（限定当前项目时）由工具层经 ctx 传来——非全库扫描要在
		// 结果头部注明，模型才知道看到的是子集。
		return sessiondata.FormatSearchHits(hits, total, timedOut, tools.SearchScope(ctx)), nil
	})
	s.treg.SetSessionActivity(s.querySessionActivity)
	// project_list（助手项目全景，2026-12）：与 SetSessionSearch 同款注入模式
	// （tools 是叶子包不 import store）。**实时查询**——与提示词注入的「每轮
	// 快照」不同口径：长会话里用户中途注册/移除项目，工具查到的是当下。
	// 统计之上合流「运行中」维度：busy 是 server 层事实（store 只见库不见
	// 运行时），按会话 id 查库拿当下归属再按项目聚合。锁纪律：busySessions()
	// （sessionsMu）与 st 查询（st.mu）是两把锁，回调里**先后调用**不嵌套
	// 持锁（WorkspaceOf 内部自持 st.mu，回调不先拿任何锁）。busy 会话可能
	// 属未注册 workspace 或归属查不动——不计入任何项目，不硬猜。
	s.treg.SetProjectList(func(ctx context.Context) ([]sessiondata.ProjectStats, error) {
		stats, err := st.ListProjectStats()
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*sessiondata.ProjectStats, len(stats))
		for i := range stats {
			byID[stats[i].ID] = &stats[i]
		}
		for _, id := range s.busySessions() {
			ws, err := st.WorkspaceOf(id)
			if err != nil || ws == "" {
				continue // 未分组/已清归属的 busy 会话不挂到任何项目上
			}
			if ps, ok := byID[ws]; ok {
				ps.Running++
			}
		}
		return stats, nil
	})
	// project_create（助手项目全景三件套之三，2026-12）：与 SetProjectList 同款
	// 注入模式。执行链 = parent 校验（project.ValidateDirectory）→ 目标不存在或
	// 为空目录 → os.MkdirAll → project.EnsureRepo → st.AddProject → 广播
	// project.changed（前端 project.changed 副作用自动重拉列表，零前端改动）。
	// name 的安全校验（禁路径分隔符/..）在工具层（validateProjectName）——注入
	// 实现收到的 name 视为已过闸，但仍不信任：拼路径后统一用 filepath 清洗。
	s.treg.SetProjectCreate(func(ctx context.Context, name, parent string) (tools.ProjectCreateResult, error) {
		absParent, err := project.ValidateDirectory(parent)
		if err != nil {
			return tools.ProjectCreateResult{}, fmt.Errorf("父目录不可用: %w", err)
		}
		target := filepath.Join(absParent, filepath.Clean(name))
		if info, err := os.Stat(target); err == nil {
			if !info.IsDir() {
				return tools.ProjectCreateResult{}, fmt.Errorf("目标路径已存在且不是文件夹: %s", target)
			}
			entries, err := os.ReadDir(target)
			if err != nil {
				return tools.ProjectCreateResult{}, err
			}
			if len(entries) > 0 {
				return tools.ProjectCreateResult{}, fmt.Errorf(
					"目标目录已存在且非空（%d 个条目）——只在空目录或不存在的路径上创建", len(entries))
			}
		} else if !os.IsNotExist(err) {
			return tools.ProjectCreateResult{}, err
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return tools.ProjectCreateResult{}, fmt.Errorf("创建目录失败: %w", err)
		}
		if err := project.EnsureRepo(target); err != nil {
			return tools.ProjectCreateResult{}, err
		}
		meta, err := st.AddProject(name, target)
		if err != nil {
			return tools.ProjectCreateResult{}, err
		}
		// 与 project.add 同一条广播（前端零改动自动重拉列表）。
		s.broadcast(protocol.EventProjectChanged, map[string]any{})
		return tools.ProjectCreateResult{ID: meta.ID, Name: meta.Name, Path: meta.Path}, nil
	})
	// 工作区三件套（workspace_status / workspace_sync / workspace_rollback）的
	// server 侧实现：与 SetSessionSearch 同款注入模式（tools 是叶子包不 import
	// server，回调在装配期写一次）。
	s.treg.SetMemoryStore(st)
	s.treg.SetWorkspaceOps(tools.WorkspaceOps{
		Status:          s.workspaceStatus,
		Sync:            s.workspaceSync,
		SyncConfirm:     s.syncConfirmText,
		Rollback:        s.workspaceRollback,
		RollbackConfirm: s.rollbackConfirmText,
		Publish:         s.workspacePublish,
		PublishConfirm:  s.publishConfirmText,
	})
	// agent_read / agent_write（Agent 配置读写，lxagent 的手脚）的 server 侧
	// 实现：与 SetWorkspaceOps 同款注入模式。Update 走 store.UpdateAgentFields
	// ——与前端编辑器共用一套校验与落库（user_modified=1，种子热更新不覆盖）；
	// 成功后广播 agent.changed，让在线的编辑器界面立即反映新配置。
	s.treg.SetAgentCatalogOps(tools.AgentCatalogOps{
		List: func() ([]sessiondata.AgentDef, error) {
			return st.ListAgents()
		},
		Update: func(id string, u sessiondata.AgentFieldUpdate) (string, error) {
			if err := st.UpdateAgentFields(id, u); err != nil {
				return "", err
			}
			s.broadcast(protocol.EventAgentChanged, protocol.AgentChangedParams{Reason: "update"})
			return fmt.Sprintf("已更新 Agent「%s」的配置并落库——该 Agent 下次被派发就按新配置运行（编辑器界面已同步刷新）。", id), nil
		},
	})
	// mcp_manage（MCP 服务器的查询/安装/修改/删除）的 server 侧实现：与
	// SetAgentCatalogOps 同款注入模式。写操作直调 store CRUD + syncMCPServers
	// 对账 + 广播 catalog.changed（前端零改动自动刷新）。add 的 bind 联动：
	// 把服务器 id 追加进 assistant.json 的 mcpServers（复用 saveAssistantConfig
	// 的写路径 + 热加载基线同步）并广播 assistant.configChanged——绑定变更只经
	// mcp_manage 一个口（update_assistant_config 的 patch 维持不含 mcpServers，
	// 防两条写路径漂移）。remove 后绑定里的死 id 无害（resolver merge 现查过滤）
	// ——结果文本里提示用户绑定项一并失效。
	s.treg.SetMcpManageOps(tools.McpManageOps{
		List: st.ListMcServers,
		Get: func(id string) (sessiondata.McServerSpec, error) {
			list, err := st.ListMcServers()
			if err != nil {
				return sessiondata.McServerSpec{}, err
			}
			for i := range list {
				if list[i].ID == id {
					return list[i], nil
				}
			}
			return sessiondata.McServerSpec{}, fmt.Errorf("MCP 服务器 %s 不存在", id)
		},
		ToolCounts: func() (map[string]int, error) {
			specs, err := st.ListTools()
			if err != nil {
				return nil, err
			}
			counts := map[string]int{}
			for i := range specs {
				if specs[i].Source == "mcp" {
					counts[specs[i].Server]++
				}
			}
			return counts, nil
		},
		Add: func(m sessiondata.McServerSpec, bind bool) (string, error) {
			if err := st.AddMcServer(m); err != nil {
				return "", err
			}
			bound := ""
			if bind {
				if err := s.bindAssistantMCPServer(m.ID); err != nil {
					// 服务器已装上、绑定失败不算失败——如实告知（用户可在拓展页手工绑）。
					return fmt.Sprintf("MCP 服务器 %s 已安装并落目录，但绑定到你的 MCP 列表失败: %v（可在拓展页手工绑定）。", m.ID, err), nil
				}
				bound = "已自动绑定到你的 MCP 列表，它的工具下一轮即可用。"
			}
			return fmt.Sprintf("MCP 服务器 %s 已安装（transport=%s）。%s", m.ID, m.Transport, bound), nil
		},
		Update: func(m sessiondata.McServerSpec) (string, error) {
			if err := st.UpdateMcServer(m); err != nil {
				return "", err
			}
			return fmt.Sprintf("MCP 服务器 %s 的配置已更新并落库，已重新连接对账。", m.ID), nil
		},
		Remove: func(id string) (string, error) {
			if err := st.RemoveMcServer(id); err != nil {
				return "", err
			}
			return fmt.Sprintf("MCP 服务器 %s 已从目录删除（目录条目级联撤下；你的绑定项一并失效）。", id), nil
		},
		SyncAndBroadcast: func(reason string) {
			s.syncMCPServers()
			s.broadcast(protocol.EventCatalogChanged, protocol.CatalogChangedParams{Kind: "mcp", Reason: reason})
		},
	})
	// update_assistant_config（助手自改配置）的 server 侧实现：读当前 → 部分
	// 更新 → 写盘 → 广播 configChanged（与 handleAssistantConfig 的 set 同一条
	// 广播路径——多客户端同步）。路径未装配时报「未装配」（fail-fast，不静默
	// 丢改动）。skills/workflow 的 id 校验复用 handleAssistantConfig 的现读校验
	//（无效 id 报人话错误，模型可自行纠正）。**patch 形状刻意不含 mcpServers**
	//（AssistantConfigPatch 四字段钉死）——助手不可自改 MCP 绑定（防 auto 档
	// 自我提权；安装/停用 MCP 服务器始终是用户在拓展页的显式动作）。
	s.treg.SetAssistantConfigFn(func(p tools.AssistantConfigPatch) error {
		cur := s.assistantConfig()
		next := cur
		if p.Name != nil {
			next.Name = *p.Name
		}
		if p.Persona != nil {
			next.Persona = *p.Persona
		}
		if p.Skills != nil {
			next.Skills = *p.Skills
		}
		if p.Workflow != nil {
			next.Workflow = *p.Workflow
		}
		next = next.Normalized()
		if next.Workflow != "" || len(next.Skills) > 0 {
			if err := s.validateAssistantModuleIDs(next.Workflow, next.Skills); err != nil {
				return err
			}
		}
		if err := s.saveAssistantConfig(next); err != nil {
			return err
		}
		s.broadcast(protocol.EventAssistantConfigChanged, s.assistantConfigResult())
		return nil
	})
	// M4：工具目录里的自定义工具（binary）注册进工具注册表——启动时就位，
	// 之后的目录变更由 catalog.tools.* 分支触发同步。
	s.syncDynamicTools()
	s.remoteMu.Lock()
	async := s.asyncStartup
	s.remoteMu.Unlock()
	if async {
		go s.syncMCPServers()
	} else {
		s.syncMCPServers()
	}
	return nil
}

func (s *Server) CloseMCP() {
	s.CloseQQBot()
	if mgr := s.mcpManager(); mgr != nil {
		mgr.Close()
	}
	if s.lspMgr != nil {
		s.lspMgr.Close()
	}
}

func (s *Server) newRuntime(id string) (*agent.Session, error) {
	// 测试观测点（性能审计钉子 TestConcurrentResumeOfBigSessionsDoesNotSerialize）：
	// 记录运行时构建的真实并发度——生产为 nil，一次 nil 比较的开销可忽略。
	if runtimeBuildSpan != nil {
		defer runtimeBuildSpan()()
	}
	sess := agent.New(s.reg, s.treg, func(ev agent.Event) { s.emitEventForSpace(id, false, ev) })
	// 执行会话通告口（2026-12 修订，根因「验收子会话瞎睡 53 分钟」）：后台任务
	// 结束通告按时间线归属投给父会话，子会话自己收不到「它等的那个任务结束了」
	// ——于是 sleep 盲等。挂上本会话的投递口后，job_output(wait=true) 订阅到
	// settle 时经它把通告转进本会话（Notify：忙则轮边界注入、空闲则唤醒开轮）。
	// 回调里经 s.session(id) 取**当前**运行时：子会话运行时生命周期跟着派发走
	//（跑完即注销、续跑时重建），闭包持旧对象会投给死会话。
	sess.SetJobNotify(func(text string) {
		cur, err := s.session(id)
		if err != nil {
			log.Printf("后台任务通告投递失败（会话 %s 不可用）: %v", id, err)
			return
		}
		if err := cur.Notify(text); err != nil {
			log.Printf("后台任务通告对会话 %s 的投递失败: %v", id, err)
		}
	})
	sess.SetProjectDocs(projectDocsReader)
	sess.SetHooks(s.hooksRunner)
	if s.st != nil {
		st := s.st
		sess.SetMemoryPrompt(func(ws string) string {
			return st.FormatMemoriesForPrompt(ws, 1500)
		})
	}
	if s.st != nil {
		sess.SetAgentResolver(&storeAgentResolver{st: s.st})
	}
	if s.stream != nil {
		sess.SetStream(s.stream)
	}
	if s.st != nil {
		// 归属 Agent 记在库里（子会话 = 它自己的 Agent）：按 id 重建运行时（刷新后
		// 打开会话页）时读回来，否则 ModelID() 只能回落主 Agent 的模型——子会话页
		// 会显示一个它没用过的模型。读不到不打断建运行时（显示中性态即可）。
		//
		// **先置位再附着**：附着时要把上下文占用恢复进内存（AttachTo →
		// restoredUsage），而"库里没有占用"那条回落路要按**这个会话的**模型解析窗口
		//（子 Agent 可以绑自己的模型）——顺序反了窗口就按主 Agent 算。
		agentID, err := s.st.SessionAgentID(id)
		if err != nil {
			log.Printf("读会话归属 Agent 失败（模型显示回落主 Agent）: %v", err)
		}
		sess.SetAgentID(agentID)
		// **窗口化附着**（会话切换优化批 4）：恢复运行时只装载尾部窗口
		//（chat.history(tail) 的首屏要的就是它），全量历史在第一次发送/撤回/
		// 压缩时由 agent 层补载（ensureFullHistory，fail-closed）——切大会话
		// 的全量路径读（几十毫秒到秒级）从关键路径上挪走。存储不支持时
		//（AttachToWindowed 内部）自动降级全量，行为与改造前一致。
		if err := sess.AttachToWindowed(s.st, id); err != nil {
			return nil, err
		}
		// 审批档恢复（会话级状态持久化）：AttachTo 已把**落库值**恢复进内存；
		// 空列（老会话/从没改过档）→ 回落 behavior 默认档——只有默认档不是
		// confirm 时才需要显式置位（confirm 是缺省语义），置位同时会把列补上，
		// 之后的恢复就不再走回落。
		if stored, err := s.st.ApprovalOf(id); err != nil {
			log.Printf("读会话审批档失败（回落默认档）: %v", err)
		} else if stored == "" {
			if def := s.behaviorConfig().Approval; def != "" && def != config.ApprovalConfirm {
				sess.SetApproval(def)
			}
		}
	}
	return sess, nil
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 远程访问的门：Enabled 时所有升级必须携带匹配 token（含回环——
		// 公网隧道从本机回环进来）。失败直接 401，不进入 ws 升级。
		if err := s.checkRemoteToken(r); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		conn, err := s.upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Printf("ws 升级失败: %v", err)
			return
		}
		c := &wsClient{
			conn: conn, isLocalAdmin: s.hasValidAdminSecret(r),
			out: make(chan []byte, clientQueueSize), bin: make(chan []byte, binaryQueueDepth(120)),
			done: make(chan struct{}), bc: newDeltaCoalescer(),
		}
		s.mu.Lock()
		s.clients[c] = struct{}{}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.clients, c)
			s.mu.Unlock()
			// 投屏接收者断开即停投屏（screen.go——隐私：没人看还继续捕屏）。
			s.onScreenClientGone(c)
			// close（不只是 conn.Close）：writer goroutine 可能正空闲等队列，
			// 只关连接不关 done 会让它永远等下去（goroutine 泄漏）。
			c.close()
		}()
		// 单 writer goroutine：本连接上所有帧（事件 + 应答）都经它的队列按序写。
		go c.writeLoop()
		// 连接建立即告知服务端身份与忙闲（客户端据此决定初始状态）
		_ = c.enqueue(protocol.NewEvent(protocol.EventReady, protocol.HelloResult{
			Server: "lxcode", Version: protocol.Version, Busy: false,
		}))
		s.serve(c)
	})
}

func (s *Server) serve(c *wsClient) {
	for {
		msgType, data, err := c.conn.ReadMessage()
		if err != nil {
			return // 连接关闭
		}
		if msgType == websocket.BinaryMessage {
			// 二进制帧 = 视频相关控制（当前手机端不主动发；收到即忽略——
			// 但绝不能因二进制帧中断 JSON 读循环或让 json.Unmarshal 报错）。
			continue
		}
		var req protocol.Request
		if err := json.Unmarshal(data, &req); err != nil {
			continue // 非 JSON 帧忽略（与前端 onmessage 的容错一致）
		}
		// **每请求一个 goroutine**（2026-12 性能审计钉子
		// TestSlowRequestDoesNotHeadOfLineBlockPing）：原来 dispatch 在读循环里
		// 同步执行，一个慢请求（大会话历史加载 / 压缩摘要调用）把同一连接上的
		// 后续请求全部队头阻塞——心跳 connection.ping（客户端 3s 超时、连续 2 次
		// 失败即误判断连）跟着遭殃，是「恢复会话失败: 请求超时」的放大器。
		// 应答按 id 配对，乱序到达是 JSON-RPC 语义允许的（前端按 id 路由）；
		// 事件走独立广播路径（broadcast），按 session 的保序不变。
		go func(req protocol.Request) {
			// panic 防护（健壮性加固，2026-10）：每个请求一个 goroutine，任何
			// panic 按 Go 语义打死整个进程。这里 recover → 记日志（stack 完整
			// 落盘）+ 回 JSON-RPC internal error 应答——该请求失败，进程与其他
			// 请求照常运行。
			defer func() {
				if r := recover(); r != nil {
					log.Printf("请求 %s 处理 panic（进程继续运行）: %v\n%s", req.Method, r, debug.Stack())
					if len(req.ID) != 0 && string(req.ID) != "null" {
						c.enqueue(protocol.NewError(req.ID, protocol.CodeInternal,
							"internal error: 请求处理发生内部错误（已记录日志）"))
					}
				}
			}()
			resp := s.dispatch(c, &req)
			// JSON-RPC 2.0 通知（无 id，如高频 screen.input move）：执行但不回发应答帧，
			// 避免每秒数十条无意义回包与投屏视频帧抢占同一条 WS 通道。
			if resp != nil && len(req.ID) != 0 && string(req.ID) != "null" {
				// 应答同样走队列（单写者纪律——gorilla 连接不允许两个并发写者）：
				// 队列满被 fast-fail 时连接已由 enqueue 关闭，读循环随即收尾。
				// 应答也是合帧屏障：先冲刷攒批的 delta，再入队应答——否则 delta
				// 洪水期间攒批的文本会排在（比如）心跳应答之后，被堵回去。
				c.barrierDeltaFlush()
				c.enqueue(resp)
			}
		}(req)
	}
}

func (s *Server) modelList() protocol.ModelListResult {
	return protocol.ModelListResult{Models: s.reg.List(), Roles: s.reg.RoleBindings()}
}

func (s *Server) broadcastModels() {
	s.broadcast(protocol.EventModels, s.modelList())
}

func (s *Server) NotifyModels() { s.broadcastModels() }

func (s *Server) broadcastSessionChanged(id, reason string) {
	s.broadcast(protocol.EventSessionChanged, protocol.SessionChangedParams{ID: id, Reason: reason})
}

func (s *Server) broadcast(method string, params any) {
	// delta 单独分流进该客户端的合帧缓冲（组件 A）：不直接入队，攒批后由
	// 时间/字节阈值或屏障事件冲刷。序列化在合帧冲刷时按合并帧做（只做一次）。
	if dp, ok := params.(protocol.DeltaParams); ok && isDeltaMethod(method) {
		s.mu.Lock()
		clients := make([]*wsClient, 0, len(s.clients))
		for c := range s.clients {
			clients = append(clients, c)
		}
		s.mu.Unlock()
		for _, c := range clients {
			c.enqueueDeltaCoalesced(method, dp)
		}
		return
	}
	ev := protocol.NewEvent(method, params)
	// 序列化**一次**、每客户端只做入队（O(1)）：原先在这里同步逐客户端
	// WriteJSON，慢客户端会把生成流卡满 5s deadline（见 wsClient.out 的注释）。
	b, err := json.Marshal(ev)
	if err != nil {
		log.Printf("广播事件序列化失败（丢弃）: %v", err)
		return
	}
	s.mu.Lock()
	clients := make([]*wsClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		// 非 delta 事件是合帧屏障：先冲刷该客户端攒批的 delta（保序——
		// done/toolCall 不能插到已到达文本的前面），再入队本帧。
		c.barrierDeltaFlush()
		c.enqueueBytes(b)
	}
}

// routes 装配 HTTP 路由（WS 端点 + /health + 附件只读端点 + 远程访问管理）。
// 抽出来是为了测试能对**同一份路由表**起 httptest 服务（Run 与测试零漂移）。
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle(protocol.Path, s.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	// 图片附件只读端点（GET /attachments/<sessionID>/<file>）：前端显示缩略图用。
	// 与 /health 同一个 mux、同一个端口。**套远程访问的 token 门**（与 /rpc 同一份
	// checkRemoteToken）：监听切到 0.0.0.0 后这条 URL 无凭证也 reachable——不套门
	// 等于远程开着时会话附件对外裸奔（remote_test.go 有「无 token 拒绝」的钉子）。
	mux.Handle("/attachments/", s.attachmentsGate(s.handleAttachments))
	// 远程访问管理端点（loopback-only，见 remote.go）
	mux.HandleFunc("/remote-access", s.handleRemoteAccess)
	// QQ 官方机器人 Webhook 回调端点（Ed25519 签名验证，见 qqbot.go）
	mux.HandleFunc(qqBotWebhookPath, s.handleQQBotWebhook)
	// 投屏：壳侧捕屏服务的命令轮询（GET）与推流（POST），均 loopback-only
	//（screen_shell.go——壳在用户桌面会话内，后端在 session 0 抓不了屏）。
	// 2026-10 用户拍板：macOS 暂不做投屏（捕获链 ddagrab/NVENC 是 Windows 专属），
	// darwin 不注册端点——404 是「功能不存在」的最诚实表达；Windows 行为不变。
	if runtime.GOOS != "darwin" {
		mux.HandleFunc("/screen/ctl", s.handleScreenCtl)
		mux.HandleFunc("/screen/stream", s.handleScreenStream)
		mux.HandleFunc("/screen/input", s.handleScreenInput)
	}
	return mux
}

// Run 在 listener.go（监听生命周期 + remote.json 开关热切换）。

func (s *Server) closeAllClients() {
	s.mu.Lock()
	clients := make([]*wsClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.close()
	}
}
