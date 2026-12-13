package agent

import (
	"time"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// Event 是内核推给宿主的类型化事件。宿主（CLI/桌面壳）按类型渲染：
// 流式增量、工具卡片、确认卡、todo 清单、轮次收尾。
//
// 为什么是 sealed interface 而不是一个大 struct：事件种类还会增长
// （投屏、审批扩展），接口让 switch 编译期穷尽——加新事件忘了处理某个
// 消费点是编译错误，不是运行时漏渲染。
type Event interface{ isEvent() }

// UserMsgEvent：用户消息入会话（宿主渲染自己的消息，回显确认）。
// DispatchID 非空 = 子会话的消息（派发方注入的任务说明书等）——经 childEmitter
// 带归属上抛，前端投进子会话自己的 state（子会话标签页的实时流要能看到
// 「新一轮的任务」，与 chat.history 回放出来的 user 消息保持一致）。
type UserMsgEvent struct {
	Message    llm.Message
	DispatchID string
}

// DeltaEvent：流式增量。Kind = "text"（正文）| "reasoning"（思考链）。
// DispatchID 非空 = 子 Agent 执行的增量（前端归属进 dispatch 卡）。
type DeltaEvent struct {
	Kind       string
	Text       string
	DispatchID string
}

// ToolCallEvent：模型发起了工具调用（执行前；确认门在其后）。
// DispatchID 非空 = 子 Agent 的调用。
type ToolCallEvent struct {
	ID         string
	Name       string
	Arguments  string
	DispatchID string
}

// ToolResultEvent：工具执行完成（IsError = 拒绝/失败）。
// DispatchID 非空 = 子 Agent 的结果。
// Attachments 非空 = 这次执行共享了附件（share_file——元数据随结果流动，
// 前端渲染附件卡；与结果消息 llm.Message.Attachments 同一份）。
type ToolResultEvent struct {
	ID          string
	Name        string
	Content     string
	IsError     bool
	DispatchID  string
	Attachments []llm.AttachmentRef
}

// ConfirmRequestEvent：高危工具等待人工裁决（宿主弹确认卡并回 Confirm）。
// Request.DispatchID 非空 = 子 Agent 的确认（前端把卡放进 dispatch 卡内）。
type ConfirmRequestEvent struct {
	Request *ConfirmRequest
}

// ConfirmRequest 是挂起等待裁决的请求。两种形态：
//   - Kind == ""（默认）：高危工具确认——用户批准/拒绝；
//   - Kind == "ask"：ask_user 的提问——用户以文本回答（Answer），或跳过。
type ConfirmRequest struct {
	ID         string
	Name       string
	Arguments  string
	Prompt     string
	DispatchID string // 非空 = 子 Agent 执行的确认（归属 dispatch 卡）
	// Kind 标记形态：空 = 高危工具确认（现状语义）；"ask" = ask_user 的提问。
	Kind string
	// Options 是 ask 提问的预设答案（可空）——前端渲染成可直接点选的选项按钮。
	Options []string
}

// BusyEvent：忙闲翻转（一轮开始/结束）。
// DispatchID 非空 = 子会话的忙闲（2026-10-10 起上抛：前端按归属投进子会话
// 自己的 state——子会话页的「生成中」行与停止钮靠它出现；主时间线侧按
// dispatchId 过滤，主会话的忙闲不被子会话翻动）。
type BusyEvent struct {
	Busy bool
	// DispatchID 非空 = 这是子会话的忙闲翻转（归属键 = dispatch 卡 id，
	// 与 DeltaEvent/ToolCallEvent 同一套）。
	DispatchID string
}

// TurnDoneEvent：一轮生成的最终消息（含 usage/finish）。
// DispatchID 非空 = 子 Agent 轮完成（主轮的 busy 不翻转）。
// Context 是本轮请求后的上下文占用测量（主轮才有——子轮的占用不进主指示器）。
type TurnDoneEvent struct {
	Message      llm.Message
	UsageTokens  int
	FinishReason string
	DispatchID   string
	Context      ContextUsage
}

// TurnErrorEvent：一轮以错误收尾（Aborted = 用户取消，已生成部分在 Partial）。
// Force = **超窗强制压缩仍失败**的告警（maybeCompact 的降级序列全失败时发，
// compaction.go）：不是一轮生成失败，而是「上下文已超窗且压不动」的运维提示——
// 借 chat.error 通道送达前端（错误条渲染），wire 兼容（老客户端当普通错误显示）。
type TurnErrorEvent struct {
	Message string
	Aborted bool
	Partial *llm.Message
	Force   bool
}

// TodoUpdatedEvent：任务清单更新（宿主渲染 TodoList 卡片）。
// DispatchID 非空 = 子会话的清单更新（盖了 dispatch_id 归属上抛——主时间线
// 据此更新派发卡徽标，子会话页由既有双投吃到）。空 = 主会话自己的清单。
type TodoUpdatedEvent struct {
	Items      []tools.TodoItem
	DispatchID string `json:",omitempty"`
}

// SessionStartedEvent：会话行懒建完成（首条消息落库时）——宿主据此刷新
// 会话列表（「发消息 → 新对话出现在侧栏」的信号）。
type SessionStartedEvent struct {
	ID string
}

// FileChange 是一个文件的改动摘要（产物视图——验收「这轮改了什么」）。
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Diff    string `json:"diff"`
}

