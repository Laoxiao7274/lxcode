package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
)

// Anthropic Messages 适配：消息模型双向转换 + wire 格式。
// 关键差异（docs/01-model-management.md §4.3 约定）：
//   - system 消息 → 顶层 system 字段（Anthropic 无 system role）
//   - role=tool 消息 → user 消息里的 tool_result 块；**连续的 tool 结果合并进
//     同一条 user 消息**（一条 assistant 的全部 tool_use 必须在紧接着的下一条
//     消息里拿到结果，否则 400 拒收整轮——并行工具调用的轮次必踩）
//   - ToolCalls.Function.Arguments 字符串 ↔ tool_use.input 对象
//   - thinking 块签名原样透传（换模型即失效，不解释）
//   - max_tokens 必填：未配置时用保守默认

const (
	anthropicVersion          = "2023-06-01"
	anthropicDefaultMaxTokens = 4096
)

// effortBudget 档位 → thinking budget（token）。API 硬约束：≥1024 且
// < max_tokens；budget 抬高时 max_tokens 不足会自动补（见 convertToAnthropic）。
var effortBudget = map[string]int{
	"minimal": 1024,
	"low":     4096,
	"medium":  16384,
	"high":    32768,
}

// anthropicCacheControl 是 Anthropic Prompt Caching 断点标记。
type anthropicCacheControl struct {
	Type string `json:"type"` // 恒 "ephemeral"
}

