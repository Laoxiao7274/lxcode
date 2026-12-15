// wire 类型层 —— 安卓端与后端协议（internal/protocol + internal/llm + internal/tools）
// 对齐的数据类型与显示辅助。前身是 P0 原型的 MockData.kt：假数据本体已删除
// （无连接时 UI 显示连接引导态，不显示编造的会话），只留下「逐字段对齐协议」的
// 类型定义——页面层只消费这些类型，接真后端时（RealBackend）不需要改页面。
package com.moyunteng.lxcode.remote.model

import androidx.compose.runtime.Immutable

// ===== 连接（对齐桌面端 shared/connections.tsx 的 RemoteConn + 内置本机）=====

/**
 * 一个后端连接。
 *
 * 桌面端对应：`RemoteConn { id, name, addr, token }`；本机是内置回落默认（不在 remotes 里）。
 *
 * @param id 连接 id（"local" = 本机）
 * @param name 显示名（本机恒为「本机」）
 * @param addr `host:port`（本机恒 `127.0.0.1:7789`）
 * @param token 连接凭证（本机为空）
 * @param local 是否本机（本机不显示 Token 掩码、不显示删除）
 */
data class BackendConn(
    val id: String,
    val name: String,
    val addr: String,
    val token: String,
    val local: Boolean = false,
)

/** 遮罩 Token：保头尾各 4 位、中间 ••••（对齐桌面端 `maskToken`）。 */
fun maskToken(token: String): String =
    if (token.length <= 8) token else token.take(4) + "••••" + token.takeLast(4)

/** 从地址带出显示名（对齐桌面端 `nameFromAddr`：取 host 段）。 */
fun nameFromAddr(addr: String): String {
    val a = addr.trim()
    if (a.isEmpty()) return a
    val noScheme = a.substringAfter("://", a)
    return noScheme.substringBefore("/").substringBefore(":")
}

/** 地址格式校验（对齐桌面端 RemoteForm 的正则）。
 *  前缀放宽到 ws(s)://：樱花frp 隧道入口 auto_https=auto 节点对外 TLS，二维码
 *  载荷带 wss:// 前缀（shared/pairing.ts）；明文 ws 会被节点回 501。 */
private val ADDR_RE = Regex("""^((https?|wss?)://)?[a-zA-Z0-9.-]+(:\d{1,5})(/.*)?$""")

/** 地址合法（空串也算「还没填」，不报错）。 */
fun addrValid(addr: String): Boolean = addr.isEmpty() || ADDR_RE.matches(addr)

// ===== 会话与项目（对齐 protocol.SessionMeta / 桌面端 ProjectMeta）=====

/**
 * 会话列表条目。
 *
 * 对齐 `protocol.SessionMeta`：`id` / `title` / `updated_at` / `messages` /
 * `archived` / `workspace`。额外两列是**客户端投影**：
 *  * [updatedAt] 在协议里是 ISO 时间戳，桌面端展示成「3 分钟前」——安卓侧转换后的展示串；
 *  * [running] = 服务端 `session.list` 的 `running` 位 **或** `chat.busy` 广播的
 *    会话级投影（两者取并集：快照覆盖「连上时那轮已经在跑」，广播覆盖「列表拉到
 *    之后才开跑/跑完」——协议里 `SessionMeta.Running` 是服务端运行时的事实）。
 */
data class SessionMeta(
    val id: String,
    val title: String,
    val updatedAt: String,
    val messages: Int,
    val archived: Boolean = false,
    val workspace: String = "",
    val running: Boolean = false,
    val updatedEpochMs: Long = 0L,
)

/** 会话列表时间分组桶（对齐重构原型：今天 / 昨天 / 本周 / 更早）。 */
enum class SessionTimeBucket(val key: String, val label: String) {
    Today("today", "今天"),
    Yesterday("yesterday", "昨天"),
    Week("week", "本周"),
    Earlier("earlier", "更早"),
}

