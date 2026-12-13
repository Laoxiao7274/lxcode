// Package tools 实现 agent 的工具体系：注册表 + 内置工具（read_file /
// search / web_search / session_search / todo）+ 风险分级执行。
// 风险分级是硬约束（AGENTS.md §4）：低危自动执行；高危须经调用方的
// 人工确认门（CLI 的 y/n）。执行层硬校验：参数必须是合法 JSON（坏 JSON 先走
// 一次保守修复——本地/小模型坏参数是高频失败形态）、bash 有超时与输出上限、
// read 有大小上限——不依赖 LLM 自觉。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/moyunteng/lxcode/internal/codeintel"
	"github.com/moyunteng/lxcode/internal/jobs"
	"github.com/moyunteng/lxcode/internal/jsonrepair"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// RiskLevel 工具风险等级。
type RiskLevel int

const (
	RiskLow  RiskLevel = iota // 低危：自动执行
	RiskHigh                  // 高危：须人工确认
)

// Def 是工具的完整定义：wire 声明 + 风险 + 执行器。
type Def struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema（透传给模型）
	Risk        RiskLevel
	// Mutates 标记工具是否变更外部世界（文件/命令执行）。与 Risk 正交：
	// edit 是低危（old_string 唯一匹配约束 + 原子写兜底）但变更文件——
	// strict 只读模式按本字段拒绝，而不是按 Risk（否则 edit 会漏网）。
	Mutates bool
	// Confirm 返回需人工确认的提示文本；空串 = 本组参数无需确认。
	// 高危工具不一定每次都确认（如 write_file 只在覆盖已有文件时）。
	// ctx 携带会话工作目录——确认门必须与执行层解析同一个文件
	//（相对路径在两边各自解析会 stat 错目录，把覆盖误判成新文件）。
	Confirm func(ctx context.Context, args json.RawMessage) string
	// ConfirmForced 返回**无视权限档也必须人工确认**的提示；空串 = 本组参数
	// 不触发强制确认。auto 档（完全访问）会跳过常规 Confirm 门，但个别参数
	// 组合（如 bash 命中 HighRiskBashCommand 的高危命令模式）仍要弹门——
	// 这是 auto 档唯一的例外口，由 agent 的工具循环在 auto 档下单独询问。
	// 不设置 = 该工具没有强制确认面（bash_readonly 等只读面）。
	ConfirmForced func(ctx context.Context, args json.RawMessage) string
	// Exec 执行工具，返回给模型的结果文本。错误不 panic——
	// 由 Execute 转成自解释文本回填模型（三层错误的 L1，模型可自行纠正）。
	Exec func(ctx context.Context, args json.RawMessage) (string, error)
}