// anthropicSystemBlock 是结构化 system 提示块（挂 cache_control 时使用）。
type anthropicSystemBlock struct {
	Type         string                 `json:"type"` // 恒 "text"
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicRequest 是 /v1/messages 请求体。
type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      any                `json:"system,omitempty"` // string 或 []anthropicSystemBlock
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicToolDef `json:"tools,omitempty"`
	Stream      bool               `json:"stream,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	Thinking    *struct {
		Type         string `json:"type"`
		BudgetTokens int    `json:"budget_tokens"`
	} `json:"thinking,omitempty"` // 推理强度档位映射的思考预算（仅推理模型——调用方负责能力门控）
}

type anthropicMessage struct {
	Role    string                  `json:"role"` // user | assistant
	Content []anthropicContentBlock `json:"content"`
}

// anthropicContentBlock 是 content 数组里的块（text/thinking/tool_use/tool_result/image）。
// 不同块的专用字段靠 omitempty 共存。
type anthropicContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// thinking 块
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
	// tool_use 块
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// tool_result 块。Content 用 any：普通结果持有 string（与旧形态逐字节一致），
	// 带图结果（read_image 的视觉注入）持有块数组（text + image——Anthropic
	// 官方形态：tool_result 的 content 可为字符串或块数组）。
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   any    `json:"content,omitempty"`
	// image 块（视觉请求）：source 用 base64 形态——媒体字节只在请求构造
	// 瞬间由 loader 读出并编码（见 images.go 的分层纪律）。
	Source       *anthropicImageSource  `json:"source,omitempty"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicImageSource 是 image 块的 base64 源（media_type 限白名单内 mime）。
type anthropicImageSource struct {
	Type      string `json:"type"` // 恒 "base64"
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicToolDef struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	InputSchema  json.RawMessage        `json:"input_schema"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicResponse 是 /v1/messages 非流式响应。
type anthropicResponse struct {
	Content    []anthropicContentBlock `json:"content"`
	StopReason string                  `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		// 缓存两桶：anthropic 的 input_tokens **不含**缓存部分，命中/写入另计
		// （prompt 侧总量 = 三者之和，见 llm.ChatResult 的字段分工）
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

// anthropicChat 非流式调用（anthropic 格式）。
func (c *Client) anthropicChat(ctx context.Context, msgs []Message, o requestOpts) (*ChatResult, error) {
	useCache := c.anthropicPromptCacheEnabled()
	payload, cached, err := convertToAnthropicWithCache(c.cfg.Model, msgs, o, false, useCache)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{"anthropic-version": anthropicVersion}
	if c.cfg.APIKey != "" {
		headers["x-api-key"] = c.cfg.APIKey
	}
	status, raw, hdr, err := c.post(ctx, payload, headers)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		apiErr := newAPIError(status, string(raw), hdr)
		// 非标中转站若拒收 cache_control 或结构化 system 数组，自动降级重发一次并记住该端点。
		if cached && isAnthropicCacheUnsupportedError(apiErr) {
			anthropicCacheDisabledEndpoints.Store(c.url, struct{}{})
			log.Printf("端点 %s 不支持 Anthropic prompt cache，已自动降级为普通请求: %v", c.url, apiErr)
			plain, _, convErr := convertToAnthropicWithCache(c.cfg.Model, msgs, o, false, false)
			if convErr != nil {
				return nil, convErr
			}
			status, raw, hdr, err = c.post(ctx, plain, headers)
			if err != nil {
				return nil, err
			}
			if status < 200 || status >= 300 {
				return nil, newAPIError(status, string(raw), hdr)
			}
		} else {
			return nil, apiErr
		}
	}
	var ar anthropicResponse
	if err := json.Unmarshal(raw, &ar); err != nil {
		return nil, fmt.Errorf("解析响应: %w", err)
	}
	return anthropicResult(&ar), nil
}

// anthropicPromptCacheEnabled 判断当前客户端是否应尝试挂 Anthropic cache_control。
func (c *Client) anthropicPromptCacheEnabled() bool {
	if c.cfg.PromptCache != nil {
		if !*c.cfg.PromptCache {
			return false
		}
		// 显式开启仍尊重运行时已确认的端点不兼容标记，避免每次多打一次 400。
		_, disabled := anthropicCacheDisabledEndpoints.Load(c.url)
		return !disabled
	}
	_, disabled := anthropicCacheDisabledEndpoints.Load(c.url)
	return !disabled
}

// isAnthropicCacheUnsupportedError 判断 400 错误是否由非标代理不认 cache_control
// 或不认数组形态 system 引起。严格限定在 400 + 明确关键词，避免误吞上下文溢出等业务错。
func isAnthropicCacheUnsupportedError(err error) bool {
	var apiErr *APIError
	if err == nil {
		return false
	}
	if e, ok := err.(*APIError); ok {
		apiErr = e
	}
	if apiErr == nil || apiErr.StatusCode != 400 {
		return false
	}
	low := strings.ToLower(apiErr.Body)
	if strings.Contains(low, "cache_control") {
		return true
	}
	if strings.Contains(low, "system") && (strings.Contains(low, "string") || strings.Contains(low, "array") || strings.Contains(low, "expected")) {
		return true
	}
	return false
}

// convertToAnthropic 兼容保留的旧签名（默认不强加缓存，供内部/单测直接构造纯请求）。
func convertToAnthropic(model string, msgs []Message, o requestOpts, stream bool) (*anthropicRequest, error) {
	req, _, err := convertToAnthropicWithCache(model, msgs, o, stream, false)
	return req, err
}

// convertToAnthropicWithCache 把统一消息模型转为 Anthropic 请求形态；enableCache 为 true
// 且满足缓存门限时挂最多 4 个 ephemeral cache_control 断点，实现跨轮 KV 复用。
//
// 两条 wire 硬约束（都由实测 400 换来的）：
//   - **一条 assistant 里的全部 tool_use 必须在紧接着的下一条消息里拿到对应
//     tool_result**——所以连续的 tool 结果要合并成一条 user 消息（多条独立消息
//     会被拒收整轮：`messages.N: tool_use ids were found without tool_result
//     blocks immediately after`）。并行工具调用（主 Agent 一次派两个子任务）
//     的轮次必踩这条，2026-09-23 实测；
//   - 配对缺失时补齐合成结果（见 backfillToolResults）——历史里缺一条结果的
//     畸形轮次曾经让整个会话再也发不出请求，读侧兜底比让会话变砖好。
func convertToAnthropicWithCache(model string, msgs []Message, o requestOpts, stream bool, enableCache bool) (*anthropicRequest, bool, error) {
	req := &anthropicRequest{Model: model, MaxTokens: anthropicDefaultMaxTokens, Stream: stream}
	if o.maxTokens > 0 {
		req.MaxTokens = o.maxTokens
	}
	if o.temperature > 0 {
		req.Temperature = &o.temperature
	}
	if o.effort != "" {
		// thinking 开启时 API 硬约束 budget < max_tokens：预算盖过输出上限时
		// 抬高 max_tokens（给正文留 4096）。模型真实上限不足会以 400 显式报错，
		// 不静默截断档位。
		budget := effortBudget[o.effort]
		if budget == 0 {
			budget = effortBudget["medium"] // 未知档位（防御）回落中档
		}
		if req.MaxTokens <= budget {
			req.MaxTokens = budget + 4096
		}
		req.Thinking = &struct {
			Type         string `json:"type"`
			BudgetTokens int    `json:"budget_tokens"`
		}{Type: "enabled", BudgetTokens: budget}
	}
	for _, t := range o.tools {
		req.Tools = append(req.Tools, anthropicToolDef{
			Name: t.Name, Description: t.Description, InputSchema: t.Parameters,
		})
	}
	var system []string
	// lastToolResults：上一条 user 消息如果"专收工具结果"，记住它的下标以便
	// 把后续结果并进去（Anthropic 要求一条 assistant 的全部 tool_use 在同一
	// 下一条消息里拿到结果）。-1 = 上一条不是这种消息。
	lastToolResults := -1
	for _, m := range msgs {
		switch m.Role {
		case "system":
			system = append(system, m.Content)
			lastToolResults = -1
		case "user":
			// 带图 user 消息：text 块 + image 块（base64 请求构造瞬间编码）。
			// 读取失败 fail-open：跳过该图，text 尾部追加提示，不中断请求。
			// 空 user 正文（无图）：不发空 text 块——真 Anthropic 对
			// "text content blocks must contain non-whitespace text" 400 拒收，
			// 空消息（history 里确实存在：撤销/占位路径的产物）按 openai 路径
			// 同款策略整条跳过（emptywire.go 的清洗纪律，两路径对称）。
			if len(m.Images) > 0 {
				text := m.Content
				imgs, note := loadImages(m.Images)
				if note != "" {
					text += note
				}
				blocks := []anthropicContentBlock{}
				if text != "" {
					blocks = append(blocks, anthropicContentBlock{Type: "text", Text: text})
				}
				for _, im := range imgs {
					blocks = append(blocks, anthropicContentBlock{Type: "image",
						Source: &anthropicImageSource{Type: "base64", MediaType: im.mime, Data: im.b64}})
				}
				req.Messages = append(req.Messages, anthropicMessage{Role: "user", Content: blocks})
				lastToolResults = -1
				break
			}
			if m.Content == "" {
				// 空正文（且无图）：不发空 text 块，整条跳过（同 openai 路径）。
				lastToolResults = -1
				continue
			}
			req.Messages = append(req.Messages, anthropicMessage{Role: "user",
				Content: []anthropicContentBlock{{Type: "text", Text: m.Content}}})
			lastToolResults = -1
		case "assistant":
			// 纯空 assistant（无正文无思考无调用）：整条跳过——anthropicToBlocks
			// 的兜底会给它发空 text 块，真 Anthropic 对空 text 块 400 拒收；
			// 与 openai 路径同款清洗（emptywire.go 的纪律，两路径对称）。
			if m.Content == "" && m.ReasoningContent == "" && len(m.ToolCalls) == 0 {
				lastToolResults = -1
				continue
			}
			req.Messages = append(req.Messages, anthropicMessage{Role: "assistant", Content: assistantToBlocks(m)})
			lastToolResults = -1
		case "tool":
			block := anthropicContentBlock{Type: "tool_result", ToolUseID: m.ToolCallID}
			if len(m.Images) > 0 {
				// 带图工具结果（read_image 的视觉注入）：content 变块数组
				//（text + image——Anthropic 官方支持的 tool_result 形态）。
				// base64 请求构造瞬间编码；读取失败 fail-open（文本尾部追加提示）。
				text := m.Content
				imgs, note := loadImages(m.Images)
				if note != "" {
					text += note
				}
				parts := []anthropicContentBlock{{Type: "text", Text: text}}
				for _, im := range imgs {
					parts = append(parts, anthropicContentBlock{Type: "image",
						Source: &anthropicImageSource{Type: "base64", MediaType: im.mime, Data: im.b64}})
				}
				block.Content = parts
			} else if m.Content != "" {
				// 普通结果保持 string（空结果不写 content——与旧形态逐字节一致）。
				block.Content = m.Content
			}
			if lastToolResults >= 0 {
				req.Messages[lastToolResults].Content = append(req.Messages[lastToolResults].Content, block)
			} else {
				req.Messages = append(req.Messages, anthropicMessage{Role: "user",
					Content: []anthropicContentBlock{block}})
				lastToolResults = len(req.Messages) - 1
			}
		default:
			return nil, false, fmt.Errorf("不支持的消息角色: %q", m.Role)
		}
	}
	req.Messages = backfillToolResults(req.Messages)
	req.Messages = mergeConsecutiveUserMessages(req.Messages)
	sysText := strings.Join(system, "\n\n")
	// 仅对真实多轮/带工具/长提示请求挂 cache_control（短一次性调用如 autotitle 不值得付
	// 1.25× cache_creation 写入溢价，且低于 Anthropic 1024-token 最小缓存门槛）。
	cached := false
	if enableCache && (len(sysText) >= 1024 || len(req.Tools) > 0 || len(req.Messages) >= 2) {
		applyAnthropicPromptCache(req, sysText)
		cached = true
	} else if sysText != "" {
		req.System = sysText
	}
	return req, cached, nil
}

// applyAnthropicPromptCache 按 Anthropic 4 断点上限放置滑动窗口 cache_control：
//  1. Tools 最后一个工具定义（覆盖整个工具表前缀）
//  2. System 块末尾（覆盖静态系统提示与 AGENTS.md）
//  3. 倒数第 2 条 user/tool_result 消息的末块（命中上一轮已缓存历史）
//  4. 最新 1 条 user/tool_result 消息的末块（供下一轮命中）
//
// 只打在 tool/system/user 块上，永不打在 assistant 的 thinking 块上（API 禁令）。
func applyAnthropicPromptCache(req *anthropicRequest, sysText string) {
	ephemeral := &anthropicCacheControl{Type: "ephemeral"}
	if len(req.Tools) > 0 {
		req.Tools[len(req.Tools)-1].CacheControl = ephemeral
	}
	if sysText != "" {
		req.System = []anthropicSystemBlock{{
			Type:         "text",
			Text:         sysText,
			CacheControl: ephemeral,
		}}
	}
	var userIdxs []int
	for i := range req.Messages {
		if req.Messages[i].Role == "user" && len(req.Messages[i].Content) > 0 {
			userIdxs = append(userIdxs, i)
		}
	}
	markLastUserBlock := func(msgIdx int) {
		blocks := req.Messages[msgIdx].Content
		for j := len(blocks) - 1; j >= 0; j-- {
			// 跳过可能空正文块，优先落在 text / tool_result / image 上。
			if blocks[j].Type == "text" && strings.TrimSpace(blocks[j].Text) == "" {
				continue
			}
			blocks[j].CacheControl = ephemeral
			return
		}
	}
	if n := len(userIdxs); n >= 2 {
		markLastUserBlock(userIdxs[n-2])
		markLastUserBlock(userIdxs[n-1])
	} else if n == 1 {
		markLastUserBlock(userIdxs[0])
	}
}

// mergeConsecutiveUserMessages 合并相邻的 user 消息（含 tool_result + Notice/user），
// 满足严格 Anthropic API 对「禁止连续 user 角色」的 wire 约束。
func mergeConsecutiveUserMessages(msgs []anthropicMessage) []anthropicMessage {
	if len(msgs) <= 1 {
		return msgs
	}
	out := make([]anthropicMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" && len(out) > 0 && out[len(out)-1].Role == "user" {
			out[len(out)-1].Content = append(out[len(out)-1].Content, m.Content...)
			continue
		}
		out = append(out, m)
	}
	return out
}

