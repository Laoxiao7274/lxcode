// 连接条目持久化 —— SharedPreferences 存 JSON 数组（连接管理 = 真实连接的落地）。
//
// 存什么：连接列表（含本机条目）+ 当前连接 id。字段 addr/token/name 逐条落盘，
// App 重启后连接列表原样恢复——「扫码/表单保存的连接」是持久存档，不是一次性草稿。
//
// 选型：SharedPreferences 而非 DataStore——数据就一个 key 列表（<1KB）、读写频率
// 极低（增删改连接时写一次），引 DataStore + coroutines 是杀鸡用牛刀。
// 敏感性：token 是后端访问凭证，SharedPreferences 私有目录（MODE_PRIVATE），
// 与桌面端把 remote.json 放用户配置目录同级敏感度；不落明文日志。
package com.moyunteng.lxcode.remote

import android.content.Context
import android.content.SharedPreferences
import android.util.Log
import com.moyunteng.lxcode.design.token.LxTemp
import com.moyunteng.lxcode.design.token.LxVariant
import com.moyunteng.lxcode.remote.model.BackendConn
import org.json.JSONArray
import org.json.JSONObject

class ConnStore(context: Context) {

    private val prefs: SharedPreferences =
        context.getSharedPreferences("lxcode_connections", Context.MODE_PRIVATE)

    /** 读连接列表；没有任何存档返回 null（调用方决定 DEBUG 种子 / release 最小集）。 */
    fun loadConns(): List<BackendConn>? {
        val raw = prefs.getString(KEY_CONNS, null) ?: return null
        return try {
            val arr = JSONArray(raw)
            (0 until arr.length()).map { i ->
                val o = arr.getJSONObject(i)
                BackendConn(
                    id = o.optString("id"),
                    name = o.optString("name"),
                    addr = o.optString("addr"),
                    token = o.optString("token"),
                    local = o.optBoolean("local"),
                )
            }.filter { it.id.isNotEmpty() }
        } catch (e: Exception) {
            // 存档损坏不崩：当没有存档处理（回到种子列表），下次保存会覆盖坏档
            Log.w(TAG, "连接存档解析失败，回到种子列表: $e")
            null
        }
    }

    fun saveConns(conns: List<BackendConn>) {
        val arr = JSONArray()
        conns.forEach { c ->
            arr.put(
                JSONObject()
                    .put("id", c.id)
                    .put("name", c.name)
                    .put("addr", c.addr)
                    .put("token", c.token)
                    .put("local", c.local),
            )
        }
        prefs.edit().putString(KEY_CONNS, arr.toString()).apply()
    }

    /**
     * 连接草稿（引导态/表单里**尚未保存为连接条目**的输入：地址/Token/名称）。
     *
     * 与 [loadConns] 的已保存列表刻意分开：用户没点「保存」前重启不该丢输入——
     * 「真实后端」开关的手填地址与手动添加表单都从这里预填上次输入。
     * 仍属「连接设备信息」范畴（addr/token/name），同一个 prefs 文件，不落明文日志。
     */
    data class Draft(val addr: String, val token: String, val name: String)

    /** 读连接草稿；没有存档返回 null（调用方回各自默认值）。 */
    fun loadDraft(): Draft? {
        val raw = prefs.getString(KEY_DRAFT, null) ?: return null
        return try {
            val o = JSONObject(raw)
            Draft(o.optString("addr"), o.optString("token"), o.optString("name"))
        } catch (e: Exception) {
            Log.w(TAG, "连接草稿解析失败，当作没有草稿: $e")
            null
        }
    }

    fun saveDraft(addr: String, token: String, name: String) {
        val o = JSONObject().put("addr", addr).put("token", token).put("name", name)
        prefs.edit().putString(KEY_DRAFT, o.toString()).apply()
    }

    /** 读当前连接 id；没有存档返回 null。 */
    fun loadActiveId(): String? = prefs.getString(KEY_ACTIVE, null)

    fun saveActiveId(id: String) {
        prefs.edit().putString(KEY_ACTIVE, id).apply()
    }

