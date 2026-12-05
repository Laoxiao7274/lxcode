// ScreenDecoder —— 投屏视频的 MediaCodec 硬解（AVC，Surface 输出）。
//
// 输入：LxWsClient 的二进制帧（internal/protocol/screen.go FrameHeader 分路：
// 文本帧 = JSON-RPC，二进制帧 = 视频）。每帧 = 13 字节头 + 一个访问单元的
// H.264 Annex B（SPS/PPS 与 IDR 同帧——壳侧按 NAL 分组封装，见 shell/src/screen-au.ts）。
//
// 线程安全模型：
//  * codecLock 串行化 codec 生命周期（configure / rebindSurface / stop / feedOne），
//    避免 stop() 释放 MediaCodec 与 feederLoop 压帧或旋转热重绑并发竞态；
//  * 异步模式（MediaCodec.Callback）：必须先 setCallback 再 configure（Android 规范）；
//  * 低延迟队列（MAX_QUEUE = 8）：新 IDR 到来时直接清空积压旧帧追最新画面；
//    若积压满且无新 IDR，整队清空并触发 KeyframeGate，绝不在 GOP 中途抽丢 P 帧造成花屏。
package com.moyunteng.lxcode.remote.ui

import android.media.MediaCodec
import android.media.MediaCodecInfo.CodecProfileLevel
import android.media.MediaCodecList
import android.media.MediaFormat
import android.os.Build
import android.util.Log
import android.view.Surface
import okio.ByteString

private const val TAG = "ScreenDecoder"

/** 帧头（internal/protocol/screen.go FrameHeader）：13 字节。 */
const val FRAME_HEADER_SIZE = 13
const val FRAME_VERSION = 1
const val FRAME_FLAG_KEYFRAME = 0x01
const val FRAME_FLAG_STOP = 0x02

/** 单帧载荷上限（与 Go protocol.FrameMaxPayload 一致：len24 24bit 上限）。 */
const val FRAME_MAX_PAYLOAD = (1 shl 24) - 1

/** 解析帧头。返回 null = 非法帧（版本不符/过短）。 */
data class FrameMeta(val flags: Int, val tsMs: Long, val au: ByteArray, val payloadLen: Int)

/** 解码器诊断快照（投屏页显示；黑屏排查的数据来源）。 */
data class DecoderStats(
    /** WS 层收到的二进制帧数（>0 = 帧到达手机了；恒 0 = 断点在上游）。 */
    val framesReceived: Int,
    /** 收到的关键帧数。 */
    val keyframesReceived: Int,
    /** 真正压进解码器的帧数。 */
    val framesFed: Int,
    /** gate 丢弃的非关键帧数（等关键帧期间的正常丢弃）。 */
    val framesDroppedGate: Int,
    /** 队列满丢弃的帧数（解码跟不上 / IDR 追赶清队）。 */
    val framesDroppedQueue: Int,
    /** 压入失败（无输入缓冲超时/异常）丢弃的帧数。 */
    val framesDroppedFeed: Int,
    /** 解码器是否已用关键帧 csd 配置完成。 */
    val configured: Boolean,
    /** 当前流分辨率（SPS 解析或 onOutputFormatChanged；0×0 = 未知）。 */
    val width: Int,
    val height: Int,
    /** 实际解码输出帧率（1 秒窗口滑动统计）。 */
    val decodedFps: Int,
    /** 最近一次错误（null = 无）。 */
    val lastError: String?,
    /** 最近一帧到达的墙钟（ms；0 = 从未收到帧）。 */
    val lastFrameAtMs: Long,
    /** SPS 解析出的 profile_idc（-1 = 未知/未解析）。 */
    val profileIdc: Int,
    /** SPS 解析出的 level_idc（-1 = 未知/未解析；H.264 level ×10，如 41=4.1）。 */
    val levelIdc: Int,
)

/** WS 二进制消息的帧切分器：单条消息恰好是一完整帧时走零拷贝快路径，
 *  粘连或半帧时按 13 字节头 + len24 精确切分并保留残尾拼下一块。 */
class FrameSplitter {
    private var buf: ByteArray? = null

