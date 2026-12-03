// 网页搜索分区（设置）：当前使用渠道选择 + 渠道启停/配置 + 内联连通性测试。
//
// 渠道清单来自后端（内置适配器元数据 + 用户配置合并后的视图），前端不持有
// 列表——后端加渠道这里自动出现。30+ 个渠道按后端 category 分组，并提供
// 状态标签筛选（全部 / 已启用 / 已停用）与关键词筛选。
//
// 语义：搜索工具默认走「当前使用」主渠道，失败按顺序降级其它已启用渠道；
// 只要凭据齐备（或免凭据），卡片右上角始终保留启用/停用开关——停用后随时
// 可一键重新启用，不会出现停用后按钮消失的问题。
import { useEffect, useMemo, useRef, useState } from "react";
import { groupByCategory, readyCount, useSearchAdmin, type SearchTestOutcome } from "../../shared/search-admin";
import {
  acceptsKey,
  canToggleChannel,
  channelStatus,
  effectivePrimaryChannel,
  formatHost,
  hasStoredConfig,
} from "../../shared/search-channels";
import type { SearchChannel } from "../../shared/types";
import { collapseAway, useEnterRef } from "../../shared/anim";
import { staggerIn } from "../../shared/motion";
import { useConfirmClick } from "../../shared/confirm-click";
import { maskToken } from "../../shared/connections";
import { isHttpUrl } from "../../shared/safe-url";
import { Button, Select, TextInput, Toggle } from "../form";
import { IconChevronRight } from "../icons";
import { Section } from "./rows";

type FilterTab = "all" | "active" | "disabled";

/** 内联测试结果面板（直接展现在对应渠道卡或顶部当前渠道卡内，支持自定义测试词重测）。 */
function TestResultPanel({
  channelLabel,
  testing,
  outcome,
  queryDraft,
  onQueryChange,
  onRun,
  onClose,
}: {
  channelLabel: string;
  testing: boolean;
  outcome: SearchTestOutcome | null;
  queryDraft: string;
  onQueryChange: (v: string) => void;
  onRun: (query?: string) => void;
  onClose: () => void;
}) {
  const panelRef = useEnterRef<HTMLDivElement>();
  const state = testing ? "loading" : outcome?.ok ? "ok" : "error";

  return (
    <div className="sp-test-panel" data-state={state} ref={panelRef}>
      <div className="sp-test-head">
        <span className={"sp-dot " + (state === "ok" ? "active" : state === "error" ? "err" : "loading")} />
        <span className="sp-test-title">
          {state === "loading"
            ? `正在测试 ${channelLabel}…`
            : state === "ok"
              ? `${channelLabel} 连通正常`
              : `${channelLabel} 连接失败`}
        </span>
        {outcome && outcome.ok && (
          <span className="sp-test-metrics mono">
            <span>{outcome.result.elapsed_ms}ms</span>
            <span>·</span>
            <span>{outcome.result.results.length} 条结果</span>
          </span>
        )}
        {outcome && !outcome.ok && outcome.elapsedMs > 0 && (
          <span className="sp-test-metrics mono">{outcome.elapsedMs}ms</span>
        )}
        <button type="button" className="sp-act-link sp-test-close" onClick={onClose}>
          收起
        </button>
      </div>

      <form
        className="sp-test-query-row"
        onSubmit={(e) => {
          e.preventDefault();
          if (!testing) onRun(queryDraft);
        }}
      >
        <input
          type="text"
          className="sp-test-input"
          value={queryDraft}
          onChange={(e) => onQueryChange(e.target.value)}
          placeholder="输入测试关键词（留空用默认连通性测试词）"
          aria-label={`测试 ${channelLabel} 的关键词`}
          disabled={testing}
        />
        <button type="submit" className="sp-act-btn" disabled={testing}>
          {testing ? "测试中…" : "重测"}
        </button>
      </form>

      {outcome && !outcome.ok && (
        <div className="sp-test-err" role="alert">
          {outcome.error}
        </div>
      )}

      {outcome && outcome.ok && (
        <>
          {outcome.result.answer && (
            <div className="sp-test-answer">
              <div className="sp-test-answer-label">摘要回答</div>
              <div className="sp-test-answer-body">{outcome.result.answer}</div>
            </div>
          )}
          {outcome.result.results.length > 0 ? (
            <div className="sp-test-hits">
              {outcome.result.results.slice(0, 3).map((r, i) => {
                const host = formatHost(r.url);
                return (
                  <div className="sp-test-hit" key={`${r.url}-${i}`}>
                    <div className="sp-test-hit-head">
                      <span className="sp-test-idx mono">{i + 1}</span>
                      {isHttpUrl(r.url) ? (
                        <a className="sp-test-hit-title" href={r.url} target="_blank" rel="noreferrer">
                          {r.title || r.url}
                        </a>
                      ) : (
                        <span className="sp-test-hit-title">{r.title || r.url}</span>
                      )}
                    </div>
                    {host && <div className="sp-test-host mono">{host}</div>}
                    {r.snippet && <div className="sp-test-snippet">{r.snippet}</div>}
                  </div>
                );
              })}
            </div>
          ) : (
            !outcome.result.answer && (
              <div className="sp-test-empty">渠道已连通，但该关键词未返回结果，可换个关键词再测。</div>
            )
          )}
        </>
      )}
    </div>
  );
}

