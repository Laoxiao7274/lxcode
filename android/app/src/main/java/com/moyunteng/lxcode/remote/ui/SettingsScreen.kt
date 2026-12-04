// 设置页（SettingsScreen，P2 新建）—— 对齐原型页 13 `data-page="settings"`：
//   外观：色温三态分段（亮/暗/暖，接 AppState.setTheme）+ 动效开关（接 LxMotionGate 的
//         门控；安卓端动效门控读系统动画缩放，本开关是 app 级覆盖——落 ConnStore）
//   通知：运行完成通知 / 子会话进度（开关位照原型落位；推送通道未接，开关是 UI 态——
//         缺口如实在行描述里标注，不假装生效）
//   模型：默认模型行（读 real.allModels 的 default 投影）+「连接与投屏」行（跳连接页）
//   关于：版本行（BuildConfig.VERSION_NAME + 协议 v2 + WS 7789）+「检查更新」入口
//         （复用 SessionsScreen 的更新弹窗编排：pendingUpdatePrompt → UpdateFoundDialog）
// 变体（A/B/C）选择：原型在工具栏切变体、设置页只切色温——安卓端把变体也放进本页
// （两维正交，9 组合；工具栏没有变体位）。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import android.widget.Toast
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.HelpOutline
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Bolt
import androidx.compose.material.icons.filled.Dns
import androidx.compose.material.icons.filled.NotificationsNone
import androidx.compose.material.icons.filled.Mail
import androidx.compose.material.icons.filled.Memory
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.token.Lx
import com.moyunteng.lxcode.design.token.LxIcons
import com.moyunteng.lxcode.design.token.LxTemp
import com.moyunteng.lxcode.design.token.LxVariant
import com.moyunteng.lxcode.remote.BuildConfig
import com.moyunteng.lxcode.remote.net.RealPhase

