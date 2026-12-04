// ScreenScreen —— 投屏页主入口（设置态 / 缩小观看态 / 全屏观看态编排）。
// 视频渲染与手势见 ScreenVideoSurface.kt，悬浮球菜单见 ScreenFloatingBall.kt，
// 虚拟键盘见 ScreenControlKeyboard.kt，诊断面板见 ScreenDiagPanel.kt。
package com.moyunteng.lxcode.remote.ui

import android.app.Activity
import android.content.pm.ActivityInfo
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.AspectRatio
import androidx.compose.material.icons.filled.DesktopWindows
import androidx.compose.material.icons.filled.KeyboardArrowLeft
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
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.moyunteng.lxcode.design.component.LxButton
import com.moyunteng.lxcode.design.component.LxButtonSize
import com.moyunteng.lxcode.design.component.LxButtonVariant
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.component.LxSectionHeader
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.token.Lx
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
    val connected = real.phase == RealPhase.Connected

    var fullscreen by rememberSaveable { mutableStateOf(false) }
    DisposableEffect(Unit) {
        onDispose { fullscreen = false }
    }

    val watching = real.screenState?.active == true || real.screenPendingQuality != null

    if (watching) {
        if (state.screenFullscreen) {
            val activity = LocalContext.current as? Activity
            SideEffect {
                real.screenOrientationLock?.let { lock ->
                    activity?.requestedOrientation = lock
                }
            }
            DisposableEffect(Unit) {
                onDispose {
                    if (real.screenOrientationLock != null) {
                        real.screenOrientationLock = null
                        activity?.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
                    }
                }
            }
            WatchSurface(real, state, onToggleFullscreen = { state.screenFullscreen = false })
            return
        }
        MinimizedCastScreen(real, state, onExpand = { state.screenFullscreen = true })
        return
    }
    if (fullscreen) {
        VideoSurface(real, fullscreen = true, onToggleFullscreen = { fullscreen = !fullscreen }, state = state)
        return
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        ScreenHeader(
            title = "投屏",
            onBack = { state.route = Route.Connections },
            trailing = { HeaderConnStatus(real) },
        )

        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(Lx.space.s12),
            verticalArrangement = Arrangement.spacedBy(Lx.space.s10),
        ) {
            if (!connected) {
                BackendDownBar(
                    down = real.phase == RealPhase.Failed,
                    reconnecting = real.reconnecting,
                    onRetry = { real.retry(state.realAddr, state.realToken) },
                    message = real.phaseMessage,
                )
                ScreenHint("未连接后端——先在连接页连上电脑再投屏")
                return@Column
            }

            VideoSurface(
                real,
                fullscreen = false,
                onToggleFullscreen = { fullscreen = !fullscreen },
            )

            StatusLine(real)
            DiagPanel(real)

            if (!real.screenShellOnline) {
                ScreenHint("桌面端 Lxcode 壳不在线（请确认电脑端 Lxcode 正在运行）——无法投屏")
            } else if (real.screenMonitors.size > 1) {
                LxSectionHeader("显示器")
                real.screenMonitors.forEach { m ->
                    SelectableRow(
                        title = m.name,
                        subtitle = "${m.width}×${m.height}" + if (m.primary) " · 主显示器" else "",
                        selected = state.screenPickMonitor == m.id,
                        onClick = { state.screenPickMonitor = m.id },
                    )
                }
            } else if (real.screenMonitors.size == 1) {
                val m = real.screenMonitors[0]
                Text(
                    "显示器：${m.name}（${m.width}×${m.height}）",
                    style = Lx.type.BodySmall,
                    color = Lx.colors.FgFaint,
                )
            }

            // 投屏前即可直接配置画质与帧率（无需先开始再进悬浮球改）
            if (real.screenShellOnline) {
                Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s4)) {
                    LxSectionHeader("画质与帧率")
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
                    ) {
                        Text("清晰度", style = Lx.type.BodySmall, color = Lx.colors.FgFaint)
                        QUALITY_LABELS.forEach { (key, label) ->
                            QualityChip(
                                label = label,
                                selected = state.screenPickQuality == key,
                                onClick = {
                                    state.rememberScreenCast(state.screenPickMonitor, key, state.screenPickFps)
                                },
                            )
                        }
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
                    ) {
                        Text("帧率　", style = Lx.type.BodySmall, color = Lx.colors.FgFaint)
                        FPS_LABELS.forEach { (value, label) ->
                            QualityChip(
                                label = "${label}fps",
                                selected = state.screenPickFps == value,
                                onClick = {
                                    state.rememberScreenCast(state.screenPickMonitor, state.screenPickQuality, value)
                                },
                            )
                        }
                    }
                }
            }

            val busy = real.screenBusy
            if (real.screenShellOnline) {
                LxButton(
                    if (real.screenStartPending) "正在启动…" else "开始投屏",
                    {
                        real.startScreen(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps) { err ->
                            state.screenToast = err
                            if (err == null) {
                                state.rememberScreenCast(state.screenPickMonitor, state.screenPickQuality, state.screenPickFps)
                            }
                        }
                    },
                    variant = LxButtonVariant.Primary,
                    size = LxButtonSize.Large,
                    enabled = !busy && !real.screenStartPending,
                )
            }

            ScreenHint("投屏默认只观看。进入全屏后点悬浮球可开启「控制模式」、切换画面适应/铺满或呼出虚拟键盘；电脑端需在远程访问页开启「允许远程操控」。")
            ScreenToastRow(state)
        }
    }
}

