// screen_shell.go —— 壳侧捕屏服务的**后端端**：命令端点（壳轮询）与推流端点
// （壳 POST H.264 Annex B 裸流）。投屏的完整角色划分见 internal/protocol/screen.go。
//
// 为什么是本地回环 HTTP 而不是复用壳↔后端的 WS：壳渲染层的 WS 在渲染进程，
// 主进程另开一条 WS 要改 wsclient 做文本/二进制分路且要处理与 JSON-RPC 抢写；
// 壳本来就要拿后端 HTTP（/health 探测、/remote-access 管理），加两个端点零新依赖。
// 命令端点用**轮询**（在线时 1s、不在线时退避）而不是长连接：投屏启停是秒级
// 事件，轮询的代价（每秒一次 GET）可忽略，换来的是零长连接运维（后端重启/壳
// 重启都自愈，无需重连协议）。
//
// 凭证：两端点仅限回环（壳在本机），另要求壳持有与 remote.json 同源的 token
// （与 /rpc 升级门同一份）——回环上的其他本机进程不应能悄悄开摄像头式的屏幕
// 捕获。remote 未启用（token 空）时不强制。
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/protocol"
)

// shellPollInterval 桌面轻提示的轮询间隔（老壳回落用；新壳走 /screen/ctl?wait=1 长轮询）。
const shellPollInterval = time.Second

// shellCtlHoldIdle / shellCtlHoldActive：/screen/ctl?wait=1 长轮询 hold 上限。
// 空闲时 hold 2s（~0.5 req/s，极低开销），投屏中 hold 1s；任意 screen.start/stop/切参
// 立即广播唤醒（<10ms 响应），彻底消除旧 2.5s 空闲轮询带来的首次起流盲等。
const (
	shellCtlHoldIdle   = 2000 * time.Millisecond
	shellCtlHoldActive = 1000 * time.Millisecond
)

// screenDisconnectGrace 手机接收者意外断线后的宽限期：网络瞬断/切换 Wi-Fi 期间
// 保持桌面 ffmpeg 存活，避免 1~2s 抖动就把捕获进程撕毁重建；宽限期内重连并调用
// screen.start 自动取消计时无缝续播，超时无人接管才停捕屏以守住隐私底线。
const screenDisconnectGrace = 6 * time.Second

// screenCommand 是一次轮询里下发的命令。命令是**电平**而不是边沿：壳按字段
// 现状对齐（want=true 且未跑 → 启动；want=false 且在跑 → 停止），后端重启
// /壳重启不丢意图——不需要 ACK 协议。
type screenCommand struct {
	// Want 运行电平（false = 停）。
	Want bool `json:"want"`
	// Monitor 目标显示器（Want=true 时有效）。
	Monitor int `json:"monitor"`
	// Quality 码率档 low/medium/high/ultra。
	Quality string `json:"quality"`
	// Fps 目标帧率（30/60/120/144；0 = 老协议默认 30）。
	Fps int `json:"fps"`
	// StartEpoch 手机端「开始投屏」意图代数：每次 screen.start（want=true）
	// 递增。电平协议下壳无法区分「电平未变」与「用户又点了一次开始」——熔断
	// 态（want 保持 true）下用户点「重新开始投屏」就是靠 epoch 变化被壳感知
	// 为显式重试（P1-5）。老壳忽略该字段（向后兼容）。
	StartEpoch int `json:"start_epoch"`
}

