// ScreenControlKeyboard —— 投屏控制模式的虚拟键盘与桌面快捷键条 + 系统 IME 直通。
package com.moyunteng.lxcode.remote.ui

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
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardReturn
import androidx.compose.material.icons.filled.Backspace
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Keyboard
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material.icons.filled.KeyboardArrowLeft
import androidx.compose.material.icons.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material.icons.filled.KeyboardTab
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxElevation
import com.moyunteng.lxcode.design.token.LxMotion
import com.moyunteng.lxcode.remote.net.RealBackend
import com.moyunteng.lxcode.remote.net.ScreenInputParams

private data class QuickShortcut(val label: String, val key: String, val modifiers: List<String> = emptyList())

private val DESKTOP_SHORTCUTS = listOf(
    QuickShortcut("复制", "c", listOf("ctrl")),
    QuickShortcut("粘贴", "v", listOf("ctrl")),
    QuickShortcut("撤销", "z", listOf("ctrl")),
    QuickShortcut("全选", "a", listOf("ctrl")),
    QuickShortcut("切窗", "tab", listOf("alt")),
    QuickShortcut("桌面", "d", listOf("win")),
    QuickShortcut("Del", "delete"),
    QuickShortcut("F5", "f5"),
)

@Composable
internal fun ControlKeyboardBar(
    real: RealBackend,
    state: AppState,
) {
    val locked = remember { mutableStateOf(setOf<String>()) }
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

    Column(
        Modifier
            .fillMaxWidth()
            .navigationBarsPadding()
            .imePadding()
            .padding(horizontal = Lx.space.s2, vertical = Lx.space.s2)
            .clip(BallMenuPanelShape)
            .background(Lx.colors.TermBg.copy(alpha = 0.84f))
            .border(1.dp, Lx.colors.BorderStrong, BallMenuPanelShape)
            .shadow(
                elevation = LxElevation.Menu.elevation,
                shape = BallMenuPanelShape,
                ambientColor = Lx.shadow.Float.copy(alpha = 0.08f),
                spotColor = Lx.shadow.Float.copy(alpha = 0.12f),
            )
            .padding(horizontal = Lx.space.s2, vertical = Lx.space.s2),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        // 第一行：常用桌面快捷键（横滚）+ 呼出系统输入法 + 收起按钮
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Lx.space.s2, vertical = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s2),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                Modifier
                    .weight(1f)
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(Lx.space.s2),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                DESKTOP_SHORTCUTS.forEach { sc ->
                    KeyBarChip(label = sc.label, active = false) {
                        sendKey(sc.key, sc.modifiers)
                    }
                }
            }
            KeyBarChip(
                icon = Icons.Filled.Keyboard,
                active = false,
                contentDescription = "呼出输入法",
                onClick = { focus.requestFocus(); keyboard?.show() },
            )
            KeyBarChip(
                icon = Icons.Filled.Close,
                active = false,
                contentDescription = "收起虚拟键盘",
                onClick = {
                    keyboard?.hide()
                    state.screenKeyboardVisible = false
                },
            )
        }

        // 第二行：锁定修饰键 + 方向与编辑键（统一横滚，窄屏不挤压）
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Lx.space.s2, vertical = 2.dp)
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(Lx.space.s2),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            listOf("ctrl", "alt", "shift", "win").forEach { mod ->
                KeyBarChip(
                    label = mod.uppercase(),
                    active = mod in locked.value,
                    onClick = { toggleLock(mod) },
                )
            }
            Spacer(Modifier.width(4.dp))
            KeyBarChip(label = "ESC", active = false) { sendKey("esc") }
            listOf(
                "tab" to Icons.Filled.KeyboardTab,
                "up" to Icons.Filled.KeyboardArrowUp,
                "down" to Icons.Filled.KeyboardArrowDown,
                "left" to Icons.Filled.KeyboardArrowLeft,
                "right" to Icons.Filled.KeyboardArrowRight,
                "enter" to Icons.AutoMirrored.Filled.KeyboardReturn,
                "backspace" to Icons.Filled.Backspace,
            ).forEach { (key, icon) ->
                KeyBarChip(icon = icon, active = false, contentDescription = key) { sendKey(key) }
            }
        }

        // 隐藏的 IME 收口（系统输入法直通：组合中不发、提交整段 char、空字段退格发 backspace）
        var ime by remember { mutableStateOf(TextFieldValue("")) }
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
            modifier = Modifier
                .height(1.dp)
                .width(1.dp)
                .alpha(0f)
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
            textStyle = TextStyle(fontSize = 10.sp, color = Color.Transparent),
        )
    }
}

@Composable
private fun KeyBarChip(
    label: String? = null,
    icon: ImageVector? = null,
    active: Boolean,
    contentDescription: String? = null,
    onClick: () -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.94f else 1f, durationMillis = LxMotion.DurationPopIn)
    Box(
        Modifier
            .scale(scale)
            .clip(Lx.radius.FieldShape)
            .background(
                when {
                    pressed -> Lx.colors.BorderSoft
                    active -> Lx.colors.Success.copy(alpha = 0.28f)
                    else -> Color.White.copy(alpha = 0.10f)
                },
            )
            .border(
                1.dp,
                if (active) Lx.colors.Success.copy(alpha = 0.7f) else Color.White.copy(alpha = 0.16f),
                Lx.radius.FieldShape,
            )
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = Lx.space.s4, vertical = Lx.space.s2),
        contentAlignment = Alignment.Center,
    ) {
        if (icon != null) {
            Icon(
                icon,
                contentDescription = contentDescription ?: label,
                tint = Color.White.copy(alpha = 0.92f),
                modifier = Modifier.size(16.dp),
            )
        } else {
            Text(
                label.orEmpty(),
                style = Lx.type.Button,
                color = if (active) Color.White else Color.White.copy(alpha = 0.9f),
            )
        }
    }
}
