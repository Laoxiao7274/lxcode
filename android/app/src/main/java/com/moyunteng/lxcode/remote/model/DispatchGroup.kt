// 连续 dispatch 块归并纯函数与触发行文案计算（对齐桌面端 frontend/src/components/thread/blocks/dispatch-group.ts）：
// 主对话与助手时间线里连续的 1~N 个子代理派发收合为一条极简无边框文字触发行
// （如「4 个子代理 运行中」/「2 个子代理 已完成」），点击弹出精简子代理列表 Sheet 直达对应子会话，
// 成果文件（share_file 回流附件）保持就地可见，不折叠隐藏。
package com.moyunteng.lxcode.remote.model

/** 时间线渲染条目：普通单块 或 连续子代理派发归并组。 */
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
}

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

/** 把时间线里连续的 ThreadBlock.Dispatch 块合并为单个 DispatchGroup，其余块原样保留。 */
fun groupThreadBlocks(blocks: List<ThreadBlock>): List<ThreadRenderItem> {
    if (blocks.isEmpty()) return emptyList()
    val out = ArrayList<ThreadRenderItem>(blocks.size)
    var i = 0
    while (i < blocks.size) {
        val cur = blocks[i]
        if (cur !is ThreadBlock.Dispatch) {
            out.add(ThreadRenderItem.Single(cur, i))
            i++
            continue
        }
        val run = ArrayList<ThreadBlock.Dispatch>()
        val startIdx = i
        while (i < blocks.size) {
            val next = blocks[i] as? ThreadBlock.Dispatch ?: break
            run.add(next)
            i++
        }
        out.add(ThreadRenderItem.DispatchGroup(run, startIdx))
    }
    return out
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
