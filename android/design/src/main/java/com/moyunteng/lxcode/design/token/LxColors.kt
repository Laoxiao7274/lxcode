// lxcode 设计 token · 颜色
//
// 唯一事实源 = 原型 `temp/android-redesign/index.html` 行 79-199 的 CSS 变量
//（三变体 A 纯净精修 / B 品牌紫 / C 陶土助理 × 三色温 light / dark / warm = 9 组合）。
// 每个组合都是完整 token 集，无回落依赖——切换任一维度不漏值。
// 任何一值都能在原型 CSS 里按 `.v-*[data-temp=*]` 找到逐字对应；改色先改原型，再同步到这里。
//
// 形态：[LxColorSet] 不可变数据类（同名字段保持页面层引用形状）×
// [LxVariant] / [LxTemp] 两个枚举，九个实例全量展开在 [LxColorSets]。
package com.moyunteng.lxcode.design.token

import androidx.compose.ui.graphics.Color

/** 变体（品牌气质轴）。 */
enum class LxVariant {
    /** A · 纯净精修（白底近黑字，accent = 墨黑本身） */
    A,

    /** B · 品牌紫（工作台气质，单一紫色信号色） */
    B,

    /** C · 陶土助理（纸感暖底 + 陶土 accent） */
    C,
}

/** 色温（明暗轴，与变体正交）。 */
enum class LxTemp {
    /** 亮色 */
    Light,

    /** 暗色 */
    Dark,

    /** 暖色（纸感底） */
    Warm,
}

/**
 * 一套完整的颜色 token（一个 variant × temp 组合一份）。
 *
 * 字段命名与旧 `LxColors` object 一致，页面层 `Lx.colors.Fg` 的引用形状不变；
 * 每个字段的 KDoc 标注它对应原型 CSS 的哪个变量。
 */
data class LxColorSet(
    /** 页面底色 —— CSS `--bg` */
    val Bg: Color,

    /** 侧栏/次级面板底色 —— CSS `--bg2` */
    val BgSide: Color,

    /** 卡片、浮层、输入框底色 —— CSS `--surface` */
    val Surface: Color,

    /** 主文字、主按钮底 —— CSS `--fg` */
    val Fg: Color,

    /** 次要文字（副标题、ghost 按钮文字） —— CSS `--fg2` */
    val FgMuted: Color,

    /** 三级文字（占位符、分组标题、空态文案） —— CSS `--fg3` */
    val FgFaint: Color,

    /** 发丝边框（卡片、分隔线） —— CSS `--line` */
    val Border: Color,

    /** 控件边框（输入框、描边次按钮） —— CSS `--line2` */
    val BorderStrong: Color,

    /** 极浅填充（列表行 hover、次级药丸底） —— CSS `--soft` */
    val BorderSoft: Color,

    /** 强调色（主按钮底、链接、选中态） —— CSS `--accent` */
    val Accent: Color,

    /** 强调色上的文字（主按钮文字色） —— CSS `--accent-ink` */
    val AccentInk: Color,

    /** 强调色浅底（选中行、强调药丸底） —— CSS `--accent-soft` */
    val AccentSoft: Color,

    /** 成功语义（只作语义，不做装饰） —— CSS `--ok` */
    val Success: Color,

    /** 危险语义（删除/拒绝/失败） —— CSS `--danger` */
    val Danger: Color,

    /** 警示琥珀（运行中） —— CSS `--warn` */
    val Amber: Color,

    /** 用户气泡底 —— CSS `--bubble-user` */
    val BubbleUser: Color,

    /** 用户气泡文字色 —— CSS `--bubble-user-ink`（默认同 Fg；亮色模式暗/主色气泡配白字） */
    val BubbleUserInk: Color = Fg,

    /** 终端/代码块底 —— CSS `--code` */
    val TermBg: Color,

    /** 终端正文 —— CSS `--code-fg` */
    val TermFg: Color,

    /** 终端次要文字（cwd、提示符说明）—— 原型未单列，取 [TermFg] 的低透明度派生 */
    val TermDim: Color,

    /** 代码/终端卡底（终端块头、代码块 header 底） —— 原型未单列，取 [TermBg] 低透明度叠加 [Bg] 派生 */
    val CodeBg: Color,

    /** focus 边框/焦点环 —— CSS `--ring`（原型为低透明度色，安卓取实色化用于边框） */
    val Ring: Color,

    /** 琥珀药丸文字（比 [Amber] 深一档保证浅底可读）—— 原型未单列，保留旧色板值 */
    val AmberInk: Color,

    /** 成功文字（比 [Success] 深一档，浅底上可读）—— 原型未单列，保留旧色板值 */
    val SuccessInk: Color,

    /** 成功药丸底 —— 旧色板派生（[Success] × alpha，对齐桌面 `.ag-pill.risk-low`） */
    val SuccessSoft: Color,

    /** 危险药丸底 —— 旧色板派生（[Danger] × alpha，对齐桌面 `.ag-pill.risk-high`） */
    val DangerSoft: Color,

    /** 琥珀药丸底 —— 旧色板派生（[Amber] × alpha） */
    val AmberSoft: Color,

    /** 涟漪/按压指示 —— 取 [Fg] 的低透明度（对齐桌面 hover 填充 6%~10%） */
    val Ripple: Color,

    /** hero 区渐变（工具色，[gradHeroColors] 拆分后供 Brush 使用） —— CSS `--grad-hero` */
    val GradHero: List<Color>,
) {
    /** 涟漪/按压指示的兼容别名（旧代码写 `Lx.colors.Ripple`）。 */
    val RippleColor: Color get() = Ripple

    /** [GradHero] 的起止色（160~165deg 线性渐变，角度由使用方决定）。 */
    val gradHeroColors: List<Color> get() = GradHero
}

