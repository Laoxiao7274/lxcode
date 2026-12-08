// 会话列表页（SessionsScreen）—— 对齐重构原型 Tab 1（海量项目与会话体验）：
//   ① 顶栏（LOGO + LxCode + 连接药丸 + 设置入口）
//   ② 断线/更新横幅
//   ③ 全局搜索（同时搜会话标题与项目名/路径，命中项目出快捷胶囊）
//   ④ 项目选择器按钮（开可搜索 ProjectPicker BottomSheet）+ 高频筛选条（运行中 / 置顶 / 置顶项目）
//   ⑤ 工具栏（计数 + 紧凑/舒适密度切换）
//   ⑥ 时间分组折叠列表（今天 / 昨天 / 本周 / 更早）+ 分页加载更多
//   ⑦ 右下角「新对话」悬浮按钮（FAB）
package com.moyunteng.lxcode.remote.ui

import android.widget.Toast
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Archive
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.ChatBubbleOutline
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material.icons.filled.MoreHoriz
import androidx.compose.material.icons.filled.QrCode2
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.net.toUri
import com.moyunteng.lxcode.design.component.LxButton
import com.moyunteng.lxcode.design.component.LxButtonSize
import com.moyunteng.lxcode.design.component.LxButtonVariant
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxListItem
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.component.LxTextField
import com.moyunteng.lxcode.design.motion.LxEnterSpec
import com.moyunteng.lxcode.design.motion.lxEnter
import com.moyunteng.lxcode.design.motion.lxPressScale
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.remote.R
import com.moyunteng.lxcode.remote.model.SessionMeta
import com.moyunteng.lxcode.remote.model.SessionTimeBucket
import com.moyunteng.lxcode.remote.model.sessionTimeBucket
import kotlinx.coroutines.launch

/** 全局搜索框（同时搜会话与项目）。 */
@Composable
private fun SearchField(
    value: String,
    placeholder: String,
    onValueChange: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    androidx.compose.foundation.text.BasicTextField(
        value = value,
        onValueChange = onValueChange,
        singleLine = true,
        textStyle = TextStyle(
            fontFamily = Lx.type.Sans,
            fontSize = 13.5.sp,
            color = Lx.colors.Fg,
        ),
        cursorBrush = androidx.compose.ui.graphics.SolidColor(Lx.colors.Accent),
        modifier = modifier,
        decorationBox = { inner ->
            Row(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.Border, RoundedCornerShape(14.dp))
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(
                    imageVector = LxIcons.Search,
                    contentDescription = null,
                    tint = Lx.colors.FgFaint,
                    modifier = Modifier.size(16.dp),
                )
                Box(Modifier.weight(1f)) {
                    if (value.isEmpty()) {
                        Text(
                            text = placeholder,
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.5.sp),
                            color = Lx.colors.FgFaint,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    inner()
                }
                if (value.isNotEmpty()) {
                    Text(
                        text = "清除",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
                        color = Lx.colors.FgMuted,
                        modifier = Modifier
                            .clip(Lx.radius.PillShape)
                            .background(Lx.colors.BorderSoft)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                            ) { onValueChange("") }
                            .padding(horizontal = 8.dp, vertical = 2.dp),
                    )
                }
            }
        },
    )
}

