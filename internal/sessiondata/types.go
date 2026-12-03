// Package sessiondata 定义会话与存储共享的业务数据，不依赖数据库或传输层。
package sessiondata

import "strings"

// SessionMeta 是会话列表摘要。ParentID/AgentID 非空 = 子会话（派发给子 Agent 开的
// 独立会话）：自己的消息历史与压缩检查点，挂在父会话下；不进侧栏列表，但可被
// 续跑（附着同一个 id 继续）与按父查询。
type SessionMeta struct {
	ID        string
	Title     string
	UpdatedAt string
	Messages  int
	Archived  bool
	Workspace string
	ParentID  string // 父会话 id（空 = 顶层会话）
	AgentID   string // 该会话运行的 Agent（子会话续跑时按同一套四层组合组装）
	// OwnerID/OwnerSeq 是子会话的**快照归属**（回滚发起方 + 它上一次被派发时属于
	// 父会话哪一轮）。顶层会话为空/0（它就是自己的 owner）。回滚对账要用。
	OwnerID  string
	OwnerSeq int64
}

// TodoItem 是任务清单的一项（todo 契约的共享形状）：agent 持有内存态、tools 做
// 校验、store 落库、protocol 转 wire——四处用同一份定义。
//
// 为什么定义在 sessiondata 而不是 tools：清单要**落库**（重启后打开会话，计划条还在，
// 模型在下一轮还能感知残留），分层规则禁止 store import tools（AGENTS.md §4）——
// sessiondata 正是"两侧共享的业务数据"的归处（ContextUsage 同一条理由）。
// tools 侧保持同名类型别名，既有调用面零改动。
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"` // pending | active | done
}

// TodoItemState 的合法值集合（与 tools/todo.go 的校验共用同一份事实源）。
var TodoItemStates = map[string]bool{"pending": true, "active": true, "done": true}

// CountTodoStatus 统计三态计数（回显/徽标/TodoDock 共用的口径）。
func CountTodoStatus(items []TodoItem) (done, active, pending int) {
	for _, it := range items {
		switch it.Status {
		case "done":
			done++
		case "active":
			active++
		default:
			pending++
		}
	}
	return done, active, pending
}

// ContextUsage 是一次上下文测量的**共享形状**：agent 测量、store 落库、server 转 wire
// 三处用同一份定义（agent 侧是类型别名，见 internal/agent/context_usage.go）。
//
// 为什么定义在 sessiondata 而不是 agent：占用要**落库**才能在后端重启后仍然显示
// （用户实测：重启前跑过的会话，打开时指示器是空的），而分层规则禁止 store import agent
// （AGENTS.md §4）。sessiondata 正是这种"两侧共享的业务数据"的归处（SessionMeta 同理）。
//
// Used/Window 是压力判定与 UI 环形的依据（Used 优先取 provider 回报的真实 prompt 总量），
// 五个分类是估算拆分（已按 Used 归一，所以分类之和恒等于 Used）。
type ContextUsage struct {
	Used        int `json:"used"`                   // 已用 token（真实用量优先）
	Window      int `json:"window,omitempty"`       // 模型上下文窗口（0 = 未知）
	System      int `json:"system,omitempty"`       // 系统提示词
	Tools       int `json:"tools,omitempty"`        // 工具声明（wire 上的 JSON Schema）
	ToolResults int `json:"tool_results,omitempty"` // 工具结果
	Messages    int `json:"messages,omitempty"`     // 用户/助手正文与工具调用声明
	Reasoning   int `json:"reasoning,omitempty"`    // 思考链
	// Estimated 为真 = 这个数字是**估算**（按固定密度折算），不是 provider 回报的真实用量。
	// 两种来源都会标：① 本轮端点没回报 usage；② 库里没有真实测量，按已加载的历史回落估算
	//（老会话/重启前的会话）。UI 必须把它和真实用量区分开——用户看不到区别就会拿它做预算判断。
	Estimated bool `json:"estimated,omitempty"`
	// SampledTokens 是**采样基线**：那次测量发生时，历史部分（不含 system 与工具声明）
	// 的估算 token 数。有了它才能算出「测量之后历史又长了多少」并把增量折进展示值
	//（DSH 的 projectedTokens = pressureTokens + surfaceTokens − sampledSurfaceTokens）。
	//
	// 为什么是"历史部分"而不是总量：system 与工具声明每轮现组装、且**测量时未必在手里**
	//（展示路径拿不到 prompt/tools），两边都只算历史才能相减——system 那部分在差值里抵消。
	//
	// 0 = 未知（老库里的测量没有这个字段/纯估算的回落值）→ **不投影**：没有基线就算不出
	// 增量，编一个"大概长了一点"是编数字。
	SampledTokens int `json:"sampled_tokens,omitempty"`
}

