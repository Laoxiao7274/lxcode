package server

import (
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/protocol"
)

func TestModelAddAppliesOptimalDefaultsAndRespectsExplicitOverrides(t *testing.T) {
	_, client, reg := newTestServer(t, nil)

	// 1. 仅给最小连接字段 → 自动填充 512K 窗口、65536 最大输出与 tools/reasoning/stream_tools
	resp := client.call(protocol.MethodModelAdd, map[string]any{
		"id":       "fresh-model",
		"model":    "fresh-model",
		"base_url": "http://127.0.0.1:9/v1",
		"enabled":  true,
	})
	if resp == nil || resp.Error != nil {
		t.Fatalf("model.add 失败: %+v", resp)
	}
	got, ok := reg.Get("fresh-model")
	if !ok {
		t.Fatal("fresh-model 应已入库")
	}
	if got.ContextWindow != 512000 || got.MaxOutputTokens != 65536 {
		t.Fatalf("默认窗口/输出不符: ctx=%d maxOut=%d", got.ContextWindow, got.MaxOutputTokens)
	}
	if !got.Capabilities.Tools || !got.Capabilities.Reasoning || !got.Capabilities.StreamTools {
		t.Fatalf("默认能力应开启 tools/reasoning/stream_tools: %+v", got.Capabilities)
	}

	// 2. 小窗口模型未给 max_output_tokens → 自动按 1/4 钳制避免触发 validate 报错
	respSmall := client.call(protocol.MethodModelAdd, map[string]any{
		"id":             "small-ctx",
		"model":          "small-ctx",
		"base_url":       "http://127.0.0.1:9/v1",
		"context_window": 32768,
		"capabilities": map[string]any{
			"tools":     true,
			"reasoning": false,
		},
		"enabled": true,
	})
	if respSmall == nil || respSmall.Error != nil {
		t.Fatalf("model.add(small-ctx) 失败: %+v", respSmall)
	}
	small, ok := reg.Get("small-ctx")
	if !ok {
		t.Fatal("small-ctx 应已入库")
	}
	if small.ContextWindow != 32768 || small.MaxOutputTokens != 8192 {
		t.Fatalf("小窗口应自动钳制 max_output_tokens=8192，实得 ctx=%d maxOut=%d", small.ContextWindow, small.MaxOutputTokens)
	}
	if small.Capabilities.Reasoning || !small.Capabilities.Tools || !small.Capabilities.StreamTools {
		t.Fatalf("显式 reasoning=false 应保留，且 tools=true 缺省自动开启 stream_tools: %+v", small.Capabilities)
	}

	// 3. 显式关闭 stream_tools 与指定窗口/输出 → 严格尊重用户配置
	respExplicit := client.call(protocol.MethodModelAdd, config.ModelConfig{
		ID:              "explicit-m",
		Model:           "explicit-m",
		BaseURL:         "http://127.0.0.1:9/v1",
		ContextWindow:   128000,
		MaxOutputTokens: 16384,
		Capabilities:    config.Capabilities{Tools: true, Reasoning: false, StreamTools: false},
		Enabled:         true,
	})
	if respExplicit == nil || respExplicit.Error != nil {
		t.Fatalf("model.add(explicit-m) 失败: %+v", respExplicit)
	}
	exp, ok := reg.Get("explicit-m")
	if !ok {
		t.Fatal("explicit-m 应已入库")
	}
	if exp.ContextWindow != 128000 || exp.MaxOutputTokens != 16384 || exp.Capabilities.Reasoning {
		t.Fatalf("显式字段应被完整保留: %+v", exp)
	}
}
