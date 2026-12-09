package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// sharedTransport 是全进程共享的 LLM HTTP 连接池：Go 默认 http.DefaultTransport
// 的 MaxIdleConnsPerHost=2，并发子 Agent 超过 2 个时每轮都会拆连重做 TCP/TLS 握手；
// 提高单主机空闲池上限并启用 HTTP/2，消除多子 Agent 并发握手抖动。
var sharedTransport = &http.Transport{
	Proxy: http.ProxyFromEnvironment,
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          128,
	MaxIdleConnsPerHost:   32,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   15 * time.Second,
	ExpectContinueTimeout: time.Second,
}

// anthropicCacheDisabledEndpoints 记录曾因 cache_control / 结构化 system 400 拒收而
// 自动降级的端点 URL，后续请求直接跳过 cache_control，避免重复多吃一次 400 往返。
var anthropicCacheDisabledEndpoints sync.Map

// defaultTimeout 本地慢推理给足（云端版同款 300s）。
const defaultTimeout = 300 * time.Second

// retryBackoff 是非流式与流式调用的指数退避间隔（共 3 次重试）；测试改小以避免真等。
var retryBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// emitFinalGrace 是终态事件投递的宽限窗：消费端已收尾（通道满/无读者）时，
// 终态事件在缓冲里等这么久——真实消费者的最后一读窗口（排空模式 / 循环收尾）
// 覆盖得住；宽限耗尽仍无人收才放弃（泵与解析 goroutine 退出，不永久泄漏）。
// 泄漏修复的平衡点：直发（无窗）会挂死；纯 select 双路会丢取消场景的终态事件
//（TestOpenAIStreamCancel 抓到的回归）。测试改小避免真等。
var emitFinalGrace = 100 * time.Millisecond

// Client 是一次配置、多处复用的对话客户端（无状态，并发安全）。
type Client struct {
	cfg        Config
	httpClient *http.Client // 非流式：整体超时（含响应读取）
	streamHTTP *http.Client // 流式：无整体超时——慢端点长文会被截断（实测
	// mytai.opencecs.com：思考 67s + 生成，300s 超时会砍长回复的中段）；
	// 取消靠 ctx（TUI 的 esc），stall 场景由调用方决定何时放弃
	url string // 归一化后的端点
}

// New 构造客户端：校验必填、按格式归一化 URL、固化超时。
func New(cfg Config) (*Client, error) {
	if cfg.Model == "" {
		return nil, fmt.Errorf("model 不能为空")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("base_url 必须是带 http(s) scheme 的完整地址: %q", cfg.BaseURL)
	}
	if cfg.Format == "" {
		cfg.Format = FormatOpenAI
	}
	switch cfg.Format {
	case FormatOpenAI, FormatAnthropic:
	default:
		return nil, fmt.Errorf("format 必须是 %q 或 %q: %q", FormatOpenAI, FormatAnthropic, cfg.Format)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	var endpoint string
	if cfg.Format == FormatAnthropic {
		endpoint = anthropicMessagesURL(base)
	} else {
		endpoint = chatCompletionsURL(base)
	}
	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: timeout, Transport: sharedTransport},
		streamHTTP: &http.Client{Transport: sharedTransport},
		url:        endpoint,
	}, nil
}