@Composable
private fun MinimizedCastScreen(
    real: RealBackend,
    state: AppState,
    onExpand: () -> Unit,
) {
    val connected = real.phase == RealPhase.Connected
    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg),
    ) {
        ScreenHeader(
            title = "投屏",
            onBack = { state.route = Route.Connections },
            trailing = { HeaderConnStatus(real) },
        )

        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(Lx.space.s12),
            verticalArrangement = Arrangement.spacedBy(Lx.space.s10),
        ) {
            if (!connected) {
                BackendDownBar(
                    down = real.phase == RealPhase.Failed,
                    reconnecting = real.reconnecting,
                    onRetry = { real.retry(state.realAddr, state.realToken) },
                    message = real.phaseMessage,
                )
            }

            Box {
                VideoSurface(
                    real,
                    fullscreen = false,
                    onToggleFullscreen = onExpand,
                )
                LxPill(
                    "投屏中 · 双击放大",
                    variant = LxPillVariant.Success,
                    modifier = Modifier
                        .align(Alignment.TopStart)
                        .padding(Lx.space.s6),
                )
            }

            StatusLine(real)
            DiagPanel(real)

            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
            ) {
                Box(Modifier.weight(1f)) {
                    LxButton(
                        "全屏观看",
                        onExpand,
                        variant = LxButtonVariant.Primary,
                        size = LxButtonSize.Large,
                    )
                }
                Box(Modifier.weight(1f)) {
                    LxButton(
                        "停止投屏",
                        { real.stopScreen { err -> if (err != null) state.screenToast = err } },
                        variant = LxButtonVariant.Secondary,
                        size = LxButtonSize.Large,
                        enabled = !real.screenBusy,
                    )
                }
            }

            if (real.screenMonitors.size > 1) {
                LxSectionHeader("切换显示器")
                real.screenMonitors.forEach { m ->
                    SelectableRow(
                        title = m.name,
                        subtitle = "${m.width}×${m.height}" + if (m.primary) " · 主显示器" else "",
                        selected = real.screenState?.monitor == m.id,
                        onClick = {
                            real.setScreenMonitor(m.id) { err ->
                                if (err != null) state.screenToast = err
                                else state.rememberScreenCast(
                                    m.id,
                                    real.screenState?.quality ?: state.screenPickQuality,
                                    real.screenState?.fps?.takeIf { it > 0 } ?: state.screenPickFps,
                                )
                            }
                        },
                    )
                }
            }

            ScreenHint("返回连接页或对话页时投屏保持后台挂起；随时可点「全屏观看」继续操作。")
            ScreenToastRow(state)
        }
    }
}

