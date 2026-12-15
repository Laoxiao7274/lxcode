// 对话线程页（ThreadScreen）—— 照桌面端 thread/ 的块渲染器。
//
// 顶栏（连接药丸 + 会话标题 + 确认门触发入口）、中部消息流、底部输入区固定。
// 消息流逐个渲染八类块：用户气泡 / 助手正文 / 思考块 / 工具卡 / 子 Agent 派发卡 /
// 压缩检查点 / todo 清单 / 错误块。
package com.moyunteng.lxcode.remote.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.widget.Toast
import androidx.compose.animation.core.StartOffset
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.keyframes
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.interaction.DragInteraction
import androidx.compose.foundation.interaction.MutableInteractionSource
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
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Checklist
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.ContentCopy
import androidx.compose.material.icons.filled.ErrorOutline
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material.icons.filled.KeyboardArrowLeft
import androidx.compose.material.icons.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material.icons.filled.Stop
import androidx.compose.material.icons.filled.WarningAmber
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import kotlinx.coroutines.launch
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.flow.distinctUntilChanged
import com.moyunteng.lxcode.design.component.LxConfirmDialog
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.motion.LxEnterSpec
import com.moyunteng.lxcode.design.motion.LocalLxMotionEnabled
import com.moyunteng.lxcode.design.motion.LxExpandable
import com.moyunteng.lxcode.design.motion.LxShimmerText
import com.moyunteng.lxcode.design.motion.LxStagger
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.motion.lxCaret
import com.moyunteng.lxcode.design.motion.lxEnter
import com.moyunteng.lxcode.design.motion.lxPressScale
import com.moyunteng.lxcode.design.motion.lxStaggerEnter
import com.moyunteng.lxcode.design.motion.lxSweep
import com.moyunteng.lxcode.design.motion.rememberStreamReveal
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxElevation
import com.moyunteng.lxcode.remote.R
import com.moyunteng.lxcode.remote.model.daySepLabel
import com.moyunteng.lxcode.remote.model.ThreadRenderItem
import com.moyunteng.lxcode.remote.model.groupThreadBlocks
import com.moyunteng.lxcode.remote.model.summarizeDispatchGroup
import com.moyunteng.lxcode.remote.model.summarizeToolGroup
import com.moyunteng.lxcode.remote.model.ThreadBlock
import com.moyunteng.lxcode.remote.model.canOpenChild
import com.moyunteng.lxcode.remote.model.effortLabel
import com.moyunteng.lxcode.remote.model.formatMs
import com.moyunteng.lxcode.remote.model.modelDisplayLabel
import com.moyunteng.lxcode.remote.model.modelIdOfKey
import com.moyunteng.lxcode.remote.ui.md.MdBlock
import com.moyunteng.lxcode.remote.ui.md.MdSpan
import com.moyunteng.lxcode.remote.ui.md.parseMarkdown
import com.moyunteng.lxcode.remote.ui.md.splitCommitted

/**
 * 消息块 stagger 的条目数上限（P3 性能）：超过它入场不再逐条延迟。
 * 全量历史（几百条）逐条错开 = 装载后整屏都在播动画，且总延迟随条目数线性涨——
 * 错开只对「首批可见的少量块」有观感价值。
 */
internal const val STAGGER_BLOCK_LIMIT = 20

/** 复制文本到系统剪贴板 + Toast 反馈（「已复制」）。 */
internal fun copyToClipboard(context: Context, text: String, toast: String) {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
    cm.setPrimaryClip(ClipData.newPlainText("text", text))
    Toast.makeText(context, toast, Toast.LENGTH_SHORT).show()
}

/**
 * 运行状态条（原型 `.runbar`）—— 运行中时在顶栏下方显示：spinner + 「正在执行」
 * + 当前工具步摘要（`.step`）。
 *
 * 数据源 = 历史里**最后一行运行中的工具卡**（倒序找第一个 running 的 Tool 块；
 * 没有则显示通用「正在执行」——模型思考中/等首字）。步计数用运行中工具的序数
 *（blocks 里第 N 个 Tool 块 / Tool 总数），对齐原型「3/5 · bash — go vet」形态。
 */
