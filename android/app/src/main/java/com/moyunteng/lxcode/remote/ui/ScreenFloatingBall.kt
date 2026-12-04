// ScreenFloatingBall —— 全屏投屏贴边可拖拽悬浮小球 + 舒展控制面板（对齐重构原型 .sf-float-orb + .sf-float-panel）。
package com.moyunteng.lxcode.remote.ui

import android.app.Activity
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.Build
import android.view.WindowInsets
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.design.token.LxMotion
import com.moyunteng.lxcode.remote.net.RealBackend
import kotlin.math.roundToInt

/** 虚拟键盘条与悬浮面板共用圆角。 */
internal val BallMenuPanelShape = RoundedCornerShape(16.dp)

@Composable
internal fun ScreenFloatingBall(
    real: RealBackend,
    state: AppState,
    fitMode: Boolean,
    onToggleFitMode: () -> Unit,
    topBarVisible: Boolean,
    onToggleTopBar: () -> Unit,
    onToggleFullscreen: () -> Unit,
) {
    val ballSize = 44.dp
    var panelOpen by rememberSaveable { mutableStateOf(false) }
    var normX by rememberSaveable { mutableStateOf(0.96f) }
    var normY by rememberSaveable { mutableStateOf(0.50f) }
    var dragPx by remember { mutableStateOf<Offset?>(null) }

    val view = LocalView.current
    val density = LocalDensity.current
    val ballPx = with(density) { ballSize.toPx() }
    val edgeMarginPx = with(density) { 12.dp.toPx() }

    @Suppress("DEPRECATION")
    fun safePadding(): Pair<Float, Float> {
        val insets = view.rootWindowInsets ?: return 0f to 0f
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            val bars = insets.getInsets(
                WindowInsets.Type.statusBars() or
                    WindowInsets.Type.displayCutout() or
                    WindowInsets.Type.navigationBars(),
            )
            return bars.top.toFloat() to bars.bottom.toFloat()
        }
        return insets.systemWindowInsetTop.toFloat() to insets.systemWindowInsetBottom.toFloat()
    }

    fun containerSize(): Pair<Float, Float> = view.width.toFloat() to view.height.toFloat()

    fun snapToEdge(px: Offset) {
        val (w, h) = containerSize()
        if (w <= 0f || h <= 0f) return
        val (padTop, padBottom) = safePadding()
        val minY = padTop + edgeMarginPx
        val maxY = (h - padBottom - ballPx - edgeMarginPx).coerceAtLeast(minY)
        val clampedX = px.x.coerceIn(edgeMarginPx, (w - ballPx - edgeMarginPx).coerceAtLeast(edgeMarginPx))
        val clampedY = px.y.coerceIn(minY, maxY)
        val snappedX = if (clampedX + ballPx / 2f < w / 2f) edgeMarginPx else (w - ballPx - edgeMarginPx).coerceAtLeast(edgeMarginPx)
        normX = snappedX / w
        normY = clampedY / h
    }

    val config = LocalConfiguration.current
    LaunchedEffect(config.orientation, config.screenWidthDp, config.screenHeightDp) {
        val (w, h) = containerSize()
        if (w > 0f && h > 0f) snapToEdge(Offset(normX * w, normY * h))
    }

    val (w0, h0) = containerSize()
    val (padTop0, padBottom0) = safePadding()
    val restingX = (normX * w0).coerceIn(edgeMarginPx, (w0 - ballPx - edgeMarginPx).coerceAtLeast(edgeMarginPx))
    val restingY = (normY * h0).coerceIn(padTop0 + edgeMarginPx, (h0 - padBottom0 - ballPx - edgeMarginPx).coerceAtLeast(padTop0 + edgeMarginPx))
    val px = dragPx ?: Offset(restingX, restingY)

    val inLandscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    val monId = real.screenState?.monitor ?: state.screenPickMonitor
    val currentMonitor = real.screenMonitors.firstOrNull { it.id == monId }
    val monName = currentMonitor?.name ?: "屏 ${monId + 1}"
    val monRes = currentMonitor?.let { "${it.width}×${it.height}" } ?: ""
    val activeQuality = real.screenPendingQuality ?: real.screenState?.quality ?: state.screenPickQuality
    val activeFps = real.screenPendingFps ?: (real.screenState?.fps ?: 0).takeIf { it > 0 } ?: state.screenPickFps

    Box(Modifier.fillMaxSize()) {
        // 展开控制面板时的半透明点击收起遮罩
        if (panelOpen) {
            Box(
                Modifier
                    .fillMaxSize()
                    .background(Color.Black.copy(alpha = 0.28f))
                    .pointerInput(Unit) {
                        awaitEachGesture {
                            awaitFirstDown().consume()
                            panelOpen = false
                        }
                    },
            )
        }

        // 悬浮球本体（面板展开时隐藏，对齐原型 .sf-float-orb）
        val orbAlpha by lxAnimateFloat(if (panelOpen) 0f else 1f, durationMillis = LxMotion.DurationPopIn)
        if (orbAlpha > 0.02f) {
            Box(
                Modifier
                    .offset { IntOffset(px.x.roundToInt(), px.y.roundToInt()) }
                    .size(ballSize)
                    .alpha(orbAlpha)
                    .shadow(
                        elevation = 10.dp,
                        shape = CircleShape,
                        clip = false,
                        ambientColor = Color.Black.copy(alpha = 0.5f),
                        spotColor = Color.Black.copy(alpha = 0.5f),
                    )
                    .clip(CircleShape)
                    .background(
                        if (state.screenControlMode) Lx.colors.Accent
                        else Color(0xC212141C),
                    )
                    .border(
                        1.dp,
                        if (state.screenControlMode) Color.White.copy(alpha = 0.45f)
                        else Color.White.copy(alpha = 0.26f),
                        CircleShape,
                    )
                    .pointerInput(panelOpen) {
                        if (panelOpen) return@pointerInput
                        awaitEachGesture {
                            val down = awaitFirstDown()
                            down.consume()
                            val startPos = px
                            var moved = false
                            var acc = Offset.Zero
                            while (true) {
                                val event = awaitPointerEvent()
                                val change = event.changes.firstOrNull() ?: break
                                if (!change.pressed) break
                                val delta = change.positionChange()
                                if (delta != Offset.Zero) {
                                    acc += delta
                                    if (acc.getDistance() > viewConfiguration.touchSlop) moved = true
                                    if (moved) {
                                        val cur = (dragPx ?: startPos) + delta
                                        val (cw, ch) = containerSize()
                                        val (pt, pb) = safePadding()
                                        val minY = pt + edgeMarginPx
                                        val maxY = (ch - pb - ballPx - edgeMarginPx).coerceAtLeast(minY)
                                        dragPx = Offset(
                                            cur.x.coerceIn(edgeMarginPx, (cw - ballPx - edgeMarginPx).coerceAtLeast(edgeMarginPx)),
                                            cur.y.coerceIn(minY, maxY),
                                        )
                                        change.consume()
                                    }
                                }
                            }
                            if (moved) {
                                dragPx?.let { snapToEdge(it) }
                                dragPx = null
                            } else {
                                panelOpen = true
                            }
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = LxIcons.Tap,
                    contentDescription = "投屏控制",
                    tint = if (state.screenControlMode) Lx.colors.AccentInk else Color.White,
                    modifier = Modifier.size(19.dp),
                )
                // 右上角在线绿点（.sf-float-dot）
                Box(
                    Modifier
                        .align(Alignment.TopEnd)
                        .padding(top = 5.dp, end = 5.dp)
                        .size(7.dp)
                        .border(1.5.dp, Color(0xFF14161E), CircleShape)
                        .background(Lx.colors.Success, CircleShape),
                )
            }
        }

        // 底部舒展控制面板（对齐原型 .sf-float-panel；横屏自动 3 列紧凑布局 + 滚动兜底，绝不裁切）
        AnimatedVisibility(
            visible = panelOpen,
            enter = fadeIn() + slideInVertically { it / 3 },
            exit = fadeOut() + slideOutVertically { it / 3 },
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(horizontal = 14.dp, vertical = if (inLandscape) 8.dp else 18.dp),
        ) {
            val panelMaxH = (config.screenHeightDp - 20).coerceAtLeast(220).dp
            val onToggleControl = {
                val next = !state.screenControlMode
                state.setScreenControl(next)
                state.screenToast = if (next) "操控模式已开启" else "已切回观看模式"
            }
            val onRotateScreen = {
                val act = view.context as? Activity
                val orient = if (inLandscape) {
                    ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                } else {
                    ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                }
                act?.requestedOrientation = orient
                real.screenOrientationLock = orient
                panelOpen = false
            }
            val onToggleKeyboard = {
                if (!state.screenControlMode) state.setScreenControl(true)
                state.screenKeyboardVisible = !state.screenKeyboardVisible
                if (state.screenKeyboardVisible) panelOpen = false
            }
            val onToggleTrackpad = {
                if (!state.screenControlMode) state.setScreenControl(true)
                val next = !state.screenTrackpadMode
                state.setScreenTrackpad(next)
                state.screenToast = if (next) "已切换为触控板模式（防遮挡精准指针）" else "已切换为直接触控模式（点哪按哪）"
            }
            val onToggleMouseBar = {
                if (!state.screenControlMode) state.setScreenControl(true)
                state.screenMouseBarVisible = !state.screenMouseBarVisible
            }
            Column(
                Modifier
                    .widthIn(max = if (inLandscape) 580.dp else 420.dp)
                    .heightIn(max = panelMaxH)
                    .fillMaxWidth()
                    .shadow(
                        elevation = 18.dp,
                        shape = RoundedCornerShape(20.dp),
                        clip = false,
                        ambientColor = Color.Black.copy(alpha = 0.62f),
                        spotColor = Color.Black.copy(alpha = 0.62f),
                    )
                    .clip(RoundedCornerShape(20.dp))
                    .background(Color(0xED12141C))
                    .border(1.dp, Color.White.copy(alpha = 0.15f), RoundedCornerShape(20.dp))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = {},
                    )
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = if (inLandscape) 12.dp else 14.dp, vertical = if (inLandscape) 10.dp else 14.dp),
                verticalArrangement = Arrangement.spacedBy(if (inLandscape) 8.dp else 12.dp),
            ) {
                // 头部：绿点 + 标题 + 参数副行 + 关闭钮
                Row(
                    Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    LxStatusDot(status = LxStatus.Success, size = 7.dp)
                    Column(Modifier.weight(1f)) {
                        Text(
                            text = "投屏控制",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.Bold),
                            color = Color.White,
                        )
                        Text(
                            text = listOfNotNull(
                                monName,
                                monRes.takeIf { it.isNotEmpty() },
                                if (inLandscape) "横屏" else "竖屏",
                            ).joinToString(" · "),
                            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp),
                            color = Color.White.copy(alpha = 0.62f),
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Box(
                        Modifier
                            .size(28.dp)
                            .clip(CircleShape)
                            .background(Color.White.copy(alpha = 0.10f))
                            .clickable { panelOpen = false },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = LxIcons.Close,
                            contentDescription = "收起面板",
                            tint = Color.White.copy(alpha = 0.85f),
                            modifier = Modifier.size(14.dp),
                        )
                    }
                }

                // 磁贴网格：横屏 2×3 紧凑铺开，竖屏 3×2 舒展排布
                Column(verticalArrangement = Arrangement.spacedBy(if (inLandscape) 6.dp else 8.dp)) {
                    if (inLandscape) {
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            FloatPanelTile(
                                icon = LxIcons.Tap,
                                label = "远程操控",
                                status = if (state.screenControlMode) "已开启" else "仅观看",
                                active = state.screenControlMode,
                                compact = true,
                                onClick = onToggleControl,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Rotate,
                                label = "旋转画面",
                                status = "当前横屏",
                                active = true,
                                compact = true,
                                onClick = onRotateScreen,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Keyboard,
                                label = "虚拟键盘",
                                status = if (state.screenKeyboardVisible) "已展开" else "点击呼出",
                                active = state.screenKeyboardVisible,
                                compact = true,
                                onClick = onToggleKeyboard,
                                modifier = Modifier.weight(1f),
                            )
                        }
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            FloatPanelTile(
                                icon = LxIcons.Expand,
                                label = "画面比例",
                                status = if (fitMode) "自适应" else "铺满画面",
                                active = !fitMode,
                                compact = true,
                                onClick = onToggleFitMode,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Tap,
                                label = "触控方式",
                                status = if (state.screenTrackpadMode) "触控板" else "直接触控",
                                active = state.screenControlMode && state.screenTrackpadMode,
                                compact = true,
                                onClick = onToggleTrackpad,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Settings,
                                label = "快捷鼠标条",
                                status = if (state.screenMouseBarVisible) "已显示" else "已隐藏",
                                active = state.screenControlMode && state.screenMouseBarVisible,
                                compact = true,
                                onClick = onToggleMouseBar,
                                modifier = Modifier.weight(1f),
                            )
                        }
                    } else {
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            FloatPanelTile(
                                icon = LxIcons.Tap,
                                label = "远程操控",
                                status = if (state.screenControlMode) "已开启" else "仅观看",
                                active = state.screenControlMode,
                                onClick = onToggleControl,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Rotate,
                                label = "旋转画面",
                                status = "当前竖屏",
                                active = false,
                                onClick = onRotateScreen,
                                modifier = Modifier.weight(1f),
                            )
                        }
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            FloatPanelTile(
                                icon = LxIcons.Keyboard,
                                label = "虚拟键盘",
                                status = if (state.screenKeyboardVisible) "已展开" else "点击呼出",
                                active = state.screenKeyboardVisible,
                                onClick = onToggleKeyboard,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Expand,
                                label = "画面比例",
                                status = if (fitMode) "自适应" else "铺满画面",
                                active = !fitMode,
                                onClick = onToggleFitMode,
                                modifier = Modifier.weight(1f),
                            )
                        }
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            FloatPanelTile(
                                icon = LxIcons.Tap,
                                label = "触控方式",
                                status = if (state.screenTrackpadMode) "触控板指针" else "直接触控",
                                active = state.screenControlMode && state.screenTrackpadMode,
                                onClick = onToggleTrackpad,
                                modifier = Modifier.weight(1f),
                            )
                            FloatPanelTile(
                                icon = LxIcons.Settings,
                                label = "快捷鼠标条",
                                status = if (state.screenMouseBarVisible) "已显示" else "已隐藏",
                                active = state.screenControlMode && state.screenMouseBarVisible,
                                onClick = onToggleMouseBar,
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                }

                // 实时画质 / 帧率快捷行（横屏并排一行省高，竖屏分两行）
                if (inLandscape) {
                    Row(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Row(
                            Modifier.weight(1.35f),
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            QUALITY_LABELS.forEach { (key, label) ->
                                DarkQuickChip(
                                    label = label,
                                    selected = activeQuality == key,
                                    onClick = {
                                        real.setScreenQuality(key) { err ->
                                            if (err != null) state.screenToast = err
                                            else state.rememberScreenCast(monId, key, activeFps)
                                        }
                                    },
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                        Row(
                            Modifier.weight(1f),
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            FPS_LABELS.forEach { (fps, label) ->
                                DarkQuickChip(
                                    label = "${label}fps",
                                    selected = activeFps == fps,
                                    onClick = {
                                        real.setScreenFps(fps) { err ->
                                            if (err != null) state.screenToast = err
                                            else state.rememberScreenCast(monId, activeQuality, fps)
                                        }
                                    },
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    }
                } else {
                    Row(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        QUALITY_LABELS.forEach { (key, label) ->
                            DarkQuickChip(
                                label = label,
                                selected = activeQuality == key,
                                onClick = {
                                    real.setScreenQuality(key) { err ->
                                        if (err != null) state.screenToast = err
                                        else state.rememberScreenCast(monId, key, activeFps)
                                    }
                                },
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                    Row(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        FPS_LABELS.forEach { (fps, label) ->
                            DarkQuickChip(
                                label = "${label}fps",
                                selected = activeFps == fps,
                                onClick = {
                                    real.setScreenFps(fps) { err ->
                                        if (err != null) state.screenToast = err
                                        else state.rememberScreenCast(monId, activeQuality, fps)
                                    }
                                },
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                }
                if (real.screenPendingQuality != null) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        LxSpinner(size = 12.dp)
                        Text(
                            "切换中，画面将在数秒内生效…",
                            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp),
                            color = Color.White.copy(alpha = 0.72f),
                        )
                    }
                }

                // 底部快捷操作栏：切屏 / 退出全屏 / 停止投屏
                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    if (real.screenMonitors.size > 1) {
                        FloatFooterButton(
                            icon = LxIcons.Monitor,
                            label = "切屏 · $monName",
                            danger = false,
                            onClick = {
                                val list = real.screenMonitors
                                val curIdx = list.indexOfFirst { it.id == monId }.coerceAtLeast(0)
                                val next = list[(curIdx + 1) % list.size]
                                real.setScreenMonitor(next.id) { err ->
                                    if (err != null) state.screenToast = err
                                    else {
                                        state.rememberScreenCast(next.id, activeQuality, activeFps)
                                        state.screenToast = "已切换至 ${next.name}"
                                    }
                                }
                            },
                            modifier = Modifier.weight(1.2f),
                        )
                    } else {
                        FloatFooterButton(
                            icon = LxIcons.Shrink,
                            label = if (topBarVisible) "隐藏顶栏" else "显示顶栏",
                            danger = false,
                            onClick = {
                                onToggleTopBar()
                                panelOpen = false
                            },
                            modifier = Modifier.weight(1f),
                        )
                    }
                    FloatFooterButton(
                        icon = LxIcons.Shrink,
                        label = "退出全屏",
                        danger = false,
                        onClick = {
                            panelOpen = false
                            onToggleFullscreen()
                        },
                        modifier = Modifier.weight(1f),
                    )
                    FloatFooterButton(
                        icon = LxIcons.Stop,
                        label = "停止",
                        danger = true,
                        onClick = {
                            panelOpen = false
                            state.endScreenSession()
                        },
                        modifier = Modifier.weight(0.75f),
                    )
                }
            }
        }
    }
}

@Composable
private fun FloatPanelTile(
    icon: ImageVector,
    label: String,
    status: String,
    active: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    compact: Boolean = false,
) {
    val shape = RoundedCornerShape(if (compact) 11.dp else 14.dp)
    val bg = if (active) Lx.colors.Accent else Color.White.copy(alpha = 0.06f)
    val fg = if (active) Lx.colors.AccentInk else Color.White
    val iconBoxBg = if (active) Color.Black.copy(alpha = 0.16f) else Color.White.copy(alpha = 0.10f)
    Row(
        modifier
            .clip(shape)
            .background(bg)
            .border(1.dp, if (active) Color.Transparent else Color.White.copy(alpha = 0.11f), shape)
            .clickable(onClick = onClick)
            .padding(horizontal = if (compact) 9.dp else 12.dp, vertical = if (compact) 8.dp else 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(if (compact) 7.dp else 10.dp),
    ) {
        Box(
            Modifier
                .size(if (compact) 26.dp else 32.dp)
                .clip(RoundedCornerShape(if (compact) 8.dp else 10.dp))
                .background(iconBoxBg),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = fg,
                modifier = Modifier.size(if (compact) 14.dp else 16.dp),
            )
        }
        Column(Modifier.weight(1f)) {
            Text(
                text = label,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = if (compact) 11.5.sp else 12.5.sp, fontWeight = FontWeight.Bold),
                color = fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = status,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = if (compact) 10.sp else 10.5.sp),
                color = fg.copy(alpha = 0.72f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun DarkQuickChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(9.dp)
    Box(
        modifier
            .clip(shape)
            .background(if (selected) Color.White.copy(alpha = 0.22f) else Color.White.copy(alpha = 0.06f))
            .border(1.dp, if (selected) Color.White.copy(alpha = 0.35f) else Color.White.copy(alpha = 0.10f), shape)
            .clickable(onClick = onClick)
            .padding(vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium),
            color = if (selected) Color.White else Color.White.copy(alpha = 0.72f),
        )
    }
}

@Composable
private fun FloatFooterButton(
    icon: ImageVector,
    label: String,
    danger: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(11.dp)
    val bg = if (danger) Color(0x29F25C58) else Color.White.copy(alpha = 0.07f)
    val borderColor = if (danger) Color(0x57F25C58) else Color.White.copy(alpha = 0.13f)
    val fg = if (danger) Color(0xFFFF8A86) else Color.White
    Row(
        modifier
            .height(36.dp)
            .clip(shape)
            .background(bg)
            .border(1.dp, borderColor, shape)
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = fg,
            modifier = Modifier.size(14.dp),
        )
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
