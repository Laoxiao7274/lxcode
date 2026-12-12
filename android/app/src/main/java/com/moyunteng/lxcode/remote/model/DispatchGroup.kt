// 连续 dispatch / tool 块归并纯函数与触发行文案计算（对齐桌面端 dispatch-group.ts）：
//  * 主对话与助手时间线里连续的 1~N 个子代理派发收合为一条极简无边框文字触发行
//    （如「4 个子代理 运行中」/「2 个子代理 已完成」），点击弹出精简子代理列表 Sheet；
//  * 连续的 2+ 个无附件工具调用收合为一条语义化步骤折叠组
//    （运行中显示「正在读文件 compaction.go · 第 6 步」，完成后显示「已执行 8 步 · 读文件 ×5、搜代码 ×3」），
//    点击可展开查看每一步详情与输出；含共享附件（share_file）的工具块保持就地可见不折叠。
package com.moyunteng.lxcode.remote.model

/** 时间线渲染条目：普通单块 / 连续子代理派发归并组 / 连续工具调用折叠组。 */
sealed interface ThreadRenderItem {
    val stableKeySuffix: String

    data class Single(
        val block: ThreadBlock,
        val blockIndex: Int,
    ) : ThreadRenderItem {
        override val stableKeySuffix: String get() = "b:$blockIndex"
    }

    data class DispatchGroup(
        val blocks: List<ThreadBlock.Dispatch>,
        val firstBlockIndex: Int,
    ) : ThreadRenderItem {
        override val stableKeySuffix: String get() = "dg:$firstBlockIndex"
    }

    data class ToolGroup(
        val blocks: List<ThreadBlock.Tool>,
        val firstBlockIndex: Int,
    ) : ThreadRenderItem {
        override val stableKeySuffix: String get() = "tg:$firstBlockIndex"
    }
}

/** 连续工具折叠组的语义摘要。 */
data class ToolGroupSummary(
    val headline: String,
    val breakdown: String,
    val running: Boolean,
    val errorCount: Int,
    val total: Int,
    val totalDurationMs: Long,
    val firstErrorPreview: String?,
)

/** 触发行极简文案汇总（对齐桌面端 DispatchGroupSummary）。 */
data class DispatchGroupSummary(
    val lead: String,
    val accent: String,
    val running: Boolean,
    val hasError: Boolean,
    val total: Int,
    val runningCount: Int,
    val failedCount: Int,
)

/** 判定是否为派发类工具（主域 agent_dispatch / 助手域 run_task）。 */
fun isDispatchToolName(name: String): Boolean =
    name == "agent_dispatch" || name == "run_task"

/** 判断工具块是否应参与连续折叠（含 share_file 等附件成果的工具必须保持就地可见）。 */
private fun isGroupableTool(block: ThreadBlock): Boolean =
    block is ThreadBlock.Tool && block.attachments.isEmpty()

/** 把时间线里连续的 Dispatch 块合并为 DispatchGroup，连续 2+ 个无附件 Tool 块合并为 ToolGroup。 */
fun groupThreadBlocks(blocks: List<ThreadBlock>): List<ThreadRenderItem> {
    if (blocks.isEmpty()) return emptyList()
    val out = ArrayList<ThreadRenderItem>(blocks.size)
    var i = 0
    while (i < blocks.size) {
        val cur = blocks[i]
        when {
            cur is ThreadBlock.Dispatch -> {
                val run = ArrayList<ThreadBlock.Dispatch>()
                val startIdx = i
                while (i < blocks.size) {
                    val next = blocks[i] as? ThreadBlock.Dispatch ?: break
                    run.add(next)
                    i++
                }
                out.add(ThreadRenderItem.DispatchGroup(run, startIdx))
            }
            isGroupableTool(cur) -> {
                val run = ArrayList<ThreadBlock.Tool>()
                val startIdx = i
                while (i < blocks.size) {
                    val next = blocks[i]
                    if (!isGroupableTool(next)) break
                    run.add(next as ThreadBlock.Tool)
                    i++
                }
                if (run.size >= 2) {
                    out.add(ThreadRenderItem.ToolGroup(run, startIdx))
                } else {
                    out.add(ThreadRenderItem.Single(cur, startIdx))
                }
            }
            else -> {
                out.add(ThreadRenderItem.Single(cur, i))
                i++
            }
        }
    }
    return out
}

