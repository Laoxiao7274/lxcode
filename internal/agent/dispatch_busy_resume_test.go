// 子会话续跑运行态互斥（2026-12 正确性审查 A）：
//   - 同一轮并行派发两个 agent_dispatch 且 session 填同一子会话 id 时，两个
//     goroutine 会并发写同一条会话行（历史交错落库 = 静默数据污染）。
//   - 修复：openChildSession 续跑路径先查父会话 children 登记（RunningChild，
//     与 CancelChild 同一份数据），命中即回 ErrBusy 人话错误。
//
// 测试钉两条：
//  1. 子会话运行中（登记未注销）直接续跑同 id → openChildSession 返回 ErrBusy
//     语义错误（工具结果带「正在运行中」）；
//  2. 子会话收尾（登记注销）后续跑同 id → 放行并给出新结论（不误伤正常续跑）。
package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/tools"
)

// TestResumeBusyChildRejected：子会话在跑长任务（未收尾未注销）时，续跑同 id
// 必须被拒——工具结果报 ErrBusy 语义的「正在运行中」，且不得开出第二份运行时。
func TestResumeBusyChildRejected(t *testing.T) {
	env, st := newChildSessionEnv(t)
	calls := 0
	var seenSubPrompt bool
	env.s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		if strings.Contains(msgs[0].Content, "调度中枢") {
			calls++
			if calls > 1 {
				go func() {
					defer close(ch)
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", Content: "已处理。"}, FinishReason: llm.FinishStop}}
				}()
				return ch, nil
			}
			tc := llm.ToolCall{ID: "call-d1"}
			tc.Function.Name = "agent_dispatch"
			tc.Function.Arguments = `{"agent":"coder","task":"慢慢跑"}`
			go func() {
				defer close(ch)
				ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls}}
			}()
			return ch, nil
		}
		// 子会话语境：发一个 delta 后挂住（长任务，等待父轮侧的取消收尾）
		if strings.Contains(msgs[0].Content, "执行协议") || strings.Contains(msgs[0].Content, "代码") {
			seenSubPrompt = true
			go func() {
				defer close(ch)
				ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "干着活"}
				<-ctx.Done()
				ch <- llm.StreamEvent{Type: llm.EventError, Err: context.Canceled,
					Result: &llm.ChatResult{Message: llm.Message{Role: "assistant", Content: "干着活"}}}
			}()
			return ch, nil
		}
		go func() {
			defer close(ch)
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "子结论"}, FinishReason: llm.FinishStop}}
		}()
		return ch, nil
	})
	_ = seenSubPrompt

	if err := env.s.Send("派个活"); err != nil {
		t.Fatal(err)
	}
	// 等子会话开起来并登记进父会话（出现 1 个子会话行即已登记在跑）
	var childID string
	waitFor(t, func() bool {
		kids, err := st.ChildrenOf(env.s.SessionID())
		if err != nil || len(kids) != 1 {
			return false
		}
		childID = kids[0].ID
		return true
	})
	// 此刻子会话在跑：RunningChild 必须命中（前置断言——互斥的数据源就在）
	if env.s.RunningChild(childID) == nil {
		t.Fatal("前置：运行中的子会话应被 RunningChild 命中")
	}
	// 直接续跑同 id：openChildSession 必须拒绝（ErrBusy 语义）
	dcall := tools.DispatchCall{Agent: "coder", Task: "续跑测试",
		Session:        childID,
		DispatchID:     newConfirmID(),
		OwnerSessionID: env.s.SessionID(),
		DispatchSeq:    1}
	ac, ok := env.s.agents.Resolve("coder")
	if !ok {
		t.Fatal("前置：coder 应可解析")
	}
	_, _, _, err := env.s.openChildSession(dcall, ac)
	if err == nil || !strings.Contains(err.Error(), "正在运行中") {
		t.Fatalf("运行中的子会话续跑应被拒绝（ErrBusy 人话）: %v", err)
	}

	// 收尾：取消子轮，父轮跑完（工具结果报取消），登记注销
	env.s.CancelChild(childID)
	waitDispatchIdle(t, env.s)
	if env.s.RunningChild(childID) != nil {
		t.Fatal("收尾后登记应已注销")
	}
}

// TestResumeAfterChildFinishes：子会话正常收尾（注销）后，续跑同 id 放行。
func TestResumeAfterChildFinishes(t *testing.T) {
	env, st := newChildSessionEnv(t)
	var childIDSeen string
	round, phase := 0, 1
	env.s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		if strings.Contains(msgs[0].Content, "调度中枢") {
			round++
			if round == 1 {
				// 本轮派发：phase 1 = 新开（不带 session）；phase 2 = 续跑（带 session）
				args := `{"agent":"coder","task":"先跑一遍"}`
				if phase == 2 {
					args = `{"agent":"coder","task":"再跑一遍","session":"` + childIDSeen + `"}`
				}
				tc := llm.ToolCall{ID: "call-d1"}
				tc.Function.Name = "agent_dispatch"
				tc.Function.Arguments = args
				go func() {
					defer close(ch)
					ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: tc}
					ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
						Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}, FinishReason: llm.FinishToolCalls}}
				}()
				return ch, nil
			}
			go func() {
				defer close(ch)
				ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
					Message: llm.Message{Role: "assistant", Content: "收尾。"}, FinishReason: llm.FinishStop}}
			}()
			return ch, nil
		}
		// 子会话语境（种子 coder 的执行协议）：统一给结论（续跑轮历史更长不分支）
		go func() {
			defer close(ch)
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "子结论"}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "子结论"}, FinishReason: llm.FinishStop}}
		}()
		return ch, nil
	})

	// phase 1：派发新子会话（这轮里 round1 派发 + round2 收尾）
	if err := env.s.Send("派个活"); err != nil {
		t.Fatal(err)
	}
	waitDispatchIdle(t, env.s)
	kids, err := st.ChildrenOf(env.s.SessionID())
	if err != nil || len(kids) != 1 {
		t.Fatalf("前置：应有一个子会话: %+v err=%v", kids, err)
	}
	childIDSeen = kids[0].ID

	// phase 2：续跑同 id（此时子会话已收尾且登记已注销，必须放行）
	phase = 2
	round = 0
	if err := env.s.Send("继续那个子会话"); err != nil {
		t.Fatal(err)
	}
	waitDispatchIdle(t, env.s)
	for _, m := range env.s.History().Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "正在运行中") {
			t.Fatalf("已收尾的子会话续跑不应被互斥拒绝: %s", m.Content)
		}
	}
	// 续跑复用同一条子会话行（不新开）：互斥之外顺带钉住续跑语义不回归
	final, err := st.ChildrenOf(env.s.SessionID())
	if err != nil || len(final) != 1 || final[0].ID != childIDSeen {
		t.Fatalf("续跑应复用同一子会话（不新开）: %+v 首次=%s", final, childIDSeen)
	}
}
