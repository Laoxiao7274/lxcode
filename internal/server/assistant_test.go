// 助手域（assistant space）的 server 侧验收测试：
// 能力隔离（助手 Agent 的工具清单不含 edit/write_file/bash——验收②）、
// assistant.* 六方法的域寻址、事件域映射。
package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// TestAssistantAgentCapabilityIsolation（验收②）：助手 Agent 定义的工具清单
// 是只读面 + run_task——不含 edit / write_file / bash（能力隔离的硬边界）；
// run_task 在清单里（能力桥在场）。
func TestAssistantAgentCapabilityIsolation(t *testing.T) {
	denied := map[string]bool{"edit": true, "write_file": true, "bash": true, "agent_dispatch": true}
	seen := map[string]bool{}
	for _, name := range assistantAgentDef.Tools {
		seen[name] = true
		if denied[name] {
			t.Fatalf("助手白名单不应含 %s（改动必须经 run_task 派进项目）", name)
		}
	}
	for _, need := range []string{"run_task", "read_file", "search", "ripgrep", "db_query", "job", "web_search", "web_fetch",
		"read_image", "bash_readonly", "todo", "ask_user", "read_skill", "project_list", "session_search", "session_activity"} {
		if !seen[need] {
			t.Fatalf("助手白名单缺 %s", need)
		}
	}
	// Space 域标记：协议推导（compose.go 的 switch）按它走助手内置协议
	if assistantAgentDef.Space != sessiondata.SpaceAssistant {
		t.Fatalf("助手 Agent 的 Space 应是 assistant: %q", assistantAgentDef.Space)
	}
	if assistantAgentDef.Approval != "auto" {
		t.Fatalf("助手默认审批档应是 auto: %q", assistantAgentDef.Approval)
	}
}

// projectListOutput 经工具注册表调 project_list（与模型走的同一条路径）。
func projectListOutput(srv *Server) string {
	return srv.treg.Execute(context.Background(), llm.ToolCall{ID: "call-pl", Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: tools.ProjectListToolName, Arguments: `{}`}})
}

// TestProjectListMergesRunningSessions（感知用户当前活动之二）：project_list
// 的 server 装配回调把 busySessions() 合流进 ListProjectStats——运行中的会话
// 按归属聚合进项目的 Running 位，工具输出行尾出现「运行中」；未分组 busy
// 会话不挂到任何项目上。busy 用卡在 gate 里的假流制造。
func TestProjectListMergesRunningSessions(t *testing.T) {
	gate := make(chan struct{})
	stream := func(_ context.Context, _ config.ModelConfig, _ []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 2)
		go func() {
			<-gate
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "ok"}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "ok"}, FinishReason: llm.FinishStop,
			}}
			close(ch)
		}()
		return ch, nil
	}
	srv, client, _ := newTestServer(t, stream)
	dir := initGitProject(t)
	meta := addGitProject(t, client, dir)

	// 项目会话跑起来（busy）
	created := createTestSession(t, client, meta.ID)
	sendResp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: created, Text: "跑起来"})
	if sendResp == nil || sendResp.Error != nil {
		t.Fatalf("chat.send 失败: %+v", sendResp)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !srv.peekSession(created).Busy() {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.peekSession(created).Busy() {
		t.Fatal("项目会话应处于运行中（假流被 gate 卡住）")
	}

	// project_list 输出：该项目行尾有「运行中」
	out := projectListOutput(srv)
	if !strings.Contains(out, meta.Name) {
		t.Fatalf("输出应含项目名:\n%s", out)
	}
	if !strings.Contains(out, "，运行中\n") {
		t.Fatalf("运行中的项目行尾应有「运行中」:\n%s", out)
	}

	// 未分组 busy 会话：不挂到任何项目上（唯一一个「运行中」仍在项目行上）
	ungrouped := createTestSession(t, client, "")
	ugResp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: ungrouped, Text: "也跑起来"})
	if ugResp == nil || ugResp.Error != nil {
		t.Fatalf("未分组 chat.send 失败: %+v", ugResp)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !srv.peekSession(ungrouped).Busy() {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.peekSession(ungrouped).Busy() {
		t.Fatal("未分组会话应处于运行中")
	}
	out = projectListOutput(srv)
	if strings.Count(out, "运行中") != 1 {
		t.Fatalf("未分组 busy 会话不应计入任何项目（输出只应有一处「运行中」）:\n%s", out)
	}
	close(gate)
	waitSessionIdle(t, srv, created)
	waitSessionIdle(t, srv, ungrouped)
}

// sessionActivityOutput 经工具注册表调 session_activity（与模型走的同一条路径）。
func sessionActivityOutput(srv *Server, argsJSON string) string {
	return srv.treg.Execute(context.Background(), llm.ToolCall{ID: "call-sa", Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: tools.SessionActivityToolName, Arguments: argsJSON}})
}