/** 根据时间戳（毫秒）或相对时间文案划分时间分组桶。 */
fun sessionTimeBucket(
    updatedEpochMs: Long,
    updatedAtLabel: String = "",
    nowMs: Long = System.currentTimeMillis(),
): SessionTimeBucket {
    if (updatedEpochMs > 0L) {
        val zone = java.time.ZoneId.systemDefault()
        val d = java.time.Instant.ofEpochMilli(updatedEpochMs).atZone(zone).toLocalDate()
        val today = java.time.Instant.ofEpochMilli(nowMs).atZone(zone).toLocalDate()
        return when {
            !d.isBefore(today) -> SessionTimeBucket.Today
            d == today.minusDays(1) -> SessionTimeBucket.Yesterday
            !d.isBefore(today.minusDays(6)) -> SessionTimeBucket.Week
            else -> SessionTimeBucket.Earlier
        }
    }
    return when {
        updatedAtLabel.isEmpty() || updatedAtLabel == "刚刚" ||
            updatedAtLabel.contains("分钟前") || updatedAtLabel.contains("小时前") -> SessionTimeBucket.Today
        updatedAtLabel.startsWith("昨天") -> SessionTimeBucket.Yesterday
        updatedAtLabel.contains("天前") -> SessionTimeBucket.Week
        else -> SessionTimeBucket.Earlier
    }
}

/** 项目（对齐 protocol.ProjectMeta：`id` / `name` / `path`）。 */
data class ProjectMeta(val id: String, val name: String, val path: String)

// ===== 对话块（对齐 llm.Message / protocol 事件 / 桌面端 ThreadBlock）=====

/** todo 条目（对齐 `tools.TodoItem`：`content` / `status`）。 */
@Immutable
data class TodoItem(val content: String, val status: String) // pending | active | done

/**
 * 后端载荷构造 [TodoItem] 的唯一入口：content 空白兜「（无内容）」——
 * 渲染侧（TodoCard 条目行 / ChildTodoBar 当前任务）没有各自的兜底，空 content
 * 就是清单里一行看不见字（用户报的「里面空」的另一来源）。
 */
fun todoItemOf(content: String, status: String): TodoItem =
    TodoItem(content.ifBlank { "（无内容）" }, status)

/**
 * 附件元数据（对齐 `llm.AttachmentRef` / 桌面端 AttachmentMeta）。
 * [path] = 相对附件根的引用（`<session-id>/<文件名>`）；[kind] = image | file。
 */
data class AttachmentMeta(
    val path: String,
    val name: String,
    val size: Long = 0,
    val mime: String = "",
    val kind: String, // image | file
    val caption: String = "",
)

/**
 * 派发卡内的一行子工具实时态（chat.toolCall / chat.toolResult 带 dispatch_id 的事件归并）。
 * [running] = 已调用未回结果；[durationMs] 在结果到达时按本地计时补齐（协议 toolResult
 * 不带耗时，tool 消息的 duration_ms 只在历史里有——实时流用本地计时，可回放历史对齐）。
 */
@Immutable
data class ChildTool(
    val id: String,
    val name: String,
    val title: String,
    val argsSummary: String,
    val running: Boolean,
    val isError: Boolean,
    val durationMs: Long,
)

/**
 * 对话线程里的一个渲染块。
 *
 * 与协议/内核的对应关系：
 *  * [User] → `llm.Message{role:"user"}`；
 *  * [Assistant] → `llm.Message{role:"assistant", content, reasoning_content}`
 *    （`first_token_ms` 取 [Assistant.reasoningMs] 的语义位）；
 *  * [Tool] → `llm.Message{role:"tool"}` + `tool_calls`（结果与调用按 id 配对）；
 *  * [Dispatch] → `chat.dispatchStart/End`（`agent_name` / `task` / `session_id`）；
 *  * [Compaction] → `chat.compacted`（`summary` / `shadowed` / `before` / `after` / `manual`）；
 *  * [Todo] → `tools.TodoItem` 列表（`todo.updated` 事件）；
 *  * [Notice] → 通告前缀的 user 消息（对齐桌面端 shared/notices.ts）；
 *  * [Error] → `chat.error`（或连接层错误）。
 */