// backfillToolResults 给"声明了 tool_use 但没等到结果"的消息补合成 tool_result。
//
// 为什么要有：Anthropic 要求每条 tool_use 在下一条消息里都有对应 tool_result，
// 缺一条就 400 拒收**整轮**——也就是历史里一个畸形轮次能让这个会话此后再也发不出
// 请求（2026-09-23 用户真实事故：三条「继续」全部无响应）。我们的写边界已经保证
// 新建的历史不缺配对（P5 的 sinkSkippedToolResults），但**进程在两次 append 之间
// 被杀**这类中断，以及历史遗留数据，仍可能留下缺口；读侧兜底比让会话变砖好。
//
// 只在"下一条消息确实存在"时追加（不凭空插入新消息，避免改变历史顺序）；补齐时
// 记一条日志，不做静默篡改。
func backfillToolResults(msgs []anthropicMessage) []anthropicMessage {
	for i := 0; i < len(msgs)-1; i++ {
		if msgs[i].Role != "assistant" {
			continue
		}
		var want []string
		for _, b := range msgs[i].Content {
			if b.Type == "tool_use" && b.ID != "" {
				want = append(want, b.ID)
			}
		}
		if len(want) == 0 {
			continue
		}
		next := &msgs[i+1]
		got := map[string]bool{}
		for _, b := range next.Content {
			if b.Type == "tool_result" {
				got[b.ToolUseID] = true
			}
		}
		// 下一条必须已经是"承载工具结果的消息"才动手并进去——否则是历史顺序乱了
		//（结果与调用不相邻），凭空插一条消息改变语义比让端点报错更糟。
		if next.Role != "user" || len(got) == 0 {
			continue
		}
		for _, id := range want {
			if got[id] {
				continue
			}
			log.Printf("历史里工具调用 %s 没有结果记录，已补合成结果后发送（历史残缺；见 AGENTS.md §5 坑 12）", id)
			next.Content = append(next.Content, anthropicContentBlock{
				Type: "tool_result", ToolUseID: id, Content: backfillPlaceholder,
			})
		}
	}
	return msgs
}

