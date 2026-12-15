import type { CatalogModel, ModelEntry } from "./types";

export type EffortId = "minimal" | "low" | "medium" | "high";
/** 全部推理档位（固定 4 档——后端协议值域：minimal/low/medium/high）。 */
export const EFFORT_IDS: EffortId[] = ["minimal", "low", "medium", "high"];
export interface ModelMeta {
  /** 注册表**主键**（`provider::id`；条目无 provider 时就是纯 id）——所有查找、
   *  选中态、wire 回传都用它，对齐后端 config.ModelConfig.Key()。 */
  id: string;
  /** 条目自己的 model id（不含 provider 前缀）——纯展示用。 */
  modelId: string;
  /** provider 标签（可选）——同名模型的来源标注。 */
  provider?: string;
  name: string; desc: string; tags: string[]; efforts: EffortId[];
  contextWindow: number; maxOutput: number; visible: boolean; manual?: boolean;
  /** 视觉能力声明（注册表 capabilities.vision 的直通；undefined = 未声明——
   *  前端不得据此禁用图片入口，发送时靠后端 vision 校验兜底）。 */
  vision?: boolean;
}
export interface ProviderMeta {
  id: string; name: string; tagline: string; connected: boolean; enabled: boolean;
  color: string; models: ModelMeta[]; fetching: boolean; fetchedAt?: string; custom?: boolean;
  // 连接配置（分组内首个条目的值）。磁盘上这三个字段是**逐模型**存的——没有
  // 提供商实体，所以「改提供商的 key」= 把这一组条目的连接配置一起改掉。
  baseUrl: string; apiKey: string; format: string;
}
export interface ModelPatch {
  id: string; name: string; desc: string; tags: string[];
  contextWindow: number; maxOutput: number;
  /** provider 标签（可改 = 换主键，后端按新键定位；空 = 清回存量纯 id 语义）。 */
  provider?: string;
}
/** 提供商级连接配置（三个字段都是组内共享的，改一次写全组）。 */
export interface ProviderPatch {
  baseUrl: string; apiKey: string; format: string;
}

export const NEW_MODEL_DEFAULTS = {
  context_window: 512_000,
  max_output_tokens: 65_536,
  capabilities: {
    tools: true,
    reasoning: true,
    stream_tools: true,
  },
} as const;

/** 将目录/探测元数据合入新模型默认配置：目录显式给出的合法值优先，缺失项回落默认最优配置。 */
export function mergeNewModelDefaults(
  base: Partial<Omit<ModelEntry, "id">> & { id: string },
  meta?: Pick<ModelEntry, "context_window" | "max_output_tokens" | "capabilities">,
  hasExplicitCaps = false,
): Partial<Omit<ModelEntry, "id">> & { id: string } {
  const ctx = meta?.context_window || base.context_window || NEW_MODEL_DEFAULTS.context_window;
  let maxOut = meta?.max_output_tokens || base.max_output_tokens || NEW_MODEL_DEFAULTS.max_output_tokens;
  if (ctx > 0 && maxOut >= ctx) {
    maxOut = Math.max(1, Math.floor(ctx / 4));
  }
  const caps = hasExplicitCaps && meta?.capabilities
    ? {
        ...meta.capabilities,
        ...(meta.capabilities.stream_tools === undefined && meta.capabilities.tools ? { stream_tools: true } : {}),
      }
    : { ...NEW_MODEL_DEFAULTS.capabilities, ...base.capabilities };
  return {
    ...base,
    context_window: ctx,
    max_output_tokens: maxOut,
    capabilities: caps,
  };
}

/** 清洗 provider 标签：去首尾空白并替换分隔符 `::`，防止非法主键。 */
export function sanitizeProviderTag(raw: string | undefined): string {
  return (raw ?? "").trim().replaceAll("::", "-");
}

function hostOfUrl(rawUrl: string): string {
  try {
    return new URL(rawUrl).host;
  } catch {
    return "";
  }
}

/** 组合键：`provider::id`；无 provider（存量）= 纯 id。
 *
 *  与后端 `config.ModelConfig.Key()` 逐字一致——前端所有「同一个模型吗」的比较
 *  都走它，否则两家提供商的同名模型会互相覆盖/重复注册。 */
export function modelKey(provider: string | undefined, id: string): string {
  return provider ? `${provider}::${id}` : id;
}