// shellState 是壳在轮询里上报的自身状态（ffmpeg 进程与编码器事实源在壳）。
type shellState struct {
	Running bool   `json:"running"`
	Monitor int    `json:"monitor"`
	Encoder string `json:"encoder"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	// Quality 壳当前执行的清晰度档（随轮询上报；P1-1：screenState 填
	// ScreenState.Quality——手机端 UI 与「切显示器沿用当前档」以此为据，
	// 缺失时不编造 medium，避免 UI 显示与重置把清晰度打回默认档）。
	Quality string `json:"quality,omitempty"`
	// Fps 壳当前执行的帧率（随轮询上报；0 = 老壳未上报——按默认 30 对待）。
	Fps int `json:"fps,omitempty"`
	// FallbackActive 壳侧主捕获路径失败、正在用兼容模式捕获（GDI 回落等）。
	// 缺省 = 老壳未上报（false 语义），透传到 ScreenState.FallbackActive 供
	// 手机端显示「兼容模式捕获中」。
	FallbackActive bool `json:"fallback_active,omitempty"`
	// Error 非空 = 最近一次失败原因（人话）。
	Error string `json:"error,omitempty"`
	// ErrKind 错误分类（reason/ffmpeg_missing/encoder_unavailable），空 = 普通原因。
	ErrKind string `json:"err_kind,omitempty"`
	// Monitors 随轮询捎带的显示器枚举（壳每次轮询都现枚举，成本可忽略）。
	Monitors []protocol.ScreenMonitor `json:"monitors"`
}

// screenShell 管理壳侧通道的全部状态：命令电平、壳上报缓存、流订阅表。
// 互斥一把（s.mu 换成自己的 mu：屏频道不与 chat 广播路径共享锁）。
type screenShell struct {
	mu sync.Mutex

	// cmd 当前命令电平（.want=false = 无投屏）。
	cmd screenCommand
	// cmdSeq 命令版本序号：每次 setCommand 或宽限期到期停流均递增，配合 cmdWakers
	// 实现 /screen/ctl?wait=1&seq=N 长轮询零延迟唤醒。
	cmdSeq uint64
	// cmdWakers /screen/ctl 长轮询等待者唤醒组。
	cmdWakers inputWaitGroup

	// disconnectGrace 接收者意外断线宽限期（默认 screenDisconnectGrace；单测可调短或置 0）。
	disconnectGrace time.Duration
	// graceTimer / graceGen 断线宽限计时器及代数（防旧回调误停新会话）。
	graceTimer *time.Timer
	graceGen   uint64

	// wantQuality/wantMonitor 是 cmd 的持久副本（want=false 时保档位——手机端
	// 只是停了投屏，下次 start 大概率还是同档）。
	// state 壳最近一次上报（nil = 壳从未上线/超时下线）。
	state    *shellState
	lastSeen time.Time

	// receiverId / receiverClient 当前投屏接收者（手机/Web WS 客户端；空 = 无人看）。
	// 直接持有 *wsClient 引用，144fps 视频转发不再抢全局 s.mu 线性扫 s.clients。
	receiverId     string
	receiverClient *wsClient

	// streaming 壳推流端点当前是否在途（诊断；壳状态上报的 Running 互为校验）。
	// streamGen 每次推流连接建立递增，defer 退出仅在代数匹配时清理状态，防止重叠重连时
	// 旧连接的 defer 误清掉新连接的 streaming 与 lastKeyframe。
	streaming bool
	streamGen uint64

	// lastKeyframe / lastKeyframeAt 最近收到的一帧完整 IDR 关键帧（含 SPS/PPS），
	// 供宽限期重连或切全屏重新挂载接收者时 <50ms 秒推清晰首帧，避免干等 2s 周期 IDR。
	// 停流、切参数或推流连接断开时立刻清空，绝不把旧流参数串给新会话。
	lastKeyframe   []byte
	lastKeyframeAt time.Time

	// inputQueue 投屏控制事件队列（screen.input 入队 → 壳长轮询取走注入）。
	// 锁与本结构同把 mu。
	inputQueue []protocol.ScreenInputParams
	// inputWakers 长轮询等待者唤醒组（enqueueInput 广播）。
	inputWakers inputWaitGroup
}

func newScreenShell() *screenShell {
	return &screenShell{disconnectGrace: screenDisconnectGrace}
}

// cancelGraceLocked 取消在途的断线宽限计时器（必须在 sh.mu 持锁下调用）。
func (sh *screenShell) cancelGraceLocked() {
	sh.graceGen++
	if sh.graceTimer != nil {
		sh.graceTimer.Stop()
		sh.graceTimer = nil
	}
}

// ---- 壳轮询命令端点（GET /screen/ctl） ----

// handleScreenCtl 壳的命令轮询端点。响应即命令；壳的请求体是自身状态上报。
func (s *Server) handleScreenCtl(w http.ResponseWriter, r *http.Request) {
	if !s.screenGate(w, r) {
		return
	}
	if s.shell == nil {
		http.Error(w, "screen 未装配", http.StatusNotImplemented)
		return
	}
	var st shellState
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err == nil && len(b) > 0 {
			if err := json.Unmarshal(b, &st); err != nil {
				http.Error(w, "状态上报不是合法 JSON: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	monitors, changed := s.shell.report(st)
	// 状态变化（启停/编码器/错误）→ 广播 screen.changed（手机与桌面 UI 都据此刷新）。
	if changed {
		s.broadcastScreenChanged()
	}
	var cmd screenCommand
	var seq uint64
	if wq := r.URL.Query().Get("wait"); wq != "" && wq != "0" {
		seqStr := r.URL.Query().Get("seq")
		lastSeq, err := strconv.ParseUint(seqStr, 10, 64)
		cmd, seq = s.shell.waitCommand(r.Context(), lastSeq, seqStr != "" && err == nil)
	} else {
		cmd, seq = s.shell.currentCommandWithSeq()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"cmd":          cmd,
		"seq":          seq,
		"poll_ms":      shellPollInterval.Milliseconds(),
		"idle_poll_ms": shellIdlePoll.Milliseconds(),
		"monitors":     monitors,
	})
}

// shellIdlePoll 壳空闲轮询间隔：必须明显小于 shellStale（保鲜期），避免空闲期
// 两次轮询之间掉出保鲜窗触发虚假的「桌面端壳不在线」；同时让首次投屏起流更快。
const shellIdlePoll = 2500 * time.Millisecond

// report 壳状态入库；返回显示器枚举缓存与「对外可见状态是否变化」。
func (sh *screenShell) report(st shellState) ([]protocol.ScreenMonitor, bool) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.lastSeen = time.Now()
	prev := sh.state
	sh.state = &st
	changed := prev == nil ||
		prev.Running != st.Running || prev.Monitor != st.Monitor ||
		prev.Encoder != st.Encoder || prev.Error != st.Error
	return st.Monitors, changed
}

// setCommand 设置命令电平（start/stop 共用）。monitor/fps 仅 want=true 时生效；
// want=true 时递增意图代数（start epoch，P1-5：壳据此识别「用户又点了一次
// 开始」——熔断态下的显式重试）。want=false 时 epoch 保持（壳在停止分支清零
// 计数，epoch 无消费者）。
func (sh *screenShell) setCommand(want bool, monitor int, quality string, fps int) error {
	sh.mu.Lock()
	sh.cancelGraceLocked()
	prev := sh.cmd
	if want {
		// 仅当「延续同一路在跑的流（参数未变）」时保留最近 IDR 快照供宽限期秒出图；
		// 首次起流或切换显示器/画质/帧率必须清空旧快照。
		if !prev.Want || prev.Monitor != monitor || prev.Quality != quality || prev.Fps != fps {
			sh.lastKeyframe = nil
			sh.lastKeyframeAt = time.Time{}
		}
		sh.cmd = screenCommand{Want: want, Monitor: monitor, Quality: quality, Fps: fps, StartEpoch: sh.cmd.StartEpoch + 1}
	} else {
		// stop 保留 epoch（递增计数只属于 start；清零会让「stop 后 start」
		// 的两次动作在壳侧看起来像同一次）。
		sh.lastKeyframe = nil
		sh.lastKeyframeAt = time.Time{}
		sh.cmd = screenCommand{Want: want, Monitor: monitor, Quality: quality, Fps: fps, StartEpoch: sh.cmd.StartEpoch}
	}
	sh.cmdSeq++
	sh.cmdWakers.broadcast()
	sh.mu.Unlock()
	return nil
}

// currentCommand 当前命令电平快照。
func (sh *screenShell) currentCommand() screenCommand {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.cmd
}

// currentCommandWithSeq 当前命令电平与版本序号快照。
func (sh *screenShell) currentCommandWithSeq() (screenCommand, uint64) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.cmd, sh.cmdSeq
}

// waitCommand 长轮询等待命令版本变化：seq 已变化（或首次无 seq）立即返回；
// 否则最多 hold shellCtlHoldIdle/Active，期间任意 setCommand/宽限到期立即唤醒。
func (sh *screenShell) waitCommand(ctx context.Context, lastSeq uint64, hasSeq bool) (screenCommand, uint64) {
	sh.mu.Lock()
	if !hasSeq || sh.cmdSeq != lastSeq {
		cmd, seq := sh.cmd, sh.cmdSeq
		sh.mu.Unlock()
		return cmd, seq
	}
	hold := shellCtlHoldIdle
	if sh.cmd.Want {
		hold = shellCtlHoldActive
	}
	ch := sh.cmdWakers.channel()
	sh.mu.Unlock()

	timer := time.NewTimer(hold)
	select {
	case <-ch:
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	case <-timer.C:
	case <-ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}

	sh.mu.Lock()
	if ctx.Err() == nil {
		sh.lastSeen = time.Now()
	}
	cmd, seq := sh.cmd, sh.cmdSeq
	sh.mu.Unlock()
	return cmd, seq
}

// shellOnline 壳最近 shellStale 内有上报。
func (sh *screenShell) shellOnline() bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.state != nil && time.Since(sh.lastSeen) < shellStale
}

// shellStale 壳上报的保鲜期（>3× shellIdlePoll，空闲期绝不误判离线；真正断连 8s 内检出）。
const shellStale = 8 * time.Second

// ---- 手机端控制（协议方法） ----

// errScreenShellOffline 壳不在线（后端无从拉 ffmpeg）。
var errScreenShellOffline = errors.New("桌面端壳不在线——请确认电脑上 Lxcode 正在运行")

// startScreen 手机请求开始投屏。前提：壳在线。成功即设置命令电平并返回目标状态。
func (s *Server) startScreen(req *protocol.Request, params json.RawMessage) *protocol.Response {
	if s.shell == nil {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, "投屏未装配")
	}
	var p protocol.ScreenStartParams
	if err := json.Unmarshal(params, &p); err != nil {
		return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
	}
	// 壳在线校验在锁外做（纯读）。
	if !s.shell.shellOnline() {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, errScreenShellOffline.Error())
	}
	if err := s.shell.setCommand(true, normalizeMonitor(p.Monitor), normalizeQuality(p.Quality), normalizeFPS(p.Fps)); err != nil {
		return protocol.NewError(req.ID, protocol.CodeScreenNoMonitor, err.Error())
	}
	return protocol.NewResult(req.ID, s.screenState())
}

// stopScreen 手机请求停止投屏。
func (s *Server) stopScreen(req *protocol.Request, _ json.RawMessage) *protocol.Response {
	if s.shell == nil {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, "投屏未装配")
	}
	s.shell.setCommand(false, 0, "", 0)
	return protocol.NewResult(req.ID, s.screenState())
}

// screenStateQuery screen.state 查询。
func (s *Server) screenStateQuery(req *protocol.Request, _ json.RawMessage) *protocol.Response {
	return protocol.NewResult(req.ID, s.screenState())
}

// screenMonitors 显示器枚举（壳上报缓存；壳不在线时给空表 + shell_online=false）。
func (s *Server) screenMonitors(req *protocol.Request, _ json.RawMessage) *protocol.Response {
	res := protocol.ScreenMonitorsResult{}
	if s.shell != nil {
		s.shell.mu.Lock()
		if s.shell.state != nil && time.Since(s.shell.lastSeen) < shellStale {
			res.Monitors = s.shell.state.Monitors
			res.ShellOnline = true
		}
		s.shell.mu.Unlock()
	}
	if res.Monitors == nil {
		res.Monitors = []protocol.ScreenMonitor{}
	}
	return protocol.NewResult(req.ID, res)
}

// screenState 装配对外状态（真实值来自壳上报；壳不在 = 不活跃）。
func (s *Server) screenState() protocol.ScreenState {
	st := protocol.ScreenState{}
	if s.shell == nil {
		return st
	}
	s.shell.mu.Lock()
	defer s.shell.mu.Unlock()
	if sh := s.shell.state; sh != nil && time.Since(s.shell.lastSeen) < shellStale {
		st.Active = sh.Running
		st.Monitor = sh.Monitor
		st.Encoder = sh.Encoder
		st.Width = sh.Width
		st.Height = sh.Height
		st.Error = sh.Error
		// P1-1：壳上报当前档随状态回传（老壳不上报该键 → 空串，json omitempty
		// 整键缺席——安卓端按「未知，沿用」处理，不重置清晰度）。
		st.Quality = sh.Quality
		// Fps：壳上报当前帧率（老壳不上报 → 0，omitempty 整键缺席——安卓端按
		// 默认 30 对待，不重置帧率选择）。
		st.Fps = sh.Fps
		// 兼容模式捕获位：老壳不上报 → false，omitempty 整键缺席（安卓端不编造）。
		st.FallbackActive = sh.FallbackActive
	}
	st.Receiver = s.shell.receiverId
	return st
}

// broadcastScreenChanged 广播 screen.changed（当前状态快照）。
func (s *Server) broadcastScreenChanged() {
	s.broadcast(protocol.EventScreenChanged, protocol.ScreenChangedParams{State: s.screenState()})
}

// normalizeMonitor 显示器索引归一：GDI 兜底曾上报内部哨兵 -1，或老客户端缓存了负数；
// ddagrab 的 output_idx 合法域为 >= 0，负数一律钳回 0（主显示器）防止起流秒崩。
func normalizeMonitor(m int) int {
	if m < 0 {
		return 0
	}
	return m
}

// normalizeQuality 清晰度档归一（未知值回落 medium）。
func normalizeQuality(q string) string {
	switch q {
	case "low", "high", "ultra":
		return q
	default:
		return "medium"
	}
}

// normalizeFPS 帧率归一（白名单外含 0 = 缺席 → 默认 30；口径在 protocol.NormalizeFPS）。
func normalizeFPS(fps int) int { return protocol.NormalizeFPS(fps) }

// ---- 壳推流端点（POST /screen/stream） ----

// handleScreenStream 壳把 ffmpeg 的 stdout（H.264 Annex B 裸流）按 AU 切帧后
// POST 上来。请求体 = 13 字节帧头 + NAL 载荷，逐帧一发（壳负责切帧与背压丢帧）。
// 响应结束（壳写完当前管道缓冲）即断——壳按错误重试下一帧。
func (s *Server) handleScreenStream(w http.ResponseWriter, r *http.Request) {
	if !s.screenGate(w, r) {
		return
	}
	if s.shell == nil {
		http.Error(w, "screen 未装配", http.StatusNotImplemented)
		return
	}
	gen := s.shell.receiverActiveGen()
	defer s.shell.receiverInactiveGen(gen)
	w.Header().Set("Content-Type", "application/octet-stream")
	rc := http.NewResponseController(w)
	// **必须 EnableFullDuplex**（2026-12 真机「收 1 帧后全停」根因）：Go http.Server
	// 默认半双工——请求体未读完之前，响应缓冲（~4KB）一旦写满，w.Write 阻塞直到
	// 请求体读完。本端点是「边读边转发」的长体回环流：壳的 ClientRequest 在读响应
	// 前先把帧写进推流管道 → 服务端响应缓冲满阻塞 → 回读停 → 壳写停 → 死锁，
	// **首帧之后的流全部卡死**（手机端只见首关键帧，其余帧堆在死锁的管道里）。
	// 半双工保护是给「先收完再回」的普通 handler 用的，这里是全双工场景，必须
	// 显式解除（Go 1.20+；本机 Go 版本实测：解除后 50 块全通，不解除只回 ~1-3KB）。
	if err := rc.EnableFullDuplex(); err != nil {
		// HTTP/1.1 over TCP 恒支持，理论不可达；失败维持旧行为（首帧可达）。
		log.Printf("screen/stream EnableFullDuplex 失败（维持半双工）: %v", err)
	}
	_ = rc.SetWriteDeadline(time.Time{})
	flusher, _ := w.(http.Flusher)
	// 先发送 200 OK 响应头并 flush，让推流客户端立刻确认通路建立；
	// 不再把收到的视频流原样写回响应体（壳只 resume 丢弃响应体，回写会白白翻倍回环带宽与帧延迟）。
	w.WriteHeader(http.StatusOK)
	if flusher != nil {
		flusher.Flush()
	}
	buf := make([]byte, 64*1024)
	// 帧边界切分器：Read 不保证按壳的写边界返回（一次 Read 可能含多帧或半帧），
	// 按 13 字节帧头切完整帧再转发（screenDeframer.feed）——整块透传会让接收端
	// 丢粘连帧里的关键帧（csd 拿不到 → 黑屏 2s）。
	df := &screenDeframer{}
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			// 转发给接收者（手机 WS 二进制帧，逐帧）。转发是**非阻塞**的
			//（接收者队列满即丢帧，见 screen.go）。
			df.feed(buf[:n], s.screenFrameForwarder)
		}
		if err != nil {
			return
		}
	}
}

// receiverActive / receiverInactive：推流连接的存活标记（壳推流端点在途 =
// 壳确实在推流；壳的状态上报也带 Running，两者互为校验——当前只用于诊断）。
func (sh *screenShell) receiverActiveGen() uint64 {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.streamGen++
	sh.streaming = true
	return sh.streamGen
}

func (sh *screenShell) receiverInactiveGen(gen uint64) {
	sh.mu.Lock()
	if sh.streamGen == gen {
		sh.streaming = false
		sh.lastKeyframe = nil
		sh.lastKeyframeAt = time.Time{}
	}
	sh.mu.Unlock()
}

func (sh *screenShell) receiverActive() bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	prev := sh.streaming
	sh.streamGen++
	sh.streaming = true
	return prev
}

func (sh *screenShell) receiverInactive() {
	sh.mu.Lock()
	sh.streaming = false
	sh.lastKeyframe = nil
	sh.lastKeyframeAt = time.Time{}
	sh.mu.Unlock()
}

// screenGate 屏端点的门：回环 + token（与 /rpc 同一份 remote.json 门）。
// token 为空（远程访问未开启）时不强制——回环单用户形态与 /health 同级。
func (s *Server) screenGate(w http.ResponseWriter, r *http.Request) bool {
	if !s.requireLocalAdmin(w, r) {
		return false
	}
	ra := s.remoteConfig()
	if ra.Token != "" {
		tok := r.URL.Query().Get("token")
		if tok == "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			tok = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(ra.Token)) != 1 {
			http.Error(w, "屏端点令牌无效", http.StatusUnauthorized)
			return false
		}
	}
	return true
}
