// 附件（图片/文件卡）——对齐桌面端 AttachmentCard.tsx / thread.css 的 .att-* 系列
// （2026-12 DSH 对齐批次）：上传侧 64dp 方 tile（radius 16）+ 18dp 移除钮、
// 240×64 文件卡；消息侧 gallery 网格（多图 64dp / 单图长边 240）+ 文件卡行。
//
// 安卓的「灯箱」= 全屏图片查看（点缩略图打开，点关闭/返回收起）——功能语义与
// 桌面端 ImageLightbox 一致（查看原图），交互按触摸端惯例（不做双击缩放）。
//
// 取件：GET /attachments/<session>/<file>?token=...（HTTP，OkHttp 已有依赖）。
// 图片经 remember(url) 缓存的 Bitmap 显示；加载失败 = 灰底图标占位（看得见的
// 坏消息，不静默消失——对齐桌面端 att-dead 语义）。
package com.moyunteng.lxcode.remote.ui

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.BrokenImage
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Description
import androidx.compose.material.icons.filled.Image
import androidx.compose.material.icons.filled.KeyboardArrowLeft
import androidx.compose.material.icons.filled.KeyboardArrowRight
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.remote.net.LxWsClient
import com.moyunteng.lxcode.remote.net.RealBackend
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.Request

/** 附件卡 Shape —— thread.css .att-file/.att-thumb 的 border-radius: 16px。 */
private val AttShape = RoundedCornerShape(16.dp)

/** 消息侧缩略 tile Shape —— 原型 `.uatt img { border-radius: var(--r-md) }` = 12px。 */
private val AttTileShape = RoundedCornerShape(12.dp)

/** 附件位图缓存（字节预算版）：按 1/8 堆内存封顶 32MB 计账（KB 单位），防止 128 张高清大图 OOM。 */
private val attachmentBitmapCache: androidx.collection.LruCache<String, Bitmap> = run {
    val maxKb = ((Runtime.getRuntime().maxMemory() / 1024L) / 8L).toInt().coerceIn(4 * 1024, 32 * 1024)
    object : androidx.collection.LruCache<String, Bitmap>(maxKb) {
        override fun sizeOf(key: String, value: Bitmap): Int = (value.allocationByteCount / 1024).coerceAtLeast(1)
    }
}

private val attachmentDownloadScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

/** 降采样解码：先读边界尺寸，长边超过 [maxDim] 时按 2 的幂次设置 inSampleSize，防大图 OOM。 */
private fun decodeSampledBitmap(bytes: ByteArray, maxDim: Int = 1600): Bitmap? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    var w = bounds.outWidth
    var h = bounds.outHeight
    while (w / 2 >= maxDim || h / 2 >= maxDim) {
        w /= 2
        h /= 2
        sample *= 2
    }
    val opts = BitmapFactory.Options().apply { inSampleSize = sample }
    return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)
}

/** url → ImageBitmap + 加载状态（IO 线程经共享 OkHttpClient 取件，支持樱花 frp 自签 HTTPS）。 */
private enum class AttLoadState { Done, Failure }

@Composable
private fun rememberAttachmentState(url: String?): Pair<ImageBitmap?, AttLoadState>? {
    val state = produceState<Pair<ImageBitmap?, AttLoadState>?>(initialValue = null, url) {
        if (url == null) {
            value = null to AttLoadState.Failure
            return@produceState
        }
        attachmentBitmapCache.get(url)?.let {
            value = it.asImageBitmap() to AttLoadState.Done
            return@produceState
        }
        val bmp = withContext(Dispatchers.IO) {
            try {
                val req = Request.Builder().url(url).get().build()
                LxWsClient.attachmentHttpClient(url).newCall(req).execute().use { resp ->
                    if (!resp.isSuccessful) return@withContext null
                    val bytes = resp.body?.bytes() ?: return@withContext null
                    decodeSampledBitmap(bytes, maxDim = 1600)
                }
            } catch (_: Exception) {
                null
            }
        }
        if (bmp != null) attachmentBitmapCache.put(url, bmp)
        value = bmp?.asImageBitmap() to (if (bmp != null) AttLoadState.Done else AttLoadState.Failure)
    }
    return state.value
}