@Composable
private fun RunBar(blocks: List<ThreadBlock>) {
    val tools = blocks.filterIsInstance<ThreadBlock.Tool>()
    val runningIdx = tools.indexOfLast { it.running }
    val step = if (runningIdx >= 0) "${runningIdx + 1}/${tools.size}" else null
    val current = tools.getOrNull(runningIdx)
    Row(
        Modifier
            // 原型 `.runbar`：margin 2px 16px 6px、padding 9px 13px、r12、12.5sp/600
            .padding(start = Lx.space.s16, end = Lx.space.s16, top = Lx.space.s2, bottom = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(Lx.radius.r12))
            .background(Lx.colors.Amber.copy(alpha = 0.10f))
            .border(
                1.dp,
                Lx.colors.Amber.copy(alpha = 0.22f),
                RoundedCornerShape(Lx.radius.r12),
            )
            .padding(horizontal = 13.dp, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        LxSpinner(size = 12.dp)
        Text(
            text = "正在执行",
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5, fontWeight = FontWeight.SemiBold),
            color = Lx.colors.Amber,
        )
        Text(
            text = buildString {
                step?.let { append("$it · ") }
                current?.let { append("${it.title} — ${it.argsSummary}".trim()) }
            },
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5, fontWeight = FontWeight.Medium),
            color = Lx.colors.FgMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}

/** 对话线程页。 */
@Composable
fun ThreadScreen(state: AppState, sessionId: String) {
    // 子会话临时视图（点派发卡进入）：数据源切 child* 状态，返回回主会话——
    // 与桌面端「临时视图」同语义。整页替换渲染，主会话的滚动/输入态不共享。
    if (state.real.viewChildSessionId != null && !state.real.childViewIsAssistant) {
        ChildThreadView(state)
        return
    }

    // 真实后端模式：标题/块/忙闲/确认全部来自 RealBackend（WS 事件归约）。
    // 未连接时会话页是连接引导态，到不了线程页。
    val real = state.real
    val title = real.sessionTitle
    // 「运行中」的判定 = 会话忙闲与会话级运行投影并集（重连后不丢停止按钮）
    val running = real.busy || (sessionId.isNotEmpty() && real.isSessionRunning(sessionId))
    // 真实模式的挂起确认（chat.confirmRequest）→ 复用 LxConfirmDialog
    val pendingConfirm = real.confirm

    // 从会话列表点进来时拉取历史（session.resume → chat.history；
    // 新建的会话已在 newSession 里切入，currentSessionId 相同则不重复拉）。
    LaunchedEffect(sessionId) {
        if (sessionId != real.currentSessionId) real.openSession(sessionId)
    }

    // ===== 滚到底 =====
    // 三个时机都要滚：
    //  ① 历史装载完成（openSession 异步回填 blocks 的那一刻）——对齐桌面端「进会话
    //     停在最底」；用 historyVersion（RealBackend 在 applyHistory 末尾递增）触发，
    //     **无条件**滚（装载 = 进入这个会话，用户预期就是看最新）。
    //  ② 消息流增长（delta 追加 / 工具行插入 / 用户发送）——只在「本来就在底部附近」
    //     时跟随（sticky-follow）：用户往上翻历史时每条 delta 把他拽回底部，历史就没法看了。
    //  ③ 键盘弹出（IME 可见性翻转）：lazyListState 是同一实例、消息数量不变，
    //     不监听它的话视口被压缩后最后一屏停在半截——imeTargetHeight 变化即再滚一次。
    val listState = rememberLazyListState()
    val historyVersion = real.historyVersion
    val imeHeight = WindowInsets.ime.getBottom(LocalDensity.current)

    // sticky-follow 的「跟随」状态：进入会话/拉底之后为 true，用户翻离底部后为 false。
    // 判定**只看用户拖拽**（interactionSource 的 DragInteraction）——程序化滚动
    // （snapToBottom / 跟随补滚）不产生拖拽事件，不会误伤；isScrollInProgress
    // 无法区分两者（程序滚也会置它，真机复测抓到过：补滚被当成翻历史、跟随被解除）。
    var sticky by remember { mutableStateOf(true) }
    val scope = rememberCoroutineScope()

    /** 是否已在列表**真正的底部**：最后一块的**底边**进入视口可视区。
     *  不能用「最后一个条目可见」判定——最后一块超过一屏时它永远可见，
     *  用户看它的开头也会被判成在底部（流式新块一到就把人拽走）；
     *  补滚到真底部后该判定同样成立，两处语义统一。
     *  注意 viewportEndOffset **含**底部 contentPadding（输入区高度），
     *  真底 = viewportEndOffset - afterContentPadding，不减会把「还没到底」
     *  判成「已在底」（真机复测抓到过：流式跟随因此在块开头卡住）。 */
    /** 最后一个消息块在 LazyColumn 里的条目下标：头部固定有「分页状态行」item
     *  （恒在列表头；离线提示条打开时它占 index 0、header 退居 1）——消息块下标 =
     *  头部条目数 + 块下标。「真底」判定与 snapToBottom 共用这一份口径。
     *  块数取 [threadBlocksWithDaySeps] 展示层的同一份（daysep 是展示层插入的
     *  条目，最后条目的真实下标要算上它）。 */
    // derivedStateOf 缓存分组结果：同一快照帧内 lastBlockItemIndex / bottomAligned /
    // snapToBottom / LazyColumn 多处复用同一份列表，消除单次 delta 最多 5× 重算。
    val grouped by remember(real) {
        derivedStateOf { groupThreadBlocks(threadBlocksWithDaySeps(real.blocks)) }
    }

    fun lastBlockItemIndex(): Int {
        val headerCount = if (real.showingCached) 2 else 1
        return headerCount + grouped.size - 1
    }

    fun bottomAligned(): Boolean {
        val info = listState.layoutInfo
        if (info.visibleItemsInfo.isEmpty()) return true
        val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() }
            ?: return false
        return last.offset + last.size <= info.viewportEndOffset - info.afterContentPadding
    }

    // 用户拖拽流：开始拖拽时若不在底部 = 在翻历史，解除跟随；拖拽结束停在底部则恢复。
    LaunchedEffect(listState) {
        listState.interactionSource.interactions.collect { interaction ->
            when (interaction) {
                is DragInteraction.Start -> if (!bottomAligned()) sticky = false
                is DragInteraction.Stop, is DragInteraction.Cancel -> sticky = bottomAligned()
            }
        }
    }

    /** 滚到列表**真正的底部**。
     *  scrollToItem(index) 只把该条目的顶部对齐视口顶（LazyColumn 对超高条目就是
     *  这个行为）——最后一块超过一屏时，用户看到的是块的开头、最新内容在屏外。
     *  所以跳到最后一项之后，再按「条目底边 − 视口底」的实测差值补滚：
     *  逐帧收敛（最多 6 帧，防抖、不无限循环），期间图片/代码块异步量高导致的
     *  高度变化也会被后续帧补上；scrollBy 在可滚动范围尽头自动钳住，不会滚过头。
     *  [recheckDelayMs] > 0 时延迟后再收敛一次（异步内容在收敛帧之后才量完的兜底）。 */
    suspend fun snapToBottom(recheckDelayMs: Long = 0) {
        val count = real.blocks.size
        if (count <= 0) return
        listState.scrollToItem(lastBlockItemIndex())
        suspend fun converge() {
            repeat(6) {
                withFrameNanos { }
                if (!listState.canScrollForward) return
                val info = listState.layoutInfo
                val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() }
                // 真底 = viewportEndOffset - afterContentPadding（含底部输入区 padding，见 bottomAligned）
                val delta = last?.let {
                    it.offset + it.size - (info.viewportEndOffset - info.afterContentPadding)
                } ?: 0
                if (delta > 0) listState.scrollBy(delta.toFloat())
                else listState.scrollBy(1_000_000f) // 差值口径不符时兜底：直接滚到范围尽头
            }
        }
        converge()
        if (recheckDelayMs > 0) {
            delay(recheckDelayMs)
            if (sticky) converge()
        }
    }

    LaunchedEffect(historyVersion) {
        if (historyVersion > 0 && real.blocks.isNotEmpty()) {
            snapToBottom(recheckDelayMs = 400)
            sticky = true
        }
    }
    LaunchedEffect(real.blocks.size) {
        if (real.blocks.isNotEmpty() && sticky) {
            snapToBottom()
            sticky = true
        }
    }
    // 流式期间内容增长（delta 追加让最后一块变高、块数不变）：按 streamVersion / 块数变化
    // 事件驱动补滚（替代 60-120Hz 空转 while(isActive) 循环，避免待机持续占满渲染帧）。
    LaunchedEffect(running, real.streamVersion, real.blocks.size) {
        if (!running || !sticky) return@LaunchedEffect
        repeat(4) {
            withFrameNanos { }
            if (!sticky || !listState.canScrollForward) return@LaunchedEffect
            val info = listState.layoutInfo
            val last = info.visibleItemsInfo.lastOrNull { it.index == lastBlockItemIndex() }
            // 真底 = viewportEndOffset - afterContentPadding（含底部输入区 padding，见 bottomAligned）
            val delta = last?.let {
                it.offset + it.size - (info.viewportEndOffset - info.afterContentPadding)
            } ?: 0
            if (delta > 0) listState.scrollBy(delta.toFloat()) else return@LaunchedEffect
        }
    }
    LaunchedEffect(imeHeight) {
        if (imeHeight > 0 && real.blocks.isNotEmpty() && sticky) {
            snapToBottom()
            sticky = true
        }
    }

    // ===== 向上翻页（before_seq 分页 + 不跳屏补偿，2026-12）=====
    //
    // 触发：第一个可见项接近列表头（index ≤ 1 且还没到头/没在装载）→ loadEarlier()。
    // 不跳屏：更早的块**插入头部**后，原第一项的下标整体后移 N——装载回调
    // （earlierVersion 变化）里按「插入前快照的第一可见项 (index, offset)」恢复视觉
    // 位置：插入后旧内容的新下标 = 旧下标 + 插入块数，逐帧收敛补滚（插入后同帧
    // layoutInfo 还是旧的，直接量会偏——复用 snapToBottom 的收敛纪律）。
    val earlierVersion = real.earlierVersion
    // 插入前快照：第一可见项的 (下标, 偏移) 与插入前的块数（插入数 = 前后差）
    var prePagingFirstIndex by remember { mutableStateOf(0) }
    var prePagingFirstOffset by remember { mutableStateOf(0) }
    var prePagingBlockCount by remember { mutableStateOf(0) }
    var pendingScrollCompensation by remember { mutableStateOf(false) }

    // 触发装载：滚到头（index ≤ 1）且还有更早的历史 → 快照位置 → loadEarlier()
    LaunchedEffect(listState) {
        snapshotFlow { listState.firstVisibleItemIndex to listState.firstVisibleItemScrollOffset }
            .distinctUntilChanged()
            .collect { (index, offset) ->
                if (index <= 1 && real.hasMoreHistory && !real.loadingEarlier &&
                    real.oldestLoadedSeq > 0 && real.blocks.isNotEmpty()
                ) {
                    prePagingFirstIndex = index
                    prePagingFirstOffset = offset
                    prePagingBlockCount = grouped.size
                    pendingScrollCompensation = true
                    real.loadEarlier()
                }
            }
    }

    // 装载完成：头部插入了 N 条渲染项 → 把旧的第一可见项滚回原 offset（不跳屏）。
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
                // 目标项（旧的第一可见内容）现在的实测顶部 − 快照 offset = 补滚量
                val delta = target.offset - prePagingFirstOffset
                if (delta != 0) listState.scrollBy(delta.toFloat())
                return@LaunchedEffect
            }
            // 目标项被挤出可视区（新块很高）：按目标下标硬滚到快照 offset
            listState.scrollToItem(targetIndex, prePagingFirstOffset)
        }
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        // 顶栏（对齐重构原型 route-thread .sub-header：返回 + 双行标题/主机·项目 + 投屏直达 + 确认门指示）
        val sessionMeta = real.sessions.firstOrNull { it.id == sessionId }
        val projLabel = sessionMeta?.workspace?.let { ws ->
            if (ws.isEmpty()) "未分组" else real.projects.firstOrNull { it.id == ws }?.name ?: ws
        }
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(start = 6.dp, end = 10.dp, top = 4.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            LxIconButton(onClick = { state.route = Route.Sessions }) {
                Icon(
                    imageVector = com.moyunteng.lxcode.design.token.LxIcons.Back,
                    contentDescription = "返回",
                    tint = Lx.colors.Fg,
                    modifier = Modifier.size(19.dp),
                )
            }
            Column(Modifier.weight(1f)) {
                Text(
                    text = title,
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 15.sp, fontWeight = FontWeight.Bold),
                    color = Lx.colors.Fg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    LxStatusDot(
                        status = if (state.pillOnline()) LxStatus.Success else LxStatus.Idle,
                        size = 6.dp,
                    )
                    Text(
                        text = buildString {
                            append(state.pillName())
                            if (!projLabel.isNullOrBlank()) append(" · $projLabel")
                        },
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp),
                        color = Lx.colors.FgFaint,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            LxIconButton(onClick = { state.navigate(Route.Screen) }) {
                Icon(
                    imageVector = com.moyunteng.lxcode.design.token.LxIcons.Cast,
                    contentDescription = "切到投屏查看电脑画面",
                    tint = if (real.screenState?.active == true) Lx.colors.Success else Lx.colors.FgMuted,
                    modifier = Modifier.size(18.dp),
                )
            }
            Icon(
                imageVector = Icons.Filled.WarningAmber,
                contentDescription = "确认门",
                tint = if (pendingConfirm != null) Lx.colors.Amber else Lx.colors.FgFaint.copy(alpha = 0.35f),
                modifier = Modifier.size(18.dp),
            )
        }
        Box(Modifier.fillMaxWidth().height(1.dp).background(Lx.colors.Border))

        // 断线/重连横幅（会话页就地表达，用户反馈问题 2：开着会话时断线只在顶栏
        // 有个灰点、没有任何提示，「后端断开还得退出会话到连接那重连」）：
        //  * Failed → 「后端已断开」+「立即重连」（real.retry 当前凭证）；
        //  * reconnecting → 「正在重连…」——自动重连其实一直在后台跑，表达出来
        //    用户就不用手动去连接页。
        if (real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed || real.reconnecting) {
            BackendDownBar(
                down = real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed,
                reconnecting = real.reconnecting,
                onRetry = { real.retry(state.realAddr, state.realToken) },
                message = real.phaseMessage ?: "后端已断开：请检查电脑端 lxcode 是否在运行",
                pairingInvalid = real.pairingInvalid,
                onRepair = { state.route = Route.Pairing },
            )
        }

        // 运行状态条（原型 `.runbar`：P2 新增——运行中时在顶栏下方显示 spinner +
        // 「正在执行」+ 当前工具步摘要；数据源 = 尾部运行中的工具行）。
        if (running) {
            RunBar(real.blocks)
        }

        // 中部消息流 + 底部输入区（悬浮，对齐桌面端 composer-zone 机制）：
        // 消息列表铺满，底部 contentPadding = 输入区**整个叠层**的实测高度（onSizeChanged
        // 量 scrim Column，等价桌面端 --composer-h）——输入区多高都不会压住最后一条消息。
        // 注意量测对象必须是整个 scrim Column（40dp 渐隐带 + busy 指示条 + Composer 卡），
        // 不能只量 Composer 卡：渐隐带从 24% 起就是不透明底色，只量卡会让消息底部
        // 一行被它盖掉一半（真机反馈「输入框遮住消息一半」的根因）。
        // 输入卡片上方一层白色渐隐 scrim（linear-gradient to top, white 76% → transparent）。
        var composerHeightDp by remember { mutableStateOf(0.dp) }
        val density = LocalDensity.current
        // 输入区高度变化（busy 条出现/消失、斜杠面板弹出、附件预览增减）时，
        // sticky 跟随态下补滚一次——否则 padding 变了列表停在旧「真底」，最后一条被盖。
        LaunchedEffect(composerHeightDp) {
            if (composerHeightDp > 0.dp && real.blocks.isNotEmpty() && sticky) snapToBottom()
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            LazyColumn(
                Modifier
                    .fillMaxSize()
                    // 列两侧留白：桌面端 thread 列 padding 0 24px——手机窄屏取 16dp
                    // （原 12dp 偏挤，正文几乎贴边）
                    .padding(horizontal = Lx.space.s16),
                state = listState,
                contentPadding = PaddingValues(top = Lx.space.s8, bottom = composerHeightDp),
                // 相邻子 Agent 时间线行自动收束为 2dp 紧凑轨道，其余消息保持 18dp 舒展节奏
                verticalArrangement = Arrangement.Top,
            ) {
                // 头部：离线提示（断网打开会话时显示缓存 + 提示条——缓存是视图加速，
                // 远端才是事实源；重连后远端 tail 装载会覆盖缓存段）。
                if (real.showingCached) {
                    item(key = "$sessionId:offline") {
                        Text(
                            text = "离线，显示缓存内容",
                            style = Lx.type.BodySmall.copy(
                                fontSize = Lx.type.Size11_5,
                                fontWeight = FontWeight.Medium,
                            ),
                            color = Lx.colors.Amber,
                            modifier = Modifier.fillMaxWidth().padding(vertical = Lx.space.s2),
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                        )
                    }
                }
                // 头部：分页状态行（spinner / 「已加载全部历史」/ 重试按钮）。
                // key 固定 "header"——插入更早块时它恒在 index 0，blocks 的 key 用
                // 下标（"$sessionId:$i"）会随插入整体平移（LazyColumn 以 key 复用，
                // 平移 = 所有块重组一次，但视觉位置由上面的补偿滚保持不变）。
                item(key = "$sessionId:header") {
                    when {
                        real.loadingEarlier -> Row(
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
                        real.loadEarlierError != null -> Row(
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
                                    textDecoration = TextDecoration.Underline,
                                ),
                                color = Lx.colors.Fg,
                                modifier = Modifier
                                    .padding(start = Lx.space.s4)
                                    .clickable { real.loadEarlier() },
                            )
                        }
                        !real.hasMoreHistory && real.oldestLoadedSeq > 0 -> Text(
                            text = "已加载全部历史",
                            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                            color = Lx.colors.FgMuted,
                            modifier = Modifier.fillMaxWidth().padding(vertical = Lx.space.s2),
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                        )
                    }
                }
                // 消息块逐个入场：`block-in`（opacity 0→1 + translateY(4px)→0，320ms 标准曲线），
                // 延迟按 `staggerIn`（min(40ms, 360ms/条目数)）逐项错开。
                // key 用下标：流式 delta 会整块替换（data class copy），
                // 用块实例当 key 会让入场动画/打字机每个 delta 重播——下标才是稳定身份。
                // stagger 限首次装载路径（P3 性能）：块数超上限（20，原型全量历史
                // 逐条错开等价于整屏都在播动画）时不再逐条延迟——直接各自 BlockIn，
                // 装载几百条历史不再多花 `count × 步长` 的整段延迟。
                // daysep 插入在展示层做（不进 real.blocks）：流式期间 blocks 逐
                // delta 替换，模型层插块会让下标键（"$sessionId:$i"）随插入平移。
                val items: List<ThreadRenderItem> = grouped
                itemsIndexed(items, key = { _, it -> "$sessionId:${it.stableKeySuffix}" }) { i, item ->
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
                                    real.openChildSession(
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
                                stableKey = "$sessionId:${item.blockIndex}",
                                onOpenChild = { childId, agentName, task ->
                                    real.openChildSession(
                                        childId,
                                        title = "$agentName · ${task.take(24)}",
                                    )
                                },
                            )
                        }
                    }
                }
                if (real.compacting) {
                    item(key = "$sessionId:compacting") {
                        Text(
                            text = "正在压缩上下文，请稍候…",
                            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                            color = Lx.colors.FgMuted,
                            modifier = Modifier.padding(start = Lx.space.s4, top = 12.dp),
                        )
                    }
                }
                // 「生成中」打字指示（三点跳动）：流式期间（busy 且最后一块正在流式追加）
                // 显示在最后一个块下方——真机验证时确认「流式有内容追加但没有生成中标识」，
                // 这里补上与桌面端一致的 typing 点。历史回放/空闲不显示。
                if (running && real.streamVersion > 0) {
                    item(key = "$sessionId:typing") {
                        TypingIndicator(
                            modifier = Modifier.padding(
                                start = Lx.space.s4,
                                top = 14.dp,
                            ),
                        )
                    }
                }
            }

            // 底部输入区：白色渐隐 scrim + 白卡（scrim 渐变盖住整个输入区高度，含卡片下缘空隙）。
            // onSizeChanged 量在**整个 scrim Column** 上（含 40dp 渐隐带 + busy 指示条 +
            // Composer 卡 + 卡下 14dp 空隙）——contentPadding 与 snapToBottom 的「真底」
            // 判定共用这一个数，输入区多高消息都不会被盖。
            Column(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .onSizeChanged { composerHeightDp = with(density) { it.height.toDp() } }
                    .background(
                        Brush.verticalGradient(
                            colorStops = arrayOf(
                                0f to androidx.compose.ui.graphics.Color.Transparent,
                                0.24f to Lx.colors.Bg,
                                1f to Lx.colors.Bg,
                            ),
                        ),
                    ),
            ) {
                // scrim 上方先垫 40dp 渐隐带（盖住滚上来的消息）
                Spacer(Modifier.height(40.dp))
                // 「正在处理…」指示条：会话忙但无流式文本（工具执行中/等待模型首字）
                // 时显示在输入区上方——对齐桌面端 busy 指示。**整条可点 = 停止**（用户
                // 反馈问题 1：停止钮只是输入卡右下 30dp 的图标切换，生成中视线在消息
                // 流根本发现不了）：红色 stop 图标 + 「生成中 · 点按停止」文案给出明确
                // 语义；取消请求发不出去（断线，chat.cancel 走「后端未连接」）时 toast
                // 说明，不再静默——「点了像没点」的真因就是那条错误被吞掉。
                if (running && real.streamVersion == 0) {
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
                                real.cancel { ok, msg ->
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
                    Composer(state, real = real)
                }
            }

            if (!sticky && real.blocks.isNotEmpty()) {
                Box(
                    Modifier
                        .align(Alignment.BottomCenter)
                        .padding(bottom = (composerHeightDp - 24.dp).coerceAtLeast(Lx.space.s8))
                        .shadow(4.dp, CircleShape)
                        .clip(CircleShape)
                        .background(Lx.colors.Surface)
                        .border(1.dp, Lx.colors.BorderStrong, CircleShape),
                ) {
                    LxIconButton(
                        onClick = {
                            sticky = true
                            scope.launch { snapToBottom() }
                        },
                    ) {
                        Icon(
                            imageVector = Icons.Filled.KeyboardArrowDown,
                            contentDescription = "回到底部",
                            tint = Lx.colors.FgMuted,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }
            }
        }
    }

    // 确认门（真实模式）：ask_user 形态弹 AskCard（点选预设项或自由打字回答），
    // 普通工具确认弹 LxConfirmDialog + 命令块；批准/拒绝/回答 → tool.confirm 裁决。
    if (pendingConfirm != null) {
        val c = pendingConfirm
        if (c.isAsk) {
            androidx.compose.ui.window.Dialog(onDismissRequest = {}) {
                AskCard(
                    confirm = c,
                    onAnswer = { answer ->
                        state.real.resolveConfirm(allow = answer.isNotEmpty(), answer = answer)
                    },
                )
            }
        } else {
            LxConfirmDialog(
                title = "执行此命令？",
                text = c.prompt.ifBlank { "${c.name} 工具申请执行，请确认。" },
                onApprove = { state.real.resolveConfirm(allow = true) },
                onDeny = { state.real.resolveConfirm(allow = false) },
                body = {
                    TerminalBlock(
                        command = com.moyunteng.lxcode.remote.net.RealBackend.argsCommand(c.arguments)
                            .ifBlank { c.arguments },
                        cwd = com.moyunteng.lxcode.remote.net.RealBackend.argsCwd(c.arguments)
                            .ifBlank { null },
                    )
                },
            )
        }
    }
}

/** 相邻消息块顶部间距：连续子 Agent 时间线行收束成 2dp 紧凑轨道，与正文隔 10dp，常规消息保持 18dp。 */
internal fun threadBlockTopGap(blocks: List<ThreadBlock>, index: Int): androidx.compose.ui.unit.Dp {
    if (index <= 0) return 0.dp
    val cur = blocks[index] is ThreadBlock.Dispatch
    val prev = blocks[index - 1] is ThreadBlock.Dispatch
    return when {
        cur && prev -> 2.dp
        cur || prev -> 10.dp
        else -> 18.dp
    }
}

/** 归并后时间线条目顶部间距：子代理/工具折叠组与正文隔 10dp，常规消息保持 18dp。 */
internal fun threadRenderItemTopGap(items: List<ThreadRenderItem>, index: Int): androidx.compose.ui.unit.Dp {
    if (index <= 0) return 0.dp
    val cur = items[index] is ThreadRenderItem.DispatchGroup || items[index] is ThreadRenderItem.ToolGroup
    val prev = items[index - 1] is ThreadRenderItem.DispatchGroup || items[index - 1] is ThreadRenderItem.ToolGroup
    return if (cur || prev) 10.dp else 18.dp
}

/** 单个块的分发（对齐 Block.tsx 的 switch (block.kind)）。
 *  [stableKey] 会话 id + 块下标：打字机的稳定身份——delta 整块替换（data class
 *  copy）时 key 不变，reveal 状态保持继续浇而不是重播。 */
@Composable
internal fun ThreadBlockView(
    state: AppState,
    block: ThreadBlock,
    busy: Boolean,
    stableKey: String,
    onOpenChild: (String, String, String) -> Unit = { _, _, _ -> },
) {
    when (block) {
        is ThreadBlock.User -> UserBubble(state, block.text, block.attachments)
        is ThreadBlock.Assistant -> AssistantRow(block, busy, stableKey)
        is ThreadBlock.Tool -> ToolCard(
            block,
            urlOf = { state.real.attachmentURL(it) },
            onOpenFile = { att ->
                downloadAttachment(
                    com.moyunteng.lxcode.remote.update.AppContextHolder.context,
                    state.real.attachmentURL(att.path) ?: "",
                    att.name,
                )
            },
        )
        is ThreadBlock.Dispatch -> DispatchCard(
            block,
            onOpenChild,
            urlOf = { state.real.attachmentURL(it) },
            onOpenFile = { att ->
                downloadAttachment(
                    com.moyunteng.lxcode.remote.update.AppContextHolder.context,
                    state.real.attachmentURL(att.path) ?: "",
                    att.name,
                )
            },
        )
        is ThreadBlock.Notice -> NoticeBar(block)
        is ThreadBlock.Compaction -> CompactionCard(block)
        is ThreadBlock.Todo -> TodoCard(block.items)
        is ThreadBlock.Error -> ErrorBlock(block.message)
        is ThreadBlock.DaySep -> DaySepBar(block)
    }
}

