package server

import (
	"testing"

	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

func TestChatAndAssistantGoalOverWS(t *testing.T) {
	srv, client, _ := newTestServer(t, immediateStream)

	// 1. 项目会话：chat.goal 完整生命周期
	resp := client.call(protocol.MethodSessionNew, protocol.SessionNewParams{})
	if resp == nil || resp.Error != nil {
		t.Fatalf("session.new 失败: %+v", resp)
	}
	chatSess := decode[protocol.SessionResult](t, resp.Result)

	st0 := client.call(protocol.MethodChatGoal, protocol.GoalParams{SessionID: chatSess.SessionID, Action: "status"})
	if st0 == nil || st0.Error != nil {
		t.Fatalf("chat.goal status 失败: %+v", st0)
	}
	if res0 := decode[protocol.GoalResult](t, st0.Result); res0.Goal != nil {
		t.Fatalf("新会话 Goal 应为 nil: %+v", res0.Goal)
	}

	started := client.call(protocol.MethodChatGoal, protocol.GoalParams{
		SessionID: chatSess.SessionID,
		Action:    "start",
		Objective: "完成服务端 /goal 端到端校验",
	})
	if started == nil || started.Error != nil {
		t.Fatalf("chat.goal start 失败: %+v", started)
	}
	resStart := decode[protocol.GoalResult](t, started.Result)
	if !resStart.Started || resStart.Goal == nil || resStart.Goal.Status != sessiondata.GoalStatusActive {
		t.Fatalf("chat.goal start 返回异常: %+v", resStart)
	}
	waitSessionIdle(t, srv, chatSess.SessionID)

	histResp := client.call(protocol.MethodChatHistory, protocol.ChatHistoryParams{SessionID: chatSess.SessionID})
	if histResp == nil || histResp.Error != nil {
		t.Fatalf("chat.history 失败: %+v", histResp)
	}
	hist := decode[protocol.ChatHistoryResult](t, histResp.Result)
	if hist.Goal == nil || hist.Goal.Objective != "完成服务端 /goal 端到端校验" {
		t.Fatalf("chat.history 应回带 Goal: %+v", hist.Goal)
	}

	if paused := client.call(protocol.MethodChatGoal, protocol.GoalParams{SessionID: chatSess.SessionID, Action: "pause"}); paused == nil || paused.Error != nil {
		t.Fatalf("chat.goal pause 失败: %+v", paused)
	} else if decode[protocol.GoalResult](t, paused.Result).Goal.Status != sessiondata.GoalStatusPaused {
		t.Fatalf("pause 状态应为 paused")
	}
	if done := client.call(protocol.MethodChatGoal, protocol.GoalParams{SessionID: chatSess.SessionID, Action: "done"}); done == nil || done.Error != nil {
		t.Fatalf("chat.goal done 失败: %+v", done)
	} else if decode[protocol.GoalResult](t, done.Result).Goal.Status != sessiondata.GoalStatusAchieved {
		t.Fatalf("done 状态应为 achieved")
	}
	if cleared := client.call(protocol.MethodChatGoal, protocol.GoalParams{SessionID: chatSess.SessionID, Action: "clear"}); cleared == nil || cleared.Error != nil {
		t.Fatalf("chat.goal clear 失败: %+v", cleared)
	} else if decode[protocol.GoalResult](t, cleared.Result).Goal != nil {
		t.Fatalf("clear 后 Goal 应为 nil")
	}

	// 2. 助手会话：assistant.goal 同样可用
	aNew := client.call(protocol.MethodAssistantNew, map[string]any{})
	if aNew == nil || aNew.Error != nil {
		t.Fatalf("assistant.new 失败: %+v", aNew)
	}
	asstSess := decode[protocol.SessionResult](t, aNew.Result)

	aStart := client.call(protocol.MethodAssistantGoal, protocol.GoalParams{
		SessionID: asstSess.SessionID,
		Action:    "start",
		Objective: "助手域长任务目标验证",
	})
	if aStart == nil || aStart.Error != nil {
		t.Fatalf("assistant.goal start 失败: %+v", aStart)
	}
	waitAssistantIdle(srv, asstSess.SessionID)

	aPause := client.call(protocol.MethodAssistantGoal, protocol.GoalParams{SessionID: asstSess.SessionID, Action: "pause"})
	if aPause == nil || aPause.Error != nil || decode[protocol.GoalResult](t, aPause.Result).Goal.Status != sessiondata.GoalStatusPaused {
		t.Fatalf("assistant.goal pause 异常: %+v", aPause)
	}
	aClear := client.call(protocol.MethodAssistantGoal, protocol.GoalParams{SessionID: asstSess.SessionID, Action: "clear"})
	if aClear == nil || aClear.Error != nil || decode[protocol.GoalResult](t, aClear.Result).Goal != nil {
		t.Fatalf("assistant.goal clear 异常: %+v", aClear)
	}

	// 3. chat.send 纯文本 `/goal ...` 拦截器验证（适配手机端 / QQ Bot 直发）
	if s1 := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		SessionID: chatSess.SessionID,
		Text:      "/goal 通过斜杠文本开启目标",
	}); s1 == nil || s1.Error != nil {
		t.Fatalf("chat.send(/goal ...) 失败: %+v", s1)
	}
	waitSessionIdle(t, srv, chatSess.SessionID)

	chk := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		SessionID: chatSess.SessionID,
		Text:      "/goal status",
	})
	if chk == nil || chk.Error != nil {
		t.Fatalf("chat.send(/goal status) 失败: %+v", chk)
	}
	chkRes := decode[map[string]any](t, chk.Result)
	if chkRes["goal"] == nil {
		t.Fatalf("文本拦截开启的 Goal 应在 status 中返回: %+v", chkRes)
	}

	if p2 := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		SessionID: chatSess.SessionID,
		Text:      "/goal pause",
	}); p2 == nil || p2.Error != nil {
		t.Fatalf("chat.send(/goal pause) 失败: %+v", p2)
	}
	if c2 := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		SessionID: chatSess.SessionID,
		Text:      "/goal clear",
	}); c2 == nil || c2.Error != nil {
		t.Fatalf("chat.send(/goal clear) 失败: %+v", c2)
	}
}
