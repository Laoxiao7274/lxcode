package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/codeintel"
	"github.com/moyunteng/lxcode/internal/hooks"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/tools"
)

// TestV060EndToEndDeferredToolsHooksAndRepoMap 端到端实测 v0.6.0 四大内核机制协同工作：
//  1. 超过 12 个动态工具时自动延迟加载，首轮 wire tools[] 瘦身保护 KV 缓存，tool_search 按需激活；
//  2. PreToolUse Hook 硬拦截与 PostToolUse Hook 实时诊断回填；
//  3. PageRank Repo Map 在真实代码目录的冷/热缓存耗时与排序效果；
//  4. 跨会话长期记忆首轮缓存注入（不随每轮漂移）。
func TestV060EndToEndDeferredToolsHooksAndRepoMap(t *testing.T) {
	s, _ := newTestSession(t)

	// 1. 注册 16 个动态 MCP 工具（超过阈值 12）
	var dyn []*tools.Def
	for i := 0; i < 16; i++ {
		name := fmt.Sprintf("mcp_srv_tool_%02d", i)
		desc := fmt.Sprintf("MCP 工具 #%02d", i)
		if i == 7 {
			desc = "查询 GitHub Pull Request 状态与评论"
		}
		dyn = append(dyn, &tools.Def{
			Name:        name,
			Description: desc,
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			Risk:        tools.RiskLow,
			Exec:        func(context.Context, json.RawMessage) (string, error) { return "ok", nil },
		})
	}
	s.tools.SetDynamic(dyn)

	wireAllow, catalog := s.filterDeferredAllow(nil)
	if catalog == "" || !strings.Contains(catalog, "mcp_srv_tool_07") {
		t.Fatalf("超过 12 个动态工具应触发延迟加载目录: catalog=%q", catalog)
	}
	for _, w := range wireAllow {
		if w == "mcp_srv_tool_07" {
			t.Fatalf("未激活前 mcp_srv_tool_07 不应进入首轮 wireAllow")
		}
	}

	// 通过 tool_search 激活 github 工具 → 下一轮自动进入 wireAllow
	act := &sessionToolActivator{s: s}
	matches, total := act.SearchAndActivate("github pull", 5)
	if total != 16 || len(matches) != 1 || matches[0].Name != "mcp_srv_tool_07" || !matches[0].NewlyActive {
		t.Fatalf("tool_search 激活异常: total=%d matches=%+v", total, matches)
	}
	wireAllow2, _ := s.filterDeferredAllow(nil)
	foundActive := false
	for _, w := range wireAllow2 {
		if w == "mcp_srv_tool_07" {
			foundActive = true
			break
		}
	}
	if !foundActive {
		t.Fatalf("激活后的 mcp_srv_tool_07 应出现在下一轮 wireAllow 中")
	}

	// 2. Hooks：PreToolUse 拦截 + PostToolUse 改后即时诊断注入
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, ".lxcode"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".lxcode", "hooks.json"), []byte(`{
		"PreToolUse": [{"matcher": "bash", "command": "echo blocked-by-policy 1>&2 && exit 2"}]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o644)

	hr := hooks.NewRunner("")
	hr.RegisterPostEdit(func(_ context.Context, _ string, fp string) string {
		if strings.HasSuffix(fp, "main.go") {
			return "[LSP 实时诊断] main.go:2 ok"
		}
		return ""
	})
	s.SetHooks(hr)
	_ = s.SetWorkDir(dir)

	var recorded []llm.Message
	ctx := tools.WithWorkDir(context.Background(), dir)
	calls := []llm.ToolCall{
		{ID: "c1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "bash", Arguments: `{"command":"echo hi"}`}},
		{ID: "c2", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "edit", Arguments: `{"path":"main.go","old_string":"println(1)","new_string":"println(2)"}`}},
	}
	var changes []FileChange
	s.runTools(ctx, calls, &changes, nil, "", 1, func(m llm.Message) { recorded = append(recorded, m) }, "s1")
	if len(recorded) != 2 {
		t.Fatalf("应回填 2 条工具结果，实际 %d", len(recorded))
	}
	if !strings.Contains(recorded[0].Content, "[Hook 拦截]") || !strings.Contains(recorded[0].Content, "blocked-by-policy") {
		t.Fatalf("bash 应被 PreToolUse Hook 硬拦截: %q", recorded[0].Content)
	}
	if !strings.Contains(recorded[1].Content, "已修改") || !strings.Contains(recorded[1].Content, "[LSP 实时诊断]") {
		t.Fatalf("edit 应成功并附带 PostEdit 诊断反馈: %q", recorded[1].Content)
	}

	// 3. 长期记忆首轮缓存注入（第二次读命中缓存，确保不击穿 KV 前缀）
	callsMem := 0
	s.SetMemoryPrompt(func(ws string) string {
		callsMem++
		return "长期记忆：" + ws
	})
	m1 := s.memoryPromptFor("proj-x")
	m2 := s.memoryPromptFor("proj-x")
	if callsMem != 1 || m1 != m2 || !strings.Contains(m1, "proj-x") {
		t.Fatalf("长期记忆应在会话内稳定缓存一次: calls=%d m1=%q m2=%q", callsMem, m1, m2)
	}

	// 4. 在真实 lxcode 仓库上实测 Repo Map 冷/热性能
	repoRoot, _ := filepath.Abs("../..")
	t0 := time.Now()
	rm1, err := codeintel.BuildRepoMap(repoRoot, codeintel.RepoMapOptions{MaxChars: 5000})
	coldMs := time.Since(t0).Milliseconds()
	t1 := time.Now()
	rm2, err2 := codeintel.BuildRepoMap(repoRoot, codeintel.RepoMapOptions{MaxChars: 5000})
	warmMs := time.Since(t1).Milliseconds()
	if err != nil || err2 != nil || rm1 != rm2 || !strings.Contains(rm1, "PageRank") {
		t.Fatalf("真实仓库 Repo Map 失败: err=%v err2=%v", err, err2)
	}
	t.Logf("[LIVE RepoMap on lxcode] cold=%dms warm=%dms chars=%d\n%s", coldMs, warmMs, len(rm1), rm1[:min(len(rm1), 420)])
}
