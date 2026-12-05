// ScreenVideoSurface —— 投屏 TextureView GPU 渲染 + 观看/控制双模手势（触控板指针 + 直接触控）+ 快捷控条。
//
// 核心交互设计（对齐 ToDesk / 向日葵 / RustDesk 移动端最佳实践）：
//  1. 焦点精准缩放：将视口质心换算到 graphicsLayer 中心原点（viewportFocal），彻底消除向右下角漂移；
//  2. 无冲突双指缩放：
//     - 直接触控模式单指起手留 90ms 双指宽限窗，避免第二指稍晚落屏被误判左键拖拽而锁死缩放；
//     - 双指分类器（classifyTwoFingerIntent）以指距变化优先判 PINCH_PAN，并允许从 SCROLL 升级，
//       放大后双指同步支持平移浏览任意角落；三指轻点支持 1× ↔ 2× 智能缩放；
//  3. 双操控子模式一键切换：
//     - 触控板模式（默认）：屏幕绘制清晰虚拟光标，单指相对滑动精准定位不遮挡目标，单指轻点左键、
//       双击左键、长按拖拽、双指轻点右键、双指捏合缩放/平移；
//     - 直接触控模式：点哪按哪，单指轻点左键、双击、长按右键、滑动拖拽、双指缩放/平移/滚轮；
//  4. 单手友好快捷控条（全屏控制模式且键盘收起时显示）：
//     - 左下角常驻 [ - ] 1.0× [ + ] 单手缩放胶囊（点倍率一键复位 1×）；
//     - 底部紧凑鼠标控条（左键/右键/拖拽锁/滚轮↑↓/触控模式切换/虚拟键盘），彻底解决小屏难操作痛点。
package com.moyunteng.lxcode.remote.ui

import android.content.res.Configuration
import android.graphics.SurfaceTexture
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Size
import android.view.Surface
import android.view.TextureView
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
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredSize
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
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.PointerEvent
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import com.moyunteng.lxcode.design.component.LxSpinner
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.RealPhase
import com.moyunteng.lxcode.remote.net.ScreenInputParams
import kotlinx.coroutines.delay
import kotlin.math.abs

/** 直接触控模式单指起手双指宽限窗（ms）：防止第二指晚 30~80ms 落屏时已被误判成单指左键拖拽。 */
private const val TOUCH_DRAG_GRACE_MS = 90L

/** 单次触控视觉反馈记录（点击 / 右键 / 双击）。 */
private data class TouchRipple(
    val id: Int,
    val pos: Offset,
    val rightClick: Boolean,
)