/** 会话列表页（Tab 1 首页）。 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SessionsScreen(state: AppState) {
    val scope = rememberCoroutineScope()
    val real = state.real

    var sessionLimit by remember(state.scope, state.sessionFilter) { mutableIntStateOf(16) }
    val collapsedBuckets = remember {
        mutableStateMapOf(
            SessionTimeBucket.Earlier.key to true,
        )
    }

    LaunchedEffect(state.renamingSession) {
        state.backInterceptor =
            if (state.renamingSession != null) {
                {
                    state.renamingSession = null
                    true
                }
            } else {
                null
            }
    }
    DisposableEffect(Unit) {
        onDispose { state.backInterceptor = null }
    }

    val projectNameById = remember(real.projects.size, real.projects.toList()) {
        real.projects.associate { it.id to it.name }
    }
    fun projectLabel(workspace: String): String =
        if (workspace.isEmpty()) "未分组" else projectNameById[workspace] ?: workspace

    Box(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        Column(Modifier.fillMaxSize()) {
            // 顶栏（对齐原型 .topbar：Logo 24dp + LxCode 18sp/800 + 连接药丸 + 设置图标）
            Row(
                Modifier
                    .fillMaxWidth()
                    .background(Lx.colors.Bg)
                    .padding(start = 16.dp, end = 10.dp, top = 8.dp, bottom = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(
                    Modifier
                        .size(24.dp)
                        .clip(RoundedCornerShape(7.dp)),
                    contentAlignment = Alignment.Center,
                ) {
                    Image(
                        painter = painterResource(R.drawable.ic_logo),
                        contentDescription = null,
                        modifier = Modifier.fillMaxSize(),
                        contentScale = ContentScale.Crop,
                    )
                }
                Text(
                    text = "LxCode",
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 18.sp,
                        fontWeight = FontWeight.ExtraBold,
                    ),
                    color = Lx.colors.Fg,
                )
                Spacer(Modifier.weight(1f))
                ConnPill(
                    online = state.pillOnline(),
                    name = state.pillName(),
                    onClick = { state.navigate(Route.Connections) },
                )
                LxIconButton(onClick = { state.navigate(Route.Settings) }) {
                    Icon(
                        imageVector = LxIcons.Settings,
                        contentDescription = "设置",
                        tint = Lx.colors.FgMuted,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }

            if (!state.realOn) {
                ConnectGuide(
                    onScan = { state.navigate(Route.Pairing) },
                    onManual = { state.navigate(Route.Connections) },
                    modifier = Modifier.weight(1f),
                )
                return@Column
            }

            val allSessions = real.sessions.toList()
            val allProjects = real.projects.toList()
            val totalProjectCount = allProjects.size + if (state.realLooseSessionCount() > 0) 1 else 0
            val runningTotal = allSessions.count { it.running || real.isSessionRunning(it.id) }
            val pinnedTotal = allSessions.count { it.id in state.pinnedSessions }
            val isScoped = state.scope != PROJECT_ALL
            val scopedLabel = when {
                !isScoped -> "全部项目 · $totalProjectCount"
                state.scope.isEmpty() -> "未分组"
                else -> projectLabel(state.scope)
            }
            val q = state.query.trim().lowercase()
            val matchedProjects = if (q.isNotEmpty()) {
                allProjects.filter { p ->
                    p.name.lowercase().contains(q) || p.path.lowercase().contains(q)
                }.take(6)
            } else {
                emptyList()
            }
            val filtered = allSessions.filter { s ->
                val isRun = s.running || real.isSessionRunning(s.id)
                val isPin = s.id in state.pinnedSessions
                val matchProj = state.scope == PROJECT_ALL || s.workspace == state.scope
                val matchFilter = when (state.sessionFilter) {
                    "running" -> isRun
                    "pinned" -> isPin
                    else -> true
                }
                val matchQ = q.isEmpty() ||
                    s.title.lowercase().contains(q) ||
                    projectLabel(s.workspace).lowercase().contains(q)
                matchProj && matchFilter && matchQ
            }
            val visible = filtered.take(sessionLimit)
            val compact = state.sessionDensity != "cozy"
            val pinnedProjectEntries = allProjects.filter { it.id in state.pinnedProjects }

            LazyColumn(
                Modifier.fillMaxSize(),
            ) {
                // 断线/重连横幅
                if (real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed || real.reconnecting || real.pairingInvalid) {
                    item(key = "down-bar") {
                        Box(Modifier.padding(start = 14.dp, end = 14.dp, bottom = 10.dp)) {
                            BackendDownBar(
                                down = real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed,
                                reconnecting = real.reconnecting,
                                onRetry = { real.retry(state.realAddr, state.realToken) },
                                message = real.phaseMessage ?: "连接已断开，无法访问后端主机",
                                pairingInvalid = real.pairingInvalid,
                                onRepair = { state.navigate(Route.Pairing) },
                            )
                        }
                    }
                }

                // 更新横幅
                state.updateAvailable?.let { release ->
                    item(key = "update-banner") {
                        UpdateBanner(
                            release = release,
                            download = state.downloadState,
                            installHint = state.installHint,
                            onDismiss = {
                                state.updateAvailable = null
                                state.downloadState = null
                                state.installHint = null
                                state.updater.cancel()
                            },
                            onDownload = {
                                state.installHint = null
                                state.updater.enqueue(release)
                            },
                            onRetry = {
                                state.downloadState = null
                                state.installHint = null
                                state.updater.enqueue(release)
                            },
                            onInstall = {
                                (state.downloadState as? com.moyunteng.lxcode.remote.update.DownloadState.Ready)
                                    ?.let {
                                        if (!state.updater.canRequestInstall()) {
                                            state.showInstallPermissionGuide = true
                                            return@let
                                        }
                                        scope.launch {
                                            if (!state.updater.installVerified(it, release)) {
                                                if (state.downloadState !is com.moyunteng.lxcode.remote.update.DownloadState.Failed) {
                                                    state.installHint = state.updater.installerLaunchHint(it.file.name)
                                                }
                                            } else {
                                                state.installHint = null
                                            }
                                        }
                                    }
                            },
                            onCancel = {
                                state.downloadState = null
                                state.installHint = null
                                state.updater.cancel()
                            },
                            modifier = Modifier.padding(start = 14.dp, end = 14.dp, bottom = 10.dp),
                        )
                    }
                }

                // 1. 全局搜索框
                item(key = "search-bar") {
                    Box(Modifier.padding(start = 14.dp, end = 14.dp, bottom = 10.dp)) {
                        SearchField(
                            value = state.query,
                            placeholder = "搜索 ${allSessions.size} 条会话或 $totalProjectCount 个项目…",
                            onValueChange = { state.query = it },
                        )
                    }
                }

                // 2. 项目选择器入口 + 高频状态/置顶快捷筛选条
                item(key = "proj-bar") {
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(start = 14.dp, end = 14.dp, bottom = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(7.dp),
                    ) {
                        // 项目选择器按钮
                        Row(
                            Modifier
                                .widthIn(max = 175.dp)
                                .clip(Lx.radius.PillShape)
                                .background(if (isScoped) Lx.colors.Accent else Lx.colors.Surface)
                                .border(
                                    1.dp,
                                    if (isScoped) Lx.colors.Accent else Lx.colors.BorderStrong,
                                    Lx.radius.PillShape,
                                )
                                .clickable { state.openAppSheet(AppSheet.ProjectPicker) }
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            Icon(
                                imageVector = LxIcons.Folder,
                                contentDescription = null,
                                tint = if (isScoped) Lx.colors.AccentInk else Lx.colors.Fg,
                                modifier = Modifier.size(13.dp),
                            )
                            Text(
                                text = scopedLabel,
                                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.Bold),
                                color = if (isScoped) Lx.colors.AccentInk else Lx.colors.Fg,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                            Icon(
                                imageVector = LxIcons.ChevronDown,
                                contentDescription = null,
                                tint = if (isScoped) Lx.colors.AccentInk else Lx.colors.FgFaint,
                                modifier = Modifier.size(12.dp),
                            )
                        }

                        // 横向快捷筛选胶囊条
                        Row(
                            Modifier
                                .weight(1f)
                                .horizontalScroll(rememberScrollState()),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            if (isScoped) {
                                QuickFilterPill(
                                    label = "重置项目",
                                    active = false,
                                    onClick = { state.scope = PROJECT_ALL },
                                )
                            }
                            QuickFilterPill(
                                label = "运行中 $runningTotal",
                                active = state.sessionFilter == "running",
                                amber = state.sessionFilter == "running",
                                leadingDot = Lx.colors.Amber,
                                onClick = {
                                    state.sessionFilter = if (state.sessionFilter == "running") "all" else "running"
                                },
                            )
                            QuickFilterPill(
                                label = "置顶 $pinnedTotal",
                                active = state.sessionFilter == "pinned",
                                leadingIcon = LxIcons.Star,
                                onClick = {
                                    state.sessionFilter = if (state.sessionFilter == "pinned") "all" else "pinned"
                                },
                            )
                            pinnedProjectEntries.forEach { proj ->
                                val on = state.scope == proj.id
                                val cnt = state.realProjectSessionCount(proj.id)
                                val runCnt = state.realProjectRunningCount(proj.id)
                                QuickFilterPill(
                                    label = "${proj.name} $cnt",
                                    active = on,
                                    leadingDot = if (runCnt > 0) Lx.colors.Amber else null,
                                    onClick = {
                                        state.scope = if (on) PROJECT_ALL else proj.id
                                    },
                                )
                            }
                        }
                    }
                }

                // 搜索命中项目时，展示快捷项目胶囊
                if (matchedProjects.isNotEmpty()) {
                    item(key = "match-projs") {
                        FlowRow(
                            Modifier
                                .fillMaxWidth()
                                .padding(start = 14.dp, end = 14.dp, bottom = 10.dp),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Text(
                                text = "匹配项目",
                                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.Bold),
                                color = Lx.colors.FgFaint,
                                modifier = Modifier.align(Alignment.CenterVertically),
                            )
                            matchedProjects.forEach { p ->
                                QuickFilterPill(
                                    label = "${p.name} (${state.realProjectSessionCount(p.id)})",
                                    active = state.scope == p.id,
                                    leadingIcon = LxIcons.Folder,
                                    onClick = {
                                        state.scope = if (state.scope == p.id) PROJECT_ALL else p.id
                                    },
                                )
                            }
                        }
                    }
                }

                // 3. 列表工具栏：计数 + 紧凑/舒适密度切换
                item(key = "list-toolbar") {
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(start = 16.dp, end = 14.dp, bottom = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = buildString {
                                append("共 ${filtered.size} 条会话")
                                if (isScoped) append(" · $scopedLabel")
                            },
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                            color = Lx.colors.FgFaint,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            DensityButton("紧凑", compact) { state.writeSessionDensity("compact") }
                            DensityButton("舒适", !compact) { state.writeSessionDensity("cozy") }
                        }
                    }
                }

                // 4. 分组会话列表
                if (filtered.isEmpty()) {
                    item(key = "empty-sessions") {
                        SmallEmpty(
                            text = "没有匹配的会话",
                            icon = Icons.Filled.ChatBubbleOutline,
                            title = if (q.isEmpty() && state.sessionFilter == "all") "还没有对话" else "没有匹配的会话",
                            description = if (q.isEmpty() && state.sessionFilter == "all") {
                                "点右下角「新对话」开始"
                            } else {
                                "试试清空搜索词或切换「全部项目」"
                            },
                        )
                    }
                } else {
                    val grouped = visible.groupBy { sessionTimeBucket(it.updatedEpochMs, it.updatedAt) }
                    SessionTimeBucket.entries.forEach { bucket ->
                        val items = grouped[bucket].orEmpty()
                        if (items.isEmpty()) return@forEach
                        val isCollapsed = q.isEmpty() && (collapsedBuckets[bucket.key] == true)
                        item(key = "bucket-hd-${bucket.key}") {
                            Row(
                                Modifier
                                    .fillMaxWidth()
                                    .clickable(
                                        interactionSource = remember { MutableInteractionSource() },
                                        indication = null,
                                    ) { collapsedBuckets[bucket.key] = !isCollapsed }
                                    .padding(start = 16.dp, end = 16.dp, top = 10.dp, bottom = 6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Icon(
                                    imageVector = LxIcons.ChevronDown,
                                    contentDescription = null,
                                    tint = Lx.colors.FgFaint,
                                    modifier = Modifier
                                        .size(12.dp)
                                        .rotate(if (isCollapsed) -90f else 0f),
                                )
                                Text(
                                    text = bucket.label,
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.Bold),
                                    color = Lx.colors.FgFaint,
                                )
                                Text(
                                    text = "· ${items.size}",
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                                    color = Lx.colors.FgFaint.copy(alpha = 0.7f),
                                )
                            }
                        }
                        if (!isCollapsed) {
                            if (compact) {
                                item(key = "bucket-compact-${bucket.key}") {
                                    Column(
                                        Modifier
                                            .padding(horizontal = 14.dp, vertical = 2.dp)
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(15.dp))
                                            .background(Lx.colors.Surface)
                                            .border(1.dp, Lx.colors.Border, RoundedCornerShape(15.dp)),
                                    ) {
                                        items.forEachIndexed { idx, s ->
                                            if (idx > 0) RowDivider()
                                            val run = s.running || real.isSessionRunning(s.id)
                                            CompactSessionRow(
                                                session = s,
                                                projectName = projectLabel(s.workspace),
                                                running = run,
                                                pinned = s.id in state.pinnedSessions,
                                                onClick = { state.navigate(Route.Thread(s.id)) },
                                                onMenu = {
                                                    state.actionSheetSession = s
                                                    state.openAppSheet(AppSheet.SessionActions)
                                                },
                                            )
                                        }
                                    }
                                }
                            } else {
                                items.forEach { s ->
                                    item(key = "cozy-${s.id}") {
                                        val run = s.running || real.isSessionRunning(s.id)
                                        CozySessionCard(
                                            session = s,
                                            projectName = projectLabel(s.workspace),
                                            running = run,
                                            pinned = s.id in state.pinnedSessions,
                                            onClick = { state.navigate(Route.Thread(s.id)) },
                                            onMenu = {
                                                state.actionSheetSession = s
                                                state.openAppSheet(AppSheet.SessionActions)
                                            },
                                            modifier = Modifier.padding(horizontal = 14.dp, vertical = 4.dp),
                                        )
                                    }
                                }
                            }
                        }
                    }

                    if (filtered.size > sessionLimit) {
                        val remaining = filtered.size - sessionLimit
                        item(key = "load-more") {
                            Box(
                                Modifier
                                    .padding(horizontal = 14.dp, vertical = 10.dp)
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(Lx.colors.Surface)
                                    .border(1.dp, Lx.colors.BorderStrong, RoundedCornerShape(12.dp))
                                    .clickable {
                                        sessionLimit += 16
                                        collapsedBuckets[SessionTimeBucket.Earlier.key] = false
                                    }
                                    .padding(vertical = 10.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = "加载更多会话（还有 $remaining 条）",
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.SemiBold),
                                    color = Lx.colors.FgMuted,
                                )
                            }
                        }
                    }
                }

                item(key = "fab-spacer") { Spacer(Modifier.height(82.dp)) }
            }
        }

        // 右下角「新对话」FAB（对齐原型 .fab）
        if (state.realOn) {
            val fabInteraction = remember { MutableInteractionSource() }
            Row(
                Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 16.dp, bottom = 14.dp)
                    .lxPressScale(fabInteraction)
                    .shadow(
                        elevation = 10.dp,
                        shape = Lx.radius.PillShape,
                        clip = false,
                        ambientColor = Color.Black.copy(alpha = 0.35f),
                        spotColor = Color.Black.copy(alpha = 0.35f),
                    )
                    .clip(Lx.radius.PillShape)
                    .background(Lx.colors.Accent)
                    .clickable(
                        interactionSource = fabInteraction,
                        indication = null,
                    ) {
                        val ws = if (state.scope == PROJECT_ALL) "" else state.scope
                        real.newSession(
                            workspace = ws,
                            onReady = { id -> state.navigate(Route.Thread(id)) },
                        )
                    }
                    .padding(start = 14.dp, end = 18.dp, top = 12.dp, bottom = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                Icon(
                    imageVector = LxIcons.Plus,
                    contentDescription = null,
                    tint = Lx.colors.AccentInk,
                    modifier = Modifier.size(18.dp),
                )
                Text(
                    text = "新对话",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.Bold),
                    color = Lx.colors.AccentInk,
                )
            }
        }
    }

    // 重命名弹窗
    state.renamingSession?.let { target ->
        var draft by remember(target.id) { mutableStateOf(target.title) }
        AlertDialog(
            onDismissRequest = { state.renamingSession = null },
            containerColor = Lx.colors.Surface,
            title = {
                Text(
                    text = "重命名会话",
                    style = Lx.type.ListTitle.copy(fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.Fg,
                )
            },
            text = {
                LxTextField(
                    value = draft,
                    onValueChange = { draft = it },
                    placeholder = "会话标题",
                )
            },
            confirmButton = {
                LxButton(
                    text = "保存",
                    onClick = {
                        val title = draft.trim()
                        if (title.isNotEmpty()) {
                            real.renameSession(target.id, title)
                            state.showToast("会话已重命名")
                        }
                        state.renamingSession = null
                    },
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Medium,
                )
            },
            dismissButton = {
                LxButton(
                    text = "取消",
                    onClick = { state.renamingSession = null },
                    variant = LxButtonVariant.Secondary,
                    size = LxButtonSize.Medium,
                )
            },
        )
    }
}

@Composable
private fun QuickFilterPill(
    label: String,
    active: Boolean,
    amber: Boolean = false,
    leadingDot: Color? = null,
    leadingIcon: ImageVector? = null,
    onClick: () -> Unit,
) {
    val bg = when {
        amber -> Lx.colors.AmberSoft
        active -> Lx.colors.AccentSoft
        else -> Lx.colors.Surface
    }
    val borderColor = when {
        amber -> Lx.colors.Amber.copy(alpha = 0.4f)
        active -> Lx.colors.BorderStrong
        else -> Lx.colors.Border
    }
    val fg = when {
        amber -> Lx.colors.AmberInk
        active -> Lx.colors.Fg
        else -> Lx.colors.FgMuted
    }
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(bg)
            .border(1.dp, borderColor, Lx.radius.PillShape)
            .clickable(onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (leadingDot != null) {
            Box(Modifier.size(7.dp).background(leadingDot, CircleShape))
        }
        if (leadingIcon != null) {
            Icon(
                imageVector = leadingIcon,
                contentDescription = null,
                tint = fg,
                modifier = Modifier.size(12.dp),
            )
        }
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
        )
    }
}

@Composable
private fun DensityButton(label: String, active: Boolean, onClick: () -> Unit) {
    Text(
        text = label,
        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
        color = if (active) Lx.colors.Fg else Lx.colors.FgMuted,
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .background(if (active) Lx.colors.BorderSoft else Lx.colors.Surface)
            .border(1.dp, if (active) Lx.colors.BorderStrong else Lx.colors.Border, RoundedCornerShape(8.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 4.dp),
    )
}

@Composable
private fun CompactSessionRow(
    session: SessionMeta,
    projectName: String,
    running: Boolean,
    pinned: Boolean,
    onClick: () -> Unit,
    onMenu: () -> Unit,
) {
    val bgMod = if (running) {
        Modifier.background(
            Brush.horizontalGradient(
                0f to Lx.colors.AmberSoft,
                0.55f to Color.Transparent,
            ),
        )
    } else {
        Modifier
    }
    Row(
        Modifier
            .fillMaxWidth()
            .then(bgMod)
            .clickable(onClick = onClick)
            .padding(start = 12.dp, end = 8.dp, top = 9.dp, bottom = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        if (running) {
            LxStatusDot(status = LxStatus.Run, size = 7.dp)
        } else {
            Box(
                Modifier
                    .size(7.dp)
                    .alpha(0.25f)
                    .background(Lx.colors.FgFaint, CircleShape),
            )
        }
        Column(Modifier.weight(1f)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                if (pinned) {
                    Icon(
                        imageVector = LxIcons.StarFilled,
                        contentDescription = null,
                        tint = Lx.colors.Amber,
                        modifier = Modifier.size(12.dp),
                    )
                }
                Text(
                    text = session.title,
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.Fg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = session.updatedAt,
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp),
                    color = Lx.colors.FgFaint,
                )
            }
            Row(
                Modifier.padding(top = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = projectName,
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.sp, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier
                        .widthIn(max = 104.dp)
                        .clip(RoundedCornerShape(5.dp))
                        .background(Lx.colors.BorderSoft)
                        .padding(horizontal = 6.dp, vertical = 1.dp),
                )
                Text(
                    text = "${session.messages} 条",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp),
                    color = Lx.colors.FgMuted,
                )
                if (running) {
                    Text(
                        text = "运行中",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.sp, fontWeight = FontWeight.SemiBold),
                        color = Lx.colors.AmberInk,
                    )
                }
            }
        }
        Box(
            Modifier
                .size(28.dp)
                .clip(CircleShape)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onMenu,
                ),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = Icons.Filled.MoreHoriz,
                contentDescription = "更多操作",
                tint = Lx.colors.FgFaint,
                modifier = Modifier.size(16.dp),
            )
        }
    }
}

@Composable
private fun CozySessionCard(
    session: SessionMeta,
    projectName: String,
    running: Boolean,
    pinned: Boolean,
    onClick: () -> Unit,
    onMenu: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(16.dp)
    val bgMod = if (running) {
        Modifier.background(
            Brush.linearGradient(
                0f to Lx.colors.AmberSoft,
                0.45f to Lx.colors.Surface,
            ),
        )
    } else {
        Modifier.background(Lx.colors.Surface)
    }
    Column(
        modifier
            .fillMaxWidth()
            .clip(shape)
            .then(bgMod)
            .border(
                1.dp,
                if (running) Lx.colors.Amber.copy(alpha = 0.35f) else Lx.colors.Border,
                shape,
            )
            .clickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            if (running) {
                LxStatusDot(status = LxStatus.Run, size = 7.dp)
            }
            if (pinned) {
                Icon(
                    imageVector = LxIcons.StarFilled,
                    contentDescription = null,
                    tint = Lx.colors.Amber,
                    modifier = Modifier.size(12.dp),
                )
            }
            Text(
                text = session.title,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 14.sp, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.Fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Text(
                text = session.updatedAt,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp),
                color = Lx.colors.FgFaint,
            )
            Box(
                Modifier
                    .size(26.dp)
                    .clip(CircleShape)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onMenu,
                    ),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = Icons.Filled.MoreHoriz,
                    contentDescription = "更多操作",
                    tint = Lx.colors.FgFaint,
                    modifier = Modifier.size(15.dp),
                )
            }
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                text = projectName,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.FgMuted,
                modifier = Modifier
                    .clip(RoundedCornerShape(6.dp))
                    .background(Lx.colors.BorderSoft)
                    .padding(horizontal = 7.dp, vertical = 2.dp),
            )
            Text(
                text = "${session.messages} 条消息",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                color = Lx.colors.FgMuted,
            )
            Spacer(Modifier.weight(1f))
            if (running) {
                LxPill("运行中", variant = LxPillVariant.Amber)
            }
        }
    }
}

internal data class NavEntry(val label: String, val icon: ImageVector, val onTap: (() -> Unit)?)

/** 导航项一行（图标 + 文字；保留供兼容复用）。 */
@Composable
internal fun NavRow(entry: NavEntry, modifier: Modifier = Modifier) {
    LxListItem(
        title = entry.label,
        modifier = modifier,
        leading = { SmallIcon(entry.icon, Lx.colors.FgMuted, size = 15) },
        onClick = entry.onTap,
    )
}

