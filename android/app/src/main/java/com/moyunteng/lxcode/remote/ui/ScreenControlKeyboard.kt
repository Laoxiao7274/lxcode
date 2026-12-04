// ScreenControlKeyboard —— 投屏控制模式三态键盘面板（手机键盘 / 快捷键 / 电脑全键盘）。
//
// 对齐 ToDesk / 向日葵 移动端远控键盘交互：
//  1. 手机键盘（默认）：点开立即自动聚焦并唤起手机系统输入法（支持中文/英文直通），底部仅留极简双行条，不挡画面；
//  2. 快捷键：收起系统输入法，展示高频桌面组合快捷键宫格（复制/粘贴/撤销/保存/切窗/桌面/任务管理/截屏/导航等）一键触发；
//  3. 电脑键盘：完整 5 行 PC QWERTY 实体键帽 + Fn(F1~F12) + 真组合键（Ctrl/Alt/Shift/Win 支持「单次武装」与「双击锁定」）。
package com.moyunteng.lxcode.remote.ui

import android.content.res.Configuration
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
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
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
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Backspace
import androidx.compose.material.icons.automirrored.filled.KeyboardReturn
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Keyboard
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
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
import androidx.compose.ui.platform.LocalFocusManager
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
import kotlinx.coroutines.delay

internal enum class ScreenKeyboardMode(val label: String) {
    Phone("手机键盘"),
    Shortcuts("快捷键"),
    PcFull("电脑键盘"),
}

internal enum class ModifierLatch {
    Off,
    Armed,  // 单次组合：按下下一个普通键后自动释放（如 Ctrl + C）
    Locked, // 持续锁定：真实按下系统修饰键，支持连按组合（如 Alt + Tab + Tab）
}

private data class ShortcutItem(
    val label: String,
    val hint: String,
    val key: String,
    val modifiers: List<String> = emptyList(),
)

private val SHORTCUT_ITEMS = listOf(
    ShortcutItem("复制", "Ctrl+C", "c", listOf("ctrl")),
    ShortcutItem("粘贴", "Ctrl+V", "v", listOf("ctrl")),
    ShortcutItem("剪切", "Ctrl+X", "x", listOf("ctrl")),
    ShortcutItem("撤销", "Ctrl+Z", "z", listOf("ctrl")),
    ShortcutItem("重做", "Ctrl+Y", "y", listOf("ctrl")),
    ShortcutItem("全选", "Ctrl+A", "a", listOf("ctrl")),
    ShortcutItem("保存", "Ctrl+S", "s", listOf("ctrl")),
    ShortcutItem("查找", "Ctrl+F", "f", listOf("ctrl")),
    ShortcutItem("新标签", "Ctrl+T", "t", listOf("ctrl")),
    ShortcutItem("关标签", "Ctrl+W", "w", listOf("ctrl")),
    ShortcutItem("刷新", "F5", "f5"),
    ShortcutItem("关闭", "Alt+F4", "f4", listOf("alt")),
    ShortcutItem("切窗", "Alt+Tab", "tab", listOf("alt")),
    ShortcutItem("桌面", "Win+D", "d", listOf("win")),
    ShortcutItem("任务管理", "C+S+Esc", "esc", listOf("ctrl", "shift")),
    ShortcutItem("截屏", "Win+S+S", "s", listOf("win", "shift")),
    ShortcutItem("运行", "Win+R", "r", listOf("win")),
    ShortcutItem("锁屏", "Win+L", "l", listOf("win")),
)

private val NAV_SHORTCUTS = listOf(
    "Esc" to "esc",
    "Tab" to "tab",
    "Del" to "delete",
    "Home" to "home",
    "End" to "end",
    "PgUp" to "pgup",
    "PgDn" to "pgdn",
    "←" to "left",
    "↑" to "up",
    "↓" to "down",
    "→" to "right",
)

