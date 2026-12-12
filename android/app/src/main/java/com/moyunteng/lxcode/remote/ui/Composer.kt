// 输入区（Composer，固定在对话页底部）。
//
// 逐像素对齐桌面端 Composer.tsx + styles/composer.css（agent-console-v3）：
//  * 整个输入区是一张「白卡」——圆角 14dp、纯白底、1px #e5e5e5 ring + 微投影；
//    聚焦时 ring 变 1.5px 纯黑（150ms 过渡）——这是整个输入区最重要的视觉特征；
//  * 文本区透明无边框（不用 LxTextField）：14sp / 行高 1.5 / 内距 上14 左右16 下6 /
//    min 高 44dp / 自动增高 max 200dp（超过才内部滚动）/ placeholder #8e8ea0 三态文案；
//  * 卡内底部控件行（padding 8/12/10、gap 8、控件全 flex-none 不折行，360dp 宽放不下
//    就横向滚动）：模型药丸（唯一带描边）→ 审批档 ghost 药丸（橙 #c2410c）→
//    16dp 上下文环（>80% 变红，未知「—」）→ 统计胶囊 → 发送钮（30dp 正圆黑底）。
//
// 每个色值/字号/圆角/内距都标注对应的桌面端 CSS 选择器，不自创值。
package com.moyunteng.lxcode.remote.ui

import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Description
import androidx.compose.material.icons.filled.KeyboardArrowDown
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
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.platform.LocalContext
import com.moyunteng.lxcode.design.component.LxIconButton
import com.moyunteng.lxcode.design.motion.LxEnterSpec
import com.moyunteng.lxcode.design.motion.lxAnimateColor
import com.moyunteng.lxcode.design.motion.lxAnimateFloat
import com.moyunteng.lxcode.design.motion.lxEnter
import com.moyunteng.lxcode.design.token.Lx

import com.moyunteng.lxcode.remote.model.EFFORT_IDS
import com.moyunteng.lxcode.remote.model.effortLabel
import com.moyunteng.lxcode.remote.model.findModelByKey
import com.moyunteng.lxcode.remote.model.modelDisplayLabel
import com.moyunteng.lxcode.remote.model.timePillLabel
import kotlin.math.roundToInt

/** 输入卡片 Shape —— 对齐重构原型 `.comp-box { border-radius: 18px }`。 */
internal val ComposerCardShape = RoundedCornerShape(18.dp)

/** 聚焦光环：`0 0 0 3px var(--ring)`——卡外沿 3dp Ring 半透明描边。
 *  颜色在组合期读好传入（DrawScope 里读不了 CompositionLocal）；
 *  画法 = 圆角描边外扩 1.5dp（描边中线即卡外沿 + 1.5dp，等效 CSS box-spread 3px）。 */
internal fun Modifier.drawHalo(alpha: Float, ringColor: androidx.compose.ui.graphics.Color, radius: androidx.compose.ui.unit.Dp): Modifier =
    drawBehind {
        if (alpha <= 0.01f) return@drawBehind
        val spread = 1.5.dp.toPx()
        drawRoundRect(
            color = ringColor.copy(alpha = alpha),
            topLeft = Offset(-spread, -spread),
            size = Size(size.width + spread * 2, size.height + spread * 2),
            cornerRadius = androidx.compose.ui.geometry.CornerRadius(radius.toPx() + spread),
            style = Stroke(width = 3.dp.toPx()),
        )
    }

/** 输入区。
 *
 * @param real 真实后端模式：busy 跟 chat.busy、发送走 chat.send、
 *   停止走 chat.cancel、上下文环/统计胶囊用实测值、模型菜单读 model.list 注册表。
 */
