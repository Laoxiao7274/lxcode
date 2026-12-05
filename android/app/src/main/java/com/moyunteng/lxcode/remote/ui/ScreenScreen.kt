// ScreenScreen —— 投屏 Tab 主入口（Tab 2 独立一级页：实时预览舞台 + 快捷按钮 +
// 2 列显示器卡片 + 分段画质/帧率控制 + 全屏操控模式）。
// 视频渲染与手势见 ScreenVideoSurface.kt，悬浮球与舒展控制面板见 ScreenFloatingBall.kt，
// 虚拟键盘见 ScreenControlKeyboard.kt，诊断面板见 ScreenDiagPanel.kt。
package com.moyunteng.lxcode.remote.ui

import android.app.Activity
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxButton
import com.moyunteng.lxcode.design.component.LxButtonSize
import com.moyunteng.lxcode.design.component.LxButtonVariant
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.RealPhase
import kotlinx.coroutines.delay

/** 显示器信息（screen.monitors 的投影；RealBackend 装配）。 */
data class ScreenMonitorInfo(
    val id: Int,
    val name: String,
    val primary: Boolean,
    val width: Int,
    val height: Int,
)

/** 投屏状态（screen.state / screen.changed 的投影）。 */
data class ScreenStateInfo(
    val active: Boolean,
    val monitor: Int,
    val quality: String?,
    val fps: Int = 0,
    val encoder: String,
    val error: String?,
    val fallbackActive: Boolean = false,
)

internal val QUALITY_LABELS = listOf(
    "low" to "流畅", "medium" to "标准", "high" to "高清", "ultra" to "最高",
)

internal val FPS_LABELS = listOf(30 to "30", 60 to "60", 120 to "120")

fun qualityLabel(q: String): String = QUALITY_LABELS.firstOrNull { it.first == q }?.second ?: q

