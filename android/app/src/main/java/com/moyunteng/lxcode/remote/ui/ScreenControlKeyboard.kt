// ScreenControlKeyboard —— 投屏控制模式虚拟键盘与桌面快捷键面板。
//
// 结构分层（对齐 ToDesk / 向日葵 / Termius 移动端远程键盘设计）：
//  1. 顶栏文字输入条：真实可见输入框（自动支持中文/英文系统输入法直通）+ 锁定修饰键徽章 + 呼出输入法 / 收起钮；
//  2. 桌面高频快捷键横滑条：复制/粘贴/撤销/全选/保存/切窗/桌面/任务管理器/刷新/关闭/Del + Fn 展开 F1-F12；
//  3. 实体感两行键帽区（等宽铺满，横竖屏自适应高度，零错位锯齿、零文字截断）：
//     - 第一行：Esc / Tab / Ctrl / Alt / Shift / Win（修饰键可锁定高亮）；
//     - 第二行：← / ↑ / ↓ / → / 空格 / 退格 / 回车。
package com.moyunteng.lxcode.remote.ui

import android.content.res.Configuration
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Backspace
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowLeft
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.automirrored.filled.KeyboardReturn
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Keyboard
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxMotion
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.ScreenInputParams

private data class QuickShortcut(val label: String, val key: String, val modifiers: List<String> = emptyList())

private val DESKTOP_SHORTCUTS = listOf(
    QuickShortcut("复制", "c", listOf("ctrl")),
    QuickShortcut("粘贴", "v", listOf("ctrl")),
    QuickShortcut("撤销", "z", listOf("ctrl")),
    QuickShortcut("全选", "a", listOf("ctrl")),
    QuickShortcut("保存", "s", listOf("ctrl")),
    QuickShortcut("切窗", "tab", listOf("alt")),
    QuickShortcut("桌面", "d", listOf("win")),
    QuickShortcut("关闭", "f4", listOf("alt")),
    QuickShortcut("刷新", "f5"),
    QuickShortcut("Del", "delete"),
    QuickShortcut("Home", "home"),
    QuickShortcut("End", "end"),
    QuickShortcut("PgUp", "pgup"),
    QuickShortcut("PgDn", "pgdn"),
)

private val DockShape = RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp)
private val KeycapShape = RoundedCornerShape(9.dp)