private val NUM_ROW = listOf(
    "1" to "!", "2" to "@", "3" to "#", "4" to "$", "5" to "%",
    "6" to "^", "7" to "&", "8" to "*", "9" to "(", "0" to ")",
    "-" to "_", "=" to "+",
)
private val ROW_Q = listOf("q", "w", "e", "r", "t", "y", "u", "i", "o", "p")
private val ROW_A = listOf("a", "s", "d", "f", "g", "h", "j", "k", "l")
private val ROW_Z = listOf("z", "x", "c", "v", "b", "n", "m")

private val DockShape = RoundedCornerShape(topStart = 16.dp, topEnd = 16.dp)
private val KeycapShape = RoundedCornerShape(7.dp)

@Composable
internal fun ControlKeyboardBar(
    real: RealBackend,
    state: AppState,
) {
    // 默认打开即进入「手机键盘」模式，并立即弹出系统输入法
    var mode by remember { mutableStateOf(ScreenKeyboardMode.Phone) }
    var modStates by remember { mutableStateOf(mapOf<String, ModifierLatch>()) }
    var showFnRow by remember { mutableStateOf(false) }
    var capsActive by remember { mutableStateOf(false) }
    var ime by remember { mutableStateOf(TextFieldValue("")) }

    val focus = remember { FocusRequester() }
    val focusManager = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current

    fun currentMonitor() = real.screenState?.monitor ?: 0

    fun releaseAllLocked() {
        val lockedMods = modStates.filterValues { it == ModifierLatch.Locked }.keys
        lockedMods.forEach { mod ->
            real.sendScreenInput(
                ScreenInputParams(type = "up", key = mod, monitor = currentMonitor()),
            )
        }
        modStates = emptyMap()
    }

    fun clearAllModifiers() {
        releaseAllLocked()
    }

    // 切换模式：手机键盘自动聚焦弹起系统输入法；快捷键/电脑键盘自动收起系统输入法并释放锁定修饰键
    LaunchedEffect(mode) {
        if (mode == ScreenKeyboardMode.Phone) {
            releaseAllLocked()
            delay(60L)
            try {
                focus.requestFocus()
                keyboard?.show()
            } catch (_: Exception) {
                // 忽略极端窗口切换期 focus 不可用
            }
        } else {
            focusManager.clearFocus(force = true)
            keyboard?.hide()
            if (mode == ScreenKeyboardMode.Shortcuts) {
                releaseAllLocked()
            }
        }
    }

    DisposableEffect(Unit) {
        onDispose {
            releaseAllLocked()
            keyboard?.hide()
        }
    }

    fun sendChar(text: String) {
        if (text.isEmpty()) return
        real.sendScreenInput(
            ScreenInputParams(type = "char", text = text, monitor = currentMonitor()),
        )
    }

    fun sendRawKey(key: String, extraMods: List<String> = emptyList()) {
        real.sendScreenInput(
            ScreenInputParams(
                type = "key",
                key = key,
                modifiers = extraMods,
                monitor = currentMonitor(),
            ),
        )
    }

    fun sendPcKey(key: String) {
        // 已锁定的修饰键已在 Windows 侧处于按下态，无需重复传进 modifiers；
        // 单次武装（Armed）的修饰键随本次按键一并发出，并在发送后自动释放。
        val armedMods = modStates.filterValues { it == ModifierLatch.Armed }.keys.toList()
        real.sendScreenInput(
            ScreenInputParams(
                type = "key",
                key = key,
                modifiers = armedMods,
                monitor = currentMonitor(),
            ),
        )
        if (armedMods.isNotEmpty()) {
            modStates = modStates.filterValues { it == ModifierLatch.Locked }
        }
    }

    fun cycleModifier(mod: String) {
        val cur = modStates[mod] ?: ModifierLatch.Off
        val next = when (cur) {
            ModifierLatch.Off -> ModifierLatch.Armed
            ModifierLatch.Armed -> ModifierLatch.Locked
            ModifierLatch.Locked -> ModifierLatch.Off
        }
        val updated = modStates.toMutableMap()
        if (next == ModifierLatch.Off) {
            updated.remove(mod)
        } else {
            updated[mod] = next
        }
        modStates = updated
        when {
            cur != ModifierLatch.Locked && next == ModifierLatch.Locked -> {
                real.sendScreenInput(ScreenInputParams(type = "down", key = mod, monitor = currentMonitor()))
            }
            cur == ModifierLatch.Locked && next != ModifierLatch.Locked -> {
                real.sendScreenInput(ScreenInputParams(type = "up", key = mod, monitor = currentMonitor()))
            }
        }
    }

    val config = LocalConfiguration.current
    val isLandscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    val activeMods = modStates.entries.filter { it.value != ModifierLatch.Off }
    val shiftActive = (modStates["shift"] ?: ModifierLatch.Off) != ModifierLatch.Off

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
            .padding(horizontal = 10.dp, vertical = if (isLandscape) 6.dp else 8.dp),
        verticalArrangement = Arrangement.spacedBy(if (isLandscape) 5.dp else 7.dp),
    ) {
        // 顶栏：三态模式切换 [ 手机键盘 | 快捷键 | 电脑键盘 ] + 组合键状态 + 关闭钮
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(
                Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(Color.White.copy(alpha = 0.07f))
                    .border(1.dp, Color.White.copy(alpha = 0.10f), RoundedCornerShape(999.dp))
                    .padding(2.dp),
                horizontalArrangement = Arrangement.spacedBy(2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ScreenKeyboardMode.entries.forEach { tab ->
                    val selected = mode == tab
                    Text(
                        text = tab.label,
                        style = TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 11.sp,
                            fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium,
                        ),
                        color = if (selected) Lx.colors.AccentInk else Color.White.copy(alpha = 0.78f),
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(if (selected) Lx.colors.Accent else Color.Transparent)
                            .clickable { mode = tab }
                            .padding(horizontal = 10.dp, vertical = 4.dp),
                    )
                }
            }

            // 电脑键盘模式下，实时展示已武装/锁定的组合键提示 + 一键清空
            if (mode == ScreenKeyboardMode.PcFull && activeMods.isNotEmpty()) {
                val badge = activeMods.joinToString("+") { (k, st) ->
                    val name = k.replaceFirstChar { it.uppercase() }
                    if (st == ModifierLatch.Locked) "$name🔒" else name
                }
                Row(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(Lx.colors.Accent.copy(alpha = 0.18f))
                        .border(1.dp, Lx.colors.Accent.copy(alpha = 0.45f), RoundedCornerShape(999.dp))
                        .clickable { clearAllModifiers() }
                        .padding(horizontal = 8.dp, vertical = 3.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text(
                        text = "$badge + …",
                        style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.sp, fontWeight = FontWeight.Bold),
                        color = Lx.colors.Accent,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = "清",
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 10.sp, fontWeight = FontWeight.SemiBold),
                        color = Color.White.copy(alpha = 0.8f),
                    )
                }
            }

            Spacer(Modifier.weight(1f))

            DockRoundAction(
                icon = Icons.Filled.Close,
                contentDescription = "收起键盘",
                active = false,
                size = 28.dp,
                onClick = {
                    clearAllModifiers()
                    keyboard?.hide()
                    state.screenKeyboardVisible = false
                },
            )
        }

        // 三态主体
        when (mode) {
            ScreenKeyboardMode.Phone -> {
                PhoneImeInputRow(
                    ime = ime,
                    onImeChange = { v ->
                        if (v.composition == null && v.text.isNotEmpty()) {
                            sendChar(v.text)
                            ime = TextFieldValue("")
                        } else {
                            ime = v
                        }
                    },
                    focus = focus,
                    height = if (isLandscape) 34.dp else 38.dp,
                    onBackspace = { sendRawKey("backspace") },
                    onEnter = { sendRawKey("enter") },
                    onShowIme = {
                        focus.requestFocus()
                        keyboard?.show()
                    },
                )
            }

            ScreenKeyboardMode.Shortcuts -> {
                ShortcutsModePanel(
                    isLandscape = isLandscape,
                    maxHeight = (config.screenHeightDp * 0.46f).coerceIn(136f, 240f).dp,
                    onTriggerShortcut = { item -> sendRawKey(item.key, item.modifiers) },
                    onTriggerNav = { key -> sendRawKey(key) },
                )
            }

            ScreenKeyboardMode.PcFull -> {
                PcFullKeyboardPanel(
                    isLandscape = isLandscape,
                    showFnRow = showFnRow,
                    shiftActive = shiftActive,
                    capsActive = capsActive,
                    modStates = modStates,
                    onToggleFn = { showFnRow = !showFnRow },
                    onToggleCaps = {
                        capsActive = !capsActive
                        sendPcKey("capslock")
                    },
                    onCycleMod = ::cycleModifier,
                    onSendKey = ::sendPcKey,
                )
            }
        }
    }
}

