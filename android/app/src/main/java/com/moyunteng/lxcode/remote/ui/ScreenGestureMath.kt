// ScreenGestureMath —— 投屏 pinch 手势的纯函数计算（无 Compose 依赖）。
//
// 为什么单拎出来：手势状态机的正确性核心是「scale 增量累积 + 围绕质心平移补偿 +
// 边界夹取后不再补偿」这三条算术，纯 JVM 单测可以直接覆盖；放 Composable 文件里
// （带 androidx 依赖）无法进 testDebugUnitTest。
//
// 语义（对齐官方 detectTransformGestures 的矩阵算术）：
//  - zoom 是**相对增量**（本次事件的两指间距比），必须乘进当前 scale；
//  - 浮点噪声容忍：|zoom - 1| < 1e-4 视为无缩放（calculateZoom 是两指连线长度
//    相除，抖动帧会给出 0.999xx/1.0002x，真机实测直接消费会往质心塌缩）；
//  - 夹取（1f..5f）后 effective = newScale/oldScale；effective == 1f 时（已被
//    边界钳住）**不做 offset 补偿**——补偿公式在 effective=1 时仍会把 offset
//    拽向质心，造成「放大到顶后画面被吸走」的假象。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.ui.geometry.Offset

/** 噪声容忍阈值：zoom 偏离 1 小于它不算缩放（两指落下瞬间的采样抖动）。 */
const val ZOOM_NOISE_EPSILON = 1e-4f

/** 应用一次缩放增量，返回 (新 scale, 新 offset)。
 *  @param scale   当前缩放（1f..5f）
 *  @param zoom    本次事件的缩放增量（calculateZoom()，1f = 无缩放）
 *  @param offset  当前平移
 *  @param centroid 本事件质心（calculateCentroid()；未指定时调用方不进本函数）
 */
/**
 * 手势边界钳制（边界语义由调用方注入）——观看态 SurfaceView bounds = cover 尺寸
 * （1× 即铺满视口，默认放大态）。缩放下限默认 [coverBaseScale]（不许低于铺满）；
 * 全屏观看态传 [fitBaseScale]（= fit/cover 比，通常 <1）放宽到「可缩回完整画面
 * （fit 等效，露黑边）」，平移边界按 [coverOverflowAt] 按当前 scale 给真实溢出
 * （scale <1 时钳制逻辑按 fit 边界算，scale ≥1 行为与 cover 语义一致）。
 *
 *  @param scale   当前缩放（minScale..5f）
 *  @param zoom    本次事件的缩放增量（calculateZoom()，1f = 无缩放）
 *  @param offset  当前平移
 *  @param centroid 本事件质心（calculateCentroid()；未指定时调用方不进本函数）
 *  @param minScale 缩放下限（cover 语义 = coverBaseScale()；全屏观看可缩回 fit
 *                  = fitBaseScale()；测试可注入）
 */
fun applyPinchZoom(
    scale: Float,
    zoom: Float,
    offset: Offset,
    centroid: Offset,
    minScale: Float = coverBaseScale(),
): Pair<Float, Offset> {
    if (kotlin.math.abs(zoom - 1f) < ZOOM_NOISE_EPSILON) return scale to offset
    val newScale = (scale * zoom).coerceIn(minScale, 5f)
    val effective = newScale / scale
    if (effective == 1f) return newScale to offset // 已被边界钳住：不动 offset
    // 围绕质心缩放：保持质心下的内容点不动
    // content = content * effective + centroid * (1 - effective)，
    // content = offset + centroid → offset' = (offset - centroid) * effective + centroid
    val newOffset = Offset(
        (offset.x - centroid.x) * effective + centroid.x,
        (offset.y - centroid.y) * effective + centroid.y,
    )
    return newScale to newOffset
}

/** 应用一次平移（仅放大态消费）：offset += pan。 */
fun applyPinchPan(offset: Offset, pan: Offset): Offset = offset + pan