/** 行操作菜单 Shape —— 对齐 PickerMenus 的 .mp-panel（圆角 12、1px 边、菜单级阴影）。
 *  internal：助手列表页（AssistantScreens.kt）复用同一只菜单（2026-12）。 */
internal val SessionOpsShape = RoundedCornerShape(12.dp)

/** 项目头像 Shape（原型 `.pavatar`：`border-radius: 11px`）。 */
private val ProjectAvatarShape = RoundedCornerShape(11.dp)

/** 会话行操作菜单（重命名 / 归档 / 可选永久删除）。 */
@Composable
internal fun SessionOpsMenu(
    onRename: () -> Unit,
    onArchive: () -> Unit,
    onDelete: (() -> Unit)? = null,
) {
    Column(
        Modifier
            .width(150.dp)
            .shadow(
                elevation = 8.dp,
                shape = SessionOpsShape,
                clip = false,
                ambientColor = Lx.shadow.Float.copy(alpha = 0.08f),
                spotColor = Lx.shadow.Float.copy(alpha = 0.12f),
            )
            .clip(SessionOpsShape)
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.BorderStrong, SessionOpsShape)
            .padding(5.dp),
        verticalArrangement = Arrangement.spacedBy(1.dp),
    ) {
        SessionOpsRow("重命名", Icons.Filled.Edit, onRename)
        SessionOpsRow("归档", Icons.Filled.Archive, onArchive)
        if (onDelete != null) {
            SessionOpsRow("永久删除", Icons.Filled.DeleteOutline, onDelete, danger = true)
        }
    }
}

