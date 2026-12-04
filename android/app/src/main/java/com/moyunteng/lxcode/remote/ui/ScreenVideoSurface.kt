// ScreenVideoSurface —— 投屏 SurfaceView 渲染 + 观看/控制手势状态机 + 触控反馈。
//
// 修复要点：
//  1. pointerInput 按 (controlMode, fullscreen, fitMode) 键控，悬浮球切控制模式立刻生效；
//  2. 控制模式双指捏合真实驱动 scale/offsetX/offsetY（不再只置 isPinch 丢弃事件），
//     并用 4% 间距变化门槛与双指滚轮清晰分流；
//  3. 控制模式左键拖拽/右键长按抬起 up 必带最后归一化坐标 (lastNx, lastNy)，
//     绝不再把电脑鼠标光标甩回左上角 (0, 0)；
//  4. 控制模式支持单指双击 → dblclick + 轻触反馈涟漪；
//  5. 解码器分辨率由 onVideoSizeChanged 回调直接推送到主线程，消除 500ms 永久轮询；
//  6. 画面支持「铺满 (Cover) / 完整 (Fit)」实时切换，缩放后提供一键「重置 1×」胶囊。
package com.moyunteng.lxcode.remote.ui

import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Size
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Cast
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.isSpecified
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.RealPhase
import com.moyunteng.lxcode.remote.net.ScreenInputParams
import kotlinx.coroutines.delay
import kotlin.math.abs

/** 控制模式下双指区分「捏合缩放」与「双指滚动」的缩放增量门槛（4%）。 */
private const val CONTROL_PINCH_THRESHOLD = 0.04f

/** 单次触控视觉反馈记录（点击 / 右键 / 双击）。 */
private data class TouchRipple(
    val id: Int,
    val pos: Offset,
    val rightClick: Boolean,
)