/**
 * 平移边界钳制（cover 语义）——把 offset 钳进「画面不露出视口边缘」的范围。
 * graphicsLayer 的 translation 以 SurfaceView 自身 bounds 为基准，SurfaceView
 * bounds = cover 尺寸（中心对齐视口），允许的平移半程 = 每轴溢出量的一半：
 * 拖到极限时画面边缘恰好贴住视口边缘，再往外拖就露黑底。
 *
 *  @param offset    当前平移
 *  @param overflowX cover 相对视口的水平溢出半程（[coverOverflow]，px）
 *  @param overflowY cover 相对视口的垂直溢出半程（[coverOverflow]，px）
 *  @return 钳制后的平移；溢出半程为 0 的轴（画面该轴恰贴满或不足）钳在 0
 */
fun clampPanToCover(offset: Offset, overflowX: Float, overflowY: Float): Offset {
    val maxX = (overflowX * 2f).coerceAtLeast(0f) / 2f
    val maxY = (overflowY * 2f).coerceAtLeast(0f) / 2f
    return Offset(offset.x.coerceIn(-maxX, maxX), offset.y.coerceIn(-maxY, maxY))
}

/**
 * 视口内按视频真实比例取最大不失真（fit-center）尺寸——0.3.30「分辨率跟手机
 * 的适配要做好，不要看着高矮胖瘦」：SurfaceView 拉伸填满自身 bounds，不变形
 * 的唯一办法是把 bounds 本身算成目标比例。黑边 = letterbox（黑底容器自然透出）。
 *
 *  @param viewportW/H 视口尺寸（px，>0）
 *  @param videoW/H    视频真实尺寸（DecoderStats 的 SPS 解析结果；<=0 = 未知）
 *  @return 视口内最大等比尺寸；视频未知时返回**整个视口**（先铺满，帧到位后
 *          stats 变化自动重排为 letterbox——比编一个默认 16:9 少一次跳变）
 */
fun fitVideoSize(viewportW: Float, viewportH: Float, videoW: Int, videoH: Int): androidx.compose.ui.geometry.Size {
    if (viewportW <= 0f || viewportH <= 0f) return androidx.compose.ui.geometry.Size.Zero
    if (videoW <= 0 || videoH <= 0) return androidx.compose.ui.geometry.Size(viewportW, viewportH)
    val videoAspect = videoW.toFloat() / videoH.toFloat()
    val viewportAspect = viewportW / viewportH
    // 视频更「宽」→ 宽度贴满、高度按比例；否则高度贴满、宽度按比例
    return if (videoAspect > viewportAspect) {
        androidx.compose.ui.geometry.Size(viewportW, viewportW / videoAspect)
    } else {
        androidx.compose.ui.geometry.Size(viewportH * videoAspect, viewportH)
    }
}

/** coverVideoSize 返回的尺寸至少为多大时才算「铺满」（相对视口的最小覆盖比例）。 */
const val COVER_MIN_OVERSCAN = 1f

/**
 * 视口内按视频真实比例取**最小铺满（cover-center）**尺寸——观看态「整个页面全是
 * 投屏画面、四周零边框」（2026-12 用户拍板）：scale = max(视口宽/视频宽, 视口高/视频高)，
 * 结果一条边贴满视口、另一条边**超出**视口（多出部分被 clipToBounds 裁掉）。
 * 与 [fitVideoSize]（fit-center，视口内最大等比、必然 letterbox）互补：
 *  - 视频未知（<=0）时同 fit 的回落 = 整个视口（先铺满，帧到位后自动重排）；
 *  - 视频比例恰好等于视口比例时 cover == fit == 视口本身，无裁切。
 *
 *  @param viewportW/H 视口尺寸（px，>0）
 *  @param videoW/H    视频真实尺寸（DecoderStats 的 SPS 解析结果；<=0 = 未知）
 *  @return 最小铺满尺寸；宽或高至少一边 == 视口，另一边 >= 视口对应边
 */