@Composable
private fun WatchSurface(
    real: RealBackend,
    state: AppState,
    onToggleFullscreen: () -> Unit,
) {
    // 画面适配模式：false = 铺满（Cover，零黑边）；true = 完整适应（Fit，完整看到任务栏/边角）
    var fitMode by rememberSaveable { mutableStateOf(false) }
    // 顶部状态栏自动隐藏，避免长期遮挡电脑窗口标题栏与浏览器标签页
    var topBarVisible by remember { mutableStateOf(true) }
    var topBarRev by remember { mutableIntStateOf(0) }
    LaunchedEffect(topBarVisible, topBarRev, real.screenPendingQuality) {
        if (topBarVisible && real.screenPendingQuality == null) {
            delay(3500L)
            topBarVisible = false
        }
    }

    Box(Modifier.fillMaxSize().background(Lx.colors.TermBg)) {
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

        // 自动隐藏顶栏：显示模式徽标、当前参数、Fit/Cover 快捷切换与连接状态点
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
                            0f to Color.Black.copy(alpha = 0.68f),
                            1f to Color.Transparent,
                        ),
                    )
                    .statusBarsPadding()
                    .height(42.dp)
                    .padding(horizontal = Lx.space.s4),
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
            ) {
                LxIconButton(onClick = onToggleFullscreen) {
                    Icon(
                        imageVector = Icons.Filled.KeyboardArrowLeft,
                        contentDescription = "缩小（保持投屏）",
                        tint = Color.White.copy(alpha = 0.9f),
                        modifier = Modifier.size(20.dp),
                    )
                }
                Text(
                    text = if (state.screenControlMode) "控制中" else "观看",
                    style = Lx.type.Pill,
                    color = if (state.screenControlMode) Color(0xFF34D399) else Color.White.copy(alpha = 0.85f),
                    modifier = Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(
                            if (state.screenControlMode) Color(0xFF10B981).copy(alpha = 0.22f)
                            else Color.White.copy(alpha = 0.14f),
                        )
                        .padding(horizontal = 8.dp, vertical = 2.dp),
                )
                Text(
                    text = if (real.screenPendingQuality != null) {
                        "${qualityLabel(real.screenPendingQuality ?: "medium")} · ${real.screenPendingFps ?: 30}fps（切换中）"
                    } else {
                        "屏 ${(real.screenState?.monitor ?: 0) + 1} · ${qualityLabel(real.screenState?.quality ?: "medium")} · ${real.screenState?.fps?.takeIf { it > 0 } ?: 30}fps"
                    },
                    style = Lx.type.Pill,
                    color = Color.White.copy(alpha = 0.88f),
                    maxLines = 1,
                    modifier = Modifier.weight(1f),
                )
                LxIconButton(onClick = {
                    fitMode = !fitMode
                    topBarRev++
                    state.screenToast = if (fitMode) "画面：完整适应" else "画面：无边铺满"
                }) {
                    Icon(
                        imageVector = Icons.Filled.AspectRatio,
                        contentDescription = if (fitMode) "切换铺满" else "切换完整适应",
                        tint = Color.White.copy(alpha = 0.9f),
                        modifier = Modifier.size(18.dp),
                    )
                }
                val dotStatus = when (real.phase) {
                    RealPhase.Connected -> LxStatus.Success
                    RealPhase.Connecting -> LxStatus.Run
                    RealPhase.Failed -> LxStatus.Danger
                    RealPhase.Offline -> LxStatus.Idle
                }
                LxStatusDot(status = dotStatus)
            }
        }

        ScreenFloatingBall(
            real = real,
            state = state,
            fitMode = fitMode,
            onToggleFitMode = {
                fitMode = !fitMode
                state.screenToast = if (fitMode) "画面：完整适应" else "画面：无边铺满"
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
                    .padding(top = 48.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Color.Black.copy(alpha = 0.68f))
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
private fun HeaderConnStatus(real: RealBackend) {
    val (status, label) = when (real.phase) {
        RealPhase.Connected -> LxStatus.Success to "已连接"
        RealPhase.Connecting -> LxStatus.Run to "连接中"
        RealPhase.Failed -> LxStatus.Danger to "连接失败"
        RealPhase.Offline -> LxStatus.Idle to "离线"
    }
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s4),
    ) {
        LxStatusDot(status = status)
        Text(label, style = Lx.type.Pill, color = Lx.colors.FgMuted)
    }
}

