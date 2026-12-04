// ScreenFloatingBall —— 投屏全屏观看态的可拖动吸边悬浮球与锚定控制菜单。
package com.moyunteng.lxcode.remote.ui

import android.app.Activity
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.Build
import android.view.WindowInsets
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.AspectRatio
import androidx.compose.material.icons.filled.Cast
import androidx.compose.material.icons.filled.FullscreenExit
import androidx.compose.material.icons.filled.Keyboard
import androidx.compose.material.icons.filled.Stop
import androidx.compose.material.icons.filled.TouchApp
import androidx.compose.material.icons.filled.Visibility
import androidx.compose.material.icons.outlined.ScreenRotation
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupPositionProvider
import androidx.compose.ui.window.PopupProperties
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.motion.lxAnimateColor
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxMotion
import com.moyunteng.lxcode.remote.net.RealBackend
import kotlin.math.roundToInt

internal val BallMenuPanelShape = RoundedCornerShape(12.dp)
private val BallMenuItemShape = RoundedCornerShape(7.dp)
private val BallMenuGap = 8.dp
private val BallMenuWidth = 248.dp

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
    val ballSize = 48.dp
    var menuOpen by rememberSaveable { mutableStateOf(false) }
    var normX by rememberSaveable { mutableStateOf(0.92f) }
    var normY by rememberSaveable { mutableStateOf(0.30f) }
    var dragPx by remember { mutableStateOf<Offset?>(null) }

    val view = LocalView.current
    val density = LocalDensity.current
    val ballPx = with(density) { ballSize.toPx() }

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
        val minY = padTop
        val maxY = (h - padBottom - ballPx).coerceAtLeast(minY)
        val clampedX = px.x.coerceIn(0f, (w - ballPx).coerceAtLeast(0f))
        val clampedY = px.y.coerceIn(minY, maxY)
        val snappedX = if (clampedX + ballPx / 2f < w / 2f) 0f else (w - ballPx).coerceAtLeast(0f)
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
    val restingX = (normX * w0).coerceIn(0f, (w0 - ballPx).coerceAtLeast(0f))
    val restingY = (normY * h0).coerceIn(padTop0, (h0 - padBottom0 - ballPx).coerceAtLeast(padTop0))
    val px = dragPx ?: Offset(restingX, restingY)

    val ballOnLeft = px.x + ballPx / 2f < w0 / 2f
    val menuShiftX = if (ballOnLeft) 0.dp else -BallMenuWidth
    val scrimAlpha by lxAnimateFloat(if (menuOpen) 0.22f else 0f, durationMillis = LxMotion.DurationPopIn)

    Box(
        Modifier
            .fillMaxSize()
            .then(
                if (menuOpen || scrimAlpha > 0.01f) {
                    Modifier
                        .graphicsLayer { alpha = if (scrimAlpha > 0.01f) 1f else 0f }
                        .background(Lx.colors.TermBg.copy(alpha = scrimAlpha))
                        .let { m ->
                            if (menuOpen) {
                                m.pointerInput(Unit) {
                                    awaitEachGesture {
                                        awaitFirstDown().consume()
                                        menuOpen = false
                                    }
                                }
                            } else m
                        }
                } else Modifier,
            ),
    ) {
        BallAnchoredMenu(
            expanded = menuOpen,
            onDismiss = { menuOpen = false },
            anchorOffsetX = px.x.roundToInt(),
            anchorOffsetY = px.y.roundToInt(),
            ballSizePx = ballPx,
            shiftXDp = menuShiftX,
        ) {
            val inLandscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
            MenuColumn {
                MenuRow(
                    icon = {
                        MenuIcon(
                            Icons.Filled.TouchApp,
                            tint = if (state.screenControlMode) Lx.colors.Success else Lx.colors.FgMuted,
                        )
                    },
                    title = if (state.screenControlMode) "关闭控制（只观看）" else "控制模式（操作电脑）",
                ) {
                    menuOpen = false
                    state.setScreenControl(!state.screenControlMode)
                }
                if (state.screenControlMode) {
                    MenuRow(
                        icon = { MenuIcon(Icons.Filled.Keyboard) },
                        title = if (state.screenKeyboardVisible) "隐藏虚拟键盘" else "虚拟键盘",
                    ) {
                        menuOpen = false
                        state.screenKeyboardVisible = !state.screenKeyboardVisible
                    }
                }
                MenuRow(
                    icon = { MenuIcon(Icons.Filled.AspectRatio) },
                    title = if (fitMode) "画面：完整适应（切为铺满）" else "画面：无边铺满（切为完整）",
                ) {
                    menuOpen = false
                    onToggleFitMode()
                }
                MenuRow(
                    icon = { MenuIcon(Icons.Filled.Visibility) },
                    title = if (topBarVisible) "隐藏顶部状态栏" else "显示顶部状态栏",
                ) {
                    menuOpen = false
                    onToggleTopBar()
                }
                MenuRow(
                    icon = { MenuIcon(Icons.Filled.Stop, tint = Lx.colors.Danger) },
                    title = "停止投屏",
                    danger = true,
                ) {
                    menuOpen = false
                    state.endScreenSession()
                }
                MenuDivider()
                MenuTitle("清晰度")
                Row(
                    Modifier.padding(horizontal = 10.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    QUALITY_LABELS.forEach { (key, label) ->
                        val selected = (real.screenPendingQuality ?: real.screenState?.quality) == key
                        QualityChip(
                            label = label,
                            selected = selected,
                            onClick = {
                                real.setScreenQuality(key) { err ->
                                    if (err != null) state.screenToast = err
                                    else state.rememberScreenCast(
                                        real.screenState?.monitor ?: 0,
                                        key,
                                        real.screenState?.fps?.takeIf { it > 0 } ?: state.screenPickFps,
                                    )
                                }
                            },
                        )
                    }
                }
                MenuTitle("帧率")
                Row(
                    Modifier.padding(horizontal = 10.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    FPS_LABELS.forEach { (value, label) ->
                        val selected =
                            (real.screenPendingFps ?: (real.screenState?.fps ?: 0).takeIf { it > 0 } ?: state.screenPickFps) == value
                        QualityChip(
                            label = label,
                            selected = selected,
                            onClick = {
                                real.setScreenFps(value) { err ->
                                    if (err != null) state.screenToast = err
                                    else state.rememberScreenCast(
                                        real.screenState?.monitor ?: 0,
                                        real.screenState?.quality ?: state.screenPickQuality,
                                        value,
                                    )
                                }
                            },
                        )
                    }
                }
                if (real.screenPendingQuality != null) {
                    Row(
                        Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        LxSpinner(size = 12.dp)
                        Text("切换中，画面将在数秒内生效…", style = Lx.type.Pill, color = Lx.colors.FgMuted)
                    }
                }
                if (real.screenMonitors.size > 1) {
                    MenuDivider()
                    MenuTitle("显示器")
                    real.screenMonitors.forEach { m ->
                        MonitorRow(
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
                MenuDivider()
                MenuRow(
                    icon = { MenuIcon(Icons.Filled.FullscreenExit) },
                    title = "缩小（保持投屏）",
                ) {
                    menuOpen = false
                    onToggleFullscreen()
                }
                MenuRow(
                    icon = { MenuIcon(Icons.Outlined.ScreenRotation) },
                    title = if (inLandscape) "竖屏观看" else "横屏观看",
                ) {
                    menuOpen = false
                    val act = view.context as? Activity
                    val orient = if (inLandscape) {
                        ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
                    } else {
                        ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                    }
                    act?.requestedOrientation = orient
                    real.screenOrientationLock = if (inLandscape) null else ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                }
            }
        }

        // 悬浮球本体：控制模式激活时带翠绿高亮环，一眼区分当前处于控制态还是纯观看态
        val ballBgAlpha by lxAnimateFloat(if (menuOpen) 0.80f else 0.58f, durationMillis = LxMotion.DurationPopIn)
        val ballIconRotation by lxAnimateFloat(if (menuOpen) 90f else 0f, durationMillis = LxMotion.DurationPopIn)
        val ringColor = if (state.screenControlMode) Lx.colors.Success.copy(alpha = 0.85f) else Color.White.copy(alpha = 0.25f)
        Box(
            Modifier
                .size(ballSize)
                .offset { IntOffset(px.x.roundToInt(), px.y.roundToInt()) }
                .clip(CircleShape)
                .background(Lx.colors.TermBg.copy(alpha = ballBgAlpha))
                .border(if (state.screenControlMode) 1.5.dp else 1.dp, ringColor, CircleShape)
                .pointerInput(Unit) {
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
                                    val (padTopD, padBottomD) = safePadding()
                                    val minY = padTopD
                                    val maxY = (ch - padBottomD - ballPx).coerceAtLeast(minY)
                                    dragPx = Offset(
                                        cur.x.coerceIn(0f, (cw - ballPx).coerceAtLeast(0f)),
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
                            menuOpen = !menuOpen
                        }
                    }
                },
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = if (state.screenControlMode) Icons.Filled.TouchApp else Icons.Filled.Cast,
                contentDescription = "投屏控制",
                tint = Color.White,
                modifier = Modifier
                    .size(22.dp)
                    .graphicsLayer { rotationZ = ballIconRotation },
            )
        }
    }
}

@Composable
private fun BallAnchoredMenu(
    expanded: Boolean,
    onDismiss: () -> Unit,
    anchorOffsetX: Int,
    anchorOffsetY: Int,
    ballSizePx: Float,
    shiftXDp: Dp,
    content: @Composable () -> Unit,
) {
    var mounted by remember { mutableStateOf(false) }
    if (expanded) mounted = true
    if (!mounted) return
    val density = LocalDensity.current
    val provider = remember(anchorOffsetX, anchorOffsetY, ballSizePx, shiftXDp, density) {
        val shiftX = with(density) { shiftXDp.roundToPx() }
        val gap = with(density) { BallMenuGap.roundToPx() }
        val margin = with(density) { 8.dp.roundToPx() }
        object : PopupPositionProvider {
            override fun calculatePosition(
                anchorBounds: IntRect,
                windowSize: IntSize,
                layoutDirection: LayoutDirection,
                popupContentSize: IntSize,
            ): IntOffset {
                val minX = margin
                val maxX = (windowSize.width - popupContentSize.width - margin).coerceAtLeast(minX)
                val x = (anchorBounds.left + shiftX).coerceIn(minX, maxX)
                val above = anchorBounds.top - popupContentSize.height - gap
                val y = (if (above < margin) anchorBounds.bottom + gap else above)
                    .coerceIn(0, (windowSize.height - popupContentSize.height).coerceAtLeast(0))
                return IntOffset(x, y)
            }
        }
    }
    Box(
        Modifier
            .offset { IntOffset(anchorOffsetX, anchorOffsetY) }
            .size(with(density) { ballSizePx.toDp() }),
    ) {
        Popup(
            popupPositionProvider = provider,
            onDismissRequest = onDismiss,
            properties = PopupProperties(focusable = true),
        ) {
            val vis = remember { MutableTransitionState(false) }
            vis.targetState = expanded
            LaunchedEffect(vis.isIdle) {
                if (vis.isIdle && !vis.targetState) mounted = false
            }
            AnimatedVisibility(
                visibleState = vis,
                enter = ballMenuPopIn(),
                exit = ballMenuCollapse(),
            ) {
                content()
            }
        }
    }
}

@Composable
private fun ballMenuPopIn(): EnterTransition {
    val fromY = with(LocalDensity.current) { (-4).dp.roundToPx() }
    val spec = tween<Float>(LxMotion.DurationPopIn, easing = LxMotion.Easing)
    return fadeIn(spec) +
        slideInVertically(tween(LxMotion.DurationPopIn, easing = LxMotion.Easing)) { fromY } +
        scaleIn(spec, initialScale = 0.98f)
}

@Composable
private fun ballMenuCollapse(): ExitTransition {
    val dropY = with(LocalDensity.current) { 8.dp.roundToPx() }
    val floatSpec = tween<Float>(200, easing = LxMotion.EasingExit)
    val offsetSpec = tween<IntOffset>(200, easing = LxMotion.EasingExit)
    return fadeOut(floatSpec) +
        slideOutVertically(offsetSpec) { dropY } +
        scaleOut(floatSpec, targetScale = 0.96f, transformOrigin = TransformOrigin(0f, 1f))
}

@Composable
private fun MenuColumn(content: @Composable () -> Unit) {
    val maxH = LocalConfiguration.current.screenHeightDp.dp * 0.78f
    Column(
        Modifier
            .width(BallMenuWidth)
            .heightIn(max = maxH)
            .verticalScroll(rememberScrollState())
            .shadow(
                elevation = 8.dp,
                shape = BallMenuPanelShape,
                clip = false,
                ambientColor = Lx.shadow.Float.copy(alpha = 0.08f),
                spotColor = Lx.shadow.Float.copy(alpha = 0.12f),
            )
            .clip(BallMenuPanelShape)
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.BorderStrong, BallMenuPanelShape)
            .padding(8.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        content()
    }
}

@Composable
private fun MenuTitle(text: String) {
    Text(
        text = text.uppercase(),
        style = TextStyle(
            fontFamily = Lx.type.Sans,
            fontSize = 10.sp,
            fontWeight = FontWeight.SemiBold,
            color = Lx.colors.FgFaint,
            letterSpacing = 0.07.em,
        ),
        modifier = Modifier.padding(start = 10.dp, end = 10.dp, top = 4.dp, bottom = 2.dp),
    )
}

@Composable
private fun MenuDivider() {
    Box(
        Modifier
            .padding(vertical = 4.dp)
            .height(1.dp)
            .fillMaxWidth()
            .background(Lx.colors.BorderSoft),
    )
}

@Composable
private fun MenuIcon(icon: ImageVector, tint: Color = Lx.colors.FgMuted) {
    Icon(
        imageVector = icon,
        contentDescription = null,
        tint = tint,
        modifier = Modifier.size(16.dp),
    )
}

@Composable
private fun MenuRow(
    icon: @Composable () -> Unit,
    title: String,
    danger: Boolean = false,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg by lxAnimateColor(
        target = when {
            pressed && danger -> Lx.colors.DangerSoft
            pressed -> Lx.colors.BorderSoft
            else -> Color.Transparent
        },
    )
    val ink = if (danger) Lx.colors.Danger else Lx.colors.Fg
    Row(
        Modifier
            .fillMaxWidth()
            .height(42.dp)
            .clip(BallMenuItemShape)
            .background(bg)
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        icon()
        Text(
            title,
            style = TextStyle(
                fontFamily = Lx.type.Sans,
                fontSize = 13.sp,
                fontWeight = FontWeight.Medium,
                color = ink,
            ),
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
internal fun QualityChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = when {
        pressed -> Lx.colors.BorderSoft
        selected -> Lx.colors.BgSide
        else -> Lx.colors.Surface
    }
    Row(
        Modifier
            .clip(BallMenuItemShape)
            .background(bg)
            .border(1.dp, if (selected) Lx.colors.BorderStrong else Lx.colors.Border, BallMenuItemShape)
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 5.dp),
    ) {
        Text(
            label,
            style = TextStyle(
                fontFamily = Lx.type.Sans,
                fontSize = 12.sp,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                color = if (selected) Lx.colors.Fg else Lx.colors.FgFaint,
            ),
        )
    }
}

@Composable
private fun MonitorRow(
    title: String,
    subtitle: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg by lxAnimateColor(target = if (pressed) Lx.colors.BorderSoft else Color.Transparent)
    Row(
        Modifier
            .fillMaxWidth()
            .clip(BallMenuItemShape)
            .background(bg)
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 5.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(
                title,
                style = TextStyle(
                    fontFamily = Lx.type.Sans,
                    fontSize = 12.5.sp,
                    fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal,
                    color = Lx.colors.Fg,
                ),
            )
            Text(
                subtitle,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.5.sp, color = Lx.colors.FgFaint),
            )
        }
        if (selected) BallMenuCheck()
    }
}

@Composable
private fun BallMenuCheck() {
    val path = remember { PathParser().parsePathString("M20 6 9 17l-5-5").toPath() }
    val fg = Lx.colors.Fg
    Canvas(Modifier.size(13.dp)) {
        val s = this.size.width / 24f
        withTransform({ scale(s, s, pivot = Offset.Zero) }) {
            drawPath(
                path,
                fg,
                style = Stroke(width = 2.2f, cap = StrokeCap.Round, join = StrokeJoin.Round),
            )
        }
    }
}