@Immutable
sealed interface ThreadBlock {
    /**
     * 用户消息的附件（图片/文件卡）。
     *
     * 对齐桌面端 `llm.Message.Attachments`（AttachmentRef）：`path` 是相对附件根的
     * 引用（`<session-id>/<文件名>`），取件走 `GET /attachments/<path>?token=...`。
     * 实时（chat.userMessage）与回放（chat.history）两条路径共用这一个块字段。
     *
     * [localEpochMs] = 本机**收到这条消息的时刻**（事件到达 / 发送受理时现场记，
     * 毫秒时间戳）。它是**端侧簿记**不是后端事实：wire 与落库都没有 per-message
     * 时间戳，历史回放（chat.history）拿不到——回放路径恒 null，UI 如实不画日
     * 分隔线（不编数）；只有本会话当场收发的新消息有值，支撑 daysep 的「今天 HH:mm」。
     */
    @Immutable
data class User(
        val text: String,
        val attachments: List<AttachmentMeta> = emptyList(),
        val localEpochMs: Long? = null,
    ) : ThreadBlock

    /**
     * 日分隔线（原型 `.daysep`：flex + 两侧 1px --line 线 + --fg3 11px/600 小字，
     * margin 4px 0）：一条 user 消息**实时收到**时落一个时间锚点，渲染「今天 HH:mm」
     * 这类当次会话的相对标尺。历史回放没有消息级时间戳（wire/落库都没有），不给
     * 它编——锚点缺失就不画，老历史（回放段）之间没有日分隔是数据面的诚实缺口，
     * 等后端补 messages 时间列后再接。
     */
    @Immutable
data class DaySep(val label: String, val epochMs: Long) : ThreadBlock

    @Immutable
data class Assistant(
        val content: String,
        val reasoning: String?,
        val reasoningMs: Long,
        val model: String,
        // 本轮实际随 LLM 请求发出的推理强度（未开启或模型不支持推理时为 null）
        val effort: String? = null,
        // ===== 真实后端的实测值（历史回放带 first_token_ms / usage_tokens÷duration_ms）=====
        // 首字延迟（chat.done 的 first_token_ms；null = 未知）
        val firstTokenMs: Long? = null,
        // 生成速度 tok/s（usage_tokens / duration_ms；null = 未知）
        val tokPerSec: Double? = null,
        // 是否流式进行中（true = 打字机逐字揭示；false = 历史整块呈现）——
        // 打字机只用于实时流式增量，历史回放必须直接显示全文（对齐桌面端
        // AnswerBody 的 committed/tail 语义：历史 = snap 全量落下）。
        val streaming: Boolean = false,
    ) : ThreadBlock

    @Immutable
    data class Tool(
        // 调用 id（chat.toolCall/toolResult 与 llm.ToolCall.id 配对用）
        val id: String = "",
        val name: String,
        val title: String,
        val argsSummary: String,
        val command: String,
        val cwd: String,
        val output: String?,
        val running: Boolean,
        val isError: Boolean,
        val durationMs: Long,
        // 这次工具执行共享的附件（share_file——ToolResultParams.Attachments /
        // 结果消息 llm.Message.Attachments 同一份元数据；桌面端 ToolBlock 的
        // share_file 分支同语义：附件卡是主体）。空 = 无附件（键缺席纪律）。
        val attachments: List<AttachmentMeta> = emptyList(),
    ) : ThreadBlock

    @Immutable
    data class Dispatch(
        val agentName: String,
        val task: String,
        val conclusion: String,
        val sessionId: String,
        val done: Boolean,
        val isError: Boolean,
        // dispatch_id = 事件归属键（子确认/子工具归并进卡）；
        // childTools = 子会话至今的工具调用数（卡内一行「子会话执行中 · N 个工具调用」）；
        // childRuns = 子会话实时工具流（chat.toolCall/toolResult 带 dispatch_id 归并进卡，
        // 卡内可展开看到子工具名/状态/耗时——桌面端「子会话标签页实时流」的安卓单页等价物）；
        // childTodosDone/childTodosTotal = 子 Agent 的清单进度（todo.updated 带 dispatch_id
        // 的广播归并——手机上看派发进度的轻量形态；-1 = 该派发没有清单）
        val dispatchId: String = "",
        val childTools: Int = 0,
        val childRuns: List<ChildTool> = emptyList(),
        val childTodosDone: Int = -1,
        val childTodosTotal: Int = 0,
        // run_task（助手 → 项目）派发的目标项目名（可选，空 = 常规委派——
        // 卡头显示「coder · lxcode」，用户一眼看出这活派进了哪个项目）。
        val projectName: String = "",
        // 这次派发期间子会话共享到对话的附件（share_file 等的产物——随调度结果
        // 回流主会话，桌面端 DispatchCard 的成果区同语义）。空 = 无（键缺席纪律）。
        val attachments: List<AttachmentMeta> = emptyList(),
    ) : ThreadBlock

