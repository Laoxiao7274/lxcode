package com.moyunteng.lxcode.remote.model

import com.moyunteng.lxcode.remote.net.RealBackend
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidFixesTest {

    private fun mkTool(
        id: String,
        name: String = "read_file",
        title: String = "读文件",
        summary: String = "a.go",
        running: Boolean = false,
        isError: Boolean = false,
        output: String? = "ok",
        durationMs: Long = 100L,
        attachments: List<AttachmentMeta> = emptyList(),
    ) = ThreadBlock.Tool(
        id = id,
        name = name,
        title = title,
        argsSummary = summary,
        command = "",
        cwd = "",
        output = output,
        running = running,
        isError = isError,
        durationMs = durationMs,
        attachments = attachments,
    )

    // ===== Issue A: 中间轮助手消息不丢、不覆写旧头块、中间 done 不提前置 busy=false =====

    @Test
    fun `applyTurnDoneMessage inserts intermediate text before running tools without overwriting head block`() {
        val blocks = mutableListOf<ThreadBlock>(
            ThreadBlock.User("帮我排查问题"),
            ThreadBlock.Assistant(content = "先看第一处代码", reasoning = null, reasoningMs = 0, model = "m1", streaming = false),
            mkTool("t1", running = false),
            mkTool("t2", running = true),
        )
        val round2Msg = JSONObject()
            .put("content", "第一处没问题，下面排查第二处")
            .put("model", "m1")

        // 本轮无流式 delta（roundAssistantIdx = -1），done 到达时应插入到 running 工具 t2 之前，而不是覆写索引 1 的头块
        applyTurnDoneMessage(blocks, roundAssistantIdx = -1, msg = round2Msg, fallbackModel = "m1")

        assertEquals(5, blocks.size)
        assertEquals("先看第一处代码", (blocks[1] as ThreadBlock.Assistant).content)
        assertEquals("t1", (blocks[2] as ThreadBlock.Tool).id)
        assertEquals("第一处没问题，下面排查第二处", (blocks[3] as ThreadBlock.Assistant).content)
        assertEquals("t2", (blocks[4] as ThreadBlock.Tool).id)
    }

    @Test
    fun `applyTurnDoneMessage is no-op for tool-only round with empty content`() {
        val blocks = mutableListOf<ThreadBlock>(
            ThreadBlock.Assistant(content = "开场说明", reasoning = null, reasoningMs = 50, model = "m1", streaming = false),
            mkTool("t1", running = true),
        )
        val emptyToolRound = JSONObject().put("content", "").put("model", "m2")
        applyTurnDoneMessage(blocks, roundAssistantIdx = -1, msg = emptyToolRound, fallbackModel = "m1")

        assertEquals(2, blocks.size)
        val head = blocks[0] as ThreadBlock.Assistant
        assertEquals("开场说明", head.content)
        assertEquals("m1", head.model)
    }

    @Test
    fun `isIntermediateTurnDone distinguishes tool_calls rounds from final stop`() {
        val midByReason = JSONObject().put("finish_reason", "tool_calls")
        assertTrue(isIntermediateTurnDone(midByReason))

        val midByTools = JSONObject()
            .put("finish_reason", "")
            .put("message", JSONObject().put("tool_calls", JSONArray().put(JSONObject().put("id", "c1"))))
        assertTrue(isIntermediateTurnDone(midByTools))

        val finalStop = JSONObject()
            .put("finish_reason", "stop")
            .put("message", JSONObject().put("content", "全部完成"))
        assertFalse(isIntermediateTurnDone(finalStop))
    }

    @Test
    fun `sealStreamingAssistant clears streaming flag and returns -1`() {
        val blocks = mutableListOf<ThreadBlock>(
            ThreadBlock.Assistant(content = "输出中", reasoning = null, reasoningMs = 0, model = "m1", streaming = true),
        )
        val next = sealStreamingAssistant(blocks, 0)
        assertEquals(-1, next)
        assertFalse((blocks[0] as ThreadBlock.Assistant).streaming)
    }

    // ===== Issue B: 连续工具折叠组 + 语义化人话参数摘要 =====

    @Test
    fun `groupThreadBlocks collapses 2+ consecutive tools while keeping single tools and share_file attachments inline`() {
        val att = AttachmentMeta(path = "s1/img.png", name = "img.png", kind = "image")
        val blocks = listOf(
            ThreadBlock.User("hi"),
            mkTool("t1", name = "read_file", title = "读文件"),
            mkTool("t2", name = "search", title = "搜代码"),
            mkTool("t3", name = "share_file", title = "共享文件", attachments = listOf(att)),
            mkTool("t4", name = "bash", title = "执行命令"),
            ThreadBlock.Assistant("done", null, 0, "m1"),
        )
        val grouped = groupThreadBlocks(blocks)
        assertEquals(5, grouped.size)
        assertTrue(grouped[0] is ThreadRenderItem.Single)
        val tg = grouped[1] as ThreadRenderItem.ToolGroup
        assertEquals(2, tg.blocks.size)
        assertEquals(1, tg.firstBlockIndex)
        // share_file 带附件保持独立 Single，不折叠隐藏
        assertTrue(grouped[2] is ThreadRenderItem.Single)
        assertEquals("t3", ((grouped[2] as ThreadRenderItem.Single).block as ThreadBlock.Tool).id)
        // 单个独立工具保持 Single
        assertTrue(grouped[3] is ThreadRenderItem.Single)
        assertEquals("t4", ((grouped[3] as ThreadRenderItem.Single).block as ThreadBlock.Tool).id)
        assertTrue(grouped[4] is ThreadRenderItem.Single)
    }

    @Test
    fun `summarizeToolGroup produces clear running, completed, and error summaries`() {
        val runningSummary = summarizeToolGroup(
            listOf(
                mkTool("t1", title = "读文件", summary = "a.go", running = false),
                mkTool("t2", title = "搜代码", summary = "「effort」", running = true),
            ),
        )
        assertTrue(runningSummary.running)
        assertEquals("正在搜代码 · 「effort」", runningSummary.headline)

        val doneSummary = summarizeToolGroup(
            listOf(
                mkTool("t1", title = "读文件", durationMs = 200),
                mkTool("t2", title = "读文件", durationMs = 300),
                mkTool("t3", title = "改文件", durationMs = 500),
            ),
        )
        assertFalse(doneSummary.running)
        assertEquals("已执行 3 步 · 读文件 ×2、改文件", doneSummary.headline)
        assertEquals(1000L, doneSummary.totalDurationMs)
        assertNull(doneSummary.firstErrorPreview)

        val errSummary = summarizeToolGroup(
            listOf(
                mkTool("t1", title = "读文件"),
                mkTool("t2", title = "执行命令", isError = true, output = "exit status 1\ncompile error"),
            ),
        )
        assertEquals(1, errSummary.errorCount)
        assertEquals("已执行 2 步 · 1 步出错（执行命令）", errSummary.headline)
        assertEquals("执行命令：exit status 1", errSummary.firstErrorPreview)
    }

    @Test
    fun `formatToolSummary extracts deterministic human-readable targets instead of random HashMap keys`() {
        val readSummary = RealBackend.formatToolSummary(
            "read_file",
            """{"limit":80,"offset":20,"path":"internal/agent/compaction.go"}""",
        )
        assertEquals("internal/agent/compaction.go · L20-99", readSummary)

        val editSummary = RealBackend.formatToolSummary(
            "edit",
            """{"new_string":"a\nb\nc","old_string":"x","path":"android/app/RealBackend.kt"}""",
        )
        assertEquals("android/app/RealBackend.kt (+3/-1)", editSummary)

        val searchSummary = RealBackend.formatToolSummary(
            "search",
            """{"case_sensitive":false,"pattern":"WithEffort","path":"internal/agent"}""",
        )
        assertEquals("「WithEffort」 · internal/agent", searchSummary)

        assertEquals("代码地图", RealBackend.toolTitle("repo_map"))
        assertEquals("代码符号", RealBackend.toolTitle("code_intel"))
        assertEquals("长期记忆", RealBackend.toolTitle("memory"))
    }

    // ===== Issue C: 模型查找兼容 provider::id 与存量纯 id =====

    @Test
    fun `findModelByKey matches exact composite key and falls back to pure modelId`() {
        val models = listOf(
            ModelMeta(id = "myapi::claude-opus-4-6", modelId = "claude-opus-4-6", provider = "myapi", name = "Opus", desc = "", efforts = EFFORT_IDS),
            ModelMeta(id = "gpt-5", modelId = "gpt-5", provider = "", name = "GPT-5", desc = "", efforts = EFFORT_IDS),
        )
        assertNotNull(findModelByKey(models, "myapi::claude-opus-4-6"))
        val byPure = findModelByKey(models, "claude-opus-4-6")
        assertNotNull(byPure)
        assertEquals(EFFORT_IDS, byPure!!.efforts)
        assertNull(findModelByKey(models, "nonexistent"))
    }

    // ===== Issue D: 主机地址归一化用于检测切换电脑 =====

    @Test
    fun `normalizeHostKey normalizes casing, whitespace, and trailing slashes`() {
        assertEquals(
            RealBackend.normalizeHostKey("wss://home.frp.example:12345/"),
            RealBackend.normalizeHostKey("  WSS://Home.FRP.Example:12345  "),
        )
        assertFalse(
            RealBackend.normalizeHostKey("192.168.1.10:7789") == RealBackend.normalizeHostKey("192.168.1.20:7789"),
        )
    }
}
