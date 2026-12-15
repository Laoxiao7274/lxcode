// 助手模式页（助手域 UI —— 直达最近会话的工作台形态）：
//   AssistantScreen           = 默认直接进入最近一条助手对话（无中间列表跳转）；
//                               顶栏左侧为「当前对话标题 ▾」会话切换胶囊（拉起底部抽屉
//                               AppSheet.AssistantSessions），右侧常驻「＋ 新对话」与设置入口；
//                               空对话/首次进入时展示问候 HeroCard + 快捷提问胶囊，底部输入区随时可发；
//   AssistantSessionsSheetBody = 底部会话切换抽屉（顶置「＋ 开启新对话」+ 历史会话列表 +
//                               当前态高亮 + 行内重命名/归档操作）。
//
// 域纪律：本页一切数据/操作走 RealBackend.asst 与 assistant.* 方法，不碰主域
// 的 currentSessionId/blocks——两域的状态桶互不污染（见 RealBackend 助手域注释）。
package com.moyunteng.lxcode.remote.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.DragInteraction
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Description
import androidx.compose.material.icons.filled.MoreHoriz
import androidx.compose.material.icons.filled.Stop
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxButton
import com.moyunteng.lxcode.design.component.LxButtonSize
import com.moyunteng.lxcode.design.component.LxButtonVariant
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.component.LxTextField
import com.moyunteng.lxcode.design.motion.LxEnterSpec
import com.moyunteng.lxcode.design.motion.LxStagger
import com.moyunteng.lxcode.design.motion.lxEnter
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.design.token.LxVariant
import com.moyunteng.lxcode.remote.model.EFFORT_IDS
import com.moyunteng.lxcode.remote.model.SessionMeta
import com.moyunteng.lxcode.remote.model.ThreadRenderItem
import com.moyunteng.lxcode.remote.model.groupThreadBlocks
import com.moyunteng.lxcode.remote.model.ThreadBlock
import com.moyunteng.lxcode.remote.model.effortLabel
import com.moyunteng.lxcode.remote.model.findModelByKey
import com.moyunteng.lxcode.remote.model.modelDisplayLabel
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.RealPhase
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged

/** 问候语（按时段：早上好/下午好/晚上好/夜深了）。 */
private fun heroGreeting(): String {
    val h = java.time.LocalTime.now().hour
    return when {
        h < 6 -> "夜深了"
        h < 12 -> "早上好"
        h < 18 -> "下午好"
        else -> "晚上好"
    }
}

/** hero 副行：日期 + 运行中任务数。 */
private fun heroSub(runningCount: Int): String {
    val date = java.time.LocalDate.now().let {
        "${it.monthValue} 月 ${it.dayOfMonth} 日"
    }
    return "$date · $runningCount 项任务进行中"
}

private val ASSISTANT_QUICK_PROMPTS = listOf(
    "整理今日重点" to "帮我整理今天的工作重点",
    "润色周报" to "帮我润色一封项目进度周报",
    "会议纪要" to "总结刚才的会议纪要",
)

// ===== 助手主工作台（默认直达最近会话，顶栏切换会话抽屉 + 一键新对话）=====