/** 菜单条目（图标 + 文字；对齐 .mp-item：padding 8/10、圆角 8、12sp）。 */
@Composable
internal fun SessionOpsRow(
    label: String,
    icon: ImageVector,
    onClick: () -> Unit,
    danger: Boolean = false,
) {
    val tint = if (danger) Lx.colors.Danger else Lx.colors.FgMuted
    val textColor = if (danger) Lx.colors.Danger else Lx.colors.Fg
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(8.dp))
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Icon(icon, contentDescription = null, tint = tint, modifier = Modifier.size(14.dp))
        Text(
            text = label,
            style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
            color = textColor,
        )
    }
}

/**
 * 更新横幅 —— 应用内下载替换（2026-12 用户拍板，替代旧的「去下载」跳浏览器）。
 *
 * 四态：空闲（「下载并安装」）/ Running（进度条 + 已下载/总量）/ Ready（「安装」，
 * installVerified 单入口：sha256 校验通过后拉起安装器——这行是手动兜底）/
 * Failed（人话原因 + 重试）。[installHint] 非空 = 拉起安装器失败——指引重新下载
 * （APK 落 app 私有目录，文件管理器看不到，旧的「去目录手动装」不再可行）。
 */
@Composable
private fun UpdateBanner(
    release: com.moyunteng.lxcode.remote.update.ApkRelease,
    download: com.moyunteng.lxcode.remote.update.DownloadState?,
    installHint: String?,
    onDismiss: () -> Unit,
    onDownload: () -> Unit,
    onRetry: () -> Unit,
    onInstall: () -> Unit,
    onCancel: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(11.dp))
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.Border, RoundedCornerShape(11.dp))
            .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
    ) {
        Column(Modifier.weight(1f)) {
            Text(
                text = "发现新版本 v${release.version}",
                style = Lx.type.ListTitle,
                color = Lx.colors.Fg,
            )
            val sizeText = com.moyunteng.lxcode.remote.update.formatBytes(release.size)
            val sub = when {
                // 安装器拉起失败的手动指引优先展示（Ready 态但自动打开被系统拦了）
                installHint != null -> installHint
                else -> when (val d = download) {
                    is com.moyunteng.lxcode.remote.update.DownloadState.Running -> {
                        val pct = if (d.total > 0) " · ${(d.downloaded * 100 / d.total)}%" else ""
                        "$sizeText · 下载中 $pct"
                    }
                    is com.moyunteng.lxcode.remote.update.DownloadState.Ready -> "$sizeText · 校验通过，可以安装"
                    is com.moyunteng.lxcode.remote.update.DownloadState.Failed -> d.message
                    is com.moyunteng.lxcode.remote.update.DownloadState.Idle ->
                        "$sizeText · ${release.notes.firstOrNull() ?: "新的 APK 已发布"}"
                    null -> "$sizeText · ${release.notes.firstOrNull() ?: "新的 APK 已发布"}"
                }
            }
            Text(
                text = sub,
                style = Lx.type.ListSubtitle,
                color = if (download is com.moyunteng.lxcode.remote.update.DownloadState.Failed || installHint != null) {
                    Lx.colors.Danger
                } else {
                    Lx.colors.FgFaint
                },
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
            )
            // 进度条（Running 态；total 未知时不画——不编进度）
            if (download is com.moyunteng.lxcode.remote.update.DownloadState.Running && download.total > 0) {
                Box(
                    Modifier
                        .padding(top = Lx.space.s6)
                        .fillMaxWidth()
                        .height(3.dp)
                        .clip(RoundedCornerShape(2.dp))
                        .background(Lx.colors.BorderSoft),
                ) {
                    Box(
                        Modifier
                            .fillMaxWidth(download.downloaded.toFloat() / download.total)
                            .fillMaxHeight()
                            .background(Lx.colors.Success),
                    )
                }
            }
        }
        // 动作位：空闲=下载并安装 / Running=取消 / Ready=安装 / Failed(可重试)=重试
        val actionText = when (download) {
            is com.moyunteng.lxcode.remote.update.DownloadState.Running -> "取消"
            is com.moyunteng.lxcode.remote.update.DownloadState.Ready -> "安装"
            is com.moyunteng.lxcode.remote.update.DownloadState.Failed -> if (download.retryable) "重试" else ""
            is com.moyunteng.lxcode.remote.update.DownloadState.Idle -> "下载并安装"
            null -> "下载并安装"
        }
        if (actionText.isNotEmpty()) {
            Text(
                text = actionText,
                style = Lx.type.ListTitle.copy(fontSize = Lx.type.Size12_5),
                color = Lx.colors.Fg,
                modifier = Modifier
                    .clip(Lx.radius.RowShape)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                    ) {
                        when (download) {
                            is com.moyunteng.lxcode.remote.update.DownloadState.Running -> onCancel()
                            is com.moyunteng.lxcode.remote.update.DownloadState.Ready -> onInstall()
                            null -> onDownload()
                            is com.moyunteng.lxcode.remote.update.DownloadState.Idle -> onDownload()
                            is com.moyunteng.lxcode.remote.update.DownloadState.Failed ->
                                if (download.retryable) onRetry()
                        }
                    }
                    .padding(horizontal = Lx.space.s8, vertical = Lx.space.s6),
            )
        }
        Box(
            Modifier
                .clip(Lx.radius.RowShape)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onDismiss,
                )
                .padding(Lx.space.s4),
        ) {
            SmallIcon(Icons.Filled.Close, Lx.colors.FgFaint, size = 14)
        }
    }
}