/** 九个组合的常量表（变体 × 色温全展开，无回落）。 */
object LxColorSets {

    // ===== A · 纯净精修 =====

    /** A + 亮色（对齐重构原型 A/Light） */
    val ALight = LxColorSet(
        Bg = Color(0xFFF6F6F8),
        BgSide = Color(0xFFF1F1F4),
        Surface = Color(0xFFFFFFFF),
        Fg = Color(0xFF111114),
        FgMuted = Color(0xFF5F5F6E),
        FgFaint = Color(0xFF8E8E9E),
        Border = Color(0x14111114),
        BorderStrong = Color(0x24111114),
        BorderSoft = Color(0xFFF1F1F4),
        Accent = Color(0xFF111114),
        AccentInk = Color(0xFFFFFFFF),
        AccentSoft = Color(0x12111114),
        Success = Color(0xFF10A37F),
        Danger = Color(0xFFDC2626),
        Amber = Color(0xFFD97706),
        BubbleUser = Color(0xFF18181D),
        BubbleUserInk = Color(0xFFFFFFFF),
        TermBg = Color(0xFF16161B),
        TermFg = Color(0xFFE2E2EA),
        TermDim = Color(0xFF8A8A98),
        CodeBg = Color(0xFFF2F2F6),
        Ring = Color(0xFF111114),
        AmberInk = Color(0xFFB45309),
        SuccessInk = Color(0xFF0C7E62),
        SuccessSoft = Color(0xFF10A37F).copy(alpha = 0.11f),
        DangerSoft = Color(0xFFDC2626).copy(alpha = 0.09f),
        AmberSoft = Color(0xFFD97706).copy(alpha = 0.12f),
        Ripple = Color(0x14111114),
        GradHero = listOf(Color(0xFFFFFFFF), Color(0xFFF1F1F5)),
    )

    /** A + 暗色（默认档，对齐重构原型 A/Dark） */
    val ADark = LxColorSet(
        Bg = Color(0xFF0D0D10),
        BgSide = Color(0xFF141418),
        Surface = Color(0xFF18181D),
        Fg = Color(0xFFF2F2F5),
        FgMuted = Color(0xFF9D9DA9),
        FgFaint = Color(0xFF6D6D7A),
        Border = Color(0x14FFFFFF),
        BorderStrong = Color(0x24FFFFFF),
        BorderSoft = Color(0xFF212128),
        Accent = Color(0xFFF4F4F6),
        AccentInk = Color(0xFF0D0D10),
        AccentSoft = Color(0x17FFFFFF),
        Success = Color(0xFF2ECC9B),
        Danger = Color(0xFFF25C58),
        Amber = Color(0xFFF0B44C),
        BubbleUser = Color(0xFF24242C),
        BubbleUserInk = Color(0xFFF2F2F5),
        TermBg = Color(0xFF0A0A0D),
        TermFg = Color(0xFFD4D4DC),
        TermDim = Color(0xFF7C7C8A),
        CodeBg = Color(0xFF111116),
        Ring = Color(0xFFF4F4F6),
        AmberInk = Color(0xFFF5C26B),
        SuccessInk = Color(0xFF3DD8A8),
        SuccessSoft = Color(0xFF2ECC9B).copy(alpha = 0.14f),
        DangerSoft = Color(0xFFF25C58).copy(alpha = 0.14f),
        AmberSoft = Color(0xFFF0B44C).copy(alpha = 0.15f),
        Ripple = Color(0x1AF2F2F5),
        GradHero = listOf(Color(0xFF1E1E26), Color(0xFF141419)),
    )

