package server

import (
	"errors"
	"strings"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

func goalStartPrompt(objective string) string {
	return "【/goal 长任务模式已开启】\n" +
		"终极目标（不可篡改）：" + strings.TrimSpace(objective) + "\n\n" +
		"执行要求：\n" +
		"1. 先调用 `goal(action=\"plan\", acceptance=..., constraints=..., milestones=[...])` 设定可验证的验收标准与 2~6 个阶段里程碑（不要篡改终极目标）；\n" +
		"2. 每完成关键里程碑、沉淀关键实证事实（先写 `session_fact`）或收到换段提醒时，调用 `goal(action=\"checkpoint\", milestones=..., handoff=..., request_reset=true)` 自动切开新上下文段，保持上下文清爽、绝不偏离主目标；\n" +
		"3. 高噪音探测与大批量试错优先派给子会话执行，只回收结构化结论；\n" +
		"4. 全部验收标准达成后调用 `goal(action=\"complete\", handoff=...)` 并向用户汇报结果；遇到真正无法绕过的阻塞时调用 `goal(action=\"block\", reason=...)` 请求用户拍板。"
}

func goalResumePrompt(g *sessiondata.SessionGoal) string {
	obj := ""
	if g != nil {
		obj = g.Objective
	}
	return "【继续执行 /goal 长任务】\n" +
		"终极目标（不可篡改）：" + obj + "\n" +
		"请先读取目标进度与事实账本（如需要），从当前未完成里程碑继续推进；阶段满载或里程碑完成时调用 `goal(action=\"checkpoint\", request_reset=true, handoff=...)` 保持上下文清爽。"
}

// handleGoalRPC 处理 chat.goal 与 assistant.goal 的统一入口。
func (s *Server) handleGoalRPC(req *protocol.Request, sessionID string, sess *agent.Session, p protocol.GoalParams, extraSendOpts ...agent.SendOpt) *protocol.Response {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "status"
	}
	if !protocol.ValidateEffort(p.Effort) {
		return protocol.NewError(req.ID, protocol.CodeInvalidParams,
			"effort 必须是 minimal/low/medium/high 之一（空 = 模型默认）")
	}

	switch action {
	case "status":
		return protocol.NewResult(req.ID, protocol.GoalResult{
			SessionID: sessionID,
			Goal:      sess.Goal(),
		})

	case "start":
		g, err := sess.StartGoal(p.Objective)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		started := false
		if !sess.Busy() {
			sp := protocol.ChatSendParams{
				SessionID: sessionID,
				Text:      goalStartPrompt(g.Objective),
				Effort:    p.Effort,
			}
			if err := s.sendAttachments(sessionID, sess, sp, nil, nil, nil, nil, extraSendOpts...); err != nil {
				return protocol.NewError(req.ID, errorCode(err), err.Error())
			}
			s.resetWakes(sessionID)
			started = true
		}
		return protocol.NewResult(req.ID, protocol.GoalResult{
			SessionID: sessionID,
			Goal:      g,
			Started:   started,
		})

	case "resume":
		g, err := sess.ControlGoal("resume")
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		started := false
		if !sess.Busy() {
			sp := protocol.ChatSendParams{
				SessionID: sessionID,
				Text:      goalResumePrompt(g),
				Effort:    p.Effort,
			}
			if err := s.sendAttachments(sessionID, sess, sp, nil, nil, nil, nil, extraSendOpts...); err != nil {
				return protocol.NewError(req.ID, errorCode(err), err.Error())
			}
			s.resetWakes(sessionID)
			started = true
		}
		return protocol.NewResult(req.ID, protocol.GoalResult{
			SessionID: sessionID,
			Goal:      g,
			Started:   started,
		})

	case "pause":
		g, err := sess.ControlGoal("pause")
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		sess.Cancel()
		return protocol.NewResult(req.ID, protocol.GoalResult{
			SessionID: sessionID,
			Goal:      g,
		})

	case "done", "complete", "clear":
		g, err := sess.ControlGoal(action)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, protocol.GoalResult{
			SessionID: sessionID,
			Goal:      g,
		})

	default:
		return protocol.NewError(req.ID, protocol.CodeInvalidParams,
			"未知 goal action（只支持 start / status / pause / resume / done / clear）")
	}
}

// maybeHandleGoalSlashSend 在 chat.send / assistant.send 文本入口拦截纯文本 `/goal ...` 命令，
// 使桌面端直发、Android 端与 QQ Bot 端无需额外前端改动即可使用完整 `/goal` 能力。
// 返回 non-nil *protocol.Response 表示已拦截并直接响应；返回 nil 表示继续走常规发送流程（可能改写了 p.Text）。
func (s *Server) maybeHandleGoalSlashSend(req *protocol.Request, sessionID string, sess *agent.Session, p *protocol.ChatSendParams) *protocol.Response {
	if len(p.Images) > 0 || len(p.Files) > 0 {
		return nil
	}
	trimmed := strings.TrimSpace(p.Text)
	if trimmed != "/goal" && !strings.HasPrefix(trimmed, "/goal ") {
		return nil
	}
	arg := strings.TrimSpace(strings.TrimPrefix(trimmed, "/goal"))
	lower := strings.ToLower(arg)

	switch lower {
	case "", "status":
		return protocol.NewResult(req.ID, map[string]any{
			"accepted":   true,
			"session_id": sessionID,
			"goal":       sess.Goal(),
		})
	case "pause":
		g, err := sess.ControlGoal("pause")
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		sess.Cancel()
		return protocol.NewResult(req.ID, map[string]any{
			"accepted":   true,
			"session_id": sessionID,
			"goal":       g,
		})
	case "done", "complete", "clear":
		g, err := sess.ControlGoal(lower)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, map[string]any{
			"accepted":   true,
			"session_id": sessionID,
			"goal":       g,
		})
	case "resume":
		g, err := sess.ControlGoal("resume")
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		p.Text = goalResumePrompt(g)
		return nil
	default:
		g, err := sess.StartGoal(arg)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		p.Text = goalStartPrompt(g.Objective)
		return nil
	}
}

var _ = errors.New