@Composable
fun Composer(state: AppState, real: com.moyunteng.lxcode.remote.net.RealBackend) {
    // ===== 草稿（per-session）=====
    // 初值从 RealBackend 的 per-session map 取——**必须 key(sessionId)**：无 key 的
    // remember 是全局单值，切会话时串内容（实锤 bug：在会话 A 打的字出现在会话 B）。
    // key 变化 = Compose 丢弃旧组合状态、以新会话的草稿重新 remember。
    val sessionId = real.currentSessionId
    var text by remember(sessionId) { mutableStateOf(real.draftOf(sessionId)) }
    // 打字 → 内存记账 + 防抖落库（chat.draft）；初值注入与还原不触发（值相同时
    // onValueChange 不会被调）。跨会话还原已由 key(sessionId) 保证。
    // 注意：这里**不**发"清空"——发送路径显式清草稿（见下），typing 空串也照发
    //（用户删光输入框 = 草稿确实变空，语义成立）。
    val onTextChange: (String) -> Unit = { t ->
        text = t
        real.noteDraft(sessionId, t)
    }
    // 忙闲取本页 busy 与服务端会话投影的并集，确保重连/切回运行中会话时停止按钮立即可用
    val busy = real.busy || (sessionId.isNotEmpty() && real.isSessionRunning(sessionId))

    // ===== 发送缓冲区（⑤，对齐桌面端 send-queue 语义的最小安卓版）=====
    // busy 时提交的消息排队（单条 pending），busy true→false 自动发出；队列条目
    // 可撤销（撤销 = 文本回填输入框）。不做多队列编辑。生命周期 = 应用会话
    // （remember 无存档，与桌面端「页面刷新丢失可接受」同一口径）。
    // 注意与发送钮的分工：busy 态发送钮仍是「停止」（取消本轮），排队的唯一
    // 入口是下方的「排队发送」按钮——两个动作不共用一个控件，语义不冲突。
    // 自动发送的 LaunchedEffect 挂在 sendEffort 定义之后（见下）。
    // **必须 key(sessionId)**：无 key 的 remember 是全局单值，切会话后撤销回填会把
    // A 排队的那条注进 B 的输入框（与上方 text 的 key 同款实锤 bug——文本草稿修了
    // key，这条漏了，2026-12 补）。
    var queuedText by remember(sessionId) { mutableStateOf<String?>(null) }

    // ===== 斜杠命令面板（输入以 / 开头弹出，或点底栏「/ 命令」药丸手动切换）=====
    var slashClosed by remember { mutableStateOf(false) }
    var slashManualOpen by remember { mutableStateOf(false) }
    LaunchedEffect(text) {
        if (!text.startsWith("/") && slashClosed) slashClosed = false
        if (text.isNotEmpty() && !text.startsWith("/")) slashManualOpen = false
    }
    val slashOpen = slashManualOpen || (text.startsWith("/") && !text.contains("\n") && !slashClosed)
    val slashQuery = if (text.startsWith("/")) text.dropWhile { it == '/' } else ""
    val context = LocalContext.current
    fun toast(msg: String) = Toast.makeText(context, msg, Toast.LENGTH_SHORT).show()
    val slashCommands = listOf(
        SlashCmd("new", "开始新对话") {
            real.newSession(onReady = { id -> state.navigate(Route.Thread(id)) })
        },
        SlashCmd("compact", "压缩早期历史（腾出上下文）") {
            real.compact { ok, reason ->
                if (ok) toast("已压缩上下文历史")
                else if (reason.isNotBlank()) toast(reason)
            }
        },
        SlashCmd("cast", "切换到投屏 Tab 查看桌面") { state.navigate(Route.Screen) },
        SlashCmd("agents", "打开 Agent 名单与组装") { toast("请在电脑端管理 Agent 名单与组装") },
        SlashCmd("settings", "打开应用设置") { state.navigate(Route.Settings) },
    )
    // ===== 模型 / 审批档选择状态 =====
    // 审批档是**会话级状态**（后端落库）：真实模式读 RealBackend（chat.history
    // 回读 + approvalChanged 广播维护，切会话即随会话走）。
    // null = 后端没报（老后端/刚切会话还没装载历史）→ 回落「默认」，不猜。
    val approval = real.approval
    // Composer 弹层统一收口成**应用级 bottom sheet 单槽**（2026-12 用户拍板：
    // ComposerSheet 提升为 AppSheet、唯一挂载点在 AppRoot——遮罩盖整个窗口，
    // 其他页面也能用；本组合只写 state.openAppSheet，返回键收口也在 AppRoot）。
    // 「自动执行」两步确认态在 state.appSheetPermConfirming（sheet 挂到应用层后
    // 原局部 remember 提升到 AppState）。

    // 返回键第一层：斜杠面板开着 → 返回先关面板（bottom sheet 的返回收口在
    // AppRoot 的应用级链——本组合不再注册 sheet 相关拦截器）
    LaunchedEffect(slashOpen) {
        state.backInterceptor =
            if (slashOpen) {
                {
                    slashClosed = true
                    slashManualOpen = false
                    true
                }
            } else {
                null
            }
    }
    DisposableEffect(Unit) {
        onDispose { state.backInterceptor = null }
    }
    // 模型注册表来自后端 model.list（RealBackend.modelGroups）。**选中态取当前会话
    // 的模型**（activeModelId = 会话选择 → 回落全局 default 角色）——不是全局
    // default 角色：拿它当选中态正是「一个会话切模型所有会话跟着变」那个 bug。
    // effortOptions = 当前模型支持的档位；当前档位不在其中时回落到最后一档
    val currentModel = findModelByKey(real.allModels, real.activeModelId)
    val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
    // 会话本轮的 effort（内存视图，不落盘）：协议里 effort 只是 chat.send 的
    // 请求级参数（后端没有会话级 effort 方法、chat.history 不回它——远端无
    // 读写通道），所以本地只在**发送时**把当前视图带上，不发明持久化语义。
    // 视图在 state.composerEffort（sheet body 挂到应用层后原局部 remember 提升）；
    // App 重启回落模型默认（与「远端化」原则一致——连接信息之外不持久化业务状态）。
    val effort = state.composerEffort
    val effortId = if (effort in effortOptions) effort else effortOptions.lastOrNull() ?: ""
    // 发送携带的档位：模型不支持 effort 时空串（不带键——对非推理端点传参会 400）
    val sendEffort = if (effortOptions.isNotEmpty()) effortId else ""
    // 自动发送（⑤）：busy true→false 边界发出队首（对齐 send-queue.ts 的
    // autoSendPick——取消/错误/正常收尾都翻 busy=false，排队的消息照发）。
    // 挂在 sendEffort 定义之后：闭包捕获当前视图的 effort，发出时带上。
    LaunchedEffect(busy) {
        if (!busy && queuedText != null) {
            val t = queuedText!!
            queuedText = null
            if (t.isNotBlank()) real.send(t, sendEffort)
        }
    }
    // 药丸灰字「· 中度」——模型不支持 effort 时整个不显示
    val effortDim = if (effortOptions.isNotEmpty()) {
        val lbl = when (effortId) {
            "minimal" -> "极速"
            "low" -> "轻度"
            "medium" -> "中度"
            "high" -> "深度"
            else -> effortLabel(effortId)
        }
        " · $lbl"
    } else null
    // 档位名对齐重构原型
    val approvalLabel = when (approval) {
        "auto" -> "自动执行"
        "strict" -> "严格审批"
        else -> "高危确认"
    }

    // ===== 附件（图片/文件上传；对齐桌面端 Composer 的 att-preview 区）=====
    // 图片走 PickVisualMedia（Photo Picker，免存储权限）、文件走 OpenDocument
    //（SAF，免权限）；mime 由系统解析。base64 读入暂存（手机与后端不同机，
    // path 形态不适用），随下一条消息发送。
    val imagePicker = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(maxItems = 4)) { uris ->
        if (uris.isNotEmpty()) {
            real.addPendingImages(
                uris.map { uri ->
                    val mime = context.contentResolver.getType(uri) ?: "image/jpeg"
                    uri to mime
                },
            )
        }
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) real.addPendingFiles(uris)
    }

    Column(
        Modifier
            .fillMaxWidth()
            // 卡片下方留 14dp 空隙（桌面端 .composer-zone 的 padding-bottom 18px 的近邻档），
            // scrim 渐变一并盖住这段
            .padding(bottom = 14.dp),
    ) {
        // 斜杠命令面板（输入 / 弹出，位于输入卡上方；照桌面端 composer.css .slash-palette：
        // 白卡 / 1px --border-strong / 圆角 12 / padding 5 / 条目名+描述 / pop-in 160ms）
        if (slashOpen) {
            SlashPalette(
                query = slashQuery,
                commands = slashCommands,
                onPick = { cmd ->
                    slashManualOpen = false
                    if (text.startsWith("/")) onTextChange("")
                    cmd.action()
                },
            )
        }

        // ===== 附件预览区（原型 `.atts`：卡内、文本行上方、gap 8、底 padding 8）=====
        // 图片 = 76×56 缩略图（r12）+ 右上**外角** 18dp 移除钮（负偏移出血）；
        // 文件 = 240×64 卡。预览区顶部多留 5dp 给移除钮出血。
        if (real.pendingImages.isNotEmpty() || real.pendingFiles.isNotEmpty() || real.attachNotice != null) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, top = 17.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                real.attachNotice?.let { notice ->
                    Text(
                        text = notice,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                        color = Lx.colors.FgMuted,
                    )
                }
                if (real.pendingImages.isNotEmpty()) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        real.pendingImages.forEach { im ->
                            PendingImageThumb(
                                image = im,
                                urlOf = { real.attachmentURL(it) },
                                onRemove = { real.removePendingImage(im.id) },
                            )
                        }
                    }
                }
                if (real.pendingFiles.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        real.pendingFiles.forEach { f ->
                            PendingFileCard(
                                name = f.name,
                                sub = fileSub(f.size, f.mime),
                                onRemove = { real.removePendingFile(f.id) },
                            )
                        }
                    }
                }
            }
        }

        // ===== 白卡 =====
        val input = remember { MutableInteractionSource() }
        val focused by input.collectIsFocusedAsState()
        // 聚焦环（原型 `.inputcard:focus-within`：`border-color: var(--fg3)` +
        // `box-shadow: 0 0 0 3px var(--ring)` 光环）——180ms 过渡。
        // 光环 = 外圈 3dp 半透明 Ring（drawBehind 画在卡外沿，border 内圈不变）。
        val ringColor by lxAnimateColor(
            target = if (focused) Lx.colors.Accent else Lx.colors.BorderStrong,
            durationMillis = 180,
        )
        val haloAlpha by animateFloatAsState(
            targetValue = if (focused) 0.18f else 0f,
            animationSpec = tween(180),
            label = "composer-halo",
        )
        val haloColor = Lx.colors.Ring
        Column(
            Modifier
                .fillMaxWidth()
                .drawHalo(haloAlpha, haloColor, 18.dp)
                .shadow(
                    elevation = 3.dp,
                    shape = ComposerCardShape,
                    clip = false,
                    spotColor = Lx.shadow.Card.copy(alpha = 0.06f),
                )
                .clip(ComposerCardShape)
                .background(Lx.colors.Surface)
                .border(width = 1.dp, color = ringColor, shape = ComposerCardShape)
                .padding(start = 12.dp, end = 10.dp, top = 8.dp, bottom = 8.dp),
        ) {
            // ===== 第 1 行（.comp-top）：透明输入框 + 右侧发送/停止方块钮 =====
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Bottom,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                ComposerTextField(
                    value = text,
                    onValueChange = onTextChange,
                    busy = busy,
                    interactionSource = input,
                    modifier = Modifier.weight(1f),
                )
                if (busy) {
                    val canQueue = text.trim().isNotEmpty() && !text.startsWith("/") && queuedText == null
                    Text(
                        text = "排队",
                        style = TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 11.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = if (canQueue) Lx.colors.Fg else Lx.colors.FgFaint,
                        modifier = Modifier
                            .padding(bottom = 6.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .background(Lx.colors.BorderSoft)
                            .clickable(
                                enabled = canQueue,
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                            ) {
                                queuedText = text.trim()
                                onTextChange("")
                            }
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                    )
                }
                SendButton(
                    busy = busy,
                    enabled = (text.trim().isNotEmpty() && !text.startsWith("/")) ||
                        real.pendingImages.isNotEmpty() ||
                        real.pendingFiles.isNotEmpty(),
                    onClick = {
                        if (busy) {
                            real.cancel { ok, msg ->
                                if (ok) toast("已发送停止指令")
                                else toast("停止失败${if (msg.isNotBlank()) "：$msg" else ""}")
                            }
                        } else {
                            real.send(text, sendEffort)
                            text = ""
                            real.clearDraftNow(sessionId)
                        }
                    },
                )
            }

            // ===== 第 2 行（.comp-bar）：细分隔线 + 横向可滚拇指热区胶囊 =====
            Box(
                Modifier
                    .padding(top = 8.dp, bottom = 7.dp)
                    .fillMaxWidth()
                    .size(height = 1.dp, width = 1.dp)
                    .background(Lx.colors.Border),
            )
            Row(
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                // 图片 / 文件附件入口
                ComposerBarPill(
                    icon = com.moyunteng.lxcode.design.token.LxIcons.Plus,
                    label = "图片",
                    onClick = {
                        imagePicker.launch(
                            androidx.activity.result.PickVisualMediaRequest(
                                ActivityResultContracts.PickVisualMedia.ImageOnly,
                            ),
                        )
                    },
                )
                ComposerBarPill(
                    icon = Icons.Filled.Description,
                    label = "文件",
                    onClick = { filePicker.launch(arrayOf("*/*")) },
                )
                // 「/ 命令」快捷开关
                ComposerBarPill(
                    icon = com.moyunteng.lxcode.design.token.LxIcons.Slash,
                    label = "命令",
                    active = slashOpen,
                    onClick = { slashManualOpen = !slashOpen },
                )
                // 合并「模型 · 思考力度」胶囊（点开统一 Model+Effort BottomSheet）
                val modelName = modelDisplayLabel(real.allModels, real.activeModelId)
                ComposerBarPill(
                    label = modelName + (effortDim ?: ""),
                    trailingChevron = true,
                    active = state.appSheet == AppSheet.Model,
                    onClick = {
                        if (state.appSheet == AppSheet.Model) state.closeAppSheet()
                        else state.openAppSheet(AppSheet.Model)
                    },
                )
                // 审批档胶囊（auto 态琥珀警示）
                ComposerBarPill(
                    icon = com.moyunteng.lxcode.design.token.LxIcons.Shield,
                    label = approvalLabel,
                    warn = approval == "auto",
                    active = state.appSheet == AppSheet.Approval,
                    onClick = {
                        if (state.appSheet == AppSheet.Approval) state.closeAppSheet()
                        else state.openAppSheet(AppSheet.Approval)
                    },
                )
                // 上下文百分比胶囊（mono）
                ComposerContextPill(
                    usage = real.contextUsage,
                    onClick = { state.openAppSheet(AppSheet.Context) },
                )
                StatsCapsule(real.sessionStats)
            }
        }

        // ===== 排队条（⑤）：busy 时有排队消息才显示——「已排队，完成后自动发送」
        // + 撤销（文本回填输入框）。单条队列，不做编辑。
        queuedText?.let { q ->
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, top = 4.dp)
                    .clip(ComposerCardShape)
                    .background(Lx.colors.Surface)
                    .border(1.dp, Lx.colors.BorderStrong, ComposerCardShape)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = "已排队，完成后自动发送：$q",
                    style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                    color = Lx.colors.FgMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = "撤销",
                    style = TextStyle(
                        fontFamily = Lx.type.Sans,
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                    ),
                    color = Lx.colors.Fg,
                    modifier = Modifier.clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                    ) {
                        queuedText = null
                        onTextChange(q) // 撤销 = 取出回填输入框（对齐桌面端 handleQueueEdit）
                    },
                )
            }
        }
    }

    // （Composer 弹层已提升为应用级 bottom sheet——AppSheetHost 在 AppRoot 唯一挂载，
    // 遮罩盖整个窗口；本组合只负责药丸的 open/close 写口。）
}