// Registry 是工具注册表。
//
// 两段式：内置段（New 时注册，进程生命周期内不变）与动态段（目录里的
// 自定义工具——M4 起由 SetDynamic 按工具目录整体替换）。mu 保护两段：
// 目录变更可能发生在生成中的工具循环里（另一个客户端正在改目录），
// 而执行工具时不持锁（自定义工具可能跑几十秒）。
type Registry struct {
	mu      sync.RWMutex
	defs    map[string]*Def
	order   []string        // 内置注册顺序，工具列表输出稳定
	dyn     []string        // 动态段顺序（SetDynamic 维护）
	builtin map[string]bool // 内置名集合（动态段不可覆盖它们）

	// sessionSearch 是注入的会话搜索实现（agent 挂载会话存储时接线）。
	// 工具本身无状态——JSONL 格式归 agent 所有，这里只持有函数避免重复定义格式。
	searchMu        sync.Mutex
	sessionSearch   SessionSearchFn
	sessionActivity SessionActivityFn
	// webSearch 是注入的网页搜索实现（server 装配搜索渠道时接线）。
	// 与 sessionSearch 共用一把锁：两者都是「装配期写一次、运行期只读」的
	// 注入点，各配一把锁只是多一处可能忘记加锁的地方。
	webSearch WebSearchFn
	// projectList 是注入的项目全景查询实现（server 装配时接线，同上一条
	// 的「装配期写一次、运行期只读」——与 searchMu 共锁同理由）。
	projectList ProjectListFn
	// projectCreate 是注入的项目创建实现（project_create 工具——server 装配时
	// 接线；与 projectList 同一批注入点、同一把锁）。
	projectCreate ProjectCreateFn
	// schedule 是注入的定时任务实现（schedule 工具——server 装配时接线；
	// nil = 未装配）。与 projectCreate 同一批注入点、同一把锁。
	schedule    ScheduleFn
	lspMgr      *codeintel.LSPManager
	memoryStore MemoryStore

	// jobsMgr 是注入的后台任务管理器（server 装配时接线；nil = 未装配）。
	jobsMu  sync.Mutex
	jobsMgr *jobs.Manager

	// mergeStart 是注入的「起一个合并进程」实现（server 装配时接线；nil = 未装配）。
	// 与 sessionSearch / webSearch 共用 searchMu：三者都是「装配期写一次、运行期只读」
	// 的注入点，各配一把锁只是多一处可能忘记加锁的地方。
	mergeStart MergeStartFn
	// workspace 是注入的工作区三工具（status/sync/rollback）的 server 侧实现
	//（server 装配时接线；零值 = 未装配，工具回「未装配」自解释错误）。
	// 与 mergeStart 共用 searchMu（同一批装配期注入点）。
	workspace WorkspaceOps
	// agentCatalog 是注入的 Agent 配置读写实现（agent_read / agent_write 的
	// store 侧实现——server 装配时接线；零值 = 未装配）。与 workspace 同一批
	// 装配期注入点。
	agentCatalog AgentCatalogOps
	// mcpManage 是注入的 MCP 管理实现（mcp_manage 工具的 store/server 侧
	// 实现——server 装配时接线；零值 = 未装配，工具回「未装配」自解释错误）。
	// 与 workspace / agentCatalog 同一批装配期注入点。
	mcpManage McpManageOps
	// assistantConfigFn 是注入的助手配置写入实现（update_assistant_config 工具
	// 的「读当前 → 部分更新 → 写盘 → 广播」口——server 装配时接线；nil = 未装配，
	// 工具回「未装配」自解释错误）。与 sessionSearch 共用 searchMu（同一批
	// 装配期注入点）。配置路径归 server 装配管，工具层不知道路径。
	assistantConfigFn AssistantConfigSaveFn
	// sshLookup 是注入的 SSH 主机别名解析（ssh_hosts 工具的 hosts.json 读取口
	// ——server 装配时接线；nil = 未装配，工具回「未配置」自解释错误）。
	// 配置路径归 server 装配管（与 models.json 同目录），工具层不知道路径。
	// sshMu 与 sshGuard：探活缓存是**机器事实**（进程级），不是会话状态
	//（与 jobCursors 的会话级键刻意相反）——两个会话先后查同一台设备，
	// 后者吃到前者的探测结果。
	sshMu      sync.Mutex
	sshLookup  sshHostLookup
	sshAliases SSHHostAliasesFunc
	sshGuard   *sshGuard
}

// SessionSearchFn 是会话搜索的实现约定：在全部会话（含当前）的消息内容里
// 按正则搜索，返回给模型的结果文本。
//
// 参数用 sessiondata.SearchQuery（而不是 pattern+max 两个标量）：查询参数会
// 随能力增长（已加 role/context），每加一个就改一次函数签名会让注入方
// （server 与 agent 两处）与所有测试桩一起返工。
type SessionSearchFn func(ctx context.Context, q sessiondata.SearchQuery) (string, error)

// SetSessionSearch 注入会话搜索实现（backend.AttachSessionStore 时调用）。
func (r *Registry) SetSessionSearch(fn SessionSearchFn) {
	r.searchMu.Lock()
	r.sessionSearch = fn
	r.searchMu.Unlock()
}

func (r *Registry) getSessionSearch() SessionSearchFn {
	r.searchMu.Lock()
	defer r.searchMu.Unlock()
	return r.sessionSearch
}