// chatCompletionsURL 归一化 OpenAI 端点：裸地址 / 带 /v1 / 完整路径统一
// （云端版 chatCompletionsURL 同款逻辑，llama.cpp 与 vLLM 都吃这三种写法）。
func chatCompletionsURL(base string) string {
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

// anthropicMessagesURL 归一化 Anthropic 端点到 /v1/messages。
func anthropicMessagesURL(base string) string {
	if strings.HasSuffix(base, "/messages") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

// requestOpts 是请求级选项（Option 模式）。
type requestOpts struct {
	tools       []Tool
	temperature float64
	maxTokens   int
	thinking    *bool  // tri-state：nil = 不传（Qwen3 chat_template_kwargs，仅 openai/vLLM 生效）
	effort      string // 推理强度档位（空 = 不传）；openai → reasoning_effort，anthropic → thinking budget
}

// Option 是 Chat/ChatStream 的请求级选项。
type Option func(*requestOpts)

// WithTools 声明可用工具（function calling）。
func WithTools(tools []Tool) Option { return func(o *requestOpts) { o.tools = tools } }

// WithTemperature 采样温度。0 值 = 不传，让服务端用默认值——
// 云端版血泪教训：显式传 1.0 曾导致随机性过高、工具调用意愿下降。
func WithTemperature(v float64) Option { return func(o *requestOpts) { o.temperature = v } }

// WithMaxTokens 输出上限。openai 0 值不传；anthropic 必填，走保守默认。
func WithMaxTokens(n int) Option { return func(o *requestOpts) { o.maxTokens = n } }

// WithThinking 控制 Qwen3 类模型的思考链（vLLM chat_template_kwargs.enable_thinking，
// 仅 openai 格式生效；anthropic 侧忽略）。
func WithThinking(on bool) Option { return func(o *requestOpts) { o.thinking = &on } }

// WithEffort 推理强度（minimal/low/medium/high）。调用方负责能力门控——
// 只对声明了 reasoning 能力的模型附加（对不支持的端点传参会直接 400）。
// openai 格式 → reasoning_effort；anthropic 格式 → thinking budget_tokens
// （minimal=1024 … high=32768，budget ≥ max_tokens 时自动抬高 max_tokens）。
// 空串是 no-op。
func WithEffort(e string) Option { return func(o *requestOpts) { o.effort = e } }

func applyOpts(opts []Option) requestOpts {
	var o requestOpts
	for _, f := range opts {
		f(&o)
	}
	return o
}

// Chat 非流式对话：网络错误/5xx/429 指数退避重试（默认 1s、2s，共 3 次；
// 429 的 Retry-After 可解析时用它，钳到 10s），其余 4xx 短路。
func (c *Client) Chat(ctx context.Context, msgs []Message, opts ...Option) (*ChatResult, error) {
	var lastErr error
	for attempt := 0; attempt <= len(retryBackoff); attempt++ {
		res, err := c.chatOnce(ctx, msgs, applyOpts(opts))
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable(err) {
			return nil, err
		}
		if attempt < len(retryBackoff) {
			logRetry(err, attempt+1, len(retryBackoff))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(retryWaitDelay(err, attempt)):
			}
		}
	}
	return nil, lastErr
}

// retryable：5xx/网络错误/429 重试；其余 4xx（鉴权/参数）与 ctx 取消不重试。
// 429 单列：它是限流不是参数错，等一等就能过——等待时长按 Retry-After（见 retryDelay）。
func retryable(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode == http.StatusRequestTimeout {
			return true
		}
		return apiErr.StatusCode >= 500
	}
	return true
}

// retryWaitDelay 在 retryDelay 基础上叠加 ±25% 随机抖动（仅对 ≥100ms 生效，避免并行子 Agent
// 在 429/5xx 后同拍撞墙引发雷群效应，同时保持毫秒级单元测试确定性）。
func retryWaitDelay(err error, attempt int) time.Duration {
	d := retryDelay(err, attempt)
	if d < 100*time.Millisecond {
		return d
	}
	jitter := float64(d) * (0.75 + rand.Float64()*0.5)
	return time.Duration(jitter)
}

// retryDelay 计算一次重试前的等待：端点给了可解析的 Retry-After 就用它
//（钳到 maxRetryAfter——限流窗口可能长达几十分钟，照等会把用户挂在界面上），
// 否则按固定退避表。Chat 与 ChatStream 共用一份，两条路径的节奏必须一致。
func retryDelay(err error, attempt int) time.Duration {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		if apiErr.RetryAfter > maxRetryAfter {
			return maxRetryAfter
		}
		return apiErr.RetryAfter
	}
	if attempt < len(retryBackoff) {
		return retryBackoff[attempt]
	}
	return retryBackoff[len(retryBackoff)-1]
}

