// jobs.go —— 统一的后台任务管理工具 `job`（list / status / kill）。
//
// 收敛了旧版的 job_output / wait / job_list / job_kill 四个工具：
//   - action="list"：列出运行中与最近的后台任务；
//   - action="status"：查看指定任务状态、耗时、退出信息、最新输出尾部与完整日志路径；
//   - action="kill"：停止指定任务（EndedBy=agent）。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/jobs"
)

const (
	JobToolName          = "job"
	jobStatusDefaultTail = 8 * 1024
	jobStatusMaxTail     = 64 * 1024
)

// SetJobs 注入后台任务管理器（server 装配时调用）。
func (r *Registry) SetJobs(mgr *jobs.Manager) {
	r.jobsMu.Lock()
	r.jobsMgr = mgr
	r.jobsMu.Unlock()
}

func (r *Registry) getJobs() *jobs.Manager {
	r.jobsMu.Lock()
	defer r.jobsMu.Unlock()
	return r.jobsMgr
}

func jobDef(r *Registry) *Def {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {"type": "string", "enum": ["list", "status", "kill"], "description": "list=列任务；status=查状态与尾部输出；kill=停止任务"},
			"job_id": {"type": "string", "description": "任务 id（status/kill 必填）"},
			"session_only": {"type": "boolean", "description": "仅 action=list：true 时只列当前会话归属的任务（默认 false 列出全部）"},
			"tail_bytes": {"type": "integer", "description": "仅 action=status：返回尾部输出的最大字节数（默认 8192，上限 65536）"}
		},
		"required": ["action"]
	}`)
	return &Def{
		Name: JobToolName,
		Description: "管理后台任务（含常驻 daemon 与超长命令自动转入后台的任务）：" +
			"action=list 列出任务；action=status 查看状态、耗时、尾部输出与完整日志路径（完整日志可用 read_file 查阅）；" +
			"action=kill 停止任务。不需要循环轮询状态——任务结束时系统会自动通知。",
		Parameters: schema,
		Risk:       RiskLow,
		Mutates:    false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Action      string `json:"action"`
				JobID       string `json:"job_id"`
				SessionOnly bool   `json:"session_only"`
				TailBytes   int    `json:"tail_bytes"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			mgr := r.getJobs()
			if mgr == nil {
				return "", fmt.Errorf("后台任务未装配（后端未初始化任务管理器）")
			}
			switch strings.TrimSpace(a.Action) {
			case "list":
				return execJobList(ctx, mgr, a.SessionOnly), nil
			case "status":
				return execJobStatus(mgr, strings.TrimSpace(a.JobID), a.TailBytes)
			case "kill":
				return execJobKill(mgr, strings.TrimSpace(a.JobID))
			default:
				return "", fmt.Errorf("未知 action %q（可用: list / status / kill）", a.Action)
			}
		},
	}
}

func execJobList(ctx context.Context, mgr *jobs.Manager, sessionOnly bool) string {
	filter := ""
	if sessionOnly {
		filter = OwnerSessionID(ctx)
		if filter == "" {
			filter = SessionID(ctx)
		}
	}
	snaps := mgr.List(filter)
	if len(snaps) == 0 {
		return "当前没有后台任务。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "共 %d 个后台任务：\n", len(snaps))
	for _, s := range snaps {
		tag := s.Kind
		if s.Daemon {
			tag += "/daemon"
		}
		dur := jobElapsed(s).Round(time.Second)
		ended := ""
		if s.EndedBy != "" {
			ended = " by=" + string(s.EndedBy)
		}
		detail := ""
		if s.Detail != "" {
			detail = " (" + s.Detail + ")"
		}
		fmt.Fprintf(&b, "- %s [%s %s%s%s, %s] %s\n", s.ID, tag, s.Status, ended, detail, dur, s.Label)
	}
	return strings.TrimRight(b.String(), "\n")
}

func execJobStatus(mgr *jobs.Manager, id string, tailBytes int) (string, error) {
	if id == "" {
		return "", fmt.Errorf("status 需要提供 job_id（先用 action=\"list\" 查看）")
	}
	if tailBytes <= 0 {
		tailBytes = jobStatusDefaultTail
	}
	if tailBytes > jobStatusMaxTail {
		tailBytes = jobStatusMaxTail
	}
	all, _, snap, err := mgr.Read(id, 0, jobs.DefaultOutputLimit)
	if err != nil {
		return "", err
	}
	tail := normalizeConsoleOutput([]byte(all))
	if len(tail) > tailBytes {
		cut := len(tail) - tailBytes
		for cut < len(tail) && (tail[cut]&0xC0) == 0x80 {
			cut++
		}
		tail = "…（前部省略）\n" + tail[cut:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "job_id: %s\n", snap.ID)
	kind := snap.Kind
	if snap.Daemon {
		kind += " (daemon)"
	}
	fmt.Fprintf(&b, "类型: %s | 状态: %s | 耗时: %s\n", kind, snap.Status, jobElapsed(snap).Round(time.Millisecond))
	if snap.Detail != "" || snap.EndedBy != "" {
		fmt.Fprintf(&b, "结果: %s (ended_by=%s)\n", snap.Detail, snap.EndedBy)
	}
	fmt.Fprintf(&b, "命令: %s\n", snap.Label)
	if snap.OutputPath != "" {
		fmt.Fprintf(&b, "完整日志: %s\n", snap.OutputPath)
	}
	if strings.TrimSpace(tail) == "" {
		b.WriteString("输出: （暂无输出）")
	} else {
		fmt.Fprintf(&b, "最近输出:\n%s", tail)
	}
	return b.String(), nil
}

func execJobKill(mgr *jobs.Manager, id string) (string, error) {
	if id == "" {
		return "", fmt.Errorf("kill 需要提供 job_id（先用 action=\"list\" 查看）")
	}
	snap, err := mgr.Kill(id, jobs.EndedAgent)
	if err != nil {
		return "", err
	}
	if snap.Status.Terminal() {
		return fmt.Sprintf("任务 %s 已经结束（%s，%s），无需再停。", snap.ID, snap.Status, snap.Detail), nil
	}
	return fmt.Sprintf("已请求停止任务 %s（%s）。", snap.ID, snap.Label), nil
}

func jobElapsed(s jobs.Snapshot) time.Duration {
	if s.StartedAt.IsZero() {
		return 0
	}
	if !s.FinishedAt.IsZero() {
		return s.FinishedAt.Sub(s.StartedAt)
	}
	return time.Since(s.StartedAt)
}