/**
 * 日分隔线（原型 `.daysep`：flex + 两侧 1px --line 线 + --fg3 11px/600 小字，
 * margin 4px 0）——由 [threadBlocksWithDaySeps] 按实时收到的时间锚点插在消息前。
 */
@Composable
internal fun DaySepBar(block: ThreadBlock.DaySep) {
    Row(
        Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        // 两侧发丝线 = 原型 `.daysep::before/::after`（flex:1 + 1px --line）
        Box(
            Modifier
                .weight(1f)
                .height(1.dp)
                .background(Lx.colors.Border),
        )
        Text(
            text = block.label,
            // 原型 `.daysep`：font-size var(--t-xs)=11px / 600 / --fg3 / gap 12
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11, fontWeight = FontWeight.SemiBold),
            color = Lx.colors.FgFaint,
            modifier = Modifier.padding(horizontal = 12.dp),
        )
        Box(
            Modifier
                .weight(1f)
                .height(1.dp)
                .background(Lx.colors.Border),
        )
    }
}

/**
 * 给实时收到的 user 消息（带 localEpochMs 锚点）在它**前面**插一条日分隔线：
 * 同一段里连续的锚点只画第一条，同一天（localDate 相同）不重复画——去重键是
 * 日期而不是含 HH:mm 的完整 label，同一分钟内连发多条也只落一条线。历史回放
 * （localEpochMs == null）不产生锚点——wire/落库都没有 per-message 时间戳，
 * 不给老历史编时间（数据面诚实缺口，等后端补时间列再接）。
 *
 * [nowMs] 时间基准注入（默认系统时钟）——纯函数可测，测试固定「现在」断言
 * 「今天/昨天」分支（与 daySepLabel 的测法同一口径）。
 */
internal fun threadBlocksWithDaySeps(
    blocks: List<ThreadBlock>,
    nowMs: Long = System.currentTimeMillis(),
): List<ThreadBlock> {
    if (blocks.none { it is ThreadBlock.User && it.localEpochMs != null }) return blocks
    val zone = java.time.ZoneId.systemDefault()
    fun localDate(ms: Long) = java.time.Instant.ofEpochMilli(ms).atZone(zone).toLocalDate()
    val today = localDate(nowMs)
    val out = mutableListOf<ThreadBlock>()
    var lastDate: java.time.LocalDate? = null
    for (b in blocks) {
        val u = b as? ThreadBlock.User
        if (u?.localEpochMs != null) {
            val d = localDate(u.localEpochMs)
            if (d != lastDate) {
                out.add(ThreadBlock.DaySep(daySepLabel(u.localEpochMs, nowMs), u.localEpochMs))
                lastDate = d
            }
        }
        out.add(b)
    }
    return out
}

/** 通告条 Shape（原型 `.notice`：r12）。 */
private val NoticeShape = RoundedCornerShape(12.dp)

/** planbar / 派发卡的卡影（原型 `box-shadow: var(--shadow-card)`）。 */
@Composable
private fun Modifier.cardShadow(shape: androidx.compose.ui.graphics.Shape): Modifier =
    shadow(
        elevation = LxElevation.Card.elevation,
        shape = shape,
        clip = false,
        ambientColor = Lx.shadow.Card,
        spotColor = Lx.shadow.Card,
    )

/**
 * 系统提示条（后台任务通告 / 重复调用提醒）：一行浅底提示，不是用户气泡。
 *
 * 对齐原型 `.notice`（2026-12）：**虚线**边框（`border: 1px dashed var(--line2)`）
 * + --soft 底 + r12 + padding 9/12 +「**标签** 正文」一行——虚线是「系统注入的
 * 临时信息」的视觉语言，与实线的卡片/工具行区分开。
 */
@Composable
internal fun NoticeBar(block: ThreadBlock.Notice) {
    Row(
        Modifier
            .fillMaxWidth()
            .clip(NoticeShape)
            .background(Lx.colors.BorderSoft)
            .lxDashBorder(color = Lx.colors.BorderStrong, shape = NoticeShape)
            .padding(horizontal = Lx.space.s12, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
    ) {
        SmallIcon(Icons.Filled.Info, Lx.colors.FgMuted, size = 14)
        Text(
            text = block.label,
            style = Lx.type.Pill.copy(fontSize = Lx.type.Size10_5, fontWeight = FontWeight.SemiBold),
            color = Lx.colors.Fg,
        )
        Text(
            text = block.text,
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5),
            color = Lx.colors.FgMuted,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}

/**
 * 用户气泡 Shape（原型 `.msg-user .bub`：`border-radius: 18px 18px 6px 18px`——
 * 左上/右上/右下/左下，右下角收口）。
 */
internal val UserBubbleShape = RoundedCornerShape(
    topStart = 18.dp,
    topEnd = 18.dp,
    bottomEnd = 6.dp,
    bottomStart = 18.dp,
)

/**
 * 用户气泡（底 #f1f1f3、右对齐、最大宽 82%、非对称圆角 18/18/6/18——见
 * [UserBubbleShape] 的原型出处）。
 *
 * 动效：回弹入场 —— 桌面端 `back.out(1.8)`（低阻尼 spring，等价 [LxEnterSpec.BubbleIn]）。
 */
@Composable
internal fun UserBubble(
    state: AppState,
    text: String,
    attachments: List<com.moyunteng.lxcode.remote.model.AttachmentMeta> = emptyList(),
) {
    // 灯箱（全屏图片查看）状态：集合 = 本条消息的全部图片、下标按点击处对齐
    var lightbox by remember { mutableStateOf<Pair<List<String>, Int>?>(null) }
    val real = state.real
    Column(
        Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.End,
    ) {
        // 附件区在气泡上方、气泡外（对齐桌面端 .user-atts 语义：图片 gallery +
        // 文件卡与文字气泡视觉分离）；文本非空才画气泡（纯图片消息不画空泡）
        if (attachments.isNotEmpty()) {
            UserAttachmentSection(
                atts = attachments,
                urlOf = { real.attachmentURL(it) },
                onOpenImage = { urls, i -> lightbox = urls to i },
                onOpenFile = { att ->
                    downloadAttachment(
                        com.moyunteng.lxcode.remote.update.AppContextHolder.context,
                        real.attachmentURL(att.path) ?: "",
                        att.name,
                    )
                },
            )
        }
        if (text.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
            ) {
                Box(
                    Modifier
                        .lxEnter(spec = LxEnterSpec.BubbleIn, key = text)
                        // 原型 `.msg-user`：max-width 82%（桌面端 70% 是 720px 宽窗口的
                        // 比例，手机窄屏原型取 82%——两口径矛盾时选原型移动端值）
                        .fillMaxWidth(0.82f)
                        // 原型 `.msg-user .bub`：非对称圆角 18/18/6/18（右下角收口
                        // 指向自己——气泡在右、缺口朝发言方向）
                        .clip(UserBubbleShape)
                        .background(Lx.colors.BubbleUser)
                        // 原型 `.msg-user .bub`：padding 10px 14px
                        .padding(horizontal = Lx.space.s14, vertical = Lx.space.s10),
                ) {
                    Text(
                        text = text,
                        // 原型 `.msg-user .bub`：font-size 14px / line-height 1.55
                        style = Lx.type.Body.copy(lineHeight = (Lx.type.Size14.value * 1.55f).sp),
                        color = Lx.colors.BubbleUserInk,
                    )
                }
            }
        }
    }
    lightbox?.let { (urls, i) ->
        ImageLightbox(urls = urls, initialIndex = i, onDismiss = { lightbox = null })
    }
}

/** 助手块（思考块 + 正文 + 轮末统计行）。
 *
 * 2026-12 原型对齐（`.msg-ai`）：左列 26dp LOGO 头像（圆角 9、上沿 2dp）+ gap 9 +
 * body 列——助手消息不再是裸文本流，一眼能分清谁在说话（头像位只加在
 * 助手正文块上；思考块/工具卡等从属块跟随同一缩进）。 */
@Composable
internal fun AssistantRow(block: ThreadBlock.Assistant, busy: Boolean, stableKey: String) {
    Row(
        Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        Box(
            Modifier
                .padding(top = 2.dp)
                .size(26.dp)
                .clip(RoundedCornerShape(9.dp))
                .background(Lx.colors.Surface)
                .border(1.dp, Lx.colors.Border, RoundedCornerShape(9.dp)),
            contentAlignment = Alignment.Center,
        ) {
            Image(
                painter = painterResource(com.moyunteng.lxcode.remote.R.drawable.ic_logo),
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        }
        Box(Modifier.weight(1f)) {
            AssistantBlock(block, busy, stableKey)
        }
    }
}

@Composable
@OptIn(ExperimentalFoundationApi::class)
internal fun AssistantBlock(block: ThreadBlock.Assistant, busy: Boolean, stableKey: String) {
    // 长按复制（安卓端此前零复制能力）：长按 = 复制整条 markdown 原文（block.content
    // 是零损路径——两段渲染/流式中间态都由它派生，原文天然完整），Toast「已复制」。
    // 桌面等价 = thread.css 消息块的 copy 菜单。
    val context = LocalContext.current
    val copied = stringResource(R.string.copied)
    Column(
        verticalArrangement = Arrangement.spacedBy(Lx.space.s8),
        modifier = Modifier.combinedClickable(
            interactionSource = remember { MutableInteractionSource() },
            indication = null,
            onClick = {},
            onLongClick = { copyToClipboard(context, block.content, copied) },
        ),
    ) {
        // 助手正文逐字揭示：桌面端 stream-reveal（REVEAL_* 常量），**不受 reduced-motion 门控**。
        // 打字机只用于**实时流式增量**（block.streaming = true）：历史回放的 assistant 块
        // 直接整块呈现全文（对齐桌面端 AnswerBody 的 committed/tail 语义——历史 = snap
        // 全量落下，只有实时 delta 才 reveal），否则打开会话时所有旧消息重播一遍打字。
        // key 用**稳定身份**（会话 id + 块下标）：流式 delta 每次整块替换（data class copy），
        // key 用块对象会让 remember(key) 每 delta 重置 revealed → 每条 delta 从头重播打字。
        // key 稳定时 text 增长只推进循环（revealed 续浇），块定格（streaming=false）整块呈现。
        val reveal = rememberStreamReveal(block.content, enabled = block.streaming, key = stableKey)

        Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s8)) {
            if (!block.reasoning.isNullOrBlank()) {
                ReasoningRow(text = block.reasoning, elapsedMs = block.reasoningMs, shimmer = busy)
            }
            if (block.content.isNotEmpty()) {
                // 两段渲染（对齐桌面端 AnswerBody 的 committed/tail 语义）：已显示文本
                // 切成「已定稿前缀 committed + 尾段 tail」（splitCommitted 纯函数，切点
                // 回退避开未闭合的围栏/列表/引用/表格——块序列与整段解析逐块一致）。
                // committed 的 remember 按字符串命中：committed 只在整行完成时前进
                // （远低于帧率），流式期间每帧真正重解析的只有 tail（≤2 行）——每帧
                // 排版成本从 O(整块) 降到 O(2 行)。
                // 积压超阈值（REVEAL_MAX_LAG = 4000 字，桌面端同参）打字机整块对齐，
                // 两段渲染天然兼容（对齐瞬间 committed=空、tail=全文，单段形态）。
                val split = remember(reveal.text) { splitCommitted(reveal.text) }
                Row(verticalAlignment = Alignment.Bottom) {
                    Column(Modifier.weight(1f)) {
                        // committed 为空串时跳过（短文本 ≤2 行就是单段形态，与原行为一致）
                        if (split.committed.isNotEmpty()) {
                            MarkdownBody(
                                text = split.committed,
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                        MarkdownBody(
                            text = split.tail,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    if (reveal.revealing) {
                        // 光标：caret-blink 1s steps(1)（硬切）
                        Box(
                            Modifier
                                .padding(start = 1.dp, bottom = 3.dp)
                                .size(width = 2.dp, height = 14.dp)
                                .lxCaret()
                                .background(Lx.colors.Fg),
                        )
                    }
                }
            }
        }
        if (!block.content.isNullOrBlank()) {
            // 署名行（原型 `.msg-time`：font-size 10.5px、margin-top 5px——「时间 ·
            // 模型 · tok」一行浅灰小字；格式保持现有实测值口径，不抄原型静态示意）：
            // 真实模式用实测值（first_token_ms / usage_tokens÷duration_ms），
            // 未知段省略（wire 类型该字段缺省 → 走旧硬编码，回归保障）。
            val footer = listOfNotNull(
                // 署名里的模型名：消息上的 model 是**注册表主键**（provider::id，
                // 对齐后端 ModelID()）——显示层剥成纯 id（modelIdOfKey），
                // 否则气泡署名会出现 `openai::gpt-4o` 这种串。
                block.model.takeIf { it.isNotBlank() }?.let { modelIdOfKey(it) },
                block.effort?.takeIf { it.isNotBlank() }?.let { "推理:${effortLabel(it)}" },
                block.firstTokenMs?.let { "首字 ${formatMs(it)}" },
                block.tokPerSec?.let { String.format("%.1f tok/s", it) },
            ).joinToString(" · ")
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
            ) {
                Text(
                    text = footer,
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5),
                    color = Lx.colors.FgFaint,
                )
                // 署名行末的显式复制入口（长按之外的可见入口——长按是隐藏手势，
                // 必须有一个看得见的按钮）。
                LxIconButton(
                    onClick = { copyToClipboard(context, block.content, copied) },
                    modifier = Modifier.size(20.dp),
                    content = {
                        SmallIcon(Icons.Filled.ContentCopy, Lx.colors.FgFaint, size = 13)
                    },
                )
            }
        }
    }
}

/** 思考/推理块（折叠态一行「思考」+ 耗时；展开显示推理文本）。 */
@Composable
private fun ReasoningRow(text: String, elapsedMs: Long, shimmer: Boolean) {
    var open by remember { mutableStateOf(false) }
    val interaction = remember { MutableInteractionSource() }

    Column(Modifier.fillMaxWidth()) {
        Row(
            Modifier
                .fillMaxWidth()
                .lxPressScale(interaction)
                .clip(RoundedCornerShape(Lx.radius.r8))
                .clickable(
                    interactionSource = interaction,
                    indication = null,
                ) { open = !open }
                .padding(vertical = Lx.space.s4),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
        ) {
            SmallIcon(Icons.Filled.CheckCircle, Lx.colors.FgFaint, size = 14)
            if (shimmer) {
                // 思考微光：think-shimmer 2.25s（渐变扫过文字，background-size 300%）——「运行中」才扫
                LxShimmerText(
                    text = "思考",
                    style = Lx.type.BodySmall.copy(
                        fontSize = Lx.type.Size12_5,
                        fontWeight = FontWeight.Medium,
                    ),
                )
            } else {
                Text(
                    text = "思考",
                    style = Lx.type.BodySmall.copy(
                        fontSize = Lx.type.Size12_5,
                        fontWeight = FontWeight.Medium,
                    ),
                    color = Lx.colors.FgMuted,
                )
            }
            Text(
                text = "思考了 ${formatMs(elapsedMs)}",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11),
                color = Lx.colors.FgFaint,
            )
            Icon(
                imageVector = if (open) Icons.Filled.KeyboardArrowUp else Icons.Filled.KeyboardArrowDown,
                contentDescription = if (open) "收起思考" else "展开思考",
                tint = Lx.colors.FgFaint,
                modifier = Modifier.size(12.dp),
            )
        }
        // 展开 / 折叠：高度 + 淡入淡出，220ms 标准曲线（不是瞬现）
        LxExpandable(visible = open) {
            Box(
                Modifier
                    .fillMaxWidth()
                    .padding(start = Lx.space.s16, top = Lx.space.s4),
            ) {
                Text(
                    text = text,
                    style = Lx.type.BodySmall.copy(
                        fontSize = Lx.type.Size12_5,
                        lineHeight = (Lx.type.Size12_5.value * 1.6f).sp,
                    ),
                    color = Lx.colors.FgMuted,
                )
            }
        }
    }
}

/** 工具调用卡（工具名 + 参数摘要 + 输出块 + 耗时 + 状态点）。
 *  [urlOf] = 附件取件 URL（share_file 的附件条渲染缩略图用）；[onOpenFile]
 *  非空 = 附件文件卡可点（下载）。 */
@Composable
internal fun ToolCard(
    block: ThreadBlock.Tool,
    urlOf: (String) -> String? = { null },
    onOpenFile: ((com.moyunteng.lxcode.remote.model.AttachmentMeta) -> Unit)? = null,
) {
    val status = when {
        block.running -> LxStatus.Run
        block.isError -> LxStatus.Danger
        else -> LxStatus.Success
    }
    val statusText = when {
        block.running -> "执行中…"
        block.isError -> "失败"
        else -> "成功"
    }
    // 展开态按调用 id 记忆（对齐原型 `.toolrow.open`：点行切换输出可见性）；
    // 流式整块 copy 重建不重置展开。
    var open by remember(block.id.ifBlank { block.title + block.argsSummary }) { mutableStateOf(false) }
    // 无输出/空白输出的行没有可展开的内容——展开钮只对有内容的行有意义
    //（空判定与下方输出区同一口径：全行 trim 空 = 无内容）
    val canExpand = block.output != null && !block.output.split("\n").all { it.isBlank() }

    var lightbox by remember { mutableStateOf<Pair<List<String>, Int>?>(null) }

    // share_file 专用形态（对齐桌面端 ToolBlock.tsx）：附件卡是主体，收成紧凑左轨 + 标题 + 卡片
    if (block.name == "share_file" && block.attachments.isNotEmpty()) {
        val shareRailColor = Lx.colors.BorderStrong
        Column(
            Modifier
                .fillMaxWidth()
                .drawBehind {
                    val barW = 2.dp.toPx()
                    drawRoundRect(
                        color = shareRailColor,
                        topLeft = Offset(0f, 2.dp.toPx()),
                        size = Size(barW, (size.height - 4.dp.toPx()).coerceAtLeast(barW)),
                        cornerRadius = androidx.compose.ui.geometry.CornerRadius(barW, barW),
                    )
                }
                .padding(start = 10.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                text = "共享文件",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12, fontWeight = FontWeight.Medium),
                color = Lx.colors.FgMuted,
            )
            UserAttachmentSection(
                atts = block.attachments,
                urlOf = urlOf,
                onOpenImage = { urls, i -> lightbox = urls to i },
                onOpenFile = onOpenFile,
                alignEnd = false,
            )
        }
        lightbox?.let { (urls, i) ->
            ImageLightbox(urls = urls, initialIndex = i, onDismiss = { lightbox = null })
        }
        return
    }

    Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s6)) {
        Row(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(Lx.radius.r12))
                // 容器样式（原型 `.toolrow`：描边 + surface 底 + 12px 圆角）
                .background(Lx.colors.Surface)
                .border(1.dp, Lx.colors.Border, RoundedCornerShape(Lx.radius.r12))
                // 「运行中」扫光：tool-sweep —— 300dp 宽渐变带从左扫到右，2.6s ease-out infinite
                .lxSweep(enabled = block.running)
                // 有输出时整行可点 = 展开/收起输出（原型 `.toolrow` cursor:pointer + `.tw` 旋转）
                .then(
                    if (canExpand) {
                        Modifier.clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                        ) { open = !open }
                    } else {
                        Modifier
                    },
                )
                .padding(horizontal = 11.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            if (canExpand) {
                // 展开指示 chevron（`.tw`：默认朝右，open 旋转 90°，200ms 过渡）
                Icon(
                    imageVector = Icons.Filled.KeyboardArrowRight,
                    contentDescription = if (open) "收起输出" else "展开输出",
                    tint = Lx.colors.FgFaint,
                    modifier = Modifier
                        .size(12.dp)
                        .graphicsLayer {
                            rotationZ = if (open) 90f else 0f
                        },
                )
            }
            LxStatusDot(status = status, size = 8.dp)
            Text(
                text = block.title,
                style = Lx.type.Mono12.copy(fontSize = Lx.type.Size12, fontWeight = FontWeight.Bold),
                color = Lx.colors.Fg,
            )
            Text(
                text = block.argsSummary,
                style = Lx.type.Mono12.copy(fontSize = Lx.type.Size11, color = Lx.colors.FgMuted),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Text(
                text = statusText,
                // 原型 `.toolrow .ts`：font-size var(--t-xs)=11px / 700；成功色
                // `.ts.ok { color: var(--ok) }` = --ok（不是深一档的 SuccessInk）
                style = Lx.type.Pill.copy(fontSize = Lx.type.Size11, fontWeight = FontWeight.Bold),
                color = when (status) {
                    LxStatus.Run -> Lx.colors.Amber
                    LxStatus.Danger -> Lx.colors.Danger
                    else -> Lx.colors.Success
                },
            )
            if (!block.running) {
                Text(
                    text = formatMs(block.durationMs),
                    style = Lx.type.Mono12.copy(fontSize = Lx.type.Size10, color = Lx.colors.FgFaint),
                )
            }
        }

        // 输出（`.toolrow.open + .toolout`：默认收起，展开显示）。
        // 错误输出恒显（失败是必须看见的信息，藏起来就是「工具明明失败了却像成功」）。
        // 空判定对齐桌面 TerminalCard 的 empty 口径：**全行 trim 空才算空**
        //（只有空白/换行的输出 != null 也不是内容）——空框是「光有框里面空」的
        // 另一个来源。未结束 = 等待语义；已结束而空白 = 「（无输出）」占位
        //（错误输出除外：失败状态行本身就是要显示的信息，保留）。
        val output = block.output
        val outputBlank = output != null && output.split("\n").all { it.isBlank() }
        when {
            block.isError && output != null && !outputBlank -> FoldableOutput(output, danger = true)
            output != null && !outputBlank -> if (open) FoldableOutput(output, danger = false) else Unit
            block.running -> SmallEmpty("等待工具输出…")
            else -> SmallEmpty("（无输出）")
        }

        // 这次执行共享的附件（share_file——桌面端 ToolBlock 的 share-file 分支同
        // 语义：附件卡是主体，不展开就能看到文件/图片）。实时 toolResult 与历史
        // 回放同一份元数据；文件卡点按走 onOpenFile（下载）。
        if (block.attachments.isNotEmpty()) {
            UserAttachmentSection(
                atts = block.attachments,
                urlOf = urlOf,
                onOpenImage = { urls, i -> lightbox = urls to i },
                onOpenFile = onOpenFile,
                alignEnd = false,
            )
        }
    }
    lightbox?.let { (urls, i) ->
        ImageLightbox(urls = urls, initialIndex = i, onDismiss = { lightbox = null })
    }
}