// logRetry 在每次实际发起重试前打一行后端日志（服务形态落文件、dev 形态
// 落 stderr）：网关类瞬态故障（504 等）对用户只表现为「发送失败」，可观测
// 性全靠这一行——没有它就无法区分「端点持续故障」与「瞬态抖动已被吸收」。
// n 是本次是第几次重试、total 是重试预算（不含首次尝试）。
func logRetry(err error, n, total int) {
	log.Printf("LLM 请求失败（%v），重试 %d/%d", err, n, total)
}

func (c *Client) chatOnce(ctx context.Context, msgs []Message, o requestOpts) (*ChatResult, error) {
	if c.cfg.Format == FormatAnthropic {
		return c.anthropicChat(ctx, msgs, o)
	}
	return c.openaiChat(ctx, msgs, o)
}

// post 发 JSON 请求并读回（状态码由调用方判断）。鉴权头按格式由适配器设置。
// 第三返回值是响应头（Retry-After 的取数源——429 限流重试要用）。
func (c *Client) post(ctx context.Context, payload any, headers map[string]string) (int, []byte, http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("序列化请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("构造请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, nil, fmt.Errorf("请求已取消: %w", ctx.Err())
		}
		return 0, nil, nil, fmt.Errorf("请求失败（端点未启动?）: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // 8MB 上限防御
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("读取响应: %w", err)
	}
	return resp.StatusCode, raw, resp.Header, nil
}

// postStream 发起流式 POST，成功（2xx）返回响应体供 SSE 解析。
func (c *Client) postStream(ctx context.Context, payload any, headers map[string]string) (io.ReadCloser, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.streamHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("请求已取消: %w", ctx.Err())
		}
		return nil, fmt.Errorf("请求失败（端点未启动?）: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 读满 16KB 再判溢出/图片超限，避免代理冗长元数据把真正错误消息挤出 512B 截断窗。
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		resp.Body.Close()
		// Retry-After 一并解析（429 限流的等待依据，Chat/ChatStream 共用）
		return nil, newAPIError(resp.StatusCode, string(raw), resp.Header)
	}
	return resp.Body, nil
}

// ChatStream 流式对话。连接与状态码错误同步返回；解析在后台 goroutine，
// 事件经通道投递，通道关闭即流结束。中断（断流/取消）以 error 事件收尾，
// Result 携带已生成的部分内容——不整体丢弃。
//
// 流式**受限重试**（2026-10-10：网关超时/5xx 不再一碰就断）：与 Chat 同一套
// 节奏（1s/2s，共 3 次尝试），安全边界只有一条——**已向调用方交付过任何事件
// （delta/tool_call）就不能重试**，否则同一段输出会被重复交给用户。所以：
//   - 连接期失败（非 2xx / 网络错误）：一个事件都没交付过，同步退避后重试；
//   - 首个事件就是 error 且此前零交付（首事件前断流）：pumpStream 丢弃它退避重试；
//   - 已交付过事件后的失败：原样转发错误（partial 语义不变，调用方按现状处理）。
//
// ctx 取消与 4xx（含 IsContextOverflow）不重试。重试对上层透明：交付 0 事件
// 意味着 turn 层还没 emit 过任何东西，重试不产生重复输出。
func (c *Client) ChatStream(ctx context.Context, msgs []Message, opts ...Option) (<-chan StreamEvent, error) {
	o := applyOpts(opts)
	var lastErr error
	for attempt := 0; attempt <= len(retryBackoff); attempt++ {
		if attempt > 0 {
			// 退避（Retry-After 优先）；ctx 取消就放弃
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(retryWaitDelay(lastErr, attempt-1)):
			}
		}
		ch, err := c.chatStreamOnce(ctx, msgs, o)
		if err == nil {
			// 连上了：剩余的重试预算交给搬运 goroutine（首事件前断流用它重试）。
			return c.pumpStream(ctx, ch, msgs, o, len(retryBackoff)-attempt), nil
		}
		lastErr = err
		if ctx.Err() != nil || !retryable(err) {
			return nil, err
		}
		if attempt < len(retryBackoff) {
			logRetry(err, attempt+1, len(retryBackoff))
		}
	}
	return nil, lastErr
}