@Composable
fun ScreenScreen(state: AppState) {
    val real = state.real
    val connected = real.phase == RealPhase.Connected && state.realOn
    val watching = real.screenState?.active == true || real.screenPendingQuality != null

    // 全屏操控路由形态（点「全屏观看」立刻挂载 WatchSurface 提前就绪 TextureView+Decoder，
    // 消除首帧 IDR 丢失与预览→全屏二次重建；网络瞬断期间保住全屏态等待就地无感重连）
    if (state.screenFullscreen && (watching || state.screenWantCast)) {
        val activity = LocalContext.current as? Activity
        SideEffect {
            val targetOrient = real.screenOrientationLock ?: ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            if (activity?.requestedOrientation != targetOrient) {
                activity?.requestedOrientation = targetOrient
            }
        }
        DisposableEffect(Unit) {
            if (real.screenOrientationLock == null) {
                real.screenOrientationLock = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            }
            activity?.requestedOrientation = real.screenOrientationLock ?: ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            onDispose {
                real.screenOrientationLock = null
                activity?.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
            }
        }
        WatchSurface(real, state, onToggleFullscreen = { state.screenFullscreen = false })
        return
    }

    val activeMonitorId = (if (watching) {
        real.screenPendingMonitor ?: real.screenState?.monitor?.takeIf { it >= 0 } ?: state.screenPickMonitor
    } else {
        state.screenPickMonitor
    }).coerceAtLeast(0)
    val activeMonitor = real.screenMonitors.firstOrNull { it.id == activeMonitorId }
        ?: real.screenMonitors.firstOrNull()
    val activeQuality = if (watching) {
        real.screenPendingQuality ?: real.screenState?.quality ?: state.screenPickQuality
    } else {
        state.screenPickQuality
    }
    val activeFps = if (watching) {
        real.screenPendingFps ?: real.screenState?.fps?.takeIf { it > 0 } ?: state.screenPickFps
    } else {
        state.screenPickFps
    }
    val encoderLabel = real.screenState?.encoder?.takeIf { it.isNotBlank() } ?: "H.264"

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        // 顶栏（对齐原型 route-screen .topbar：标题 + 状态徽章 + 连接药丸）
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(start = 16.dp, end = 12.dp, top = 8.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                text = "投屏",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 18.sp, fontWeight = FontWeight.ExtraBold),
                color = Lx.colors.Fg,
            )
            when {
                !connected && state.screenWantCast -> LxPill("重连中", variant = LxPillVariant.Amber)
                !connected -> LxPill("已断开", variant = LxPillVariant.Danger)
                watching -> LxPill("投屏中", variant = LxPillVariant.Success)
                state.screenWantCast && state.screenAutoPaused -> LxPill("已自动暂停", variant = LxPillVariant.Amber)
                real.screenStartPending || real.screenBusy || state.screenWantCast -> LxPill("启动中", variant = LxPillVariant.Amber)
                else -> LxPill("未投屏", variant = LxPillVariant.Muted)
            }
            Spacer(Modifier.weight(1f))
            ConnPill(
                online = state.pillOnline(),
                name = state.pillName(),
                onClick = { state.navigate(Route.Connections) },
            )
        }

        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (!connected) {
                Box(Modifier.padding(horizontal = 14.dp)) {
                    BackendDownBar(
                        down = real.phase == RealPhase.Failed || !state.realOn,
                        reconnecting = real.reconnecting,
                        onRetry = {
                            if (state.realOn) real.retry(state.realAddr, state.realToken)
                            else state.navigate(Route.Connections)
                        },
                        message = if (!state.realOn) "后端未连接，无法拉取桌面画面" else (real.phaseMessage ?: "后端未连接，无法拉取桌面画面"),
                        pairingInvalid = real.pairingInvalid,
                        onRepair = { state.navigate(Route.Pairing) },
                    )
                }
            }

            // 1. 实时预览舞台（16:10 圆角 18dp；未投屏时不挂载 MediaCodec 解码器，保住首帧 IDR）
            Box(
                Modifier
                    .padding(horizontal = 14.dp)
                    .fillMaxWidth()
                    .aspectRatio(16f / 10f)
                    .shadow(
                        elevation = 8.dp,
                        shape = CastStageShape,
                        clip = false,
                        ambientColor = Color.Black.copy(alpha = 0.35f),
                        spotColor = Color.Black.copy(alpha = 0.35f),
                    )
                    .clip(CastStageShape)
                    .background(Color(0xFF0B0D14))
                    .border(1.dp, Lx.colors.BorderStrong, CastStageShape),
            ) {
                if ((watching || state.screenWantCast) && connected && !state.screenAutoPaused) {
                    VideoSurface(
                        real = real,
                        fullscreen = false,
                        onToggleFullscreen = { state.screenFullscreen = true },
                        state = state,
                    )
                } else {
                    Box(
                        Modifier
                            .fillMaxSize()
                            .clickable(enabled = connected && real.screenShellOnline && !real.screenBusy && !real.screenStartPending) {
                                state.screenWantCast = true
                                state.screenAutoPaused = false
                                real.startScreen(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps) { err ->
                                    state.screenToast = err
                                    if (err != null) {
                                        state.screenWantCast = false
                                    } else {
                                        state.rememberScreenCast(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps)
                                    }
                                }
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (real.screenStartPending || real.screenBusy) {
                                LxSpinner()
                                Text("正在建立投屏画面…", style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold), color = Color.White.copy(alpha = 0.88f))
                            } else {
                                Icon(
                                    imageVector = LxIcons.Monitor,
                                    contentDescription = null,
                                    tint = Color.White.copy(alpha = 0.65f),
                                    modifier = Modifier.size(28.dp),
                                )
                                Text(
                                    text = when {
                                        !connected -> "后端已断开"
                                        !real.screenShellOnline -> "桌面端 LxCode 壳不在线"
                                        else -> "投屏未开始，点击开始投屏"
                                    },
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold),
                                    color = Color.White.copy(alpha = 0.85f),
                                )
                            }
                        }
                    }
                }

                // 顶部 HUD 药丸（显示器名 + 帧率/编码）
                Row(
                    Modifier
                        .align(Alignment.TopCenter)
                        .fillMaxWidth()
                        .padding(10.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    StageHudPill {
                        LxStatusDot(
                            status = if (watching && connected) LxStatus.Success else LxStatus.Idle,
                            size = 6.dp,
                        )
                        Text(
                            text = activeMonitor?.name ?: "显示器 ${activeMonitorId + 1}",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
                            color = Color(0xFFF4F4F8),
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    StageHudPill {
                        Text(
                            text = "${activeFps}fps · $encoderLabel",
                            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
                            color = Color(0xFFF4F4F8),
                        )
                    }
                }

                // 底部 HUD 快捷钮（操控模式开关 + 全屏）
                if (watching && connected) {
                    Row(
                        Modifier
                            .align(Alignment.BottomCenter)
                            .fillMaxWidth()
                            .padding(10.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        StageHudButton(
                            icon = LxIcons.Tap,
                            label = if (state.screenControlMode) "操控模式" else "仅观看",
                            active = state.screenControlMode,
                            onClick = {
                                val next = !state.screenControlMode
                                state.setScreenControl(next)
                                state.showToast(if (next) "已开启远程操控模式" else "已切换为仅观看模式")
                            },
                        )
                        StageHudButton(
                            icon = LxIcons.Expand,
                            label = "全屏",
                            active = false,
                            onClick = { state.screenFullscreen = true },
                        )
                    }
                }
            }

            // 2. 快捷双按钮（开始/停止投屏 + 全屏观看，各占 50% 铺满整行）
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (watching || state.screenWantCast) {
                    LxButton(
                        text = "停止投屏",
                        onClick = { state.endScreenSession() },
                        modifier = Modifier.weight(1f),
                        variant = LxButtonVariant.Secondary,
                        size = LxButtonSize.Large,
                        enabled = !real.screenBusy,
                        leadingIcon = {
                            Icon(LxIcons.Pause, null, tint = Lx.colors.Fg, modifier = Modifier.size(15.dp))
                        },
                    )
                } else {
                    LxButton(
                        text = if (real.screenStartPending) "启动中…" else "开始投屏",
                        onClick = {
                            if (!connected) {
                                state.showToast("请先连接后端主机")
                                return@LxButton
                            }
                            state.screenWantCast = true
                            state.screenAutoPaused = false
                            real.startScreen(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps) { err ->
                                state.screenToast = err
                                if (err != null) {
                                    state.screenWantCast = false
                                } else {
                                    state.rememberScreenCast(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps)
                                }
                            }
                        },
                        modifier = Modifier.weight(1f),
                        variant = LxButtonVariant.Primary,
                        size = LxButtonSize.Large,
                        enabled = connected && real.screenShellOnline && !real.screenBusy && !real.screenStartPending,
                        leadingIcon = {
                            Icon(LxIcons.Play, null, tint = Lx.colors.AccentInk, modifier = Modifier.size(15.dp))
                        },
                    )
                }
                LxButton(
                    text = "全屏观看",
                    onClick = {
                        if (!connected) {
                            state.showToast("请先连接后端主机")
                            return@LxButton
                        }
                        if (watching || state.screenWantCast) {
                            state.screenAutoPaused = false
                            state.screenFullscreen = true
                        } else if (real.screenShellOnline && !real.screenBusy && !real.screenStartPending) {
                            state.screenWantCast = true
                            state.screenAutoPaused = false
                            state.screenFullscreen = true
                            real.startScreen(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps) { err ->
                                state.screenToast = err
                                if (err != null) {
                                    state.screenFullscreen = false
                                    state.screenWantCast = false
                                } else {
                                    state.rememberScreenCast(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps)
                                }
                            }
                        }
                    },
                    modifier = Modifier.weight(1f),
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Large,
                    enabled = connected && (watching || state.screenWantCast || (real.screenShellOnline && !real.screenBusy && !real.screenStartPending)),
                    leadingIcon = {
                        Icon(LxIcons.Expand, null, tint = Lx.colors.AccentInk, modifier = Modifier.size(15.dp))
                    },
                )
            }

            // 兼容模式/上次失败提示与诊断面板
            val st = real.screenState
            if (st?.active == true && st.fallbackActive) {
                var logged by rememberSaveable { mutableStateOf(false) }
                LaunchedEffect(Unit) {
                    if (!logged) {
                        logged = true
                        real.screenEvent("兜底提示 fallback_active：主捕获路径不可用，壳已回落兼容模式")
                    }
                }
                Row(
                    Modifier
                        .padding(horizontal = 14.dp)
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(Lx.colors.AmberSoft)
                        .border(1.dp, Lx.colors.Amber.copy(alpha = 0.32f), RoundedCornerShape(12.dp))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    LxPill("兼容模式", variant = LxPillVariant.Amber)
                    Text(
                        text = "主捕获路径不可用，已回落兼容捕获模式",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                        color = Lx.colors.AmberInk,
                        modifier = Modifier.weight(1f),
                    )
                }
            } else if (st?.error != null) {
                Row(
                    Modifier
                        .padding(horizontal = 14.dp)
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(Lx.colors.DangerSoft)
                        .border(1.dp, Lx.colors.Danger.copy(alpha = 0.28f), RoundedCornerShape(12.dp))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    LxPill("异常", variant = LxPillVariant.Danger)
                    Text(
                        text = st.error,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                        color = Lx.colors.Danger,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            // 3. 显示器选择卡片（2 列网格，对齐原型 .card-box + .mon-grid）
            if (connected && real.screenMonitors.isNotEmpty()) {
                CastCardBox(
                    title = "选择显示器",
                    subtitle = state.activeName,
                ) {
                    val rows = real.screenMonitors.chunked(2)
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        rows.forEach { pair ->
                            Row(
                                Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                pair.forEach { m ->
                                    val selected = activeMonitorId == m.id
                                    MonitorGridCard(
                                        monitor = m,
                                        selected = selected,
                                        onClick = {
                                            if (watching) {
                                                real.setScreenMonitor(m.id) { err ->
                                                    if (err != null) state.screenToast = err
                                                    else {
                                                        state.rememberScreenCast(m.id, activeQuality, activeFps)
                                                        state.showToast("已切换至 ${m.name}")
                                                    }
                                                }
                                            } else {
                                                state.rememberScreenCast(m.id, activeQuality, activeFps)
                                                state.showToast("已选择 ${m.name}")
                                            }
                                        },
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                                if (pair.size == 1) Spacer(Modifier.weight(1f))
                            }
                        }
                    }
                }
            }

            // 4. 画面参数卡片（画质 + 帧率分段器，投屏前与投屏中均可实时切换）
            if (connected && real.screenShellOnline) {
                CastCardBox(
                    title = "画面参数",
                    subtitle = "${qualityLabel(activeQuality)} · ${activeFps}fps",
                ) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            Text(
                                text = "画质",
                                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                                color = Lx.colors.FgMuted,
                            )
                            SegmentedControl(
                                options = QUALITY_LABELS.map { it.first },
                                selected = activeQuality,
                                onSelect = { key ->
                                    if (watching) {
                                        real.setScreenQuality(key) { err ->
                                            if (err != null) state.screenToast = err
                                            else state.rememberScreenCast(activeMonitorId, key, activeFps)
                                        }
                                    } else {
                                        state.rememberScreenCast(activeMonitorId, key, activeFps)
                                    }
                                },
                                labelOf = { qualityLabel(it) },
                            )
                        }
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            Row(
                                Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = "帧率",
                                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                                    color = Lx.colors.FgMuted,
                                )
                                if (activeFps >= 120) {
                                    Text(
                                        text = "公网隧道建议 60fps 更稳",
                                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp),
                                        color = Lx.colors.Amber,
                                    )
                                }
                            }
                            SegmentedControl(
                                options = FPS_LABELS.map { it.first.toString() },
                                selected = activeFps.toString(),
                                onSelect = { s ->
                                    val fps = s.toIntOrNull() ?: 30
                                    if (watching) {
                                        real.setScreenFps(fps) { err ->
                                            if (err != null) state.screenToast = err
                                            else state.rememberScreenCast(activeMonitorId, activeQuality, fps)
                                        }
                                    } else {
                                        state.rememberScreenCast(activeMonitorId, activeQuality, fps)
                                    }
                                },
                                labelOf = { "$it fps" },
                            )
                        }
                    }
                }
            }

            if (connected) {
                Box(Modifier.padding(horizontal = 14.dp)) {
                    DiagPanel(real)
                }
            }

            Text(
                text = "离开投屏页或切后台 5 秒后会自动暂停拉流省带宽，切回投屏页立即无感续播；网络短时波动会在全屏原地自动重连。开启「操控模式」需在电脑端允许远程操控。",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, lineHeight = 18.sp),
                color = Lx.colors.FgFaint,
                modifier = Modifier.padding(horizontal = 18.dp),
            )

            ScreenToastRow(state)
        }
    }
}