@Composable
fun AssistantScreen(
    state: AppState,
    initialSessionId: String? = null,
) {
    // 子会话临时视图：仅在确属助手域子会话时接管，避免主域/助手域互相遮挡
    if (state.real.viewChildSessionId != null && state.real.childViewIsAssistant) {
        ChildThreadView(state)
        return
    }

    val real = state.real
    val asst = real.asst
    val running = asst.busy || (asst.currentId.isNotEmpty() && asst.isRunning(asst.currentId))
    val pendingConfirm = asst.confirm

    // 进页或连接恢复时拉取助手历史列表
    LaunchedEffect(real.connected) {
        if (real.connected) real.refreshAssistantSessions()
    }

    // 若指定了目标会话 id（如深链或兼容路由），优先打开该会话
    LaunchedEffect(initialSessionId) {
        if (!initialSessionId.isNullOrBlank() && initialSessionId != asst.currentId) {
            real.openAssistantSession(initialSessionId)
        }
    }

    // 默认直达最近一条会话：仅在当前尚未选中任何会话且列表非空时自动打开第一条
    val latestSessionId = asst.sessions.firstOrNull()?.id
    LaunchedEffect(latestSessionId, asst.currentId, initialSessionId) {
        if (initialSessionId.isNullOrBlank() && asst.currentId.isBlank() && !latestSessionId.isNullOrBlank()) {
            real.openAssistantSession(latestSessionId)
        }
    }

    // 返回键拦截：重命名弹窗开着时先关弹窗
    LaunchedEffect(state.renamingAssistantSession) {
        state.backInterceptor =
            if (state.renamingAssistantSession != null) {
                {
                    state.renamingAssistantSession = null
                    true
                }
            } else {
                null
            }
    }
    DisposableEffect(Unit) {
        onDispose { state.backInterceptor = null }
    }

    val activeId = asst.currentId
    val activeSession = asst.sessions.firstOrNull { it.id == activeId }
    val headerTitle = activeSession?.title?.takeIf { it.isNotBlank() }
        ?: if (activeId.isNotBlank()) "新对话" else "助手"

    fun startFreshAssistantChat() {
        if (asst.currentId.isNotBlank() && asst.blocks.isEmpty() && !asst.busy && !real.asstHistoryLoading) {
            state.showToast("当前已是新对话")
            return
        }
        real.assistantNew {
            state.showToast("已开启新对话")
        }
    }

    // ===== 滚到底（照 ThreadScreen 的三时机 + sticky-follow；按 activeId 隔离，切助手会话重置贴底）=====
    val listState = rememberLazyListState()
    val historyVersion = asst.historyVersion
    val imeHeight = WindowInsets.ime.getBottom(LocalDensity.current)
    var sticky by remember(activeId) { mutableStateOf(true) }

    val grouped by remember(asst) {
        derivedStateOf { groupThreadBlocks(threadBlocksWithDaySeps(asst.blocks)) }
    }

    fun lastBlockItemIndex(): Int {
        val total = listState.layoutInfo.totalItemsCount
        if (total > 0) return total - 1
        var i = grouped.size - 1
        if (pendingConfirm != null) i++
        return i.coerceAtLeast(0)
    }

    fun bottomAligned(): Boolean {
        val info = listState.layoutInfo
        if (info.visibleItemsInfo.isEmpty()) return true
        val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() } ?: return false
        return last.offset + last.size <= info.viewportEndOffset - info.afterContentPadding
    }

    LaunchedEffect(listState) {
        listState.interactionSource.interactions.collect { interaction ->
            when (interaction) {
                is DragInteraction.Start -> if (!bottomAligned()) sticky = false
                is DragInteraction.Stop, is DragInteraction.Cancel -> sticky = bottomAligned()
            }
        }
    }

    suspend fun snapToBottom(recheckDelayMs: Long = 0) {
        val count = asst.blocks.size
        if (count <= 0) return
        listState.scrollToItem(lastBlockItemIndex())
        suspend fun converge() {
            repeat(6) {
                withFrameNanos { }
                if (!listState.canScrollForward) return
                val info = listState.layoutInfo
                val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() }
                val delta = last?.let {
                    it.offset + it.size - (info.viewportEndOffset - info.afterContentPadding)
                } ?: 0
                if (delta > 0) listState.scrollBy(delta.toFloat())
                else listState.scrollBy(1_000_000f)
            }
        }
        converge()
        if (recheckDelayMs > 0) {
            delay(recheckDelayMs)
            if (sticky) converge()
        }
    }

    LaunchedEffect(historyVersion, activeId) {
        if (historyVersion > 0 && asst.blocks.isNotEmpty()) {
            snapToBottom(recheckDelayMs = 400)
            sticky = true
        }
    }
    LaunchedEffect(asst.blocks.size) {
        if (asst.blocks.isNotEmpty() && sticky) {
            snapToBottom()
            sticky = true
        }
    }
    LaunchedEffect(pendingConfirm) {
        if (asst.blocks.isNotEmpty() && sticky) {
            snapToBottom(recheckDelayMs = 400)
            sticky = true
        }
    }
    LaunchedEffect(running, asst.streamVersion, asst.blocks.size) {
        if (!running || !sticky) return@LaunchedEffect
        repeat(4) {
            withFrameNanos { }
            if (!sticky || !listState.canScrollForward) return@LaunchedEffect
            val info = listState.layoutInfo
            val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() }
            val delta = last?.let {
                it.offset + it.size - (info.viewportEndOffset - info.afterContentPadding)
            } ?: 0
            if (delta > 0) listState.scrollBy(delta.toFloat()) else return@LaunchedEffect
        }
    }
    LaunchedEffect(imeHeight) {
        if (imeHeight > 0 && asst.blocks.isNotEmpty() && sticky) {
            snapToBottom()
            sticky = true
        }
    }

    // 输入区高度量测
    var composerHeightDp by remember { mutableStateOf(0.dp) }
    val density = LocalDensity.current

    // ===== 向上翻页（assistant.history before_seq 分页）=====
    val earlierVersion = asst.earlierVersion
    var prePagingFirstIndex by remember { mutableStateOf(0) }
    var prePagingFirstOffset by remember { mutableStateOf(0) }
    var prePagingBlockCount by remember { mutableStateOf(0) }
    var pendingScrollCompensation by remember { mutableStateOf(false) }

    LaunchedEffect(listState) {
        snapshotFlow { listState.firstVisibleItemIndex to listState.firstVisibleItemScrollOffset }
            .distinctUntilChanged()
            .collect { (index, offset) ->
                if (index <= 1 && asst.hasMoreHistory && !asst.loadingEarlier &&
                    asst.oldestLoadedSeq > 0 && asst.blocks.isNotEmpty()
                ) {
                    prePagingFirstIndex = index
                    prePagingFirstOffset = offset
                    prePagingBlockCount = grouped.size
                    pendingScrollCompensation = true
                    real.loadAssistantEarlier()
                }
            }
    }
    LaunchedEffect(earlierVersion) {
        if (!pendingScrollCompensation) return@LaunchedEffect
        pendingScrollCompensation = false
        val inserted = grouped.size - prePagingBlockCount
        if (inserted <= 0) return@LaunchedEffect
        val targetIndex = prePagingFirstIndex + inserted
        repeat(8) {
            withFrameNanos { }
            val info = listState.layoutInfo
            if (info.visibleItemsInfo.isEmpty()) return@LaunchedEffect
            val target = info.visibleItemsInfo.firstOrNull { it.index == targetIndex }
            if (target != null) {
                val delta = target.offset - prePagingFirstOffset
                if (delta != 0) listState.scrollBy(delta.toFloat())
                return@LaunchedEffect
            }
            listState.scrollToItem(targetIndex, prePagingFirstOffset)
        }
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        // 顶栏：左侧「当前会话切换胶囊（点按展开历史抽屉）」+ 右侧「＋ 新对话」+ 设置
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(start = 12.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                Modifier
                    .weight(1f)
                    .height(38.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.Border, RoundedCornerShape(12.dp))
                    .clickable {
                        if (real.connected) real.refreshAssistantSessions()
                        state.openAppSheet(AppSheet.AssistantSessions)
                    }
                    .padding(horizontal = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                if (running) {
                    LxStatusDot(status = LxStatus.Run, size = 7.dp)
                } else {
                    Icon(
                        imageVector = LxIcons.Bulb,
                        contentDescription = null,
                        tint = Lx.colors.Accent,
                        modifier = Modifier.size(16.dp),
                    )
                }
                Text(
                    text = headerTitle,
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.Bold,
                    ),
                    color = Lx.colors.Fg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (asst.sessions.size > 1) {
                    Text(
                        text = "${asst.sessions.size}",
                        style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.5.sp),
                        color = Lx.colors.FgFaint,
                    )
                }
                Icon(
                    imageVector = LxIcons.ChevronDown,
                    contentDescription = "切换会话",
                    tint = Lx.colors.FgMuted,
                    modifier = Modifier.size(14.dp),
                )
            }

            if (pendingConfirm != null) {
                Icon(
                    imageVector = LxIcons.Warning,
                    contentDescription = "等待确认",
                    tint = Lx.colors.Amber,
                    modifier = Modifier.size(17.dp),
                )
            }

            // 常驻一键新建对话按钮
            Row(
                Modifier
                    .height(36.dp)
                    .clip(RoundedCornerShape(11.dp))
                    .background(Lx.colors.AccentSoft)
                    .border(1.dp, Lx.colors.Accent.copy(alpha = 0.25f), RoundedCornerShape(11.dp))
                    .clickable { startFreshAssistantChat() }
                    .padding(horizontal = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(
                    imageVector = LxIcons.Plus,
                    contentDescription = "新对话",
                    tint = Lx.colors.Accent,
                    modifier = Modifier.size(14.dp),
                )
                Text(
                    text = "新对话",
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = Lx.colors.Accent,
                    maxLines = 1,
                )
            }

            LxIconButton(onClick = { state.navigate(Route.Settings) }) {
                Icon(
                    imageVector = LxIcons.Settings,
                    contentDescription = "设置",
                    tint = Lx.colors.FgMuted,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        // 断线/重连横幅
        if (real.phase == RealPhase.Failed || real.reconnecting || real.pairingInvalid) {
            Box(Modifier.padding(start = 14.dp, end = 14.dp, bottom = 8.dp)) {
                BackendDownBar(
                    down = real.phase == RealPhase.Failed,
                    reconnecting = real.reconnecting,
                    onRetry = { real.retry(state.realAddr, state.realToken) },
                    message = real.phaseMessage ?: "后端已断开：请检查电脑端 lxcode 是否在运行",
                    pairingInvalid = real.pairingInvalid,
                    onRepair = { state.navigate(Route.Pairing) },
                )
            }
        }

        // 消息流 + 底部输入区
        val streamKey = activeId.ifBlank { "empty" }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            LaunchedEffect(composerHeightDp) {
                if (composerHeightDp > 0.dp && asst.blocks.isNotEmpty() && sticky) snapToBottom()
            }
            LazyColumn(
                Modifier
                    .fillMaxSize()
                    .padding(horizontal = Lx.space.s16),
                state = listState,
                contentPadding = PaddingValues(top = Lx.space.s8, bottom = composerHeightDp),
                verticalArrangement = Arrangement.Top,
            ) {
                // 历史装载中
                if (real.asstHistoryLoading && asst.blocks.isEmpty()) {
                    item(key = "$streamKey:loading") {
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .padding(vertical = Lx.space.s16),
                            horizontalArrangement = Arrangement.Center,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            TypingDots(dotSize = 5.dp, gap = 3.dp)
                            Text(
                                text = "正在加载最近对话…",
                                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                                color = Lx.colors.FgMuted,
                                modifier = Modifier.padding(start = Lx.space.s4),
                            )
                        }
                    }
                }

                // 空对话 / 首次进入欢迎态（HeroCard + 一键快捷提问，不额外跳转页面）
                if (!real.asstHistoryLoading && asst.blocks.isEmpty() && pendingConfirm == null) {
                    item(key = "$streamKey:welcome") {
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .padding(top = 6.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            HeroCard(
                                greeting = heroGreeting(),
                                sub = heroSub(asst.sessions.count { it.running || asst.isRunning(it.id) }),
                                gradientStop = when (state.themeVariant) {
                                    LxVariant.B -> 0.58f
                                    LxVariant.C -> 0.62f
                                    else -> 1f
                                },
                                quickPrompts = ASSISTANT_QUICK_PROMPTS,
                                onQuickPrompt = { prompt ->
                                    val mId = asst.pickedModelId.ifBlank { real.defaultModelId }
                                    val opts = findModelByKey(real.allModels, mId)?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                                    val eff = if (opts.isNotEmpty()) {
                                        if (real.asst.sessionEffort in opts) real.asst.sessionEffort else opts.last()
                                    } else ""
                                    real.assistantSend(prompt, eff)
                                },
                            )
                            Text(
                                text = "点左上角标题可随时切换历史对话，或直接在下方发消息开始",
                                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                                color = Lx.colors.FgFaint,
                                textAlign = TextAlign.Center,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 8.dp),
                            )
                        }
                    }
                }

                // 头部：分页状态行
                item(key = "$streamKey:header") {
                    when {
                        asst.loadingEarlier -> Row(
                            Modifier.fillMaxWidth().padding(vertical = Lx.space.s4),
                            horizontalArrangement = Arrangement.Center,
                        ) {
                            TypingDots(dotSize = 5.dp, gap = 3.dp)
                            Text(
                                text = "加载更早的历史…",
                                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                                color = Lx.colors.FgMuted,
                                modifier = Modifier.padding(start = Lx.space.s4),
                            )
                        }
                        asst.loadEarlierError != null -> Row(
                            Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.Center,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = "更早的历史加载失败",
                                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                                color = Lx.colors.FgMuted,
                            )
                            Text(
                                text = "重试",
                                style = Lx.type.BodySmall.copy(
                                    fontSize = Lx.type.Size11_5,
                                    fontWeight = FontWeight.Medium,
                                    textDecoration = androidx.compose.ui.text.style.TextDecoration.Underline,
                                ),
                                color = Lx.colors.Fg,
                                modifier = Modifier
                                    .padding(start = Lx.space.s4)
                                    .clickable { real.loadAssistantEarlier() },
                            )
                        }
                        !asst.hasMoreHistory && asst.oldestLoadedSeq > 0 -> Text(
                            text = "已加载全部历史",
                            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                            color = Lx.colors.FgMuted,
                            modifier = Modifier.fillMaxWidth().padding(vertical = Lx.space.s2),
                            textAlign = TextAlign.Center,
                        )
                    }
                }

                val items: List<ThreadRenderItem> = grouped
                itemsIndexed(items, key = { _, it -> "$streamKey:${it.stableKeySuffix}" }) { i, item ->
                    Box(
                        Modifier
                            .padding(top = threadRenderItemTopGap(items, i))
                            .lxEnter(
                                spec = LxEnterSpec.BlockIn,
                                delayMillis = if (items.size <= STAGGER_BLOCK_LIMIT) {
                                    LxStagger.delayMillis(items.size, i)
                                } else {
                                    0
                                },
                                key = i,
                            ),
                    ) {
                        when (item) {
                            is ThreadRenderItem.DispatchGroup -> DispatchGroupRow(
                                state = state,
                                blocks = item.blocks,
                                onOpenChild = { childId, agentName, task ->
                                    real.openAssistantChildSession(
                                        childId,
                                        title = "$agentName · ${task.take(24)}",
                                    )
                                },
                            )
                            is ThreadRenderItem.ToolGroup -> ToolGroupRow(
                                state = state,
                                blocks = item.blocks,
                            )
                            is ThreadRenderItem.Single -> ThreadBlockView(
                                state,
                                item.block,
                                busy = running,
                                stableKey = "$streamKey:${item.blockIndex}",
                                onOpenChild = { childId, agentName, task ->
                                    real.openAssistantChildSession(
                                        childId,
                                        title = "$agentName · ${task.take(24)}",
                                    )
                                },
                            )
                        }
                    }
                }

                if (pendingConfirm != null) {
                    item(key = "$streamKey:confirm") {
                        Box(Modifier.padding(top = 14.dp)) {
                            val c = pendingConfirm
                            if (c.isAsk) {
                                AskCard(
                                    confirm = c,
                                    onAnswer = { answer ->
                                        real.resolveAssistantConfirm(allow = answer.isNotEmpty(), answer = answer)
                                    },
                                )
                            } else {
                                ConfirmCard(
                                    confirm = c,
                                    onAllow = { real.resolveAssistantConfirm(allow = true) },
                                    onDeny = { real.resolveAssistantConfirm(allow = false) },
                                    terminal = {
                                        TerminalBlock(
                                            command = RealBackend.argsCommand(c.arguments).ifBlank { c.arguments },
                                            cwd = RealBackend.argsCwd(c.arguments).ifBlank { null },
                                        )
                                    },
                                )
                            }
                        }
                    }
                }
                if (running && asst.streamVersion > 0) {
                    item(key = "$streamKey:typing") {
                        TypingIndicator(
                            modifier = Modifier.padding(start = Lx.space.s4, top = 14.dp),
                        )
                    }
                }
            }

            // 底部输入区（scrim + AssistantComposer）
            Column(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .onSizeChanged { composerHeightDp = with(density) { it.height.toDp() } }
                    .background(
                        Brush.verticalGradient(
                            colorStops = arrayOf(
                                0f to Color.Transparent,
                                0.24f to Lx.colors.Bg,
                                1f to Lx.colors.Bg,
                            ),
                        ),
                    ),
            ) {
                Spacer(Modifier.size(32.dp))
                if (running && asst.streamVersion == 0) {
                    val context = LocalContext.current
                    Row(
                        Modifier
                            .padding(horizontal = Lx.space.s12, vertical = Lx.space.s4)
                            .clip(Lx.radius.PillShape)
                            .background(Lx.colors.BorderSoft)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                            ) {
                                real.assistantCancel { ok, msg ->
                                    if (!ok) {
                                        android.widget.Toast.makeText(
                                            context,
                                            "停止失败${if (msg.isNotBlank()) "：$msg" else ""}",
                                            android.widget.Toast.LENGTH_SHORT,
                                        ).show()
                                    }
                                }
                            }
                            .padding(horizontal = Lx.space.s8, vertical = Lx.space.s4),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
                    ) {
                        Icon(
                            imageVector = Icons.Filled.Stop,
                            contentDescription = "停止",
                            tint = Lx.colors.Danger,
                            modifier = Modifier.size(12.dp),
                        )
                        TypingDots(dotSize = 5.dp, gap = 3.dp)
                        Text(
                            text = "生成中 · 点按停止",
                            style = Lx.type.BodySmall.copy(
                                fontSize = Lx.type.Size11_5,
                                fontWeight = FontWeight.Medium,
                            ),
                            color = Lx.colors.FgMuted,
                        )
                    }
                }
                Box(
                    Modifier
                        .fillMaxWidth()
                        .padding(horizontal = Lx.space.s12),
                ) {
                    AssistantComposer(state)
                }
            }
        }
    }

    // 重命名弹窗（从底部会话抽屉触发）
    state.renamingAssistantSession?.let { target ->
        var draft by remember(target.id) { mutableStateOf(target.title) }
        AlertDialog(
            onDismissRequest = { state.renamingAssistantSession = null },
            containerColor = Lx.colors.Surface,
            title = {
                Text(
                    text = "重命名助手对话",
                    style = Lx.type.ListTitle.copy(fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.Fg,
                )
            },
            text = {
                LxTextField(
                    value = draft,
                    onValueChange = { draft = it },
                    placeholder = "对话标题",
                )
            },
            confirmButton = {
                LxButton(
                    text = "保存",
                    onClick = {
                        val title = draft.trim()
                        if (title.isNotEmpty()) {
                            real.renameAssistantSession(target.id, title)
                        }
                        state.renamingAssistantSession = null
                    },
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Medium,
                )
            },
            dismissButton = {
                LxButton(
                    text = "取消",
                    onClick = { state.renamingAssistantSession = null },
                    variant = LxButtonVariant.Secondary,
                    size = LxButtonSize.Medium,
                )
            },
        )
    }
}