/**
 * 文本输入区 —— 透明无边框（composer.css `.pi textarea.piInput`）：
 * 14sp / 行高 1.5 / 内距 上14 左右16 下6 / min 高 44dp / 自动增高 max 200dp
 * （到上限才内部滚动）/ 颜色 #0d0d0d / placeholder #8e8ea0 三态文案。
 */
@Composable
internal fun ComposerTextField(
    value: String,
    onValueChange: (String) -> Unit,
    busy: Boolean,
    interactionSource: MutableInteractionSource,
    modifier: Modifier = Modifier,
) {
    val placeholder = when {
        busy -> "Agent 执行中… 输入可排队发送"
        else -> "输入指令，或键入 / 调用命令…"
    }
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = modifier
            .heightIn(min = 34.dp, max = 120.dp)
            .verticalScroll(rememberScrollState())
            .padding(vertical = 6.dp),
        textStyle = TextStyle(
            fontFamily = Lx.type.Sans,
            fontSize = 13.5.sp,
            lineHeight = 20.sp,
            color = Lx.colors.Fg,
        ),
        cursorBrush = SolidColor(Lx.colors.Accent),
        interactionSource = interactionSource,
        decorationBox = { inner ->
            Box(Modifier.fillMaxWidth()) {
                if (value.isEmpty()) {
                    Text(
                        text = placeholder,
                        style = TextStyle(
                            fontFamily = Lx.type.Sans,
                            fontSize = 13.5.sp,
                            lineHeight = 20.sp,
                            color = Lx.colors.FgFaint,
                        ),
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                inner()
            }
        },
    )
}

/** 底部控制条胶囊（对齐重构原型 .cb-pill）。 */
@Composable
internal fun ComposerBarPill(
    label: String,
    onClick: () -> Unit,
    icon: androidx.compose.ui.graphics.vector.ImageVector? = null,
    trailingChevron: Boolean = false,
    warn: Boolean = false,
    active: Boolean = false,
) {
    val bg = when {
        warn -> Lx.colors.AmberSoft
        active -> Lx.colors.AccentSoft
        else -> Lx.colors.Bg
    }
    val borderColor = when {
        warn -> Lx.colors.Amber.copy(alpha = 0.35f)
        active -> Lx.colors.BorderStrong
        else -> Lx.colors.Border
    }
    val fg = when {
        warn -> Lx.colors.AmberInk
        active -> Lx.colors.Fg
        else -> Lx.colors.FgMuted
    }
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(bg)
            .border(1.dp, borderColor, Lx.radius.PillShape)
            .clickable(onClick = onClick)
            .padding(horizontal = 9.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (icon != null) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = fg,
                modifier = Modifier.size(12.dp),
            )
        }
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
        )
        if (trailingChevron) {
            Icon(
                imageVector = com.moyunteng.lxcode.design.token.LxIcons.ChevronDown,
                contentDescription = null,
                tint = Lx.colors.FgFaint,
                modifier = Modifier.size(11.dp),
            )
        }
    }
}