private val CastStageShape = RoundedCornerShape(18.dp)

@Composable
private fun StageHudPill(content: @Composable () -> Unit) {
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(Color(0xB80A0A0E))
            .border(1.dp, Color.White.copy(alpha = 0.14f), Lx.radius.PillShape)
            .padding(horizontal = 9.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        content()
    }
}

@Composable
private fun StageHudButton(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    active: Boolean,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(if (active) Lx.colors.Accent else Color(0xC70E0E14))
            .border(
                1.dp,
                if (active) Color.Transparent else Color.White.copy(alpha = 0.18f),
                Lx.radius.PillShape,
            )
            .clickable(onClick = onClick)
            .padding(horizontal = 11.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = if (active) Lx.colors.AccentInk else Color.White,
            modifier = Modifier.size(13.dp),
        )
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
            color = if (active) Lx.colors.AccentInk else Color.White,
        )
    }
}

@Composable
private fun CastCardBox(
    title: String,
    subtitle: String,
    content: @Composable () -> Unit,
) {
    Column(
        Modifier
            .padding(horizontal = 14.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.Border, RoundedCornerShape(16.dp))
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = title,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.Bold),
                color = Lx.colors.Fg,
            )
            Text(
                text = subtitle,
                style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp),
                color = Lx.colors.FgFaint,
            )
        }
        content()
    }
}

