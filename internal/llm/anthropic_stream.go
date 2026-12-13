package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
)

// anthStreamBlock 是流式内容块的聚合状态（按 content block index 组织）。
type anthStreamBlock struct {
	kind     string // text | thinking | tool_use
	text     strings.Builder
	thinking strings.Builder
	sig      strings.Builder
	toolID   string
	toolName string
	toolJSON strings.Builder
}

// anthropicStream 发起 Anthropic SSE 流并交给后台解析。
func (c *Client) anthropicStream(ctx context.Context, msgs []Message, o requestOpts) (<-chan StreamEvent, error) {
	useCache := c.anthropicPromptCacheEnabled()
	payload, cached, err := convertToAnthropicWithCache(c.cfg.Model, msgs, o, true, useCache)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{"anthropic-version": anthropicVersion}
	if c.cfg.APIKey != "" {
		headers["x-api-key"] = c.cfg.APIKey
	}
	body, err := c.postStream(ctx, payload, headers)
	if err != nil {
		if cached && isAnthropicCacheUnsupportedError(err) {
			anthropicCacheDisabledEndpoints.Store(c.url, struct{}{})
			log.Printf("端点 %s 不支持 Anthropic prompt cache（流式），已自动降级: %v", c.url, err)
			plain, _, convErr := convertToAnthropicWithCache(c.cfg.Model, msgs, o, true, false)
			if convErr != nil {
				return nil, convErr
			}
			body, err = c.postStream(ctx, plain, headers)
		}
		if err != nil {
			return nil, err
		}
	}
	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)
		parseAnthropicStream(ctx, body, ch)
		body.Close()
	}()
	return ch, nil
}

// anthropicSSEEvent 扁平化单次反序列化结构，消除每条 SSE data 行两次 json.Unmarshal。
type anthropicSSEEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func anthropicSSEErrorStatus(errType string) int {
	switch errType {
	case "overloaded_error":
		return 529
	case "rate_limit_error":
		return 429
	case "api_error":
		return 500
	case "authentication_error":
		return 401
	case "permission_error":
		return 403
	case "not_found_error":
		return 404
	default:
		return 400
	}
}