    /**
     * 投屏页的记忆（0.3.30 拍板：入口点击 = 直接开始）：
     *  * [hasCast] —— 用户**成功投屏过至少一次**。连接页「投屏」入口据此分流：
     *    投过 = 直接按记忆的 monitor/quality 发 screen.start 进观看态（少一步）；
     *    没投过 = 落设置页先选显示器/清晰度。运行期由投屏成功路径置 true，
     *    不提供清除——分流只负责「老用户少一步」，想换参数走悬浮球菜单。
     *  * [monitor]/[quality] —— 上次的选择（quality 空 = 尚无记忆，用默认 medium）。
     */
    data class ScreenPick(val hasCast: Boolean, val monitor: Int, val quality: String, val fps: Int = 30)

    fun loadScreenPick(): ScreenPick {
        if (!prefs.getBoolean(KEY_SCREEN_CASTED, false)) return ScreenPick(false, 0, "")
        return ScreenPick(
            hasCast = true,
            monitor = prefs.getInt(KEY_SCREEN_MONITOR, 0),
            quality = prefs.getString(KEY_SCREEN_QUALITY, "").orEmpty(),
            fps = if (prefs.contains(KEY_SCREEN_FPS)) prefs.getInt(KEY_SCREEN_FPS, 30) else 30,
        )
    }

    fun saveScreenPick(monitor: Int, quality: String, fps: Int = 30) {
        prefs.edit()
            .putBoolean(KEY_SCREEN_CASTED, true)
            .putInt(KEY_SCREEN_MONITOR, monitor)
            .putString(KEY_SCREEN_QUALITY, quality)
            .putInt(KEY_SCREEN_FPS, fps)
            .apply()
    }

    /**
     * 投屏控制模式的持久化（true = 手机触摸映射为电脑键鼠输入）。
     * 记住用户的选择（2026-12 拍板：默认开 + 记忆，比硬编码默认开合理）——
     * 进投屏页时按存档恢复，退出不写 false（不污染记忆）。
     */
    fun loadScreenControl(): Boolean = prefs.getBoolean(KEY_SCREEN_CONTROL, true)

    fun saveScreenControl(on: Boolean) {
        prefs.edit().putBoolean(KEY_SCREEN_CONTROL, on).apply()
    }

    /** 投屏操控子模式（false = 直接触控模式，默认：放大后单指拖画面、点哪按哪；true = 触控板/指针模式）。 */
    fun loadScreenTrackpad(): Boolean = prefs.getBoolean(KEY_SCREEN_TRACKPAD, false)

    fun saveScreenTrackpad(on: Boolean) {
        prefs.edit().putBoolean(KEY_SCREEN_TRACKPAD, on).apply()
    }

    /**
     * 「真实后端」开关的持久化（true = 上次退出时处于真实模式）。
     * 重启恢复的依据：true → 启动时按当前连接条目自动 [重连]（连接持久化的另一半
     * ——凭证/列表/activeId 早已落盘，缺的就是这一个布尔）。
     * 用户显式断开必须写 false，否则重启又自动连上，违背断开的预期。
     */
    fun loadRealOn(): Boolean = prefs.getBoolean(KEY_REAL_ON, false)

    fun saveRealOn(on: Boolean) {
        prefs.edit().putBoolean(KEY_REAL_ON, on).apply()
    }

    /**
     * 主题（变体 × 色温）的持久化（0.4.x 安卓 UI 重做 P1）：
     * 存两个枚举名的字符串（"A"/"B"/"C" + "Light"/"Dark"/"Warm"），解析失败
     * （旧档/手改）回默认 A+Dark——不崩、不编造第三种值。
     * 切换 UI 在 Settings 页（P2）。
     */
    data class ThemePick(val variant: String, val temp: String)

    fun loadThemePick(): ThemePick = ThemePick(
        variant = prefs.getString(KEY_THEME_VARIANT, null) ?: LxVariant.A.name,
        temp = prefs.getString(KEY_THEME_TEMP, null) ?: LxTemp.Dark.name,
    )

    fun saveThemePick(variant: LxVariant, temp: LxTemp) {
        prefs.edit()
            .putString(KEY_THEME_VARIANT, variant.name)
            .putString(KEY_THEME_TEMP, temp.name)
            .apply()
    }