    /** A + 暖色（对齐重构原型 A/Warm） */
    val AWarm = LxColorSet(
        Bg = Color(0xFFF6F1E8),
        BgSide = Color(0xFFFCF9F3),
        Surface = Color(0xFFFFFDF9),
        Fg = Color(0xFF2B251F),
        FgMuted = Color(0xFF7B6F62),
        FgFaint = Color(0xFFA39686),
        Border = Color(0x172B251F),
        BorderStrong = Color(0x292B251F),
        BorderSoft = Color(0xFFEFE8DC),
        Accent = Color(0xFF362E26),
        AccentInk = Color(0xFFFCF9F3),
        AccentSoft = Color(0x17362E26),
        Success = Color(0xFF2F8A64),
        Danger = Color(0xFFC93B37),
        Amber = Color(0xFFC97A16),
        BubbleUser = Color(0xFFEBE3D5),
        BubbleUserInk = Color(0xFF2B251F),
        TermBg = Color(0xFF26201B),
        TermFg = Color(0xFFEAE1D2),
        TermDim = Color(0xFFA09282),
        CodeBg = Color(0xFFEFE8DC),
        Ring = Color(0xFF362E26),
        AmberInk = Color(0xFF9E5E0B),
        SuccessInk = Color(0xFF246E4F),
        SuccessSoft = Color(0xFF2F8A64).copy(alpha = 0.12f),
        DangerSoft = Color(0xFFC93B37).copy(alpha = 0.10f),
        AmberSoft = Color(0xFFC97A16).copy(alpha = 0.13f),
        Ripple = Color(0x142B251F),
        GradHero = listOf(Color(0xFFFFFDF9), Color(0xFFF1E9DC)),
    )

    // ===== B · 品牌紫 =====

    /** B + 亮色（对齐重构原型 B/Light） */
    val BLight = LxColorSet(
        Bg = Color(0xFFF5F5FA),
        BgSide = Color(0xFFEFEFF7),
        Surface = Color(0xFFFFFFFF),
        Fg = Color(0xFF161622),
        FgMuted = Color(0xFF62627A),
        FgFaint = Color(0xFF8F8FA8),
        Border = Color(0x141E1A40),
        BorderStrong = Color(0x241E1A40),
        BorderSoft = Color(0xFFEFEFF7),
        Accent = Color(0xFF6D5AE0),
        AccentInk = Color(0xFFFFFFFF),
        AccentSoft = Color(0xFF6D5AE0).copy(alpha = 0.10f),
        Success = Color(0xFF10A37F),
        Danger = Color(0xFFDC2626),
        Amber = Color(0xFFD97706),
        BubbleUser = Color(0xFF6D5AE0),
        BubbleUserInk = Color(0xFFFFFFFF),
        TermBg = Color(0xFF171724),
        TermFg = Color(0xFFDFDFF0),
        TermDim = Color(0xFF8D8DA6),
        CodeBg = Color(0xFFF1F0F9),
        Ring = Color(0xFF6D5AE0),
        AmberInk = Color(0xFFB45309),
        SuccessInk = Color(0xFF0C7E62),
        SuccessSoft = Color(0xFF10A37F).copy(alpha = 0.11f),
        DangerSoft = Color(0xFFDC2626).copy(alpha = 0.09f),
        AmberSoft = Color(0xFFD97706).copy(alpha = 0.12f),
        Ripple = Color(0x14161622),
        GradHero = listOf(Color(0xFFF1EEFD), Color(0xFFFFFFFF)),
    )

    /** B + 暗色（B 的本体形态，对齐重构原型 B/Dark） */
    val BDark = LxColorSet(
        Bg = Color(0xFF0A0A10),
        BgSide = Color(0xFF12121B),
        Surface = Color(0xFF161622),
        Fg = Color(0xFFEEEFF8),
        FgMuted = Color(0xFF9C9DB5),
        FgFaint = Color(0xFF6E6F88),
        Border = Color(0x17B4AFFF),
        BorderStrong = Color(0x29B4AFFF),
        BorderSoft = Color(0xFF1F1F2E),
        Accent = Color(0xFF8B7CF6),
        AccentInk = Color(0xFFFFFFFF),
        AccentSoft = Color(0xFF8B7CF6).copy(alpha = 0.16f),
        Success = Color(0xFF2ECC9B),
        Danger = Color(0xFFF25C58),
        Amber = Color(0xFFF0B44C),
        BubbleUser = Color(0xFF23203A),
        BubbleUserInk = Color(0xFFEEEFF8),
        TermBg = Color(0xFF0B0B12),
        TermFg = Color(0xFFD5D5E8),
        TermDim = Color(0xFF797A96),
        CodeBg = Color(0xFF0F0F18),
        Ring = Color(0xFF8B7CF6),
        AmberInk = Color(0xFFF5C26B),
        SuccessInk = Color(0xFF3DD8A8),
        SuccessSoft = Color(0xFF2ECC9B).copy(alpha = 0.15f),
        DangerSoft = Color(0xFFF25C58).copy(alpha = 0.14f),
        AmberSoft = Color(0xFFF0B44C).copy(alpha = 0.15f),
        Ripple = Color(0x1AEEEFF8),
        GradHero = listOf(Color(0xFF262145), Color(0xFF141420)),
    )