/** 上下文占用百分比胶囊（对齐原型 .cb-pill mono 百分比，>80% 红字警示）。 */
@Composable
internal fun ComposerContextPill(
    usage: com.moyunteng.lxcode.remote.model.ContextUsage?,
    onClick: () -> Unit,
) {
    val known = (usage?.window ?: 0) > 0
    val pct = if (!known) 0 else ((usage!!.used.toFloat() / usage.window).coerceIn(0f, 1f) * 100f).roundToInt()
    val high = known && pct >= 80
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(if (high) Lx.colors.DangerSoft else Lx.colors.Bg)
            .border(1.dp, if (high) Lx.colors.Danger.copy(alpha = 0.35f) else Lx.colors.Border, Lx.radius.PillShape)
            .clickable(onClick = onClick)
            .padding(horizontal = 9.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(
            text = if (known) "$pct%" else "—",
            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
            color = if (high) Lx.colors.Danger else Lx.colors.FgMuted,
        )
    }
}

/**
 * 上下文占用环 —— 16dp 自绘 Canvas（桌面端 ContextIndicator 的 SVG 环：
 * viewBox 20 / r=8 / 线宽 2.5 / 圆头，从 12 点方向顺时针）。
 * 轨道 #e5e5e5、进度弧正常 #6e6e80、>80% 变 #e02e2a；右侧 10sp mono 百分比；
 * 窗口未知显示「—」。[onClick] 非空 = 整个 chip 可点（P2：打开上下文明细 sheet）。
 */