/**
 * 工具输出折叠兜底：超过 8 行或 600 字符默认只显首 2 行 + 「展开」开关。
 *
 * 4_000 字符的截断上限（RealBackend.toolResult.take）意味着最坏情形仍是一大段
 * 等宽文本铺满屏幕——折叠是读侧兜底，写侧截断照旧。错误输出同样适用（首 2 行
 * 已足够判断「失败了」，全文点开看）。
 */
@Composable
private fun FoldableOutput(text: String, danger: Boolean) {
    val lines = text.split("\n")
    val foldable = lines.size > 8 || text.length > 600
    var open by remember(text) { mutableStateOf(false) }
    Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s4)) {
        val shown = if (foldable && !open) lines.take(2).joinToString("\n") + "\n…" else text
        // 输出 = 深色终端形态（原型 `.toolout`：TermBg/TermFg/r12）；错误染危险色
        ToolOut(text = shown, danger = danger)
        if (foldable) {
            Text(
                text = if (open) "收起" else "展开",
                style = Lx.type.Pill.copy(fontSize = Lx.type.Size10_5, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.FgMuted,
                modifier = Modifier.clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                ) { open = !open },
            )
        }
    }
}

/**
 * 子 Agent 派发卡：一行摘要（状态点 + 已派发 → 名字 + 任务/结论 + 状态词 + 子会话 id），
 *
 * 两个动作分得开（对齐桌面端 DispatchCard + docs/child-session-ui.md §2.3）：
 *  * **整行点按 = 进入子会话**（实时过程与完整时间线都在它自己的视图里）——
 *    这是唯一的主操作；入口**与有没有工具调用无关**（只输出文字的子 Agent 同样
 *    点得进去，否则主时间线上就完全没有这个派发的入口）；
 *  * 行尾 ⌄ = 展开卡内**子工具实时流**（chat.toolCall/toolResult 带 dispatch_id
 *    归并进来的轻量投影——桌面端「子会话标签页实时流」的安卓单页等价物）。
 */
@Composable
internal fun DispatchCard(
    block: ThreadBlock.Dispatch,
    onOpenChild: (String, String, String) -> Unit,
    urlOf: (String) -> String? = { null },
    onOpenFile: ((com.moyunteng.lxcode.remote.model.AttachmentMeta) -> Unit)? = null,
) {
    val status = when {
        block.isError -> LxStatus.Danger
        block.done -> LxStatus.Success
        else -> LxStatus.Run
    }
    val canOpen = canOpenChild(block.sessionId)
    val railColor = when (status) {
        LxStatus.Danger -> Lx.colors.Danger.copy(alpha = 0.72f)
        LxStatus.Success -> Lx.colors.BorderStrong
        else -> Lx.colors.Amber.copy(alpha = 0.78f)
    }
    val summaryText = when {
        !block.done -> {
            val activeTool = block.childRuns.lastOrNull { it.running }
            when {
                activeTool != null -> "${activeTool.title}…"
                block.task.isNotBlank() -> block.task.replace('\n', ' ').trim()
                else -> "执行中…"
            }
        }
        block.conclusion.isNotBlank() -> block.conclusion.replace('\n', ' ').trim()
        else -> block.task.replace('\n', ' ').trim()
    }
    var lightbox by remember { mutableStateOf<Pair<List<String>, Int>?>(null) }
    val rowShape = RoundedCornerShape(8.dp)

    // 极简时间线行（方案 A）：去大卡片外壳、无阴影、无粗边框，以 2dp 左侧轻轨道串联；
    // 整行即主入口，点击直接进入子会话临时视图。
    Column(
        Modifier
            .fillMaxWidth()
            .drawBehind {
                val barW = 2.dp.toPx()
                val vPad = 4.dp.toPx()
                val barH = (size.height - vPad * 2).coerceAtLeast(barW)
                drawRoundRect(
                    color = railColor,
                    topLeft = Offset(2.dp.toPx(), vPad),
                    size = Size(barW, barH),
                    cornerRadius = androidx.compose.ui.geometry.CornerRadius(barW, barW),
                )
            }
            .padding(start = 10.dp),
    ) {
        Row(
            Modifier
                .fillMaxWidth()
                .clip(rowShape)
                .clickable(enabled = canOpen) {
                    onOpenChild(block.sessionId, block.agentName, block.task)
                }
                .padding(horizontal = 8.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            LxStatusDot(status = status, size = 7.dp)
            Text(
                text = block.agentName.ifBlank { "Agent" },
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.Fg,
                maxLines = 1,
            )
            if (block.projectName.isNotBlank()) {
                Text(
                    text = "· ${block.projectName}",
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                )
            }
            if (summaryText.isNotBlank()) {
                Text(
                    text = "·",
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11),
                    color = Lx.colors.FgFaint,
                )
                Text(
                    text = summaryText,
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
            } else {
                Spacer(Modifier.weight(1f))
            }
            if (block.childTodosDone >= 0 && block.childTodosTotal > 0) {
                Text(
                    text = "${block.childTodosDone}/${block.childTodosTotal}",
                    style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.5.sp, fontWeight = FontWeight.Medium),
                    color = if (block.childTodosDone == block.childTodosTotal) Lx.colors.SuccessInk else Lx.colors.FgFaint,
                )
            }
            when (status) {
                LxStatus.Danger -> Text(
                    text = "失败",
                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.Danger,
                    modifier = Modifier
                        .clip(Lx.radius.PillShape)
                        .background(Lx.colors.DangerSoft)
                        .padding(horizontal = 6.dp, vertical = 1.dp),
                )
                LxStatus.Success -> Text(
                    text = "✓",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.Bold),
                    color = Lx.colors.SuccessInk,
                )
                else -> Text(
                    text = "执行中",
                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10_5, fontWeight = FontWeight.Medium),
                    color = Lx.colors.AmberInk,
                )
            }
            if (canOpen) {
                Icon(
                    imageVector = com.moyunteng.lxcode.design.token.LxIcons.ChevronRight,
                    contentDescription = "查看子会话",
                    tint = Lx.colors.FgFaint,
                    modifier = Modifier.size(13.dp),
                )
            }
        }

        // 成果文件例外保留：轻挂在时间线行下方，不再套厚卡片
        if (block.attachments.isNotEmpty()) {
            Column(
                Modifier.padding(start = 8.dp, top = 4.dp, bottom = 2.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = "成果文件",
                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgFaint,
                )
                UserAttachmentSection(
                    atts = block.attachments,
                    urlOf = urlOf,
                    onOpenImage = { urls, i -> lightbox = urls to i },
                    onOpenFile = onOpenFile,
                    alignEnd = false,
                )
            }
        }
    }
    lightbox?.let { (urls, i) ->
        ImageLightbox(urls = urls, initialIndex = i, onDismiss = { lightbox = null })
    }
}

/**
 * 连续工具调用折叠组（移动端高可读步骤摘要）：
 *  - 默认收起成 1 行语义摘要（运行中显示「正在读文件 xxx · 第 N 步」；完成后显示
 *    「已执行 N 步 · 读文件 ×5、搜代码 ×3」+ 总耗时），避免几十次工具调用刷屏；
 *  - 有出错步骤时即使折叠也会紧跟展示首条错误摘要行，确保失败不被藏起；
 *  - 点按头部平滑展开步骤列表，可逐条查看每个工具调用的参数与输出。
 */