// SetLSPManager 注入进程级本地 LSP 管理器（code_intel 工具使用）。
func (r *Registry) SetLSPManager(m *codeintel.LSPManager) {
	r.searchMu.Lock()
	r.lspMgr = m
	r.searchMu.Unlock()
}

func (r *Registry) getLSPManager() *codeintel.LSPManager {
	r.searchMu.Lock()
	defer r.searchMu.Unlock()
	return r.lspMgr
}

// SetMemoryStore 注入跨会话长期记忆存储（memory 工具使用）。
func (r *Registry) SetMemoryStore(ms MemoryStore) {
	r.searchMu.Lock()
	r.memoryStore = ms
	r.searchMu.Unlock()
}

func (r *Registry) getMemoryStore() MemoryStore {
	r.searchMu.Lock()
	defer r.searchMu.Unlock()
	return r.memoryStore
}

// IsDynamic 报告工具名是否属于动态段（MCP / 自定义工具，非内置）。
func (r *Registry) IsDynamic(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, exists := r.defs[name]
	return exists && !r.builtin[name]
}

// DynamicDefs 返回全部动态工具定义（已按名称稳定排序，保护 KV 缓存前缀）。
func (r *Registry) DynamicDefs() []*Def {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Def, 0, len(r.dyn))
	for _, name := range r.dyn {
		if d := r.defs[name]; d != nil {
			out = append(out, d)
		}
	}
	return out
}

// New 创建注册表并注册内置工具。顺序即系统提示词里工具清单的顺序：
// 读取类在前（read/search/web_search/web_fetch/session_search/read_skill），变更类在后
// （edit/write/bash），todo 收尾；agent_dispatch 是主 Agent 的调度
// 通道（子 Agent 白名单不含它——两类制深度恒 1）。
func New() *Registry {
	r := &Registry{defs: map[string]*Def{}, builtin: map[string]bool{}, sshGuard: newSSHGuard()}
	r.register(readFileDef())
	r.register(searchDef())
	r.register(repoMapDef())
	r.register(codeIntelDef(r))
	r.register(toolSearchDef(r))
	r.register(webSearchDef(r))
	r.register(webFetchDef())
	// 统一的后台任务管理工具（list / status / kill）。
	r.register(jobDef(r))
	r.register(sessionSearchDef(r))
	r.register(sessionActivityDef(r))
	r.register(sessionFactDef(r))
	r.register(goalDef(r))
	r.register(memoryDef(r))
	r.register(taskBoardDef())
	r.register(agentMessageDef())
	// project_list（助手项目全景，2026-12）：读取类同族（一条 SELECT，只读）。
	// 排在 session_search 之后——都是「查状态数据」的读取面。
	r.register(projectListDef(r))
	// project_create（助手项目全景三件套之三，2026-12）：创建并注册项目——
	// 变更类，紧跟 project_list（同一能力族的查与建）。
	r.register(projectCreateDef(r))
	r.register(readSkillDef(r))
	// share_file（低危只读）：把工作目录里的产物文件共享到对话（前端附件卡）。
	// 与读取类同族——它不改任何工作区文件，只是复制登记 + 展示。
	r.register(shareFileDef())
	// read_image（低危只读）：读一张图给视觉模型看（llm.ImageRef 视觉通道）。
	// 紧挨 share_file——同族的「图片进出」两个口（进模型 vs 给用户）。
	r.register(readImageDef())
	r.register(editDef())
	r.register(writeFileDef())
	r.register(bashDef(r))
	// db_query（低危只读）：对指定 SQLite 文件的只读查询——mode=ro 结构性保证，
	// 读取类同族（调研 Agent 查库统计的专用口，替代 sqlite3 命令行拼装）。
	r.register(dbQueryDef())
	r.register(todoDef(r))
	// ask_user（确认门的「提问」形态）：模型向用户提问、等用户回答——冲突
	// 抉择、需要用户决策时用。与 todo 同为会话级交互工具，排在变更类之后。
	r.register(askUserDef())
	// update_assistant_config（助手自改配置）：助手 Agent 改自己的名字/性格
	//（写 assistant.json）。与 agent_read / agent_write 同为「管理面」工具
	//（管的是助手配置本身，不是工作区）——排在 ask_user 之后、dispatch 之前。
	// 只有助手 Agent 的白名单装配它（主/子 Agent 语境过滤掉）。
	r.register(assistantConfigDef(r))
	// agent_read / agent_write：Agent 配置的读与字段级写（lxagent 的手脚）。
	// 读取类在前、变更类在后，插在 ask_user 之后、dispatch 之前——它们是
	// 「管理面」工具（管的是 Agent 注册表本身，不是工作区）。
	r.register(agentReadDef(r))
	r.register(agentWriteDef(r))
	// mcp_manage（MCP 服务器的查询/安装/修改/删除，助手的 MCP 管理面）。
	// 与 agent_read / agent_write 同为「管理面」工具（管的是用户的 MCP 目录，
	// 不是工作区），单工具 RiskHigh + 确认门——排在这里同族位置。
	r.register(mcpManageDef(r))
	r.register(dispatchDef(r))
	// run_task（助手模式 P0 能力桥）：助手 Agent 把项目任务派进项目执行。
	// 与 agent_dispatch 同为调度类、同一套「注册表有它、白名单决定谁能看到」
	// 机制——主/子语境的白名单不含它，只有助手 Agent 的白名单装配。
	r.register(runTaskDef())
	// 合并进程入口（第二个 producer）：起一个后台合并任务，任务体是内置合并 Agent
	// 的独立子会话。与 agent_dispatch 同为调度类，排在最后。
	r.register(mergeRequestDef(r))
	// schedule（B2 定时/提醒）：到点唤醒会话的通告链消费它——调度类，
	// 排在 run_task/merge_request 同族位置。
	r.register(scheduleDef(r))
	// 工作区三件套（用户无感链路的收尾）：status 查询（低危只读）、sync 提交推送
	// 与 rollback 回滚（中危走确认门）、publish 产物发布（走确认门）。
	// 排在 merge_request 之后——同一族能力。
	r.register(workspaceStatusDef(r))
	r.register(workspaceSyncDef(r))
	r.register(workspaceRollbackDef(r))
	r.register(workspacePublishDef(r))
	// ssh_hosts（高危确认门）：按别名在已配置的 SSH 主机上执行命令。默认
	// 不加给任何 Agent——远程执行由用户在 Agent 编辑器显式勾选。
	r.register(sshHostsDef(r))
	return r
}