    @Immutable
    data class Compaction(
        val summary: String,
        val shadowed: Int,
        val before: Int,
        val after: Int,
        val manual: Boolean,
    ) : ThreadBlock

    @Immutable
data class Todo(val items: List<TodoItem>) : ThreadBlock

    /**
     * 系统提示条（后台任务通告 / 重复调用提醒）。
     *
     * 这类消息在历史与实时流里都是**真实 user 角色消息**（模型必须把它当用户回合
     * 才会回应——后端硬约束），但它不是用户说的话：按**文本前缀**识别（前缀表在
     * RealBackend，对齐桌面端 shared/notices.ts），渲染成一行提示条而不是用户气泡。
     */
    @Immutable
    data class Notice(val label: String, val text: String) : ThreadBlock

    @Immutable
    data class Error(val message: String) : ThreadBlock
}

// ===== 上下文占用 / 会话统计（对齐 protocol.ContextUsage / protocol.SessionStats）=====

/**
 * 上下文占用（对齐 `protocol.ContextUsage`）。
 *
 * `used` 优先取 provider 真实 prompt 总量；五个分类按 used 归一（之和恒等于 used）。
 * [estimated] 为真 = 估算值，UI 上必须与真实用量区分（加 `~` 前缀）。
 */
data class ContextUsage(
    val used: Int,
    val window: Int,
    val system: Int,
    val tools: Int,
    val toolResults: Int,
    val messages: Int,
    val reasoning: Int,
    val estimated: Boolean = false,
)

/**
 * 整段会话统计（对齐 `protocol.SessionStats`）。
 *
 * 时间单位毫秒；生成速度 = [decodeTokens] / [decodeMs]。
 */
data class SessionStats(
    val turns: Int,
    val steps: Int,
    val llmMs: Long,
    val toolMs: Long,
    val ttftMs: Long,
    val ttftSteps: Int,
    val decodeMs: Long,
    val decodeTokens: Int,
    val inputTokens: Int,
    val cacheReadTokens: Int,
    val cacheWriteTokens: Int,
    val outputTokens: Int,
    val legacyTokens: Int = 0,
)

/** 生成速度（tok/s）——口径与桌面端 `decodeTokensPerSec` 一致。 */
fun SessionStats.tokensPerSec(): Double? =
    if (decodeMs <= 0 || decodeTokens <= 0) null else decodeTokens * 1000.0 / decodeMs

/** 时间胶囊文案（对齐桌面端 `timePillLabel`：「N 轮 · M 步 · X tok/s」）。 */
fun SessionStats.timePillLabel(): String {
    val parts = mutableListOf("$turns 轮", "$steps 步")
    tokensPerSec()?.let { parts.add(String.format("%.1f tok/s", it)) }
    return parts.joinToString(" · ")
}

/** 工具耗时人性化（毫秒 → 「1.2s」/「820ms」）。 */
fun formatMs(ms: Long): String =
    if (ms < 1000) "${ms}ms" else String.format("%.1fs", ms / 1000.0)

/**
 * 日分隔线文案（原型 `.daysep` 示例「今天 14:28」）：当天消息 = 「今天 HH:mm」，
 * 昨天的锚点（跨夜会话少见但真实存在）= 「昨天 HH:mm」，更早 = 「M 月 D 日 HH:mm」。
 * 只对**当场收到**的 user 消息生成（[ThreadBlock.User.localEpochMs]），
 * 所以「今天」分支是绝对主流——昨天/日期分支只为跨夜挂着的长会话兜底。
 */