fun coverVideoSize(viewportW: Float, viewportH: Float, videoW: Int, videoH: Int): androidx.compose.ui.geometry.Size {
    if (viewportW <= 0f || viewportH <= 0f) return androidx.compose.ui.geometry.Size.Zero
    if (videoW <= 0 || videoH <= 0) return androidx.compose.ui.geometry.Size(viewportW, viewportH)
    val videoAspect = videoW.toFloat() / videoH.toFloat()
    val viewportAspect = viewportW / viewportH
    // 视频更「宽」→ 高度贴满、宽度按比例（超出视口宽，左右被裁）；
    // 否则宽度贴满、高度按比例（超出视口高，上下被裁）
    return if (videoAspect > viewportAspect) {
        androidx.compose.ui.geometry.Size(viewportH * videoAspect, viewportH)
    } else {
        androidx.compose.ui.geometry.Size(viewportW, viewportW / videoAspect)
    }
}

/**
 * cover 尺寸相对视口的溢出量（px，每轴 ≥0）——平移钳制边界按它算：放大态下
 * 画面可拖动的极限 = 把被裁的部分拖回来，即 offset 钳在 ±(coverSize - viewport)/2
 * （graphicsLayer 缩放以 SurfaceView 中心为变换原点时）。
 *
 *  @return (overflowX, overflowY)；视频未知或视口退化时两轴均为 0（不可平移）
 */
fun coverOverflow(viewportW: Float, viewportH: Float, videoW: Int, videoH: Int): Pair<Float, Float> {
    val cover = coverVideoSize(viewportW, viewportH, videoW, videoH)
    if (cover.isEmpty()) return 0f to 0f
    return ((cover.width - viewportW).coerceAtLeast(0f) / 2f) to
        ((cover.height - viewportH).coerceAtLeast(0f) / 2f)
}

/**
 * 视频铺满视口所需的最小缩放（cover 基准）——graphicsLayer 的 scale 是相对
 * SurfaceView 自身 bounds 的倍率，而 SurfaceView bounds 由 [coverVideoSize] 布下
 * （本身就已铺满），所以 cover 基准 scale 恒为 1：SurfaceView bounds = cover 尺寸时
 * 1× 即铺满，任何 <1 的缩放都会重新露出黑边/白底。观看态手势的 min scale 钉死 1f，
 * 本函数把这条不变量显式化（纯函数单测钉住「cover 布局下 1× 就是铺满」）。
 */
fun coverBaseScale(): Float = 1f

/**
 * 全屏观看态的缩放下限 = fit 尺寸 / cover 尺寸（各轴取更小的那个比值）。
 *
 * 口径：graphicsLayer 的 scale 相对 SurfaceView 自身 bounds（= cover 尺寸），
 * 所以「画面等效 fit（完整画面、四周黑边）」对应 scale = fit/cover <1——
 * 两个尺寸同比例缩放，任取一轴比值皆等价，取 min 只是数值稳定。
 * 视频未知或视口退化（cover 退化为视口本身）时返回 1（与 cover 基准重合：
 * 此时 1× 已是完整画面，无需放宽）。
 *
 * 与 [coverBaseScale] 的关系：cover 布局下 SurfaceView bounds 本身已铺满视口，
 * 故 cover 基准恒 1；本函数给出的是「再往下缩到画面不变形且完整可见」的极限——
 * 再低只会让黑边变大、画面变小，没有意义。
 *
 *  @param viewportW/H 视口尺寸（px，>0）
 *  @param videoW/H    视频真实尺寸（DecoderStats 的 SPS 解析结果；<=0 = 未知）
 */
fun fitBaseScale(viewportW: Float, viewportH: Float, videoW: Int, videoH: Int): Float {
    if (viewportW <= 0f || viewportH <= 0f) return coverBaseScale()
    val cover = coverVideoSize(viewportW, viewportH, videoW, videoH)
    if (cover.isEmpty() || cover.width <= 0f || cover.height <= 0f) return coverBaseScale()
    val fit = fitVideoSize(viewportW, viewportH, videoW, videoH)
    return minOf(fit.width / cover.width, fit.height / cover.height)
}

