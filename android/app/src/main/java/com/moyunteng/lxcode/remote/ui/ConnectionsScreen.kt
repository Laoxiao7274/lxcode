// 连接页（ConnectionsScreen）+ 连接表单（ConnectionFormScreen）。
//
// 2026-12 形态改造（对齐原型「连接」页，与会话页/设置页统一组卡规格）：
//   ① 品牌条顶栏（LOGO + LxCode + 连接药丸 + 齿轮→设置；tab 页不摆返回箭头）
//   ② 「已连接」组卡（RowsCard 圆角 16 + 双层柔影 + 通宽分隔线）：每条 = 行形态
//     （36dp .ic 图标容器 + 名字 + mono 地址·掩码Token + 右侧 8dp 状态点 + 行尾
//     连接/断开与删除小操作；远程条目行点击进编辑页——编辑按钮不再占一行）
//   ③ 「添加连接」组卡：扫码配对 / 手动新建（副标题 + 行尾 chevron）
//   ④ 投屏 / 检查更新并入工具组卡（不再裸排）
//   ⑤ 提示行 = InfoLine（12.5sp / --fg2 / AnnotatedString 强调段）
// Token 掩码 = 保头尾各 4 位、中间 ••••。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Cast
import androidx.compose.material.icons.filled.Computer
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Dns
import androidx.compose.material.icons.filled.ErrorOutline
import androidx.compose.material.icons.filled.QrCode2
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.SystemUpdate
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import android.widget.Toast
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxButton
import com.moyunteng.lxcode.design.component.LxButtonSize
import com.moyunteng.lxcode.design.component.LxButtonVariant
import com.moyunteng.lxcode.design.component.LxConfirmDialog
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxListItem
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxTextField
import com.moyunteng.lxcode.design.motion.LxEnterSpec
import com.moyunteng.lxcode.design.motion.LxStagger
import com.moyunteng.lxcode.design.motion.lxEnter
import com.moyunteng.lxcode.design.motion.lxPressScale
import com.moyunteng.lxcode.design.motion.lxStaggerEnter
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.remote.BuildConfig
import com.moyunteng.lxcode.remote.R
import com.moyunteng.lxcode.remote.model.BackendConn

import com.moyunteng.lxcode.remote.model.LOCAL_ADDR
import com.moyunteng.lxcode.remote.model.addrValid
import com.moyunteng.lxcode.remote.model.maskToken
import com.moyunteng.lxcode.remote.model.nameFromAddr
import kotlinx.coroutines.launch
import java.util.UUID

/**
 * 连接页（2026-12 形态改造，对齐原型「连接」页）：
 *   顶栏 = 品牌条形态（LOGO + LxCode + 连接药丸 + 尾部齿轮→设置，与会话页统一——
 *   tab 直达页不再摆返回箭头）；
 *   「已连接」组卡 = 本机 + 远程连接条目（行形态：36dp .ic 图标容器 + 名字/地址
 *   + 右侧 8dp 状态点 + 行尾小操作；行点击进编辑页——操作按钮不再各占一行）；
 *   「添加连接」组卡 = 扫码配对 / 手动新建（副标题 + 行尾 chevron）；
 *   工具组卡 = 投屏 / 检查更新（并入组卡，不再裸排）；
 *   提示行 = InfoLine 规格（12.5sp / --fg2 / AnnotatedString 强调段）。
 */
