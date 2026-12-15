package com.moyunteng.lxcode.remote.model

import org.json.JSONObject

/**
 * 将正在流式的 Assistant 块定格（streaming = false），避免工具调用/派发打断时
 * 留下永久闪烁光标的僵尸块。返回复位后的 streamingIdx（-1）。
 */
fun sealStreamingAssistant(blocks: MutableList<ThreadBlock>, streamingIdx: Int): Int {
    if (streamingIdx in blocks.indices) {
        val cur = blocks[streamingIdx] as? ThreadBlock.Assistant
        if (cur != null && cur.streaming) {
            blocks[streamingIdx] = cur.copy(streaming = false)
        }
    }
    return -1
}

/**
 * 判断一次 chat.done / assistant.done 是否为多轮工具循环中的中间轮次：
 * 后端在每一轮 LLM 结束时都会发 TurnDoneEvent，但只有整轮（无 tool_calls）结束才发
 * BusyEvent{Busy:false}；中间轮次不能提前把客户端 busy 置为 false，否则流式跟随、
 * 运行条与停止按钮在后续工具轮都会失灵。
 */
fun isIntermediateTurnDone(doneParams: JSONObject): Boolean {
    if (doneParams.optString("finish_reason") == "tool_calls") return true
    val toolCalls = doneParams.optJSONObject("message")?.optJSONArray("tool_calls")
    return toolCalls != null && toolCalls.length() > 0
}

/**
 * 归约一次 chat.done / assistant.done 的 message 字段：
 *  1. 本轮已有流式 Assistant 块（roundAssistantIdx 有效）→ 就地对齐定格该块；
 *  2. 本轮没有流式块（例如非流式回放、delta 丢失、或先到 toolCall 后到 done）
 *     且 message 含正文或思考 → 新建 Assistant 块并插入到本轮尾部运行中工具块之前，
 *     绝不误覆写更早轮次的头部 Assistant 块，也绝不静默丢弃中间轮正文；
 *  3. 本轮既无流式块又无正文/思考（纯工具轮）→ 无操作，不动任何历史块。
 */
fun applyTurnDoneMessage(
    blocks: MutableList<ThreadBlock>,
    roundAssistantIdx: Int,
    msg: JSONObject,
    fallbackModel: String,
) {
    val content = msg.optString("content")
    val reasoning = msg.optString("reasoning_content", "")
    val model = msg.optString("model", "").ifBlank { fallbackModel }
    val effort = msg.optString("effort", "").ifBlank { null }
    val ftms = msg.optLong("first_token_ms", 0L)
    val dur = msg.optLong("duration_ms", 0L)
    val utok = msg.optInt("usage_tokens", 0)
    val tokPerSec = if (utok > 0 && dur > 0) utok * 1000.0 / dur else null

    if (roundAssistantIdx in blocks.indices) {
        val cur = blocks[roundAssistantIdx] as? ThreadBlock.Assistant
        if (cur != null) {
            blocks[roundAssistantIdx] = cur.copy(
                content = content.ifBlank { cur.content },
                reasoning = reasoning.ifBlank { cur.reasoning },
                reasoningMs = if (ftms > 0) ftms else cur.reasoningMs,
                model = model.ifBlank { cur.model },
                effort = effort ?: cur.effort,
                firstTokenMs = if (ftms > 0) ftms else cur.firstTokenMs,
                tokPerSec = tokPerSec ?: cur.tokPerSec,
                streaming = false,
            )
            return
        }
    }

    if (content.isBlank() && reasoning.isBlank()) return

    val fresh = ThreadBlock.Assistant(
        content = content,
        reasoning = reasoning.ifBlank { null },
        reasoningMs = ftms,
        model = model,
        effort = effort,
        firstTokenMs = if (ftms > 0) ftms else null,
        tokPerSec = tokPerSec,
        streaming = false,
    )
    // 若本轮 toolCall 先于 done 到达，将本轮文本插在本轮尾部仍在运行的工具/派发块之前，
    // 保持与历史回放一致的「助手说明 → 工具调用」阅读顺序。
    var insertAt = blocks.size
    while (insertAt > 0) {
        val prev = blocks[insertAt - 1]
        val isCurrentRoundPendingTool = (prev is ThreadBlock.Tool && prev.running) ||
            (prev is ThreadBlock.Dispatch && !prev.done)
        if (!isCurrentRoundPendingTool) break
        insertAt--
    }
    blocks.add(insertAt, fresh)
}

/**
 * 归约 chat.error / assistant.error 的 partial 正文：
 * 仅在 roundAssistantIdx 有效时更新当前轮的流式块；否则追加新块，绝不覆盖旧轮正文。
 */
fun applyTurnErrorPartial(
    blocks: MutableList<ThreadBlock>,
    roundAssistantIdx: Int,
    partial: JSONObject?,
    fallbackModel: String,
) {
    val content = partial?.optString("content").orEmpty()
    val reasoning = partial?.optString("reasoning_content", "").orEmpty()
    if (content.isEmpty() && reasoning.isEmpty()) return
    if (roundAssistantIdx in blocks.indices) {
        val cur = blocks[roundAssistantIdx] as? ThreadBlock.Assistant
        if (cur != null) {
            blocks[roundAssistantIdx] = cur.copy(
                content = content.ifEmpty { cur.content },
                reasoning = reasoning.ifBlank { cur.reasoning },
                streaming = false,
            )
            return
        }
    }
    blocks.add(
        ThreadBlock.Assistant(
            content = content,
            reasoning = reasoning.ifBlank { null },
            reasoningMs = 0L,
            model = fallbackModel,
            streaming = false,
        ),
    )
}