// chatStreamOnce 发起一次流式调用（不做重试——重试逻辑在 ChatStream/pumpStream）。
func (c *Client) chatStreamOnce(ctx context.Context, msgs []Message, o requestOpts) (<-chan StreamEvent, error) {
	if c.cfg.Format == FormatAnthropic {
		return c.anthropicStream(ctx, msgs, o)
	}
	return c.openaiStream(ctx, msgs, o)
}

// pumpStream 把底层流事件搬运给调用方，并对「一个事件都没交付就失败」的流
// 做受限重试（剩余预算 retriesLeft 由 ChatStream 按已消耗的尝试数递减）。
//
// 为什么在搬运层做：mid-stream 的失败以 EventError 事件到达，只有搬运方能
// 在把它交给调用方之前判断「之前交付过几个事件」。已交付 >0 时错误原样冒泡
//（partial 语义不变）；零交付时可安全重试——丢弃这次流，退避后重新发起。
func (c *Client) pumpStream(ctx context.Context, ch <-chan StreamEvent, msgs []Message, o requestOpts, retriesLeft int) <-chan StreamEvent {
	out := make(chan StreamEvent, 64)
	go func() {
		defer close(out)
		delivered := 0 // 已向调用方交付的事件数（重试安全边界的唯一判据）
		var pendingErr error
		pumpAttempt := 0 // 泵内的重试序号（默认退避表的游标）
		for {
			// 退避后重新发起（pendingErr 非空 = 上一次流在零交付处失败）
			if pendingErr != nil {
				select {
				case <-ctx.Done():
					// 取消不重试：错误原样交给调用方（partial 语义由它处理）
					emitFinal(ctx, out, StreamEvent{Type: EventError, Err: pendingErr})
					return
				case <-time.After(retryWaitDelay(pendingErr, pumpAttempt-1)):
				}
				next, err := c.chatStreamOnce(ctx, msgs, o)
				if err != nil {
					if ctx.Err() != nil || !retryable(err) || retriesLeft <= 0 {
						emitFinal(ctx, out, StreamEvent{Type: EventError, Err: err})
						return
					}
					logRetry(err, len(retryBackoff)-retriesLeft+1, len(retryBackoff))
					retriesLeft--
					pumpAttempt++
					pendingErr = err
					continue
				}
				ch = next
				pendingErr = nil
			}
			retry := false
			for ev := range ch {
				if ev.Type == EventError && delivered == 0 && retriesLeft > 0 && ctx.Err() == nil && retryable(ev.Err) {
					// 首个事件就是错误且零交付：丢弃，退避重试
					logRetry(ev.Err, len(retryBackoff)-retriesLeft+1, len(retryBackoff))
					pendingErr = ev.Err
					retriesLeft--
					pumpAttempt++
					retry = true
					break
				}
				delivered++
				// 增量经 emit：调用方 ctx 取消（消费端已放弃读取）时放弃投递并退出
				//——直发 `out <- ev` 会在消费端收尾后永久阻塞（goroutine 泄漏）。
				// 终态（done/error）走 emitFinal：排空模式（turn.go）取消后仍要读到
				// 终态事件，增量丢弃、终态不能丢（见 emitFinal 的宽限注释）。
				if ev.Type == EventDone || ev.Type == EventError {
					emitFinal(ctx, out, ev)
					continue
				}
				if !emit(ctx, out, ev) {
					// ctx 已取消：不再转发后续增量，但继续排空源通道把带 partial 的终态事件送出
					for rem := range ch {
						if rem.Type == EventDone || rem.Type == EventError {
							emitFinal(ctx, out, rem)
							break
						}
					}
					return
				}
			}
			if !retry {
				return // 正常结束（done/error 均已交付）
			}
		}
	}()
	return out
}