@Composable
private fun PhoneImeInputRow(
    ime: TextFieldValue,
    onImeChange: (TextFieldValue) -> Unit,
    focus: FocusRequester,
    height: Dp,
    onBackspace: () -> Unit,
    onEnter: () -> Unit,
    onShowIme: () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            Modifier
                .weight(1f)
                .height(height)
                .clip(RoundedCornerShape(10.dp))
                .background(Color(0xFF1A1D28))
                .border(1.dp, Color.White.copy(alpha = 0.14f), RoundedCornerShape(10.dp))
                .clickable { onShowIme() }
                .padding(horizontal = 11.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            if (ime.text.isEmpty()) {
                Text(
                    text = "直接打字发送到电脑（支持中文输入法）",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp),
                    color = Color.White.copy(alpha = 0.42f),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            BasicTextField(
                value = ime,
                onValueChange = onImeChange,
                singleLine = true,
                textStyle = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, color = Color.White),
                cursorBrush = SolidColor(Lx.colors.Accent),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(
                    onSend = {
                        if (ime.text.isNotEmpty()) {
                            onImeChange(TextFieldValue(""))
                        } else {
                            onEnter()
                        }
                    },
                ),
                modifier = Modifier
                    .fillMaxWidth()
                    .focusRequester(focus)
                    .onKeyEvent { ev ->
                        if (ev.type == KeyEventType.KeyDown && ev.key == Key.Backspace && ime.text.isEmpty()) {
                            onBackspace()
                            true
                        } else if (ev.type == KeyEventType.KeyDown && ev.key == Key.Enter && ime.text.isEmpty()) {
                            onEnter()
                            true
                        } else {
                            false
                        }
                    },
            )
        }
        PcIconKeycap(
            icon = Icons.AutoMirrored.Filled.Backspace,
            contentDescription = "退格",
            height = height,
            width = 40.dp,
            onClick = onBackspace,
        )
        PcIconKeycap(
            icon = Icons.AutoMirrored.Filled.KeyboardReturn,
            contentDescription = "回车",
            height = height,
            width = 44.dp,
            primary = true,
            onClick = onEnter,
        )
        DockRoundAction(
            icon = Icons.Filled.Keyboard,
            contentDescription = "重新呼出系统键盘",
            active = true,
            size = height,
            onClick = onShowIme,
        )
    }
}