// parseAnthropicStream 解析 Anthropic 事件流。data 行内嵌 type 字段
// （message_start / content_block_start / content_block_delta / content_block_stop /
//
//	message_delta / message_stop / ping / error），event 行冗余可忽略。
func parseAnthropicStream(ctx context.Context, body io.Reader, ch chan<- StreamEvent) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 16*1024), 4*1024*1024)

	blocks := map[int]*anthStreamBlock{}
	var order []int // 块顺序，收尾组装用
	stopReason := ""
	var usage usageBuckets
	stopped := false

	getBlock := func(idx int) *anthStreamBlock {
		b, ok := blocks[idx]
		if !ok {
			b = &anthStreamBlock{}
			blocks[idx] = b
			order = append(order, idx)
		}
		return b
	}

	for !stopped && sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		var ev anthropicSSEEvent
		if json.Unmarshal([]byte(data), &ev) != nil || ev.Type == "" {
			continue
		}
		switch ev.Type {
		case "message_start":
			if ev.Message != nil {
				u := ev.Message.Usage
				usage = anthropicUsage(u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
			}
		case "content_block_start":
			if ev.ContentBlock != nil {
				b := getBlock(ev.Index)
				b.kind = ev.ContentBlock.Type
				b.toolID = ev.ContentBlock.ID
				b.toolName = ev.ContentBlock.Name
			}
		case "content_block_delta":
			if ev.Delta == nil {
				continue
			}
			b := getBlock(ev.Index)
			switch ev.Delta.Type {
			case "text_delta":
				b.text.WriteString(ev.Delta.Text)
				if !emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: ev.Delta.Text}) {
					return
				}
			case "thinking_delta":
				b.thinking.WriteString(ev.Delta.Thinking)
				if !emit(ctx, ch, StreamEvent{Type: EventReasoning, TextDelta: ev.Delta.Thinking}) {
					return
				}
			case "signature_delta":
				b.sig.WriteString(ev.Delta.Signature)
			case "input_json_delta":
				b.toolJSON.WriteString(ev.Delta.PartialJSON)
			}
		case "content_block_stop":
			if b := blocks[ev.Index]; b != nil && b.kind == "tool_use" {
				tc := ToolCall{ID: b.toolID, Type: "function"}
				tc.Function.Name = b.toolName
				tc.Function.Arguments = b.toolJSON.String()
				if strings.TrimSpace(tc.Function.Arguments) == "" {
					tc.Function.Arguments = "{}"
				}
				if !emit(ctx, ch, StreamEvent{Type: EventToolCall, ToolCall: tc}) {
					return
				}
			}
		case "message_delta":
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
			if ev.Usage != nil {
				usage.output = ev.Usage.OutputTokens
			}
		case "message_stop":
			stopped = true
		case "ping":
			// 心跳，忽略
		case "error":
			msg := "流式错误事件"
			errType := ""
			if ev.Error != nil {
				errType = ev.Error.Type
				if ev.Error.Message != "" {
					msg = ev.Error.Message
				}
			}
			res := assembleAnthropic(blocks, order, stopReason, usage)
			res.FinishReason = FinishError
			var streamErr error
			if errType != "" {
				streamErr = newAPIError(anthropicSSEErrorStatus(errType), msg, nil)
			} else {
				streamErr = fmt.Errorf("%s", msg)
			}
			emitFinal(ctx, ch, StreamEvent{Type: EventError, Err: streamErr, Result: res})
			return
		}
	}
	// 读取错误（断流/取消）：error 事件 + 已生成部分
	if err := sc.Err(); err != nil {
		res := assembleAnthropic(blocks, order, stopReason, usage)
		if ctx.Err() != nil {
			res.FinishReason = FinishAborted
		} else {
			res.FinishReason = FinishError
		}
		emitFinal(ctx, ch, StreamEvent{Type: EventError, Result: res, Err: fmt.Errorf("流中断: %w", err)})
		return
	}
	if !stopped && len(blocks) == 0 {
		emitFinal(ctx, ch, StreamEvent{Type: EventError, Err: fmt.Errorf("Anthropic 流为空（端点未返回任何内容）")})
		return
	}
	if !stopped && stopReason == "" {
		res := assembleAnthropic(blocks, order, FinishError, usage)
		emitFinal(ctx, ch, StreamEvent{Type: EventError, Result: res, Err: fmt.Errorf("Anthropic 流提前结束（缺少 message_stop）")})
		return
	}
	emitFinal(ctx, ch, StreamEvent{Type: EventDone,
		Result: assembleAnthropic(blocks, order, stopReason, usage)})
}

// assembleAnthropic 把聚合状态组装为最终 ChatResult。
func assembleAnthropic(blocks map[int]*anthStreamBlock, order []int, stop string, usage usageBuckets) *ChatResult {
	msg := Message{Role: "assistant"}
	var texts []string
	for _, idx := range order {
		b := blocks[idx]
		switch b.kind {
		case "text":
			if b.text.Len() > 0 {
				texts = append(texts, b.text.String())
			}
		case "thinking":
			msg.ReasoningContent = b.thinking.String()
			msg.ReasoningSignature = b.sig.String()
		case "tool_use":
			tc := ToolCall{ID: b.toolID, Type: "function"}
			tc.Function.Name = b.toolName
			tc.Function.Arguments = b.toolJSON.String()
			if strings.TrimSpace(tc.Function.Arguments) == "" {
				tc.Function.Arguments = "{}"
			}
			msg.ToolCalls = append(msg.ToolCalls, tc)
		}
	}
	msg.Content = strings.Join(texts, "\n\n")
	finish := mapAnthropicStop(stop)
	if msg.Content == "" && msg.ReasoningContent != "" && len(msg.ToolCalls) == 0 && finish != FinishLength {
		msg.Content, msg.ReasoningContent = msg.ReasoningContent, ""
	}
	res := &ChatResult{Message: msg, FinishReason: finish}
	usage.applyTo(res)
	return res
}