@Composable
fun ConnectionsScreen(state: AppState) {
    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        // 顶栏（对齐重构原型 route-connections .topbar：标题 18sp/800 + 设置图标）
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(start = 16.dp, end = 10.dp, top = 8.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                text = "连接",
                style = androidx.compose.ui.text.TextStyle(
                    fontFamily = Lx.type.Sans,
                    fontSize = 18.sp,
                    fontWeight = FontWeight.ExtraBold,
                ),
                color = Lx.colors.Fg,
                modifier = Modifier.weight(1f),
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

        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            val real = state.real
            if (real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed || real.reconnecting || real.pairingInvalid) {
                Box(Modifier.padding(horizontal = 14.dp)) {
                    BackendDownBar(
                        down = real.phase == com.moyunteng.lxcode.remote.net.RealPhase.Failed,
                        reconnecting = real.reconnecting,
                        onRetry = { real.retry(state.realAddr, state.realToken) },
                        message = real.phaseMessage ?: "后端不可达：无法连接 ws://${state.realAddr}/rpc",
                        pairingInvalid = real.pairingInvalid,
                        onRepair = { state.navigate(Route.Pairing) },
                    )
                }
            }

            // 「远程主机」分组标题 + 独立主机卡片（对齐原型 .host-card）
            SectionHeader(title = "远程主机", topPadding = 6.dp) {
                Text(
                    text = "WS 7789",
                    style = Lx.type.Mono12.copy(fontSize = 11.sp),
                    color = Lx.colors.FgFaint,
                )
            }
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                state.conns.forEachIndexed { i, conn ->
                    val connected = state.realOn && state.isCurrentConn(conn.id) && state.real.connected
                    val activeTarget = state.realOn && state.isCurrentConn(conn.id)
                    HostCard(
                        modifier = Modifier.lxStaggerEnter(count = state.conns.size, index = i),
                        conn = conn,
                        active = activeTarget,
                        connected = connected,
                        onConnect = { state.connectTo(conn) },
                        onDisconnect = { state.disconnectReal() },
                        onEdit = if (conn.local) null else {
                            {
                                state.editing = ConnDraft(conn.id, conn.addr, conn.name, conn.token, isNew = false)
                                state.navigate(Route.ConnForm(fromScan = false))
                            }
                        },
                        onDelete = { state.removeConn(conn.id) },
                    )
                }
            }

            // 「添加与配对」组卡
            SectionHeader(title = "添加与配对", topPadding = 12.dp)
            RowsCard {
                LxListItem(
                    title = "扫码配对",
                    subtitle = "扫桌面端「远程访问」二维码，自动填入地址与 Token",
                    leading = { SmallIconContainer(icon = Icons.Filled.QrCode2) },
                    trailing = { Chevron() },
                    onClick = { state.navigate(Route.Pairing) },
                )
                RowDivider()
                LxListItem(
                    title = "手动新建主机",
                    subtitle = "填写 host:port 与认证 Token",
                    leading = { SmallIconContainer(icon = Icons.Filled.Add) },
                    trailing = { Chevron() },
                    onClick = {
                        state.editing = ConnDraft(
                            id = UUID.randomUUID().toString(),
                            addr = "",
                            name = "",
                            token = "",
                            isNew = true,
                        )
                        state.navigate(Route.ConnForm(fromScan = false))
                    },
                )
            }

            // 「维护」组卡（投屏已独立为 Tab 2，不再藏在连接页）
            SectionHeader(title = "维护", topPadding = 12.dp)
            RowsCard {
                UpdateCheckItem(state)
            }

            InfoLine(
                text = buildAnnotatedString {
                    append("要连接一台桌面端？在它的「连接 → 远程访问」页展示二维码，")
                    withStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = Lx.colors.Fg)) {
                        append("点「扫码配对」扫它")
                    }
                    append("，凭证自动填入。")
                },
                modifier = Modifier.padding(top = 4.dp),
            )
        }
    }
}

/** 行尾 chevron（对齐原型行尾箭头：14dp、--fg-faint）。 */
@Composable
private fun Chevron() {
    Icon(
        imageVector = LxIcons.ChevronRight,
        contentDescription = null,
        tint = Lx.colors.FgFaint,
        modifier = Modifier.size(14.dp),
    )
}