// register 注册内置工具（只在 New 里调用——单线程，无需持锁）。
func (r *Registry) register(d *Def) {
	r.defs[d.Name] = d
	r.order = append(r.order, d.Name)
	r.builtin[d.Name] = true
}

// SetDynamic 用工具目录里的自定义工具整体替换动态段（内置段不动）。
// 返回被跳过的名字（与内置同名——内置实现优先，目录条目只是元数据）。
//
// 整体替换而非增量注册：目录是事实源，删除/改名/停用都必须在注册表里
// 同步消失——增量注册会让删掉的自定义工具继续对模型可见。
func (r *Registry) SetDynamic(defs []*Def) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range r.dyn {
		delete(r.defs, name)
	}
	r.dyn = nil
	var skipped []string
	for _, d := range defs {
		if d == nil || strings.TrimSpace(d.Name) == "" {
			continue
		}
		if r.builtin[d.Name] {
			skipped = append(skipped, d.Name)
			continue
		}
		if _, dup := r.defs[d.Name]; dup {
			skipped = append(skipped, d.Name)
			continue
		}
		r.defs[d.Name] = d
		r.dyn = append(r.dyn, d.Name)
	}
	sort.Strings(r.dyn)
	return skipped
}

// namesLocked 返回两段的名字（内置在前）。调用方须持锁。
func (r *Registry) namesLocked() []string {
	out := make([]string, 0, len(r.order)+len(r.dyn))
	out = append(out, r.order...)
	out = append(out, r.dyn...)
	return out
}

// Order 返回注册顺序的工具名列表（内置段在前，动态段在后；backend 生成
// 系统提示词的工具清单用）。
func (r *Registry) Order() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.namesLocked()
}