/** 横幅「取消」：调 AppRoot 传入的取消路径（经 onDismiss 携带 cancel；这里只停下载）。 */

/**
 * 「安装未知应用」权限引导对话框：Android 8+ 未授权时点「安装」弹出——
 * 不让系统安装器弹晦涩的「lxcode 没有权限安装此应用」拦截框，改由我们给出
 * 人话说明 + 直达系统设置里 lxcode 自己的授权页（ApkDownloader.openInstall
 * PermissionSettings）。MIUI「纯净模式」无法程序检测，文案里带一句提示。
 * 批准 = 跳设置页；拒绝/点遮罩 = 留在 Ready 态（授权回来再点一次「安装」）。
 */
@Composable
internal fun InstallPermissionGuideDialog(state: AppState) {
    if (!state.showInstallPermissionGuide) return
    val context = LocalContext.current
    com.moyunteng.lxcode.design.component.LxConfirmDialog(
        title = "需要「安装未知应用」权限",
        text = com.moyunteng.lxcode.remote.update.ApkDownloader.installPermissionGuideMessage(),
        approveText = "去设置开启",
        denyText = "暂不",
        onApprove = {
            state.showInstallPermissionGuide = false
            // 直达 lxcode 的授权页；机型不支持该入口时退化为打开应用详情设置
            if (!state.updater.openInstallPermissionSettings()) {
                try {
                    context.startActivity(
                        android.content.Intent(
                            android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                            "package:${context.packageName}".toUri(),
                        ).addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK),
                    )
                } catch (e: Exception) {
                    Toast.makeText(context, "无法打开系统设置，请手动前往", Toast.LENGTH_SHORT).show()
                }
            }
        },
        onDeny = { state.showInstallPermissionGuide = false },
        onDismissRequest = { state.showInstallPermissionGuide = false },
    )
}