/** 36dp .ic 图标容器（对齐 `.row .ic`：--soft 底 + 1px 边 + 圆角 10）。 */
@Composable
private fun SmallIconContainer(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    accent: Boolean = false,
) {
    Box(
        Modifier
            .size(36.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(if (accent) Lx.colors.AccentSoft else Lx.colors.BorderSoft)
            .border(
                1.dp,
                if (accent) androidx.compose.ui.graphics.Color.Transparent else Lx.colors.Border,
                RoundedCornerShape(10.dp),
            ),
        contentAlignment = Alignment.Center,
    ) {
        SmallIcon(icon, if (accent) Lx.colors.Accent else Lx.colors.FgMuted, size = 16)
    }
}

/**
 * 后端断线/重连横幅（通用，连接页与会话页共用；由连接页 UnreachableBar 提取）：
 *
 *  * [down] = 断线态（DangerSoft 底 + 错误图标 + 人话原因 + 「立即重连」）；
 *  * [reconnecting] = 自动重连进行中（琥珀底 + spinner + 「正在重连…」）——断线
 *    时后台一直在自动重连，把它表达出来，用户不用手动去连接页重连；
 *  * [pairingInvalid] = 配对已失效（401：token 错/被吊销）——重连必再 401，
 *    「重新配对」按钮跳扫码页重新配对（不显示「立即重连」——那是无用动作）。
 *
 * 优先级（2026-12 修正）：pairingInvalid 最高（重连无用，必须引导重新配对）>
 * down && reconnecting 同真 → 琥珀「正在重连…」+ 小重试兜底（自动重连在跑，
 * 红色断线横幅会误导用户以为没有任何自动动作）> down > reconnecting。
 * 三条全 false 时本组件不渲染（调用方包 if）。
 */
@Composable
fun BackendDownBar(
    down: Boolean,
    reconnecting: Boolean,
    onRetry: () -> Unit,
    message: String? = null,
    pairingInvalid: Boolean = false,
    onRepair: () -> Unit = {},
) {
    when {
        pairingInvalid -> Row(
            Modifier
                .fillMaxWidth()
                .lxEnter(spec = LxEnterSpec.ErrorBarIn)
                .clip(Lx.radius.FieldShape)
                .background(Lx.colors.DangerSoft)
                .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            Icon(
                imageVector = Icons.Filled.ErrorOutline,
                contentDescription = null,
                tint = Lx.colors.Danger,
                modifier = Modifier.size(16.dp),
            )
            Text(
                text = message ?: "配对已失效：请在电脑端重新生成配对码",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                color = Lx.colors.Danger,
                modifier = Modifier.weight(1f),
            )
            LxButton(
                text = "重新配对",
                onClick = onRepair,
                variant = LxButtonVariant.Secondary,
                size = LxButtonSize.Small,
            )
        }
        down && reconnecting -> Row(
            Modifier
                .fillMaxWidth()
                .lxEnter(spec = LxEnterSpec.ErrorBarIn)
                .clip(Lx.radius.FieldShape)
                .background(Lx.colors.AmberSoft)
                .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            LxSpinner(size = 12.dp)
            Text(
                text = "正在重连…",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                color = Lx.colors.AmberInk,
                modifier = Modifier.weight(1f),
            )
            // 小重试按钮兜底：自动重连按退避最长 30s，用户等不及可手动触发。
            LxButton(
                text = "重试",
                onClick = onRetry,
                variant = LxButtonVariant.Secondary,
                size = LxButtonSize.Small,
            )
        }
        down -> Row(
            Modifier
                .fillMaxWidth()
                // 断线态滑入：y 8dp + 淡入，220ms 标准曲线
                .lxEnter(spec = LxEnterSpec.ErrorBarIn)
                .clip(Lx.radius.FieldShape)
                .background(Lx.colors.DangerSoft)
                .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            Icon(
                imageVector = Icons.Filled.ErrorOutline,
                contentDescription = null,
                tint = Lx.colors.Danger,
                modifier = Modifier.size(16.dp),
            )
            Text(
                text = message ?: "后端不可达：无法连接 ws://127.0.0.1:7789/rpc",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                color = Lx.colors.Danger,
                modifier = Modifier.weight(1f),
            )
            // 「重试」而非「立即重连」：down 且非 reconnecting = 刚发起的首次
            // 连接失败（Connecting→Failed，用户显式动作的收尾），不是自动重连
            // 在跑——按钮与失败态语义一致（用户主动重试），不暗示后台有动作。
            LxButton(
                text = "重试",
                onClick = onRetry,
                variant = LxButtonVariant.Secondary,
                size = LxButtonSize.Small,
                leadingIcon = {
                    Icon(
                        imageVector = Icons.Filled.Refresh,
                        contentDescription = null,
                        tint = Lx.colors.FgMuted,
                        modifier = Modifier.size(12.dp),
                    )
                },
            )
        }
        reconnecting -> Row(
            Modifier
                .fillMaxWidth()
                .lxEnter(spec = LxEnterSpec.ErrorBarIn)
                .clip(Lx.radius.FieldShape)
                .background(Lx.colors.AmberSoft)
                .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s8),
        ) {
            LxSpinner(size = 12.dp)
            Text(
                text = "连接已断开，正在重连…",
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                color = Lx.colors.AmberInk,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

/** 「后端不可达」错误条（--danger 文案 + 重试按钮）。 */
@Composable
private fun UnreachableBar(onRetry: () -> Unit, message: String? = null) {
    BackendDownBar(down = true, reconnecting = false, onRetry = onRetry, message = message)
}

/** 独立主机卡片（对齐重构原型 .host-card）。 */
@Composable
private fun HostCard(
    conn: BackendConn,
    active: Boolean,
    connected: Boolean,
    modifier: Modifier = Modifier,
    onConnect: () -> Unit,
    onDisconnect: () -> Unit,
    onEdit: (() -> Unit)?,
    onDelete: () -> Unit,
) {
    val shape = RoundedCornerShape(16.dp)
    Column(
        modifier
            .padding(horizontal = 14.dp)
            .fillMaxWidth()
            .clip(shape)
            .background(Lx.colors.Surface)
            .border(
                1.dp,
                if (connected) Lx.colors.Success.copy(alpha = 0.38f) else Lx.colors.Border,
                shape,
            )
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                Modifier
                    .size(38.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(if (connected) Lx.colors.SuccessSoft else Lx.colors.BorderSoft),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = if (conn.local) Icons.Filled.Computer else LxIcons.Server,
                    contentDescription = null,
                    tint = if (connected) Lx.colors.SuccessInk else Lx.colors.FgMuted,
                    modifier = Modifier.size(18.dp),
                )
            }
            Column(Modifier.weight(1f)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = conn.name,
                        style = androidx.compose.ui.text.TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 14.sp,
                            fontWeight = FontWeight.Bold,
                        ),
                        color = Lx.colors.Fg,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    com.moyunteng.lxcode.design.component.LxPill(
                        text = when {
                            connected -> "当前已连"
                            active -> "连接中"
                            else -> "未连接"
                        },
                        variant = when {
                            connected -> com.moyunteng.lxcode.design.component.LxPillVariant.Success
                            active -> com.moyunteng.lxcode.design.component.LxPillVariant.Amber
                            else -> com.moyunteng.lxcode.design.component.LxPillVariant.Muted
                        },
                    )
                }
                Text(
                    text = if (conn.local) LOCAL_ADDR else "${conn.addr} · ${maskToken(conn.token)}",
                    style = Lx.type.Mono12.copy(fontSize = 11.5.sp),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(top = 2.dp),
                )
            }
        }

        Box(Modifier.fillMaxWidth().size(height = 1.dp, width = 1.dp).background(Lx.colors.Border))

        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (active) {
                LxButton("断开", onDisconnect, variant = LxButtonVariant.Ghost, size = LxButtonSize.Small)
            } else {
                LxButton("连接", onConnect, variant = LxButtonVariant.Primary, size = LxButtonSize.Small)
            }
            if (onEdit != null) {
                LxButton("编辑", onEdit, variant = LxButtonVariant.Ghost, size = LxButtonSize.Small)
            }
            androidx.compose.foundation.layout.Spacer(Modifier.weight(1f))
            if (!conn.local) {
                DeleteBtn(key = conn.id, onConfirm = onDelete)
            }
        }
    }
}