/**
 * 当前 scale 下画面相对视口的真实溢出半程（px，每轴 ≥0）——平移钳制边界按它算。
 *
 * 口径：画面实际尺寸 = SurfaceView bounds（cover 尺寸）× scale（graphicsLayer
 * 变换原点 = SurfaceView 中心，与视口中心重合），所以每轴溢出半程 =
 * (cover轴 × scale − viewport轴)/2：
 *  - scale ≥1（cover 放大态）：与 [coverOverflow] 一致（cover 轴本来就 ≥ 视口轴，
 *    再乘 ≥1 的 scale 只会更大）；
 *  - scale <1（缩回 fit 附近的黑边态）：画面某轴可能小于视口——该轴钳 0（居中，
 *    不许把画面拖离中心露单侧黑边——fit 等效下该轴本就无内容可拖）；另一轴若
 *    画面仍大于视口（scale 略高于 fitBase 的过渡区），仍给出真实值允许拖动。
 *
 *  @return (overflowX, overflowY)；视频未知或视口退化时两轴均为 0（不可平移）
 */
fun coverOverflowAt(
    scale: Float,
    viewportW: Float,
    viewportH: Float,
    videoW: Int,
    videoH: Int,
): Pair<Float, Float> {
    val cover = coverVideoSize(viewportW, viewportH, videoW, videoH)
    if (cover.isEmpty()) return 0f to 0f
    return ((cover.width * scale - viewportW).coerceAtLeast(0f) / 2f) to
        ((cover.height * scale - viewportH).coerceAtLeast(0f) / 2f)
}

// ===== 投屏控制（2026-12 第二阶段）：触点 → 视频像素 → 0-1 归一化 =====
//
// 触点在**视口坐标系**（Compose px，含 graphicsLayer 的 scale/translation 变换——
// pointerInput 给的是变换后视口坐标），要反变换回 SurfaceView 内容坐标再归一化：
//   视口 → SurfaceView bounds：viewPx = (touchPx - viewport/2 - translation) / scale + coverSize/2
//（graphicsLayer 变换原点 = SurfaceView 中心 = cover 尺寸中心，与视口中心重合）
//   SurfaceView bounds → 视频像素：videoPx = viewPx * (videoSize / coverSize)
//（SurfaceView bounds 就是 cover 尺寸；视频按 bounds 拉伸）
//   视频像素 → 0-1：norm = videoPx / videoSize
// 合并：norm = ((touch - viewport/2 - translation)/scale + cover/2) / cover = 
//        (touch - viewport/2 - translation) / (scale * cover) + 1/2

/**
 * 触点（视口 px）→ 视频画面归一化坐标（0-1）。
 *
 * @param touchX/Y      触点在视口坐标系的 px（event.changes[].position）
 * @param viewportW/H   容器实测 bounds（onSizeChanged，px）
 * @param scale         当前 graphicsLayer 缩放（1f..5f）
 * @param translationX/Y 当前 graphicsLayer 平移（px）
 * @param coverW/H      SurfaceView bounds（coverVideoSize / fitVideoSize 的结果，px）
 * @return (nx, ny)；视口/cover 退化（<=0）返回 null（发不了）
 */
fun touchToNormalized(
    touchX: Float,
    touchY: Float,
    viewportW: Float,
    viewportH: Float,
    scale: Float,
    translationX: Float,
    translationY: Float,
    coverW: Float,
    coverH: Float,
): Pair<Float, Float>? {
    if (viewportW <= 0f || viewportH <= 0f || coverW <= 0f || coverH <= 0f || scale == 0f) return null
    val nx = (touchX - viewportW / 2f - translationX) / (scale * coverW) + 0.5f
    val ny = (touchY - viewportH / 2f - translationY) / (scale * coverH) + 0.5f
    // 触点在画面外（黑边/裁掉区）：钳到 0-1（点黑边 = 点画面最近的边——比丢弃
    // 手势体验好：拖动跨出画面边缘时输入连续）
    return nx.coerceIn(0f, 1f) to ny.coerceIn(0f, 1f)
}

/** 视口坐标系的双指质心转换为相对 graphicsLayer 中心原点的焦点坐标。
 *  graphicsLayer 默认以容器中心为变换原点；直接把左上角坐标系质心喂给 applyPinchZoom
 *  会让缩放向右下角漂移。 */
fun viewportFocal(centroid: Offset, viewportW: Float, viewportH: Float): Offset =
    Offset(centroid.x - viewportW / 2f, centroid.y - viewportH / 2f)