// ChatAuto 是"可靠优先"的统一对话入口：按格式分流——
//   - anthropic 格式 → 永远流式：其工具调用经显式事件下发
//     （content_block_start type=tool_use + input_json_delta），实测
//     mytai.opencecs.com 的 anthropic 侧完全规范（rawstream5），流式 +
//     工具共存，思考链也可见；
//   - openai 格式 + 声明了工具 + cfg.StreamTools 未开启 → 非流式（结果转
//     事件回放，形态与 ChatStream 一致，消费方无感）：部分端点的 openai
//     流式会丢 tool_calls（同端点实测：思考心跳后直接 [DONE]，工具调用
//     被吞——模型说"我来帮您查看"然后没了），而非流式的 tool_calls 完整；
//   - openai 格式 + 声明了工具 + cfg.StreamTools 开启 → 流式直走
//     ChatStream（2026-10-13 新增，per-model 能力位：GLM-5.3-Flash 实测
//     流式 tool_calls 完整——index 聚合/finish_reason=tool_calls/usage
//     全部规范，见 temp/stream-tools-probe 探测记录）。开关只对显式实测
//     开启的模型生效，缺省关闭 = 旧行为，不留探测式自动降级。
func (c *Client) ChatAuto(ctx context.Context, msgs []Message, opts ...Option) (<-chan StreamEvent, error) {
	o := applyOpts(opts)
	if c.cfg.Format == FormatAnthropic || len(o.tools) == 0 || c.cfg.StreamTools {
		return c.ChatStream(ctx, msgs, opts...)
	}
	res, err := c.Chat(ctx, msgs, opts...)
	if err != nil {
		return nil, err
	}
	ch := make(chan StreamEvent, 4)
	go func() {
		defer close(ch)
		if res.Message.Content != "" {
			if !emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: res.Message.Content, Replay: true}) {
				return
			}
		}
		if res.Message.ReasoningContent != "" {
			if !emit(ctx, ch, StreamEvent{Type: EventReasoning, TextDelta: res.Message.ReasoningContent, Replay: true}) {
				return
			}
		}
		for _, tc := range res.Message.ToolCalls {
			if !emit(ctx, ch, StreamEvent{Type: EventToolCall, ToolCall: tc, Replay: true}) {
				return
			}
		}
		emitFinal(ctx, ch, StreamEvent{Type: EventDone, Result: res, Replay: true})
	}()
	return ch, nil
}

// emit 投递增量事件；ctx 取消时放弃（终态事件用 emitFinal，必须送达）。
//
// 取消分支带**缓冲非满钳制**：Go 的 select 随机选分支，ctx 已断但缓冲还有空间时
// 也可能选中取消分支——增量被无谓丢弃。缓冲可收下时照常投递（TPS 断言钳过这个
// 随机性：不做钳制的话 64 次里必有一轮命中取消分支），只有「缓冲满/无读者」
// 这一刻才走取消逃生门。
func emit(ctx context.Context, ch chan<- StreamEvent, ev StreamEvent) bool {
	select {
	case ch <- ev:
		return true
	default:
	}
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// emitFinal 投递终态事件（done/error）。**必须送达的语义靠宽限窗实现**：
//   - 正常路径（消费端在读）：直发送达；
//   - 消费端已收尾（无人读、通道满）：终态事件在缓冲里等一个宽限窗
//    （emitFinalGrace = 100ms）——真实消费者（turn.go 的排空模式、循环排空）
//     收尾前的最后一读窗口足够覆盖；宽限耗尽仍无人收才放弃返回，泵与底层
//     解析 goroutine 得以退出（否则永久阻塞在直发上，goroutine 泄漏）。
//
// 为什么不用纯 select 双路（ch / ctx.Done()）：turn.go 的排空模式契约是「取消
// 后继续消费流的终态事件」——ctx 已断时终态事件恰是唯一要送达的东西，纯双路
// 会让它必丢（TestOpenAIStreamCancel 抓到的回归）。纯直发又会挂死（修复前形态）。
func emitFinal(ctx context.Context, ch chan<- StreamEvent, ev StreamEvent) bool {
	select {
	case ch <- ev:
		return true
	default:
	}
	// 缓冲满/无读者：在宽限窗内等真实消费者排空通道
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		// ctx 已断：终态恰是取消场景最需要送达的（partial/aborted 语义）——
		// 再给宽限窗；ctx 未断时宽限窗本身就是唯一等待。
		select {
		case ch <- ev:
			return true
		case <-time.After(emitFinalGrace):
			return false
		}
	case <-time.After(emitFinalGrace):
		return false
	}
}