/** 删除按钮（两步确认：删除 → 确认，3s 未点自动复位；key 绑定条目 id 防删除后串行误触发）。 */
@Composable
private fun DeleteBtn(key: String, onConfirm: () -> Unit) {
    var confirming by remember(key) { mutableStateOf(false) }
    androidx.compose.runtime.LaunchedEffect(confirming, key) {
        if (confirming) {
            kotlinx.coroutines.delay(3_000L)
            confirming = false
        }
    }
    val interaction = remember { MutableInteractionSource() }
    Row(
        Modifier
            .lxPressScale(interaction)
            .clip(Lx.radius.RowShape)
            .clickable(
                interactionSource = interaction,
                indication = null,
            ) {
                if (confirming) {
                    confirming = false
                    onConfirm()
                } else {
                    confirming = true
                }
            }
            .padding(horizontal = Lx.space.s6, vertical = Lx.space.s4),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
    ) {
        SmallIcon(Icons.Filled.Delete, Lx.colors.Danger, size = 12)
        Text(
            text = if (confirming) "确认" else "删除",
            style = Lx.type.Button,
            color = Lx.colors.Danger,
        )
    }
}

/** 连接表单页：地址 + 名称 + Token 三字段 + 校验 + 取消/保存（不可保存时禁用）。 */
@Composable
fun ConnectionFormScreen(state: AppState, fromScan: Boolean) {
    val context = LocalContext.current
    val draft = state.editing
    if (draft == null) {
        // 没有草稿：通过 LaunchedEffect 回到连接页，不在组合阶段直接改写 Compose 状态
        androidx.compose.runtime.LaunchedEffect(Unit) {
            state.route = Route.Connections
        }
        return
    }
    var addr by remember(draft) {
        // 新建表单预填上次输入（连接草稿持久化：没保存就重启也不丢——0.2.6 修复）；
        // 编辑既有条目仍从条目本身开始，不掺草稿。
        val d = if (draft.isNew) state.loadFormDraft() else null
        mutableStateOf(draft.addr.ifEmpty { d?.addr ?: "" })
    }
    var name by remember(draft) {
        val d = if (draft.isNew) state.loadFormDraft() else null
        mutableStateOf(draft.name.ifEmpty { d?.name ?: "" })
    }
    var token by remember(draft) {
        val d = if (draft.isNew) state.loadFormDraft() else null
        mutableStateOf(draft.token.ifEmpty { d?.token ?: "" })
    }

    val addrTrim = addr.trim()
    val addrOk = addrValid(addrTrim)
    val savable = addrTrim.isNotEmpty() && addrOk && token.trim().isNotEmpty() &&
        (name.trim().isNotEmpty() || nameFromAddr(addrTrim) != addrTrim)

    val cancel = {
        state.editing = null
        state.route = Route.Connections
    }
    val save = {
        val saved = ConnDraft(
            id = draft.id,
            addr = addrTrim,
            name = name.trim().ifEmpty { nameFromAddr(addrTrim) },
            token = token.trim(),
            isNew = draft.isNew,
        )
        if (draft.isNew) state.addConn(saved) else state.updateConn(saved)
        state.editing = null
        state.route = Route.Connections
        // 扫码收口最后一环：载荷已保存为连接条目，提示回连接页点「连接」一键接入
        if (fromScan) {
            Toast.makeText(context, "已保存「${saved.name}」，点「连接」接入真实后端", Toast.LENGTH_LONG).show()
        }
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        ScreenHeader(
            title = if (draft.isNew) "添加远程后端" else "编辑远程后端",
            onBack = cancel,
        )
        Column(
            Modifier
                // 表单（添加/编辑远程后端）弹层入场：pop-in（translateY(-4dp) + scale .98，160ms）
                .lxEnter(spec = LxEnterSpec.PopIn, key = draft.id)
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(Lx.space.s12),
            verticalArrangement = Arrangement.spacedBy(Lx.space.s16),
        ) {
            if (fromScan) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clip(Lx.radius.FieldShape)
                        .background(Lx.colors.SuccessSoft)
                        .padding(horizontal = Lx.space.s10, vertical = Lx.space.s8),
                ) {
                    Text(
                        text = "已从扫码结果填入地址与 Token，确认后保存。",
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                        color = Lx.colors.SuccessInk,
                    )
                }
            }

            FormField(
                label = "地址",
                value = addr,
                onValueChange = {
                    addr = it
                    state.saveFormDraft(addr, token, name)
                },
                placeholder = "host:port（如 10.0.0.8:7789）或 https://api.example.com",
                mono = true,
                error = if (!addrOk) "地址格式应为 host:port（如 10.0.0.8:7789）或 https://host。" else null,
            )
            FormField(
                label = "名称",
                value = name,
                onValueChange = {
                    name = it
                    state.saveFormDraft(addr, token, name)
                },
                placeholder = "显示名（留空自动取 ${if (addrTrim.isEmpty()) "地址主机名" else nameFromAddr(addrTrim)}）",
                mono = false,
                error = null,
            )
            FormField(
                label = "Token",
                value = token,
                onValueChange = {
                    token = it
                    state.saveFormDraft(addr, token, name)
                },
                placeholder = "连接凭证（服务端生成）",
                mono = true,
                error = null,
                hint = "对方机器「连接 → 远程访问」面板里展示的 Token；或问管理员要。",
            )

            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s6, Alignment.End),
            ) {
                LxButton("取消", cancel, variant = LxButtonVariant.Ghost, size = LxButtonSize.Medium)
                LxButton(
                    text = "保存",
                    onClick = save,
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Medium,
                    enabled = savable,
                )
            }
        }
    }
}

