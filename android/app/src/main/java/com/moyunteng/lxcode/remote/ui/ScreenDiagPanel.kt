// ScreenDiagPanel —— 投屏诊断面板（默认折叠，展开才轮询快照 + 环形事件日志一键复制）。
package com.moyunteng.lxcode.remote.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.SystemClock
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import com.moyunteng.lxcode.design.component.LxPill
import com.moyunteng.lxcode.design.component.LxPillVariant
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.remote.net.RealBackend
import kotlinx.coroutines.delay

@Composable
internal fun DiagPanel(real: RealBackend) {
    var expanded by remember { mutableStateOf(false) }
    var tick by remember { mutableIntStateOf(0) }
    // 折叠态 2s 低频刷新状态胶囊，展开态 1s 刷新计数与日志，避免无谓 500ms 高频重组。
    LaunchedEffect(expanded) {
        while (true) {
            delay(if (expanded) 1000L else 2000L)
            tick++
        }
    }
    val d = remember(tick) { real.screenDecoder?.stats() } ?: return
    val stale = d.lastFrameAtMs > 0 && SystemClock.elapsedRealtime() - d.lastFrameAtMs > 5000L
    val statusText = when {
        d.framesReceived == 0 -> "未收到帧"
        !d.configured -> "等关键帧配置"
        d.framesFed == 0 -> "未喂数"
        stale -> "帧停滞"
        else -> "解码中"
    }
    val statusVariant = when {
        d.framesReceived == 0 -> LxPillVariant.Muted
        !d.configured || d.framesFed == 0 || stale -> LxPillVariant.Amber
        else -> LxPillVariant.Success
    }
    val summary = buildString {
        append("收 ${d.framesReceived}（关键 ${d.keyframesReceived}）· 解码 ${d.framesFed}")
        if (d.decodedFps > 0) append(" · ${d.decodedFps}fps")
        if (d.width > 0) append(" · ${d.width}×${d.height}")
        if (d.profileIdc >= 0) append(" · H.264 P${d.profileIdc}/L${d.levelIdc / 10}.${d.levelIdc % 10}")
        d.lastError?.let { append(" · $it") }
    }
    Column(Modifier.fillMaxWidth()) {
        Row(
            Modifier
                .fillMaxWidth()
                .clip(Lx.radius.FieldShape)
                .background(Lx.colors.BgSide)
                .clickable { expanded = !expanded }
                .padding(horizontal = Lx.space.s6, vertical = Lx.space.s4),
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s6),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            LxPill(statusText, variant = statusVariant)
            Text(
                summary,
                style = Lx.type.Pill,
                color = Lx.colors.FgMuted,
                modifier = Modifier.weight(1f),
                maxLines = if (expanded) 4 else 1,
            )
            Text(if (expanded) "收起" else "详情", style = Lx.type.Pill, color = Lx.colors.FgFaint)
        }
        if (expanded) {
            val logVersion = remember(tick) { real.screenLog.version() }
            val events = remember(logVersion) { real.screenLog.snapshot() }
            if (events.isNotEmpty()) {
                val context = LocalContext.current
                Column(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = Lx.space.s4)
                        .clip(Lx.radius.FieldShape)
                        .background(Lx.colors.BgSide)
                        .clickable {
                            val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                            cm.setPrimaryClip(ClipData.newPlainText("lxcode screen events", events.joinToString("\n")))
                            Toast.makeText(context, "已复制投屏事件", Toast.LENGTH_SHORT).show()
                        }
                        .padding(horizontal = Lx.space.s6, vertical = Lx.space.s4),
                ) {
                    Text("最近事件（点击复制）", style = Lx.type.Pill, color = Lx.colors.FgFaint)
                    Text(
                        events.takeLast(12).joinToString("\n"),
                        style = Lx.type.Pill,
                        color = Lx.colors.FgMuted,
                        modifier = Modifier.padding(top = Lx.space.s2),
                    )
                }
            }
            Text(
                "丢弃：等关键帧 ${d.framesDroppedGate} · 队列追帧 ${d.framesDroppedQueue} · 压入失败 ${d.framesDroppedFeed}\n" +
                    "帧到达 = 0：检查桌面端是否在推流/隧道是否断开。",
                style = Lx.type.BodySmall,
                color = Lx.colors.FgFaint,
                modifier = Modifier.padding(horizontal = Lx.space.s6, vertical = Lx.space.s4),
            )
        }
    }
}