@Composable
internal fun ControlKeyboardBar(
    real: RealBackend,
    state: AppState,
) {
    val locked = remember { mutableStateOf(setOf<String>()) }
    var showFnRow by remember { mutableStateOf(false) }
    var ime by remember { mutableStateOf(TextFieldValue("")) }
    val focus = remember { FocusRequester() }
    val keyboard = LocalSoftwareKeyboardController.current

    fun currentMonitor() = real.screenState?.monitor ?: 0

    fun sendKey(key: String, extraMods: List<String> = emptyList()) {
        val mods = (locked.value + extraMods).toList()
        real.sendScreenInput(
            ScreenInputParams(
                type = "key",
                key = key,
                modifiers = mods,
                monitor = currentMonitor(),
            ),
        )
    }

    fun sendChar(text: String) {
        if (text.isEmpty()) return
        real.sendScreenInput(
            ScreenInputParams(
                type = "char",
                text = text,
                monitor = currentMonitor(),
            ),
        )
    }

    fun toggleLock(mod: String) {
        val next = locked.value.toMutableSet()
        if (!next.remove(mod)) next.add(mod)
        locked.value = next
        real.sendScreenInput(
            ScreenInputParams(
                type = if (mod in next) "down" else "up",
                key = mod,
                monitor = currentMonitor(),
            ),
        )
    }

    DisposableEffect(Unit) {
        onDispose {
            locked.value.forEach { mod ->
                real.sendScreenInput(
                    ScreenInputParams(
                        type = "up",
                        key = mod,
                        monitor = currentMonitor(),
                    ),
                )
            }
            locked.value = emptySet()
        }
    }

    val isLandscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    val rowGap = if (isLandscape) 6.dp else 8.dp
    val inputHeight = if (isLandscape) 34.dp else 38.dp
    val pillHeight = if (isLandscape) 28.dp else 30.dp
    val keyHeight = if (isLandscape) 34.dp else 38.dp

    Column(
        Modifier
            .fillMaxWidth()
            .clip(DockShape)
            .background(Color(0xF511131B))
            .border(1.dp, Color.White.copy(alpha = 0.14f), DockShape)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = {},
            )
            .windowInsetsPadding(WindowInsets.navigationBars.union(WindowInsets.ime))
            .padding(horizontal = 12.dp, vertical = if (isLandscape) 8.dp else 10.dp),
        verticalArrangement = Arrangement.spacedBy(rowGap),
    ) {
        // 第 1 行：直通文字输入框（支持中文 IME / 英文直发）+ 呼出系统键盘 + 收起面板
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                Modifier
                    .weight(1f)
                    .height(inputHeight)
                    .clip(RoundedCornerShape(10.dp))
                    .background(Color(0xFF1B1E29))
                    .border(1.dp, Color.White.copy(alpha = 0.14f), RoundedCornerShape(10.dp))
                    .clickable {
                        focus.requestFocus()
                        keyboard?.show()
                    }
                    .padding(horizontal = 12.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (ime.text.isEmpty()) {
                    Text(
                        text = if (locked.value.isNotEmpty()) {
                            "已按住 ${locked.value.joinToString("+") { it.uppercase() }} · 点此输入文字"
                        } else {
                            "点此输入文字实时发送到电脑…"
                        },
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.5.sp),
                        color = if (locked.value.isNotEmpty()) Lx.colors.Accent else Color.White.copy(alpha = 0.45f),
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                BasicTextField(
                    value = ime,
                    onValueChange = { new ->
                        if (new.composition == null) {
                            if (new.text.isNotEmpty()) sendChar(new.text)
                            ime = TextFieldValue("")
                        } else {
                            ime = new
                        }
                    },
                    singleLine = true,
                    cursorBrush = SolidColor(Lx.colors.Accent),
                    textStyle = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 13.sp,
                        color = Color.White,
                    ),
                    modifier = Modifier
                        .fillMaxWidth()
                        .focusRequester(focus)
                        .onKeyEvent { ev ->
                            if (ev.type != KeyEventType.KeyUp) return@onKeyEvent false
                            when (ev.key) {
                                Key.Backspace -> { sendKey("backspace"); true }
                                Key.Enter, Key.NumPadEnter -> { sendKey("enter"); true }
                                else -> false
                            }
                        },
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                    keyboardActions = KeyboardActions(
                        onSend = { sendKey("enter") },
                        onDone = { sendKey("enter") },
                    ),
                )
            }

            // 呼出系统输入法按钮
            Box(
                Modifier
                    .size(inputHeight)
                    .clip(RoundedCornerShape(10.dp))
                    .background(Color(0xFF232736))
                    .border(1.dp, Color.White.copy(alpha = 0.14f), RoundedCornerShape(10.dp))
                    .clickable {
                        focus.requestFocus()
                        keyboard?.show()
                    },
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = Icons.Filled.Keyboard,
                    contentDescription = "呼出输入法",
                    tint = Color.White.copy(alpha = 0.92f),
                    modifier = Modifier.size(18.dp),
                )
            }

            // 收起虚拟键盘按钮
            Box(
                Modifier
                    .size(inputHeight)
                    .clip(CircleShape)
                    .background(Color.White.copy(alpha = 0.10f))
                    .clickable {
                        keyboard?.hide()
                        state.screenKeyboardVisible = false
                    },
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = Icons.Filled.Close,
                    contentDescription = "收起虚拟键盘",
                    tint = Color.White.copy(alpha = 0.88f),
                    modifier = Modifier.size(17.dp),
                )
            }
        }

        // 第 2 行：高频桌面快捷组合键（统一 32dp 药丸）+ Fn 展开 F1–F12
        Row(
            Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ShortcutPill(label = "Fn", active = showFnRow, height = pillHeight) { showFnRow = !showFnRow }
            DESKTOP_SHORTCUTS.forEach { sc ->
                ShortcutPill(label = sc.label, active = false, height = pillHeight) {
                    sendKey(sc.key, sc.modifiers)
                }
            }
        }

        // 可选展开：F1–F12 功能键排
        AnimatedVisibility(visible = showFnRow) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                (1..12).forEach { n ->
                    ShortcutPill(label = "F$n", active = false, height = pillHeight) { sendKey("f$n") }
                }
            }
        }

        // 第 3 行：修饰键与系统键（6 键等宽铺满，横竖屏自适应高度）
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            KeycapButton(label = "Esc", active = false, height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("esc") }
            KeycapButton(label = "Tab", active = false, height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("tab") }
            listOf("ctrl" to "Ctrl", "alt" to "Alt", "shift" to "Shift", "win" to "Win").forEach { (id, text) ->
                KeycapButton(
                    label = text,
                    active = id in locked.value,
                    height = keyHeight,
                    modifier = Modifier.weight(1f),
                    onClick = { toggleLock(id) },
                )
            }
        }

        // 第 4 行：方向键 + 空格 + 退格 + 回车（7 键全行铺满，360dp 窄屏也零截断）
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            KeycapButton(icon = Icons.AutoMirrored.Filled.KeyboardArrowLeft, contentDescription = "左", height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("left") }
            KeycapButton(icon = Icons.Filled.KeyboardArrowUp, contentDescription = "上", height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("up") }
            KeycapButton(icon = Icons.Filled.KeyboardArrowDown, contentDescription = "下", height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("down") }
            KeycapButton(icon = Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = "右", height = keyHeight, modifier = Modifier.weight(1f)) { sendKey("right") }
            KeycapButton(label = "空格", height = keyHeight, modifier = Modifier.weight(1.4f)) { sendKey("space") }
            KeycapButton(icon = Icons.AutoMirrored.Filled.Backspace, contentDescription = "退格", height = keyHeight, modifier = Modifier.weight(1.2f)) { sendKey("backspace") }
            KeycapButton(
                icon = Icons.AutoMirrored.Filled.KeyboardReturn,
                contentDescription = "回车",
                emphasized = true,
                height = keyHeight,
                modifier = Modifier.weight(1.4f),
            ) { sendKey("enter") }
        }
    }
}