/** 双指手势分类：未决 / 缩放平移 / 滚轮。 */
enum class TwoFingerIntent { UNDECIDED, PINCH_PAN, SCROLL }

/**
 * 控制模式双指手势分类器（纯函数，对齐 ToDesk / 向日葵交互习惯）：
 *  - 捏合/张开幅度超过 18px 或 5.5% 立即判为 PINCH_PAN（同步支持缩放与平移）；
 *  - 即使起手微抖误入 SCROLL，只要后续张开/捏合超过 32px 或 12%，仍允许升级回 PINCH_PAN，
 *    绝不把用户的双手放大手势锁死在滚轮里；
 *  - 画面已处于放大态（zoomedIn=true）时，双指滑动优先平移视口，方便单手/双手浏览角落。
 */
fun classifyTwoFingerIntent(
    initialSpanPx: Float,
    currentSpanPx: Float,
    centroidDelta: Offset,
    zoomedIn: Boolean,
    current: TwoFingerIntent,
): TwoFingerIntent {
    if (current == TwoFingerIntent.PINCH_PAN) return TwoFingerIntent.PINCH_PAN
    val spanDelta = kotlin.math.abs(currentSpanPx - initialSpanPx)
    val spanRatio = if (initialSpanPx > 1f) kotlin.math.abs(currentSpanPx / initialSpanPx - 1f) else 0f
    if (current == TwoFingerIntent.SCROLL) {
        return if (spanDelta >= 32f || spanRatio >= 0.12f) TwoFingerIntent.PINCH_PAN else TwoFingerIntent.SCROLL
    }
    if (spanDelta >= 18f || spanRatio >= 0.055f) {
        return TwoFingerIntent.PINCH_PAN
    }
    val dist = centroidDelta.getDistance()
    if (zoomedIn && dist >= 10f) {
        return TwoFingerIntent.PINCH_PAN
    }
    if (!zoomedIn && dist >= 18f && spanDelta < 16f) {
        return TwoFingerIntent.SCROLL
    }
    return TwoFingerIntent.UNDECIDED
}

private val ZOOM_PRESETS = floatArrayOf(1.0f, 1.5f, 2.2f, 3.2f, 4.5f)

/** 一键缩放步进（用于单手快捷 +/- 按钮）。 */
fun stepZoomScale(current: Float, minScale: Float, zoomIn: Boolean): Float {
    val lo = minScale.coerceAtMost(1f)
    if (zoomIn) {
        val next = ZOOM_PRESETS.firstOrNull { it > current + 0.08f } ?: ZOOM_PRESETS.last()
        return next.coerceIn(lo, 5f)
    }
    val prev = ZOOM_PRESETS.lastOrNull { it < current - 0.08f } ?: lo
    return prev.coerceIn(lo, 5f)
}

/**
 * 触控板模式相对指针步进：把手指相对位移映射为归一化坐标增量（0..1），
 * 带温和速度加速（慢移像素级微调、快划横跨整屏），并随当前缩放倍率自动调细灵敏度。
 */
fun applyTrackpadDelta(
    cursorNorm: Offset,
    deltaPx: Offset,
    viewportW: Float,
    viewportH: Float,
    scale: Float,
    baseSensitivity: Float = 1.15f,
): Offset {
    if (viewportW <= 0f || viewportH <= 0f) return cursorNorm
    val speed = deltaPx.getDistance()
    val accel = when {
        speed < 4f -> 0.72f
        speed < 18f -> 1.0f
        speed < 40f -> 1.35f
        else -> 1.75f
    }
    val zoomFactor = (1f / scale.coerceAtLeast(1f)).coerceIn(0.25f, 1f)
    val gain = baseSensitivity * accel * zoomFactor
    val nx = (cursorNorm.x + (deltaPx.x * gain) / viewportW).coerceIn(0f, 1f)
    val ny = (cursorNorm.y + (deltaPx.y * gain) / viewportH).coerceIn(0f, 1f)
    return Offset(nx, ny)
}

