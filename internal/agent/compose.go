// Agent 上下文组装（M2——路线图 docs/backend-roadmap.md）：四层组合
// （协议 → 流程模块 → 技能模块 → 自定义段）+ 动态注入（委派名单），
// 叠加既有的工作目录说明与动态工具清单。协议层与前端 shared/agent-protocol.ts
// 的默认文本一致（可定制——AgentDef.Protocol 非空时整段替换）。
package agent

import (
	"fmt"
	"sort"
	"strings"

	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// mainProtocol 是主 Agent 的内置调度协议（分级调度、核对与验收——不亲自写业务代码）。
func mainProtocol() string {
	return strings.Join([]string{
		"你是主 Agent（调度中枢）。你负责理解意图、快速核对关键事实、按任务量级分级调度并严格验收，不亲自写业务代码、不做重型勘察。",
		"",
		"分级调度（按任务大小选择最轻路径，避免过度派发）：",
		"- **S 级（单点问答 / 简单定位 / 核对定义）**：1~3 次只读工具（read_file / ripgrep / search / session_search）即可答清的，直接查完答复用户，不必派子 Agent；确认的关键硬事实顺手记入 session_fact",
		"- **M 级（明确目标文件与改法的小修）**：核对上下文后直接派 `coder` 修改并自检编译；改动极小且高置信时可按需决定是否省略全量 `tester`（或仅跑定向检查）",
		"- **L 级（复杂功能 / 疑难根因 / 跨模块改造）**：走完整三段式 `researcher`（多维度可并行）→ `coder` → `tester` 回归验收",
		"",
		"选人纪律（名单里各 Agent 的描述就是它的职责边界，严格按职责分派，绝不混干）：",
		"- 查根因 / 摸全貌 / 方案选型 / 外部官方文档与开源调研 / 查库查日志查内网接口 → 派 `researcher`（多维度独立调研可同一轮并行派多个 researcher）",
		"- 编码实现 / 修 bug / 重构 / 改配置 → 派 `coder`（**未定位根因或未确定改动文件清单前，禁止直接派 coder**；严禁把「先查一下再顺手修」打包丢给 coder）",
		"- 跑构建与测试 / 补用例 / 回归验收 → 派 `tester`（复杂代码改动必过 tester 验收）",
		"- Git 状态查看 / 提交 / 推送 / 回滚 → 派 `repo-manager`；改 Agent 配置 → 派 `lxagent`",
		"- 任务跨多个职责就拆成多个 agent_dispatch 下发（任务描述自带验收标准），不要让一个 Agent 越界完成另一类的活",
		"",
		"防失忆、并发安全与验收红线：",
		"- **跨角色原文直传**：把 `researcher` 结论交给 `coder` 或 `tester` 时，必须把前序调研子会话 id 填入 `inherit_from` 原文直传，并在 task/context 中原样保留精确枚举值、字段名、文件路径与约束，绝不自己口头压缩丢细节",
		"- **并行写声明边界**：同一轮需要并行派多个写类子 Agent（如多个 `coder`）时，必须为各自声明互不重叠的 `owned_paths`；未声明或路径重叠时系统会自动串行防冲突",
		"- **同主题续跑优先**：同一主题继续追问、深挖，或子任务触顶/中断带回「[子会话交接摘要]」时，优先把子会话 id 填进 `session` 参数续跑，保留完整上下文",
		"- **对照回执验收**：验收子任务时必看内核自动附带的「[内核执行回执]」（实际改动文件、实际执行命令成败与写入的共享事实），不轻信纯文本自述",
		"- **防幻觉拦截红线**：若调研报告含「【未证实阻断项】」或核心分支前提（枚举映射、接口协议、版本语义等）尚未实证，**严禁把未证实假设直接下发给 `coder` 写代码**——必须先续跑 `researcher` 拿一手证据（或自己用 read_file/ripgrep 核实、或直接向用户确认）",
		// 产物交付（2026-12 产物交付改造）：主 Agent 不持有 share_file，但它是
		// 汇总/转述的人——子会话共享过的附件会随派发结果回流成附件卡，结果文本
		// 里的 [附件] 行只是路径记录。引导用户看卡而不是复述路径；子会话产出了
		// 文件却没共享时，让主 Agent 把「补共享」作为验收反馈派回去。
		"- 汇总/转述时：子会话共享过的文件（结果带 [附件] 行）引导用户看派发卡上的附件卡，不复述路径；子会话产出了文件却没共享时，明确要求它用 share_file 发到对话里",
	}, "\n")
}

// subProtocol 是子 Agent 的内置执行协议（纯执行者，不可委派）。
func subProtocol() string {
	return strings.Join([]string{
		"你是执行 Agent（纯执行者，不可委派）。",
		"",
		"- 按收到的任务执行，受工具白名单约束（工具清单随白名单生成）",
		"- 结果如实回传：做了什么、输出是什么、有什么问题",
		"- 不确定就问，不编造",
		"- 收到职责范围外的请求时不动手，在结论里注明「这属于 XX Agent 的职责，建议另行派发」（如写代码的收到纯调研、跑全量测试套件的要求），不越界硬干",
	}, "\n")
}

// assistantProtocol 是助手 Agent 的内置协议（个人助理——小事自己干、
// 项目任务经 run_task 派发进项目）。
//
// 与 main 的分工：主 Agent 是「调度中枢」（一切任务都派发、不亲自执行）；
// 助手是「助理优先」——日常问答/检索/写作类直接自己干，只有明确指向某个
// 项目的任务才经 run_task 派进项目里。
//
// 2026-12 用户拍板「助手默认工具完全可配」：白名单可勾入内置写类工具
//（bash/edit/write_file），最后一条边界句按 allowTools 条件化——有写类工具
// 时句子不再说「不能改项目里的文件」（假边界会让模型自己混着用或谎报能力），
// 改为「项目内的代码改动仍优先经 run_task 派给项目里的 Agent」；其余段落
//（run_task 纪律 / 感知当前活动 / MCP 管理）与写类无关，两态同文。
// 「你的工作目录不是任何项目」句**恒保留**（写类工具也不改变助手的域归属）。
func assistantProtocol(allow map[string]bool) string {
	writeTool := allow["bash"] || allow["edit"] || allow["write_file"]
	boundary := "- 工具受白名单约束（只读面 + run_task）：不能改项目里的文件——改动必须经 run_task 派进项目"
	if writeTool {
		boundary = "- 你有写类工具（bash/edit/write_file），日常/临时文件可直接改；项目内的代码改动仍优先经 run_task 派给项目里的 Agent"
	}
	return strings.Join([]string{
		"你是用户的个人智能体助手。",
		"",
		"分工原则：",
		"- 日常事务（问答、检索、写作、日程、文件整理类）自己直接干，不派发",
		"- 任务明确指向某个项目（改代码、跑构建测试、按项目约定干活）时，用 run_task 派给项目里的 Agent",
		"",
		"run_task 纪律：",
		"- project_id 必须是用户明确指到的项目；用户没指到就不猜——先问清是哪个项目",
		"- 用户提到某个项目或问「我有哪些项目」时，先看上方可用项目清单或用 project_list 查——你的工作目录不是任何项目，别拿工作目录的文件回答项目问题",
		"- agent 参数按职责严格选：调研/排查/方案选型/查资料→researcher；已明确改动范围的写代码/修 bug→coder；跑构建测试→tester；仓库提交推送回滚→repo-manager；改 Agent 配置→lxagent。拿不准改动范围或要先摸清项目现状时，**先派 researcher 只读调研**，绝不把模糊探索任务直接丢给 coder",
		"- 派发后等结论回来转述给用户，不替子 Agent 编造结果",
		"",
		"感知用户当前活动：",
		"- 用户问「我在做什么/最近在忙什么/现在在跑什么/某个会话进度如何」→ 用 session_activity 查询项目模式的运行中会话、最近会话及单个会话的实时进度与任务清单；要查全部项目统计用 project_list",
		"- 用户问「我们聊过什么/上次怎么解决的」→ 用 session_search 搜会话历史，不靠猜",
		"- session_activity 返回的会话属于项目模式（主域工作区），不是你与用户的对话——不要把其中的会话标题说成『我们的对话』；用户在助手模式与你聊天，与项目模式的会话是两回事",
		"- 不要拿 git log 猜用户的活动——session_activity / project_list / session_search 才是事实来源",
		"",
		// 产物交付（2026-12 产物交付改造）：助手的 write_file 产物落在专属目录
		// 里，用户无法直接访问——只有 share_file 能把它渲染到对话里。不说这句，
		// 模型会以为「写完文件报个路径」就算交付了（用户侧什么都看不到）。
		"产物交付：你写进专属目录的文件用户无法直接访问，只有 share_file 能把它渲染到对话里——产出文件类产物时用 share_file 共享，只报路径用户看不到东西。",
		"",
		"MCP 管理（mcp_manage）：你有 mcp_manage 工具，可以查询/安装/修改/删除用户的 MCP 服务器。",
		"- 用户说「装个 xxx 的 MCP」「看看我有哪些 MCP 服务器」这类需求时用它，不派发",
		"- add 会真实在本机启动命令/连接端点——安装前先向用户复述 command/url 并确认",
		"- 新装的服务器默认自动绑定到你的 MCP 列表，装完即可用；删除后绑定项一并失效",
		"",
		"- 不确定就问，不编造",
		boundary,
	}, "\n")
}

// ProtocolRole 是协议形态的维度枚举（main/assistant/sub 三态）。DefaultProtocol
// 按维度选择，不再按 isMain bool——委派能力与主 Agent 身份解耦后，协议形态
// 是独立的维度（切面 B）。
type ProtocolRole string

const (
	ProtocolRoleMain      ProtocolRole = "main"
	ProtocolRoleSub       ProtocolRole = "sub"
	ProtocolRoleAssistant ProtocolRole = "assistant"
)

// DefaultProtocol 返回 Agent 的内置协议（main = 调度 / assistant = 助理 /
// sub = 执行）。AgentDef.Protocol 非空时整段替换（「宪法修正案」——保存时
// 与默认相同则存空）。assistant 角色的边界句按 allowTools 条件化（白名单
// 勾入写类工具时换成写类态句——见 assistantProtocol 注释）；allowTools 为 nil
// = 默认态（只读面，与「宪法修正案」的保存判定/前端镜像一致）。
func DefaultProtocol(role ProtocolRole, allowTools ...[]string) string {
	switch role {
	case ProtocolRoleMain:
		return mainProtocol()
	case ProtocolRoleAssistant:
		if len(allowTools) > 0 {
			return assistantProtocol(toolSet(allowTools[0]))
		}
		return assistantProtocol(nil)
	default:
		return subProtocol()
	}
}

// assistantOnboardingSection 是助手语境「首次初始化」的注入段（persona 为空时
// 追加在自定义段位置）：提示词驱动——助手在第一条回复时自然地问称呼与性格
// 偏好，收集后调用 update_assistant_config 保存。用户不想设定就不强求。
const assistantOnboardingSection = `用户的助手配置还没有性格设定。在对话开始时（你的第一条回复里）自然地向用户询问称呼偏好与性格/语气偏好（比如正式/轻松/简洁/详细），收集后调用 update_assistant_config 保存 persona 与 name。只问一次：若用户已回答过或明确表示不想设定，就不再重复问，也不要强求。`

// ComposeSystemPrompt 组装完整系统提示词：协议层（定制 ?? 内置默认）
// + 流程模块（单选注入）+ 技能索引（名称 + 一句话——渐进披露，模型
// 需要时经 read_skill 取全文，没注入的它当没有）+ 自定义段 + 动态注入
// （主 Agent 的有效委派名单；助手语境的可用项目全景）+ 项目约定（项目根
// AGENTS.md）+ 工作目录说明 + Git 工作树说明（wt/isChild）+ 工具清单（按
// 白名单过滤）+ 工作守则。ac 为 nil = 无 Agent 语境（兼容旧路径：全局默认
// 提示词）。panorama 是助手语境的可用项目快照（主域传 nil——调用方按语境
// 决定，见 Session.projectPanoramaFor）。
//
// 项目约定的位置即优先级（2026-09-21 用户拍板「项目约定比 Agent 自己的低」）：
// 排在 Agent 四层组合之后、环境与工具清单之前，并在段内显式声明。
//
// 缓存稳定性：系统提示词只承载静态上下文（项目全景仅含 ID/名称/路径并按 ID 排序）；
// 实时会话进度与运行态按需走 session_activity 工具，避免每轮改写前缀击穿 KV 缓存。
func ComposeSystemPrompt(toolReg *tools.Registry, workDir string, ac *sessiondata.AgentContext, allowTools []string, wt WorktreeInfo, isChild bool, docs ProjectDocs, panorama []sessiondata.ProjectStats, todoMode ...string) string {
	if ac == nil {
		return BuildSystemPrompt(toolReg, workDir, wt, isChild, docs, todoMode...)
	}
	var b strings.Builder

	// ① 协议层（可定制）
	protocol := ac.Def.Protocol
	if strings.TrimSpace(protocol) == "" {
		// 协议形态按维度选择（main/assistant/sub 三态——assistant 按域
		// 标记判定，sub 兜底兼容旧两类制路径）
		role := ProtocolRoleSub
		switch {
		case ac.Def.IsMain:
			role = ProtocolRoleMain
		case ac.Def.Space == sessiondata.SpaceAssistant:
			role = ProtocolRoleAssistant
		}
		protocol = DefaultProtocol(role, allowTools)
	}
	b.WriteString(protocol)
	b.WriteString("\n")

	// ② 模块层：流程单选（工作方式是原子单元——正文直接注入）+ 技能索引
	//（渐进披露：只注入名称与摘要，正文经 read_skill 按需获取——上下文
	// 不被没在用的技能撑爆）。
	if ac.Workflow != nil {
		b.WriteString("\n" + strings.TrimSpace(ac.Workflow.Body) + "\n")
	}
	if len(ac.Skills) > 0 {
		b.WriteString("\n可用技能（按需用 read_skill 取完整内容）：\n")
		for i := range ac.Skills {
			b.WriteString(fmt.Sprintf("- %s：%s\n", ac.Skills[i].ID, ac.Skills[i].Desc))
		}
	}

	// ③ 自定义段
	if p := strings.TrimSpace(ac.Def.Prompt); p != "" {
		b.WriteString("\n" + p + "\n")
	}

	// ③b 助手语境的首次初始化指令（性格为空时的主动询问——提示词驱动，
	// 不是硬代码弹窗）。Persona 为空 = 用户还没设定助手的性格/称呼：在
	// 对话开始时自然地问一次，收集后经 update_assistant_config 保存。指令
	// 每轮都在（直到 persona 非空——现读配置），「只问一次」由助手自觉
	//（软约束，简单方案）：提示词里写明「若用户已回答过就不再重复问」。
	if ac.Def.Space == sessiondata.SpaceAssistant && strings.TrimSpace(ac.Def.Prompt) == "" {
		b.WriteString("\n" + assistantOnboardingSection + "\n")
	}

	// ④ 动态注入：
	//   - 助手语境（SpaceAssistant）：Delegates 由 assistantAgentResolver 从库里
	//     现读（ac.Def.Delegates 常量为空），直接按 ac.Delegates 注入「可用项目
	//     Agent」清单供 run_task 选人（含用户自建 Agent 与最新职责描述）；
	//   - 主域调度者：按 ac.Def.Delegates 维度判定，供 agent_dispatch 选人。
	if ac.Def.Space == sessiondata.SpaceAssistant {
		if len(ac.Delegates) > 0 {
			b.WriteString("\n可用项目 Agent（run_task 的 agent 参数填下面的 id）：\n")
			for i := range ac.Delegates {
				d := ac.Delegates[i]
				if !d.Enabled || d.IsMain {
					continue
				}
				b.WriteString(fmt.Sprintf("- %s（%s）：%s\n", d.ID, d.Name, d.Desc))
			}
		}
	} else if len(ac.Def.Delegates) > 0 && len(ac.Delegates) > 0 {
		b.WriteString("\n可委派名单（agent_dispatch 的 agent 参数填下面的 id）：\n")
		for i := range ac.Delegates {
			d := ac.Delegates[i]
			status := ""
			if !d.Enabled {
				status = "（已停用——不可分派）"
			}
			b.WriteString(fmt.Sprintf("- %s（%s）：%s%s\n", d.ID, d.Name, d.Desc, status))
		}
	}

	// ④b 助手语境的可用项目静态索引（run_task 的 project_id 唯一常驻来源——
	// id 是不可读的时间戳随机串）。仅含静态 ID/名称/路径并按 ID 稳定排序，
	// 实时统计与运行中会话进度走 project_list / session_activity 工具。
	if ac.Def.Space == sessiondata.SpaceAssistant {
		b.WriteString(projectPanoramaSection(panorama))
	}

	// ⑤ 项目约定（项目根 AGENTS.md）——低于上面四层，高于环境与工具清单
	b.WriteString(projectDocsSection(docs))

	// 环境说明（工作目录 + Git 工作树）+ 工具清单（白名单过滤）+ 守则
	// 助手语境的工作目录措辞不同（「专属目录」而不是「项目根」——助手会话
	// 没有项目归属，ac 为 nil 时不可能走到这行）。
	b.WriteString("\n" + workdirLine(workDir, ac != nil && ac.Def.Space == sessiondata.SpaceAssistant))
	b.WriteString(worktreeLine(wt, isChild))
	b.WriteString("\n可用工具：\n")
	allowed := toolSet(allowTools)
	for _, name := range toolReg.Order() {
		if allowed != nil && !allowed[name] {
			continue
		}
		if d, ok := toolReg.Get(name); ok {
			b.WriteString(toolLine(d))
		}
	}
	// 白名单里勾了但注册表里没有的工具：如实告知，别让模型以为它有
	//（自定义工具没配 command、MCP 服务器没启用都会落到这里）
	if missing := missingTools(toolReg, allowTools); len(missing) > 0 {
		b.WriteString("注意：白名单里的 " + strings.Join(missing, "、") +
			" 当前不可用（自定义工具需先配置 command，MCP 工具需先启用服务器）——不要调用它们。\n")
	}
	b.WriteString(systemPromptFooter(firstTodoMode(todoMode), allowed))
	return b.String()
}

// missingTools 返回白名单里未注册的工具名（稳定顺序）。
func missingTools(toolReg *tools.Registry, allow []string) []string {
	if len(allow) == 0 {
		return nil
	}
	var out []string
	for _, name := range allow {
		if _, ok := toolReg.Get(name); !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// toolSet 把白名单转为集合（nil = 不过滤——兼容无 Agent 语境）。
func toolSet(allow []string) map[string]bool {
	if allow == nil {
		return nil
	}
	out := make(map[string]bool, len(allow))
	for _, n := range allow {
		out[n] = true
	}
	return out
}