@Composable
private fun ShortcutPill(
    label: String,
    active: Boolean,
    height: Dp = 30.dp,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.94f else 1f, durationMillis = LxMotion.DurationPopIn)
    Box(
        Modifier
            .scale(scale)
            .height(height)
            .clip(RoundedCornerShape(8.dp))
            .background(
                when {
                    active -> Lx.colors.Accent
                    pressed -> Color.White.copy(alpha = 0.22f)
                    else -> Color(0xFF1D202C)
                },
            )
            .border(
                1.dp,
                if (active) Color.Transparent else Color.White.copy(alpha = 0.12f),
                RoundedCornerShape(8.dp),
            )
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = 11.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold),
            color = if (active) Lx.colors.AccentInk else Color.White.copy(alpha = 0.88f),
            maxLines = 1,
        )
    }
}

@Composable
private fun KeycapButton(
    label: String? = null,
    icon: ImageVector? = null,
    active: Boolean = false,
    emphasized: Boolean = false,
    height: Dp = 38.dp,
    contentDescription: String? = null,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.94f else 1f, durationMillis = LxMotion.DurationPopIn)
    val bg = when {
        active -> Lx.colors.Accent
        emphasized -> Color(0xFF2F5DF5)
        pressed -> Color(0xFF353B4F)
        else -> Color(0xFF242836)
    }
    val border = when {
        active -> Color.White.copy(alpha = 0.35f)
        emphasized -> Color.White.copy(alpha = 0.22f)
        else -> Color.White.copy(alpha = 0.12f)
    }
    val fg = when {
        active -> Lx.colors.AccentInk
        else -> Color.White.copy(alpha = 0.95f)
    }
    Box(
        modifier
            .scale(scale)
            .height(height)
            .clip(KeycapShape)
            .background(bg)
            .border(1.dp, border, KeycapShape)
            .clickable(interactionSource = interaction, indication = null, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        if (icon != null) {
            Icon(
                imageVector = icon,
                contentDescription = contentDescription ?: label,
                tint = fg,
                modifier = Modifier.size(18.dp),
            )
        } else {
            Text(
                text = label.orEmpty(),
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.SemiBold),
                color = fg,
                maxLines = 1,
            )
        }
    }
}