    /** B + 暖色（对齐重构原型 B/Warm） */
    val BWarm = LxColorSet(
        Bg = Color(0xFFF6F1EA),
        BgSide = Color(0xFFFCF9F4),
        Surface = Color(0xFFFFFDF9),
        Fg = Color(0xFF2A2430),
        FgMuted = Color(0xFF7C7280),
        FgFaint = Color(0xFFA197A3),
        Border = Color(0x172A2430),
        BorderStrong = Color(0x262A2430),
        BorderSoft = Color(0xFFEFE8E1),
        Accent = Color(0xFF775ED1),
        AccentInk = Color(0xFFFFFFFF),
        AccentSoft = Color(0xFF775ED1).copy(alpha = 0.11f),
        Success = Color(0xFF2F8A64),
        Danger = Color(0xFFC93B37),
        Amber = Color(0xFFC97A16),
        BubbleUser = Color(0xFFECE6F6),
        BubbleUserInk = Color(0xFF2A2430),
        TermBg = Color(0xFF241F2B),
        TermFg = Color(0xFFE6DFEE),
        TermDim = Color(0xFF9D93A6),
        CodeBg = Color(0xFFF0EBF5),
        Ring = Color(0xFF775ED1),
        AmberInk = Color(0xFF9E5E0B),
        SuccessInk = Color(0xFF246E4F),
        SuccessSoft = Color(0xFF2F8A64).copy(alpha = 0.12f),
        DangerSoft = Color(0xFFC93B37).copy(alpha = 0.10f),
        AmberSoft = Color(0xFFC97A16).copy(alpha = 0.13f),
        Ripple = Color(0x142A2430),
        GradHero = listOf(Color(0xFFF2ECFA), Color(0xFFFCF9F4)),
    )

    // ===== C · 陶土助理 =====

    /** C + 亮色（对齐重构原型 C/Light） */
    val CLight = LxColorSet(
        Bg = Color(0xFFFAF6F0),
        BgSide = Color(0xFFFFFDF9),
        Surface = Color(0xFFFFFFFF),
        Fg = Color(0xFF29231E),
        FgMuted = Color(0xFF7C7064),
        FgFaint = Color(0xFFA49686),
        Border = Color(0x1429231E),
        BorderStrong = Color(0x2629231E),
        BorderSoft = Color(0xFFF3ECE2),
        Accent = Color(0xFFB85A38),
        AccentInk = Color(0xFFFFFBF7),
        AccentSoft = Color(0xFFB85A38).copy(alpha = 0.10f),
        Success = Color(0xFF10A37F),
        Danger = Color(0xFFCF3F3C),
        Amber = Color(0xFFD97706),
        BubbleUser = Color(0xFFB85A38),
        BubbleUserInk = Color(0xFFFFFBF7),
        TermBg = Color(0xFF231D18),
        TermFg = Color(0xFFEAE0D2),
        TermDim = Color(0xFF9C8E7E),
        CodeBg = Color(0xFFF5EFE6),
        Ring = Color(0xFFB85A38),
        AmberInk = Color(0xFFB45309),
        SuccessInk = Color(0xFF0C7E62),
        SuccessSoft = Color(0xFF10A37F).copy(alpha = 0.11f),
        DangerSoft = Color(0xFFCF3F3C).copy(alpha = 0.09f),
        AmberSoft = Color(0xFFD97706).copy(alpha = 0.12f),
        Ripple = Color(0x1429231E),
        GradHero = listOf(Color(0xFFFDF2E6), Color(0xFFFFFFFF)),
    )