/** 从组合键里取纯 id（找不到分隔符就原样返回——存量键）。 */
export function modelIdOfKey(key: string): string {
  const i = key.indexOf("::");
  return i > 0 ? key.slice(i + 2) : key;
}

// 按完整端点分组，而非 host：同 host 的不同代理路径不共享凭据或协议。
export function providerKey(baseUrl: string): string {
  try { return new URL(baseUrl).href; } catch { return baseUrl; }
}

export function mapModels(models: ModelEntry[]): ProviderMeta[] {
  const groups = new Map<string, ProviderMeta>();
  for (const m of models) {
    const id = providerKey(m.base_url);
    let host = m.base_url || "无效端点";
    try { host = new URL(m.base_url).host; } catch { /* 旧配置坏 URL 仍可展示供用户修复。 */ }
    let p = groups.get(id);
    if (!p) {
      p = { id, name: host, tagline: m.base_url, connected: true, enabled: true,
        color: "#615ced", fetching: false, fetchedAt: "已配置", models: [],
        baseUrl: m.base_url, apiKey: m.api_key ?? "", format: m.format || "openai" };
      groups.set(id, p);
    }
    p.models.push({ id: modelKey(m.provider, m.id), modelId: m.id, provider: m.provider,
      name: m.display_name || m.model || m.id,
      desc: m.format === "anthropic" ? "Anthropic 格式" : "OpenAI 兼容",
      tags: [m.capabilities?.tools ? "工具" : "", m.capabilities?.stream_tools ? "流式工具" : "",
        m.capabilities?.vision ? "视觉" : "", m.capabilities?.reasoning ? "推理" : ""].filter(Boolean),
      // 档位派生自能力声明：未声明 reasoning 的模型整个强度入口隐藏——
      // 对非推理端点传 effort 参数会 400，选择器只在真实生效处出现。
      efforts: m.capabilities?.reasoning ? [...EFFORT_IDS] : [],
      // vision 直通（图片批次 B）：Composer 的图片入口按它禁用——只有注册表
      // 明确声明 false 才算「不支持」，undefined = 未知不禁用（后端兜底）。
      vision: m.capabilities?.vision,
      // 未配 = 0 = 未知（**不编一个 128k**）：显示层用 kfmtLimit 说「未知」，
      // 而窗口未知时压缩不触发——编一个数会让用户以为压缩在保护他。
      contextWindow: m.context_window ?? 0,
      maxOutput: m.max_output_tokens ?? 0, visible: m.enabled });
  }
  return [...groups.values()];
}

/** 目录模型 → 注册表条目的元数据（拿不到就不填，绝不猜）。
 *
 *  输出上限不小于窗口时**不填它**：后端 validate 硬拒这种组合（`internal/config/types.go:87`
 *  ——输入+输出会超限），而目录里 14%（932/6554）的条目恰好如此——数据源自己把两者
 *  报成相等，照抄会让这些模型整条加不进去。留空 = 未知，由端点自己决定。 */
export function catalogMetadata(
  m: CatalogModel,
): Pick<ModelEntry, "context_window" | "max_output_tokens" | "capabilities"> {
  const ctx = m.context_window ?? 0;
  const out = m.max_output_tokens ?? 0;
  return {
    context_window: ctx || undefined,
    max_output_tokens: out > 0 && (ctx === 0 || out < ctx) ? out : undefined,
    capabilities: {
      tools: Boolean(m.tools),
      vision: Boolean(m.vision),
      json_output: Boolean(m.json_output),
      reasoning: Boolean(m.reasoning),
    },
  };
}

/** 目录模型的能力标签。措辞与 mapModels 逐字一致——候选行与已注册行必须能对上，
 *  否则用户勾选时看到「工具/推理」，加进去却变成别的字。 */
export function catalogTags(m: CatalogModel): string[] {
  return [m.tools ? "工具" : "", m.vision ? "视觉" : "", m.reasoning ? "推理" : ""].filter(Boolean);
}