/**
 * 启动自动检查发现新版本的弹窗（与连接页「检查更新」同一个弹窗形态，
 * 2026-12 用户拍板统一）：含版本/大小/notes，批准 = 应用内下载。
 *
 * **弹窗内闭环**（2026-12 用户拍板，替代「批准即关 → 横幅接管」）：确认下载后
 * 弹窗不关，直接切换为进度/就绪/失败态（数据源 = 全局 downloadState 投影，
 * 与横幅共用同一份，两个入口表现一致）：
 *  * Running → 进度条 + 百分比 + 已下载/总量（total 未知转圈，不编进度）；
 *  * Ready → 「安装」主按钮，走与横幅同一条 installVerified/权限预检编排；
 *  * Failed → 人话原因，retryable 时给「重试」。
 * 关闭弹窗（点遮罩/返回/以后再说）不取消下载——置 updateDialogActive=false，
 * 横幅（updateAvailable 已置上）继续兜底。安装完成（Idle）即收口关弹窗。
 */
@Composable
internal fun UpdateFoundDialog(state: AppState) {
    val release = state.pendingUpdatePrompt ?: return
    val scope = rememberCoroutineScope()
    if (!state.updateDialogActive) {
        // 发现态：确认弹窗原样
        com.moyunteng.lxcode.design.component.LxConfirmDialog(
            title = "发现新版本 v${release.version}",
            text = buildString {
                append("当前 v${com.moyunteng.lxcode.remote.BuildConfig.VERSION_NAME} · ")
                append(com.moyunteng.lxcode.remote.update.formatBytes(release.size))
                if (release.notes.isNotEmpty()) {
                    append("\n")
                    append(release.notes.joinToString("\n"))
                }
            },
            approveText = "下载并安装",
            denyText = "以后再说",
            onApprove = {
                state.updateAvailable = release
                state.installHint = null
                // 弹窗不关：切进度态（横幅同步出现，作为兜底入口）
                state.updateDialogActive = true
                state.updater.enqueue(release)
            },
            onDeny = { state.pendingUpdatePrompt = null },
            onDismissRequest = { state.pendingUpdatePrompt = null },
        )
        return
    }
    // 闭环态：进度 / 就绪 / 失败（Running 起不可点遮罩关——必须显式选，防误触
    // 把进行中的下载「关没」；用户仍可从横幅取消）
    val download = state.downloadState
    UpdateDialogProgress(
        release = release,
        download = download,
        installHint = state.installHint,
        onInstall = {
            (download as? com.moyunteng.lxcode.remote.update.DownloadState.Ready)?.let {
                // 与 SessionsScreen 横幅「安装」同一条编排：权限预检 → installVerified
                if (!state.updater.canRequestInstall()) {
                    state.showInstallPermissionGuide = true
                    return@let
                }
                scope.launch {
                    if (!state.updater.installVerified(it, release)) {
                        if (state.downloadState !is com.moyunteng.lxcode.remote.update.DownloadState.Failed) {
                            state.installHint = state.updater.installerLaunchHint(it.file.name)
                        }
                    } else {
                        state.installHint = null
                    }
                }
            }
        },
        onRetry = {
            state.downloadState = null
            state.installHint = null
            state.updater.enqueue(release)
        },
        onCancel = {
            state.downloadState = null
            state.installHint = null
            state.updateDialogActive = false
            state.pendingUpdatePrompt = null
            state.updater.cancel()
        },
        onClose = {
            // 只收起弹窗：下载/就绪任务保留，横幅兜底
            state.updateDialogActive = false
            state.pendingUpdatePrompt = null
        },
    )
    // 安装完成（onInstalled → Idle）：收口——弹窗与横幅一起关
    androidx.compose.runtime.LaunchedEffect(download) {
        if (download is com.moyunteng.lxcode.remote.update.DownloadState.Idle) {
            state.downloadState = null
            state.updateAvailable = null
            state.installHint = null
            state.updateDialogActive = false
            state.pendingUpdatePrompt = null
        }
    }
}

