package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// SessionFactToolName 是跨父子 Agent 共享事实账本的工具名。
const SessionFactToolName = "session_fact"

// SessionFact 复用 sessiondata 中的共享定义。
type SessionFact = sessiondata.SessionFact

// FactStore 是会话级共享事实账本的读写接口（经 ctx 注入，指向顶层 owner 会话）。
type FactStore interface {
	List() ([]SessionFact, error)
	Upsert(items []SessionFact) ([]SessionFact, error)
	Delete(key string) ([]SessionFact, error)
}

func sessionFactDef(r *Registry) *Def {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["list", "set", "delete"],
				"description": "list=查看当前会话共享事实账本；set=写入或更新一条或多条事实；delete=按 key 删除过期/错误事实"
			},
			"key": {
				"type": "string",
				"description": "事实键名（短小明确，如 pc-client.androidType.V2 或 api.base_url）；action=set/delete 时使用"
			},
			"value": {
				"type": "string",
				"description": "已确认的事实值、精确枚举/路径/契约或未证实阻断说明；action=set 单条写入时必填"
			},
			"source": {
				"type": "string",
				"description": "证据出处（文件路径:行号、命令输出或接口 URL），便于其他 Agent 复核"
			},
			"verified": {
				"type": "boolean",
				"description": "是否已通过工具/源码/接口一手实证（默认 true）；未证实的猜测或阻断项必须显式设 false"
			},
			"items": {
				"type": "array",
				"description": "批量写入多条事实（action=set 时可选，替代单条 key/value）",
				"items": {
					"type": "object",
					"properties": {
						"key": {"type": "string"},
						"value": {"type": "string"},
						"source": {"type": "string"},
						"verified": {"type": "boolean"}
					},
					"required": ["key", "value"]
				}
			}
		},
		"required": ["action"]
	}`)

	desc := "读写当前会话树共享的事实账本（父 Agent 与全部子 Agent 互通，且在上下文压缩后依然保留）。" +
		"用于沉淀已实证的关键枚举/字段含义/文件路径/接口契约/用户硬约束（verified=true），" +
		"或标记尚未实证的阻断项（verified=false）。禁止把未证实的猜测标成 verified=true。"

	return &Def{
		Name:        SessionFactToolName,
		Description: desc,
		Parameters:  schema,
		Risk:        RiskLow,
		Mutates:     false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			fs := factStoreFrom(ctx)
			if fs == nil {
				return "", fmt.Errorf("当前会话未挂载共享事实账本")
			}
			var a struct {
				Action   string `json:"action"`
				Key      string `json:"key"`
				Value    string `json:"value"`
				Source   string `json:"source"`
				Verified *bool  `json:"verified"`
				Items    []struct {
					Key      string `json:"key"`
					Value    string `json:"value"`
					Source   string `json:"source"`
					Verified *bool  `json:"verified"`
				} `json:"items"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			action := strings.ToLower(strings.TrimSpace(a.Action))
			switch action {
			case "list":
				facts, err := fs.List()
				if err != nil {
					return "", err
				}
				if len(facts) == 0 {
					return "当前会话共享事实账本为空。", nil
				}
				return fmt.Sprintf("当前会话共享事实账本（共 %d 条）：\n%s",
					len(facts), sessiondata.FormatSessionFacts(facts)), nil

			case "set":
				now := time.Now().Format(time.RFC3339)
				var toSet []SessionFact
				if len(a.Items) > 0 {
					for i, it := range a.Items {
						k := strings.TrimSpace(it.Key)
						v := strings.TrimSpace(it.Value)
						if k == "" || v == "" {
							return "", fmt.Errorf("items[%d] 的 key 和 value 均不能为空", i)
						}
						verified := true
						if it.Verified != nil {
							verified = *it.Verified
						}
						toSet = append(toSet, SessionFact{
							Key:       k,
							Value:     v,
							Source:    strings.TrimSpace(it.Source),
							Verified:  verified,
							UpdatedAt: now,
						})
					}
				} else {
					k := strings.TrimSpace(a.Key)
					v := strings.TrimSpace(a.Value)
					if k == "" || v == "" {
						return "", fmt.Errorf("action=set 时必须提供非空的 key 与 value（或提供 items 数组）")
					}
					verified := true
					if a.Verified != nil {
						verified = *a.Verified
					}
					toSet = append(toSet, SessionFact{
						Key:       k,
						Value:     v,
						Source:    strings.TrimSpace(a.Source),
						Verified:  verified,
						UpdatedAt: now,
					})
				}
				facts, err := fs.Upsert(toSet)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("已写入 %d 条事实（账本现共 %d 条）：\n%s",
					len(toSet), len(facts), sessiondata.FormatSessionFacts(facts)), nil

			case "delete":
				k := strings.TrimSpace(a.Key)
				if k == "" {
					return "", fmt.Errorf("action=delete 时 key 不能为空")
				}
				facts, err := fs.Delete(k)
				if err != nil {
					return "", err
				}
				if len(facts) == 0 {
					return fmt.Sprintf("已删除事实 %q，当前账本为空。", k), nil
				}
				return fmt.Sprintf("已删除事实 %q（账本现余 %d 条）：\n%s",
					k, len(facts), sessiondata.FormatSessionFacts(facts)), nil

			default:
				return "", fmt.Errorf("未知 action %q（只支持 list / set / delete）", a.Action)
			}
		},
	}
}