export function modelForProvider(models: ModelEntry[], providerId: string, modelId: string, label?: string): ModelEntry {
  const id = modelId.trim();
  if (!id) throw new Error("模型 ID 不能为空");
  if (id.includes("::")) throw new Error("模型 ID 不能包含 ::（那是 provider 与 id 的分隔符）");
  const template = models.find((m) => providerKey(m.base_url) === providerId);
  if (!template) throw new Error("提供商不存在，请刷新模型列表");

  // 重复判定按**组合键**：不同提供商的同名模型允许并存（同 id 不同 base_url 是常态）。
  let tag = sanitizeProviderTag(label);
  if (!tag) {
    // 同提供商下已有同名条目则报错；若是**不同**提供商占用了纯 id，自动派生 provider 标签避免冲突。
    const sameGroupDup = models.some(
      (m) => providerKey(m.base_url) === providerId && modelKey(m.provider, m.id) === modelKey("", id),
    );
    if (sameGroupDup) {
      throw new Error(`模型 ${id} 已存在`);
    }
    if (models.some((m) => modelKey(m.provider, m.id) === modelKey("", id))) {
      const existingTag = models.find((m) => providerKey(m.base_url) === providerId && m.provider)?.provider;
      const baseTag = sanitizeProviderTag(existingTag) || sanitizeProviderTag(hostOfUrl(template.base_url)) || "provider";
      tag = baseTag;
      for (let n = 2; models.some((m) => modelKey(m.provider, m.id) === modelKey(tag, id)); n++) {
        tag = `${baseTag}-${n}`;
      }
    }
  }
  const key = modelKey(tag, id);
  if (models.some((m) => modelKey(m.provider, m.id) === key)) {
    throw new Error(tag ? `该提供商下已存在模型 ${id}` : `模型 ${id} 已存在`);
  }
  // 继承连接配置，同时套用新模型默认最优参数（512K 窗口 / 65536 输出 / 工具+推理+流式工具）。
  // label 空且无跨供应商冲突 = 不写 provider 字段（存量条目零改动的同一条路径）。
  return {
    id,
    model: id,
    base_url: template.base_url,
    api_key: template.api_key,
    format: template.format,
    context_window: NEW_MODEL_DEFAULTS.context_window,
    max_output_tokens: NEW_MODEL_DEFAULTS.max_output_tokens,
    capabilities: { ...NEW_MODEL_DEFAULTS.capabilities },
    enabled: true,
    ...(tag ? { provider: tag } : {}),
  };
}

export function applyModelPatch(entry: ModelEntry, patch: ModelPatch): ModelEntry {
  if (patch.id.trim() !== entry.id) throw new Error("后端不支持修改模型 ID，请新增模型");
  const tag = patch.provider?.trim() ?? "";
  if (tag.includes("::")) throw new Error("provider 不能包含 ::");
  const hasStreamTools = patch.tags.includes("流式工具");
  const nextCaps = {
    ...entry.capabilities,
    tools: patch.tags.includes("工具"),
    vision: patch.tags.includes("视觉"),
    reasoning: patch.tags.includes("推理"),
    ...(hasStreamTools ? { stream_tools: true } : entry.capabilities?.stream_tools !== undefined ? { stream_tools: false } : {}),
  };
  return { ...entry, ...(tag ? { provider: tag } : { provider: undefined }),
    display_name: patch.name.trim(), context_window: patch.contextWindow,
    max_output_tokens: patch.maxOutput, capabilities: nextCaps };
}

/** 校验提供商连接配置，返回人话错误（null = 通过）。
 *
 *  判据与后端 `config.ModelConfig.validate` 一致（`internal/config/types.go:75-83`）：
 *  前端先拦是为了在按钮旁就地报错，而不是等一趟往返再显示到面板顶部的错误块。
 *  非空校验也在这：后端允许空 base_url 吗？不允许（scheme+host 都要有）。 */
export function validateProviderPatch(patch: ProviderPatch): string | null {
  const raw = patch.baseUrl.trim();
  if (!raw) return "Base URL 不能为空";
  let u: URL;
  try { u = new URL(raw); } catch { return "Base URL 不是合法地址"; }
  if (!/^https?:$/.test(u.protocol) || !u.host) return "Base URL 必须是带 http(s) 的完整地址";
  if (patch.format !== "openai" && patch.format !== "anthropic") {
    return `格式必须是 openai 或 anthropic：${patch.format}`;
  }
  return null;
}

/** 把提供商级连接配置套到一个模型条目上：**只动这三个字段**。
 *
 *  窗口/输出/能力/显示名/启停一律原样——改 key 不该动模型配置（那正是
 *  「移除再重加」最伤人的地方：所有模型的窗口与能力都得重配一遍）。 */
export function applyProviderPatch(entry: ModelEntry, patch: ProviderPatch): ModelEntry {
  return { ...entry, base_url: patch.baseUrl.trim(), api_key: patch.apiKey.trim(), format: patch.format };
}