// TestAssistantSessionActivityToolAndStaticPrompt：
//   - 助手获取项目会话进度走 session_activity 工具（总览 + 单会话详情均可用）；
//   - 项目会话开始运行/结束后，助手系统提示词（msgs[0]）保持逐字节不变，确保 KV 缓存不被击穿。
func TestAssistantSessionActivityToolAndStaticPrompt(t *testing.T) {
	gate := make(chan struct{})
	var promptMu sync.Mutex
	var assistantPrompts []string
	stream := func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 2)
		isAssistant := len(msgs) > 0 && msgs[0].Role == "system" && strings.Contains(msgs[0].Content, "个人智能体助手")
		if isAssistant {
			promptMu.Lock()
			assistantPrompts = append(assistantPrompts, msgs[0].Content)
			promptMu.Unlock()
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "ok"}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "ok"}, FinishReason: llm.FinishStop,
			}}
			close(ch)
			return ch, nil
		}
		go func() {
			<-gate
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "done"}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "done"}, FinishReason: llm.FinishStop,
			}}
			close(ch)
		}()
		return ch, nil
	}
	srv, client, _ := newTestServer(t, stream)
	dir := initGitProject(t)
	meta := addGitProject(t, client, dir)

	// 1. 助手先跑一轮（记录系统提示词快照 1）
	resp := client.call(protocol.MethodAssistantNew, map[string]any{})
	if resp.Error != nil {
		t.Fatalf("assistant.new: %v", resp.Error)
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := unmarshalResult(resp, &created); err != nil {
		t.Fatal(err)
	}
	if r := client.call(protocol.MethodAssistantSend, protocol.ChatSendParams{
		SessionID: created.SessionID, Text: "第一轮"}); r.Error != nil {
		t.Fatalf("assistant.send #1: %v", r.Error)
	}
	if err := waitAssistantIdle(srv, created.SessionID); err != nil {
		t.Fatal(err)
	}

	// 2. 启动一个项目会话与一个未分组会话（卡在 gate 上处于运行中），并给项目会话写入 todo
	projSess := createTestSession(t, client, meta.ID)
	_ = srv.st.SaveTodos(projSess, []sessiondata.TodoItem{
		{Content: "排查性能瓶颈", Status: "done"},
		{Content: "落地缓存修复", Status: "active"},
	})
	if r := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: projSess, Text: "优化缓存"}); r == nil || r.Error != nil {
		t.Fatalf("chat.send proj: %+v", r)
	}
	ungrouped := createTestSession(t, client, "")
	if r := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: ungrouped, Text: "也跑起来"}); r == nil || r.Error != nil {
		t.Fatalf("chat.send ungrouped: %+v", r)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (!srv.peekSession(projSess).Busy() || !srv.peekSession(ungrouped).Busy()) {
		time.Sleep(10 * time.Millisecond)
	}

	// 3. 助手再跑一轮：尽管后台多了两个运行中会话，系统提示词必须与第一轮逐字节一致！
	if r := client.call(protocol.MethodAssistantSend, protocol.ChatSendParams{
		SessionID: created.SessionID, Text: "第二轮"}); r.Error != nil {
		t.Fatalf("assistant.send #2: %v", r.Error)
	}
	if err := waitAssistantIdle(srv, created.SessionID); err != nil {
		t.Fatal(err)
	}
	promptMu.Lock()
	p1, p2 := assistantPrompts[0], assistantPrompts[1]
	promptMu.Unlock()
	if p1 != p2 {
		t.Fatalf("项目活动变化不应改写助手系统提示词前缀（KV 缓存保护）")
	}

	// 4. session_activity 工具总览：应包含两个运行中会话、域归属标注与清单进度
	overview := sessionActivityOutput(srv, `{}`)
	for _, want := range []string{
		"此刻运行中（2）",
		projSess,
		meta.Name,
		"落地缓存修复",
		ungrouped,
		"主域 · 未分组",
	} {
		if !strings.Contains(overview, want) {
			t.Fatalf("session_activity 总览缺 %q:\n%s", want, overview)
		}
	}

	// 5. session_activity 工具单会话详情：返回状态、todo 清单与最近消息
	detail := sessionActivityOutput(srv, `{"session_id":"`+projSess+`"}`)
	for _, want := range []string{
		"状态: 运行中",
		"任务清单（完成 1 · 进行 1 · 待办 0）",
		"▶ 落地缓存修复",
		"优化缓存",
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("session_activity 详情缺 %q:\n%s", want, detail)
		}
	}

	close(gate)
	waitSessionIdle(t, srv, projSess)
	waitSessionIdle(t, srv, ungrouped)
}