// assistantToBlocks：assistant 消息 → thinking/text/tool_use 块序列。
// 不返回错误：工具参数已经过读侧兜底（repairToolArgsForWire），不会因为一条坏
// 参数让整轮请求失败——那条路径曾经把会话永久锁死。
func assistantToBlocks(m Message) []anthropicContentBlock {
	var blocks []anthropicContentBlock
	if m.ReasoningContent != "" && m.ReasoningSignature != "" {
		// 仅带合法签名时回传 thinking 块：跨模型切换（OpenAI 思考模型切 Anthropic）无签名，
		// 盲目发空 signature 会被 Anthropic 400 永久拒收。
		blocks = append(blocks, anthropicContentBlock{
			Type: "thinking", Thinking: m.ReasoningContent, Signature: m.ReasoningSignature,
		})
	}
	if m.Content != "" {
		blocks = append(blocks, anthropicContentBlock{Type: "text", Text: m.Content})
	}
	for _, tc := range m.ToolCalls {
		blocks = append(blocks, anthropicContentBlock{
			Type: "tool_use", ID: tc.ID, Name: tc.Function.Name,
			Input: argumentsToInput(tc.Function.Arguments),
		})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, anthropicContentBlock{Type: "text"})
	}
	return blocks
}

// argumentsToInput：Arguments 字符串 → input 对象（空串 → 空对象）。
// 坏参数不报错而是兜底修复或降级成空对象（见 toolargs.go 的事故说明）。
func argumentsToInput(args string) json.RawMessage {
	if strings.TrimSpace(args) == "" {
		return json.RawMessage("{}")
	}
	return json.RawMessage(repairToolArgsForWire(args))
}