@Composable
internal fun ContextRing(
    usage: com.moyunteng.lxcode.remote.model.ContextUsage?,
    onClick: (() -> Unit)? = null,
) {
    val known = (usage?.window ?: 0) > 0
    val target = if (!known) 0f else (usage!!.used.toFloat() / usage.window).coerceIn(0f, 1f)
    // 环读数变化 220ms 动画过渡（桌面端 ContextIndicator 的环不瞬跳）
    val pct by lxAnimateFloat(target = target)
    val track = Lx.colors.BorderStrong // #e5e5e5
    // >80% 变红（#e02e2a = --danger），否则 #6e6e80 = --fg-muted
    val ink = if (target > 0.8f) Lx.colors.Danger else Lx.colors.FgMuted
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = if (onClick != null) {
            Modifier
                .clip(Lx.radius.PillShape)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onClick,
                )
                .padding(horizontal = 2.dp, vertical = 2.dp)
        } else {
            Modifier
        },
    ) {
        Box(Modifier.size(16.dp), contentAlignment = Alignment.Center) {
            Canvas(Modifier.size(16.dp)) {
                // viewBox 20 / r 8 / stroke 2.5 → 16dp 下 stroke = 2dp
                val stroke = 2.5f * (size.width / 20f)
                val inset = stroke / 2f
                val arcSize = Size(size.width - stroke, size.height - stroke)
                drawArc(
                    color = track,
                    startAngle = -90f,
                    sweepAngle = 360f,
                    useCenter = false,
                    topLeft = Offset(inset, inset),
                    size = arcSize,
                    style = Stroke(width = stroke, cap = StrokeCap.Round),
                )
                drawArc(
                    color = ink,
                    startAngle = -90f,
                    sweepAngle = 360f * pct,
                    useCenter = false,
                    topLeft = Offset(inset, inset),
                    size = arcSize,
                    style = Stroke(width = stroke, cap = StrokeCap.Round),
                )
            }
        }
        Text(
            text = if (known) "${(pct * 100).roundToInt()}%" else "—",
            style = TextStyle(fontFamily = Lx.type.Mono, fontSize = 10.sp, color = Lx.colors.FgFaint),
        )
    }
}