    /** 把一条 WS 二进制消息并进切分器，产出的每个完整帧回调 onFrame。
     *  返回切出的完整帧数。 */
    fun feed(msg: ByteArray, onFrame: (ByteArray) -> Int): Int {
        // 零拷贝快路径（99.9% 情况：后端 screenDeframer 按帧边界单发）
        if (buf == null && msg.size >= FRAME_HEADER_SIZE) {
            val len = ((msg[2].toInt() and 0xff) shl 16) or ((msg[3].toInt() and 0xff) shl 8) or (msg[4].toInt() and 0xff)
            if (len in 0..FRAME_MAX_PAYLOAD && FRAME_HEADER_SIZE + len == msg.size) {
                return onFrame(msg)
            }
        }
        var acc = buf?.let { prev ->
            ByteArray(prev.size + msg.size).also {
                prev.copyInto(it, 0)
                msg.copyInto(it, prev.size)
            }
        } ?: msg
        buf = null
        var sent = 0
        var offset = 0
        while (acc.size - offset >= FRAME_HEADER_SIZE) {
            val len = ((acc[offset + 2].toInt() and 0xff) shl 16) or
                ((acc[offset + 3].toInt() and 0xff) shl 8) or
                (acc[offset + 4].toInt() and 0xff)
            if (len < 0 || len > FRAME_MAX_PAYLOAD) {
                offset = acc.size // 坏流：丢弃
                break
            }
            val total = FRAME_HEADER_SIZE + len
            if (acc.size - offset < total) break // 半帧：留存拼下一块
            val frame = if (offset == 0 && total == acc.size) acc else acc.copyOfRange(offset, offset + total)
            sent += onFrame(frame)
            offset += total
        }
        val rem = acc.size - offset
        if (rem > 0 && rem <= FRAME_MAX_PAYLOAD + FRAME_HEADER_SIZE) {
            buf = if (offset == 0) acc else acc.copyOfRange(offset, acc.size)
        }
        return sent
    }
}

/** 解析帧头（ByteArray 零多余转换路径）。返回 null = 非法帧。 */
fun parseFrame(b: ByteArray): FrameMeta? {
    if (b.size < FRAME_HEADER_SIZE) return null
    if (b[0] != FRAME_VERSION.toByte()) return null
    val len = ((b[2].toInt() and 0xff) shl 16) or ((b[3].toInt() and 0xff) shl 8) or (b[4].toInt() and 0xff)
    if (b.size < FRAME_HEADER_SIZE + len) return null
    var ts = 0L
    for (i in 5 until 13) ts = (ts shl 8) or (b[i].toLong() and 0xff)
    return FrameMeta(b[1].toInt(), ts, b.copyOfRange(FRAME_HEADER_SIZE, FRAME_HEADER_SIZE + len), len)
}

/** 解析帧头（兼容 ByteString 调用方与单测）。 */
fun parseFrame(frame: ByteString): FrameMeta? {
    if (frame.size < FRAME_HEADER_SIZE) return null
    return parseFrame(frame.toByteArray())
}

/**
 * needKeyframe 状态机（纯逻辑，JVM 单测覆盖）：丢过任意帧（队列满清空 /
 * feedOne 失败）或解码器 onError 之后，后续 P 帧参考链已断——必须丢弃非关键帧
 * 直到下一个 IDR（关键帧 AU 自带 SPS/PPS，完成干净恢复）。
 */
class KeyframeGate {
    @Volatile var needKeyframe: Boolean = true
        private set

    fun onKeyframeLost() { needKeyframe = true }

    fun onKeyframeAccepted() { needKeyframe = false }

    fun reset() { needKeyframe = true }

    fun allow(flags: Int): Boolean = !needKeyframe || flags and FRAME_FLAG_KEYFRAME != 0
}

/**
 * 低延迟帧队列入队规则（纯函数，JVM 单测覆盖）：
 *  - 新帧为 IDR（关键帧）：直接清空队列中积压的旧帧再入队，消除堆积延迟并重建参考链；
 *  - 新帧为 P 帧且队列已满（>= maxQueue）：整队清空并触发 gate.onKeyframeLost()，
 *    拒绝在 GOP 中途抽丢 P 帧（那会让后续全部 P 帧花屏/绿屏）。
 * 返回本次丢弃的帧数（供诊断计数）。
 */
internal fun enqueueLowLatencyFrame(
    queue: ArrayDeque<Pair<ByteArray, Int>>,
    au: ByteArray,
    flags: Int,
    gate: KeyframeGate,
    maxQueue: Int,
): Int {
    val isKey = flags and FRAME_FLAG_KEYFRAME != 0
    if (isKey) {
        val dropped = queue.size
        if (dropped > 0) queue.clear()
        gate.onKeyframeAccepted()
        queue.addLast(au to flags)
        return dropped
    }
    if (!gate.allow(flags)) return 0
    if (queue.size >= maxQueue) {
        val dropped = queue.size + 1
        queue.clear()
        gate.onKeyframeLost()
        return dropped
    }
    queue.addLast(au to flags)
    return 0
}