/** 设置页（Route.Settings）。 */
@Composable
fun SettingsScreen(state: AppState) {
    val context = LocalContext.current
    val real = state.real

    // 动效开关：app 级覆盖门控（AppState.motionOverride；LxMotionGate.override 传它）。
    // null = 跟随系统（默认），true/false = 显式覆盖；写口 AppState.setMotionOverride 落 ConnStore。
    val motionOn = state.motionOverride ?: true

    Column(
        Modifier
            .fillMaxSize()
            .background(Lx.colors.Bg)
            .verticalScroll(rememberScrollState()),
    ) {
        // 顶栏：返回原 Tab + 标题（对齐重构原型 .sub-header）
        Row(
            Modifier
                .fillMaxWidth()
                .background(Lx.colors.Bg)
                .padding(horizontal = 6.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            LxIconButton(onClick = { state.route = state.prevTab }) {
                Icon(
                    imageVector = LxIcons.Back,
                    contentDescription = "返回",
                    tint = Lx.colors.FgMuted,
                    modifier = Modifier.size(20.dp),
                )
            }
            Text(
                text = "设置",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 15.sp, fontWeight = FontWeight.Bold),
                color = Lx.colors.Fg,
                modifier = Modifier.weight(1f),
            )
        }
        Box(Modifier.fillMaxWidth().height(1.dp).background(Lx.colors.Border))

        // ===== 外观与主题卡片（对齐原型 .card-box） =====
        Column(
            Modifier
                .padding(horizontal = 14.dp, vertical = 12.dp)
                .fillMaxWidth()
                .clip(RoundedCornerShape(16.dp))
                .background(Lx.colors.Surface)
                .border(1.dp, Lx.colors.Border, RoundedCornerShape(16.dp))
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(
                text = "外观与主题",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp, fontWeight = FontWeight.Bold),
                color = Lx.colors.Fg,
            )
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    text = "色温",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgMuted,
                )
                SegmentedControl(
                    options = listOf(LxTemp.Light, LxTemp.Dark, LxTemp.Warm).map { it.name },
                    selected = state.themeTemp.name,
                    onSelect = { name ->
                        LxTemp.entries.firstOrNull { it.name == name }?.let {
                            state.setTheme(state.themeVariant, it)
                        }
                    },
                    labelOf = { when (it) {
                        LxTemp.Light.name -> "亮色"
                        LxTemp.Warm.name -> "暖色"
                        else -> "暗色"
                    } },
                    iconOf = { when (it) {
                        LxTemp.Light.name -> LxIcons.Sun
                        LxTemp.Warm.name -> LxIcons.SunWarm
                        else -> LxIcons.Moon
                    } },
                )
            }
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    text = "风格变体",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                    color = Lx.colors.FgMuted,
                )
                SegmentedControl(
                    options = listOf(LxVariant.A, LxVariant.B, LxVariant.C).map { it.name },
                    selected = state.themeVariant.name,
                    onSelect = { name ->
                        LxVariant.entries.firstOrNull { it.name == name }?.let {
                            state.setTheme(it, state.themeTemp)
                        }
                    },
                    labelOf = { when (it) {
                        LxVariant.B.name -> "B 品牌紫"
                        LxVariant.C.name -> "C 陶土"
                        else -> "A 纯净"
                    } },
                )
            }
        }
        SettingRows {
            SettingRow(
                icon = Icons.Filled.Bolt,
                title = "动效",
                sub = if (state.motionOverride == null) "跟随系统（页面切换 / 呼吸点 / 打字机）" else "已覆盖系统设置（页面切换 / 呼吸点 / 打字机）",
                trailing = { SettingSwitch(checked = motionOn, onChecked = {
                    state.writeMotionOverride(it)
                }) },
            )
        }

        // ===== 通知 =====
        SettingSection("通知")
        var notifRun by remember { mutableStateOf(true) }
        var notifChild by remember { mutableStateOf(false) }
        SettingRows {
            SettingRow(
                icon = Icons.Filled.NotificationsNone,
                title = "运行完成通知",
                sub = "一轮跑完 / 高危工具等待确认时推送（推送通道未接，开关暂存本机）",
                trailing = { SettingSwitch(checked = notifRun, onChecked = { notifRun = it }) },
            )
            RowDivider()
            SettingRow(
                icon = Icons.Filled.Mail,
                title = "子会话进度",
                sub = "派发卡有新结论时提醒（推送通道未接，开关暂存本机）",
                trailing = { SettingSwitch(checked = notifChild, onChecked = { notifChild = it }) },
            )
        }

        // ===== 模型 =====
        SettingSection("模型")
        SettingRows {
            val defaultModel = real.defaultModelId.ifBlank { "未设置" }
            SettingRow(
                icon = Icons.Filled.Memory,
                title = "默认模型",
                sub = defaultModel,
                trailing = {
                    Icon(
                        imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                        contentDescription = null,
                        tint = Lx.colors.FgFaint,
                        modifier = Modifier.size(14.dp),
                    )
                },
                // 应用级 sheet 第一个受益页（2026-12 用户拍板）：死行接 ModelSheetBody
                // ——role.set 改全局 default 角色（新会话的默认模型），AppSheetHost 收口
                onClick = { state.openAppSheet(AppSheet.SettingsModel) },
            )
            RowDivider()
            SettingRow(
                icon = Icons.Filled.Dns,
                title = "连接与投屏",
                sub = if (real.phase == RealPhase.Connected) "已连接" else "未连接",
                trailing = {
                    Icon(
                        imageVector = Icons.AutoMirrored.Filled.KeyboardArrowRight,
                        contentDescription = null,
                        tint = Lx.colors.FgFaint,
                        modifier = Modifier.size(14.dp),
                    )
                },
                onClick = { state.route = Route.Connections },
            )
        }

        // ===== 关于 =====
        SettingSection("关于")
        SettingRows {
            val context = LocalContext.current
            val scope = rememberCoroutineScope()
            var checkingUpdate by remember { mutableStateOf(false) }
            SettingRow(
                icon = Icons.AutoMirrored.Filled.HelpOutline,
                title = "版本",
                sub = "lxcode ${BuildConfig.VERSION_NAME} · 协议 v2 · WS 7789",
                trailing = {
                    Text(
                        text = if (checkingUpdate) "检查中…" else "检查更新",
                        style = TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 10.5.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = Lx.colors.FgMuted,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .border(1.dp, Lx.colors.BorderStrong, RoundedCornerShape(999.dp))
                            .clickable(
                                enabled = !checkingUpdate,
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                            ) {
                                checkingUpdate = true
                                scope.launch {
                                    val result = withContext(Dispatchers.IO) {
                                        com.moyunteng.lxcode.remote.update.UpdateChecker.check(
                                            BuildConfig.VERSION_CODE.toLong(),
                                        )
                                    }
                                    checkingUpdate = false
                                    when (result) {
                                        is com.moyunteng.lxcode.remote.update.UpdateCheckResult.Available ->
                                            state.pendingUpdatePrompt = result.release
                                        com.moyunteng.lxcode.remote.update.UpdateCheckResult.UpToDate ->
                                            Toast.makeText(
                                                context,
                                                "已是最新版本（v${BuildConfig.VERSION_NAME}）",
                                                Toast.LENGTH_SHORT,
                                            ).show()
                                        is com.moyunteng.lxcode.remote.update.UpdateCheckResult.Failed ->
                                            Toast.makeText(
                                                context,
                                                "检查更新失败：${result.message}",
                                                Toast.LENGTH_SHORT,
                                            ).show()
                                    }
                                }
                            }
                            .padding(horizontal = 9.dp, vertical = 3.dp),
                    )
                },
            )
        }
        Box(Modifier.height(18.dp))
    }
}

