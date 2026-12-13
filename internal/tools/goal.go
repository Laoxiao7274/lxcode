package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// GoalToolName 是长任务目标模式（/goal）的阶段计划与自动换段工具名。
const GoalToolName = "goal"

// GoalMilestone / SessionGoal 复用 sessiondata 中的共享定义。
type GoalMilestone = sessiondata.GoalMilestone
type SessionGoal = sessiondata.SessionGoal

// GoalStore 是会话级长任务目标的读写控制接口（经 ctx 注入）。
type GoalStore interface {
	Get() (*SessionGoal, error)
	Plan(acceptance string, constraints []string, milestones []GoalMilestone) (*SessionGoal, error)
	Checkpoint(milestones []GoalMilestone, handoff string, requestReset bool) (*SessionGoal, error)
	Complete(summary string) (*SessionGoal, error)
	Block(reason string) (*SessionGoal, error)
}

func goalDef(_ *Registry) *Def {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["status", "plan", "checkpoint", "complete", "block"],
				"description": "status=查看目标与里程碑现状；plan=设定验收标准/约束/阶段里程碑（不得篡改终极目标）；checkpoint=更新里程碑与交接结论（request_reset=true 时触发本轮收尾后自动换鲜上下文）；complete=确认终极目标全部达成；block=遇到卡点无法推进主目标时暂停并回报用户"
			},
			"acceptance": {
				"type": "string",
				"description": "可验证的终极目标验收标准（action=plan 时写入）"
			},
			"constraints": {
				"type": "array",
				"items": {"type": "string"},
				"description": "不可违反的用户硬约束列表（action=plan 时写入）"
			},
			"milestones": {
				"type": "array",
				"description": "阶段里程碑清单（2~6 项，action=plan/checkpoint 时更新）",
				"items": {
					"type": "object",
					"properties": {
						"id": {"type": "string"},
						"title": {"type": "string"},
						"status": {"type": "string", "enum": ["pending", "in_progress", "done", "skipped"]},
						"summary": {"type": "string"}
					},
					"required": ["title", "status"]
				}
			},
			"handoff": {
				"type": "string",
				"description": "本阶段压缩交接说明（写清已完成结果、关键验证命令/路径与下一阶段精准起手式；action=checkpoint/complete 时使用）"
			},
			"request_reset": {
				"type": "boolean",
				"description": "action=checkpoint 时设为 true，表示请求系统在当前工具轮完成后自动切开新上下文段（保留不可变目标锚点 + session_fact 事实账本 + handoff）"
			},
			"reason": {
				"type": "string",
				"description": "action=block 时必填：说明卡在哪条支线/缺少什么权限或需要用户拍板的路线选择"
			}
		},
		"required": ["action"]
	}`)

	desc := "管理长任务 /goal 模式的不可变目标锚点、阶段里程碑与自动换鲜上下文（segment_break）。" +
		"注意：终极目标 objective 由用户确立、此工具无权篡改；完成关键里程碑或收到换段提醒时，" +
		"先用 session_fact 沉淀硬事实，再调用 goal(action=\"checkpoint\", request_reset=true, handoff=...) 自动换鲜上下文继续推进，" +
		"防止上下文过长或偏离主线。"

	return &Def{
		Name:        GoalToolName,
		Description: desc,
		Parameters:  schema,
		Risk:        RiskLow,
		Mutates:     false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			gs := goalStoreFrom(ctx)
			if gs == nil {
				return "", fmt.Errorf("当前会话未挂载 goal 控制器")
			}
			var a struct {
				Action       string          `json:"action"`
				Acceptance   string          `json:"acceptance"`
				Constraints  []string        `json:"constraints"`
				Milestones   []GoalMilestone `json:"milestones"`
				Handoff      string          `json:"handoff"`
				RequestReset bool            `json:"request_reset"`
				Reason       string          `json:"reason"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			switch strings.ToLower(strings.TrimSpace(a.Action)) {
			case "status":
				g, err := gs.Get()
				if err != nil {
					return "", err
				}
				if g == nil {
					return "当前会话未开启 /goal 目标模式（可用 `/goal <目标>` 开启）。", nil
				}
				return sessiondata.FormatSessionGoal(g), nil

			case "plan":
				g, err := gs.Plan(a.Acceptance, a.Constraints, a.Milestones)
				if err != nil {
					return "", err
				}
				return "已更新目标阶段规划（终极目标保持锁定）：\n" + sessiondata.FormatSessionGoal(g), nil

			case "checkpoint":
				handoff := strings.TrimSpace(a.Handoff)
				if a.RequestReset && handoff == "" {
					return "", fmt.Errorf("request_reset=true 时必须填写非空的 handoff 交接说明")
				}
				g, err := gs.Checkpoint(a.Milestones, handoff, a.RequestReset)
				if err != nil {
					return "", err
				}
				if g.Status == sessiondata.GoalStatusBlocked {
					return "已触发防偏离门控，目标自动暂停并等待用户拍板：\n" + sessiondata.FormatSessionGoal(g), nil
				}
				if a.RequestReset {
					return "已记录阶段检查点，系统将在本工具轮收尾后自动清空冗余历史、仅保留目标锚点与事实账本进入下一阶段：\n" + sessiondata.FormatSessionGoal(g), nil
				}
				return "已更新阶段检查点：\n" + sessiondata.FormatSessionGoal(g), nil

			case "complete":
				g, err := gs.Complete(strings.TrimSpace(a.Handoff))
				if err != nil {
					return "", err
				}
				return "目标已标记完成：\n" + sessiondata.FormatSessionGoal(g), nil

			case "block":
				reason := strings.TrimSpace(a.Reason)
				if reason == "" {
					reason = strings.TrimSpace(a.Handoff)
				}
				if reason == "" {
					return "", fmt.Errorf("action=block 时必须提供 reason")
				}
				g, err := gs.Block(reason)
				if err != nil {
					return "", err
				}
				return "已标记目标阻塞并暂停推进：\n" + sessiondata.FormatSessionGoal(g), nil

			default:
				return "", fmt.Errorf("未知 action %q（只支持 status / plan / checkpoint / complete / block）", a.Action)
			}
		},
	}
}