/** 从 AU（Annex B）里抽出 SPS 与 PPS（nal type 7/8），供 csd 配置。 */
fun extractSpsPps(au: ByteArray): Pair<ByteArray?, ByteArray?> {
    var sps: ByteArray? = null
    var pps: ByteArray? = null
    var i = 0
    fun startCodeLen(b: ByteArray, off: Int): Int = when {
        off + 4 <= b.size && b[off] == 0.toByte() && b[off + 1] == 0.toByte() && b[off + 2] == 0.toByte() && b[off + 3] == 1.toByte() -> 4
        off + 3 <= b.size && b[off] == 0.toByte() && b[off + 1] == 0.toByte() && b[off + 2] == 1.toByte() -> 3
        else -> 0
    }
    while (i < au.size) {
        val sc = startCodeLen(au, i)
        if (sc == 0) { i++; continue }
        val nalStart = i + sc
        if (nalStart >= au.size) break
        val type = au[nalStart].toInt() and 0x1f
        var j = nalStart + 1
        while (j < au.size && startCodeLen(au, j) == 0) j++
        when (type) {
            7 -> sps = au.copyOfRange(i, j)
            8 -> pps = au.copyOfRange(i, j)
        }
        i = j
    }
    return sps to pps
}

/**
 * 计算严格单调递增的微秒级 presentationTimeUs（对齐 scrcpy / Moonlight Android 规范）：
 * 首帧从 0 开始，后续每帧严格递增（至少 +1000us），避免部分高通/三星硬件解码器在
 * presentationTimeUs 恒为 0 时发生帧合并丢弃或重配后黑屏。
 */
internal fun nextMonotonicPtsUs(lastPtsUs: Long, elapsedUs: Long): Long {
    if (lastPtsUs < 0L) return 0L
    val candidate = elapsedUs.coerceAtLeast(0L)
    return if (candidate > lastPtsUs) candidate else lastPtsUs + 1_000L
}

/**
 * Surface 解码器。生命周期：start(surface) → onFrame(frame) 喂帧 → stop()。
 * 解码器配置在第一个关键帧到达时执行。
 */
