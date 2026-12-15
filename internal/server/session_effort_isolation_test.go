package server

import (
	"encoding/json"
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/protocol"
)

func TestSessionEffortIsolationAndTurnReceipt(t *testing.T) {
	srv, client, reg := newTestServer(t, usageStream(100))
	// 注册一个声明推理能力的模型 + 一个非推理模型
	if err := reg.Add(config.ModelConfig{
		ID: "r1", Model: "r1", Format: "openai", BaseURL: "http://127.0.0.1:1/v1",
		Enabled: true, ContextWindow: 128000, MaxOutputTokens: 8192,
		Capabilities: config.Capabilities{Tools: true, Reasoning: true},
	}); err != nil {
		t.Fatalf("add r1: %v", err)
	}
	if err := reg.Add(config.ModelConfig{
		ID: "plain1", Model: "plain1", Format: "openai", BaseURL: "http://127.0.0.1:1/v1",
		Enabled: true, ContextWindow: 128000, MaxOutputTokens: 8192,
		Capabilities: config.Capabilities{Tools: true, Reasoning: false},
	}); err != nil {
		t.Fatalf("add plain1: %v", err)
	}
	if err := reg.SetRole("default", "r1"); err != nil {
		t.Fatalf("set default: %v", err)
	}

	sidA := createTestSession(t, client, "")
	sidB := createTestSession(t, client, "")

	// 给 A 设 high，给 B 设 minimal —— 互不干扰
	if resp := client.call(protocol.MethodChatEffort, protocol.ChatEffortParams{SessionID: sidA, Effort: "high"}); resp.Error != nil {
		t.Fatalf("chat.effort A: %+v", resp.Error)
	}
	if resp := client.call(protocol.MethodChatEffort, protocol.ChatEffortParams{SessionID: sidB, Effort: "minimal"}); resp.Error != nil {
		t.Fatalf("chat.effort B: %+v", resp.Error)
	}

	histA := readTestHistory(t, client, sidA)
	histB := readTestHistory(t, client, sidB)
	if histA.Effort != "high" {
		t.Fatalf("会话 A 应为 high，实得 %q", histA.Effort)
	}
	if histB.Effort != "minimal" {
		t.Fatalf("会话 B 应为 minimal，实得 %q", histB.Effort)
	}

	// 不带请求级 effort 发消息：各自按自己持久化的 effort 发出，且消息上盖章实际 effort
	sendNoEffort := func(sid string) protocol.DoneParams {
		if resp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: sid, Text: "hi"}); resp.Error != nil {
			t.Fatalf("chat.send %s: %+v", sid, resp.Error)
		}
		ev := waitSessionEvent(t, client, protocol.EventDone, sid)
		var d protocol.DoneParams
		decodeServerResult(t, ev.Params, &d)
		waitSessionBusy(t, client, sid, false)
		return d
	}
	doneA := sendNoEffort(sidA)
	doneB := sendNoEffort(sidB)

	if doneA.Effort != "high" || doneA.Message.Effort != "high" {
		t.Fatalf("会话 A done 应回执 effort=high，实得 done=%q msg=%q", doneA.Effort, doneA.Message.Effort)
	}
	if doneB.Effort != "minimal" || doneB.Message.Effort != "minimal" {
		t.Fatalf("会话 B done 应回执 effort=minimal，实得 done=%q msg=%q", doneB.Effort, doneB.Message.Effort)
	}

	// 历史回放也必须持久保留消息上的 effort
	histA2 := readTestHistory(t, client, sidA)
	var lastMsgA string
	for _, m := range histA2.Messages {
		if m.Role == "assistant" {
			lastMsgA = m.Effort
		}
	}
	if lastMsgA != "high" {
		t.Fatalf("历史回放中 A 的 assistant 消息应含 effort=high，实得 %q", lastMsgA)
	}

	// 切到非推理模型：请求不应带 effort，消息回执应为空（诚实不虚报）
	if resp := client.call(protocol.MethodChatModel, protocol.ChatModelParams{SessionID: sidA, ModelID: "plain1"}); resp.Error != nil {
		t.Fatalf("chat.model plain1: %+v", resp.Error)
	}
	donePlain := sendNoEffort(sidA)
	if donePlain.Effort != "" || donePlain.Message.Effort != "" {
		t.Fatalf("非推理模型不应回执 effort，实得 done=%q msg=%q", donePlain.Effort, donePlain.Message.Effort)
	}

	// 域闸门校验：严禁拿主域 session_id 调 assistant.effort / assistant.history
	if resp := client.call(protocol.MethodAssistantEffort, protocol.ChatEffortParams{SessionID: sidA, Effort: "low"}); resp.Error == nil {
		t.Fatalf("拿主域会话 id 调 assistant.effort 应被域闸门拒绝，实得成功: %+v", resp.Result)
	}
	if srv.isAssistantSession(sidA) {
		t.Fatalf("主域会话 %s 被拒绝后不应污染 isAssistantSession", sidA)
	}

	// 助手域会话自身独立持久化 effort
	aResp := client.call(protocol.MethodAssistantNew, map[string]any{})
	if aResp.Error != nil {
		t.Fatalf("assistant.new: %+v", aResp.Error)
	}
	var aCreated protocol.SessionResult
	ab, _ := json.Marshal(aResp.Result)
	_ = json.Unmarshal(ab, &aCreated)
	if resp := client.call(protocol.MethodAssistantEffort, protocol.ChatEffortParams{SessionID: aCreated.SessionID, Effort: "high"}); resp.Error != nil {
		t.Fatalf("assistant.effort: %+v", resp.Error)
	}
	ahResp := client.call(protocol.MethodAssistantHistory, protocol.ChatHistoryParams{SessionID: aCreated.SessionID})
	if ahResp.Error != nil {
		t.Fatalf("assistant.history: %+v", ahResp.Error)
	}
	var ah protocol.ChatHistoryResult
	ahb, _ := json.Marshal(ahResp.Result)
	_ = json.Unmarshal(ahb, &ah)
	if ah.Effort != "high" {
		t.Fatalf("助手会话 effort 应为 high，实得 %q", ah.Effort)
	}
}