@Composable
private fun ShortcutsModePanel(
    isLandscape: Boolean,
    maxHeight: Dp,
    onTriggerShortcut: (ShortcutItem) -> Unit,
    onTriggerNav: (String) -> Unit,
) {
    val cols = if (isLandscape) 6 else 4
    val rows = SHORTCUT_ITEMS.chunked(cols)
    Column(
        Modifier
            .fillMaxWidth()
            .heightIn(max = maxHeight)
            .verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(if (isLandscape) 5.dp else 6.dp),
    ) {
        rows.forEach { rowItems ->
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                rowItems.forEach { item ->
                    ShortcutTile(
                        item = item,
                        compact = isLandscape,
                        modifier = Modifier.weight(1f),
                        onClick = { onTriggerShortcut(item) },
                    )
                }
                repeat(cols - rowItems.size) {
                    Spacer(Modifier.weight(1f))
                }
            }
        }
        // 底部导航编辑单行横滑条
        Row(
            Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(5.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            NAV_SHORTCUTS.forEach { (label, key) ->
                Text(
                    text = label,
                    style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                    color = Color.White.copy(alpha = 0.90f),
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(Color(0xFF1F2331))
                        .border(1.dp, Color.White.copy(alpha = 0.11f), RoundedCornerShape(8.dp))
                        .clickable { onTriggerNav(key) }
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                )
            }
        }
    }
}