// ===== 助手会话切换抽屉（AppSheet.AssistantSessions）=====

@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun AssistantSessionsSheetBody(state: AppState) {
    val real = state.real
    val asst = real.asst
    var menuFor by remember { mutableStateOf<SessionMeta?>(null) }

    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // 顶部一键开启新对话条
        Row(
            Modifier
                .fillMaxWidth()
                .height(44.dp)
                .clip(RoundedCornerShape(13.dp))
                .background(Lx.colors.AccentSoft)
                .border(1.dp, Lx.colors.Accent.copy(alpha = 0.28f), RoundedCornerShape(13.dp))
                .clickable {
                    state.closeAppSheet()
                    if (asst.currentId.isNotBlank() && asst.blocks.isEmpty() && !asst.busy && !real.asstHistoryLoading) {
                        state.showToast("当前已是新对话")
                    } else {
                        real.assistantNew { state.showToast("已开启新对话") }
                    }
                }
                .padding(horizontal = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                imageVector = LxIcons.Plus,
                contentDescription = null,
                tint = Lx.colors.Accent,
                modifier = Modifier.size(16.dp),
            )
            Text(
                text = "开启新对话",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.5.sp, fontWeight = FontWeight.Bold),
                color = Lx.colors.Accent,
            )
        }

        val sessions = asst.sessions
        if (sessions.isEmpty()) {
            Text(
                text = "暂无历史对话，点上方开启新对话或直接发消息开始",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp),
                color = Lx.colors.FgMuted,
                textAlign = TextAlign.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 22.dp),
            )
        } else {
            LazyColumn(
                Modifier
                    .fillMaxWidth()
                    .heightIn(max = 400.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = PaddingValues(bottom = 12.dp),
            ) {
                items(sessions, key = { it.id }) { s ->
                    val isCurrent = s.id == asst.currentId
                    val isRunning = s.running || asst.isRunning(s.id)
                    val shape = RoundedCornerShape(13.dp)
                    Box {
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clip(shape)
                                .background(if (isCurrent) Lx.colors.AccentSoft else Lx.colors.Bg)
                                .border(
                                    1.dp,
                                    if (isCurrent) Lx.colors.Accent.copy(alpha = 0.55f) else Lx.colors.Border,
                                    shape,
                                )
                                .combinedClickable(
                                    onClick = {
                                        state.closeAppSheet()
                                        if (s.id != asst.currentId) {
                                            real.openAssistantSession(s.id)
                                        }
                                    },
                                    onLongClick = { menuFor = s },
                                )
                                .padding(start = 12.dp, end = 6.dp, top = 10.dp, bottom = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Box(
                                Modifier.size(22.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                when {
                                    isRunning -> LxStatusDot(status = LxStatus.Run, size = 8.dp)
                                    isCurrent -> Icon(
                                        imageVector = LxIcons.Check,
                                        contentDescription = "当前",
                                        tint = Lx.colors.Accent,
                                        modifier = Modifier.size(16.dp),
                                    )
                                    else -> Icon(
                                        imageVector = LxIcons.Chat,
                                        contentDescription = null,
                                        tint = Lx.colors.FgFaint,
                                        modifier = Modifier.size(15.dp),
                                    )
                                }
                            }
                            Column(
                                Modifier.weight(1f),
                                verticalArrangement = Arrangement.spacedBy(3.dp),
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    Text(
                                        text = s.title.ifBlank { "未命名对话" },
                                        style = TextStyle(
                                            fontFamily = Lx.type.Sans,
                                            fontSize = 13.5.sp,
                                            fontWeight = if (isCurrent) FontWeight.Bold else FontWeight.SemiBold,
                                        ),
                                        color = Lx.colors.Fg,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f, fill = false),
                                    )
                                    if (isCurrent) {
                                        LxPill("当前", variant = LxPillVariant.Success)
                                    }
                                }
                                Text(
                                    text = buildString {
                                        if (isRunning) append("运行中 · ")
                                        append(s.updatedAt.ifBlank { "刚刚" })
                                    },
                                    style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp),
                                    color = if (isRunning) Lx.colors.Amber else Lx.colors.FgFaint,
                                    maxLines = 1,
                                )
                            }
                            LxIconButton(onClick = { menuFor = s }) {
                                Icon(
                                    imageVector = Icons.Filled.MoreHoriz,
                                    contentDescription = "更多操作",
                                    tint = Lx.colors.FgMuted,
                                    modifier = Modifier.size(18.dp),
                                )
                            }
                        }
                        AnchorMenu(expanded = menuFor?.id == s.id, onDismiss = { menuFor = null }) {
                            SessionOpsMenu(
                                onRename = {
                                    menuFor = null
                                    state.closeAppSheet()
                                    state.renamingAssistantSession = s
                                },
                                onArchive = {
                                    menuFor = null
                                    val wasCurrent = s.id == asst.currentId
                                    val nextFallback = asst.sessions.firstOrNull { it.id != s.id }
                                    real.archiveAssistantSession(s.id, archived = true)
                                    if (wasCurrent) {
                                        if (nextFallback != null) {
                                            real.openAssistantSession(nextFallback.id)
                                        } else {
                                            asst.switchTo("")
                                        }
                                    }
                                    state.showToast("已归档对话")
                                },
                                onDelete = {
                                    menuFor = null
                                    state.closeAppSheet()
                                    state.deletingAssistantSession = s
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}


// ===== 助手输入区（Composer 瘦身版）=====

/**
 * 助手输入卡片：白卡形态与主域 Composer 同源（同一套 ring/圆角/内距），裁掉两块
 * 助手域用不上的能力：
 *  * 斜杠面板；
 *  * 多条队列编辑（发送缓冲区已接入，2026-12——最小安卓版：单条 queuedText，
 *    **key(asst.currentId)**：无 key 的 remember 是全局单值，切会话后撤销回填会把
 *    A 排队的那条注进 B 的输入框（主域同款实锤 bug 的教训）；busy 时「排队发送」
 *    按钮（发送钮保持停止语义，两个动作不共用控件，对齐主域 Composer.kt）；
 *    busy true→false 边沿自动 real.assistantSend（LaunchedEffect）；排队条 + 撤销
 *    （撤销 = 文本回填输入框，对齐桌面端 handleQueueEdit）。**附件不入队**——
 *    队列是单条纯文本，排队时暂存区挂着附件会提示「附件不随排队消息发送」。
 * 附件（批次 1 补齐）：图片 + 文件两个入口与主域 Composer 同款；文件暂存
 * （real.pendingFiles）与预览（PendingFileCard）复用主域同一套，随 assistant.send
 * 上 wire（files 与 images 同款 base64 形态）。
 * 保留：模型药丸（assistant.model 会话级切）/ effort 二级面板 / 审批档药丸
 * （assistant.approval）/ 上下文环 / 统计胶囊 / 发送钮（busy = 停止语义）。
 */
@Composable
private fun AssistantComposer(state: AppState) {
    val real = state.real
    val asst = real.asst
    val busy = asst.busy || (asst.currentId.isNotEmpty() && asst.isRunning(asst.currentId))
    var text by remember(asst.currentId) { mutableStateOf("") }
    // 发送缓冲区（单条）：key(asst.currentId) 见上注。
    var queuedText by remember(asst.currentId) { mutableStateOf<String?>(null) }
    val context = LocalContext.current
    fun toast(msg: String) = android.widget.Toast.makeText(context, msg, android.widget.Toast.LENGTH_SHORT).show()

    // Composer 弹层统一收口成**应用级 bottom sheet 单槽**（2026-12 用户拍板：
    // 与主域 Composer 同一条提升——本组合只写 state.openAppSheet；挂载点与返回键
    // 收口都在 AppRoot）。effort 视图 = state.assistantEffort（提升到 AppState）。
    // 附件（2026-12 助手附件，本次补齐文件入口）：图片走 PickVisualMedia（Photo
    // Picker，免存储权限）、文件走 OpenMultipleDocuments（SAF，免权限）——与主域
    // Composer 同一套入口；读入暂存与预览复用主域同一套（real.pendingImages /
    // real.pendingFiles / attachNotice / PendingImageThumb / PendingFileCard），
    // 随 assistant.send 上 wire（见 RealBackend.assistantSend——base64 形态，手机与
    // 后端不同机，path 形态不适用）。
    val imagePicker = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(maxItems = 4)) { uris ->
        if (uris.isNotEmpty()) {
            real.addPendingImages(
                uris.map { uri ->
                    val mime = context.contentResolver.getType(uri) ?: "image/jpeg"
                    uri to mime
                },
            )
        }
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) real.addPendingFiles(uris)
    }

    // 模型/effort 投影（与主域 Composer 同一条口径，数据源换 asst 桶）
    val asstModelId = asst.pickedModelId.ifBlank { real.defaultModelId }
    val currentModel = findModelByKey(real.allModels, asstModelId)
    val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
    val effort = real.asst.sessionEffort
    val effortId = if (effort in effortOptions) effort else effortOptions.lastOrNull() ?: ""
    val sendEffort = if (effortOptions.isNotEmpty()) effortId else ""
    val effortDim = if (effortOptions.isNotEmpty()) {
        val lbl = when (effortId) {
            "minimal" -> "极速"
            "low" -> "轻度"
            "medium" -> "中度"
            "high" -> "深度"
            else -> effortLabel(effortId)
        }
        " · $lbl"
    } else null
    LaunchedEffect(busy) {
        if (!busy && queuedText != null) {
            val t = queuedText!!
            queuedText = null
            if (t.isNotBlank()) real.assistantSend(t, sendEffort)
        }
    }
    val approvalLabel = when (asst.approval) {
        "auto" -> "自动执行"
        "strict" -> "严格审批"
        else -> "高危确认"
    }

    Column(Modifier.fillMaxWidth().padding(bottom = 14.dp)) {
        // ===== 附件预览行（对齐主域 Composer 的 .att-preview 区：卡外、有暂存或有提示才渲染）=====
        if (real.pendingImages.isNotEmpty() || real.pendingFiles.isNotEmpty() || real.attachNotice != null) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, bottom = 8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                real.attachNotice?.let { notice ->
                    Text(
                        text = notice,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                        color = Lx.colors.FgMuted,
                    )
                }
                if (real.pendingImages.isNotEmpty()) {
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        real.pendingImages.forEach { im ->
                            PendingImageThumb(
                                image = im,
                                urlOf = { real.attachmentURL(it) },
                                onRemove = { real.removePendingImage(im.id) },
                            )
                        }
                    }
                }
                // 文件暂存卡（主域 Composer 的 pendingFiles 同款——240×64 卡 + 移除钮）
                if (real.pendingFiles.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        real.pendingFiles.forEach { f ->
                            PendingFileCard(
                                name = f.name,
                                sub = fileSub(f.size, f.mime),
                                onRemove = { real.removePendingFile(f.id) },
                            )
                        }
                    }
                }
            }
        }
        val input = remember { MutableInteractionSource() }
        val focused by input.collectIsFocusedAsState()
        val ringColor by com.moyunteng.lxcode.design.motion.lxAnimateColor(
            target = if (focused) Lx.colors.Accent else Lx.colors.BorderStrong,
            durationMillis = 180,
        )
        val haloAlpha by androidx.compose.animation.core.animateFloatAsState(
            targetValue = if (focused) 0.18f else 0f,
            animationSpec = androidx.compose.animation.core.tween(180),
            label = "assistant-halo",
        )
        val haloColor = Lx.colors.Ring
        Column(
            Modifier
                .fillMaxWidth()
                .drawHalo(haloAlpha, haloColor, 18.dp)
                .shadow(
                    elevation = 3.dp,
                    shape = ComposerCardShape,
                    clip = false,
                    spotColor = Lx.shadow.Card.copy(alpha = 0.06f),
                )
                .clip(ComposerCardShape)
                .background(Lx.colors.Surface)
                .border(width = 1.dp, color = ringColor, shape = ComposerCardShape)
                .padding(start = 12.dp, end = 10.dp, top = 8.dp, bottom = 8.dp),
        ) {
            // 第 1 行：输入框 + 排队/发送方块钮
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Bottom,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                ComposerTextField(
                    value = text,
                    onValueChange = { text = it },
                    busy = busy,
                    interactionSource = input,
                    modifier = Modifier.weight(1f),
                )
                if (busy) {
                    val canQueue = text.trim().isNotEmpty() && queuedText == null
                    Text(
                        text = "排队",
                        style = TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 11.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = if (canQueue) Lx.colors.Fg else Lx.colors.FgFaint,
                        ),
                        modifier = Modifier
                            .padding(bottom = 6.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .background(Lx.colors.BorderSoft)
                            .clickable(
                                enabled = canQueue,
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                            ) {
                                if (real.pendingImages.isNotEmpty() || real.pendingFiles.isNotEmpty()) {
                                    toast("附件不随排队消息发送——请等空闲后直接发送")
                                    return@clickable
                                }
                                queuedText = text.trim()
                                text = ""
                            }
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                    )
                }
                SendButton(
                    busy = busy,
                    enabled = text.trim().isNotEmpty() || real.pendingImages.isNotEmpty() || real.pendingFiles.isNotEmpty(),
                    onClick = {
                        if (busy) {
                            real.assistantCancel { ok, msg ->
                                if (ok) toast("已发送停止指令")
                                else toast("停止失败${if (msg.isNotBlank()) "：$msg" else ""}")
                            }
                        } else {
                            real.assistantSend(text, sendEffort)
                            text = ""
                        }
                    },
                )
            }

            // 第 2 行：细分隔线 + 紧凑控制胶囊
            Box(
                Modifier
                    .padding(top = 8.dp, bottom = 7.dp)
                    .fillMaxWidth()
                    .height(1.dp)
                    .background(Lx.colors.Border),
            )
            Row(
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                ComposerBarPill(
                    icon = com.moyunteng.lxcode.design.token.LxIcons.Plus,
                    label = "图片",
                    onClick = {
                        imagePicker.launch(
                            androidx.activity.result.PickVisualMediaRequest(
                                ActivityResultContracts.PickVisualMedia.ImageOnly,
                            ),
                        )
                    },
                )
                ComposerBarPill(
                    icon = Icons.Filled.Description,
                    label = "文件",
                    onClick = { filePicker.launch(arrayOf("*/*")) },
                )
                ComposerBarPill(
                    label = modelDisplayLabel(real.allModels, asstModelId) + (effortDim ?: ""),
                    trailingChevron = true,
                    active = state.appSheet == AppSheet.AssistantModel,
                    onClick = {
                        if (state.appSheet == AppSheet.AssistantModel) state.closeAppSheet()
                        else state.openAppSheet(AppSheet.AssistantModel)
                    },
                )
                ComposerBarPill(
                    icon = com.moyunteng.lxcode.design.token.LxIcons.Shield,
                    label = approvalLabel,
                    warn = asst.approval == "auto",
                    active = state.appSheet == AppSheet.AssistantApproval,
                    onClick = {
                        if (state.appSheet == AppSheet.AssistantApproval) state.closeAppSheet()
                        else state.openAppSheet(AppSheet.AssistantApproval)
                    },
                )
                ComposerContextPill(
                    usage = asst.contextUsage,
                    onClick = { state.openAppSheet(AppSheet.AssistantContext) },
                )
                StatsCapsule(asst.sessionStats)
            }
        }

        // ===== 排队条（发送缓冲区）：有排队消息才显示——「已排队，完成后自动
        // 发送」+ 撤销（文本回填输入框）。单条队列，不做编辑（对齐主域）。
        queuedText?.let { q ->
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 4.dp)
                    .clip(ComposerCardShape)
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.BorderStrong, ComposerCardShape)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = "已排队，完成后自动发送：$q",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = "撤销",
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                    ),
                    color = Lx.colors.Fg,
                    modifier = Modifier.clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                    ) {
                        queuedText = null
                        text = q // 撤销 = 取出回填输入框（对齐主域 handleQueueEdit）
                    },
                )
            }
        }
    }

    // （Composer 弹层已提升为应用级 bottom sheet——AppSheetHost 在 AppRoot 唯一挂载，
    // assistant.* 域语义在 AppSheet.Assistant* 四个条目；本组合只负责药丸的写口。）
}
