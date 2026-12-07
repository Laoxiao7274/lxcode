package agent_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/store"
	"github.com/moyunteng/lxcode/internal/tools"
)

func newReliabilityStack(t *testing.T, stream agent.StreamFn) (*agent.Session, *store.Store, string) {
	t.Helper()
	workDir := t.TempDir()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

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
				Delegates: []string{"coder", "researcher"},
			},
			"coder": {
				ID: "coder", Name: "编码", Enabled: true,
				Tools: []string{"read_file", "edit", "write_file", "bash", tools.SessionFactToolName},
			},
			"researcher": {
				ID: "researcher", Name: "调研", Enabled: true,
				Tools: []string{"read_file", "bash", tools.SessionFactToolName},
			},
		},
	}

	s := agent.New(reg, tools.New(), nil)
	s.SetStream(stream)
	s.SetAgentResolver(resolver)
	s.EnablePersistence(st)
	id, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachTo(st, id); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkDir(workDir); err != nil {
		t.Fatal(err)
	}
	return s, st, workDir
}

// TestDispatchKernelReceiptReportsRealFilesAndBash 验证客观执行回执：
//  1. 真实改过文件 + 跑过 bash + 写入 session_fact → 回执如实列出文件、命令成败与事实键；
//  2. 写类子 Agent 没调任何写文件/bash 工具却嘴上宣称已改完 → 回执显式标明「实际改动文件：无」「实际执行命令：无」。
func TestDispatchKernelReceiptReportsRealFilesAndBash(t *testing.T) {
	var mu sync.Mutex
	mainRound := 0
	coderRound := 0
	var capturedToolResults []string

	stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		sys := msgs[0].Content
		go func() {
			defer close(ch)
			switch {
			case strings.Contains(sys, "调度中枢"):
				mu.Lock()
				r := mainRound
				mainRound++
				mu.Unlock()
				if r == 0 {
					tc := llm.ToolCall{ID: "call-c1"}
					tc.Function.Name = tools.DispatchToolName
					tc.Function.Arguments = `{"agent":"coder","task":"写文件并校验"}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				if r == 1 {
					for _, m := range msgs {
						if m.Role == "tool" && m.ToolCallID == "call-c1" {
							mu.Lock()
							capturedToolResults = append(capturedToolResults, m.Content)
							mu.Unlock()
						}
					}
					tc := llm.ToolCall{ID: "call-c2"}
					tc.Function.Name = tools.DispatchToolName
					tc.Function.Arguments = `{"agent":"coder","task":"空手谎报任务"}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				for _, m := range msgs {
					if m.Role == "tool" && m.ToolCallID == "call-c2" {
						mu.Lock()
						capturedToolResults = append(capturedToolResults, m.Content)
						mu.Unlock()
					}
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "验收完毕"}, FinishReason: llm.FinishStop,
				}}

			case len(msgs) > 1 && strings.HasPrefix(msgs[1].Content, "写文件并校验"):
				mu.Lock()
				cr := coderRound
				coderRound++
				mu.Unlock()
				if cr == 0 {
					tc1 := llm.ToolCall{ID: "w1"}
					tc1.Function.Name = "write_file"
					tc1.Function.Arguments = `{"path":"real_changed.txt","content":"line1\nline2\n"}`
					tc2 := llm.ToolCall{ID: "b1"}
					tc2.Function.Name = "bash"
					tc2.Function.Arguments = `{"command":"echo receipt_ok"}`
					tc3 := llm.ToolCall{ID: "f1"}
					tc3.Function.Name = tools.SessionFactToolName
					tc3.Function.Arguments = `{"action":"set","key":"receipt.key","value":"verified","verified":true}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc1}
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc2}
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc3}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc1, tc2, tc3}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "我已经完成了修改。"}, FinishReason: llm.FinishStop,
				}}

			default:
				// 空手谎报任务：什么工具都没调，直接嘴上说改完并编译通过
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "已修改 foo.go 且编译通过！"}, FinishReason: llm.FinishStop,
				}}
			}
		}()
		return ch, nil
	}

	s, _, _ := newReliabilityStack(t, stream)
	if err := s.SendWait(context.Background(), "测试回执", agent.WithAgent("main"), agent.WithApproval(string(tools.ApprovalAuto))); err != nil {
		t.Fatalf("SendWait 失败: %v", err)
	}
	if len(capturedToolResults) != 2 {
		t.Fatalf("应收到 2 条派发结果，实际 %d", len(capturedToolResults))
	}
	r1, r2 := capturedToolResults[0], capturedToolResults[1]
	for _, want := range []string{
		"[内核执行回执（客观观测，不可伪造）]",
		"real_changed.txt",
		"echo receipt_ok",
		"[成功]",
		"receipt.key",
	} {
		if !strings.Contains(r1, want) {
			t.Errorf("真实执行的回执应包含 %q，实际:\n%s", want, r1)
		}
	}
	for _, want := range []string{
		"[内核执行回执（客观观测，不可伪造）]",
		"实际改动文件：无",
		"实际执行命令：无",
	} {
		if !strings.Contains(r2, want) {
			t.Errorf("空手谎报任务的回执应揭穿无文件改动和无命令执行 (%q)，实际:\n%s", want, r2)
		}
	}
}

// TestDispatchWriteSerializationAndOwnedPaths 验证写类并发保护三分支：
//  1. 两个 coder 未声明 owned_paths → 自动串行执行（并发度恒 <= 1）并在回执注明；
//  2. 两个 coder 声明互斥 owned_paths（dirA vs dirB）→ 真并行执行，且越界写 dirB 被工具层拦截；
//  3. 两个 researcher（无 edit/write_file）→ 无需 owned_paths 仍真并行执行。
func TestDispatchWriteSerializationAndOwnedPaths(t *testing.T) {
	t.Run("未声明owned_paths的多个写类子任务自动串行", func(t *testing.T) {
		var active int32
		var maxActive int32
		var mainRound int32
		var results []string
		var resMu sync.Mutex

		stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
			ch := make(chan llm.StreamEvent, 4)
			sys := msgs[0].Content
			go func() {
				defer close(ch)
				if strings.Contains(sys, "调度中枢") {
					if atomic.AddInt32(&mainRound, 1) == 1 {
						tc1 := llm.ToolCall{ID: "c1"}
						tc1.Function.Name = tools.DispatchToolName
						tc1.Function.Arguments = `{"agent":"coder","task":"写任务1"}`
						tc2 := llm.ToolCall{ID: "c2"}
						tc2.Function.Name = tools.DispatchToolName
						tc2.Function.Arguments = `{"agent":"coder","task":"写任务2"}`
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc1}
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc2}
						ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
							Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc1, tc2}}, FinishReason: llm.FinishToolCalls,
						}}
						return
					}
					resMu.Lock()
					for _, m := range msgs {
						if m.Role == "tool" {
							results = append(results, m.Content)
						}
					}
					resMu.Unlock()
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", Content: "ok"}, FinishReason: llm.FinishStop,
					}}
					return
				}
				cur := atomic.AddInt32(&active, 1)
				for {
					prev := atomic.LoadInt32(&maxActive)
					if cur <= prev || atomic.CompareAndSwapInt32(&maxActive, prev, cur) {
						break
					}
				}
				time.Sleep(40 * time.Millisecond)
				atomic.AddInt32(&active, -1)
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "完成"}, FinishReason: llm.FinishStop,
				}}
			}()
			return ch, nil
		}

		s, _, _ := newReliabilityStack(t, stream)
		if err := s.SendWait(context.Background(), "两个写任务", agent.WithAgent("main"), agent.WithApproval(string(tools.ApprovalAuto))); err != nil {
			t.Fatalf("SendWait 失败: %v", err)
		}
		if got := atomic.LoadInt32(&maxActive); got != 1 {
			t.Fatalf("未声明 owned_paths 的多个写类子任务应自动串行（maxActive=1），实际 %d", got)
		}
		if len(results) != 2 || !strings.Contains(results[0], "已自动串行执行") {
			t.Fatalf("回执应注明已自动串行执行，实际: %+v", results)
		}
	})

	t.Run("互斥owned_paths真并行且拦截越界写", func(t *testing.T) {
		var mainRound int32
		var arrived int32
		bothIn := make(chan struct{})
		var escapeResult string
		var mu sync.Mutex
		var childARound int32

		stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
			ch := make(chan llm.StreamEvent, 4)
			sys := msgs[0].Content
			go func() {
				defer close(ch)
				if strings.Contains(sys, "调度中枢") {
					if atomic.AddInt32(&mainRound, 1) == 1 {
						tc1 := llm.ToolCall{ID: "p1"}
						tc1.Function.Name = tools.DispatchToolName
						tc1.Function.Arguments = `{"agent":"coder","task":"改dirA","owned_paths":["dirA"]}`
						tc2 := llm.ToolCall{ID: "p2"}
						tc2.Function.Name = tools.DispatchToolName
						tc2.Function.Arguments = `{"agent":"coder","task":"改dirB","owned_paths":["dirB"]}`
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc1}
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc2}
						ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
							Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc1, tc2}}, FinishReason: llm.FinishToolCalls,
						}}
						return
					}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", Content: "ok"}, FinishReason: llm.FinishStop,
					}}
					return
				}

				if len(msgs) > 1 && strings.HasPrefix(msgs[1].Content, "改dirA") {
					if atomic.AddInt32(&childARound, 1) == 1 {
						// 汇合栅栏：证明与 dirB 真正并发执行（串行会超时卡死）
						if atomic.AddInt32(&arrived, 1) == 2 {
							close(bothIn)
						}
						select {
						case <-bothIn:
						case <-time.After(2 * time.Second):
							ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
								Message: llm.Message{Role: "assistant", Content: "未并发"}, FinishReason: llm.FinishStop,
							}}
							return
						}
						// 合法写 dirA/ok.txt + 非法越界写 dirB/escape.txt
						tcOK := llm.ToolCall{ID: "w-ok"}
						tcOK.Function.Name = "write_file"
						tcOK.Function.Arguments = `{"path":"dirA/ok.txt","content":"ok"}`
						tcEsc := llm.ToolCall{ID: "w-esc"}
						tcEsc.Function.Name = "write_file"
						tcEsc.Function.Arguments = `{"path":"dirB/escape.txt","content":"bad"}`
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tcOK}
						ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tcEsc}
						ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
							Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tcOK, tcEsc}}, FinishReason: llm.FinishToolCalls,
						}}
						return
					}
					for _, m := range msgs {
						if m.Role == "tool" && m.ToolCallID == "w-esc" {
							mu.Lock()
							escapeResult = m.Content
							mu.Unlock()
						}
					}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", Content: "dirA完成"}, FinishReason: llm.FinishStop,
					}}
					return
				}

				// dirB 并发到达栅栏
				if atomic.AddInt32(&arrived, 1) == 2 {
					close(bothIn)
				}
				select {
				case <-bothIn:
				case <-time.After(2 * time.Second):
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "dirB完成"}, FinishReason: llm.FinishStop,
				}}
			}()
			return ch, nil
		}

		s, _, workDir := newReliabilityStack(t, stream)
		if err := s.SendWait(context.Background(), "互斥并行写", agent.WithAgent("main"), agent.WithApproval(string(tools.ApprovalAuto))); err != nil {
			t.Fatalf("SendWait 失败: %v", err)
		}
		if atomic.LoadInt32(&arrived) != 2 {
			t.Fatalf("互斥 owned_paths 应真正并行汇合，arrived=%d", arrived)
		}
		if _, err := os.Stat(filepath.Join(workDir, "dirA", "ok.txt")); err != nil {
			t.Fatalf("owned_paths 内写入应成功: %v", err)
		}
		if _, err := os.Stat(filepath.Join(workDir, "dirB", "escape.txt")); !os.IsNotExist(err) {
			t.Fatalf("越界写入 dirB/escape.txt 必须被拦截，不应生成文件")
		}
		if !strings.Contains(escapeResult, "写入被并发边界拦截") {
			t.Fatalf("越界写入应返回并发边界拦截错误，实际: %q", escapeResult)
		}
	})
}

// TestDispatchGracefulHandoffOnGuardStop 验证子会话触发熔断止损时的优雅交接：
//  - 触发 repeatStop 后，内核剥离工具声明再给子 Agent 1 轮纯文本总结机会；
//  - 主控收到的工具结果仍保持 IsError 语义（含止损原因），并附带 [子会话交接摘要] 与 [内核执行回执]。
func TestDispatchGracefulHandoffOnGuardStop(t *testing.T) {
	var mainRound int32
	var gotDispatchResult string
	var sawHandoffNotice bool
	var mu sync.Mutex

	stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		sys := msgs[0].Content
		go func() {
			defer close(ch)
			if strings.Contains(sys, "调度中枢") {
				if atomic.AddInt32(&mainRound, 1) == 1 {
					tc := llm.ToolCall{ID: "call-loop"}
					tc.Function.Name = tools.DispatchToolName
					tc.Function.Arguments = `{"agent":"researcher","task":"排查卡死任务"}`
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
					}}
					return
				}
				for _, m := range msgs {
					if m.Role == "tool" && m.ToolCallID == "call-loop" {
						mu.Lock()
						gotDispatchResult = m.Content
						mu.Unlock()
					}
				}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "已收到交接"}, FinishReason: llm.FinishStop,
				}}
				return
			}

			// 若收到系统优雅交接指令，返回纯文本交接摘要（不带 tool_calls）
			last := msgs[len(msgs)-1]
			if last.Notice && strings.Contains(last.Content, "[系统优雅交接]") {
				mu.Lock()
				sawHandoffNotice = true
				mu.Unlock()
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "1. 已完成模块A排查\n2. 尚未核对模块B\n4. 建议用本子会话续跑查模块B"}, FinishReason: llm.FinishStop,
				}}
				return
			}

			// 持续发一字不差的重复工具调用，触发 repeatStop
			args, _ := json.Marshal(map[string]string{"path": "missing.txt"})
			tc := llm.ToolCall{ID: "r-same"}
			tc.Function.Name = "read_file"
			tc.Function.Arguments = string(args)
			ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "I'll start by reading", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls,
			}}
		}()
		return ch, nil
	}

	s, _, _ := newReliabilityStack(t, stream)
	if err := s.SendWait(context.Background(), "触发优雅交接", agent.WithAgent("main"), agent.WithApproval(string(tools.ApprovalAuto))); err != nil {
		t.Fatalf("SendWait 失败: %v", err)
	}
	if !sawHandoffNotice {
		t.Fatal("触发止损后应进入系统优雅交接轮次")
	}
	for _, want := range []string{
		"死循环",
		"[子会话交接摘要]",
		"已完成模块A排查",
		"[内核执行回执（客观观测，不可伪造）]",
	} {
		if !strings.Contains(gotDispatchResult, want) {
			t.Errorf("止损后的派发回传应包含 %q，实际:\n%s", want, gotDispatchResult)
		}
	}
}