/** 归一化画面坐标（0..1）反算到视口像素坐标（用于在屏幕上精准绘制虚拟鼠标指针）。 */
fun normalizedToViewport(
    nx: Float,
    ny: Float,
    viewportW: Float,
    viewportH: Float,
    scale: Float,
    translationX: Float,
    translationY: Float,
    coverW: Float,
    coverH: Float,
): Offset {
    val x = (nx - 0.5f) * scale * coverW + viewportW / 2f + translationX
    val y = (ny - 0.5f) * scale * coverH + viewportH / 2f + translationY
    return Offset(x, y)
}

/**
 * 含虚拟键盘底部留白的平移边界钳制：
 *  - 正常态（extraBottomPx = 0）：与 [clampPanToCover] 等价，左右/上下对称钳制在 ±(surface*scale - viewport)/2；
 *  - 虚拟键盘展开态（extraBottomPx > 0）：允许画布额外向上多拖 extraBottomPx（即 translationY 最小可到
 *    -limY - extraBottomPx），防止底部终端/任务栏被虚拟键盘遮死。
 */
fun clampPanWithKeyboard(
    offset: Offset,
    surfaceW: Float,
    surfaceH: Float,
    scale: Float,
    viewportW: Float,
    viewportH: Float,
    extraBottomPx: Float = 0f,
): Offset {
    if (viewportW <= 0f || viewportH <= 0f || surfaceW <= 0f || surfaceH <= 0f) return Offset.Zero
    val limX = ((surfaceW * scale - viewportW).coerceAtLeast(0f)) / 2f
    val limY = ((surfaceH * scale - viewportH).coerceAtLeast(0f)) / 2f
    val extra = extraBottomPx.coerceAtLeast(0f)
    val clampedX = offset.x.coerceIn(-limX, limX)
    val clampedY = offset.y.coerceIn(-limY - extra, limY)
    return Offset(clampedX, clampedY)
}

/**
 * 触控板模式光标边缘自动跟随平移（Edge Auto-Pan）：
 * 放大态（或键盘遮挡底部）下，当虚拟光标移出视口安全边距 [edgeMarginRatio] 时，
 * 自动推动画布 translation 让光标始终留在视野内，单手滑光标即可丝滑扫遍桌面任意角落。
 */
fun autoPanForCursor(
    cursorNorm: Offset,
    viewportW: Float,
    viewportH: Float,
    scale: Float,
    offset: Offset,
    surfaceW: Float,
    surfaceH: Float,
    edgeMarginRatio: Float = 0.14f,
    extraBottomPx: Float = 0f,
): Offset {
    if (viewportW <= 0f || viewportH <= 0f || surfaceW <= 0f || surfaceH <= 0f) return offset
    val extra = extraBottomPx.coerceAtLeast(0f)
    val visibleH = (viewportH - extra).coerceAtLeast(viewportH * 0.25f)
    val canPanX = surfaceW * scale > viewportW + 1f
    val canPanY = surfaceH * scale > viewportH + 1f || extra > 1f
    if (!canPanX && !canPanY) return offset

    val pos = normalizedToViewport(
        cursorNorm.x, cursorNorm.y,
        viewportW, viewportH, scale, offset.x, offset.y,
        surfaceW, surfaceH,
    )
    val marginX = (viewportW * edgeMarginRatio).coerceAtMost(viewportW * 0.35f)
    val marginY = (visibleH * edgeMarginRatio).coerceAtMost(visibleH * 0.35f)

    var dx = 0f
    if (canPanX) {
        if (pos.x < marginX) dx = marginX - pos.x
        else if (pos.x > viewportW - marginX) dx = (viewportW - marginX) - pos.x
    }
    var dy = 0f
    if (canPanY) {
        if (pos.y < marginY) dy = marginY - pos.y
        else if (pos.y > visibleH - marginY) dy = (visibleH - marginY) - pos.y
    }
    if (dx == 0f && dy == 0f) return offset
    return clampPanWithKeyboard(
        offset = Offset(offset.x + dx, offset.y + dy),
        surfaceW = surfaceW,
        surfaceH = surfaceH,
        scale = scale,
        viewportW = viewportW,
        viewportH = viewportH,
        extraBottomPx = extra,
    )
}
