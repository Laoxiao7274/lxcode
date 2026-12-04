// HeroCard —— 助手页头部卡片（对齐重构原型 .hero-box：40dp 强调图标 + 问候语 + 快捷提问胶囊）
// 以及助手会话卡（.sess-card 形态）。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.MoreHoriz
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxStatus
import com.moyunteng.lxcode.design.component.LxStatusDot
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.design.token.LxMotion

private val HeroBoxShape = RoundedCornerShape(20.dp)
private val AsstCardShape = RoundedCornerShape(16.dp)

/**
 * 助手页头部 hero 卡片（对齐重构原型 .hero-box）。
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun HeroCard(
    greeting: String,
    sub: String,
    modifier: Modifier = Modifier,
    gradientStop: Float = 1f,
    quickPrompts: List<Pair<String, String>> = emptyList(),
    onQuickPrompt: ((String) -> Unit)? = null,
) {
    val colors = Lx.colors.GradHero
    Column(
        modifier
            .fillMaxWidth()
            .clip(HeroBoxShape)
            .background(
                Brush.linearGradient(
                    colorStops = arrayOf(
                        0f to colors[0],
                        gradientStop.coerceIn(0.01f, 1f) to colors[1],
                        1f to colors[1],
                    ),
                ),
            )
            .border(1.dp, Lx.colors.Border, HeroBoxShape)
            .padding(18.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(11.dp),
        ) {
            Box(
                Modifier
                    .size(40.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .background(Lx.colors.Accent),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = LxIcons.Bulb,
                    contentDescription = null,
                    tint = Lx.colors.AccentInk,
                    modifier = Modifier.size(20.dp),
                )
            }
            Column(Modifier.weight(1f)) {
                Text(
                    text = greeting,
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 18.sp,
                        fontWeight = FontWeight.ExtraBold,
                        letterSpacing = (-0.02).em,
                    ),
                    color = Lx.colors.Fg,
                )
                Text(
                    text = sub,
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp),
                    color = Lx.colors.FgMuted,
                    modifier = Modifier.padding(top = 2.dp),
                )
            }
        }
        if (quickPrompts.isNotEmpty() && onQuickPrompt != null) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                quickPrompts.forEach { (label, prompt) ->
                    Text(
                        text = label,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.Medium),
                        color = Lx.colors.Fg,
                        modifier = Modifier
                            .clip(Lx.radius.PillShape)
                            .background(Lx.colors.Surface)
                            .border(1.dp, Lx.colors.BorderStrong, Lx.radius.PillShape)
                            .clickable { onQuickPrompt(prompt) }
                            .padding(horizontal = 11.dp, vertical = 6.dp),
                    )
                }
            }
        }
    }
}

/** 助手会话卡（对齐重构原型 .sess-card）。 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun AsstCard(
    title: String,
    sub: String,
    time: String,
    running: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    onLongClick: (() -> Unit)? = null,
    onMenu: (() -> Unit)? = null,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val pressScale by animateFloatAsState(
        targetValue = if (pressed) 0.985f else 1f,
        animationSpec = tween(LxMotion.DurationStandard, easing = LxMotion.Easing),
        label = "asstcard-press",
    )
    val bgMod = if (running) {
        Modifier.background(
            Brush.linearGradient(
                0f to Lx.colors.AmberSoft,
                0.45f to Lx.colors.Surface,
            ),
        )
    } else {
        Modifier.background(Lx.colors.Surface)
    }
    Column(
        modifier
            .padding(horizontal = 14.dp, vertical = 4.dp)
            .graphicsLayer {
                scaleX = pressScale
                scaleY = pressScale
            }
            .fillMaxWidth()
            .clip(AsstCardShape)
            .then(bgMod)
            .border(
                1.dp,
                if (running) Lx.colors.Amber.copy(alpha = 0.35f) else Lx.colors.Border,
                AsstCardShape,
            )
            .combinedClickable(
                interactionSource = interaction,
                indication = null,
                onClick = onClick,
                onLongClick = onLongClick,
            )
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (running) {
                LxStatusDot(status = LxStatus.Run, size = 7.dp)
            }
            Text(
                text = title,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 14.sp, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.Fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Text(
                text = time,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp),
                color = Lx.colors.FgFaint,
            )
            if (onMenu != null) {
                Box(
                    Modifier
                        .size(26.dp)
                        .clip(CircleShape)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            onClick = onMenu,
                        ),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Filled.MoreHoriz,
                        contentDescription = "更多操作",
                        tint = Lx.colors.FgFaint,
                        modifier = Modifier.size(15.dp),
                    )
                }
            }
        }
        Text(
            text = sub,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
            color = Lx.colors.FgMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