/** 会话统计胶囊 —— ghost 药丸（.stats-pill：11sp、#8e8ea0、tabular-nums；步数 0 整个胶囊不渲染）。 */
@Composable
internal fun StatsCapsule(stats: com.moyunteng.lxcode.remote.model.SessionStats?) {
    if (stats == null || stats.steps <= 0) return
    Text(
        text = stats.timePillLabel(), // 「N 轮 · M 步 · X.X tok/s」，缺哪段省哪段
        style = TextStyle(
            fontFamily = Lx.type.Sans,
            fontSize = 11.sp,
            color = Lx.colors.FgFaint,
            fontFeatureSettings = "tnum", // tabular-nums
        ),
        maxLines = 1,
        modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp),
    )
}

/**
 * 发送 / 停止按钮 —— 34dp 圆角方块（r12，对齐重构原型 .send-fab）：
 * 就绪态 Accent 底 + AccentInk 箭头；busy 态 DangerSoft 底 + Danger 方块。
 */
@Composable
internal fun SendButton(busy: Boolean, enabled: Boolean, onClick: () -> Unit) {
    val clickable = busy || enabled
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val scale by animateFloatAsState(
        targetValue = if (pressed && clickable) 0.90f else 1f,
        animationSpec = tween(120),
        label = "send-press-scale",
    )
    val alpha by animateFloatAsState(
        targetValue = if (clickable) 1f else 0.35f,
        animationSpec = tween(120),
        label = "send-alpha",
    )
    val shape = RoundedCornerShape(12.dp)
    Box(
        Modifier
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                this.alpha = alpha
            }
            .semantics { contentDescription = if (busy) "停止生成" else "发送" }
            .size(34.dp)
            .clip(shape)
            .background(if (busy) Lx.colors.DangerSoft else Lx.colors.Accent)
            .clickable(
                enabled = clickable,
                interactionSource = interaction,
                indication = null,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (busy) {
            Box(
                Modifier
                    .size(11.dp)
                    .clip(RoundedCornerShape(2.5.dp))
                    .background(Lx.colors.Danger),
            )
        } else {
            Icon(
                imageVector = com.moyunteng.lxcode.design.token.LxIcons.ArrowUp,
                contentDescription = null,
                tint = Lx.colors.AccentInk,
                modifier = Modifier.size(16.dp),
            )
        }
    }
}