// FilesChangedEvent：一轮里文件改动的汇总（轮结束时发一次；宿主渲染
// 产物卡——Codex 的验收视图。纯读/纯聊的轮次不发）。
type FilesChangedEvent struct {
	Files []FileChange
}

// DispatchStartEvent：主 Agent 把任务派给子 Agent（M3——子上下文隔离
// 的开端）。宿主渲染 dispatch 卡（子执行的事件按 DispatchID 归属进卡）。
// SessionID = 子会话 id（2026-09-22 起子 Agent 是独立会话：可续跑、可回放）。
type DispatchStartEvent struct {
	DispatchID string
	SessionID  string
	AgentID    string
	AgentName  string
	AgentColor string
	Task       string
	// Todos 非空 = 主 Agent 预拆的清单初稿（卡上第一秒就显示「这次派发要做什么」）。
	Todos []tools.TodoItem
	// ProjectName 非空 = run_task（助手 → 项目）派发的目标项目名——派发卡显示
	// 「coder · lxcode」消解「助手自己派了代码 Agent」的误读。agent_dispatch
	// 的常规委派不带（子会话 workspace 继承父，没有项目归属——键缺席 = 无）。
	ProjectName string
}

// DispatchEndEvent：子 Agent 执行收尾（Result = 最终回复——主 Agent 的
// 验收输入；IsError = 子执行以错误收尾）。SessionID = 子会话 id（续跑用）。
type DispatchEndEvent struct {
	DispatchID  string
	SessionID   string
	Result      string
	IsError     bool
	UsageTokens int
	// FinalTodos 是派发结束时子会话清单的**定格值**（todo 契约批③）：卡上
	// 徽标定格为它——派发结束即归档，未完成项如实显示。nil = 子会话没建过清单。
	FinalTodos []tools.TodoItem
}

// CompactedEvent：一次压缩事务收尾（历史的前缀已被摘要检查点替换）。
// 宿主广播给客户端（前端插一条「已压缩历史」标记），Manual = 用户主动触发。
// DispatchID 非空 = **子会话自己的压缩**（归属进 dispatch 卡，不进主时间线）。
// Reason 是压缩路径的人话说明（"自动压缩（摘要）" / "自动压缩（只裁剪）"）——
// 透传到 chat.compacted 的 reason 键，随事件落前端标记块。
//
// Failed = **自动压缩失败**的通告（maybeCompact 的非 forced 失败分支，2026-12
// 修复批三 B）：此前失败只进日志，用户唯一间接信号是占用指示器偏高——现在
// 借同一条 compacted 通道带失败标记，前端渲染一次性提示（「上下文占用未释放」），
// 不弹窗不阻断。无收益（ErrNothingToCompact）不算失败——那是正常边界不是故障。
// 历史未改动（fail-closed），所以前端不画检查点卡、不刷新占用，只提示。
type CompactedEvent struct {
	Result     CompactResult
	Manual     bool
	DispatchID string
	Reason     string
	// Failed = 压缩失败通告（Reason = 失败原因）；正常收尾恒 false（零值）。
	Failed bool
}

// CompactingEvent：压缩开始/结束信号（compacting true/false）——宿主广播给
// 客户端（chat.compacting），前端把该会话的提交入队并显示反馈。单一发出点在
// runCompaction / runPruneOnly 入口 + defer：覆盖自动与手动、成功与失败、panic
// 全部出口。自动压缩发生在轮间（busy=true 中）天然被阻塞，但事件照发——多客户端
// 一致性（观察端也要知道"正在压缩"）。DispatchID 非空 = 子会话自己的压缩。
type CompactingEvent struct {
	Compacting bool
	DispatchID string
}