@Composable
internal fun VideoSurface(
    real: RealBackend,
    fullscreen: Boolean = false,
    fitMode: Boolean = false,
    onToggleFullscreen: () -> Unit = {},
    onSingleTapWatch: () -> Unit = {},
    state: AppState? = null,
) {
    var surface by remember { mutableStateOf<Surface?>(null) }
    var decoder by remember { mutableStateOf<ScreenDecoder?>(null) }
    var wasConnected by remember { mutableStateOf(true) }
    var scale by remember { mutableFloatStateOf(1f) }
    var offsetX by remember { mutableFloatStateOf(0f) }
    var offsetY by remember { mutableFloatStateOf(0f) }
    var containerSize by remember { mutableStateOf(Size(0, 0)) }
    var videoDims by remember {
        val st = real.screenDecoder?.stats()
        mutableStateOf((st?.width ?: 0) to (st?.height ?: 0))
    }
    var ripple by remember { mutableStateOf<TouchRipple?>(null) }
    var rippleSeq by remember { mutableIntStateOf(0) }

    fun resetGestures() {
        scale = 1f
        offsetX = 0f
        offsetY = 0f
    }

    fun emitRipple(x: Float, y: Float, rightClick: Boolean = false) {
        rippleSeq++
        ripple = TouchRipple(rippleSeq, Offset(x, y), rightClick)
    }

    // 断线 ≥3s 清理旧解码器，重连后等新 IDR 干净重建
    LaunchedEffect(Unit) {
        while (true) {
            delay(1000)
            val nowConnected = real.phase == RealPhase.Connected
            if (wasConnected && !nowConnected) {
                delay(3000)
                if (real.phase != RealPhase.Connected) {
                    decoder?.stop()
                    decoder = null
                    real.screenDecoder = null
                }
            }
            wasConnected = real.phase == RealPhase.Connected
        }
    }

    val config = LocalConfiguration.current
    LaunchedEffect(config.orientation, config.screenWidthDp, config.screenHeightDp, fitMode) {
        resetGestures()
    }

    DisposableEffect(Unit) {
        onDispose { resetGestures() }
    }

    val viewportPx = remember(containerSize) {
        containerSize.width.toFloat() to containerSize.height.toFloat()
    }
    val currentViewportPx by rememberUpdatedState(viewportPx)
    val currentVideoDims by rememberUpdatedState(videoDims)
    val controlMode = state?.screenControlMode == true && fullscreen

    val surfaceSize = remember(containerSize, videoDims, fullscreen, fitMode) {
        if (fullscreen && !fitMode) {
            coverVideoSize(
                viewportW = containerSize.width.toFloat(),
                viewportH = containerSize.height.toFloat(),
                videoW = videoDims.first,
                videoH = videoDims.second,
            )
        } else {
            fitVideoSize(
                viewportW = containerSize.width.toFloat(),
                viewportH = containerSize.height.toFloat(),
                videoW = videoDims.first,
                videoH = videoDims.second,
            )
        }
    }
    val currentSurfaceSize by rememberUpdatedState(surfaceSize)
    val currentOnToggleFullscreen by rememberUpdatedState(onToggleFullscreen)
    val currentOnSingleTapWatch by rememberUpdatedState(onSingleTapWatch)

    var controlErrorShown by remember(controlMode) { mutableStateOf(false) }
    val sendInput: (ScreenInputParams) -> Unit = { p ->
        real.sendScreenInput(p.copy(monitor = real.screenState?.monitor ?: 0)) { err ->
            if (!controlErrorShown && state != null) {
                controlErrorShown = true
                state.screenToast = err
            }
        }
    }
    val haptics = LocalHapticFeedback.current

    fun clampCurrentOffset(targetScale: Float, targetOffset: Offset): Offset {
        val (vw, vh) = currentViewportPx
        val surf = currentSurfaceSize
        if (vw <= 0f || vh <= 0f || surf.width <= 0f || surf.height <= 0f) return Offset.Zero
        val limX = ((surf.width * targetScale - vw).coerceAtLeast(0f)) / 2f
        val limY = ((surf.height * targetScale - vh).coerceAtLeast(0f)) / 2f
        return clampPanToCover(targetOffset, limX, limY)
    }

    val minZoom = remember(viewportPx, videoDims, fullscreen, fitMode) {
        if (fullscreen && !fitMode) {
            fitBaseScale(viewportPx.first, viewportPx.second, videoDims.first, videoDims.second)
        } else {
            1f
        }
    }
    val currentMinZoom by rememberUpdatedState(minZoom)

    Box(
        Modifier
            .then(
                if (fullscreen) {
                    Modifier
                        .fillMaxSize()
                        .clipToBounds()
                } else {
                    Modifier
                        .fillMaxWidth()
                        .aspectRatio(16f / 9f)
                        .clip(Lx.radius.CardShape)
                },
            )
            .background(Lx.colors.TermBg)
            .onSizeChanged { containerSize = Size(it.width, it.height) }
            .pointerInput(controlMode, fullscreen, fitMode) {
                if (controlMode && fullscreen) {
                    // ===== 控制模式手势 =====
                    // 单指 tap = 左键单击；220ms 内再次单指 tap = 左键双击（dblclick）；
                    // 单指滑动 = 左键拖拽（down → move×N → up 带最终坐标）；
                    // 单指长按 = 右键按下 + 触觉反馈（可直接抬起弹菜单或拖拽，up 带最终坐标）；
                    // 双指轻点 = 右键单击；双指同向滑 = 滚轮；双指捏合 = 本地缩放 + 平移。
                    var lastTapAt = 0L
                    var lastTapPos = Offset.Zero
                    awaitEachGesture {
                        val first = awaitFirstDown()
                        first.consume()
                        var sentDown = false
                        var rightDownSent = false
                        var sawSecond = false
                        var isScroll = false
                        var isPinch = false
                        var lastScrollY = first.position.y
                        var lastScrollX = first.position.x
                        var pinchAccum = 1f
                        val startX = first.position.x
                        val startY = first.position.y
                        val downAt = SystemClock.uptimeMillis()
                        val longPressTimeout = viewConfiguration.longPressTimeoutMillis
                        var lastX = startX
                        var lastY = startY
                        var lastNorm: Pair<Float, Float>? = null
                        var moved = false

                        fun normOf(x: Float, y: Float): Pair<Float, Float>? =
                            touchToNormalized(
                                x, y,
                                currentViewportPx.first, currentViewportPx.second,
                                scale, offsetX, offsetY,
                                currentSurfaceSize.width, currentSurfaceSize.height,
                            )

                        while (true) {
                            val pendingLongPress = !moved && !sentDown && !rightDownSent && !sawSecond
                            val event = if (pendingLongPress) {
                                val remaining = longPressTimeout - (SystemClock.uptimeMillis() - downAt)
                                if (remaining > 0) withTimeoutOrNull(remaining) { awaitPointerEvent() } else null
                            } else {
                                awaitPointerEvent()
                            }
                            if (event == null) {
                                val n = normOf(lastX, lastY)
                                if (n != null) {
                                    rightDownSent = true
                                    lastNorm = n
                                    emitRipple(lastX, lastY, rightClick = true)
                                    sendInput(
                                        ScreenInputParams(
                                            type = "down",
                                            x = n.first.toDouble(),
                                            y = n.second.toDouble(),
                                            button = "right",
                                        ),
                                    )
                                    haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                                } else {
                                    moved = true
                                }
                                continue
                            }
                            val pressed = event.changes.count { it.pressed }
                            if (pressed == 0) break
                            val pos = event.changes.firstOrNull()?.position ?: break
                            lastX = pos.x
                            lastY = pos.y
                            if (pressed >= 2) {
                                if (!sawSecond) {
                                    sawSecond = true
                                    val c0 = event.calculateCentroid()
                                    if (c0.isSpecified) {
                                        lastScrollX = c0.x
                                        lastScrollY = c0.y
                                    }
                                    pinchAccum = 1f
                                }
                                if (!rightDownSent && !sentDown) {
                                    val zoom = event.calculateZoom()
                                    val pan = event.calculatePan()
                                    val centroid = event.calculateCentroid()
                                    if (!isPinch && !isScroll && abs(zoom - 1f) > ZOOM_NOISE_EPSILON) {
                                        pinchAccum *= zoom
                                        if (abs(pinchAccum - 1f) > CONTROL_PINCH_THRESHOLD) {
                                            isPinch = true
                                        }
                                    }
                                    if (isPinch && centroid.isSpecified) {
                                        val (newScale, zoomedOffset) = applyPinchZoom(
                                            scale, zoom, Offset(offsetX, offsetY), centroid,
                                            minScale = currentMinZoom,
                                        )
                                        val panned = clampCurrentOffset(newScale, applyPinchPan(zoomedOffset, pan))
                                        scale = newScale
                                        offsetX = panned.x
                                        offsetY = panned.y
                                    } else if (!isPinch && centroid.isSpecified) {
                                        val dy = centroid.y - lastScrollY
                                        val dx = centroid.x - lastScrollX
                                        if (abs(dy) > 10f || abs(dx) > 10f) {
                                            isScroll = true
                                            lastScrollY = centroid.y
                                            lastScrollX = centroid.x
                                            normOf(centroid.x, centroid.y)?.let { (nx, ny) ->
                                                sendInput(
                                                    ScreenInputParams(
                                                        type = "scroll",
                                                        x = nx.toDouble(),
                                                        y = ny.toDouble(),
                                                        dx = (dx / 48.0),
                                                        dy = (-dy / 36.0),
                                                    ),
                                                )
                                            }
                                        }
                                    }
                                    event.changes.forEach { it.consume() }
                                }
                                continue
                            }

                            // 仅剩单指，但本轮曾进过双指操作：不再转左键拖拽
                            if (sawSecond) {
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            if (rightDownSent || moved ||
                                (pos - Offset(startX, startY)).getDistance() > viewConfiguration.touchSlop
                            ) {
                                moved = true
                                val n = normOf(pos.x, pos.y) ?: continue
                                lastNorm = n
                                if (!rightDownSent && !sentDown) {
                                    sentDown = true
                                    sendInput(
                                        ScreenInputParams(
                                            type = "down",
                                            x = n.first.toDouble(),
                                            y = n.second.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                }
                                sendInput(
                                    ScreenInputParams(
                                        type = "move",
                                        x = n.first.toDouble(),
                                        y = n.second.toDouble(),
                                    ),
                                )
                                event.changes.forEach { it.consume() }
                            }
                        }

                        // 抬起收尾：up 必带最终归一化坐标，绝不让电脑鼠标光标跳回 (0, 0)
                        if (rightDownSent) {
                            val n = normOf(lastX, lastY) ?: lastNorm
                            sendInput(
                                ScreenInputParams(
                                    type = "up",
                                    x = n?.first?.toDouble(),
                                    y = n?.second?.toDouble(),
                                    button = "right",
                                ),
                            )
                        } else if (sentDown) {
                            val n = normOf(lastX, lastY) ?: lastNorm
                            sendInput(
                                ScreenInputParams(
                                    type = "up",
                                    x = n?.first?.toDouble(),
                                    y = n?.second?.toDouble(),
                                    button = "left",
                                ),
                            )
                        } else if (sawSecond && !isScroll && !isPinch) {
                            normOf(startX, startY)?.let { (nx, ny) ->
                                emitRipple(startX, startY, rightClick = true)
                                sendInput(
                                    ScreenInputParams(
                                        type = "click",
                                        x = nx.toDouble(),
                                        y = ny.toDouble(),
                                        button = "right",
                                    ),
                                )
                            }
                        } else if (!sawSecond && !moved) {
                            val now = SystemClock.uptimeMillis()
                            val isDouble = (now - lastTapAt) < 260L &&
                                (Offset(startX, startY) - lastTapPos).getDistance() < viewConfiguration.touchSlop * 2.5f
                            normOf(startX, startY)?.let { (nx, ny) ->
                                emitRipple(startX, startY, rightClick = false)
                                if (isDouble) {
                                    lastTapAt = 0L
                                    sendInput(
                                        ScreenInputParams(
                                            type = "dblclick",
                                            x = nx.toDouble(),
                                            y = ny.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                } else {
                                    lastTapAt = now
                                    lastTapPos = Offset(startX, startY)
                                    sendInput(
                                        ScreenInputParams(
                                            type = "click",
                                            x = nx.toDouble(),
                                            y = ny.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                }
                            }
                        }
                    }
                } else {
                    // ===== 观看 / 卡内模式手势 =====
                    awaitEachGesture {
                        val down = awaitFirstDown()
                        down.consume()
                        var isTransform = false
                        var pastSlop = false
                        var upSeen = false
                        val classifyDeadline = SystemClock.uptimeMillis() + 280L
                        while (true) {
                            val remaining = classifyDeadline - SystemClock.uptimeMillis()
                            val event = withTimeoutOrNull(remaining.coerceAtLeast(1L)) { awaitPointerEvent() }
                            if (event == null) break
                            val pressed = event.changes.count { it.pressed }
                            val anyPos = event.changes.firstOrNull() ?: break
                            if (event.changes.size > 1 || pressed > 1) {
                                isTransform = true
                            } else if (!pastSlop && anyPos.positionChange().getDistance() > viewConfiguration.touchSlop) {
                                pastSlop = true
                                isTransform = true
                            }
                            if (!anyPos.pressed) upSeen = true
                            if (isTransform || upSeen) break
                        }
                        if (!isTransform || !fullscreen) {
                            var doubleTap = false
                            val second = withTimeoutOrNull(260L) { awaitFirstDown(requireUnconsumed = false) }
                            if (second != null) {
                                second.consume()
                                val secondUp = withTimeoutOrNull(260L) {
                                    while (true) {
                                        val ev = awaitPointerEvent()
                                        if (ev.changes.all { !it.pressed }) break
                                    }
                                    true
                                }
                                doubleTap = secondUp == true
                            }
                            if (doubleTap) {
                                currentOnToggleFullscreen()
                                resetGestures()
                            } else if (fullscreen && !isTransform) {
                                currentOnSingleTapWatch()
                            }
                        } else {
                            val minS = currentMinZoom
                            while (true) {
                                val event = awaitPointerEvent()
                                val pressed = event.changes.count { it.pressed }
                                if (pressed == 0) break
                                val zoom = event.calculateZoom()
                                val pan = event.calculatePan()
                                val c = event.calculateCentroid()
                                if (pressed >= 2 && c.isSpecified) {
                                    val (newScale, newOffset) = applyPinchZoom(
                                        scale, zoom, Offset(offsetX, offsetY), c,
                                        minScale = minS,
                                    )
                                    scale = newScale
                                    offsetX = newOffset.x
                                    offsetY = newOffset.y
                                }
                                if (scale > minS + 1e-4f || !fitMode) {
                                    val clamped = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), pan))
                                    offsetX = clamped.x
                                    offsetY = clamped.y
                                    event.changes.forEach { it.consume() }
                                }
                            }
                            if (scale <= minS + 0.001f && fitMode) {
                                scale = minS; offsetX = 0f; offsetY = 0f
                            }
                        }
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        val density = LocalDensity.current
        AndroidView(
            factory = { ctx ->
                SurfaceView(ctx).apply {
                    holder.addCallback(object : SurfaceHolder.Callback {
                        override fun surfaceCreated(holder: SurfaceHolder) {
                            surface = holder.surface
                        }

                        override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) {}

                        override fun surfaceDestroyed(holder: SurfaceHolder) {
                            surface = null
                        }
                    })
                }
            },
            modifier = Modifier
                .size(with(density) { surfaceSize.width.toDp() }, with(density) { surfaceSize.height.toDp() })
                .graphicsLayer {
                    scaleX = scale
                    scaleY = scale
                    translationX = offsetX
                    translationY = offsetY
                },
        )

        // 控制模式触控视觉涟漪（纯绘制，不拦截指针事件）
        ripple?.let { r ->
            TouchRippleOverlay(ripple = r) {
                if (ripple?.id == r.id) ripple = null
            }
        }

        // 占位态：未投屏且没有解码器
        if (real.screenState?.active != true && decoder == null) {
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(Lx.space.s6),
            ) {
                Box(
                    Modifier
                        .size(44.dp)
                        .border(1.dp, Lx.colors.BorderStrong, Lx.radius.CardShape),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Filled.Cast,
                        contentDescription = null,
                        tint = Lx.colors.TermDim,
                        modifier = Modifier.size(20.dp),
                    )
                }
                Text("选择显示器开始查看", style = Lx.type.Pill, color = Lx.colors.TermDim)
            }
        }

        // 全屏缩放后显示「1.6× · 重置」小胶囊（左下角避开系统条）
        val isZoomedOrPanned = fullscreen && (abs(scale - 1f) > 0.05f || abs(offsetX) > 6f || abs(offsetY) > 6f)
        if (isZoomedOrPanned) {
            Text(
                text = String.format("%.1f× · 重置", scale),
                style = Lx.type.Pill,
                color = Color.White,
                modifier = Modifier
                    .align(Alignment.BottomStart)
                    .navigationBarsPadding()
                    .padding(start = Lx.space.s6, bottom = Lx.space.s6)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Color.Black.copy(alpha = 0.62f))
                    .border(1.dp, Color.White.copy(alpha = 0.18f), RoundedCornerShape(999.dp))
                    .clickable { resetGestures() }
                    .padding(horizontal = 10.dp, vertical = 5.dp),
            )
        }
    }

    val mainHandler = remember { Handler(Looper.getMainLooper()) }
    LaunchedEffect(surface) {
        val s = surface
        if (s != null && s.isValid) {
            val existing = decoder
            if (existing != null) {
                if (existing.rebindSurface(s)) return@LaunchedEffect
                existing.stop()
                decoder = null
                real.screenDecoder = null
            }
            lateinit var d: ScreenDecoder
            d = ScreenDecoder(
                onError = { msg, fatal -> real.onDecoderError(d, msg, fatal) },
                onVideoSizeChanged = { w, h ->
                    mainHandler.post { videoDims = w to h }
                },
            )
            // 先挂到 real.screenDecoder 再 start，确保任何回调都能通过实例身份校验
            decoder = d
            real.screenDecoder = d
            d.start(s)
        } else {
            decoder?.stop()
            decoder = null
            real.screenDecoder = null
        }
    }

    DisposableEffect(Unit) {
        onDispose {
            decoder?.stop()
            real.screenDecoder = null
        }
    }
}

@Composable
private fun TouchRippleOverlay(ripple: TouchRipple, onFinished: () -> Unit) {
    val progress = remember(ripple.id) { Animatable(0f) }
    LaunchedEffect(ripple.id) {
        progress.animateTo(1f, tween(durationMillis = 260))
        onFinished()
    }
    val ringColor = if (ripple.rightClick) Color(0xFFF59E0B) else Color.White
    Canvas(Modifier.fillMaxSize()) {
        val p = progress.value
        val radius = (10.dp + 18.dp * p).toPx()
        val alpha = (1f - p) * 0.78f
        drawCircle(
            color = ringColor.copy(alpha = alpha * 0.25f),
            radius = radius,
            center = ripple.pos,
        )
        drawCircle(
            color = ringColor.copy(alpha = alpha),
            radius = radius,
            center = ripple.pos,
            style = Stroke(width = 2.dp.toPx()),
        )
    }
}