/** 单个渠道卡：顶部名称/状态/开关 + 说明与凭据摘要 + 底部操作栏 + 内联测试结果/配置表单。 */
function ChannelCard({
  c,
  isEffectivePrimary,
  testingThis,
  testOutcome,
  onRunTest,
  onClearTest,
}: {
  c: SearchChannel;
  isEffectivePrimary: boolean;
  testingThis: boolean;
  testOutcome: SearchTestOutcome | null;
  onRunTest: (query?: string) => void;
  onClearTest: () => void;
}) {
  const { save, remove, setPrimary, live } = useSearchAdmin();
  const [editing, setEditing] = useState(false);
  const [keyDraft, setKeyDraft] = useState("");
  const [urlDraft, setUrlDraft] = useState("");
  const [optionDrafts, setOptionDrafts] = useState<Record<string, string>>({});
  const [queryDraft, setQueryDraft] = useState("");
  const del = useConfirmClick(() => void remove(c.id));
  const editEnter = useEnterRef<HTMLDivElement>();
  const editElRef = useRef<HTMLDivElement | null>(null);
  const closingRef = useRef(false);

  const status = channelStatus(c);
  const specs = c.option_specs ?? [];
  const toggleable = canToggleChannel(c);
  const stored = hasStoredConfig(c);

  const closeEdit = () => {
    if (closingRef.current) return;
    closingRef.current = true;
    collapseAway(editElRef.current, () => {
      closingRef.current = false;
      setEditing(false);
    });
  };
  const startEdit = () => {
    if (editing) {
      closeEdit();
      return;
    }
    setKeyDraft(c.api_key ?? "");
    setUrlDraft(c.base_url ?? "");
    setOptionDrafts({ ...(c.options ?? {}) });
    setEditing(true);
  };
  const saveEdit = async () => {
    const ok = await save(c.id, {
      apiKey: acceptsKey(c) ? keyDraft.trim() : undefined,
      baseUrl: c.needs_url ? urlDraft.trim() : undefined,
      options: specs.length > 0
        ? Object.fromEntries(specs.map((s) => [s.key, (optionDrafts[s.key] ?? "").trim()]))
        : undefined,
      enabled: true,
    });
    if (ok) closeEdit();
  };

  // 凭据摘要芯片（停用态同样展示，方便确认凭据仍在）
  const credChips: string[] = [];
  if (acceptsKey(c) && c.api_key) credChips.push(`Key ${maskToken(c.api_key)}`);
  if (c.needs_url && c.base_url) credChips.push(c.base_url);
  for (const s of specs) {
    const v = c.options?.[s.key];
    if (v && (stored || v !== s.default)) credChips.push(`${s.label} ${v}`);
  }
  if (credChips.length === 0 && (c.configured || !c.enabled)) {
    credChips.push(c.default_ready ? "免配置通道" : "无需凭据");
  }

  const showFooter = toggleable || stored;

  return (
    <div
      className="sp-card"
      data-configured={c.configured ? "true" : undefined}
      data-primary={isEffectivePrimary ? "true" : undefined}
      data-disabled={!c.enabled ? "true" : undefined}
    >
      <div className="sp-card-top">
        <div className="sp-card-title">
          <span
            className={
              "sp-dot " +
              (isEffectivePrimary || c.configured
                ? "active"
                : status.kind === "incomplete"
                  ? "warn"
                  : "off")
            }
          />
          <span className="sp-name">{c.label}</span>
          {isEffectivePrimary ? (
            <span className="sp-badge primary">{c.primary ? "当前使用" : "使用中 · 自动"}</span>
          ) : status.kind === "active" ? (
            <span className="sp-badge ready">已启用</span>
          ) : status.kind === "disabled" ? (
            <span className="sp-badge off">已停用</span>
          ) : status.kind === "incomplete" ? (
            <span className="sp-badge warn">{status.text}</span>
          ) : status.kind === "opt_in" ? (
            <span className="sp-badge off">免配置 · 未启用</span>
          ) : null}
        </div>

        <div className="sp-card-right">
          {toggleable ? (
            <Toggle
              on={c.configured}
              onChange={(next) => void save(c.id, { enabled: next })}
              ariaLabel={`${c.configured ? "停用" : "启用"} ${c.label}`}
            />
          ) : (
            <button type="button" className="sp-act-btn" data-sp="edit" onClick={startEdit}>
              {editing ? "收起" : "配置"}
            </button>
          )}
        </div>
      </div>

      <div className="sp-desc">{c.desc}</div>

      {(c.configured || stored || !c.enabled) && credChips.length > 0 && (
        <div className="sp-cred-row">
          {credChips.map((chip, idx) => (
            <span className="sp-cred-chip mono" key={idx}>
              {chip}
            </span>
          ))}
        </div>
      )}

      {showFooter && (
        <div className="sp-card-foot">
          <div className="sp-foot-left">
            {c.configured && !isEffectivePrimary && (
              <button
                type="button"
                className="sp-act-btn primary"
                data-sp="set-primary"
                onClick={() => void setPrimary(c.id)}
              >
                设为当前使用
              </button>
            )}
            {c.configured && (
              <button
                type="button"
                className="sp-act-btn"
                data-sp="test"
                disabled={testingThis}
                onClick={() => onRunTest(queryDraft)}
              >
                {testingThis ? "测试中…" : testOutcome ? "重新测试" : "测试连通"}
              </button>
            )}
            {!c.enabled && (
              <span className="sp-disabled-hint">已停用 · 打开右上角开关即可重新启用</span>
            )}
            {c.enabled && c.opt_in && !c.configured && (
              <span className="sp-disabled-hint">打开右上角开关即可直接启用</span>
            )}
          </div>
          <div className="sp-foot-right">
            {(acceptsKey(c) || c.needs_url || specs.length > 0) && (
              <button type="button" className="sp-act-link" data-sp="edit" onClick={startEdit}>
                {editing ? "收起配置" : stored ? "修改配置" : "配置凭据"}
              </button>
            )}
            {stored && (
              <button
                type="button"
                className={"sp-act-link danger" + (del.confirming ? " confirm" : "")}
                data-sp="del"
                onClick={del.onClick}
                onBlur={del.onBlur}
              >
                {del.confirming ? "确认清除" : "清除"}
              </button>
            )}
          </div>
        </div>
      )}

      {(testingThis || testOutcome !== null) && (
        <TestResultPanel
          channelLabel={c.label}
          testing={testingThis}
          outcome={testOutcome}
          queryDraft={queryDraft}
          onQueryChange={setQueryDraft}
          onRun={onRunTest}
          onClose={onClearTest}
        />
      )}

      {editing && (
        <div
          className="sp-edit"
          ref={(el) => {
            editElRef.current = el;
            editEnter(el);
          }}
        >
          {acceptsKey(c) && (
            <div className="cg-field">
              <span className="cg-field-label">API Key{c.needs_key ? "" : "（可选）"}</span>
              <TextInput
                className="cg-id-input"
                value={keyDraft}
                onChange={setKeyDraft}
                placeholder={c.needs_key ? "粘贴渠道的 API Key" : "留空即可用（走免配置通道）"}
                aria-label={`${c.label} API Key`}
              />
              {!c.needs_key && (
                <div className="cg-field-hint">
                  不填也能用（走免配置通道，有免费额度）；填了则走直连 API，更稳更快。
                </div>
              )}
              {c.doc_url && (
                <div className="cg-field-hint">
                  还没有 key？到{" "}
                  <a href={c.doc_url} target="_blank" rel="noreferrer">
                    {c.doc_url.replace(/^https?:\/\//, "")}
                  </a>{" "}
                  获取。
                </div>
              )}
              {c.env_var && (
                <div className="cg-field-hint">
                  也可以不填，改用环境变量 <code>{c.env_var}</code>。
                </div>
              )}
            </div>
          )}
          {c.needs_url && (
            <div className="cg-field">
              <span className="cg-field-label">实例地址</span>
              <TextInput
                className="cg-id-input"
                value={urlDraft}
                onChange={setUrlDraft}
                placeholder="https://search.example.com"
                aria-label={`${c.label} 实例地址`}
              />
            </div>
          )}
          {specs.map((s) => {
            const value = optionDrafts[s.key] ?? "";
            return (
              <div className="cg-field" key={s.key}>
                <span className="cg-field-label">
                  {s.label}
                  {s.required && (
                    <span className="sp-req" title="必填">
                      *
                    </span>
                  )}
                </span>
                {s.choices && s.choices.length > 0 ? (
                  <Select
                    value={value}
                    onChange={(v) => setOptionDrafts((d) => ({ ...d, [s.key]: v }))}
                    groups={[{ options: s.choices!.map((ch) => ({ value: ch, label: ch })) }]}
                    placeholder={s.placeholder ?? "请选择"}
                    ariaLabel={`${c.label} ${s.label}`}
                  />
                ) : (
                  <TextInput
                    className="cg-id-input"
                    value={value}
                    onChange={(v) => setOptionDrafts((d) => ({ ...d, [s.key]: v }))}
                    placeholder={s.placeholder}
                    aria-label={`${c.label} ${s.label}`}
                  />
                )}
                {s.hint && <div className="cg-field-hint">{s.hint}</div>}
                {s.env_var && (
                  <div className="cg-field-hint">
                    也可以留空，改用环境变量 <code>{s.env_var}</code>。
                  </div>
                )}
              </div>
            );
          })}
          {c.opt_in && (
            <div className="cg-field-hint">
              该渠道无需凭据，保存后将立即启用并参与搜索。
            </div>
          )}
          {c.default_ready && (
            <div className="cg-field-hint">
              无需配置，开箱即可用；不需要时可随时关闭右上角开关停用。
            </div>
          )}
          <div className="sp-edit-actions">
            <Button variant="ghost" onClick={closeEdit}>
              取消
            </Button>
            <Button variant="primary" data-sp="save" disabled={!live} onClick={() => void saveEdit()}>
              保存并启用
            </Button>
          </div>
          {!live && <div className="cg-field-hint">演示模式：启动后端后这里才会真正写入配置。</div>}
        </div>
      )}
    </div>
  );
}

/** 分组：可收拢的渠道清单。 */
function ChannelGroup({
  group,
  collapsed,
  onToggle,
  effectivePrimaryId,
  testingIds,
  testOutcomes,
  onRunTest,
  onClearTest,
}: {
  group: { id: string; label: string; items: SearchChannel[] };
  collapsed: boolean;
  onToggle: () => void;
  effectivePrimaryId: string;
  testingIds: Record<string, boolean>;
  testOutcomes: Record<string, SearchTestOutcome>;
  onRunTest: (id: string, query?: string) => void;
  onClearTest: (id: string) => void;
}) {
  const bodyRef = useRef<HTMLDivElement>(null);
  const collapsingRef = useRef(false);
  const firstRender = useRef(true);

  useEffect(() => {
    if (firstRender.current) {
      firstRender.current = false;
      return;
    }
    if (collapsed || !bodyRef.current) return;
    staggerIn([...bodyRef.current.children], { each: 0.03 });
  }, [collapsed]);

  const toggle = () => {
    if (collapsed) {
      onToggle();
      return;
    }
    if (collapsingRef.current) return;
    collapsingRef.current = true;
    collapseAway(bodyRef.current, () => {
      collapsingRef.current = false;
      onToggle();
    });
  };

  const activeInGroup = group.items.filter((c) => c.configured).length;

  return (
    <div className="sp-group">
      <button
        type="button"
        className="sp-group-head"
        data-sp="group"
        aria-expanded={!collapsed}
        onClick={toggle}
      >
        <span className={"sp-group-caret" + (collapsed ? "" : " open")}>
          <IconChevronRight />
        </span>
        <span className="sp-group-label">{group.label}</span>
        <span className="sp-group-count">
          {activeInGroup}/{group.items.length}
        </span>
      </button>
      {!collapsed && (
        <div className="sp-group-body" ref={bodyRef}>
          {group.items.map((c) => (
            <ChannelCard
              key={c.id}
              c={c}
              isEffectivePrimary={c.configured && c.id === effectivePrimaryId}
              testingThis={Boolean(testingIds[c.id])}
              testOutcome={testOutcomes[c.id] ?? null}
              onRunTest={(q) => onRunTest(c.id, q)}
              onClearTest={() => onClearTest(c.id)}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export function SearchSection() {
  const { snapshot, live, error, clearError, setPrimary, test } = useSearchAdmin();
  const [filter, setFilter] = useState("");
  const [tab, setTab] = useState<FilterTab>("all");
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [testingIds, setTestingIds] = useState<Record<string, boolean>>({});
  const [testOutcomes, setTestOutcomes] = useState<Record<string, SearchTestOutcome>>({});
  const [heroTestOpen, setHeroTestOpen] = useState(false);
  const [heroQueryDraft, setHeroQueryDraft] = useState("");

  const channels = snapshot.channels;
  const readyChannels = useMemo(() => channels.filter((c) => c.configured), [channels]);
  const disabledChannels = useMemo(() => channels.filter((c) => !c.enabled), [channels]);
  const ready = readyCount(channels);
  const explicitPrimary = channels.find((c) => c.primary && c.configured);
  const effectivePrimary = effectivePrimaryChannel(channels);
  const effectivePrimaryId = effectivePrimary?.id ?? "";

  const groups = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const matched = channels.filter((c) => {
      if (tab === "active" && !c.configured) return false;
      if (tab === "disabled" && c.enabled) return false;
      if (q && !`${c.label} ${c.id} ${c.desc}`.toLowerCase().includes(q)) return false;
      return true;
    });
    return groupByCategory(matched);
  }, [channels, filter, tab]);

  const runChannelTest = async (id: string, query?: string) => {
    setTestingIds((s) => ({ ...s, [id]: true }));
    const outcome = await test(id, query);
    setTestingIds((s) => ({ ...s, [id]: false }));
    setTestOutcomes((s) => ({ ...s, [id]: outcome }));
  };

  const clearChannelTest = (id: string) => {
    setTestOutcomes((s) => {
      const next = { ...s };
      delete next[id];
      return next;
    });
  };

  const primarySelectOptions = useMemo(() => {
    const opts = readyChannels.map((c) => ({ value: c.id, label: c.label }));
    if (readyChannels.length > 1) {
      opts.push({
        value: "",
        label: `自动（按默认顺序：${readyChannels[0]?.label ?? ""}）`,
      });
    }
    return opts;
  }, [readyChannels]);

  const primarySelectValue = readyChannels.length === 1
    ? readyChannels[0].id
    : (explicitPrimary?.id ?? "");

  return (
    <Section title="网页搜索" desc="配置 Agent 联网检索渠道。主渠道优先使用，不可用时按顺序切换至其余已启用渠道。">
      {/* 顶部「当前使用」总控卡：直接选当前渠道、看备选链、一键测试 */}
      <div className="sp-hero" data-ready={ready > 0 ? "true" : "false"}>
        <div className="sp-hero-row">
          <div className="sp-hero-meta">
            <div className="sp-hero-label">
              <span className={"sp-dot " + (ready > 0 ? "active" : "off")} />
              <span>当前使用的搜索渠道</span>
              <span className="sp-hero-stat mono">{ready}/{channels.length} 就绪</span>
            </div>
            <div className="sp-hero-hint">
              {ready === 0
                ? "暂无可用渠道——在下方打开任一免配置渠道开关，或填写 API Key 即可使用。"
                : ready === 1
                  ? `当前仅启用 ${effectivePrimary?.label}，Agent 联网检索将直接使用该渠道。`
                  : `优先使用 ${effectivePrimary?.label}，其余 ${ready - 1} 个已启用渠道作为备选。`}
            </div>
          </div>
          {ready > 0 && (
            <div className="sp-hero-select">
              <Select
                value={primarySelectValue}
                onChange={(v) => void setPrimary(v)}
                groups={[{ options: primarySelectOptions }]}
                ariaLabel="选择当前使用的搜索渠道"
              />
            </div>
          )}
        </div>

        {ready > 0 && effectivePrimary && (
          <div className="sp-hero-foot">
            <div className="sp-hero-chips" role="group" aria-label="快速切换当前渠道">
              {readyChannels.map((c) => {
                const active = c.id === effectivePrimaryId;
                return (
                  <button
                    key={c.id}
                    type="button"
                    className={"sp-chip" + (active ? " active" : "")}
                    onClick={() => {
                      if (!active) void setPrimary(c.id);
                    }}
                    title={active ? "当前正在使用该渠道" : `切换为优先使用 ${c.label}`}
                  >
                    <span className={"sp-dot " + (active ? "active" : "muted")} />
                    <span>{c.label}</span>
                  </button>
                );
              })}
            </div>
            <button
              type="button"
              className="sp-act-btn"
              disabled={Boolean(testingIds[effectivePrimaryId])}
              onClick={() => {
                setHeroTestOpen(true);
                void runChannelTest(effectivePrimaryId, heroQueryDraft);
              }}
            >
              {testingIds[effectivePrimaryId] ? "测试中…" : "测试当前渠道"}
            </button>
          </div>
        )}

        {heroTestOpen && effectivePrimary && (testingIds[effectivePrimaryId] || testOutcomes[effectivePrimaryId]) && (
          <TestResultPanel
            channelLabel={effectivePrimary.label}
            testing={Boolean(testingIds[effectivePrimaryId])}
            outcome={testOutcomes[effectivePrimaryId] ?? null}
            queryDraft={heroQueryDraft}
            onQueryChange={setHeroQueryDraft}
            onRun={(q) => void runChannelTest(effectivePrimaryId, q)}
            onClose={() => setHeroTestOpen(false)}
          />
        )}
      </div>

      {!live && (
        <div className="cg-field-hint sp-demo-hint">
          演示模式：当前显示示例渠道，连接后端后将加载全部内置渠道并写入配置。
        </div>
      )}

      {error && (
        <div className="sp-error" role="alert">
          <span>{error}</span>
          <button type="button" className="ag-mini-btn" onClick={clearError}>
            知道了
          </button>
        </div>
      )}

      {/* 状态筛选 + 关键词搜索工具栏 */}
      <div className="sp-toolbar">
        <div className="sp-tabs" role="tablist" aria-label="按状态筛选渠道">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "all"}
            className={"sp-tab" + (tab === "all" ? " active" : "")}
            onClick={() => setTab("all")}
          >
            全部 <span className="sp-tab-num mono">{channels.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "active"}
            className={"sp-tab" + (tab === "active" ? " active" : "")}
            onClick={() => setTab("active")}
          >
            已启用 <span className="sp-tab-num mono">{ready}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "disabled"}
            className={"sp-tab" + (tab === "disabled" ? " active" : "")}
            onClick={() => setTab("disabled")}
          >
            已停用 <span className="sp-tab-num mono">{disabledChannels.length}</span>
          </button>
        </div>
        {channels.length > 6 && (
          <div className="sp-filter">
            <TextInput
              value={filter}
              onChange={setFilter}
              placeholder="筛选渠道…"
              aria-label="筛选渠道"
            />
          </div>
        )}
      </div>

      {groups.length === 0 && (
        <div className="sp-empty">
          {tab === "disabled"
            ? "当前没有已停用的渠道。"
            : tab === "active"
              ? "当前没有已启用的渠道，切换到「全部」启用或配置任意渠道。"
              : "没有匹配的渠道。"}
        </div>
      )}

      {groups.map((g) => (
        <ChannelGroup
          key={g.id}
          group={g}
          collapsed={Boolean(collapsed[g.id])}
          onToggle={() => setCollapsed((s) => ({ ...s, [g.id]: !s[g.id] }))}
          effectivePrimaryId={effectivePrimaryId}
          testingIds={testingIds}
          testOutcomes={testOutcomes}
          onRunTest={(id, q) => void runChannelTest(id, q)}
          onClearTest={clearChannelTest}
        />
      ))}
    </Section>
  );
}
