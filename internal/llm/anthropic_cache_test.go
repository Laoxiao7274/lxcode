package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAnthropicPromptCacheBreakpoints(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_read_input_tokens":50,"output_tokens":5}}`))
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Model: "claude-sonnet", Format: FormatAnthropic})
	if err != nil {
		t.Fatal(err)
	}
	msgs := []Message{
		{Role: "system", Content: strings.Repeat("系统提示词", 300)},
		{Role: "user", Content: "第一轮"},
		{Role: "assistant", Content: "回复1", ReasoningContent: "思考1", ReasoningSignature: "sig1"},
		{Role: "user", Content: "第二轮"},
		{Role: "assistant", Content: "回复2"},
		{Role: "user", Content: "第三轮"},
	}
	tools := []Tool{
		{Name: "t1", Description: "d1", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "t2", Description: "d2", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	if _, err := c.Chat(context.Background(), msgs, WithTools(tools)); err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	// 1. System 为数组且带 cache_control
	sysBlocks, ok := req["system"].([]any)
	if !ok || len(sysBlocks) != 1 {
		t.Fatalf("system 应为结构化块数组: %#v", req["system"])
	}
	if sysBlocks[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("system 块缺少 cache_control: %#v", sysBlocks[0])
	}
	// 2. 仅最后一个 tool 带 cache_control
	wireTools := req["tools"].([]any)
	if wireTools[0].(map[string]any)["cache_control"] != nil {
		t.Fatalf("首个 tool 不应挂 cache_control")
	}
	if wireTools[1].(map[string]any)["cache_control"] == nil {
		t.Fatalf("末尾 tool 应挂 cache_control")
	}
	// 3. 倒数两条 user 带 cache_control，首个 user 与 assistant（含 thinking）不带
	wireMsgs := req["messages"].([]any)
	hasCC := func(msgIdx int) bool {
		blocks := wireMsgs[msgIdx].(map[string]any)["content"].([]any)
		for _, b := range blocks {
			if b.(map[string]any)["cache_control"] != nil {
				return true
			}
		}
		return false
	}
	if hasCC(0) || hasCC(1) || hasCC(3) {
		t.Fatalf("早期 user 或 assistant 不应挂 cache_control: 0=%v 1=%v 3=%v", hasCC(0), hasCC(1), hasCC(3))
	}
	if !hasCC(2) || !hasCC(4) {
		t.Fatalf("最近两条 user 应挂 cache_control: 2=%v 4=%v", hasCC(2), hasCC(4))
	}
}

func TestAnthropicPromptCacheAutoFallbackOn400(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "cache_control") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"unknown field cache_control"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"fallback-ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
		_ = n
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Model: "claude-proxy", Format: FormatAnthropic})
	if err != nil {
		t.Fatal(err)
	}
	msgs := []Message{
		{Role: "system", Content: strings.Repeat("sys", 500)},
		{Role: "user", Content: "hi"},
	}
	// 首次：带 cache 收到 400 → 自动降级重发成功（共 2 次请求）
	res, err := c.Chat(context.Background(), msgs)
	if err != nil {
		t.Fatalf("降级后应成功: %v", err)
	}
	if res.Message.Content != "fallback-ok" || calls.Load() != 2 {
		t.Fatalf("期望降级重发成功(2 calls)，got content=%q calls=%d", res.Message.Content, calls.Load())
	}
	// 第二次：已记住该端点不支持缓存 → 直接 1 次纯请求成功
	res, err = c.Chat(context.Background(), msgs)
	if err != nil {
		t.Fatalf("第二次请求应直走降级: %v", err)
	}
	if res.Message.Content != "fallback-ok" || calls.Load() != 3 {
		t.Fatalf("期望记住端点只发 1 次(total=3)，got calls=%d", calls.Load())
	}
}

func TestAnthropicPromptCacheExplicitOff(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
	}))
	defer srv.Close()

	off := false
	c, err := New(Config{BaseURL: srv.URL, Model: "claude", Format: FormatAnthropic, PromptCache: &off})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Chat(context.Background(), []Message{
		{Role: "system", Content: strings.Repeat("sys", 500)},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Content: "again"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "cache_control") {
		t.Fatalf("PromptCache=false 时不应发送 cache_control: %s", string(body))
	}
}
