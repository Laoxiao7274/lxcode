// 搜索渠道的纯判定（面板与测试共用）。
//
// 放在 shared/ 而不是组件文件里：这些判定是**纯函数**，而组件文件一 import
// 就拉进 React/gsap 整棵树，纯函数测试没法只测逻辑（项目惯例：纯逻辑进
// shared/，node:test 钉住）。
import type { SearchChannel } from "./types";

/** 面板是否给出 API Key 输入框。
 *
 * 「接受 key」与「需要 key 才就绪」是两件事：Exa 缺 key 也就绪（免配置
 * 通道），但有 key 走直连 API——只看 needs_key 会把它的输入框藏掉，用户
 * 永远进不了直连路径。
 *
 * 回落是给老后端的：未热重载的后端不返回 accepts_key（AGENTS.md §5 坑 11），
 * 此时按 needs_key 处理，行为与加这个字段之前完全一致。 */
export function acceptsKey(c: Pick<SearchChannel, "needs_key" | "accepts_key">): boolean {
  return c.accepts_key ?? c.needs_key;
}

/** 磁盘上是否真的存了用户配置（决定「清除」按钮该不该出现）。
 *
 * 优先用后端的 `stored`（「配置文件里存在该条目」）——这是唯一精确的判据。 */
export function hasStoredConfig(c: SearchChannel): boolean {
  if (c.stored !== undefined) return c.stored;
  if ((c.api_key ?? "") !== "" || (c.base_url ?? "") !== "") return true;
  return (c.option_specs ?? []).some((spec) => {
    const v = (c.options?.[spec.key] ?? "").trim();
    return v !== "" && v !== (spec.default ?? "");
  });
}

/** 缺必填设置项的显示名（空 = 必填项齐备）。 */
export function missingRequiredOptions(c: Pick<SearchChannel, "option_specs" | "options">): string[] {
  return (c.option_specs ?? [])
    .filter((spec) => spec.required && (c.options?.[spec.key] ?? "").trim() === "")
    .map((spec) => spec.label);
}

/** 渠道的凭据/端点/必填项是否已经齐备（独立于 enabled 与 opt_in）。
 *
 * 为什么单独抽出它：后端 `configured` 同时合进了 `enabled`——一旦用户点击
 * 「停用」，`configured` 立刻变 false。若 UI 用 `configured` 门控开关，
 * 停用后开关会直接消失，用户再也找不到重新启用的入口。 */
export function hasCredentials(
  c: Pick<SearchChannel, "needs_key" | "api_key" | "needs_url" | "base_url" | "option_specs" | "options">,
): boolean {
  if (c.needs_key && (c.api_key ?? "").trim() === "") return false;
  if (c.needs_url && (c.base_url ?? "").trim() === "") return false;
  return missingRequiredOptions(c).length === 0;
}

/** 渠道卡片右上角是否可以直接切换启用/停用开关。
 *
 * 覆盖三类状态：
 *  - 已就绪的渠道（开 → 点一下停用）
 *  - 已停用但凭据仍在的渠道（关 → 点一下重新启用，解决停用后无法启动）
 *  - 免凭据 opt-in 渠道如 DuckDuckGo（关 → 点一下直接启用，无需点开空表单） */
export function canToggleChannel(
  c: Pick<SearchChannel, "needs_key" | "api_key" | "needs_url" | "base_url" | "option_specs" | "options">,
): boolean {
  return hasCredentials(c);
}

/** 实际生效的主渠道（与后端 chainOrder 口径一致）：
 *  优先返回已显式指定且就绪的主渠道，否则返回第一个就绪渠道。 */
export function effectivePrimaryChannel(channels: SearchChannel[]): SearchChannel | undefined {
  return channels.find((c) => c.primary && c.configured) ?? channels.find((c) => c.configured);
}

export type ChannelStatusKind = "active" | "disabled" | "incomplete" | "opt_in" | "unconfigured";

/** 渠道状态标签（语义化分层，用于卡片状态徽标与顶部筛选）。 */
export function channelStatus(c: SearchChannel): { kind: ChannelStatusKind; text: string; pillCls: string } {
  if (!c.enabled) return { kind: "disabled", text: "已停用", pillCls: "src" };
  if (c.configured) return { kind: "active", text: "已启用", pillCls: "risk-low" };
  const missing = missingRequiredOptions(c);
  if (missing.length > 0) return { kind: "incomplete", text: `待补全 ${missing.join("、")}`, pillCls: "warn" };
  if (c.opt_in) return { kind: "opt_in", text: "未启用", pillCls: "src" };
  return { kind: "unconfigured", text: "未配置", pillCls: "src" };
}

/** 从 URL 提取简洁域名用于测试结果展示（非法 URL 返回空串）。 */
export function formatHost(url: string): string {
  try {
    const u = new URL(url);
    return u.hostname.replace(/^www\./, "");
  } catch {
    return "";
  }
}