/** 消息侧用户附件区（对齐桌面端 UserAttachmentSection）：
 *  图片 gallery（多图 64dp 方 tile 网格 / 单图长边 240dp）+ 文件卡行（240×64）。
 *  atts 为空不渲染。[onOpenImage] 打开全屏查看（灯箱）。
 *  [onOpenFile] 非空 = 文件卡可点（下载/打开）；缺省 = 静态卡（无入口不装死——
 *  没有下载能力的调用方不该渲染成点了没反应的卡）。 */
@Composable
fun UserAttachmentSection(
    atts: List<com.moyunteng.lxcode.remote.model.AttachmentMeta>,
    urlOf: (String) -> String?,
    onOpenImage: (List<String>, Int) -> Unit = { _, _ -> },
    onOpenFile: ((com.moyunteng.lxcode.remote.model.AttachmentMeta) -> Unit)? = null,
    alignEnd: Boolean = true,
) {
    if (atts.isEmpty()) return
    val images = atts.filter { it.kind == "image" && urlOf(it.path) != null }
    val files = atts.filter { it !in images }
    Column(
        Modifier
            .then(if (alignEnd) Modifier.fillMaxWidth(0.82f) else Modifier.fillMaxWidth())
            // 原型 `.msg-user .uatt`：附件行右对齐、与气泡间距 6px；工具/派发卡内左对齐占满
            .padding(bottom = 6.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (images.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    // 原型 `.uatt img`：96×68 cover tile（r12 + 1px --line 边 + --soft 底），
                    // 不再区分单图/多图两档——移动端窄屏 96×68 统一网格
                    images.take(4).forEachIndexed { i, att ->
                        GridImage(
                            url = urlOf(att.path)!!,
                            badge = if (i == minOf(images.size, 4) - 1 && images.size > 4) "+${images.size - 4}" else null,
                            onClick = { onOpenImage(images.mapNotNull { urlOf(it.path) }, i) },
                        )
                    }
                }
                val captionText = images.mapNotNull { it.caption.takeIf { c -> c.isNotBlank() } }.joinToString(" · ")
                if (captionText.isNotEmpty()) {
                    Text(
                        text = captionText,
                        style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size11),
                        color = Lx.colors.FgMuted,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
        if (files.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                files.forEach { att ->
                    AttFileCard(
                        name = att.name.ifBlank { "文件" },
                        sub = fileSub(att.size, att.mime, att.caption),
                        onClick = onOpenFile?.let { cb -> { cb(att) } } ?: {},
                    )
                }
            }
        }
    }
}

/** 消息侧图片 tile（原型 `.uatt img`：96×68、object-fit cover、r12 + 1px --line 边）。 */
@Composable
private fun GridImage(url: String, badge: String?, onClick: () -> Unit) {
    val state = rememberAttachmentState(url)
    Box(
        Modifier
            .size(width = 96.dp, height = 68.dp)
            .clip(AttTileShape)
            .background(Lx.colors.BorderSoft)
            .border(1.dp, Lx.colors.Border, AttTileShape)
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        when {
            state != null && state.first != null -> androidx.compose.foundation.Image(
                bitmap = state.first!!,
                contentDescription = "图片附件",
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
            // 失败 = 终态：BrokenImage 图标（看得见的坏消息，不是一直转圈）
            state != null -> LoadingOrBroken(loading = false)
            // 加载中 = 暂态：spinner
            else -> LoadingOrBroken(loading = true)
        }
        if (badge != null) {
            Box(
                Modifier
                    .fillMaxSize()
                    .background(Color.Black.copy(alpha = 0.40f)),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = badge,
                    style = Lx.type.Body.copy(fontWeight = FontWeight.SemiBold),
                    color = Color.White,
                )
            }
        }
    }
}

/** 图片加载/失败占位：加载中 = 旋转扇（暂态）；失败 = BrokenImage 图标（终态——
 *  加载完成的帧会被 Image 盖住，这里的两个态只服务于没加载出图的窗口）。 */
@Composable
private fun LoadingOrBroken(loading: Boolean) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        if (loading) {
            androidx.compose.material3.CircularProgressIndicator(
                modifier = Modifier.size(16.dp),
                strokeWidth = 2.dp,
                color = Lx.colors.FgFaint,
            )
        } else {
            Icon(
                imageVector = Icons.Filled.BrokenImage,
                contentDescription = "图片加载失败",
                tint = Lx.colors.FgFaint,
                modifier = Modifier.size(18.dp),
            )
        }
    }
}

