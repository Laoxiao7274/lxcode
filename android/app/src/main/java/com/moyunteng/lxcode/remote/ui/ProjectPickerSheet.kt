// ProjectPickerSheet —— 可搜索的项目选择器 Bottom Sheet + 会话操作 Bottom Sheet（对齐重构原型）。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.remote.model.SessionMeta

private data class ProjectSheetEntry(
    val id: String,
    val name: String,
    val path: String,
    val pinned: Boolean,
    val count: Int,
    val running: Int,
)

/** 可搜索的项目选择器（解决海量项目切换痛点，支持全部/已置顶/运行中筛选与星标置顶）。 */
@Composable
internal fun ProjectPickerSheetBody(state: AppState) {
    var query by remember { mutableStateOf("") }
    var tab by remember { mutableStateOf("all") } // all | pinned | running

    val projects = state.real.projects
    val looseCount = state.realLooseSessionCount()
    val looseRunning = state.realLooseRunningCount()
    val totalProjects = projects.size + if (looseCount > 0) 1 else 0

    val allEntries = remember(projects, state.real.sessions.size, state.pinnedProjects) {
        buildList {
            projects.forEach { p ->
                add(
                    ProjectSheetEntry(
                        id = p.id,
                        name = p.name,
                        path = p.path,
                        pinned = p.id in state.pinnedProjects,
                        count = state.realProjectSessionCount(p.id),
                        running = state.realProjectRunningCount(p.id),
                    ),
                )
            }
            if (looseCount > 0 || projects.isEmpty()) {
                add(
                    ProjectSheetEntry(
                        id = "",
                        name = "未分组",
                        path = "临时会话",
                        pinned = "" in state.pinnedProjects,
                        count = looseCount,
                        running = looseRunning,
                    ),
                )
            }
        }
    }

    val q = query.trim().lowercase()
    val filtered = allEntries
        .filter { p ->
            val okQ = q.isEmpty() || p.name.lowercase().contains(q) || p.path.lowercase().contains(q)
            val okT = when (tab) {
                "pinned" -> p.pinned
                "running" -> p.running > 0
                else -> true
            }
            okQ && okT
        }
        .sortedWith(
            compareByDescending<ProjectSheetEntry> { it.running }
                .thenByDescending { if (it.pinned) 1 else 0 }
                .thenByDescending { it.count },
        )

    Column(Modifier.fillMaxWidth()) {
        // 搜索框 + 3 分段筛选
        Column(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            BasicTextField(
                value = query,
                onValueChange = { query = it },
                singleLine = true,
                textStyle = TextStyle(
                    fontFamily = Lx.type.Sans,
                    fontSize = 13.sp,
                    color = Lx.colors.Fg,
                ),
                cursorBrush = SolidColor(Lx.colors.Accent),
                decorationBox = { inner ->
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(Lx.colors.Bg)
                            .border(1.dp, Lx.colors.BorderStrong, RoundedCornerShape(12.dp))
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Icon(
                            imageVector = LxIcons.Search,
                            contentDescription = null,
                            tint = Lx.colors.FgFaint,
                            modifier = Modifier.size(15.dp),
                        )
                        Box(Modifier.weight(1f)) {
                            if (query.isEmpty()) {
                                Text(
                                    text = "按项目名或路径搜索…",
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp),
                                    color = Lx.colors.FgFaint,
                                )
                            }
                            inner()
                        }
                    }
                },
            )
            SegmentedControl(
                options = listOf("all", "pinned", "running"),
                selected = tab,
                onSelect = { tab = it },
                labelOf = {
                    when (it) {
                        "pinned" -> "已置顶"
                        "running" -> "运行中"
                        else -> "全部 ($totalProjects)"
                    }
                },
            )
        }

        LazyColumn(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 4.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            // 「全部项目」首行
            item(key = "all-projects") {
                val selected = state.scope == PROJECT_ALL
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(if (selected) Lx.colors.AccentSoft else Color.Transparent)
                        .border(
                            1.dp,
                            if (selected) Lx.colors.BorderStrong else Color.Transparent,
                            RoundedCornerShape(12.dp),
                        )
                        .clickable {
                            state.scope = PROJECT_ALL
                            state.closeAppSheet()
                        }
                        .padding(horizontal = 10.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Box(
                        Modifier
                            .size(32.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(if (selected) Lx.colors.Accent else Lx.colors.BorderSoft),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "全",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.Bold),
                            color = if (selected) Lx.colors.AccentInk else Lx.colors.Fg,
                        )
                    }
                    Column(Modifier.weight(1f)) {
                        Text(
                            text = "全部项目",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.Bold),
                            color = Lx.colors.Fg,
                        )
                        Text(
                            text = "共 $totalProjects 个项目 · ${state.real.sessions.size} 条会话",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp),
                            color = Lx.colors.FgMuted,
                        )
                    }
                    if (selected) {
                        Icon(
                            imageVector = LxIcons.Check,
                            contentDescription = "已选",
                            tint = Lx.colors.Accent,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                }
            }

            if (filtered.isEmpty()) {
                item(key = "empty-projects") {
                    Text(
                        text = "没有匹配的项目",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp),
                        color = Lx.colors.FgFaint,
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = 24.dp),
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                    )
                }
            } else {
                items(filtered, key = { "proj:${it.id}" }) { entry ->
                    val selected = state.scope == entry.id
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(if (selected) Lx.colors.AccentSoft else Color.Transparent)
                            .border(
                                1.dp,
                                if (selected) Lx.colors.BorderStrong else Color.Transparent,
                                RoundedCornerShape(12.dp),
                            )
                            .clickable {
                                state.scope = entry.id
                                state.closeAppSheet()
                            }
                            .padding(horizontal = 10.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Box(
                            Modifier
                                .size(32.dp)
                                .clip(RoundedCornerShape(9.dp))
                                .background(if (selected) Lx.colors.Accent else Lx.colors.BorderSoft),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = entry.name.firstOrNull()?.uppercase() ?: "·",
                                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.Bold),
                                color = if (selected) Lx.colors.AccentInk else Lx.colors.Fg,
                            )
                        }
                        Column(Modifier.weight(1f)) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Text(
                                    text = entry.name,
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
                                    color = Lx.colors.Fg,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false),
                                )
                                if (entry.running > 0) {
                                    LxPill("${entry.running} 运行", variant = LxPillVariant.Amber)
                                }
                            }
                            Text(
                                text = "${entry.path.ifBlank { "工作区" }} · ${entry.count} 条",
                                style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp),
                                color = Lx.colors.FgFaint,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        Box(
                            Modifier
                                .size(30.dp)
                                .clip(RoundedCornerShape(999.dp))
                                .clickable(
                                    interactionSource = remember { MutableInteractionSource() },
                                    indication = null,
                                ) {
                                    val nowPinned = state.togglePinnedProject(entry.id)
                                    state.showToast(if (nowPinned) "已置顶「${entry.name}」到快捷栏" else "已取消置顶")
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(
                                imageVector = if (entry.pinned) LxIcons.StarFilled else LxIcons.Star,
                                contentDescription = if (entry.pinned) "取消置顶" else "置顶到快捷栏",
                                tint = if (entry.pinned) Lx.colors.Amber else Lx.colors.FgFaint,
                                modifier = Modifier.size(16.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

/** 会话操作 Bottom Sheet（置顶 / 重命名 / 归档）。 */
@Composable
internal fun SessionActionsSheetBody(
    state: AppState,
    session: SessionMeta,
) {
    val isPinned = session.id in state.pinnedSessions
    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        SessionActionRow(
            icon = if (isPinned) LxIcons.StarFilled else LxIcons.Star,
            iconTint = Lx.colors.Amber,
            label = if (isPinned) "取消置顶" else "置顶该会话",
            labelColor = Lx.colors.Fg,
            onClick = {
                val nowPinned = state.togglePinnedSession(session.id)
                state.closeAppSheet()
                state.showToast(if (nowPinned) "已置顶会话" else "已取消置顶")
            },
        )
        SessionActionRow(
            icon = LxIcons.Pen,
            iconTint = Lx.colors.FgMuted,
            label = "重命名",
            labelColor = Lx.colors.Fg,
            onClick = {
                state.closeAppSheet()
                state.renamingSession = session
            },
        )
        SessionActionRow(
            icon = LxIcons.Archive,
            iconTint = Lx.colors.FgMuted,
            label = "归档并移出列表",
            labelColor = Lx.colors.Fg,
            onClick = {
                state.closeAppSheet()
                state.real.archiveSession(session.id)
                state.showToast("已归档会话")
            },
        )
        SessionActionRow(
            icon = Icons.Filled.DeleteOutline,
            iconTint = Lx.colors.Danger,
            label = "永久删除会话",
            labelColor = Lx.colors.Danger,
            onClick = {
                state.closeAppSheet()
                state.deletingSession = session
            },
        )
    }
}

@Composable
private fun SessionActionRow(
    icon: ImageVector,
    iconTint: Color,
    label: String,
    labelColor: Color,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = iconTint,
            modifier = Modifier.size(16.dp),
        )
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.5.sp, fontWeight = FontWeight.Medium),
            color = labelColor,
        )
    }
}