/**
 * 更新弹窗的闭环态卡（进度/就绪/失败）：不复用 LxConfirmDialog——它只有批准/
 * 拒绝两按钮，闭环需要随态变化的主动作 + 常驻关闭位，故用同款视觉手绘一卡。
 */
@Composable
private fun UpdateDialogProgress(
    release: com.moyunteng.lxcode.remote.update.ApkRelease,
    download: com.moyunteng.lxcode.remote.update.DownloadState?,
    installHint: String?,
    onInstall: () -> Unit,
    onRetry: () -> Unit,
    onCancel: () -> Unit,
    onClose: () -> Unit,
) {
    androidx.compose.ui.window.Dialog(
        onDismissRequest = onClose,
        properties = androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth = false),
    ) {
        // 平台默认调光关掉，自绘 0.22 遮罩（对齐 LxConfirmDialog 的遮罩语义）
        val dialogView = androidx.compose.ui.platform.LocalView.current
        androidx.compose.runtime.LaunchedEffect(dialogView) {
            (dialogView.parent as? androidx.compose.ui.window.DialogWindowProvider)
                ?.window?.setDimAmount(0f)
        }
        Box(
            Modifier
                .fillMaxSize()
                .background(androidx.compose.ui.graphics.Color.Black.copy(alpha = 0.22f))
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onClose,
                ),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                Modifier
                    .padding(horizontal = Lx.space.s24)
                    .widthIn(max = 420.dp)
                    .fillMaxWidth()
                    .shadow(2.dp, RoundedCornerShape(Lx.radius.r10 + 2.dp))
                    .clip(RoundedCornerShape(Lx.radius.r10 + 2.dp))
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.Border, RoundedCornerShape(Lx.radius.r10 + 2.dp))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = { /* 吃掉点击，不透给遮罩 */ },
                    )
                    .padding(Lx.space.s12),
                verticalArrangement = Arrangement.spacedBy(Lx.space.s10),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        text = "正在更新 · v${release.version}",
                        style = Lx.type.ListTitle.copy(fontWeight = FontWeight.SemiBold),
                        color = Lx.colors.Fg,
                        modifier = Modifier.weight(1f),
                    )
                    Box(
                        Modifier
                            .clip(Lx.radius.RowShape)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                onClick = onClose,
                            )
                            .padding(Lx.space.s4),
                    ) {
                        SmallIcon(Icons.Filled.Close, Lx.colors.FgFaint, size = 14)
                    }
                }
                val sizeText = com.moyunteng.lxcode.remote.update.formatBytes(release.size)
                val failed = download as? com.moyunteng.lxcode.remote.update.DownloadState.Failed
                Text(
                    text = when {
                        installHint != null -> installHint
                        failed != null -> failed.message
                        download is com.moyunteng.lxcode.remote.update.DownloadState.Ready ->
                            "校验通过，可以安装"
                        download is com.moyunteng.lxcode.remote.update.DownloadState.Running ->
                            download.total.let { total ->
                                if (total > 0) {
                                    "已下载 ${com.moyunteng.lxcode.remote.update.formatBytes(download.downloaded)} / $sizeText · ${download.downloaded * 100 / total}%"
                                } else {
                                    "已下载 ${com.moyunteng.lxcode.remote.update.formatBytes(download.downloaded)} · 总大小未知"
                                }
                            }
                        else -> sizeText
                    },
                    style = Lx.type.ListSubtitle,
                    color = if (failed != null || installHint != null) Lx.colors.Danger else Lx.colors.FgFaint,
                    maxLines = 3,
                    overflow = TextOverflow.Ellipsis,
                )
                // 进度条（Running 且 total 已知才画——不编进度；total 未知转圈）
                when (val d = download) {
                    is com.moyunteng.lxcode.remote.update.DownloadState.Running -> {
                        if (d.total > 0) {
                            Box(
                                Modifier
                                    .fillMaxWidth()
                                    .height(4.dp)
                                    .clip(RoundedCornerShape(2.dp))
                                    .background(Lx.colors.BorderSoft),
                            ) {
                                Box(
                                    Modifier
                                        .fillMaxWidth(d.downloaded.toFloat() / d.total)
                                        .fillMaxHeight()
                                        .background(Lx.colors.Success),
                                )
                            }
                        } else {
                            LxSpinner()
                        }
                    }
                    else -> Unit
                }
                // 动作行：Running=取消 / Ready=安装 / Failed(可重试)=重试
                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Lx.space.s6, Alignment.End),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    when (val d = download) {
                        is com.moyunteng.lxcode.remote.update.DownloadState.Running -> {
                            LxButton(text = "取消并关闭", onClick = onCancel, variant = LxButtonVariant.Ghost, size = LxButtonSize.Small)
                        }
                        is com.moyunteng.lxcode.remote.update.DownloadState.Ready -> {
                            LxButton(text = "安装", onClick = onInstall, variant = LxButtonVariant.Primary, size = LxButtonSize.Small)
                        }
                        is com.moyunteng.lxcode.remote.update.DownloadState.Failed -> {
                            if (d.retryable) {
                                LxButton(text = "重试", onClick = onRetry, variant = LxButtonVariant.Primary, size = LxButtonSize.Small)
                            } else {
                                LxButton(text = "关闭", onClick = onClose, variant = LxButtonVariant.Ghost, size = LxButtonSize.Small)
                            }
                        }
                        else -> Unit
                    }
                }
            }
        }
    }
}

