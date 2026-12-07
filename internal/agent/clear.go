// 会话内清空上下文（/clear 开启新对话段）：
//   - 在当前会话里追加一条 segment_break 分界线（保留全部历史供搜索/折叠展开）；
//   - 彻底清空当前活跃 LLM 上下文、已读文件缓存、任务清单与待投递通告；
//   - 可选携带 1 行交接摘要（handoff），作为新对话段首条 notice 注入上下文。
package agent

import (
	"fmt"
	"log"
	"strings"

	"github.com/moyunteng/lxcode/internal/llm"
)

// ClearResult 是 ClearContext 的结果。
type ClearResult struct {
	BreakSeq int64
	Handoff  string
}

// CheckpointIndexes 标出消息列表中压缩检查点的下标（供 server 懒加载历史段共用同一口径）。
func CheckpointIndexes(msgs []llm.Message) []int {
	return checkpointIndexes(msgs)
}

// ClearContext 清空当前会话的活跃上下文并开启新对话段（空闲且无挂起确认时允许）。
func (s *Session) ClearContext(handoff string) (ClearResult, error) {
	if err := s.ensureFullHistory(); err != nil {
		return ClearResult{}, err
	}
	handoff = strings.TrimSpace(handoff)

	s.mu.Lock()
	if s.busy || s.compacting {
		s.mu.Unlock()
		return ClearResult{}, fmt.Errorf("%w（请先停止当前生成或等待压缩完成再开启新对话段）", ErrBusy)
	}
	if s.pending != nil {
		s.mu.Unlock()
		return ClearResult{}, ErrPendingConfirm
	}
	st, id, agentID, prevWin := s.st, s.id, s.agentID, s.context.Window
	var breakSeq int64
	var newHistory []llm.Message

	breakMsg := llm.Message{
		Role:         "user",
		Content:      handoff,
		Notice:       true,
		SegmentBreak: true,
	}
	if st != nil {
		if err := s.ensureSessionLocked(); err != nil {
			s.mu.Unlock()
			return ClearResult{}, fmt.Errorf("创建会话失败: %w", err)
		}
		id = s.id
		seq, err := st.AppendMsg(id, breakMsg)
		if err != nil {
			s.mu.Unlock()
			return ClearResult{}, fmt.Errorf("写入对话段分界线失败: %w", err)
		}
		breakSeq = seq
		if handoff != "" {
			noteMsg := llm.Message{
				Role:    "user",
				Content: "[上一段交接] " + handoff,
				Notice:  true,
			}
			noteSeq, err := st.AppendMsg(id, noteMsg)
			if err != nil {
				s.mu.Unlock()
				return ClearResult{}, fmt.Errorf("写入交接摘要失败: %w", err)
			}
			noteMsg.Seq = noteSeq
			newHistory = []llm.Message{noteMsg}
		}
	} else if handoff != "" {
		newHistory = []llm.Message{{
			Role:    "user",
			Content: "[上一段交接] " + handoff,
			Notice:  true,
		}}
	}

	s.history = newHistory
	s.windowed = false
	s.todos = nil
	s.notices = nil
	s.passiveNotices = nil
	s.bumpHistoryLocked()
	s.mu.Unlock()

	s.readState.Reset()
	s.resetFactsInjection()
	if st != nil && id != "" {
		if err := st.SaveTodos(id, nil); err != nil {
			log.Printf("清空对话段任务清单失败（继续运行）: %v", err)
		}
	}

	win := s.contextWindowFor(agentID)
	if win == 0 {
		win = prevWin
	}
	u := ContextUsage{Window: win}
	if len(newHistory) > 0 {
		u = estimateContextUsage("", nil, newHistory)
		u.Window = win
		u.Estimated = true
	}
	s.mu.Lock()
	s.context = u
	usage := projectedUsage(s.context, s.history)
	s.mu.Unlock()
	persistContextUsage(st, id, u)

	s.emit(ClearedEvent{BreakSeq: breakSeq, Handoff: handoff, Context: usage})
	return ClearResult{BreakSeq: breakSeq, Handoff: handoff}, nil
}