@Composable
internal fun ToolGroupRow(
    state: AppState,
    blocks: List<ThreadBlock.Tool>,
) {
    val summary = summarizeToolGroup(blocks)
    var open by remember { mutableStateOf(false) }
    val status = when {
        summary.running -> LxStatus.Run
        summary.errorCount > 0 -> LxStatus.Danger
        else -> LxStatus.Success
    }
    val real = state.real
    val groupShape = RoundedCornerShape(12.dp)
    val interaction = remember { MutableInteractionSource() }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(groupShape)
            .background(Lx.colors.Surface)
            .border(
                width = 1.dp,
                color = if (summary.errorCount > 0 && !summary.running) {
                    Lx.colors.Danger.copy(alpha = 0.35f)
                } else {
                    Lx.colors.Border
                },
                shape = groupShape,
            ),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable(
                    interactionSource = interaction,
                    indication = null,
                ) { open = !open }
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                contentDescription = if (open) "收起步骤" else "展开步骤",
                tint = Lx.colors.FgFaint,
                modifier = Modifier
                    .size(15.dp)
                    .graphicsLayer { rotationZ = if (open) 90f else 0f },
            )
            LxStatusDot(status = status, size = 7.dp)
            Text(
                text = summary.headline,
                style = Lx.type.BodySmall.copy(
                    fontSize = Lx.type.Size12,
                    fontWeight = if (summary.running || summary.errorCount > 0) FontWeight.SemiBold else FontWeight.Medium,
                ),
                color = when {
                    summary.running -> Lx.colors.Fg
                    summary.errorCount > 0 -> Lx.colors.Danger
                    else -> Lx.colors.FgMuted
                },
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            val badge = when {
                summary.running -> "第 ${summary.total} 步"
                summary.totalDurationMs > 0L -> formatMs(summary.totalDurationMs)
                else -> "${summary.total} 步"
            }
            Text(
                text = badge,
                style = Lx.type.Mono12.copy(fontSize = Lx.type.Size10_5),
                color = if (summary.running) Lx.colors.Amber else Lx.colors.FgFaint,
                maxLines = 1,
            )
        }

        // 出错预览行：收起态下仍把首条失败原因直接露出来，无需展开才发现报错
        if (!open && !summary.running && summary.firstErrorPreview != null) {
            Text(
                text = summary.firstErrorPreview,
                style = Lx.type.Mono12.copy(fontSize = Lx.type.Size11),
                color = Lx.colors.Danger,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier
                    .fillMaxWidth()
                    .background(Lx.colors.Danger.copy(alpha = 0.06f))
                    .padding(horizontal = 12.dp, vertical = 6.dp),
            )
        }

        LxExpandable(visible = open) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 10.dp, end = 10.dp, bottom = 10.dp, top = 2.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                blocks.forEach { block ->
                    ToolCard(
                        block = block,
                        urlOf = { real.attachmentURL(it) },
                        onOpenFile = { att ->
                            downloadAttachment(
                                com.moyunteng.lxcode.remote.update.AppContextHolder.context,
                                real.attachmentURL(att.path) ?: "",
                                att.name,
                            )
                        },
                    )
                }
            }
        }
    }
}

/**
 * Antigravity 风格极简子代理归并触发行 + 点击弹层列表（对齐桌面端 DispatchGroupBlock.tsx）：
 *  - 常态仅占时间线里一行无边框极简文字（如「4 个子代理 运行中」/「2 个子代理 已完成」）；
 *  - 点按弹出精简「子代理」列表弹窗，逐项展示 2×2 四点运行矩阵/状态点 + 角色名 + 项目/任务摘要 + 清单进度，
 *    点击直达对应子会话；
 *  - 成果文件（share_file 回流附件）保持就地可见，不折叠隐藏，且图片点击支持灯箱大图预览。
 */
@Composable
internal fun DispatchGroupRow(
    state: AppState,
    blocks: List<ThreadBlock.Dispatch>,
    onOpenChild: (String, String, String) -> Unit,
) {
    val summary = summarizeDispatchGroup(blocks)
    var pickerOpen by remember { mutableStateOf(false) }
    var lightbox by remember { mutableStateOf<Pair<List<String>, Int>?>(null) }
    val allAttachments = remember(blocks) { blocks.flatMap { it.attachments } }
    val real = state.real

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .clip(RoundedCornerShape(6.dp))
                .clickable { pickerOpen = true }
                .padding(horizontal = 4.dp, vertical = 3.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (summary.running) {
                RunningMatrixDots()
            }
            Text(
                text = summary.lead,
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5),
                color = Lx.colors.FgFaint,
            )
            Text(
                text = summary.accent,
                style = Lx.type.BodySmall.copy(
                    fontSize = Lx.type.Size12_5,
                    fontWeight = FontWeight.Medium,
                ),
                color = when {
                    summary.running -> Lx.colors.Fg
                    summary.hasError -> Lx.colors.Danger
                    else -> Lx.colors.FgMuted
                },
            )
        }

        if (allAttachments.isNotEmpty()) {
            Column(
                Modifier.padding(start = 4.dp, top = 2.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = "成果文件",
                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgFaint,
                )
                UserAttachmentSection(
                    atts = allAttachments,
                    urlOf = { real.attachmentURL(it) },
                    onOpenImage = { urls, i -> lightbox = urls to i },
                    onOpenFile = { att ->
                        downloadAttachment(
                            com.moyunteng.lxcode.remote.update.AppContextHolder.context,
                            real.attachmentURL(att.path) ?: "",
                            att.name,
                        )
                    },
                    alignEnd = false,
                )
            }
        }
    }

    if (pickerOpen) {
        androidx.compose.ui.window.Dialog(onDismissRequest = { pickerOpen = false }) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.BorderStrong, RoundedCornerShape(14.dp))
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 6.dp, vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = "子代理",
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12, fontWeight = FontWeight.Medium),
                        color = Lx.colors.FgFaint,
                        modifier = Modifier.weight(1f),
                    )
                    Text(
                        text = "${summary.lead} · ${summary.accent}",
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11),
                        color = Lx.colors.FgMuted,
                    )
                }
                Column(
                    Modifier
                        .heightIn(max = 320.dp)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    blocks.forEach { block ->
                        val canOpen = canOpenChild(block.sessionId)
                        val roleLabel = buildString {
                            append(block.agentName.ifBlank { "子 Agent" })
                            if (block.projectName.isNotBlank()) {
                                append(" · ")
                                append(block.projectName)
                            }
                            val shortTask = block.task.replace('\n', ' ').trim()
                            if (shortTask.isNotEmpty()) {
                                append(" · ")
                                append(shortTask.take(26))
                                if (shortTask.length > 26) append("…")
                            }
                        }
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .clickable(enabled = canOpen) {
                                    pickerOpen = false
                                    onOpenChild(block.sessionId, block.agentName, block.task)
                                }
                                .padding(horizontal = 8.dp, vertical = 9.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Box(Modifier.size(14.dp), contentAlignment = Alignment.Center) {
                                when {
                                    !block.done -> RunningMatrixDots()
                                    block.isError -> Box(
                                        Modifier
                                            .size(6.dp)
                                            .background(Lx.colors.Danger, CircleShape),
                                    )
                                    else -> Box(
                                        Modifier
                                            .size(6.dp)
                                            .background(Lx.colors.Success, CircleShape),
                                    )
                                }
                            }
                            Text(
                                text = roleLabel,
                                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5),
                                color = if (canOpen) Lx.colors.Fg else Lx.colors.FgMuted,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (block.childTodosDone >= 0 && block.childTodosTotal > 0) {
                                Text(
                                    text = "${block.childTodosDone}/${block.childTodosTotal}",
                                    style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.5.sp),
                                    color = if (block.childTodosDone == block.childTodosTotal) Lx.colors.SuccessInk else Lx.colors.FgFaint,
                                )
                            }
                            if (block.done && block.isError) {
                                Text(
                                    text = "失败",
                                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
                                    color = Lx.colors.Danger,
                                    modifier = Modifier
                                        .clip(Lx.radius.PillShape)
                                        .background(Lx.colors.DangerSoft)
                                        .padding(horizontal = 6.dp, vertical = 1.dp),
                                )
                            }
                            if (canOpen) {
                                Icon(
                                    imageVector = com.moyunteng.lxcode.design.token.LxIcons.ChevronRight,
                                    contentDescription = "查看子会话",
                                    tint = Lx.colors.FgFaint,
                                    modifier = Modifier.size(13.dp),
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    lightbox?.let { (urls, i) ->
        ImageLightbox(urls = urls, initialIndex = i, onDismiss = { lightbox = null })
    }
}

/** Antigravity 风格 2×2 四点运行矩阵图标。 */
@Composable
private fun RunningMatrixDots() {
    val transition = rememberInfiniteTransition(label = "matrix")
    val a0 by transition.animateFloat(
        initialValue = 0.28f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(
            animation = keyframes {
                durationMillis = 1200
                0.28f at 0
                1f at 600
                0.28f at 1200
            },
        ),
        label = "d0",
    )
    val a1 by transition.animateFloat(
        initialValue = 0.28f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(
            animation = keyframes {
                durationMillis = 1200
                0.28f at 0
                1f at 600
                0.28f at 1200
            },
            initialStartOffset = StartOffset(200),
        ),
        label = "d1",
    )
    val a2 by transition.animateFloat(
        initialValue = 0.28f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(
            animation = keyframes {
                durationMillis = 1200
                0.28f at 0
                1f at 600
                0.28f at 1200
            },
            initialStartOffset = StartOffset(600),
        ),
        label = "d2",
    )
    val a3 by transition.animateFloat(
        initialValue = 0.28f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(
            animation = keyframes {
                durationMillis = 1200
                0.28f at 0
                1f at 600
                0.28f at 1200
            },
            initialStartOffset = StartOffset(400),
        ),
        label = "d3",
    )
    val dotColor = Lx.colors.FgMuted
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            Box(Modifier.size(3.dp).background(dotColor.copy(alpha = a0), CircleShape))
            Box(Modifier.size(3.dp).background(dotColor.copy(alpha = a1), CircleShape))
        }
        Row(horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            Box(Modifier.size(3.dp).background(dotColor.copy(alpha = a2), CircleShape))
            Box(Modifier.size(3.dp).background(dotColor.copy(alpha = a3), CircleShape))
        }
    }
}

/** 压缩块（原型 `.compactblock`：虚线边框 + 图标 +「**已压缩历史** · …」一行 + 可折叠摘要）。 */
/** 压缩块 Shape（原型 `.compactblock`：r12）。 */
private val CompactBlockShape = RoundedCornerShape(12.dp)

@Composable
internal fun CompactionCard(block: ThreadBlock.Compaction) {
    // 摘要可折叠（原型 `.compactblock` 点按整块切换；历史回放无摘要时点了也无展开体）
    var open by remember { mutableStateOf(false) }
    // 原型 `.compactblock`：**虚线**边框 + --soft 底 + r12 + padding 10/12 +
    // 图标（折叠线 SVG）+「**已压缩历史** · …」一行——可折叠行内块，不是卡片
    Row(
        Modifier
            .fillMaxWidth()
            .clip(CompactBlockShape)
            .background(Lx.colors.BorderSoft)
            .lxDashBorder(color = Lx.colors.BorderStrong, shape = CompactBlockShape)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) { open = !open }
            .padding(horizontal = Lx.space.s12, vertical = Lx.space.s10),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s10),
    ) {
        // 图标位（原型 `.compactblock .cic`：折叠线 + 箭头，15dp、--fg3）
        SmallIcon(
            Icons.AutoMirrored.Filled.KeyboardArrowRight,
            Lx.colors.FgFaint,
            size = 15,
        )
        Text(
            buildAnnotatedString {
                withStyle(SpanStyle(fontWeight = FontWeight.Bold, color = Lx.colors.Fg)) {
                    append(if (block.manual) "已压缩历史（手动）" else "已压缩历史")
                }
                if (block.shadowed > 0 || block.before > 0) {
                    withStyle(SpanStyle(color = Lx.colors.FgMuted)) {
                        append(" · ${block.shadowed} 条 · ${block.before} → ${block.after}")
                    }
                }
                if (block.summary.isNotBlank()) {
                    withStyle(SpanStyle(color = Lx.colors.FgMuted)) {
                        append(" · ${block.summary}")
                    }
                }
            },
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5),
            color = Lx.colors.FgMuted,
        )
    }
    LxExpandable(visible = open && block.summary.isNotBlank()) {
        Text(
            text = block.summary,
            style = Lx.type.BodySmall.copy(
                fontSize = Lx.type.Size12,
                lineHeight = (Lx.type.Size12.value * 1.6f).sp,
            ),
            color = Lx.colors.Fg,
            modifier = Modifier.padding(top = Lx.space.s6, start = 15.dp + Lx.space.s10),
        )
    }
}

/**
 * todo 清单块（对齐桌面端 aicss/TodoList.tsx + TodoList.module.css）：
 *
 *  - 头部一行可点（折叠/展开）：状态图标（全 done = 实心绿勾 / 有 active = 进度环
 *    （conic 进度扇 + 虚线外环，determinate = done/total）/ 其余 = 清单图标）+
 *    「任务清单」标题 + 右侧三段计数「✓N · ▶M · ○K」（done 段绿、active 段强调、
 *    pending 段 muted；三段恒在——为 0 的段也显示，一眼看到「还有什么没做」）；
 *    全 done 时整头显示「完成 N 项」（绿）。
 *  - 自动展开/收起（todo 契约批②）：有 active 项自动展开一次；全 done 自动收起；
 *    折叠态用户可随时手动覆盖。
 *  - 条目行：状态图标（done 绿勾 / active 箭头 / pending 虚线圆）+ 内容文字
 *    （done = muted + 删除线）。
 */