class ScreenDecoder(
    private val onError: (message: String, fatal: Boolean) -> Unit,
    private val onVideoSizeChanged: ((Int, Int) -> Unit)? = null,
    private val onFirstFrame: (() -> Unit)? = null,
) {
    private val codecLock = Any()
    @Volatile private var codec: MediaCodec? = null
    @Volatile private var configured = false
    @Volatile private var started = false

    // ===== 诊断计数（@Volatile：WS/解码线程写 / UI 线程读）=====
    @Volatile private var framesReceived = 0
    @Volatile private var keyframesReceived = 0
    @Volatile private var framesFed = 0
    @Volatile private var framesDroppedGate = 0
    @Volatile private var framesDroppedQueue = 0
    @Volatile private var framesDroppedFeed = 0
    @Volatile private var lastError: String? = null
    @Volatile private var lastFrameAtMs = 0L
    @Volatile private var streamWidth = 0
    @Volatile private var streamHeight = 0
    @Volatile private var streamProfileIdc = -1
    @Volatile private var streamLevelIdc = -1
    @Volatile private var decodedFps = 0
    @Volatile private var firstFrameNotified = false
    private var fpsWindowStartMs = 0L
    private var fpsWindowCount = 0

    fun stats(): DecoderStats = DecoderStats(
        framesReceived = framesReceived,
        keyframesReceived = keyframesReceived,
        framesFed = framesFed,
        framesDroppedGate = framesDroppedGate,
        framesDroppedQueue = framesDroppedQueue,
        framesDroppedFeed = framesDroppedFeed,
        configured = configured,
        width = streamWidth,
        height = streamHeight,
        decodedFps = decodedFps,
        lastError = lastError,
        lastFrameAtMs = lastFrameAtMs,
        profileIdc = streamProfileIdc,
        levelIdc = streamLevelIdc,
    )

    private val queue = ArrayDeque<Pair<ByteArray, Int>>()
    private val queueLock = Object()
    @Volatile private var splitter = FrameSplitter()
    private var feederThread: Thread? = null
    @Volatile private var stopping = false

    private val inputIds = java.util.ArrayDeque<Int>()
    private val inputIdsLock = Object()

    private val gate = KeyframeGate()
    private val generation = java.util.concurrent.atomic.AtomicInteger(0)
    @Volatile private var activeSurface: Surface? = null
    private var configuredSps: ByteArray? = null
    private var configuredPps: ByteArray? = null
    private var ptsOriginUs = 0L
    private var lastPtsUs = -1L

    /** Surface 热重绑（旋转/全屏缩放切换时避免重建解码器黑窗）。 */
    fun rebindSurface(newSurface: Surface): Boolean {
        if (!started || stopping || !newSurface.isValid) return false
        synchronized(codecLock) {
            activeSurface = newSurface
            val c = codec ?: return false
            return try {
                c.setOutputSurface(newSurface)
                Log.i(TAG, "surface 热重绑成功（无解码中断）")
                true
            } catch (e: Exception) {
                Log.w(TAG, "setOutputSurface 失败，重建解码器: ${e.message}")
                false
            }
        }
    }

    fun start(surface: Surface) {
        stop()
        generation.incrementAndGet()
        stopping = false
        configured = false
        firstFrameNotified = false
        activeSurface = surface
        configuredSps = null
        configuredPps = null
        ptsOriginUs = 0L
        lastPtsUs = -1L
        gate.reset()
        started = true
        feederThread = Thread({
            feederLoop()
        }, "screen-decoder-feeder").apply {
            priority = Thread.MAX_PRIORITY - 1
            start()
        }
    }

    fun stop() {
        stopping = true
        generation.incrementAndGet()
        synchronized(queueLock) { queue.clear(); queueLock.notifyAll() }
        synchronized(inputIdsLock) { inputIds.clear(); inputIdsLock.notifyAll() }
        val t = feederThread
        feederThread = null
        if (t != null && t !== Thread.currentThread()) {
            t.interrupt()
            try { t.join(1500) } catch (_: InterruptedException) { /* ignore */ }
        }
        synchronized(codecLock) {
            releaseCodecLocked()
            activeSurface = null
        }
        configuredSps = null
        configuredPps = null
        ptsOriginUs = 0L
        lastPtsUs = -1L
        started = false
        configured = false
        firstFrameNotified = false
        splitter = FrameSplitter()
        framesReceived = 0
        keyframesReceived = 0
        framesFed = 0
        framesDroppedGate = 0
        framesDroppedQueue = 0
        framesDroppedFeed = 0
        lastError = null
        lastFrameAtMs = 0L
        streamWidth = 0
        streamHeight = 0
        streamProfileIdc = -1
        streamLevelIdc = -1
        decodedFps = 0
        fpsWindowStartMs = 0L
        fpsWindowCount = 0
    }

    /** WS 二进制帧入口（WS 线程回调）。 */
    fun onFrame(msg: ByteString) {
        if (!started || stopping) return
        splitter.feed(msg.toByteArray(), ::onParsedFrame)
    }

    private fun onParsedFrame(frame: ByteArray): Int {
        if (!started || stopping) return 0
        val meta = parseFrame(frame) ?: return 0
        framesReceived++
        lastFrameAtMs = android.os.SystemClock.elapsedRealtime()
        if (meta.flags and FRAME_FLAG_STOP != 0) {
            val reason = String(meta.au, Charsets.UTF_8)
            Log.i(TAG, "远端停止投屏: $reason")
            if (!stopping) onError(reason, true)
            return 0
        }
        if (meta.flags and FRAME_FLAG_KEYFRAME != 0) keyframesReceived++
        if (!gate.allow(meta.flags)) {
            framesDroppedGate++
            return 0
        }
        synchronized(queueLock) {
            val dropped = enqueueLowLatencyFrame(queue, meta.au, meta.flags, gate, MAX_QUEUE)
            if (dropped > 0) framesDroppedQueue += dropped
            if (queue.isNotEmpty()) queueLock.notifyAll()
        }
        return 1
    }

    private fun notifySizeIfChanged(w: Int, h: Int) {
        if (w <= 0 || h <= 0) return
        if (w != streamWidth || h != streamHeight) {
            streamWidth = w
            streamHeight = h
            onVideoSizeChanged?.invoke(w, h)
        }
    }

    private fun releaseCodecLocked() {
        try {
            codec?.let { c ->
                c.stop()
                c.release()
            }
        } catch (e: Exception) {
            Log.w(TAG, "codec release: ${e.message}")
        }
        codec = null
        configured = false
        ptsOriginUs = 0L
        lastPtsUs = -1L
        synchronized(inputIdsLock) { inputIds.clear() }
    }

    private fun feederLoop() {
        while (!stopping) {
            val item = synchronized(queueLock) {
                while (queue.isEmpty() && !stopping) {
                    try { queueLock.wait(500) } catch (_: InterruptedException) { return }
                }
                if (stopping) return
                queue.removeFirst()
            }
            val (au, flags) = item
            if (!gate.allow(flags)) {
                framesDroppedGate++
                continue
            }
            val isKey = flags and FRAME_FLAG_KEYFRAME != 0
            val curSurface = activeSurface
            if (curSurface == null || !curSurface.isValid) {
                if (isKey) gate.onKeyframeLost()
                continue
            }
            // 首次配置，或切画质/帧率/显示器/重新投屏导致 SPS/PPS 变化时热重建 MediaCodec，
            // 避免把不同 level/分辨率/参数的 IDR 硬塞进旧解码器引发硬件黑屏。
            if (!configured || (isKey && spsPpsChangedInAu(au))) {
                if (!isKey) {
                    framesDroppedGate++
                    continue
                }
                synchronized(codecLock) {
                    if (codec != null) {
                        Log.i(TAG, "检测到流参数（SPS/PPS）变更，重建 MediaCodec")
                        releaseCodecLocked()
                    }
                }
                if (!configureWith(au, curSurface)) {
                    if (!stopping) {
                        onError(lastError ?: "解码器初始化失败（该设备不支持此流参数）", true)
                    }
                    return
                }
            }
            if (feedOne(au, isKey)) {
                if (isKey) gate.onKeyframeAccepted()
            } else {
                // 任意帧压入失败都会破坏 H.264 参考链，等待下一个 IDR 干净恢复
                gate.onKeyframeLost()
            }
        }
    }

    private fun spsPpsChangedInAu(keyframeAu: ByteArray): Boolean {
        val (sps, pps) = extractSpsPps(keyframeAu)
        if (sps == null || pps == null) return false
        return spsPpsChanged(configuredSps, configuredPps, sps, pps)
    }

    private fun rebuildDecoder() {
        val gen = generation.get()
        val s = activeSurface ?: return
        Thread({
            if (generation.get() != gen || stopping || !s.isValid) return@Thread
            Log.i(TAG, "解码器 onError：整解码器重建（等下一个关键帧）")
            start(s)
        }, "screen-decoder-rebuild").apply { priority = Thread.MAX_PRIORITY - 1; start() }
    }

    private fun configureWith(keyframeAu: ByteArray, surface: Surface): Boolean {
        val (sps, pps) = extractSpsPps(keyframeAu)
        if (sps == null || pps == null) {
            Log.w(TAG, "关键帧 AU 里没找到 SPS/PPS")
            lastError = "关键帧 AU 里没找到 SPS/PPS（编码流异常）"
            return false
        }
        val (w, h) = parseSpsSize(sps)
        val (profile, level) = parseSpsProfileLevel(sps)
        streamProfileIdc = profile
        streamLevelIdc = level
        val dimsDesc = if (w > 0) "${w}x${h}" else "未知分辨率"
        val capsDesc = "profile_idc=$profile level=$level"
        if (w > 0 && h > 0) {
            notifySizeIfChanged(w, h)
            Log.i(TAG, "SPS 分辨率: ${w}x${h}, $capsDesc")
        }

        fun baseFormat(width: Int, height: Int): MediaFormat =
            MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height).apply {
                setByteBuffer("csd-0", java.nio.ByteBuffer.wrap(sps))
                setByteBuffer("csd-1", java.nio.ByteBuffer.wrap(pps))
            }

        fun tryConfigure(name: String?, minimal: Boolean): Boolean {
            if (stopping) return false
            val format = baseFormat(if (w > 0) w else 1920, if (h > 0) h else 1080)
            if (!minimal) {
                if (Build.VERSION.SDK_INT >= 30) {
                    format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
                }
                // 实时优先级（不设超高 KEY_OPERATING_RATE=32767，避免部分 SoC 连续重启后超出硬解会话算力配额黑屏）
                format.setInteger(MediaFormat.KEY_PRIORITY, 0)
                format.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, 2 shl 20)
            }
            val c = try {
                if (name != null) MediaCodec.createByCodecName(name)
                else MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
            } catch (e: Exception) {
                Log.w(TAG, "createCodec($name) failed: ${e.message}")
                lastError = "创建解码器失败(${name ?: "默认"}): ${e.message}"
                return false
            }
            try {
                // Android MediaCodec 规范：异步模式必须先 setCallback 再 configure；
                // 回调内严验 codec === mc，防止重建时旧解码器迟到回调把脏 buffer index 塞进新解码器。
                c.setCallback(object : MediaCodec.Callback() {
                    override fun onInputBufferAvailable(mc: MediaCodec, index: Int) {
                        if (stopping || codec !== mc) return
                        synchronized(inputIdsLock) { inputIds.add(index); inputIdsLock.notifyAll() }
                    }

                    override fun onOutputBufferAvailable(mc: MediaCodec, index: Int, info: MediaCodec.BufferInfo) {
                        if (stopping || codec !== mc) return
                        try {
                            mc.releaseOutputBuffer(index, true)
                            if (!firstFrameNotified) {
                                firstFrameNotified = true
                                onFirstFrame?.invoke()
                            }
                            val now = android.os.SystemClock.elapsedRealtime()
                            if (fpsWindowStartMs == 0L) fpsWindowStartMs = now
                            fpsWindowCount++
                            val elapsed = now - fpsWindowStartMs
                            if (elapsed >= 1000L) {
                                decodedFps = ((fpsWindowCount * 1000L) / elapsed).toInt()
                                fpsWindowCount = 0
                                fpsWindowStartMs = now
                            }
                        } catch (e: Exception) {
                            Log.w(TAG, "release: ${e.message}")
                        }
                    }

                    override fun onError(mc: MediaCodec, e: MediaCodec.CodecException) {
                        if (stopping || codec !== mc) return
                        Log.w(TAG, "codec error: ${e.message}")
                        val msg = "解码器异常，正在自动恢复…"
                        lastError = "${e.message ?: e.javaClass.simpleName}"
                        // 非致命：通知 UI 轻提示并后台重建，不强制踢出观看态
                        onError(msg, false)
                        rebuildDecoder()
                    }

                    override fun onOutputFormatChanged(mc: MediaCodec, format: MediaFormat) {
                        if (stopping || codec !== mc) return
                        val ow = format.getInteger(MediaFormat.KEY_WIDTH)
                        val oh = format.getInteger(MediaFormat.KEY_HEIGHT)
                        if (ow > 0 && oh > 0) {
                            notifySizeIfChanged(ow, oh)
                            Log.i(TAG, "解码输出分辨率: ${ow}x${oh}")
                        }
                    }
                })
                if (!surface.isValid) {
                    try { c.release() } catch (_: Exception) {}
                    return false
                }
                c.configure(format, surface, null, 0)
                synchronized(codecLock) {
                    if (stopping) {
                        try { c.release() } catch (_: Exception) {}
                        return false
                    }
                    synchronized(inputIdsLock) { inputIds.clear() }
                    codec = c
                    c.start()
                    configured = true
                    configuredSps = sps.copyOf()
                    configuredPps = pps.copyOf()
                }
                return true
            } catch (e: Exception) {
                Log.w(TAG, "configure($name${if (minimal) ", minimal" else ""}) failed: ${e.message}")
                try { c.release() } catch (e2: Exception) { Log.w(TAG, "release after configure fail: ${e2.message}") }
                lastError = "解码器配置失败(${name ?: "默认解码器"}${if (minimal) ", 精简参数" else ""}): " +
                    "${e.message ?: e.javaClass.simpleName} [$dimsDesc, $capsDesc]"
                return false
            }
        }

        if (tryConfigure(null, minimal = false)) return true
        if (tryConfigure(null, minimal = true)) return true
        val soft = SOFT_AVC_DECODER
        if (soft != null && tryConfigure(soft, minimal = true)) {
            Log.w(TAG, "回落软编解码器 $soft")
            return true
        }
        return false
    }

    private fun feedOne(au: ByteArray, isKey: Boolean): Boolean {
        val index: Int = synchronized(inputIdsLock) {
            if (inputIds.isEmpty() && !stopping) {
                try { inputIdsLock.wait(250) } catch (_: InterruptedException) { framesDroppedFeed++; return false }
            }
            if (stopping) return false
            inputIds.pollFirst() ?: run { framesDroppedFeed++; return false }
        }
        synchronized(codecLock) {
            val c = codec ?: return false
            try {
                val buf = c.getInputBuffer(index) ?: run { framesDroppedFeed++; return false }
                if (au.size > buf.capacity()) {
                    c.queueInputBuffer(index, 0, 0, 0, 0)
                    framesDroppedFeed++
                    return false
                }
                buf.clear()
                buf.put(au)
                val nowUs = android.os.SystemClock.elapsedRealtimeNanos() / 1_000L
                if (lastPtsUs < 0L) ptsOriginUs = nowUs
                val ptsUs = nextMonotonicPtsUs(lastPtsUs, nowUs - ptsOriginUs)
                lastPtsUs = ptsUs
                val bufFlags = if (isKey) MediaCodec.BUFFER_FLAG_KEY_FRAME else 0
                c.queueInputBuffer(index, 0, au.size, ptsUs, bufFlags)
                framesFed++
                return true
            } catch (e: Exception) {
                Log.w(TAG, "feed: ${e.message}")
                framesDroppedFeed++
                return false
            }
        }
    }

    companion object {
        /** 低延迟待压帧队列上限（8 帧，拒绝秒级缓冲堆积）。 */
        internal const val MAX_QUEUE = 8

        /** 判定新关键帧的 SPS/PPS 是否相对已配置解码器发生变化（切帧率/画质/显示器/重启流时触发热重建）。 */
        internal fun spsPpsChanged(
            prevSps: ByteArray?,
            prevPps: ByteArray?,
            newSps: ByteArray?,
            newPps: ByteArray?,
        ): Boolean {
            if (newSps == null || newPps == null) return false
            if (prevSps == null || prevPps == null) return true
            return !prevSps.contentEquals(newSps) || !prevPps.contentEquals(newPps)
        }

        internal val LEVEL_MAX_MBPS = mapOf(
            30 to 40_500, 31 to 108_000, 32 to 216_000,
            40 to 245_760, 41 to 245_760, 42 to 522_240,
            50 to 589_824, 51 to 983_040, 52 to 2_073_600,
        )

        fun supportableFps(width: Int, height: Int, requestedFps: Int, declaredMaxLevel: Int): Int {
            if (width <= 0 || height <= 0 || requestedFps <= 0) return 0
            val mbPerFrame = ((width + 15) / 16) * ((height + 15) / 16)
            val maxMbps = LEVEL_MAX_MBPS[declaredMaxLevel] ?: return 0
            val fpsCap = maxMbps / mbPerFrame
            return minOf(requestedFps, fpsCap)
        }

        fun deviceMaxAvcLevel(): Int {
            return try {
                val list = MediaCodecList(MediaCodecList.REGULAR_CODECS)
                var best = -1
                for (info in list.codecInfos) {
                    if (info.isEncoder || !info.supportedTypes.contains(MediaFormat.MIMETYPE_VIDEO_AVC)) continue
                    val caps = try {
                        info.getCapabilitiesForType(MediaFormat.MIMETYPE_VIDEO_AVC)
                    } catch (_: IllegalArgumentException) {
                        continue
                    }
                    for (pl in caps.profileLevels) {
                        if (pl.profile == CodecProfileLevel.AVCProfileHigh) {
                            best = maxOf(best, avcLevelConstToIdc(pl.level))
                        }
                    }
                }
                best
            } catch (_: Exception) {
                -1
            }
        }

        private fun avcLevelConstToIdc(level: Int): Int = when (level) {
            CodecProfileLevel.AVCLevel4 -> 40
            CodecProfileLevel.AVCLevel41 -> 41
            CodecProfileLevel.AVCLevel42 -> 42
            CodecProfileLevel.AVCLevel5 -> 50
            CodecProfileLevel.AVCLevel51 -> 51
            CodecProfileLevel.AVCLevel52 -> 52
            else -> -1
        }

        /** 真正的软解 AVC 解码器（API 29+ 优先 isSoftwareOnly，其余按已知软解名匹配，
         *  不再误选首个硬解名重复失败）。 */
        private val SOFT_AVC_DECODER: String? by lazy {
            try {
                val list = MediaCodecList(MediaCodecList.REGULAR_CODECS)
                val avcDecoders = list.codecInfos.filter {
                    !it.isEncoder && it.supportedTypes.contains(MediaFormat.MIMETYPE_VIDEO_AVC)
                }
                if (Build.VERSION.SDK_INT >= 29) {
                    avcDecoders.firstOrNull { it.isSoftwareOnly }?.name?.let { return@lazy it }
                }
                val knownSoft = listOf("c2.android.avc.decoder", "OMX.google.h264.decoder")
                knownSoft.firstOrNull { name -> avcDecoders.any { it.name == name } }
            } catch (_: Exception) {
                null
            }
        }

        /**
         * 从 SPS NAL（含 start code）解析 profile_idc 与 level_idc（level ×10）。
         * H.264 规范布局：NAL 头(0x67) → profile_idc(1B) → constraint_flags(1B) → level_idc(1B)。
         */
        fun parseSpsProfileLevel(sps: ByteArray): Pair<Int, Int> {
            try {
                var pos = 0
                var sc = 0
                while (pos < sps.size) {
                    sc = when {
                        pos + 4 <= sps.size && sps[pos] == 0.toByte() && sps[pos + 1] == 0.toByte() &&
                            sps[pos + 2] == 0.toByte() && sps[pos + 3] == 1.toByte() -> 4
                        pos + 3 <= sps.size && sps[pos] == 0.toByte() && sps[pos + 1] == 0.toByte() &&
                            sps[pos + 2] == 1.toByte() -> 3
                        else -> 0
                    }
                    if (sc > 0) break
                    pos++
                }
                if (sc == 0) return -1 to -1
                pos += sc
                if (pos >= sps.size || (sps[pos].toInt() and 0x1f) != 7) return -1 to -1
                // pos+1 = profile_idc, pos+2 = constraint_set_flags, pos+3 = level_idc
                if (pos + 3 >= sps.size) return -1 to -1
                val profileIdc = sps[pos + 1].toInt() and 0xff
                val levelIdc = sps[pos + 3].toInt() and 0xff
                return profileIdc to levelIdc
            } catch (_: Exception) {
                return -1 to -1
            }
        }

        /**
         * 从 SPS NAL（含 start code）解析最终显示分辨率（宽×高，像素；失败回 0×0）。
         * 严格遵循 ISO/IEC 14496-10 §7.3.2.1.1：跳过 profile_idc(8) + constraint_flags(8) + level_idc(8) = 24 bit。
         */
        fun parseSpsSize(sps: ByteArray): Pair<Int, Int> {
            try {
                var off = 0
                var sc = 0
                while (off < sps.size) {
                    sc = when {
                        off + 4 <= sps.size && sps[off] == 0.toByte() && sps[off + 1] == 0.toByte() &&
                            sps[off + 2] == 0.toByte() && sps[off + 3] == 1.toByte() -> 4
                        off + 3 <= sps.size && sps[off] == 0.toByte() && sps[off + 1] == 0.toByte() &&
                            sps[off + 2] == 1.toByte() -> 3
                        else -> 0
                    }
                    if (sc > 0) break
                    off++
                }
                if (sc == 0) return 0 to 0
                var pos = off + sc
                if (pos >= sps.size || (sps[pos].toInt() and 0x1f) != 7) return 0 to 0
                pos++
                val rbsp = ByteArray(sps.size - pos)
                var n = 0
                var zeros = 0
                while (pos < sps.size) {
                    val b = sps[pos].toInt() and 0xff
                    if (zeros == 2 && b == 3) {
                        zeros = 0
                    } else {
                        rbsp[n++] = b.toByte()
                        zeros = if (b == 0) zeros + 1 else 0
                    }
                    pos++
                }
                if (n < 4) return 0 to 0
                val bits = BitReader(rbsp, n)
                val profileIdc = rbsp[0].toInt() and 0xff
                bits.skipBits(8) // profile_idc
                bits.skipBits(8) // constraint_set0..5_flags + reserved_zero_2bits
                bits.skipBits(8) // level_idc
                bits.skipUE() // seq_parameter_set_id
                var chromaFormatIdc = 1 // 缺省 4:2:0
                var separateColourPlane = 0
                if (profileIdc in intArrayOf(100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135)) {
                    chromaFormatIdc = bits.skipUE()
                    if (chromaFormatIdc == 3) separateColourPlane = bits.readBit()
                    bits.skipUE() // bit_depth_luma_minus8
                    bits.skipUE() // bit_depth_chroma_minus8
                    bits.skipBits(1) // qpprime_y_zero_transform_bypass_flag
                    if (bits.readBit() == 1) { // seq_scaling_matrix_present_flag
                        val count = if (chromaFormatIdc != 3) 8 else 12
                        for (i in 0 until count) {
                            if (bits.readBit() == 1) {
                                skipScalingList(bits, if (i < 6) 16 else 64)
                            }
                        }
                    }
                }
                bits.skipUE() // log2_max_frame_num_minus4
                val pocType = bits.skipUE()
                if (pocType == 0) {
                    bits.skipUE()
                } else if (pocType == 1) {
                    bits.skipBits(1)
                    bits.skipSE()
                    bits.skipSE()
                    val cnt = bits.skipUE()
                    repeat(cnt) { bits.skipSE() }
                }
                bits.skipUE() // max_num_ref_frames
                bits.skipBits(1) // gaps_in_frame_num_value_allowed_flag
                val picWidthInMbsMinus1 = bits.skipUE()
                val picHeightInMapUnitsMinus1 = bits.skipUE()
                val frameMbsOnly = bits.readBit()
                if (frameMbsOnly == 0) bits.skipBits(1)
                bits.skipBits(1) // direct_8x8_inference_flag
                var width = (picWidthInMbsMinus1 + 1) * 16
                var height = (2 - frameMbsOnly) * (picHeightInMapUnitsMinus1 + 1) * 16
                if (bits.readBit() == 1) { // frame_cropping_flag
                    val cl = bits.skipUE(); val cr = bits.skipUE()
                    val ct = bits.skipUE(); val cb = bits.skipUE()
                    val chromaArrayType = if (separateColourPlane == 0) chromaFormatIdc else 0
                    val (cropUnitX, cropUnitY) = when (chromaArrayType) {
                        1 -> 2 to 2 * (2 - frameMbsOnly)
                        2 -> 2 to (2 - frameMbsOnly)
                        else -> 1 to (2 - frameMbsOnly)
                    }
                    width -= (cl + cr) * cropUnitX
                    height -= (ct + cb) * cropUnitY
                    if (width <= 0 || height <= 0) return 0 to 0
                }
                return width to height
            } catch (_: Exception) {
                return 0 to 0
            }
        }

        private fun skipScalingList(bits: BitReader, size: Int) {
            var lastScale = 8
            var nextScale = 8
            for (j in 0 until size) {
                if (nextScale != 0) {
                    val delta = bits.skipSE()
                    nextScale = (lastScale + delta + 256) % 256
                }
                lastScale = if (nextScale == 0) lastScale else nextScale
            }
        }

        private class BitReader(data: ByteArray, len: Int) {
            private val d = data
            private val n = len
            private var bit = 0

            fun readBit(): Int {
                if (bit >= n * 8) throw IllegalStateException("SPS 越界")
                val v = (d[bit ushr 3].toInt() ushr (7 - (bit and 7))) and 1
                bit++
                return v
            }

            fun skipBits(count: Int) { bit += count }

            fun skipUE(): Int {
                var zeros = 0
                while (readBit() == 0) {
                    zeros++
                    if (zeros > 31) throw IllegalStateException("UE 异常")
                }
                var v = 1
                repeat(zeros) { v = (v shl 1) or readBit() }
                return v - 1
            }

            fun skipSE(): Int {
                val ue = skipUE()
                return if (ue and 1 == 1) (ue + 1) / 2 else -(ue / 2)
            }
        }
    }
}