// SessionStats 是**整段会话**的统计（对齐 DSH 的 sessionStats + tokenUsage 两个投影）。
//
// 为什么要有它（DSH 的原始理由，逐字适用）：这是"这条会话一共花了多少"的答案，
// 而它必须**不随历史被改写而变**——压缩把一段历史换成摘要、翻页只加载一段窗口，
// 都不该让「跑了多少步、花了多少 token」跟着变。所以折叠的输入是**整段日志**
// （store 里的全部消息行，含被压缩检查点影子掉的那些），而不是当前可见的历史。
// 撤回是唯一的例外：它真的把行删了，统计跟着变小才是对的。
//
// 零值 = 未知/空会话（还没有任何一步）——wire 上整键缺席，前端不渲染统计胶囊
// （DSH 同款：steps == 0 且没有 token 时不渲染，**不显示一排 0**）。
type SessionStats struct {
	// 轮数与步数：turns = 用户发起的轮数（一条用户消息开一轮，与右栏「轮次」面板
	// 同一口径），steps = 模型调用次数（每条 assistant 消息 = 一次调用）。
	Turns int `json:"turns"`
	Steps int `json:"steps"`
	// 墙钟时间（毫秒）：llmMs = 各步「请求发出 → 收尾」之和；toolMs = 工具执行之和
	//（tool 消息的 DurationMs；未执行的调用——拒绝/取消——不计，那是"未知"不是"0ms"）。
	LLMMs  int64 `json:"llm_ms"`
	ToolMs int64 `json:"tool_ms"`
	// 首字延迟：TTFTMs/TTFTSteps = 有首字可测的步数之和与计数（均值 = 两者相除）。
	// 工具轮与非流式回放没有"首字"这个时刻（见 llm.Message.FirstTokenMs）——不计入。
	TTFTMs    int64 `json:"ttft_ms"`
	TTFTSteps int   `json:"ttft_steps"`
	// 解码窗口与输出：DecodeMs = 首字 → 收尾的纯生成耗时之和，DecodeTokens = 同期
	// 的输出 token 之和。生成速度 = DecodeTokens / DecodeMs（扣掉 prefill 才是"吐字速度"，
	// 口径与 internal/agent/timing.go 的单轮 tok/s 一致）。
	DecodeMs     int64 `json:"decode_ms"`
	DecodeTokens int   `json:"decode_tokens"`
	// 计费侧四桶（provider 回报；未回报 = 0）：未缓存输入 / 缓存读 / 缓存写 / 输出。
	// 合计 = 这条会话一共过了多少 token（每一步的 prompt 都算一次，与 DSH 的
	// tokenUsage 投影同口径：它是"累计消耗"，不是"当前占用"）。
	InputTokens      int `json:"input_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	OutputTokens     int `json:"output_tokens"`
	// LegacyTokens 是**早期记录**的 token 之和：单独记账，**不混进上面四桶**。
	//
	// 为什么要有它：本功能上线（2026-09-30）之前，适配器把 provider 的 `total_tokens`
	//（输入+输出）写进了 `messages.usage_tokens` 那一列，而那时**没有**输入侧那三列。
	// 那些行今天的口径是「总量已知、拆分未知」——把它当输出累加会把生成速度报得离谱
	//（实测一条会话显示 687.8 tok/s，真值约 40），当输入累加又缺了输出。所以它们单独
	// 累加在这里，只作如实说明（UI 明细里写明"早期记录的口径是输入+输出"），
	// **不参与任何比值与速度**。
	//
	// 怎么认出来的（写侧启发式）：输入侧三列全 0 而 usage_tokens > 0。新代码写的行不会
	// 这样——provider 不回报 prompt 时 `PromptTokens` 为 0，但**输出**仍然写的是
	// completion_tokens（不会是总量）。代价如实说明：真有端点只报 completion_tokens、不报
	// prompt_tokens 时，它的行会被当成早期记录——少显示，不编数。
	LegacyTokens int `json:"legacy_tokens,omitempty"`
}

// Empty 判断统计是否还是零值（没有任何一步）——调用方据此决定 wire 上整键缺席。
func (s SessionStats) Empty() bool { return s == SessionStats{} }

// TreeRow 是会话树骨架的一行（轻量投影：不含正文全文，只取前 120 字符做摘要）。
//
// 为什么定义在 sessiondata：树骨架要**跨层**（store 读、agent 组装、server 转 wire），
// 而分层规则禁止 agent import store（AGENTS.md §4）。sessiondata 是两侧共享业务数据
// 的归处（SessionMeta / ContextUsage 同一条理由）。
//
// 设计约束（docs/session-tree.md §A.6）：树面板**不能**走 readRows——那是全列读
// （含 KB 级正文），大会话 53k 行实测 ~195ms。骨架只取 seq/parent/role/标记 + 摘要前缀。
type TreeRow struct {
	Seq          int
	ParentSeq    int
	Role         string
	Checkpoint   bool
	Notice       bool
	SegmentBreak bool
	// ShadowedSeqs 是检查点行影子掉的 seq 集合（仅 checkpoint=true 时有值）。
	ShadowedSeqs []int
	// Dispatches 是该 assistant 行发起的子 Agent 派发名列表（agent_dispatch / run_task）。
	Dispatches []string
	// ContentLen 是正文的字符数（摘要为空时前端据此显示「(N 字)」）。
	ContentLen int
	// Summary 是正文前 120 个字符（单行化：换行折成空格，压掉多余空白）。
	Summary string
}

// SegmentInfo 是会话内上下文段（/clear 分隔）的摘要元数据。
// 历史段默认折叠显示，点开时通过 chat.segment 按 [StartSeq, EndSeq] 懒加载。
type SegmentInfo struct {
	Index    int    `json:"index"`
	StartSeq int64  `json:"start_seq"`
	EndSeq   int64  `json:"end_seq"`
	BreakSeq int64  `json:"break_seq,omitempty"`
	Title    string `json:"title,omitempty"`
	Handoff  string `json:"handoff,omitempty"`
	Turns    int    `json:"turns"`
	Active   bool   `json:"active,omitempty"`
}

// FileSnapshot 是一行文件快照元数据（回滚 plan 的输入）。
//
// 归属（docs/session-tree.md §C.2.1）：OwnerSessionID = 回滚发起方（顶层会话 id），
// OwnerSeq = 父会话空间的 seq。子会话的写按它归属到父会话的某一轮——回滚只需
// WHERE owner_session_id = ? AND owner_seq >= ? 一次索引查询。
type FileSnapshot struct {
	ID        int64
	SessionID string // 真正执行这次写的会话（父会话自己，或某个子会话）
	Seq       int64  // 锚点：携带 tool_call 的 assistant 行（**那个会话自己的** seq）
	// OwnerSessionID / OwnerSeq 是回滚切段的唯一依据（父会话空间的 seq）。
	OwnerSessionID string
	OwnerSeq       int64
	ToolCallID     string
	Path           string // 工作区相对路径（'/' 分隔，根 = 会话 workDir）
	BeforeHash     string // '' = 写之前文件不存在（新建）→ 回滚 = 删掉
	AfterHash      string // '' = 写之后文件不存在（删除类写）
	Size           int64
	Skipped        bool
	SkipReason     string
	CreatedAt      string
}

// SnapshotIntent 是崩溃自愈的意图日志（§C.5）：文件还原完成但 leaf 还没移时
// 进程被杀，下次启动据此补做（文件已经对了，只差移 leaf）。
type SnapshotIntent struct {
	SessionID string `json:"session_id"`
	// CutSeq 是切段锚点（不是新叶）：自愈时按 CutKind 重算目标叶。
	CutSeq int64 `json:"cut_seq"`
	// CutKind = "rewind" | "setLeaf"——决定目标叶是 parent(anchor) 还是 anchor
	// （两个入口的落点差一格，自愈必须用同一个口径重算）。
	CutKind string `json:"cut_kind"`
	// Written 是已写的文件（相对路径，诊断用）。
	Written   []string `json:"written"`
	CreatedAt string   `json:"created_at"`
}

// ProjectMeta 是注册项目的身份与根目录。
type ProjectMeta struct {
	ID   string
	Name string
	Path string
}

// ProjectStats 是一条项目的全景统计（侧栏之外的第二个消费方：助手的
// project_list 工具与系统提示词注入共用它——两处必须同一份口径，否则
// 「提示词里的会话数」与「工具查回来的」对不上）。
type ProjectStats struct {
	ProjectMeta
	// Sessions 是归属该项目的**顶层**会话数（排除子会话——它们是派发的
	// 产物，用户对「项目里有多少会话」的认知口径是侧栏那一列；同时排除
	// 助手域会话——助手的 workspace 为空，这里按防御性口径一并挡掉，
	// 语义 = 「这个项目里有多少正经会话」）。
	Sessions int
	// Running 是归属该项目、**此刻在生成**的顶层会话数。store 不填它
	//（busy 是 server 层事实，store 只见库不见运行时）——server 装配侧
	// 把 busySessions() 按项目 id 合流进来；未装配恒 0 = 「无运行中维度」
	//（注入段/工具渲染按 0 省略）。会话可能在派发中先于会话行绑定 workspace
	//（Create → SendSessionWorkspace 有窗口），合流按 id 查库拿当下归属，
	// 查不动的 id 不硬猜（不计入任何项目，不编数）。
	Running int
	// UpdatedAt 是该项目最近一次会话活动（顶层非助手会话的 MAX(updated_at)，
	// 已格式化「2006-01-02 15:04」）；无会话时为空串——调用方展示「无活动」，
	// 不要编一个时间。
	UpdatedAt string
}

// SearchQuery 是历史检索的查询参数。
type SearchQuery struct {
	Pattern string // 正则（RE2）
	Max     int    // 最多返回条数
	Role    string // 只搜某个角色（user/assistant/tool）；空 = 全部
	Context int    // 每条命中前后各带 N 条相邻消息；0 = 只给命中本身
	// Session 限定单会话（精确 session_id）；空 = 全部未归档会话。
	// 全库扫描是 O(全部消息)，知道目标会话时指定它能把扫描成本砍到该会话。
	// （父会话查时含其子会话的归属展开是后续项，先做精确过滤。）
	Session string
	// Days 限定只搜最近 N 天（按 sessions.updated_at）；0 = 不限。
	Days int
	// DeadlineMS 是扫描时限（毫秒）；0 = 默认（2500ms）。超时后停止扫描，
	// 已命中的正常返回，TimedOut 标记告知调用方「扫描未完整」。
	DeadlineMS int
	// Workspace 限定只搜归属某项目的会话（按 sessions.workspace）；空 = 不限
	// （全库语义，与 Session/Days 空值一致）。项目会话的子会话在 CreateChild
	// 时从父行拷贝了同一个值，所以按 workspace 过滤**天然涵盖其子会话**——
	// 不需要按 parent_id 展开。未分组会话（workspace=''）不匹配任何非空过滤值。
	Workspace string
}

// SearchHit 是历史消息检索结果。
//
// SessionTitle/UpdatedAt 是**给模型的定位信息**：只有会话 id 的话，模型
// 无法回答「这是哪个会话里的事」——标题才是人（与模型）认得的东西。
type SearchHit struct {
	SessionID    string
	SessionTitle string
	UpdatedAt    string
	Index        int
	Seq          int64 `json:"Seq,omitempty"`
	Role         string
	Content      string
	// Context 是命中前后各 N 条消息（含命中自身，按时间顺序）。
	// 为什么要它：命中那一行常常只说明「问过什么」，「怎么修的」在它后面
	// 几条——只给一行的话模型还得再搜一次才能拼出前因后果。
	Context []SearchLine
}

// SearchLine 是命中上下文里的一条相邻消息。
type SearchLine struct {
	Index   int
	Seq     int64 `json:"Seq,omitempty"`
	Role    string
	Content string
}

// ---- 可组装 Agent 域（M1 注册表与目录——类型对齐前端 agent-types.ts，
// 后端为事实源；M2 上下文组装与 M3 dispatch 消费这些结构） ----

// 会话域标记（助手模式 P0）：主空间 = 用户侧栏里的普通会话；助手空间 =
// 通用助理会话（server 并列 runtime，不进 List()/Latest()）。空 = main
//（存量行与零值默认都是主空间）。
const (
	SpaceMain      = "main"
	SpaceAssistant = "assistant"
)

// AgentDef 是组装出的 Agent 名单条目（两类制：主 = 唯一调度者不可被
// 委派，子 = 纯执行者不可委派——委派深度恒 1）。
type AgentDef struct {
	ID        string
	Name      string
	Desc      string
	Color     string   // 标识色（名单卡与选择器圆点）
	Model     string   // 绑定模型（注册表 id；空 = 未绑定回落 default 角色）
	Tools     []string // 工具白名单（目录 id；主 Agent 恒只含 agent_dispatch——M3 落地，M1 仅存）
	Workflow  string   // 流程模块 id（单选；空 = 无）
	Skills    []string // 技能模块 id（多选注入）
	Delegates []string // 主 Agent 的默认委派名单（子 Agent 恒空）
	Approval  string   // 权限默认档（auto/confirm/strict；会话级请求可覆盖）
	Enabled   bool
	IsMain    bool   // 主 Agent 唯一（删除被拒）
	Prompt    string // 自定义上下文段（四层组合的第三层）
	Protocol  string // 定制协议（空 = 内置默认——第一层）
	Custom    bool   // 用户自建（可删）；主 Agent 是结构成员（custom=0）
	Space     string // 会话域（main/assistant；空 = main）——协议推导与能力隔离按它分派
}

// ModuleSpec 是上下文模块目录条目（模板/技能——纯 markdown 内容，
// 模板单选注入、技能多选注入；不授予工具权限）。
type ModuleSpec struct {
	ID     string
	Desc   string
	Kind   string // process（模板） | skill（技能）
	Body   string // markdown 正文（实际注入 Agent 上下文的内容）
	Custom bool   // 用户自建可删；内置种子只读
}

// ToolParam 是自定义工具的参数描述（模型提示词与详情层展示用）。
type ToolParam struct {
	Name     string
	Type     string
	Required bool
	Desc     string
}

// ToolSpec 是工具目录条目（内置与第三方统一形状；M1 只存元数据，
// 自定义工具的执行面在 M4 落地）。
type ToolSpec struct {
	ID     string
	Desc   string
	Risk   string // low | high
	Source string // builtin | binary | mcp
	// Mutates 声明「执行会不会变更外部世界」（strict 只读档的拒绝依据）。
	// nil = 未声明，按 true 处理（起进程即变更外部世界的保守默认——存量
	// 条目零迁移就保持现状）；只有确证只读的工具（如 rg）才声明 false。
	// 为什么放 ToolSpec 而不是只在 Def 上：声明属于**目录数据**（用户在
	// 拓展页可改），随条目落库，注册表装配（CustomDef）时读它。
	Mutates     *bool
	Params      []ToolParam
	Doc         string
	Server      string // source=mcp 时的来源服务器 id
	Command     string // binary：运行命令（{param} 占位模板）
	Example     string // 命令示例
	PackageFile string // 程序包文件名（声明）
	Custom      bool   // 用户自建可删；内置种子只读
}

// McServerSpec 是 MCP 服务器（接入单元）：stdio = command+args+env
// 进程直起 / sse = url 端点（建模对齐 mcpServers 事实标准）。停用 =
// 能力挂起（工具保留目录条目）。
type McServerSpec struct {
	ID        string
	Desc      string
	Transport string // stdio | sse
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
	Enabled   bool
	Custom    bool
}

// AgentContext 是一次对话的 Agent 装配载荷（M2 上下文组装的输入）：
// 四层组合所需的全部数据由消费方（server 从 store）解析好传入——
// agent 内核不 import store（分层规则）。
type AgentContext struct {
	Def      AgentDef     // 名单条目（含模型绑定/工具白名单/审批默认/提示词）
	Workflow *ModuleSpec  // 流程模块（单选；nil = 无）
	Skills   []ModuleSpec // 技能模块（多选注入）
	// Delegates 是有效委派名单（主 Agent 的动态注入层：会话覆盖 ?? 默认
	// ∩ 启用——取严逻辑在服务端解析，内核只拿结果）。
	Delegates []AgentDef
}

// ClipTitle 把任意文本截成「会话标题形态」：取首行、40 个字符封顶（rune 安全），
// 尾部加省略号。**会话默认标题的唯一实现**：store 落库首条 user 消息时用它写
// 标题，agent 的 AI 自动命名用它判定「标题还是默认值」（两侧各写一份必然漂移，
// 所以收口在这里——B1）。
func ClipTitle(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	r := []rune(s)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}