/** 文件卡（对齐 .att-file：240×64、radius 16、细边框、28dp 图标框 + 名称 + meta 行）。 */
@Composable
fun AttFileCard(name: String, sub: String, onClick: () -> Unit) {
    Row(
        Modifier
            .width(240.dp)
            .height(64.dp)
            .clip(AttShape)
            .background(Lx.colors.BgSide)
            .border(1.dp, Lx.colors.Border, AttShape)
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(
            imageVector = Icons.Filled.Description,
            contentDescription = null,
            tint = Lx.colors.FgMuted,
            modifier = Modifier.size(28.dp),
        )
        Column(Modifier.weight(1f)) {
            Text(
                text = name,
                style = Lx.type.ListTitle.copy(fontWeight = FontWeight.Medium),
                color = Lx.colors.Fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = sub,
                style = Lx.type.BodySmall.copy(fontSize = Lx.type.Size12),
                color = Lx.colors.FgFaint,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/** 文件卡 meta 行：扩展名 · 大小 · 可选说明（对齐桌面端 fileSub）。 */
fun fileSub(size: Long, mime: String, caption: String = ""): String {
    val ext = if (mime.isNotEmpty()) mime.substringAfter('/', "").uppercase() else ""
    val sizeText = if (size > 0) RealBackend.formatBytes(size) else ""
    return listOf(ext, sizeText, caption.trim()).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** Composer 暂存的图片缩略图（原型 `.atts img`：76×56 cover tile、r12、1px --line 边；
 *  右上**外角** 18dp 正圆 fg 底白叉移除钮（`.atts .x`：top/right -5px、`box-shadow` 浮起）
 *  ——触摸端恒显，桌面端的 hover 显在手机上不可达）。 */
@Composable
fun PendingImageThumb(
    image: RealBackend.PendingImage,
    urlOf: (String) -> String?,
    onRemove: () -> Unit,
) {
    val context = LocalContext.current
    val bmp by produceState<ImageBitmap?>(initialValue = null, image.uri, image.id) {
        value = withContext(Dispatchers.IO) {
            try {
                val bytes = context.contentResolver.openInputStream(image.uri)?.use { it.readBytes() }
                    ?: return@withContext null
                decodeSampledBitmap(bytes, maxDim = 256)?.asImageBitmap()
            } catch (_: Exception) {
                null
            }
        }
    }
    Box(
        Modifier
            .size(width = 76.dp, height = 56.dp)
            .clip(AttTileShape)
            .background(Lx.colors.BorderSoft)
            .border(1.dp, Lx.colors.Border, AttTileShape),
        contentAlignment = Alignment.Center,
    ) {
        val img = bmp
        if (img != null) {
            androidx.compose.foundation.Image(
                bitmap = img,
                contentDescription = image.name,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        } else {
            Icon(
                imageVector = Icons.Filled.Image,
                contentDescription = null,
                tint = Lx.colors.FgFaint,
                modifier = Modifier.size(18.dp),
            )
        }
    }
    // 移除钮骑在 tile 外角（原型 `.atts .x`：top -5 / right -5；正圆 fg 底 + bg 叉）
    // ——外层再包一层 Box 承载负偏移（Compose 无负 padding，用 offset 出血）。
    Box(
        Modifier
            .offset(x = 5.dp, y = (-5).dp)
            .size(18.dp)
            .shadow(elevation = 2.dp, shape = CircleShape, clip = false)
            .clip(CircleShape)
            .background(Lx.colors.Fg)
            .clickable(onClick = onRemove),
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = Icons.Filled.Close,
            contentDescription = "移除",
            tint = Lx.colors.Bg,
            modifier = Modifier.size(10.dp),
        )
    }
}

/** Composer 暂存的文件卡（240×64 + 右上移除钮，结构同消息侧 AttFileCard）。 */
@Composable
fun PendingFileCard(name: String, sub: String, onRemove: () -> Unit) {
    Box(Modifier.width(240.dp)) {
        AttFileCard(name = name, sub = sub, onClick = {})
        Box(
            Modifier
                .align(Alignment.TopEnd)
                .padding(4.dp)
                .size(18.dp)
                .clip(RoundedCornerShape(9.dp))
                .background(Color.Black.copy(alpha = 0.72f))
                .clickable(onClick = onRemove),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = Icons.Filled.Close,
                contentDescription = "移除",
                tint = Color.White,
                modifier = Modifier.size(11.dp),
            )
        }
    }
}

/** 全屏图片查看（安卓的「灯箱」）：黑底 + 原图 + 关闭钮；点背景或返回收起。
 *  左右切换 = 多图集合下的左右箭头（触摸端也保留按钮——比滑动翻页可发现性强）。 */
@Composable
fun ImageLightbox(
    urls: List<String>,
    initialIndex: Int,
    onDismiss: () -> Unit,
) {
    var index by remember { mutableStateOf(initialIndex.coerceIn(0, (urls.size - 1).coerceAtLeast(0))) }
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false),
    ) {
        Box(
            Modifier
                .fillMaxSize()
                .background(Lx.colors.TermBg.copy(alpha = 0.82f)) // 桌面端 .lightbox 同值
                .clickable(onClick = onDismiss),
            contentAlignment = Alignment.Center,
        ) {
            val url = urls.getOrNull(index)
            val state = rememberAttachmentState(url)
            if (state?.first != null) {
                androidx.compose.foundation.Image(
                    bitmap = state.first!!,
                    contentDescription = "图片预览",
                    // 原图适配视口（fit 语义——与桌面端 fitSize 一致），点击不关闭
                    modifier = Modifier
                        .fillMaxSize()
                        .clickable(onClick = { /* 吞掉：点图不冒泡成关闭 */ }),
                    contentScale = ContentScale.Fit,
                )
            } else if (state != null) {
                // 失败（终态）：坏消息要看得见
                Icon(
                    imageVector = Icons.Filled.BrokenImage,
                    contentDescription = "图片加载失败",
                    tint = Lx.colors.FgFaint,
                    modifier = Modifier.size(40.dp),
                )
            } else {
                // 加载中（暂态）
                androidx.compose.material3.CircularProgressIndicator(
                    modifier = Modifier.size(40.dp),
                    color = Color.White,
                )
            }
            Row(
                Modifier
                    .align(Alignment.TopEnd)
                    .padding(16.dp),
            ) {
                Box(
                    Modifier
                        .size(36.dp)
                        .clip(RoundedCornerShape(18.dp))
                        .background(Color.Black.copy(alpha = 0.20f))
                        .clickable(onClick = onDismiss),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Filled.Close,
                        contentDescription = "关闭",
                        tint = Color.White,
                        modifier = Modifier.size(20.dp),
                    )
                }
            }
            if (urls.size > 1) {
                if (index > 0) {
                    Box(
                        Modifier
                            .align(Alignment.CenterStart)
                            .padding(8.dp)
                            .size(36.dp)
                            .clip(RoundedCornerShape(18.dp))
                            .background(Color.Black.copy(alpha = 0.20f))
                            .clickable { index-- },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Filled.KeyboardArrowLeft,
                            contentDescription = "上一张",
                            tint = Color.White,
                            modifier = Modifier.size(22.dp),
                        )
                    }
                }
                if (index < urls.size - 1) {
                    Box(
                        Modifier
                            .align(Alignment.CenterEnd)
                            .padding(8.dp)
                            .size(36.dp)
                            .clip(RoundedCornerShape(18.dp))
                            .background(Color.Black.copy(alpha = 0.20f))
                            .clickable { index++ },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Filled.KeyboardArrowRight,
                            contentDescription = "下一张",
                            tint = Color.White,
                            modifier = Modifier.size(22.dp),
                        )
                    }
                }
            }
        }
    }
}