// RewoundEvent：一次撤回收尾（叶已移到 anchor 的父节点；**一行都没删**）。
// 宿主广播给客户端（前端据此截断时间线、刷新上下文指示器）——与 CompactedEvent
// 同款：这是一次**改变历史形状**的事务收尾，客户端必须收到通知而不是自己猜。
//
// 兼容性：载荷形状与语义对老客户端完全不变（它按 planRewind 截断，得到的恰好
// 是新路径）。新客户端另收 LeafChangedEvent（带新叶与 prev 叶）。
type RewoundEvent struct {
	Seq     int64
	Removed int
	// LeafSeq 是移动后的叶（0 = 空路径）。
	LeafSeq int64
	// Context 是**重算后**的上下文占用：叶移动后旧数字一定是错的，客户端拿它
	// 直接刷新指示器而不必等下一轮。零值 = 未知（纯内存模式 / 本会话还没跑过
	// 主轮），wire 上整键缺席——客户端显示中性态而不是编一个数
	//（与 chat.done / ChatHistoryResult 的 context 同一套语义）。
	Context ContextUsage
}

// LeafChangedEvent：叶指针变了（rewind 与 setLeaf 都发）。
//
// 为什么单独一个事件（而不是只靠 chat.rewound）：setLeaf 是**无删除**的指针移动，
// 老客户端收到 chat.rewound 会截断时间线——而切到另一条分支时那个截断是错的。
// 所以 setLeaf 只发本事件（老客户端忽略未知事件，是既有行为）；rewind 两个都发
// （chat.rewound 保住老客户端的截断路径）。
type LeafChangedEvent struct {
	LeafSeq     int64
	PrevLeafSeq int64
	Removed     int
	// Context 同上：重算后的占用（零值 = 未知）。
	Context ContextUsage
}

// ClearedEvent：会话内上下文已清空并开启新对话段（/clear）。
type ClearedEvent struct {
	BreakSeq int64
	Handoff  string
	Context  ContextUsage
}

// GoalUpdatedEvent：/goal 目标状态变更（开启/规划/里程碑更新/换段/暂停/完成/清空）。
type GoalUpdatedEvent struct {
	Goal *sessiondata.SessionGoal
}

func (UserMsgEvent) isEvent()        {}
func (DeltaEvent) isEvent()          {}
func (ToolCallEvent) isEvent()       {}
func (ToolResultEvent) isEvent()     {}
func (ConfirmRequestEvent) isEvent() {}
func (BusyEvent) isEvent()           {}
func (TurnDoneEvent) isEvent()       {}
func (TurnErrorEvent) isEvent()      {}
func (TodoUpdatedEvent) isEvent()    {}
func (FilesChangedEvent) isEvent()   {}
func (SessionStartedEvent) isEvent() {}
func (DispatchStartEvent) isEvent()  {}
func (DispatchEndEvent) isEvent()    {}
func (CompactedEvent) isEvent()      {}
func (CompactingEvent) isEvent()     {}
func (RewoundEvent) isEvent()        {}
func (LeafChangedEvent) isEvent()    {}
func (ClearedEvent) isEvent()        {}
func (GoalUpdatedEvent) isEvent()    {}

// Snapshot 是宿主初始化/重连时的会话同步载荷（History 的返回值）。
type Snapshot struct {
	Messages []llm.Message
	Busy     bool
	// BusySince 是当前轮的开轮时刻（零值 = 空闲/未知——wire 上 busy=false 或
	// 老内核缺席）。观察端据此做假忙超时判定（「挂了很久的可疑忙」）。
	BusySince time.Time
	Pending   *ConfirmRequest
	SessionID string
	Todos     []tools.TodoItem
	// Context 是最近一次主轮请求的上下文占用（零值 = 未知——刚切会话或
	// 后端刚重启，客户端应显示中性态）。
	Context ContextUsage
	// Checkpoints 是压缩检查点在 Messages 里的下标（前端把这些消息渲染成
	// 「已压缩历史」块，而不是用户气泡——检查点内容是普通 user 消息，
	// 没有类型字段可依赖，所以按内容标记识别）。
	Checkpoints []int
}
