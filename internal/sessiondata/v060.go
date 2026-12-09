package sessiondata

import "time"

// MemoryItem 是一条跨会话持久化记忆（项目语义记忆 / 踩坑经验 / 用户偏好）。
type MemoryItem struct {
	ID            string    `json:"id"`
	Workspace     string    `json:"workspace,omitempty"` // 空 = 全局记忆；非空 = 绑定项目 id
	Kind          string    `json:"kind"`                // semantic / episodic / preference / pitfall
	Title         string    `json:"title"`
	Content       string    `json:"content"`
	Tags          []string  `json:"tags,omitempty"`
	SourceSession string    `json:"source_session,omitempty"`
	Hits          int       `json:"hits,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// TeamTask 是多 Agent 共享任务板（DAG）上的单个任务节点。
type TeamTask struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"` // pending / in_progress / done / blocked
	Assignee    string    `json:"assignee,omitempty"`
	BlockedBy   []string  `json:"blocked_by,omitempty"`
	ResultNote  string    `json:"result_note,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// PeerMessage 是同会话树并行子 Agent 之间的进程内直连消息。
type PeerMessage struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	To        string    `json:"to"` // 目标 agent/session id 或 "all"
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}