/** 构造连续工具调用组的语义化中文摘要，让手机端一眼看清 Agent 正在/刚才干了什么。 */
fun summarizeToolGroup(blocks: List<ThreadBlock.Tool>): ToolGroupSummary {
    val total = blocks.size
    val active = blocks.lastOrNull { it.running }
    val running = active != null
    var errorCount = 0
    var firstError: ThreadBlock.Tool? = null
    var totalDurationMs = 0L
    val counts = LinkedHashMap<String, Int>()
    for (b in blocks) {
        val label = b.title.ifBlank { b.name }
        counts[label] = (counts[label] ?: 0) + 1
        if (!b.running && b.isError) {
            errorCount++
            if (firstError == null) firstError = b
        }
        if (b.durationMs > 0L) totalDurationMs += b.durationMs
    }
    val topParts = counts.entries.take(3).map { (k, v) -> if (v > 1) "$k ×$v" else k }
    val moreKinds = counts.size - topParts.size
    val breakdown = buildString {
        append(topParts.joinToString("、"))
        if (moreKinds > 0) append(" 等")
    }
    val headline = when {
        running -> {
            val actTitle = active!!.title.ifBlank { active.name }
            val arg = active.argsSummary.trim()
            if (arg.isNotEmpty()) "正在$actTitle · $arg" else "正在$actTitle…"
        }
        errorCount > 0 -> {
            val errTitle = firstError?.title?.ifBlank { firstError.name }.orEmpty()
            "已执行 $total 步 · $errorCount 步出错（$errTitle）"
        }
        breakdown.isNotEmpty() -> "已执行 $total 步 · $breakdown"
        else -> "已执行 $total 步"
    }
    val errPreview = firstError?.let { err ->
        val firstLine = err.output.orEmpty().lineSequence().firstOrNull { it.isNotBlank() }?.trim().orEmpty()
        val label = err.title.ifBlank { err.name }
        if (firstLine.isNotEmpty()) "$label：${firstLine.take(80)}" else "$label 执行失败"
    }
    return ToolGroupSummary(
        headline = headline,
        breakdown = breakdown,
        running = running,
        errorCount = errorCount,
        total = total,
        totalDurationMs = totalDurationMs,
        firstErrorPreview = errPreview,
    )
}

/** 构造 Antigravity 风格极简触发文案（例：「4 个子代理」+「运行中」/「已完成」/「1 个失败」）。 */
fun summarizeDispatchGroup(blocks: List<ThreadBlock.Dispatch>): DispatchGroupSummary {
    val total = blocks.size
    var runningCount = 0
    var failedCount = 0
    for (b in blocks) {
        if (!b.done) runningCount++
        else if (b.isError) failedCount++
    }
    if (runningCount > 0) {
        val lead = if (runningCount == total) "${total} 个子代理" else "${runningCount}/${total} 个子代理"
        return DispatchGroupSummary(
            lead = lead,
            accent = "运行中",
            running = true,
            hasError = failedCount > 0,
            total = total,
            runningCount = runningCount,
            failedCount = failedCount,
        )
    }
    if (failedCount > 0) {
        return DispatchGroupSummary(
            lead = "${total} 个子代理",
            accent = if (failedCount == total) "失败" else "${failedCount} 个失败",
            running = false,
            hasError = true,
            total = total,
            runningCount = 0,
            failedCount = failedCount,
        )
    }
    return DispatchGroupSummary(
        lead = "${total} 个子代理",
        accent = "已完成",
        running = false,
        hasError = false,
        total = total,
        runningCount = 0,
        failedCount = 0,
    )
}
