package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/jobs"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/tools"
)

// TestJobToolStatusInSession 验证统一 job(action="status") 工具在会话工具循环中正常读取状态与尾部输出。
func TestJobToolStatusInSession(t *testing.T) {
	reg, err := config.Load(filepath.Join(t.TempDir(), "config", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(config.ModelConfig{
		ID: "m1", BaseURL: "http://127.0.0.1:1/v1", Model: "m1", Enabled: true,
		Capabilities: config.Capabilities{Tools: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetRole(config.RoleDefault, "m1"); err != nil {
		t.Fatal(err)
	}

	s := New(reg, tools.New(), func(Event) {})
	defer s.Close()
	mgr := jobs.NewManager(t.TempDir())
	defer mgr.Shutdown()
	s.tools.SetJobs(mgr)

	j, err := mgr.Start(jobs.Spec{Kind: "bash", Label: "长任务", SessionID: "mem-x"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = j.Write([]byte("build ok\n"))
	j.Settle(jobs.StatusCompleted, jobs.EndedSelf, "退出码 0")

	round := 0
	s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		go func() {
			defer close(ch)
			round++
			if round > 1 {
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "已完成。"}, FinishReason: llm.FinishStop,
				}}
				return
			}
			tc := llm.ToolCall{ID: "c1"}
			tc.Function.Name = tools.JobToolName
			args, _ := json.Marshal(map[string]any{"action": "status", "job_id": j.ID()})
			tc.Function.Arguments = string(args)
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message:      llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}},
				FinishReason: llm.FinishToolCalls,
			}}
		}()
		return ch, nil
	})

	if err := s.SendWait(context.Background(), "查长任务状态"); err != nil {
		t.Fatal(err)
	}
	for _, m := range s.History().Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "completed") && strings.Contains(m.Content, "build ok") {
			return
		}
	}
	t.Fatalf("未在历史中看到 job status 结果: %+v", s.History().Messages)
}