@Composable
private fun MonitorGridCard(
    monitor: ScreenMonitorInfo,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(12.dp)
    Column(
        modifier
            .clip(shape)
            .background(if (selected) Lx.colors.AccentSoft else Lx.colors.Bg)
            .border(
                if (selected) 1.5.dp else 1.dp,
                if (selected) Lx.colors.Accent else Lx.colors.Border,
                shape,
            )
            .clickable(onClick = onClick)
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Icon(
                imageVector = LxIcons.Monitor,
                contentDescription = null,
                tint = if (selected) Lx.colors.Accent else Lx.colors.FgMuted,
                modifier = Modifier.size(15.dp),
            )
            if (selected) {
                LxPill("当前", variant = LxPillVariant.Success)
            }
        }
        Text(
            text = monitor.name,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.Bold),
            color = Lx.colors.Fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            text = "${monitor.width}×${monitor.height}" + if (monitor.primary) " · 主屏" else "",
            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.5.sp),
            color = Lx.colors.FgMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun WatchSurface(
    real: RealBackend,
    state: AppState,
    onToggleFullscreen: () -> Unit,
) {
    // 画面适配模式：默认 true = 完整等比适配（Fit，零变形零裁切，任务栏与边角全可见）；false = 铺满（Cover）
    var fitMode by rememberSaveable { mutableStateOf(true) }
    var topBarVisible by remember { mutableStateOf(true) }
    var topBarRev by remember { mutableIntStateOf(0) }
    LaunchedEffect(topBarVisible, topBarRev, real.screenPendingQuality) {
        if (topBarVisible && real.screenPendingQuality == null) {
            delay(3500L)
            topBarVisible = false
        }
    }

    val inLandscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    val monId = real.screenState?.monitor ?: state.screenPickMonitor
    val monName = real.screenMonitors.firstOrNull { it.id == monId }?.name ?: "屏 ${monId + 1}"

    Box(Modifier.fillMaxSize().background(Color(0xFF07080C))) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            VideoSurface(
                real = real,
                fullscreen = true,
                fitMode = fitMode,
                onToggleFullscreen = onToggleFullscreen,
                onSingleTapWatch = {
                    topBarVisible = !topBarVisible
                    topBarRev++
                },
                state = state,
            )
        }

        // 自动隐藏顶栏（对齐原型 .cf-topbar）
        AnimatedVisibility(
            visible = topBarVisible || real.screenPendingQuality != null,
            enter = fadeIn(),
            exit = fadeOut(),
            modifier = Modifier.align(Alignment.TopCenter),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .fillMaxWidth()
                    .background(
                        Brush.verticalGradient(
                            0f to Color.Black.copy(alpha = 0.85f),
                            1f to Color.Transparent,
                        ),
                    )
                    .statusBarsPadding()
                    .height(48.dp)
                    .padding(horizontal = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                LxIconButton(onClick = onToggleFullscreen) {
                    Icon(
                        imageVector = LxIcons.Shrink,
                        contentDescription = "退出全屏",
                        tint = Color.White,
                        modifier = Modifier.size(18.dp),
                    )
                }
                Text(
                    text = if (!state.screenControlMode) {
                        "观看模式"
                    } else if (state.screenTrackpadMode) {
                        "触控板"
                    } else {
                        "直接触控"
                    },
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold),
                    color = if (state.screenControlMode) Lx.colors.AccentInk else Color.White,
                    modifier = Modifier
                        .clip(Lx.radius.PillShape)
                        .background(
                            if (state.screenControlMode) Lx.colors.Accent
                            else Color(0xB80A0A0E),
                        )
                        .border(
                            1.dp,
                            if (state.screenControlMode) Color.Transparent else Color.White.copy(alpha = 0.14f),
                            Lx.radius.PillShape,
                        )
                        .clickable {
                            topBarRev++
                            if (!state.screenControlMode) {
                                state.setScreenControl(true)
                                state.screenToast = if (state.screenTrackpadMode) "已开启操控 · 触控板模式" else "已开启操控 · 直接触控模式"
                            } else {
                                val next = !state.screenTrackpadMode
                                state.setScreenTrackpad(next)
                                state.screenToast = if (next) "已切换为触控板模式（单指滑光标 · 双指缩放）" else "已切换为直接触控模式（点哪按哪 · 双指缩放）"
                            }
                        }
                        .padding(horizontal = 9.dp, vertical = 4.dp),
                )
                Text(
                    text = if (real.screenPendingQuality != null) {
                        "${qualityLabel(real.screenPendingQuality ?: "medium")} · ${real.screenPendingFps ?: 30}fps（切换中）"
                    } else {
                        "$monName · ${if (inLandscape) "横屏" else "竖屏"} · ${real.screenState?.fps?.takeIf { it > 0 } ?: 30}fps"
                    },
                    style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp),
                    color = Color.White.copy(alpha = 0.78f),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                val dotStatus = when (real.phase) {
                    RealPhase.Connected -> LxStatus.Success
                    RealPhase.Connecting -> LxStatus.Run
                    RealPhase.Failed -> LxStatus.Danger
                    RealPhase.Offline -> LxStatus.Idle
                }
                LxStatusDot(status = dotStatus, size = 7.dp)
            }
        }

        ScreenFloatingBall(
            real = real,
            state = state,
            fitMode = fitMode,
            onToggleFitMode = {
                fitMode = !fitMode
                state.screenToast = if (fitMode) "画面比例：自适应" else "画面比例：铺满"
            },
            topBarVisible = topBarVisible,
            onToggleTopBar = {
                topBarVisible = !topBarVisible
                topBarRev++
            },
            onToggleFullscreen = onToggleFullscreen,
        )

        state.screenToast?.takeIf { it.isNotEmpty() }?.let { msg ->
            LaunchedEffect(msg) {
                delay(3000)
                state.screenToast = null
            }
            Text(
                msg,
                style = Lx.type.Pill,
                color = Color.White,
                maxLines = 1,
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .statusBarsPadding()
                    .padding(top = 52.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Color.Black.copy(alpha = 0.72f))
                    .padding(horizontal = 12.dp, vertical = 6.dp),
            )
        }

        if (state.screenControlMode && state.screenKeyboardVisible) {
            Box(Modifier.align(Alignment.BottomCenter)) {
                ControlKeyboardBar(real, state)
            }
        }
    }
}

@Composable
private fun ScreenToastRow(state: AppState) {
    state.screenToast?.let { msg ->
        if (msg.isNotEmpty()) {
            Text(
                text = msg,
                style = Lx.type.BodySmall,
                color = Lx.colors.FgMuted,
                modifier = Modifier.padding(horizontal = 18.dp),
            )
        }
        LaunchedEffect(msg) {
            delay(4000)
            state.screenToast = null
        }
    }
}