// TestAssistantEventNameMapping：事件域映射表——chat.* 与 todo.updated /
// files.changed 换 assistant 前缀；全局事件（session.changed）原样。
func TestAssistantEventNameMapping(t *testing.T) {
	cases := map[string]string{
		"chat.userMessage":     "assistant.userMessage",
		"chat.delta":           "assistant.delta",
		"chat.toolCall":        "assistant.toolCall",
		"chat.toolResult":      "assistant.toolResult",
		"chat.confirmRequest":  "assistant.confirmRequest",
		"chat.done":            "assistant.done",
		"chat.error":           "assistant.error",
		"chat.busy":            "assistant.busy",
		"chat.dispatchStart":   "assistant.dispatchStart",
		"chat.dispatchEnd":     "assistant.dispatchEnd",
		"chat.compacted":       "assistant.compacted",
		"todo.updated":         "assistant.todoUpdated",
		"files.changed":        "assistant.filesChanged",
		"chat.approvalChanged": "assistant.approvalChanged",
		"chat.modelChanged":    "assistant.modelChanged",
		"session.changed":      "session.changed", // 全局事件两域共用
		"model.changed":        "model.changed",
		"agent.changed":        "agent.changed",
	}
	for in, want := range cases {
		if got := assistantEventName(in); got != want {
			t.Fatalf("assistantEventName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAssistantResolverDelegates（验收② 的名单面）：助手解析器的 Delegates
// 从库里现读（启用且非主）——run_task 的 agent 参数候选面。
func TestAssistantResolverDelegates(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	r := &assistantAgentResolver{st: srv.st}
	ac, ok := r.Resolve("assistant")
	if !ok {
		t.Fatal("assistant 应可解析")
	}
	if ac.Def.ID != "assistant" {
		t.Fatalf("解析出的定义应是助手: %+v", ac.Def)
	}
	for _, d := range ac.Delegates {
		if d.IsMain {
			t.Fatalf("委派名单不应含主 Agent: %+v", d)
		}
		if d.ID == "merger" {
			t.Fatalf("委派名单不应含内部合并 worker merger: %+v", d)
		}
		if !d.Enabled {
			t.Fatalf("委派名单不应含停用 Agent: %+v", d)
		}
	}
	if len(ac.Delegates) == 0 {
		t.Fatal("种子里有启用的执行 Agent，委派名单不应为空")
	}
	// 非助手 id：走库现读（四层组合按被指名的 Agent 走）
	if _, ok := r.Resolve("main"); !ok {
		t.Fatal("main 应可按 id 解析")
	}
	if _, ok := r.Resolve("nobody"); ok {
		t.Fatal("不存在的 id 不应解析成功")
	}
}

// TestAssistantDraftAndTreeWS：验证助手域 assistant.draft 持久化与 assistant.tree 骨架返回。
func TestAssistantDraftAndTreeWS(t *testing.T) {
	srv, client, _ := newTestServer(t, nil)
	var created protocol.SessionResult
	callResult(t, client, protocol.MethodAssistantNew, map[string]any{}, &created)
	if created.SessionID == "" {
		t.Fatal("assistant.new 应返回 session_id")
	}

	// 1. 写入草稿 → assistant.history 回带
	if resp := client.call(protocol.MethodAssistantDraft, protocol.ChatDraftParams{
		SessionID: created.SessionID, Text: "半截草稿内容",
	}); resp.Error != nil {
		t.Fatalf("assistant.draft 失败: %+v", resp.Error)
	}
	var hist protocol.ChatHistoryResult
	callResult(t, client, protocol.MethodAssistantHistory, protocol.ChatHistoryParams{SessionID: created.SessionID}, &hist)
	if hist.Draft != "半截草稿内容" {
		t.Fatalf("assistant.history 应回带落库草稿，实际 %q", hist.Draft)
	}

	// 2. 落两条消息 + /clear → assistant.tree 返回节点与分段
	if _, err := srv.st.AppendMsg(created.SessionID, llm.Message{Role: "user", Content: "第一轮提问"}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.st.AppendMsg(created.SessionID, llm.Message{Role: "assistant", Content: "第一轮回答"}); err != nil {
		t.Fatal(err)
	}
	var tree protocol.ChatTreeResult
	callResult(t, client, protocol.MethodAssistantTree, protocol.ChatTreeParams{SessionID: created.SessionID}, &tree)
	if len(tree.Nodes) == 0 {
		t.Fatalf("assistant.tree 应返回用户节点，实际 %+v", tree)
	}
}
