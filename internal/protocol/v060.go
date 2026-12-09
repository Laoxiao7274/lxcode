package protocol

import (
	"encoding/json"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// ChatReplayParams 是 chat.replay 的参数：客户端断线重连后按单调 event_seq 增量补发缺失事件。
type ChatReplayParams struct {
	SessionID string `json:"session_id"`
	AfterSeq  int64  `json:"after_seq"`
}

// ReplayEvent 是事件流环缓冲中的单条可重放通知。
type ReplayEvent struct {
	Seq    int64           `json:"seq"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// ChatReplayResult 是 chat.replay 的应答。
// Gap=true 表示 after_seq 已超出服务端缓冲窗口（如重启或久断），客户端应回落全量 chat.history。
type ChatReplayResult struct {
	SessionID string        `json:"session_id"`
	LatestSeq int64         `json:"latest_seq"`
	Gap       bool          `json:"gap"`
	Events    []ReplayEvent `json:"events,omitempty"`
}

// MemoryListParams 是 memory.list 的参数。
type MemoryListParams struct {
	Workspace string `json:"workspace,omitempty"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// MemoryListResult 是 memory.list 的应答。
type MemoryListResult struct {
	Items []sessiondata.MemoryItem `json:"items"`
}

// MemorySaveParams 是 memory.save 的参数。
type MemorySaveParams struct {
	ID        string   `json:"id,omitempty"`
	Workspace string   `json:"workspace,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	Tags      []string `json:"tags,omitempty"`
}

// MemoryDeleteParams 是 memory.delete 的参数。
type MemoryDeleteParams struct {
	ID string `json:"id"`
}