@Composable
private fun ShortcutTile(
    item: ShortcutItem,
    compact: Boolean,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val src = remember { MutableInteractionSource() }
    val pressed by src.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.95f else 1f, durationMillis = LxMotion.DurationStandard)
    Column(
        modifier
            .scale(scale)
            .clip(RoundedCornerShape(9.dp))
            .background(if (pressed) Color(0xFF2D3347) else Color(0xFF1C202D))
            .border(1.dp, Color.White.copy(alpha = 0.10f), RoundedCornerShape(9.dp))
            .clickable(interactionSource = src, indication = null, onClick = onClick)
            .padding(horizontal = 6.dp, vertical = if (compact) 5.dp else 7.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(1.dp),
    ) {
        Text(
            text = item.label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = if (compact) 11.sp else 11.5.sp, fontWeight = FontWeight.SemiBold),
            color = Color.White,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            text = item.hint,
            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 9.sp),
            color = Color.White.copy(alpha = 0.52f),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun PcFullKeyboardPanel(
    isLandscape: Boolean,
    showFnRow: Boolean,
    shiftActive: Boolean,
    capsActive: Boolean,
    modStates: Map<String, ModifierLatch>,
    onToggleFn: () -> Unit,
    onToggleCaps: () -> Unit,
    onCycleMod: (String) -> Unit,
    onSendKey: (String) -> Unit,
) {
    val keyH = if (isLandscape) 29.dp else 35.dp
    val gap = if (isLandscape) 3.dp else 4.dp
    val showUpper = shiftActive xor capsActive

    Column(
        Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(gap),
    ) {
        // 第 1 行：Esc + 数字/符号排（Fn 切换 F1~F12）+ 退格
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(gap)) {
            PcKeycap("Esc", keyH, modifier = Modifier.weight(1.25f), subtle = true) { onSendKey("esc") }
            if (showFnRow) {
                for (i in 1..12) {
                    PcKeycap("F$i", keyH, modifier = Modifier.weight(1f), fontSize = 10.sp) { onSendKey("f$i") }
                }
            } else {
                NUM_ROW.forEach { (normal, shifted) ->
                    PcKeycap(
                        label = if (shiftActive) shifted else normal,
                        height = keyH,
                        modifier = Modifier.weight(1f),
                        fontSize = 11.sp,
                    ) { onSendKey(normal) }
                }
            }
            PcKeycap("⌫", keyH, modifier = Modifier.weight(1.45f), subtle = true) { onSendKey("backspace") }
        }

        // 第 2 行：Tab + QWERTYUIOP + [ ] \
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(gap)) {
            PcKeycap("Tab", keyH, modifier = Modifier.weight(1.35f), subtle = true) { onSendKey("tab") }
            ROW_Q.forEach { ch ->
                PcKeycap(if (showUpper) ch.uppercase() else ch, keyH, modifier = Modifier.weight(1f)) { onSendKey(ch) }
            }
            PcKeycap(if (shiftActive) "{" else "[", keyH, modifier = Modifier.weight(0.95f)) { onSendKey("[") }
            PcKeycap(if (shiftActive) "}" else "]", keyH, modifier = Modifier.weight(0.95f)) { onSendKey("]") }
            PcKeycap(if (shiftActive) "|" else "\\", keyH, modifier = Modifier.weight(1.05f)) { onSendKey("\\") }
        }

        // 第 3 行：Caps + ASDFGHJKL + ; ' + Enter
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(gap)) {
            PcKeycap("Caps", keyH, modifier = Modifier.weight(1.5f), subtle = true, highlighted = capsActive) {
                onToggleCaps()
            }
            ROW_A.forEach { ch ->
                PcKeycap(if (showUpper) ch.uppercase() else ch, keyH, modifier = Modifier.weight(1f)) { onSendKey(ch) }
            }
            PcKeycap(if (shiftActive) ":" else ";", keyH, modifier = Modifier.weight(1f)) { onSendKey(";") }
            PcKeycap(if (shiftActive) "\"" else "'", keyH, modifier = Modifier.weight(1f)) { onSendKey("'") }
            PcKeycap("↵", keyH, modifier = Modifier.weight(1.8f), primary = true) { onSendKey("enter") }
        }

        // 第 4 行：Shift + ZXCVBNM + , . / + ↑ + Del
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(gap)) {
            PcModifierKeycap(
                label = "Shift",
                latch = modStates["shift"] ?: ModifierLatch.Off,
                height = keyH,
                modifier = Modifier.weight(1.8f),
                onClick = { onCycleMod("shift") },
            )
            ROW_Z.forEach { ch ->
                PcKeycap(if (showUpper) ch.uppercase() else ch, keyH, modifier = Modifier.weight(1f)) { onSendKey(ch) }
            }
            PcKeycap(if (shiftActive) "<" else ",", keyH, modifier = Modifier.weight(1f)) { onSendKey(",") }
            PcKeycap(if (shiftActive) ">" else ".", keyH, modifier = Modifier.weight(1f)) { onSendKey(".") }
            PcKeycap(if (shiftActive) "?" else "/", keyH, modifier = Modifier.weight(1f)) { onSendKey("/") }
            PcKeycap("↑", keyH, modifier = Modifier.weight(1.1f), subtle = true) { onSendKey("up") }
            PcKeycap("Del", keyH, modifier = Modifier.weight(1.25f), subtle = true, fontSize = 10.sp) { onSendKey("delete") }
        }

        // 第 5 行：Fn + Ctrl + Win + Alt + Space + ← ↓ →
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(gap)) {
            PcKeycap("Fn", keyH, modifier = Modifier.weight(1.15f), subtle = true, highlighted = showFnRow) {
                onToggleFn()
            }
            PcModifierKeycap(
                label = "Ctrl",
                latch = modStates["ctrl"] ?: ModifierLatch.Off,
                height = keyH,
                modifier = Modifier.weight(1.4f),
                onClick = { onCycleMod("ctrl") },
            )
            PcModifierKeycap(
                label = "Win",
                latch = modStates["win"] ?: ModifierLatch.Off,
                height = keyH,
                modifier = Modifier.weight(1.2f),
                onClick = { onCycleMod("win") },
            )
            PcModifierKeycap(
                label = "Alt",
                latch = modStates["alt"] ?: ModifierLatch.Off,
                height = keyH,
                modifier = Modifier.weight(1.3f),
                onClick = { onCycleMod("alt") },
            )
            PcKeycap("Space", keyH, modifier = Modifier.weight(4.5f), fontSize = 10.5.sp) { onSendKey("space") }
            PcKeycap("←", keyH, modifier = Modifier.weight(1.15f), subtle = true) { onSendKey("left") }
            PcKeycap("↓", keyH, modifier = Modifier.weight(1.15f), subtle = true) { onSendKey("down") }
            PcKeycap("→", keyH, modifier = Modifier.weight(1.15f), subtle = true) { onSendKey("right") }
        }
    }
}