    /** C + 暗色（对齐重构原型 C/Dark） */
    val CDark = LxColorSet(
        Bg = Color(0xFF14110E),
        BgSide = Color(0xFF1C1814),
        Surface = Color(0xFF221D18),
        Fg = Color(0xFFEFE6DA),
        FgMuted = Color(0xFFA99A8B),
        FgFaint = Color(0xFF7E7164),
        Border = Color(0x17EFE6DA),
        BorderStrong = Color(0x26EFE6DA),
        BorderSoft = Color(0xFF2C251F),
        Accent = Color(0xFFE2865E),
        AccentInk = Color(0xFF211009),
        AccentSoft = Color(0xFFE2865E).copy(alpha = 0.16f),
        Success = Color(0xFF4BB587),
        Danger = Color(0xFFF25C58),
        Amber = Color(0xFFE5A942),
        BubbleUser = Color(0xFF31271F),
        BubbleUserInk = Color(0xFFEFE6DA),
        TermBg = Color(0xFF110E0B),
        TermFg = Color(0xFFE3D8C8),
        TermDim = Color(0xFF877A6C),
        CodeBg = Color(0xFF171310),
        Ring = Color(0xFFE2865E),
        AmberInk = Color(0xFFF0BC62),
        SuccessInk = Color(0xFF5EC799),
        SuccessSoft = Color(0xFF4BB587).copy(alpha = 0.16f),
        DangerSoft = Color(0xFFF25C58).copy(alpha = 0.14f),
        AmberSoft = Color(0xFFE5A942).copy(alpha = 0.16f),
        Ripple = Color(0x1AEFE6DA),
        GradHero = listOf(Color(0xFF34231A), Color(0xFF1C1713)),
    )

    /** C + 暖色（C 的本体形态，对齐重构原型 C/Warm） */
    val CWarm = LxColorSet(
        Bg = Color(0xFFF5EEE4),
        BgSide = Color(0xFFFCF8F1),
        Surface = Color(0xFFFFFDF8),
        Fg = Color(0xFF2B241E),
        FgMuted = Color(0xFF7D7062),
        FgFaint = Color(0xFFA39585),
        Border = Color(0x172B241E),
        BorderStrong = Color(0x292B241E),
        BorderSoft = Color(0xFFEDE4D7),
        Accent = Color(0xFFC25E3B),
        AccentInk = Color(0xFFFFFBF7),
        AccentSoft = Color(0xFFC25E3B).copy(alpha = 0.11f),
        Success = Color(0xFF2F8A64),
        Danger = Color(0xFFC93B37),
        Amber = Color(0xFFC97A16),
        BubbleUser = Color(0xFFEFE5D8),
        BubbleUserInk = Color(0xFF2B241E),
        TermBg = Color(0xFF241E19),
        TermFg = Color(0xFFE9DFD0),
        TermDim = Color(0xFF9E9080),
        CodeBg = Color(0xFFEFE7DB),
        Ring = Color(0xFFC25E3B),
        AmberInk = Color(0xFF9E5E0B),
        SuccessInk = Color(0xFF246E4F),
        SuccessSoft = Color(0xFF2F8A64).copy(alpha = 0.12f),
        DangerSoft = Color(0xFFC93B37).copy(alpha = 0.10f),
        AmberSoft = Color(0xFFC97A16).copy(alpha = 0.13f),
        Ripple = Color(0x142B241E),
        GradHero = listOf(Color(0xFFFBF0E2), Color(0xFFFCF8F1)),
    )

    /** 按 (variant, temp) 取实例（穷举映射，新增枚举值编译器强制补这里）。 */
    fun of(variant: LxVariant, temp: LxTemp): LxColorSet = when (variant) {
        LxVariant.A -> when (temp) {
            LxTemp.Light -> ALight
            LxTemp.Dark -> ADark
            LxTemp.Warm -> AWarm
        }
        LxVariant.B -> when (temp) {
            LxTemp.Light -> BLight
            LxTemp.Dark -> BDark
            LxTemp.Warm -> BWarm
        }
        LxVariant.C -> when (temp) {
            LxTemp.Light -> CLight
            LxTemp.Dark -> CDark
            LxTemp.Warm -> CWarm
        }
    }
}

/**
 * 旧色板 object —— 已被 [LxColorSet] 数据类取代。页面层直引 `LxColors.*` 的代码已
 * 全部迁到 `Lx.colors.*`（走 CompositionLocal 才换得了主题）；这里是类型层面的
 * 兼容别名（外部如测试/预览工具还有 import 时不断链），新代码禁止再引用。
 */
@Deprecated(
    message = "改用 LxColorSet / LxColorSets（或组件里用 Lx.colors.<token>）",
    replaceWith = ReplaceWith("LxColorSet"),
)
typealias LxColors = LxColorSet