// Get 按名取工具。
func (r *Registry) Get(name string) (*Def, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.defs[name]
	return d, ok
}

// LLMTools 返回 wire 声明（给 llm.WithTools）。
func (r *Registry) LLMTools() []llm.Tool {
	return r.LLMToolsForMode("")
}

// LLMToolsForMode 返回按 todo-first 档位调整过的 wire 声明（空 = strict，与
// LLMTools 逐字节一致——旧调用方零改动）。
//
// 只有 todo 的描述随档位变：off 档下不再有任何清单指令性/催促性措辞（工具仍注册、
// 仍可调用，只是不再替模型决定「必须建清单」）。档位是**会话级**状态，所以按调用
// 传入，不存注册表字段（注册表是进程级单例，父子会话会互相踩）。
func (r *Registry) LLMToolsForMode(todoMode string) []llm.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := r.namesLocked()
	out := make([]llm.Tool, 0, len(names))
	for _, name := range names {
		d := r.defs[name]
		desc := d.Description
		if name == "todo" {
			desc = todoDescriptionFor(todoMode)
		}
		out = append(out, llm.Tool{
			Name: d.Name, Description: desc, Parameters: d.Parameters,
		})
	}
	return out
}

// Confirm 返回需人工确认的提示；空串 = 无需确认。未知工具返回空串
// （Execute 会把未知工具报给模型）。
func (r *Registry) Confirm(ctx context.Context, call llm.ToolCall) string {
	d, ok := r.Get(call.Function.Name)
	if !ok || d.Confirm == nil {
		return ""
	}
	// 不持锁执行：确认回调会 stat 文件系统（可能与目录变更并发，无妨）
	return d.Confirm(ctx, []byte(call.Function.Arguments))
}

// ConfirmForced 返回无视权限档也必须确认的提示（auto 档的唯一例外口，
// 见 Def.ConfirmForced 注释）；空串 = 无需强制确认。未知工具返回空串。
func (r *Registry) ConfirmForced(ctx context.Context, call llm.ToolCall) string {
	d, ok := r.Get(call.Function.Name)
	if !ok || d.ConfirmForced == nil {
		return ""
	}
	// 不持锁执行：与 Confirm 同一纪律
	return d.ConfirmForced(ctx, []byte(call.Function.Arguments))
}

// IsMutating 报告工具是否变更外部世界（strict 只读模式的拒绝依据）。
// 未知工具返回 true（保守：不认识的变更面按危险处理）。
func (r *Registry) IsMutating(name string) bool {
	d, ok := r.Get(name)
	return !ok || d.Mutates
}

// Execute 校验并执行工具调用，返回给模型的结果文本。
func (r *Registry) Execute(ctx context.Context, call llm.ToolCall) string {
	d, ok := r.Get(call.Function.Name)
	if !ok {
		return fmt.Sprintf("错误: 未知工具 %q（可用: %v）", call.Function.Name, r.Order())
	}
	raw := call.Function.Arguments
	// 系统层硬校验 + 一次保守修复（internal/jsonrepair——agent 与 llm 适配器
	// 共用同一份实现）：本地小模型的 arguments 偶发不是合法 JSON（字符串里带
	// 裸换行、尾逗号、被截断）。直接拒绝会白白丢掉一整轮并诱发同样的错误重试，
	// 所以先试"原样"，再试修复，都不过才报错。
	args := []byte(raw)
	note := ""
	if !json.Valid(args) {
		if fixed, ok := jsonrepair.Repair(raw); ok {
			args, note = []byte(fixed), "（注：工具参数不是合法 JSON，已自动修复后执行）\n"
		} else {
			return fmt.Sprintf("错误: 工具 %s 的 arguments 不是合法 JSON: %.100s", call.Function.Name, raw)
		}
	}
	out, err := d.Exec(ctx, args)
	if err != nil {
		msg := err.Error()
		if !utf8.ValidString(msg) {
			msg = normalizeConsoleOutput([]byte(msg))
		}
		return "错误: " + msg
	}
	if !utf8.ValidString(out) {
		out = normalizeConsoleOutput([]byte(out))
	}
	return note + out
}