private fun twoFingerSpanPx(event: PointerEvent): Float {
    val active = event.changes.filter { it.pressed }
    if (active.size < 2) return 0f
    return (active[0].position - active[1].position).getDistance()
}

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
    var firstFrameReady by remember { mutableStateOf(false) }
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

    // 触控板虚拟光标（归一化 0..1）与拖拽锁 / 一次性右键武装 / 单手拖画面模式
    var cursorNorm by remember { mutableStateOf(Offset(0.5f, 0.5f)) }
    var dragLocked by remember { mutableStateOf(false) }
    var longDragActive by remember { mutableStateOf(false) }
    var rightClickNextTap by remember { mutableStateOf(false) }
    var panCanvasMode by remember { mutableStateOf(false) }

    fun resetGestures() {
        scale = 1f
        offsetX = 0f
        offsetY = 0f
        panCanvasMode = false
    }

    fun emitRipple(x: Float, y: Float, rightClick: Boolean = false) {
        rippleSeq++
        ripple = TouchRipple(rippleSeq, Offset(x, y), rightClick)
    }

    fun releaseOwnedDecoder() {
        val owned = decoder ?: return
        decoder = null
        firstFrameReady = false
        // 严格按实例身份归还：切全屏/退全屏/重投时旧 VideoSurface 卸载若晚于新实例挂载，
        // 绝不能把新实例已经挂上的 real.screenDecoder 误清为 null（原黑屏根因）。
        if (real.screenDecoder === owned) {
            real.screenDecoder = null
        }
        owned.stop()
    }

    // 断线或远端未推流时重置首帧标志，让清晰的状态提示胶囊接管画面；
    // 断线 ≥3s 清理旧解码器，重连后下方 LaunchedEffect(surface, isConnected) 会自动干净重建。
    val isConnected = real.phase == RealPhase.Connected
    LaunchedEffect(isConnected, real.screenState?.active) {
        if (!isConnected || real.screenState?.active != true) {
            firstFrameReady = false
        }
    }
    LaunchedEffect(isConnected) {
        if (!isConnected && wasConnected) {
            delay(3000)
            if (real.phase != RealPhase.Connected) {
                releaseOwnedDecoder()
            }
        }
        wasConnected = isConnected
    }

    val config = LocalConfiguration.current
    val density = LocalDensity.current
    val isLandscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    // 仅在屏幕方向或适配模式切换时重置缩放；绝不监听 screenHeightDp（否则弹出键盘会瞬间重置用户放大状态）
    LaunchedEffect(config.orientation, fitMode) {
        resetGestures()
    }

    DisposableEffect(Unit) {
        onDispose { resetGestures() }
    }

    val viewportPx = remember(containerSize) {
        containerSize.width.toFloat() to containerSize.height.toFloat()
    }
    val currentViewportPx by rememberUpdatedState(viewportPx)
    val controlMode = state?.screenControlMode == true && fullscreen
    val trackpadMode = state?.screenTrackpadMode ?: false
    val keyboardVisible = state?.screenKeyboardVisible == true && fullscreen
    val keyboardExtraBottomPx = if (keyboardVisible) {
        with(density) { (if (isLandscape) 172.dp else 204.dp).toPx() }
    } else {
        0f
    }
    val currentKeyboardExtraBottomPx by rememberUpdatedState(keyboardExtraBottomPx)
    val currentPanCanvasMode by rememberUpdatedState(panCanvasMode)

    // 视频真实分辨率：优先取解码器 SPS/输出格式实测值，首帧尚未到达前先回落当前显示器的申报分辨率，
    // 绝不拿 20:9 手机视口硬拉伸 16:9 电脑桌面。
    val activeMonitor = remember(real.screenMonitors, real.screenState?.monitor, state?.screenPickMonitor) {
        val id = real.screenState?.monitor ?: state?.screenPickMonitor ?: 0
        real.screenMonitors.firstOrNull { it.id == id } ?: real.screenMonitors.firstOrNull()
    }
    val effectiveVideoDims = remember(videoDims, activeMonitor) {
        if (videoDims.first > 0 && videoDims.second > 0) {
            videoDims
        } else if (activeMonitor != null && activeMonitor.width > 0 && activeMonitor.height > 0) {
            activeMonitor.width to activeMonitor.height
        } else {
            0 to 0
        }
    }

    val surfaceSize = remember(containerSize, effectiveVideoDims, fullscreen, fitMode) {
        if (fullscreen && !fitMode) {
            coverVideoSize(
                viewportW = containerSize.width.toFloat(),
                viewportH = containerSize.height.toFloat(),
                videoW = effectiveVideoDims.first,
                videoH = effectiveVideoDims.second,
            )
        } else {
            fitVideoSize(
                viewportW = containerSize.width.toFloat(),
                viewportH = containerSize.height.toFloat(),
                videoW = effectiveVideoDims.first,
                videoH = effectiveVideoDims.second,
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

    // 进入触控板控制模式时立即同步一次远端指针位置，消除虚拟光标与 Windows 真光标初始错位
    LaunchedEffect(controlMode, trackpadMode, real.screenState?.active) {
        if (controlMode && trackpadMode && real.screenState?.active == true) {
            sendInput(
                ScreenInputParams(
                    type = "move",
                    x = cursorNorm.x.toDouble(),
                    y = cursorNorm.y.toDouble(),
                ),
            )
        }
    }

    // 退出操控模式或销毁时，若拖拽锁开着必须自动抬起左键，防止电脑端左键卡死
    DisposableEffect(controlMode) {
        onDispose {
            if (dragLocked) {
                dragLocked = false
                sendInput(
                    ScreenInputParams(
                        type = "up",
                        x = cursorNorm.x.toDouble(),
                        y = cursorNorm.y.toDouble(),
                        button = "left",
                    ),
                )
            }
            longDragActive = false
            rightClickNextTap = false
            panCanvasMode = false
        }
    }

    fun clampCurrentOffset(targetScale: Float, targetOffset: Offset): Offset {
        val (vw, vh) = currentViewportPx
        val surf = currentSurfaceSize
        return clampPanWithKeyboard(
            offset = targetOffset,
            surfaceW = surf.width,
            surfaceH = surf.height,
            scale = targetScale,
            viewportW = vw,
            viewportH = vh,
            extraBottomPx = currentKeyboardExtraBottomPx,
        )
    }

    // 虚拟键盘展开时自动上推被遮挡光标；收起时把画布平滑钳回正常边界
    LaunchedEffect(keyboardVisible, keyboardExtraBottomPx) {
        if (keyboardVisible && controlMode) {
            val (vw, vh) = currentViewportPx
            val surf = currentSurfaceSize
            val shifted = autoPanForCursor(
                cursorNorm = cursorNorm,
                viewportW = vw,
                viewportH = vh,
                scale = scale,
                offset = Offset(offsetX, offsetY),
                surfaceW = surf.width,
                surfaceH = surf.height,
                extraBottomPx = keyboardExtraBottomPx,
            )
            offsetX = shifted.x
            offsetY = shifted.y
        } else {
            val clamped = clampCurrentOffset(scale, Offset(offsetX, offsetY))
            offsetX = clamped.x
            offsetY = clamped.y
        }
    }

    val minZoom = remember(viewportPx, effectiveVideoDims, fullscreen, fitMode) {
        if (fullscreen && !fitMode) {
            fitBaseScale(viewportPx.first, viewportPx.second, effectiveVideoDims.first, effectiveVideoDims.second)
        } else {
            1f
        }
    }
    val currentMinZoom by rememberUpdatedState(minZoom)

    fun zoomAroundViewportPoint(targetScale: Float, viewportPoint: Offset) {
        val (vw, vh) = currentViewportPx
        if (vw <= 0f || vh <= 0f) {
            scale = targetScale
            return
        }
        val clampedScale = targetScale.coerceIn(currentMinZoom, 5f)
        val zoomFactor = if (scale > 0f) clampedScale / scale else 1f
        val focal = viewportFocal(viewportPoint, vw, vh)
        val (newScale, zoomedOffset) = applyPinchZoom(
            scale = scale,
            zoom = zoomFactor,
            offset = Offset(offsetX, offsetY),
            centroid = focal,
            minScale = currentMinZoom,
        )
        val clamped = clampCurrentOffset(newScale, zoomedOffset)
        scale = newScale
        offsetX = clamped.x
        offsetY = clamped.y
    }

    fun cursorViewportPos(): Offset {
        val (vw, vh) = currentViewportPx
        val surf = currentSurfaceSize
        return normalizedToViewport(
            cursorNorm.x, cursorNorm.y,
            vw, vh, scale, offsetX, offsetY,
            surf.width, surf.height,
        )
    }

    fun toggleSmartZoom(anchorViewport: Offset) {
        if (scale > 1.15f) {
            resetGestures()
        } else {
            zoomAroundViewportPoint(2.0f, anchorViewport)
        }
    }

    fun toggleDragLock() {
        if (dragLocked) {
            dragLocked = false
            if (trackpadMode) {
                sendInput(
                    ScreenInputParams(
                        type = "up",
                        x = cursorNorm.x.toDouble(),
                        y = cursorNorm.y.toDouble(),
                        button = "left",
                    ),
                )
            }
            state?.screenToast = "已退出鼠标拖拽"
        } else {
            dragLocked = true
            if (trackpadMode) {
                sendInput(
                    ScreenInputParams(
                        type = "down",
                        x = cursorNorm.x.toDouble(),
                        y = cursorNorm.y.toDouble(),
                        button = "left",
                    ),
                )
            }
            haptics.performHapticFeedback(HapticFeedbackType.LongPress)
            state?.screenToast = if (trackpadMode) "已锁定左键：单指滑动即可拖拽" else "已开启拖拽：单指滑动可拖窗口/选字"
        }
    }

    Box(
        Modifier
            .fillMaxSize()
            .clipToBounds()
            .background(Lx.colors.TermBg)
            .onSizeChanged { containerSize = Size(it.width, it.height) }
            .pointerInput(controlMode, trackpadMode, fullscreen, fitMode) {
                if (controlMode && fullscreen && trackpadMode) {
                    // ===== 操控 · 触控板模式（虚拟光标，防手指遮挡、精准操作 + 无冲突双指缩放） =====
                    var lastTapAt = 0L
                    awaitEachGesture {
                        val first = awaitFirstDown()
                        first.consume()
                        var sawSecond = false
                        var sawThird = false
                        var twoFingerIntent = TwoFingerIntent.UNDECIDED
                        var initialSpan = 0f
                        var initialCentroid = Offset.Zero
                        var lastScrollPos = Offset.Zero
                        var moved = false
                        var localLongDrag = false
                        val startPos = first.position
                        var prevSinglePos = first.position
                        val downAt = SystemClock.uptimeMillis()
                        val longPressTimeout = viewConfiguration.longPressTimeoutMillis

                        while (true) {
                            val pendingLongPress = !moved && !localLongDrag && !dragLocked && !sawSecond && !currentPanCanvasMode
                            val event = if (pendingLongPress) {
                                val remaining = longPressTimeout - (SystemClock.uptimeMillis() - downAt)
                                if (remaining > 0) withTimeoutOrNull(remaining) { awaitPointerEvent() } else null
                            } else {
                                awaitPointerEvent()
                            }

                            if (event == null) {
                                // 单指长按：按下左键进入拖拽（对齐 ToDesk / 向日葵触控板拖拽手感）
                                localLongDrag = true
                                longDragActive = true
                                val cv = cursorViewportPos()
                                emitRipple(cv.x, cv.y, rightClick = false)
                                sendInput(
                                    ScreenInputParams(
                                        type = "down",
                                        x = cursorNorm.x.toDouble(),
                                        y = cursorNorm.y.toDouble(),
                                        button = "left",
                                    ),
                                )
                                haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                                continue
                            }

                            val pressed = event.changes.count { it.pressed }
                            if (pressed == 0) break

                            if (pressed >= 3) {
                                sawThird = true
                                sawSecond = true
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            if (pressed >= 2) {
                                val centroid = event.calculateCentroid()
                                val span = twoFingerSpanPx(event)
                                if (!sawSecond) {
                                    sawSecond = true
                                    twoFingerIntent = TwoFingerIntent.UNDECIDED
                                    initialSpan = span
                                    initialCentroid = if (centroid.isSpecified) centroid else Offset.Zero
                                    lastScrollPos = initialCentroid
                                }
                                if (!localLongDrag && centroid.isSpecified) {
                                    val zoom = event.calculateZoom()
                                    val pan = event.calculatePan()
                                    val zoomedIn = scale > currentMinZoom + 0.05f
                                    twoFingerIntent = classifyTwoFingerIntent(
                                        initialSpanPx = initialSpan,
                                        currentSpanPx = span,
                                        centroidDelta = centroid - initialCentroid,
                                        zoomedIn = zoomedIn,
                                        current = twoFingerIntent,
                                    )
                                    when (twoFingerIntent) {
                                        TwoFingerIntent.PINCH_PAN -> {
                                            val (vw, vh) = currentViewportPx
                                            val focal = viewportFocal(centroid, vw, vh)
                                            val (newScale, zoomedOffset) = applyPinchZoom(
                                                scale, zoom, Offset(offsetX, offsetY), focal,
                                                minScale = currentMinZoom,
                                            )
                                            val panned = clampCurrentOffset(newScale, applyPinchPan(zoomedOffset, pan))
                                            scale = newScale
                                            offsetX = panned.x
                                            offsetY = panned.y
                                        }
                                        TwoFingerIntent.SCROLL -> {
                                            val dy = centroid.y - lastScrollPos.y
                                            val dx = centroid.x - lastScrollPos.x
                                            if (abs(dy) > 8f || abs(dx) > 8f) {
                                                lastScrollPos = centroid
                                                sendInput(
                                                    ScreenInputParams(
                                                        type = "scroll",
                                                        x = cursorNorm.x.toDouble(),
                                                        y = cursorNorm.y.toDouble(),
                                                        dx = (dx / 48.0),
                                                        dy = (-dy / 36.0),
                                                    ),
                                                )
                                            }
                                        }
                                        TwoFingerIntent.UNDECIDED -> Unit
                                    }
                                }
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            if (sawSecond) {
                                // 双指缩放/平移后松开其中一指：保留单指无缝衔接继续拖动画布，绝不误动鼠标
                                if (twoFingerIntent == TwoFingerIntent.PINCH_PAN) {
                                    val p = event.changes.firstOrNull { it.pressed }
                                    if (p != null) {
                                        val pan = p.positionChange()
                                        if (pan != Offset.Zero) {
                                            val panned = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), pan))
                                            offsetX = panned.x
                                            offsetY = panned.y
                                        }
                                    }
                                }
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            // 单指相对滑动：拖画面模式直接平移视口；否则驱动虚拟光标并启用放大态边缘自动跟随
                            val pos = event.changes.firstOrNull()?.position ?: break
                            val delta = pos - prevSinglePos
                            prevSinglePos = pos
                            if (!moved && (pos - startPos).getDistance() > viewConfiguration.touchSlop * 0.65f) {
                                moved = true
                            }
                            if (moved && delta != Offset.Zero) {
                                if (currentPanCanvasMode) {
                                    val panned = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), delta))
                                    offsetX = panned.x
                                    offsetY = panned.y
                                } else {
                                    val (vw, vh) = currentViewportPx
                                    val surf = currentSurfaceSize
                                    val refW = if (surf.width > 0f) surf.width else vw
                                    val refH = if (surf.height > 0f) surf.height else vh
                                    val next = applyTrackpadDelta(cursorNorm, delta, refW, refH, scale)
                                    cursorNorm = next
                                    // 放大态/键盘展开态：光标移近屏幕边缘时视口自动跟随平移，单手看遍全屏
                                    val followed = autoPanForCursor(
                                        cursorNorm = next,
                                        viewportW = vw,
                                        viewportH = vh,
                                        scale = scale,
                                        offset = Offset(offsetX, offsetY),
                                        surfaceW = surf.width,
                                        surfaceH = surf.height,
                                        extraBottomPx = currentKeyboardExtraBottomPx,
                                    )
                                    if (followed.x != offsetX || followed.y != offsetY) {
                                        offsetX = followed.x
                                        offsetY = followed.y
                                    }
                                    sendInput(
                                        ScreenInputParams(
                                            type = "move",
                                            x = next.x.toDouble(),
                                            y = next.y.toDouble(),
                                        ),
                                    )
                                }
                                event.changes.forEach { it.consume() }
                            }
                        }

                        // 抬起收尾
                        if (localLongDrag) {
                            longDragActive = false
                            sendInput(
                                ScreenInputParams(
                                    type = "up",
                                    x = cursorNorm.x.toDouble(),
                                    y = cursorNorm.y.toDouble(),
                                    button = "left",
                                ),
                            )
                        } else if (sawThird && twoFingerIntent == TwoFingerIntent.UNDECIDED) {
                            toggleSmartZoom(cursorViewportPos())
                        } else if (sawSecond && twoFingerIntent == TwoFingerIntent.UNDECIDED) {
                            // 双指轻点 = 右键单击（对齐笔记本触控板直觉）
                            val cv = cursorViewportPos()
                            emitRipple(cv.x, cv.y, rightClick = true)
                            sendInput(
                                ScreenInputParams(
                                    type = "click",
                                    x = cursorNorm.x.toDouble(),
                                    y = cursorNorm.y.toDouble(),
                                    button = "right",
                                ),
                            )
                        } else if (!sawSecond && !moved && !currentPanCanvasMode) {
                            val cv = cursorViewportPos()
                            if (dragLocked) {
                                toggleDragLock()
                            } else if (rightClickNextTap) {
                                rightClickNextTap = false
                                emitRipple(cv.x, cv.y, rightClick = true)
                                sendInput(
                                    ScreenInputParams(
                                        type = "click",
                                        x = cursorNorm.x.toDouble(),
                                        y = cursorNorm.y.toDouble(),
                                        button = "right",
                                    ),
                                )
                            } else {
                                val now = SystemClock.uptimeMillis()
                                val isDouble = (now - lastTapAt) < 260L
                                emitRipple(cv.x, cv.y, rightClick = false)
                                if (isDouble) {
                                    lastTapAt = 0L
                                    sendInput(
                                        ScreenInputParams(
                                            type = "dblclick",
                                            x = cursorNorm.x.toDouble(),
                                            y = cursorNorm.y.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                } else {
                                    lastTapAt = now
                                    sendInput(
                                        ScreenInputParams(
                                            type = "click",
                                            x = cursorNorm.x.toDouble(),
                                            y = cursorNorm.y.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                }
                            }
                        }
                    }
                } else if (controlMode && fullscreen) {
                    // ===== 操控 · 直接触控模式（点哪按哪 + 90ms 双指宽限窗 + 无冲突缩放平移） =====
                    var lastTapAt = 0L
                    var lastTapPos = Offset.Zero
                    awaitEachGesture {
                        val first = awaitFirstDown()
                        first.consume()
                        var sentDown = false
                        var rightDownSent = false
                        var sawSecond = false
                        var sawThird = false
                        var twoFingerIntent = TwoFingerIntent.UNDECIDED
                        var initialSpan = 0f
                        var initialCentroid = Offset.Zero
                        var lastScrollPos = Offset.Zero
                        val startX = first.position.x
                        val startY = first.position.y
                        val downAt = SystemClock.uptimeMillis()
                        val longPressTimeout = viewConfiguration.longPressTimeoutMillis
                        var lastX = startX
                        var lastY = startY
                        var prevPanPos = first.position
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
                            val pendingLongPress = !moved && !sentDown && !rightDownSent && !sawSecond && !currentPanCanvasMode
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
                                    cursorNorm = Offset(n.first, n.second)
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

                            if (pressed >= 3) {
                                sawThird = true
                                sawSecond = true
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            if (pressed >= 2) {
                                // 若刚落第二指前曾误发左键按下（极少数超快拖拽），立即取消左键避免卡死缩放
                                if (sentDown) {
                                    val n = normOf(lastX, lastY) ?: lastNorm
                                    sendInput(
                                        ScreenInputParams(
                                            type = "up",
                                            x = n?.first?.toDouble(),
                                            y = n?.second?.toDouble(),
                                            button = "left",
                                        ),
                                    )
                                    sentDown = false
                                }
                                val centroid = event.calculateCentroid()
                                val span = twoFingerSpanPx(event)
                                if (!sawSecond) {
                                    sawSecond = true
                                    twoFingerIntent = TwoFingerIntent.UNDECIDED
                                    initialSpan = span
                                    initialCentroid = if (centroid.isSpecified) centroid else Offset.Zero
                                    lastScrollPos = initialCentroid
                                }
                                if (!rightDownSent && centroid.isSpecified) {
                                    val zoom = event.calculateZoom()
                                    val pan = event.calculatePan()
                                    val zoomedIn = scale > currentMinZoom + 0.05f
                                    twoFingerIntent = classifyTwoFingerIntent(
                                        initialSpanPx = initialSpan,
                                        currentSpanPx = span,
                                        centroidDelta = centroid - initialCentroid,
                                        zoomedIn = zoomedIn,
                                        current = twoFingerIntent,
                                    )
                                    when (twoFingerIntent) {
                                        TwoFingerIntent.PINCH_PAN -> {
                                            val (vw, vh) = currentViewportPx
                                            val focal = viewportFocal(centroid, vw, vh)
                                            val (newScale, zoomedOffset) = applyPinchZoom(
                                                scale, zoom, Offset(offsetX, offsetY), focal,
                                                minScale = currentMinZoom,
                                            )
                                            val panned = clampCurrentOffset(newScale, applyPinchPan(zoomedOffset, pan))
                                            scale = newScale
                                            offsetX = panned.x
                                            offsetY = panned.y
                                        }
                                        TwoFingerIntent.SCROLL -> {
                                            val dy = centroid.y - lastScrollPos.y
                                            val dx = centroid.x - lastScrollPos.x
                                            if (abs(dy) > 8f || abs(dx) > 8f) {
                                                lastScrollPos = centroid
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
                                        TwoFingerIntent.UNDECIDED -> Unit
                                    }
                                    event.changes.forEach { it.consume() }
                                }
                                continue
                            }

                            if (sawSecond) {
                                // 双指放大后松开其中一指：剩余单指无缝衔接继续平移手机看到的画面，不误触鼠标
                                if (twoFingerIntent == TwoFingerIntent.PINCH_PAN) {
                                    val p = event.changes.firstOrNull { it.pressed }
                                    if (p != null) {
                                        val pan = p.positionChange()
                                        if (pan != Offset.Zero) {
                                            val panned = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), pan))
                                            offsetX = panned.x
                                            offsetY = panned.y
                                        }
                                    }
                                }
                                event.changes.forEach { it.consume() }
                                continue
                            }

                            val dist = (pos - Offset(startX, startY)).getDistance()
                            val zoomedForPan = scale > currentMinZoom + 0.05f || !fitMode || currentKeyboardExtraBottomPx > 1f
                            // 直接触控模式（对齐 ToDesk / 向日葵）：画面放大后单指直接平移手机看到的画面，绝不把鼠标拖上去；
                            // 需要按住左键拖拽窗口/选字时点底部「拖拽」锁即可。
                            val shouldPanCanvas = (currentPanCanvasMode || zoomedForPan) && !dragLocked && !rightDownSent
                            if (shouldPanCanvas) {
                                val delta = pos - prevPanPos
                                prevPanPos = pos
                                if (!moved && dist > viewConfiguration.touchSlop * 0.65f) {
                                    moved = true
                                }
                                if (moved && delta != Offset.Zero) {
                                    val panned = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), delta))
                                    offsetX = panned.x
                                    offsetY = panned.y
                                    event.changes.forEach { it.consume() }
                                }
                                continue
                            }
                            prevPanPos = pos
                            val elapsed = SystemClock.uptimeMillis() - downAt
                            val allowCommitDrag = rightDownSent || moved || dragLocked ||
                                (dist > viewConfiguration.touchSlop * 1.4f && elapsed >= TOUCH_DRAG_GRACE_MS) ||
                                dist > viewConfiguration.touchSlop * 2.6f
                            if (allowCommitDrag) {
                                moved = true
                                val n = normOf(pos.x, pos.y) ?: continue
                                lastNorm = n
                                cursorNorm = Offset(n.first, n.second)
                                if (!rightDownSent && !sentDown) {
                                    sentDown = true
                                    val startN = normOf(startX, startY) ?: n
                                    sendInput(
                                        ScreenInputParams(
                                            type = "down",
                                            x = startN.first.toDouble(),
                                            y = startN.second.toDouble(),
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
                        } else if (sawThird && twoFingerIntent == TwoFingerIntent.UNDECIDED) {
                            toggleSmartZoom(Offset(startX, startY))
                        } else if (sawSecond && twoFingerIntent == TwoFingerIntent.UNDECIDED) {
                            normOf(startX, startY)?.let { (nx, ny) ->
                                cursorNorm = Offset(nx, ny)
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
                        } else if (!sawSecond && !moved && !currentPanCanvasMode) {
                            normOf(startX, startY)?.let { (nx, ny) ->
                                cursorNorm = Offset(nx, ny)
                                if (rightClickNextTap) {
                                    rightClickNextTap = false
                                    emitRipple(startX, startY, rightClick = true)
                                    sendInput(
                                        ScreenInputParams(
                                            type = "click",
                                            x = nx.toDouble(),
                                            y = ny.toDouble(),
                                            button = "right",
                                        ),
                                    )
                                } else {
                                    val now = SystemClock.uptimeMillis()
                                    val isDouble = (now - lastTapAt) < 260L &&
                                        (Offset(startX, startY) - lastTapPos).getDistance() < viewConfiguration.touchSlop * 2.5f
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
                    }
                } else {
                    // ===== 观看 / 卡内模式手势 =====
                    awaitEachGesture {
                        val down = awaitFirstDown()
                        down.consume()
                        var isTransform = false
                        var upSeen = false
                        var prevPos = down.position
                        while (true) {
                            val event = awaitPointerEvent()
                            val pressed = event.changes.count { it.pressed }
                            if (pressed == 0) {
                                upSeen = true
                                break
                            }
                            val first = event.changes.firstOrNull() ?: break
                            if (event.changes.size > 1 || pressed > 1) {
                                isTransform = true
                                break
                            }
                            // 必须按相对落点的累计位移判断 touchSlop（不能用单帧 positionChange，否则 120Hz 正常滑动永远判不进拖动）
                            if ((first.position - down.position).getDistance() > viewConfiguration.touchSlop) {
                                isTransform = true
                                val initialPan = first.position - prevPos
                                prevPos = first.position
                                val minS = currentMinZoom
                                if (fullscreen && (scale > minS + 1e-4f || !fitMode || currentKeyboardExtraBottomPx > 1f)) {
                                    val clamped = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), initialPan))
                                    offsetX = clamped.x
                                    offsetY = clamped.y
                                }
                                event.changes.forEach { it.consume() }
                                break
                            }
                            prevPos = first.position
                        }
                        if (!isTransform || !fullscreen) {
                            var doubleTap = false
                            if (upSeen) {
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
                            }
                            if (doubleTap) {
                                if (fullscreen) {
                                    // 全屏观看态：双击改为 1× ↔ 2× 局部智能缩放（不再意外踢出全屏）
                                    toggleSmartZoom(down.position)
                                } else {
                                    currentOnToggleFullscreen()
                                    resetGestures()
                                }
                            } else if (fullscreen && !isTransform && upSeen) {
                                currentOnSingleTapWatch()
                            } else if (!fullscreen && !isTransform && upSeen) {
                                currentOnToggleFullscreen()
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
                                    val (vw, vh) = currentViewportPx
                                    val focal = viewportFocal(c, vw, vh)
                                    val (newScale, newOffset) = applyPinchZoom(
                                        scale, zoom, Offset(offsetX, offsetY), focal,
                                        minScale = minS,
                                    )
                                    scale = newScale
                                    offsetX = newOffset.x
                                    offsetY = newOffset.y
                                }
                                if (scale > minS + 1e-4f || !fitMode || currentKeyboardExtraBottomPx > 1f) {
                                    val clamped = clampCurrentOffset(scale, applyPinchPan(Offset(offsetX, offsetY), pan))
                                    offsetX = clamped.x
                                    offsetY = clamped.y
                                    event.changes.forEach { it.consume() }
                                }
                            }
                            if (scale <= minS + 0.001f && fitMode && currentKeyboardExtraBottomPx <= 1f) {
                                scale = minS; offsetX = 0f; offsetY = 0f
                            }
                        }
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        AndroidView(
            factory = { ctx ->
                TextureView(ctx).apply {
                    isOpaque = true
                    surfaceTextureListener = object : TextureView.SurfaceTextureListener {
                        override fun onSurfaceTextureAvailable(st: SurfaceTexture, width: Int, height: Int) {
                            val oldSurface = surface
                            val nextSurface = Surface(st)
                            surface = nextSurface
                            // 若已有解码器正在用旧 Surface，先让它解绑/切走再 release 旧 Surface，避免 Surface 抢占异常
                            if (oldSurface != null && oldSurface !== nextSurface) {
                                val existing = decoder
                                if (existing == null || !existing.rebindSurface(nextSurface)) {
                                    releaseOwnedDecoder()
                                }
                                oldSurface.release()
                            }
                        }

                        override fun onSurfaceTextureSizeChanged(st: SurfaceTexture, width: Int, height: Int) {}

                        override fun onSurfaceTextureDestroyed(st: SurfaceTexture): Boolean {
                            releaseOwnedDecoder()
                            surface?.release()
                            surface = null
                            return true
                        }

                        override fun onSurfaceTextureUpdated(st: SurfaceTexture) {}
                    }
                }
            },
            // 使用 TextureView + requiredSize：
            // 1. requiredSize 避免 Cover 模式下父容器静默夹紧导致 16:9 桌面被横向拉伸且坐标偏移；
            // 2. TextureView 与 Compose graphicsLayer/clipToBounds 同处 GPU RenderNode，缩放平移和虚拟光标像素级同步。
            modifier = Modifier
                .requiredSize(with(density) { surfaceSize.width.toDp() }, with(density) { surfaceSize.height.toDp() })
                .graphicsLayer {
                    scaleX = scale
                    scaleY = scale
                    translationX = offsetX
                    translationY = offsetY
                },
        )

        // 触控板模式虚拟鼠标指针（纯绘制且推迟到 Draw 阶段读状态，拖动零重组）
        if (controlMode && trackpadMode && containerSize.width > 0 && surfaceSize.width > 0f) {
            VirtualCursorOverlay(
                posProvider = { cursorViewportPos() },
                draggingProvider = { dragLocked || longDragActive },
                accentColor = Lx.colors.Accent,
            )
        }

        // 控制模式触控视觉涟漪（纯绘制，不拦截指针事件）
        ripple?.let { r ->
            TouchRippleOverlay(ripple = r) {
                if (ripple?.id == r.id) ripple = null
            }
        }

        // 4 态连接/首帧进度指示胶囊（首帧渲染出来前居中轻提示，避免用户对着纯黑画面盲猜）
        val showStatusOverlay = !firstFrameReady &&
            (fullscreen || real.screenState?.active == true || state?.screenWantCast == true || real.screenStartPending)
        if (showStatusOverlay) {
            val statusText = when {
                !isConnected -> "网络波动，正在自动重连…"
                real.screenState?.active != true -> "正在唤起桌面捕获…"
                else -> "已连接，等待首帧画面…"
            }
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(Color(0xCC0D0F16))
                        .border(1.dp, Color.White.copy(alpha = 0.16f), RoundedCornerShape(999.dp))
                        .padding(horizontal = 14.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(9.dp),
                ) {
                    LxSpinner()
                    Text(
                        text = statusText,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold),
                        color = Color.White.copy(alpha = 0.92f),
                    )
                }
                if (fullscreen && !isConnected) {
                    Text(
                        text = "退出全屏",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold),
                        color = Color.White.copy(alpha = 0.85f),
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(Color(0x99161924))
                            .border(1.dp, Color.White.copy(alpha = 0.2f), RoundedCornerShape(999.dp))
                            .clickable(onClick = currentOnToggleFullscreen)
                            .padding(horizontal = 14.dp, vertical = 6.dp),
                    )
                }
            }
        } else if (real.screenState?.active != true && decoder == null) {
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

        // 全屏操控底部快捷控条（单手缩放 + 鼠标快捷动作；键盘展开时自动让位）
        val showControlHud = controlMode && state?.screenKeyboardVisible != true && state?.screenMouseBarVisible != false
        if (showControlHud) {
            Row(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(horizontal = 10.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                // 左下角单手缩放胶囊：[ - ] 1.0× [ + ]（触控板模式放大后额外提供「拖画面」单指漫游开关）
                ZoomHudPill(
                    scaleProvider = { scale },
                    hasPanRangeProvider = { trackpadMode && (scale > currentMinZoom + 0.05f || !fitMode || abs(offsetX) > 6f || abs(offsetY) > 6f) },
                    panCanvasMode = panCanvasMode,
                    onZoomOut = {
                        val anchor = if (trackpadMode) cursorViewportPos() else Offset(viewportPx.first / 2f, viewportPx.second / 2f)
                        zoomAroundViewportPoint(stepZoomScale(scale, currentMinZoom, zoomIn = false), anchor)
                        if (scale <= currentMinZoom + 0.05f && fitMode) panCanvasMode = false
                    },
                    onToggleSmartZoom = {
                        val anchor = if (trackpadMode) cursorViewportPos() else Offset(viewportPx.first / 2f, viewportPx.second / 2f)
                        if (abs(scale - 1f) > 0.05f || abs(offsetX) > 6f || abs(offsetY) > 6f) {
                            resetGestures()
                        } else {
                            zoomAroundViewportPoint(2.0f, anchor)
                        }
                    },
                    onZoomIn = {
                        val anchor = if (trackpadMode) cursorViewportPos() else Offset(viewportPx.first / 2f, viewportPx.second / 2f)
                        zoomAroundViewportPoint(stepZoomScale(scale, currentMinZoom, zoomIn = true), anchor)
                    },
                    onTogglePanCanvas = {
                        panCanvasMode = !panCanvasMode
                        state?.screenToast = if (panCanvasMode) {
                            "已开启拖画面：单指直接滑动画布"
                        } else {
                            "已切回触控板指针"
                        }
                    },
                )

                // 右侧/居中紧凑鼠标快捷条：触控/指针模式切换 / 左键 / 右键 / 拖拽 / 滚轮 / 键盘
                Row(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(Color(0xCC0D0F16))
                        .border(1.dp, Color.White.copy(alpha = 0.16f), RoundedCornerShape(999.dp))
                        .padding(horizontal = 5.dp, vertical = 3.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    HudMiniChip(if (trackpadMode) "指针" else "触控", active = trackpadMode) {
                        val next = !trackpadMode
                        panCanvasMode = false
                        state?.setScreenTrackpad(next)
                        state?.screenToast = if (next) {
                            "已切为指针模式：单指滑光标 · 双指缩放/拖画面"
                        } else {
                            "已切为触控模式：放大后单指拖画面 · 点哪按哪"
                        }
                    }
                    if (trackpadMode) {
                        HudMiniChip("左键", active = false) {
                            val cv = cursorViewportPos()
                            emitRipple(cv.x, cv.y, rightClick = false)
                            sendInput(
                                ScreenInputParams(
                                    type = "click",
                                    x = cursorNorm.x.toDouble(),
                                    y = cursorNorm.y.toDouble(),
                                    button = "left",
                                ),
                            )
                        }
                    }
                    HudMiniChip("右键", active = rightClickNextTap) {
                        if (trackpadMode) {
                            val cv = cursorViewportPos()
                            emitRipple(cv.x, cv.y, rightClick = true)
                            sendInput(
                                ScreenInputParams(
                                    type = "click",
                                    x = cursorNorm.x.toDouble(),
                                    y = cursorNorm.y.toDouble(),
                                    button = "right",
                                ),
                            )
                        } else {
                            rightClickNextTap = !rightClickNextTap
                            state?.screenToast = if (rightClickNextTap) "下一次点击将触发右键" else "已取消右键"
                        }
                    }
                    HudMiniChip(if (dragLocked) "松开" else "拖拽", active = dragLocked) {
                        toggleDragLock()
                    }
                    HudMiniChip("↑", active = false) {
                        sendInput(
                            ScreenInputParams(
                                type = "scroll",
                                x = cursorNorm.x.toDouble(),
                                y = cursorNorm.y.toDouble(),
                                dx = 0.0,
                                dy = 3.0,
                            ),
                        )
                    }
                    HudMiniChip("↓", active = false) {
                        sendInput(
                            ScreenInputParams(
                                type = "scroll",
                                x = cursorNorm.x.toDouble(),
                                y = cursorNorm.y.toDouble(),
                                dx = 0.0,
                                dy = -3.0,
                            ),
                        )
                    }
                    HudMiniChip("⌨", active = false) {
                        state?.screenKeyboardVisible = true
                    }
                }
            }
        } else {
            // 观看模式或控条隐藏时：缩放后仍保留简洁「1.6× · 重置」胶囊（隔离读 state 避免外层重组）
            if (fullscreen) {
                WatchZoomResetBadge(
                    scaleProvider = { scale },
                    offsetProvider = { Offset(offsetX, offsetY) },
                    onReset = { resetGestures() },
                    modifier = Modifier
                        .align(Alignment.BottomStart)
                        .navigationBarsPadding()
                        .padding(start = Lx.space.s6, bottom = Lx.space.s6),
                )
            }
        }
    }

    val mainHandler = remember { Handler(Looper.getMainLooper()) }
    LaunchedEffect(surface, isConnected, real.screenState?.active) {
        val s = surface
        if (s != null && s.isValid && isConnected) {
            val existing = decoder
            if (existing != null) {
                if (real.screenDecoder !== existing) {
                    real.screenDecoder = existing
                }
                if (existing.rebindSurface(s)) return@LaunchedEffect
                releaseOwnedDecoder()
            }
            lateinit var d: ScreenDecoder
            firstFrameReady = false
            d = ScreenDecoder(
                onError = { msg, fatal -> real.onDecoderError(d, msg, fatal) },
                onVideoSizeChanged = { w, h ->
                    mainHandler.post { videoDims = w to h }
                },
                onFirstFrame = {
                    mainHandler.post {
                        if (decoder === d) firstFrameReady = true
                    }
                },
            )
            // 先挂到 real.screenDecoder 再 start，确保任何回调都能通过实例身份校验
            decoder = d
            real.screenDecoder = d
            d.start(s)
        } else if (s == null || !s.isValid) {
            releaseOwnedDecoder()
        }
    }

    DisposableEffect(Unit) {
        onDispose {
            releaseOwnedDecoder()
            surface?.release()
            surface = null
        }
    }
}

@Composable
private fun ZoomHudPill(
    scaleProvider: () -> Float,
    hasPanRangeProvider: () -> Boolean,
    panCanvasMode: Boolean,
    onZoomOut: () -> Unit,
    onToggleSmartZoom: () -> Unit,
    onZoomIn: () -> Unit,
    onTogglePanCanvas: () -> Unit,
) {
    val curScale = scaleProvider()
    val showPanToggle = panCanvasMode || hasPanRangeProvider()
    Row(
        Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(Color(0xCC0D0F16))
            .border(1.dp, Color.White.copy(alpha = 0.16f), RoundedCornerShape(999.dp))
            .padding(horizontal = 4.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        HudMiniChip("−", active = false, onClick = onZoomOut)
        HudMiniChip(
            label = String.format("%.1f×", curScale),
            active = abs(curScale - 1f) > 0.05f,
            onClick = onToggleSmartZoom,
        )
        HudMiniChip("+", active = false, onClick = onZoomIn)
        if (showPanToggle) {
            HudMiniChip(
                label = if (panCanvasMode) "拖动中" else "拖画面",
                active = panCanvasMode,
                onClick = onTogglePanCanvas,
            )
        }
    }
}

@Composable
private fun WatchZoomResetBadge(
    scaleProvider: () -> Float,
    offsetProvider: () -> Offset,
    onReset: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val curScale = scaleProvider()
    val curOffset = offsetProvider()
    val isZoomedOrPanned = abs(curScale - 1f) > 0.05f || abs(curOffset.x) > 6f || abs(curOffset.y) > 6f
    if (isZoomedOrPanned) {
        Text(
            text = String.format("%.1f× · 重置", curScale),
            style = Lx.type.Pill,
            color = Color.White,
            modifier = modifier
                .clip(RoundedCornerShape(999.dp))
                .background(Color.Black.copy(alpha = 0.62f))
                .border(1.dp, Color.White.copy(alpha = 0.18f), RoundedCornerShape(999.dp))
                .clickable(onClick = onReset)
                .padding(horizontal = 10.dp, vertical = 5.dp),
        )
    }
}

@Composable
private fun HudMiniChip(
    label: String,
    active: Boolean,
    onClick: () -> Unit,
) {
    Text(
        text = label,
        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold),
        color = if (active) Lx.colors.AccentInk else Color.White,
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(if (active) Lx.colors.Accent else Color.Transparent)
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 5.dp),
    )
}

@Composable
private fun VirtualCursorOverlay(
    posProvider: () -> Offset,
    draggingProvider: () -> Boolean,
    accentColor: Color,
) {
    Canvas(Modifier.fillMaxSize()) {
        val pos = posProvider()
        val dragging = draggingProvider()
        if (dragging) {
            drawCircle(
                color = accentColor.copy(alpha = 0.24f),
                radius = 16.dp.toPx(),
                center = pos,
            )
            drawCircle(
                color = accentColor,
                radius = 16.dp.toPx(),
                center = pos,
                style = Stroke(width = 1.8.dp.toPx()),
            )
        }
        val s = 18.dp.toPx()
        val path = Path().apply {
            moveTo(pos.x, pos.y)
            lineTo(pos.x, pos.y + s)
            lineTo(pos.x + s * 0.28f, pos.y + s * 0.74f)
            lineTo(pos.x + s * 0.48f, pos.y + s * 1.06f)
            lineTo(pos.x + s * 0.64f, pos.y + s * 0.96f)
            lineTo(pos.x + s * 0.44f, pos.y + s * 0.66f)
            lineTo(pos.x + s * 0.76f, pos.y + s * 0.66f)
            close()
        }
        drawPath(
            path = path,
            color = Color.Black.copy(alpha = 0.85f),
            style = Stroke(width = 3.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round),
        )
        drawPath(
            path = path,
            color = if (dragging) accentColor else Color.White,
            style = Fill,
        )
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
