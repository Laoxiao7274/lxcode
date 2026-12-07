package agent_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/store"
	"github.com/moyunteng/lxcode/internal/tools"
)

type memoryTestResolver struct {
	agents map[string]sessiondata.AgentDef
}

func (r *memoryTestResolver) Resolve(id string) (*sessiondata.AgentContext, bool) {
	def, ok := r.agents[id]
	if !ok {
		return nil, false
	}
	ac := &sessiondata.AgentContext{Def: def}
	if def.IsMain {
		for _, d := range r.agents {
			if !d.IsMain {
				ac.Delegates = append(ac.Delegates, d)
			}
		}
	}
	return ac, true
}

func (r *memoryTestResolver) ResolveByName(name string) (*sessiondata.AgentContext, bool) {
	for _, d := range r.agents {
		if d.Name == name {
			return r.Resolve(d.ID)
		}
	}
	return nil, false
}

// TestDispatchMemorySharedFactsAndInheritFrom 验证三项防失忆机制端到端协同：
//  1. researcher 通过 session_fact 写入的已实证事实，自动落到 owner 会话并在 main 下一轮与后续 coder 派发中立即可见；
//  2. 新派发的子会话自动携带父会话近期真实用户原话 + 前序子任务索引；
//  3. inherit_from 把同会话树内前序子会话的最终结论原文直传给 coder，并拦截跨会话树的子会话 id。
func TestDispatchMemorySharedFactsAndInheritFrom(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 先制造一个"别人家的父会话 + 子会话"，验证 inherit_from 归属隔离。
	otherParent, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	foreignChild, err := st.CreateChild(otherParent, "researcher", "d-foreign", otherParent, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMsg(foreignChild, llm.Message{Role: "assistant", Content: "SECRET_FOREIGN_REPORT"}); err != nil {
		t.Fatal(err)
	}

	reg, err := config.Load(filepath.Join(t.TempDir(), "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = reg.Add(config.ModelConfig{
		ID: "m1", BaseURL: "http://127.0.0.1:1/v1", Model: "m1", Enabled: true,
		ContextWindow: 100000, MaxOutputTokens: 2048, Capabilities: config.Capabilities{Tools: true},
	})
	_ = reg.SetRole(config.RoleDefault, "m1")

	resolver := &memoryTestResolver{
		agents: map[string]sessiondata.AgentDef{
			"main": {
				ID: "main", Name: "主Agent", IsMain: true, Enabled: true,
				Tools:     []string{tools.DispatchToolName, tools.SessionFactToolName, "read_file"},
				Delegates: []string{"researcher", "coder"},
			},
			"researcher": {
				ID: "researcher", Name: "调研", Enabled: true,
				Tools: []string{tools.SessionFactToolName, "read_file"},
			},
			"coder": {
				ID: "coder", Name: "编码", Enabled: true,
				Tools: []string{tools.SessionFactToolName, "read_file"},
			},
		},
	}

	var mu sync.Mutex
	mainRound := 0
	researcherRound := 0
	var capturedMainRound1Msgs []llm.Message
	var capturedCoderTask string
	var researcherChildID string

	stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		sys := ""
		if len(msgs) > 0 {
			sys = msgs[0].Content
		}
		go func() {
			defer close(ch)
			switch {
			case strings.Contains(sys, "调度中枢"):
				mu.Lock()
				r := mainRound
				mainRound++
				mu.Unlock()
				if r == 0 {
					tc := llm.ToolCall{ID: "call-disp-r"}
					tc.Function.Name = tools.DispatchToolName
					tc.Function.Arguments = `{"agent":"researcher","task":"查明 androidType V2 与 V3 枚举"}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				if r == 1 {
					mu.Lock()
					capturedMainRound1Msgs = append([]llm.Message(nil), msgs...)
					mu.Unlock()
					// 从工具结果尾部抽出 researcher 子会话 id
					var rid string
					for _, m := range msgs {
						if m.Role == "tool" {
							idx := strings.Index(m.Content, "[子会话 id: ")
							if idx >= 0 {
								rest := m.Content[idx+len("[子会话 id: "):]
								if sp := strings.Index(rest, " "); sp > 0 {
									rid = rest[:sp]
								}
							}
						}
					}
					mu.Lock()
					researcherChildID = rid
					mu.Unlock()
					args, _ := json.Marshal(map[string]any{
						"agent":        "coder",
						"task":         "按调研结论实现 V2/V3 区分",
						"inherit_from": []string{rid, foreignChild},
					})
					tc := llm.ToolCall{ID: "call-disp-c"}
					tc.Function.Name = tools.DispatchToolName
					tc.Function.Arguments = string(args)
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "全部完成"}, FinishReason: llm.FinishStop,
				}}

			case len(msgs) > 1 && strings.HasPrefix(msgs[1].Content, "查明 androidType"):
				mu.Lock()
				rr := researcherRound
				researcherRound++
				mu.Unlock()
				if rr == 0 {
					tc := llm.ToolCall{ID: "call-fact-1"}
					tc.Function.Name = tools.SessionFactToolName
					tc.Function.Arguments = `{"action":"set","key":"pc-client.androidType","value":"V2=标准容器, V3=增强容器","source":"device.go:88","verified":true}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "VERBATIM_RESEARCH_FINDING: androidType==\"V2\" 走端口 25，\"V3\" 走端口 30。"}, FinishReason: llm.FinishStop,
				}}

			default:
				// coder 子会话
				mu.Lock()
				if len(msgs) > 1 {
					capturedCoderTask = msgs[1].Content
				}
				mu.Unlock()
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "已按精确枚举修改完成"}, FinishReason: llm.FinishStop,
				}}
			}
		}()
		return ch, nil
	}

	s := agent.New(reg, tools.New(), nil)
	s.SetStream(stream)
	s.SetAgentResolver(resolver)
	s.EnablePersistence(st)
	myParent, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachTo(st, myParent); err != nil {
		t.Fatal(err)
	}

	if err := s.SendWait(context.Background(), "请严格区分 pc-client 里的 V2 和 V3，千万不要写反", agent.WithAgent("main"), agent.WithApproval(string(tools.ApprovalAuto))); err != nil {
		t.Fatalf("SendWait 失败: %v", err)
	}

	// 1. 验证事实已落库到顶层 owner 会话
	facts, err := st.FactsOf(s.SessionID())
	if err != nil {
		t.Fatalf("FactsOf 失败: %v", err)
	}
	if len(facts) != 1 || facts[0].Key != "pc-client.androidType" || !facts[0].Verified {
		t.Fatalf("共享事实账本应落到顶层 owner 会话，实际: %+v", facts)
	}

	// 2. 验证 main 第 2 轮已自动注入共享事实账本 Notice
	sawFactsInMain := false
	for _, m := range capturedMainRound1Msgs {
		if m.Notice && strings.Contains(m.Content, "[系统事实账本]") && strings.Contains(m.Content, "pc-client.androidType") {
			sawFactsInMain = true
			break
		}
	}
	if !sawFactsInMain {
		t.Fatalf("researcher 写入共享事实后，main 下一轮应自动注入事实账本，实际 msgs: %+v", capturedMainRound1Msgs)
	}

	// 3. 验证 coder 收到了：共享事实账本 + 父会话用户原话 + 前序子任务索引 + inherit_from 原文，且拦截了跨会话 id
	for _, want := range []string{
		"pc-client.androidType",
		"VERBATIM_RESEARCH_FINDING",
		"千万不要写反",
		researcherChildID,
		"非本会话树的子会话",
	} {
		if !strings.Contains(capturedCoderTask, want) {
			t.Errorf("coder 任务消息应包含 %q，实际:\n%s", want, capturedCoderTask)
		}
	}
	if strings.Contains(capturedCoderTask, "SECRET_FOREIGN_REPORT") {
		t.Fatalf("跨会话树的子会话内容绝不能泄漏给 coder:\n%s", capturedCoderTask)
	}
}