fun daySepLabel(epochMs: Long, nowMs: Long = System.currentTimeMillis()): String {
    val t = java.time.Instant.ofEpochMilli(epochMs).atZone(java.time.ZoneId.systemDefault())
    val today = java.time.Instant.ofEpochMilli(nowMs).atZone(java.time.ZoneId.systemDefault()).toLocalDate()
    val d = t.toLocalDate()
    val hhmm = String.format("%02d:%02d", t.hour, t.minute)
    return when (d) {
        today -> "今天 $hhmm"
        today.minusDays(1) -> "昨天 $hhmm"
        else -> "${t.monthValue} 月 ${t.dayOfMonth} 日 $hhmm"
    }
}

// ===== 模型注册表（composer 模型菜单数据源，对齐桌面端 settings 的 providers 投影）=====

/**
 * 一个模型条目（对齐 ModelConfig 的注册表投影：`id` / `display_name` / `format` /
 * `capabilities.reasoning`）。[efforts] 为空 = 该模型不支持推理强度（菜单里的
 * 跳转行整个隐藏）——派生自能力声明，对非推理端点传 effort 参数会 400。
 *
 * **[id] 是注册表主键（`provider::id`；无 provider 时就是纯 id）**——所有查找、
 * 选中态比较、`chat.model` 的 `model_id` 都用它（与后端 `config.ModelConfig.Key()`
 * 逐字一致，也与 `chat.history.model` / `chat.modelChanged.model_id` 一致）。
 * [modelId] 是条目自己的 model id（不含 provider 前缀），**纯展示用**——
 * 菜单与药丸显示它，绝不显示组合键（用户不该看到 `openai::gpt-4o` 这种串）。
 */
data class ModelMeta(
    val id: String,
    /** 条目自己的 model id（不含 provider 前缀）——对齐桌面端 `ModelMeta.modelId`。 */
    val modelId: String,
    /** provider 标签（可选；空 = 存量条目，主键就是纯 id）。 */
    val provider: String = "",
    val name: String,
    val desc: String,
    val efforts: List<String>,
)

/**
 * 组合键：`provider::id`；无 provider（存量）= 纯 id。
 *
 * 与后端 `config.ModelConfig.Key()`、桌面端 `shared/settings-models.ts` 的
 * `modelKey` **逐字一致**——所有「是不是同一个模型」的比较都走它，否则两家
 * 提供商的同名模型会互相覆盖/串台高亮。
 */
fun modelKey(provider: String?, id: String): String =
    if (provider.isNullOrEmpty()) id else "$provider::$id"

/** 从组合键里取纯 id（找不到分隔符就原样返回——存量键）。对齐 `modelIdOfKey`。 */
fun modelIdOfKey(key: String): String {
    val i = key.indexOf("::")
    return if (i > 0) key.substring(i + 2) else key
}

/** 按端点（base_url host）分组的模型列表（桌面端 providers 里 connected+enabled 的投影）。 */
data class ModelGroup(val name: String, val models: List<ModelMeta>)

// ===== 推理强度档位（固定 4 档——后端协议值域：minimal/low/medium/high）=====

/** 全部 effort 档 id（对齐桌面端 settings.tsx EFFORTS 的 id 顺序）。 */
val EFFORT_IDS: List<String> = listOf("minimal", "low", "medium", "high")

/** effort 中文 label（桌面端 settings.tsx：minimal→极低 / low→低 / medium→中 / high→高）。 */
val EFFORT_LABELS: Map<String, String> = linkedMapOf(
    "minimal" to "极低",
    "low" to "低",
    "medium" to "中",
    "high" to "高",
)

/** effort 档 id → 中文 label（未知 id 原样回落）。 */
fun effortLabel(id: String): String = EFFORT_LABELS[id] ?: id

/** 本机地址（对齐桌面端 `LOCAL_ADDR`）。 */
const val LOCAL_ADDR = "127.0.0.1:7789"