/** 分组标题（原型 `.sect`：11sp/700/字距 .1em/--fg3、上留白 18dp）—— ListKit.SectionHeader。 */
@Composable
private fun SettingSection(label: String) {
    SectionHeader(label)
}

/** 行组卡（`.rows-card`）—— 抽到 ListKit.RowsCard（圆角 16 + 双层柔影 + 通宽分隔线，
 *  会话页/连接页/设置页同一规格；SettingRow 之间手放 RowDivider）。 */
@Composable
private fun SettingRows(content: @Composable androidx.compose.foundation.layout.ColumnScope.() -> Unit) {
    RowsCard(content = content)
}

/** 设置行（`.row .ic/.tx/.t1/.t2` + trailing 插槽）。 */
@Composable
private fun SettingRow(
    icon: ImageVector,
    title: String,
    sub: String,
    modifier: Modifier = Modifier,
    iconAccent: Boolean = false,
    trailing: @Composable () -> Unit = {},
    onClick: (() -> Unit)? = null,
) {
    val interaction = remember { MutableInteractionSource() }
    Row(
        modifier
            .fillMaxWidth()
            .then(if (onClick != null) Modifier.clickable(interactionSource = interaction, indication = null, onClick = onClick) else Modifier)
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        // 36dp 图标框（`.row .ic`：--soft 底 + 1px 边 + 圆角 10；accent 款 accent-soft）
        Box(
            Modifier
                .size(36.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(if (iconAccent) Lx.colors.AccentSoft else Lx.colors.BorderSoft)
                .border(
                    1.dp,
                    if (iconAccent) Color.Transparent else Lx.colors.Border,
                    RoundedCornerShape(10.dp),
                ),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = if (iconAccent) Lx.colors.Accent else Lx.colors.FgMuted,
                modifier = Modifier.size(16.dp),
            )
        }
        Column(Modifier.weight(1f)) {
            Text(
                text = title,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
                color = Lx.colors.Fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = sub,
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                color = Lx.colors.FgMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        trailing()
    }
}

/**
 * 开关（原型 `.switch`：40×24 圆角全、off = --line2 底、on = --ok 底；
 * 18dp 白圆钮 translateX 16、180ms 过渡）。
 */
@Composable
private fun SettingSwitch(checked: Boolean, onChecked: (Boolean) -> Unit) {
    val trackColor by com.moyunteng.lxcode.design.motion.lxAnimateColor(
        target = if (checked) Lx.colors.Success else Lx.colors.BorderStrong,
        durationMillis = 180,
    )
    Box(
        Modifier
            .size(width = 40.dp, height = 24.dp)
            .clip(RoundedCornerShape(999.dp))
            .background(trackColor)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) { onChecked(!checked) },
        contentAlignment = Alignment.CenterStart,
    ) {
        androidx.compose.animation.core.animateDpAsState(
            targetValue = if (checked) 19.dp else 3.dp,
            animationSpec = androidx.compose.animation.core.tween(180, easing = com.moyunteng.lxcode.design.token.LxMotion.Easing),
            label = "switch-knob",
        ).value.let { x ->
            Box(
                Modifier
                    .padding(start = x)
                    .size(18.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Color.White),
            )
        }
    }
}