    /**
     * 动效开关（设置页「动效」，P2）：app 级覆盖门控。
     * null = 跟随系统动画缩放（LxMotionGate 默认）；true/false = 显式覆盖。
     * 三态落盘（KEY 存 -1/0/1），解析失败回 null（跟随系统）。
     */
    fun loadMotionOverride(): Boolean? = when (prefs.getInt(KEY_MOTION_OVERRIDE, -1)) {
        1 -> true
        0 -> false
        else -> null
    }

    fun saveMotionOverride(override: Boolean?) {
        prefs.edit().putInt(KEY_MOTION_OVERRIDE, when (override) {
            true -> 1
            false -> 0
            null -> -1
        }).apply()
    }

    /** 置顶的项目 id 集合（本机快捷栏偏好）。 */
    fun loadPinnedProjects(): Set<String> =
        prefs.getStringSet(KEY_PINNED_PROJECTS, emptySet())?.toSet() ?: emptySet()

    fun savePinnedProjects(ids: Set<String>) {
        prefs.edit().putStringSet(KEY_PINNED_PROJECTS, ids.toSet()).apply()
    }

    /** 置顶的会话 id 集合（本机筛选偏好）。 */
    fun loadPinnedSessions(): Set<String> =
        prefs.getStringSet(KEY_PINNED_SESSIONS, emptySet())?.toSet() ?: emptySet()

    fun savePinnedSessions(ids: Set<String>) {
        prefs.edit().putStringSet(KEY_PINNED_SESSIONS, ids.toSet()).apply()
    }

    /** 会话列表密度偏好（"compact" | "cozy"，默认紧凑）。 */
    fun loadSessionDensity(): String =
        prefs.getString(KEY_SESSION_DENSITY, "compact")?.takeIf { it == "compact" || it == "cozy" } ?: "compact"

    fun saveSessionDensity(density: String) {
        prefs.edit().putString(KEY_SESSION_DENSITY, density).apply()
    }

    /** 主域模型思考力度偏好（minimal/low/medium/high；重启保留）。 */
    fun loadComposerEffort(): String =
        prefs.getString(KEY_COMPOSER_EFFORT, "medium")
            ?.takeIf { it in com.moyunteng.lxcode.remote.model.EFFORT_IDS }
            ?: "medium"

    fun saveComposerEffort(effort: String) {
        if (effort in com.moyunteng.lxcode.remote.model.EFFORT_IDS) {
            prefs.edit().putString(KEY_COMPOSER_EFFORT, effort).apply()
        }
    }

    /** 助手域模型思考力度偏好（minimal/low/medium/high；重启保留）。 */
    fun loadAssistantEffort(): String =
        prefs.getString(KEY_ASSISTANT_EFFORT, "medium")
            ?.takeIf { it in com.moyunteng.lxcode.remote.model.EFFORT_IDS }
            ?: "medium"

    fun saveAssistantEffort(effort: String) {
        if (effort in com.moyunteng.lxcode.remote.model.EFFORT_IDS) {
            prefs.edit().putString(KEY_ASSISTANT_EFFORT, effort).apply()
        }
    }

    companion object {
        private const val TAG = "ConnStore"
        private const val KEY_CONNS = "conns"
        private const val KEY_ACTIVE = "activeConnId"
        private const val KEY_DRAFT = "draft"
        private const val KEY_REAL_ON = "realOn"
        private const val KEY_SCREEN_CASTED = "screenCasted"
        private const val KEY_SCREEN_MONITOR = "screenMonitor"
        private const val KEY_SCREEN_QUALITY = "screenQuality"
        private const val KEY_SCREEN_FPS = "screenFps"
        private const val KEY_SCREEN_CONTROL = "screenControl"
        private const val KEY_SCREEN_TRACKPAD = "screenTrackpadV2"
        private const val KEY_THEME_VARIANT = "themeVariant"
        private const val KEY_THEME_TEMP = "themeTemp"
        private const val KEY_MOTION_OVERRIDE = "motionOverride"
        private const val KEY_PINNED_PROJECTS = "pinnedProjects"
        private const val KEY_PINNED_SESSIONS = "pinnedSessions"
        private const val KEY_SESSION_DENSITY = "sessionDensity"
        private const val KEY_COMPOSER_EFFORT = "composerEffort"
        private const val KEY_ASSISTANT_EFFORT = "assistantEffort"
    }
}
