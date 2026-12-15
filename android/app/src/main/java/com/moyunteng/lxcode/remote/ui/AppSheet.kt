// 应用级 bottom sheet 的宿主（AppSheetHost）—— AppRoot 最外层唯一挂载点的渲染体。
//
// 内容按 AppSheet 分发，全部是纯参数化的 LxSheetBodies（ModelSheetBody/EffortSheetBody/
// ApprovalSheetBody/ContextSheetBody）+ 各域的 onPick 收口（写后关 sheet）。标题/副标题
// 逐项继承原 Composer/AssistantComposer 两处 when 的文案（Sheet 语义注不丢）。
//
// 职责边界：本宿主只渲染与收口，不持业务状态——effort 视图与「自动执行」两步确认态
// 在 AppState（appSheetEffort 提升处），数据源直读 state.real（真实后端对象替换时
// 重组自动跟随，与页面取数同一口径）。
package com.moyunteng.lxcode.remote.ui

import androidx.compose.runtime.Composable
import com.moyunteng.lxcode.remote.model.EFFORT_IDS
import com.moyunteng.lxcode.remote.model.findModelByKey

private fun sheetTitle(kind: AppSheet, state: AppState): String = when (kind) {
    AppSheet.Model, AppSheet.AssistantModel -> "模型与思考力度"
    AppSheet.SettingsModel -> "选择默认模型"
    AppSheet.Effort, AppSheet.AssistantEffort -> "思考力度"
    AppSheet.Approval, AppSheet.AssistantApproval -> "工具审批档"
    AppSheet.Context, AppSheet.AssistantContext -> "上下文占用详情"
    AppSheet.AssistantSessions -> "助手对话（${state.real.asst.sessions.size}）"
    AppSheet.ProjectPicker -> "切换项目（${state.real.projects.size + if (state.realLooseSessionCount() > 0) 1 else 0}）"
    AppSheet.SessionActions -> state.actionSheetSession?.title ?: "会话操作"
}

private fun sheetSubtitle(kind: AppSheet): String? = when (kind) {
    AppSheet.Model -> "仅本会话生效"
    AppSheet.Effort -> "仅声明推理能力的模型生效"
    AppSheet.Approval -> "会话级实时状态，当轮生效"
    AppSheet.AssistantModel -> "助手域会话模型与思考力度"
    AppSheet.AssistantEffort -> "assistant.send effort"
    AppSheet.AssistantApproval -> "助手域实时审批档"
    AppSheet.AssistantSessions -> "切换历史对话，长按或点右侧菜单可重命名与归档"
    AppSheet.SettingsModel -> "全局 default 角色（新会话的默认模型）"
    else -> null
}

/** 切模型后 effort 本地视图的回落（原 Composer/AssistantComposer 同款逻辑）：
 *  当前档在新模型上不存在 → 回落「中」，否则首档；模型不支持 effort 不动。 */
private fun effortFallback(effort: String, supported: List<String>): String =
    if (supported.isNotEmpty() && effort !in supported) {
        if ("medium" in supported) "medium" else supported.first()
    } else {
        effort
    }

private fun effortShortZh(id: String): String = when (id) {
    "minimal" -> "极速"
    "low" -> "轻度"
    "medium" -> "中度"
    "high" -> "深度"
    else -> id
}