// ===== 斜杠命令面板（桌面端 SlashPalette.tsx / composer.css .slash-palette）=====

/** effort ghost 药丸 —— 原型 `.cpill`（无边框 ghost、11sp/600、--fg2 + 下 chevron）。 */
@Composable
internal fun ComposerGhostPill(label: String, onClick: () -> Unit) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg by lxAnimateColor(target = if (pressed) Lx.colors.BorderSoft else Color.Transparent)
    Row(
        Modifier
            .clip(Lx.radius.PillShape)
            .background(bg)
            .clickable(interactionSource = interaction, indication = null, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(
            text = label,
            style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.sp, color = Lx.colors.FgMuted),
        )
        Icon(
            imageVector = Icons.Filled.KeyboardArrowDown,
            contentDescription = null,
            tint = Lx.colors.FgFaint,
            modifier = Modifier.size(10.dp),
        )
    }
}

/** 斜杠命令（桌面端 SlashCommand：name 不含 /；desc 一句话描述）。 */
private data class SlashCmd(val name: String, val desc: String, val action: () -> Unit)

/** 面板 Shape —— composer.css `.slash-palette { border-radius: 12px }`。 */
private val SlashPaletteShape = RoundedCornerShape(12.dp)

/**
 * 斜杠命令面板 —— composer.css `.slash-palette`：白卡、1px --border-strong、圆角 12、
 * 菜单级阴影；条目 `.cmd-item`（padding 8/10、圆角 8、命令名 12sp/600 mono + 描述
 * 11.5sp 灰）；`.cmd-list` padding 5、max-height 264。入场 pop-in 160ms。
 * 输入 / 前缀弹出，前缀过滤（name 或 desc 包含关键字，对齐桌面端 matches）；
 * 触摸设备没有键盘导航：点按条目执行（桌面端的 ↑↓/Enter/Esc 提示行不照抄）。
 */