/** 附件文件下载（支持局域网 HTTP 与樱花 frp 自签 HTTPS 隧道）：
 *  改用共享 OkHttpClient 在 IO 线程流式落盘至系统 Downloads（API 29+ 走 MediaStore.Downloads，
 *  API 24–28 直写公共 Downloads 目录），不再受系统 DownloadManager 拒收 frpc 自签证书限制。 */
fun downloadAttachment(context: android.content.Context, url: String, name: String) {
    if (url.isBlank()) {
        android.widget.Toast.makeText(context, "附件地址无效", android.widget.Toast.LENGTH_SHORT).show()
        return
    }
    val rawUrlTail = url.substringAfterLast('/').substringBefore('?').ifBlank { "attachment" }
    val sanitizedDisplay = name.substringAfterLast('/').substringAfterLast('\\')
        .replace(Regex("[\\\\/:*?\"<>|\\p{Cntrl}]"), "_")
        .trim()
    val fileName = sanitizedDisplay.ifBlank { rawUrlTail }
    val appCtx = context.applicationContext
    android.widget.Toast.makeText(appCtx, "正在下载：$fileName", android.widget.Toast.LENGTH_SHORT).show()

    attachmentDownloadScope.launch {
        try {
            val req = Request.Builder().url(url).get().build()
            LxWsClient.attachmentHttpClient(url).newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) {
                    throw java.io.IOException("HTTP ${resp.code}")
                }
                val body = resp.body ?: throw java.io.IOException("空响应体")
                val mime = resp.header("Content-Type")?.substringBefore(';')?.trim()
                    ?.takeIf { it.isNotEmpty() } ?: "application/octet-stream"
                if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.Q) {
                    val values = android.content.ContentValues().apply {
                        put(android.provider.MediaStore.Downloads.DISPLAY_NAME, fileName)
                        put(android.provider.MediaStore.Downloads.MIME_TYPE, mime)
                        put(android.provider.MediaStore.Downloads.RELATIVE_PATH, android.os.Environment.DIRECTORY_DOWNLOADS)
                        put(android.provider.MediaStore.Downloads.IS_PENDING, 1)
                    }
                    val resolver = appCtx.contentResolver
                    val uri = resolver.insert(android.provider.MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                        ?: throw java.io.IOException("无法创建下载文件")
                    try {
                        resolver.openOutputStream(uri)?.use { out ->
                            body.byteStream().copyTo(out)
                        } ?: throw java.io.IOException("无法写入下载文件")
                        values.clear()
                        values.put(android.provider.MediaStore.Downloads.IS_PENDING, 0)
                        resolver.update(uri, values, null, null)
                    } catch (e: Exception) {
                        resolver.delete(uri, null, null)
                        throw e
                    }
                } else {
                    @Suppress("DEPRECATION")
                    val dir = android.os.Environment.getExternalStoragePublicDirectory(android.os.Environment.DIRECTORY_DOWNLOADS)
                    dir.mkdirs()
                    var target = java.io.File(dir, fileName)
                    var suffix = 1
                    val base = fileName.substringBeforeLast('.', fileName)
                    val ext = fileName.substringAfterLast('.', "")
                    while (target.exists() && suffix < 1000) {
                        val next = if (ext.isNotEmpty() && ext != fileName) "${base}_$suffix.$ext" else "${base}_$suffix"
                        target = java.io.File(dir, next)
                        suffix++
                    }
                    target.outputStream().use { out -> body.byteStream().copyTo(out) }
                }
            }
            withContext(Dispatchers.Main) {
                android.widget.Toast.makeText(appCtx, "已保存到下载目录：$fileName", android.widget.Toast.LENGTH_SHORT).show()
            }
        } catch (e: Exception) {
            withContext(Dispatchers.Main) {
                android.widget.Toast.makeText(appCtx, "下载失败：${e.message ?: "未知错误"}", android.widget.Toast.LENGTH_SHORT).show()
            }
        }
    }
}