@Composable
private fun PcModifierKeycap(
    label: String,
    latch: ModifierLatch,
    height: Dp,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val active = latch != ModifierLatch.Off
    val locked = latch == ModifierLatch.Locked
    val text = if (locked) "$label·" else label
    PcKeycap(
        label = text,
        height = height,
        modifier = modifier,
        subtle = true,
        highlighted = active,
        lockedBorder = locked,
        fontSize = 10.5.sp,
        onClick = onClick,
    )
}

@Composable
private fun PcKeycap(
    label: String,
    height: Dp,
    modifier: Modifier = Modifier,
    subtle: Boolean = false,
    highlighted: Boolean = false,
    lockedBorder: Boolean = false,
    primary: Boolean = false,
    fontSize: androidx.compose.ui.unit.TextUnit = 11.5.sp,
    onClick: () -> Unit,
) {
    val src = remember { MutableInteractionSource() }
    val pressed by src.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.93f else 1f, durationMillis = LxMotion.DurationStandard)
    val bg = when {
        highlighted || primary -> Lx.colors.Accent
        pressed -> Color(0xFF33394D)
        subtle -> Color(0xFF1A1E2B)
        else -> Color(0xFF252A3B)
    }
    val fg = if (highlighted || primary) Lx.colors.AccentInk else Color.White.copy(alpha = 0.94f)
    val borderColor = when {
        lockedBorder -> Color.White.copy(alpha = 0.85f)
        highlighted || primary -> Color.Transparent
        else -> Color.White.copy(alpha = 0.11f)
    }
    Box(
        modifier
            .scale(scale)
            .height(height)
            .clip(KeycapShape)
            .background(bg)
            .border(if (lockedBorder) 1.5.dp else 1.dp, borderColor, KeycapShape)
            .clickable(interactionSource = src, indication = null, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = fontSize, fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
            softWrap = false,
            overflow = TextOverflow.Clip,
        )
    }
}