@Composable
private fun SlashPalette(
    query: String,
    commands: List<SlashCmd>,
    onPick: (SlashCmd) -> Unit,
) {
    val matches = remember(query, commands) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) commands
        else commands.filter { it.name.contains(q) || it.desc.lowercase().contains(q) }
    }
    Column(
        Modifier
            .fillMaxWidth()
            // bottom: calc(100% + 8px) 的近邻档（面板贴输入卡上方留 8dp）
            .padding(bottom = 8.dp)
            .shadow(
                elevation = 12.dp,
                shape = SlashPaletteShape,
                clip = false,
                ambientColor = Lx.shadow.Float.copy(alpha = 0.14f),
                spotColor = Lx.shadow.Float.copy(alpha = 0.08f),
            )
            .clip(SlashPaletteShape)
            .background(Lx.colors.Surface)
            .border(1.dp, Lx.colors.BorderStrong, SlashPaletteShape)
            .padding(5.dp)
            .lxEnter(spec = LxEnterSpec.PopIn),
        verticalArrangement = Arrangement.spacedBy(1.dp),
    ) {
        if (matches.isEmpty()) {
            // `.cmd-empty`：padding 14/12、12sp、#8e8ea0
            Text(
                text = "没有匹配「${query.trim()}」的命令",
                style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 12.sp),
                color = Lx.colors.FgFaint,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 14.dp),
            )
        } else {
            matches.forEach { cmd ->
                val interaction = remember { MutableInteractionSource() }
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(8.dp))
                        .clickable(interactionSource = interaction, indication = null) { onPick(cmd) }
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text(
                        text = "/${cmd.name}",
                        style = TextStyle(
                            fontFamily = Lx.type.Mono,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = Lx.colors.Fg,
                        modifier = Modifier.defaultMinSize(minWidth = 88.dp),
                    )
                    Text(
                        text = cmd.desc,
                        style = TextStyle(fontFamily = Lx.type.Sans, fontSize = 11.5.sp),
                        color = Lx.colors.FgFaint,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}