@Composable
internal fun TodoCard(items: List<com.moyunteng.lxcode.remote.model.TodoItem>) {
    // 空清单 = 还没有可显示的任务——渲染出来就是「光有框里面空」（用户报的现象）。
    // 空清单一律不画；「清单清空」的语义由 reducer 处理（todo.updated 空 items
    // 移除既有 Todo 块，恢复到无清单态），UI 不再兜一层占位框。
    if (items.isEmpty()) return
    val done = items.count { it.status == "done" }
    val active = items.count { it.status == "active" }
    val pending = items.size - done - active
    val running = active > 0
    val allDone = items.isNotEmpty() && done == items.size
    val pct = if (items.isEmpty()) 0f else done.toFloat() / items.size
    // 自动展开/收起（对齐桌面端 useEffect([running, allDone])）
    var collapsed by remember { mutableStateOf(allDone) }
    LaunchedEffect(running, allDone) {
        if (running) collapsed = false
        else if (allDone) collapsed = true
    }
    // 当前任务（`.pnow`）：第一个 active 条目；全部完成时显示「全部完成」
    val currentTask = items.firstOrNull { it.status == "active" }?.content
    // 进度条动画（`.pbar i`：width 300ms 标准曲线过渡）
    val barProgress by lxAnimateFloat(target = pct)

    Column(
        Modifier
            .fillMaxWidth()
            // 原型 `.planbar`：`box-shadow: var(--shadow-card)` + r12 + padding 10/13
            .cardShadow(Lx.radius.CardShape)
            .clip(Lx.radius.CardShape)
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.Border, Lx.radius.CardShape)
            .padding(horizontal = 13.dp, vertical = 10.dp),
    ) {
        // 头部（可点折叠；`.ph`：状态图标位 + 标题 + 当前任务 + N/M 进度 + caret）
        Row(
            Modifier
                .fillMaxWidth()
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                ) { collapsed = !collapsed }
                .padding(vertical = Lx.space.s6),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            // 状态图标位：16dp 槽位里三态切换（完成勾 / 运行进度扇 / 清单图标）
            Box(Modifier.size(16.dp), contentAlignment = Alignment.Center) {
                when {
                    allDone -> Icon(
                        imageVector = Icons.Filled.CheckCircle,
                        contentDescription = null,
                        tint = Lx.colors.SuccessInk,
                        modifier = Modifier.size(15.dp),
                    )
                    running -> TodoProgressRing(progress = pct, size = 13.dp)
                    else -> SmallIcon(Icons.Filled.Checklist, Lx.colors.FgFaint, size = 13)
                }
            }
            Text(
                text = "任务清单",
                style = Lx.type.BodySmall.copy(
                    fontSize = Lx.type.Size13,
                    fontWeight = FontWeight.Bold,
                ),
                color = Lx.colors.Fg,
            )
            // 当前任务（`.pnow`：灰字、截断、只在头部行宽允许时可见）
            if (currentTask != null) {
                Text(
                    text = currentTask,
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
            }
            Spacer(Modifier.weight(1f))
            if (allDone) {
                Text(
                    text = "完成 ${items.size} 项",
                    style = Lx.type.BodySmall.copy(
                        fontSize = Lx.type.Size12,
                        fontWeight = FontWeight.Medium,
                    ),
                    color = Lx.colors.SuccessInk,
                )
            } else {
                // N/M 进度（`.pprog`：done 数加重 + /total，成功绿）
                Row(verticalAlignment = Alignment.Bottom) {
                    Text(
                        text = "$done",
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12_5, fontWeight = FontWeight.Bold),
                        color = Lx.colors.SuccessInk,
                    )
                    Text(
                        text = "/${items.size}",
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5, fontWeight = FontWeight.SemiBold),
                        color = Lx.colors.SuccessInk,
                    )
                }
            }
            Icon(
                imageVector = Icons.Filled.KeyboardArrowDown,
                contentDescription = if (collapsed) "展开任务清单" else "折叠任务清单",
                tint = Lx.colors.FgFaint,
                modifier = Modifier
                    .size(14.dp)
                    .graphicsLayer { rotationZ = if (collapsed) 0f else 180f },
            )
        }
        // 进度条（`.pbar`：4dp 高、圆角全、--soft 轨道 + 成功绿进度；宽度 300ms 过渡）
        Box(
            Modifier
                .fillMaxWidth()
                .padding(top = Lx.space.s2)
                .height(4.dp)
                .clip(RoundedCornerShape(999.dp))
                .background(Lx.colors.BorderSoft),
        ) {
            Box(
                Modifier
                    .fillMaxWidth(barProgress)
                    .height(4.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Lx.colors.SuccessInk),
            )
        }
        // 条目列表（折叠：高度 + 淡入淡出；展开头部一行汇总「已完成 N · 进行中 M · 待办 K」）
        LxExpandable(visible = !collapsed) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(top = Lx.space.s4, bottom = Lx.space.s6),
                verticalArrangement = Arrangement.spacedBy(Lx.space.s8),
            ) {
                Text(
                    text = "已完成 $done · 进行中 $active · 待办 $pending",
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgFaint,
                )
                items.forEachIndexed { i, item ->
                    val isDone = item.status == "done"
                    val isActive = item.status == "active"
                    Row(
                        Modifier
                            .fillMaxWidth()
                            // todo 条目入场：translateY(-7dp) + 淡入，360ms 标准曲线，每项延迟 i*50ms
                            .lxEnter(spec = LxEnterSpec.TodoItemIn, delayMillis = i * 50),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(9.dp),
                    ) {
                        // 状态图标：done 绿勾 / active 箭头（强调）/ pending 虚线圆
                        when {
                            isDone -> Icon(
                                imageVector = Icons.Filled.CheckCircle,
                                contentDescription = null,
                                tint = Lx.colors.SuccessInk,
                                modifier = Modifier.size(15.dp),
                            )
                            isActive -> SmallIcon(Icons.Filled.KeyboardArrowRight, Lx.colors.Fg, size = 15)
                            else -> Box(
                                Modifier
                                    .size(13.dp)
                                    .border(1.2.dp, Lx.colors.FgFaint, CircleShape),
                            )
                        }
                        Text(
                            text = item.content,
                            style = Lx.type.BodySmall.copy(
                                fontSize = Lx.type.Size12_5,
                                textDecoration = if (isDone) TextDecoration.LineThrough else null,
                            ),
                            color = when {
                                isDone -> Lx.colors.FgFaint
                                isActive -> Lx.colors.Fg
                                else -> Lx.colors.FgMuted
                            },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }
}

/**
 * 头部进度环（桌面端 .todoHeadPie：conic 进度扇 + 虚线外环，13dp）。
 * 进度 = done/total（determinate fill）；进度弧走 400ms 过渡（--todo-pie transition）。
 */
@Composable
private fun TodoProgressRing(progress: Float, size: androidx.compose.ui.unit.Dp) {
    val animated by lxAnimateFloat(target = progress)
    // token 读取在 composable 上下文（draw lambda 里读不了 CompositionLocal）
    val track = Lx.colors.FgFaint
    val pie = Lx.colors.Fg
    Canvas(Modifier.size(size)) {
        val ringPx = 1.6.dp.toPx()
        val r = this.size.minDimension / 2 - ringPx / 2
        // 虚线外环（对齐 pending 条目的虚线圆语义——.todoHeadPieRing）
        drawCircle(
            color = track,
            radius = r,
            style = Stroke(width = ringPx, pathEffect = PathEffect.dashPathEffect(floatArrayOf(3f, 4f))),
        )
        // 进度扇：从 12 点方向顺时针（conic-gradient 同语义），扇心留虚线环可见的空腔
        val pieR = r - ringPx
        if (pieR > 0) {
            drawArc(
                color = pie,
                startAngle = -90f,
                sweepAngle = 360f * animated,
                useCenter = true,
                topLeft = Offset(this.size.width / 2 - pieR, this.size.height / 2 - pieR),
                size = Size(pieR * 2, pieR * 2),
            )
        }
    }
}

/** 错误块（--danger 色 + 错误文案）。 */
@Composable
internal fun ErrorBlock(message: String) {
    Row(
        Modifier
            .fillMaxWidth()
            .clip(Lx.radius.RowShape)
            .background(Lx.colors.DangerSoft)
            .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
    ) {
        SmallIcon(Icons.Filled.ErrorOutline, Lx.colors.Danger, size = 14)
        Text(
            text = message,
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
            color = Lx.colors.Danger,
            modifier = Modifier.weight(1f),
        )
    }
}

// ===== Markdown 渲染（自写子集 → Compose，见 md/MarkdownParser.kt）=====

/** Markdown 正文样式（行高 1.71 那档，原 AssistantBlock 正文的基线）。 */
@Composable
private fun mdBodyStyle(): TextStyle = Lx.type.Body.copy(
    fontSize = Lx.type.Size14,
    lineHeight = (Lx.type.Size14.value * 1.71f).sp,
)

/**
 * Markdown 块渲染：把 [parseMarkdown] 的块列表映射成 Compose 组件。
 *
 * 视觉对齐 design token：代码块底 = --code-bg（Lx.colors.CodeBg，Common.CodeBlock 同源）、
 * 行内 code 底 = --border-soft 派生、引用 = --border-soft 底、标题按级别加粗缩放。
 * 链接（行内 [text](url) 与裸 URL）走 LinkAnnotation.Url——点击 ACTION_VIEW，
 * 无浏览器时系统弹「没有应用」（与桌面端容错一致，不额外拦截）。
 *
 * 与打字机协同：[text] 是**已显示文本**（两段渲染的 committed 或 tail，见
 * AssistantBlock）——committed 只在整行完成时变化（remember 恒命中，零解析），
 * 每帧重解析的只有 tail；解析本身 remember(text)（文本没变不重算）。
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun MarkdownBody(text: String, modifier: Modifier = Modifier) {
    val blocks = remember(text) { parseMarkdown(text) }
    val body = mdBodyStyle()
    // 块间呼吸感（对齐桌面端 thread.css markdown 块节奏：列表 margin 12px、
    // 引用 16px、表格 12~16px——手机窄屏按比例取 12dp 一档）；段间空行的
    // 段距单独给（.md-para margin-top: 1em ≈ 14px，手机取 14dp）。
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(Lx.space.s12)) {
        blocks.forEach { block ->
            when (block) {
                is MdBlock.Paragraph -> MdText(
                    block.spans,
                    style = body,
                    color = Lx.colors.Fg,
                    // 空行后的段落给段距（桌面端 .md-para { margin-top: 1em }，
                    // 正文 14px → 1em = 14px；手机窄屏取同值 14dp）
                    modifier = if (block.gap) Modifier.padding(top = 14.dp) else Modifier,
                )
                is MdBlock.Heading -> MdText(
                    spans = block.spans,
                    style = body.copy(
                        fontWeight = FontWeight.Bold,
                        // 标题缩放：token 只有 9.5~14 一档（桌面端 h1/h2 同样 14~16 区间），
                        // 安卓取 14sp 加粗为最大、13sp 次级——不发明新 token
                        fontSize = if (block.level <= 2) Lx.type.Size14 else Lx.type.Size13,
                    ),
                    color = Lx.colors.Fg,
                )
                is MdBlock.CodeBlock -> {
                    val context = LocalContext.current
                    val copied = stringResource(R.string.copied)
                    Box(
                        Modifier
                            .combinedClickable(
                                // 长按复制代码原文（ClipboardManager）——与 Common.CodeBlock
                                // 同一手势，两处渲染路径都要覆盖。
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                onClick = {},
                                onLongClick = { copyToClipboard(context, block.code, copied) },
                            )
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(Lx.radius.r10))
                            .background(Lx.colors.CodeBg)
                            // 桌面端 .tool-result（代码围栏同款）：padding 10px 14px
                            .padding(horizontal = Lx.space.s12, vertical = Lx.space.s10),
                    ) {
                    SelectionContainer {
                        Text(
                            text = block.code,
                            style = Lx.type.Mono12.copy(
                                fontSize = Lx.type.Size11,
                                lineHeight = (Lx.type.Size11.value * 1.5f).sp,
                            ),
                            color = Lx.colors.FgMuted,
                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                        )
                    }
                    // 可见复制角标（Material ContentCopy，浅色淡显）：点按 = 整块
                    // 复制 + Toast；长按整块复制手势保留（combinedClickable 在外层
                    // Box 上，角标自己的 clickable 会消费点按不冒泡）。
                    CodeCopyBadge(text = block.code)
                }
                }
                is MdBlock.Hr -> Box(
                    // .md-hr：0.5px hairline、--border-strong、上下 24px margin
                    Modifier
                        .fillMaxWidth()
                        .padding(vertical = Lx.space.s10)
                        .height(0.5.dp)
                        .background(Lx.colors.BorderStrong),
                )
                is MdBlock.Listing -> Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    block.items.forEachIndexed { idx, item ->
                        Row(
                            // 嵌套缩进：每级 14dp（桌面端 .md-li { padding-left: level*14 }）
                            modifier = Modifier.padding(start = (item.level * 14).dp),
                            horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
                        ) {
                            Text(
                                // 真实 marker：有序 = 「N.」（块内递增），无序 = 「·」
                                text = if (block.ordered) "${idx + 1}." else "·",
                                style = Lx.type.Mono12.copy(
                                    fontSize = Lx.type.Size12_5,
                                    lineHeight = (Lx.type.Size12_5.value * 1.71f).sp,
                                ),
                                color = Lx.colors.FgMuted,
                            )
                            MdText(item.spans, style = body, color = Lx.colors.Fg, modifier = Modifier.weight(1f))
                        }
                    }
                }
                is MdBlock.Quote -> {
                    // token 读取必须在 composable 上下文（drawBehind lambda 里读不了）
                    val quoteBar = Lx.colors.FgFaint
                    Column(
                        // .md-quote：左侧 2px 边条（--fg-faint）+ 左 14px 内距 + muted 文字
                        //——不用整块底色（桌面端引用语言是边条不是色块）
                        Modifier
                            .fillMaxWidth()
                            .drawBehind {
                                drawRect(
                                    color = quoteBar,
                                    topLeft = Offset.Zero,
                                    size = Size(2.dp.toPx(), size.height),
                                )
                            }
                            .padding(start = Lx.space.s14),
                        verticalArrangement = Arrangement.spacedBy(Lx.space.s2),
                    ) {
                        block.paragraphs.forEach { p ->
                            MdText(
                                p,
                                style = Lx.type.Body.copy(
                                    fontSize = Lx.type.Size14,
                                    lineHeight = (Lx.type.Size14.value * 1.71f).sp,
                                ),
                                color = Lx.colors.FgMuted,
                            )
                        }
                    }
                }
                is MdBlock.Table -> MdTable(block)
            }
        }
    }
}

/**
 * 表格渲染：边框（--border-strong）+ 斑马线（--border-soft，隔行低饱和填充）+
 * 表头加粗 + 整表 horizontalScroll（宽表格横滚，不挤压单元格）。
 * 列宽 = 每列最宽单元格的单行宽度（maxIntrinsicWidth），整表等列对齐。
 * 表头底色 / 斑马线 / 网格线统一画在外层 Box 的 drawBehind——几何在 measure
 * 期算出写进 State、draw 期消费（cell 高度不满行高，背景画在 cell 上会漏底）。
 * 单元格文本走 [MdText]（内联粗体/代码/链接不丢）；视觉 token：表头 CodeBg、
 * 斑马线 BorderSoft、网格 BorderStrong——与代码块同一套底色语言。
 */
@Composable
private fun MdTable(block: MdBlock.Table) {
    val border = Lx.colors.BorderStrong
    val zebra = Lx.colors.BorderSoft
    val headerBg = Lx.colors.CodeBg
    val body = mdBodyStyle().copy(lineHeight = (Lx.type.Size13.value * 1.5f).sp)
    val headerStyle = body.copy(fontWeight = FontWeight.Bold)
    // 单元格内距（桌面端 .md-table th/td { padding: 9px 14px }，首末列去侧距——
    // 手机窄屏列宽金贵，横向减到 10dp）
    val padH = 10.dp
    val padV = 9.dp
    val ncols = block.header.size
    // 网格几何：列分隔 x 坐标 / 行分隔 y 坐标 / 总宽高。measure 期写入、
    // draw 期读取（draw 不反哺 measure，无重排环；首帧 draw 前 measure 已完成）。
    val grid = remember { mutableStateOf(MdGridGeometry(emptyList(), emptyList(), 0f, 0f)) }
    Box(
        Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .clip(RoundedCornerShape(Lx.radius.r8))
            .border(0.5.dp, border, RoundedCornerShape(Lx.radius.r8))
            .drawBehind {
                val g = grid.value
                // 表头底 + 斑马线（奇数数据行）
                if (g.height > 0f && g.rowY.isNotEmpty()) {
                    drawRect(headerBg, topLeft = Offset.Zero, size = Size(g.width, g.rowY.first()))
                    g.rowY.drop(1).forEachIndexed { idx, y ->
                        val top = g.rowY[idx]
                        if (idx % 2 == 0) drawRect(zebra, topLeft = Offset(0f, top), size = Size(g.width, y - top))
                    }
                }
                // 网格线：列分隔（首末不画——外框已画）+ 行分隔（含表头底线）
                val hairline = 0.5.dp.toPx()
                g.colX.forEach { x -> drawLine(border, Offset(x, 0f), Offset(x, g.height), hairline) }
                g.rowY.forEach { y -> drawLine(border, Offset(0f, y), Offset(g.width, y), hairline) }
            },
    ) {
        Layout(
            content = {
                block.header.forEach { cell ->
                    Box(Modifier.padding(horizontal = padH, vertical = padV)) {
                        MdText(cell, headerStyle, color = Lx.colors.Fg)
                    }
                }
                block.rows.forEach { row ->
                    row.forEach { cell ->
                        Box(Modifier.padding(horizontal = padH, vertical = padV)) {
                            MdText(cell, body, color = Lx.colors.Fg)
                        }
                    }
                }
            },
        ) { measurables, _ ->
            // 1) 列宽 = 该列最宽单元格（单行宽度；超宽靠外层横滚，不挤压）
            val colW = IntArray(ncols)
            measurables.forEachIndexed { idx, m ->
                val w = m.maxIntrinsicWidth(0)
                val col = idx % ncols
                if (w > colW[col]) colW[col] = w
            }
            // 2) 按列宽测量（固定宽——同列 cell 同宽，右缘对齐成网格；高不限）
            val placeables = measurables.mapIndexed { idx, m ->
                val w = colW[idx % ncols]
                m.measure(Constraints(minWidth = w, maxWidth = w))
            }
            // 3) 行高 = 行内最高 cell
            val rowH = IntArray(block.rows.size + 1) { 0 }
            placeables.forEachIndexed { idx, p ->
                val r = idx / ncols
                if (p.height > rowH[r]) rowH[r] = p.height
            }
            val totalW = colW.sum()
            val totalH = rowH.sum()
            // 4) 网格几何：列分隔 = 累计列宽（末列前止）；行分隔 = 累计行高（末行前止）
            val colX = buildList {
                var x = 0
                for (c in 0 until ncols - 1) { x += colW[c]; add(x.toFloat()) }
            }
            val rowY = buildList {
                var y = 0
                for (r in 0 until rowH.size - 1) { y += rowH[r]; add(y.toFloat()) }
            }
            grid.value = MdGridGeometry(colX, rowY, totalW.toFloat(), totalH.toFloat())
            layout(totalW, totalH) {
                var y = 0
                for (r in rowH.indices) {
                    var x = 0
                    for (c in 0 until ncols) {
                        val p = placeables[r * ncols + c]
                        p.place(x, y + (rowH[r] - p.height) / 2) // 行内垂直居中
                        x += colW[c]
                    }
                    y += rowH[r]
                }
            }
        }
    }
}

/** 表格网格几何（measure 期产出 → draw 期消费，见 [MdTable]）。 */
private data class MdGridGeometry(
    val colX: List<Float>,
    val rowY: List<Float>,
    val width: Float,
    val height: Float,
)

/** 一个块的 AnnotatedString 渲染（粗/斜/code 样式 + 链接点击）。 */
@Composable
private fun MdText(
    spans: List<MdSpan>,
    style: TextStyle,
    modifier: Modifier = Modifier,
    color: androidx.compose.ui.graphics.Color,
) {
    // token 读取在 composable 上下文，字符串组装是纯函数（remember 记住成品）
    val mono = Lx.type.Mono
    val codeBg = Lx.colors.BorderSoft
    val linkInk = Lx.colors.SuccessInk
    val annotated = remember(spans, mono, codeBg, linkInk) { spansToAnnotatedString(spans, mono, codeBg, linkInk) }
    // 行内 code 的区间表（AnnotatedString 坐标）：draw 期按行盒逐行画边框圆角
    //（原型 `.msg-ai .txt code`：1px --line 边 + radius 5 + padding 1px 5px）。
    // SpanStyle 画不出边框，边框只能自绘——drawWithContent 先 drawContent()
    // 再画边框（边框叠在文字之上；不调 drawContent 会让整个 Text 不绘制），
    // layoutResult 由 onTextLayout 捕获。
    val codeRanges = remember(annotated) {
        annotated.spanStyles
            .filter { it.item.background == codeBg }
            .map { it.start..it.end }
    }
    val codeBorder = Lx.colors.Border
    val layoutState = remember { mutableStateOf<androidx.compose.ui.text.TextLayoutResult?>(null) }
    val codeDecoration = if (codeRanges.isEmpty()) Modifier else Modifier
        .drawWithContent {
            drawContent()
            val layout = layoutState.value ?: return@drawWithContent
            // 逐行求交画每行的 code 段：同一区间跨行时每行各画一段；x 用区间内
            // 字符的包围盒取（getLineLeft/Right 是整行盒，行内 code 不占满一行）；
            // 上下沿用行盒（行高 1.71 里 code 与正文同行高）。padding 1px 5px 对应
            // 边框向外扩的 pad（原型 `.msg-ai .txt code` 同一几何）。
            val padX = 5.dp.toPx()
            val padY = 1.dp.toPx()
            val rPx = 5.dp.toPx()
            for (range in codeRanges) {
                for (i in 0 until layout.lineCount) {
                    val lineStart = layout.getLineStart(i)
                    val lineEnd = layout.getLineEnd(i, visibleEnd = true)
                    val s = maxOf(range.first, lineStart)
                    val e = minOf(range.last, lineEnd)
                    if (s >= e) continue
                    val x0 = layout.getBoundingBox(s).left - padX
                    val x1 = layout.getBoundingBox(e - 1).right + padX
                    val top = layout.getLineTop(i) - padY
                    val bottom = layout.getLineBottom(i) + padY
                    drawRoundRect(
                        color = codeBorder,
                        topLeft = Offset(x0, top),
                        size = Size(x1 - x0, bottom - top),
                        cornerRadius = CornerRadius(rPx, rPx),
                        style = Stroke(width = 1.dp.toPx()),
                    )
                }
            }
        }
    // 行高：桌面端 markdown 规范 14px/1.71 已在 style 里给足——这里补
    // lineHeight 缺省兜底（lineHeight 未指定时 Compose 用字体默认 ≈1.2，
    // 中文正文会显挤；调用方都传了 mdBodyStyle，此兜底只防御其他入口）
    Text(
        text = annotated,
        style = if (style.lineHeight == TextUnit.Unspecified) {
            style.copy(lineHeight = (style.fontSize.value * 1.45f).sp)
        } else style,
        color = color,
        onTextLayout = { layoutState.value = it },
        modifier = modifier.then(codeDecoration),
    )
}

/**
 * span 列表 → AnnotatedString（纯函数；token 由调用方传入）。
 * 链接用 LinkAnnotation.Url（compose 1.7 Text 原生处理点击 + 无障碍语义）；
 * 行内 code 底色用 --border-soft（token 低饱和填充）。
 */
private fun spansToAnnotatedString(
    spans: List<MdSpan>,
    mono: androidx.compose.ui.text.font.FontFamily,
    codeBg: androidx.compose.ui.graphics.Color,
    linkInk: androidx.compose.ui.graphics.Color,
): androidx.compose.ui.text.AnnotatedString {
    val builder = androidx.compose.ui.text.AnnotatedString.Builder()
    for (s in spans) {
        val start = builder.length
        builder.append(s.text)
        val end = builder.length
        if (s.link != null) {
            // LinkAnnotation.Url：Text 自动处理点按（ACTION_VIEW 由系统解析）
            builder.addLink(
                androidx.compose.ui.text.LinkAnnotation.Url(
                    s.link,
                    androidx.compose.ui.text.TextLinkStyles(
                        style = androidx.compose.ui.text.SpanStyle(
                            color = linkInk,
                            textDecoration = androidx.compose.ui.text.style.TextDecoration.Underline,
                        ),
                    ),
                ),
                start,
                end,
            )
            continue
        }
        if (!s.bold && !s.italic && !s.code && !s.strike) continue
        builder.addStyle(
            androidx.compose.ui.text.SpanStyle(
                fontWeight = if (s.bold) FontWeight.Bold else null,
                fontStyle = if (s.italic) androidx.compose.ui.text.font.FontStyle.Italic else null,
                background = if (s.code) codeBg else androidx.compose.ui.graphics.Color.Unspecified,
                fontFamily = if (s.code) mono else null,
                textDecoration = if (s.strike) androidx.compose.ui.text.style.TextDecoration.LineThrough else null,
            ),
            start,
            end,
        )
    }
    return builder.toAnnotatedString()
}

// ===== 生成中指示（三点跳动；design 动效门控复用）=====

/** 「生成中」打字指示：三个 6dp 圆点波动（跳字机节奏），motionAllowed 门控。
 *  原型 `.typing`：inline-flex gap 4 + padding 4px 0——垂直 padding 给上浮的
 *  3dp 留出余量（不垫的话上浮帧会被裁）。 */
@Composable
internal fun TypingIndicator(modifier: Modifier = Modifier) {
    Row(
        modifier = modifier.padding(vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        TypingDots(dotSize = 6.dp, gap = 4.dp)
    }
}

/**
 * 三点跳动圆点（typing dots）：对齐原型 `.typing i { animation: tp 1.2s
 * ease-in-out infinite }` + `@keyframes tp { 0%,60%,100% { opacity:.3;
 * translateY(0) } 30% { opacity:1; translateY(-3px) } }`——周期 1.2s 的非对称
 * 波（30% 处到峰：亮 + 上浮 3px，其余时间回落到 0.3 透明度），点色 --fg3，
 * 相位差 0.15s/点（Compose 无 startDelay，用 StartOffset 实现）。
 * 门控关闭（reduced-motion / 调试开关）时三点恒亮静态——不消失（空闲≠在动，
 * 但「动效关了指示也该看得见」与 lxCaret 的 reduced-motion 纪律同源）。
 */
@Composable
internal fun TypingDots(dotSize: androidx.compose.ui.unit.Dp, gap: androidx.compose.ui.unit.Dp) {
    val motion = LocalLxMotionEnabled.current
    Row(horizontalArrangement = Arrangement.spacedBy(gap)) {
        repeat(3) { i ->
            val alpha: Float
            val dy: Float
            if (motion) {
                val transition = rememberInfiniteTransition(label = "lx-typing-$i")
                val a by transition.animateFloat(
                    initialValue = 0.3f,
                    targetValue = 1f,
                    animationSpec = infiniteRepeatable(
                        // 0%→30% 升到峰（Opacity 0.3→1），30%→100% 落回：
                        // keyframes 按原型 tp 的三个停靠点折算（整轮 1200ms）
                        animation = keyframes {
                            durationMillis = 1200
                            0.3f at 0
                            1.0f at 360 // 30%：峰 = 全亮 + 上浮 3dp
                            0.3f at 1200 // 100%：落回基线
                        },
                        // 相位差：每点前移 i*150ms（nth-child 2/3 的 .15s/.3s delay）
                        initialStartOffset = StartOffset(i * 150),
                    ),
                    label = "lx-typing-alpha-$i",
                )
                alpha = a
                dy = -((a - 0.3f) / 0.7f).coerceIn(0f, 1f) * 3f // 峰值 a=1 → 上浮 -3dp，谷值 a=0.3 → 0dp
            } else {
                alpha = 0.6f
                dy = 0f
            }
            Box(
                Modifier
                    .offset(y = dy.dp)
                    .size(dotSize)
                    .alpha(alpha)
                    .background(Lx.colors.FgFaint, CircleShape),
            )
        }
    }
}

// ===== 子会话临时视图（点派发卡进入；桌面端「临时视图」的安卓等价物）=====

/**
 * 子会话视图页：标题 = Agent 名 + 任务摘要，块流 = childBlocks（实时双投），
 * 返回回主会话（主会话状态全程未动，重开数据不丢）。
 *
 * 结构是 ThreadScreen 的精简投影：无输入区（子会话由主 Agent 驱动，用户不直接
 * 发言——对齐桌面端临时视图只读）、无统计胶囊/上下文环；确认门用同一只
 * LxConfirmDialog（confirm 带 dispatch_id 的子确认正常弹，裁决走 resolveChildConfirm）。
 */
@Composable
internal fun ChildThreadView(state: AppState) {
    val real = state.real
    val childId = real.viewChildSessionId ?: return

    // ===== 子会话输入框（2026-12 五项能力补齐 ①）：空闲可用，发送 = chat.send
    // 子会话 id（对子 Agent 直发续跑指令）；busy 时禁用 + 停止钮可见（③ 合并）。
    var childInput by remember(childId) { mutableStateOf("") }

    // 返回键：先回主会话（消费），不退会话页
    BackHandler { real.closeChildSession() }

    // toast 用的 context（组合期取一次；回调里读 LocalContext 不是组合上下文）
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    // ===== sticky-follow（对齐主会话 ThreadScreen 的同一套语义，2026-12 用户报
    // 「子会话页里滚动框不跟随」）=====
    var sticky by remember { mutableStateOf(true) }
    val listState = rememberLazyListState()

    /** 最后一个条目的 0-based 下标：优先以 layoutInfo.totalItemsCount - 1 为准，
     *  避免 loading / typing / processing 项变动导致差 1 偏移。 */
    fun lastItemIndex(): Int {
        val total = listState.layoutInfo.totalItemsCount
        if (total > 0) return total - 1
        return (threadBlocksWithDaySeps(real.childBlocks).size - 1 + if (real.childBusy) 1 else 0).coerceAtLeast(0)
    }

    /** 是否已在列表**真正的底部**：最后条目的底边进入视口可视区（对齐主会话
     *  bottomAligned 的口径——最后一个条目可见 ≠ 在底，超高块会误判）。 */
    fun childBottomAligned(): Boolean {
        val info = listState.layoutInfo
        if (info.visibleItemsInfo.isEmpty()) return true
        val last = info.visibleItemsInfo.lastOrNull { it.index == lastItemIndex() } ?: return false
        return last.offset + last.size <= info.viewportEndOffset - info.afterContentPadding
    }

    // 用户拖拽流：开始拖拽时若不在底部 = 在翻历史，解除跟随；拖拽结束停在底部则恢复。
    LaunchedEffect(listState) {
        listState.interactionSource.interactions.collect { interaction ->
            when (interaction) {
                is DragInteraction.Start -> if (!childBottomAligned()) sticky = false
                is DragInteraction.Stop, is DragInteraction.Cancel -> sticky = childBottomAligned()
            }
        }
    }

    /** 滚到列表**真正的底部**：先 scrollToItem（超高块只顶对齐），再按
     *  「条目底边 − 视口底」的实测差值逐帧收敛补滚（最多 6 帧——异步内容量高
     *  的兜底；scrollBy 在可滚范围尽头自动钳住）。 */
    suspend fun snapToChildBottom() {
        if (real.childBlocks.isEmpty()) return
        listState.scrollToItem(lastItemIndex())
        repeat(6) {
            withFrameNanos { }
            if (!listState.canScrollForward) return
            val info = listState.layoutInfo
            val last = info.visibleItemsInfo.lastOrNull { it.index == lastItemIndex() } ?: return
            val delta = last.offset + last.size - (info.viewportEndOffset - info.afterContentPadding)
            if (delta > 0) listState.scrollBy(delta.toFloat())
            else listState.scrollBy(1_000_000f)
        }
    }

    // 历史装载完成滚到底（初始打开 = 最新消息），并把跟随置真。
    LaunchedEffect(real.childHistoryVersion) {
        if (real.childHistoryVersion > 0 && real.childBlocks.isNotEmpty()) {
            snapToChildBottom()
            sticky = true
        }
    }
    // 新块到达（块数变化）：sticky 时跟到底。
    LaunchedEffect(real.childBlocks.size) {
        if (real.childBlocks.isNotEmpty() && sticky) snapToChildBottom()
    }
    // 按流式版本事件驱动补滚（替代 60-120Hz 空转循环）
    LaunchedEffect(real.childBusy, real.childStreamVersion, real.childBlocks.size) {
        if (!real.childBusy || !sticky) return@LaunchedEffect
        repeat(4) {
            withFrameNanos { }
            if (!sticky || !listState.canScrollForward) return@LaunchedEffect
            val info = listState.layoutInfo
            val last = info.visibleItemsInfo.lastOrNull { it.index == lastItemIndex() }
            val delta = last?.let { it.offset + it.size - (info.viewportEndOffset - info.afterContentPadding) } ?: 0
            if (delta > 0) listState.scrollBy(delta.toFloat()) else return@LaunchedEffect
        }
    }
    val showJumpToBottom = !sticky && real.childBlocks.isNotEmpty()

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        // 顶栏：返回主会话 + 「子会话」标签 + Agent 名/任务摘要
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Surface)
                .padding(horizontal = Lx.space.s6, vertical = Lx.space.s6),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
        ) {
            LxIconButton(onClick = { real.closeChildSession() }) {
                Icon(
                    imageVector = Icons.Filled.KeyboardArrowLeft,
                    contentDescription = "返回主会话",
                    tint = Lx.colors.FgMuted,
                    modifier = Modifier.size(20.dp),
                )
            }
            Column(Modifier.weight(1f)) {
                Text(
                    text = real.childViewTitle.ifBlank { "子会话" },
                    style = Lx.type.ListTitle,
                    color = Lx.colors.Fg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = "子会话 · " + childId.take(8),
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5),
                    color = Lx.colors.FgFaint,
                )
            }
            // 忙闲点（子会话自己的）：运行中 = 琥珀呼吸点，空闲 = 灰点。
            // 红色**只给失败**（失败已经在子会话时间线里有一条 Error 块，页头不重复
            // 着色）——旧实现把"在跑"画成红点，用户读成"中断了"（问题 4）。
            LxStatusDot(
                status = if (real.childBusy) LxStatus.Run else LxStatus.Idle,
                size = 8.dp,
            )
            if (real.childBusy) {
                Text(
                    text = "执行中",
                    style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.AmberInk,
                )
            }
            // 模型选择入口（②）：药丸形态（复用主会话 ModelPill），busy 时禁用
            //（跑着的一轮已经用定了模型——改了对本轮无效，禁用比「看似生效」诚实）。
            // 数据源/切法与主会话同源（modelGroups / changeSessionModelFor(childId)）。
            // 语义（2026-12 升级）：切的是**这个子 Agent 的模型绑定**（chat.model 带
            // 子会话 id 时后端同步更新 agents.model）——主 Agent 之后新派发的子会话
            // 也用这个模型，不只是这一条子会话的续跑。
            var childModelMenuOpen by remember { mutableStateOf(false) }
            Box {
                ModelPill(
                    label = modelDisplayLabel(real.allModels, real.childModelId.ifBlank { real.defaultModelId }),
                    effortDim = null,
                    expanded = childModelMenuOpen && !real.childBusy,
                    onToggle = { if (!real.childBusy) childModelMenuOpen = !childModelMenuOpen },
                )
                AnchorMenu(
                    expanded = childModelMenuOpen && !real.childBusy,
                    onDismiss = { childModelMenuOpen = false },
                ) {
                    ModelMenuContent(
                        groups = real.modelGroups,
                        currentModelId = real.childModelId.ifBlank { real.defaultModelId },
                        effortDim = null,
                        effortPanelOpen = false,
                        onPickModel = { id ->
                            childModelMenuOpen = false
                            // 失败要给反馈（绑定更新失败等后端报错）：选中态由
                            // chat.modelChanged 广播对齐，不本地乐观改。ctx 在
                            // 组合期取（回调里读 LocalContext 不是组合上下文）。
                            val ctx = context
                            real.changeChildModel(childId, id) { ok, msg ->
                                if (!ok) {
                                    android.widget.Toast.makeText(
                                        ctx,
                                        "切换模型失败${if (msg.isNotBlank()) "：$msg" else ""}",
                                        android.widget.Toast.LENGTH_SHORT,
                                    ).show()
                                }
                            }
                        },
                        onToggleEffortPanel = {},
                    )
                }
            }
            // 停止钮（③）：busy 时顶栏显示——chat.cancel / assistant.cancel + 子会话 id
            if (real.childBusy) {
                val ctx = context
                LxIconButton(
                    onClick = {
                        real.cancelChild(childId) { ok, msg ->
                            android.widget.Toast.makeText(
                                ctx,
                                if (ok) "已发送停止指令" else "停止失败${if (msg.isNotBlank()) "：$msg" else ""}",
                                android.widget.Toast.LENGTH_SHORT,
                            ).show()
                        }
                    },
                ) {
                    Icon(
                        imageVector = Icons.Filled.Stop,
                        contentDescription = "停止子会话",
                        tint = Lx.colors.Danger,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }
        }

        // 块流容器 + 悬浮「回到底部」按钮（用户翻离底部时浮出，点击立即滚到底并恢复跟随）
        Box(
            Modifier
                .fillMaxWidth()
                .weight(1f),
        ) {
            LazyColumn(
                Modifier
                    .fillMaxSize()
                    // 子会话列两侧留白：与主会话同节奏（16dp）
                    .padding(horizontal = Lx.space.s16),
                state = listState,
                contentPadding = PaddingValues(top = Lx.space.s8, bottom = Lx.space.s16),
                // 子会话块间距：与主会话同节奏（桌面端 .msg margin-bottom 18px）
                verticalArrangement = Arrangement.spacedBy(18.dp),
            ) {
                // 历史装载中（openChildSession 异步拉 chat.history）：空态也要有可见的
                // 「在加载」信号——不显示就是打开后整页空白（用户报的问题 1）。样式对齐
                // 主会话分页状态行（TypingDots + 文案）。
                if (real.childHistoryLoading && real.childBlocks.isEmpty()) {
                    item(key = "$childId:loading") {
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .padding(vertical = Lx.space.s16),
                            horizontalArrangement = Arrangement.Center,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            TypingDots(dotSize = 5.dp, gap = 3.dp)
                            Text(
                                text = "正在加载子会话…",
                                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                                color = Lx.colors.FgMuted,
                                modifier = Modifier.padding(start = Lx.space.s4),
                            )
                        }
                    }
                }
                // 子会话视图同样按实时锚点插 daysep 并归并连续工具调用组
                val childGrouped: List<ThreadRenderItem> = groupThreadBlocks(threadBlocksWithDaySeps(real.childBlocks))
                itemsIndexed(childGrouped, key = { _, it -> "$childId:${it.stableKeySuffix}" }) { i, item ->
                    Box(Modifier.lxEnter(spec = LxEnterSpec.BlockIn, delayMillis = 0, key = i)) {
                        when (item) {
                            is ThreadRenderItem.ToolGroup -> ToolGroupRow(state = state, blocks = item.blocks)
                            is ThreadRenderItem.DispatchGroup -> DispatchGroupRow(
                                state = state,
                                blocks = item.blocks,
                                onOpenChild = { _, _, _ -> },
                            )
                            is ThreadRenderItem.Single -> ThreadBlockView(
                                state,
                                item.block,
                                busy = real.childBusy,
                                stableKey = "$childId:${item.blockIndex}",
                            )
                        }
                    }
                }
                // 生成中打字点（子会话流式期间）
                if (real.childBusy && real.childStreamVersion > 0) {
                    item(key = "$childId:typing") {
                        TypingIndicator(modifier = Modifier.padding(start = Lx.space.s4, top = Lx.space.s2))
                    }
                }
                if (real.childBusy && real.childStreamVersion == 0) {
                    item(key = "$childId:processing") {
                        Text(
                            text = "正在处理…",
                            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                            color = Lx.colors.FgFaint,
                            modifier = Modifier.padding(start = Lx.space.s4),
                        )
                    }
                }
            }
            if (showJumpToBottom) {
                Box(
                    Modifier
                        .align(Alignment.BottomCenter)
                        .padding(bottom = Lx.space.s8)
                        .shadow(4.dp, CircleShape)
                        .clip(CircleShape)
                        .background(Lx.colors.Surface)
                        .border(1.dp, Lx.colors.BorderStrong, CircleShape),
                ) {
                    LxIconButton(
                        onClick = {
                            sticky = true
                            scope.launch { snapToChildBottom() }
                        },
                    ) {
                        Icon(
                            imageVector = Icons.Filled.KeyboardArrowDown,
                            contentDescription = "回到底部",
                            tint = Lx.colors.FgMuted,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }
            }
        }

        // ===== 底部固定区（④ 置底清单条 + ① 输入区）=====
        // 清单条：childTodos 非空即显示（busy 时恒可见——busy 本身就说明清单在动），
        // 时间线不再插新 Todo 块（对齐桌面纪律；历史里的 Todo 块保留）。
        real.childTodos?.takeIf { it.isNotEmpty() }?.let { todos ->
            ChildTodoBar(todos)
        }

        // 输入区（①）：空闲可用，发送 = chat.send 子会话 id（对子 Agent 直发续跑
        // 指令）；busy 时输入禁用（键盘 action 也拦），停止走顶栏停止钮。
        val childSendEnabled = !real.childBusy && childInput.isNotBlank()
        Column(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(start = Lx.space.s16, end = Lx.space.s16, top = Lx.space.s6, bottom = Lx.space.s8),
        ) {
            if (real.childBusy) {
                Text(
                    text = "派发执行中…，输入已暂停",
                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11),
                    color = Lx.colors.FgFaint,
                    modifier = Modifier.padding(bottom = Lx.space.s4),
                )
            }
            Row(
                Modifier
                    .fillMaxWidth()
                    .clip(ComposerCardShape)
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.BorderStrong, ComposerCardShape)
                    .padding(start = Lx.space.s12, end = Lx.space.s8, top = Lx.space.s2, bottom = Lx.space.s2),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
            ) {
                BasicTextField(
                    value = childInput,
                    onValueChange = { if (!real.childBusy) childInput = it },
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 40.dp)
                        .padding(vertical = Lx.space.s8),
                    enabled = !real.childBusy,
                    textStyle = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = Lx.type.Size13,
                        lineHeight = Lx.type.Size13 * 1.5f,
                        color = Lx.colors.Fg,
                    ),
                    cursorBrush = SolidColor(Lx.colors.Fg),
                    decorationBox = { inner ->
                        Box(Modifier.fillMaxWidth()) {
                            if (childInput.isEmpty()) {
                                Text(
                                    text = if (real.childBusy) "派发执行中…" else "给子 Agent 补充指令…",
                                    style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                                    color = Lx.colors.FgFaint,
                                    maxLines = 1,
                                )
                            }
                            inner()
                        }
                    },
                )
                // 发送 / 停止钮（子会话运行中直接作为停止钮，点按即可取消子会话）
                val ctxSend = context
                SendButton(
                    busy = real.childBusy,
                    enabled = childSendEnabled,
                    onClick = {
                        if (real.childBusy) {
                            real.cancelChild(childId) { ok, msg ->
                                android.widget.Toast.makeText(
                                    ctxSend,
                                    if (ok) "已发送停止指令" else "停止失败${if (msg.isNotBlank()) "：$msg" else ""}",
                                    android.widget.Toast.LENGTH_SHORT,
                                ).show()
                            }
                        } else {
                            val t = childInput
                            childInput = ""
                            val childEffort = real.childEffort
                            real.sendChild(childId, t, childEffort)
                        }
                    },
                )
            }
        }
    }

    // 子会话的确认请求（支持 ask_user 提问与普通工具确认）
    real.childConfirm?.let { c ->
        if (c.isAsk) {
            androidx.compose.ui.window.Dialog(onDismissRequest = {}) {
                AskCard(
                    confirm = c,
                    onAnswer = { answer ->
                        real.resolveChildConfirm(allow = answer.isNotEmpty(), answer = answer)
                    },
                )
            }
        } else {
            LxConfirmDialog(
                title = "执行此命令？",
                text = c.prompt.ifBlank { "${c.name} 工具申请执行，请确认。" },
                onApprove = { real.resolveChildConfirm(allow = true) },
                onDeny = { real.resolveChildConfirm(allow = false) },
                body = {
                    TerminalBlock(
                        command = com.moyunteng.lxcode.remote.net.RealBackend.argsCommand(c.arguments)
                            .ifBlank { c.arguments },
                        cwd = com.moyunteng.lxcode.remote.net.RealBackend.argsCwd(c.arguments)
                            .ifBlank { null },
                    )
                },
            )
        }
    }
}