@Composable
private fun PcIconKeycap(
    icon: ImageVector,
    contentDescription: String,
    height: Dp,
    width: Dp,
    primary: Boolean = false,
    onClick: () -> Unit,
) {
    val src = remember { MutableInteractionSource() }
    val pressed by src.collectIsPressedAsState()
    val scale by lxAnimateFloat(if (pressed) 0.93f else 1f, durationMillis = LxMotion.DurationStandard)
    val bg = when {
        primary -> Lx.colors.Accent
        pressed -> Color(0xFF32384C)
        else -> Color(0xFF212534)
    }
    val tint = if (primary) Lx.colors.AccentInk else Color.White.copy(alpha = 0.92f)
    Box(
        Modifier
            .scale(scale)
            .size(width = width, height = height)
            .clip(RoundedCornerShape(10.dp))
            .background(bg)
            .border(1.dp, if (primary) Color.Transparent else Color.White.copy(alpha = 0.12f), RoundedCornerShape(10.dp))
            .clickable(interactionSource = src, indication = null, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, contentDescription = contentDescription, tint = tint, modifier = Modifier.size(16.dp))
    }
}

@Composable
private fun DockRoundAction(
    icon: ImageVector,
    contentDescription: String,
    active: Boolean,
    size: Dp,
    onClick: () -> Unit,
) {
    Box(
        Modifier
            .size(size)
            .clip(CircleShape)
            .background(if (active) Lx.colors.Accent.copy(alpha = 0.22f) else Color.White.copy(alpha = 0.09f))
            .border(
                1.dp,
                if (active) Lx.colors.Accent.copy(alpha = 0.50f) else Color.White.copy(alpha = 0.13f),
                CircleShape,
            )
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = contentDescription,
            tint = if (active) Lx.colors.Accent else Color.White.copy(alpha = 0.85f),
            modifier = Modifier.size(15.dp),
        )
    }
}
