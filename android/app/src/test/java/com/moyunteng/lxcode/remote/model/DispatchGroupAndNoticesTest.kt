package com.moyunteng.lxcode.remote.model

import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.SessionCacheCodec
import com.moyunteng.lxcode.remote.net.SessionCacheEntry
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DispatchGroupAndNoticesTest {

    private fun mkDispatch(id: String, done: Boolean = false, isError: Boolean = false) =
        ThreadBlock.Dispatch(
            agentName = "调研 Agent",
            task = "调研 $id",
            conclusion = if (done) "结论 $id" else "",
            sessionId = "child-$id",
            done = done,
            isError = isError,
            dispatchId = id,
        )

    @Test
    fun `groupThreadBlocks collapses consecutive dispatches into DispatchGroup`() {
        val blocks = listOf(
            ThreadBlock.User("hi"),
            mkDispatch("d1"),
            mkDispatch("d2"),
            ThreadBlock.Assistant("done", null, 0, "m1"),
            mkDispatch("d3", done = true),
        )
        val grouped = groupThreadBlocks(blocks)
        assertEquals(4, grouped.size)
        assertTrue(grouped[0] is ThreadRenderItem.Single)
        val g1 = grouped[1] as ThreadRenderItem.DispatchGroup
        assertEquals(2, g1.blocks.size)
        assertEquals(1, g1.firstBlockIndex)
        assertTrue(grouped[2] is ThreadRenderItem.Single)
        val g2 = grouped[3] as ThreadRenderItem.DispatchGroup
        assertEquals(1, g2.blocks.size)
    }

    @Test
    fun `summarizeDispatchGroup matches desktop wording`() {
        val allRun = summarizeDispatchGroup(listOf(mkDispatch("1"), mkDispatch("2")))
        assertEquals("2 个子代理", allRun.lead)
        assertEquals("运行中", allRun.accent)
        assertTrue(allRun.running)

        val partial = summarizeDispatchGroup(listOf(mkDispatch("1", done = true), mkDispatch("2", done = false)))
        assertEquals("1/2 个子代理", partial.lead)
        assertEquals("运行中", partial.accent)

        val done = summarizeDispatchGroup(listOf(mkDispatch("1", done = true), mkDispatch("2", done = true)))
        assertEquals("2 个子代理", done.lead)
        assertEquals("已完成", done.accent)
        assertFalse(done.running)

        val failed = summarizeDispatchGroup(listOf(mkDispatch("1", done = true), mkDispatch("2", done = true, isError = true)))
        assertEquals("2 个子代理", failed.lead)
        assertEquals("1 个失败", failed.accent)
        assertTrue(failed.hasError)
    }

    @Test
    fun `isDispatchToolName recognizes both agent_dispatch and run_task`() {
        assertTrue(isDispatchToolName("agent_dispatch"))
        assertTrue(isDispatchToolName("run_task"))
        assertFalse(isDispatchToolName("share_file"))
    }

    @Test
    fun `isHiddenNotice hides system, job, and legacy facts or handoff notices`() {
        assertTrue(RealBackend.isHiddenNotice("[系统通告] [系统事实账本] xxx"))
        assertTrue(RealBackend.isHiddenNotice("[后台任务通告] go test 结束"))
        assertTrue(RealBackend.isHiddenNotice("[系统事实账本] 以下是当前会话树共享的事实账本"))
        assertTrue(RealBackend.isHiddenNotice("[系统优雅交接] 本轮即将终止"))
        assertFalse(RealBackend.isHiddenNotice("[重复调用提醒] 请勿重复调用"))
        assertFalse(RealBackend.isHiddenNotice("帮我把 [系统事实账本] 导出一下"))
    }

    @Test
    fun `SessionCacheCodec preserves Tool and Dispatch attachments and filters legacy hidden notices`() {
        val att = AttachmentMeta(path = "s1/abcd.png", name = "shot.png", size = 1234, mime = "image/png", kind = "image", caption = "截图")
        val entry = SessionCacheEntry(
            sessionId = "s1",
            blocks = listOf(
                ThreadBlock.User("[系统事实账本] 旧历史遗留"),
                ThreadBlock.Notice(label = "后台任务通告", text = "旧缓存任务通告"),
                ThreadBlock.Tool(
                    id = "t1", name = "share_file", title = "共享文件", argsSummary = "shot.png",
                    command = "", cwd = "", output = "已共享", running = false, isError = false,
                    durationMs = 10, attachments = listOf(att),
                ),
                mkDispatch("d1", done = true).copy(attachments = listOf(att)),
            ),
        )
        val encoded = SessionCacheCodec.encode(entry)
        val decoded = SessionCacheCodec.decode("s1", encoded)
        assertEquals(2, decoded.blocks.size)
        val tool = decoded.blocks[0] as ThreadBlock.Tool
        assertEquals(1, tool.attachments.size)
        assertEquals("shot.png", tool.attachments[0].name)
        val dispatch = decoded.blocks[1] as ThreadBlock.Dispatch
        assertEquals(1, dispatch.attachments.size)
        assertEquals("截图", dispatch.attachments[0].caption)
    }
}