/** 连接引导态（对齐原型 .guide-card）。 */
@Composable
private fun ConnectGuide(
    onScan: () -> Unit,
    onManual: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Box(
        modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(22.dp))
                .background(Lx.colors.Surface)
                .border(1.dp, Lx.colors.Border, RoundedCornerShape(22.dp))
                .padding(horizontal = 20.dp, vertical = 32.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box(
                Modifier
                    .size(56.dp)
                    .clip(RoundedCornerShape(16.dp)),
                contentAlignment = Alignment.Center,
            ) {
                Image(
                    painter = painterResource(R.drawable.ic_logo),
                    contentDescription = null,
                    modifier = Modifier.fillMaxSize(),
                    contentScale = ContentScale.Crop,
                )
            }
            Spacer(Modifier.height(14.dp))
            Text(
                text = "连接到你的 LxCode 后端",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 16.sp, fontWeight = FontWeight.Bold),
                color = Lx.colors.Fg,
            )
            Spacer(Modifier.height(6.dp))
            Text(
                text = "先连上一台运行着 lxcode --serve 的电脑，\n手机上的对话、工具执行与投屏都将实时同步。",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, lineHeight = 20.sp),
                color = Lx.colors.FgMuted,
                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
            )
            Spacer(Modifier.height(20.dp))
            Column(
                Modifier.widthIn(max = 240.dp).fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                LxButton(
                    text = "扫码配对",
                    onClick = onScan,
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Large,
                    leadingIcon = { SmallIcon(Icons.Filled.QrCode2, Lx.colors.AccentInk, size = 16) },
                )
                LxButton(
                    text = "手动添加连接",
                    onClick = onManual,
                    variant = LxButtonVariant.Secondary,
                    size = LxButtonSize.Large,
                )
            }
        }
    }
}