/** 子会话页的**置底清单条**（④）：单行紧凑形态——「清单 N/M」+ 当前项正文，
 *  busy 时恒可见。与主时间线 TodoCard 的分工：子会话页不往时间线插 Todo 块
 * （对齐桌面纪律），清单的实时呈现收在这里。
 */
@Composable
private fun ChildTodoBar(items: List<com.moyunteng.lxcode.remote.model.TodoItem>) {
    val done = items.count { it.status == "done" }
    val allDone = items.isNotEmpty() && done == items.size
    val active = items.firstOrNull { it.status == "active" }
    Row(
        Modifier
            .fillMaxWidth()
            .clip(Lx.radius.CardShape)
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.Border, Lx.radius.CardShape)
            .padding(horizontal = Lx.space.s10, vertical = Lx.space.s6),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
    ) {
        // 进度图标位：完成 ✓ / 进行中进度环 / 未开始清单图标（与 TodoCard 同一套三态）
        Box(Modifier.size(16.dp), contentAlignment = Alignment.Center) {
            when {
                allDone -> Icon(
                    imageVector = Icons.Filled.CheckCircle,
                    contentDescription = null,
                    tint = Lx.colors.SuccessInk,
                    modifier = Modifier.size(15.dp),
                )
                active != null -> {
                    val pct = if (items.isEmpty()) 0f else done.toFloat() / items.size
                    TodoProgressRing(progress = pct, size = 13.dp)
                }
                else -> SmallIcon(Icons.Filled.Checklist, Lx.colors.FgFaint, size = 13)
            }
        }
        Text(
            text = "清单 $done/${items.size}",
            style = Lx.type.Pill.copy(fontSize = Lx.type.Size10, fontWeight = FontWeight.SemiBold),
            color = if (allDone) Lx.colors.SuccessInk else Lx.colors.Amber,
        )
        // 当前项正文（active 项；没有 active 取第一个未完成项；全完成空缺）
        val current = active ?: items.firstOrNull { it.status != "done" }
        Text(
            text = current?.content ?: "",
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
            color = Lx.colors.FgMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}