@Composable
private fun StatusLine(real: RealBackend) {
    val st = real.screenState
    var lastFallbackLogged by rememberSaveable { mutableStateOf<Boolean?>(null) }
    Column(verticalArrangement = Arrangement.spacedBy(Lx.space.s4)) {
        when {
            st?.active == true -> {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
                ) {
                    LxPill("正在投屏", variant = LxPillVariant.Success)
                    Text(
                        "显示器 ${st.monitor + 1} · ${st.quality?.let { qualityLabel(it) } ?: "标准"}" +
                            " · ${st.fps.takeIf { it > 0 } ?: 30}fps" +
                            (st.encoder.takeIf { it.isNotEmpty() }?.let { " · $it" } ?: ""),
                        style = Lx.type.BodySmall,
                        color = Lx.colors.FgMuted,
                    )
                }
                // 修复原 when 死分支：active=true 且 fallbackActive=true 时同步展示兼容模式提示
                if (st.fallbackActive) {
                    LaunchedEffect(st.fallbackActive) {
                        if (lastFallbackLogged != true) {
                            lastFallbackLogged = true
                            real.screenEvent("兜底提示 fallback_active：主捕获路径不可用，壳已回落兼容模式")
                        }
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
                    ) {
                        LxPill("兼容模式捕获中", variant = LxPillVariant.Amber)
                        Text(
                            "主捕获路径不可用，已回落兼容模式（画质/性能可能下降）",
                            style = Lx.type.BodySmall,
                            color = Lx.colors.FgMuted,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
            st?.error != null -> Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
            ) {
                LxPill("上次失败", variant = LxPillVariant.Danger)
                Text(
                    st.error,
                    style = Lx.type.BodySmall,
                    color = Lx.colors.FgMuted,
                    modifier = Modifier.weight(1f),
                )
            }
            real.screenBusy -> Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
            ) {
                LxSpinner(size = 12.dp)
                Text("正在切换投屏…", style = Lx.type.BodySmall, color = Lx.colors.FgMuted)
            }
            else -> LxPill("未投屏", variant = LxPillVariant.Muted)
        }
    }
}

@Composable
private fun ScreenToastRow(state: AppState) {
    state.screenToast?.let { msg ->
        if (msg.isNotEmpty()) {
            Text(msg, style = Lx.type.BodySmall, color = Lx.colors.FgMuted)
        }
        LaunchedEffect(msg) {
            delay(4000)
            state.screenToast = null
        }
    }
}

@Composable
private fun ScreenHint(text: String) {
    Text(
        text,
        style = Lx.type.BodySmall,
        color = Lx.colors.FgFaint,
        modifier = Modifier.fillMaxWidth(),
    )
}

@Composable
private fun SelectableRow(
    title: String,
    subtitle: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .clip(Lx.radius.FieldShape)
            .background(if (selected) Lx.colors.Surface else Lx.colors.BgSide)
            .border(1.dp, if (selected) Lx.colors.BorderStrong else Lx.colors.Border, Lx.radius.FieldShape)
            .clickable(onClick = onClick)
            .padding(horizontal = Lx.space.s6, vertical = Lx.space.s6),
        horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = Icons.Filled.DesktopWindows,
            contentDescription = null,
            tint = if (selected) Lx.colors.Fg else Lx.colors.FgFaint,
            modifier = Modifier.size(16.dp),
        )
        Column(Modifier.weight(1f)) {
            Text(title, style = Lx.type.ListTitle, color = if (selected) Lx.colors.Fg else Lx.colors.FgMuted)
            Text(subtitle, style = Lx.type.Pill, color = Lx.colors.FgFaint)
        }
        if (selected) LxPill("已选", variant = LxPillVariant.Muted)
    }
}