/** 表单字段（标签 + 输入框 + 可选错误/提示）。 */
@Composable
private fun FormField(
    label: String,
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    mono: Boolean,
    error: String?,
    hint: String? = null,
) {
    Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s6)) {
        Text(
            text = label,
            style = Lx.type.Pill.copy(fontSize = Lx.type.Size11, fontWeight = FontWeight.SemiBold),
            color = Lx.colors.FgMuted,
        )
        LxTextField(
            value = value,
            onValueChange = onValueChange,
            placeholder = placeholder,
        )
        if (error != null) {
            Text(
                text = error,
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11_5),
                color = Lx.colors.Danger,
            )
        }
        if (hint != null) {
            Text(
                text = hint,
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size10_5),
                color = Lx.colors.FgFaint,
            )
        }
    }
}

/**
 * 「检查更新」行：手动检查的三态 —— 有新版弹层（详情 + 去下载）/ 已最新 toast /
 * 失败 toast（人话原因）。启动时的自动检查在 AppRoot（只有「有新版」出横幅）。
 */
@Composable
private fun UpdateCheckItem(state: AppState) {
    val context = LocalContext.current
    fun toast(msg: String) = Toast.makeText(context, msg, Toast.LENGTH_SHORT).show()
    val scope = rememberCoroutineScope()
    var checking by remember { mutableStateOf(false) }

    LxListItem(
        title = "检查更新",
        subtitle = "当前 v${BuildConfig.VERSION_NAME}",
        leading = { SmallIconContainer(icon = Icons.Filled.SystemUpdate) },
        trailing = { if (checking) LxSpinner() },
        onClick = {
            if (checking) return@LxListItem
            checking = true
            scope.launch {
                val result = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
                    com.moyunteng.lxcode.remote.update.UpdateChecker.check(
                        BuildConfig.VERSION_CODE.toLong(),
                    )
                }
                checking = false
                when (result) {
                    is com.moyunteng.lxcode.remote.update.UpdateCheckResult.Available ->
                        // 统一交由 AppRoot 挂载的 UpdateFoundDialog 处理下载/进度/校验/安装闭环
                        state.pendingUpdatePrompt = result.release
                    com.moyunteng.lxcode.remote.update.UpdateCheckResult.UpToDate ->
                        toast("已是最新版本（v${BuildConfig.VERSION_NAME}）")
                    is com.moyunteng.lxcode.remote.update.UpdateCheckResult.Failed ->
                        toast("检查更新失败：${result.message}")
                }
            }
        },
    )
}