// anthropicResult：内容块 → 统一消息；stop_reason 映射。
func anthropicResult(ar *anthropicResponse) *ChatResult {
	msg := Message{Role: "assistant"}
	var texts []string
	for _, b := range ar.Content {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "thinking":
			msg.ReasoningContent = b.Thinking
			msg.ReasoningSignature = b.Signature
		case "tool_use":
			args, _ := json.Marshal(b.Input) // RawMessage 字面量直通
			tc := ToolCall{ID: b.ID, Type: "function"}
			tc.Function.Name = b.Name
			tc.Function.Arguments = string(args)
			msg.ToolCalls = append(msg.ToolCalls, tc)
		}
	}
	msg.Content = strings.Join(texts, "\n\n")
	finish := mapAnthropicStop(ar.StopReason)
	if msg.Content == "" && msg.ReasoningContent != "" && len(msg.ToolCalls) == 0 && finish != FinishLength {
		msg.Content, msg.ReasoningContent = msg.ReasoningContent, ""
	}
	res := &ChatResult{Message: msg, FinishReason: finish}
	anthropicUsage(ar.Usage.InputTokens, ar.Usage.OutputTokens,
		ar.Usage.CacheReadInputTokens, ar.Usage.CacheCreationInputTokens).applyTo(res)
	return res
}

// mapAnthropicStop：end_turn→stop、max_tokens→length、tool_use→tool_calls。
func mapAnthropicStop(reason string) string {
	switch reason {
	case "end_turn", "stop_sequence", "":
		return FinishStop
	case "max_tokens":
		return FinishLength
	case "tool_use":
		return FinishToolCalls
	default:
		return reason
	}
}