/** 应用级 sheet 宿主（AppRoot 唯一挂载点调用；appSheet == null 时不组合内容）。 */
@Composable
fun AppSheetHost(state: AppState) {
    val kind = state.appSheet ?: return
    val real = state.real
    val asst = real.asst
    val contextKind = kind
    LxBottomSheet(
        visible = true,
        onDismiss = { state.closeAppSheet() },
        title = sheetTitle(contextKind, state),
        subtitle = sheetSubtitle(contextKind),
    ) {
        when (contextKind) {
            // ===== 主域（chat.* 语义）=====
            AppSheet.Model -> {
                val currentModel = findModelByKey(real.allModels, real.activeModelId)
                val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                val curEffort = real.sessionEffort
                val effortId = if (curEffort in effortOptions) {
                    curEffort
                } else {
                    effortOptions.lastOrNull() ?: ""
                }
                ModelSheetBody(
                    groups = real.modelGroups,
                    currentModelId = currentModel?.id ?: real.activeModelId,
                    effortOptions = effortOptions,
                    currentEffort = effortId,
                    onPickEffort = { id ->
                        real.changeSessionEffort(id)
                        state.showToast("思考力度已切换为 ${effortShortZh(id)}")
                    },
                    onPick = { id ->
                        val m = findModelByKey(real.allModels, id)
                        val supported = m?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                        val nextEffort = effortFallback(curEffort, supported)
                        if (nextEffort != curEffort) real.changeSessionEffort(nextEffort)
                        real.changeSessionModel(id) { ok, msg ->
                            if (!ok) state.showToast("切换模型失败${if (msg.isNotBlank()) "：$msg" else ""}")
                        }
                        state.closeAppSheet()
                    },
                )
            }
            AppSheet.Effort -> {
                val currentModel = findModelByKey(real.allModels, real.activeModelId)
                val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                val curEffort = real.sessionEffort
                val effortId = if (curEffort in effortOptions) {
                    curEffort
                } else {
                    effortOptions.lastOrNull() ?: ""
                }
                EffortSheetBody(
                    effortOptions = effortOptions,
                    currentEffort = effortId,
                    onPick = { id ->
                        real.changeSessionEffort(id)
                        state.showToast("思考力度已切换为 ${effortShortZh(id)}")
                        state.closeAppSheet()
                    },
                )
            }
            AppSheet.Approval -> ApprovalSheetBody(
                current = real.approval ?: "confirm",
                confirming = state.appSheetPermConfirming,
                onPick = { id ->
                    if (id == "auto" && real.approval != "auto") {
                        if (!state.appSheetPermConfirming) {
                            state.appSheetPermConfirming = true
                            return@ApprovalSheetBody
                        }
                    }
                    state.appSheetPermConfirming = false
                    real.changeApproval(id)
                    state.closeAppSheet()
                },
            )
            AppSheet.Context -> ContextSheetBody(
                usage = real.contextUsage,
                compacting = real.compacting,
                onCompact = {
                    state.closeAppSheet()
                    real.compact { ok, reason ->
                        if (ok) state.showToast("上下文历史已压缩")
                        else if (reason.isNotBlank()) state.showToast(reason)
                    }
                },
            )

            // ===== 助手域（assistant.* 语义）=====
            AppSheet.AssistantModel -> {
                val asstModelId = asst.pickedModelId.ifBlank { real.defaultModelId }
                val currentModel = findModelByKey(real.allModels, asstModelId)
                val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                val curEffort = asst.sessionEffort
                val effortId = if (curEffort in effortOptions) {
                    curEffort
                } else {
                    effortOptions.lastOrNull() ?: ""
                }
                ModelSheetBody(
                    groups = real.modelGroups,
                    currentModelId = currentModel?.id ?: asstModelId,
                    effortOptions = effortOptions,
                    currentEffort = effortId,
                    onPickEffort = { id ->
                        real.changeAssistantEffort(id)
                        state.showToast("助手思考力度已切换为 ${effortShortZh(id)}")
                    },
                    onPick = { id ->
                        val m = findModelByKey(real.allModels, id)
                        val supported = m?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                        val nextEffort = effortFallback(curEffort, supported)
                        if (nextEffort != curEffort) real.changeAssistantEffort(nextEffort)
                        real.changeAssistantModel(id) { ok, msg ->
                            if (!ok) state.showToast("切换模型失败${if (msg.isNotBlank()) "：$msg" else ""}")
                        }
                        state.closeAppSheet()
                    },
                )
            }
            AppSheet.AssistantEffort -> {
                val asstModelId = asst.pickedModelId.ifBlank { real.defaultModelId }
                val currentModel = findModelByKey(real.allModels, asstModelId)
                val effortOptions = currentModel?.efforts?.filter { it in EFFORT_IDS } ?: emptyList()
                val curEffort = asst.sessionEffort
                val effortId = if (curEffort in effortOptions) {
                    curEffort
                } else {
                    effortOptions.lastOrNull() ?: ""
                }
                EffortSheetBody(
                    effortOptions = effortOptions,
                    currentEffort = effortId,
                    onPick = { id ->
                        real.changeAssistantEffort(id)
                        state.showToast("助手思考力度已切换为 ${effortShortZh(id)}")
                        state.closeAppSheet()
                    },
                )
            }
            AppSheet.AssistantApproval -> ApprovalSheetBody(
                current = asst.approval ?: "confirm",
                confirming = state.appSheetPermConfirming,
                onPick = { id ->
                    if (id == "auto" && asst.approval != "auto") {
                        if (!state.appSheetPermConfirming) {
                            state.appSheetPermConfirming = true
                            return@ApprovalSheetBody
                        }
                    }
                    state.appSheetPermConfirming = false
                    real.changeAssistantApproval(id)
                    state.closeAppSheet()
                },
            )
            AppSheet.AssistantContext -> ContextSheetBody(
                usage = asst.contextUsage,
                onCompact = {
                    state.closeAppSheet()
                    real.assistantCompact()
                },
                compacting = asst.compacting,
            )
            AppSheet.AssistantSessions -> AssistantSessionsSheetBody(state)

            // ===== 设置页「默认模型」（role.set · 全局 default 角色）=====
            AppSheet.SettingsModel -> ModelSheetBody(
                groups = real.modelGroups,
                currentModelId = real.defaultModelId,
                onPick = { id ->
                    real.setDefaultModel(id) { ok, msg ->
                        if (!ok) state.showToast("设置默认模型失败${if (msg.isNotBlank()) "：$msg" else ""}")
                    }
                    state.closeAppSheet()
                },
            )

            // ===== 会话页：项目选择器 / 会话操作 =====
            AppSheet.ProjectPicker -> ProjectPickerSheetBody(state)
            AppSheet.SessionActions -> state.actionSheetSession?.let { sess ->
                SessionActionsSheetBody(state, sess)
            }
        }
    }
}
